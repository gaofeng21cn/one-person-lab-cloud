BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_workspace' THEN RAISE EXCEPTION 'Wrong database: expected opl_workspace, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_workspace_owner;

-- Fence Tenant-driven suspensions separately from unpaid expiry or provider loss
-- so the background paid-period recovery worker cannot auto-resume a Workspace
-- while its owning Tenant remains suspended.
ALTER TABLE workspace.workspaces
  ADD COLUMN IF NOT EXISTS suspend_reason text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS suspended_by_tenant_operation_id text NOT NULL DEFAULT '';

ALTER TABLE workspace.workspaces
  DROP CONSTRAINT IF EXISTS workspaces_tenant_suspend_fence_check;

ALTER TABLE workspace.workspaces
  ADD CONSTRAINT workspaces_tenant_suspend_fence_check
    CHECK (
      (suspend_reason <> 'tenant_suspended' AND suspended_by_tenant_operation_id = '') OR
      (suspend_reason = 'tenant_suspended' AND suspended_by_tenant_operation_id <> '')
    );

COMMIT;
