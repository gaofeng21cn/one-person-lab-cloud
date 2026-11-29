CREATE INDEX IF NOT EXISTS evidence_receipts_created_id ON evidence_receipts (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS evidence_receipts_artifact_created_id ON evidence_receipts (artifact_id, created_at DESC, id DESC);
