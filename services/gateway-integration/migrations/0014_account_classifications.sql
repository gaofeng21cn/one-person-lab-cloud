BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

CREATE TABLE tenant.account_classifications (
  actor_id text PRIMARY KEY,
  segment text NOT NULL CHECK (segment IN ('external_commercial', 'internal_staff', 'sandbox_test', 'unclassified')),
  billing_group text NOT NULL DEFAULT '',
  notes text NOT NULL DEFAULT '',
  reason text NOT NULL,
  updated_by text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (actor_id <> '' AND actor_id = btrim(actor_id)),
  CHECK (updated_by <> '' AND updated_by = btrim(updated_by)),
  CHECK (char_length(reason) BETWEEN 1 AND 200)
);
CREATE INDEX account_classifications_segment_idx ON tenant.account_classifications (segment);
GRANT SELECT, INSERT, UPDATE ON TABLE tenant.account_classifications TO opl_tenant_writer;
COMMIT;
