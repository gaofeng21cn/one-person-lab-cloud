BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- Runtime companion service catalog owned by CloudIdentity.
-- Explicit rows (including enabled = false tombstones) override startup OPL_SERVICE_CATALOG_JSON seeds without process restarts.
CREATE TABLE tenant.service_catalog (
  service_id TEXT PRIMARY KEY,
  display_name TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  default_origin TEXT NOT NULL DEFAULT '',
  audience TEXT NOT NULL,
  admission_mode TEXT NOT NULL,
  default_limits_json JSONB NOT NULL DEFAULT '{}'::jsonb,
  homepage_url TEXT NOT NULL DEFAULT '',
  icon_key TEXT NOT NULL DEFAULT '',
  show_in_console BOOLEAN NOT NULL DEFAULT FALSE,
  allow_dcr BOOLEAN NOT NULL DEFAULT FALSE,
  dcr_allowed_redirect_hosts_json JSONB NOT NULL DEFAULT '[]'::jsonb,
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  sort_order INTEGER NOT NULL DEFAULT 100,
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CHECK (service_id ~ '^[a-z][a-z0-9_]{1,63}$'),
  CHECK (default_origin = btrim(default_origin)),
  CHECK (audience <> '' AND audience = btrim(audience)),
  CHECK (admission_mode IN ('allowlist_only', 'active_gateway_default_with_overrides', 'commercial_customer_default_with_overrides', 'all_active_users')),
  CHECK (jsonb_typeof(default_limits_json) = 'object'),
  CHECK (jsonb_typeof(dcr_allowed_redirect_hosts_json) = 'array')
);

CREATE INDEX idx_service_catalog_sort_order ON tenant.service_catalog (sort_order, service_id);

-- Runtime OAuth 2.1 / OIDC 1.0 client registry owned by CloudIdentity.
-- Client secrets are stored solely as SHA-256 hex digests; public DCR clients enforce PKCE S256 with empty secret digest.
CREATE TABLE tenant.oidc_clients (
  client_id TEXT PRIMARY KEY,
  display_name TEXT NOT NULL DEFAULT '',
  client_secret_sha256 TEXT NOT NULL DEFAULT '',
  redirect_uris_json JSONB NOT NULL DEFAULT '[]'::jsonb,
  scopes_json JSONB NOT NULL DEFAULT '[]'::jsonb,
  service_id TEXT,
  public BOOLEAN NOT NULL DEFAULT FALSE,
  registration_source TEXT NOT NULL DEFAULT 'operator',
  owner_actor_id BIGINT,
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  expires_at TIMESTAMPTZ,
  last_used_at TIMESTAMPTZ,
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CHECK (client_id <> '' AND client_id = btrim(client_id)),
  CHECK (jsonb_typeof(redirect_uris_json) = 'array'),
  CHECK (jsonb_typeof(scopes_json) = 'array'),
  CHECK (service_id IS NULL OR service_id ~ '^[a-z][a-z0-9_]{1,63}$'),
  CHECK (registration_source IN ('operator', 'dcr', 'user_self_service')),
  CHECK (owner_actor_id IS NULL OR owner_actor_id > 0),
  CHECK (
    NOT enabled
    OR (public AND client_secret_sha256 = '')
    OR (NOT public AND client_secret_sha256 ~ '^[0-9a-f]{64}$')
  )
);

CREATE INDEX idx_oidc_clients_service_id ON tenant.oidc_clients (service_id) WHERE service_id IS NOT NULL;
CREATE INDEX idx_oidc_clients_expires_at ON tenant.oidc_clients (expires_at) WHERE expires_at IS NOT NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.service_catalog TO opl_tenant_writer;
GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.oidc_clients TO opl_tenant_writer;
COMMIT;
