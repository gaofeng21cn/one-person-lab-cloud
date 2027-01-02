"""C-end tenant authentication, quota enforcement, and /_owner_admin handler.

All state lives strictly in the container-local SQLite WAL database
(default ``/var/lib/opl-serve/auth.db``) and ``/var/lib/opl-serve/tenants/<uid>/``.
This module never reads, writes, or imports platform ``CloudIdentity`` state.
"""

from __future__ import annotations

import base64
from contextlib import contextmanager
from datetime import datetime, timezone
import hashlib
import hmac
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import sqlite3
import threading
from typing import Any, Iterator


DEFAULT_PERSISTENCE_ROOT = Path("/var/lib/opl-serve")
_TENANT_UID_RE = re.compile(r"^usr_[0-9a-f]{16,32}$")
_EMAIL_RE = re.compile(r"^[^@\s]+@[^@\s]+\.[^@\s]+$")
_VALID_MODES = {"public_demo", "invite_code", "email_password", "external_oidc"}


class AuthKitError(Exception):
    """Base error mapped cleanly to HTTP responses."""

    status_code: int = 400
    code: str = "auth_error"

    def __init__(self, message: str, *, status_code: int | None = None, code: str | None = None) -> None:
        super().__init__(message)
        if status_code is not None:
            self.status_code = status_code
        if code is not None:
            self.code = code


class QuotaExceededError(AuthKitError):
    """Raised when a C-end user exceeds daily request, token, or storage quota."""

    def __init__(self, message: str, *, status_code: int = 429, code: str = "quota_exceeded") -> None:
        super().__init__(message, status_code=status_code, code=code)


class TenantPathError(AuthKitError):
    """Raised on unsafe tenant IDs or path traversal / symlink escapes."""

    status_code = 403
    code = "tenant_path_violation"


def _utc_now_iso() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def _utc_day_key() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%d")


def _hash_secret(raw: str, salt: bytes | None = None) -> str:
    eff_salt = salt if salt is not None else secrets.token_bytes(16)
    derived = hashlib.scrypt(raw.encode("utf-8"), salt=eff_salt, n=2**14, r=8, p=1, dklen=32)
    return f"scrypt${base64.b64encode(eff_salt).decode('ascii')}${base64.b64encode(derived).decode('ascii')}"


def _verify_secret(raw: str, stored: str) -> bool:
    parts = stored.split("$")
    if len(parts) != 3 or parts[0] != "scrypt":
        return False
    salt = base64.b64decode(parts[1].encode("ascii"))
    expected = base64.b64decode(parts[2].encode("ascii"))
    derived = hashlib.scrypt(raw.encode("utf-8"), salt=salt, n=2**14, r=8, p=1, dklen=len(expected))
    return hmac.compare_digest(derived, expected)


def _token_digest(token: str) -> str:
    return hashlib.sha256(token.encode("utf-8")).hexdigest()


def generate_pkce_s256_pair() -> tuple[str, str]:
    """Generate an RFC 7636 PKCE verifier and S256 challenge for external_oidc."""
    verifier = base64.urlsafe_b64encode(secrets.token_bytes(32)).rstrip(b"=").decode("ascii")
    challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode("ascii")).digest()).rstrip(b"=").decode("ascii")
    return verifier, challenge


def verify_pkce_s256(verifier: str, expected_challenge: str) -> bool:
    actual = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode("ascii")).digest()).rstrip(b"=").decode("ascii")
    return hmac.compare_digest(actual, expected_challenge)


def _configure_sqlite_wal(conn: sqlite3.Connection) -> None:
    conn.execute("PRAGMA journal_mode=WAL;")
    conn.execute("PRAGMA synchronous=NORMAL;")
    conn.execute("PRAGMA busy_timeout=5000;")
    conn.execute("PRAGMA foreign_keys=ON;")


class ServeAuthKit:
    """Isolated SQLite WAL multi-tenant auth and quota store for one Serve container."""

    def __init__(
        self,
        *,
        persistence_root: Path = DEFAULT_PERSISTENCE_ROOT,
        db_path: Path | None = None,
        auth_mode: str = "invite_code",
        quotas: dict[str, int] | None = None,
    ) -> None:
        if auth_mode not in _VALID_MODES:
            raise ValueError(f"Unsupported auth mode: {auth_mode}")
        self.root = Path(persistence_root).resolve()
        self.db_path = Path(db_path).resolve() if db_path is not None else (self.root / "auth.db")
        self.tenants_dir = self.root / "tenants"
        self.migrations_dir = self.root / "migrations"
        self.auth_mode = auth_mode
        self.quotas = {
            "max_requests_per_day": 50,
            "max_tokens_per_day": 100000,
            "max_storage_mb_per_user": 100,
            "max_concurrent_sessions_per_user": 2,
            "max_upload_mb": 20,
            "retention_days": 90,
            **(quotas or {}),
        }
        self._lock = threading.RLock()
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self.tenants_dir.mkdir(parents=True, exist_ok=True)
        self.migrations_dir.mkdir(parents=True, exist_ok=True)
        self._init_schema()

    @contextmanager
    def _connect(self) -> Iterator[sqlite3.Connection]:
        conn = sqlite3.connect(str(self.db_path), timeout=5.0, isolation_level=None)
        conn.row_factory = sqlite3.Row
        try:
            _configure_sqlite_wal(conn)
            yield conn
        finally:
            conn.close()

    def _init_schema(self) -> None:
        with self._lock, self._connect() as conn:
            conn.executescript(
                """
                CREATE TABLE IF NOT EXISTS users (
                    uid TEXT PRIMARY KEY,
                    auth_mode TEXT NOT NULL,
                    email TEXT UNIQUE,
                    password_hash TEXT,
                    oidc_issuer TEXT,
                    oidc_subject TEXT,
                    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'deleted')),
                    quota_override_json TEXT,
                    created_at TEXT NOT NULL,
                    updated_at TEXT NOT NULL,
                    UNIQUE (oidc_issuer, oidc_subject)
                );
                CREATE TABLE IF NOT EXISTS sessions (
                    token_hash TEXT PRIMARY KEY,
                    uid TEXT NOT NULL,
                    created_at TEXT NOT NULL,
                    expires_at TEXT NOT NULL,
                    revoked INTEGER NOT NULL DEFAULT 0,
                    FOREIGN KEY (uid) REFERENCES users(uid) ON DELETE CASCADE
                );
                CREATE TABLE IF NOT EXISTS invite_codes (
                    code_hash TEXT PRIMARY KEY,
                    label TEXT NOT NULL,
                    max_uses INTEGER NOT NULL CHECK (max_uses >= 1),
                    used_count INTEGER NOT NULL DEFAULT 0,
                    revoked INTEGER NOT NULL DEFAULT 0,
                    created_at TEXT NOT NULL
                );
                CREATE TABLE IF NOT EXISTS daily_usage (
                    uid TEXT NOT NULL,
                    day_utc TEXT NOT NULL,
                    requests_used INTEGER NOT NULL DEFAULT 0,
                    tokens_used INTEGER NOT NULL DEFAULT 0,
                    PRIMARY KEY (uid, day_utc),
                    FOREIGN KEY (uid) REFERENCES users(uid) ON DELETE CASCADE
                );
                CREATE TABLE IF NOT EXISTS schema_meta (
                    key TEXT PRIMARY KEY,
                    value TEXT NOT NULL
                );
                INSERT OR IGNORE INTO schema_meta (key, value) VALUES ('auth_schema_version', '1');
                """
            )

    def create_backup_snapshot(self, label: str) -> Path:
        """Create a consistent SQLite online backup before an image or template upgrade."""
        safe_label = re.sub(r"[^a-zA-Z0-9._-]", "_", label)[:32] or "snapshot"
        dest = self.migrations_dir / f"auth.db.bak-{safe_label}"
        with self._lock, self._connect() as src:
            src.execute("PRAGMA wal_checkpoint(PASSIVE);")
            dst = sqlite3.connect(str(dest))
            try:
                src.backup(dst)
            finally:
                dst.close()
        return dest

    def _new_uid(self) -> str:
        return f"usr_{secrets.token_hex(12)}"

    def ensure_tenant_dir(self, uid: str, subdir: str | None = None) -> Path:
        if not _TENANT_UID_RE.match(uid):
            raise TenantPathError(f"Invalid tenant uid: {uid}")
        base = self.tenants_dir / uid
        if base.is_symlink():
            raise TenantPathError("Tenant directory symlink forbidden")
        base.mkdir(parents=True, exist_ok=True)
        try:
            os.chmod(base, 0o700)
        except OSError:
            pass
        for sub in ("uploads", "artifacts", "tmp"):
            child = base / sub
            if child.is_symlink():
                raise TenantPathError(f"Tenant subdir symlink forbidden: {sub}")
            child.mkdir(exist_ok=True)
        if subdir is None:
            return base.resolve()
        if subdir not in {"uploads", "artifacts", "tmp"}:
            raise TenantPathError(f"Unsupported tenant subdir: {subdir}")
        return (base / subdir).resolve()

    def resolve_tenant_file(self, uid: str, subdir: str, rel_name: str) -> Path:
        root = self.ensure_tenant_dir(uid, subdir)
        if not rel_name or rel_name.startswith("/") or "\\" in rel_name or ".." in Path(rel_name).parts:
            raise TenantPathError("Unsafe relative tenant path")
        target = (root / rel_name)
        if target.exists() and target.is_symlink():
            raise TenantPathError("Symlink target forbidden")
        resolved = target.resolve()
        try:
            resolved.relative_to(root)
        except ValueError as exc:
            raise TenantPathError("Resolved path escaped tenant directory") from exc
        return resolved

    def _effective_quotas_conn(self, conn: sqlite3.Connection, uid: str) -> dict[str, int]:
        row = conn.execute("SELECT quota_override_json FROM users WHERE uid = ?", (uid,)).fetchone()
        if row is None:
            raise AuthKitError("Unknown tenant uid", status_code=404, code="user_not_found")
        merged = dict(self.quotas)
        if row["quota_override_json"]:
            merged.update(json.loads(row["quota_override_json"]))
        return merged

    def _issue_session(self, conn: sqlite3.Connection, uid: str, ttl_seconds: int = 86400) -> str:
        now = datetime.now(timezone.utc)
        now_iso = now.isoformat().replace("+00:00", "Z")
        limits = self._effective_quotas_conn(conn, uid)
        max_sessions = int(limits.get("max_concurrent_sessions_per_user", 0))
        if max_sessions > 0:
            active_count = int(
                conn.execute(
                    "SELECT COUNT(*) AS cnt FROM sessions WHERE uid = ? AND revoked = 0 AND expires_at > ?",
                    (uid, now_iso),
                ).fetchone()["cnt"]
            )
            if active_count >= max_sessions:
                raise QuotaExceededError(
                    "Max concurrent sessions exceeded",
                    status_code=429,
                    code="concurrent_session_limit",
                )
        expires = datetime.fromtimestamp(now.timestamp() + ttl_seconds, tz=timezone.utc)
        raw_token = f"oplsvc_{secrets.token_urlsafe(32)}"
        conn.execute(
            "INSERT INTO sessions (token_hash, uid, created_at, expires_at, revoked) VALUES (?, ?, ?, ?, 0)",
            (_token_digest(raw_token), uid, now_iso, expires.isoformat().replace("+00:00", "Z")),
        )
        return raw_token

    def create_public_demo_session(self) -> tuple[str, str]:
        if self.auth_mode != "public_demo":
            raise AuthKitError("public_demo mode is not enabled", status_code=403, code="auth_mode_disabled")
        now = _utc_now_iso()
        uid = self._new_uid()
        with self._lock, self._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            conn.execute(
                "INSERT INTO users (uid, auth_mode, status, created_at, updated_at) VALUES (?, 'public_demo', 'active', ?, ?)",
                (uid, now, now),
            )
            token = self._issue_session(conn, uid, ttl_seconds=3600 * 6)
            conn.execute("COMMIT")
        self.ensure_tenant_dir(uid)
        return uid, token

    def issue_invite_code(self, *, label: str = "default", max_uses: int = 1) -> str:
        if max_uses < 1:
            raise ValueError("max_uses must be >= 1")
        code = f"inv_{secrets.token_urlsafe(12)}"
        with self._lock, self._connect() as conn:
            conn.execute(
                "INSERT INTO invite_codes (code_hash, label, max_uses, used_count, revoked, created_at) VALUES (?, ?, ?, 0, 0, ?)",
                (_token_digest(code), label[:64], max_uses, _utc_now_iso()),
            )
        return code

    def revoke_invite_code(self, code: str) -> bool:
        with self._lock, self._connect() as conn:
            cur = conn.execute("UPDATE invite_codes SET revoked = 1 WHERE code_hash = ?", (_token_digest(code),))
            return cur.rowcount > 0

    def redeem_invite_code(self, code: str) -> tuple[str, str]:
        now = _utc_now_iso()
        uid = self._new_uid()
        with self._lock, self._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            row = conn.execute(
                "SELECT max_uses, used_count, revoked FROM invite_codes WHERE code_hash = ?",
                (_token_digest(code),),
            ).fetchone()
            if row is None or row["revoked"] or row["used_count"] >= row["max_uses"]:
                conn.execute("ROLLBACK")
                raise AuthKitError("Invalid or exhausted invite code", status_code=403, code="invite_invalid")
            conn.execute("UPDATE invite_codes SET used_count = used_count + 1 WHERE code_hash = ?", (_token_digest(code),))
            conn.execute(
                "INSERT INTO users (uid, auth_mode, status, created_at, updated_at) VALUES (?, 'invite_code', 'active', ?, ?)",
                (uid, now, now),
            )
            token = self._issue_session(conn, uid)
            conn.execute("COMMIT")
        self.ensure_tenant_dir(uid)
        return uid, token

    def register_email_password(self, email: str, password: str) -> tuple[str, str]:
        norm_email = email.strip().lower()
        if not _EMAIL_RE.match(norm_email) or len(password) < 8:
            raise AuthKitError("Valid email and password (>= 8 chars) required", status_code=400, code="invalid_credentials")
        now = _utc_now_iso()
        uid = self._new_uid()
        pw_hash = _hash_secret(password)
        with self._lock, self._connect() as conn:
            try:
                conn.execute("BEGIN IMMEDIATE")
                conn.execute(
                    "INSERT INTO users (uid, auth_mode, email, password_hash, status, created_at, updated_at) VALUES (?, 'email_password', ?, ?, 'active', ?, ?)",
                    (uid, norm_email, pw_hash, now, now),
                )
                token = self._issue_session(conn, uid)
                conn.execute("COMMIT")
            except sqlite3.IntegrityError as exc:
                conn.execute("ROLLBACK")
                raise AuthKitError("Email already registered", status_code=409, code="email_exists") from exc
        self.ensure_tenant_dir(uid)
        return uid, token

    def login_email_password(self, email: str, password: str) -> tuple[str, str]:
        norm_email = email.strip().lower()
        with self._lock, self._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            row = conn.execute(
                "SELECT uid, password_hash, status FROM users WHERE email = ?",
                (norm_email,),
            ).fetchone()
            if row is None or row["status"] != "active" or not row["password_hash"] or not _verify_secret(password, row["password_hash"]):
                conn.execute("ROLLBACK")
                raise AuthKitError("Invalid email or password", status_code=401, code="unauthorized")
            try:
                token = self._issue_session(conn, row["uid"])
                conn.execute("COMMIT")
            except Exception:
                conn.execute("ROLLBACK")
                raise
            return row["uid"], token

    def upsert_oidc_user(self, issuer: str, subject: str) -> tuple[str, str]:
        if not issuer.startswith("https://") or not subject.strip():
            raise AuthKitError("HTTPS OIDC issuer and subject required", status_code=400, code="invalid_oidc_subject")
        now = _utc_now_iso()
        with self._lock, self._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            row = conn.execute(
                "SELECT uid, status FROM users WHERE oidc_issuer = ? AND oidc_subject = ?",
                (issuer, subject),
            ).fetchone()
            if row is not None:
                if row["status"] != "active":
                    conn.execute("ROLLBACK")
                    raise AuthKitError("User is suspended", status_code=403, code="user_suspended")
                uid = row["uid"]
            else:
                uid = self._new_uid()
                conn.execute(
                    "INSERT INTO users (uid, auth_mode, oidc_issuer, oidc_subject, status, created_at, updated_at) VALUES (?, 'external_oidc', ?, ?, 'active', ?, ?)",
                    (uid, issuer, subject, now, now),
                )
            try:
                token = self._issue_session(conn, uid)
                conn.execute("COMMIT")
            except Exception:
                conn.execute("ROLLBACK")
                raise
        self.ensure_tenant_dir(uid)
        return uid, token

    def verify_session(self, token: str) -> str:
        if not token or not token.startswith("oplsvc_"):
            raise AuthKitError("Missing or malformed session token", status_code=401, code="unauthorized")
        with self._lock, self._connect() as conn:
            row = conn.execute(
                """
                SELECT s.uid, s.expires_at, s.revoked, u.status
                FROM sessions s JOIN users u ON u.uid = s.uid
                WHERE s.token_hash = ?
                """,
                (_token_digest(token),),
            ).fetchone()
            if row is None or row["revoked"] or row["status"] != "active":
                raise AuthKitError("Invalid or revoked session", status_code=401, code="unauthorized")
            if row["expires_at"] <= _utc_now_iso():
                raise AuthKitError("Session expired", status_code=401, code="session_expired")
            return str(row["uid"])

    def effective_quotas(self, uid: str) -> dict[str, int]:
        with self._lock, self._connect() as conn:
            return self._effective_quotas_conn(conn, uid)

    def check_and_consume_quota(self, uid: str, *, requests: int = 1, tokens: int = 0, day_utc: str | None = None) -> dict[str, int]:
        """Atomically enforce and charge daily request and token quotas."""
        day = day_utc or _utc_day_key()
        limits = self.effective_quotas(uid)
        max_req = int(limits["max_requests_per_day"])
        max_tok = int(limits["max_tokens_per_day"])
        with self._lock, self._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            row = conn.execute(
                "SELECT requests_used, tokens_used FROM daily_usage WHERE uid = ? AND day_utc = ?",
                (uid, day),
            ).fetchone()
            cur_req = int(row["requests_used"]) if row else 0
            cur_tok = int(row["tokens_used"]) if row else 0
            next_req = cur_req + max(0, requests)
            next_tok = cur_tok + max(0, tokens)
            if max_req > 0 and next_req > max_req:
                conn.execute("ROLLBACK")
                raise QuotaExceededError("Daily request quota exceeded", status_code=429, code="request_quota_exceeded")
            if max_tok > 0 and next_tok > max_tok:
                conn.execute("ROLLBACK")
                raise QuotaExceededError("Daily token quota exceeded", status_code=429, code="token_quota_exceeded")
            conn.execute(
                """
                INSERT INTO daily_usage (uid, day_utc, requests_used, tokens_used)
                VALUES (?, ?, ?, ?)
                ON CONFLICT (uid, day_utc) DO UPDATE SET
                    requests_used = excluded.requests_used,
                    tokens_used = excluded.tokens_used
                """,
                (uid, day, next_req, next_tok),
            )
            conn.execute("COMMIT")
            return {"requests_used": next_req, "tokens_used": next_tok}

    def tenant_storage_bytes(self, uid: str) -> int:
        root = self.ensure_tenant_dir(uid)
        total = 0
        for dirpath, _dirnames, filenames in os.walk(root, followlinks=False):
            for fname in filenames:
                fp = Path(dirpath) / fname
                if not fp.is_symlink():
                    total += fp.stat().st_size
        return total

    def write_tenant_file(self, uid: str, subdir: str, rel_name: str, data: bytes) -> Path:
        limits = self.effective_quotas(uid)
        max_upload = int(limits["max_upload_mb"]) * 1024 * 1024
        if len(data) > max_upload:
            raise QuotaExceededError("Upload exceeds max_upload_mb", status_code=413, code="upload_too_large")
        used = self.tenant_storage_bytes(uid)
        max_storage = int(limits["max_storage_mb_per_user"]) * 1024 * 1024
        if used + len(data) > max_storage:
            raise QuotaExceededError("User storage quota exceeded", status_code=413, code="storage_quota_exceeded")
        target = self.resolve_tenant_file(uid, subdir, rel_name)
        target.parent.mkdir(parents=True, exist_ok=True)
        tmp = target.with_name(f".{target.name}.tmp-{secrets.token_hex(4)}")
        with open(tmp, "wb") as fh:
            fh.write(data)
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp, target)
        return target

    def list_users(self) -> list[dict[str, Any]]:
        with self._lock, self._connect() as conn:
            rows = conn.execute(
                "SELECT uid, auth_mode, email, status, quota_override_json, created_at, updated_at FROM users ORDER BY created_at DESC"
            ).fetchall()
            return [
                {
                    "uid": r["uid"],
                    "auth_mode": r["auth_mode"],
                    "email": r["email"],
                    "status": r["status"],
                    "quota_override": json.loads(r["quota_override_json"]) if r["quota_override_json"] else None,
                    "created_at": r["created_at"],
                }
                for r in rows
            ]

    def set_user_status(self, uid: str, status: str) -> bool:
        if status not in {"active", "suspended", "deleted"}:
            raise ValueError(f"Invalid status: {status}")
        with self._lock, self._connect() as conn:
            cur = conn.execute(
                "UPDATE users SET status = ?, updated_at = ? WHERE uid = ?",
                (status, _utc_now_iso(), uid),
            )
            if status != "active":
                conn.execute("UPDATE sessions SET revoked = 1 WHERE uid = ?", (uid,))
            return cur.rowcount > 0

    def delete_tenant_data(self, uid: str) -> None:
        if not _TENANT_UID_RE.match(uid):
            raise TenantPathError(f"Invalid tenant uid: {uid}")
        target = self.tenants_dir / uid
        if target.exists() and not target.is_symlink():
            shutil.rmtree(target)
        self.set_user_status(uid, "deleted")

    def usage_summary(self, day_utc: str | None = None) -> dict[str, Any]:
        day = day_utc or _utc_day_key()
        with self._lock, self._connect() as conn:
            row = conn.execute(
                "SELECT COUNT(*) AS active_users, COALESCE(SUM(requests_used), 0) AS requests, COALESCE(SUM(tokens_used), 0) AS tokens FROM daily_usage WHERE day_utc = ?",
                (day,),
            ).fetchone()
            return {
                "day_utc": day,
                "active_users": int(row["active_users"]),
                "requests_used": int(row["requests"]),
                "tokens_used": int(row["tokens"]),
            }


class ServeOwnerAdminHandler:
    """Route dispatcher for ``/_owner_admin/*`` isolated from C-end sessions."""

    def __init__(self, auth_kit: ServeAuthKit, *, owner_admin_token: str, prefix: str = "/_owner_admin") -> None:
        if not owner_admin_token or len(owner_admin_token) < 16:
            raise ValueError("owner_admin_token must be at least 16 characters")
        self.auth_kit = auth_kit
        self._owner_admin_token = owner_admin_token
        self.prefix = prefix.rstrip("/")

    def _authorize(self, headers: dict[str, str]) -> bool:
        norm = {k.lower(): v for k, v in headers.items()}
        provided = norm.get("x-opl-owner-admin-token", "")
        if not provided:
            return False
        return hmac.compare_digest(provided.encode("utf-8"), self._owner_admin_token.encode("utf-8"))

    def handle(self, method: str, path: str, headers: dict[str, str], body: dict[str, Any] | None = None) -> tuple[int, dict[str, Any]]:
        if not self._authorize(headers):
            return 401, {"error": "owner_admin_unauthorized"}
        rel = path[len(self.prefix):] if path.startswith(self.prefix) else path
        payload = body or {}
        if method == "GET" and rel in ("", "/", "/users"):
            return 200, {"users": self.auth_kit.list_users()}
        if method == "GET" and rel == "/usage":
            return 200, self.auth_kit.usage_summary(payload.get("day_utc"))
        if method == "POST" and rel == "/invites":
            code = self.auth_kit.issue_invite_code(
                label=str(payload.get("label") or "default"),
                max_uses=int(payload.get("max_uses") or 1),
            )
            return 201, {"invite_code": code}
        if method == "POST" and rel == "/invites/revoke":
            ok = self.auth_kit.revoke_invite_code(str(payload.get("invite_code") or ""))
            return (200 if ok else 404), {"revoked": ok}
        if method == "POST" and rel == "/users/status":
            ok = self.auth_kit.set_user_status(str(payload.get("uid") or ""), str(payload.get("status") or ""))
            return (200 if ok else 404), {"updated": ok}
        return 404, {"error": "owner_admin_route_not_found"}
