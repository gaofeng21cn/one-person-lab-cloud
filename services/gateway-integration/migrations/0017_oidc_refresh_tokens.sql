BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- OAuth 2.1 refresh tokens remain hashed at rest. Tokens rotate within a family;
-- consuming a row records the replay boundary without deleting its audit trail.
CREATE TABLE tenant.oidc_refresh_tokens (
  token_hash TEXT PRIMARY KEY,
  family_id TEXT NOT NULL,
  client_id TEXT NOT NULL,
  actor_id BIGINT NOT NULL,
  scope TEXT NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  consumed_at TIMESTAMPTZ,
  revoked_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CHECK (token_hash <> '' AND token_hash = btrim(token_hash)),
  CHECK (family_id <> '' AND family_id = btrim(family_id)),
  CHECK (client_id <> '' AND client_id = btrim(client_id)),
  CHECK (actor_id > 0),
  CHECK (scope <> '' AND scope = btrim(scope))
);

CREATE INDEX idx_oidc_refresh_tokens_expires_at ON tenant.oidc_refresh_tokens (expires_at);
CREATE INDEX idx_oidc_refresh_tokens_family_id ON tenant.oidc_refresh_tokens (family_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.oidc_refresh_tokens TO opl_tenant_writer;
COMMIT;
