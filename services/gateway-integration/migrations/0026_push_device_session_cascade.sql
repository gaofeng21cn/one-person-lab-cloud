BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- Optional session provenance links OIDC tokens and companion push device
-- registrations back to the originating Cloud session so logout can cascade
-- revocation and delete only that session's push binding.
ALTER TABLE tenant.oidc_access_tokens
  ADD COLUMN IF NOT EXISTS session_id TEXT;

ALTER TABLE tenant.oidc_refresh_tokens
  ADD COLUMN IF NOT EXISTS session_id TEXT;

ALTER TABLE tenant.user_push_devices
  ADD COLUMN IF NOT EXISTS session_id TEXT;

CREATE INDEX IF NOT EXISTS idx_oidc_access_tokens_session_id
  ON tenant.oidc_access_tokens (session_id)
  WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_oidc_refresh_tokens_session_id
  ON tenant.oidc_refresh_tokens (session_id)
  WHERE session_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_user_push_devices_session_id
  ON tenant.user_push_devices (actor_id, session_id)
  WHERE session_id IS NOT NULL;

COMMIT;
