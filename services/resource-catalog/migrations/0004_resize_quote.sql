BEGIN;
DO $$ BEGIN
  IF current_database() <> 'opl_resource_catalog' THEN RAISE EXCEPTION 'Wrong database: expected opl_resource_catalog, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_resource_catalog_owner;

-- Resize quotes bind an existing Workspace and preserve its active application
-- and model configuration, matching renew quotes for workspace/application constraints.
ALTER TABLE resource_catalog.quotes
  DROP CONSTRAINT quotes_purpose_workspace_binding;

ALTER TABLE resource_catalog.quotes
  ADD CONSTRAINT quotes_purpose_workspace_binding CHECK (
    (purpose IN ('renew', 'resize') AND workspace_id IS NOT NULL AND model_selections = '[]'::jsonb)
    OR (purpose NOT IN ('renew', 'resize') AND workspace_id IS NULL)
  );

ALTER TABLE resource_catalog.quotes
  DROP CONSTRAINT quotes_application_selection_mutually_exclusive;

ALTER TABLE resource_catalog.quotes
  ADD CONSTRAINT quotes_application_selection_mutually_exclusive CHECK (
    (purpose = 'deploy' AND application_kind = 'opl_app' AND runtime_version_id IS NOT NULL AND capability_version_id IS NULL)
    OR (purpose = 'deploy' AND application_kind = 'agent' AND capability_version_id IS NOT NULL AND runtime_version_id IS NULL)
    OR (purpose IN ('renew', 'resize') AND application_kind IS NULL AND capability_version_id IS NULL AND runtime_version_id IS NULL)
  );

COMMIT;
