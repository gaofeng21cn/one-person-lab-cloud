BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

CREATE INDEX IF NOT EXISTS authorization_contexts_expires_at ON tenant.authorization_contexts(expires_at);
CREATE INDEX IF NOT EXISTS sessions_expires_at ON tenant.sessions(expires_at);
COMMIT;
