"""Unit tests for SQLite WAL checkpoint and zero-loss archive/restore lifecycle."""

from __future__ import annotations

from pathlib import Path
import shutil
import sqlite3
import sys
import tempfile
import unittest

PKG_ROOT = Path(__file__).resolve().parents[1]
if str(PKG_ROOT) not in sys.path:
    sys.path.insert(0, str(PKG_ROOT))

from serve_stack.auth_kit import ServeAuthKit  # noqa: E402
from serve_stack.lifecycle import (  # noqa: E402
    ARCHIVE_CHECKPOINT_SCHEMA_V1,
    CheckpointBusyError,
    RestoreVerificationError,
    checkpoint_before_archive,
    verify_restored_databases,
)


def _create_service_db(path: Path) -> None:
    conn = sqlite3.connect(str(path), isolation_level=None)
    try:
        conn.execute("PRAGMA journal_mode=WAL;")
        conn.execute("PRAGMA synchronous=NORMAL;")
        conn.execute("PRAGMA busy_timeout=5000;")
        conn.execute("CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, role TEXT NOT NULL, content TEXT NOT NULL);")
        conn.execute("BEGIN IMMEDIATE;")
        for i in range(5):
            conn.execute("INSERT INTO messages (role, content) VALUES (?, ?);", ("user", f"msg-{i}"))
        conn.execute("COMMIT;")
    finally:
        conn.close()


class TestLifecycleCheckpoint(unittest.TestCase):
    def test_checkpoint_archive_restore_zero_wal_loss(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            live = base / "live"
            archive = base / "archive"
            restored = base / "restored"
            live.mkdir()
            archive.mkdir()
            restored.mkdir()

            kit = ServeAuthKit(persistence_root=live, auth_mode="invite_code")
            inv = kit.issue_invite_code(label="cohort", max_uses=2)
            uid, token = kit.redeem_invite_code(inv)
            kit.write_tenant_file(uid, "uploads", "sample.txt", b"hello-wal")
            _create_service_db(live / "service.db")

            # Confirm writes survive even when only base .db files (no -wal/-shm) are copied into cold archive.
            manifest = checkpoint_before_archive(live)
            self.assertEqual(manifest["schema_version"], ARCHIVE_CHECKPOINT_SCHEMA_V1)
            for db_name in ("auth.db", "service.db"):
                entry = manifest["databases"][db_name]
                self.assertEqual(entry["journal_mode"], "wal")
                self.assertEqual(entry["busy"], 0)
                self.assertEqual(entry["wal_size_bytes"], 0)
                self.assertEqual(entry["integrity"], "ok")
                shutil.copy2(live / db_name, archive / db_name)
                shutil.copy2(archive / db_name, restored / db_name)

            # Verify restored databases match exact SHA-256 and table row counts.
            verified = verify_restored_databases(restored, manifest)
            self.assertEqual(verified["service.db"]["table_counts"]["messages"], 5)
            self.assertEqual(verified["auth.db"]["table_counts"]["users"], 1)

            # Verify restored auth.db still authenticates the original C-end session token.
            restored_kit = ServeAuthKit(persistence_root=restored, auth_mode="invite_code")
            self.assertEqual(restored_kit.verify_session(token), uid)

    def test_checkpoint_fails_closed_when_writer_holds_lock(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            _create_service_db(root / "service.db")
            ServeAuthKit(persistence_root=root, auth_mode="invite_code")

            # Hold an active read snapshot so TRUNCATE cannot zero out WAL frames.
            reader = sqlite3.connect(str(root / "service.db"), isolation_level=None)
            writer = sqlite3.connect(str(root / "service.db"), isolation_level=None)
            try:
                reader.execute("BEGIN;")
                reader.execute("SELECT COUNT(*) FROM messages;").fetchone()
                writer.execute("INSERT INTO messages (role, content) VALUES ('assistant', 'inflight');")
                with self.assertRaises(CheckpointBusyError):
                    checkpoint_before_archive(root, busy_timeout_ms=200)
            finally:
                reader.execute("ROLLBACK;")
                reader.close()
                writer.close()

    def test_restore_verification_detects_missing_row_or_corruption(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            ServeAuthKit(persistence_root=root, auth_mode="invite_code")
            _create_service_db(root / "service.db")
            manifest = checkpoint_before_archive(root)

            conn = sqlite3.connect(str(root / "service.db"))
            conn.execute("DELETE FROM messages WHERE id = 1;")
            conn.commit()
            conn.close()

            with self.assertRaises(RestoreVerificationError):
                verify_restored_databases(root, manifest)


if __name__ == "__main__":
    unittest.main()
