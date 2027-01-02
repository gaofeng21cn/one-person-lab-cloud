import assert from "node:assert/strict";
import test from "node:test";
import {
  MAP_REVIEW_STATES,
  SUPPORTED_AUTH_MODES,
  SUPPORTED_WEBUI_TEMPLATES,
  describeAuthGate,
  isOwnerAdminLocation,
  readStackProfile
} from "../../webui/cloud-agent/runtime-api.js";

function profileFor(template: string, authMode: string) {
  const medical = template === "medical-consult";
  return {
    schema_version: "opl.service_stack_profile.v1",
    webui_template: template,
    isolation_tier: template === "research-studio" ? "tier_b_code_exec" : "tier_a_shared_process",
    code_exec: {
      adapter: template === "research-studio" ? "constrained_local" : "none",
      network_egress: "none",
      max_exec_seconds: 30,
      max_memory_mb: 512
    },
    auth: {
      mode: authMode,
      owner_admin_path: "/_owner_admin",
      quotas: { max_requests_per_day: 50, max_tokens_per_day: 100000, max_storage_mb_per_user: 100, max_concurrent_sessions_per_user: 2, max_upload_mb: 20, retention_days: 90 },
      oidc: authMode === "external_oidc"
        ? { issuer_url: "https://idp.example.test", client_id: "opl-client", client_secret_ref: "oidc-secret" }
        : { issuer_url: null, client_id: null, client_secret_ref: null }
    },
    medical_review_gate: {
      enabled: medical,
      disclaimer_required: medical,
      phi_redaction_level: medical ? "strict_phi" : "none",
      review_states: medical ? MAP_REVIEW_STATES.map((s) => s.id) : [],
      require_human_signoff_before_release: medical
    },
    persistence: {
      root_path: "/var/lib/opl-serve",
      tenant_isolation: "directory_and_sqlite_wal",
      required_subdirs: ["tenants", "migrations", "audit", "cache"],
      backup_before_upgrade: true
    },
    branding: {
      title_zh: `模板-${template}`,
      title_en: `Template-${template}`,
      summary_zh: "摘要",
      summary_en: "Summary",
      disclaimer_text_zh: medical ? "仅供参考" : "",
      disclaimer_text_en: medical ? "Assistive only" : ""
    }
  };
}

test("ServiceStackProfile decoder supports all 4+1 templates and 4 serve-auth-kit gates", () => {
  assert.deepEqual([...SUPPORTED_WEBUI_TEMPLATES], [
    "medical-consult",
    "research-studio",
    "chat-copilot",
    "task-report",
    "headless-api"
  ]);
  assert.deepEqual([...SUPPORTED_AUTH_MODES], [
    "public_demo",
    "invite_code",
    "email_password",
    "external_oidc"
  ]);
  assert.deepEqual(MAP_REVIEW_STATES.map((s) => s.id), [
    "draft",
    "needs_review",
    "accepted",
    "rejected",
    "unsafe",
    "unknown",
    "superseded"
  ]);

  for (const template of SUPPORTED_WEBUI_TEMPLATES) {
    const mode = template === "medical-consult" ? "invite_code" : "public_demo";
    const parsed = readStackProfile(profileFor(template, mode));
    assert.ok(parsed);
    assert.equal(parsed.webuiTemplate, template);
  }
  for (const mode of SUPPORTED_AUTH_MODES) {
    const parsed = readStackProfile(profileFor("chat-copilot", mode));
    assert.ok(parsed);
    const gate = describeAuthGate(parsed);
    assert.equal(gate.mode, mode);
    if (mode === "external_oidc") {
      assert.equal(gate.issuerUrl, "https://idp.example.test");
      assert.equal(gate.clientId, "opl-client");
    }
  }
  assert.equal(readStackProfile(null), null);
  assert.equal(readStackProfile({ schema_version: "wrong" }), null);
  assert.equal(readStackProfile(profileFor("unknown-template", "public_demo")), null);
  assert.equal(isOwnerAdminLocation("/_owner_admin", "/_owner_admin"), true);
  assert.equal(isOwnerAdminLocation("/_owner_admin/users", "/_owner_admin"), true);
  assert.equal(isOwnerAdminLocation("/api/chat", "/_owner_admin"), false);
});
