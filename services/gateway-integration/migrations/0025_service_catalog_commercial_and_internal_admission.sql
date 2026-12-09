BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

DO $$
DECLARE
  rec record;
BEGIN
  FOR rec IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'tenant.service_catalog'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%admission_mode%'
  LOOP
    EXECUTE format('ALTER TABLE tenant.service_catalog DROP CONSTRAINT %I', rec.conname);
  END LOOP;
END $$;

ALTER TABLE tenant.service_catalog
  ADD CONSTRAINT service_catalog_admission_mode_check
  CHECK (
    admission_mode IN (
      'allowlist_only',
      'active_gateway_default_with_overrides',
      'commercial_customer_default_with_overrides',
      'commercial_and_internal_default_with_overrides',
      'all_active_users'
    )
  );
COMMIT;
