import assert from "node:assert/strict";
import test from "node:test";
import type { Page } from "playwright";

import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { viteClientWithoutHmrTransport } from "../../tools/console-browser-qa.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

interface BrowserAudit {
  consoleErrors: string[];
  externalRequests: string[];
  pageErrors: string[];
}

async function installBrowserAudit(page: Page, origin: string): Promise<BrowserAudit> {
  const audit: BrowserAudit = { consoleErrors: [], externalRequests: [], pageErrors: [] };
  page.on("pageerror", (error) => audit.pageErrors.push(error.stack || error.message));
  page.on("console", (message) => {
    if (message.type() === "error") audit.consoleErrors.push(message.text());
  });
  await page.route("**/*", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin === origin && url.pathname === "/@vite/client") {
      await route.fulfill({
        status: 200,
        contentType: "application/javascript",
        body: viteClientWithoutHmrTransport
      });
      return;
    }
    if (url.origin === origin || url.protocol === "data:" || url.protocol === "blob:") {
      await route.continue();
      return;
    }
    audit.externalRequests.push(`${request.method()} ${request.url()}`);
    await route.abort("blockedbyclient");
  });
  return audit;
}

const serverlessCatalog = [
  {
    id: "comp-air",
    name: "Air 轻享版",
    vcpus: 2,
    memoryMiB: 4096,
    availability: "available",
    billingMode: "serverless_ceiling",
    tierCode: "air-2c4g-30g",
    region: "na-siliconvalley",
    workspaceOffers: [{
      storagePlanId: "stor-30g",
      storageName: "30 GiB 高速空间",
      storageCapacityGiB: 30,
      pricePolicyVersionId: "pp-air",
      monthlyUSDMicros: "60000000",
      dailyUSDMicros: "2000000",
      allowedPeriodDays: [30],
      tierCode: "air-2c4g-30g",
      hotRetentionHours: 24,
      coldRetentionDays: 90
    }]
  },
  {
    id: "comp-pro",
    name: "Pro 专业版",
    vcpus: 8,
    memoryMiB: 16384,
    availability: "available",
    billingMode: "serverless_ceiling",
    tierCode: "pro-8c16g-100g",
    region: "na-siliconvalley",
    workspaceOffers: [{
      storagePlanId: "stor-100g",
      storageName: "100 GiB 高速空间",
      storageCapacityGiB: 100,
      pricePolicyVersionId: "pp-pro",
      monthlyUSDMicros: "180000000",
      dailyUSDMicros: "6000000",
      allowedPeriodDays: [30],
      tierCode: "pro-8c16g-100g",
      hotRetentionHours: 24,
      coldRetentionDays: 90
    }]
  },
  {
    id: "comp-ultra",
    name: "Ultra 智算版",
    vcpus: 12,
    memoryMiB: 45056,
    availability: "available",
    billingMode: "serverless_ceiling",
    tierCode: "ultra-gpu-100g",
    gpuType: "1*A10*GNV4",
    gpuCount: 1,
    gpuVramGiB: 24,
    region: "na-siliconvalley",
    workspaceOffers: [{
      storagePlanId: "stor-100g",
      storageName: "100 GiB 高速空间",
      storageCapacityGiB: 100,
      pricePolicyVersionId: "pp-ultra",
      monthlyUSDMicros: "1200000000",
      dailyUSDMicros: "40000000",
      allowedPeriodDays: [7, 30],
      tierCode: "ultra-gpu-100g",
      hotRetentionHours: 24,
      coldRetentionDays: 90
    }]
  }
];

test("Serverless launch renders 3 all-in-one tiers, period selector, and non-blocking balance alert before Air checkout", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    const page = await context.newPage();
    const audit = await installBrowserAudit(page, demo.origin);
    const quoteRequests: Array<Record<string, unknown>> = [];
    const createdPayloads: Array<Record<string, unknown>> = [];
    let launchOpPolls = 0;

    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      const path = url.pathname;
      if (path === "/api/v2/auth/session") {
        return route.fulfill({ json: { actorId: "user-1", tenantId: "acct-1", role: "owner", displayName: "Customer", permissions: [], csrfToken: "csrf-sv", expiresAt: "2099-01-01T00:00:00Z" } });
      }
      if (path === "/api/v2/runtime/features") {
        return route.fulfill({ json: { features: {}, entries: [] } });
      }
      if (path === "/api/v2/capability-versions") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/catalog/runtime-versions") {
        return route.fulfill({
          json: {
            items: [{
              id: "rt-1", name: "OPL App", versionLabel: "26.11.0",
              artifactDigest: "sha256:" + "a".repeat(64), status: "approved", defaultForNewBuilds: true
            }]
          }
        });
      }
      if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: serverlessCatalog } });
      if (path === "/api/v2/catalog/models") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/wallet" || path === "/api/v2/tenant/wallet") {
        // $100.00 balance: enough for Air ($60), lower than Pro ($180) and Ultra ($280/$1,200).
        return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-11-30T00:00:00Z" } });
      }
      if (path === "/api/v2/quotes" && request.method() === "POST") {
        const body = request.postDataJSON() as Record<string, unknown>;
        quoteRequests.push(body);
        const isUltra = body.computePlanId === "comp-ultra";
        const periodDays = Number(body.periodDays ?? 30);
        const dailyUSDMicros = isUltra ? "40000000" : "2000000";
        const totalUSDMicros = (BigInt(dailyUSDMicros) * BigInt(periodDays)).toString();
        return route.fulfill({
          status: 201,
          json: {
            id: isUltra ? "q-ultra-7d" : "q-air-30d",
            purpose: "deploy",
            runtimeVersionId: "rt-1",
            computePlanId: body.computePlanId,
            storagePlanId: body.storagePlanId,
            modelSelections: [],
            periodMonths: 1,
            periodDays,
            dailyUSDMicros,
            hotRetentionHours: 24,
            coldRetentionDays: 90,
            periodStart: "2026-11-30T00:00:00Z",
            periodEnd: periodDays === 7 ? "2026-12-07T00:00:00Z" : "2026-12-30T00:00:00Z",
            pricePolicyVersionId: isUltra ? "pp-ultra" : "pp-air",
            refundPolicyVersionId: "rp-sv",
            retentionPolicyVersionId: "ret-sv",
            refundTerms: "关机按已用整天向上取整扣费，剩余整天原路退回",
            retentionTerms: "关机后热保留 24 小时，自动转入 90 天冷归档",
            expectedInterruption: "none",
            lineItems: [{ kind: "compute", description: "按日封顶一体套餐", quantity: 1, amountUSDMicros: totalUSDMicros }],
            totalUSDMicros,
            status: "offered",
            expiresAt: "2099-01-01T00:00:00Z",
            createdAt: "2026-11-30T00:00:00Z",
            runtimeReadbackRequirement: "required"
          }
        });
      }
      if (path === "/api/v2/workspaces" && request.method() === "GET") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/workspaces" && request.method() === "POST") {
        createdPayloads.push(request.postDataJSON() as Record<string, unknown>);
        return route.fulfill({
          status: 202,
          json: {
            operationId: "op-launch-air", owner: "workspace", kind: "create_workspace", resourceId: "ws-air-1",
            status: "accepted", stage: "admission", requestId: "req-1",
            createdAt: "2026-11-30T00:00:00Z", updatedAt: "2026-11-30T00:00:00Z", pollAfterSeconds: 1
          }
        });
      }
      if (path === "/api/v2/operations/workspace/op-launch-air") {
        launchOpPolls += 1;
        return route.fulfill({
          json: {
            operationId: "op-launch-air", owner: "workspace", kind: "create_workspace", resourceId: "ws-air-1",
            status: launchOpPolls === 1 ? "running" : "succeeded",
            stage: launchOpPolls === 1 ? "runtime" : "succeeded",
            ...(launchOpPolls === 1 ? { pollAfterSeconds: 1 } : { observationResult: "confirmed" }),
            requestId: "req-1", createdAt: "2026-11-30T00:00:00Z", updatedAt: "2026-11-30T00:00:00Z"
          }
        });
      }
      if (path === "/api/v2/workspaces/ws-air-1") {
        return route.fulfill({
          json: {
            id: "ws-air-1", name: "Research Air", computePlanId: "comp-air", storagePlanId: "stor-30g",
            runtimeVersionId: "rt-1", deliveryModel: "agent_saas", status: "active",
            resourceReadiness: "ready", applicationAvailability: "available",
            billingMode: "serverless_ceiling", tierCode: "air-2c4g-30g", region: "na-siliconvalley",
            dailyUSDMicros: "2000000", currentPeriodDays: 30, currentPeriodEnd: "2026-12-30T00:00:00Z",
            accessUrl: "https://air.example.invalid/", createdAt: "2026-11-30T00:00:00Z", updatedAt: "2026-11-30T00:00:00Z", version: "1"
          }
        });
      }
      if (path === "/api/v2/workspaces/ws-air-1/access") {
        return route.fulfill({
          json: { workspaceId: "ws-air-1", deploymentId: "dep-1", url: "https://air.example.invalid/", authenticationMode: "application_login" }
        });
      }
      return route.fulfill({ status: 404, json: { error: `unexpected_v2_route:${path}` } });
    });

    const loginResp = await page.request.post(`${demo.origin}/api/v2/auth/login`, {
      data: { username: CONSOLE_DEMO_CREDENTIALS.customer.email, password: CONSOLE_DEMO_CREDENTIALS.customer.password }
    });
    assert.equal(loginResp.ok(), true);

    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "networkidle" });
    await page.getByLabel("工作空间名称").fill("Research Air");

    // All three tiers & daily prices are visible with zero standalone disk picker.
    const planGroup = page.getByRole("radiogroup", { name: "工作空间套餐" });
    await planGroup.getByText("Air 轻享版", { exact: true }).waitFor({ state: "visible" });
    await planGroup.getByText("$2 / 天", { exact: true }).waitFor({ state: "visible" });
    await planGroup.getByText("Pro 专业版", { exact: true }).waitFor({ state: "visible" });
    await planGroup.getByText("$6 / 天", { exact: true }).waitFor({ state: "visible" });
    await planGroup.getByText("Ultra 智算版", { exact: true }).waitFor({ state: "visible" });
    await planGroup.getByText("$40 / 天", { exact: true }).waitFor({ state: "visible" });

    // Select Ultra and toggle 7d vs 30d ceiling; verify non-blocking insufficient-balance alert allows quoting.
    await planGroup.getByText("Ultra 智算版", { exact: true }).click();
    await page.getByText("30 天封顶合计").waitFor({ state: "visible" });
    await page.getByText("$1,200.00", { exact: true }).first().waitFor({ state: "visible" });
    await page.getByRole("tab", { name: "7 天封顶", exact: true }).click().catch(async () => {
      await page.getByText("7 天封顶", { exact: true }).click();
    });
    await page.getByText("$280.00", { exact: true }).first().waitFor({ state: "visible" });
    await page.getByText("当前可用余额低于所选套餐封顶费用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isEnabled(), true);

    await page.getByRole("button", { name: "查看报价", exact: true }).click();
    await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor({ state: "visible" });
    assert.equal(quoteRequests[0]?.periodDays, 7);
    await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).isDisabled();

    // Go back and switch to Air ($60 <= $100 balance), get quote and confirm checkout.
    await page.getByRole("button", { name: "返回修改", exact: true }).click();
    await planGroup.getByText("Air 轻享版", { exact: true }).click();
    await page.getByRole("button", { name: "查看报价", exact: true }).click();
    await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor({ state: "visible" });
    assert.equal(quoteRequests[1]?.computePlanId, "comp-air");
    assert.equal(quoteRequests[1]?.periodDays, 30);

    await page.getByRole("checkbox", { name: /我确认以上配置/ }).check();
    await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).click();
    await page.getByRole("button", { name: "打开应用", exact: true }).waitFor({ state: "visible", timeout: 5_000 });
    assert.equal(createdPayloads.length, 1);
    assert.equal(createdPayloads[0]?.quoteId, "q-air-30d");
    assert.deepEqual(audit.externalRequests, []);
    assert.deepEqual(audit.pageErrors, []);
    assert.deepEqual(audit.consoleErrors, []);
    await context.close();
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Serverless detail page drives Stop (refund preview) -> stopped_hot (Start/Archive) -> archived_cold (Download/Restore)", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    const page = await context.newPage();
    const audit = await installBrowserAudit(page, demo.origin);
    await page.addInitScript({
      content: `window.__openedUrls = []; window.open = (url) => { window.__openedUrls.push(String(url)); return null; };`
    });

    const periodStart = new Date(Date.now() - 10 * 60_000).toISOString();
    const periodEnd = new Date(Date.now() + 30 * 86_400_000 - 10 * 60_000).toISOString();
    let wsStatus: "active" | "stopped_hot" | "archived_cold" = "active";
    let lastQuotePurpose = "";
    const calledOps: string[] = [];
    const unexpectedRoutes: string[] = [];

    const currentWorkspace = () => ({
      id: "ws-sv-1",
      name: "Lab Serverless",
      computePlanId: "comp-air",
      storagePlanId: "stor-30g",
      runtimeVersionId: "rt-1",
      deliveryModel: "agent_saas",
      status: wsStatus,
      resourceReadiness: wsStatus === "active" ? "ready" : "unavailable",
      applicationAvailability: wsStatus === "active" ? "available" : "unavailable",
      modelConfigurationVersion: "1",
      billingMode: "serverless_ceiling",
      tierCode: "air-2c4g-30g",
      region: "na-siliconvalley",
      dailyUSDMicros: "2000000",
      currentPeriodDays: 30,
      currentPeriodEnd: periodEnd,
      ...(wsStatus === "active" ? { accessUrl: "https://lab.example.invalid/" } : {}),
      ...(wsStatus === "stopped_hot" ? { stoppedAt: "2026-11-30T02:00:00Z", hotRetentionUntil: "2026-12-01T02:00:00Z" } : {}),
      ...(wsStatus === "archived_cold" ? {
        archivedAt: "2026-11-30T03:00:00Z", coldRetentionUntil: "2027-02-28T03:00:00Z",
        archiveSizeBytes: "5242880", archiveSha256: "sha256:" + "f".repeat(64)
      } : {}),
      createdAt: periodStart,
      updatedAt: periodStart,
      version: "2"
    });

    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      if (path === "/api/v2/auth/session") {
        return route.fulfill({ json: { actorId: "user-1", tenantId: "acct-1", role: "owner", displayName: "Customer", permissions: [], csrfToken: "csrf-sv", expiresAt: "2099-01-01T00:00:00Z" } });
      }
      if (path === "/api/v2/runtime/features") {
        return route.fulfill({ json: { features: {}, entries: [] } });
      }
      if (path === "/api/v2/workspaces") return route.fulfill({ json: { items: [currentWorkspace()] } });
      if (path === "/api/v2/announcements") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/wallet" || path === "/api/v2/tenant/wallet") {
        return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-11-30T00:00:00Z" } });
      }
      if (path === "/api/v2/workspaces/ws-sv-1/access") {
        return route.fulfill({ json: { workspaceId: "ws-sv-1", deploymentId: "dep-1", url: "https://lab.example.invalid/", authenticationMode: "application_login" } });
      }
      if (path === "/api/v2/workspaces/ws-sv-1") return route.fulfill({ json: currentWorkspace() });
      if (path === "/api/v2/workspaces/ws-sv-1/deletion") return route.fulfill({ json: null });
      if (path === "/api/v2/delivery/ws-sv-1") {
        return route.fulfill({
          json: {
            workspaceId: "ws-sv-1",
            workspace: { owner: "workspace", state: wsStatus, details: {} },
            capabilityVersion: { owner: "capability", state: "ready", details: {} },
            build: { owner: "build", state: "succeeded", details: {} },
            serve: { owner: "serve", state: wsStatus === "active" ? "ready" : "unavailable", details: {} }
          }
        });
      }
      if (path === "/api/v2/workspaces/ws-sv-1/credentials") return route.fulfill({ json: null });
      if (path === "/api/v2/workspaces/ws-sv-1/default-app") return route.fulfill({ json: null });
      if (path === "/api/v2/workspaces/ws-sv-1/subscription") {
        return route.fulfill({
          json: {
            id: "sub-sv-1", workspaceId: "ws-sv-1",
            currentPeriodStart: periodStart, currentPeriodEnd: periodEnd,
            periodMonths: 1, periodDays: 30, dailyUSDMicros: "2000000", billingMode: "serverless_ceiling",
            status: "active", acceptedQuoteId: "q-orig", createdAt: periodStart, provenance: "quoted",
            refundPolicyVersionId: "rp-1", retentionPolicyVersionId: "ret-1",
            refundTerms: "关机按整天退费", retentionTerms: "24h热保留转90天冷归档",
            renewalMode: "manual", renewalSettingsVersion: "1", version: "1",
            currentPricePolicyVersionId: "pp-air", currentMonthlyUSDMicros: "60000000"
          }
        });
      }
      if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: [serverlessCatalog[0]] } });
      if (path === "/api/v2/catalog/storage-plans") return route.fulfill({ json: { items: [{ id: "stor-30g", name: "30 GiB", capacityGiB: 30, availability: "available", billingMode: "serverless_ceiling" }] } });
      if (path === "/api/v2/workspaces/ws-sv-1/plan-changes") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/workspaces/ws-sv-1/transactions") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/workspaces/ws-sv-1/transactions/trend") {
        const startDay = Date.UTC(2026, 10, 17);
        return route.fulfill({
          json: {
            workspaceId: "ws-sv-1",
            periodStart: new Date(startDay).toISOString(),
            periodEnd: new Date(startDay + 13 * 86_400_000 + 3600_000).toISOString(),
            days: Array.from({ length: 14 }, (_, i) => ({
              date: new Date(startDay + i * 86_400_000).toISOString().slice(0, 10),
              confirmedChargeUSDMicros: "0", confirmedRefundUSDMicros: "0"
            })),
            unknownChargeUSDMicros: "0", unknownRefundUSDMicros: "0",
            requestedChargeUSDMicros: "0", requestedRefundUSDMicros: "0"
          }
        });
      }
      if (path === "/api/v2/workspaces/ws-sv-1/deployments") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/workspaces/ws-sv-1/stop") {
        calledOps.push("stop");
        wsStatus = "stopped_hot";
        return route.fulfill({
          status: 202,
          json: {
            operationId: "op-stop-1", owner: "workspace", kind: "stop_workspace", resourceId: "ws-sv-1",
            status: "succeeded", stage: "succeeded", requestId: "req-stop",
            createdAt: periodStart, updatedAt: periodStart
          }
        });
      }
      if (path === "/api/v2/workspaces/ws-sv-1/archive") {
        calledOps.push("archive");
        wsStatus = "archived_cold";
        return route.fulfill({
          status: 202,
          json: {
            operationId: "op-arch-1", owner: "workspace", kind: "archive_workspace", resourceId: "ws-sv-1",
            status: "succeeded", stage: "succeeded", requestId: "req-arch",
            createdAt: periodStart, updatedAt: periodStart
          }
        });
      }
      if (path === "/api/v2/workspaces/ws-sv-1/archive-download-link") {
        calledOps.push("download");
        return route.fulfill({
          json: {
            workspaceId: "ws-sv-1",
            downloadUrl: "https://cos-archive.example.invalid/ws-sv-1.tar.zst?sig=signed",
            expiresAt: "2099-01-01T00:00:00Z",
            archiveSha256: "sha256:" + "f".repeat(64),
            archiveSizeBytes: "5242880"
          }
        });
      }
      if (path === "/api/v2/quotes" && request.method() === "POST") {
        const body = request.postDataJSON() as Record<string, unknown>;
        lastQuotePurpose = String(body.purpose);
        return route.fulfill({
          status: 201,
          json: {
            id: `q-${lastQuotePurpose}`, purpose: lastQuotePurpose, workspaceId: "ws-sv-1",
            computePlanId: "comp-air", storagePlanId: "stor-30g", modelSelections: [],
            periodMonths: 1, periodDays: 30, dailyUSDMicros: "2000000", hotRetentionHours: 24, coldRetentionDays: 90,
            periodStart: "2026-11-30T04:00:00Z", periodEnd: "2026-12-30T04:00:00Z",
            pricePolicyVersionId: "pp-air", refundPolicyVersionId: "rp-1", retentionPolicyVersionId: "ret-1",
            refundTerms: "关机按整天退费", retentionTerms: "24h热保留转90天冷归档", expectedInterruption: "none",
            lineItems: [{ kind: "compute", description: "Air 30天封顶", quantity: 1, amountUSDMicros: "60000000" }],
            totalUSDMicros: "60000000", status: "offered", expiresAt: "2099-01-01T00:00:00Z",
            createdAt: "2026-11-30T04:00:00Z", runtimeReadbackRequirement: "required"
          }
        });
      }
      if (path === "/api/v2/workspaces/ws-sv-1/restore") {
        calledOps.push("restore");
        wsStatus = "active";
        return route.fulfill({
          status: 202,
          json: {
            operationId: "op-restore-1", owner: "workspace", kind: "restore_workspace", resourceId: "ws-sv-1",
            status: "succeeded", stage: "succeeded", requestId: "req-restore",
            createdAt: periodStart, updatedAt: periodStart
          }
        });
      }
      unexpectedRoutes.push(`${request.method()} ${path}`);
      return route.fulfill({ status: 404, json: { error: `unexpected_v2_route:${path}` } });
    });

    const loginResp = await page.request.post(`${demo.origin}/api/v2/auth/login`, {
      data: { username: CONSOLE_DEMO_CREDENTIALS.customer.email, password: CONSOLE_DEMO_CREDENTIALS.customer.password }
    });
    assert.equal(loginResp.ok(), true);

    await page.goto(`${demo.origin}/console/workspaces/ws-sv-1`, { waitUntil: "networkidle" });
    await page.getByText("7×24 持续运行（不自动休眠）", { exact: true }).first().waitFor({ state: "visible" });

    // Click stop -> verify whole-day refund preview ($58.00 = 29 remaining of 30d) inside Modal -> confirm.
    await page.getByRole("button", { name: "关机省钱（保留数据）", exact: true }).click();
    const stopDialog = page.getByRole("dialog");
    await stopDialog.waitFor({ state: "visible" });
    await stopDialog.getByText("$58.00", { exact: true }).waitFor({ state: "visible" });
    await stopDialog.getByRole("button", { name: "确认关机并退还剩余费用", exact: true }).click();

    await page.getByText("已关机・数据热保留", { exact: true }).first().waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: /打开工作空间/ }).isDisabled(), true);
    await page.getByRole("button", { name: "一键开机", exact: true }).waitFor({ state: "visible" });

    // Click immediate cold archive -> confirm Modal -> transitions to archived_cold.
    await page.getByRole("button", { name: "立即转入冷归档", exact: true }).click();
    const confirmDialog = page.getByRole("dialog");
    await confirmDialog.waitFor({ state: "visible" });
    await confirmDialog.getByRole("button", { name: "确认归档", exact: true }).click();

    await page.getByText("已归档・冷存保护", { exact: true }).first().waitFor({ state: "visible" });
    await page.getByText("5.0 MB", { exact: true }).waitFor({ state: "visible" });

    // Download archive backup link.
    await page.getByRole("button", { name: "下载归档备份", exact: true }).click();
    await page.getByText("已生成归档备份下载链接", { exact: true }).waitFor({ state: "visible" });

    // Restore and restart -> confirm quote modal -> returns to active.
    await page.getByRole("button", { name: "恢复并开机", exact: true }).click();
    const restoreDialog = page.getByRole("dialog");
    await restoreDialog.waitFor({ state: "visible" });
    await restoreDialog.getByText("$60.00", { exact: true }).first().waitFor({ state: "visible" });
    await restoreDialog.getByRole("button", { name: "确认支付并恢复开机", exact: true }).click();

    await page.getByText("已就绪，可直接打开。", { exact: true }).waitFor({ state: "visible" });
    assert.equal(lastQuotePurpose, "restore");
    assert.deepEqual(calledOps, ["stop", "archive", "download", "restore"]);
    assert.deepEqual(unexpectedRoutes, []);
    assert.deepEqual(audit.externalRequests, []);
    assert.deepEqual(audit.pageErrors, []);
    assert.deepEqual(audit.consoleErrors, []);
    await context.close();
  } finally {
    await browser.close();
    await demo.close();
  }
});
