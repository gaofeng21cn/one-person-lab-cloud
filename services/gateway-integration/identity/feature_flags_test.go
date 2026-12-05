package identity

import (
	"context"
	"testing"

	api "opl-cloud/packages/contracts/go/api"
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

func TestFeatureResponseShape(t *testing.T) {
	svc := &Service{}
	svc.ConfigureFeatureFlags(nil)
	states, err := svc.featureFlagStore().states(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != len(canonicalFeatureSpecs) {
		t.Fatalf("states=%d specs=%d", len(states), len(canonicalFeatureSpecs))
	}
	for _, spec := range canonicalFeatureSpecs {
		if spec.Key == "" || spec.DisplayName == "" || spec.Description == "" || spec.Category == "" || spec.EnvVar == "" {
			t.Fatalf("incomplete spec: %+v", spec)
		}
		if got := featureSpecProto(spec, states[spec.Key]); got.GetFeatureKey() != spec.Key {
			t.Fatalf("projection=%+v", got)
		}
	}
	_ = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRUNTIMEFEATURES
}
