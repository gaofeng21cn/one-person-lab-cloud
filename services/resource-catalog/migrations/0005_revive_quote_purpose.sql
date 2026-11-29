BEGIN;
DO $$ BEGIN
  IF current_database() <> 'opl_resource_catalog' THEN RAISE EXCEPTION 'Wrong database: expected opl_resource_catalog, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_resource_catalog_owner;

-- Allow purpose = 'revive' quotes for restoring expired suspended Workspaces
-- while preserving the existing Workspace binding and no-app-selection guards.
DO $$
DECLARE
  c_name text;
BEGIN
  FOR c_name IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'resource_catalog.quotes'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%purpose%'
      AND pg_get_constraintdef(oid) LIKE '%deploy%'
      AND pg_get_constraintdef(oid) NOT LIKE '%application_kind%'
      AND pg_get_constraintdef(oid) NOT LIKE '%workspace_id%'
  LOOP
    EXECUTE format('ALTER TABLE resource_catalog.quotes DROP CONSTRAINT %I', c_name);
  END LOOP;
END $$;

ALTER TABLE resource_catalog.quotes
  ADD CONSTRAINT quotes_purpose_check CHECK (purpose IN ('deploy', 'resize', 'renew', 'revive'));

ALTER TABLE resource_catalog.quotes
  DROP CONSTRAINT quotes_purpose_workspace_binding;

ALTER TABLE resource_catalog.quotes
  ADD CONSTRAINT quotes_purpose_workspace_binding CHECK (
    (purpose IN ('renew', 'resize', 'revive') AND workspace_id IS NOT NULL AND model_selections = '[]'::jsonb)
    OR (purpose NOT IN ('renew', 'resize', 'revive') AND workspace_id IS NULL)
  );

ALTER TABLE resource_catalog.quotes
  DROP CONSTRAINT quotes_application_selection_mutually_exclusive;

ALTER TABLE resource_catalog.quotes
  ADD CONSTRAINT quotes_application_selection_mutually_exclusive CHECK (
    (purpose = 'deploy' AND application_kind = 'opl_app' AND runtime_version_id IS NOT NULL AND capability_version_id IS NULL)
    OR (purpose = 'deploy' AND application_kind = 'agent' AND capability_version_id IS NOT NULL AND runtime_version_id IS NULL)
    OR (purpose IN ('renew', 'resize', 'revive') AND application_kind IS NULL AND capability_version_id IS NULL AND runtime_version_id IS NULL)
  );

COMMIT;
