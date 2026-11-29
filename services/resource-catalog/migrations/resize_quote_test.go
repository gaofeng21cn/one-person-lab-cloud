package migrations_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"opl-cloud/services/internal/ownerstore/ownerstoretest"
	"opl-cloud/services/resource-catalog/migrations"
)

func TestResizeQuoteMigrationConstraintsPostgres(t *testing.T) {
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
		 VALUES('cp-1','std','v1','local-docker','prof-1','local','approved','PREPAID_MONTHLY','2026-01-01T00:00:00Z','admin','cap-1','{}'::jsonb,4,8192)`,
		`INSERT INTO resource_catalog.storage_plans(id,name,version_label,provider,provider_profile_ref,region,status,billing_mode,valid_from,published_by,provider_capability_version,provider_specification,capacity_gib,shrink_supported)
		 VALUES('sp-1','disk','v1','local-docker','prof-1','local','approved','PREPAID_MONTHLY','2026-01-01T00:00:00Z','admin','cap-1','{}'::jsonb,200,false)`,
		`INSERT INTO resource_catalog.price_policy_versions(id,version_label,compute_plan_id,storage_plan_id,compute_monthly_usd_micros,storage_monthly_usd_micros,product_monthly_usd_micros,renewal_rules,valid_from,published_by,period_months,plan_change_policy_version)
		 VALUES('ppv-1','v1','cp-1','sp-1',10000000,5000000,5000000,'{"version":"renewal-policy/v1","trigger":"manual_or_explicitly_consented_automatic","months":1,"usesAcceptedPriceSnapshot":true}'::jsonb,'2026-01-01T00:00:00Z','admin',1,'workspace-plan-change-v1')`,
		`INSERT INTO resource_catalog.retention_policy_versions(id,version_label,rules,customer_terms,valid_from,published_by,workspace_data_disposition,package_history_disposition,build_history_disposition,tenant_restore_days)
		 VALUES('ret-1','v1','{}'::jsonb,'retain','2026-01-01T00:00:00Z','admin','destroy_after_confirmed_deletion','retain','retain',15)`,
		`INSERT INTO resource_catalog.refund_policy_versions(id,version_label,rules,customer_terms,valid_from,published_by,algorithm,retention_policy_version_id)
		 VALUES('rpv-1','v1','{}'::jsonb,'refund','2026-01-01T00:00:00Z','admin','workspace-delete-refund-v1','ret-1')`,
	}
	for _, stmt := range seedSQL {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed parent row: %v", err)
		}
	}

	digest := "sha256:" + strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO resource_catalog.quotes(
			id,tenant_id,actor_id,purpose,workspace_id,compute_plan_id,storage_plan_id,
			price_policy_version_id,refund_policy_version_id,retention_policy_version_id,
			total_usd_micros,period_start,period_end,input_digest,admission_snapshot,expires_at,
			model_selections,period_months,refund_terms,retention_terms,expected_interruption,
			plan_change_calculation,source_subscription_version
		) VALUES (
			'q-resize-ok','t-1','a-1','resize','ws-1','cp-1','sp-1',
			'ppv-1','rpv-1','ret-1',1000000,'2026-11-01T00:00:00Z','2026-12-01T00:00:00Z',
			$1,'{}'::jsonb,'2026-11-02T00:00:00Z','[]'::jsonb,1,'refund','retain','none_before_period_update',
			'{"kind":"upgrade_immediate"}'::jsonb,1
		)`, digest); err != nil {
		t.Fatalf("valid resize quote failed migration constraints: %v", err)
	}

	// Reject resize without workspace_id, with application_kind, or with non-empty model_selections.
	badStmts := []struct {
		name string
		sql  string
	}{
		{
			name: "missing_workspace_id",
			sql: `INSERT INTO resource_catalog.quotes(
				id,tenant_id,actor_id,purpose,workspace_id,compute_plan_id,storage_plan_id,
				price_policy_version_id,refund_policy_version_id,retention_policy_version_id,
				total_usd_micros,period_start,period_end,input_digest,admission_snapshot,expires_at,
				model_selections,period_months,refund_terms,retention_terms,expected_interruption,
				plan_change_calculation,source_subscription_version
			) VALUES ('q-bad-1','t-1','a-1','resize',NULL,'cp-1','sp-1','ppv-1','rpv-1','ret-1',1000000,'2026-11-01T00:00:00Z','2026-12-01T00:00:00Z',$1,'{}'::jsonb,'2026-11-02T00:00:00Z','[]'::jsonb,1,'refund','retain','none_before_period_update','{"kind":"upgrade_immediate"}'::jsonb,1)`,
		},
		{
			name: "with_application_kind",
			sql: `INSERT INTO resource_catalog.quotes(
				id,tenant_id,actor_id,purpose,workspace_id,application_kind,runtime_version_id,compute_plan_id,storage_plan_id,
				price_policy_version_id,refund_policy_version_id,retention_policy_version_id,
				total_usd_micros,period_start,period_end,input_digest,admission_snapshot,expires_at,
				model_selections,period_months,refund_terms,retention_terms,expected_interruption,
				plan_change_calculation,source_subscription_version
			) VALUES ('q-bad-2','t-1','a-1','resize','ws-1','opl_app','rt-1','cp-1','sp-1','ppv-1','rpv-1','ret-1',1000000,'2026-11-01T00:00:00Z','2026-12-01T00:00:00Z',$1,'{}'::jsonb,'2026-11-02T00:00:00Z','[]'::jsonb,1,'refund','retain','none_before_period_update','{"kind":"upgrade_immediate"}'::jsonb,1)`,
		},
		{
			name: "non_empty_model_selections",
			sql: `INSERT INTO resource_catalog.quotes(
				id,tenant_id,actor_id,purpose,workspace_id,compute_plan_id,storage_plan_id,
				price_policy_version_id,refund_policy_version_id,retention_policy_version_id,
				total_usd_micros,period_start,period_end,input_digest,admission_snapshot,expires_at,
				model_selections,period_months,refund_terms,retention_terms,expected_interruption,
				plan_change_calculation,source_subscription_version
			) VALUES ('q-bad-3','t-1','a-1','resize','ws-1','cp-1','sp-1','ppv-1','rpv-1','ret-1',1000000,'2026-11-01T00:00:00Z','2026-12-01T00:00:00Z',$1,'{}'::jsonb,'2026-11-02T00:00:00Z','[{"slot":"default"}]'::jsonb,1,'refund','retain','none_before_period_update','{"kind":"upgrade_immediate"}'::jsonb,1)`,
		},
	}
	for _, tc := range badStmts {
		if _, err := db.ExecContext(ctx, tc.sql, digest); err == nil {
			t.Fatalf("%s unexpectedly passed quote constraints", tc.name)
		}
	}
}
