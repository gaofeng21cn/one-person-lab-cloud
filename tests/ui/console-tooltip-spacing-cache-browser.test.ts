import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import {
  cloudBrowserSession,
  cloudGatewayKey,
  cloudOperatorSession,
  cloudUsageSummary,
  fulfillJson,
  routeCloudConsole
} from "./cloud-browser-session.ts";

function deferred<T = void>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

async function login(page: Page, origin: string, email = CONSOLE_DEMO_CREDENTIALS.customer.email, password = CONSOLE_DEMO_CREDENTIALS.customer.password) {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(email);
  await page.getByLabel("密码").fill(password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

test("Header tooltips render above the sticky topbar and hide when version popover opens", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      session: cloudOperatorSession,
      overrides: [
        async (route: Route, path: string, method: string) => {
          if (path === "/api/v2/admin/system/update-status" && method === "GET") {
            await fulfillJson(route, {
              currentVersion: "v0.1.37",
              currentSha: "4f4b6f0a",
              buildType: "release",
              updateMode: "github_workflow",
              latestVersion: "v0.1.37",
              hasUpdate: false,
              cached: false,
              needRestart: false,
              backupAvailable: false,
              rollbackVersions: []
            });
            return true;
          }
          return false;
        }
      ]
    });

    await login(page, demo.origin, cloudOperatorSession.displayName, "operator-password");
    await page.goto(`${demo.origin}/admin/overview`, { waitUntil: "domcontentloaded" });
    const trigger = page.locator(".admin-version-trigger");
    await trigger.getByText("v0.1.37", { exact: true }).waitFor({ state: "visible" });

    await trigger.hover();
    const tooltip = page.locator('[role="tooltip"]').filter({ hasText: "系统版本与升级" });
    await tooltip.waitFor({ state: "visible" });

    const stacking = await tooltip.evaluate((node) => {
      const wrapper = node.closest<HTMLElement>("[data-radix-popper-content-wrapper]");
      const topbar = document.querySelector<HTMLElement>(".topbar");
      if (!wrapper || !topbar) return null;
      const wrapperStyle = getComputedStyle(wrapper);
      const topbarStyle = getComputedStyle(topbar);
      const rect = node.getBoundingClientRect();
      const topHit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + Math.min(8, rect.height / 2));
      const centerHit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
      return {
        wrapperZ: Number(wrapperStyle.zIndex),
        topbarZ: Number(topbarStyle.zIndex),
        topHitsTooltip: Boolean(topHit && (wrapper.contains(topHit) || wrapper === topHit)),
        centerHitsTooltip: Boolean(centerHit && (wrapper.contains(centerHit) || wrapper === centerHit)),
        topHitTag: topHit?.className || topHit?.tagName || "null"
      };
    });

    assert.ok(stacking, "tooltip wrapper and topbar must exist");
    assert.ok(Number.isFinite(stacking.wrapperZ) && stacking.wrapperZ >= 200, `expected wrapper z-index >= 200, got ${stacking.wrapperZ}`);
    assert.ok(stacking.wrapperZ > stacking.topbarZ, `expected tooltip z-index (${stacking.wrapperZ}) > topbar (${stacking.topbarZ})`);
    assert.equal(stacking.topHitsTooltip, true, `tooltip top edge was covered by ${stacking.topHitTag}`);
    assert.equal(stacking.centerHitsTooltip, true, "tooltip center must not be covered by topbar");

    await trigger.click();
    await page.locator(".admin-version-popover").waitFor({ state: "visible" });
    await page.waitForFunction(() => document.querySelectorAll('[role="tooltip"]').length === 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("OPL Gateway loading spinners maintain panel clearance and gap instead of hugging borders", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const releaseEndpoint = deferred();
  const releaseHistory = deferred();
  let holdGatewayReads = false;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      overrides: [
        async (route: Route, path: string) => {
          if (!holdGatewayReads) return false;
          if (path === "/api/v2/gateway/endpoint") {
            await releaseEndpoint.promise;
            return false;
          }
          if (path === "/api/v2/gateway/balance-history") {
            await releaseHistory.promise;
            return false;
          }
          return false;
        }
      ]
    });

    await login(page, demo.origin);
    holdGatewayReads = true;
    await page.locator(".side-nav").getByRole("link", { name: "OPL Gateway", exact: true }).click();
    await page.waitForURL(/\/console\/api$/);

    const loadingStates = page.locator(".panel > .source-loading");
    await loadingStates.first().waitFor({ state: "visible" });
    const count = await loadingStates.count();
    assert.ok(count >= 2, `expected at least 2 loading panels on OPL Gateway, got ${count}`);

    for (let i = 0; i < count; i += 1) {
      const metrics = await loadingStates.nth(i).evaluate((el) => {
        const panel = el.closest<HTMLElement>(".panel");
        const title = panel?.querySelector<HTMLElement>(".panel-title");
        const spinner = el.querySelector<HTMLElement>(".spinner");
        if (!panel || !spinner) return null;
        const panelRect = panel.getBoundingClientRect();
        const titleRect = title?.getBoundingClientRect();
        const loadRect = el.getBoundingClientRect();
        const spinnerRect = spinner.getBoundingClientRect();
        const topBoundary = titleRect ? titleRect.bottom : panelRect.top;
        return {
          height: loadRect.height,
          columnGap: Number.parseFloat(getComputedStyle(el).columnGap || getComputedStyle(el).gap || "0"),
          leftClearance: spinnerRect.left - panelRect.left,
          topClearance: spinnerRect.top - topBoundary,
          bottomClearance: panelRect.bottom - spinnerRect.bottom
        };
      });
      assert.ok(metrics, `loading panel ${i} geometry missing`);
      assert.ok(metrics.height >= 80, `expected loading container height >= 80px, got ${metrics.height}`);
      assert.ok(metrics.columnGap >= 8, `expected spinner-to-text gap >= 8px, got ${metrics.columnGap}`);
      assert.ok(metrics.leftClearance >= 12, `spinner hugged left border (${metrics.leftClearance}px)`);
      assert.ok(metrics.topClearance >= 12, `spinner hugged header/table top border (${metrics.topClearance}px)`);
      assert.ok(metrics.bottomClearance >= 12, `spinner hugged bottom border (${metrics.bottomClearance}px)`);
    }

    releaseEndpoint.resolve();
    releaseHistory.resolve();
    await page.locator(".api-endpoint-row code").getByText("https://api.example.invalid", { exact: true }).waitFor({ state: "visible" });
  } finally {
    releaseEndpoint.resolve();
    releaseHistory.resolve();
    await browser.close();
    await demo.close();
  }
});

test("SWR in-memory cache renders cached Gateway views immediately, updates in-place, writes zero storage, and clears on logout", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let keysPhase: "initial" | "hold_update" | "after_logout" = "initial";
  let usagePhase: "initial" | "hold_update" = "initial";
  const releaseKeysUpdate = deferred();
  const keysRevalidationStarted = deferred();
  const releaseUsageUpdate = deferred();
  const usageRevalidationStarted = deferred();
  const releaseLogoutKeys = deferred();
  const logoutKeysStarted = deferred();

  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      overrides: [
        async (route: Route, path: string, method: string) => {
          if (path === "/api/v2/gateway/keys" && method === "GET") {
            if (keysPhase === "initial") {
              await fulfillJson(route, {
                items: [{ ...cloudGatewayKey, name: "Initial Cached Key" }],
                total: "1",
                page: 1,
                pageSize: 20,
                pages: 1
              });
              return true;
            }
            if (keysPhase === "hold_update") {
              keysRevalidationStarted.resolve();
              await releaseKeysUpdate.promise;
              await fulfillJson(route, {
                items: [{ ...cloudGatewayKey, name: "Updated Live Key" }],
                total: "1",
                page: 1,
                pageSize: 20,
                pages: 1
              });
              return true;
            }
            logoutKeysStarted.resolve();
            await releaseLogoutKeys.promise;
            await fulfillJson(route, {
              items: [{ ...cloudGatewayKey, name: "Second Session Key" }],
              total: "1",
              page: 1,
              pageSize: 20,
              pages: 1
            });
            return true;
          }

          if (path === `/api/v2/gateway/keys/${cloudGatewayKey.id}` && method === "GET") {
            const name = keysPhase === "initial" ? "Initial Cached Key" : "Updated Live Key";
            await fulfillJson(route, { ...cloudGatewayKey, name });
            return true;
          }

          if ((path === "/api/v2/gateway/usage-summary" || path === `/api/v2/gateway/keys/${cloudGatewayKey.id}/usage-summary`) && method === "GET") {
            if (usagePhase === "hold_update") {
              usageRevalidationStarted.resolve();
              await releaseUsageUpdate.promise;
              await fulfillJson(route, { ...cloudUsageSummary, totalRequests: "21" });
              return true;
            }
            await fulfillJson(route, { ...cloudUsageSummary, totalRequests: "7" });
            return true;
          }

          if ((path === "/api/v2/gateway/usage" || path === `/api/v2/gateway/keys/${cloudGatewayKey.id}/usage`) && method === "GET") {
            if (usagePhase === "hold_update") {
              await releaseUsageUpdate.promise;
              await fulfillJson(route, {
                items: [{
                  apiKeyId: cloudGatewayKey.id,
                  requestId: "req-live-v2",
                  createdAt: "2026-08-27T01:00:00Z",
                  model: "gpt-5.4",
                  inboundEndpoint: "/v1/responses",
                  requestType: "sync",
                  inputTokens: "100",
                  outputTokens: "50",
                  cacheCreationTokens: "0",
                  cacheReadTokens: "0",
                  actualCostUSDMicros: "5000",
                  durationMs: "120",
                  firstTokenMs: "30"
                }],
                total: "1",
                page: 1,
                pageSize: 20,
                pages: 1
              });
              return true;
            }
            await fulfillJson(route, {
              items: [{
                apiKeyId: cloudGatewayKey.id,
                requestId: "req-cached-v1",
                createdAt: "2026-08-27T00:00:00Z",
                model: "gpt-5.2",
                inboundEndpoint: "/v1/responses",
                requestType: "sync",
                inputTokens: "40",
                outputTokens: "20",
                cacheCreationTokens: "0",
                cacheReadTokens: "0",
                actualCostUSDMicros: "2000",
                durationMs: "90",
                firstTokenMs: "20"
              }],
              total: "1",
              page: 1,
              pageSize: 20,
              pages: 1
            });
            return true;
          }
          return false;
        }
      ]
    });

    await login(page, demo.origin);
    await page.locator(".side-nav").getByRole("link", { name: "OPL Gateway", exact: true }).click();
    await page.waitForURL(/\/console\/api$/);

    const tabs = page.getByRole("navigation", { name: "API 服务导航" });
    await tabs.getByRole("link", { name: "API 密钥", exact: true }).click();
    await page.waitForURL(/\/console\/api\/keys$/);
    await page.locator(".keys-table").getByText("Initial Cached Key", { exact: true }).waitFor({ state: "visible" });

    await tabs.getByRole("link", { name: "调用明细", exact: true }).click();
    await page.waitForURL(/\/console\/api\/usage$/);
    await page.locator('[data-request-id="req-cached-v1"]').waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("7", { exact: true }).waitFor({ state: "visible" });

    // Revisit API Keys while revalidation is held -> cached key shows with zero loading spinner.
    await tabs.getByRole("link", { name: "概览与接入", exact: true }).click();
    await page.waitForURL(/\/console\/api$/);
    keysPhase = "hold_update";
    await tabs.getByRole("link", { name: "API 密钥", exact: true }).click();
    await page.waitForURL(/\/console\/api\/keys$/);
    await keysRevalidationStarted.promise;
    assert.equal(await page.locator(".keys-table").getByText("Initial Cached Key", { exact: true }).count(), 1);
    assert.equal(await page.locator(".keys-results .source-loading").count(), 0);

    releaseKeysUpdate.resolve();
    await page.locator(".keys-table").getByText("Updated Live Key", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.locator(".keys-table").getByText("Initial Cached Key", { exact: true }).count(), 0);

    // Revisit Usage while revalidation is held -> cached rows stay visible (no confirming spinner), then replace in-place.
    usagePhase = "hold_update";
    await tabs.getByRole("link", { name: "调用明细", exact: true }).click();
    await page.waitForURL(/\/console\/api\/usage$/);
    await usageRevalidationStarted.promise;
    assert.equal(await page.locator('[data-request-id="req-cached-v1"]').count(), 1);
    assert.equal(await page.getByText("正在确认当前 API 密钥", { exact: true }).count(), 0);

    releaseUsageUpdate.resolve();
    await page.locator('[data-request-id="req-live-v2"]').waitFor({ state: "visible" });
    await page.locator(".usage-summary-strip").getByText("21", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.locator('[data-request-id="req-cached-v1"]').count(), 0);

    // Zero browser storage persistence for view cache.
    assert.deepEqual(
      await page.evaluate(() => ({ local: localStorage.length, session: Object.keys(sessionStorage).length })),
      { local: 0, session: 0 }
    );

    // Logout must clear the in-memory view cache.
    await page.locator(".topbar-actions").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await page.waitForURL(`${demo.origin}/`);

    keysPhase = "after_logout";
    await login(page, demo.origin, cloudBrowserSession.displayName, "password");
    await page.goto(`${demo.origin}/console/api/keys`, { waitUntil: "domcontentloaded" });
    await logoutKeysStarted.promise;
    assert.equal(await page.getByText("Updated Live Key", { exact: true }).count(), 0);
    await page.locator(".keys-results .source-loading").waitFor({ state: "visible" });

    releaseLogoutKeys.resolve();
    await page.locator(".keys-table").getByText("Second Session Key", { exact: true }).waitFor({ state: "visible" });
  } finally {
    releaseKeysUpdate.resolve();
    releaseUsageUpdate.resolve();
    releaseLogoutKeys.resolve();
    await browser.close();
    await demo.close();
  }
});
