import assert from "node:assert/strict";
import test from "node:test";

import {
  isQualifiedTencentTkeServerlessReceipt,
  runTencentTkeServerlessQualification,
  tencentTkeServerlessWriteAuditDigest,
  TENCENT_TKE_SERVERLESS_PROVIDER as provider,
  TENCENT_TKE_SERVERLESS_QUALIFICATION_SCHEMA as schema,
  type TencentTkeServerlessEvidence,
  type TencentTkeServerlessQualificationBoundary,
  type TencentTkeServerlessQualificationRequest,
  type TencentTkeServerlessTargetEvidence,
} from "../../tools/workspace-qualification-tencent-tke-serverless.ts";
import { evaluatePrepaidRetirementReadiness } from "../../tools/workspace-prepaid-retirement-census.ts";

const day = 86_400_000;
const epoch = Date.parse("2026-11-20T00:00:00Z");
const digest = (value: number) => `sha256:${value.toString(16).padStart(64, "0")}`;

function fixture(includeGpu = false) {
  const request: TencentTkeServerlessQualificationRequest = {
    provider, sourceSha: "a".repeat(40), imageDigest: digest(1), runId: "test-run", accountDigest: digest(2),
    targets: (includeGpu ? ["air-2c4g-30g", "pro-8c16g-100g", "ultra-gpu-100g"] as const
      : ["air-2c4g-30g", "pro-8c16g-100g"] as const).map((tier, index) => ({
      tier, clusterId: index === 2 ? "cls-gpu" : "cls-sv", namespace: "workspaces",
      region: index === 2 ? "ap-guangzhou" : "na-siliconvalley",
      zones: index === 2 ? ["ap-guangzhou-3", "ap-guangzhou-4"] : ["na-siliconvalley-1", "na-siliconvalley-2"],
      workspaceDigest: digest(3 + index), networkIsolationMode: index === 2 ? "pod_security_group" : "enp",
    })),
  };
  const targets = request.targets.map((target, index): TencentTkeServerlessTargetEvidence => {
    let nextId = 100 * (index + 1);
    const nextDigest = () => digest(nextId++);
    const observed = (elapsed: number) => ({ atMs: epoch + elapsed, readbackDigest: nextDigest() });
    const disk = { diskDigest: nextDigest(), diskType: "CLOUD_BSSD", chargeType: "POSTPAID_BY_HOUR",
      sizeGiB: index === 0 ? 30 : 100 } as const;
    const dataDigest = nextDigest();
    const running = (elapsed: number) => ({
      ...observed(elapsed), podDigest: nextDigest(), podReady: true, diskDigest: disk.diskDigest, dataDigest,
    });
    const launch = {
      ...running(1000), substrate: "tke_super_node", zone: target.zones[0], disk,
      cpuMillicores: [2000, 8000, 12000][index], memoryMiB: [4096, 16384, 45056][index],
      ...(index === 2 ? { gpuType: "1*A10*GNV4", gpuCount: 1, gpuVramGiB: 24 } : { cpuType: "amd" }),
    } as const;
    const rollout = {
      ...running(2000), secretSubPath: "token", configMapSubPath: "configuration.yml",
      previousConfigurationDigest: nextDigest(), configurationDigest: nextDigest(),
    };
    const stopped = (podDigest: string, started: number, stoppedAt: number): TencentTkeServerlessTargetEvidence["stop"] => {
      const charge = { ...observed(started), periodStartMs: epoch + started - 500, periodDays: 30, ceilingUSDMicros: "60000001" };
      const usedDays = Math.ceil((stoppedAt - started) / day);
      return {
        ...observed(stoppedAt), podDigest, pod_absent: true, hotDiskDigest: disk.diskDigest, charge,
        refund: { ...observed(stoppedAt + 100), settled: true, originalChargeDigest: charge.readbackDigest,
          usedDays, unusedDays: 30 - usedDays, refundUSDMicros: String(60000001n * BigInt(30 - usedDays) / 30n) },
      };
    };
    const firstStop = day + 5000;
    const requestedAt = firstStop + 3000;
    const hotStart = { ...running(requestedAt + 9000), requestedAtMs: epoch + requestedAt };
    const secondStop = requestedAt + 24_000;
    const archivedAt = secondStop + day;
    const object = { objectDigest: nextDigest(), contentSha256: nextDigest(), sizeBytes: 1234 };
    const download = { ...observed(archivedAt + 5000), ...object, preSigned: true, status: 200 };
    const newDisk = { ...disk, diskDigest: nextDigest() };
    return {
      target, launch, rollout,
      isolation: { ...observed(3000), podDigest: rollout.podDigest, mode: target.networkIsolationMode,
        crossTenantTrafficDenied: true, allowedTrafficPassed: true },
      capacity: { ...observed(900), decision: "confirmed", sourceSha: request.sourceSha, stage: "resource_preflight",
        operationReadbackDigest: nextDigest(), zoneReadbackDigest: nextDigest(),
        zones: target.zones.map((zone, zoneIndex) => ({ zone, available: zoneIndex === 0 })) },
      stop: stopped(rollout.podDigest, 500, firstStop),
      hotStart, stopForArchive: stopped(hotStart.podDigest, requestedAt + 100, secondStop),
      archive: {
        ...observed(archivedAt), ...object, automated: true, format: "tar.zst", diskDigest: disk.diskDigest,
        private: true, tenantScoped: true,
        head: { ...observed(archivedAt + 1000), ...object, method: "HEAD", status: 200 },
        release: { ...observed(archivedAt + 3000), requestedAtMs: epoch + archivedAt + 2000,
          diskDigest: disk.diskDigest, diskAbsent: true, recycleBinDays: 0 },
      },
      download,
      restore: { ...running(archivedAt + 10_000), diskDigest: newDisk.diskDigest, disk: newDisk,
        objectDigest: object.objectDigest, verifiedArchiveSha256: object.contentSha256 },
    };
  });
  const writeOperations = [
    "launch", "configuration_rollout", "stop", "refund", "start", "stop", "refund", "archive", "release_disk", "restore",
  ] as const;
  const attempts = request.targets.flatMap((target, targetIndex) => writeOperations.map((operation, operationIndex) => ({
    id: `write-${targetIndex}-${operationIndex}`,
    operation,
    accountDigest: request.accountDigest,
    workspaceDigest: target.workspaceDigest,
    readbackDigest: digest(500 + targetIndex * 20 + operationIndex),
    atMs: epoch + 700 + operationIndex,
  })));
  const evidence: TencentTkeServerlessEvidence = {
    ...request, targets,
    writeAudit: { complete: true, readbackDigest: tencentTkeServerlessWriteAuditDigest(request, attempts), attempts },
  };
  const boundary: TencentTkeServerlessQualificationBoundary = {
    provider, readEvidence: async () => evidence, verifyProtectedWriteAuthorization: async () => true,
  };
  return { request, evidence, boundary, air: targets[0] };
}

test("qualification checks both Silicon Valley AMD tiers and can include an on-demand full-card GPU tier", async () => {
  for (const includeGpu of [false, true]) {
    const { request, boundary } = fixture(includeGpu);
    const receipt = await runTencentTkeServerlessQualification(request, boundary);
    assert.equal(receipt.schema, schema);
    assert.equal(receipt.state, "qualified", JSON.stringify(receipt.blockingReasons));
    assert.equal(receipt.provider, provider);
    assert.equal(receipt.imageDigest, request.imageDigest);
    assert.equal(receipt.sourceSha, request.sourceSha);
    assert.equal(receipt.targets.length, includeGpu ? 3 : 2);
    assert.ok(receipt.targets.every(({ checks }) => Object.values(checks).length === 7 && Object.values(checks).every(Boolean)));
    assert.doesNotMatch(JSON.stringify(receipt), /cls-sv|workspaces|configuration.yml/);
  }
});

test("qualification fails closed on absent readbacks or mismatched target identity", async () => {
  const { request, evidence, boundary } = fixture();
  evidence.targets[0].target = { ...request.targets[0], namespace: "other" };
  assert.ok((await runTencentTkeServerlessQualification(request, boundary)).blockingReasons.includes("air-2c4g-30g:target_readback_missing"));
  evidence.targets = evidence.targets.slice(0, 1);
  const receipt = await runTencentTkeServerlessQualification(request, boundary);
  assert.equal(receipt.state, "failed");
  assert.deepEqual(receipt.blockingReasons, ["qualification_readback_scope_mismatch"]);
  const unavailable = await runTencentTkeServerlessQualification(request, {
    provider, readEvidence: async () => { throw new Error("private provider detail"); },
  });
  assert.deepEqual(unavailable.blockingReasons, ["qualification_readback_unavailable"]);
  assert.doesNotMatch(JSON.stringify(unavailable), /private provider detail/);
});

test("a single Air run qualifies only Air for an Instance's declared retirement scope", async () => {
  const { request, evidence, boundary, air } = fixture();
  request.targets = [air.target];
  evidence.targets = [air];
  evidence.writeAudit.attempts = evidence.writeAudit.attempts.filter((attempt) =>
    attempt.workspaceDigest === air.target.workspaceDigest);
  evidence.writeAudit.readbackDigest = tencentTkeServerlessWriteAuditDigest(request, evidence.writeAudit.attempts);
  const receipt = await runTencentTkeServerlessQualification(request, boundary);
  assert.deepEqual(receipt.blockingReasons, []);
  assert.deepEqual(receipt.targets.map(({ tier }) => tier), ["air-2c4g-30g"]);
  assert.ok(isQualifiedTencentTkeServerlessReceipt(receipt));
  const obligations = { activePrepaidCvmNodePools: 0, activePrepaidCbsObligations: 0, qualificationReceipt: receipt };
  assert.ok(evaluatePrepaidRetirementReadiness({ ...obligations, requiredQualificationTiers: ["air-2c4g-30g"] }).ready);
  assert.equal(evaluatePrepaidRetirementReadiness(obligations).ready, false);
  assert.equal(evaluatePrepaidRetirementReadiness({ ...obligations, requiredQualificationTiers: [] }).ready, false);

  air.archive.automated = false;
  const failed = await runTencentTkeServerlessQualification(request, boundary);
  assert.equal(isQualifiedTencentTkeServerlessReceipt(failed), false);
  assert.ok(failed.blockingReasons.includes("air-2c4g-30g:cold_archive_before_disk_release"));
  request.targets = [{ ...air.target, tier: "pro-8c16g-100g" }];
  assert.deepEqual((await runTencentTkeServerlessQualification(request, boundary)).blockingReasons, ["qualification_scope_invalid"]);
});

test("qualification refuses invalid, skipped and out-of-order lifecycle proof", async () => {
  const changes: [string, (evidence: TencentTkeServerlessTargetEvidence) => void][] = [
    ["super_node_launch_and_configuration_rollout", (target) => { target.rollout.secretSubPath = ""; }],
    ["super_node_launch_and_configuration_rollout", (target) => { target.rollout.configurationDigest = target.rollout.previousConfigurationDigest; }],
    ["super_node_launch_and_configuration_rollout", (target) => { target.launch.readbackDigest = ""; }],
    ["network_isolation", (target) => { target.isolation.crossTenantTrafficDenied = false; }],
    ["network_isolation", (target) => { target.isolation.mode = "pod_security_group"; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.zones = [{ zone: target.target.zones[1], available: false }]; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.zones[0].available = false; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.zones = []; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.zones = [target.capacity.zones[0], target.capacity.zones[0]]; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.sourceSha = "b".repeat(40); }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.stage = "runtime"; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.atMs = target.launch.atMs + 1; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.operationReadbackDigest = ""; }],
    ["capacity_preflight_before_debit", (target) => { target.capacity.zoneReadbackDigest = ""; }],
    ["stop_and_whole_day_refund", (target) => { target.stop.pod_absent = false; }],
    ["stop_and_whole_day_refund", (target) => { target.stop.charge.atMs = target.rollout.atMs + 1; }],
    ["stop_and_whole_day_refund", (target) => { target.stop.refund.atMs = target.stop.atMs - 1; }],
    ["stop_and_whole_day_refund", (target) => { target.stop.refund.refundUSDMicros = "56000001"; }],
    ["hot_start", (target) => { target.hotStart.atMs = target.hotStart.requestedAtMs + 30_001; }],
    ["hot_start", (target) => { target.hotStart.diskDigest = digest(20); }],
    ["cold_archive_before_disk_release", (target) => { target.archive.atMs = target.stopForArchive.atMs + day - 1; }],
    ["cold_archive_before_disk_release", (target) => { target.archive.head.contentSha256 = digest(21); }],
    ["cold_archive_before_disk_release", (target) => { target.archive.release.requestedAtMs = target.archive.head.atMs - 1; }],
    ["cold_archive_before_disk_release", (target) => { target.archive.release.recycleBinDays = 7; }],
    ["cold_archive_before_disk_release", (target) => { target.archive.release.diskAbsent = false; }],
    ["download_and_restore", (target) => { target.download.status = 403; }],
    ["download_and_restore", (target) => { target.restore.dataDigest = digest(22); }],
    ["download_and_restore", (target) => { target.restore.verifiedArchiveSha256 = digest(23); }],
  ];
  for (const [check, mutate] of changes) {
    const { request, air, boundary } = fixture();
    mutate(air);
    const receipt = await runTencentTkeServerlessQualification(request, boundary);
    assert.equal(receipt.state, "failed", check);
    assert.ok(receipt.blockingReasons.includes(`air-2c4g-30g:${check}`), JSON.stringify(receipt.blockingReasons));
  }
});

test("qualification binds optional GPU readback and refuses fractional or T4 hardware", async () => {
  const { request, evidence, boundary } = fixture(true);
  evidence.targets[2].launch.gpuType = "1*T4";
  assert.ok((await runTencentTkeServerlessQualification(request, boundary)).blockingReasons.includes("ultra-gpu-100g:super_node_launch_and_configuration_rollout"));
  evidence.targets[2].launch.gpuType = "0.5*L40S";
  assert.equal((await runTencentTkeServerlessQualification(request, boundary)).state, "failed");
  evidence.targets = evidence.targets.slice(0, 2);
  assert.equal((await runTencentTkeServerlessQualification(request, boundary)).state, "failed");
});

test("audited writes require explicit protected authorization scoped to the test account and Workspace", async () => {
  const { request, evidence, boundary } = fixture();
  const attempts = evidence.writeAudit.attempts;
  boundary.verifyProtectedWriteAuthorization = undefined;
  assert.equal((await runTencentTkeServerlessQualification(request, boundary)).state, "failed");
  let calls = 0;
  boundary.verifyProtectedWriteAuthorization = async (actualRequest, audit) => {
    calls += 1;
    assert.deepEqual(actualRequest, request);
    assert.deepEqual(audit.attempts, attempts);
    return true;
  };
  const verified = await runTencentTkeServerlessQualification(request, boundary);
  assert.equal(verified.state, "qualified");
  assert.equal(verified.writeAuditDigest, evidence.writeAudit.readbackDigest);
  assert.equal(tencentTkeServerlessWriteAuditDigest(request, attempts),
    tencentTkeServerlessWriteAuditDigest(request, [...attempts].reverse()));
  evidence.writeAudit.attempts = attempts.map((attempt, index) => index === 0 ? { ...attempt, workspaceDigest: digest(8) } : attempt);
  evidence.writeAudit.readbackDigest = tencentTkeServerlessWriteAuditDigest(request, evidence.writeAudit.attempts);
  assert.equal((await runTencentTkeServerlessQualification(request, boundary)).writeAuditVerified, false);
  assert.equal(calls, 1);
  evidence.writeAudit.attempts = [...attempts, attempts[0]];
  evidence.writeAudit.readbackDigest = tencentTkeServerlessWriteAuditDigest(request, evidence.writeAudit.attempts);
  assert.equal((await runTencentTkeServerlessQualification(request, boundary)).writeAuditVerified, false);
  evidence.writeAudit.attempts = attempts;
  evidence.writeAudit.complete = false;
  assert.equal((await runTencentTkeServerlessQualification(request, boundary)).writeAuditVerified, false);
});

test("prepaid retirement requires known zero obligations and a complete qualified Serverless receipt", async () => {
  const { request, boundary } = fixture();
  const qualificationReceipt = await runTencentTkeServerlessQualification(request, boundary);
  const obligations = { activePrepaidCvmNodePools: 0, activePrepaidCbsObligations: 0, qualificationReceipt };
  assert.deepEqual(evaluatePrepaidRetirementReadiness(obligations), { ready: true, blockingReasons: [] });
  assert.deepEqual(evaluatePrepaidRetirementReadiness({
    activePrepaidCvmNodePools: 1, activePrepaidCbsObligations: 2, qualificationReceipt: null,
  }), {
    ready: false, blockingReasons: [
      "active_prepaid_cvm_node_pools", "active_prepaid_cbs_obligations", "serverless_qualification_missing_or_unqualified",
    ],
  });
  assert.deepEqual(evaluatePrepaidRetirementReadiness({
    ...obligations, activePrepaidCvmNodePools: null, activePrepaidCbsObligations: -1,
    qualificationReceipt: { ...qualificationReceipt, targets: [] },
  }), {
    ready: false, blockingReasons: [
      "prepaid_cvm_node_pool_census_unknown", "prepaid_cbs_census_unknown", "serverless_qualification_missing_or_unqualified",
    ],
  });
  assert.equal(evaluatePrepaidRetirementReadiness({
    ...obligations, qualificationReceipt: { ...qualificationReceipt, state: "failed" },
  }).ready, false);
});
