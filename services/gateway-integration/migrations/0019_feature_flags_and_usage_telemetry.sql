BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- Optional product capabilities use environment defaults until an operator
-- records an explicit override. A row is the only durable override source.
CREATE TABLE tenant.feature_flags (
  feature_key TEXT PRIMARY KEY,
  enabled BOOLEAN NOT NULL,
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  reason TEXT NOT NULL DEFAULT '',
  CHECK (feature_key ~ '^[a-z][a-z0-9_]{1,63}$')
);

-- Daily per-actor counters are aggregate telemetry, never a request log. The
-- actor and feature dimensions let operators understand adoption without
-- retaining request bodies, credentials or billing records.
CREATE TABLE tenant.feature_usage_daily (
  bucket_date DATE NOT NULL,
  feature_key TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  event_count BIGINT NOT NULL DEFAULT 1,
  last_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (bucket_date, feature_key, actor_id),
  CHECK (feature_key ~ '^[a-z][a-z0-9_]{1,63}$'),
  CHECK (event_count >= 0)
);

CREATE INDEX idx_feature_usage_daily_key_date ON tenant.feature_usage_daily (feature_key, bucket_date DESC);

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.feature_flags TO opl_tenant_writer;
GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.feature_usage_daily TO opl_tenant_writer;
COMMIT;
