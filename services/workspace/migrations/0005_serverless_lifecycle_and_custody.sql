BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_workspace' THEN RAISE EXCEPTION 'Wrong database: expected opl_workspace, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_workspace_owner;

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
        ('workspace.workspaces'::regclass, 'status'),
        ('workspace.subscriptions'::regclass, 'period_months')
      )
  LOOP
    EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', old_check.relation, old_check.conname);
  END LOOP;
END $$;

ALTER TABLE workspace.workspaces
  ADD COLUMN billing_mode text,
  ADD COLUMN tier_code text,
  ADD COLUMN fabric_target_id text,
  ADD COLUMN region text,
  ADD COLUMN stopped_at timestamptz,
  ADD COLUMN hot_retention_until timestamptz,
  ADD COLUMN archived_at timestamptz,
  ADD COLUMN cold_retention_until timestamptz,
  ADD COLUMN archive_object_key text,
  ADD COLUMN archive_sha256 text,
  ADD COLUMN archive_size_bytes bigint CHECK (archive_size_bytes IS NULL OR archive_size_bytes >= 0),
  ADD COLUMN archive_receipt_id text,
  ADD COLUMN daily_usd_micros bigint,
  ADD COLUMN current_period_days integer,
  ADD CONSTRAINT workspaces_status_check CHECK (
    status IN ('provisioning','active','updating','suspended','stopped_hot','archiving','archived_cold','restoring','deleting','deleted','failed','needs_attention')
  );

ALTER TABLE workspace.subscriptions
  ADD COLUMN period_days integer,
  ADD COLUMN daily_usd_micros bigint,
  ADD COLUMN billing_mode text,
  ADD CONSTRAINT subscriptions_period_months_check
    CHECK (period_months > 0 OR (period_days IS NOT NULL AND period_days > 0));

CREATE TABLE workspace.stop_settlements (
  id text PRIMARY KEY,
  workspace_id text NOT NULL REFERENCES workspace.workspaces(id) ON DELETE RESTRICT,
  subscription_period_id text NOT NULL REFERENCES workspace.subscription_periods(id) ON DELETE RESTRICT,
  operation_id text NOT NULL UNIQUE,
  period_start timestamptz NOT NULL,
  stopped_at timestamptz NOT NULL,
  period_days integer NOT NULL CHECK (period_days > 0),
  used_days integer NOT NULL CHECK (used_days >= 1 AND used_days <= period_days),
  unused_days integer NOT NULL CHECK (unused_days >= 0 AND used_days + unused_days = period_days),
  ceiling_usd_micros bigint NOT NULL CHECK (ceiling_usd_micros >= 0),
  stop_refund_micros bigint NOT NULL CHECK (stop_refund_micros >= 0 AND stop_refund_micros <= ceiling_usd_micros),
  wallet_refund_operation_id text,
  receipt_id text,
  created_at timestamptz NOT NULL DEFAULT now()
);

GRANT SELECT, INSERT ON workspace.stop_settlements TO opl_workspace_writer;
REVOKE UPDATE, DELETE ON workspace.stop_settlements FROM opl_workspace_writer;

COMMIT;
