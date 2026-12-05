package featurecatalog

import (
	"regexp"
	"strings"
	"testing"
)

var validFeatureKey = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

func TestCanonicalFeatureCatalogInvariants(t *testing.T) {
	specs := Specs()
	if len(specs) != 15 {
		t.Fatalf("expected 15 canonical feature specs, got %d", len(specs))
	}
	validCategories := map[string]bool{
		CategoryBilling:   true,
		CategoryWorkspace: true,
		CategoryAuth:      true,
		CategoryDesktop:   true,
		CategoryPlatform:  true,
	}
	seenKeys := make(map[string]bool, len(specs))
	seenEnvs := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if !validFeatureKey.MatchString(spec.Key) {
			t.Fatalf("invalid feature key: %q", spec.Key)
		}
		if seenKeys[spec.Key] {
			t.Fatalf("duplicate feature key: %q", spec.Key)
		}
		seenKeys[spec.Key] = true
		if strings.TrimSpace(spec.DisplayName) == "" || strings.TrimSpace(spec.Description) == "" {
			t.Fatalf("feature %q must declare display name and description", spec.Key)
		}
		if !validCategories[spec.Category] {
			t.Fatalf("feature %q has unexpected category %q", spec.Key, spec.Category)
		}
		wantEnv := "OPL_FEATURE_" + strings.ToUpper(spec.Key)
		if spec.EnvVar != wantEnv || EnvVar(spec.Key) != wantEnv {
			t.Fatalf("feature %q env mismatch: got %q want %q", spec.Key, spec.EnvVar, wantEnv)
		}
		if seenEnvs[spec.EnvVar] {
			t.Fatalf("duplicate env var: %q", spec.EnvVar)
		}
		seenEnvs[spec.EnvVar] = true
		if !spec.DefaultEnabled {
			t.Fatalf("feature %q expected DefaultEnabled=true per owner policy", spec.Key)
		}
	}
	// Ensure parent links resolve to known keys and have no cycles.
	for _, spec := range specs {
		if spec.ParentKey == "" {
			continue
		}
		seen := map[string]bool{spec.Key: true}
		cur := spec.ParentKey
		for cur != "" {
			if seen[cur] {
				t.Fatalf("cycle in parent feature graph at %q", cur)
			}
			seen[cur] = true
			parent, ok := ByKey(cur)
			if !ok {
				t.Fatalf("feature %q references unknown parent %q", spec.Key, cur)
			}
			cur = parent.ParentKey
		}
	}
}
