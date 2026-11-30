import {
  isFullCardServerlessGpu,
  isServerlessNetworkIsolationMode,
  isTencentRegion,
  isTencentZoneInRegion,
  PROVIDERS,
} from "../services/fabric/ops/production-readiness.ts";

export const TENCENT_TKE_SERVERLESS_QUALIFICATION_SCHEMA = "opl.workspace-qualification.tke-serverless.v1";
export const TENCENT_TKE_SERVERLESS_PROVIDER = PROVIDERS.TENCENT_TKE_SERVERLESS;

const tiers = {
  "air-2c4g-30g": { cpuMillicores: 2000, memoryMiB: 4096, sizeGiB: 30 },
  "pro-8c16g-100g": { cpuMillicores: 8000, memoryMiB: 16384, sizeGiB: 100 },
  "ultra-gpu-100g": { sizeGiB: 100 },
} as const;
export type QualificationTier = keyof typeof tiers;
type IsolationMode = "enp" | "pod_security_group";

const sha256 = /^sha256:[0-9a-f]{64}$/;
const sourceSha = /^[0-9a-f]{40}$/;
const opaqueId = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$/;
const dayMs = 86_400_000;
const hotStartLimitMs = 30_000;

const writeOperations = [
  "launch", "configuration_rollout", "stop", "refund", "start",
  "archive", "release_disk", "restore",
] as const;

type RunIdentity = {
  provider: typeof TENCENT_TKE_SERVERLESS_PROVIDER;
  sourceSha: string;
  imageDigest: string;
  runId: string;
  accountDigest: string;
};

type Target = {
  tier: QualificationTier;
  clusterId: string;
  namespace: string;
  region: string;
  zones: readonly string[];
  workspaceDigest: string;
  networkIsolationMode: IsolationMode;
};

export type TencentTkeServerlessQualificationRequest = RunIdentity & { targets: readonly Target[] };

// Each observation is linked to the owning system's recorded readback. Times
// are UTC Unix milliseconds from the owner/protected runner, not a local clock.
type Observation = { readbackDigest: string; atMs: number };
type Disk = { diskDigest: string; diskType: "CLOUD_BSSD"; chargeType: "POSTPAID_BY_HOUR"; sizeGiB: number };
type RunningPod = Observation & { podDigest: string; podReady: boolean; dataDigest: string; diskDigest: string };

type Stop = Observation & {
  podDigest: string;
  pod_absent: boolean;
  hotDiskDigest: string;
  charge: Observation & { periodStartMs: number; periodDays: number; ceilingUSDMicros: string };
  refund: Observation & {
    settled: boolean; originalChargeDigest: string; usedDays: number; unusedDays: number; refundUSDMicros: string;
  };
};

export type TencentTkeServerlessTargetEvidence = {
  target: Target;
  launch: RunningPod & {
    substrate: "tke_super_node"; zone: string; disk: Disk;
    cpuType?: string; cpuMillicores: number; memoryMiB: number;
    gpuType?: string; gpuCount?: number; gpuVramGiB?: number;
  };
  rollout: RunningPod & {
    secretSubPath: string; configMapSubPath: string; previousConfigurationDigest: string; configurationDigest: string;
  };
  isolation: Observation & {
    podDigest: string; mode: IsolationMode; crossTenantTrafficDenied: boolean; allowedTrafficPassed: boolean;
  };
  capacity: Observation & {
    decision: "refused"; zones: readonly { zone: string; available: boolean }[];
    debitAttempts: number; providerWriteAttempts: number;
  };
  stop: Stop;
  hotStart: RunningPod & { requestedAtMs: number };
  stopForArchive: Stop;
  archive: Observation & {
    automated: boolean; format: "tar.zst"; diskDigest: string; private: boolean; tenantScoped: boolean;
    objectDigest: string; contentSha256: string; sizeBytes: number;
    head: Observation & { method: "HEAD"; status: number; objectDigest: string; contentSha256: string; sizeBytes: number };
    release: Observation & { requestedAtMs: number; diskDigest: string; diskAbsent: boolean; recycleBinDays: number };
  };
  download: Observation & {
    preSigned: boolean; status: number; objectDigest: string; contentSha256: string; sizeBytes: number;
  };
  restore: RunningPod & { objectDigest: string; verifiedArchiveSha256: string; disk: Disk };
};

type WriteAttempt = {
  id: string;
  operation: (typeof writeOperations)[number];
  accountDigest: string;
  workspaceDigest: string;
};

export type TencentTkeServerlessEvidence = RunIdentity & {
  targets: readonly TencentTkeServerlessTargetEvidence[];
  writeAudit: { complete: boolean; readbackDigest: string; attempts: readonly WriteAttempt[] };
};

// The protected Instance runner collects real owner observations and enforces its
// budget before any mutation. Cloud only reads the run and checks that its exact
// audited attempts were inside the protected scope. It has no mutation callback.
export type TencentTkeServerlessQualificationBoundary = {
  provider: typeof TENCENT_TKE_SERVERLESS_PROVIDER;
  readEvidence(request: TencentTkeServerlessQualificationRequest): Promise<TencentTkeServerlessEvidence>;
  verifyProtectedWriteAuthorization?(request: TencentTkeServerlessQualificationRequest, audit: TencentTkeServerlessEvidence["writeAudit"]): Promise<boolean>;
};

const requiredChecks = [
  "super_node_launch_and_configuration_rollout", "network_isolation", "capacity_refused_before_debit",
  "stop_and_whole_day_refund", "hot_start", "cold_archive_before_disk_release", "download_and_restore",
] as const;

type TargetResult = { tier: QualificationTier; checks: Record<(typeof requiredChecks)[number], boolean> };
export type TencentTkeServerlessQualificationReceipt = Pick<RunIdentity, "provider" | "sourceSha" | "imageDigest" | "runId"> & {
  schema: typeof TENCENT_TKE_SERVERLESS_QUALIFICATION_SCHEMA;
  state: "qualified" | "failed";
  observedAt: string;
  writeAuditVerified: boolean;
  writeAuditDigest: string | null;
  targets: readonly TargetResult[];
  blockingReasons: readonly string[];
};

function matches(pattern: RegExp, value: unknown): boolean {
  return typeof value === "string" && pattern.test(value);
}

function sameSet(actual: readonly string[], expected: readonly string[]): boolean {
  return Array.isArray(actual) && actual.length === expected.length && new Set(actual).size === actual.length &&
    actual.every((item) => expected.includes(item));
}

function validTierSet(list: readonly QualificationTier[]): boolean {
  if (list.length === 1) return list[0] === "air-2c4g-30g";
  return (list.length === 2 || list.length === 3) &&
    list.includes("air-2c4g-30g") && list.includes("pro-8c16g-100g") &&
    (list.length === 2 || list.includes("ultra-gpu-100g"));
}

function validRequest(request: TencentTkeServerlessQualificationRequest): boolean {
  return request?.provider === TENCENT_TKE_SERVERLESS_PROVIDER && matches(sourceSha, request.sourceSha) &&
    matches(sha256, request.imageDigest) && matches(sha256, request.accountDigest) && matches(opaqueId, request.runId) &&
    Array.isArray(request.targets) && request.targets.every((target) => target && Object.hasOwn(tiers, target.tier) &&
      isTencentRegion(target.region) && (target.tier === "ultra-gpu-100g" || target.region === "na-siliconvalley") &&
      matches(opaqueId, target.clusterId) && matches(opaqueId, target.namespace) && matches(sha256, target.workspaceDigest) &&
      isServerlessNetworkIsolationMode(target.networkIsolationMode) && Array.isArray(target.zones) && target.zones.length >= 2 &&
      new Set(target.zones).size === target.zones.length && target.zones.every((zone: string) => isTencentZoneInRegion(zone, target.region))) &&
    validTierSet(request.targets.map(({ tier }) => tier)) &&
    new Set(request.targets.map(({ workspaceDigest }) => workspaceDigest)).size === request.targets.length &&
    new Set(request.targets.filter(({ tier }) => tier !== "ultra-gpu-100g").map(({ clusterId }) => clusterId)).size === 1;
}

function observed(value: Observation | undefined): value is Observation {
  return Boolean(value && matches(sha256, value.readbackDigest) && Number.isSafeInteger(value.atMs) && value.atMs > 0);
}

function validDisk(disk: Disk | undefined, tier: QualificationTier): disk is Disk {
  return Boolean(disk && matches(sha256, disk.diskDigest) && disk.diskType === "CLOUD_BSSD" &&
    disk.chargeType === "POSTPAID_BY_HOUR" && disk.sizeGiB === tiers[tier].sizeGiB);
}

function runningPod(pod: RunningPod | undefined): pod is RunningPod {
  return Boolean(observed(pod) && pod?.podReady === true && matches(sha256, pod.podDigest) &&
    matches(sha256, pod.dataDigest) && matches(sha256, pod.diskDigest));
}

function micros(value: unknown): bigint | null {
  return matches(/^(?:0|[1-9][0-9]{0,18})$/, value) ? BigInt(value as string) : null;
}

function validStop(stop: Stop | undefined, pod: RunningPod, tier: QualificationTier): boolean {
  if (!observed(stop) || !stop || !runningPod(pod) || stop.atMs <= pod.atMs || stop.pod_absent !== true ||
    stop.podDigest !== pod.podDigest || stop.hotDiskDigest !== pod.diskDigest) return false;
  const { charge, refund } = stop;
  if (!observed(charge) || !observed(refund) || refund.settled !== true ||
    charge.atMs > charge.periodStartMs || refund.atMs <= stop.atMs || refund.originalChargeDigest !== charge.readbackDigest ||
    !Number.isSafeInteger(charge.periodStartMs) || charge.periodStartMs < charge.atMs || charge.periodStartMs > pod.atMs ||
    (charge.periodDays !== 30 && (tier !== "ultra-gpu-100g" || charge.periodDays !== 7))) return false;
  const elapsed = stop.atMs - charge.periodStartMs;
  const ceiling = micros(charge.ceilingUSDMicros);
  const usedDays = Math.max(1, Math.ceil(elapsed / dayMs));
  const unusedDays = charge.periodDays - usedDays;
  return elapsed < charge.periodDays * dayMs && ceiling !== null && ceiling > 0n &&
    refund.usedDays === usedDays && refund.unusedDays === unusedDays &&
    micros(refund.refundUSDMicros) === ceiling * BigInt(unusedDays) / BigInt(charge.periodDays);
}

function evaluateTarget(evidence: TencentTkeServerlessTargetEvidence, target: Target): TargetResult {
  const { launch, rollout, isolation, capacity, stop, hotStart, stopForArchive, archive, download, restore } = evidence;
  const plan = tiers[target.tier];
  const computeMatches = "cpuMillicores" in plan
    ? launch?.cpuType === "amd" && launch.cpuMillicores === plan.cpuMillicores && launch.memoryMiB === plan.memoryMiB &&
      !launch.gpuType && (launch.gpuCount === undefined || launch.gpuCount === 0)
    : isFullCardServerlessGpu(launch?.gpuType, launch?.gpuCount, launch?.gpuVramGiB);
  const launchAndRollout = runningPod(launch) && runningPod(rollout) && computeMatches && launch.substrate === "tke_super_node" &&
    target.zones.includes(launch.zone) && validDisk(launch.disk, target.tier) && launch.disk.diskDigest === launch.diskDigest &&
    rollout.atMs > launch.atMs && rollout.podDigest !== launch.podDigest && rollout.diskDigest === launch.diskDigest &&
    rollout.dataDigest === launch.dataDigest && matches(/\S/, rollout.secretSubPath) && matches(/\S/, rollout.configMapSubPath) &&
    matches(sha256, rollout.previousConfigurationDigest) && matches(sha256, rollout.configurationDigest) &&
    rollout.previousConfigurationDigest !== rollout.configurationDigest;
  const networkIsolation = observed(isolation) && observed(rollout) && isolation.atMs >= rollout.atMs &&
    isolation.podDigest === rollout.podDigest && isolation.mode === target.networkIsolationMode &&
    isolation.crossTenantTrafficDenied === true && isolation.allowedTrafficPassed === true;
  const capacityRefused = observed(capacity) && capacity.decision === "refused" && capacity.debitAttempts === 0 &&
    capacity.providerWriteAttempts === 0 && Array.isArray(capacity.zones) &&
    capacity.zones.every((result) => result?.available === false) &&
    sameSet(capacity.zones.map(({ zone }) => zone), target.zones);
  const stopped = validStop(stop, rollout, target.tier) && networkIsolation && stop.atMs > isolation.atMs;
  const hotStarted = stopped && runningPod(hotStart) && Number.isSafeInteger(hotStart.requestedAtMs) &&
    hotStart.requestedAtMs >= stop.refund.atMs && hotStart.atMs >= hotStart.requestedAtMs &&
    hotStart.atMs - hotStart.requestedAtMs <= hotStartLimitMs && hotStart.atMs - stop.atMs < dayMs &&
    hotStart.podDigest !== rollout.podDigest && hotStart.diskDigest === rollout.diskDigest &&
    hotStart.dataDigest === rollout.dataDigest && stopForArchive?.charge?.readbackDigest !== stop.charge.readbackDigest &&
    stopForArchive?.charge?.atMs >= hotStart.requestedAtMs;
  const archivingStopConfirmed = hotStarted && validStop(stopForArchive, hotStart, target.tier);
  const archivedBeforeRelease = archivingStopConfirmed && observed(archive) && archive.automated === true && archive.format === "tar.zst" &&
    archive.atMs >= stopForArchive.atMs + dayMs && archive.private === true && archive.tenantScoped === true &&
    archive.diskDigest === hotStart.diskDigest && matches(sha256, archive.objectDigest) && matches(sha256, archive.contentSha256) &&
    Number.isSafeInteger(archive.sizeBytes) && archive.sizeBytes > 0 && observed(archive.head) &&
    archive.head.atMs >= archive.atMs && archive.head.method === "HEAD" && archive.head.status === 200 &&
    archive.head.objectDigest === archive.objectDigest && archive.head.contentSha256 === archive.contentSha256 &&
    archive.head.sizeBytes === archive.sizeBytes && observed(archive.release) && Number.isSafeInteger(archive.release.requestedAtMs) &&
    archive.release.requestedAtMs > archive.head.atMs && archive.release.atMs >= archive.release.requestedAtMs &&
    archive.release.diskDigest === archive.diskDigest && archive.release.diskAbsent === true && archive.release.recycleBinDays === 0;
  const restored = archivedBeforeRelease && observed(download) && download.atMs >= archive.release.atMs &&
    download.preSigned === true && download.status === 200 && download.objectDigest === archive.objectDigest &&
    download.contentSha256 === archive.contentSha256 && download.sizeBytes === archive.sizeBytes &&
    runningPod(restore) && restore.atMs >= download.atMs && restore.objectDigest === archive.objectDigest &&
    restore.verifiedArchiveSha256 === archive.contentSha256 && validDisk(restore.disk, target.tier) &&
    restore.disk.diskDigest === restore.diskDigest && restore.diskDigest !== archive.diskDigest &&
    restore.podDigest !== hotStart.podDigest && restore.dataDigest === hotStart.dataDigest;
  return {
    tier: target.tier,
    checks: {
      super_node_launch_and_configuration_rollout: launchAndRollout,
      network_isolation: networkIsolation,
      capacity_refused_before_debit: capacityRefused,
      stop_and_whole_day_refund: stopped,
      hot_start: hotStarted,
      cold_archive_before_disk_release: archivedBeforeRelease,
      download_and_restore: restored,
    },
  };
}

function sameTarget(actual: Target | undefined, expected: Target): boolean {
  return Boolean(actual && actual.tier === expected.tier && actual.clusterId === expected.clusterId &&
    actual.namespace === expected.namespace && actual.region === expected.region && actual.workspaceDigest === expected.workspaceDigest &&
    actual.networkIsolationMode === expected.networkIsolationMode && sameSet(actual.zones, expected.zones));
}

async function verifyWriteAudit(request: TencentTkeServerlessQualificationRequest,
  audit: TencentTkeServerlessEvidence["writeAudit"], boundary: TencentTkeServerlessQualificationBoundary): Promise<boolean> {
  if (audit?.complete !== true || !matches(sha256, audit.readbackDigest) || !Array.isArray(audit.attempts)) return false;
  if (audit.attempts.length === 0) return true;
  const attemptIds = new Set<string>();
  const inScope = audit.attempts.every((attempt) => {
    if (!attempt || !matches(opaqueId, attempt.id) || attemptIds.has(attempt.id) || !writeOperations.includes(attempt.operation) ||
      attempt.accountDigest !== request.accountDigest || !request.targets.some(({ workspaceDigest }) => workspaceDigest === attempt.workspaceDigest)) return false;
    attemptIds.add(attempt.id);
    return true;
  });
  return inScope && (await boundary.verifyProtectedWriteAuthorization?.(request, audit)) === true;
}

export async function runTencentTkeServerlessQualification(
  request: TencentTkeServerlessQualificationRequest,
  boundary: TencentTkeServerlessQualificationBoundary,
): Promise<TencentTkeServerlessQualificationReceipt> {
  const blockingReasons: string[] = [];
  const targets: TargetResult[] = [];
  let writeAuditVerified = false;
  let writeAuditDigest: string | null = null;
  if (!validRequest(request) || boundary?.provider !== TENCENT_TKE_SERVERLESS_PROVIDER) {
    blockingReasons.push("qualification_scope_invalid");
  } else {
    try {
      const evidence = await boundary.readEvidence(request);
      if (evidence?.provider !== request.provider || evidence.runId !== request.runId || evidence.sourceSha !== request.sourceSha ||
        evidence.imageDigest !== request.imageDigest || evidence.accountDigest !== request.accountDigest ||
        !Array.isArray(evidence.targets) || evidence.targets.length !== request.targets.length) {
        blockingReasons.push("qualification_readback_scope_mismatch");
      } else {
        writeAuditVerified = await verifyWriteAudit(request, evidence.writeAudit, boundary);
        if (!writeAuditVerified) blockingReasons.push("write_audit_missing_or_outside_protected_scope");
        else writeAuditDigest = evidence.writeAudit.readbackDigest;
        for (const expected of request.targets) {
          const actual = evidence.targets.find((item) => sameTarget(item?.target, expected));
          if (!actual) {
            blockingReasons.push(`${expected.tier}:target_readback_missing`);
            continue;
          }
          const result = evaluateTarget(actual, expected);
          targets.push(result);
          for (const check of requiredChecks) {
            if (!result.checks[check]) blockingReasons.push(`${expected.tier}:${check}`);
          }
        }
      }
    } catch {
      blockingReasons.push("qualification_readback_unavailable");
    }
  }
  return {
    schema: TENCENT_TKE_SERVERLESS_QUALIFICATION_SCHEMA,
    provider: TENCENT_TKE_SERVERLESS_PROVIDER,
    sourceSha: matches(sourceSha, request?.sourceSha) ? request.sourceSha : "",
    imageDigest: matches(sha256, request?.imageDigest) ? request.imageDigest : "",
    runId: matches(opaqueId, request?.runId) ? request.runId : "",
    observedAt: new Date().toISOString(),
    state: blockingReasons.length === 0 ? "qualified" : "failed",
    targets,
    writeAuditVerified,
    writeAuditDigest,
    blockingReasons,
  };
}

export function isQualifiedTencentTkeServerlessReceipt(
  receipt: TencentTkeServerlessQualificationReceipt | null | undefined,
  requiredTiers?: readonly QualificationTier[],
): boolean {
  return Boolean(receipt && receipt.schema === TENCENT_TKE_SERVERLESS_QUALIFICATION_SCHEMA &&
    receipt.provider === TENCENT_TKE_SERVERLESS_PROVIDER && receipt.state === "qualified" && receipt.writeAuditVerified === true &&
    matches(sha256, receipt.writeAuditDigest) &&
    matches(sourceSha, receipt.sourceSha) && matches(sha256, receipt.imageDigest) && matches(opaqueId, receipt.runId) &&
    typeof receipt.observedAt === "string" && Number.isFinite(Date.parse(receipt.observedAt)) &&
    Array.isArray(receipt.blockingReasons) && receipt.blockingReasons.length === 0 && Array.isArray(receipt.targets) &&
    receipt.targets.every((target) => target && requiredChecks.every((check) => target.checks?.[check] === true)) &&
    validTierSet(receipt.targets.map(({ tier }) => tier)) &&
    (requiredTiers === undefined || (Array.isArray(requiredTiers) && validTierSet(requiredTiers) &&
      requiredTiers.every((tier) => receipt.targets.some((target) => target.tier === tier)))));
}
