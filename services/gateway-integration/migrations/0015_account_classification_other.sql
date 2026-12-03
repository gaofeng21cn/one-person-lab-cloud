BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

ALTER TABLE tenant.account_classifications
  DROP CONSTRAINT IF EXISTS account_classifications_segment_check;

ALTER TABLE tenant.account_classifications
  ADD CONSTRAINT account_classifications_segment_check
  CHECK (segment IN ('external_commercial', 'internal_staff', 'other', 'sandbox_test', 'unclassified'));

COMMIT;
