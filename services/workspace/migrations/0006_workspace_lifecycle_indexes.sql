BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_workspace' THEN RAISE EXCEPTION 'Wrong database: expected opl_workspace, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_workspace_owner;

CREATE INDEX IF NOT EXISTS workspaces_active_lifecycle ON workspace.workspaces(id)
  WHERE status = 'active';
CREATE INDEX IF NOT EXISTS workspaces_hot_retention ON workspace.workspaces(hot_retention_until, id)
  WHERE billing_mode = 'SERVERLESS_CEILING' AND status = 'stopped_hot' AND hot_retention_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS workspaces_cold_retention ON workspace.workspaces(cold_retention_until, id)
  WHERE billing_mode = 'SERVERLESS_CEILING' AND status = 'archived_cold' AND cold_retention_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS operations_active_lifecycle ON workspace.operations(resource_id, kind, status)
  WHERE status IN ('accepted', 'running', 'awaiting_confirmation', 'needs_attention');
COMMIT;
