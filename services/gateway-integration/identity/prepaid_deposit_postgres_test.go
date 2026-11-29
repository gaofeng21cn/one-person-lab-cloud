package identity_test

import (
	"context"
	"errors"
	"os"
	"testing"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

// gatewayDepositStore installs the real Gateway migrations on the gateway owner
// database, so the money row the v1.0 money mode writes is the real one.
func gatewayDepositStore(t *testing.T) *identity.GatewayStore {
	t.Helper()
	ctx := t.Context()
	dsn := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	h, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{AdminDSN: dsn, Owner: "gateway", Database: "opl_gateway", SchemaOwnerRole: "opl_gateway_owner", WriterRole: "opl_gateway_writer", RuntimeRole: "opl_gateway_runtime"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	source, err := gatewaymigrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Install(ctx, h.OwnerDSN, h.DatabaseName(), source); err != nil {
		t.Fatal(err)
	}
	db, err := h.Open(ctx, h.RuntimeDSN, h.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := identity.NewGatewayStore(db)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// TestPrepaidDepositWalletPurposesPostgres proves the v1.0 money mode's two
// wallet purposes are recorded on the money row and read back as the contract
// enums: the opening deposit charge and the settlement refund of the unused
// whole days of a stopped deposit.
func TestPrepaidDepositWalletPurposesPostgres(t *testing.T) {
	store := gatewayDepositStore(t)
	ctx := t.Context()
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO gateway.tenant_wallet_bindings(id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at)
		VALUES ('bind-deposit', 'tenant-deposit', '77', 'd', 'v', now())`); err != nil {
		t.Fatal(err)
	}

	charge, replayed, err := store.ReserveWalletOperation(ctx, identity.WalletRecord{
		ID:                 "wop-deposit",
		TenantID:           "tenant-deposit",
		WorkspaceID:        "ws-deposit",
		WalletBindingID:    "bind-deposit",
		Kind:               "charge",
		AmountUSDMicros:    3_000_000,
		BusinessKey:        "biz-deposit",
		RequestFingerprint: "fp-deposit",
		Purpose:            "prepaid_deposit",
	})
	if err != nil || replayed {
		t.Fatalf("reserve deposit charge: rec=%+v replayed=%v err=%v", charge, replayed, err)
	}
	if identity.WalletOperationMessage(charge).GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_PREPAID_DEPOSIT {
		t.Fatalf("the deposit charge did not carry the deposit purpose: %+v", identity.WalletOperationMessage(charge))
	}
	if _, err := store.SettleWalletOperation(ctx, "wop-deposit", "confirmed", "ext-deposit", "rcpt-deposit", ""); err != nil {
		t.Fatalf("settle deposit charge: %v", err)
	}

	settlement := identity.WalletRecord{
		ID:                   "wop-settlement",
		TenantID:             "tenant-deposit",
		WorkspaceID:          "ws-deposit",
		Kind:                 "refund",
		AmountUSDMicros:      1_000_000,
		OriginalOperationID:  "wop-deposit",
		BusinessKey:          "biz-settlement",
		RequestFingerprint:   "fp-settlement",
		RefundEntitlementRef: "stop-ref-1",
		Purpose:              "prepaid_deposit_settlement",
	}
	refund, replayed, err := store.ReserveWalletOperation(ctx, settlement)
	if err != nil || replayed {
		t.Fatalf("reserve settlement refund: rec=%+v replayed=%v err=%v", refund, replayed, err)
	}
	message := identity.WalletOperationMessage(refund)
	if message.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_PREPAID_DEPOSIT_SETTLEMENT {
		t.Fatalf("the settlement refund did not carry the settlement purpose: %+v", message)
	}
	if message.GetOriginalChargeOperationId() != "wop-deposit" {
		t.Fatalf("the settlement refund did not name its original charge: %+v", message)
	}
}

// TestPrepaidDepositSettlementRefundBoundPostgres proves the money fence of the
// settlement: a refund never exceeds the original charge it names once the
// refunds already reserved against that charge are counted, and an idempotent
// replay converges on the one original operation instead of a second refund.
func TestPrepaidDepositSettlementRefundBoundPostgres(t *testing.T) {
	store := gatewayDepositStore(t)
	ctx := t.Context()
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO gateway.tenant_wallet_bindings(id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at)
		VALUES ('bind-deposit', 'tenant-deposit', '77', 'd', 'v', now())`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReserveWalletOperation(ctx, identity.WalletRecord{
		ID:                 "wop-deposit",
		TenantID:           "tenant-deposit",
		WorkspaceID:        "ws-deposit",
		WalletBindingID:    "bind-deposit",
		Kind:               "charge",
		AmountUSDMicros:    3_000_000,
		BusinessKey:        "biz-deposit",
		RequestFingerprint: "fp-deposit",
		Purpose:            "prepaid_deposit",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SettleWalletOperation(ctx, "wop-deposit", "confirmed", "ext-deposit", "rcpt-deposit", ""); err != nil {
		t.Fatal(err)
	}

	settlement := identity.WalletRecord{
		ID:                   "wop-settlement",
		TenantID:             "tenant-deposit",
		WorkspaceID:          "ws-deposit",
		Kind:                 "refund",
		AmountUSDMicros:      2_000_000,
		OriginalOperationID:  "wop-deposit",
		BusinessKey:          "biz-settlement",
		RequestFingerprint:   "fp-settlement",
		RefundEntitlementRef: "stop-ref-1",
		Purpose:              "prepaid_deposit_settlement",
	}
	first, replayed, err := store.ReserveWalletOperation(ctx, settlement)
	if err != nil || replayed {
		t.Fatalf("reserve settlement refund: rec=%+v replayed=%v err=%v", first, replayed, err)
	}

	// The same command replayed converges on the one original operation.
	again, replayed, err := store.ReserveWalletOperation(ctx, settlement)
	if err != nil || !replayed || again.ID != first.ID {
		t.Fatalf("the replayed settlement refund did not converge: rec=%+v replayed=%v err=%v", again, replayed, err)
	}

	// A second settlement refund of the same charge may only return what the
	// original charge still holds.
	over := settlement
	over.ID = "wop-settlement-over"
	over.BusinessKey = "biz-settlement-over"
	over.RequestFingerprint = "fp-settlement-over"
	over.AmountUSDMicros = 1_500_000
	if _, _, err := store.ReserveWalletOperation(ctx, over); !errors.Is(err, identity.ErrGatewayRefundAboveCharge) {
		t.Fatalf("a refund above the original charge = %v, want ErrGatewayRefundAboveCharge", err)
	}
	remaining := settlement
	remaining.ID = "wop-settlement-remaining"
	remaining.BusinessKey = "biz-settlement-remaining"
	remaining.RequestFingerprint = "fp-settlement-remaining"
	remaining.AmountUSDMicros = 1_000_000
	if _, _, err := store.ReserveWalletOperation(ctx, remaining); err != nil {
		t.Fatalf("the remaining refund of the original charge was refused: %v", err)
	}
}
