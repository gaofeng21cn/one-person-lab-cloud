package ledger

import (
	"errors"
	"testing"
	"time"
)

func TestOpenSandboxUsageReceiptRecordIdempotencyAndAggregation(t *testing.T) {
	ctx := t.Context()
	store := NewMemoryStore()
	start := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)

	r1, err := store.RecordOpenSandboxUsageReceipt(ctx, OpenSandboxUsageReceipt{
		AccountID:      "acct-1",
		WorkspaceID:    "ws-1",
		ExecutionID:    "exec-001",
		SessionID:      "sess-001",
		SandboxPodName: "opl-sbx-001",
		BilledSeconds:  12,
		MemoryMB:       512,
		StartedAt:      start,
		EndedAt:        start.Add(12 * time.Second),
	})
	if err != nil {
		t.Fatalf("record r1 failed: %v", err)
	}
	if r1.Replayed || r1.ReceiptID == "" {
		t.Fatalf("unexpected r1: %+v", r1)
	}

	// Identical replay returns same receipt with Replayed=true.
	replay, err := store.RecordOpenSandboxUsageReceipt(ctx, OpenSandboxUsageReceipt{
		AccountID:      "acct-1",
		WorkspaceID:    "ws-1",
		ExecutionID:    "exec-001",
		SessionID:      "sess-001",
		SandboxPodName: "opl-sbx-001",
		BilledSeconds:  12,
		MemoryMB:       512,
		StartedAt:      start,
		EndedAt:        start.Add(12 * time.Second),
	})
	if err != nil || !replay.Replayed || replay.ReceiptID != r1.ReceiptID {
		t.Fatalf("expected idempotent replay, got %+v err=%v", replay, err)
	}

	// Conflicting payload or cross-workspace executionId reuse fails closed.
	_, err = store.RecordOpenSandboxUsageReceipt(ctx, OpenSandboxUsageReceipt{
		AccountID:      "acct-1",
		WorkspaceID:    "ws-2",
		ExecutionID:    "exec-001",
		SessionID:      "sess-001",
		SandboxPodName: "opl-sbx-001",
		BilledSeconds:  12,
		MemoryMB:       512,
		StartedAt:      start,
		EndedAt:        start.Add(12 * time.Second),
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	// Record second execution in same Workspace and one in another Workspace.
	if _, err := store.RecordOpenSandboxUsageReceipt(ctx, OpenSandboxUsageReceipt{
		AccountID:      "acct-1",
		WorkspaceID:    "ws-1",
		ExecutionID:    "exec-002",
		SessionID:      "sess-002",
		SandboxPodName: "opl-sbx-002",
		BilledSeconds:  8,
		MemoryMB:       1024,
		StartedAt:      start,
		EndedAt:        start.Add(8 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordOpenSandboxUsageReceipt(ctx, OpenSandboxUsageReceipt{
		AccountID:      "acct-1",
		WorkspaceID:    "ws-other",
		ExecutionID:    "exec-003",
		SessionID:      "sess-003",
		SandboxPodName: "opl-sbx-003",
		BilledSeconds:  99,
		MemoryMB:       512,
		StartedAt:      start,
		EndedAt:        start.Add(99 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	summary, err := store.SummarizeOpenSandboxUsage(ctx, "acct-1", "ws-1")
	if err != nil {
		t.Fatal(err)
	}
	if summary.TotalExecutions != 2 || summary.TotalBilledSeconds != 20 || summary.TotalMemoryMBSeconds != 12*512+8*1024 {
		t.Fatalf("unexpected workspace summary: %+v", summary)
	}
}

func TestOpenSandboxUsageReceiptValidation(t *testing.T) {
	ctx := t.Context()
	store := NewMemoryStore()
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)

	_, err := store.RecordOpenSandboxUsageReceipt(ctx, OpenSandboxUsageReceipt{
		AccountID:      "acct-1",
		WorkspaceID:    "ws-1",
		ExecutionID:    "exec-bad",
		SandboxPodName: "opl-sbx-bad",
		BilledSeconds:  0,
		MemoryMB:       512,
		StartedAt:      now,
		EndedAt:        now,
	})
	if !errors.Is(err, ErrInvalidReceiptInput) {
		t.Fatalf("expected ErrInvalidReceiptInput for zero billed seconds, got %v", err)
	}
}
