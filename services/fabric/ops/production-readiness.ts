import { access } from "node:fs/promises";
import { constants } from "node:fs";
import { delimiter, join } from "node:path";

import { decodeWorkspaceImageReleaseCatalog } from "../../../packages/contracts/workspace-image-release.ts";

export const PROVIDERS = {
  TENCENT_TKE: "tencent-tke",
  TENCENT_TKE_SERVERLESS: "tencent-tke-serverless"
} as const;

const REQUIRED_COMMON_ENV = [
  "OPL_RUNTIME_PROVIDER",
  "OPL_WORKSPACE_IMAGE",
  "OPL_WORKSPACE_IMAGE_RELEASES_JSON",
  "OPL_WORKSPACE_DOMAIN",
  "OPL_AIONUI_ADMIN_PASSWORD_SEED",
  "DATABASE_URL"
];

const REQUIRED_TKE_ENV = [
  "OPL_CLOUD_IMAGE",
  "OPL_K8S_NAMESPACE",
  "OPL_INGRESS_CLASS",
  "OPL_IMAGE_PULL_SECRET_NAME",
  "OPL_WORKSPACE_STORAGE_CLASS",
  "OPL_TENCENT_PROVISIONER_BIN",
  "OPL_TENCENT_ZONE",
  "TENCENTCLOUD_SECRET_ID",
  "TENCENTCLOUD_SECRET_KEY",
  "TENCENTCLOUD_REGION",
  "TENCENT_DEPLOY_KUBECONFIG_REF",
  "TENCENT_DEPLOY_CLUSTER_ID",
  "TENCENT_CVM_SUBNET_ID",
  "TENCENT_CVM_SECURITY_GROUP_IDS",
  "RUN_TENCENT_CREATE_RELEASE_EXECUTION",
  "TENCENT_TCR_REGISTRY",
  "TENCENT_TCR_NAMESPACE",
  "TENCENT_TCR_REGION"
];

export const REQUIRED_TKE_SERVERLESS_ENV = [
  "OPL_CLOUD_IMAGE",
  "OPL_K8S_NAMESPACE",
  "OPL_IMAGE_PULL_SECRET_NAME",
  "OPL_WORKSPACE_STORAGE_CLASS",
  "OPL_TENCENT_PROVISIONER_BIN",
  "TENCENTCLOUD_SECRET_ID",
  "TENCENTCLOUD_SECRET_KEY",
  "TENCENTCLOUD_REGION",
  "TENCENT_DEPLOY_KUBECONFIG_REF",
  "TENCENT_DEPLOY_CLUSTER_ID",
  "RUN_TENCENT_CREATE_RELEASE_EXECUTION",
  "TENCENT_TCR_REGISTRY",
  "OPL_FABRIC_TENCENT_TKE_SERVERLESS_PROFILE_JSON",
  "OPL_TKE_NETWORK_ISOLATION_MODE",
  "OPL_TENCENT_COS_BUCKET",
  "OPL_TENCENT_COS_REGION"
];

const FORBIDDEN_VERIFICATION_MUTATION_ENV = [
  "OPL_VERIFY_MUTATION_APPROVAL_JSON",
  "OPL_VERIFY_MUTATION_APPROVAL_ID",
  "OPL_VERIFY_ALLOW_GATEWAY_WRITE",
  "OPL_VERIFY_ALLOW_MODEL_WRITE",
  "OPL_VERIFY_ALLOW_PROVIDER_WRITE"
];

const PROVIDER_REQUIRED_ENV: ReadonlyMap<string, string[]> = new Map([
  [PROVIDERS.TENCENT_TKE, REQUIRED_TKE_ENV],
  [PROVIDERS.TENCENT_TKE_SERVERLESS, REQUIRED_TKE_SERVERLESS_ENV]
]);
const REQUIRED_TOOLS = ["kubectl", "env:OPL_TENCENT_PROVISIONER_BIN"];

type RuntimeEnv = Record<string, string | undefined>;
const tencentRegionPattern = /^(?:ap|na|sa|eu|me|af)-[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$/;
const profileIdPattern = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/;

export function isTencentRegion(value: unknown): value is string {
  return typeof value === "string" && tencentRegionPattern.test(value);
}

export function isTencentZoneInRegion(zone: unknown, region: string): zone is string {
  return typeof zone === "string" && /^[1-9][0-9]*$/.test(zone.slice(region.length + 1)) && zone.startsWith(`${region}-`);
}

export function isServerlessNetworkIsolationMode(value: unknown): value is "enp" | "pod_security_group" {
  return value === "enp" || value === "pod_security_group";
}

export function isFullCardServerlessGpu(gpuType: unknown, gpuCount: unknown, gpuVramGiB: unknown): boolean {
  return typeof gpuType === "string" && /^1\*(?:A10\*GNV4|L40S|RTX ?4090)$/i.test(gpuType) &&
    gpuCount === 1 && positiveInteger(gpuVramGiB) && gpuVramGiB >= 24;
}

function positiveInteger(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

function record(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function profileText(value: unknown): value is string {
  return typeof value === "string" && profileIdPattern.test(value);
}

function validServerlessPackage(plan: unknown, multiZone: boolean): plan is Record<string, unknown> & { id: string } {
  if (!record(plan) || !profileText(plan.id) || !positiveInteger(plan.cpu) || plan.cpu > 1024 ||
    !positiveInteger(plan.memoryGb) || plan.memoryGb > 2048 ||
    !positiveInteger(plan.storageSizeGb) || plan.storageSizeGb > 2_147_483_647 ||
    plan.billingMode !== "SERVERLESS_CEILING") return false;
  if (plan.gpuType) return multiZone && isFullCardServerlessGpu(plan.gpuType, plan.gpuCount, plan.gpuVramGiB);
  return plan.cpuType === "amd" && (plan.gpuType === undefined || plan.gpuType === "") &&
    (plan.gpuCount === undefined || plan.gpuCount === 0) && (plan.gpuVramGiB === undefined || plan.gpuVramGiB === 0);
}

function validEgressEIPAttributes(raw: unknown): boolean {
  if (raw === undefined || raw === "") return true;
  if (typeof raw !== "string") return false;
  try {
    let bandwidthToken: string | undefined;
    const attributes: unknown = JSON.parse(raw, (key, value, context?: { source?: string }) => {
      if (key === "InternetMaxBandwidthOut") bandwidthToken = context?.source;
      return value;
    });
    return record(attributes) && Object.keys(attributes).length === 2 &&
      attributes.InternetChargeType === "TRAFFIC_POSTPAID_BY_HOUR" &&
      typeof attributes.InternetMaxBandwidthOut === "number" &&
      /^\d+$/.test(bandwidthToken ?? "") &&
      attributes.InternetMaxBandwidthOut >= 1 && attributes.InternetMaxBandwidthOut <= 200;
  } catch {
    return false;
  }
}

function hasValidServerlessProviderProfile(env: RuntimeEnv): boolean {
  const raw = env.OPL_FABRIC_TENCENT_TKE_SERVERLESS_PROFILE_JSON;
  if (typeof raw !== "string" || !isTencentRegion(env.TENCENTCLOUD_REGION)) return false;
  let profile: unknown;
  try {
    profile = JSON.parse(raw);
  } catch {
    return false;
  }
  if (!record(profile) || profile.schemaVersion !== 1 || !Array.isArray(profile.targets) || profile.targets.length === 0) return false;
  if (profile.defaultAccountId !== undefined && !profileText(profile.defaultAccountId)) return false;
  if (profile.maxActiveWorkspacesPerTenant !== undefined &&
    (!Number.isSafeInteger(profile.maxActiveWorkspacesPerTenant) || Number(profile.maxActiveWorkspacesPerTenant) < 0)) return false;
  if (!profile.defaultAccountId && (!Array.isArray(profile.accountBindings) || profile.accountBindings.length === 0)) return false;
  if (profile.accountBindings !== undefined) {
    const tenants = new Set<string>();
    if (!Array.isArray(profile.accountBindings) || !profile.accountBindings.every((binding) => {
      if (!record(binding) || !profileText(binding.tenantId) || !profileText(binding.accountId) || tenants.has(binding.tenantId)) return false;
      tenants.add(binding.tenantId);
      return true;
    })) return false;
  }

  const targetIds = new Set<string>();
  const clusterNamespaces = new Set<string>();
  let primaryTarget = false;
  for (const target of profile.targets) {
    if (!record(target) || !profileText(target.id) || targetIds.has(target.id) || !isTencentRegion(target.region) ||
      !profileText(target.clusterId) || !profileText(target.namespace) || !profileText(target.storageClass) ||
      !isServerlessNetworkIsolationMode(target.networkIsolationMode) ||
      !hasValidServerlessArchiveLocation(target.cosBucket, target.cosRegion) ||
      (target.cosPrefix !== undefined && (typeof target.cosPrefix !== "string" ||
        (target.cosPrefix !== "" && !target.cosPrefix.replace(/^\/+|\/+$/g, "").split("/").every(profileText)))) ||
      (profile.targets.length > 1 && (typeof target.kubeconfigRef !== "string" || !target.kubeconfigRef.trim())) ||
      !Array.isArray(target.zones) || target.zones.length === 0 ||
      !Array.isArray(target.packages) || target.packages.length === 0) return false;
    const egressKey = Object.keys(target).findLast((key) => key.toLowerCase() === "egresseipattributes");
    if (egressKey !== undefined && !validEgressEIPAttributes(target[egressKey])) return false;
    const region = target.region;
    const scope = [target.clusterId, target.namespace].join("/");
    if (clusterNamespaces.has(scope) || !target.zones.every((zone) => isTencentZoneInRegion(zone, region)) ||
      new Set(target.zones).size !== target.zones.length) return false;
    if (target.networkIsolationMode === "pod_security_group" &&
      (!Array.isArray(target.podSecurityGroupIds) || target.podSecurityGroupIds.length === 0 ||
        !target.podSecurityGroupIds.every(profileText) || new Set(target.podSecurityGroupIds).size !== target.podSecurityGroupIds.length)) return false;

    const packageIds = new Set<string>();
    for (const plan of target.packages) {
      if (!validServerlessPackage(plan, target.zones.length >= 2) || packageIds.has(plan.id)) return false;
      packageIds.add(plan.id);
    }
    primaryTarget ||= region === env.TENCENTCLOUD_REGION && target.clusterId === env.TENCENT_DEPLOY_CLUSTER_ID &&
      target.namespace === env.OPL_K8S_NAMESPACE && target.storageClass === env.OPL_WORKSPACE_STORAGE_CLASS &&
      target.networkIsolationMode === env.OPL_TKE_NETWORK_ISOLATION_MODE && target.cosBucket === env.OPL_TENCENT_COS_BUCKET &&
      target.cosRegion === env.OPL_TENCENT_COS_REGION && (target.cosPrefix ?? "") === (env.OPL_TENCENT_COS_PREFIX || "");
    targetIds.add(target.id);
    clusterNamespaces.add(scope);
  }
  return primaryTarget;
}

export function hasValidServerlessArchiveLocation(bucket: unknown, region: unknown): boolean {
  return typeof bucket === "string" && bucket.length <= 65 && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?-[1-9][0-9]+$/.test(bucket) &&
    isTencentRegion(region);
}

// The installation declares a DNS suffix. The wildcard DNS record and TLS
// certificate for its subdomains are checked by the deployment owner.
export function looksLikeServerlessWorkspaceDomain(domain: unknown): boolean {
  if (typeof domain !== "string" || domain.length > 253) return false;
  const labels = domain.toLowerCase().split(".");
  const tld = labels.at(-1) ?? "";
  return labels.length >= 2 && /[a-z]/.test(tld) && !["localhost", "local"].includes(tld) &&
    labels.every((label) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label));
}

export function serverlessProductionChecks(env: RuntimeEnv) {
  return [
    check("tencent_serverless_profile", hasValidServerlessProviderProfile(env), "TKE Serverless profile must bind ceiling-billed AMD or full-card GPU packages to valid targets and match the primary deployment"),
    check("tke_network_isolation", isServerlessNetworkIsolationMode(env.OPL_TKE_NETWORK_ISOLATION_MODE), "TKE network isolation must use enp or pod_security_group"),
    check("tencent_cos_location", hasValidServerlessArchiveLocation(env.OPL_TENCENT_COS_BUCKET, env.OPL_TENCENT_COS_REGION), "COS archive storage requires a bucket with APPID and a Tencent region"),
    check("tencent_region_consistency", !env.OPL_TENCENT_REGION || env.OPL_TENCENT_REGION === env.TENCENTCLOUD_REGION, "OPL_TENCENT_REGION must match TENCENTCLOUD_REGION when supplied")
  ];
}

function check(id: string, ok: boolean, message: string) {
  return { id, ok, message };
}

const OFFICIAL_GHCR_REGISTRY_PREFIX = "ghcr.io/gaofeng21cn/";

function normalizeRegistry(registry: string | undefined) {
  return String(registry || "").replace(/^https?:\/\//, "").replace(/\/$/, "");
}

function looksLikeRegistryImage({ image, registry }: { image?: string; registry?: string }) {
  const normalizedRegistry = normalizeRegistry(registry);
  const match = String(image || "").match(/^([^@]+)@sha256:[0-9a-f]{64}$/);
  const repository = match?.[1] || "";
  if (!repository || repository.slice(repository.lastIndexOf("/") + 1).includes(":")) {
    return false;
  }
  const matchesConfiguredRegistry = Boolean(normalizedRegistry && repository.startsWith(`${normalizedRegistry}/`));
  return matchesConfiguredRegistry || repository.startsWith(OFFICIAL_GHCR_REGISTRY_PREFIX);
}

function looksLikeProductionDomain(domain: string | undefined) {
  return Boolean(domain && domain.includes(".") && !domain.includes("localhost") && !domain.startsWith("127."));
}

function hasValidWorkspaceImageReleases(env: RuntimeEnv) {
  const catalog = decodeWorkspaceImageReleaseCatalog(env.OPL_WORKSPACE_IMAGE_RELEASES_JSON || "", env.OPL_WORKSPACE_IMAGE || "");
  return Boolean(catalog && catalog.releases.every((release) => looksLikeRegistryImage({ image: release.image, registry: env.TENCENT_TCR_REGISTRY })));
}

function matchesOplAppContract(env: RuntimeEnv) {
  return (
    String(env.OPL_WORKSPACE_DATA_DIR || "/data") === "/data" &&
    String(env.OPL_WORKSPACE_PROJECTS_DIR || "/projects") === "/projects"
  );
}

function hasAionUiAdminPasswordSeed(env: RuntimeEnv) {
  const seed = String(env.OPL_AIONUI_ADMIN_PASSWORD_SEED || "");
  return seed.length >= 24 && !/(password|changeme|change-me|example|placeholder|seed)/i.test(seed);
}

async function commandExistsInPath(command: string, env: RuntimeEnv) {
  if (command.includes("/")) {
    try {
      await access(command, constants.X_OK);
      return true;
    } catch {
      return false;
    }
  }

  const pathValue = env.PATH || process.env.PATH || "";
  for (const dir of pathValue.split(delimiter).filter(Boolean)) {
    try {
      await access(join(dir, command), constants.X_OK);
      return true;
    } catch {
      // Keep scanning PATH.
    }
  }
  return false;
}

export async function productionReadiness({ env = process.env, commandExists = (command) => commandExistsInPath(command, env) }: {
  env?: RuntimeEnv;
  commandExists?: (command: string) => boolean | Promise<boolean>;
} = {}) {
  const missingEnv = [];
  const missingTools = [];
  const provider = env.OPL_RUNTIME_PROVIDER || "";
  const fabricProvider = String(env.OPL_FABRIC_PROVIDER || "").trim();
  const providerEnv = PROVIDER_REQUIRED_ENV.get(provider);
  const serverless = provider === PROVIDERS.TENCENT_TKE_SERVERLESS;
  const hasEnv = (key: string) => Boolean(String(env[key] ?? "").trim());

  const requiredEnv = [
    ...REQUIRED_COMMON_ENV,
    ...(providerEnv ?? [])
  ];
  for (const key of requiredEnv) {
    if (!hasEnv(key)) missingEnv.push(key);
  }
  for (const tool of providerEnv ? REQUIRED_TOOLS : []) {
    const command = tool.startsWith("env:") ? env[tool.slice(4)] : tool;
    if (!command || !(await commandExists(command))) missingTools.push(command || tool);
  }
  const providerEnvReady = (providerEnv ?? []).every(hasEnv) && (
    provider !== PROVIDERS.TENCENT_TKE ||
    String(env.OPL_TENCENT_ZONE).replace(/-\d+$/, "") === String(env.TENCENTCLOUD_REGION)
  );
  const hasVerificationMutationAuthority = serverless
    ? Object.keys(env).some((key) => key.startsWith("OPL_VERIFY_"))
    : FORBIDDEN_VERIFICATION_MUTATION_ENV.some(hasEnv);

  const checks = [
    check("runtime_provider", Boolean(providerEnv), "OPL_RUNTIME_PROVIDER must be tencent-tke or tencent-tke-serverless"),
    check("provider_consistency", !fabricProvider || fabricProvider === provider, "OPL_FABRIC_PROVIDER must match OPL_RUNTIME_PROVIDER when both are supplied"),
    check(
      "registry_images",
      looksLikeRegistryImage({ image: env.OPL_CLOUD_IMAGE, registry: env.TENCENT_TCR_REGISTRY }) &&
        looksLikeRegistryImage({ image: env.OPL_WORKSPACE_IMAGE, registry: env.TENCENT_TCR_REGISTRY }),
      "OPL_CLOUD_IMAGE and OPL_WORKSPACE_IMAGE must use configured TCR or official GHCR repository@sha256 references"
    ),
    check("workspace_image_releases", hasValidWorkspaceImageReleases(env), "Workspace image releases must be unique immutable TCR or official GHCR references and include OPL_WORKSPACE_IMAGE"),
    check("opl_app_contract", matchesOplAppContract(env), "one-person-lab-app must persist /data plus /projects"),
    check("aionui_admin_password_seed", hasAionUiAdminPasswordSeed(env), "AionUI WebUI login must use a strong per-Workspace password seed"),
    check("workspace_domain", serverless ? looksLikeServerlessWorkspaceDomain(env.OPL_WORKSPACE_DOMAIN) : looksLikeProductionDomain(env.OPL_WORKSPACE_DOMAIN), "OPL_WORKSPACE_DOMAIN must be a production wildcard domain"),
    check("database_url", Boolean(env.DATABASE_URL), "DATABASE_URL is required for production persistence"),
    check("provider_env", providerEnvReady, "Runtime provider environment is incomplete or its Tencent zone and region do not match"),
    ...(serverless ? serverlessProductionChecks(env) : []),
    check(
      "live_mutation_guard",
      env.RUN_TENCENT_CREATE_RELEASE_EXECUTION === "1" && !hasVerificationMutationAuthority,
      "Production compute allocation must be enabled without deploying real-verification approval or write authority"
    ),
    check("tools", missingTools.length === 0, "Required production tools are missing")
  ];
  const failedChecks = checks.filter((item) => !item.ok).map((item) => item.id);

  return {
    ready: missingEnv.length === 0 && missingTools.length === 0 && failedChecks.length === 0,
    missingEnv,
    missingTools,
    failedChecks,
    checks
  };
}
