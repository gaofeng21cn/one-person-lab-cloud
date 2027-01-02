"""Upgrade and template-switch zero-data-loss test for /var/lib/opl-serve persistence."""

from __future__ import annotations

from pathlib import Path
import sqlite3
import sys
import tempfile
import unittest

PKG_ROOT = Path(__file__).resolve().parents[1]
if str(PKG_ROOT) not in sys.path:
    sys.path.insert(0, str(PKG_ROOT))

from serve_stack import MedicalReviewQueue, ServeAuthKit  # noqa: E402


class TestTemplateSwitchZeroDataLoss(unittest.TestCase):
    def test_chat_copilot_to_task_report_preserves_dbs_and_tenants_with_bak(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            volume_root = Path(tmp)

            # Boot as chat-copilot (public_demo) and seed auth.db, service.db, and tenants/<uid>/.
            chat_kit = ServeAuthKit(persistence_root=volume_root, auth_mode="public_demo")
            uid, session_tok = chat_kit.create_public_demo_session()
            chat_kit.write_tenant_file(uid, "uploads", "notes.txt", b"chat-copilot-data")
            chat_kit.write_tenant_file(uid, "artifacts", "summary.md", b"# Initial Summary\n")

            queue = MedicalReviewQueue(persistence_root=volume_root)
            item = queue.create_draft(tenant_uid=uid, summary="Saved record across switch", disclaimer_ack=True)

            # Verify required stores exist before upgrade.
            self.assertTrue((volume_root / "auth.db").is_file())
            self.assertTrue((volume_root / "service.db").is_file())
            self.assertTrue((volume_root / "tenants" / uid).is_dir())

            # Create pre-upgrade backups (auth.db.bak-* and service.db.bak-*).
            auth_bak = chat_kit.create_backup_snapshot("chat-copilot-to-task-report")
            svc_bak = volume_root / "migrations" / "service.db.bak-chat-copilot-to-task-report"
            with sqlite3.connect(str(volume_root / "service.db")) as src, sqlite3.connect(str(svc_bak)) as dst:
                src.backup(dst)

            self.assertTrue(auth_bak.is_file())
            self.assertIn(".bak-", auth_bak.name)
            self.assertTrue(svc_bak.is_file())
            self.assertIn(".bak-", svc_bak.name)

            # Reopen the exact same persistent volume under task-report (invite_code).
            report_kit = ServeAuthKit(persistence_root=volume_root, auth_mode="invite_code")
            self.assertEqual(report_kit.verify_session(session_tok), uid)
            self.assertEqual(report_kit.resolve_tenant_file(uid, "uploads", "notes.txt").read_bytes(), b"chat-copilot-data")
            self.assertEqual(report_kit.resolve_tenant_file(uid, "artifacts", "summary.md").read_bytes(), b"# Initial Summary\n")

            reopened_queue = MedicalReviewQueue(persistence_root=volume_root)
            loaded = reopened_queue.get_item(item["item_id"])
            self.assertEqual(loaded["tenant_uid"], uid)
            self.assertEqual(loaded["summary"], "Saved record across switch")

            # Backup artifacts remain intact on the volume after template switch.
            baks = list((volume_root / "migrations").glob("*.bak-*"))
            self.assertGreaterEqual(len(baks), 2)


if __name__ == "__main__":
    unittest.main()
