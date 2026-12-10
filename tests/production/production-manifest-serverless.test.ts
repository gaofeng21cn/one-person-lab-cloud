import assert from "node:assert/strict";
import test from "node:test";

import { productionManifestRequiredEnv, validateProductionManifest } from "../../tools/ops/production-manifest.ts";

const workspaceImage = `tcr.example.com/opl/workspace@sha256:${"a".repeat(64)}`;
const profileKey = "OPL_FABRIC_TENCENT_TKE_SERVERLESS_PROFILE_JSON";
const profile = {
  schemaVersion: 1,
  accountBindings: [{ tenantId: "tenant-test", accountId: "acct-test" }],
  targets: [{
    id: "sv", region: "na-siliconvalley", clusterId: "cls-test", namespace: "workspace",
    storageClass: "cloud-bssd-payg", networkIsolationMode: "enp", zones: ["na-siliconvalley-1", "na-siliconvalley-2"],
    cosBucket: "opl-archive-1250000000", cosRegion: "na-siliconvalley",
    packages: [{ id: "air-2c4g-30g", cpuType: "amd", cpu: 2, memoryGb: 4, storageSizeGb: 30, billingMode: "SERVERLESS_CEILING" }],
  }],
};
const env = {
  OPL_RUNTIME_PROVIDER: { value: "tencent-tke-serverless" },
  OPL_FABRIC_PROVIDER: { value: "tencent-tke-serverless" },
  DATABASE_URL: { secretRef: "cloud/database-url" },
  OPL_INTERNAL_SERVICE_TOKEN: { secretRef: "cloud/service-token" },
  OPL_WORKSPACE_DOMAIN: { value: "workspace.example.com" },
  OPL_WORKSPACE_IMAGE: { value: workspaceImage },
  OPL_WORKSPACE_IMAGE_RELEASES_JSON: { value: JSON.stringify({ schemaVersion: 1, releases: [{ version: "26.11.1", image: workspaceImage }] }) },
  OPL_CLOUD_IMAGE: { value: `tcr.example.com/opl/cloud@sha256:${"b".repeat(64)}` },
  OPL_K8S_NAMESPACE: { value: "workspace" },
  OPL_IMAGE_PULL_SECRET_NAME: { value: "pull-secret" },
  OPL_WORKSPACE_STORAGE_CLASS: { value: "cloud-bssd-payg" },
  OPL_TENCENT_PROVISIONER_BIN: { value: "/opt/opl/bin/opl-tencent-provisioner" },
  TENCENTCLOUD_SECRET_ID: { secretRef: "cloud/tencent-secret-id" },
  TENCENTCLOUD_SECRET_KEY: { secretRef: "cloud/tencent-secret-key" },
  TENCENTCLOUD_REGION: { value: "na-siliconvalley" },
  TENCENT_DEPLOY_KUBECONFIG_REF: { secretRef: "cloud/deploy-kubeconfig" },
  TENCENT_DEPLOY_CLUSTER_ID: { value: "cls-test" },
  RUN_TENCENT_CREATE_RELEASE_EXECUTION: { value: "1" },
  TENCENT_TCR_REGISTRY: { value: "tcr.example.com" },
  [profileKey]: { value: JSON.stringify(profile) },
  OPL_TKE_NETWORK_ISOLATION_MODE: { value: "enp" },
  OPL_TENCENT_COS_BUCKET: { value: "opl-archive-1250000000" },
  OPL_TENCENT_COS_REGION: { value: "na-siliconvalley" },
};

test("manifest accepts Serverless with immutable TCR images and deployment secret references", () => {
  const report = validateProductionManifest({ env });
  assert.deepEqual(report.missingEnv, []);
  assert.deepEqual(report.inlineSecretEnv, []);
  assert.deepEqual(report.failedChecks, []);
  assert.equal(report.ok, true);
  assert.ok(!report.checks.some(({ id }) => id === "system_compute_identity"));
  assert.ok(productionManifestRequiredEnv().includes("OPL_SYSTEM_COMPUTE_NODE_POOL_ID"));
  assert.ok(!productionManifestRequiredEnv("tencent-tke-serverless").some((name) => name.startsWith("OPL_SYSTEM_COMPUTE_")));
});

test("manifest accepts official immutable GHCR Workspace image and rejects untrusted or tagged GHCR refs", () => {
  const ghcr102 = `ghcr.io/gaofeng21cn/one-person-lab-webui@sha256:${"c".repeat(64)}`;
  const ghcr101 = `ghcr.io/gaofeng21cn/one-person-lab-webui@sha256:${"d".repeat(64)}`;
  const okReport = validateProductionManifest({
    env: {
      ...env,
      OPL_CLOUD_IMAGE: { value: `ghcr.io/gaofeng21cn/one-person-lab-cloud@sha256:${"e".repeat(64)}` },
      OPL_WORKSPACE_IMAGE: { value: ghcr102 },
      OPL_WORKSPACE_IMAGE_RELEASES_JSON: { value: JSON.stringify({ schemaVersion: 1, releases: [{ version: "1.0.2", image: ghcr102 }, { version: "1.0.1", image: ghcr101 }] }) },
    },
  });
  assert.equal(okReport.ok, true, JSON.stringify(okReport.failedChecks));

  for (const bad of [
    `ghcr.io/gaofeng21cn/one-person-lab-webui:1.0.2`,
    `ghcr.io/gaofeng21cn/one-person-lab-webui:1.0.2@sha256:${"c".repeat(64)}`,
    `ghcr.io/evil/one-person-lab-webui@sha256:${"c".repeat(64)}`,
  ]) {
    const failed = validateProductionManifest({
      env: {
        ...env,
        OPL_WORKSPACE_IMAGE: { value: bad },
        OPL_WORKSPACE_IMAGE_RELEASES_JSON: { value: JSON.stringify({ schemaVersion: 1, releases: [{ version: "1.0.2", image: bad }] }) },
      },
    });
    assert.equal(failed.ok, false, bad);
    assert.ok(failed.failedChecks.includes("registry_images"), bad);
  }
});

test("manifest refuses inline, mixed and empty Serverless secrets without echoing their values", () => {
  for (const field of ["TENCENTCLOUD_SECRET_ID", "TENCENTCLOUD_SECRET_KEY", "TENCENT_DEPLOY_KUBECONFIG_REF"]) {
    for (const entry of [
      { value: "opaque-sensitive-input" },
      { value: "opaque-sensitive-input", secretRef: "cloud/mixed" },
      { secretRef: " " },
    ]) {
      const report = validateProductionManifest({ env: { ...env, [field]: entry } });
      assert.equal(report.ok, false);
      assert.deepEqual(report.inlineSecretEnv, [field]);
      assert.doesNotMatch(JSON.stringify(report), /opaque-sensitive-input/);
    }
    const missing = { ...env } as Partial<typeof env>;
    delete missing[field as keyof typeof env];
    assert.ok(validateProductionManifest({ env: missing }).missingEnv.includes(field));
  }
});

test("manifest refuses non-executable Serverless config, image, domain and mutation flags", () => {
  const cases = [
    [profileKey, { value: JSON.stringify({ ...profile, targets: [] }) }, "tencent_serverless_profile"],
    [profileKey, { secretRef: "cloud/unreadable-profile" }, "required_env"],
    ["OPL_TKE_NETWORK_ISOLATION_MODE", { value: "disabled" }, "tke_network_isolation"],
    ["OPL_TENCENT_COS_REGION", { value: "unknown" }, "tencent_cos_location"],
    ["OPL_TENCENT_COS_BUCKET", { value: "missing-app-id" }, "tencent_cos_location"],
    ["OPL_TENCENT_COS_BUCKET", { value: "other-bucket-1250000000" }, "tencent_serverless_profile"],
    ["OPL_CLOUD_IMAGE", { value: "tcr.example.com/opl/cloud:latest" }, "registry_images"],
    ["OPL_WORKSPACE_IMAGE", { value: workspaceImage.replace("tcr.example.com", "other.example.com") }, "registry_images"],
    ["OPL_WORKSPACE_DOMAIN", { value: "127.0.0.1" }, "workspace_domain"],
    ["RUN_TENCENT_CREATE_RELEASE_EXECUTION", { value: "0" }, "live_mutation_guard"],
    ["OPL_VERIFY_UNRECOGNIZED", { value: "" }, "verification_mutation_authority"],
  ] as const;
  for (const [field, override, expected] of cases) {
    const result = validateProductionManifest({ env: { ...env, [field]: override } });
    assert.equal(result.ok, false, field);
    assert.ok(result.failedChecks.includes(expected), `${field}: ${JSON.stringify(result.failedChecks)}`);
  }
});


test("Serverless manifest enforces the optional traffic-billed EIP allowlist", () => {
  const attributes = '{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR","InternetMaxBandwidthOut":1}';
  const cases = [
    [undefined, true], ["", true], [attributes, true],
    [attributes.replace('Out":1', 'Out":200'), true],
    [attributes.replace('Out":1', 'Out":0'), false],
    [attributes.replace('Out":1', 'Out":201'), false],
    [attributes.replace('Out":1', 'Out":1.5'), false],
    [attributes.replace('Out":1', 'Out":1.0'), false],
    [attributes.replace("TRAFFIC_POSTPAID_BY_HOUR", "BANDWIDTH_POSTPAID_BY_HOUR"), false],
    [attributes.slice(0, -1) + ',"eip-claim-delete-policy":"Never"}', false],
    [attributes.slice(0, -1) + ',"ISP":"BGP"}', false],
    ['{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR"}', false],
    ["{", false], ["[]", false], [null, false], [JSON.parse(attributes), false],
  ] as const;
  for (const [egressEipAttributes, valid] of cases) {
    const raw = JSON.stringify({ ...profile, targets: [{ ...profile.targets[0], egressEipAttributes }] });
    const result = validateProductionManifest({ env: { ...env, [profileKey]: { value: raw } } });
    assert.equal(result.ok, valid, String(egressEipAttributes));
    assert.equal(result.failedChecks.includes("tencent_serverless_profile"), !valid);
  }
});
