-- BEGIN DATABASE opl_fabric
BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_fabric' THEN RAISE EXCEPTION 'Wrong database: expected opl_fabric, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_fabric_owner;

-- SuspendResources and ResumeResources mark an accepted resource set as
-- suspended or active again without mutating Serve workload pointers or
-- recycling prepaid infrastructure.
ALTER TABLE fabric.resource_sets
  ADD COLUMN IF NOT EXISTS suspended_at timestamptz,
  ADD COLUMN IF NOT EXISTS suspend_operation_id text NOT NULL DEFAULT '';

ALTER TABLE fabric.resources
  ADD COLUMN IF NOT EXISTS suspended_at timestamptz;

COMMIT;
-- END DATABASE opl_fabric
