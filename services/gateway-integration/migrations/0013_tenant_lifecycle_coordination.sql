BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- Record the latest Tenant suspension operation so ReenableTenant only resumes
-- Workspaces that were fenced by that exact Tenant suspension.
ALTER TABLE tenant.tenants
  ADD COLUMN IF NOT EXISTS last_suspend_operation_id text NOT NULL DEFAULT '';

COMMIT;
