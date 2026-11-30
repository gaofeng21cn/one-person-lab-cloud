import { readFileSync } from "node:fs";
import path from "node:path";
import assert from "node:assert/strict";
import test from "node:test";

import { getWorkspaceSubscription } from "../../apps/console-ui/src/api/workspace-subscription-api.ts";
import { decodeWorkspaceTransactions } from "../../apps/console-ui/src/api/workspace-transactions-api.ts";
import { createServerlessLifecycleQuote, getWorkspaceArchiveDownloadLink } from "../../apps/console-ui/src/api/workspace-serverless-api.ts";
import { createWorkspaceQuote, listAvailableComputePlans, projectCustomerWorkspace } from "../../apps/console-ui/src/api/workspaces-api.ts";
import {
  computeServerlessCeilingMicros,
  formatArchiveSizeBytes,
  formatDailyUsdPrice,
  presentServerlessCustodyBanner,
  presentServerlessTierMeta,
  presentWorkspaceLifecycle,
  previewWholeDayStopRefund
} from "../../apps/console-ui/src/app/workspace-experience-model.ts";

test("previewWholeDayStopRefund mirrors integer whole-day floor settlement from contracts/go", () => {
  const startIso = "2026-11-01T00:00:00Z";
  const startMs = Date.parse(startIso);

  // Stop at exact start or 1 second later => minimum 1 used day, 29 refunded days ($58.00).
  assert.deepEqual(previewWholeDayStopRefund({ ceilingUsdMicros: "60000000", periodDays: 30, periodStartIso: startIso, nowMs: startMs }), {
    usedDays: 1, refundedDays: 29, periodDays: 30, refundUsdMicros: "58000000"
  });
  assert.deepEqual(previewWholeDayStopRefund({ ceilingUsdMicros: "60000000", periodDays: 30, periodStartIso: startIso, nowMs: startMs + 1_000 }), {
    usedDays: 1, refundedDays: 29, periodDays: 30, refundUsdMicros: "58000000"
  });

  // Exact 24h boundary => still 1 used day; 24h + 1ms => rounds up to 2 used days.
  assert.equal(previewWholeDayStopRefund({ ceilingUsdMicros: "60000000", periodDays: 30, periodStartIso: startIso, nowMs: startMs + 86_400_000 })?.usedDays, 1);
  assert.equal(previewWholeDayStopRefund({ ceilingUsdMicros: "60000000", periodDays: 30, periodStartIso: startIso, nowMs: startMs + 86_400_001 })?.usedDays, 2);

  // At or past end of 30d period => 30 used days, 0 refunded days, $0.
  assert.deepEqual(previewWholeDayStopRefund({ ceilingUsdMicros: "60000000", periodDays: 30, periodStartIso: startIso, nowMs: startMs + 31 * 86_400_000 }), {
    usedDays: 30, refundedDays: 0, periodDays: 30, refundUsdMicros: "0"
  });

  // Single final floor division when ceiling is not divisible by periodDays:
  // floor(10_000_000 * 6 / 7) = floor(60_000_000 / 7) = 8_571_428 (never per-day round-then-multiply).
  assert.deepEqual(previewWholeDayStopRefund({ ceilingUsdMicros: "10000000", periodDays: 7, periodStartIso: startIso, nowMs: startMs + 10_000 }), {
    usedDays: 1, refundedDays: 6, periodDays: 7, refundUsdMicros: "8571428"
  });

  // Ultra 7d $280 stopped on day 2 => 5 remaining days => $200.00.
  assert.deepEqual(previewWholeDayStopRefund({ ceilingUsdMicros: "280000000", periodDays: 7, periodStartIso: startIso, nowMs: startMs + 86_400_000 + 60_000 }), {
    usedDays: 2, refundedDays: 5, periodDays: 7, refundUsdMicros: "200000000"
  });
});

test("serverless tier formatting, custody banners, and DTO projections remain consistent", () => {
  assert.equal(formatDailyUsdPrice("2000000"), "$2 / 天");
  assert.equal(formatDailyUsdPrice("6000000"), "$6 / 天");
  assert.equal(formatDailyUsdPrice("40000000"), "$40 / 天");
  assert.equal(computeServerlessCeilingMicros("40000000", 7), "280000000");
  assert.equal(computeServerlessCeilingMicros("40000000", 30), "1200000000");
  assert.equal(formatArchiveSizeBytes("2048"), "2.0 KB");
  assert.equal(formatArchiveSizeBytes("5368709120"), "5.00 GB");

  assert.equal(presentServerlessTierMeta({ id: "comp-air", tierCode: "air-2c4g-30g", name: "Air 轻享版", vcpus: 2, memoryMiB: 4096 }).badge, "Air");
  assert.equal(presentServerlessTierMeta({ id: "comp-pro", tierCode: "pro-8c16g-100g", name: "Pro 专业版", vcpus: 8, memoryMiB: 16384 }).badge, "Pro");
  const ultraMeta = presentServerlessTierMeta({ id: "comp-ultra", tierCode: "ultra-gpu-100g", name: "Ultra 智算版", vcpus: 12, memoryMiB: 45056, gpuType: "1*A10*GNV4", gpuCount: 1, gpuVramGiB: 24 });
  assert.equal(ultraMeta.badge, "Ultra");
  assert.match(ultraMeta.subtitle, /24 GiB 显存/);

  assert.equal(presentWorkspaceLifecycle("stopped_hot").label, "已关机・数据热保留");
  assert.equal(presentWorkspaceLifecycle("archiving").label, "数据归档中");
  assert.equal(presentWorkspaceLifecycle("archived_cold").label, "已归档・冷存保护");
  assert.equal(presentWorkspaceLifecycle("restoring").label, "正在恢复数据并开机");

  assert.equal(presentServerlessCustodyBanner({ state: "active", billingMode: "serverless_ceiling" })?.title, "7×24 持续运行（不自动休眠）");
  assert.equal(presentServerlessCustodyBanner({ state: "stopped_hot", billingMode: "serverless_ceiling", hotRetentionUntil: "2026-12-02T00:00:00Z" })?.title, "已关机・数据热保留");
  assert.equal(presentServerlessCustodyBanner({ state: "archived_cold", billingMode: "serverless_ceiling", coldRetentionUntil: "2027-03-01T00:00:00Z", archiveSizeBytes: "1048576" })?.title, "已归档・冷存保护");

  const projected = projectCustomerWorkspace({
    id: "ws-sv-1", name: "Research Air", computePlanId: "c-air", storagePlanId: "s-air",
    deliveryModel: "agent_saas", status: "stopped_hot", resourceReadiness: "unavailable", applicationAvailability: "unavailable",
    createdAt: "2026-11-30T00:00:00Z", updatedAt: "2026-11-30T01:00:00Z", version: "2",
    billingMode: "serverless_ceiling", tierCode: "air-2c4g-30g", region: "na-siliconvalley",
    stoppedAt: "2026-11-30T01:00:00Z", hotRetentionUntil: "2026-12-01T01:00:00Z",
    dailyUSDMicros: "2000000", currentPeriodDays: 30
  });
  assert.equal(projected.billingMode, "serverless_ceiling");
  assert.equal(projected.tierCode, "air-2c4g-30g");
  assert.equal(projected.hotRetentionUntil, "2026-12-01T01:00:00Z");
});

test("API decoders accept serverless offers, quotes with periodDays, subscriptions, stop_refund transactions, and archive links", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });

  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    if (url.startsWith("/api/v2/catalog/compute-plans")) {
      return new Response(JSON.stringify({
        items: [{
          id: "comp-ultra", name: "Ultra 智算版", vcpus: 12, memoryMiB: 45056, availability: "available", billingMode: "serverless_ceiling",
          tierCode: "ultra-gpu-100g", gpuType: "1*A10*GNV4", gpuCount: 1, gpuVramGiB: 24, region: "na-siliconvalley",
          workspaceOffers: [{
            storagePlanId: "stor-100", storageName: "100 GiB 高速空间", storageCapacityGiB: 100, pricePolicyVersionId: "pp-ultra",
            monthlyUSDMicros: "1200000000", dailyUSDMicros: "40000000", allowedPeriodDays: [7, 30], tierCode: "ultra-gpu-100g",
            hotRetentionHours: 24, coldRetentionDays: 90
          }]
        }]
      }), { status: 200 });
    }
    if (url === "/api/v2/quotes") {
      const req = JSON.parse(String(init?.body || "{}")) as Record<string, unknown>;
      return new Response(JSON.stringify({
        id: "q-sv-7d", purpose: req.purpose, workspaceId: req.workspaceId,
        runtimeVersionId: req.purpose === "deploy" ? "rt-1" : undefined,
        computePlanId: req.computePlanId, storagePlanId: req.storagePlanId, modelSelections: [],
        periodMonths: 1, periodDays: 7, dailyUSDMicros: "40000000", hotRetentionHours: 24, coldRetentionDays: 90,
        periodStart: "2026-11-30T00:00:00Z", periodEnd: "2026-12-07T00:00:00Z",
        pricePolicyVersionId: "pp-ultra", refundPolicyVersionId: "rp-1", retentionPolicyVersionId: "ret-1",
        refundTerms: "关机按整天退费", retentionTerms: "热保留24小时，冷归档90天", expectedInterruption: "none",
        lineItems: [{ kind: "compute", description: "Ultra 7天封顶", quantity: 1, amountUSDMicros: "280000000" }],
        totalUSDMicros: "280000000", status: "offered", expiresAt: "2099-01-01T00:00:00Z",
        createdAt: "2026-11-30T00:00:00Z", runtimeReadbackRequirement: "required"
      }), { status: 201 });
    }
    if (url.endsWith("/subscription")) {
      return new Response(JSON.stringify({
        id: "sub-1", workspaceId: "ws-sv-1", currentPeriodStart: "2026-11-30T00:00:00Z", currentPeriodEnd: "2026-12-07T00:00:00Z",
        periodMonths: 1, periodDays: 7, dailyUSDMicros: "40000000", billingMode: "serverless_ceiling",
        status: "active", acceptedQuoteId: "q-sv-7d", createdAt: "2026-11-30T00:00:00Z", provenance: "quoted",
        refundPolicyVersionId: "rp-1", retentionPolicyVersionId: "ret-1", refundTerms: "退费", retentionTerms: "保留",
        renewalMode: "manual", renewalSettingsVersion: "1", version: "1",
        currentPricePolicyVersionId: "pp-ultra", currentMonthlyUSDMicros: "280000000"
      }), { status: 200 });
    }
    if (url.endsWith("/archive-download-link")) {
      return new Response(JSON.stringify({
        workspaceId: "ws-sv-1", downloadUrl: "https://cos.example.invalid/archive.tar.zst?sig=abc",
        expiresAt: "2026-12-01T00:00:00Z", archiveSha256: "sha256:" + "a".repeat(64), archiveSizeBytes: "2048"
      }), { status: 200 });
    }
    return new Response("{}", { status: 404 });
  }) as typeof fetch;

  const plans = await listAvailableComputePlans();
  assert.equal(plans[0]?.workspaceOffers?.[0]?.dailyUSDMicros, "40000000");
  assert.deepEqual(plans[0]?.workspaceOffers?.[0]?.allowedPeriodDays, [7, 30]);

  const deployQuote = await createWorkspaceQuote({
    purpose: "deploy", applicationSelection: { kind: "opl_app", runtimeVersionId: "rt-1" },
    computePlanId: "comp-ultra", storagePlanId: "stor-100", modelSelections: [], periodMonths: 1, periodDays: 7
  }, "csrf-1", "idem-q1");
  assert.equal(deployQuote.periodDays, 7);
  assert.equal(deployQuote.totalUSDMicros, "280000000");

  const restoreQuote = await createServerlessLifecycleQuote({
    purpose: "restore", workspaceId: "ws-sv-1", computePlanId: "comp-ultra", storagePlanId: "stor-100", periodDays: 7
  }, "csrf-1", "idem-q2");
  assert.equal(restoreQuote.purpose, "restore");
  assert.equal(restoreQuote.periodDays, 7);

  const sub = await getWorkspaceSubscription("ws-sv-1");
  assert.equal(sub.billingMode, "serverless_ceiling");
  assert.equal(sub.periodDays, 7);
  assert.equal(sub.dailyUSDMicros, "40000000");

  const link = await getWorkspaceArchiveDownloadLink("ws-sv-1");
  assert.equal(link.archiveSizeBytes, "2048");

  const txPage = decodeWorkspaceTransactions({
    items: [{
      id: "wop-stop-1", workspaceId: "ws-sv-1", kind: "stop_refund", status: "confirmed",
      purpose: "serverless_stop_refund", amountUSDMicros: "58000000", originalChargeOperationId: "wop-charge-1",
      createdAt: "2026-11-30T01:00:00Z", updatedAt: "2026-11-30T01:00:05Z"
    }]
  }, "ws-sv-1");
  assert.equal(txPage.items[0]?.kind, "stop_refund");
});

test("Serverless Workspace UX copy omits internal infra jargon", () => {
  const uiRoot = path.resolve(import.meta.dirname, "../../apps/console-ui/src");
  const workspacePages = [
    "components/workspaces/WorkspaceLaunchPage.tsx",
    "components/workspaces/WorkspaceDetailPage.tsx",
    "components/workspaces/WorkspaceListPage.tsx",
    "components/workspaces/WorkspaceServerlessLifecyclePanel.tsx",
    "components/workspaces/WorkspaceSubscriptionPanel.tsx",
    "app/workspace-experience-model.ts"
  ];
  const forbiddenInfraTerms = [
    /\bSuper Node\b/i,
    /\bCLOUD_BSSD\b/i,
    /\bNodePool\b/,
    /\bKubernetes\b/i,
    /\bPVC\b/,
    /\btencent-tke\b/i
  ];
  const leaks: string[] = [];
  for (const rel of workspacePages) {
    const content = readFileSync(path.join(uiRoot, rel), "utf8");
    for (const pattern of forbiddenInfraTerms) {
      if (pattern.test(content)) leaks.push(`${rel}: ${pattern}`);
    }
  }
  assert.deepEqual(leaks, [], `customer workspace UI leaked internal infra terms:\n${leaks.join("\n")}`);
});
