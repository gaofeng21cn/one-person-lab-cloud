"""Pluggable Tier B CodeExec adapters (zero DinD).

Adapters match ``code_exec.adapter`` in ``docs/spec/service-stack-profile.v1.schema.json``:
- ``none`` -> ``DisabledCodeExecAdapter``
- ``constrained_local`` -> ``ConstrainedLocalCodeExecAdapter`` (rlimits, scrubbed env,
  timeout + process-group kill, Python socket block guard, Linux ``unshare -rn`` when available)
- ``opensandbox_fabric`` -> ``OpenSandboxHTTPAdapter`` (sibling pod HTTP client)
"""

from __future__ import annotations

from abc import ABC, abstractmethod
from dataclasses import dataclass, field
import json
import os
from pathlib import Path
import resource
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from typing import Any
from urllib import error as urllib_error
from urllib import request as urllib_request

from .auth_kit import ServeAuthKit


MAX_STDIO_BYTES = 256 * 1024


class CodeExecDisabledError(RuntimeError):
    """Raised when Tier A workloads attempt to invoke code execution."""


@dataclass(frozen=True)
class CodeExecRequest:
    tenant_uid: str
    code: str
    language: str = "python"
    timeout_seconds: int = 30
    max_memory_mb: int = 512
    inputs: dict[str, str] = field(default_factory=dict)


@dataclass(frozen=True)
class CodeExecResult:
    ok: bool
    exit_code: int
    stdout: str
    stderr: str
    duration_ms: int
    truncated: bool = False
    artifacts: list[str] = field(default_factory=list)


class CodeExecAdapter(ABC):
    """Uniform non-DinD execution boundary for Agent code and plotting."""

    adapter_name: str

    @abstractmethod
    def submit(self, req: CodeExecRequest) -> CodeExecResult:
        raise NotImplementedError


class DisabledCodeExecAdapter(CodeExecAdapter):
    """Tier A fail-closed adapter."""

    adapter_name = "none"

    def submit(self, req: CodeExecRequest) -> CodeExecResult:
        raise CodeExecDisabledError("CODE_EXEC_DISABLED: tier_a_shared_process forbids code execution")


_PY_SANDBOX_PRELUDE = """
# Defense-in-depth Python-level socket guard ONLY; bypassable via _socket/ctypes/subprocess.
# Production deployments MUST wrap execution in an outer --network=none container or OS netns
# (Linux unshare -Urn / -rn).
import os, socket

def _deny_net(*_args, **_kwargs):
    raise PermissionError("NETWORK_DISABLED_IN_CONSTRAINED_LOCAL")

socket.socket = _deny_net
socket.create_connection = _deny_net
os.environ.clear()
"""


def _linux_unshare_prefix() -> list[str]:
    """Prefer unprivileged user+net namespace (``unshare -Urn``), fallback to ``unshare -rn``."""
    if not sys.platform.startswith("linux") or not shutil.which("unshare"):
        return []
    for flags in ("-Urn", "-rn"):
        try:
            probe = subprocess.run(
                ["unshare", flags, "--", "/bin/true"],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=2,
                check=False,
            )
            if probe.returncode == 0:
                return ["unshare", flags, "--"]
        except (OSError, subprocess.SubprocessError):
            continue
    return []


class ConstrainedLocalCodeExecAdapter(CodeExecAdapter):
    """In-container restricted subprocess runner (zero DinD, no Docker socket).

    Security boundary: the Python prelude only monkey-patches ``socket`` as
    defense-in-depth (bypassable via ``_socket``, ``ctypes``, or subprocesses).
    Hard OS-level network isolation requires an outer ``--network=none`` container
    or Linux network namespace (``unshare -Urn``, falling back to ``unshare -rn``).
    """

    adapter_name = "constrained_local"

    def __init__(
        self,
        *,
        auth_kit: ServeAuthKit | None = None,
        max_exec_seconds: int = 30,
        max_memory_mb: int = 512,
    ) -> None:
        self.auth_kit = auth_kit
        self.max_exec_seconds = max(1, min(int(max_exec_seconds), 600))
        self.max_memory_mb = max(64, min(int(max_memory_mb), 16384))

    def _build_preexec(self, timeout_s: int, mem_mb: int):
        def _apply() -> None:
            os.setsid()
            cpu_limit = max(1, timeout_s)
            resource.setrlimit(resource.RLIMIT_CPU, (cpu_limit, cpu_limit))
            resource.setrlimit(resource.RLIMIT_FSIZE, (16 * 1024 * 1024, 16 * 1024 * 1024))
            try:
                resource.setrlimit(resource.RLIMIT_NOFILE, (64, 64))
            except (OSError, ValueError):
                pass
            if sys.platform.startswith("linux"):
                mem_bytes = mem_mb * 1024 * 1024
                try:
                    resource.setrlimit(resource.RLIMIT_AS, (mem_bytes, mem_bytes))
                except (OSError, ValueError):
                    pass

        return _apply

    def submit(self, req: CodeExecRequest) -> CodeExecResult:
        if req.language != "python":
            return CodeExecResult(
                ok=False,
                exit_code=2,
                stdout="",
                stderr=f"UNSUPPORTED_LANGUAGE:{req.language}",
                duration_ms=0,
            )
        timeout_s = max(1, min(int(req.timeout_seconds), self.max_exec_seconds))
        mem_mb = max(64, min(int(req.max_memory_mb), self.max_memory_mb))
        started = time.monotonic()
        scratch = Path(tempfile.mkdtemp(prefix="opl-exec-"))
        try:
            script_path = scratch / "runner.py"
            out_dir = scratch / "artifacts"
            out_dir.mkdir(exist_ok=True)
            for rel, content in req.inputs.items():
                if not rel or rel.startswith("/") or ".." in Path(rel).parts:
                    return CodeExecResult(ok=False, exit_code=2, stdout="", stderr="UNSAFE_INPUT_PATH", duration_ms=0)
                dest = scratch / rel
                dest.parent.mkdir(parents=True, exist_ok=True)
                dest.write_text(content, encoding="utf-8")

            wrapped = f"{_PY_SANDBOX_PRELUDE}\n# --- user code ---\n{req.code}\n"
            script_path.write_text(wrapped, encoding="utf-8")

            cmd = [*_linux_unshare_prefix(), sys.executable, "-I", str(script_path)]

            proc = subprocess.Popen(
                cmd,
                cwd=str(scratch),
                env={"PATH": "/usr/bin:/bin", "PYTHONDONTWRITEBYTECODE": "1", "OPL_EXEC_ARTIFACTS_DIR": str(out_dir)},
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                preexec_fn=self._build_preexec(timeout_s, mem_mb),
            )
            try:
                stdout_raw, stderr_raw = proc.communicate(timeout=timeout_s)
                exit_code = int(proc.returncode)
            except subprocess.TimeoutExpired:
                try:
                    os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
                except OSError:
                    proc.kill()
                stdout_raw, stderr_raw = proc.communicate()
                elapsed_ms = int((time.monotonic() - started) * 1000)
                return CodeExecResult(
                    ok=False,
                    exit_code=124,
                    stdout=(stdout_raw or "")[:MAX_STDIO_BYTES],
                    stderr="EXEC_TIMEOUT",
                    duration_ms=elapsed_ms,
                    truncated=len(stdout_raw or "") > MAX_STDIO_BYTES,
                )

            artifacts: list[str] = []
            if self.auth_kit is not None:
                for entry in sorted(out_dir.iterdir()):
                    if entry.is_file() and not entry.is_symlink():
                        data = entry.read_bytes()
                        self.auth_kit.write_tenant_file(req.tenant_uid, "artifacts", entry.name, data)
                        artifacts.append(entry.name)

            truncated = len(stdout_raw) > MAX_STDIO_BYTES or len(stderr_raw) > MAX_STDIO_BYTES
            elapsed_ms = int((time.monotonic() - started) * 1000)
            return CodeExecResult(
                ok=(exit_code == 0),
                exit_code=exit_code,
                stdout=stdout_raw[:MAX_STDIO_BYTES],
                stderr=stderr_raw[:MAX_STDIO_BYTES],
                duration_ms=elapsed_ms,
                truncated=truncated,
                artifacts=artifacts,
            )
        finally:
            shutil.rmtree(scratch, ignore_errors=True)


class OpenSandboxHTTPAdapter(CodeExecAdapter):
    """HTTP client targeting a sibling OpenSandbox Pod in the same Workspace Namespace."""

    adapter_name = "opensandbox_fabric"

    def __init__(
        self,
        *,
        endpoint_url: str,
        bearer_token: str | None = None,
        timeout_seconds: int = 30,
    ) -> None:
        if not endpoint_url.startswith(("http://", "https://")):
            raise ValueError("OpenSandbox endpoint_url must use http:// or https://")
        self.endpoint_url = endpoint_url.rstrip("/")
        self.bearer_token = bearer_token
        self.timeout_seconds = max(1, min(int(timeout_seconds), 600))

    def submit(self, req: CodeExecRequest) -> CodeExecResult:
        started = time.monotonic()
        body = json.dumps(
            {
                "tenant_uid": req.tenant_uid,
                "language": req.language,
                "code": req.code,
                "timeout_seconds": min(int(req.timeout_seconds), self.timeout_seconds),
                "max_memory_mb": int(req.max_memory_mb),
                "inputs": req.inputs,
            }
        ).encode("utf-8")
        headers = {
            "Content-Type": "application/json",
            "X-Opl-Tenant-Uid": req.tenant_uid,
        }
        if self.bearer_token:
            headers["Authorization"] = f"Bearer {self.bearer_token}"
        http_req = urllib_request.Request(
            f"{self.endpoint_url}/v1/execute",
            data=body,
            headers=headers,
            method="POST",
        )
        try:
            with urllib_request.urlopen(http_req, timeout=min(int(req.timeout_seconds), self.timeout_seconds) + 2) as resp:
                data: dict[str, Any] = json.loads(resp.read().decode("utf-8"))
        except urllib_error.HTTPError as exc:
            elapsed_ms = int((time.monotonic() - started) * 1000)
            return CodeExecResult(
                ok=False,
                exit_code=exc.code,
                stdout="",
                stderr=f"OPENSANDBOX_HTTP_{exc.code}",
                duration_ms=elapsed_ms,
            )
        except Exception as exc:
            elapsed_ms = int((time.monotonic() - started) * 1000)
            return CodeExecResult(
                ok=False,
                exit_code=1,
                stdout="",
                stderr=f"OPENSANDBOX_ERROR:{type(exc).__name__}",
                duration_ms=elapsed_ms,
            )

        elapsed_ms = int((time.monotonic() - started) * 1000)
        return CodeExecResult(
            ok=bool(data.get("ok")),
            exit_code=int(data.get("exit_code", 0 if data.get("ok") else 1)),
            stdout=str(data.get("stdout", ""))[:MAX_STDIO_BYTES],
            stderr=str(data.get("stderr", ""))[:MAX_STDIO_BYTES],
            duration_ms=int(data.get("duration_ms", elapsed_ms)),
            truncated=bool(data.get("truncated", False)),
            artifacts=[str(a) for a in (data.get("artifacts") or [])],
        )


def create_code_exec_adapter(
    profile: dict[str, Any],
    *,
    auth_kit: ServeAuthKit | None = None,
    opensandbox_endpoint: str | None = None,
    opensandbox_token: str | None = None,
) -> CodeExecAdapter:
    """Instantiate the declared adapter from a validated ServiceStackProfile."""
    cfg = profile.get("code_exec") or {}
    adapter = str(cfg.get("adapter") or "none")
    if adapter == "none":
        return DisabledCodeExecAdapter()
    if adapter == "constrained_local":
        return ConstrainedLocalCodeExecAdapter(
            auth_kit=auth_kit,
            max_exec_seconds=int(cfg.get("max_exec_seconds", 30)),
            max_memory_mb=int(cfg.get("max_memory_mb", 512)),
        )
    if adapter == "opensandbox_fabric":
        if not opensandbox_endpoint:
            raise ValueError("opensandbox_fabric requires opensandbox_endpoint")
        return OpenSandboxHTTPAdapter(
            endpoint_url=opensandbox_endpoint,
            bearer_token=opensandbox_token,
            timeout_seconds=int(cfg.get("max_exec_seconds", 30)),
        )
    raise ValueError(f"Unsupported code_exec.adapter: {adapter}")
