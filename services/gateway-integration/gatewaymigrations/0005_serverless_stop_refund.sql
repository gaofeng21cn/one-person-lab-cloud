BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_gateway' THEN RAISE EXCEPTION 'Wrong database: expected opl_gateway, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_gateway_owner;

ALTER TABLE gateway.wallet_operations
  DROP CONSTRAINT wallet_operations_kind_check,
  DROP CONSTRAINT wallet_operations_purpose_check,
  ADD CONSTRAINT wallet_operations_kind_check
    CHECK (kind IN ('charge','refund','recharge','debit','business_refund','stop_refund')),
  ADD CONSTRAINT wallet_operations_stop_refund_original CHECK (
    kind <> 'stop_refund' OR (original_wallet_operation_id IS NOT NULL AND refund_entitlement_ref IS NOT NULL)
  ),
  ADD CONSTRAINT wallet_operations_purpose_check CHECK (
    purpose IN ('base_period','upgrade_supplement','base_period_delete','upgrade_failure_full','supplement_delete_unused','next_period_plan_failure_full','recharge','serverless_ceiling','serverless_stop_refund')
  ),
  ADD CONSTRAINT wallet_operations_serverless_stop_refund_shape CHECK (
    purpose <> 'serverless_stop_refund'
    OR (kind = 'stop_refund' AND original_wallet_operation_id IS NOT NULL AND refund_entitlement_snapshot IS NOT NULL)
  ),
  ADD CONSTRAINT wallet_operations_stop_refund_attribution CHECK (
    kind <> 'stop_refund' OR (actor_id IS NULL AND reason IS NULL)
  );

COMMIT;
