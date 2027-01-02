"""MAP human-review queue (draft -> needs_review -> accepted) and PHI log redactor."""

from __future__ import annotations

from contextlib import contextmanager
from datetime import datetime, timezone
from pathlib import Path
import re
import secrets
import sqlite3
import threading
from typing import Any, Iterator

from .auth_kit import DEFAULT_PERSISTENCE_ROOT, _configure_sqlite_wal


ALLOWED_REVIEW_STATES = (
    "draft",
    "needs_review",
    "accepted",
    "rejected",
    "unsafe",
    "unknown",
    "superseded",
)

_ALLOWED_TRANSITIONS: dict[str, set[str]] = {
    "draft": {"needs_review", "unsafe", "unknown"},
    "needs_review": {"accepted", "rejected", "unsafe", "unknown", "superseded"},
    "accepted": {"superseded"},
    "rejected": {"superseded", "draft"},
    "unsafe": {"superseded"},
    "unknown": {"needs_review", "rejected", "unsafe"},
    "superseded": set(),
}

_PHI_PATTERNS = (
    (re.compile(r"\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b"), "[REDACTED_EMAIL]"),
    (re.compile(r"\b1[3-9]\d{9}\b"), "[REDACTED_PHONE]"),
    (re.compile(r"\b\d{3}[-.\s]\d{3}[-.\s]\d{4}\b"), "[REDACTED_PHONE]"),
    (re.compile(r"\b\d{17}[\dXx]\b"), "[REDACTED_CN_ID]"),
    (re.compile(r"\b\d{3}-\d{2}-\d{4}\b"), "[REDACTED_SSN]"),
    (re.compile(r"\b(?:MRN|PID|PATIENT_ID)[:=\s-]*[A-Za-z0-9-]{4,}\b", re.IGNORECASE), "[REDACTED_MRN]"),
    (re.compile(r"\b(?:sk-[A-Za-z0-9_-]{12,}|Bearer\s+[A-Za-z0-9._-]+)\b", re.IGNORECASE), "[REDACTED_TOKEN]"),
)
_PHI_SENSITIVE_KEYS = {
    "patient_name",
    "patient_id",
    "mrn",
    "national_id",
    "id_number",
    "ssn",
    "phone",
    "email",
    "address",
    "dob",
    "birth_date",
    "diagnosis_raw",
    "prompt_raw",
}


class InvalidReviewTransitionError(ValueError):
    """Raised on illegal state jumps or missing human reviewer approval."""


class PHIRedactor:
    """Scrubs PHI patterns and sensitive fields from structured log payloads."""

    @staticmethod
    def redact_text(text: str) -> str:
        out = text
        for pat, replacement in _PHI_PATTERNS:
            out = pat.sub(replacement, out)
        return out

    @classmethod
    def redact_record(cls, obj: Any) -> Any:
        if isinstance(obj, str):
            return cls.redact_text(obj)
        if isinstance(obj, dict):
            cleaned: dict[str, Any] = {}
            for k, v in obj.items():
                if str(k).lower() in _PHI_SENSITIVE_KEYS:
                    cleaned[k] = "[REDACTED]"
                else:
                    cleaned[k] = cls.redact_record(v)
            return cleaned
        if isinstance(obj, list):
            return [cls.redact_record(item) for item in obj]
        return obj


def _utc_now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


class MedicalReviewQueue:
    """SQLite WAL review queue enforcing MAP states inside ``service.db``."""

    def __init__(
        self,
        *,
        persistence_root: Path = DEFAULT_PERSISTENCE_ROOT,
        db_path: Path | None = None,
    ) -> None:
        self.root = Path(persistence_root).resolve()
        self.db_path = Path(db_path).resolve() if db_path is not None else (self.root / "service.db")
        self._lock = threading.RLock()
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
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
        states_sql = ",".join(f"'{s}'" for s in ALLOWED_REVIEW_STATES)
        with self._lock, self._connect() as conn:
            conn.executescript(
                f"""
                CREATE TABLE IF NOT EXISTS review_items (
                    item_id TEXT PRIMARY KEY,
                    tenant_uid TEXT NOT NULL,
                    summary TEXT NOT NULL,
                    state TEXT NOT NULL CHECK (state IN ({states_sql})),
                    reviewer_id TEXT,
                    reviewer_role TEXT,
                    decision_reason TEXT,
                    disclaimer_ack INTEGER NOT NULL DEFAULT 0,
                    created_at TEXT NOT NULL,
                    updated_at TEXT NOT NULL
                );
                CREATE TABLE IF NOT EXISTS review_events (
                    event_id INTEGER PRIMARY KEY AUTOINCREMENT,
                    item_id TEXT NOT NULL,
                    from_state TEXT,
                    to_state TEXT NOT NULL,
                    actor_id TEXT NOT NULL,
                    reason TEXT,
                    created_at TEXT NOT NULL,
                    FOREIGN KEY (item_id) REFERENCES review_items(item_id) ON DELETE CASCADE
                );
                """
            )

    def create_draft(self, *, tenant_uid: str, summary: str, disclaimer_ack: bool = False) -> dict[str, Any]:
        item_id = f"rev_{secrets.token_hex(8)}"
        now = _utc_now()
        safe_summary = PHIRedactor.redact_text(summary)
        with self._lock, self._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            conn.execute(
                """
                INSERT INTO review_items (item_id, tenant_uid, summary, state, disclaimer_ack, created_at, updated_at)
                VALUES (?, ?, ?, 'draft', ?, ?, ?)
                """,
                (item_id, tenant_uid, safe_summary, 1 if disclaimer_ack else 0, now, now),
            )
            conn.execute(
                "INSERT INTO review_events (item_id, from_state, to_state, actor_id, reason, created_at) VALUES (?, NULL, 'draft', ?, 'created', ?)",
                (item_id, tenant_uid, now),
            )
            conn.execute("COMMIT")
        return self.get_item(item_id)

    def transition(
        self,
        item_id: str,
        *,
        to_state: str,
        actor_id: str,
        actor_role: str | None = None,
        reason: str = "",
    ) -> dict[str, Any]:
        if to_state not in ALLOWED_REVIEW_STATES:
            raise InvalidReviewTransitionError(f"Unsupported review state: {to_state}")
        with self._lock, self._connect() as conn:
            conn.execute("BEGIN IMMEDIATE")
            row = conn.execute("SELECT state, disclaimer_ack FROM review_items WHERE item_id = ?", (item_id,)).fetchone()
            if row is None:
                conn.execute("ROLLBACK")
                raise KeyError(f"Unknown review item: {item_id}")
            cur = str(row["state"])
            if to_state not in _ALLOWED_TRANSITIONS[cur]:
                conn.execute("ROLLBACK")
                raise InvalidReviewTransitionError(f"Illegal transition {cur} -> {to_state}")
            if to_state == "accepted":
                if not actor_role or actor_role not in {"clinician", "authorized_reviewer", "owner"}:
                    conn.execute("ROLLBACK")
                    raise InvalidReviewTransitionError("Accepted state requires an authorized human reviewer role")
                if not row["disclaimer_ack"]:
                    conn.execute("ROLLBACK")
                    raise InvalidReviewTransitionError("Accepted state requires disclaimer acknowledgment")
            now = _utc_now()
            safe_reason = PHIRedactor.redact_text(reason)
            conn.execute(
                """
                UPDATE review_items
                SET state = ?, reviewer_id = ?, reviewer_role = ?, decision_reason = ?, updated_at = ?
                WHERE item_id = ?
                """,
                (to_state, actor_id, actor_role, safe_reason, now, item_id),
            )
            conn.execute(
                "INSERT INTO review_events (item_id, from_state, to_state, actor_id, reason, created_at) VALUES (?, ?, ?, ?, ?, ?)",
                (item_id, cur, to_state, actor_id, safe_reason, now),
            )
            conn.execute("COMMIT")
        return self.get_item(item_id)

    def get_item(self, item_id: str) -> dict[str, Any]:
        with self._lock, self._connect() as conn:
            row = conn.execute("SELECT * FROM review_items WHERE item_id = ?", (item_id,)).fetchone()
            if row is None:
                raise KeyError(f"Unknown review item: {item_id}")
            return dict(row)
