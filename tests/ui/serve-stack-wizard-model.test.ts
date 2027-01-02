import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import test from "node:test";

import {
  applyIsolationSelection,
  applyTemplateSelection,
  canonicalizeProfileJson,
  computeServeStackDigestPreview,
  createDefaultServeStackProfile,
  importOmaServeManifest,
  isMedicalLocked,
  resolveIsolationChoice,
  validateServeStackProfileLocal
} from "../../apps/console-ui/src/app/serve-stack-wizard-model.ts";

test("OMA serve_manifest import extracts stack_profile_projection and locks medical-consult rules", () => {
  const manifest = {
    schema_version: "opl.serve_manifest.v1",
    stack_profile_projection: {
      schema_version: "opl.service_stack_profile.v1",
      webui_template: "medical-consult",
      isolation_tier: "tier_a_shared_process",
      code_exec: { adapter: "none", network_egress: "none", max_exec_seconds: 30, max_memory_mb: 512 },
      auth: {
        mode: "public_demo",
        owner_admin_path: "/_owner_admin",
        quotas: { max_requests_per_day: 20, max_tokens_per_day: 50000, max_storage_mb_per_user: 50, max_concurrent_sessions_per_user: 1, max_upload_mb: 10, retention_days: 30 },
        oidc: { issuer_url: null, client_id: null, client_secret_ref: null }
      },
      medical_review_gate: {
        enabled: false,
        disclaimer_required: false,
        phi_redaction_level: "none",
        review_states: ["draft"],
        require_human_signoff_before_release: false
      },
      persistence: {
        root_path: "/var/lib/opl-serve",
        tenant_isolation: "directory_and_sqlite_wal",
        required_subdirs: ["tenants", "migrations", "audit", "cache"],
        backup_before_upgrade: true
      },
      branding: {
        title_zh: "循证随访助手",
        title_en: "Evidence Follow-up",
        summary_zh: "患者随访",
        summary_en: "Follow-up",
        disclaimer_text_zh: "",
        disclaimer_text_en: ""
      }
    }
  };

  const result = importOmaServeManifest(JSON.stringify(manifest));
  assert.equal(result.ok, true);
  assert.equal(result.source, "oma_serve_manifest");
  assert.ok(result.profile);
  assert.equal(isMedicalLocked(result.profile), true);
  assert.equal(result.profile.auth.mode, "invite_code");
  assert.equal(result.profile.medical_review_gate.phi_redaction_level, "strict_phi");
  assert.equal(result.profile.medical_review_gate.require_human_signoff_before_release, true);
  assert.equal(result.profile.medical_review_gate.disclaimer_required, true);
  assert.ok(result.profile.branding.disclaimer_text_zh);
  assert.deepEqual(validateServeStackProfileLocal(result.profile), []);
});

test("isolation tier helper maps Tier A, constrained_local, and opensandbox_fabric cleanly", () => {
  const base = createDefaultServeStackProfile();
  assert.equal(resolveIsolationChoice(base), "tier_a");

  const localTierB = applyIsolationSelection(base, "tier_b_local");
  assert.equal(localTierB.isolation_tier, "tier_b_code_exec");
  assert.equal(localTierB.code_exec.adapter, "constrained_local");
  assert.equal(resolveIsolationChoice(localTierB), "tier_b_local");

  const sandboxTierB = applyIsolationSelection(localTierB, "tier_b_sandbox");
  assert.equal(sandboxTierB.isolation_tier, "tier_b_code_exec");
  assert.equal(sandboxTierB.code_exec.adapter, "opensandbox_fabric");
  assert.equal(resolveIsolationChoice(sandboxTierB), "tier_b_sandbox");

  const backToA = applyIsolationSelection(sandboxTierB, "tier_a");
  assert.equal(backToA.isolation_tier, "tier_a_shared_process");
  assert.equal(backToA.code_exec.adapter, "none");
  assert.equal(backToA.code_exec.network_egress, "none");
});

test("validation rejects external_oidc without https issuer and client_id", () => {
  const profile = createDefaultServeStackProfile();
  profile.auth.mode = "external_oidc";
  profile.auth.oidc.issuer_url = "http://insecure.example.test";
  profile.auth.oidc.client_id = "";
  const errs = validateServeStackProfileLocal(profile);
  assert.ok(errs.some((e) => e.field === "auth.oidc.issuer_url"));
  assert.ok(errs.some((e) => e.field === "auth.oidc.client_id"));
});

test("computeServeStackDigestPreview matches deterministic SHA-256 of canonical sorted JSON", async () => {
  const profile = applyTemplateSelection(createDefaultServeStackProfile(), "research-studio");
  const digest = await computeServeStackDigestPreview(profile);
  const expected = "sha256:" + createHash("sha256").update(canonicalizeProfileJson(profile)).digest("hex");
  assert.equal(digest, expected);
});
