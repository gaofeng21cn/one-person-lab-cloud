BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_gateway' THEN RAISE EXCEPTION 'Wrong database: expected opl_gateway, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_gateway_owner;

-- The v1.0 money mode adds two wallet purposes to the money row: the opening
-- prepaid deposit charge, and the settlement refund that returns the unused
-- whole days of a stopped deposit to the same wallet.
--
-- Each purpose is bound to the shape of the money it names, so a purpose can
-- never be read as a different kind of movement: a deposit is a charge, and a
-- settlement refund names the original charge it settles and the confirmed stop
-- it settles against.
ALTER TABLE gateway.wallet_operations
  DROP CONSTRAINT wallet_operations_purpose_check,
  ADD CONSTRAINT wallet_operations_purpose_check CHECK (purpose IN ('base_period','upgrade_supplement','base_period_delete','upgrade_failure_full','supplement_delete_unused','next_period_plan_failure_full','recharge','prepaid_deposit','prepaid_deposit_settlement'));

ALTER TABLE gateway.wallet_operations
  ADD CONSTRAINT wallet_operations_prepaid_deposit_shape CHECK (
    (purpose IS NULL OR purpose <> 'prepaid_deposit' OR kind = 'charge')
    AND (purpose IS NULL OR purpose <> 'prepaid_deposit_settlement' OR (kind = 'refund' AND original_wallet_operation_id IS NOT NULL AND refund_entitlement_ref IS NOT NULL))
  );

COMMIT;
