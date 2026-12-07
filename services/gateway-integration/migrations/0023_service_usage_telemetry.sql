BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- Daily privacy-preserving per-service, per-actor usage counters and duration aggregates
-- bucketed in Asia/Shanghai calendar dates (Phase 1 Cloud auth/grant hooks + Phase 2 duration reports).
CREATE TABLE tenant.service_usage_daily (
  bucket_date DATE NOT NULL,
  service_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  grant_issue_count BIGINT NOT NULL DEFAULT 0,
  oidc_login_count BIGINT NOT NULL DEFAULT 0,
  oidc_refresh_count BIGINT NOT NULL DEFAULT 0,
  session_count BIGINT NOT NULL DEFAULT 0,
  client_active_seconds BIGINT NOT NULL DEFAULT 0,
  host_online_seconds BIGINT NOT NULL DEFAULT 0,
  first_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (bucket_date, service_id, actor_id),
  CHECK (service_id ~ '^[a-z][a-z0-9_]{1,63}$'),
  CHECK (actor_id <> '' AND actor_id = btrim(actor_id)),
  CHECK (grant_issue_count >= 0),
  CHECK (oidc_login_count >= 0),
  CHECK (oidc_refresh_count >= 0),
  CHECK (session_count >= 0),
  CHECK (client_active_seconds >= 0),
  CHECK (host_online_seconds >= 0)
);

CREATE INDEX idx_service_usage_daily_service_date
  ON tenant.service_usage_daily (service_id, bucket_date DESC);

CREATE INDEX idx_service_usage_daily_actor_service
  ON tenant.service_usage_daily (actor_id, service_id, bucket_date DESC);

-- Optional SHA-256 hex digest of per-service telemetry ingest bearer token (Phase 2).
ALTER TABLE tenant.service_catalog
  ADD COLUMN telemetry_token_sha256 TEXT NOT NULL DEFAULT '';

-- Idempotency ledger for downstream companion usage report batches (Phase 2).
CREATE TABLE tenant.service_usage_report_batches (
  service_id TEXT NOT NULL,
  reporter_id TEXT NOT NULL,
  window_start TIMESTAMPTZ NOT NULL,
  window_end TIMESTAMPTZ NOT NULL,
  record_count INTEGER NOT NULL DEFAULT 0,
  received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (service_id, reporter_id, window_start, window_end),
  CHECK (service_id ~ '^[a-z][a-z0-9_]{1,63}$'),
  CHECK (reporter_id <> '' AND reporter_id = btrim(reporter_id)),
  CHECK (window_end > window_start),
  CHECK (record_count >= 0)
);

CREATE INDEX idx_service_usage_report_batches_service_received
  ON tenant.service_usage_report_batches (service_id, received_at DESC);

GRANT SELECT, INSERT, UPDATE, DELETE
  ON tenant.service_usage_daily, tenant.service_usage_report_batches
  TO opl_tenant_writer;

COMMIT;
