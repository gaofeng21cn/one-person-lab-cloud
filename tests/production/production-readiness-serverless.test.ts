import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import test from "node:test";

import { productionReadiness } from "../../services/fabric/ops/production-readiness.ts";

const template = readFileSync("deploy/portable/opl-cloud.env.example", "utf8");
const profileKey = "OPL_FABRIC_TENCENT_TKE_SERVERLESS_PROFILE_JSON";

function serverlessProfile() {
  const example = template.split("\n").find((line) => line.startsWith(`# ${profileKey}=`));
  assert.ok(example);
  return JSON.parse(example.slice(profileKey.length + 3)
    .replace("<replace-with-tencent-account-id>", "acct-test")
    .replace("<replace-with-tke-cluster-id>", "cls-serverless")
    .replace("<replace-with-kubernetes-namespace>", "workspace")
    .replace("<replace-with-payg-cloud-bssd-storage-class>", "cloud-bssd-payg"));
}

const workspaceImage = `registry.example.com/opl/workspace@sha256:${"b".repeat(64)}`;
const env = {
  OPL_RUNTIME_PROVIDER: "tencent-tke-serverless",
  OPL_FABRIC_PROVIDER: "tencent-tke-serverless",
  OPL_WORKSPACE_DOMAIN: "workspace.example.com",
  OPL_CLOUD_IMAGE: `registry.example.com/opl/cloud@sha256:${"a".repeat(64)}`,
  OPL_WORKSPACE_IMAGE: workspaceImage,
  OPL_WORKSPACE_IMAGE_RELEASES_JSON: JSON.stringify({ schemaVersion: 1, releases: [{ version: "26.11.1", image: workspaceImage }] }),
  OPL_AIONUI_ADMIN_PASSWORD_SEED: "unit-test-credential-382716",
  DATABASE_URL: "postgresql://example.invalid/opl_cloud",
  OPL_K8S_NAMESPACE: "workspace",
  OPL_IMAGE_PULL_SECRET_NAME: "tcr-pull",
  OPL_WORKSPACE_STORAGE_CLASS: "cloud-bssd-payg",
  OPL_TENCENT_PROVISIONER_BIN: "/opt/opl/opl-tencent-provisioner",
  TENCENTCLOUD_SECRET_ID: "fixture-id",
  TENCENTCLOUD_SECRET_KEY: "fixture-key",
  TENCENTCLOUD_REGION: "na-siliconvalley",
  OPL_TENCENT_REGION: "na-siliconvalley",
  TENCENT_DEPLOY_KUBECONFIG_REF: "/run/secrets/tke-config",
  TENCENT_DEPLOY_CLUSTER_ID: "cls-serverless",
  RUN_TENCENT_CREATE_RELEASE_EXECUTION: "1",
  TENCENT_TCR_REGISTRY: "registry.example.com",
  [profileKey]: JSON.stringify(serverlessProfile()),
  OPL_TKE_NETWORK_ISOLATION_MODE: "enp",
  OPL_TENCENT_COS_BUCKET: "workspace-archives-1250000000",
  OPL_TENCENT_COS_REGION: "na-siliconvalley",
  OPL_TENCENT_COS_PREFIX: "workspace-archives",
};

test("production readiness admits the documented Air and Pro profile without any CVM NodePool facts", async () => {
  const requested: string[] = [];
  const report = await productionReadiness({ env, commandExists: (tool) => {
    requested.push(tool);
    return true;
  } });
  assert.deepEqual(report.missingEnv, []);
  assert.deepEqual(report.failedChecks, []);
  assert.equal(report.ready, true);
  assert.deepEqual(requested, ["kubectl", env.OPL_TENCENT_PROVISIONER_BIN]);
});

test("production readiness accepts official immutable GHCR Workspace image and rejects untrusted or tagged GHCR refs", async () => {
  const ghcr102 = `ghcr.io/gaofeng21cn/one-person-lab-webui@sha256:${"c".repeat(64)}`;
  const ok = await productionReadiness({
    env: {
      ...env,
      OPL_CLOUD_IMAGE: `ghcr.io/gaofeng21cn/one-person-lab-cloud@sha256:${"e".repeat(64)}`,
      OPL_WORKSPACE_IMAGE: ghcr102,
      OPL_WORKSPACE_IMAGE_RELEASES_JSON: JSON.stringify({ schemaVersion: 1, releases: [{ version: "1.0.2", image: ghcr102 }] }),
    },
    commandExists: () => true,
  });
  assert.equal(ok.ready, true, JSON.stringify(ok.failedChecks));

  for (const bad of [
    `ghcr.io/gaofeng21cn/one-person-lab-webui:1.0.2`,
    `ghcr.io/gaofeng21cn/one-person-lab-webui:1.0.2@sha256:${"c".repeat(64)}`,
    `ghcr.io/untrusted/one-person-lab-webui@sha256:${"c".repeat(64)}`,
  ]) {
    const failed = await productionReadiness({
      env: {
        ...env,
        OPL_WORKSPACE_IMAGE: bad,
        OPL_WORKSPACE_IMAGE_RELEASES_JSON: JSON.stringify({ schemaVersion: 1, releases: [{ version: "1.0.2", image: bad }] }),
      },
      commandExists: () => true,
    });
    assert.equal(failed.ready, false, bad);
    assert.ok(failed.failedChecks.includes("registry_images"), bad);
  }
});

test("production readiness refuses missing inputs, unsupported isolation, mismatched providers and verification flags", async () => {
  const cases = [
    [{ TENCENTCLOUD_SECRET_KEY: "" }, "provider_env"],
    [{ OPL_WORKSPACE_STORAGE_CLASS: "legacy-classes" }, "tencent_serverless_profile"],
    [{ OPL_TKE_NETWORK_ISOLATION_MODE: "none" }, "tke_network_isolation"],
    [{ OPL_TENCENT_COS_BUCKET: "invalid" }, "tencent_cos_location"],
    [{ OPL_TENCENT_REGION: "ap-guangzhou" }, "tencent_region_consistency"],
    [{ OPL_WORKSPACE_DOMAIN: "https://workspace.example.com/path" }, "workspace_domain"],
    [{ OPL_FABRIC_PROVIDER: "tencent-tke" }, "provider_consistency"],
    [{ RUN_TENCENT_CREATE_RELEASE_EXECUTION: "0" }, "live_mutation_guard"],
    [{ OPL_VERIFY_ALLOW_PROVIDER_WRITE: "0" }, "live_mutation_guard"],
    [{ OPL_VERIFY_OTHER: "" }, "live_mutation_guard"],
  ] as const;
  for (const [overrides, expected] of cases) {
    const result = await productionReadiness({ env: { ...env, ...overrides }, commandExists: () => true });
    assert.equal(result.ready, false, expected);
    assert.ok(result.failedChecks.includes(expected), JSON.stringify(result.failedChecks));
  }
});

test("production readiness rejects malformed, cross-region and invalid package profiles", async () => {
  const profile = serverlessProfile();
  const target = profile.targets[0];
  const plan = target.packages[0];
  for (const raw of [
    "{",
    JSON.stringify({ ...profile, schemaVersion: 2 }),
    JSON.stringify({ ...profile, defaultAccountId: undefined }),
    JSON.stringify({ ...profile, targets: [null] }),
    JSON.stringify({ ...profile, targets: [{ ...target, zones: ["ap-guangzhou-1"] }] }),
    JSON.stringify({ ...profile, targets: [{ ...target, packages: [plan, plan] }] }),
    ...[
      { cpuType: "intel" }, { storageSizeGb: 0 }, { billingMode: "PREPAID" },
      { gpuType: "1*T4", gpuCount: 1, gpuVramGiB: 24 },
    ].map((change) => JSON.stringify({ ...profile, targets: [{ ...target, packages: [{ ...plan, ...change }] }] })),
  ]) {
    const result = await productionReadiness({ env: { ...env, [profileKey]: raw }, commandExists: () => true });
    assert.equal(result.ready, false);
    assert.ok(result.failedChecks.includes("tencent_serverless_profile"));
  }
});

test("production readiness supports a non-default full-card GPU target and Pod security groups", async () => {
  const profile = serverlessProfile();
  const [primary] = profile.targets;
  primary.networkIsolationMode = "pod_security_group";
  primary.podSecurityGroupIds = ["sg-workspace"];
  primary.kubeconfigRef = "/run/secrets/tke-config";
  const gpu = {
    ...primary, id: "guangzhou-gpu", region: "ap-guangzhou", clusterId: "cls-gpu",
    zones: ["ap-guangzhou-3", "ap-guangzhou-4"], kubeconfigRef: "/run/secrets/tke-gpu",
    packages: [{ id: "ultra-gpu-100g", cpu: 12, memoryGb: 44, storageSizeGb: 100,
      billingMode: "SERVERLESS_CEILING", gpuType: "1*A10*GNV4", gpuCount: 1, gpuVramGiB: 24 }],
  };
  profile.targets.push(gpu);
  const result = () => productionReadiness({
    env: { ...env, OPL_TKE_NETWORK_ISOLATION_MODE: "pod_security_group", [profileKey]: JSON.stringify(profile) },
    commandExists: () => true,
  });
  assert.equal((await result()).ready, true);
  gpu.packages[0].gpuVramGiB = 23;
  assert.ok((await result()).failedChecks.includes("tencent_serverless_profile"));
  gpu.packages[0].gpuVramGiB = 24;
  gpu.zones.pop();
  assert.ok((await result()).failedChecks.includes("tencent_serverless_profile"));
  gpu.zones.push("ap-guangzhou-4");
  delete primary.podSecurityGroupIds;
  assert.ok((await result()).failedChecks.includes("tencent_serverless_profile"));
});

test("Serverless overlay resolves in Compose and fails closed on missing profile or kubeconfig", () => {
  const overlay = "deploy/portable/compose.fabric-tencent-tke-serverless.yaml";
  const compose = (overrides: Record<string, string> = {}) => spawnSync("docker", [
    "compose", "--env-file", "deploy/portable/opl-cloud.env.example",
    "-f", "compose.yaml", "-f", "deploy/portable/compose.deployment-managed-tke.yaml",
    "-f", overlay, "config", "--format", "json",
  ], {
    encoding: "utf8",
    timeout: 30_000,
    env: {
      PATH: process.env.PATH, HOME: process.env.HOME, ...env,
      OPL_RELEASE_SHA: "1".repeat(40), OPL_RELEASE_TREE: "2".repeat(40),
      OPL_DEPLOYMENT_MODE: "managed_tke", TENCENT_DEPLOY_KUBECONFIG_HOST_PATH: "/tmp/fixture-kubeconfig",
      ...overrides,
    },
  });
  const result = compose();
  assert.equal(result.status, 0, result.stderr);
  const { services } = JSON.parse(result.stdout);
  const fabric = services.fabric;
  assert.equal(fabric.labels["opl.cloud.fabric-provider"], "tencent-tke-serverless");
  assert.equal(fabric.environment.OPL_FABRIC_PROVIDER, "tencent-tke-serverless");
  assert.equal(fabric.environment[profileKey], env[profileKey]);
  assert.equal(fabric.environment.TENCENTCLOUD_REGION, env.OPL_TENCENT_REGION);
  assert.ok(!Object.keys(fabric.environment).some((name) => name.startsWith("OPL_SYSTEM_COMPUTE_")));
  const mount = fabric.volumes.find((item: { target: string }) => item.target === env.TENCENT_DEPLOY_KUBECONFIG_REF);
  assert.equal(mount.source, "/tmp/fixture-kubeconfig");
  assert.equal(mount.read_only, true);
  assert.ok(Object.entries(services).every(([name, service]) => name === "fabric" ||
    !("TENCENTCLOUD_SECRET_KEY" in (service as { environment?: object }).environment!)));
  for (const name of [profileKey, "TENCENT_DEPLOY_KUBECONFIG_REF"]) {
    const failed = compose({ [name]: "" });
    assert.equal(failed.status, 1);
    assert.match(failed.stderr, new RegExp(name));
  }
  assert.match(template, /^OPL_FABRIC_PROVIDER=local-docker$/m);
});


test("Serverless readiness enforces the optional traffic-billed EIP allowlist", async () => {
  const profile = serverlessProfile();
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
    const result = await productionReadiness({ env: { ...env, [profileKey]: raw }, commandExists: () => true });
    assert.equal(result.ready, valid, String(egressEipAttributes));
    assert.equal(result.failedChecks.includes("tencent_serverless_profile"), !valid);
  }
});
