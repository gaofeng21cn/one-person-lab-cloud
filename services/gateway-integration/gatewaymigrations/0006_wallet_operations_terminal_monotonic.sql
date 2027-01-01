BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_gateway' THEN RAISE EXCEPTION 'Wrong database: expected opl_gateway, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_gateway_owner;

-- Enforce monotonic terminal status for gateway.wallet_operations so late
-- reconciliations or concurrent error paths can never overwrite confirmed/rejected.
CREATE OR REPLACE FUNCTION gateway.enforce_wallet_operation_status_monotonic()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  IF OLD.status IN ('confirmed', 'rejected') THEN
    IF NEW.status IS DISTINCT FROM OLD.status
       OR NEW.external_reference IS DISTINCT FROM OLD.external_reference
       OR NEW.confirmed_at IS DISTINCT FROM OLD.confirmed_at THEN
      RAISE EXCEPTION 'wallet operation % is already in terminal status %', OLD.id, OLD.status
        USING ERRCODE = '23514';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS wallet_operations_terminal_monotonic ON gateway.wallet_operations;
CREATE TRIGGER wallet_operations_terminal_monotonic
  BEFORE UPDATE ON gateway.wallet_operations
  FOR EACH ROW
  EXECUTE FUNCTION gateway.enforce_wallet_operation_status_monotonic();

COMMIT;
