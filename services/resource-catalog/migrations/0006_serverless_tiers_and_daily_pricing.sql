BEGIN;
DO $$ BEGIN
  IF current_database() <> 'opl_resource_catalog' THEN RAISE EXCEPTION 'Wrong database: expected opl_resource_catalog, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_resource_catalog_owner;

-- Locate the prior single-column checks without relying on auto-generated names.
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
        ('resource_catalog.compute_plans'::regclass, 'billing_mode'),
        ('resource_catalog.storage_plans'::regclass, 'billing_mode'),
        ('resource_catalog.price_policy_versions'::regclass, 'period_months'),
        ('resource_catalog.refund_policy_versions'::regclass, 'algorithm'),
        ('resource_catalog.quotes'::regclass, 'period_months')
      )
  LOOP
    EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', old_check.relation, old_check.conname);
  END LOOP;

  FOR old_check IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'resource_catalog.price_policy_versions'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%renewal_rules%'
  LOOP
    EXECUTE format('ALTER TABLE resource_catalog.price_policy_versions DROP CONSTRAINT %I', old_check.conname);
  END LOOP;
END $$;

ALTER TABLE resource_catalog.compute_plans
  ADD COLUMN tier_code text,
  ADD COLUMN gpu_type text,
  ADD COLUMN gpu_count integer CHECK (gpu_count IS NULL OR gpu_count > 0),
  ADD COLUMN gpu_vram_gib integer CHECK (gpu_vram_gib IS NULL OR gpu_vram_gib > 0),
  ADD COLUMN fabric_target_id text,
  ADD CONSTRAINT compute_plans_billing_mode_check
    CHECK (billing_mode IN ('PREPAID_MONTHLY','LOCAL_NO_CHARGE','SERVERLESS_CEILING'));

ALTER TABLE resource_catalog.storage_plans
  ADD COLUMN fabric_target_id text,
  ADD CONSTRAINT storage_plans_billing_mode_check
    CHECK (billing_mode IN ('PREPAID_MONTHLY','LOCAL_NO_CHARGE','SERVERLESS_CEILING'));

ALTER TABLE resource_catalog.price_policy_versions
  ADD COLUMN daily_usd_micros bigint,
  ADD COLUMN allowed_period_days integer[],
  ADD CONSTRAINT price_policy_versions_renewal_rules_check CHECK ((
    (renewal_rules->>'version' = 'renewal-policy/v1'
      AND period_months = 1
      AND renewal_rules->>'trigger' = 'manual_or_explicitly_consented_automatic'
      AND (renewal_rules->>'months')::integer = period_months
      AND renewal_rules->>'usesAcceptedPriceSnapshot' = 'true')
    OR (renewal_rules->>'version' = 'serverless-ceiling-policy/v1'
      AND period_months >= 0
      AND daily_usd_micros >= 0
      AND allowed_period_days IS NOT NULL
      AND array_length(allowed_period_days, 1) >= 1)
  ) IS TRUE);

ALTER TABLE resource_catalog.refund_policy_versions
  ADD CONSTRAINT refund_policy_versions_algorithm_check
    CHECK (algorithm IN ('workspace-delete-refund-v1','workspace-serverless-stop-refund-v1'));

ALTER TABLE resource_catalog.retention_policy_versions
  ADD COLUMN hot_retention_hours integer NOT NULL DEFAULT 24 CHECK (hot_retention_hours > 0),
  ADD COLUMN cold_retention_days integer NOT NULL DEFAULT 90 CHECK (cold_retention_days > 0);

ALTER TABLE resource_catalog.quotes
  DROP CONSTRAINT quotes_purpose_check,
  DROP CONSTRAINT quotes_purpose_workspace_binding,
  DROP CONSTRAINT quotes_application_selection_mutually_exclusive,
  ADD COLUMN period_days integer,
  ADD COLUMN daily_usd_micros bigint,
  ADD COLUMN hot_retention_hours integer,
  ADD COLUMN cold_retention_days integer,
  ADD CONSTRAINT quotes_period_months_check
    CHECK (period_months > 0 OR (period_days IS NOT NULL AND period_days > 0)),
  ADD CONSTRAINT quotes_purpose_check
    CHECK (purpose IN ('deploy','resize','renew','revive','start','restore')),
  ADD CONSTRAINT quotes_purpose_workspace_binding CHECK (
    (purpose IN ('renew','resize','revive','start','restore') AND workspace_id IS NOT NULL AND model_selections = '[]'::jsonb)
    OR (purpose = 'deploy' AND workspace_id IS NULL)
  ),
  ADD CONSTRAINT quotes_application_selection_mutually_exclusive CHECK (
    (purpose = 'deploy' AND application_kind = 'opl_app' AND runtime_version_id IS NOT NULL AND capability_version_id IS NULL)
    OR (purpose = 'deploy' AND application_kind = 'agent' AND capability_version_id IS NOT NULL AND runtime_version_id IS NULL)
    OR (purpose IN ('renew','resize','revive','start','restore') AND application_kind IS NULL AND capability_version_id IS NULL AND runtime_version_id IS NULL)
  );

COMMIT;
