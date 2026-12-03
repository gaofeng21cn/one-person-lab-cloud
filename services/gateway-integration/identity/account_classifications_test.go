package identity

import (
	"slices"
	"testing"
)

func TestSegmentDefaultRulesFromEnv(t *testing.T) {
	t.Parallel()

	defaults := ParseSegmentDefaultRulesFromEnv(func(string) string { return "" })
	if !slices.Equal(defaults.CommercialEmailDomains, []string{"vip.fenggaolab.org"}) || len(defaults.InternalEmailDomains) != 0 {
		t.Fatalf("unexpected default rules: %+v", defaults)
	}

	custom := ParseSegmentDefaultRulesFromEnv(func(key string) string {
		switch key {
		case "OPL_SEGMENT_COMMERCIAL_EMAIL_DOMAINS":
			return " @VIP.FengGaoLab.org , partner.example.test "
		case "OPL_SEGMENT_INTERNAL_EMAIL_DOMAINS":
			return "staff.example.test,@corp.example.test"
		default:
			return ""
		}
	})
	if !slices.Equal(custom.CommercialEmailDomains, []string{"vip.fenggaolab.org", "partner.example.test"}) {
		t.Fatalf("unexpected commercial domains: %v", custom.CommercialEmailDomains)
	}
	if !slices.Equal(custom.InternalEmailDomains, []string{"staff.example.test", "corp.example.test"}) {
		t.Fatalf("unexpected internal domains: %v", custom.InternalEmailDomains)
	}

	disabled := ParseSegmentDefaultRulesFromEnv(func(key string) string {
		if key == "OPL_SEGMENT_COMMERCIAL_EMAIL_DOMAINS" {
			return "none"
		}
		if key == "OPL_SEGMENT_INTERNAL_EMAIL_DOMAINS" {
			return "-"
		}
		return ""
	})
	if len(disabled.CommercialEmailDomains) != 0 || len(disabled.InternalEmailDomains) != 0 {
		t.Fatalf("expected disabled domain rules, got %+v", disabled)
	}
}

func TestResolveEffectiveSegmentAndBundleDefaults(t *testing.T) {
	t.Parallel()

	svc := &Service{segmentRules: DefaultSegmentDefaultRules()}
	svc.ConfigureSegmentDefaultRules(SegmentDefaultRules{
		CommercialEmailDomains: []string{"vip.fenggaolab.org"},
		InternalEmailDomains:   []string{"staff.fenggaolab.org", "vip.fenggaolab.org"},
	})
	// Check exact precedence: explicit row > platform admin > internal domain > commercial domain > unclassified.
	svc = &Service{segmentRules: SegmentDefaultRules{
		CommercialEmailDomains: []string{"vip.fenggaolab.org"},
		InternalEmailDomains:   []string{"staff.fenggaolab.org"},
	}}

	if seg, explicit := svc.resolveEffectiveSegment(accountClassification{segment: segmentOther}, false, "alice@vip.fenggaolab.org"); seg != segmentOther || !explicit {
		t.Fatalf("explicit row must override domain default: seg=%s explicit=%v", seg, explicit)
	}
	if seg, explicit := svc.resolveEffectiveSegment(accountClassification{}, true, "admin@gmail.com"); seg != segmentInternalStaff || explicit {
		t.Fatalf("admin must default to internal_staff: seg=%s explicit=%v", seg, explicit)
	}
	if seg, explicit := svc.resolveEffectiveSegment(accountClassification{}, false, "alice@vip.fenggaolab.org"); seg != segmentExternalCommercial || explicit {
		t.Fatalf("vip.fenggaolab.org must default to external_commercial: seg=%s explicit=%v", seg, explicit)
	}
	if seg, explicit := svc.resolveEffectiveSegment(accountClassification{}, false, "bob@fenggaolab.org"); seg != segmentUnclassified || explicit {
		t.Fatalf("non-vip subdomain must remain unclassified: seg=%s explicit=%v", seg, explicit)
	}
	if seg, explicit := svc.resolveEffectiveSegment(accountClassification{}, false, "ops@staff.fenggaolab.org"); seg != segmentInternalStaff || explicit {
		t.Fatalf("internal domain must default to internal_staff: seg=%s explicit=%v", seg, explicit)
	}

	if _, err := normalizeAccountSegment(segmentOther); err != nil {
		t.Fatalf("other segment rejected: %v", err)
	}
	if _, err := normalizeAccountSegment("unknown_segment"); err == nil {
		t.Fatal("expected unknown_segment to fail normalization")
	}

	// Verify split defaults for Workspace vs Link Relay/TURN.
	cases := []struct {
		name      string
		segment   string
		isAdmin   bool
		explicit  bool
		override  bool
		workspace bool
		relay     bool
	}{
		{name: "commercial default", segment: segmentExternalCommercial, workspace: true, relay: true},
		{name: "internal staff default", segment: segmentInternalStaff, workspace: false, relay: true},
		{name: "internal admin default", segment: segmentInternalStaff, isAdmin: true, workspace: true, relay: true},
		{name: "other default", segment: segmentOther, workspace: false, relay: false},
		{name: "unclassified default", segment: segmentUnclassified, workspace: false, relay: false},
		{name: "sandbox default", segment: segmentSandboxTest, workspace: false, relay: false},
		{name: "explicit revoke internal relay", segment: segmentInternalStaff, explicit: true, override: false, workspace: false, relay: false},
		{name: "explicit grant other", segment: segmentOther, explicit: true, override: true, workspace: true, relay: true},
	}
	for _, tc := range cases {
		if got := effectiveWorkspacePurchaseEntitlement(tc.override, tc.explicit, tc.isAdmin, tc.segment); got != tc.workspace {
			t.Fatalf("%s workspace=%v want=%v", tc.name, got, tc.workspace)
		}
		if got := effectiveLinkRelayEntitlement(tc.override, tc.explicit, tc.isAdmin, tc.segment); got != tc.relay {
			t.Fatalf("%s relay=%v want=%v", tc.name, got, tc.relay)
		}
	}
}
