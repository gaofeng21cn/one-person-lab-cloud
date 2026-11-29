BEGIN;
DO $$ BEGIN
 IF current_database() <> 'opl_workspace' THEN RAISE EXCEPTION 'Wrong database: expected opl_workspace, got %', current_database(); END IF;
END $$;
SET LOCAL TIME ZONE 'UTC';
SET LOCAL ROLE opl_workspace_owner;

-- Persist durable RENEWWORKSPACE authorization context, commit timestamp, and
-- actor alongside automatic renewal consent so the scheduled sweep can prove
-- long-lived customer authorization without a live interactive session.
ALTER TABLE workspace.subscriptions
  ADD COLUMN IF NOT EXISTS renewal_authorization_context_id text,
  ADD COLUMN IF NOT EXISTS renewal_consent_committed_at timestamptz,
  ADD COLUMN IF NOT EXISTS renewal_consent_actor_id text;

COMMIT;
