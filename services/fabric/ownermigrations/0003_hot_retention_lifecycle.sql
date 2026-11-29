-- BEGIN DATABASE opl_fabric
BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_fabric' THEN RAISE EXCEPTION 'Wrong database: expected opl_fabric, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_fabric_owner;

-- StopResources, StartResources and ReleaseResources implement the converged
-- hot-retention lifecycle. A stopped resource set keeps its volume for the
-- owner's retention window; the release is the only operation in the product
-- that destroys that volume, so the set records the window it was stopped
-- under and the deadline the owner granted.
ALTER TABLE fabric.resource_sets
  ADD COLUMN IF NOT EXISTS hot_retained_at timestamptz,
  ADD COLUMN IF NOT EXISTS hot_retention_deadline_at timestamptz;

-- Every external mutation persists an atomic epoch / one-send fence before
-- dispatch. dispatch_state records whether the epoch's provider mutation was
-- already sent, so an unknown outcome is resolved by the owner's readback and
-- never by a second send for the same epoch.
ALTER TABLE fabric.resource_actions
  ADD COLUMN IF NOT EXISTS dispatch_state text NOT NULL DEFAULT 'not_sent';

-- The converged lifecycle adds the three provider actions of the hot-retention
-- lifecycle next to the existing ones.
DO $$
DECLARE
  existing_constraint text;
BEGIN
  SELECT c.conname INTO existing_constraint
    FROM pg_constraint c
    WHERE c.conrelid = 'fabric.resource_actions'::regclass
      AND c.contype = 'c'
      AND pg_get_constraintdef(c.oid) LIKE '%action = ANY%';
  IF existing_constraint IS NOT NULL THEN
    EXECUTE format('ALTER TABLE fabric.resource_actions DROP CONSTRAINT %I', existing_constraint);
  END IF;
END $$;
ALTER TABLE fabric.resource_actions
  ADD CONSTRAINT resource_actions_action_check
  CHECK (action IN ('allocate','attach','detach','resize','renew','suspend','resume','delete','inject_secret','prepare_resize','stop','start','release'));

ALTER TABLE fabric.resource_actions
  DROP CONSTRAINT IF EXISTS resource_actions_dispatch_state_check;
ALTER TABLE fabric.resource_actions
  ADD CONSTRAINT resource_actions_dispatch_state_check CHECK (dispatch_state IN ('not_sent','sent'));

COMMIT;
-- END DATABASE opl_fabric
