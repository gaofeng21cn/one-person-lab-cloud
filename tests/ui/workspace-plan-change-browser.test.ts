import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createServer } from "vite";
import react from "@vitejs/plugin-react";
import type { Browser, Page } from "playwright";

import { launchBrowser } from "../../tools/launch-browser.ts";

function subscription(overrides: Record<string, unknown> = {}) {
  return {
    id: "sub-workspace-one",
    workspaceId: "workspace-one",
    currentPeriodStart: "2026-11-01T00:00:00Z",
    currentPeriodEnd: "2026-12-01T00:00:00Z",
    periodMonths: 1,
    status: "active",
    createdAt: "2026-11-01T00:00:00Z",
    provenance: "quoted",
    acceptedQuoteId: "quote-original",
    refundPolicyVersionId: "refund-original",
    retentionPolicyVersionId: "retention-original",
    refundTerms: "原退款条款",
    retentionTerms: "原保留条款",
    renewalMode: "manual",
    renewalSettingsVersion: "1",
    version: "1",
    currentPricePolicyVersionId: "price-original",
    currentMonthlyUSDMicros: "10000000",
    ...overrides
  };
}

function catalogComputePlans() {
  return [
    { id: "compute-small", name: "基础计算", vcpus: 1, memoryMiB: 2048, availability: "available", billingMode: "prepaid_monthly" },
    { id: "compute-original", name: "标准计算", vcpus: 2, memoryMiB: 4096, availability: "available", billingMode: "prepaid_monthly" },
    { id: "compute-large", name: "高配计算", vcpus: 4, memoryMiB: 8192, availability: "available", billingMode: "prepaid_monthly" }
  ];
}

function catalogStoragePlans() {
  return [
    { id: "storage-original", name: "标准存储", capacityGiB: 100, availability: "available", billingMode: "prepaid_monthly" },
    { id: "storage-large", name: "扩容存储", capacityGiB: 200, availability: "available", billingMode: "prepaid_monthly" }
  ];
}

function upgradeQuote() {
  return {
    id: "quote-up-1",
    purpose: "resize",
    workspaceId: "workspace-one",
    computePlanId: "compute-large",
    storagePlanId: "storage-original",
    modelSelections: [],
    periodMonths: 1,
    periodStart: "2026-11-01T00:00:00Z",
    periodEnd: "2026-12-01T00:00:00Z",
    pricePolicyVersionId: "price-large",
    refundPolicyVersionId: "refund-1",
    retentionPolicyVersionId: "retention-1",
    refundTerms: "按剩余比例计费，失败自动退还本次补差",
    retentionTerms: "保留原周期数据",
    expectedInterruption: "brief_runtime_restart",
    lineItems: [{ kind: "product", description: "本期套餐升级补差", quantity: 1, amountUSDMicros: "12340000" }],
    totalUSDMicros: "12340000",
    status: "offered",
    expiresAt: "2099-01-01T00:00:00Z",
    createdAt: "2026-11-15T00:00:00Z",
    sourceSubscriptionVersion: "1",
    runtimeReadbackRequirement: "required",
    planChangeCalculation: {
      policyVersion: "workspace-plan-change-v1",
      kind: "upgrade_immediate",
      transitionId: "tr-up-1",
      sourceSubscriptionId: "sub-workspace-one",
      sourceSubscriptionVersion: "1",
      sourcePeriodId: "period-1",
      sourceComputePlanId: "compute-original",
      sourceStoragePlanId: "storage-original",
      targetComputePlanId: "compute-large",
      targetStoragePlanId: "storage-original",
      sourcePricePolicyVersionId: "price-original",
      targetPricePolicyVersionId: "price-large",
      sourceMonthlyUSDMicros: "10000000",
      targetMonthlyUSDMicros: "30000000",
      quoteAt: "2026-11-15T00:00:00Z",
      periodStart: "2026-11-01T00:00:00Z",
      periodEnd: "2026-12-01T00:00:00Z",
      chargeUSDMicros: "12340000",
      plannedEffectiveAt: "2026-11-15T00:00:00Z",
      upgradeProration: {
        periodMilliseconds: "2592000000",
        remainingMilliseconds: "1599264000",
        priceDeltaUSDMicros: "20000000",
        rounding: "ceil_once_usd_micro"
      },
      executionPlanId: "exec-up-1",
      executionPlanDigest: "sha256:exec",
      quoteAtMilliseconds: "1794700800000",
      periodStartMilliseconds: "1793491200000",
      periodEndMilliseconds: "1796083200000",
      sourceFinancialSnapshotDigest: "sha256:snap"
    }
  };
}

function downgradeQuote() {
  return {
    id: "quote-down-1",
    purpose: "resize",
    workspaceId: "workspace-one",
    computePlanId: "compute-small",
    storagePlanId: "storage-original",
    modelSelections: [],
    periodMonths: 1,
    periodStart: "2026-12-01T00:00:00Z",
    periodEnd: "2027-01-01T00:00:00Z",
    pricePolicyVersionId: "price-small",
    refundPolicyVersionId: "refund-1",
    retentionPolicyVersionId: "retention-1",
    refundTerms: "下个付费期生效前可随时取消，本期不扣费",
    retentionTerms: "保留原周期数据",
    expectedInterruption: "brief_runtime_restart",
    lineItems: [{ kind: "compute", description: "基础计算", quantity: 1, amountUSDMicros: "5000000" }],
    totalUSDMicros: "5000000",
    status: "offered",
    expiresAt: "2099-01-01T00:00:00Z",
    createdAt: "2026-11-15T00:00:00Z",
    sourceSubscriptionVersion: "1",
    runtimeReadbackRequirement: "required",
    planChangeCalculation: {
      policyVersion: "workspace-plan-change-v1",
      kind: "downgrade_next_period",
      transitionId: "tr-down-1",
      sourceSubscriptionId: "sub-workspace-one",
      sourceSubscriptionVersion: "1",
      sourcePeriodId: "period-1",
      sourceComputePlanId: "compute-original",
      sourceStoragePlanId: "storage-original",
      targetComputePlanId: "compute-small",
      targetStoragePlanId: "storage-original",
      sourcePricePolicyVersionId: "price-original",
      targetPricePolicyVersionId: "price-small",
      sourceMonthlyUSDMicros: "10000000",
      targetMonthlyUSDMicros: "5000000",
      quoteAt: "2026-11-15T00:00:00Z",
      periodStart: "2026-11-01T00:00:00Z",
      periodEnd: "2026-12-01T00:00:00Z",
      chargeUSDMicros: "0",
      plannedEffectiveAt: "2026-12-01T00:00:00Z",
      nextPeriod: {
        periodStart: "2026-12-01T00:00:00Z",
        periodEnd: "2027-01-01T00:00:00Z",
        totalUSDMicros: "5000000",
        pricePolicyVersionId: "price-small"
      },
      executionPlanId: "exec-down-1",
      executionPlanDigest: "sha256:exec-down",
      quoteAtMilliseconds: "1794700800000",
      periodStartMilliseconds: "1793491200000",
      periodEndMilliseconds: "1796083200000",
      sourceFinancialSnapshotDigest: "sha256:snap"
    }
  };
}

function makePlanChange(id: string, kind: "upgrade_immediate" | "downgrade_next_period", status: string, overrides: Record<string, unknown> = {}) {
  const isDown = kind === "downgrade_next_period";
  return {
    id,
    workspaceId: "workspace-one",
    kind,
    status,
    sourceComputePlanId: "compute-original",
    sourceStoragePlanId: "storage-original",
    targetComputePlanId: isDown ? "compute-small" : "compute-large",
    targetStoragePlanId: "storage-original",
    sourcePricePolicyVersionId: "price-original",
    targetPricePolicyVersionId: isDown ? "price-small" : "price-large",
    sourceSubscriptionId: "sub-workspace-one",
    sourceSubscriptionVersion: "1",
    sourcePeriodId: "period-1",
    sourceMonthlyUSDMicros: "10000000",
    targetMonthlyUSDMicros: isDown ? "5000000" : "30000000",
    quoteId: isDown ? "quote-down-1" : "quote-up-1",
    policyVersion: "workspace-plan-change-v1",
    quoteAt: "2026-11-15T00:00:00Z",
    periodStart: "2026-11-01T00:00:00Z",
    periodEnd: "2026-12-01T00:00:00Z",
    chargeUSDMicros: isDown ? "0" : "12340000",
    plannedEffectiveAt: isDown ? "2026-12-01T00:00:00Z" : "2026-11-15T00:00:00Z",
    ...(status === "applied" ? { appliedAt: "2026-11-15T00:01:00Z" } : {}),
    operationId: isDown ? "op-resize-down" : "op-resize-1",
    chargeStatus: isDown ? "not_required" : status === "needs_attention" ? "unknown" : "confirmed",
    ...(isDown ? {
      nextPeriodStart: "2026-12-01T00:00:00Z",
      nextPeriodEnd: "2027-01-01T00:00:00Z",
      nextPeriodChargeUSDMicros: "5000000",
      nextPeriodChargeStatus: "not_requested"
    } : {}),
    refundOperationIds: [],
    scheduleVersion: status === "cancelled" ? "1" : "0",
    observationResult: status === "needs_attention" ? "unknown" : "confirmed",
    cancellable: isDown && status === "scheduled",
    createdAt: "2026-11-15T00:00:00Z",
    updatedAt: "2026-11-15T00:01:00Z",
    deliveryOutcome: status === "applied" ? "applied" : status === "needs_attention" ? "unknown" : isDown && status === "cancelled" ? "failed" : "pending",
    resourceOutcome: status === "applied" ? "target_confirmed" : status === "needs_attention" ? "unknown" : "unchanged",
    runtimeReadbackRequirement: "required",
    currentRequirementValidation: "valid",
    executionPlanId: "exec-1",
    executionPlanDigest: "sha256:exec",
    quoteAtMilliseconds: "1794700800000",
    periodStartMilliseconds: "1793491200000",
    periodEndMilliseconds: "1796083200000",
    sourceFinancialSnapshotDigest: "sha256:snap",
    ...overrides
  };
}

async function startFixture(t: { after: (fn: () => Promise<unknown>) => void }) {
  const cacheDir = await mkdtemp(join(tmpdir(), "opl-planchange-vite-"));
  const server = await createServer({
    configFile: false,
    cacheDir,
    define: { "import.meta.env.VITE_CONSOLE_IDENTITY": JSON.stringify("cloud") },
    plugins: [react(), {
      name: "native-planchange-consumer",
      configureServer(vite) {
        vite.middlewares.use(async (request, response, next) => {
          if (request.url !== "/__planchange") return next();
          response.setHeader("Content-Type", "text/html");
          response.end(await vite.transformIndexHtml(request.url, `<!doctype html><html lang="zh"><body><div id="root"></div><script type="module">
            import "/apps/console-ui/src/components/ui/apps-sdk.css";
            import "/apps/console-ui/src/components/ui/tokens.css";
            import "/apps/console-ui/src/components/ui/components.css";
            import "/apps/console-ui/src/styles.css";
            import React from "react";
            import { createRoot } from "react-dom/client";
            import { flushSync } from "react-dom";
            import { WorkspaceSubscriptionPanel } from "/apps/console-ui/src/components/workspaces/WorkspaceSubscriptionPanel.tsx";
            import { ConfirmDialogHost } from "/apps/console-ui/src/components/ui/ConfirmDialog.tsx";
            const root = createRoot(document.getElementById("root"));
            window.mountPlanChange = (workspaceOverrides = {}) => {
              const session = { user: { id: "user-1", accountId: "acct-1", role: "owner", email: "owner@example.test", status: "active" }, isOperator: false, csrfToken: "csrf-1" };
              const workspace = { id: "workspace-one", computePlanId: "compute-original", storagePlanId: "storage-original", ...workspaceOverrides };
              flushSync(() => root.render(React.createElement(React.Fragment, null,
                React.createElement(WorkspaceSubscriptionPanel, { session, workspace }),
                React.createElement(ConfirmDialogHost))));
            };
            window.mountPlanChange();
          </script></body></html>`));
        });
      }
    }],
    server: { host: "127.0.0.1", port: 0, hmr: false, watch: null }
  });
  await server.listen();
  let browser: Browser | undefined;
  t.after(async () => {
    await browser?.close();
    await server.close();
    await rm(cacheDir, { recursive: true, force: true });
  });
  browser = await launchBrowser({ headless: true });
  const page = await browser.newPage();
  page.setDefaultTimeout(10_000);
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  return { page, origin: server.resolvedUrls!.local[0], errors };
}

function panel(page: Page) {
  return page.getByRole("region", { name: "工作空间订阅", exact: true });
}

test("immediate paid upgrade quotes exact proration, submits resize, polls operation and updates history", { timeout: 60_000 }, async (t) => {
  const { page, origin, errors } = await startFixture(t);
  let items: ReturnType<typeof makePlanChange>[] = [];
  let subMonthly = "10000000";
  let subReads = 0;
  let pollCount = 0;
  const quoteBodies: unknown[] = [];
  const resizeBodies: unknown[] = [];

  await page.route("**/api/v2/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: catalogComputePlans() } });
    if (path === "/api/v2/catalog/storage-plans") return route.fulfill({ json: { items: catalogStoragePlans() } });
    if (path === "/api/v2/workspaces/workspace-one/subscription") {
      subReads += 1;
      return route.fulfill({ json: subscription({ currentMonthlyUSDMicros: subMonthly, version: subMonthly === "30000000" ? "2" : "1" }) });
    }
    if (path === "/api/v2/workspaces/workspace-one/plan-changes") {
      return route.fulfill({ json: { items } });
    }
    if (path === "/api/v2/workspaces/workspace-one/plan-changes/pc-up-1") {
      return route.fulfill({ json: items[0] });
    }
    if (path === "/api/v2/quotes") {
      quoteBodies.push(req.postDataJSON());
      return route.fulfill({ json: upgradeQuote() });
    }
    if (path === "/api/v2/workspaces/workspace-one/resize") {
      resizeBodies.push(req.postDataJSON());
      return route.fulfill({
        status: 202,
        json: {
          operationId: "op-resize-1",
          owner: "workspace",
          kind: "resize_workspace",
          resourceId: "pc-up-1",
          status: "accepted",
          stage: "quote_binding",
          requestId: "req-1",
          createdAt: "2026-11-15T00:00:00Z",
          updatedAt: "2026-11-15T00:00:00Z",
          pollAfterSeconds: 1
        }
      });
    }
    if (path === "/api/v2/operations/workspace/op-resize-1") {
      pollCount += 1;
      if (pollCount === 1) {
        items = [makePlanChange("pc-up-1", "upgrade_immediate", "applied")];
        subMonthly = "30000000";
      }
      return route.fulfill({
        json: {
          operationId: "op-resize-1",
          owner: "workspace",
          kind: "resize_workspace",
          resourceId: "pc-up-1",
          status: "succeeded",
          stage: "succeeded",
          observationResult: "confirmed",
          requestId: "req-1",
          createdAt: "2026-11-15T00:00:00Z",
          updatedAt: "2026-11-15T00:01:00Z"
        }
      });
    }
    return route.fulfill({ status: 503, json: { error: "owner_unavailable" } });
  });

  await page.goto(`${origin}__planchange`);
  await panel(page).getByRole("button", { name: "变更套餐", exact: true }).waitFor();
  const initialReads = subReads;

  await panel(page).getByRole("button", { name: "变更套餐", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "变更套餐" });
  await dialog.waitFor();

  // Attempting to submit without changing plan surfaces client validation without sending quote HTTP.
  await dialog.getByRole("button", { name: "获取变更报价", exact: true }).click();
  await dialog.getByText("请选择与当前不同的计算或存储方案后再获取报价。", { exact: true }).waitFor();
  assert.deepEqual(quoteBodies, []);

  // Select upgraded compute radio and request quote.
  await dialog.getByRole("radio", { name: /高配计算/ }).check();
  await dialog.getByRole("button", { name: "获取变更报价", exact: true }).click();
  await dialog.getByText("$12.34", { exact: true }).first().waitFor();
  assert.deepEqual(quoteBodies, [{
    purpose: "resize",
    workspaceId: "workspace-one",
    computePlanId: "compute-large",
    storagePlanId: "storage-original",
    modelSelections: [],
    periodMonths: 1
  }]);

  const confirmBtn = dialog.getByRole("button", { name: "确认升级并支付 $12.34", exact: true });
  await confirmBtn.click();

  await panel(page).getByText("套餐立即升级已完成，新方案已生效。", { exact: true }).waitFor();
  await panel(page).getByText("已生效", { exact: true }).first().waitFor();
  assert.deepEqual(resizeBodies, [{ quoteId: "quote-up-1" }]);
  assert.equal(subReads > initialReads, true);
  assert.equal(await dialog.isVisible(), false);
  assert.deepEqual(errors, []);
});

test("scheduled next-period downgrade blocks concurrent resize and can be cancelled with scheduleVersion CAS", { timeout: 60_000 }, async (t) => {
  const { page, origin, errors } = await startFixture(t);
  let items: ReturnType<typeof makePlanChange>[] = [];
  const cancelBodies: unknown[] = [];

  await page.route("**/api/v2/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: catalogComputePlans() } });
    if (path === "/api/v2/catalog/storage-plans") return route.fulfill({ json: { items: catalogStoragePlans() } });
    if (path === "/api/v2/workspaces/workspace-one/subscription") return route.fulfill({ json: subscription() });
    if (path === "/api/v2/workspaces/workspace-one/plan-changes") return route.fulfill({ json: { items } });
    if (path === "/api/v2/workspaces/workspace-one/plan-changes/pc-down-1") return route.fulfill({ json: items[0] });
    if (path === "/api/v2/quotes") return route.fulfill({ json: downgradeQuote() });
    if (path === "/api/v2/workspaces/workspace-one/resize") {
      items = [makePlanChange("pc-down-1", "downgrade_next_period", "scheduled")];
      return route.fulfill({
        status: 202,
        json: {
          operationId: "op-resize-down",
          owner: "workspace",
          kind: "resize_workspace",
          resourceId: "pc-down-1",
          status: "succeeded",
          stage: "succeeded",
          observationResult: "confirmed",
          requestId: "req-down",
          createdAt: "2026-11-15T00:00:00Z",
          updatedAt: "2026-11-15T00:00:00Z"
        }
      });
    }
    if (path === "/api/v2/operations/workspace/op-resize-down") {
      return route.fulfill({
        json: {
          operationId: "op-resize-down",
          owner: "workspace",
          kind: "resize_workspace",
          resourceId: "pc-down-1",
          status: "succeeded",
          stage: "succeeded",
          observationResult: "confirmed",
          requestId: "req-down",
          createdAt: "2026-11-15T00:00:00Z",
          updatedAt: "2026-11-15T00:00:00Z"
        }
      });
    }
    if (path === "/api/v2/workspaces/workspace-one/plan-changes/pc-down-1/cancel") {
      cancelBodies.push(req.postDataJSON());
      items = [makePlanChange("pc-down-1", "downgrade_next_period", "cancelled")];
      return route.fulfill({
        status: 202,
        json: {
          operationId: "op-cancel-down",
          owner: "workspace",
          kind: "cancel_plan_change",
          resourceId: "pc-down-1",
          status: "succeeded",
          stage: "schedule_cancel",
          observationResult: "confirmed",
          requestId: "req-c",
          createdAt: "2026-11-15T00:02:00Z",
          updatedAt: "2026-11-15T00:02:00Z"
        }
      });
    }
    return route.fulfill({ status: 503, json: { error: "owner_unavailable" } });
  });

  await page.goto(`${origin}__planchange`);
  const resizeBtn = panel(page).getByRole("button", { name: "变更套餐", exact: true });
  await resizeBtn.click();
  const dialog = page.getByRole("dialog", { name: "变更套餐" });
  await dialog.getByRole("radio", { name: /基础计算/ }).check();
  await dialog.getByRole("button", { name: "获取变更报价", exact: true }).click();
  await dialog.getByText("$0.00", { exact: true }).waitFor();
  await dialog.getByRole("button", { name: "确认预约下期降配（本期不扣费）", exact: true }).click();

  await panel(page).getByText("已预约下个付费期生效降配，本周期继续保持原配置且本期未扣费。", { exact: true }).waitFor();
  await panel(page).getByRole("region", { name: "当前套餐变更" }).waitFor();
  assert.equal(await resizeBtn.isDisabled(), true, "active scheduled downgrade must lock concurrent resize");

  await panel(page).getByRole("button", { name: "取消预约降配", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "确认取消预约", exact: true }).click();

  await panel(page).getByText("已取消下期降配预约，订阅将继续保持原套餐。如有需要可重新发起变更。", { exact: true }).waitFor();
  assert.deepEqual(cancelBodies, [{ expectedScheduleVersion: "0", reason: "customer_requested" }]);
  assert.equal(await resizeBtn.isEnabled(), true, "resize button re-enables once cancelled");
  assert.deepEqual(errors, []);
});

test("detail readback, storage shrink refusal, needs_attention unknown fence and responsive layout", { timeout: 60_000 }, async (t) => {
  const { page, origin, errors } = await startFixture(t);
  const items = [makePlanChange("pc-attn-1", "upgrade_immediate", "needs_attention")];
  let getDetailCalls = 0;

  await page.route("**/api/v2/**", async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: catalogComputePlans() } });
    if (path === "/api/v2/catalog/storage-plans") return route.fulfill({ json: { items: catalogStoragePlans() } });
    if (path === "/api/v2/workspaces/workspace-one/subscription") return route.fulfill({ json: subscription() });
    if (path === "/api/v2/workspaces/workspace-one/plan-changes") return route.fulfill({ json: { items } });
    if (path === "/api/v2/workspaces/workspace-one/plan-changes/pc-attn-1") {
      getDetailCalls += 1;
      return route.fulfill({ json: items[0] });
    }
    if (path === "/api/v2/quotes") {
      return route.fulfill({ status: 422, json: { code: "STORAGE_SHRINK_UNSUPPORTED", message: "refused", requestId: "req-s" } });
    }
    return route.fulfill({ status: 503, json: { error: "owner_unavailable" } });
  });

  await page.goto(`${origin}__planchange`);
  await panel(page).getByText("结果待核对", { exact: true }).first().waitFor();
  await panel(page).getByText("资源状态待确认", { exact: true }).waitFor();
  assert.equal(await panel(page).getByText("已退款", { exact: false }).count(), 0);

  await panel(page).getByRole("button", { name: "查看详情", exact: true }).click();
  await panel(page).getByRole("region", { name: "套餐变更详情" }).waitFor();
  await panel(page).getByText("扣款结果待核对", { exact: true }).waitFor();
  assert.equal(getDetailCalls, 1);

  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 900 });
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, `plan-change panel must fit ${width}px without horizontal overflow`);
  }

  // Simulate another workspace without active needs_attention to verify refusal banner inside modal.
  await page.route("**/api/v2/workspaces/workspace-one/plan-changes*", (route) => route.fulfill({ json: { items: [] } }));
  await panel(page).getByRole("button", { name: "刷新订阅", exact: true }).click();
  await panel(page).getByRole("button", { name: "变更套餐", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "变更套餐" });
  await dialog.getByRole("radio", { name: /高配计算/ }).check();
  await dialog.getByRole("button", { name: "获取变更报价", exact: true }).click();
  await dialog.getByText("为保障已挂载数据安全，当前不支持缩小存储容量。", { exact: true }).waitFor();
  assert.deepEqual(errors, []);
});
