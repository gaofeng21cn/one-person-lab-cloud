package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func validMedicalProfileJSON() string {
	return `{
		"schema_version": "opl.service_stack_profile.v1",
		"webui_template": "medical-consult",
		"isolation_tier": "tier_a_shared_process",
		"code_exec": {
			"adapter": "none",
			"network_egress": "none",
			"max_exec_seconds": 30,
			"max_memory_mb": 512
		},
		"auth": {
			"mode": "invite_code",
			"owner_admin_path": "/_owner_admin",
			"quotas": {
				"max_requests_per_day": 50,
				"max_tokens_per_day": 100000,
				"max_storage_mb_per_user": 100,
				"max_concurrent_sessions_per_user": 2,
				"max_upload_mb": 20,
				"retention_days": 90
			},
			"oidc": {
				"issuer_url": null,
				"client_id": null,
				"client_secret_ref": null
			}
		},
		"medical_review_gate": {
			"enabled": true,
			"disclaimer_required": true,
			"phi_redaction_level": "strict_phi",
			"review_states": ["draft", "needs_review", "accepted", "rejected", "unsafe", "unknown", "superseded"],
			"require_human_signoff_before_release": true
		},
		"persistence": {
			"root_path": "/var/lib/opl-serve",
			"tenant_isolation": "directory_and_sqlite_wal",
			"required_subdirs": ["tenants", "migrations", "audit", "cache"],
			"backup_before_upgrade": true
		},
		"branding": {
			"title_zh": "临床随访助手",
			"title_en": "Clinical Follow-up Assistant",
			"summary_zh": "辅助资料整理与人工复核队列",
			"summary_en": "Assistive summary and human review queue",
			"disclaimer_text_zh": "仅供参考，不构成诊断。",
			"disclaimer_text_en": "Assistive only; not a diagnosis."
		},
		"source_manifest_ref": {
			"schema_version": "opl.serve_manifest.v1",
			"package_id": "clinical-followup",
			"package_version": "0.1.0",
			"package_digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000",
			"foundry_eval_passed": true
		}
	}`
}

func TestServiceStackProfileMatchesJSONSchemaAndDigestIsDeterministic(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "..", "..", "docs", "spec", "service-stack-profile.v1.schema.json")
	rawSchema, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	schemaDoc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(rawSchema)))
	if err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("urn:opl:service-stack-profile:v1", schemaDoc); err != nil {
		t.Fatalf("add schema resource: %v", err)
	}
	sch, err := c.Compile("urn:opl:service-stack-profile:v1")
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	raw := []byte(validMedicalProfileJSON())
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("unmarshal instance: %v", err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("valid profile failed JSON schema validation: %v", err)
	}

	p1, err := ParseServiceStackProfile(raw)
	if err != nil {
		t.Fatalf("parse valid profile: %v", err)
	}
	d1, err := ServiceStackProfileDigest(p1)
	if err != nil {
		t.Fatalf("digest 1: %v", err)
	}

	// Re-serialize with different whitespace/indentation; digest must match.
	reindented, err := json.Marshal(p1)
	if err != nil {
		t.Fatalf("remarshal: %v", err)
	}
	p2, err := ParseServiceStackProfile(reindented)
	if err != nil {
		t.Fatalf("parse reindented: %v", err)
	}
	d2, err := ServiceStackProfileDigest(p2)
	if err != nil {
		t.Fatalf("digest 2: %v", err)
	}
	if d1 != d2 {
		t.Fatalf("digest mismatch: %s vs %s", d1, d2)
	}
}

func TestServiceStackProfileRejectsUnsafeAndInvalidDeclarations(t *testing.T) {
	base := validMedicalProfileJSON()
	cases := []struct {
		name string
		raw  string
	}{
		{"privileged field", strings.Replace(base, `"backup_before_upgrade": true`, `"backup_before_upgrade": true, "privileged": true`, 1)},
		{"dind literal", strings.Replace(base, `"Assistive summary and human review queue"`, `"uses docker-in-docker"`, 1)},
		{"docker sock literal", strings.Replace(base, `"Assistive summary and human review queue"`, `"/var/run/docker.sock"`, 1)},
		{"plaintext client_secret field", strings.Replace(base, `"client_secret_ref": null`, `"client_secret_ref": null, "client_secret": "nope"`, 1)},
		{"unknown template", strings.Replace(base, `"medical-consult"`, `"custom-shell"`, 1)},
		{"unknown auth mode", strings.Replace(base, `"invite_code"`, `"anonymous_root"`, 1)},
		{"medical public_demo forbidden", strings.Replace(base, `"invite_code"`, `"public_demo"`, 1)},
		{"tier_a with code_exec adapter", strings.Replace(base, `"adapter": "none"`, `"adapter": "constrained_local"`, 1)},
		{"medical without strict_phi", strings.Replace(base, `"strict_phi"`, `"metadata_only"`, 1)},
		{"medical missing disclaimer", strings.Replace(strings.Replace(base, `"仅供参考，不构成诊断。"`, `""`, 1), `"Assistive only; not a diagnosis."`, `""`, 1)},
		{"unsafe owner_admin_path", strings.Replace(base, `"/_owner_admin"`, `"/admin"`, 1)},
		{"wrong persistence root", strings.Replace(base, `"/var/lib/opl-serve"`, `"/tmp/serve"`, 1)},
		{"unknown field rejected", strings.Replace(base, `"backup_before_upgrade": true`, `"backup_before_upgrade": true, "unexpected_flag": 1`, 1)},
		{"oidc missing issuer", strings.Replace(base, `"invite_code"`, `"external_oidc"`, 1)},
		{"foundry_eval_passed false rejected", strings.Replace(base, `"foundry_eval_passed": true`, `"foundry_eval_passed": false`, 1)},
		{"trailing json garbage rejected", base + ` {"extra": true}`},
		{"client_secret_ref traversal rejected", strings.Replace(base, `"client_secret_ref": null`, `"client_secret_ref": "secrets/../other"`, 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseServiceStackProfile([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestBuildDigestAndDockerfileBackwardsCompatibleWithNilProfile(t *testing.T) {
	rt, webui := gapContracts(t)
	in := gapSnapshot(t, rt, webui)

	baseBytes := BuildInputDigestBytes(in)
	gotBytes, gotDigest, err := BuildInputDigestWithProfile(in, nil)
	if err != nil {
		t.Fatalf("nil profile digest: %v", err)
	}
	if string(gotBytes) != string(baseBytes) || gotDigest != digest(baseBytes) {
		t.Fatalf("nil profile changed legacy digest")
	}

	baseDF := FixedDockerfile(in)
	gotDF, err := FixedDockerfileWithProfile(in, nil, "")
	if err != nil || string(gotDF) != string(baseDF) {
		t.Fatalf("nil profile changed legacy FixedDockerfile: err=%v", err)
	}

	p, err := ParseServiceStackProfile([]byte(validMedicalProfileJSON()))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	_, withProfDigest, err := BuildInputDigestWithProfile(in, p)
	if err != nil || withProfDigest == gotDigest {
		t.Fatalf("profile must alter composite digest: err=%v d1=%s d2=%s", err, gotDigest, withProfDigest)
	}
	df, err := FixedDockerfileWithProfile(in, p, "stack-profile.json")
	if err != nil {
		t.Fatalf("dockerfile with profile: %v", err)
	}
	s := string(df)
	if !strings.Contains(s, "COPY --from=stack_profile --chown=0:0 --chmod=0444 stack-profile.json /etc/opl-serve/stack-profile.json") {
		t.Fatalf("missing immutable stack profile COPY in Dockerfile:\n%s", s)
	}
	if !strings.Contains(s, `org.opl.serve.webui-template="medical-consult"`) {
		t.Fatalf("missing template label in Dockerfile:\n%s", s)
	}
}
