BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_tenant' THEN RAISE EXCEPTION 'Wrong database: expected opl_tenant, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_tenant_owner;

-- User-registered OPL Link mobile devices and HPKE X25519 public encryption keys.
CREATE TABLE tenant.user_push_devices (
  actor_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  apns_token TEXT NOT NULL,
  public_key TEXT NOT NULL,
  sandbox BOOLEAN NOT NULL DEFAULT FALSE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (actor_id, device_id)
);

CREATE INDEX idx_user_push_devices_actor ON tenant.user_push_devices (actor_id, updated_at DESC);

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant.user_push_devices TO opl_tenant_writer;
COMMIT;
