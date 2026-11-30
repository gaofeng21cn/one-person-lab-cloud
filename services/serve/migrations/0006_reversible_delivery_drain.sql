BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_serve' THEN RAISE EXCEPTION 'Wrong database: expected opl_serve, got %', current_database(); END IF;
END $$;
SET LOCAL ROLE opl_serve_owner;

ALTER TABLE serve.access_bindings ADD COLUMN delivery_drain_operation_id text;

COMMIT;
