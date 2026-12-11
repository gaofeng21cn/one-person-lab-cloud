import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";

import type { Browser, BrowserContext, Locator, Page } from "playwright";

import type {
  CapabilityVersionDTO,
  ComputePlanDTO,
  RuntimeVersionDTO,
  WorkspaceQuoteDTO,
  WorkspaceQuoteRequestDTO,
  RuntimeCredentialResponse,
  SourceEnvelope,
  WorkspaceDTO,
  WorkspaceGatewayBudgetDTO,
  WorkspaceModelConfigurationDTO,
  WorkspaceOwnerOperationDTO,
  WorkspaceGatewayBudgetUpdateRequest,
  WorkspaceListData,
  WorkspaceLaunchResponse,
  WorkspaceCurrentApplicationDTO,
  WorkspaceRenewalReadDTO,
  WorkspaceRuntimeDTO
} from "../../apps/console-ui/src/api/dtos.ts";
import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { viteClientWithoutHmrTransport } from "../../tools/console-browser-qa.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

const viewports = [
  { name: "desktop", width: 1280, height: 900 },
  { name: "mobile", width: 390, height: 844 }
] as const;

const pendingLaunch: WorkspaceLaunchResponse = {
  operationId: `launch-${"pending-technical-value-".repeat(8)}`,
  status: "pending",
  phase: "runtime",
  accountId: "acct-1",
  name: "Pending Workspace",
  packageId: "basic",
  sizeGb: 10,
  autoRenew: false,
  priceVersion: "pilot-usd-2026-07-v1",
  currency: "USD",
  totalChargeUsdMicros: 52_580_000,
  errorCode: "runtime_waiting",
  blockReason: "provider_capacity_pending",
  checks: [{ name: "fabric_runtime_ready", ok: false }],
  createdAt: "2026-09-01T00:00:00Z",
  updatedAt: "2026-09-01T00:01:00Z"
};

interface BrowserAudit {
  consoleErrors: string[];
  externalRequests: string[];
  pageErrors: string[];
}

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => { resolve = done; });
  return { promise, resolve };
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

function assertBrowserAuditClean(audit: BrowserAudit) {
  assert.deepEqual(audit.externalRequests, []);
  assert.deepEqual(audit.pageErrors, []);
  assert.deepEqual(audit.consoleErrors, []);
}

async function login(page: Page, origin: string) {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

test("Console exposes only its deployed publisher and delivery routes", { timeout: 60_000 }, async () => {
    const demo = await startConsoleDemoServer({ port: 0, log: false });
    const browser = await launchBrowser({ headless: true });
    try {
      const page = await browser.newPage();
      const audit = await installBrowserAudit(page, demo.origin);
      const v2Requests: string[] = [];
      await page.route("**/api/v2/**", async (route) => {
        const path = new URL(route.request().url()).pathname;
        v2Requests.push(path);
        // The Console reads the customer Workspace from the Workspace owner, so
        // the fixture answers the owner list and detail routes.
        const ownerWorkspace = { id: "ws-1", name: "Customer Workspace", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", currentPeriodEnd: "2026-10-27T00:00:00Z", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", version: "1" };
        const responses: Record<string, unknown> = {
          "/api/v2/auth/session": { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" },
          "/api/v2/runtime/features": { features: {}, entries: [] },
          "/api/v2/workspaces": { items: [ownerWorkspace] },
          "/api/v2/workspaces/ws-1": ownerWorkspace,
          "/api/v2/workspaces/ws-1/deletion": null,
          "/api/v2/namespaces": { items: [{ id: "namespace-1", name: "Fixture namespace" }] },
          "/api/v2/packages": { items: [] },
          // Runtime Control projects the one Runtime its effective policy names onto
          // this member-readable catalog; the Publisher page must report that row
          // and never fall back to another approved catalog entry.
          "/api/v2/catalog/build-policy": { runtimeVersionId: "runtime-1", defaultWebuiVersionId: "webui-missing" },
          "/api/v2/catalog/webui-versions": { items: [{ id: "webui-other", name: "Unrelated approved WebUI", versionLabel: "1.0.1", status: "approved", artifactDigest: "sha256:" + "c".repeat(64) }] },
          "/api/v2/catalog/runtime-versions": { items: [{ id: "runtime-latest", name: "Newest catalog row", versionLabel: "1.0.1", status: "approved", artifactDigest: "sha256:" + "b".repeat(64) }, { id: "runtime-1", name: "Fixture Runtime", versionLabel: "1.0.0", status: "approved", artifactDigest: "sha256:" + "a".repeat(64), defaultForNewBuilds: true }] },
          "/api/v2/delivery/ws-1": {
            workspaceId: "ws-1",
            workspace: { owner: "workspace", state: "active", details: {} },
            capabilityVersion: { owner: "capability", state: "ready", details: {} },
            build: { owner: "build", state: "succeeded", details: {} },
            serve: { owner: "serve", state: "ready", details: {} }
          }
        };
        assert.ok(Object.hasOwn(responses, path), `unexpected BFF request: ${path}`);
        await route.fulfill({ json: responses[path] });
      });
      // The retained Workspace fixture still owns its legacy data API session.
      const session = await page.request.post(`${demo.origin}/api/v2/auth/login`, { data: { username: CONSOLE_DEMO_CREDENTIALS.customer.email, password: CONSOLE_DEMO_CREDENTIALS.customer.password } });
      assert.equal(session.ok(), true);
      await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "networkidle" });
      await page.locator(".workspace-list-row").first().waitFor({ state: "visible" });
      assert.equal(await page.getByRole("button", { name: "上传智能体", exact: true }).count(), 1);

      await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "networkidle" });
      await page.locator(".workspace-technical-details").waitFor({ state: "visible" });
      assert.equal(await page.locator("[data-agent-delivery]").count(), 1);
      {
        await page.locator(".workspace-technical-details > summary").click();
        await page.locator("[data-agent-delivery]").getByText("智能体能力", { exact: true }).waitFor({ state: "visible" });
        assert.ok(v2Requests.includes("/api/v2/delivery/ws-1"));
        await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "networkidle" });
        await page.getByRole("button", { name: "上传智能体", exact: true }).click();
        const publisher = page.locator(".publisher-page");
        await publisher.getByRole("heading", { name: "上传智能体", exact: true }).waitFor({ state: "visible" });
        // The customer supplies only Package/name/version. The platform default
        // Runtime Control resolved is an owner fact inside the collapsed
        // disclosure; the customer surface keeps no picker and never shows the
        // first approved catalog row as if it were the effective default.
        assert.equal(await page.getByLabel("Runtime Release").count(), 0);
        assert.equal(await page.getByLabel("WebUI").count(), 0);
        const publisherDetails = publisher.locator("details.publisher-technical-details");
        assert.equal(await publisherDetails.count(), 1);
        assert.equal(await publisherDetails.evaluate((element: HTMLDetailsElement) => element.open), false);
        await publisher.getByRole("status").filter({ hasText: "暂时无法开始构建" }).first().waitFor({ state: "visible" });
        assert.equal(await page.getByRole("button", { name: "上传并构建" }).isDisabled(), true);
        await publisherDetails.locator("summary").click();
        const publisherFacts = (await publisherDetails.textContent()) || "";
        assert.match(publisherFacts, /Fixture Runtime · 1\.0\.0 · sha256:a{64}/);
        assert.doesNotMatch(publisherFacts, /Newest catalog row/);
        assert.match(publisherFacts, /交互界面[\s\S]*暂不可用/);
        assert.ok(v2Requests.includes("/api/v2/namespaces"));
        assert.ok(v2Requests.includes("/api/v2/catalog/runtime-versions"));
        assert.ok(v2Requests.includes("/api/v2/catalog/build-policy"));
        assert.ok(v2Requests.includes("/api/v2/catalog/webui-versions"));
        assert.doesNotMatch(publisherFacts, /Unrelated approved WebUI/);
      }

      // A direct URL must obey the same build boundary as visible navigation.
      await page.goto(`${demo.origin}/console/publisher/`, { waitUntil: "networkidle" });
      {
        const directPublisher = page.locator(".publisher-page");
        await directPublisher.getByRole("heading", { name: "上传智能体", exact: true }).waitFor({ state: "visible" });
        assert.equal(await page.getByRole("heading", { name: "页面不存在", exact: true }).count(), 0);
        // The direct URL obeys the same owner-resolved boundary: the platform
        // resolves Runtime/WebUI, the customer keeps no picker and never receives
        // a catalog first-row substitute.
        assert.equal(await page.getByLabel("Runtime Release").count(), 0);
        assert.equal(await page.getByLabel("WebUI").count(), 0);
        await directPublisher.getByRole("status").filter({ hasText: "暂时无法开始构建" }).first().waitFor({ state: "visible" });
      }
      assertBrowserAuditClean(audit);
    } finally {
      await browser.close();
      await demo.close();
    }
  });

async function assertNoHorizontalOverflow(page: Page) {
  const dimensions = await page.evaluate(() => ({
    viewportWidth: window.innerWidth,
    documentWidth: document.documentElement.scrollWidth,
    bodyWidth: document.body.scrollWidth
  }));
  assert.ok(
    dimensions.documentWidth <= dimensions.viewportWidth + 1,
    `document overflow: ${JSON.stringify(dimensions)}`
  );
  assert.ok(
    dimensions.bodyWidth <= dimensions.viewportWidth + 1,
    `body overflow: ${JSON.stringify(dimensions)}`
  );
}

async function assertAboveMobileNavigation(page: Page, target: Locator) {
  await target.evaluate((element) => element.scrollIntoView({ block: "center", inline: "nearest" }));
  await page.evaluate(() => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())));
  const navigation = page.locator(".mobile-bottom-nav");
  const [targetBox, navigationBox] = await Promise.all([target.boundingBox(), navigation.boundingBox()]);
  assert.ok(targetBox, "mobile action must have a rendered box");
  assert.ok(navigationBox, "mobile navigation must have a rendered box");
  assert.ok(targetBox.height >= 44, `mobile action height must be at least 44px: ${JSON.stringify(targetBox)}`);
  assert.ok(targetBox.y + targetBox.height <= navigationBox.y + 1, `mobile action is obscured by navigation: ${JSON.stringify({ targetBox, navigationBox })}`);
}

async function visibleTextCount(page: Page, value: string | RegExp) {
  const matches = page.getByRole("main").getByText(value, { exact: typeof value === "string" });
  let visible = 0;
  for (let index = 0; index < await matches.count(); index += 1) {
    if (await matches.nth(index).isVisible()) visible += 1;
  }
  return visible;
}

async function focusByKeyboard(page: Page, selector: string) {
  const target = page.locator(selector);
  for (let index = 0; index < 40; index += 1) {
    await page.keyboard.press("Tab");
    if (await target.evaluate((element) => document.activeElement === element)) return target;
  }
  assert.fail(`keyboard focus did not reach ${selector}`);
}

async function assertTechnicalEvidenceClosed(page: Page) {
  for (const value of [
    "operation ID",
    pendingLaunch.operationId,
    pendingLaunch.status,
    pendingLaunch.phase,
    pendingLaunch.errorCode!,
    pendingLaunch.blockReason!,
    pendingLaunch.checks![0].name
  ]) {
    assert.equal(await page.getByText(value, { exact: true }).isVisible(), false, `${value} should be hidden`);
  }
}

async function assertTechnicalEvidenceOpen(page: Page) {
  for (const value of [
    "operation ID",
    pendingLaunch.operationId,
    pendingLaunch.status,
    pendingLaunch.phase,
    pendingLaunch.errorCode!,
    pendingLaunch.blockReason!,
    pendingLaunch.checks![0].name
  ]) {
    await page.getByText(value, { exact: true }).waitFor({ state: "visible" });
  }
}

async function credentialIsRevealed(row: Locator) {
  return row.locator("code").evaluate((element) => {
    const value = element.textContent || "";
    return value.length > 0 && value !== "-" && !value.includes("•");
  });
}

async function assertWorkspaceCustomerSurfaceDoesNotExposeImplementationTerms(page: Page) {
  for (const value of [
    "Workspace Key",
    "operation ID",
    "errorCode",
    "reasonCode",
    "manual"
  ]) {
    assert.equal(await visibleTextCount(page, value), 0, `${value} should not be visible by default`);
  }
  assert.equal(await visibleTextCount(page, /Runtime/i), 0, "Runtime terms should not be visible by default");
  assert.equal(await visibleTextCount(page, /Secret/), 0, "Secret should not be visible by default");
  assert.equal(await visibleTextCount(page, /micros/i), 0, "micros should not be visible by default");
}

async function startCloudConsoleDemo() {
  // The Console has one track: the demo server serves the cloud owners, and
  // no build flag chooses an identity any more.
  return startConsoleDemoServer({ port: 0, log: false });
}

async function loginCloudFixture(page: Page, origin: string) {
  const session = await page.request.post(`${origin}/api/v2/auth/login`, { data: { username: CONSOLE_DEMO_CREDENTIALS.customer.email, password: CONSOLE_DEMO_CREDENTIALS.customer.password } });
  assert.equal(session.ok(), true);
}

async function verifyWorkspaceCustomerJourney(browser: Browser, viewport: typeof viewports[number]) {
  const demo = await startCloudConsoleDemo();
  const context = await browser.newContext({ viewport, permissions: ["clipboard-read", "clipboard-write"] });
  const page = await context.newPage();
  const audit = await installBrowserAudit(page, demo.origin);
  const operationId = `operation-${viewport.name}`;
  const workspaceId = `workspace-${viewport.name}`;
  const seenIdempotencyKeys = new Set<string>();
  let operationReads = 0;
  let accessReads = 0;
  let createdBody: Record<string, unknown> | null = null;
  try {
    await page.addInitScript({ content: `window.openedWorkspace = null; window.open = (url, target, features) => { window.openedWorkspace = { url: String(url || ""), target: String(target || ""), features: String(features || "") }; return null; };` });
    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      const path = url.pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/capability-versions") {
        assert.equal(url.searchParams.get("status"), "ready");
        return route.fulfill({ json: { items: [{ id: "cap-ready-1", versionLabel: "IBD Agent 1.0", artifactDigest: "sha256:agent", status: "ready", provenance: "build", modelRequirements: [{ slot: "default", required: true, capability: "chat", allowedModelIds: ["model-1"] }] }] } });
      }
      if (path === "/api/v2/catalog/runtime-versions") return route.fulfill({ json: { items: [{ id: "runtime-1", name: "Default App", versionLabel: "App 1.0", artifactDigest: "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", status: "approved", defaultForNewBuilds: true }] } });
      if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: [{ id: "compute-1", name: "Compute Standard", vcpus: 2, memoryMiB: 4096, availability: "available", billingMode: "prepaid_monthly", workspaceOffers: [{ storagePlanId: "storage-1", storageName: "Storage Standard", storageCapacityGiB: 50, pricePolicyVersionId: "price-1", monthlyUSDMicros: "52580000" }] } satisfies ComputePlanDTO] } });
      if (path === "/api/v2/catalog/models") return route.fulfill({ json: { items: [{ id: "model-1", name: "IBD Model", capabilities: ["chat"], available: true, inputPricePerMillionTokensUSDMicros: "1", outputPricePerMillionTokensUSDMicros: "2", priceSource: "gateway", fetchedAt: "2026-09-27T00:00:00Z" }] } });
      if (path === "/api/v2/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-09-27T00:00:00Z" } });
      if (path === "/api/v2/tenant/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-09-27T00:00:00Z" } });
      if (path === "/api/v2/quotes" && request.method() === "POST") {
        assert.deepEqual(request.postDataJSON(), { purpose: "deploy", applicationSelection: { kind: "agent", capabilityVersionId: "cap-ready-1" }, computePlanId: "compute-1", storagePlanId: "storage-1", modelSelections: [{ slot: "default", modelId: "model-1" }], periodMonths: 1 });
        return route.fulfill({ status: 201, json: { id: "quote-1", purpose: "deploy", capabilityVersionId: "cap-ready-1", computePlanId: "compute-1", storagePlanId: "storage-1", modelSelections: [{ slot: "default", modelId: "model-1" }], periodMonths: 1, periodStart: "2026-09-27T00:00:00Z", periodEnd: "2026-10-27T00:00:00Z", pricePolicyVersionId: "price-1", refundPolicyVersionId: "refund-1", retentionPolicyVersionId: "retention-1", refundTerms: "按报价政策处理退款。", retentionTerms: "数据保留按报价政策执行。", expectedInterruption: "部署期间可能短暂不可用。", lineItems: [{ kind: "compute", description: "计算套餐", quantity: 1, amountUSDMicros: "52580000" }], totalUSDMicros: "52580000", status: "offered", expiresAt: "2099-01-01T00:00:00Z", createdAt: "2026-09-27T00:00:00Z", runtimeReadbackRequirement: "required" } });
      }
      if (path === "/api/v2/quotes/quote-1") return route.fulfill({ json: { id: "quote-1", purpose: "deploy", capabilityVersionId: "cap-ready-1", computePlanId: "compute-1", storagePlanId: "storage-1", modelSelections: [{ slot: "default", modelId: "model-1" }], periodMonths: 1, periodStart: "2026-09-27T00:00:00Z", periodEnd: "2026-10-27T00:00:00Z", pricePolicyVersionId: "price-1", refundPolicyVersionId: "refund-1", retentionPolicyVersionId: "retention-1", refundTerms: "按报价政策处理退款。", retentionTerms: "数据保留按报价政策执行。", lineItems: [], totalUSDMicros: "52580000", status: "offered", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/workspaces" && request.method() === "POST") {
        createdBody = request.postDataJSON() as Record<string, unknown>;
        assert.deepEqual(createdBody, { name: `Customer Journey ${viewport.name}`, quoteId: "quote-1", renewalMode: "manual" });
        seenIdempotencyKeys.add(request.headers()["idempotency-key"] || "");
        return route.fulfill({ status: 202, json: { operationId, owner: "workspace", kind: "create_workspace", resourceId: workspaceId, status: "accepted", stage: "admission", requestId: "request-1", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", pollAfterSeconds: 1 } });
      }
      if (path === `/api/v2/operations/workspace/${operationId}`) {
        operationReads += 1;
        return route.fulfill({ json: { operationId, owner: "workspace", kind: "create_workspace", resourceId: workspaceId, status: operationReads === 1 ? "running" : "succeeded", stage: operationReads === 1 ? "runtime" : "succeeded", ...(operationReads === 1 ? { pollAfterSeconds: 1 } : { observationResult: "confirmed" }), requestId: "request-1", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z" } });
      }
      if (path === "/api/v2/workspaces" && request.method() === "GET") return route.fulfill({ json: { items: [{ id: workspaceId, name: `Customer Journey ${viewport.name}`, capabilityVersionId: "cap-ready-1", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", currentPeriodEnd: "2026-10-27T00:00:00Z", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", version: "1" }] } });
      if (path === `/api/v2/workspaces/${workspaceId}`) return route.fulfill({ json: { id: workspaceId, name: `Customer Journey ${viewport.name}`, capabilityVersionId: "cap-ready-1", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", currentPeriodEnd: "2026-10-27T00:00:00Z", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", version: "1" } });
      if (path === `/api/v2/workspaces/${workspaceId}/access`) {
        accessReads += 1;
        assert.equal(request.method(), "POST");
        return route.fulfill({ json: { workspaceId, deploymentId: `deployment-${workspaceId}`, url: `https://agent.example.invalid/${workspaceId}`, authenticationMode: "application_login" } });
      }
      return route.fulfill({ status: 404, json: { error: "unexpected_v2_route" } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "networkidle" });
    await page.locator(".workspace-list-row").first().waitFor({ state: "visible" });
    await page.getByRole("button", { name: "新建工作空间", exact: true }).click();
    await page.waitForURL((url) => url.pathname === "/console/workspaces/new");
    await page.getByRole("heading", { name: "新建工作空间", exact: true }).waitFor({ state: "visible" });
    await page.getByLabel("工作空间名称").fill(`Customer Journey ${viewport.name}`);
    await page.getByText("已构建智能体", { exact: true }).click();
    await page.getByLabel("default").selectOption("model-1");
    await page.getByRole("button", { name: "查看报价", exact: true }).click();
    await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor({ state: "visible" });
    await page.getByRole("checkbox", { name: /我确认以上配置/ }).check();
    await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).click();
    await page.getByRole("button", { name: "打开应用", exact: true }).waitFor({ state: "visible", timeout: 5_000 });
    assert.equal(accessReads, 1);
    assert.equal(seenIdempotencyKeys.size, 1);
    assert.deepEqual(createdBody, { name: `Customer Journey ${viewport.name}`, quoteId: "quote-1", renewalMode: "manual" });
    await page.getByRole("button", { name: "打开应用", exact: true }).click();
    assert.deepEqual(await page.evaluate(() => (window as Window & { openedWorkspace?: unknown }).openedWorkspace), { url: `https://agent.example.invalid/${workspaceId}`, target: "_blank", features: "noopener,noreferrer" });
    assert.ok(operationReads >= 2);
    await page.reload({ waitUntil: "networkidle" });
    await page.getByRole("button", { name: "打开应用", exact: true }).waitFor({ state: "visible", timeout: 5_000 }).catch(async (error) => {
      throw new Error(`reload access: ${await page.locator("body").innerText()} storage=${await page.evaluate(() => sessionStorage.getItem("opl-cloud:agent-workspace-operation"))}`, { cause: error });
    });
    assert.equal(seenIdempotencyKeys.size, 1);
    assert.ok(accessReads >= 2);
    await page.getByRole("button", { name: "创建另一个工作空间" }).click();
    await page.getByRole("heading", { name: "新建工作空间", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.evaluate(() => sessionStorage.getItem("opl-cloud:agent-workspace-operation")), null);
    assertBrowserAuditClean(audit);
  } finally {
    await context.close();
    await demo.close();
  }
}

test("customer completes one authoritative Workspace journey at desktop and mobile widths", { timeout: 120_000 }, async () => {
  const browser = await launchBrowser({ headless: true });
  try {
    for (const viewport of viewports) {
      await verifyWorkspaceCustomerJourney(browser, viewport);
    }
  } finally {
    await browser.close();
  }
});

test("lost create response reloads into the original idempotent Workspace request", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    let createWrites = 0;
    let activeActor = "user-customer";
    const keys = new Set<string>();
    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: activeActor, tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/capability-versions") return route.fulfill({ json: { items: [{ id: "cap-1", versionLabel: "Agent", status: "ready", provenance: "build", modelRequirements: [] }] } });
      if (path === "/api/v2/catalog/runtime-versions") return route.fulfill({ json: { items: [{ id: "runtime-1", name: "Default App", versionLabel: "App 1.0", artifactDigest: "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", status: "approved", defaultForNewBuilds: true }] } });
      if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: [{ id: "compute-1", name: "Compute", vcpus: 2, memoryMiB: 1024, availability: "available", billingMode: "prepaid_monthly", workspaceOffers: [{ storagePlanId: "storage-1", storageName: "Storage", storageCapacityGiB: 10, pricePolicyVersionId: "p", monthlyUSDMicros: "1" }] } satisfies ComputePlanDTO] } });
      if (path === "/api/v2/catalog/models") return route.fulfill({ json: { items: [{ id: "model-1", name: "Model", capabilities: [], available: true }] } });
      if (path === "/api/v2/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-09-27T00:00:00Z" } });
      if (path === "/api/v2/tenant/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-09-27T00:00:00Z" } });
      if (path === "/api/v2/quotes" && request.method() === "POST") return route.fulfill({ status: 201, json: { id: "quote-lost", purpose: "deploy", capabilityVersionId: "cap-1", computePlanId: "compute-1", storagePlanId: "storage-1", modelSelections: [], periodMonths: 1, periodStart: "2026-09-27T00:00:00Z", periodEnd: "2026-10-27T00:00:00Z", pricePolicyVersionId: "p", refundPolicyVersionId: "r", retentionPolicyVersionId: "t", refundTerms: "refund", retentionTerms: "retention", lineItems: [], totalUSDMicros: "1", status: "offered", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/quotes/quote-lost") return route.fulfill({ json: { id: "quote-lost", purpose: "deploy", status: "offered", totalUSDMicros: "1", expiresAt: "2099-01-01T00:00:00Z", modelSelections: [], lineItems: [] } });
      if (path === "/api/v2/workspaces" && request.method() === "POST") {
        createWrites += 1;
        keys.add(request.headers()["idempotency-key"] || "");
        assert.deepEqual(request.postDataJSON(), { name: "Recovery Test", quoteId: "quote-lost", renewalMode: "manual" });
        if (createWrites === 1) return route.abort("failed");
        return route.fulfill({ status: 202, json: { operationId: "op-lost", owner: "workspace", kind: "create_workspace", resourceId: "ws-lost", status: "accepted", stage: "admission", requestId: "req", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", pollAfterSeconds: 1 } });
      }
      if (path === "/api/v2/operations/workspace/op-lost") return route.fulfill({ json: { operationId: "op-lost", owner: "workspace", kind: "create_workspace", resourceId: "ws-lost", status: "running", stage: "runtime", requestId: "req", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", pollAfterSeconds: 5 } });
      return route.fulfill({ status: 404, json: { error: "unexpected_v2_route" } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "networkidle" });
    await page.getByLabel("工作空间名称").fill("Recovery Test");
    await page.getByText("已构建智能体", { exact: true }).click();
    await page.getByRole("button", { name: "查看报价", exact: true }).click();
    await page.getByRole("checkbox", { name: /我确认以上配置/ }).check();
    await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).click();
    await page.getByText("正在核对原开通请求", { exact: true }).waitFor({ state: "visible", timeout: 5_000 }).catch(async (error) => {
      throw new Error(`lost response: ${await page.locator("body").innerText()} storage=${await page.evaluate(() => sessionStorage.getItem("opl-cloud:agent-workspace-operation"))}`, { cause: error });
    });
    await page.reload({ waitUntil: "networkidle" });
    await page.getByText("正在核对原开通请求", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "确认并开通工作空间" }).count(), 0);
    activeActor = "another-customer";
    await page.reload({ waitUntil: "networkidle" });
    await page.getByText("原开通请求需由提交账户核对", { exact: false }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "核对原请求" }).count(), 0);
    assert.equal(createWrites, 1);
    activeActor = "user-customer";
    await page.reload({ waitUntil: "networkidle" });
    await page.getByRole("button", { name: "核对原请求" }).click();
    await page.getByText("正在开通工作空间", { exact: true }).waitFor({ state: "visible" });
    assert.equal(createWrites, 2);
    assert.equal(keys.size, 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Workspace detail prioritizes authoritative availability and entry while keeping policy and evidence disclosed", { timeout: 60_000 }, verifyWorkspaceDetailExperience);

test("v2 launch fails closed when Gateway or capability owner routes are unavailable", { timeout: 30_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await page.route("**/api/v2/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/v2/auth/session") {
        await route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
        return;
      }
      if (path === "/api/v2/runtime/features") {
        await route.fulfill({ json: { features: {}, entries: [] } });
        return;
      }
      await route.fulfill({ status: 503, json: { error: "DEPENDENCY_UNAVAILABLE" } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "networkidle" });
    await page.getByText("开通入口暂不可用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
    assert.equal(await page.getByRole("button", { name: /确认并开通/ }).count(), 0);
    assert.equal(await page.getByText("模拟 Agent", { exact: true }).count(), 0);
    assert.ok(audit.consoleErrors.length > 0);
    assert.ok(audit.consoleErrors.every((message) => message.includes("503 (Service Unavailable)")));
    audit.consoleErrors.length = 0;
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});


// Deliberately synthetic Catalog prices, including storage and the product fee.
// In particular, Pro's $123.45 is a test value, not a production price. Opaque
// storage IDs, unequal capacities and two Basic offers prevent name/ID pairing.
const fixedLaunchPlans: ComputePlanDTO[] = [
  {
    id: "cp-7f21", name: "Basic", vcpus: 2, memoryMiB: 4096,
    availability: "available", billingMode: "prepaid_monthly",
    workspaceOffers: [
      { storagePlanId: "vol-9d12", storageName: "Research data", storageCapacityGiB: 37, pricePolicyVersionId: "fixture-basic-37", monthlyUSDMicros: "52580000" },
      { storagePlanId: "vol-0a43", storageName: "Archive data", storageCapacityGiB: 113, pricePolicyVersionId: "fixture-basic-113", monthlyUSDMicros: "61290000" }
    ]
  },
  {
    id: "cp-3c90", name: "Pro", vcpus: 8, memoryMiB: 16384,
    availability: "available", billingMode: "prepaid_monthly",
    workspaceOffers: [{ storagePlanId: "vol-8e66", storageName: "Analysis data", storageCapacityGiB: 151, pricePolicyVersionId: "fixture-pro-151", monthlyUSDMicros: "123450000" }]
  }
];
const fixedLaunchRuntime: RuntimeVersionDTO = {
  id: "runtime-1", name: "Default App", versionLabel: "App 1.0", status: "approved",
  artifactDigest: `sha256:${"c".repeat(64)}`, defaultForNewBuilds: true
};
const fixedLaunchAgent: CapabilityVersionDTO = {
  id: "cap-ready-1", versionLabel: "Ready research Agent", artifactDigest: `sha256:${"a".repeat(64)}`,
  status: "ready", provenance: "build", modelRequirements: []
};
const fixedLaunchQuote: WorkspaceQuoteDTO = {
  id: "quote-fixed-basic", purpose: "deploy", runtimeVersionId: "runtime-1",
  computePlanId: "cp-7f21", storagePlanId: "vol-9d12", modelSelections: [], periodMonths: 1,
  periodStart: "2026-11-12T00:00:00Z", periodEnd: "2026-12-12T00:00:00Z",
  pricePolicyVersionId: "fixture-basic-37", refundPolicyVersionId: "fixture-refund", retentionPolicyVersionId: "fixture-retention",
  refundTerms: "按报价政策处理退款。", retentionTerms: "数据保留按报价政策执行。", expectedInterruption: "部署期间可能短暂不可用。",
  lineItems: [
    { kind: "compute", description: "计算资源", quantity: 1, amountUSDMicros: "41000000" },
    { kind: "storage", description: "持久存储", quantity: 1, amountUSDMicros: "6580000" },
    { kind: "runtime_release", description: "应用产品费用", quantity: 1, amountUSDMicros: "5000000" }
  ],
  totalUSDMicros: "52580000", status: "offered", expiresAt: "2099-01-01T00:00:00Z",
  createdAt: "2026-11-12T00:00:00Z", runtimeReadbackRequirement: "required"
};
const launchSourcePaths = {
  agent: "/api/v2/capability-versions", app: "/api/v2/catalog/runtime-versions",
  plans: "/api/v2/catalog/compute-plans", models: "/api/v2/catalog/models", wallet: "/api/v2/tenant/wallet"
} as const;
// The caller's own wallet is a different fact from the Tenant's paying balance:
// the launch gate reads the payer, while the layout's account read keeps the
// caller's personal balance.
const personalWalletPath = "/api/v2/wallet";
type LaunchSource = keyof typeof launchSourcePaths;
interface NativeLaunchFixtureOptions {
  failures?: LaunchSource[];
  held?: Partial<Record<LaunchSource, ReturnType<typeof deferred>>>;
  computePlans?: ComputePlanDTO[];
  runtimeVersions?: RuntimeVersionDTO[];
  capabilities?: CapabilityVersionDTO[];
  quote?: WorkspaceQuoteDTO;
  quoteUnavailable?: boolean;
  heldQuote?: { requested: ReturnType<typeof deferred>; release: ReturnType<typeof deferred> };
  fromList?: boolean;
}

async function openNativeLaunchFixture(t: TestContext, options: NativeLaunchFixtureOptions = {}) {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  t.after(async () => {
    Object.values(options.held ?? {}).forEach((gate) => gate.resolve());
    options.heldQuote?.release.resolve();
    await browser.close();
    await demo.close();
  });
  const page = await browser.newPage({ viewport: viewports[0] });
  page.setDefaultTimeout(10_000);
  const audit = await installBrowserAudit(page, demo.origin);
  const reads: string[] = [];
  const quoteRequests: WorkspaceQuoteRequestDTO[] = [];
  const createRequests: unknown[] = [];
  const unexpectedRequests: string[] = [];
  const sources: Record<LaunchSource, unknown> = {
    agent: { items: options.capabilities ?? [fixedLaunchAgent] },
    app: { items: options.runtimeVersions ?? [fixedLaunchRuntime] },
    plans: { items: options.computePlans ?? fixedLaunchPlans },
    models: { items: [{ id: "model-1", name: "Research Model", capabilities: ["chat"], available: true, fetchedAt: "2026-11-12T00:00:00Z" }] },
    wallet: { source: "gateway", status: "available", balanceUSDMicros: "200000000", currency: "USD", fetchedAt: "2026-11-12T00:00:00Z" }
  };
  // The launch gate reads the Tenant's paying balance. The caller's personal
  // balance stays a separate read owned by the account panel.
  const personalWalletReadback = { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-11-12T00:00:00Z" };
  await page.route("**/api/v2/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
    if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
    const source = (Object.keys(launchSourcePaths) as LaunchSource[]).find((key) => launchSourcePaths[key] === path);
    if (source) {
      reads.push(`${request.method()} ${path}${url.search}`);
      await options.held?.[source]?.promise;
      if (options.failures?.includes(source)) return route.fulfill({ status: 503, json: { code: "DEPENDENCY_UNAVAILABLE", message: `${source} fixture unavailable` } });
      return route.fulfill({ json: sources[source] });
    }
    if (path === personalWalletPath) {
      reads.push(`${request.method()} ${path}${url.search}`);
      return route.fulfill({ json: personalWalletReadback });
    }
    if (path === "/api/v2/quotes" && request.method() === "POST") {
      quoteRequests.push(request.postDataJSON() as WorkspaceQuoteRequestDTO);
      if (quoteRequests.length === 1 && options.heldQuote) {
        options.heldQuote.requested.resolve();
        await options.heldQuote.release.promise;
      }
      if (options.quoteUnavailable) return route.fulfill({ status: 503, json: { code: "DEPENDENCY_UNAVAILABLE", message: "Catalog quote unavailable" } });
      return route.fulfill({ status: 201, json: options.quote ?? fixedLaunchQuote });
    }
    if (path === "/api/v2/workspaces" && request.method() === "GET") return route.fulfill({ json: { items: [{ id: "workspace-existing", name: "Existing", computePlanId: "cp-7f21", storagePlanId: "vol-9d12", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", currentPeriodEnd: "2026-12-12T00:00:00Z", createdAt: "2026-11-12T00:00:00Z", updatedAt: "2026-11-12T00:00:00Z", version: "1" }] } });
    if (path === "/api/v2/workspaces" && request.method() === "POST") createRequests.push(request.postDataJSON());
    unexpectedRequests.push(`${request.method()} ${path}${url.search}`);
    return route.fulfill({ status: 404, json: { error: "unexpected_v2_route", path } });
  });
  await loginCloudFixture(page, demo.origin);
  if (options.fromList) {
    await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "networkidle" });
    await page.locator(".workspace-list-row").first().waitFor({ state: "visible" });
    await page.getByRole("button", { name: "新建工作空间", exact: true }).click();
    await page.waitForURL((url) => url.pathname === "/console/workspaces/new");
  } else {
    // A held optional source intentionally prevents networkidle; prove the
    // interactive page using its actual controls while those requests remain open.
    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "domcontentloaded" });
  }
  await page.getByRole("heading", { name: "新建工作空间", exact: true }).waitFor();
  return { page, audit, reads, quoteRequests, createRequests, unexpectedRequests };
}

function assertNativeLaunchFixtureClean(fixture: Awaited<ReturnType<typeof openNativeLaunchFixture>>, expected503s = 0) {
  assert.deepEqual(fixture.unexpectedRequests, [], "launch must not request independent storage or per-pair pricing");
  assert.deepEqual(fixture.reads.toSorted(), [
    `GET ${launchSourcePaths.agent}?status=ready&limit=100`,
    `GET ${launchSourcePaths.app}?limit=100`,
    `GET ${launchSourcePaths.plans}?limit=100`,
    `GET ${launchSourcePaths.models}?limit=100`,
    `GET ${launchSourcePaths.wallet}`,
    `GET ${personalWalletPath}`
  ].toSorted(), "catalogs are read once with only owner pagination/status parameters; the account panel reads the personal wallet and the launch gate reads the Tenant's paying balance");
  assert.equal(fixture.audit.consoleErrors.length, expected503s);
  assert.ok(fixture.audit.consoleErrors.every((message) => message.includes("503 (Service Unavailable)")));
  assertBrowserAuditClean({ ...fixture.audit, consoleErrors: [] });
}

async function waitForLaunchQuoteButton(page: Page, enabled: boolean) {
  await page.waitForFunction((expected) => [...document.querySelectorAll<HTMLButtonElement>("button")].some((button) => button.textContent === "查看报价" && button.disabled === !expected), enabled);
}

function defaultAppQuoteRequest(runtimeVersionId = "runtime-1"): WorkspaceQuoteRequestDTO {
  return { purpose: "deploy", applicationSelection: { kind: "opl_app", runtimeVersionId }, computePlanId: "cp-7f21", storagePlanId: "vol-9d12", modelSelections: [], periodMonths: 1 };
}

function launchSummaryFact(page: Page, name: string) {
  return page.locator(".workspace-order-summary__facts > div").filter({ has: page.locator("dt").getByText(name, { exact: true }) }).locator("dd");
}

test("launch selects fixed all-inclusive Basic/Pro offers by exact pair, rejects late quotes and confirms the default App", { timeout: 60_000 }, async (t) => {
  const heldQuote = { requested: deferred(), release: deferred() };
  const proQuote: WorkspaceQuoteDTO = {
    ...fixedLaunchQuote, id: "quote-fixed-pro", computePlanId: "cp-3c90", storagePlanId: "vol-8e66", pricePolicyVersionId: "fixture-pro-151", totalUSDMicros: "123450000",
    lineItems: [
      { kind: "compute", description: "计算资源", quantity: 1, amountUSDMicros: "101130000" },
      { kind: "storage", description: "持久存储", quantity: 1, amountUSDMicros: "17310000" },
      { kind: "runtime_release", description: "应用产品费用", quantity: 1, amountUSDMicros: "5010000" }
    ]
  };
  const fixture = await openNativeLaunchFixture(t, { capabilities: [], quote: proQuote, heldQuote, fromList: true });
  const { page, quoteRequests, createRequests } = fixture;
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  const plans = page.getByRole("radiogroup", { name: "工作空间套餐", exact: true });
  await plans.getByRole("radio", { name: /Basic.*含 37 GiB 存储.*\$52\.58/ }).waitFor();
  assert.match(await plans.innerText(), /2 核 · 4 GiB/);
  assert.match(await plans.innerText(), /8 核 · 16 GiB/);
  assert.equal(await plans.getByRole("radio").count(), 3);
  await plans.getByRole("radio", { name: /Basic.*含 113 GiB 存储.*\$61\.29/ }).waitFor();
  await plans.getByRole("radio", { name: /Pro.*含 151 GiB 存储.*\$123\.45/ }).waitFor();
  assert.equal(await page.getByRole("radiogroup", { name: "计算套餐", exact: true }).count(), 0);
  assert.equal(await page.getByLabel("存储套餐", { exact: true }).count(), 0);
  assert.equal(await page.getByLabel("应用版本", { exact: true }).count(), 0, "one Runtime release needs no selector");
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$52.58", "the owner offer already includes compute, storage and product fees");
  assert.equal(await launchSummaryFact(page, "包含存储").innerText(), "37 GiB");
  await page.getByLabel("工作空间名称").fill("Default App Confirm");
  await waitForLaunchQuoteButton(page, true);
  assert.equal(await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).count(), 0);
  assert.deepEqual(quoteRequests, [], "an offer is not a Catalog Quote");
  await page.getByText("已构建智能体", { exact: true }).click();
  await page.getByRole("link", { name: "前往上传智能体", exact: true }).waitFor();
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  await page.getByText("OPL App", { exact: true }).click();
  await plans.getByRole("radio", { name: /Basic.*含 113 GiB/ }).check();
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$61.29");
  assert.equal(await launchSummaryFact(page, "包含存储").innerText(), "113 GiB");
  await plans.getByRole("radio", { name: /Pro/ }).check();
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$123.45");
  assert.equal(await launchSummaryFact(page, "包含存储").innerText(), "151 GiB");
  await page.getByRole("button", { name: "查看报价", exact: true }).click();
  await heldQuote.requested.promise;
  const expectedRequest = { ...defaultAppQuoteRequest(), computePlanId: "cp-3c90", storagePlanId: "vol-8e66" };
  assert.deepEqual(quoteRequests, [expectedRequest]);
  assert.equal(await page.getByRole("heading", { name: "确认订单", exact: true }).count(), 0, "pending quote cannot be bypassed with an offer price");
  await page.getByText("已构建智能体", { exact: true }).click();
  await page.getByText("OPL App", { exact: true }).click();
  heldQuote.release.resolve();
  await waitForLaunchQuoteButton(page, true);
  assert.equal(await page.getByRole("heading", { name: "确认订单", exact: true }).count(), 0, "a late quote must not restore the prior selection's review even after switching back");
  assert.equal(quoteRequests.length, 1);
  await page.getByRole("button", { name: "查看报价", exact: true }).click();
  await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
  assert.deepEqual(quoteRequests, [expectedRequest, expectedRequest]);
  const confirm = page.locator(".launch-confirm-list");
  assert.equal(await confirm.locator("div").filter({ hasText: "应用版本" }).locator("dd").innerText(), "App 1.0");
  assert.equal(await confirm.getByText("智能体版本", { exact: true }).count(), 0, "the default App confirm step must not render the Agent CapabilityVersion row");
  assert.equal(await confirm.locator("div").filter({ hasText: "工作空间套餐" }).locator("dd").innerText(), "Pro");
  assert.equal(await confirm.locator("div").filter({ hasText: "包含存储" }).locator("dd").innerText(), "151 GiB");
  const order = page.locator(".workspace-order-summary");
  assert.equal(await order.locator("header strong").innerText(), "$123.45");
  for (const [label, amount] of [["计算资源", "$101.13"], ["持久存储", "$17.31"], ["应用产品费用", "$5.01"]]) {
    assert.equal(await launchSummaryFact(page, label).innerText(), amount);
  }
  assert.equal(await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).isDisabled(), true);
  assert.equal(createRequests.length, 0, "quote review must not purchase a workspace");
  await page.getByRole("checkbox", { name: /我确认以上配置/ }).check();
  assert.equal(await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).isEnabled(), true);
  await page.getByRole("button", { name: "返回修改", exact: true }).click();
  await page.getByText("已构建智能体", { exact: true }).click();
  assert.equal(await page.getByRole("heading", { name: "确认订单", exact: true }).count(), 0);
  assert.equal(await page.getByRole("checkbox", { name: /我确认以上配置/ }).count(), 0);
  assert.equal(createRequests.length, 0);
  assertNativeLaunchFixtureClean(fixture);
});

test("default App quotes while Agent and model owners return 503; failed Agent stays blocked", { timeout: 45_000 }, async (t) => {
  const fixture = await openNativeLaunchFixture(t, { failures: ["agent", "models"] });
  const { page, quoteRequests } = fixture;
  await page.getByLabel("工作空间名称").fill("Independent App");
  await waitForLaunchQuoteButton(page, true);
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$52.58");
  assert.equal(await launchSummaryFact(page, "可用余额").innerText(), "$200.00");
  assert.equal(await page.getByText("开通入口暂不可用", { exact: true }).count(), 0);
  await page.getByText("已构建智能体", { exact: true }).click();
  await page.getByText("智能体目录暂不可用", { exact: true }).waitFor();
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$52.58");
  assert.equal(quoteRequests.length, 0);
  await page.getByText("OPL App", { exact: true }).click();
  await page.getByRole("button", { name: "查看报价", exact: true }).click();
  await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
  assert.deepEqual(quoteRequests, [defaultAppQuoteRequest()]);
  assert.equal(fixture.createRequests.length, 0);
  assertNativeLaunchFixtureClean(fixture, 2);
});

test("pending Agent and model reads cannot hold App, offers or wallet behind allSettled", { timeout: 45_000 }, async (t) => {
  const held = { agent: deferred(), models: deferred() };
  const fixture = await openNativeLaunchFixture(t, { held });
  const { page } = fixture;
  const settled: string[] = [];
  page.on("response", (response) => {
    if (new URL(response.url()).pathname === launchSourcePaths.agent || new URL(response.url()).pathname === launchSourcePaths.models) settled.push(new URL(response.url()).pathname);
  });
  await page.getByLabel("工作空间名称").fill("App without optional owners");
  await waitForLaunchQuoteButton(page, true);
  assert.equal(await page.getByText("正在加载应用与套餐", { exact: true }).count(), 0, "compute readiness clears its own loading indicator");
  assert.equal(await launchSummaryFact(page, "可用余额").innerText(), "$200.00");
  await page.getByRole("button", { name: "查看报价", exact: true }).click();
  await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
  assert.deepEqual(settled, [], "App must have a real Catalog Quote before either optional read completes");
  assert.deepEqual(fixture.quoteRequests, [defaultAppQuoteRequest()]);
  assert.equal(fixture.createRequests.length, 0);
  const responses = Promise.all([page.waitForResponse((response) => new URL(response.url()).pathname === launchSourcePaths.agent), page.waitForResponse((response) => new URL(response.url()).pathname === launchSourcePaths.models)]);
  held.agent.resolve(); held.models.resolve();
  await responses;
  assert.equal(await page.getByRole("heading", { name: "确认订单", exact: true }).isVisible(), true);
  assertNativeLaunchFixtureClean(fixture);
});

for (const requirements of [[], [{ slot: "optional-chat", required: false, capability: "chat", allowedModelIds: ["model-1"] }]] satisfies CapabilityVersionDTO["modelRequirements"][]) {
  test(`App 503 preserves a ready Agent without required models (${requirements.length ? "optional slot" : "no slots"}) even when models return 503`, { timeout: 45_000 }, async (t) => {
    const fixture = await openNativeLaunchFixture(t, {
      failures: ["app", "models"], capabilities: [{ ...fixedLaunchAgent, modelRequirements: requirements }],
      quote: { ...fixedLaunchQuote, runtimeVersionId: undefined, capabilityVersionId: "cap-ready-1" }
    });
    const { page } = fixture;
    await page.getByText("应用目录暂不可用", { exact: true }).waitFor();
    await page.getByLabel("工作空间名称").fill("Independent Agent");
    await page.getByRole("radiogroup", { name: "工作空间套餐", exact: true }).getByRole("radio", { name: /Basic.*37 GiB/ }).waitFor();
    assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true, "failed selected App must not borrow the Agent's readiness");
    assert.equal(await launchSummaryFact(page, "可用余额").innerText(), "$200.00");
    assert.equal(fixture.quoteRequests.length, 0);
    await page.getByText("已构建智能体", { exact: true }).click();
    await page.getByLabel("智能体版本", { exact: true }).selectOption("cap-ready-1");
    await waitForLaunchQuoteButton(page, true);
    await page.getByRole("button", { name: "查看报价", exact: true }).click();
    await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
    assert.deepEqual(fixture.quoteRequests, [{ ...defaultAppQuoteRequest(), applicationSelection: { kind: "agent", capabilityVersionId: "cap-ready-1" } }]);
    assert.equal(fixture.createRequests.length, 0);
    assertNativeLaunchFixtureClean(fixture, 2);
  });
}

test("required-model Agent cannot quote after model 503 while App, offer and wallet remain usable", { timeout: 45_000 }, async (t) => {
  const fixture = await openNativeLaunchFixture(t, { failures: ["models"], capabilities: [{ ...fixedLaunchAgent, modelRequirements: [{ slot: "required-chat", required: true, capability: "chat", allowedModelIds: ["model-1"] }] }] });
  const { page } = fixture;
  await page.getByLabel("工作空间名称").fill("Required models");
  await waitForLaunchQuoteButton(page, true);
  await page.getByText("已构建智能体", { exact: true }).click();
  await page.getByText("模型目录暂不可用", { exact: true }).waitFor();
  assert.equal(await page.getByLabel("智能体版本", { exact: true }).inputValue(), "cap-ready-1");
  assert.equal(await page.getByLabel("required-chat", { exact: true }).getByRole("option").count(), 1);
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$52.58");
  assert.equal(await launchSummaryFact(page, "可用余额").innerText(), "$200.00");
  assert.equal(fixture.quoteRequests.length, 0);
  await page.getByText("OPL App", { exact: true }).click();
  await page.getByRole("button", { name: "查看报价", exact: true }).click();
  await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
  assert.deepEqual(fixture.quoteRequests, [defaultAppQuoteRequest()]);
  assertNativeLaunchFixtureClean(fixture, 1);
});

test("wallet 503 blocks App and ready Agent quotes while their catalogs and offers remain visible", { timeout: 45_000 }, async (t) => {
  const fixture = await openNativeLaunchFixture(t, { failures: ["wallet"] });
  const { page } = fixture;
  await page.getByText("可用余额暂不可用，请刷新后重试。", { exact: true }).waitFor();
  await page.getByLabel("工作空间名称").fill("No wallet authority");
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$52.58");
  assert.equal(await launchSummaryFact(page, "可用余额").innerText(), "暂不可用");
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  await page.getByText("已构建智能体", { exact: true }).click();
  await page.getByLabel("智能体版本", { exact: true }).selectOption("cap-ready-1");
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  assert.equal(fixture.quoteRequests.length, 0);
  assert.equal(fixture.createRequests.length, 0);
  assertNativeLaunchFixtureClean(fixture, 1);
});

for (const workspaceOffers of [undefined, []] satisfies Array<ComputePlanDTO["workspaceOffers"]>) {
  test(`unpriced plan (${workspaceOffers ? "empty offers" : "absent offers"}) stays disabled despite legacy unit prices and has no independent storage selector`, { timeout: 45_000 }, async (t) => {
    const fixture = await openNativeLaunchFixture(t, { computePlans: [{ ...fixedLaunchPlans[0], workspaceOffers, monthlyPriceUSDMicros: "17000000", pricePolicyVersionId: "legacy-compute-only" }] });
    const { page } = fixture;
    const plans = page.getByRole("radiogroup", { name: "工作空间套餐", exact: true });
    await plans.getByText("套餐待配置", { exact: true }).waitFor();
    await page.getByLabel("工作空间名称").fill("No priced pair");
    assert.equal(await plans.getByRole("radio").count(), 1);
    assert.equal(await plans.getByRole("radio").isDisabled(), true);
    assert.equal(await plans.getByRole("radio").isChecked(), false);
    assert.equal(await page.getByLabel("存储套餐", { exact: true }).count(), 0);
    assert.doesNotMatch(await plans.innerText(), /\$17\.00/);
    assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "未选择");
    assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
    assert.equal(await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).count(), 0);
    assert.equal(fixture.quoteRequests.length, 0);
    assert.equal(fixture.createRequests.length, 0);
    assertNativeLaunchFixtureClean(fixture);
  });
}

test("compute catalog 503 preserves App and ready Agent data but cannot invent a priced pair", { timeout: 45_000 }, async (t) => {
  const fixture = await openNativeLaunchFixture(t, { failures: ["plans"] });
  const { page } = fixture;
  await page.getByText("开通入口暂不可用", { exact: true }).waitFor();
  await page.getByLabel("工作空间名称").fill("No Catalog authority");
  await page.locator(".workspace-order-summary header").getByText("版本 App 1.0", { exact: true }).waitFor();
  assert.equal(await launchSummaryFact(page, "可用余额").innerText(), "$200.00");
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  await page.getByText("已构建智能体", { exact: true }).click();
  await page.getByLabel("智能体版本", { exact: true }).selectOption("cap-ready-1");
  assert.equal(await page.getByRole("button", { name: "查看报价", exact: true }).isDisabled(), true);
  assert.equal(fixture.quoteRequests.length, 0);
  assertNativeLaunchFixtureClean(fixture, 1);
});

test("Catalog Quote 503 cannot be bypassed with the fixed monthly offer", { timeout: 45_000 }, async (t) => {
  const fixture = await openNativeLaunchFixture(t, { quoteUnavailable: true });
  const { page } = fixture;
  await page.getByLabel("工作空间名称").fill("Quote required");
  await waitForLaunchQuoteButton(page, true);
  await page.getByRole("button", { name: "查看报价", exact: true }).click();
  await waitForLaunchQuoteButton(page, true);
  assert.deepEqual(fixture.quoteRequests, [defaultAppQuoteRequest()]);
  assert.equal(await launchSummaryFact(page, "每月合计").innerText(), "$52.58");
  assert.equal(await page.getByRole("heading", { name: "确认订单", exact: true }).count(), 0);
  assert.equal(await page.getByRole("checkbox", { name: /我确认以上配置/ }).count(), 0);
  assert.equal(await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).count(), 0);
  assert.equal(fixture.createRequests.length, 0);
  assertNativeLaunchFixtureClean(fixture, 1);
});

test("multiple App versions stay in collapsed details and quote the explicitly selected Runtime", { timeout: 45_000 }, async (t) => {
  const fixture = await openNativeLaunchFixture(t, {
    runtimeVersions: [fixedLaunchRuntime, { ...fixedLaunchRuntime, id: "runtime-2", versionLabel: "App 2.0", defaultForNewBuilds: false }],
    quote: { ...fixedLaunchQuote, runtimeVersionId: "runtime-2" }
  });
  const { page } = fixture;
  const details = page.locator("details").filter({ has: page.locator("summary").getByText(/应用版本/) });
  await details.waitFor();
  assert.equal(await details.evaluate((element: HTMLDetailsElement) => element.open), false);
  assert.equal(await page.getByLabel("应用版本", { exact: true }).isVisible(), false);
  await page.getByLabel("工作空间名称").fill("Explicit App version");
  await waitForLaunchQuoteButton(page, true);
  assert.equal(await page.locator(".workspace-order-summary header strong").innerText(), fixedLaunchRuntime.name);
  assert.equal(await page.locator(".workspace-order-summary header span").innerText(), "版本 App 1.0");
  await details.locator("summary").click();
  const versions = details.getByLabel("应用版本", { exact: true });
  assert.equal(await versions.inputValue(), "runtime-1");
  await versions.selectOption("runtime-2");
  assert.equal(await page.locator(".workspace-order-summary header strong").innerText(), fixedLaunchRuntime.name);
  assert.equal(await page.locator(".workspace-order-summary header span").innerText(), "版本 App 2.0");
  await page.getByRole("button", { name: "查看报价", exact: true }).click();
  await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
  assert.deepEqual(fixture.quoteRequests, [defaultAppQuoteRequest("runtime-2")]);
  assert.equal(await page.locator(".launch-confirm-list").locator("div").filter({ hasText: "应用版本" }).locator("dd").innerText(), "App 2.0");
  assert.equal(fixture.createRequests.length, 0);
  assertNativeLaunchFixtureClean(fixture);
});

test("Workspace credential mismatch uses customer terminology", { timeout: 30_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const ownerWorkspace = {
    id: "ws-1",
    name: "Pilot Workspace",
    capabilityVersionId: "cap-1",
    computePlanId: "compute-1",
    storagePlanId: "storage-1",
    deliveryModel: "agent_saas",
    status: "active",
    resourceReadiness: "ready",
    applicationAvailability: "available",
    currentPeriodEnd: "2026-08-01T00:00:00Z",
    accessUrl: "https://agent-entry.example.invalid/w/ws-1/",
    createdAt: "2026-07-01T00:00:00Z",
    updatedAt: "2026-09-01T00:00:00Z",
    version: "1"
  };
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await page.route("**/api/v2/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/v2/workspaces") return route.fulfill({ json: { items: [ownerWorkspace] } });
      if (path === "/api/v2/workspaces/ws-1") return route.fulfill({ json: ownerWorkspace });
      if (path === "/api/v2/workspaces/ws-1/deletion") return route.fulfill({ json: null });
      if (path === "/api/v2/workspaces/ws-1/application-credentials/reveal") {
        // The owner answered a different Workspace's credentials.
        return route.fulfill({ json: { workspaceId: "ws-other", runtimeInstanceId: "runtime-ws-1", username: "opl", password: "mismatched-password" } });
      }
      return route.fallback();
    });

    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "networkidle" });
    const credentialPanel = page.locator("section[aria-label='应用登录凭据']");
    await credentialPanel.getByRole("button", { name: "查看登录凭据", exact: true }).click();
    await credentialPanel.getByText("应用登录凭据暂不可用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await visibleTextCount(page, "mismatched-password"), 0);
    assert.equal(await visibleTextCount(page, "invalid_application_credentials"), 0);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});
test("legacy resource-only Workspace history remains readable without becoming the new launch entry", { timeout: 30_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "networkidle" });
    await page.locator(".workspace-list-row").first().waitFor({ state: "visible" });
    await page.locator(".workspace-list-row").first().getByText("查看详情", { exact: true }).click();
    await page.locator(".workspace-identity-panel").waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "打开工作空间", exact: true }).count() > 0, true);
    assert.equal(await page.getByRole("button", { name: "新建工作空间", exact: true }).count(), 0);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("v2 operation refresh keeps the original order and never opens before Serve access confirmation", { timeout: 30_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    let operationReads = 0;
    let createWrites = 0;
    await page.addInitScript("window.open = (url) => { window.openedWorkspace = url; return null; };");
    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      if (url.pathname === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (url.pathname === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (url.pathname === "/api/v2/capability-versions") return route.fulfill({ json: { items: [{ id: "cap-1", versionLabel: "Agent", artifactDigest: "sha256:x", status: "ready", provenance: "build", modelRequirements: [] }] } });
      if (url.pathname === "/api/v2/catalog/runtime-versions") return route.fulfill({ json: { items: [{ id: "runtime-1", name: "Default App", versionLabel: "App 1.0", artifactDigest: "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", status: "approved", defaultForNewBuilds: true }] } });
      if (url.pathname === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: [{ id: "compute-1", name: "Compute", vcpus: 2, memoryMiB: 1024, availability: "available", billingMode: "prepaid_monthly", workspaceOffers: [{ storagePlanId: "storage-1", storageName: "Storage", storageCapacityGiB: 10, pricePolicyVersionId: "p", monthlyUSDMicros: "1" }] } satisfies ComputePlanDTO] } });
      if (url.pathname === "/api/v2/catalog/models") return route.fulfill({ json: { items: [{ id: "model-1", name: "Model", capabilities: [], available: true, inputPricePerMillionTokensUSDMicros: "1", outputPricePerMillionTokensUSDMicros: "1", priceSource: "gateway", fetchedAt: "2026-09-27T00:00:00Z" }] } });
      if (url.pathname === "/api/v2/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-09-27T00:00:00Z" } });
      if (url.pathname === "/api/v2/tenant/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-09-27T00:00:00Z" } });
      if (url.pathname === "/api/v2/quotes" && request.method() === "POST") return route.fulfill({ status: 201, json: { id: "quote-refresh", purpose: "deploy", capabilityVersionId: "cap-1", computePlanId: "compute-1", storagePlanId: "storage-1", modelSelections: [], periodMonths: 1, periodStart: "2026-09-27T00:00:00Z", periodEnd: "2026-10-27T00:00:00Z", pricePolicyVersionId: "p", refundPolicyVersionId: "r", retentionPolicyVersionId: "t", refundTerms: "refund", retentionTerms: "retention", expectedInterruption: "none", lineItems: [], totalUSDMicros: "1", status: "offered", expiresAt: "2099-01-01T00:00:00Z", createdAt: "2026-09-27T00:00:00Z", runtimeReadbackRequirement: "required" } });
      if (url.pathname === "/api/v2/quotes/quote-refresh") return route.fulfill({ json: { id: "quote-refresh", purpose: "deploy", capabilityVersionId: "cap-1", computePlanId: "compute-1", storagePlanId: "storage-1", modelSelections: [], periodMonths: 1, periodStart: "2026-09-27T00:00:00Z", periodEnd: "2026-10-27T00:00:00Z", pricePolicyVersionId: "p", refundPolicyVersionId: "r", retentionPolicyVersionId: "t", refundTerms: "refund", retentionTerms: "retention", expectedInterruption: "none", lineItems: [], totalUSDMicros: "1", status: "offered", expiresAt: "2099-01-01T00:00:00Z", createdAt: "2026-09-27T00:00:00Z", runtimeReadbackRequirement: "required" } });
      if (url.pathname === "/api/v2/workspaces" && request.method() === "POST") { createWrites += 1; return route.fulfill({ status: 202, json: { operationId: "op-refresh", owner: "workspace", kind: "create_workspace", resourceId: "ws-refresh", status: "accepted", stage: "admission", requestId: "req", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", pollAfterSeconds: 1 } }); }
      if (url.pathname === "/api/v2/operations/workspace/op-refresh") { operationReads += 1; return route.fulfill({ json: { operationId: "op-refresh", owner: "workspace", kind: "create_workspace", resourceId: "ws-refresh", status: "succeeded", stage: "succeeded", observationResult: "confirmed", requestId: "req", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z" } }); }
      if (url.pathname === "/api/v2/workspaces" && request.method() === "GET") return route.fulfill({ json: { items: [{ id: "ws-refresh", name: "Refresh", capabilityVersionId: "cap-1", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", version: "1" }] } });
      if (url.pathname === "/api/v2/workspaces/ws-refresh") return route.fulfill({ json: { id: "ws-refresh", name: "Refresh", capabilityVersionId: "cap-1", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", createdAt: "2026-09-27T00:00:00Z", updatedAt: "2026-09-27T00:00:00Z", version: "1" } });
      if (url.pathname === "/api/v2/workspaces/ws-refresh/access") return route.fulfill({ status: 503, json: { error: "DEPENDENCY_UNAVAILABLE" } });
      return route.fulfill({ status: 404, json: { error: "unexpected_v2_route" } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "networkidle" });
    await page.getByLabel("工作空间名称").fill("Refresh");
    await page.getByText("已构建智能体", { exact: true }).click();
    await page.getByRole("button", { name: "查看报价", exact: true }).click();
    await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
    await page.getByRole("checkbox", { name: /我确认以上配置/ }).check();
    await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).click();
    await page.getByText("应用入口仍在准备中，请稍后刷新。", { exact: true }).waitFor({ state: "visible", timeout: 5_000 });
    assert.equal(await page.getByRole("button", { name: "打开应用", exact: true }).count(), 0);
    assert.equal(createWrites, 1);
    assert.ok(operationReads >= 1);
    await page.getByRole("button", { name: "刷新状态", exact: true }).click();
    await page.getByText("应用入口仍在准备中，请稍后刷新。", { exact: true }).waitFor({ state: "visible" });
    assert.equal(createWrites, 1);
    assert.ok(audit.consoleErrors.every((message) => message.includes("503 (Service Unavailable)")));
    audit.consoleErrors.length = 0;
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});


async function verifyWorkspaceDetailExperience() {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const accessUrl = "https://agent-entry.example.invalid/w/ws-1/";
  const ownerWorkspace = {
    id: "ws-1",
    name: "Pilot Workspace",
    capabilityVersionId: "cap-1",
    computePlanId: "compute-1",
    storagePlanId: "storage-1",
    deliveryModel: "agent_saas",
    status: "active",
    resourceReadiness: "ready",
    applicationAvailability: "available",
    currentPeriodEnd: "2026-08-01T00:00:00Z",
    accessUrl,
    createdAt: "2026-07-01T00:00:00Z",
    updatedAt: "2026-09-01T00:00:00Z",
    version: "1"
  };
  const applicationCredentials = {
    workspaceId: "ws-1",
    runtimeInstanceId: "runtime-ws-1",
    username: "application-user",
    password: "FixtureCurrentPassword"
  };
  try {
    for (const viewport of viewports) {
      const context = await browser.newContext({
        viewport,
        permissions: ["clipboard-read", "clipboard-write"]
      });
      const page = await context.newPage();
      const audit = await installBrowserAudit(page, demo.origin);
      const ownerReads: string[] = [];
      const ownerWrites: string[] = [];
      await page.route("**/api/v2/**", async (route) => {
        const request = route.request();
        const url = new URL(request.url());
        const path = url.pathname;
        if (request.method() !== "GET" && path !== "/api/v2/auth/passkeys/login/options") ownerWrites.push(`${request.method()} ${path}`);
        if (path === "/api/v2/workspaces") {
          ownerReads.push(path);
          return route.fulfill({ json: { items: [ownerWorkspace] } });
        }
        if (path === "/api/v2/workspaces/ws-1") {
          ownerReads.push(path);
          return route.fulfill({ json: ownerWorkspace });
        }
        if (path === "/api/v2/workspaces/ws-1/deletion") return route.fulfill({ json: null });
        if (path === "/api/v2/delivery/ws-1") return route.fulfill({ json: {
          workspaceId: "ws-1",
          workspace: { owner: "workspace", state: "active", details: {} },
          serve: { owner: "serve", state: "ready", details: { accessUrl } },
          capabilityVersion: { owner: "capability", state: "ready", details: {} },
          build: { owner: "build", state: "succeeded", details: {} }
        } });
        if (path === "/api/v2/workspaces/ws-1/application-credentials/reveal") {
          return route.fulfill({ json: applicationCredentials });
        }
        return route.fallback();
      });
      await page.addInitScript({ content: `
        window.openedWorkspace = null;
        window.open = (url, target, features) => {
          window.openedWorkspace = {
            url: String(url || ""),
            target: String(target || ""),
            features: String(features || "")
          };
          return null;
        };
      ` });
      await login(page, demo.origin);
      await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "networkidle" });

      // The owner readback is the only source of the availability, the entry
      // and the facts the customer sees.
      const identity = page.locator(".workspace-identity-panel");
      await identity.getByRole("heading", { name: "Pilot Workspace", exact: true }).waitFor({ state: "visible" });
      await identity.getByText("已激活", { exact: true }).waitFor({ state: "visible" });
      await identity.getByText("已就绪，可直接打开。", { exact: true }).waitFor({ state: "visible" });
      await identity.getByText("智能体应用", { exact: true }).waitFor({ state: "visible" });
      await identity.getByText("已就绪", { exact: true }).waitFor({ state: "visible" });
      await identity.getByText("可用", { exact: true }).waitFor({ state: "visible" });
      await identity.getByText("2026/08/01", { exact: true }).waitFor({ state: "visible" });

      const openWorkspace = identity.getByRole("button", { name: "打开工作空间", exact: true });
      assert.equal(await openWorkspace.isEnabled(), true);
      await openWorkspace.click();
      const openedWorkspace = await page.evaluate(() => (window as Window & {
        openedWorkspace?: { url: string; target: string; features: string } | null;
      }).openedWorkspace);
      assert.deepEqual(openedWorkspace, { url: accessUrl, target: "_blank", features: "noopener,noreferrer" });

      // The credentials come from the owner's own reveal route and stay hidden
      // until the customer asks for them.
      const credentialPanel = page.locator("section[aria-label='应用登录凭据']");
      await credentialPanel.waitFor({ state: "visible" });
      assert.equal(await credentialPanel.getByText("FixtureCurrentPassword", { exact: true }).count(), 0);
      await credentialPanel.getByRole("button", { name: "查看登录凭据", exact: true }).click();
      await credentialPanel.getByText("FixtureCurrentPassword", { exact: true }).waitFor({ state: "visible" });
      await credentialPanel.getByText("application-user", { exact: true }).waitFor({ state: "visible" });
      await credentialPanel.getByRole("button", { name: "复制登录密码", exact: true }).click();
      await credentialPanel.getByText("已复制", { exact: true }).waitFor({ state: "visible" });
      await credentialPanel.getByRole("button", { name: "隐藏登录凭据", exact: true }).click();
      await credentialPanel.getByText("FixtureCurrentPassword", { exact: true }).waitFor({ state: "hidden" });

      // The detail page keeps one tab per customer task and never opens a
      // retired Control Plane surface.
      const tabs = page.locator(".workspace-detail-tabs");
      await tabs.getByRole("radio", { name: "概览与访问", exact: true }).waitFor({ state: "visible" });
      await tabs.getByRole("radio", { name: "订阅与费用", exact: true }).waitFor({ state: "visible" });
      await tabs.getByRole("radio", { name: "安全与删除", exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.locator(".workspace-budget-panel").count(), 0);
      assert.equal(await page.locator(".workspace-maintenance-panel").count(), 0);
      // The budget and usage section is gone with its owner. The default App
      // upgrade panel is a different surface and keeps its own class, so the
      // retired section is named by its own title rather than by a shared one.
      assert.equal(await page.getByText("预算与用量", { exact: true }).count(), 0);
      assert.equal(await page.locator(".workspace-advanced-details").count(), 0);

      // The technical disclosure stays closed until the customer opens it.
      const technical = page.locator("details.workspace-technical-details");
      assert.equal(await technical.getAttribute("open"), null);
      const technicalSummary = technical.locator("summary");
      const technicalChevron = technicalSummary.locator("svg.lucide-chevron-down");
      assert.equal(await technicalChevron.count(), 1);
      assert.equal(await technicalChevron.getAttribute("aria-hidden"), "true");
      assert.ok((await technicalSummary.boundingBox())!.height >= 44);
      await focusByKeyboard(page, "details.workspace-technical-details > summary");
      assert.notEqual(await technicalSummary.evaluate((element) => getComputedStyle(element).outlineStyle), "none");
      await technicalSummary.click();
      await technical.getByText("ws-1", { exact: true }).first().waitFor({ state: "visible" });
      await technical.getByText(accessUrl, { exact: true }).waitFor({ state: "visible" });

      // The owner serves the delivery chain; the Console renders the owner's
      // own facts and invents none. The chain is disclosed inside the
      // technical details the customer just opened.
      const delivery = page.locator("[data-agent-delivery]");
      await delivery.getByText("运行接入", { exact: true }).waitFor({ state: "visible" });
      await delivery.getByText("智能体能力", { exact: true }).waitFor({ state: "visible" });

      await assertWorkspaceCustomerSurfaceDoesNotExposeImplementationTerms(page);
      for (const hidden of ["Runtime ready", "Workspace URL", "Workspace Key", "CPU / 内存规格"]) {
        assert.equal(await visibleTextCount(page, hidden), 0, `${hidden} should be disclosed`);
      }

      // The Console reads the owner and writes nothing but the customer's own
      // sign-in and the customer's own credential reveal. Every write is on the
      // one surface the Console is allowed to name.
      assert.ok(ownerReads.includes("/api/v2/workspaces/ws-1"));
      assert.deepEqual(ownerWrites, [
        "POST /api/v2/auth/login",
        "POST /api/v2/workspaces/ws-1/application-credentials/reveal"
      ]);
      await assertNoHorizontalOverflow(page);
      assertBrowserAuditClean(audit);
      await context.close();
    }
  } finally {
    await browser.close();
    await demo.close();
  }
}

test("cloud Console reads the customer Workspace from the Workspace owner only", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  const context = await browser.newContext();
  const page = await context.newPage();
  const audit = await installBrowserAudit(page, demo.origin);
  const ownerReads: string[] = [];
  const controlPlaneReads: string[] = [];
  const ownerWorkspace = {
    id: "ws-owner",
    name: "Owner Workspace",
    capabilityVersionId: "cap-ready-1",
    computePlanId: "compute-1",
    storagePlanId: "storage-1",
    deliveryModel: "agent_saas",
    status: "active",
    resourceReadiness: "ready",
    applicationAvailability: "available",
    currentPeriodEnd: "2026-10-27T00:00:00Z",
    accessUrl: "https://agent.example.invalid/ws-owner",
    createdAt: "2026-09-27T00:00:00Z",
    updatedAt: "2026-09-27T00:00:00Z",
    version: "1"
  };
  try {
    page.on("request", (request) => {
      const url = new URL(request.url());
      if (url.origin !== demo.origin) return;
      if (url.pathname.startsWith("/api/v2/workspaces")) ownerReads.push(`${request.method()} ${url.pathname}`);
      if (url.pathname.startsWith("/api/workspaces")) controlPlaneReads.push(`${request.method()} ${url.pathname}`);
    });
    await page.addInitScript({ content: `window.openedWorkspace = null; window.open = (url, target, features) => { window.openedWorkspace = { url: String(url || ""), target: String(target || ""), features: String(features || "") }; return null; };` });
    await page.route("**/api/v2/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      const responses: Record<string, unknown> = {
        "/api/v2/auth/session": { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" },
        "/api/v2/runtime/features": { features: {}, entries: [] },
        "/api/v2/workspaces": { items: [ownerWorkspace] },
        "/api/v2/workspaces/ws-owner": ownerWorkspace,
        "/api/v2/workspaces/ws-owner/deletion": null,
        "/api/v2/delivery/ws-owner": {
          workspaceId: "ws-owner",
          workspace: { owner: "workspace", state: "active", details: {} },
          capabilityVersion: { owner: "capability", state: "ready", details: {} },
          build: { owner: "build", state: "succeeded", details: {} },
          serve: { owner: "serve", state: "ready", details: { accessUrl: "https://agent.example.invalid/ws-owner" } }
        }
      };
      assert.ok(Object.hasOwn(responses, path), `unexpected BFF request: ${path}`);
      await route.fulfill({ json: responses[path] });
    });
    await loginCloudFixture(page, demo.origin);

    await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "networkidle" });
    const row = page.locator(".workspace-list-row").first();
    await row.waitFor({ state: "visible" });
    const rowText = await row.innerText();
    assert.match(rowText, /Owner Workspace/);
    assert.match(rowText, /智能体应用/);
    assert.deepEqual(controlPlaneReads, [], "the cloud Console must not list from the Control Plane projection");
    assert.ok(ownerReads.includes("GET /api/v2/workspaces"));

    await row.click();
    await page.waitForURL((url) => url.pathname === "/console/workspaces/ws-owner");
    await page.locator(".workspace-technical-details").waitFor({ state: "visible" });
    const openButton = page.getByRole("button", { name: "打开工作空间", exact: true });
    await openButton.waitFor({ state: "visible" });
    assert.equal(await openButton.isDisabled(), false);
    await openButton.click();
    assert.deepEqual(await page.evaluate(() => (window as Window & { openedWorkspace?: unknown }).openedWorkspace), {
      url: "https://agent.example.invalid/ws-owner",
      target: "_blank",
      features: "noopener,noreferrer"
    });
    await page.locator(".workspace-technical-details > summary").click();
    await page.locator("[data-agent-delivery]").getByText("智能体能力", { exact: true }).waitFor({ state: "visible" });
    assert.deepEqual(controlPlaneReads, [], "the cloud Console must not read the Control Plane Workspace routes");
    assert.ok(ownerReads.includes("GET /api/v2/workspaces/ws-owner"));
    assertBrowserAuditClean(audit);
  } finally {
    await page.close();
    await browser.close();
    await demo.close();
  }
});


// The model configuration page renders the Workspace owner's own readback. A
// update_models operation whose closeout still needs attention is not
// proof that the running application kept the previous configuration: the
// owner's configuration readback decides which version is applied.
const modelsFixtureUpdatedAt = "2026-10-01T00:00:00Z";

const modelsWorkspaceFixture: WorkspaceDTO = {
  id: "ws-models",
  name: "Model Workspace",
  state: "active",
  deliveryModel: "agent_saas",
  resourceReadiness: "ready",
  applicationAvailability: "available",
  createdAt: "2026-10-01T00:00:00Z",
  updatedAt: "2026-10-01T00:00:00Z"
};

const modelsCatalogFixture = {
  items: [
    { id: "model-1", name: "IBD Model", capabilities: ["chat"], available: true, fetchedAt: modelsFixtureUpdatedAt },
    { id: "model-2", name: "Backup Model", capabilities: ["chat"], available: true, fetchedAt: modelsFixtureUpdatedAt }
  ]
};

const modelsDeliveryFixture = {
  workspaceId: "ws-models",
  workspace: { owner: "workspace", state: "active", details: {} },
  capabilityVersion: { owner: "capability", state: "ready", details: {} },
  build: { owner: "build", state: "succeeded", details: {} },
  serve: { owner: "serve", state: "ready", details: {} }
};

const modelsPendingConfiguration: WorkspaceModelConfigurationDTO = {
  workspaceId: "ws-models",
  version: "2",
  appliedVersion: "1",
  selections: [{ slot: "default", modelId: "model-1" }],
  status: "pending",
  operationId: "op-models-1",
  updatedAt: modelsFixtureUpdatedAt
};

const modelsAppliedConfiguration: WorkspaceModelConfigurationDTO = {
  ...modelsPendingConfiguration,
  appliedVersion: "2",
  status: "applied"
};

const modelsUnappliedConfiguration: WorkspaceModelConfigurationDTO = {
  ...modelsPendingConfiguration,
  status: "needs_attention"
};

const modelsNeedsAttentionOperation: WorkspaceOwnerOperationDTO = {
  operationId: "op-models-1",
  owner: "workspace",
  kind: "update_models",
  resourceId: "ws-models",
  status: "needs_attention",
  stage: "verification",
  requestId: "request-models-1",
  createdAt: modelsFixtureUpdatedAt,
  updatedAt: modelsFixtureUpdatedAt
};

const modelsRunningOperation: WorkspaceOwnerOperationDTO = {
  ...modelsNeedsAttentionOperation,
  status: "running"
};

interface WorkspaceModelsRouteOptions {
  // The owner's first readback, before its original operation has been read.
  readonly initialConfiguration?: WorkspaceModelConfigurationDTO;
  // The owner's readback for every configuration read after the first one.
  readonly settledConfiguration: WorkspaceModelConfigurationDTO | "unavailable";
  // The owner's answer for the original operation, or "unavailable" for a read
  // whose answer cannot be decoded.
  readonly operation?: WorkspaceOwnerOperationDTO | "unavailable";
}

async function openWorkspaceModelsRoute(
  page: Page,
  origin: string,
  options: WorkspaceModelsRouteOptions
) {
  const operationReads: string[] = [];
  const unexpectedRequests: string[] = [];
  let configurationReads = 0;
  await page.route("**/api/v2/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
    if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
    if (path === "/api/v2/workspaces/ws-models") return route.fulfill({ json: modelsWorkspaceFixture });
    if (path === "/api/v2/workspaces/ws-models/models") {
      configurationReads += 1;
      // The configuration confirms application independently of closeout.
      if (configurationReads === 1) return route.fulfill({ json: options.initialConfiguration ?? modelsPendingConfiguration });
      if (options.settledConfiguration === "unavailable") return route.fulfill({ json: { unexpected: "unreadable_model_readback" } });
      return route.fulfill({ json: options.settledConfiguration });
    }
    if (path === "/api/v2/operations/workspace/op-models-1") {
      operationReads.push(`${request.method()} ${path}`);
      if (options.operation === "unavailable") return route.fulfill({ json: { unexpected: "unreadable_operation_readback" } });
      return route.fulfill({ json: options.operation ?? modelsNeedsAttentionOperation });
    }
    if (path === "/api/v2/catalog/models") return route.fulfill({ json: modelsCatalogFixture });
    unexpectedRequests.push(`${request.method()} ${path}`);
    return route.fulfill({ status: 404, json: { error: "unexpected_request" } });
  });
  const operationRead = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/v2/operations/workspace/op-models-1");
  await page.goto(`${origin}/console/workspaces/ws-models/models`, { waitUntil: "domcontentloaded" });
  await operationRead;
  // Both the failure alert and the applied badge are terminal page states, so
  // this settles identically before and after the fix.
  await page.waitForFunction(() => {
    const panel = document.querySelector(".workspace-models-panel");
    if (!panel) return false;
    const text = panel.textContent || "";
    return text.includes("模型配置未生效") || text.includes("已生效") || text.includes("需要处理");
  });
  return { operationReads, unexpectedRequests, configurationReads: () => configurationReads };
}

function modelStatusCell(page: Page) {
  return page.locator(".workspace-models-panel .data-list > div").filter({ hasText: "配置状态" }).locator("dd");
}

test("Workspace model readback keeps a needs_attention closeout out of the failure alert", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await loginCloudFixture(page, demo.origin);
    const models = await openWorkspaceModelsRoute(page, demo.origin, { settledConfiguration: modelsAppliedConfiguration });
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "a confirmed applied version must not render the failure alert even when the closeout needs attention");
    await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
    assert.deepEqual(models.operationReads, ["GET /api/v2/operations/workspace/op-models-1"]);
    assert.ok(models.configurationReads() >= 2, "the attention checkpoint must be decided by the owner's configuration readback");

    await page.reload({ waitUntil: "domcontentloaded" });
    await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "a reload of a confirmed applied readback must stay applied without the failure alert");
    await page.getByText("模型配置已生效，收尾待处理", { exact: true }).waitFor({ state: "visible" });
    assert.deepEqual(models.operationReads, ["GET /api/v2/operations/workspace/op-models-1", "GET /api/v2/operations/workspace/op-models-1"], "an applied readback still reads its independent operation closeout on reload");

    assert.deepEqual(models.unexpectedRequests, []);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Workspace model readback keeps an applied configuration visible while its closeout needs attention", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await loginCloudFixture(page, demo.origin);
    const models = await openWorkspaceModelsRoute(page, demo.origin, { initialConfiguration: modelsAppliedConfiguration, settledConfiguration: modelsAppliedConfiguration });
    assert.ok(models.configurationReads() >= 2, "the attention checkpoint must be decided by the owner's configuration readback");
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "a confirmed applied version must not render the failure alert when only its closeout is unsettled");
    await page.getByText("模型配置已生效，收尾待处理", { exact: true }).waitFor({ state: "visible" });
    await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
    assert.deepEqual(models.unexpectedRequests, []);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

// The owner confirms the reload before it retires the predecessor key, so the
// applied version already equals the persisted version while the original
// operation is still running. The running operation only refines the closeout:
// the page must keep saying that the runtime already confirmed this
// configuration instead of contradicting its own status cell.
test("Workspace model readback keeps a confirmed configuration visible while its operation is still running", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await loginCloudFixture(page, demo.origin);
    const models = await openWorkspaceModelsRoute(page, demo.origin, {
      initialConfiguration: modelsAppliedConfiguration,
      settledConfiguration: modelsAppliedConfiguration,
      operation: modelsRunningOperation
    });
    await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("模型配置结果待确认", { exact: true }).count(), 0, "an operation that is still running must not retract the configuration the runtime already confirmed");
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "a confirmed applied version is never a failed update");
    await page.getByText("模型配置已生效，原操作收尾中", { exact: true }).waitFor({ state: "visible" });
    assert.equal(models.configurationReads(), 1, "an operation that is still running owes no further configuration readback");
    assert.deepEqual(models.operationReads, ["GET /api/v2/operations/workspace/op-models-1"]);
    assert.deepEqual(models.unexpectedRequests, []);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

// An operation read the owner never answered is its own uncertainty, reported
// through the operation error channel. It must not become a verdict about the
// configuration the owner's own readback already confirmed.
test("Workspace model readback keeps a confirmed configuration visible when its operation read fails", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await loginCloudFixture(page, demo.origin);
    const models = await openWorkspaceModelsRoute(page, demo.origin, {
      initialConfiguration: modelsAppliedConfiguration,
      settledConfiguration: modelsAppliedConfiguration,
      operation: "unavailable"
    });
    await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("模型配置结果待确认", { exact: true }).count(), 0, "an unreadable operation must not retract the configuration the runtime already confirmed");
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "a confirmed applied version is never a failed update");
    assert.equal(await page.getByText("模型配置已生效，原操作收尾中", { exact: true }).count(), 0, "an unread operation cannot prove a running closeout");
    await page.getByText("原操作读回不可用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(models.configurationReads(), 1, "an unreadable operation owes no further configuration readback");
    assert.deepEqual(models.operationReads, ["GET /api/v2/operations/workspace/op-models-1"]);
    assert.deepEqual(models.unexpectedRequests, []);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Workspace model readback keeps an unknown reload pending without a failure verdict", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await loginCloudFixture(page, demo.origin);
    const models = await openWorkspaceModelsRoute(page, demo.origin, { settledConfiguration: modelsUnappliedConfiguration });
    assert.ok(models.configurationReads() >= 2, "the attention checkpoint must be decided by the owner's configuration readback");
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "an unknown reload cannot prove application failure");
    await page.getByText("模型配置结果待确认", { exact: true }).waitFor({ state: "visible" });
    await modelStatusCell(page).getByText("需要处理", { exact: true }).waitFor({ state: "visible" });
    assert.deepEqual(models.unexpectedRequests, []);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("a late model configuration readback cannot replace the route that replaced its page", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  const releaseLateRead = deferred();
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    let configurationReads = 0;
    await page.route("**/api/v2/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/workspaces/ws-models") return route.fulfill({ json: modelsWorkspaceFixture });
      if (path === "/api/v2/workspaces/ws-models/deletion") return route.fulfill({ json: null });
      if (path === "/api/v2/delivery/ws-models") return route.fulfill({ json: modelsDeliveryFixture });
      if (path === "/api/v2/workspaces/ws-models/models") {
        configurationReads += 1;
        if (configurationReads === 1) return route.fulfill({ json: modelsPendingConfiguration });
        await releaseLateRead.promise;
        return route.fulfill({ json: modelsAppliedConfiguration });
      }
      if (path === "/api/v2/operations/workspace/op-models-1") return route.fulfill({ json: modelsNeedsAttentionOperation });
      if (path === "/api/v2/catalog/models") return route.fulfill({ json: modelsCatalogFixture });
      return route.fulfill({ status: 404, json: { error: "unexpected_request" } });
    });
    await loginCloudFixture(page, demo.origin);
    const operationRead = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/v2/operations/workspace/op-models-1");
    const lateReadFinished = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/v2/workspaces/ws-models/models" && configurationReads >= 2, { timeout: 15_000 });
    await page.goto(`${demo.origin}/console/workspaces/ws-models/models`, { waitUntil: "domcontentloaded" });
    await operationRead;
    await page.getByRole("button", { name: "工作空间详情", exact: true }).click();
    await page.waitForURL((url) => url.pathname === "/console/workspaces/ws-models");
    await page.locator(".workspace-identity-panel").getByText("Model Workspace", { exact: true }).waitFor({ state: "visible" });
    releaseLateRead.resolve();
    await lateReadFinished;
    assert.equal(page.url().endsWith("/console/workspaces/ws-models"), true, "the Console must stay on the route the user opened");
    assert.equal(await page.locator(".workspace-models-panel").count(), 0, "the replaced models page must not render on the Workspace detail route");
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "the late readback must not inject the replaced page's failure alert");
    await page.locator(".workspace-identity-panel").getByRole("button", { name: "模型配置", exact: true }).click();
    await page.waitForURL((url) => url.pathname === "/console/workspaces/ws-models/models");
    await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "re-entering the models page must show the owner's applied readback");
    assertBrowserAuditClean(audit);
  } finally {
    releaseLateRead.resolve();
    await browser.close();
    await demo.close();
  }
});

test("an unanswered model configuration readback never turns into the unapplied verdict", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    const unexpectedRequests: string[] = [];
    let configurationReads = 0;
    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/workspaces/ws-models") return route.fulfill({ json: modelsWorkspaceFixture });
      if (path === "/api/v2/workspaces/ws-models/models") {
        configurationReads += 1;
        if (configurationReads === 1) return route.fulfill({ json: modelsPendingConfiguration });
        // The readback the terminal operation forces cannot be decoded, so the
        // owner never returns a verdict for this configuration.
        return route.fulfill({ json: { unexpected: "unreadable_model_readback" } });
      }
      if (path === "/api/v2/operations/workspace/op-models-1") return route.fulfill({ json: modelsNeedsAttentionOperation });
      if (path === "/api/v2/catalog/models") return route.fulfill({ json: modelsCatalogFixture });
      unexpectedRequests.push(`${request.method()} ${path}`);
      return route.fulfill({ status: 404, json: { error: "unexpected_request" } });
    });
    await loginCloudFixture(page, demo.origin);
    const operationRead = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/v2/operations/workspace/op-models-1");
    const failedReadback = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/v2/workspaces/ws-models/models" && configurationReads >= 2, { timeout: 15_000 });
    await page.goto(`${demo.origin}/console/workspaces/ws-models/models`, { waitUntil: "domcontentloaded" });
    await operationRead;
    await failedReadback;
    await page.getByText("读取模型配置失败", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0, "a readback the owner never answered must not become the unapplied verdict");
    await page.getByText("模型配置结果待确认", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("原操作读回不可用", { exact: true }).count(), 0, "the terminal operation was read back and stays displayed");
    assert.deepEqual(unexpectedRequests, []);
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

// Regression: a terminal operation does not retract a confirmed reload when the
// second configuration read fails. Exercise every terminal closeout answer.
for (const status of ["needs_attention", "failed", "cancelled", "succeeded"] as const) {
  test(`a confirmed model configuration survives an unreadable second read after ${status}`, { timeout: 60_000 }, async () => {
    const demo = await startCloudConsoleDemo();
    const browser = await launchBrowser({ headless: true });
    try {
      const page = await browser.newPage({ viewport: viewports[0] });
      const audit = await installBrowserAudit(page, demo.origin);
      await loginCloudFixture(page, demo.origin);
      const models = await openWorkspaceModelsRoute(page, demo.origin, {
        initialConfiguration: modelsAppliedConfiguration,
        settledConfiguration: "unavailable",
        operation: { ...modelsNeedsAttentionOperation, status }
      });
      await page.getByText("读取模型配置失败", { exact: true }).waitFor({ state: "visible" });
      await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.getByText("模型配置结果待确认", { exact: true }).count(), 0, "a failed second read cannot retract the first confirmed read");
      assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0);
      assert.equal(await page.getByText("原操作读回不可用", { exact: true }).count(), 0, "the terminal operation itself remains read back");
      if (status === "succeeded") {
        assert.equal(await page.getByText("模型配置已生效，收尾待处理", { exact: true }).count(), 0);
      } else {
        await page.getByText("模型配置已生效，收尾待处理", { exact: true }).waitFor({ state: "visible" });
      }
      assert.equal(models.configurationReads(), 2);
      assert.deepEqual(models.operationReads, ["GET /api/v2/operations/workspace/op-models-1"]);
      assert.deepEqual(models.unexpectedRequests, []);
      assertBrowserAuditClean(audit);
    } finally {
      await browser.close();
      await demo.close();
    }
  });
}

// Identity regressions exercise the actual React controller and page. The owner
// may answer a command before creating its configuration, or another client may
// replace the latest configuration between the two GETs.
async function openModelsIdentityRoute(page: Page, origin: string, scenario: "key_failure" | "replacement", nextOperation: WorkspaceOwnerOperationDTO | "unavailable", gate?: { release: ReturnType<typeof deferred> }, finalConfiguration?: WorkspaceModelConfigurationDTO | "unavailable") {
  const reads: string[] = [];
  const prior: WorkspaceModelConfigurationDTO = { ...modelsAppliedConfiguration };
  const next: WorkspaceModelConfigurationDTO = { ...prior, version: "3", appliedVersion: "3", selections: [{ slot: "default", modelId: "model-2" }], operationId: "op-models-2" };
  const priorOperation: WorkspaceOwnerOperationDTO = { ...modelsNeedsAttentionOperation, status: "succeeded", stage: "succeeded" };
  const failedCommand: WorkspaceOwnerOperationDTO = { ...modelsNeedsAttentionOperation, operationId: "op-models-2", status: "needs_attention", stage: "key", observationResult: "unknown", errorCode: "DEPENDENCY_UNAVAILABLE" };
  let configurationReads = 0;
  let loggedOut = false;
  await page.route("**/api/v2/**", async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === "/api/v2/auth/logout" && gate) {
      loggedOut = true;
      return route.fulfill({ json: {} });
    }
    if (path === "/api/v2/auth/session") return route.fulfill({ status: loggedOut ? 401 : 200, json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", role: "owner", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
    if (path === "/api/v2/auth/passkeys") return route.fulfill({ json: { enabled: true, rpId: "localhost", userHandle: "b3BsLWFjdG9yOnVzZXItY3VzdG9tZXI", items: [] } });
    if (path === "/api/v2/auth/notification-email") return route.fulfill({ json: { email: "", verified: false, pendingEmail: "", mailerConfigured: true } });
    if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
    if (path === "/api/v2/workspaces/ws-models") return route.fulfill({ json: modelsWorkspaceFixture });
    if (path === "/api/v2/catalog/models") return route.fulfill({ json: modelsCatalogFixture });
    reads.push(`${request.method()} ${path}`);
    if (path === "/api/v2/workspaces/ws-models/models") {
      if (request.method() === "PUT") {
        assert.equal(scenario, "key_failure");
        assert.deepEqual(request.postDataJSON(), { expectedVersion: "2", selections: [{ slot: "default", modelId: "model-2" }] });
        assert.ok(request.headers()["idempotency-key"]);
        return route.fulfill({ status: 202, json: failedCommand });
      }
      configurationReads += 1;
      if (scenario === "replacement") {
        if (configurationReads === 1) return route.fulfill({ json: modelsPendingConfiguration });
        if (configurationReads === 2 && nextOperation !== "unavailable" && nextOperation.status === "succeeded") {
          return route.fulfill({ json: { ...next, appliedVersion: "2", status: "needs_attention" } });
        }
        if (configurationReads >= 3 && finalConfiguration) {
          return route.fulfill({ json: finalConfiguration === "unavailable" ? { unexpected: "unreadable_model_readback" } : finalConfiguration });
        }
        return route.fulfill({ json: next });
      }
      return route.fulfill({ json: prior });
    }
    if (path === "/api/v2/operations/workspace/op-models-1") return route.fulfill({ json: priorOperation });
    if (path === "/api/v2/operations/workspace/op-models-2") {
      if (scenario === "key_failure") return route.fulfill({ json: failedCommand });
      if (gate) {
        await gate.release.promise;
      }
      return route.fulfill({ json: nextOperation === "unavailable" ? { unexpected: "unreadable_operation_readback" } : nextOperation });
    }
    assert.fail(`unexpected identity request: ${request.method()} ${path}`);
  });
  await page.goto(`${origin}/console/workspaces/ws-models/models`, { waitUntil: gate ? "domcontentloaded" : "networkidle" });
  await page.locator(".workspace-models-body").waitFor({ state: "visible" });
  return { reads, configurationReads: () => configurationReads };
}

test("Workspace model identity keeps a prior applied configuration separate from a new key failure", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await loginCloudFixture(page, demo.origin);
    const models = await openModelsIdentityRoute(page, demo.origin, "key_failure", "unavailable");
    await page.locator(".workspace-models-slots .console-select").getByRole("button").click();
    await page.getByRole("option", { name: "Backup Model", exact: true }).click();
    const readback = page.waitForResponse((response) => response.request().method() === "GET" && new URL(response.url()).pathname === "/api/v2/workspaces/ws-models/models");
    await page.getByRole("button", { name: "保存模型配置", exact: true }).click();
    await readback;
    await page.waitForFunction(() => !document.querySelector('.workspace-models-panel button[aria-busy="true"]'));
    assert.equal(await page.getByText("模型配置已生效，收尾待处理", { exact: true }).count(), 0, "a key failure before configuration creation cannot be called an applied command's closeout");
    assert.equal(await page.getByText("模型配置已生效，原操作收尾中", { exact: true }).count(), 0);
    await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("本次模型配置更新未确认生效，请以原操作结果核实。", { exact: true }).count(), 1, "the failed new command must not disappear behind the prior applied configuration");
    assert.equal(await page.getByLabel("default", { exact: true }).inputValue(), "model-1");
    assert.ok(models.reads.includes("GET /api/v2/operations/workspace/op-models-2"), "the failed command must itself be read back");
    assert.equal(models.configurationReads(), 3);
    const originalRefresh = page.getByRole("button", { name: "刷新原操作", exact: true });
    await originalRefresh.waitFor({ state: "visible", timeout: 5_000 });
    await originalRefresh.click();
    await page.waitForFunction(() => !document.querySelector('.workspace-models-panel button[aria-busy="true"]'));
    assert.equal(models.reads.filter((entry) => entry === "PUT /api/v2/workspaces/ws-models/models").length, 1, "needs_attention must refresh the original accepted command without resubmitting");
    assert.equal(models.reads.filter((entry) => entry === "GET /api/v2/operations/workspace/op-models-2").length, 2, "the nonterminal command must remain the refresh target");
    await page.getByRole("button", { name: "刷新配置", exact: true }).click();
    await page.waitForFunction(() => !document.querySelector('.workspace-models-panel button[aria-busy="true"]'));
    assert.equal(models.reads.filter((entry) => entry === "GET /api/v2/operations/workspace/op-models-2").length, 3, "configuration refresh must retain the accepted command even without its configuration");
    await page.locator(".workspace-models-slots .console-select").getByRole("button").click();
    await page.getByRole("option", { name: "Backup Model", exact: true }).click();
    await page.getByRole("button", { name: "保存模型配置", exact: true }).click();
    await page.getByText("上次模型配置更新结果待确认，请先按原操作刷新。", { exact: true }).waitFor({ state: "visible" });
    assert.equal(models.reads.filter((entry) => entry === "PUT /api/v2/workspaces/ws-models/models").length, 1, "a known nonterminal operation must be recovered through GET even for the same draft");
    assertBrowserAuditClean(audit);
  } finally {
    await browser.close();
    await demo.close();
  }
});

for (const status of ["needs_attention", "running", "succeeded", "unavailable"] as const) {
  test(`Workspace model identity follows A then A operation then B configuration to B operation ${status}`, { timeout: 60_000 }, async () => {
    const demo = await startCloudConsoleDemo();
    const browser = await launchBrowser({ headless: true });
    try {
      const page = await browser.newPage({ viewport: viewports[0] });
      const audit = await installBrowserAudit(page, demo.origin);
      await loginCloudFixture(page, demo.origin);
      const nextOperation: WorkspaceOwnerOperationDTO | "unavailable" = status === "unavailable" ? status : { ...modelsNeedsAttentionOperation, operationId: "op-models-2", status };
      const models = await openModelsIdentityRoute(page, demo.origin, "replacement", nextOperation);
      assert.deepEqual(models.reads, [
        "GET /api/v2/workspaces/ws-models/models",
        "GET /api/v2/operations/workspace/op-models-1",
        "GET /api/v2/workspaces/ws-models/models",
        "GET /api/v2/operations/workspace/op-models-2",
        ...(["succeeded", "needs_attention"].includes(status) ? ["GET /api/v2/workspaces/ws-models/models"] : [])
      ], "each terminal or attention answer must re-read its business configuration before presenting a verdict");
      await modelStatusCell(page).getByText("已生效", { exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.getByLabel("default", { exact: true }).inputValue(), "model-2");
      assert.equal(await page.getByText("模型配置结果待确认", { exact: true }).count(), 0);
      if (status === "needs_attention" || status === "running") {
        await page.getByText(status === "running" ? "模型配置已生效，原操作收尾中" : "模型配置已生效，收尾待处理", { exact: true }).waitFor({ state: "visible" });
        await page.getByRole("button", { name: "刷新原操作", exact: true }).click();
        await page.waitForFunction(() => !document.querySelector('.workspace-models-panel button[aria-busy="true"]'));
        assert.equal(models.reads.filter((read) => read.endsWith("/op-models-1")).length, 1, "refresh must not return to operation A");
        assert.equal(models.reads.filter((read) => read.endsWith("/op-models-2")).length, 2);
      } else {
        assert.equal(await page.getByText("模型配置已生效，原操作收尾中", { exact: true }).count(), 0);
        assert.equal(await page.getByText("模型配置已生效，收尾待处理", { exact: true }).count(), 0);
        assert.equal(await page.getByText("原操作读回不可用", { exact: true }).count(), status === "unavailable" ? 1 : 0);
      }
      assertBrowserAuditClean(audit);
    } finally {
      await browser.close();
      await demo.close();
    }
  });
}


test("Workspace model identity rejects a late B operation after the session is logged out", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  const gate = { release: deferred() };
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    const audit = await installBrowserAudit(page, demo.origin);
    await loginCloudFixture(page, demo.origin);
    const [, models] = await Promise.all([
      page.waitForRequest((request) => request.method() === "GET" && new URL(request.url()).pathname === "/api/v2/operations/workspace/op-models-2"),
      openModelsIdentityRoute(page, demo.origin, "replacement", { ...modelsNeedsAttentionOperation, operationId: "op-models-2" }, gate)
    ]);
    await page.locator("header").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await page.waitForURL((url) => url.pathname === "/");
    const lateResponse = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/v2/operations/workspace/op-models-2");
    gate.release.resolve();
    await lateResponse;
    await page.getByRole("heading", { name: "让 One Person Lab 在云端持续运行", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.locator(".workspace-models-panel").count(), 0);
    assert.equal(await page.getByText("模型配置已生效，收尾待处理", { exact: true }).count(), 0);
    assert.equal(models.configurationReads(), 2, "a revoked session must not start another configuration read after the late operation");
    assertBrowserAuditClean(audit);
  } finally {
    gate.release.resolve();
    await browser.close();
    await demo.close();
  }
});

// The second operation's business read can fail or belong to a third command.
// Neither permits borrowing B's success to infer C's application/closeout.
for (const result of ["unavailable", "replacement", "applied_replacement"] as const) {
  test(`Workspace model identity preserves the final business read after B succeeds: ${result}`, { timeout: 60_000 }, async () => {
    const demo = await startCloudConsoleDemo();
    const browser = await launchBrowser({ headless: true });
    try {
      const page = await browser.newPage({ viewport: viewports[0] });
      const audit = await installBrowserAudit(page, demo.origin);
      await loginCloudFixture(page, demo.origin);
      const nextOperation: WorkspaceOwnerOperationDTO = { ...modelsNeedsAttentionOperation, operationId: "op-models-2", status: "succeeded" };
      const third: WorkspaceModelConfigurationDTO = { ...modelsPendingConfiguration, version: "4", appliedVersion: result === "applied_replacement" ? "4" : "3", status: result === "applied_replacement" ? "needs_attention" : "pending", operationId: "op-models-3" };
      const models = await openModelsIdentityRoute(page, demo.origin, "replacement", nextOperation, undefined, result === "unavailable" ? result : third);
      assert.equal(models.configurationReads(), 3, "B's terminal answer requires its own configuration readback");
      assert.equal(await page.getByText("模型配置未生效", { exact: true }).count(), 0);
      if (result === "unavailable") {
        await page.getByText("读取模型配置失败", { exact: true }).waitFor({ state: "visible" });
        await modelStatusCell(page).getByText("需要处理", { exact: true }).waitFor({ state: "visible" });
        assert.equal(await page.getByText("原操作读回不可用", { exact: true }).count(), 0, "the operation read succeeded; only the configuration failed");
      } else {
        await modelStatusCell(page).getByText(result === "applied_replacement" ? "已生效" : "等待应用", { exact: true }).waitFor({ state: "visible" });
        assert.equal(models.reads.some((read) => read.endsWith("/op-models-3")), false, "one refresh must not recursively chase every concurrent command");
        await page.route("**/api/v2/operations/workspace/op-models-3", async (route) => {
          models.reads.push("GET /api/v2/operations/workspace/op-models-3");
          await route.fulfill({ json: { ...modelsRunningOperation, operationId: "op-models-3" } });
        });
        await page.getByRole("button", { name: "刷新原操作", exact: true }).waitFor({ state: "visible", timeout: 5_000 });
        await page.getByRole("button", { name: "刷新原操作", exact: true }).click();
        await page.waitForFunction(() => !document.querySelector('.workspace-models-panel button[aria-busy="true"]'));
        assert.equal(models.reads.filter((read) => read.endsWith("/op-models-2")).length, 1, "the refresh must not return to B's succeeded operation");
        assert.equal(models.reads.filter((read) => read.endsWith("/op-models-3")).length, 1, "the next refresh must follow C's own operation");
      }
      await page.getByText(result === "applied_replacement" ? "模型配置已生效，原操作收尾中" : "模型配置结果待确认", { exact: true }).waitFor({ state: "visible" });
      assertBrowserAuditClean(audit);
    } finally {
      await browser.close();
      await demo.close();
    }
  });
}

test("Cloud Workspace transactions preserve exact money, roles, paging and navigation freshness", { timeout: 90_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  const heldPage = deferred();
  const releasePage = deferred();
  let role = "owner";
  let denied = false;
  let holdNext = false;
  let transactionReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    const workspace = (id: string) => ({ id, name: `Team ${id}`, capabilityVersionId: "cap-1", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", createdAt: "2026-10-01T00:00:00Z", updatedAt: "2026-10-01T00:00:00Z", version: "1" });
    const transaction = (id: string, workspaceId: string) => ({ id, workspaceId, kind: "refund", status: "unknown", amountUSDMicros: "9007199254740993", originalChargeOperationId: "original-charge-1", createdAt: "2026-10-01T00:00:00Z", updatedAt: "2026-10-02T00:00:00Z" });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      const path = url.pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "tenant-1", role, displayName: "Team member", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/workspaces") return route.fulfill({ json: { items: [workspace("ws-a"), workspace("ws-b")] } });
      if (path === "/api/v2/workspaces/ws-a" || path === "/api/v2/workspaces/ws-b") return route.fulfill({ json: workspace(path.endsWith("ws-a") ? "ws-a" : "ws-b") });
      if (path === "/api/v2/workspaces/ws-a/deletion" || path === "/api/v2/workspaces/ws-b/deletion") return route.fulfill({ json: null });
      if (path.endsWith("/transactions/trend")) {
        if (denied) return route.fulfill({ status: 403, json: { code: "FORBIDDEN", message: "denied" } });
        const workspaceId = path.includes("ws-b") ? "ws-b" : "ws-a";
        const start = Date.parse("2026-10-03T00:00:00Z");
        return route.fulfill({ json: { workspaceId, periodStart: "2026-10-03T00:00:00Z", periodEnd: "2026-10-16T12:00:00Z", days: Array.from({ length: 14 }, (_, index) => ({ date: new Date(start + index * 86400000).toISOString().slice(0, 10), confirmedChargeUSDMicros: workspaceId === "ws-a" && index === 12 ? "9007199254740992" : "0", confirmedRefundUSDMicros: "0" })), unknownChargeUSDMicros: "7", unknownRefundUSDMicros: "3", requestedChargeUSDMicros: "11", requestedRefundUSDMicros: "2" } });
      }
      if (path.endsWith("/transactions")) {
        transactionReads += 1;
        assert.equal(route.request().method(), "GET");
        assert.equal(url.searchParams.get("limit"), "25");
        if (denied) return route.fulfill({ status: 403, json: { code: "FORBIDDEN", message: "denied" } });
        if (path.includes("ws-b")) return route.fulfill({ json: { items: [] } });
        if (url.searchParams.get("cursor")) {
          assert.equal(url.searchParams.get("cursor"), "page-two");
          if (holdNext) { heldPage.resolve(); await releasePage.promise; }
          return route.fulfill({ json: { items: [transaction("stale-refund", "ws-a")] } }).catch(() => undefined);
        }
        return route.fulfill({ json: { items: [transaction("first-refund", "ws-a")], nextCursor: "page-two" } });
      }
      return route.fulfill({ status: 503, json: { code: "DEPENDENCY_UNAVAILABLE", message: "not part of this fixture" } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-a`, { waitUntil: "domcontentloaded" });
    await page.getByRole("radio", { name: "订阅与费用", exact: true }).click();
    const panel = page.getByRole("region", { name: "工作空间交易记录" });
    await panel.getByText("$9,007,199,254.740993", { exact: true }).waitFor();
    await panel.getByText("结果未确认", { exact: true }).waitFor();
    const trend = page.getByRole("region", { name: "最近14天结算趋势" });
    await trend.locator(".workspace-trend-summary").getByText("$9,007,199,254.740992", { exact: true }).waitFor();
    assert.equal(await trend.locator("details.workspace-trend-details").evaluate((el: HTMLDetailsElement) => el.open), false);
    await trend.getByText("待核实：扣款 $0.000007 · 退款 $0.000003", { exact: true }).waitFor();
    await panel.getByText("查看交易详情", { exact: true }).click();
    await panel.getByText("original-charge-1", { exact: true }).waitFor();
    await panel.getByRole("button", { name: "下一页交易" }).click();
    await panel.getByRole("button", { name: "返回第一页" }).waitFor();
    await panel.getByText("查看交易详情", { exact: true }).click();
    await panel.getByText("stale-refund", { exact: true }).waitFor();
    await panel.getByRole("button", { name: "返回第一页" }).click();
    await panel.getByRole("button", { name: "下一页交易" }).waitFor();
    holdNext = true;
    await panel.getByRole("button", { name: "下一页交易" }).click();
    await heldPage.promise;
    await page.evaluate(() => { history.pushState({}, "", "/console/workspaces/ws-b?tab=billing"); window.dispatchEvent(new PopStateEvent("popstate")); });
    await page.getByRole("heading", { name: "Team ws-b", exact: true }).waitFor();
    await panel.getByText("暂无交易记录。", { exact: true }).waitFor();
    releasePage.resolve();
    assert.equal(await panel.getByText("$9,007,199,254.740993", { exact: true }).count(), 0);
    denied = true;
    await panel.getByRole("button", { name: "刷新交易" }).click();
    await panel.getByText("当前账号无权查看团队交易。", { exact: true }).waitFor();
    await trend.getByText("当前账号无权查看团队结算趋势。", { exact: true }).waitFor();
    assert.equal(await panel.getByRole("table").count(), 0);
    role = "member";
    const beforeMember = transactionReads;
    await page.reload({ waitUntil: "networkidle" });
    await panel.getByText("团队交易仅向本团队管理员和所有者开放。", { exact: true }).waitFor();
    assert.equal(transactionReads, beforeMember, "member UI must not request team financial records");
    role = "admin";
    denied = false;
    await page.reload({ waitUntil: "networkidle" });
    await panel.getByText("暂无交易记录。", { exact: true }).waitFor();
    assert.ok(transactionReads > beforeMember, "admin must read the owner route");
  } finally {
    releasePage.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Cloud team financial receipts show original amounts and reject late navigation results", { timeout: 90_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  const held = deferred();
  const release = deferred();
  let hold = false;
  try {
    const page = await browser.newPage();
    const workspace = (id: string) => ({ id, name: `Team ${id}`, capabilityVersionId: "cap-1", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", createdAt: "2026-10-01T00:00:00Z", updatedAt: "2026-10-01T00:00:00Z", version: "1" });
    const transaction = { id: "charge-1", workspaceId: "ws-a", kind: "charge", status: "confirmed", amountUSDMicros: "9007199254740993", receiptId: "receipt-1", createdAt: "2026-10-01T00:00:00Z", updatedAt: "2026-10-02T00:00:00Z" };
    await page.route("**/api/v2/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "tenant-1", role: "admin", displayName: "Team admin", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/workspaces") return route.fulfill({ json: { items: [workspace("ws-a"), workspace("ws-b")] } });
      if (path === "/api/v2/workspaces/ws-a" || path === "/api/v2/workspaces/ws-b") return route.fulfill({ json: workspace(path.endsWith("ws-a") ? "ws-a" : "ws-b") });
      if (path === "/api/v2/workspaces/ws-a/deletion" || path === "/api/v2/workspaces/ws-b/deletion") return route.fulfill({ json: null });
      if (path.endsWith("/transactions")) return route.fulfill({ json: { items: path.includes("ws-a") ? [transaction] : [] } });
      if (path === "/api/v2/workspaces/ws-a/financial-receipts/receipt-1") {
        assert.equal(route.request().method(), "GET");
        if (hold) { held.resolve(); await release.promise; }
        return route.fulfill({ json: { workspaceId: "ws-a", receipt: { id: "receipt-1", kind: "wallet_action", owner: "workspace", outcome: "confirmed", createdAt: "2026-10-02T00:00:00Z", evidenceSummary: "Original monetary receipt" }, walletOperation: transaction, quote: { id: "quote-original", totalUSDMicros: transaction.amountUSDMicros, lineItems: [{ kind: "compute", amountUSDMicros: transaction.amountUSDMicros }] }, evidenceDigest: `sha256:${"a".repeat(64)}` } }).catch(() => undefined);
      }
      return route.fulfill({ status: 503, json: { code: "DEPENDENCY_UNAVAILABLE", message: "not part of this fixture" } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-a`, { waitUntil: "domcontentloaded" });
    await page.getByRole("radio", { name: "订阅与费用", exact: true }).click();
    const panel = page.getByRole("region", { name: "工作空间交易记录" });
    await panel.getByText("查看交易详情", { exact: true }).click();
    await panel.getByRole("button", { name: "读取原始财务收据" }).click();
    const receipt = panel.getByRole("region", { name: "原始财务收据" });
    await receipt.getByText("quote-original", { exact: true }).waitFor();
    await receipt.getByText("$9,007,199,254.740993", { exact: true }).waitFor();
    await receipt.getByText("Original monetary receipt", { exact: true }).waitFor();
    hold = true;
    await page.reload({ waitUntil: "domcontentloaded" });
    await panel.getByText("查看交易详情", { exact: true }).click();
    await panel.getByRole("button", { name: "读取原始财务收据" }).click();
    await held.promise;
    await page.evaluate(() => { history.pushState({}, "", "/console/workspaces/ws-b?tab=billing"); window.dispatchEvent(new PopStateEvent("popstate")); });
    await panel.getByText("暂无交易记录。", { exact: true }).waitFor();
    release.resolve();
    assert.equal(await panel.getByText("quote-original", { exact: true }).count(), 0);
    assert.equal(await panel.getByRole("region", { name: "原始财务收据" }).count(), 0);
  } finally {
    release.resolve();
    await browser.close();
    await demo.close();
  }
});

test("cancelled or failed recovered launch operation lets customer reconfigure a new workspace", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    await page.route("**/api/v2/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/capability-versions") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/catalog/runtime-versions") return route.fulfill({ json: { items: [{ id: "runtime-1", name: "Default App", versionLabel: "1.0.3", artifactDigest: "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", status: "approved", defaultForNewBuilds: true }] } });
      if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: [{ id: "compute-air", name: "air-2c4g-30g", vcpus: 2, memoryMiB: 4096, availability: "available", billingMode: "serverless_ceiling", workspaceOffers: [{ storagePlanId: "storage-air", storageName: "air-cbs-30gi", storageCapacityGiB: 30, pricePolicyVersionId: "price-air", monthlyUSDMicros: "60000000", dailyUSDMicros: "2000000", allowedPeriodDays: [7, 30] }] } satisfies ComputePlanDTO] } });
      if (path === "/api/v2/catalog/models") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/tenant/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "100000000", currency: "USD", fetchedAt: "2026-10-01T00:00:00Z" } });
      if (path === "/api/v2/quotes/quote-cancelled") return route.fulfill({ json: { id: "quote-cancelled", purpose: "deploy", status: "accepted", totalUSDMicros: "52580000", expiresAt: "2099-01-01T00:00:00Z", modelSelections: [], lineItems: [] } });
      if (path === "/api/v2/operations/workspace/op-cancelled") return route.fulfill({ json: { operationId: "op-cancelled", owner: "workspace", kind: "create_workspace", resourceId: "ws-cancelled", status: "cancelled", stage: "cancellation_guard", requestId: "req", createdAt: "2026-10-01T00:00:00Z", updatedAt: "2026-10-01T00:01:00Z", pollAfterSeconds: 5 } });
      return route.fulfill({ status: 404, json: { error: "unexpected_v2_route" } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/overview`, { waitUntil: "domcontentloaded" });
    await page.evaluate(() => {
      sessionStorage.setItem("opl-cloud:agent-workspace-operation", JSON.stringify({
        actorId: "user-customer",
        quoteId: "quote-cancelled",
        input: { name: "cancelled-ws", quoteId: "quote-cancelled", renewalMode: "manual" },
        idempotencyKey: "idem-cancelled",
        operationId: "op-cancelled"
      }));
    });
    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "networkidle" });
    await page.getByRole("heading", { name: "工作空间开通已取消", exact: true }).waitFor({ state: "visible" });
    await page.getByRole("button", { name: "重新配置工作空间", exact: true }).click();
    await page.getByLabel("工作空间名称").waitFor({ state: "visible" });
    assert.equal(await page.evaluate(() => sessionStorage.getItem("opl-cloud:agent-workspace-operation")), null);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("serverless Step 2 translates terms, shows region, normalizes delivery state, and 422 clears launch recovery", { timeout: 60_000 }, async () => {
  const demo = await startCloudConsoleDemo();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: viewports[0] });
    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const path = new URL(request.url()).pathname;
      if (path === "/api/v2/auth/session") return route.fulfill({ json: { actorId: "user-customer", tenantId: "acct-1", displayName: "Customer", permissions: [], csrfToken: "fixture-csrf", expiresAt: "2099-01-01T00:00:00Z" } });
      if (path === "/api/v2/runtime/features") return route.fulfill({ json: { features: {}, entries: [] } });
      if (path === "/api/v2/capability-versions") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/catalog/runtime-versions") return route.fulfill({ json: { items: [{ id: "runtime-1", name: "Default App", versionLabel: "1.0.3", artifactDigest: `sha256:${"c".repeat(64)}`, status: "approved", defaultForNewBuilds: true }] } });
      if (path === "/api/v2/catalog/compute-plans") return route.fulfill({ json: { items: [{ id: "compute-air", name: "air-2c4g-30g", region: "na-siliconvalley", vcpus: 2, memoryMiB: 4096, availability: "available", billingMode: "serverless_ceiling", workspaceOffers: [{ storagePlanId: "storage-air", storageName: "air-cbs-30gi", storageCapacityGiB: 30, pricePolicyVersionId: "price-air", monthlyUSDMicros: "60000000", dailyUSDMicros: "2000000", allowedPeriodDays: [7, 30] }] } satisfies ComputePlanDTO] } });
      if (path === "/api/v2/catalog/storage-plans") return route.fulfill({ json: { items: [{ id: "storage-air", name: "air-cbs-30gi", capacityGiB: 30, availability: "available" }] } });
      if (path === "/api/v2/catalog/models") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/tenant/wallet" || path === "/api/v2/wallet") return route.fulfill({ json: { source: "gateway", status: "available", balanceUSDMicros: "200000000", currency: "USD", fetchedAt: "2026-10-01T00:00:00Z" } });
      if (path === "/api/v2/quotes" && request.method() === "POST") {
        const quoteReq = request.postDataJSON() as WorkspaceQuoteRequestDTO;
        return route.fulfill({
          status: 201,
          json: {
            id: "quote-serverless-1", purpose: "deploy", runtimeVersionId: "runtime-1",
            computePlanId: "compute-air", storagePlanId: "storage-air", modelSelections: [],
            periodMonths: quoteReq.periodMonths, periodDays: quoteReq.periodDays ?? 30, dailyUSDMicros: "2000000",
            periodStart: "2026-12-10T00:00:00Z", periodEnd: "2027-01-09T00:00:00Z",
            pricePolicyVersionId: "price-air", refundPolicyVersionId: "refund-1", retentionPolicyVersionId: "retention-1",
            refundTerms: "30天封顶按整天结算", retentionTerms: "data destroyed after confirmed deletion",
            expectedInterruption: "none_before_execution",
            lineItems: [{ kind: "compute", description: "compute ceiling period", quantity: 1, amountUSDMicros: "60000000" }],
            totalUSDMicros: "60000000", status: "offered", expiresAt: "2099-01-01T00:00:00Z",
            createdAt: "2026-12-10T00:00:00Z", runtimeReadbackRequirement: "required"
          }
        });
      }
      if (path === "/api/v2/workspaces" && request.method() === "GET") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/workspaces" && request.method() === "POST") {
        return route.fulfill({ status: 422, json: { code: "INVALID_ARGUMENT", message: "invalid workspace request" } });
      }
      if (path === "/api/v2/workspaces/ws-delivery") {
        return route.fulfill({ json: { id: "ws-delivery", name: "Delivery Check", region: "na-siliconvalley", computePlanId: "compute-air", storagePlanId: "storage-air", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", createdAt: "2026-12-10T00:00:00Z", updatedAt: "2026-12-10T00:00:00Z", version: "1" } });
      }
      if (path === "/api/v2/workspaces/ws-delivery/deletion") return route.fulfill({ json: null });
      if (path === "/api/v2/workspaces/ws-delivery/subscription") return route.fulfill({ status: 404, json: { error: "not_found" } });
      if (path === "/api/v2/workspaces/ws-delivery/transactions") return route.fulfill({ json: { items: [] } });
      if (path === "/api/v2/delivery/ws-delivery") {
        return route.fulfill({
          json: {
            workspaceId: "ws-delivery",
            workspace: { owner: "workspace", state: "WORKSPACE_STATUS_ENUM_ACTIVE", details: {} },
            serve: { owner: "serve", state: "DEPLOYMENT_STATUS_ENUM_ACTIVE", details: { runtimeVersionId: "rv-103", accessUrl: "https://app.example.test" } },
            capabilityVersion: { owner: "capability", state: "not_applicable", details: { reason: "default_app" } },
            build: { owner: "build", state: "not_applicable", details: { reason: "default_app" } }
          }
        });
      }
      return route.fulfill({ status: 404, json: { error: "unexpected_v2_route", path } });
    });
    await loginCloudFixture(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "domcontentloaded" });
    await page.getByLabel("工作空间名称").fill("Serverless Polish Check");
    assert.equal(await launchSummaryFact(page, "部署地域").innerText(), "na-siliconvalley");
    await waitForLaunchQuoteButton(page, true);
    await page.getByRole("button", { name: "查看报价", exact: true }).click();
    await page.getByRole("heading", { name: "确认订单", exact: true }).waitFor();
    const confirm = page.locator(".launch-confirm-list");
    assert.equal(await confirm.locator("div").filter({ hasText: "部署地域" }).locator("dd").innerText(), "na-siliconvalley");
    await page.locator(".workspace-launch-terms").getByText("确认删除后销毁工作空间数据。", { exact: true }).waitFor();
    await page.locator(".workspace-launch-terms").getByText("当前未触发变更中断，可执行开通。", { exact: true }).waitFor();
    assert.equal(await launchSummaryFact(page, "计算封顶周期费用").innerText(), "$60.00");
    await page.getByRole("checkbox", { name: /我确认以上配置/ }).check();
    await page.getByRole("button", { name: "确认并开通工作空间", exact: true }).click();
    await page.getByRole("status").filter({ hasText: "invalid workspace request" }).waitFor();
    assert.equal(await page.evaluate(() => sessionStorage.getItem("opl-cloud:agent-workspace-operation")), null);
    assert.equal(await page.getByText("正在核对原开通请求", { exact: true }).count(), 0);
    await page.getByRole("button", { name: "返回修改", exact: true }).click();
    await page.getByLabel("工作空间名称").waitFor({ state: "visible" });

    await page.goto(`${demo.origin}/console/workspaces/ws-delivery`, { waitUntil: "domcontentloaded" });
    await page.locator(".workspace-technical-details > summary").click();
    const delivery = page.locator("[data-agent-delivery]");
    await delivery.getByText("运行中").first().waitFor();
    await delivery.getByText("默认应用内置（无需独立配置）").first().waitFor();
    await delivery.getByText(/运行版本：rv-103/).waitFor();
  } finally {
    await browser.close();
    await demo.close();
  }
});
