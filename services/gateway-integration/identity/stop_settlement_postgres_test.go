package identity_test

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	api "opl-cloud/packages/contracts/go/api"
)

// issueStopGrant issues an accepted-operation grant that names the stop
// settlement refund action, so a test can prove which obligation's authority
// may carry it.
func issueStopGrant(t *testing.T, db *sql.DB, grantID, operationID, workspaceID, acceptedAction string, allowedActions []string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO tenant.accepted_operation_grants
		(id,scope_type,tenant_id,actor_id,accepted_operation_owner,accepted_operation_id,accepted_action,resource_id,accepted_permission_version,allowed_actions,issued_at,mode)
		VALUES($1,'tenant','tenant-coord','101','workspace',$2,$3,$4,1,$5,$6,'continue_original')`,
		grantID, operationID, strings.ToUpper(acceptedAction), workspaceID,
		allowedActions,
		time.Now().Add(-time.Minute).UTC()); err != nil {
		t.Fatal(err)
	}
}

// TestStopSettlementRefundNamesExactlyOneConfirmedReversal proves the settlement
// refund command names exactly one confirmed reversal - a deletion receipt, a
// renewal rejection or the confirmed stop of a prepaid deposit. A command that
// names none or more than one is refused before any money is touched.
func TestStopSettlementRefundNamesExactlyOneConfirmedReversal(t *testing.T) {
	stub := &gatewayWalletStub{}
	_, tenantDB, cookie, console, workspace := coordinationSystem(t, stub)
	issueGrant(t, tenantDB, "grant-workspace", "op-1", "ws-1", "createworkspace")
	if _, err := console.BindWallet(t.Context(), &api.WalletBindingCommand{Context: platformCaller("bind", cookie), TargetTenantId: "tenant-coord", BillingSub2ApiUserId: "77", AuthorizationReceiptId: "auth-receipt-1"}); err != nil {
		t.Fatalf("bind wallet: %v", err)
	}
	charge, err := workspace.Debit(t.Context(), &api.WalletDebitCommand{Context: grantedCaller("charge", "grant-workspace"), WorkspaceId: "ws-1", ObligationId: "op-1", QuoteAcceptanceId: "qa-1", AmountUsdMicros: 3_000_000, Currency: "USD"})
	if err != nil {
		t.Fatalf("debit: %v", err)
	}

	command := func(step string, command *api.WalletRefundCommand) *api.WalletRefundCommand {
		command.Context = grantedCaller(step, "grant-workspace")
		return command
	}
	base := func() *api.WalletRefundCommand {
		return &api.WalletRefundCommand{
			WorkspaceId: "ws-1", OriginalWalletOperationId: charge.GetId(), AmountUsdMicros: 1_000_000,
			RefundPolicyVersionId: "refund-policy-v1",
		}
	}

	none := base()
	if _, err := workspace.Refund(t.Context(), command("refund-none", none)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a refund without a confirmed reversal = %v, want InvalidArgument", err)
	}
	two := base()
	two.ConfirmedDeletionReceiptId = "deletion-1"
	two.ConfirmedStopSettlementReference = "stop-1"
	if _, err := workspace.Refund(t.Context(), command("refund-two", two)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a refund with two confirmed reversals = %v, want InvalidArgument", err)
	}
	renewal := base()
	renewal.ConfirmedRenewalRejectionReference = "renewal-1"
	renewal.ConfirmedStopSettlementReference = "stop-1"
	if _, err := workspace.Refund(t.Context(), command("refund-renewal-and-stop", renewal)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a refund with a renewal rejection and a stop = %v, want InvalidArgument", err)
	}
}

// TestStopSettlementRefundIsNotReachableFromAnotherObligation proves the stop
// settlement refund carries its own authority: it is refused under the launch
// obligation's grant even when that grant names the settlement action, because
// only the stop obligation may settle a deposit.
func TestStopSettlementRefundIsNotReachableFromAnotherObligation(t *testing.T) {
	stub := &gatewayWalletStub{}
	_, tenantDB, cookie, console, workspace := coordinationSystem(t, stub)
	issueStopGrant(t, tenantDB, "grant-stop-named", "op-1", "ws-1", "createworkspace", []string{"CHARGEACCEPTEDOBLIGATION", "READWALLETACTION", "REFUNDSTOPREFUND"})
	if _, err := console.BindWallet(t.Context(), &api.WalletBindingCommand{Context: platformCaller("bind", cookie), TargetTenantId: "tenant-coord", BillingSub2ApiUserId: "77", AuthorizationReceiptId: "auth-receipt-1"}); err != nil {
		t.Fatalf("bind wallet: %v", err)
	}
	charge, err := workspace.Debit(t.Context(), &api.WalletDebitCommand{Context: grantedCaller("charge", "grant-stop-named"), WorkspaceId: "ws-1", ObligationId: "op-1", QuoteAcceptanceId: "qa-1", AmountUsdMicros: 3_000_000, Currency: "USD"})
	if err != nil {
		t.Fatalf("debit: %v", err)
	}
	refund := &api.WalletRefundCommand{
		Context: grantedCaller("settle", "grant-stop-named"), WorkspaceId: "ws-1",
		OriginalWalletOperationId: charge.GetId(), AmountUsdMicros: 1_000_000,
		RefundPolicyVersionId: "refund-policy-v1", ConfirmedStopSettlementReference: "stop-ref-1",
	}
	if _, err := workspace.Refund(t.Context(), refund); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a stop settlement under the launch obligation = %v, want PermissionDenied", err)
	}
	if stub.adjustments != 1 {
		t.Fatalf("the refused settlement moved money: adjustments=%d", stub.adjustments)
	}
}
