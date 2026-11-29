BEGIN;
DO $$ BEGIN
  IF current_database() <> 'opl_resource_catalog' THEN RAISE EXCEPTION 'Wrong database: expected opl_resource_catalog, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_resource_catalog_owner;

-- The v1.0 money mode is a prepaid daily deposit: the approved plan pair
-- declares the daily billing mode and the price version carries the daily
-- price as administrator-published data. The monthly path keeps exactly the
-- values it already had, and a plan never carries both modes at once.
ALTER TABLE resource_catalog.compute_plans
  DROP CONSTRAINT compute_plans_billing_mode_check,
  ADD CONSTRAINT compute_plans_billing_mode_check CHECK (billing_mode IN ('PREPAID_MONTHLY','LOCAL_NO_CHARGE','PREPAID_DEPOSIT_DAILY'));

ALTER TABLE resource_catalog.storage_plans
  DROP CONSTRAINT storage_plans_billing_mode_check,
  ADD CONSTRAINT storage_plans_billing_mode_check CHECK (billing_mode IN ('PREPAID_MONTHLY','LOCAL_NO_CHARGE','PREPAID_DEPOSIT_DAILY'));

-- One price version prices one plan pair under one money mode. A deposit price
-- version carries the daily price of that pair and no monthly price, so the two
-- paths can never be priced from the same version and no daily price can be
-- derived from a monthly one. There is no default and no fallback rate: a
-- version without a daily price simply cannot price a deposit.
ALTER TABLE resource_catalog.price_policy_versions
  ADD COLUMN compute_daily_usd_micros bigint,
  ADD COLUMN storage_daily_usd_micros bigint,
  ADD COLUMN product_daily_usd_micros bigint,
  ADD CONSTRAINT price_policy_versions_daily_price_check CHECK (
    (compute_daily_usd_micros IS NULL AND storage_daily_usd_micros IS NULL AND product_daily_usd_micros IS NULL)
    OR (
      compute_daily_usd_micros IS NOT NULL AND storage_daily_usd_micros IS NOT NULL AND product_daily_usd_micros IS NOT NULL
      AND compute_daily_usd_micros >= 0 AND storage_daily_usd_micros >= 0 AND product_daily_usd_micros >= 0
      AND compute_daily_usd_micros + storage_daily_usd_micros > 0
      AND compute_monthly_usd_micros = 0 AND storage_monthly_usd_micros = 0 AND product_monthly_usd_micros = 0
    )
  );

COMMIT;
