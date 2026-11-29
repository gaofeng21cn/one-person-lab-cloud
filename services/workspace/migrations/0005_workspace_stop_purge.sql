BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_workspace' THEN RAISE EXCEPTION 'Wrong database: expected opl_workspace, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_workspace_owner;

-- The v1.0 compute and data-custody axis adds two Workspace states on top of the
-- existing entitlement axis: stopped_hot keeps the retained volume for the
-- bounded hot-retention window, and purged records that the volume was released
-- and the data left the platform.
--
-- The retention deadline and the purge credential live on the Workspace row, so
-- the sweep and the customer read one fact instead of re-deriving the window.
ALTER TABLE workspace.workspaces
  ADD COLUMN IF NOT EXISTS stopped_at timestamptz,
  ADD COLUMN IF NOT EXISTS hot_retention_deadline_at timestamptz,
  ADD COLUMN IF NOT EXISTS purged_at timestamptz,
  ADD COLUMN IF NOT EXISTS purge_credential_id text NOT NULL DEFAULT '';

ALTER TABLE workspace.workspaces
  DROP CONSTRAINT IF EXISTS workspaces_status_check;

ALTER TABLE workspace.workspaces
  ADD CONSTRAINT workspaces_status_check
    CHECK (status IN ('provisioning','active','updating','suspended','deleting','deleted','failed','needs_attention','stopped_hot','purged'));

-- A stopped Workspace always names the instant it was stopped and the instant its
-- retained volume is released, and a purged Workspace always names the immutable
-- Ledger credential that recorded the release. A Workspace may not claim a
-- retention window it does not have, and it may not claim a purge it cannot
-- prove with its own recorded credential.
ALTER TABLE workspace.workspaces
  DROP CONSTRAINT IF EXISTS workspaces_hot_retention_fence_check;

ALTER TABLE workspace.workspaces
  ADD CONSTRAINT workspaces_hot_retention_fence_check
    CHECK (
      (status <> 'stopped_hot' OR (stopped_at IS NOT NULL AND hot_retention_deadline_at IS NOT NULL)) AND
      (status <> 'purged' OR (purged_at IS NOT NULL AND purge_credential_id <> ''))
    );

CREATE INDEX workspaces_hot_retention_sweep ON workspace.workspaces (hot_retention_deadline_at, id) WHERE status = 'stopped_hot';

COMMIT;
