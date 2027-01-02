package catalog

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/services/internal/stackprofile"
)

func sampleMedicalProfileJSON() string {
	return `{
		"schema_version": "opl.service_stack_profile.v1",
		"webui_template": "medical-consult",
		"isolation_tier": "tier_a_shared_process",
		"code_exec": {"adapter": "none", "network_egress": "none", "max_exec_seconds": 30, "max_memory_mb": 512},
		"auth": {
			"mode": "invite_code",
			"owner_admin_path": "/_owner_admin",
			"quotas": {"max_requests_per_day": 50, "max_tokens_per_day": 100000, "max_storage_mb_per_user": 100, "max_concurrent_sessions_per_user": 2, "max_upload_mb": 20, "retention_days": 90},
			"oidc": {"issuer_url": null, "client_id": null, "client_secret_ref": null}
		},
		"medical_review_gate": {
			"enabled": true, "disclaimer_required": true, "phi_redaction_level": "strict_phi",
			"review_states": ["draft", "needs_review", "accepted", "rejected", "unsafe", "unknown", "superseded"],
			"require_human_signoff_before_release": true
		},
		"persistence": {"root_path": "/var/lib/opl-serve", "tenant_isolation": "directory_and_sqlite_wal", "required_subdirs": ["tenants", "migrations", "audit", "cache"], "backup_before_upgrade": true},
		"branding": {"title_zh": "随访助手", "title_en": "Follow-up Assistant", "summary_zh": "辅助复核", "summary_en": "Review", "disclaimer_text_zh": "仅供参考", "disclaimer_text_en": "Assistive only"}
	}`
}

func TestBuildInputDigestAndProfileBinding(t *testing.T) {
	base := &api.BuildInputSnapshot{
		PackageId:        "pkg-1",
		PackageVersionId: "pv-1",
		RuntimeVersionId: "rt-1",
		WebuiVersionId:   "ui-1",
	}
	legacyBytes, err := publicjson.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	legacyDigest, err := buildInputDigest(base)
	if err != nil {
		t.Fatal(err)
	}
	if legacyDigest != digest(legacyBytes) {
		t.Fatalf("empty profile digest must stay byte-identical to legacy 3-input encoding")
	}
	if err := validateFrozenProfileBinding(base, &api.DeploymentDescriptor{}); err != nil {
		t.Fatalf("legacy descriptor without profile rejected: %v", err)
	}

	// Descriptor must not smuggle a profile into a legacy 3-input snapshot.
	unexpected := "unexpected"
	if err := validateFrozenProfileBinding(base, &api.DeploymentDescriptor{ServiceStackProfileDigest: &unexpected}); err == nil {
		t.Fatal("accepted descriptor carrying unexpected ServiceStackProfile")
	}

	profile, err := stackprofile.ParseServiceStackProfile([]byte(sampleMedicalProfileJSON()))
	if err != nil {
		t.Fatal(err)
	}
	canonicalJSON, profDigest, err := stackprofile.CanonicalServiceStackProfileJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	withProfile := proto.Clone(base).(*api.BuildInputSnapshot)
	withProfile.ServiceStackProfileJson = proto.String(string(canonicalJSON))
	withProfile.ServiceStackProfileDigest = proto.String(profDigest)

	withProfileDigest, err := buildInputDigest(withProfile)
	if err != nil {
		t.Fatal(err)
	}
	if withProfileDigest == legacyDigest {
		t.Fatal("ServiceStackProfile fields must change SnapshotDigest")
	}
	desc := &api.DeploymentDescriptor{
		ServiceStackProfileJson:   proto.String(string(canonicalJSON)),
		ServiceStackProfileDigest: proto.String(profDigest),
	}
	if err := validateFrozenProfileBinding(withProfile, desc); err != nil {
		t.Fatalf("valid 3+1 binding rejected: %v", err)
	}

	// Tampered descriptor digest fails closed.
	badDesc := &api.DeploymentDescriptor{
		ServiceStackProfileJson:   proto.String(string(canonicalJSON)),
		ServiceStackProfileDigest: proto.String("sha256:" + strings.Repeat("0", 64)),
	}
	if err := validateFrozenProfileBinding(withProfile, badDesc); err == nil {
		t.Fatal("accepted mismatched descriptor ServiceStackProfile digest")
	}

	// Tampered snapshot digest fails closed.
	withProfile.ServiceStackProfileDigest = proto.String("sha256:" + strings.Repeat("a", 64))
	if err := validateFrozenProfileBinding(withProfile, desc); err == nil {
		t.Fatal("accepted tampered snapshot ServiceStackProfile digest")
	}
}
