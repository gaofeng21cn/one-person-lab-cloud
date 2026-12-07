BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- User-owned verified notification email used by OIDC claims and downstream alert consumers.
CREATE TABLE tenant.user_notification_emails (
  actor_id TEXT PRIMARY KEY,
  email TEXT NOT NULL,
  verified_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Short-lived, single-use OTP verification challenges for binding a user's notification email.
CREATE TABLE tenant.notification_email_challenges (
  id TEXT PRIMARY KEY,
  actor_id TEXT NOT NULL,
  email TEXT NOT NULL,
  code_hash TEXT NOT NULL,
  attempts INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  max_attempts INT NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
  expires_at TIMESTAMPTZ NOT NULL,
  consumed_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_notification_email_challenges_actor ON tenant.notification_email_challenges (actor_id, created_at DESC);
CREATE INDEX idx_notification_email_challenges_expires ON tenant.notification_email_challenges (expires_at);

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.user_notification_emails TO opl_tenant_writer;
GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.notification_email_challenges TO opl_tenant_writer;
COMMIT;
