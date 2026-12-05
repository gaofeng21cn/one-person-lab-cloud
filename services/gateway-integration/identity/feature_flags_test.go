package identity

import (
	"context"
	"testing"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/featurecatalog"
	"opl-cloud/services/gateway-integration/usagearchive"
)

func TestFeatureStatesPrecedenceAndPrerequisites(t *testing.T) {
	svc := &Service{}
	svc.ConfigureFeatureFlags(func(key string) string {
		switch key {
		case "OPL_FEATURE_OIDC_PROVIDER":
			return "true"
		case "OPL_FEATURE_OIDC_DYNAMIC_REGISTRATION":
			return "true"
		case "OPL_FEATURE_ANNOUNCEMENTS":
			return "false"
		}
		return ""
	})
	states, err := svc.featureFlagStore().states(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if states["usage_archive_export"].ConfigSource != "unconfigured" || states["usage_archive_export"].Enabled {
		t.Fatalf("usage archive prerequisite=%+v", states["usage_archive_export"])
	}
	if states["oidc_provider"].ConfigSource != "unconfigured" || states["oidc_provider"].Enabled {
		t.Fatalf("oidc prerequisite=%+v", states["oidc_provider"])
	}
	if states["oidc_dynamic_registration"].Enabled {
		t.Fatalf("dynamic registration escaped oidc provider gate: %+v", states["oidc_dynamic_registration"])
	}
	if states["announcements"].ConfigSource != "env" || states["announcements"].Enabled {
		t.Fatalf("announcements env=%+v", states["announcements"])
	}
	if states["agent_local_credentials"].ConfigSource != "default" || !states["agent_local_credentials"].Enabled {
		t.Fatalf("default feature=%+v", states["agent_local_credentials"])
	}
}

func TestFeatureStatesDatabaseOverridesEnv(t *testing.T) {
	svc := &Service{}
	svc.ConfigureFeatureFlags(func(key string) string {
		if key == "OPL_FEATURE_ANNOUNCEMENTS" {
			return "true"
		}
		return ""
	})
	store := svc.featureFlagStore()
	store.memRows["announcements"] = featureDBRow{Enabled: false, UpdatedBy: "201", Reason: "maintenance"}
	states, err := store.states(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if states["announcements"].Enabled || states["announcements"].ConfigSource != "database" || states["announcements"].UpdatedBy != "201" {
		t.Fatalf("database precedence=%+v", states["announcements"])
	}
}

func TestUsageArchivePrerequisiteEnablesFeature(t *testing.T) {
	svc := &Service{}
	svc.ConfigureFeatureFlags(nil)
	svc.ConfigureUsageArchive(&stubUsageArchiveStore{})
	states, err := svc.featureFlagStore().states(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !states["usage_archive_export"].Enabled || !states["usage_archive_export"].PrerequisiteMet || states["usage_archive_export"].ConfigSource != "default" {
		t.Fatalf("archive prerequisite=%+v", states["usage_archive_export"])
	}
}

type stubUsageArchiveStore struct{}

func (*stubUsageArchiveStore) ListUserMonths(context.Context, string) ([]string, error) {
	return nil, nil
}
func (*stubUsageArchiveStore) ReadUserMonthSummary(context.Context, string, string) (*usagearchive.MonthSummary, error) {
	return &usagearchive.MonthSummary{}, nil
}
func (*stubUsageArchiveStore) ReadUserMonthRecords(context.Context, string, string) ([]usagearchive.Record, error) {
	return nil, nil
}

func TestFeatureStatesParentPropagation(t *testing.T) {
	svc := &Service{}
	svc.ConfigureFeatureFlags(func(key string) string {
		if key == featurecatalog.EnvVar(featurecatalog.WorkspacesAndAgents) {
			return "false"
		}
		if key == featurecatalog.EnvVar(featurecatalog.AgentPublishing) {
			return "true"
		}
		return ""
	})
	states, err := svc.featureFlagStore().states(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if states[featurecatalog.WorkspacesAndAgents].Enabled {
		t.Fatalf("expected workspaces_and_agents disabled: %+v", states[featurecatalog.WorkspacesAndAgents])
	}
	if states[featurecatalog.AgentPublishing].Enabled || states[featurecatalog.AgentPublishing].ConfigSource != "env" {
		t.Fatalf("agent_publishing must be suppressed by parent while preserving env configSource: %+v", states[featurecatalog.AgentPublishing])
	}
	if states[featurecatalog.RuntimeCatalogManagement].Enabled || states[featurecatalog.RuntimeCatalogManagement].ConfigSource != "default" {
		t.Fatalf("runtime_catalog_management must be suppressed by parent while preserving default configSource: %+v", states[featurecatalog.RuntimeCatalogManagement])
	}
}

func TestFeatureResponseShape(t *testing.T) {
	svc := &Service{}
	svc.ConfigureFeatureFlags(nil)
	states, err := svc.featureFlagStore().states(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	specs := featurecatalog.Specs()
	if len(states) != len(specs) {
		t.Fatalf("states=%d specs=%d", len(states), len(specs))
	}
	for _, spec := range specs {
		if spec.Key == "" || spec.DisplayName == "" || spec.Description == "" || spec.Category == "" || spec.EnvVar == "" {
			t.Fatalf("incomplete spec: %+v", spec)
		}
		got := featureSpecProto(spec, states[spec.Key])
		if got.GetFeatureKey() != spec.Key || got.GetParentFeatureKey() != spec.ParentKey {
			t.Fatalf("projection=%+v", got)
		}
	}
	_ = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRUNTIMEFEATURES
}
