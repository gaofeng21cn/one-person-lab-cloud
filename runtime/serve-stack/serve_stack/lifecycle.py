"""SQLite WAL checkpoint and archive-restore integrity verification for OPL Serve."""

from __future__ import annotations

from dataclasses import asdict, dataclass
from datetime import datetime, timezone
import hashlib
from pathlib import Path
import sqlite3
from typing import Any


ARCHIVE_CHECKPOINT_SCHEMA_V1 = "opl.serve_archive_checkpoint.v1"
DEFAULT_ARCHIVE_DBS: tuple[str, ...] = ("auth.db", "service.db")


class LifecycleCheckpointError(Exception):
    """Base error raised when a database cannot be safely archived or restored."""


class CheckpointBusyError(LifecycleCheckpointError):
    """Raised when an active SQLite writer prevents a full TRUNCATE checkpoint."""


class RestoreVerificationError(LifecycleCheckpointError):
    """Raised when restored databases diverge from the pre-archive checkpoint manifest."""


@dataclass(frozen=True)
class CheckpointReport:
    name: str
    path: str
    journal_mode: str
    busy: int
    log_frames: int
    checkpointed_frames: int
    wal_size_bytes: int
    size_bytes: int
    sha256: str
    integrity: str
    table_counts: dict[str, int]


def _sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(65536), b""):
            h.update(chunk)
    return "sha256:" + h.hexdigest()


def _table_counts(conn: sqlite3.Connection) -> dict[str, int]:
    rows = conn.execute(
        "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name"
    ).fetchall()
    counts: dict[str, int] = {}
    for (name,) in rows:
        quoted = '"' + str(name).replace('"', '""') + '"'
        counts[str(name)] = int(conn.execute(f"SELECT COUNT(*) FROM {quoted}").fetchone()[0])
    return counts


def checkpoint_sqlite_wal(db_path: Path, *, busy_timeout_ms: int = 5000) -> CheckpointReport:
    """Run PRAGMA wal_checkpoint(TRUNCATE) and verify zero uncheckpointed WAL loss."""
    target = Path(db_path).resolve()
    if not target.is_file():
        raise LifecycleCheckpointError(f"SQLite database missing: {target}")

    timeout_s = max(1.0, busy_timeout_ms / 1000.0)
    conn = sqlite3.connect(str(target), timeout=timeout_s, isolation_level=None)
    try:
        conn.execute(f"PRAGMA busy_timeout={int(busy_timeout_ms)};")
        conn.execute("PRAGMA foreign_keys=ON;")
        journal_mode = str(conn.execute("PRAGMA journal_mode;").fetchone()[0]).lower()
        busy, log_frames, checkpointed = conn.execute("PRAGMA wal_checkpoint(TRUNCATE);").fetchone()
        if int(busy) != 0:
            raise CheckpointBusyError(
                f"WAL checkpoint blocked on {target.name}: busy={busy} log={log_frames} checkpointed={checkpointed}"
            )
        integrity = str(conn.execute("PRAGMA integrity_check;").fetchone()[0])
        if integrity != "ok":
            raise LifecycleCheckpointError(f"SQLite integrity check failed for {target.name}: {integrity}")
        counts = _table_counts(conn)
    finally:
        conn.close()

    wal_path = Path(f"{target}-wal")
    wal_size = wal_path.stat().st_size if wal_path.exists() else 0
    if wal_size != 0:
        raise CheckpointBusyError(
            f"WAL file {wal_path.name} is not truncated after checkpoint (size={wal_size})"
        )

    stat = target.stat()
    return CheckpointReport(
        name=target.name,
        path=str(target),
        journal_mode=journal_mode,
        busy=int(busy),
        log_frames=int(log_frames),
        checkpointed_frames=int(checkpointed),
        wal_size_bytes=wal_size,
        size_bytes=stat.st_size,
        sha256=_sha256_file(target),
        integrity=integrity,
        table_counts=counts,
    )


def checkpoint_before_archive(
    persistence_root: Path,
    *,
    db_names: tuple[str, ...] = DEFAULT_ARCHIVE_DBS,
    require_existing: bool = True,
    busy_timeout_ms: int = 5000,
) -> dict[str, Any]:
    """Checkpoint auth.db and service.db before cold archive packaging."""
    root = Path(persistence_root).resolve()
    databases: dict[str, dict[str, Any]] = {}
    for name in db_names:
        if "/" in name or "\\" in name or ".." in name:
            raise LifecycleCheckpointError(f"Unsafe database name: {name}")
        db_path = root / name
        if not db_path.exists():
            if require_existing:
                raise LifecycleCheckpointError(f"Required database missing before archive: {name}")
            continue
        report = checkpoint_sqlite_wal(db_path, busy_timeout_ms=busy_timeout_ms)
        databases[name] = asdict(report)

    return {
        "schema_version": ARCHIVE_CHECKPOINT_SCHEMA_V1,
        "created_at": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
        "persistence_root": str(root),
        "databases": databases,
    }


def verify_restored_databases(persistence_root: Path, manifest: dict[str, Any]) -> dict[str, dict[str, Any]]:
    """Verify restored SQLite databases match the pre-archive checkpoint manifest with zero data loss."""
    if manifest.get("schema_version") != ARCHIVE_CHECKPOINT_SCHEMA_V1:
        raise RestoreVerificationError("Unsupported archive checkpoint manifest schema")
    root = Path(persistence_root).resolve()
    expected_dbs = manifest.get("databases")
    if not isinstance(expected_dbs, dict) or not expected_dbs:
        raise RestoreVerificationError("Archive checkpoint manifest contains no databases")

    verified: dict[str, dict[str, Any]] = {}
    for name, expected in expected_dbs.items():
        if "/" in name or "\\" in name or ".." in name:
            raise RestoreVerificationError(f"Unsafe database name in manifest: {name}")
        db_path = root / name
        if not db_path.is_file():
            raise RestoreVerificationError(f"Restored database missing: {name}")
        actual_sha = _sha256_file(db_path)
        if actual_sha != expected.get("sha256"):
            raise RestoreVerificationError(
                f"SHA-256 mismatch after restore for {name}: expected={expected.get('sha256')} actual={actual_sha}"
            )
        conn = sqlite3.connect(str(db_path), timeout=5.0)
        try:
            integrity = str(conn.execute("PRAGMA integrity_check;").fetchone()[0])
            if integrity != "ok":
                raise RestoreVerificationError(f"Restored integrity check failed for {name}: {integrity}")
            actual_counts = _table_counts(conn)
        finally:
            conn.close()
        if actual_counts != expected.get("table_counts"):
            raise RestoreVerificationError(
                f"Row count mismatch after restore for {name}: expected={expected.get('table_counts')} actual={actual_counts}"
            )
        verified[name] = {"sha256": actual_sha, "integrity": integrity, "table_counts": actual_counts}
    return verified
