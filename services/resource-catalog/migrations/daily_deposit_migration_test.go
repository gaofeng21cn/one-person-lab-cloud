package migrations_test

import (
	"context"
	"os"
	"testing"

	"opl-cloud/services/internal/ownerstore/ownerstoretest"
	"opl-cloud/services/resource-catalog/migrations"
)

// TestDailyDepositMigrationConstraintsPostgres proves the v1.0 daily deposit
// migration widens the plan billing mode to the deposit mode and gives the
// price version a published daily price, while the monthly path keeps exactly
// the values it had.
func TestDailyDepositMigrationConstraintsPostgres(t *testing.T) {
	ctx := t.Context()
	admin := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	env, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
		AdminDSN:        admin,
		Owner:           "resource_catalog",
		Database:        "opl_resource_catalog",
		SchemaOwnerRole: "opl_resource_catalog_owner",
		WriterRole:      "opl_resource_catalog_writer",
		RuntimeRole:     "opl_resource_catalog_runtime",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.Close(context.Background()) })

	source, err := migrations.Source()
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

	seedSQL := []string{
		`INSERT INTO resource_catalog.compute_plans(id,name,version_label,provider,provider_profile_ref,region,status,billing_mode,valid_from,published_by,provider_capability_version,provider_specification,vcpus,memory_mib)
		 VALUES('cp-deposit','std','v1','local-docker','prof-1','local','approved','PREPAID_DEPOSIT_DAILY','2026-01-01T00:00:00Z','admin','cap-1','{}'::jsonb,4,8192)`,
		`INSERT INTO resource_catalog.storage_plans(id,name,version_label,provider,provider_profile_ref,region,status,billing_mode,valid_from,published_by,provider_capability_version,provider_specification,capacity_gib,shrink_supported)
		 VALUES('sp-deposit','disk','v1','local-docker','prof-1','local','approved','PREPAID_DEPOSIT_DAILY','2026-01-01T00:00:00Z','admin','cap-1','{}'::jsonb,200,false)`,
	}
	for _, stmt := range seedSQL {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed deposit plan row: %v", err)
		}
	}

	// A billing mode the contract does not name is still refused: the widened
	// check admits the deposit mode, not any mode at all.
	if _, err := db.ExecContext(ctx, `INSERT INTO resource_catalog.compute_plans(id,name,version_label,provider,provider_profile_ref,region,status,billing_mode,valid_from,published_by,provider_capability_version,provider_specification,vcpus,memory_mib)
		 VALUES('cp-bad','std','v1','local-docker','prof-1','local','approved','PREPAID_HOURLY','2026-01-01T00:00:00Z','admin','cap-1','{}'::jsonb,4,8192)`); err == nil {
		t.Fatal("an unknown billing mode passed the plan constraint")
	}

	const priceVersionSQL = `INSERT INTO resource_catalog.price_policy_versions(id,version_label,compute_plan_id,storage_plan_id,compute_monthly_usd_micros,storage_monthly_usd_micros,product_monthly_usd_micros,compute_daily_usd_micros,storage_daily_usd_micros,product_daily_usd_micros,renewal_rules,valid_from,published_by,period_months,plan_change_policy_version)
		VALUES($1,$2,'cp-deposit','sp-deposit',$3,$4,$5,$6,$7,$8,'{"version":"renewal-policy/v1","trigger":"manual_or_explicitly_consented_automatic","months":1,"usesAcceptedPriceSnapshot":true}'::jsonb,$9,'admin',1,'workspace-plan-change-v1')`

	// A deposit price version carries the published daily price and no monthly
	// price, so the two money paths can never be priced from the same version.
	if _, err := db.ExecContext(ctx, priceVersionSQL, "ppv-deposit", "deposit", 0, 0, 0, 100_000, 50_000, 7, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("a daily deposit price version failed the migration constraints: %v", err)
	}
	// A monthly price version keeps its monthly amounts and carries no daily
	// price at all.
	if _, err := db.ExecContext(ctx, priceVersionSQL, "ppv-monthly", "monthly", 50_000_000, 2_580_000, 1, nil, nil, nil, "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("a monthly price version failed the migration constraints: %v", err)
	}

	badVersions := []struct {
		name string
		args []any
	}{
		{"daily_version_with_a_monthly_price", []any{"ppv-bad-1", "bad-1", 50_000_000, 0, 0, 100_000, 50_000, 0, "2026-03-01T00:00:00Z"}},
		{"partially_published_daily_price", []any{"ppv-bad-2", "bad-2", 0, 0, 0, 100_000, nil, nil, "2026-03-02T00:00:00Z"}},
		{"zero_daily_price", []any{"ppv-bad-3", "bad-3", 0, 0, 0, 0, 0, 0, "2026-03-03T00:00:00Z"}},
		{"negative_daily_price", []any{"ppv-bad-4", "bad-4", 0, 0, 0, -1, 50_000, 0, "2026-03-04T00:00:00Z"}},
	}
	for _, tc := range badVersions {
		if _, err := db.ExecContext(ctx, priceVersionSQL, tc.args...); err == nil {
			t.Fatalf("%s unexpectedly passed the price version constraints", tc.name)
		}
	}
}
