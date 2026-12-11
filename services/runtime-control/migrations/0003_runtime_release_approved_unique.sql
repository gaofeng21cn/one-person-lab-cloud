BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_runtime_control' THEN RAISE EXCEPTION 'Wrong database: expected opl_runtime_control, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_runtime_control_owner;

ALTER TABLE runtime_control.runtime_releases
  DROP CONSTRAINT IF EXISTS runtime_releases_name_version_label_key;

CREATE UNIQUE INDEX IF NOT EXISTS runtime_releases_approved_name_version_uidx
  ON runtime_control.runtime_releases (name, version_label)
  WHERE status = 'approved';

COMMIT;
