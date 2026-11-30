-- BEGIN DATABASE opl_fabric
BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_fabric' THEN RAISE EXCEPTION 'Wrong database: expected opl_fabric, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_fabric_owner;

DO $$
DECLARE
  old_check record;
BEGIN
  FOR old_check IN
    SELECT c.conrelid::regclass AS relation, c.conname
    FROM pg_constraint c
    JOIN pg_attribute a ON a.attrelid = c.conrelid AND c.conkey = ARRAY[a.attnum]
    WHERE c.contype = 'c'
      AND (c.conrelid, a.attname) IN (
        ('fabric.resources'::regclass, 'billing_mode'),
        ('fabric.resource_actions'::regclass, 'action')
      )
  LOOP
    EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', old_check.relation, old_check.conname);
  END LOOP;
END $$;

ALTER TABLE fabric.resource_sets
  ADD COLUMN fabric_target_id text,
  ADD COLUMN stopped_at timestamptz,
  ADD COLUMN hot_retention_deadline timestamptz,
  ADD COLUMN archived_at timestamptz,
  ADD COLUMN cold_retention_deadline timestamptz,
  ADD COLUMN archive_object_key text,
  ADD COLUMN archive_sha256 text,
  ADD COLUMN archive_size_bytes bigint,
  ADD COLUMN archive_confirmed_at timestamptz;

ALTER TABLE fabric.resources
  ADD CONSTRAINT resources_billing_mode_check
    CHECK (billing_mode IN ('PREPAID_MONTHLY','LOCAL_NO_CHARGE','SERVERLESS_CEILING'));

ALTER TABLE fabric.resource_actions
  ADD CONSTRAINT resource_actions_action_check CHECK (
    action IN ('allocate','attach','detach','resize','renew','suspend','resume','delete','inject_secret','prepare_resize','stop','start','archive','restore')
  );

COMMIT;
-- END DATABASE opl_fabric
