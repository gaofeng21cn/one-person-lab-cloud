package identity_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

// gatewayStoreSystem installs the real Gateway migrations on a distinct owner
// connection. The Tenant connection cannot read or write this database.
func gatewayStoreSystem(t *testing.T) *identity.GatewayStore {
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
	if err = h.Install(ctx, h.OwnerDSN, h.DatabaseName(), source); err != nil {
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

func TestReadActiveWalletBindingsBySubjectsPostgres(t *testing.T) {
	store := gatewayStoreSystem(t)
	ctx := t.Context()
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO gateway.tenant_wallet_bindings(id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at, revoked_at)
		VALUES
			('b-active', 'tenant-201', '201', 'd', 'v', now(), NULL),
			('b-revoked', 'tenant-202', '202', 'd', 'v', now(), now())`); err != nil {
		t.Fatal(err)
	}
	bindings, err := store.ReadActiveWalletBindingsBySubjects(ctx, []string{"", "201", "201", "202", "999"})
	if err != nil {
		t.Fatalf("ReadActiveWalletBindingsBySubjects failed: %v", err)
	}
	if len(bindings) != 1 || bindings["201"] != "tenant-201" {
		t.Fatalf("expected only active binding for 201, got %+v", bindings)
	}
	empty, err := store.ReadActiveWalletBindingsBySubjects(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty map for nil subjects, got %+v err=%v", empty, err)
	}
}

func TestReserveWalletOperationD17ColumnsAndLimitPostgres(t *testing.T) {
	store := gatewayStoreSystem(t)
	ctx := t.Context()
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO gateway.tenant_wallet_bindings(id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at)
		VALUES ('bind-d17', 'tenant-d17', '301', 'd', 'v', now())`); err != nil {
		t.Fatal(err)
	}
	covStart := time.Date(2026, 11, 10, 12, 30, 0, 0, time.UTC)
	covEnd := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	chargeRec := identity.WalletRecord{
		ID:                 "wop-supp-1",
		TenantID:           "tenant-d17",
		WorkspaceID:        "ws-d17",
		WalletBindingID:    "bind-d17",
		Kind:               "charge",
		AmountUSDMicros:    2_500_000,
		BusinessKey:        "biz-supp-1",
		RequestFingerprint: "fp-supp-1",
		Purpose:            "upgrade_supplement",
		PlanChangeID:       "pc-1",
		CoverageStart:      covStart,
		CoverageEnd:        covEnd,
	}
	reserved, replayed, err := store.ReserveWalletOperation(ctx, chargeRec)
	if err != nil || replayed || reserved.PlanChangeID != "pc-1" || !reserved.CoverageStart.Equal(covStart) || !reserved.CoverageEnd.Equal(covEnd) {
		t.Fatalf("unexpected upgrade_supplement reserve: rec=%+v replayed=%v err=%v", reserved, replayed, err)
	}
	msg := identity.WalletOperationMessage(reserved)
	if msg.GetPlanChangeId() != "pc-1" || msg.GetCoverageStartMilliseconds() != covStart.UnixMilli() || msg.GetCoverageEndMilliseconds() != covEnd.UnixMilli() || msg.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_UPGRADE_SUPPLEMENT {
		t.Fatalf("unexpected WalletOperationMessage for upgrade_supplement: %+v", msg)
	}
	if _, err := store.SettleWalletOperation(ctx, "wop-supp-1", "confirmed", "ext-supp-1", "rcpt-supp-1", ""); err != nil {
		t.Fatalf("settle upgrade_supplement: %v", err)
	}

	snap := []byte(`{"policyVersion":"plan-change-v1","planChangeId":"pc-1","amountUsdMicros":"2500000"}`)
	refundRec := identity.WalletRecord{
		ID:                        "wop-ref-1",
		TenantID:                  "tenant-d17",
		WorkspaceID:               "ws-d17",
		Kind:                      "refund",
		AmountUSDMicros:           2_500_000,
		OriginalOperationID:       "wop-supp-1",
		BusinessKey:               "biz-ref-1",
		RequestFingerprint:        "fp-ref-1",
		RefundEntitlementRef:      "ent-pc-1",
		Purpose:                   "upgrade_failure_full",
		PlanChangeID:              "pc-1",
		CoverageStart:             covStart,
		CoverageEnd:               covEnd,
		RefundEntitlementSnapshot: snap,
	}
	gotRefund, replayed, err := store.ReserveWalletOperation(ctx, refundRec)
	if err != nil || replayed || string(gotRefund.RefundEntitlementSnapshot) == "" {
		t.Fatalf("unexpected upgrade_failure_full reserve: rec=%+v replayed=%v err=%v", gotRefund, replayed, err)
	}
	readBack, err := store.ReadWalletOperation(ctx, "wop-ref-1")
	if err != nil || readBack.PlanChangeID != "pc-1" || len(readBack.RefundEntitlementSnapshot) == 0 {
		t.Fatalf("unexpected ReadWalletOperation roundtrip: rec=%+v err=%v", readBack, err)
	}
	overRefund := refundRec
	overRefund.ID = "wop-ref-over"
	overRefund.BusinessKey = "biz-ref-over"
	overRefund.AmountUSDMicros = 1
	if _, _, err := store.ReserveWalletOperation(ctx, overRefund); !errors.Is(err, identity.ErrGatewayWalletConflict) {
		t.Fatalf("expected ErrGatewayWalletConflict on over-refund, got %v", err)
	}
}

func TestWalletOperationTerminalMonotonicPostgres(t *testing.T) {
	store := gatewayStoreSystem(t)
	ctx := t.Context()
	if _, err := store.DB().ExecContext(ctx, `
		INSERT INTO gateway.tenant_wallet_bindings(id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at)
		VALUES ('bind-mono', 'tenant-mono', '401', 'd', 'v', now())`); err != nil {
		t.Fatal(err)
	}
	charge := identity.WalletRecord{
		ID: "charge-mono", TenantID: "tenant-mono", WorkspaceID: "ws-mono", WalletBindingID: "bind-mono",
		Kind: "charge", AmountUSDMicros: 100, BusinessKey: "charge-mono", RequestFingerprint: "fp-charge-mono", Purpose: "base_period",
	}
	if _, _, err := store.ReserveWalletOperation(ctx, charge); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SettleWalletOperation(ctx, charge.ID, "confirmed", "ext-charge-mono", "rcpt-charge-mono", ""); err != nil {
		t.Fatal(err)
	}
	// Idempotent replay of identical terminal state succeeds.
	if same, err := store.SettleWalletOperation(ctx, charge.ID, "confirmed", "ext-charge-mono", "rcpt-charge-mono", ""); err != nil || same.Status != "confirmed" {
		t.Fatalf("idempotent confirm replay failed: rec=%+v err=%v", same, err)
	}
	// Overwriting confirmed with rejected, unknown, or a different external_reference is rejected.
	for _, tc := range []struct{ status, ext string }{
		{"rejected", ""},
		{"unknown", ""},
		{"confirmed", "ext-other"},
	} {
		if _, err := store.SettleWalletOperation(ctx, charge.ID, tc.status, tc.ext, "", ""); !errors.Is(err, identity.ErrGatewayWalletTerminalTransition) {
			t.Fatalf("expected ErrGatewayWalletTerminalTransition for confirmed -> (%s,%s), got %v", tc.status, tc.ext, err)
		}
	}

	r1 := identity.WalletRecord{
		ID: "refund-mono-1", TenantID: "tenant-mono", WorkspaceID: "ws-mono", Kind: "refund",
		AmountUSDMicros: 100, OriginalOperationID: charge.ID, BusinessKey: "refund-mono-1",
		RequestFingerprint: "fp-r1", RefundEntitlementRef: "ent-r1", Purpose: "base_period_delete",
		RefundEntitlementSnapshot: []byte(`{"ok":true}`),
	}
	if _, _, err := store.ReserveWalletOperation(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SettleWalletOperation(ctx, r1.ID, "rejected", "", "", "GATEWAY_REFUSED"); err != nil {
		t.Fatal(err)
	}
	// Once rejected, a late reconciliation attempt must fail closed instead of resurrecting r1.
	if _, err := store.SettleWalletOperation(ctx, r1.ID, "confirmed", "ext-late-r1", "rcpt-late-r1", ""); !errors.Is(err, identity.ErrGatewayWalletTerminalTransition) {
		t.Fatalf("expected ErrGatewayWalletTerminalTransition for rejected -> confirmed, got %v", err)
	}
	// Database trigger also blocks direct SQL mutation out of terminal status.
	if _, err := store.DB().ExecContext(ctx, `UPDATE gateway.wallet_operations SET status='confirmed', external_reference='ext-direct', confirmed_at=now() WHERE id=$1`, r1.ID); err == nil {
		t.Fatal("expected PostgreSQL terminal monotonic trigger to reject rejected -> confirmed UPDATE")
	}
	got, err := store.ReadWalletOperation(ctx, r1.ID)
	if err != nil || got.Status != "rejected" {
		t.Fatalf("expected r1 to remain rejected, got %+v err=%v", got, err)
	}
}
