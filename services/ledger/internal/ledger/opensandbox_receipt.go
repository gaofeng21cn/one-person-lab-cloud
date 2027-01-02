package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// OpenSandboxUsageReceiptType identifies immutable OpenSandbox execution metering receipts
// bound directly to an existing Cloud Account and Workspace (no second billing system).
const OpenSandboxUsageReceiptType = "workspace.opensandbox_usage.v1"

// OpenSandboxUsageReceipt records deterministic billed execution seconds for one sandbox run.
type OpenSandboxUsageReceipt struct {
	ReceiptID      string    `json:"receiptId"`
	AccountID      string    `json:"accountId"`
	WorkspaceID    string    `json:"workspaceId"`
	ExecutionID    string    `json:"executionId"`
	SessionID      string    `json:"sessionId,omitempty"`
	SandboxPodName string    `json:"sandboxPodName"`
	BilledSeconds  int64     `json:"billedSeconds"`
	MemoryMB       int32     `json:"memoryMb"`
	StartedAt      time.Time `json:"startedAt"`
	EndedAt        time.Time `json:"endedAt"`
	CreatedAt      time.Time `json:"createdAt"`
	Replayed       bool      `json:"replayed"`
}

// OpenSandboxWorkspaceUsageSummary aggregates immutable OpenSandbox usage receipts per Workspace.
type OpenSandboxWorkspaceUsageSummary struct {
	AccountID            string   `json:"accountId"`
	WorkspaceID          string   `json:"workspaceId"`
	TotalExecutions      int      `json:"totalExecutions"`
	TotalBilledSeconds   int64    `json:"totalBilledSeconds"`
	TotalMemoryMBSeconds int64    `json:"totalMemoryMbSeconds"`
	ExecutionIDs         []string `json:"executionIds"`
}

func validateOpenSandboxUsageReceipt(in OpenSandboxUsageReceipt) error {
	if !isOpaqueReference(strings.TrimSpace(in.AccountID)) ||
		!isOpaqueReference(strings.TrimSpace(in.WorkspaceID)) ||
		!isOpaqueReference(strings.TrimSpace(in.ExecutionID)) ||
		!isOpaqueReference(strings.TrimSpace(in.SandboxPodName)) {
		return ErrInvalidReceiptInput
	}
	if in.BilledSeconds < 1 || in.MemoryMB < 64 || in.MemoryMB > 16384 {
		return ErrInvalidReceiptInput
	}
	if in.StartedAt.IsZero() || in.EndedAt.IsZero() || in.EndedAt.Before(in.StartedAt) {
		return ErrInvalidReceiptInput
	}
	return nil
}

func openSandboxReceiptKey(accountID, workspaceID, executionID string) string {
	sum := sha256.Sum256([]byte(OpenSandboxUsageReceiptType + "\x00" + accountID + "\x00" + workspaceID + "\x00" + executionID))
	return OpenSandboxUsageReceiptType + ":" + hex.EncodeToString(sum[:])
}

func openSandboxReceiptID(accountID, workspaceID, executionID string) string {
	sum := sha256.Sum256([]byte(accountID + "\x00" + workspaceID + "\x00" + executionID))
	return "receipt_opensandbox_" + hex.EncodeToString(sum[:8])
}

func openSandboxUsagePayloadHash(in OpenSandboxUsageReceipt) (string, error) {
	canonical := map[string]any{
		"accountId":      in.AccountID,
		"workspaceId":    in.WorkspaceID,
		"executionId":    in.ExecutionID,
		"sessionId":      in.SessionID,
		"sandboxPodName": in.SandboxPodName,
		"billedSeconds":  in.BilledSeconds,
		"memoryMb":       in.MemoryMB,
		"startedAt":      in.StartedAt.UTC().Format(time.RFC3339Nano),
		"endedAt":        in.EndedAt.UTC().Format(time.RFC3339Nano),
	}
	return hashJSON(canonical)
}

func toOpenSandboxReceiptInput(rec OpenSandboxUsageReceipt) ReceiptInput {
	return ReceiptInput{
		Type:        OpenSandboxUsageReceiptType,
		Status:      "completed",
		Surface:     "cloud",
		AccountID:   rec.AccountID,
		WorkspaceID: rec.WorkspaceID,
		RequestID:   rec.ExecutionID,
		Execution: map[string]any{
			"executionId":    rec.ExecutionID,
			"sessionId":      rec.SessionID,
			"sandboxPodName": rec.SandboxPodName,
			"billedSeconds":  rec.BilledSeconds,
			"memoryMb":       rec.MemoryMB,
			"startedAt":      rec.StartedAt.UTC().Format(time.RFC3339Nano),
			"endedAt":        rec.EndedAt.UTC().Format(time.RFC3339Nano),
		},
		Owner: map[string]any{
			"name":        "workspace",
			"accountId":   rec.AccountID,
			"workspaceId": rec.WorkspaceID,
		},
		IdempotencyKey: openSandboxReceiptKey(rec.AccountID, rec.WorkspaceID, rec.ExecutionID),
	}
}

// RecordOpenSandboxUsageReceipt appends an immutable, idempotent execution receipt to MemoryStore.
func (s *MemoryStore) RecordOpenSandboxUsageReceipt(_ context.Context, in OpenSandboxUsageReceipt) (OpenSandboxUsageReceipt, error) {
	in.AccountID = strings.TrimSpace(in.AccountID)
	in.WorkspaceID = strings.TrimSpace(in.WorkspaceID)
	in.ExecutionID = strings.TrimSpace(in.ExecutionID)
	in.SandboxPodName = strings.TrimSpace(in.SandboxPodName)
	in.SessionID = strings.TrimSpace(in.SessionID)
	if err := validateOpenSandboxUsageReceipt(in); err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	payloadHash, err := openSandboxUsagePayloadHash(in)
	if err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	idemKey := openSandboxReceiptKey(in.AccountID, in.WorkspaceID, in.ExecutionID)
	// Reject cross-workspace executionId reuse by checking global execution ownership key.
	execKey := OpenSandboxUsageReceiptType + ":exec:" + in.ExecutionID

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.idempotency[execKey]; ok {
		receiptID, _ := existing.result.(string)
		if existing.payloadHash != payloadHash {
			return OpenSandboxUsageReceipt{}, ErrIdempotencyConflict
		}
		stored := s.receipts[receiptID]
		out, decErr := decodeOpenSandboxUsageReceipt(stored)
		if decErr != nil {
			return OpenSandboxUsageReceipt{}, decErr
		}
		out.Replayed = true
		return out, nil
	}

	now := time.Now().UTC()
	in.ReceiptID = openSandboxReceiptID(in.AccountID, in.WorkspaceID, in.ExecutionID)
	in.CreatedAt = now
	in.Replayed = false
	receipt := Receipt{
		ReceiptInput: toOpenSandboxReceiptInput(in),
		ReceiptID:    in.ReceiptID,
		CreatedAt:    now,
	}
	receipt = cloneMemoryValue(receipt)
	s.receipts[receipt.ReceiptID] = receipt
	s.idempotency[idemKey] = idempotencyRecord{payloadHash: payloadHash, result: receipt.ReceiptID}
	s.idempotency[execKey] = idempotencyRecord{payloadHash: payloadHash, result: receipt.ReceiptID}
	return in, nil
}

// SummarizeOpenSandboxUsage aggregates billed seconds and memory-MB-seconds for one Workspace.
func (s *MemoryStore) SummarizeOpenSandboxUsage(_ context.Context, accountID, workspaceID string) (OpenSandboxWorkspaceUsageSummary, error) {
	if !isOpaqueReference(accountID) || !isOpaqueReference(workspaceID) {
		return OpenSandboxWorkspaceUsageSummary{}, ErrInvalidReceiptQuery
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	summary := OpenSandboxWorkspaceUsageSummary{AccountID: accountID, WorkspaceID: workspaceID}
	for _, receipt := range s.receipts {
		if receipt.Type != OpenSandboxUsageReceiptType || receipt.AccountID != accountID || receipt.WorkspaceID != workspaceID {
			continue
		}
		rec, err := decodeOpenSandboxUsageReceipt(receipt)
		if err != nil {
			return OpenSandboxWorkspaceUsageSummary{}, err
		}
		summary.TotalExecutions++
		summary.TotalBilledSeconds += rec.BilledSeconds
		summary.TotalMemoryMBSeconds += rec.BilledSeconds * int64(rec.MemoryMB)
		summary.ExecutionIDs = append(summary.ExecutionIDs, rec.ExecutionID)
	}
	return summary, nil
}

func decodeOpenSandboxUsageReceipt(receipt Receipt) (OpenSandboxUsageReceipt, error) {
	exec := receipt.Execution
	billed, okB := integerValue(exec["billedSeconds"])
	mem, okM := integerValue(exec["memoryMb"])
	startedRaw, _ := exec["startedAt"].(string)
	endedRaw, _ := exec["endedAt"].(string)
	startedAt, errS := time.Parse(time.RFC3339Nano, startedRaw)
	endedAt, errE := time.Parse(time.RFC3339Nano, endedRaw)
	if !okB || !okM || errS != nil || errE != nil {
		return OpenSandboxUsageReceipt{}, ErrInvalidReceiptInput
	}
	execID, _ := exec["executionId"].(string)
	sessID, _ := exec["sessionId"].(string)
	podName, _ := exec["sandboxPodName"].(string)
	return OpenSandboxUsageReceipt{
		ReceiptID:      receipt.ReceiptID,
		AccountID:      receipt.AccountID,
		WorkspaceID:    receipt.WorkspaceID,
		ExecutionID:    execID,
		SessionID:      sessID,
		SandboxPodName: podName,
		BilledSeconds:  billed,
		MemoryMB:       int32(mem),
		StartedAt:      startedAt,
		EndedAt:        endedAt,
		CreatedAt:      receipt.CreatedAt,
	}, nil
}

// RecordOpenSandboxUsageReceipt appends an immutable, idempotent execution receipt to PostgresStore.
func (s *PostgresStore) RecordOpenSandboxUsageReceipt(ctx context.Context, in OpenSandboxUsageReceipt) (OpenSandboxUsageReceipt, error) {
	in.AccountID = strings.TrimSpace(in.AccountID)
	in.WorkspaceID = strings.TrimSpace(in.WorkspaceID)
	in.ExecutionID = strings.TrimSpace(in.ExecutionID)
	in.SandboxPodName = strings.TrimSpace(in.SandboxPodName)
	in.SessionID = strings.TrimSpace(in.SessionID)
	if err := validateOpenSandboxUsageReceipt(in); err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	payloadHash, err := openSandboxUsagePayloadHash(in)
	if err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	idemKey := OpenSandboxUsageReceiptType + ":exec:" + in.ExecutionID

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, idemKey); err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	var existingID, existingHash, payload string
	var existingCreatedAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT id, request_hash, payload_json, created_at FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, idemKey, OpenSandboxUsageReceiptType).Scan(&existingID, &existingHash, &payload, &existingCreatedAt)
	if err == nil {
		if existingHash != payloadHash {
			return OpenSandboxUsageReceipt{}, ErrIdempotencyConflict
		}
		var stored receiptPayload
		if err := json.Unmarshal([]byte(payload), &stored); err != nil {
			return OpenSandboxUsageReceipt{}, err
		}
		out, err := decodeOpenSandboxUsageReceipt(Receipt{ReceiptInput: stored.ReceiptInput, ReceiptID: existingID, CreatedAt: existingCreatedAt})
		if err != nil {
			return OpenSandboxUsageReceipt{}, err
		}
		out.Replayed = true
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return OpenSandboxUsageReceipt{}, err
	}

	now := s.now()
	in.ReceiptID = openSandboxReceiptID(in.AccountID, in.WorkspaceID, in.ExecutionID)
	in.CreatedAt = now
	stored := receiptPayload{
		ReceiptInput: toOpenSandboxReceiptInput(in),
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_receipts (id,receipt_type,status,organization_id,workspace_id,payload_json,idempotency_key,request_hash,created_at) VALUES ($1,$2,'completed',$3,$4,$5,$6,$7,$8)`,
		in.ReceiptID, OpenSandboxUsageReceiptType, in.AccountID, in.WorkspaceID, string(encoded), idemKey, payloadHash, now); err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	if err := tx.Commit(); err != nil {
		return OpenSandboxUsageReceipt{}, err
	}
	return in, nil
}
