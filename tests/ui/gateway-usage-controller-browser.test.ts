import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";

import type { Page, Response, Route } from "playwright";

import type {
  GatewayKeyPageDTO,
  GatewayKeySummaryDTO,
  GatewayKeyUsagePageDTO,
  GatewayUsagePeriod,
  GatewayUsageSummaryDTO,
  SourceEnvelope,
  SourceValueStatus
} from "../../apps/console-ui/src/api/dtos.ts";
import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

function source<T>(data: T, status: SourceValueStatus = "available"): SourceEnvelope<T> {
  return {
    source: "sub2api",
    status,
    available: true,
    fetchedAt: "2026-08-26T00:00:00Z",
    data
  };
}

const key: GatewayKeySummaryDTO = {
  id: "9",
  name: "Browser Test Key",
  groupId: null,
  status: "active",
  ipWhitelist: [],
  ipBlacklist: [],
  quotaUsdMicros: 1_000_000,
  quotaUsedUsdMicros: 34_000,
  rateLimit5hUsdMicros: 0,
  rateLimit1dUsdMicros: 0,
  rateLimit7dUsdMicros: 0,
  usage5hUsdMicros: 0,
  usage1dUsdMicros: 34_000,
  usage7dUsdMicros: 34_000,
  currentConcurrency: 0,
  lastUsedAt: "2026-08-26T00:00:00Z",
  lastUsedIp: null,
  expiresAt: null,
  createdAt: "2026-08-20T00:00:00Z",
  updatedAt: "2026-08-26T00:00:00Z",
  kind: "general",
  manageable: true,
  deletable: true
};

const secondKey: GatewayKeySummaryDTO = {
  ...key,
  id: "10",
  name: "Second Browser Test Key"
};

const twentyFirstKey: GatewayKeySummaryDTO = {
  ...key,
  id: "29",
  name: "Twenty First Browser Test Key",
  kind: "workspace"
};

const firstTwentyKeys: GatewayKeySummaryDTO[] = Array.from({ length: 20 }, (_, index) => ({
  ...key,
  id: String(index + 1),
  name: `Browser Test Key ${String(index + 1).padStart(2, "0")}`
}));

const populatedKeys: GatewayKeyPageDTO = {
  items: [key],
  total: 1,
  page: 1,
  pageSize: 20,
  pages: 1
};

const multipleKeys: GatewayKeyPageDTO = {
  ...populatedKeys,
  items: [key, secondKey],
  total: 2
};

const emptyKeys: GatewayKeyPageDTO = {
  items: [],
  total: 0,
  page: 1,
  pageSize: 20,
  pages: 0
};

function usagePage(
  period: GatewayUsagePeriod,
  selectedKey: GatewayKeySummaryDTO = key,
  requestId = `request-${period}`
): GatewayKeyUsagePageDTO {
  return {
    items: [{
      apiKeyId: selectedKey.id,
      requestId,
      createdAt: "2026-08-26T00:00:00Z",
      model: `model-${period}`,
      inboundEndpoint: "/v1/responses",
      requestType: "sync",
      inputTokens: 10,
      outputTokens: 2,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      actualCostUsdMicros: 1_000,
      durationMs: 100,
      firstTokenMs: 20
    }],
    total: 1,
    page: 1,
    pageSize: 20,
    pages: 1
  };
}

function usageSummary(totalRequests: number): GatewayUsageSummaryDTO {
  return {
    totalRequests,
    totalInputTokens: totalRequests * 10,
    totalOutputTokens: totalRequests * 2,
    totalTokens: totalRequests * 12,
    totalActualCostUsdMicros: totalRequests * 1_000
  };
}

function requestedPeriod(route: Route): GatewayUsagePeriod {
  const period = new URL(route.request().url()).searchParams.get("period");
  assert.ok(period === "today" || period === "week" || period === "month");
  return period;
}

// The Gateway owner answers in its own wire spelling: money and counters are
// decimal strings, the page total is a string, and the usage item omits the
// timings the owner does not publish. The Console projects that answer, so the
// fixture has to answer in the owner's spelling.
function wireKey(value: GatewayKeySummaryDTO) {
  return {
    id: value.id, name: value.name, groupId: value.groupId ?? undefined, status: value.status, kind: value.kind,
    manageable: value.manageable, deletable: value.deletable,
    ipWhitelist: value.ipWhitelist, ipBlacklist: value.ipBlacklist,
    quotaUSDMicros: String(value.quotaUsdMicros), quotaUsedUSDMicros: String(value.quotaUsedUsdMicros),
    rateLimit5hUSDMicros: String(value.rateLimit5hUsdMicros), rateLimit1dUSDMicros: String(value.rateLimit1dUsdMicros),
    rateLimit7dUSDMicros: String(value.rateLimit7dUsdMicros),
    usage5hUSDMicros: String(value.usage5hUsdMicros), usage1dUSDMicros: String(value.usage1dUsdMicros),
    usage7dUSDMicros: String(value.usage7dUsdMicros), currentConcurrency: value.currentConcurrency,
    lastUsedAt: value.lastUsedAt ?? undefined, lastUsedIp: value.lastUsedIp ?? undefined,
    expiresAt: value.expiresAt ?? undefined, createdAt: value.createdAt ?? undefined, updatedAt: value.updatedAt ?? undefined
  };
}

function wireKeyPage(value: GatewayKeyPageDTO) {
  return {
    items: value.items.map(wireKey), total: String(value.total),
    page: value.page, pageSize: value.pageSize, pages: value.pages
  };
}

function wireUsagePage(value: GatewayKeyUsagePageDTO) {
  return {
    items: value.items.map((item) => ({
      apiKeyId: item.apiKeyId, requestId: item.requestId, createdAt: item.createdAt, model: item.model,
      inboundEndpoint: item.inboundEndpoint, requestType: item.requestType,
      inputTokens: String(item.inputTokens), outputTokens: String(item.outputTokens),
      cacheCreationTokens: String(item.cacheCreationTokens), cacheReadTokens: String(item.cacheReadTokens),
      actualCostUSDMicros: String(item.actualCostUsdMicros)
    })),
    total: String(value.total), page: value.page, pageSize: value.pageSize, pages: value.pages
  };
}

function wireUsageSummary(value: GatewayUsageSummaryDTO) {
  return {
    totalRequests: String(value.totalRequests), totalInputTokens: String(value.totalInputTokens),
    totalOutputTokens: String(value.totalOutputTokens), totalTokens: String(value.totalTokens),
    totalActualCostUSDMicros: String(value.totalActualCostUsdMicros)
  };
}

// ownerWire picks the owner's wire answer for the requested owner route. The
// Console reads one owner per route, so the route decides the spelling.
function ownerWire(pathname: string, envelope: SourceEnvelope<never>): unknown {
  const data = envelope.data as unknown as Record<string, unknown>;
  if (pathname.endsWith("/usage-summary")) return wireUsageSummary(data as unknown as GatewayUsageSummaryDTO);
  if (pathname.endsWith("/usage")) return wireUsagePage(data as unknown as GatewayKeyUsagePageDTO);
  if (/^\/api\/v2\/gateway\/keys$/.test(pathname)) return wireKeyPage(data as unknown as GatewayKeyPageDTO);
  if (/^\/api\/v2\/gateway\/keys\/[^/]+$/.test(pathname)) return wireKey(data as unknown as GatewayKeySummaryDTO);
  return data;
}

async function fulfill<T>(route: Route, envelope: SourceEnvelope<T>) {
  const pathname = new URL(route.request().url()).pathname;
  await route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(ownerWire(pathname, envelope as unknown as SourceEnvelope<never>))
  });
}

async function loginAndOpenUsage(page: Page, origin: string, search = "") {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
  await page.goto(`${origin}/console/api/usage${search}`, { waitUntil: "domcontentloaded" });
  await page.getByRole("heading", { name: "调用明细", exact: true }).waitFor({ state: "visible" });
}

async function routePopulatedKeys(page: Page) {
  await page.route("**/api/v2/gateway/keys?page=1&pageSize=20", (route) => fulfill(route, source(populatedKeys)));
}

async function routeAllUsage(page: Page, handler: (route: Route) => Promise<void> | void) {
  await page.route("**/api/v2/gateway/usage*", handler);
  await page.route("**/api/v2/gateway/keys/*/usage*", handler);
}

function waitForUsageResponse(page: Page, keyId: string, period: GatewayUsagePeriod, summary: boolean) {
  return page.waitForResponse((response) => {
    const url = new URL(response.url());
    const suffix = summary ? "/usage-summary" : "/usage";
    if (!keyId) {
      return url.pathname === `/api/v2/gateway${suffix}` && url.searchParams.get("period") === period;
    }
    return url.pathname.endsWith(`/keys/${keyId}${suffix}`) && url.searchParams.get("period") === period;
  });
}

async function waitForResponsesToSettle(page: Page, responses: Promise<Response>[]) {
  const completed = await Promise.all(responses);
  await Promise.all(completed.map((response) => response.finished()));
  await page.evaluate(() => new Promise<void>((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  }));
}

function requestEntry(page: Page, requestId: string) {
  return page.locator(".request-table-desktop .usage-request-entry").filter({ hasText: requestId });
}

interface GatewayUsageProjectionProbe {
  requestIds: string[];
  selectedKeyId: string;
  summaryRequests: number | null;
}

async function readGatewayUsageProjection(page: Page): Promise<GatewayUsageProjectionProbe> {
  return page.locator("main").evaluate((root) => {
    type Fiber = {
      return?: Fiber | null;
      memoizedProps?: unknown;
    };
    const fiberName = Object.keys(root).find((name) => name.startsWith("__reactFiber$"));
    if (!fiberName) throw new Error("console_probe_react_fiber_missing");
    let fiber = (root as unknown as Record<string, unknown>)[fiberName] as Fiber | undefined;
    let controller: unknown;
    while (fiber) {
      const props = fiber.memoizedProps;
      if (props && typeof props === "object" && "controller" in props) {
        controller = (props as { controller?: unknown }).controller;
        break;
      }
      fiber = fiber.return || undefined;
    }
    if (!controller || typeof controller !== "object") throw new Error("console_probe_controller_invalid");
    const gatewayUsage = (controller as { gatewayUsage?: unknown }).gatewayUsage;
    if (!gatewayUsage || typeof gatewayUsage !== "object") throw new Error("console_probe_gateway_usage_invalid");
    const usage = gatewayUsage as {
      selectedKeyId?: unknown;
      summary?: { value?: SourceEnvelope<GatewayUsageSummaryDTO> | null };
      usage?: { value?: SourceEnvelope<GatewayKeyUsagePageDTO> | null };
    };
    return {
      requestIds: usage.usage?.value?.available ? usage.usage.value.data.items.map((item) => item.requestId) : [],
      selectedKeyId: typeof usage.selectedKeyId === "string" ? usage.selectedKeyId : "",
      summaryRequests: usage.summary?.value?.available ? usage.summary.value.data.totalRequests : null
    };
  });
}

test("Gateway usage rejects a late week result after today commits", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const releaseWeek = deferred<void>();
  const weekRequestsHeld = deferred<void>();
  let heldWeekRequests = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      const period = requestedPeriod(route);
      const isSummary = url.pathname.endsWith("/usage-summary");
      if (period === "week") {
        heldWeekRequests += 1;
        if (heldWeekRequests === 2) weekRequestsHeld.resolve();
        await releaseWeek.promise;
      }
      await fulfill(route, isSummary
        ? source(usageSummary(period === "today" ? 7 : period === "week" ? 70 : 30))
        : source(usagePage(period)));
    });

    await loginAndOpenUsage(page, demo.origin);
    await requestEntry(page, "request-month").waitFor({ state: "visible" });

    await page.getByRole("radio", { name: "本周", exact: true }).click();
    await weekRequestsHeld.promise;
    assert.equal(await requestEntry(page, "request-month").count(), 0);
    assert.equal(await page.locator(".usage-summary-strip").count(), 0);
    assert.equal(await page.locator(".gateway-usage-results .source-loading").count(), 2);
    await page.getByRole("radio", { name: "今日", exact: true }).click();

    await requestEntry(page, "request-today").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("7", { exact: true }).waitFor({ state: "visible" });

    const lateWeekUsage = waitForUsageResponse(page, "", "week", false);
    const lateWeekSummary = waitForUsageResponse(page, "", "week", true);
    releaseWeek.resolve();
    await waitForResponsesToSettle(page, [lateWeekUsage, lateWeekSummary]);
    assert.equal(await requestEntry(page, "request-today").count(), 1);
    assert.equal(await requestEntry(page, "request-week").count(), 0);
    assert.equal(await page.locator(".usage-summary-strip").getByText("7", { exact: true }).count(), 1);
    assert.equal(await page.locator(".usage-summary-strip").getByText("70", { exact: true }).count(), 0);
  } finally {
    releaseWeek.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage rejects late results for a previously selected key", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const releaseFirstKey = deferred<void>();
  const firstKeyRequestsHeld = deferred<void>();
  let heldRequests = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/gateway/keys?page=1&pageSize=20", (route) => fulfill(route, source(multipleKeys)));
    await page.route(`**/api/v2/gateway/keys/${key.id}`, (route) => fulfill(route, source(key)));
    await page.route("**/api/v2/gateway/keys/*/usage*", async (route) => {
      const url = new URL(route.request().url());
      const period = requestedPeriod(route);
      const keyId = url.pathname.split("/")[5];
      const isSummary = url.pathname.endsWith("/usage-summary");
      if (keyId === key.id && period === "week") {
        heldRequests += 1;
        if (heldRequests === 2) firstKeyRequestsHeld.resolve();
        await releaseFirstKey.promise;
      }
      const selectedKey = keyId === secondKey.id ? secondKey : key;
      await fulfill(route, isSummary
        ? source(usageSummary(selectedKey === secondKey ? 22 : 9))
        : source(usagePage(period, selectedKey, `${selectedKey.id}-${period}`)));
    });

    await loginAndOpenUsage(page, demo.origin, `?keyId=${key.id}`);
    await requestEntry(page, "9-month").waitFor({ state: "visible" });
    await page.getByRole("radio", { name: "本周", exact: true }).click();
    await firstKeyRequestsHeld.promise;

    await page.getByRole("button", { name: "筛选 API 密钥", exact: true }).click();
    await page.getByRole("dialog", { name: "筛选 API 密钥" }).getByRole("button", { name: new RegExp(secondKey.name) }).click();
    await requestEntry(page, "10-week").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("22", { exact: true }).waitFor({ state: "visible" });

    const lateUsage = waitForUsageResponse(page, key.id, "week", false);
    const lateSummary = waitForUsageResponse(page, key.id, "week", true);
    releaseFirstKey.resolve();
    await waitForResponsesToSettle(page, [lateUsage, lateSummary]);
    assert.equal(await requestEntry(page, "10-week").count(), 1);
    assert.equal(await requestEntry(page, "9-week").count(), 0);
    assert.equal(await page.locator(".usage-summary-strip").getByText("22", { exact: true }).count(), 1);
  } finally {
    releaseFirstKey.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage rejects a response from an earlier route activation", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const releaseFirstVisit = deferred<void>();
  const firstVisitRequestsHeld = deferred<void>();
  let weekRequests = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await page.route(`**/api/v2/gateway/keys/${key.id}`, (route) => fulfill(route, source(key)));
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      const period = requestedPeriod(route);
      const isSummary = url.pathname.endsWith("/usage-summary");
      let oldVisit = false;
      if (period === "week") {
        weekRequests += 1;
        oldVisit = weekRequests <= 2;
        if (weekRequests === 2) firstVisitRequestsHeld.resolve();
        if (oldVisit) await releaseFirstVisit.promise;
      }
      await fulfill(route, isSummary
        ? source(usageSummary(oldVisit ? 70 : period === "week" ? 77 : 30))
        : source(usagePage(period, key, oldVisit ? "old-route-week" : period === "week" ? "new-route-week" : "request-month")));
    });

    await loginAndOpenUsage(page, demo.origin);
    await requestEntry(page, "request-month").waitFor({ state: "visible" });
    await page.getByRole("radio", { name: "本周", exact: true }).click();
    await firstVisitRequestsHeld.promise;
    await page.getByRole("navigation", { name: "API 服务导航" }).getByRole("link", { name: "概览与接入", exact: true }).click();
    await page.waitForURL(/\/console\/api$/);
    await page.getByRole("navigation", { name: "API 服务导航" }).getByRole("link", { name: "调用明细", exact: true }).click();
    await page.waitForURL(/\/console\/api\/usage$/);
    await requestEntry(page, "new-route-week").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("77", { exact: true }).waitFor({ state: "visible" });

    const lateUsage = waitForUsageResponse(page, "", "week", false);
    const lateSummary = waitForUsageResponse(page, "", "week", true);
    releaseFirstVisit.resolve();
    await waitForResponsesToSettle(page, [lateUsage, lateSummary]);
    assert.equal(await requestEntry(page, "new-route-week").count(), 1);
    assert.equal(await requestEntry(page, "old-route-week").count(), 0);
    assert.equal(await page.locator(".usage-summary-strip").getByText("77", { exact: true }).count(), 1);
  } finally {
    releaseFirstVisit.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage rejects late results after a Session reset", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const refreshHeld = deferred<void>();
  const releaseRefresh = deferred<void>();
  const refreshSettled = deferred<void>();
  const logoutHeld = deferred<void>();
  const releaseLogout = deferred<void>();
  let holdRefresh = false;
  let heldReads = 0;
  let settledReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await page.route(`**/api/v2/gateway/keys/${key.id}`, (route) => fulfill(route, source(key)));
    await routeAllUsage(page, async (route) => {
      const isSummary = new URL(route.request().url()).pathname.endsWith("/usage-summary");
      if (holdRefresh) {
        heldReads += 1;
        if (heldReads === 2) refreshHeld.resolve();
        await releaseRefresh.promise;
        await fulfill(route, isSummary
          ? source(usageSummary(999))
          : source(usagePage("month", key, "request-session-late")));
        settledReads += 1;
        if (settledReads === 2) refreshSettled.resolve();
        return;
      }
      await fulfill(route, isSummary ? source(usageSummary(30)) : source(usagePage("month")));
    });
    await page.route("**/api/v2/auth/logout", async (route) => {
      logoutHeld.resolve();
      await releaseLogout.promise;
      await route.fulfill({
        status: 503,
        contentType: "application/json",
        body: JSON.stringify({ error: "state_persist_failed" })
      });
    });

    await loginAndOpenUsage(page, demo.origin);
    await requestEntry(page, "request-month").waitFor({ state: "visible" });
    holdRefresh = true;
    await page.getByRole("main").getByRole("button", { name: "刷新", exact: true }).click();
    await refreshHeld.promise;

    await page.locator(".topbar-actions").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await logoutHeld.promise;
    await page.getByRole("heading", { name: "正在安全退出", exact: true }).waitFor({ state: "visible" });

    releaseRefresh.resolve();
    await refreshSettled.promise;
    await page.evaluate(() => new Promise<void>((resolve) => {
      requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
    }));
    releaseLogout.resolve();
    await page.getByRole("heading", { name: "退出未确认", exact: true }).waitFor({ state: "visible" });

    assert.deepEqual(await readGatewayUsageProjection(page), {
      requestIds: [],
      selectedKeyId: "",
      summaryRequests: null
    });
  } finally {
    releaseRefresh.resolve();
    releaseLogout.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage clears its current range only after a single-key not-found readback", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let listReads = 0;
  let keyReadbacks = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/gateway/keys?page=1&pageSize=20", async (route) => {
      listReads += 1;
      await fulfill(route, source(populatedKeys));
    });
    await page.route(`**/api/v2/gateway/keys/${key.id}`, async (route) => {
      keyReadbacks += 1;
      if (keyReadbacks === 1) {
        await fulfill(route, source(key));
        return;
      }
      await route.fulfill({
        status: 404,
        contentType: "application/json",
        body: JSON.stringify({ error: "gateway_key_not_found" })
      });
    });
    await page.route("**/api/v2/gateway/keys/*/usage*", async (route) => {
      const url = new URL(route.request().url());
      await fulfill(route, url.pathname.endsWith("/usage-summary")
        ? source(usageSummary(30))
        : source(usagePage("month")));
    });

    await loginAndOpenUsage(page, demo.origin, `?keyId=${key.id}`);
    await requestEntry(page, "request-month").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("30", { exact: true }).waitFor({ state: "visible" });

    await page.getByRole("main").getByRole("button", { name: "刷新", exact: true }).click();
    await page.getByText("当前 API 密钥已不存在", { exact: true }).waitFor({ state: "visible" });

    assert.equal(keyReadbacks, 2);
    assert.equal(listReads, 1);
    assert.equal(await page.locator(".gateway-usage-current-key").getByText("未选择", { exact: true }).count(), 1);
    assert.equal(await requestEntry(page, "request-month").count(), 0);
    assert.equal(await page.locator(".usage-summary-strip").count(), 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage preserves key identity when authoritative readback is transiently unavailable", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let listReads = 0;
  let keyReadbacks = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/gateway/keys?page=1&pageSize=20", async (route) => {
      listReads += 1;
      await fulfill(route, source(populatedKeys));
    });
    await page.route(`**/api/v2/gateway/keys/${key.id}`, async (route) => {
      keyReadbacks += 1;
      if (keyReadbacks === 1) {
        await fulfill(route, source(key));
        return;
      }
      await route.fulfill({
        status: 503,
        contentType: "application/json",
        body: JSON.stringify({ error: "gateway_key_unavailable" })
      });
    });
    await page.route("**/api/v2/gateway/keys/*/usage*", async (route) => {
      const url = new URL(route.request().url());
      await fulfill(route, url.pathname.endsWith("/usage-summary")
        ? source(usageSummary(30))
        : source(usagePage("month")));
    });

    await loginAndOpenUsage(page, demo.origin, `?keyId=${key.id}`);
    await requestEntry(page, "request-month").waitFor({ state: "visible" });
    await page.getByRole("main").getByRole("button", { name: "刷新", exact: true }).click();
    await page.getByText("当前 API 密钥暂时无法确认", { exact: true }).waitFor({ state: "visible" });

    assert.equal(keyReadbacks, 2);
    assert.equal(listReads, 1);
    assert.equal(await page.locator(".gateway-usage-current-key").getByText(key.name, { exact: true }).count(), 1);
    assert.equal(await requestEntry(page, "request-month").count(), 0);
    assert.equal(await page.locator(".usage-summary-strip").count(), 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage renders successful records independently from a failed summary", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let summaryReads = 0;
  let usageReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname.endsWith("/usage-summary")) {
        summaryReads += 1;
        if (summaryReads === 1) {
          await route.fulfill({
            status: 503,
            contentType: "application/json",
            body: JSON.stringify({ error: "summary_unavailable" })
          });
        } else {
          await fulfill(route, source(usageSummary(12)));
        }
        return;
      }
      usageReads += 1;
      await fulfill(route, source(usagePage("month")));
    });

    await loginAndOpenUsage(page, demo.origin);
    await page.getByText("用量结果暂不可用", { exact: true }).waitFor({ state: "visible" });
    const requestTable = page.locator(".request-table-desktop");
    await requestEntry(page, "request-month").waitFor({ state: "visible" });

    assert.equal(await requestTable.getByText("model-month", { exact: true }).count(), 1);
    assert.equal(await requestEntry(page, "request-month").count(), 1);
    assert.equal(await page.locator(".usage-summary-strip").count(), 0);
    await page.locator(".gateway-usage-summary-section").getByRole("button", { name: "重试", exact: true }).click();
    await page.locator(".usage-summary-strip").getByText("12", { exact: true }).waitFor({ state: "visible" });
    assert.equal(summaryReads, 2);
    assert.equal(usageReads, 1);
    assert.equal(await requestEntry(page, "request-month").count(), 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage renders a successful summary independently from failed records", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let summaryReads = 0;
  let usageReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      if (!url.pathname.endsWith("/usage-summary")) {
        usageReads += 1;
        if (usageReads === 1) {
          await route.fulfill({
            status: 503,
            contentType: "application/json",
            body: JSON.stringify({ error: "usage_unavailable" })
          });
        } else {
          await fulfill(route, source(usagePage("month")));
        }
        return;
      }
      summaryReads += 1;
      await fulfill(route, source(usageSummary(11)));
    });

    await loginAndOpenUsage(page, demo.origin);
    await page.getByText("请求记录暂不可用", { exact: true }).waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("11", { exact: true }).waitFor({ state: "visible" });

    assert.equal(await page.locator(".usage-summary-strip").getByText("132", { exact: true }).count(), 1);
    assert.equal(await page.locator(".request-table-desktop").count(), 0);
    await page.locator(".gateway-usage-requests-section").getByRole("button", { name: "重试", exact: true }).click();
    await requestEntry(page, "request-month").waitFor({ state: "visible" });
    assert.equal(usageReads, 2);
    assert.equal(summaryReads, 1);
    assert.equal(await page.locator(".usage-summary-strip").getByText("11", { exact: true }).count(), 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage selects the twenty-first key and refreshes it through authoritative readback", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let listReads = 0;
  let selectedKeyReadbacks = 0;
  const keyQueries: Array<{ page: number; search: string }> = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route(`**/api/v2/gateway/keys/${twentyFirstKey.id}`, async (route) => {
      selectedKeyReadbacks += 1;
      await fulfill(route, source(twentyFirstKey));
    });
    await page.route("**/api/v2/gateway/keys*", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname !== "/api/v2/gateway/keys") {
        await route.fallback();
        return;
      }
      listReads += 1;
      const requestedPage = Number(url.searchParams.get("page"));
      const search = url.searchParams.get("search") || "";
      keyQueries.push({ page: requestedPage, search });
      await fulfill(route, source({
        items: requestedPage === 2 ? [twentyFirstKey] : firstTwentyKeys,
        total: 21,
        page: requestedPage,
        pageSize: 20,
        pages: 2
      } satisfies GatewayKeyPageDTO));
    });
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      const period = requestedPeriod(route);
      if (!url.pathname.includes("/keys/")) {
        await fulfill(route, url.pathname.endsWith("/usage-summary")
          ? source(usageSummary(1))
          : source(usagePage(period, firstTwentyKeys[0], "request-all")));
        return;
      }
      const keyId = url.pathname.split("/")[5];
      const selectedKey = keyId === twentyFirstKey.id
        ? twentyFirstKey
        : firstTwentyKeys.find((item) => item.id === keyId) || key;
      await fulfill(route, url.pathname.endsWith("/usage-summary")
        ? source(usageSummary(selectedKey === twentyFirstKey ? 21 : 1))
        : source(usagePage(period, selectedKey, `request-${selectedKey.id}`)));
    });

    await loginAndOpenUsage(page, demo.origin);
    await page.getByRole("radio", { name: "本周", exact: true }).click();
    await requestEntry(page, "request-all").waitFor({ state: "visible" });
    await page.getByRole("button", { name: "筛选 API 密钥", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "筛选 API 密钥" });
    const readsBeforeTyping = listReads;
    await dialog.getByLabel("搜索 API 密钥").fill("Browser");
    await page.waitForTimeout(100);
    assert.equal(listReads, readsBeforeTyping);
    await dialog.getByLabel("搜索 API 密钥").press("Enter");
    await dialog.getByText("共 21 个", { exact: true }).waitFor({ state: "visible" });
    await dialog.getByRole("button", { name: "下一页", exact: true }).click();
    await dialog.getByRole("button", { name: new RegExp(twentyFirstKey.name) }).click();

    await page.getByText(twentyFirstKey.name, { exact: true }).waitFor({ state: "visible" });
    await requestEntry(page, `request-${twentyFirstKey.id}`).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("radio", { name: "本周", exact: true }).getAttribute("aria-checked"), "true");
    assert.equal(await page.locator(".gateway-usage-current-key").getByText("启用", { exact: true }).count(), 1);
    assert.equal(await page.locator(".gateway-usage-current-key").getByText("工作空间", { exact: true }).count(), 1);
    assert.equal(await dialog.count(), 0);
    await page.getByRole("main").getByRole("button", { name: "刷新", exact: true }).click();
    await page.locator(".usage-summary-strip").getByText("21", { exact: true }).waitFor({ state: "visible" });

    assert.equal(selectedKeyReadbacks, 1);
    assert.equal(listReads, 4);
    assert.deepEqual(keyQueries.slice(-2), [{ page: 1, search: "Browser" }, { page: 2, search: "Browser" }]);
    assert.equal(await page.getByText(twentyFirstKey.name, { exact: true }).count(), 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage key search rejects stale responses and restores focus after closing", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const releaseFirstOldSearch = deferred<void>();
  const releaseClosedSearch = deferred<void>();
  const firstOldSearchStarted = deferred<void>();
  const closedSearchStarted = deferred<void>();
  const oldKey = { ...key, id: "31", name: "Old Search Result" } satisfies GatewayKeySummaryDTO;
  const latestKey = { ...key, id: "32", name: "Latest Search Result" } satisfies GatewayKeySummaryDTO;
  let oldSearchReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/gateway/keys*", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname !== "/api/v2/gateway/keys") {
        await route.fallback();
        return;
      }
      const search = url.searchParams.get("search") || "";
      if (search === "old") {
        oldSearchReads += 1;
        if (oldSearchReads === 1) {
          firstOldSearchStarted.resolve();
          await releaseFirstOldSearch.promise;
        } else {
          closedSearchStarted.resolve();
          await releaseClosedSearch.promise;
        }
        await fulfill(route, source({ ...populatedKeys, items: [oldKey] }));
        return;
      }
      if (search === "latest") {
        await fulfill(route, source({ ...populatedKeys, items: [latestKey] }));
        return;
      }
      await fulfill(route, source(populatedKeys));
    });
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      await fulfill(route, url.pathname.endsWith("/usage-summary")
        ? source(usageSummary(30))
        : source(usagePage("month")));
    });

    await loginAndOpenUsage(page, demo.origin);
    await requestEntry(page, "request-month").waitFor({ state: "visible" });
    const trigger = page.getByRole("button", { name: "筛选 API 密钥", exact: true });
    await trigger.click();
    let dialog = page.getByRole("dialog", { name: "筛选 API 密钥" });
    assert.equal(await dialog.evaluate((node) => node.contains(document.activeElement)), true);
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    assert.equal(await trigger.evaluate((node) => node === document.activeElement), true);

    await trigger.click();
    dialog = page.getByRole("dialog", { name: "筛选 API 密钥" });
    const search = dialog.getByLabel("搜索 API 密钥");
    await search.fill("old");
    await search.press("Enter");
    await firstOldSearchStarted.promise;
    await search.fill("latest");
    await search.press("Enter");
    await dialog.getByRole("button", { name: new RegExp(latestKey.name) }).waitFor({ state: "visible" });
    releaseFirstOldSearch.resolve();
    await page.waitForTimeout(100);
    assert.equal(await dialog.getByRole("button", { name: new RegExp(latestKey.name) }).count(), 1);
    assert.equal(await dialog.getByRole("button", { name: new RegExp(oldKey.name) }).count(), 0);

    await search.fill("old");
    await search.press("Enter");
    await closedSearchStarted.promise;
    await page.keyboard.press("Escape");
    await trigger.click();
    dialog = page.getByRole("dialog", { name: "筛选 API 密钥" });
    await dialog.getByRole("button", { name: new RegExp(key.name) }).waitFor({ state: "visible" });
    assert.equal(await dialog.getByLabel("搜索 API 密钥").inputValue(), "");
    releaseClosedSearch.resolve();
    await page.waitForTimeout(100);
    assert.equal(await dialog.getByRole("button", { name: new RegExp(key.name) }).count(), 1);
    assert.equal(await dialog.getByRole("button", { name: new RegExp(oldKey.name) }).count(), 0);
    assert.equal(await page.locator(".gateway-usage-current-key").getByText("全部 API 密钥", { exact: true }).count(), 1);
    assert.equal(await page.locator(".usage-summary-strip").getByText("30", { exact: true }).count(), 1);
    assert.equal(await requestEntry(page, "request-month").count(), 1);
  } finally {
    releaseFirstOldSearch.resolve();
    releaseClosedSearch.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage pagination retries the requested page without reloading summary", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let summaryReads = 0;
  const usagePages: number[] = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname.endsWith("/usage-summary")) {
        summaryReads += 1;
        await fulfill(route, source(usageSummary(30)));
        return;
      }
      const requestedPage = Number(url.searchParams.get("page"));
      usagePages.push(requestedPage);
      if (requestedPage === 2 && usagePages.filter((pageNumber) => pageNumber === 2).length === 1) {
        await route.fulfill({
          status: 503,
          contentType: "application/json",
          body: JSON.stringify({ error: "usage_unavailable" })
        });
        return;
      }
      await fulfill(route, source({
        ...usagePage("month", key, `request-page-${requestedPage}`),
        total: 21,
        page: requestedPage,
        pages: 2
      }));
    });

    await loginAndOpenUsage(page, demo.origin);
    await requestEntry(page, "request-page-1").waitFor({ state: "visible" });
    await page.getByRole("button", { name: "下一页请求记录", exact: true }).click();
    await page.getByText("请求记录暂不可用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(summaryReads, 1);
    assert.equal(await page.locator(".usage-summary-strip").getByText("30", { exact: true }).count(), 1);
    await page.locator(".gateway-usage-requests-section").getByRole("button", { name: "重试", exact: true }).click();
    await requestEntry(page, "request-page-2").waitFor({ state: "visible" });
    await page.getByText("第 2 / 2 页", { exact: true }).waitFor({ state: "visible" });
    assert.deepEqual(usagePages, [1, 2, 2]);
    assert.equal(summaryReads, 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage rejects available records with the wrong page identity", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const releaseWrongPageSize = deferred<void>();
  let pageTwoReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname.endsWith("/usage-summary")) {
        await fulfill(route, source(usageSummary(30)));
        return;
      }
      const requestedPage = Number(url.searchParams.get("page"));
      if (requestedPage === 1) {
        await fulfill(route, source({
          ...usagePage("month", key, "request-page-1"),
          total: 21,
          pages: 2
        }));
        return;
      }

      pageTwoReads += 1;
      if (pageTwoReads === 1) {
        await fulfill(route, source({
          ...usagePage("month", key, "request-wrong-page"),
          total: 21,
          page: 1,
          pages: 2
        }));
        return;
      }
      if (pageTwoReads === 2) {
        await releaseWrongPageSize.promise;
        await fulfill(route, source({
          ...usagePage("month", key, "request-wrong-page-size"),
          total: 21,
          page: 2,
          pageSize: 50,
          pages: 2
        }));
        return;
      }
      await fulfill(route, source({
        ...usagePage("month", key, "request-page-2"),
        total: 21,
        page: 2,
        pages: 2
      }));
    });

    await loginAndOpenUsage(page, demo.origin);
    await requestEntry(page, "request-page-1").waitFor({ state: "visible" });
    await page.getByRole("button", { name: "下一页请求记录", exact: true }).click();
    await page.getByText("请求记录暂不可用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await requestEntry(page, "request-wrong-page").count(), 0);

    const requestSection = page.locator(".gateway-usage-requests-section");
    await requestSection.getByRole("button", { name: "重试", exact: true }).click();
    await requestSection.getByText("正在读取", { exact: true }).waitFor({ state: "visible" });
    releaseWrongPageSize.resolve();
    await requestSection.getByText("请求记录暂不可用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await requestEntry(page, "request-wrong-page-size").count(), 0);

    await requestSection.getByRole("button", { name: "重试", exact: true }).click();
    await requestEntry(page, "request-page-2").waitFor({ state: "visible" });
    await page.getByText("第 2 / 2 页", { exact: true }).waitFor({ state: "visible" });
    assert.equal(pageTwoReads, 3);
  } finally {
    releaseWrongPageSize.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage keeps an available zero summary when request records are empty", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routePopulatedKeys(page);
    await routeAllUsage(page, async (route) => {
      const url = new URL(route.request().url());
      await fulfill(route, url.pathname.endsWith("/usage-summary")
        ? source(usageSummary(0))
        : source({ ...usagePage("month"), items: [], total: 0 }, "empty"));
    });

    await loginAndOpenUsage(page, demo.origin);
    await page.getByText("当前范围暂无请求记录", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.locator(".usage-summary-strip dd").allTextContents().then((values) => values.join("|")), "0|0|$0.00");
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage does not request usage when the account has no keys", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let usageReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/gateway/keys?page=1&pageSize=20", (route) => fulfill(route, source(emptyKeys, "empty")));
    await routeAllUsage(page, async (route) => {
      usageReads += 1;
      await route.abort();
    });

    await loginAndOpenUsage(page, demo.origin);
    await page.getByRole("heading", { name: "暂无 API 密钥", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "前往 API 密钥", exact: true }).count(), 1);
    assert.equal(usageReads, 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage preserves the result-first hierarchy in desktop and mobile viewports", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const screenshotDir = process.env.OPL_GATEWAY_USAGE_SCREENSHOT_DIR || "";
  if (screenshotDir) await mkdir(screenshotDir, { recursive: true });
  try {
    for (const [name, viewport] of Object.entries({
      desktop: { width: 1280, height: 900 },
      mobile: { width: 390, height: 844 }
    })) {
      const page = await browser.newPage({ viewport });
      const externalRequests: string[] = [];
      page.on("request", (request) => {
        const url = new URL(request.url());
        if (url.origin !== demo.origin && url.protocol !== "data:") externalRequests.push(request.url());
      });
      await routePopulatedKeys(page);
      await routeAllUsage(page, async (route) => {
        const url = new URL(route.request().url());
        await fulfill(route, url.pathname.endsWith("/usage-summary")
          ? source(usageSummary(7))
          : source(usagePage("month")));
      });

      await loginAndOpenUsage(page, demo.origin);
      const request = name === "desktop"
        ? requestEntry(page, "request-month")
        : page.locator(".request-list-mobile").getByRole("listitem").filter({ hasText: "request-month" });
      await request.waitFor({ state: "visible" });
      await page.locator(".usage-summary-strip").getByText("7", { exact: true }).waitFor({ state: "visible" });
      if (name === "desktop") {
        const table = page.getByRole("table", { name: "请求记录" });
        await table.waitFor({ state: "visible" });
        assert.deepEqual(await table.getByRole("columnheader").allTextContents(), ["时间", "API 密钥", "模型", "Token", "实际费用", "操作"]);
      }
      assert.equal(await page.locator(".gateway-usage-current-key").getByText("全部 API 密钥", { exact: true }).count(), 1);
      assert.equal(await request.getByText(key.name, { exact: true }).count(), 1);
      assert.equal(await page.getByText("Sub2API", { exact: true }).count(), 0);
      assert.equal(await request.getByText("API 路径", { exact: true }).isVisible(), false);

      const layout = await page.evaluate(() => ({
        clientWidth: document.documentElement.clientWidth,
        scrollWidth: document.documentElement.scrollWidth,
        bodyClientWidth: document.body.clientWidth,
        bodyScrollWidth: document.body.scrollWidth
      }));
      assert.ok(layout.scrollWidth <= layout.clientWidth, JSON.stringify(layout));
      assert.ok(layout.bodyScrollWidth <= layout.bodyClientWidth, JSON.stringify(layout));

      if (name === "mobile") {
        const modelBox = await request.getByText("model-month", { exact: true }).boundingBox();
        const costBox = await request.locator(".usage-cost").boundingBox();
        const displays = await request.evaluate((node) => ({
          businessFacts: getComputedStyle(node.querySelector<HTMLElement>(".request-mobile-business-facts")!).display,
          detailLabel: getComputedStyle(node.querySelector<HTMLElement>(".usage-detail-label")!).display,
          heading: getComputedStyle(node.querySelector<HTMLElement>(".request-mobile-heading")!).display
        }));
        assert.deepEqual(displays, { businessFacts: "flex", detailLabel: "flex", heading: "flex" });
        assert.ok(modelBox && modelBox.y + modelBox.height <= viewport.height, JSON.stringify(modelBox));
        assert.ok(costBox && costBox.y + costBox.height <= viewport.height, JSON.stringify(costBox));
      }

      if (screenshotDir) await page.screenshot({ path: join(screenshotDir, `gateway-usage-${name}.png`), fullPage: true });
      if (name === "desktop") await request.getByRole("button", { name: "查看详情", exact: true }).click();
      else await request.locator("summary").click();
      await request.getByText("request-month", { exact: true }).waitFor({ state: "visible" });

      const trigger = page.getByRole("button", { name: "筛选 API 密钥", exact: true });
      await trigger.click();
      const dialog = page.getByRole("dialog", { name: "筛选 API 密钥" });
      await dialog.waitFor({ state: "visible" });
      assert.equal(await dialog.evaluate((node) => node.contains(document.activeElement)), true);
      if (name === "mobile") {
        for (const target of [dialog.getByLabel("搜索 API 密钥"), dialog.locator(".gateway-key-picker-option").first(), dialog.getByRole("button", { name: "下一页", exact: true })]) {
          const box = await target.boundingBox();
          assert.ok(box && box.width >= 44 && box.height >= 44, JSON.stringify(box));
        }
      }
      await page.keyboard.press("Escape");
      await dialog.waitFor({ state: "hidden" });
      assert.equal(await trigger.evaluate((node) => node === document.activeElement), true);
      assert.deepEqual(externalRequests, [], `${name}: external requests`);
      await page.close();
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});

const canonicalKey = {
    id: "9223372036854775807", name: "Cloud personal Key",
    status: "active", kind: "general", manageable: false, deletable: false,
    ipWhitelist: [], ipBlacklist: [], quotaUSDMicros: "1000000", quotaUsedUSDMicros: "34000",
    rateLimit5hUSDMicros: "1", rateLimit1dUSDMicros: "2", rateLimit7dUSDMicros: "3",
    usage5hUSDMicros: "4", usage1dUSDMicros: "5", usage7dUSDMicros: "6",
    currentConcurrency: 2,
    createdAt: "2026-10-16T00:00:00Z"
  };

test("Cloud personal Key adapter preserves public money casing and the owner's management facts", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });

  try {
    const page = await browser.newPage();
    const requests: string[] = [];
    let keyOverrides: Record<string, unknown> = {};
    let usageOverrides: Record<string, unknown> = {};
    const createAnswers: string[] = [];
    let total: unknown = "1";
    let summaryCost: unknown = "7000";
    await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/v2/auth/passkeys/login/options") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({ rpId: "localhost", publicKey: { challenge: "Y2hhbGxlbmdl", rpId: "localhost", allowCredentials: [], userVerification: "preferred" } })
        });
        return;
      }
      requests.push(path);
      const method = route.request().method();
      let response: unknown;
      // The create answers with the Key summary. The plaintext is never in the
      // browser's create response; only the explicit reveal carries it.
      if (path === "/api/v2/gateway/keys" && method === "POST") {
        response = { ...canonicalKey, ...keyOverrides };
        createAnswers.push(JSON.stringify(response));
      } else if (path === "/api/v2/gateway/keys") response = { items: [{ ...canonicalKey, ...keyOverrides }], total, page: 1, pageSize: 20, pages: 1 };
      else if (path === `/api/v2/gateway/keys/${canonicalKey.id}/reveal`) response = { key: { ...canonicalKey, ...keyOverrides }, secret: "sk-cloud-personal" };
      else if (path === `/api/v2/gateway/keys/${canonicalKey.id}` && method === "DELETE") response = { operationId: "op-revoke-personal", kind: "revoke_key", status: "succeeded" };
      else if (path === `/api/v2/gateway/keys/${canonicalKey.id}`) response = { ...canonicalKey, ...keyOverrides };
      else if (path === "/api/v2/gateway/groups") response = { items: [{ id: "3", name: "Zero multiplier", description: "", platform: "openai", rateMultiplier: 0, subscriptionType: "standard", status: "active" }], total: 1 };
      else if (path.endsWith("/usage-summary")) response = { totalRequests: "7", totalInputTokens: "70", totalOutputTokens: "14", totalTokens: "84", totalActualCostUSDMicros: summaryCost };
      else if (path.endsWith("/usage")) response = { items: [{ apiKeyId: canonicalKey.id, requestId: "cloud-request", model: "test-model", inboundEndpoint: "/v1/responses", requestType: "sync", createdAt: "2026-10-16T00:00:00Z", inputTokens: "10", outputTokens: "2", cacheCreationTokens: "3", cacheReadTokens: "4", actualCostUSDMicros: "5", durationMs: "6", ...usageOverrides }], total, page: 2, pageSize: 10, pages: 2 };
      await route.fulfill({ status: response ? 200 : 404, contentType: "application/json", body: JSON.stringify(response ?? { error: "unexpected_legacy_key_request" }) });
    });
    await page.goto(`${demo.origin}/login`, { waitUntil: "networkidle" });
    const result = await page.evaluate(async () => {
      const api = await import("/apps/console-ui/src/api/console-read-api.ts");
      return api.getGatewayKeys();
    });
    assert.equal(result.source, "gateway");
    assert.equal(result.available, true);
    if (!result.available) throw new Error("personal_keys_unavailable");
    assert.deepEqual(result.data, {
      items: [{ ...key, id: canonicalKey.id, name: canonicalKey.name, manageable: false, deletable: false, quotaUsdMicros: "1000000", quotaUsedUsdMicros: "34000",
        rateLimit5hUsdMicros: "1", rateLimit1dUsdMicros: "2", rateLimit7dUsdMicros: "3",
        usage5hUsdMicros: "4", usage1dUsdMicros: "5", usage7dUsdMicros: "6", currentConcurrency: 2,
        lastUsedAt: null, createdAt: canonicalKey.createdAt, updatedAt: null }],
      total: 1, page: 1, pageSize: 20, pages: 1
    });
    assert.deepEqual(requests, ["/api/v2/gateway/keys"]);
    const reads = await page.evaluate(async (id) => {
      const api = await import("/apps/console-ui/src/api/console-read-api.ts");
      return { key: await api.getGatewayKey(id), groups: await api.getGatewayGroups(),
        usage: await api.getGatewayKeyUsage(id, 2, 10, "week"), summary: await api.getGatewayKeyUsageSummary(id, "today") };
    }, canonicalKey.id);
    assert.equal(reads.key.available && reads.key.data.id, canonicalKey.id);
    assert.equal(reads.groups.source, "gateway");
    assert.deepEqual(reads.groups.available && reads.groups.data, { items: [{ id: "3", name: "Zero multiplier", description: "", platform: "openai", rateMultiplier: 0, subscriptionType: "standard", status: "active" }], total: 1 });
    assert.equal(reads.usage.source, "gateway");
    assert.deepEqual(reads.usage.available && reads.usage.data, { items: [{ apiKeyId: canonicalKey.id, requestId: "cloud-request", model: "test-model", inboundEndpoint: "/v1/responses", requestType: "sync", createdAt: "2026-10-16T00:00:00Z", inputTokens: 10, outputTokens: 2, cacheCreationTokens: 3, cacheReadTokens: 4, actualCostUsdMicros: "5", durationMs: 6, firstTokenMs: null }], total: 1, page: 2, pageSize: 10, pages: 2 });
    assert.equal(reads.summary.source, "gateway");
    assert.deepEqual(reads.summary.available && reads.summary.data, { totalRequests: 7, totalInputTokens: 70, totalOutputTokens: 14, totalTokens: 84, totalActualCostUsdMicros: "7000" });
    for (const field of ["quotaUSDMicros", "quotaUsedUSDMicros", "rateLimit5hUSDMicros", "rateLimit1dUSDMicros", "rateLimit7dUSDMicros", "usage5hUSDMicros", "usage1dUSDMicros", "usage7dUSDMicros"]) {
      for (const value of ["01", "-1", "1.5", 1, "9223372036854775808"]) {
        keyOverrides = { [field]: value };
        const error = await page.evaluate(async (id) => {
          const api = await import("/apps/console-ui/src/api/console-read-api.ts");
          try { await api.getGatewayKey(id); return "accepted"; } catch (error) { return (error as Error).message; }
        }, canonicalKey.id);
        assert.match(error, /^invalid_personal_gateway_money$/, `${field} accepted ${value}`);
      }
    }
    for (const value of ["9007199254740993", "9223372036854775807"]) {
      keyOverrides = { quotaUSDMicros: value, quotaUsedUSDMicros: value, rateLimit5hUSDMicros: value, rateLimit1dUSDMicros: value, rateLimit7dUSDMicros: value, usage5hUSDMicros: value, usage1dUSDMicros: value, usage7dUSDMicros: value };
      usageOverrides = { actualCostUSDMicros: value };
      summaryCost = value;
      const precise = await page.evaluate(async (id) => {
        const api = await import("/apps/console-ui/src/api/console-read-api.ts");
        return { key: await api.getGatewayKey(id), usage: await api.getGatewayKeyUsage(id), summary: await api.getGatewayKeyUsageSummary(id) };
      }, canonicalKey.id);
      assert.ok(precise.key.available && precise.usage.available && precise.summary.available);
      for (const field of ["quotaUsdMicros", "quotaUsedUsdMicros", "rateLimit5hUsdMicros", "rateLimit1dUsdMicros", "rateLimit7dUsdMicros", "usage5hUsdMicros", "usage1dUsdMicros", "usage7dUsdMicros"]) assert.equal(precise.key.data[field], value);
      assert.equal(precise.usage.data.items[0].actualCostUsdMicros, value);
      assert.equal(precise.summary.data.totalActualCostUsdMicros, value);
    }
    keyOverrides = { groupId: undefined, lastUsedAt: undefined, lastUsedIp: undefined, expiresAt: undefined, createdAt: undefined, updatedAt: undefined, key: "must-not-enter-dto" };
    const optional = await page.evaluate(async (id) => (await import("/apps/console-ui/src/api/console-read-api.ts")).getGatewayKey(id), canonicalKey.id);
    assert.ok(optional.available);
    for (const field of ["groupId", "lastUsedAt", "lastUsedIp", "expiresAt", "createdAt", "updatedAt"]) assert.equal(optional.data[field], null);
    assert.equal("key" in optional.data, false);
    for (const field of ["inputTokens", "outputTokens", "cacheCreationTokens", "cacheReadTokens", "durationMs", "firstTokenMs"]) {
      usageOverrides = { [field]: "9007199254740992" };
      const error = await page.evaluate(async (id) => {
        const api = await import("/apps/console-ui/src/api/console-read-api.ts");
        try { await api.getGatewayKeyUsage(id); return "accepted"; } catch (error) { return (error as Error).message; }
      }, canonicalKey.id);
      assert.match(error, /unsafe_personal_gateway_integer/, `${field} lost precision`);
    }
    usageOverrides = { durationMs: undefined, firstTokenMs: undefined };
    const optionalUsage = await page.evaluate(async (id) => (await import("/apps/console-ui/src/api/console-read-api.ts")).getGatewayKeyUsage(id), canonicalKey.id);
    assert.ok(optionalUsage.available);
    assert.equal(optionalUsage.data.items[0].durationMs, null);
    assert.equal(optionalUsage.data.items[0].firstTokenMs, null);
    total = "9007199254740992";
    const totalErrors = await page.evaluate(async (id) => {
      const api = await import("/apps/console-ui/src/api/console-read-api.ts");
      return Promise.all([api.getGatewayKeys(), api.getGatewayKeyUsage(id)].map((read) => read.then(() => "accepted", (error) => error.message)));
    }, canonicalKey.id);
    assert.deepEqual(totalErrors, ["unsafe_personal_gateway_integer", "unsafe_personal_gateway_integer"]);
    // Under the cloud identity the four personal Key commands now reach the
    // Gateway owner through the BFF. The Console no longer refuses them locally,
    // so each one issues exactly one request against the owner's route.
    const beforeCommands = requests.length;
    const commands = await page.evaluate(async (id) => {
      const api = await import("/apps/console-ui/src/api/console-read-api.ts");
      return Promise.all([api.createGatewayKey({ name: "unsupported", groupId: "3", quotaUsdMicros: 0 }, "csrf", "intent"),
        api.updateGatewayKey(id, { enabled: false }, "csrf", "intent"), api.deleteGatewayKey(id, "csrf", "intent"), api.revealGatewayKey(id, "csrf")]);
    }, canonicalKey.id);
    assert.deepEqual(requests.slice(beforeCommands).sort(), [
      "/api/v2/gateway/keys",
      `/api/v2/gateway/keys/${canonicalKey.id}`,
      `/api/v2/gateway/keys/${canonicalKey.id}`,
      `/api/v2/gateway/keys/${canonicalKey.id}/reveal`
    ].sort());
    const [created, updated, revoked, revealed] = commands;
    for (const result of [created, updated, revoked, revealed]) {
      assert.equal(result.source, "gateway"); assert.equal(result.available, true);
    }
    assert.equal(created.data.id, canonicalKey.id);
    assert.equal(created.data.name, canonicalKey.name);
    // The create answer is the Key summary. The plaintext never reached the
    // browser's create response; the explicit reveal is the only surface that
    // hands a secret back.
    assert.equal("value" in created.data, false);
    assert.equal(createAnswers.length, 1);
    assert.equal(createAnswers[0].includes("sk-cloud-personal"), false,
      `the create response carried the plaintext: ${createAnswers[0]}`);
    assert.equal(updated.data.id, canonicalKey.id);
    assert.equal(revoked.data.operationId, "op-revoke-personal");
    assert.equal(revoked.data.status, "deleted");
    assert.equal(revealed.data.id, canonicalKey.id);
    assert.equal(revealed.data.value, "sk-cloud-personal");

  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Cloud Key credential reauthentication preserves session and wallet and exposes the personal Key management capability", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage();
    let sessionReads = 0;
    let requireReauthentication = true;
    let logoutCalls = 0;
    const legacyReads: string[] = [];
    await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
      const path = new URL(route.request().url()).pathname;
      const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (!path.startsWith("/api/v2/")) legacyReads.push(path);
      if (path === "/api/v2/auth/session") {
        sessionReads++;
        return json({ actorId: "personal-user", displayName: "Personal User", csrfToken: "personal-session", permissions: [], expiresAt: "2099-01-01T00:00:00Z" });
      }
      if (path === "/api/v2/auth/logout") logoutCalls++;
      if (path === "/api/v2/wallet") return json({ source: "gateway", status: "available", currency: "USD", balanceUSDMicros: "12500000", fetchedAt: "2026-10-16T00:00:00Z" });
      if (path === "/api/v2/gateway/keys" || path === "/api/v2/gateway/groups") {
        if (requireReauthentication) return json({ code: "REAUTHENTICATION_REQUIRED", message: "publisher request could not be completed" }, 401);
        return path.endsWith("/keys") ? json({ items: [{ ...canonicalKey, quotaUSDMicros: "9223372036854775807", quotaUsedUSDMicros: "9007199254740993" }], total: "1", page: 1, pageSize: 20, pages: 1 }) : json({ items: [], total: 0 });
      }
      return json({ code: "DEPENDENCY_UNAVAILABLE" }, 503);
    });
    await page.goto(`${demo.origin}/console/api/keys`, { waitUntil: "networkidle" });
    await page.getByText("API 密钥访问需要重新登录", { exact: true }).waitFor({ state: "visible", timeout: 5000 });
    const login = page.getByRole("link", { name: "重新登录", exact: true });
    assert.equal(await login.getAttribute("href"), "/login?redirect=%2Fconsole%2Fapi%2Fkeys");
    // The Cloud identity reaches the Gateway owner through the BFF, so it no
    // longer answers with a read-only notice and it offers the create action.
    assert.equal(await page.getByText("当前仅支持查看 API 密钥与用量，创建、修改、删除和显示完整密钥暂不可用。", { exact: true }).count(), 0);
    assert.equal(await page.getByRole("button", { name: "创建 API 密钥", exact: true }).count(), 1);
    const priorSessionReads = sessionReads;
    const sessionAndWallet = await page.evaluate(async () => {
      const auth = await import("/apps/console-ui/src/api/auth-api.ts");
      const api = await import("/apps/console-ui/src/api/console-read-api.ts");
      return { session: await auth.currentSession(), wallet: await api.getGatewayWallet() };
    });
    assert.equal(sessionAndWallet.session?.csrfToken, "personal-session");
    assert.equal(sessionAndWallet.wallet.available && sessionAndWallet.wallet.data.usdMicros, "12500000");
    assert.equal(sessionReads, priorSessionReads + 1);
    assert.equal(logoutCalls, 0);
    assert.deepEqual(legacyReads, []);
    requireReauthentication = false;
    await page.getByRole("button", { name: "刷新 API 密钥", exact: true }).click();
    await page.locator(".keys-table").getByText(canonicalKey.name, { exact: true }).waitFor();
    assert.equal(await page.getByText("API 密钥访问需要重新登录", { exact: true }).count(), 0);
    for (const name of ["显示 API 密钥", "使用说明", "创建 API 密钥"]) {
      assert.equal(await page.getByRole("button", { name, exact: true }).count(), 1, `${name} is unavailable in Cloud`);
    }
    // The management actions are offered, and the owner's own answer decides
    // whether they are enabled: this Key came back as not manageable.
    await page.locator(".key-more-actions summary").first().click();
    for (const name of ["编辑", "停用", "重置配额用量", "重置消费限额用量", "删除"]) {
      const action = page.getByRole("button", { name, exact: true });
      assert.equal(await action.count(), 1, `${name} is unavailable in Cloud`);
      assert.equal(await action.isDisabled(), true, `${name} ignores the owner's manageable fact`);
    }
    await page.locator(".keys-table").getByText("$9,223,372,036,854.78", { exact: true }).waitFor();
    await page.locator(".keys-table").getByText("已用 $9,007,199,254.74", { exact: true }).waitFor();
    assert.equal(await page.locator(".keys-table").getByRole("progressbar").getAttribute("value"), "0.09");
    requireReauthentication = true;
    await page.getByRole("button", { name: "刷新 API 密钥", exact: true }).click();
    await login.click();
    await page.waitForURL(/\/login\?redirect=/);
    await page.getByLabel("密码", { exact: true }).waitFor();
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Cloud usage ignores an old session reauthentication response and prompts only for current credentials", { timeout: 90_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const held = deferred<void>();
  const release = deferred<void>();
  let heldReads = 0;
  let csrfToken = "cloud-session-a";
  let requireCurrentReauthentication = false;
  let requireKeyListReauthentication = false;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
      const url = new URL(route.request().url());
      const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      const session = () => ({ actorId: "personal-user", displayName: "Personal User", permissions: [], csrfToken, expiresAt: "2099-01-01T00:00:00Z" });
      if (url.pathname === "/api/v2/auth/session") return json(session());
      if (url.pathname === "/api/v2/auth/context") return json({ csrfToken: "challenge" });
      if (url.pathname === "/api/v2/auth/login") { csrfToken = "cloud-session-b"; return json(session()); }
      if (url.pathname === "/api/v2/auth/logout") return route.fulfill({ status: 204 });
      if (url.pathname === "/api/v2/gateway/keys") {
        return requireKeyListReauthentication ? json({ code: "REAUTHENTICATION_REQUIRED" }, 401)
          : json({ items: [canonicalKey], total: "1", page: 1, pageSize: 20, pages: 1 });
      }
      if (url.pathname === `/api/v2/gateway/keys/${canonicalKey.id}`) {
        return requireCurrentReauthentication ? json({ code: "REAUTHENTICATION_REQUIRED" }, 401) : json(canonicalKey);
      }
      if (url.pathname.endsWith("/usage") || url.pathname.endsWith("/usage-summary")) {
        if (url.searchParams.get("period") === "week" && csrfToken === "cloud-session-a") {
          heldReads++;
          if (heldReads === 2) held.resolve();
          await release.promise;
          return json({ code: "REAUTHENTICATION_REQUIRED" }, 401);
        }
        if (requireCurrentReauthentication && url.pathname.endsWith("/usage")) return json({ code: "REAUTHENTICATION_REQUIRED" }, 401);
        if (url.pathname.endsWith("/usage-summary")) return json({ totalRequests: "7", totalInputTokens: "70", totalOutputTokens: "14", totalTokens: "84", totalActualCostUSDMicros: "9007199254740993" });
        return json({ items: [{ apiKeyId: canonicalKey.id, requestId: "current-session-request", createdAt: "2026-10-16T00:00:00Z", model: "test-model", inboundEndpoint: "/v1/responses", requestType: "sync", inputTokens: "10", outputTokens: "2", cacheCreationTokens: "0", cacheReadTokens: "0", actualCostUSDMicros: "9223372036854775807", durationMs: "0", firstTokenMs: "0" }], total: "1", page: 1, pageSize: 20, pages: 1 });
      }
      return json({ code: "DEPENDENCY_UNAVAILABLE" }, 503);
    });
    await page.goto(`${demo.origin}/console/api/usage`, { waitUntil: "networkidle" });
    await requestEntry(page, "current-session-request").waitFor();
    assert.equal(await requestEntry(page, "current-session-request").locator(".usage-cost").textContent(), "$9,223,372,036,854.78");
    await page.locator(".usage-summary-strip").getByText("$9,007,199,254.74", { exact: true }).waitFor();
    await page.getByRole("radio", { name: "本周", exact: true }).click();
    await held.promise;
    await page.locator(".topbar-actions").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await page.waitForURL(`${demo.origin}/`);
    await page.locator(".public-nav").getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/login$/);
    await page.getByLabel("邮箱").fill("personal@example.test");
    await page.getByLabel("密码").fill("session-b-password");
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/console\/overview$/);
    await page.locator('a[href="/console/api"]').first().click();
    await page.getByRole("navigation", { name: "API 服务导航" }).getByRole("link", { name: "调用明细", exact: true }).click();
    await requestEntry(page, "current-session-request").waitFor();
    const oldResponses = [waitForUsageResponse(page, "", "week", false), waitForUsageResponse(page, "", "week", true)];
    release.resolve();
    await waitForResponsesToSettle(page, oldResponses);
    assert.equal(await page.getByText("API 密钥访问需要重新登录", { exact: true }).count(), 0);
    assert.equal(await requestEntry(page, "current-session-request").count(), 1);
    await requestEntry(page, "current-session-request").getByRole("button", { name: "查看详情", exact: true }).click();
    assert.equal(await requestEntry(page, "current-session-request").getByText("0 ms", { exact: true }).count(), 2);

    const pickerTrigger = page.getByRole("button", { name: "筛选 API 密钥", exact: true });
    const picker = page.getByRole("dialog", { name: "筛选 API 密钥" });
    await pickerTrigger.click();
    await picker.getByRole("button", { name: new RegExp(canonicalKey.name) }).click();
    await requestEntry(page, "current-session-request").waitFor();

    const expectedRedirect = `/login?redirect=${encodeURIComponent(`/console/api/usage?keyId=${canonicalKey.id}`)}`;
    requireCurrentReauthentication = true;
    await page.getByRole("radio", { name: "今日", exact: true }).click();
    await page.getByText("API 密钥访问需要重新登录", { exact: true }).waitFor();
    assert.equal(await page.getByRole("link", { name: "重新登录", exact: true }).getAttribute("href"), expectedRedirect);
    await page.locator(".usage-summary-strip").getByText("7", { exact: true }).waitFor({ timeout: 3000 });
    // Detail revalidation uses the same typed credential code when refreshing the selected Key.
    await page.getByRole("main").getByRole("button", { name: "刷新", exact: true }).click();
    await page.getByText("API 密钥访问需要重新登录", { exact: true }).waitFor();

    // Usage/detail reauthentication alone must not add a warning to a healthy picker.
    await pickerTrigger.click();
    await picker.getByRole("button", { name: new RegExp(canonicalKey.name) }).waitFor();
    assert.equal(await picker.getByRole("link", { name: "重新登录", exact: true }).count(), 0);
    await page.keyboard.press("Escape");
    await picker.waitFor({ state: "hidden" });
    await page.getByText("API 密钥访问需要重新登录", { exact: true }).waitFor();

    // A rejected Key-list read must expose reauthentication inside the focus trap.
    requireKeyListReauthentication = true;
    const rejectedKeys = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/v2/gateway/keys" && response.status() === 401);
    await pickerTrigger.click();
    await waitForResponsesToSettle(page, [rejectedKeys]);
    const login = picker.getByRole("link", { name: "重新登录", exact: true });
    assert.equal(await login.count(), 1, "Key picker must contain an actionable reauthentication link");
    await login.click({ trial: true });
    assert.equal(await login.getAttribute("href"), expectedRedirect);
    assert.equal(await picker.getByRole("alert").filter({ hasText: "API 密钥访问需要重新登录" }).count(), 1);
    assert.equal(await page.getByText("API 密钥访问需要重新登录", { exact: true }).count(), 1);
    assert.equal(await picker.getByText("暂时无法读取 API 密钥，请稍后重试。", { exact: true }).count(), 0);
    assert.equal(await picker.getByRole("button", { name: "重试", exact: true }).count(), 0);
    await picker.getByLabel("搜索 API 密钥").click();
    await page.keyboard.press("Tab");
    assert.equal(await picker.getByRole("button", { name: "搜索", exact: true }).evaluate((node) => node === document.activeElement), true);
    await page.keyboard.press("Tab");
    assert.equal(await login.evaluate((node) => node === document.activeElement), true);
    await page.keyboard.press("Enter");
    await page.waitForURL(`${demo.origin}${expectedRedirect}`);
  } finally {
    release.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Keys table separates actual spend from unlimited quota, sorts by column header, and deep-links drawer to usage filter", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const unlimitedKey = {
    ...canonicalKey,
    id: "101",
    name: "Alpha Unlimited Key",
    groupId: "3",
    manageable: true,
    deletable: true,
    quotaUSDMicros: "0",
    quotaUsedUSDMicros: "0",
    todayActualCostUSDMicros: "150000",
    totalActualCostUSDMicros: "2450000"
  };
  const cappedKey = {
    ...canonicalKey,
    id: "102",
    name: "GitHub Capped Key",
    groupId: "3",
    manageable: true,
    deletable: true,
    quotaUSDMicros: "10000000",
    quotaUsedUSDMicros: "620000",
    todayActualCostUSDMicros: "20000",
    totalActualCostUSDMicros: "620000"
  };

  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
      const url = new URL(route.request().url());
      const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (url.pathname === "/api/v2/auth/session") {
        return json({ actorId: "personal-user", displayName: "Personal User", permissions: [], csrfToken: "csrf-sort", expiresAt: "2099-01-01T00:00:00Z" });
      }
      if (url.pathname === "/api/v2/gateway/endpoint") {
        return json({ source: "gateway", status: "available", available: true, fetchedAt: "2026-10-16T00:00:00Z", data: { baseUrl: "https://gateway.medopl.com/v1" } });
      }
      if (url.pathname === "/api/v2/gateway/groups") {
        return json({ items: [{ id: "3", name: "Main Pool", description: "", platform: "openai", rateMultiplier: 1, subscriptionType: "standard", status: "active" }], total: 1 });
      }
      if (url.pathname === "/api/v2/gateway/keys") {
        return json({ items: [cappedKey, unlimitedKey], total: "2", page: 1, pageSize: 20, pages: 1 });
      }
      if (url.pathname === `/api/v2/gateway/keys/${unlimitedKey.id}`) return json(unlimitedKey);
      if (url.pathname === `/api/v2/gateway/keys/${cappedKey.id}`) return json(cappedKey);
      if (url.pathname === `/api/v2/gateway/keys/${unlimitedKey.id}/usage-summary`) {
        return json({ totalRequests: "15", totalInputTokens: "1500", totalOutputTokens: "500", totalTokens: "2000", totalActualCostUSDMicros: "2450000" });
      }
      if (url.pathname === `/api/v2/gateway/keys/${unlimitedKey.id}/usage`) {
        return json({ items: [{ apiKeyId: unlimitedKey.id, requestId: "req-alpha-1", createdAt: "2026-10-16T00:00:00Z", model: "gpt-5.4", inboundEndpoint: "/v1/responses", requestType: "sync", inputTokens: "1500", outputTokens: "500", cacheCreationTokens: "0", cacheReadTokens: "0", actualCostUSDMicros: "2450000" }], total: "1", page: 1, pageSize: 20, pages: 1 });
      }
      if (url.pathname === "/api/v2/gateway/usage-summary") {
        return json({ totalRequests: "24", totalInputTokens: "2400", totalOutputTokens: "800", totalTokens: "3200", totalActualCostUSDMicros: "3070000" });
      }
      if (url.pathname === "/api/v2/gateway/usage") {
        return json({ items: [{ apiKeyId: unlimitedKey.id, requestId: "req-all-1", createdAt: "2026-10-16T00:00:00Z", model: "gpt-5.4", inboundEndpoint: "/v1/responses", requestType: "sync", inputTokens: "1500", outputTokens: "500", cacheCreationTokens: "0", cacheReadTokens: "0", actualCostUSDMicros: "2450000" }], total: "1", page: 1, pageSize: 20, pages: 1 });
      }
      return json({ code: "DEPENDENCY_UNAVAILABLE" }, 503);
    });

    await page.goto(`${demo.origin}/console/api/keys`, { waitUntil: "networkidle" });
    const unlimitedRow = page.locator(".keys-table tbody tr").filter({ hasText: "Alpha Unlimited Key" });
    const cappedRow = page.locator(".keys-table tbody tr").filter({ hasText: "GitHub Capped Key" });
    await unlimitedRow.waitFor({ state: "visible" });
    await cappedRow.waitFor({ state: "visible" });

    // Unlimited key displays real spend ($2.45 / 今日 $0.15) and "不限额" without misleading "已用 $0.00".
    await unlimitedRow.getByText("$2.45", { exact: true }).waitFor({ state: "visible" });
    await unlimitedRow.getByText("今日 $0.15", { exact: true }).waitFor({ state: "visible" });
    await unlimitedRow.getByText("不限额", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await unlimitedRow.getByText(/已用/).count(), 0);
    await cappedRow.getByText("$10.00", { exact: true }).waitFor({ state: "visible" });
    await cappedRow.getByText("已用 $0.62", { exact: true }).waitFor({ state: "visible" });

    // Clickable column header sorting toggles descending -> ascending on actual spend.
    const spendSortButton = page.locator(".keys-table thead").getByRole("button", { name: "累计 / 今日消费", exact: true });
    await spendSortButton.click();
    assert.equal(await spendSortButton.locator("..").getAttribute("aria-sort"), "descending");
    assert.deepEqual(
      await page.locator(".keys-table tbody tr .keys-name-trigger strong").allTextContents(),
      ["Alpha Unlimited Key", "GitHub Capped Key"]
    );
    await spendSortButton.click();
    assert.equal(await spendSortButton.locator("..").getAttribute("aria-sort"), "ascending");
    assert.deepEqual(
      await page.locator(".keys-table tbody tr .keys-name-trigger strong").allTextContents(),
      ["GitHub Capped Key", "Alpha Unlimited Key"]
    );

    // Open right-side inspector drawer and jump directly to filtered usage details.
    await unlimitedRow.getByRole("button", { name: "Alpha Unlimited Key", exact: true }).click();
    const drawer = page.getByRole("dialog", { name: "API 密钥详情", exact: true });
    await drawer.waitFor({ state: "visible" });
    await drawer.getByText("累计真实消费", { exact: true }).waitFor({ state: "visible" });
    await drawer.getByRole("button", { name: "查看调用明细", exact: true }).click();

    await page.waitForURL(/\/console\/api\/usage\?keyId=101$/);
    await page.locator(".gateway-usage-current-key").getByText("Alpha Unlimited Key", { exact: true }).waitFor({ state: "visible" });
    await requestEntry(page, "req-alpha-1").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("15", { exact: true }).waitFor({ state: "visible" });

    // Reset filter back to All Keys.
    await page.getByRole("button", { name: "全部密钥", exact: true }).click();
    await page.locator(".gateway-usage-current-key").getByText("全部 API 密钥", { exact: true }).waitFor({ state: "visible" });
    await requestEntry(page, "req-all-1").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("24", { exact: true }).waitFor({ state: "visible" });
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage enables historical month archive selector, all-history period, apiKeyName and CSV export when usage_archive_export is enabled", { timeout: 120_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const exportRequests: string[] = [];
  const activeKey: GatewayKeySummaryDTO = {
    id: "101",
    name: "Current Alpha Key",
    groupId: "3",
    status: "active",
    kind: "general",
    manageable: true,
    deletable: false,
    ipWhitelist: [],
    ipBlacklist: [],
    quotaUsdMicros: 0,
    quotaUsedUsdMicros: 2_450_000,
    todayActualCostUsdMicros: 150_000,
    totalActualCostUsdMicros: 2_450_000,
    rateLimit5hUsdMicros: 0,
    rateLimit1dUsdMicros: 0,
    rateLimit7dUsdMicros: 0,
    usage5hUsdMicros: 0,
    usage1dUsdMicros: 150_000,
    usage7dUsdMicros: 900_000,
    currentConcurrency: 0,
    lastUsedAt: "2026-12-01T10:00:00Z",
    lastUsedIp: null,
    expiresAt: null,
    createdAt: "2026-10-01T00:00:00Z",
    updatedAt: "2026-12-01T10:00:00Z"
  };

  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
      const url = new URL(route.request().url());
      const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (url.pathname === "/api/v2/auth/session") {
        return json({ actorId: "personal-user", displayName: "Personal User", permissions: [], csrfToken: "csrf-archive", expiresAt: "2099-01-01T00:00:00Z" });
      }
      if (url.pathname === "/api/v2/runtime/features") {
        return json({ features: { usage_archive_export: true, announcements: true, workspaces_and_agents: true }, entries: [] });
      }
      if (url.pathname === "/api/v2/gateway/keys") {
        return json({ items: [wireKey(activeKey)], total: "1", page: 1, pageSize: 20, pages: 1 });
      }
      if (url.pathname === "/api/v2/gateway/usage/months") {
        return json({ currentMonth: "2026-12", archivedMonths: ["2026-11", "2026-10"] });
      }
      if (url.pathname === "/api/v2/gateway/usage-summary") {
        const period = url.searchParams.get("period") || "month";
        const count = period === "all" ? "42" : period === "2026-10" ? "18" : "5";
        return json({ totalRequests: count, totalInputTokens: "1000", totalOutputTokens: "200", totalTokens: "1200", totalActualCostUSDMicros: "500000" });
      }
      if (url.pathname === "/api/v2/gateway/usage") {
        const period = url.searchParams.get("period") || "month";
        const requestId = period === "all" ? "req-all-history" : period === "2026-10" ? "req-2026-10" : "req-current-month";
        return json({
          items: [{
            apiKeyId: "999",
            apiKeyName: "已注销历史密钥",
            requestId,
            createdAt: "2026-10-15T12:00:00Z",
            model: "gpt-5.4",
            inboundEndpoint: "/v1/responses",
            requestType: "stream",
            inputTokens: "800",
            outputTokens: "200",
            cacheCreationTokens: "0",
            cacheReadTokens: "0",
            actualCostUSDMicros: "500000"
          }],
          total: "1",
          page: 1,
          pageSize: 20,
          pages: 1
        });
      }
      if (url.pathname === "/api/v2/gateway/usage/export") {
        exportRequests.push(url.search);
        return route.fulfill({
          status: 200,
          headers: {
            "Content-Type": "text/csv; charset=utf-8",
            "Content-Disposition": 'attachment; filename="gateway-usage-2026-10.csv"'
          },
          body: "\ufeff时间,API 密钥,模型\n2026-10-15 20:00:00,已注销历史密钥,gpt-5.4\n"
        });
      }
      return json({ code: "DEPENDENCY_UNAVAILABLE" }, 503);
    });

    await page.goto(`${demo.origin}/console/api/usage`, { waitUntil: "domcontentloaded" });
    await page.getByRole("button", { name: "导出账单 CSV", exact: true }).waitFor({ state: "visible" });
    await page.getByRole("radio", { name: "全部历史", exact: true }).waitFor({ state: "visible" });
    await requestEntry(page, "req-current-month").waitFor({ state: "visible" });
    await page.locator(".request-table-desktop").getByText("已注销历史密钥", { exact: true }).waitFor({ state: "visible" });

    // Switch to all-history period.
    const allSettled = waitForResponsesToSettle(page, [
      waitForUsageResponse(page, "", "all", true),
      waitForUsageResponse(page, "", "all", false)
    ]);
    await page.getByRole("radio", { name: "全部历史", exact: true }).click();
    await allSettled;
    await requestEntry(page, "req-all-history").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("42", { exact: true }).waitFor({ state: "visible" });

    // Select an archived YYYY-MM month from the dropdown.
    const octSettled = waitForResponsesToSettle(page, [
      waitForUsageResponse(page, "", "2026-10", true),
      waitForUsageResponse(page, "", "2026-10", false)
    ]);
    await page.locator(".gateway-usage-period-controls .console-select").getByRole("button").click();
    await page.getByRole("option", { name: "2026-10", exact: true }).click();
    await octSettled;
    await requestEntry(page, "req-2026-10").waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("18", { exact: true }).waitFor({ state: "visible" });

    // Trigger CSV export and verify downloaded filename + request query.
    const [download] = await Promise.all([
      page.waitForEvent("download"),
      page.getByRole("button", { name: "导出账单 CSV", exact: true }).click()
    ]);
    assert.equal(download.suggestedFilename(), "gateway-usage-2026-10.csv");
    assert.deepEqual(exportRequests, ["?period=2026-10"]);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway usage keeps archive and export controls hidden when usage_archive_export is disabled", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
      const url = new URL(route.request().url());
      const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (url.pathname === "/api/v2/auth/session") {
        return json({ actorId: "personal-user", displayName: "Personal User", permissions: [], csrfToken: "csrf-no-archive", expiresAt: "2099-01-01T00:00:00Z" });
      }
      if (url.pathname === "/api/v2/runtime/features") {
        return json({ features: { usage_archive_export: false, announcements: true, workspaces_and_agents: true }, entries: [] });
      }
      if (url.pathname === "/api/v2/gateway/keys") {
        return json({ items: [wireKeyPage(populatedKeys).items[0]], total: "1", page: 1, pageSize: 20, pages: 1 });
      }
      if (url.pathname === "/api/v2/gateway/usage-summary") {
        return json({ totalRequests: "3", totalInputTokens: "30", totalOutputTokens: "6", totalTokens: "36", totalActualCostUSDMicros: "3000" });
      }
      if (url.pathname === "/api/v2/gateway/usage") {
        return json(wireUsagePage(usagePage("month")));
      }
      return json({ code: "DEPENDENCY_UNAVAILABLE" }, 503);
    });

    await page.goto(`${demo.origin}/console/api/usage`, { waitUntil: "domcontentloaded" });
    await page.getByRole("radio", { name: "本月", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "导出账单 CSV", exact: true }).count(), 0);
    assert.equal(await page.getByRole("radio", { name: "全部历史", exact: true }).count(), 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});

