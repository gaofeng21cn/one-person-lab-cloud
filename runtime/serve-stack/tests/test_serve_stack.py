"""Comprehensive unit and loopback integration tests for runtime/serve-stack."""

from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import threading
import unittest

PKG_ROOT = Path(__file__).resolve().parents[1]
if str(PKG_ROOT) not in sys.path:
    sys.path.insert(0, str(PKG_ROOT))

from serve_stack import (  # noqa: E402
    ALLOWED_REVIEW_STATES,
    CodeExecDisabledError,
    CodeExecRequest,
    ConstrainedLocalCodeExecAdapter,
    InvalidReviewTransitionError,
    MedicalReviewQueue,
    OpenSandboxHTTPAdapter,
    PHIRedactor,
    QuotaExceededError,
    ServeAuthKit,
    ServeOwnerAdminHandler,
    SUPPORTED_WEBUI_TEMPLATES,
    TenantPathError,
    create_code_exec_adapter,
    load_template_manifest,
)
from serve_stack.auth_kit import AuthKitError, generate_pkce_s256_pair, verify_pkce_s256  # noqa: E402


class TestServeStackAuthKit(unittest.TestCase):
    def test_wal_pragmas_and_all_four_auth_modes(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            # public_demo
            demo = ServeAuthKit(persistence_root=root / "demo", auth_mode="public_demo")
            uid, tok = demo.create_public_demo_session()
            self.assertEqual(demo.verify_session(tok), uid)
            with demo._connect() as conn:
                self.assertEqual(conn.execute("PRAGMA journal_mode;").fetchone()[0].lower(), "wal")
                self.assertEqual(conn.execute("PRAGMA foreign_keys;").fetchone()[0], 1)

            # invite_code + email_password + external_oidc PKCE
            kit = ServeAuthKit(persistence_root=root / "main", auth_mode="invite_code")
            inv = kit.issue_invite_code(label="cohort-a", max_uses=1)
            u1, t1 = kit.redeem_invite_code(inv)
            self.assertEqual(kit.verify_session(t1), u1)
            with self.assertRaises(AuthKitError):
                kit.redeem_invite_code(inv)

            u2, t2 = kit.register_email_password("user@example.test", "CorrectHorseBattery!")
            self.assertEqual(kit.verify_session(t2), u2)
            u2_login, t2_login = kit.login_email_password("USER@example.test", "CorrectHorseBattery!")
            self.assertEqual(u2_login, u2)
            self.assertEqual(kit.verify_session(t2_login), u2)
            with self.assertRaises(AuthKitError):
                kit.login_email_password("user@example.test", "wrong-password")

            verifier, challenge = generate_pkce_s256_pair()
            self.assertTrue(verify_pkce_s256(verifier, challenge))
            self.assertFalse(verify_pkce_s256("tampered", challenge))
            u3, t3 = kit.upsert_oidc_user("https://idp.example.test", "sub-42")
            u3_again, _ = kit.upsert_oidc_user("https://idp.example.test", "sub-42")
            self.assertEqual(u3, u3_again)
            self.assertEqual(kit.verify_session(t3), u3)

    def test_concurrent_quota_enforcement_and_storage_cap(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            kit = ServeAuthKit(
                persistence_root=Path(tmp),
                quotas={"max_requests_per_day": 5, "max_tokens_per_day": 100, "max_upload_mb": 1, "max_storage_mb_per_user": 1},
            )
            inv = kit.issue_invite_code(max_uses=1)
            uid, _ = kit.redeem_invite_code(inv)

            def _hit(_: int) -> bool:
                try:
                    kit.check_and_consume_quota(uid, requests=1, tokens=10, day_utc="2027-01-02")
                    return True
                except QuotaExceededError:
                    return False

            with ThreadPoolExecutor(max_workers=10) as pool:
                outcomes = list(pool.map(_hit, range(12)))
            self.assertEqual(outcomes.count(True), 5)
            self.assertEqual(outcomes.count(False), 7)

            with self.assertRaises(QuotaExceededError) as ctx:
                kit.write_tenant_file(uid, "uploads", "big.bin", b"x" * (1024 * 1024 + 1))
            self.assertEqual(ctx.exception.status_code, 413)

            saved = kit.write_tenant_file(uid, "uploads", "note.txt", b"hello")
            self.assertEqual(saved.read_bytes(), b"hello")
            with self.assertRaises(TenantPathError):
                kit.resolve_tenant_file(uid, "uploads", "../../escape.txt")

    def test_max_concurrent_sessions_enforced_atomically(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            kit = ServeAuthKit(
                persistence_root=Path(tmp),
                quotas={"max_concurrent_sessions_per_user": 2},
            )
            _, _ = kit.register_email_password("cap@example.test", "CorrectHorseBattery!")
            _, _ = kit.login_email_password("cap@example.test", "CorrectHorseBattery!")
            with self.assertRaises(QuotaExceededError) as ctx:
                kit.login_email_password("cap@example.test", "CorrectHorseBattery!")
            self.assertEqual(ctx.exception.status_code, 429)
            self.assertEqual(ctx.exception.code, "concurrent_session_limit")

    def test_owner_admin_isolation_and_upgrade_backup_zero_loss(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            kit = ServeAuthKit(persistence_root=root)
            admin = ServeOwnerAdminHandler(kit, owner_admin_token="owner-admin-secret-token-012345")

            code, _ = admin.handle("GET", "/_owner_admin/users", {})
            self.assertEqual(code, 401)

            code, payload = admin.handle("POST", "/_owner_admin/invites", {"X-Opl-Owner-Admin-Token": "owner-admin-secret-token-012345"}, {"max_uses": 2})
            self.assertEqual(code, 201)
            uid, tok = kit.redeem_invite_code(payload["invite_code"])
            kit.write_tenant_file(uid, "artifacts", "report.md", b"# Report\n")

            backup = kit.create_backup_snapshot("abc123")
            self.assertTrue(backup.is_file())

            # Simulate container upgrade / template switch reopening the same volume.
            reopened = ServeAuthKit(persistence_root=root, auth_mode="email_password")
            self.assertEqual(reopened.verify_session(tok), uid)
            self.assertEqual(reopened.resolve_tenant_file(uid, "artifacts", "report.md").read_bytes(), b"# Report\n")


class TestCodeExecAdapters(unittest.TestCase):
    def test_tier_a_disabled_adapter_refuses_execution(self) -> None:
        adapter = create_code_exec_adapter({"code_exec": {"adapter": "none"}})
        with self.assertRaises(CodeExecDisabledError):
            adapter.submit(CodeExecRequest(tenant_uid="usr_" + "a" * 24, code="print(1)"))

    def test_constrained_local_blocks_network_enforces_timeout_and_saves_artifact(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            kit = ServeAuthKit(persistence_root=Path(tmp))
            inv = kit.issue_invite_code()
            uid, _ = kit.redeem_invite_code(inv)
            adapter = ConstrainedLocalCodeExecAdapter(auth_kit=kit, max_exec_seconds=2, max_memory_mb=256)

            # Artifact save + scrubbed env
            res = adapter.submit(
                CodeExecRequest(
                    tenant_uid=uid,
                    code=(
                        "import os, pathlib\n"
                        "out = pathlib.Path(os.getcwd()) / 'artifacts' / 'summary.txt'\n"
                        "out.write_text('ok=42', encoding='utf-8')\n"
                        "print('DONE')\n"
                    ),
                )
            )
            self.assertTrue(res.ok, res.stderr)
            self.assertIn("DONE", res.stdout)
            self.assertEqual(res.artifacts, ["summary.txt"])
            self.assertEqual(kit.resolve_tenant_file(uid, "artifacts", "summary.txt").read_bytes(), b"ok=42")

            # Python-level socket guard (defense-in-depth; hard isolation requires outer --network=none / netns).
            net_res = adapter.submit(
                CodeExecRequest(
                    tenant_uid=uid,
                    code="import socket; socket.create_connection(('1.1.1.1', 53))",
                )
            )
            self.assertFalse(net_res.ok)
            self.assertIn("NETWORK_DISABLED_IN_CONSTRAINED_LOCAL", net_res.stderr)

            # Timeout enforced
            slow_res = adapter.submit(
                CodeExecRequest(
                    tenant_uid=uid,
                    code="import time; time.sleep(5)",
                    timeout_seconds=1,
                )
            )
            self.assertFalse(slow_res.ok)
            self.assertEqual(slow_res.exit_code, 124)

    def test_opensandbox_http_adapter_roundtrip_and_errors(self) -> None:
        captured: dict[str, object] = {}

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length", "0"))
                captured["auth"] = self.headers.get("Authorization")
                captured["tenant"] = self.headers.get("X-Opl-Tenant-Uid")
                body = json.loads(self.rfile.read(length).decode("utf-8"))
                if body["code"] == "fail":
                    self.send_response(429)
                    self.end_headers()
                    return
                resp = json.dumps({"ok": True, "exit_code": 0, "stdout": "sandbox-ok", "stderr": "", "duration_ms": 17, "artifacts": []}).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(resp)))
                self.end_headers()
                self.wfile.write(resp)

            def log_message(self, _fmt: str, *_args: object) -> None:
                return

        server = HTTPServer(("127.0.0.1", 0), Handler)
        port = server.server_address[1]
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            adapter = OpenSandboxHTTPAdapter(endpoint_url=f"http://127.0.0.1:{port}", bearer_token="sbx-test-token")
            ok_res = adapter.submit(CodeExecRequest(tenant_uid="usr_" + "b" * 24, code="print(1)"))
            self.assertTrue(ok_res.ok)
            self.assertEqual(ok_res.stdout, "sandbox-ok")
            self.assertEqual(captured["auth"], "Bearer sbx-test-token")

            err_res = adapter.submit(CodeExecRequest(tenant_uid="usr_" + "b" * 24, code="fail"))
            self.assertFalse(err_res.ok)
            self.assertEqual(err_res.exit_code, 429)
        finally:
            server.shutdown()
            server.server_close()


class TestMedicalReviewAndTemplates(unittest.TestCase):
    def test_review_queue_enforces_states_human_role_and_phi_redaction(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            q = MedicalReviewQueue(persistence_root=Path(tmp))
            item = q.create_draft(
                tenant_uid="usr_" + "c" * 24,
                summary="Contact patient@example.test or 13812345678 MRN:ABC-1234",
                disclaimer_ack=True,
            )
            self.assertEqual(item["state"], "draft")
            self.assertNotIn("patient@example.test", item["summary"])
            self.assertNotIn("13812345678", item["summary"])
            self.assertIn("[REDACTED_EMAIL]", item["summary"])

            # Cannot jump directly draft -> accepted.
            with self.assertRaises(InvalidReviewTransitionError):
                q.transition(item["item_id"], to_state="accepted", actor_id="doc-1", actor_role="clinician")

            needs = q.transition(item["item_id"], to_state="needs_review", actor_id="agent")
            self.assertEqual(needs["state"], "needs_review")

            # Cannot accept without authorized human role.
            with self.assertRaises(InvalidReviewTransitionError):
                q.transition(item["item_id"], to_state="accepted", actor_id="bot", actor_role="agent")

            acc = q.transition(item["item_id"], to_state="accepted", actor_id="doc-1", actor_role="clinician", reason="checked")
            self.assertEqual(acc["state"], "accepted")

            redacted = PHIRedactor.redact_record({"patient_name": "Alice", "note": "Bearer secret12345"})
            self.assertEqual(redacted["patient_name"], "[REDACTED]")
            self.assertEqual(redacted["note"], "[REDACTED_TOKEN]")

    def test_template_manifests_align_with_ssot(self) -> None:
        expected_templates = (
            "medical-consult",
            "research-studio",
            "chat-copilot",
            "task-report",
            "headless-api",
        )
        self.assertEqual(SUPPORTED_WEBUI_TEMPLATES, expected_templates)

        valid_isolation_tiers = {"tier_a_shared_process", "tier_b_code_exec"}
        valid_auth_modes = {"public_demo", "invite_code", "email_password", "external_oidc"}

        manifests = {}
        for template_id in SUPPORTED_WEBUI_TEMPLATES:
            manifest = load_template_manifest(template_id)
            manifests[template_id] = manifest
            self.assertEqual(manifest["schema_version"], "opl.serve_template.v1")
            self.assertEqual(manifest["webui_template"], template_id)
            self.assertTrue(manifest["title_zh"].strip())
            self.assertTrue(manifest["title_en"].strip())
            self.assertIn(manifest["default_isolation_tier"], valid_isolation_tiers)
            self.assertTrue(set(manifest["allowed_auth_modes"]).issubset(valid_auth_modes))
            self.assertIn(manifest["default_auth_mode"], manifest["allowed_auth_modes"])
            self.assertIsInstance(manifest["requires_medical_review_gate"], bool)
            self.assertEqual(manifest["persistence_root"], "/var/lib/opl-serve")
            self.assertEqual(manifest["owner_admin_path"], "/_owner_admin")
            self.assertIsInstance(manifest["surfaces"], list)
            self.assertGreaterEqual(len(manifest["surfaces"]), 3)

        med = manifests["medical-consult"]
        self.assertTrue(med["requires_medical_review_gate"])
        self.assertEqual(med["default_isolation_tier"], "tier_a_shared_process")
        self.assertEqual(med["default_auth_mode"], "invite_code")
        self.assertNotIn("public_demo", med["allowed_auth_modes"])
        self.assertEqual(med["phi_redaction_level"], "strict_phi")
        self.assertTrue(med["disclaimer_required"])
        self.assertEqual(tuple(med["required_review_states"]), ALLOWED_REVIEW_STATES)

        res = manifests["research-studio"]
        self.assertFalse(res["requires_medical_review_gate"])
        self.assertEqual(res["default_isolation_tier"], "tier_b_code_exec")
        self.assertEqual(res["default_code_exec_adapter"], "constrained_local")

        chat = manifests["chat-copilot"]
        self.assertFalse(chat["requires_medical_review_gate"])
        self.assertEqual(chat["default_isolation_tier"], "tier_a_shared_process")
        self.assertEqual(chat["default_auth_mode"], "public_demo")
        self.assertEqual(chat["surfaces"], ["multi_turn_chat", "sse_stream", "file_attachment", "session_history"])

        task = manifests["task-report"]
        self.assertFalse(task["requires_medical_review_gate"])
        self.assertEqual(task["default_isolation_tier"], "tier_a_shared_process")
        self.assertEqual(task["default_auth_mode"], "invite_code")
        self.assertEqual(task["surfaces"], ["structured_form", "invocation_status", "report_preview", "artifact_download"])

        headless = manifests["headless-api"]
        self.assertFalse(headless["requires_medical_review_gate"])
        self.assertEqual(headless["default_isolation_tier"], "tier_a_shared_process")
        self.assertEqual(headless["default_auth_mode"], "invite_code")
        self.assertEqual(headless["surfaces"], ["health_probe", "openapi_summary", "authenticated_invoke"])


if __name__ == "__main__":
    unittest.main()
