import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import type {
  GatewayAccountUsageSummaryDTO,
  GatewayBalanceHistoryPageDTO,
  GatewayEndpointDTO,
  GatewayWallet
} from "../../apps/console-ui/src/api/dtos.ts";
import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { routeCloudConsole } from "./cloud-browser-session.ts";

const fetchedAt = "2026-08-27T00:00:00Z";

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => { resolve = done; });
  return { promise, resolve };
}

// The Gateway owner answers every customer Gateway read on the BFF. The wallet
// and the usage summary are the owner's own readbacks; the balance history and
// the public endpoint are source envelopes.
function walletReadback(balanceUSDMicros: string) {
  return { source: "gateway", status: "available", currency: "USD", balanceUSDMicros, fetchedAt };
}

function usageReadback() {
  return {
    totalRequests: "17",
    totalInputTokens: "170",
    totalOutputTokens: "34",
    totalTokens: "204",
    totalActualCostUSDMicros: "125000"
  };
}

function balanceHistory(page: number, type = `balance-page-${page}`): GatewayBalanceHistoryPageDTO {
  return {
    items: [{
      type,
      valueUsdMicros: "1000000",
      status: "used",
      usedAt: fetchedAt,
      createdAt: fetchedAt
    }],
    total: 41,
    page,
    pageSize: 20,
    pages: 3
  };
}

function envelope<T>(data: T) {
  return { source: "gateway", status: "available", available: true, fetchedAt, data };
}

const endpoint: GatewayEndpointDTO = { baseUrl: "https://gateway.read-owner.example/v1" };

async function login(page: Page, origin: string) {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

async function settle(page: Page) {
  await page.evaluate(() => new Promise<void>((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  }));
}

test("Gateway Account Read settles API overview projections independently", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      overrides: [
        async (route: Route, path: string) => {
          if (path === "/api/v2/gateway/endpoint") {
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(endpoint)) });
            return true;
          }
          if (path === "/api/v2/gateway/balance-history") {
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(1))) });
            return true;
          }
          if (path === "/api/v2/usage/summary") {
            await route.abort("failed");
            return true;
          }
          return false;
        }
      ]
    });
    await login(page, demo.origin);

    await page.goto(`${demo.origin}/console/api`, { waitUntil: "domcontentloaded" });
    await page.locator(".api-endpoint-row code").getByText(endpoint.baseUrl, { exact: true }).waitFor({ state: "visible" });
    await page.getByText("待确认", { exact: true }).first().waitFor({ state: "visible" });

    const metrics = page.locator(".spend-strip strong");
    assert.notEqual(await metrics.nth(0).textContent(), "暂不可用");
    assert.equal(await metrics.nth(1).textContent(), "暂不可用");
    assert.equal(await metrics.nth(2).textContent(), "暂不可用");
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Gateway Account Read rejects wallet and history completions from an earlier route activation", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const oldWalletHeld = deferred();
  const oldHistoryHeld = deferred();
  const releaseOldReads = deferred();
  const oldWalletSettled = deferred();
  const oldHistorySettled = deferred();
  let walletReads = 0;
  let historyReads = 0;
  let onApiRoute = false;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      overrides: [
        async (route: Route, path: string) => {
          if (path === "/api/v2/wallet") {
            walletReads += 1;
            if (onApiRoute && walletReads === 1) {
              oldWalletHeld.resolve();
              await releaseOldReads.promise;
              await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(walletReadback("111000000")) });
              oldWalletSettled.resolve();
              return true;
            }
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(walletReadback("222000000")) });
            return true;
          }
          if (path === "/api/v2/gateway/balance-history") {
            historyReads += 1;
            if (onApiRoute && historyReads === 1) {
              oldHistoryHeld.resolve();
              await releaseOldReads.promise;
              await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(1, "stale-route-history"))) });
              oldHistorySettled.resolve();
              return true;
            }
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(1, "fresh-route-history"))) });
            return true;
          }
          return false;
        }
      ]
    });
    await login(page, demo.origin);
    // The overview reads the wallet too. Let it settle before the API route is
    // measured, so the overview's answer is not counted against it.
    await page.getByText("$222.00", { exact: true }).first().waitFor({ state: "visible" });
    await settle(page);
    walletReads = 0;
    historyReads = 0;
    onApiRoute = true;

    await page.goto(`${demo.origin}/console/api`, { waitUntil: "domcontentloaded" });
    await Promise.all([oldWalletHeld.promise, oldHistoryHeld.promise]);
    const tabs = page.getByRole("navigation", { name: "API 服务导航" });
    await tabs.getByRole("link", { name: "调用明细", exact: true }).click();
    await page.waitForURL(/\/console\/api\/usage$/);
    await page.getByRole("navigation", { name: "API 服务导航" })
      .getByRole("link", { name: "概览与接入", exact: true }).click();
    await page.waitForURL(/\/console\/api$/);
    await page.getByText("待确认", { exact: true }).first().waitFor({ state: "visible" });
    await page.locator(".spend-strip strong").nth(0).getByText("$222.00", { exact: true }).waitFor({ state: "visible" });

    releaseOldReads.resolve();
    await Promise.all([oldWalletSettled.promise, oldHistorySettled.promise]);
    await settle(page);
    assert.equal(walletReads, 2);
    assert.equal(historyReads, 2);
    assert.equal(await page.locator(".spend-strip strong").nth(0).textContent(), "$222.00");
    assert.equal(await page.getByText("待确认", { exact: true }).count(), 1);
    assert.equal(await page.getByText("stale-route-history", { exact: true }).count(), 0);
  } finally {
    releaseOldReads.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway Account Read rejects wallet and history completions from a logged-out Session", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const oldWalletHeld = deferred();
  const oldHistoryHeld = deferred();
  const releaseOldSessionReads = deferred();
  const oldWalletSettled = deferred();
  const oldHistorySettled = deferred();
  let walletReads = 0;
  let historyReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      overrides: [
        async (route: Route, path: string) => {
          if (path === "/api/v2/wallet") {
            walletReads += 1;
            if (walletReads === 1) {
              oldWalletHeld.resolve();
              await releaseOldSessionReads.promise;
              await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(walletReadback("444000000")) });
              oldWalletSettled.resolve();
              return true;
            }
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(walletReadback("555000000")) });
            return true;
          }
          if (path === "/api/v2/gateway/balance-history") {
            historyReads += 1;
            if (historyReads === 1) {
              oldHistoryHeld.resolve();
              await releaseOldSessionReads.promise;
              await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(1, "stale-session-history"))) });
              oldHistorySettled.resolve();
              return true;
            }
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(1, "fresh-session-history"))) });
            return true;
          }
          return false;
        }
      ]
    });
    await login(page, demo.origin);

    await page.goto(`${demo.origin}/console/api`, { waitUntil: "domcontentloaded" });
    await Promise.all([oldWalletHeld.promise, oldHistoryHeld.promise]);
    await page.locator(".topbar-actions").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await page.waitForURL(`${demo.origin}/`);
    assert.equal(await page.locator(".spend-strip").count(), 0);
    assert.equal(await page.getByText("stale-session-history", { exact: true }).count(), 0);

    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/login$/);
    await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
    await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/console\/overview$/);
    await page.locator(".side-nav").getByRole("link", { name: "OPL Gateway", exact: true }).click();
    await page.waitForURL(/\/console\/api$/);
    await page.getByText("待确认", { exact: true }).first().waitFor({ state: "visible" });
    await page.locator(".spend-strip strong").nth(0).getByText("$555.00", { exact: true }).waitFor({ state: "visible" });

    releaseOldSessionReads.resolve();
    await Promise.all([oldWalletSettled.promise, oldHistorySettled.promise]);
    await settle(page);
    assert.equal(page.url(), `${demo.origin}/console/api`);
    assert.equal(await page.locator(".sidebar-account strong").textContent(), CONSOLE_DEMO_CREDENTIALS.customer.email.split("@")[0]);
    assert.match(String(await page.locator(".sidebar-account").textContent()), new RegExp(CONSOLE_DEMO_CREDENTIALS.customer.email.replace(".", "\\.")));
    assert.equal(await page.locator(".spend-strip strong").nth(0).textContent(), "$555.00");
    assert.equal(await page.getByText("待确认", { exact: true }).count(), 1);
    assert.equal(await page.getByText("stale-session-history", { exact: true }).count(), 0);
  } finally {
    releaseOldSessionReads.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway Account Read rejects an older response for the same balance page", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const firstPageTwoHeld = deferred();
  const releaseFirstPageTwo = deferred();
  const firstPageTwoSettled = deferred();
  let pageTwoRequests = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      overrides: [
        async (route: Route, path: string) => {
          if (path !== "/api/v2/gateway/balance-history") return false;
          const requestedPage = Number(new URL(route.request().url()).searchParams.get("page"));
          if (requestedPage !== 2) {
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(1))) });
            return true;
          }
          pageTwoRequests += 1;
          if (pageTwoRequests === 1) {
            firstPageTwoHeld.resolve();
            await releaseFirstPageTwo.promise;
            await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(2, "stale-page-2"))) });
            firstPageTwoSettled.resolve();
            return true;
          }
          await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(envelope(balanceHistory(2, "fresh-page-2"))) });
          return true;
        }
      ]
    });
    await login(page, demo.origin);

    await page.goto(`${demo.origin}/console/api`, { waitUntil: "domcontentloaded" });
    await page.getByText("待确认", { exact: true }).first().waitFor({ state: "visible" });
    const next = page.getByRole("navigation", { name: "余额历史分页" })
      .getByRole("button", { name: "下一页", exact: true });
    await next.click();
    await firstPageTwoHeld.promise;
    await next.click();
    await page.getByText("待确认", { exact: true }).first().waitFor({ state: "visible" });

    releaseFirstPageTwo.resolve();
    await firstPageTwoSettled.promise;
    await settle(page);
    assert.equal(pageTwoRequests, 2);
    assert.equal(await page.getByText("待确认", { exact: true }).count(), 1);
    assert.equal(await page.getByText("stale-page-2", { exact: true }).count(), 0);
  } finally {
    releaseFirstPageTwo.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Gateway Account Read follows the route plan and leaves one endpoint owner on Keys", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const reads = { wallet: 0, accountUsage: 0, balanceHistory: 0, endpoint: 0 };
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      onRequest: (method: string, path: string) => {
        if (method !== "GET") return;
        if (path === "/api/v2/wallet") reads.wallet += 1;
        if (path === "/api/v2/usage/summary") reads.accountUsage += 1;
        if (path === "/api/v2/gateway/balance-history") reads.balanceHistory += 1;
        if (path === "/api/v2/gateway/endpoint") reads.endpoint += 1;
      }
    });
    await login(page, demo.origin);
    // The overview reads the wallet and the account usage. Let those settle
    // before the route plan is measured, so a late overview answer cannot be
    // counted against the next route.
    await page.getByText("$500.00", { exact: true }).first().waitFor({ state: "visible" });
    await settle(page);

    // The launch surface reads the payer wallet only: the balance that pays
    // for a Workspace is the Tenant's, and the personal Gateway reads stay out
    // of it.
    reads.wallet = 0;
    reads.accountUsage = 0;
    reads.balanceHistory = 0;
    reads.endpoint = 0;
    await page.goto(`${demo.origin}/console/workspaces/new`, { waitUntil: "domcontentloaded" });
    await page.waitForTimeout(400);
    assert.equal(reads.accountUsage, 0);
    assert.equal(reads.balanceHistory, 0);
    assert.equal(reads.endpoint, 0);

    reads.wallet = 0;
    reads.accountUsage = 0;
    reads.balanceHistory = 0;
    reads.endpoint = 0;
    await page.goto(`${demo.origin}/console/api/usage`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "调用明细", exact: true }).waitFor({ state: "visible" });
    await settle(page);
    assert.equal(reads.wallet, 0);
    assert.equal(reads.accountUsage, 0);
    assert.equal(reads.balanceHistory, 0);
    assert.equal(reads.endpoint, 0);

    reads.wallet = 0;
    reads.accountUsage = 0;
    reads.balanceHistory = 0;
    reads.endpoint = 0;
    await page.goto(`${demo.origin}/console/api/keys`, { waitUntil: "domcontentloaded" });
    await page.locator(".keys-endpoint code").getByText("https://api.example.invalid", { exact: true }).waitFor({ state: "visible" });
    assert.equal(reads.wallet, 0);
    assert.equal(reads.accountUsage, 0);
    assert.equal(reads.balanceHistory, 0);
    assert.equal(reads.endpoint, 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});
