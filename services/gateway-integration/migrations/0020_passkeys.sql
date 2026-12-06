BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- User-owned WebAuthn / Passkey public-key credentials for passwordless Console sign-in.
-- Only public keys, non-secret metadata, and UX hint AAGUIDs are persisted here.
CREATE TABLE tenant.user_passkeys (
  id TEXT PRIMARY KEY,
  actor_id TEXT NOT NULL,
  credential_id TEXT NOT NULL UNIQUE,
  public_key BYTEA NOT NULL,
  attestation_type TEXT NOT NULL DEFAULT 'none',
  aaguid TEXT NOT NULL DEFAULT '',
  sign_count BIGINT NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
  clone_warning BOOLEAN NOT NULL DEFAULT FALSE,
  transports TEXT[] NOT NULL DEFAULT '{}',
  backup_eligible BOOLEAN NOT NULL DEFAULT FALSE,
  backup_state BOOLEAN NOT NULL DEFAULT FALSE,
  label TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_used_at TIMESTAMPTZ,
  revoked_at TIMESTAMPTZ
);

CREATE INDEX idx_user_passkeys_actor ON tenant.user_passkeys (actor_id, created_at DESC) WHERE revoked_at IS NULL;

-- Short-lived, single-use WebAuthn challenges bound to an expected purpose and expiration.
CREATE TABLE tenant.passkey_challenges (
  id TEXT PRIMARY KEY,
  purpose TEXT NOT NULL CHECK (purpose IN ('register', 'authenticate')),
  actor_id TEXT NOT NULL DEFAULT '',
  session_data JSONB NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  consumed_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_passkey_challenges_expires ON tenant.passkey_challenges (expires_at);

ALTER TABLE tenant.sessions ADD COLUMN IF NOT EXISTS session_ttl_seconds BIGINT;

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.user_passkeys TO opl_tenant_writer;
GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.passkey_challenges TO opl_tenant_writer;
COMMIT;
