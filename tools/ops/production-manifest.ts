import { decodeWorkspaceImageReleaseCatalog } from "../../packages/contracts/workspace-image-release.ts";
import {
  looksLikeServerlessWorkspaceDomain,
  PROVIDERS,
  REQUIRED_TKE_SERVERLESS_ENV,
  serverlessProductionChecks,
} from "../../services/fabric/ops/production-readiness.ts";
const REQUIRED_COMMON_ENV = [
  "OPL_RUNTIME_PROVIDER",
  "DATABASE_URL",
  "OPL_INTERNAL_SERVICE_TOKEN",
  "OPL_WORKSPACE_DOMAIN",
  "OPL_WORKSPACE_IMAGE",
  "OPL_WORKSPACE_IMAGE_RELEASES_JSON"
];

const REQUIRED_TKE_ENV = [
  "OPL_PUBLIC_URL",
  "OPL_CONSOLE_DOMAIN",
  "OPL_CLOUD_IMAGE",
  "OPL_K8S_NAMESPACE",
  "OPL_INGRESS_CLASS",
  "OPL_IMAGE_PULL_SECRET_NAME",
  "OPL_WORKSPACE_STORAGE_CLASS",
  "OPL_TENCENT_ZONE",
  "OPL_SYSTEM_COMPUTE_NODE_POOL_ID",
  "OPL_SYSTEM_COMPUTE_MACHINE_ID",
  "OPL_SYSTEM_COMPUTE_NODE_NAME",
  "OPL_SYSTEM_COMPUTE_MACHINE_TYPE",
  "OPL_SYSTEM_COMPUTE_CVM_ID",
  "OPL_FABRIC_TENCENT_TKE_PROVIDER_PROFILE_JSON",
  "TENCENT_CBS_DISK_TYPE",
  "TENCENT_DEPLOY_KUBECONFIG_REF",
  "TENCENT_DEPLOY_CLUSTER_ID",
  "TENCENT_TCR_REGISTRY",
  "TENCENT_TCR_NAMESPACE",
  "TENCENT_TCR_REGION"
];

const SECRET_COMMON_ENV = [
  "DATABASE_URL",
  "OPL_INTERNAL_SERVICE_TOKEN"
];

const SECRET_TKE_ENV = [
  "TENCENT_DEPLOY_KUBECONFIG_REF"
];

const FORBIDDEN_VERIFICATION_MUTATION_ENV = [
  "OPL_VERIFY_MUTATION_APPROVAL_JSON",
  "OPL_VERIFY_MUTATION_APPROVAL_ID",
  "OPL_VERIFY_ALLOW_GATEWAY_WRITE",
  "OPL_VERIFY_ALLOW_MODEL_WRITE",
  "OPL_VERIFY_ALLOW_PROVIDER_WRITE"
];

const PROVIDER_CONFIG = new Map<string, { requiredEnv: string[]; secretEnv: string[] }>([
  [PROVIDERS.TENCENT_TKE, {
    requiredEnv: REQUIRED_TKE_ENV,
    secretEnv: SECRET_TKE_ENV
  }],
  [PROVIDERS.TENCENT_TKE_SERVERLESS, {
    requiredEnv: REQUIRED_TKE_SERVERLESS_ENV,
    secretEnv: [...SECRET_TKE_ENV, "TENCENTCLOUD_SECRET_ID", "TENCENTCLOUD_SECRET_KEY"]
  }]
]);

type ManifestEntry = string | { value?: string; secretRef?: string };
type ManifestValues = Record<string, string | undefined>;

function check(id: string, ok: boolean, message: string) {
  return { id, ok, message };
}

function valueOf(entry: ManifestEntry | undefined) {
  if (entry && typeof entry === "object" && "value" in entry) return entry.value;
  if (typeof entry === "string") return entry;
  return "";
}

function hasSecretRef(entry: ManifestEntry | undefined) {
  return Boolean(entry && typeof entry === "object" && entry.secretRef);
}

function hasServerlessSecretRef(entry: ManifestEntry | undefined) {
  return Boolean(entry && typeof entry === "object" && typeof entry.secretRef === "string" &&
    entry.secretRef.trim() && !Object.hasOwn(entry, "value"));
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

function hasValidWorkspaceImageReleases(values: ManifestValues) {
  const catalog = decodeWorkspaceImageReleaseCatalog(
    String(values.OPL_WORKSPACE_IMAGE_RELEASES_JSON || ""),
    String(values.OPL_WORKSPACE_IMAGE || "")
  );
  return Boolean(catalog && catalog.releases.every((release) => looksLikeRegistryImage({ image: release.image, registry: values.TENCENT_TCR_REGISTRY })));
}

function hasDedicatedNodePoolIdentity(values: ManifestValues) {
  const systemPool = String(values.OPL_SYSTEM_COMPUTE_NODE_POOL_ID || "").trim();
  const machineType = String(values.OPL_SYSTEM_COMPUTE_MACHINE_TYPE || "").trim();
  const cvmId = String(values.OPL_SYSTEM_COMPUTE_CVM_ID || "").trim();
  const cvmIdentityValid = machineType === "NativeCVM"
    ? /^ins-[A-Za-z0-9]+$/.test(cvmId)
    : (machineType === "Native" || machineType === "CXM") && cvmId === "";
  return /^np-[A-Za-z0-9-]+$/.test(systemPool) &&
    Boolean(String(values.OPL_SYSTEM_COMPUTE_MACHINE_ID || "").trim()) &&
    Boolean(String(values.OPL_SYSTEM_COMPUTE_NODE_NAME || "").trim()) &&
    cvmIdentityValid;
}

function hasValidTencentProviderProfile(raw: string | undefined, systemPoolID: string | undefined) {
  let profile;
  try {
    profile = JSON.parse(String(raw || ""));
  } catch {
    return false;
  }
  if (!profile || profile.schemaVersion !== 1 || !Array.isArray(profile.packages) || profile.packages.length === 0) return false;
  const packageIDs = new Set();
  const nodePoolIDs = new Set();
  let availableCount = 0;
  for (const item of profile.packages) {
    const compute = item?.compute || {};
    const storage = item?.storage || {};
    const billing = item?.billing || {};
    const packageID = String(item?.id || "").trim();
    const nodePoolID = String(item?.nodePoolId || "").trim();
    const sizeGB = Number(storage.sizeGb);
    if (!packageID || packageIDs.has(packageID) || !String(item?.name || "").trim() ||
      !String(compute.id || "").trim() || !String(compute.server || "").trim() ||
      !String(compute.instanceType || "").trim() || Number(compute.cpu) <= 0 || Number(compute.memoryGb) <= 0 ||
      Number(compute.diskGb) !== sizeGB || !/^np-[A-Za-z0-9-]+$/.test(nodePoolID) || nodePoolID === systemPoolID ||
      nodePoolIDs.has(nodePoolID) || !Number.isInteger(Number(item.maxReplicas)) || Number(item.maxReplicas) <= 0 ||
      !String(item.zone || "").trim() || !Number.isInteger(sizeGB) || sizeGB < 10 || sizeGB % 10 !== 0 ||
      !String(storage.diskType || "").trim() || billing.chargeType !== "PREPAID" || billing.periodMonths !== 1 ||
      billing.renewFlag !== "NOTIFY_AND_MANUAL_RENEW") return false;
    packageIDs.add(packageID);
    nodePoolIDs.add(nodePoolID);
    if (item.available === true) availableCount += 1;
  }
  return availableCount > 0;
}

export function productionManifestRequiredEnv(provider: string = PROVIDERS.TENCENT_TKE) {
  return [...new Set([
    ...REQUIRED_COMMON_ENV,
    ...(PROVIDER_CONFIG.get(provider)?.requiredEnv ?? [])
  ])];
}

export function validateProductionManifest({ env = {} }: { env?: Record<string, ManifestEntry> } = {}) {
  const values = Object.fromEntries(Object.entries(env).map(([key, entry]) => [key, valueOf(entry)]));
  const provider = values.OPL_RUNTIME_PROVIDER || "";
  const fabricProvider = String(values.OPL_FABRIC_PROVIDER || "").trim();
  const providerConfig = PROVIDER_CONFIG.get(provider);
  const serverless = provider === PROVIDERS.TENCENT_TKE_SERVERLESS;
  const requiredEnv = productionManifestRequiredEnv(provider);
  const secretEnv = [
    ...SECRET_COMMON_ENV,
    ...(providerConfig?.secretEnv ?? [])
  ];
  const secretRefPresent = serverless ? hasServerlessSecretRef : hasSecretRef;
  const systemMachineType = String(values.OPL_SYSTEM_COMPUTE_MACHINE_TYPE || "").trim();
  const missingEnv = requiredEnv.filter((key) => {
    if (key === "OPL_SYSTEM_COMPUTE_CVM_ID" && (systemMachineType === "Native" || systemMachineType === "CXM")) {
      return !Object.hasOwn(env, key);
    }
    if (serverless && !secretEnv.includes(key)) return typeof values[key] !== "string" || !values[key].trim();
    return !env[key] || (!secretRefPresent(env[key]) && !String(valueOf(env[key])).trim());
  });
  const inlineSecretEnv = secretEnv.filter((key) => serverless
    ? Object.hasOwn(env, key) && !secretRefPresent(env[key])
    : env[key] && !secretRefPresent(env[key]));
  const hasVerificationMutationAuthority = serverless
    ? Object.keys(env).some((key) => key.startsWith("OPL_VERIFY_"))
    : FORBIDDEN_VERIFICATION_MUTATION_ENV.some((key) => Object.hasOwn(env, key));
  const checks = [
    check("required_env", missingEnv.length === 0, "Every production launch variable must be declared"),
    check("secret_refs", inlineSecretEnv.length === 0, "Sensitive production values must use secretRef"),
    check("runtime_provider", Boolean(providerConfig), "OPL_RUNTIME_PROVIDER must be tencent-tke or tencent-tke-serverless"),
    check("provider_consistency", !fabricProvider || fabricProvider === provider, "OPL_FABRIC_PROVIDER must match OPL_RUNTIME_PROVIDER when both are supplied"),
    ...(serverless ? serverlessProductionChecks(values) : [
      check("tencent_provider_profile", hasValidTencentProviderProfile(values.OPL_FABRIC_TENCENT_TKE_PROVIDER_PROFILE_JSON, values.OPL_SYSTEM_COMPUTE_NODE_POOL_ID), "Tencent Provider Profile must contain executable package and NodePool bindings")
    ]),
    check("verification_mutation_authority", !hasVerificationMutationAuthority, "Ordinary production manifests must not carry real-verification approvals or write flags"),
    ...(serverless ? [
      check("live_mutation_guard", values.RUN_TENCENT_CREATE_RELEASE_EXECUTION === "1", "TKE Serverless requires explicit live-mutation opt-in")
    ] : [check("system_compute_identity", hasDedicatedNodePoolIdentity(values), "System compute identity must be explicit and valid")]),
    check(
      "registry_images",
      looksLikeRegistryImage({ image: values.OPL_CLOUD_IMAGE, registry: values.TENCENT_TCR_REGISTRY }) &&
        looksLikeRegistryImage({ image: values.OPL_WORKSPACE_IMAGE, registry: values.TENCENT_TCR_REGISTRY }),
      "OPL_CLOUD_IMAGE and OPL_WORKSPACE_IMAGE must use TCR or official GHCR repository@sha256 references"
    ),
    check("workspace_image_releases", hasValidWorkspaceImageReleases(values), "Workspace image releases must be unique immutable TCR or official GHCR references and include OPL_WORKSPACE_IMAGE"),
    check("workspace_domain", serverless ? looksLikeServerlessWorkspaceDomain(values.OPL_WORKSPACE_DOMAIN) : looksLikeProductionDomain(values.OPL_WORKSPACE_DOMAIN), "OPL_WORKSPACE_DOMAIN must be a production wildcard domain")
  ];
  const failedChecks = checks.filter((item) => !item.ok).map((item) => item.id);

  return {
    ok: missingEnv.length === 0 && inlineSecretEnv.length === 0 && failedChecks.length === 0,
    missingEnv,
    inlineSecretEnv,
    failedChecks,
    checks
  };
}
