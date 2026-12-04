BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- Standard OpenID Connect 1.0 authorization codes and UserInfo access tokens.
-- Raw codes and tokens never enter persistence; only SHA-256 hex digests are stored.
CREATE TABLE tenant.oidc_auth_codes (
  code_hash TEXT PRIMARY KEY,
  client_id TEXT NOT NULL,
  actor_id BIGINT NOT NULL,
  redirect_uri TEXT NOT NULL,
  scope TEXT NOT NULL,
  nonce TEXT NOT NULL DEFAULT '',
  code_challenge TEXT NOT NULL,
  code_challenge_method TEXT NOT NULL,
  session_id TEXT NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  consumed_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CHECK (code_hash <> '' AND code_hash = btrim(code_hash)),
  CHECK (client_id <> '' AND client_id = btrim(client_id)),
  CHECK (actor_id > 0),
  CHECK (redirect_uri <> '' AND redirect_uri = btrim(redirect_uri)),
  CHECK (scope <> '' AND scope = btrim(scope)),
  CHECK (code_challenge <> '' AND code_challenge = btrim(code_challenge)),
  CHECK (code_challenge_method = 'S256'),
  CHECK (session_id <> '' AND session_id = btrim(session_id))
);

CREATE INDEX idx_oidc_auth_codes_expires_at ON tenant.oidc_auth_codes (expires_at);

CREATE TABLE tenant.oidc_access_tokens (
  token_hash TEXT PRIMARY KEY,
  client_id TEXT NOT NULL,
  actor_id BIGINT NOT NULL,
  scope TEXT NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  revoked_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CHECK (token_hash <> '' AND token_hash = btrim(token_hash)),
  CHECK (client_id <> '' AND client_id = btrim(client_id)),
  CHECK (actor_id > 0),
  CHECK (scope <> '' AND scope = btrim(scope))
);

CREATE INDEX idx_oidc_access_tokens_expires_at ON tenant.oidc_access_tokens (expires_at);

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.oidc_auth_codes TO opl_tenant_writer;
GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.oidc_access_tokens TO opl_tenant_writer;
COMMIT;
