package gatewaymigrations_test

import (
	"context"
	"os"
	"testing"

	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

// TestPrepaidDepositPurposeConstraintsPostgres proves the v1.0 money mode's two
// wallet purposes are accepted on the money row and are bound to the shape of
// the money they name: a deposit is a charge, and a settlement refund names the
// original charge it settles and the confirmed stop it settles against.
func TestPrepaidDepositPurposeConstraintsPostgres(t *testing.T) {
	ctx := t.Context()
	admin := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	env, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
		AdminDSN:        admin,
		Owner:           "gateway",
		Database:        "opl_gateway",
		SchemaOwnerRole: "opl_gateway_owner",
		WriterRole:      "opl_gateway_writer",
		RuntimeRole:     "opl_gateway_runtime",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.Close(context.Background()) })

	source, err := gatewaymigrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Install(ctx, env.OwnerDSN, env.DatabaseName(), source); err != nil {
		t.Fatal(err)
	}
	db, err := env.Open(ctx, env.RuntimeDSN, env.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	if _, err := db.ExecContext(ctx, `INSERT INTO gateway.tenant_wallet_bindings(id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at)
		VALUES ('bind-deposit', 'tenant-deposit', '77', 'd', 'v', now())`); err != nil {
		t.Fatal(err)
	}

	const insertWalletOperation = `INSERT INTO gateway.wallet_operations(id, tenant_id, wallet_binding_id, workspace_id, kind, status, amount_usd_micros, original_wallet_operation_id, business_idempotency_key, request_fingerprint, refund_entitlement_ref, purpose, created_at, updated_at)
		VALUES ($1,'tenant-deposit','bind-deposit','ws-deposit',$2,'requested',$3,$4,$5,$6,$7,$8,now(),now())`

	// The opening deposit charge carries its own purpose.
	if _, err := db.ExecContext(ctx, insertWalletOperation, "wop-deposit", "charge", 3_000_000, nil, "biz-deposit", "fp-deposit", nil, "prepaid_deposit"); err != nil {
		t.Fatalf("a prepaid deposit charge failed the migration constraints: %v", err)
	}
	// The settlement refund names the original charge and the confirmed stop.
	if _, err := db.ExecContext(ctx, insertWalletOperation, "wop-settlement", "refund", 1_000_000, "wop-deposit", "biz-settlement", "fp-settlement", "stop-ref-1", "prepaid_deposit_settlement"); err != nil {
		t.Fatalf("a prepaid deposit settlement refund failed the migration constraints: %v", err)
	}

	badRows := []struct {
		name string
		args []any
	}{
		{"unknown_purpose", []any{"wop-bad-1", "charge", 1_000_000, nil, "biz-bad-1", "fp-bad-1", nil, "prepaid_hourly"}},
		{"deposit_purpose_on_a_refund", []any{"wop-bad-2", "refund", 1_000_000, "wop-deposit", "biz-bad-2", "fp-bad-2", "stop-ref-2", "prepaid_deposit"}},
		{"settlement_without_the_confirmed_stop", []any{"wop-bad-3", "refund", 1_000_000, "wop-deposit", "biz-bad-3", "fp-bad-3", nil, "prepaid_deposit_settlement"}},
		{"settlement_without_the_original_charge", []any{"wop-bad-4", "refund", 1_000_000, nil, "biz-bad-4", "fp-bad-4", "stop-ref-4", "prepaid_deposit_settlement"}},
	}
	for _, tc := range badRows {
		if _, err := db.ExecContext(ctx, insertWalletOperation, tc.args...); err == nil {
			t.Fatalf("%s unexpectedly passed the wallet operation constraints", tc.name)
		}
	}
}
