package launch

import (
	"encoding/json"
	"testing"
	"time"

	contracts "opl-cloud/packages/contracts/go"
	"opl-cloud/services/internal/ownerstore"
)

func TestSM042ServerlessStopAndDeleteRefundConservation(t *testing.T) {
	fulfilledAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	deletedAt := fulfilledAt.Add(10*24*time.Hour + 6*time.Hour) // 11th whole day used -> 19 unused days out of 30

	// 1. A SERVERLESS_CEILING Workspace whose active period already settled via
	// stop_settlements (stopCount > 0) MUST return 0 additional deletion refund.
	stoppedOrder := deletionOrder{
		BillingMode:             serverlessCeiling,
		PeriodDays:              30,
		OriginalChargeUSDMicros: 30_000_000,
	}
	gotAfterStop, err := computeDeletionRefundPolicy(stoppedOrder, fulfilledAt, deletedAt, 1, 19_000_000)
	if err != nil {
		t.Fatalf("computeDeletionRefundPolicy after stop failed: %v", err)
	}
	if gotAfterStop != 0 {
		t.Fatalf("expected 0 deletion refund after stop settlement, got %d", gotAfterStop)
	}

	// 2. An active SERVERLESS_CEILING Workspace deleted directly without stopping
	// first (stopCount == 0) settles exact whole-day ceiling share via ServerlessStopRefundMicros.
	gotDirectDelete, err := computeDeletionRefundPolicy(stoppedOrder, fulfilledAt, deletedAt, 0, 0)
	if err != nil {
		t.Fatalf("computeDeletionRefundPolicy direct serverless delete failed: %v", err)
	}
	_, _, wantServerlessRefund, err := contracts.ServerlessStopRefundMicros(30_000_000, 30, fulfilledAt, deletedAt)
	if err != nil {
		t.Fatalf("ServerlessStopRefundMicros failed: %v", err)
	}
	if gotDirectDelete != wantServerlessRefund || gotDirectDelete != 19_000_000 {
		t.Fatalf("direct serverless deletion refund = %d, want %d (19_000_000)", gotDirectDelete, wantServerlessRefund)
	}

	// 3. Universal conservation invariant: total refund across prior stop settlement
	// and deletion refund NEVER exceeds OriginalChargeUSDMicros.
	monthlyOrder := deletionOrder{
		BillingMode:             "PREPAID_MONTHLY",
		OriginalChargeUSDMicros: 30_000_000,
	}
	gotCapped, err := computeDeletionRefundPolicy(monthlyOrder, fulfilledAt, deletedAt, 0, 25_000_000)
	if err != nil {
		t.Fatalf("computeDeletionRefundPolicy capped failed: %v", err)
	}
	if gotCapped > 5_000_000 {
		t.Fatalf("conservation violated: deletion refund %d + prior settled 25_000_000 > 30_000_000", gotCapped)
	}
}

func TestSM053ServerlessPreMutationFailureRollbackStatus(t *testing.T) {
	// 1. restore_workspace rolls back restoring -> archived_cold
	rbRestore, ok := serverlessRollbackWorkspaceStatus(ownerstore.Operation{Kind: restoreWorkspaceKind}, []byte(`{}`))
	if !ok || rbRestore != "archived_cold" {
		t.Fatalf("restore_workspace rollback = (%q, %v), want (archived_cold, true)", rbRestore, ok)
	}

	// 2. stop_workspace rolls back updating -> active ONLY before ServerlessStop is recorded
	rbStopPre, ok := serverlessRollbackWorkspaceStatus(ownerstore.Operation{Kind: stopWorkspaceKind}, []byte(`{}`))
	if !ok || rbStopPre != "active" {
		t.Fatalf("stop_workspace pre-stop rollback = (%q, %v), want (active, true)", rbStopPre, ok)
	}
	withStopRaw, _ := json.Marshal(orderResult{ServerlessStop: json.RawMessage(`{"podAbsent":true}`)})
	if rbStopPost, ok := serverlessRollbackWorkspaceStatus(ownerstore.Operation{Kind: stopWorkspaceKind}, withStopRaw); ok || rbStopPost != "" {
		t.Fatalf("stop_workspace post-stop must not roll back to active, got (%q, %v)", rbStopPost, ok)
	}

	// 3. archive_workspace rolls back archiving -> stopped_hot (or active) ONLY before ServerlessStop/ServerlessArchive
	hotInput, _ := json.Marshal(acceptedOrder{Serverless: &serverlessOrder{State: "stopped_hot"}})
	rbArchiveHot, ok := serverlessRollbackWorkspaceStatus(ownerstore.Operation{Kind: archiveWorkspaceKind, AcceptedInput: hotInput}, []byte(`{}`))
	if !ok || rbArchiveHot != "stopped_hot" {
		t.Fatalf("archive_workspace pre-archive rollback from stopped_hot = (%q, %v), want (stopped_hot, true)", rbArchiveHot, ok)
	}
	activeInput, _ := json.Marshal(acceptedOrder{Serverless: &serverlessOrder{State: "active"}})
	rbArchiveActive, ok := serverlessRollbackWorkspaceStatus(ownerstore.Operation{Kind: archiveWorkspaceKind, AcceptedInput: activeInput}, []byte(`{}`))
	if !ok || rbArchiveActive != "active" {
		t.Fatalf("archive_workspace pre-archive rollback from active = (%q, %v), want (active, true)", rbArchiveActive, ok)
	}
	withArchiveRaw, _ := json.Marshal(orderResult{ServerlessArchive: json.RawMessage(`{"archiveObjectKey":"k1"}`)})
	if rbArchivePost, ok := serverlessRollbackWorkspaceStatus(ownerstore.Operation{Kind: archiveWorkspaceKind, AcceptedInput: hotInput}, withArchiveRaw); ok || rbArchivePost != "" {
		t.Fatalf("archive_workspace post-archive must not roll back, got (%q, %v)", rbArchivePost, ok)
	}
}
