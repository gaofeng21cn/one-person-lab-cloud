import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { cloudAuthAnswer, cloudWorkspaceOwner } from "./cloud-browser-session.ts";

const ownerWorkspace = cloudWorkspaceOwner({ id: "ws-1", name: "Pilot Workspace" });

const walletReadback = {
  source: "gateway",
  status: "available",
  currency: "USD",
  balanceUSDMicros: "500000000",
  fetchedAt: "2026-08-27T00:00:00Z"
};

// The Console has one track: every read is addressed to the owner through the
// BFF. This answers that surface so the browser lane exercises the Cloud
// session, the Workspace owner and the Gateway owner.
async function routeCloudConsole(page: Page): Promise<string[]> {
  const requests: string[] = [];
  await page.route("**/api/v2/**", async (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    requests.push(`${request.method()} ${path}`);
    const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
    const auth = cloudAuthAnswer(path, request.method());
    if (auth) return json(auth.body, auth.status);
    if (path === "/api/v2/runtime/features" && request.method() === "GET") return json({ features: {}, entries: [] });
    if (path === "/api/v2/workspaces" && request.method() === "GET") return json({ items: [ownerWorkspace] });
    if (path === "/api/v2/workspaces/ws-1" && request.method() === "GET") return json(ownerWorkspace);
    if (path === "/api/v2/workspaces/ws-1/application-credentials/reveal" && request.method() === "POST") {
      return json({ workspaceId: "ws-1", runtimeInstanceId: "runtime-1", username: "owner", password: "workspace-secret" });
    }
    if (path === "/api/v2/workspaces/ws-1/deletion" && request.method() === "GET") return json(null);
    if (path === "/api/v2/wallet" && request.method() === "GET") return json(walletReadback);
    if (path === "/api/v2/usage/summary" && request.method() === "GET") {
      return json({ totalRequests: "1", totalInputTokens: "1", totalOutputTokens: "1", totalTokens: "3", totalActualCostUSDMicros: "1000" });
    }
    if (path === "/api/v2/announcements" && request.method() === "GET") {
      return json({ source: "gateway", status: "empty", available: true, fetchedAt: "2026-08-27T00:00:00Z", data: { items: [], page: 1, pageSize: 20, total: 0 } });
    }
    return json({ error: "unexpected_cloud_route", path }, 404);
  });
  return requests;
}

async function login(page: Page, origin: string): Promise<void> {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

async function revealCredentials(page: Page): Promise<void> {
  const panel = page.locator("section[aria-label='应用登录凭据']");
  await panel.getByRole("button", { name: "查看登录凭据", exact: true }).click();
  await panel.locator("dt", { hasText: "登录密码" }).waitFor({ state: "visible" });
}

test("Console hides secrets and rejects late account data while logout is unconfirmed", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    const page = await context.newPage();
    await routeCloudConsole(page);
    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "networkidle" });

    await revealCredentials(page);
    const passwordRow = page.locator(".workspace-credentials-list > div").filter({ hasText: "登录密码" }).first();
    const password = String(await passwordRow.locator("code").textContent());
    assert.ok(password && !password.includes("••"));

    // The Workspace owner publishes the detail the Console renders, so a late
    // owner answer is the late account data this test refuses to restore.
    const lateWorkspace = cloudWorkspaceOwner({ id: "ws-1", name: "LATE-ACCOUNT-RESULT / LATE-WORKSPACE-RESULT" });
    let releaseWorkspace: (() => void) | undefined;
    const workspaceReleased = new Promise<void>((resolve) => { releaseWorkspace = resolve; });
    let holdInitialWorkspace = true;
    let holdWorkspace: ((route: Route) => void) | undefined;
    const workspaceHeld = new Promise<Route>((resolve) => { holdWorkspace = resolve; });
    await page.route("**/api/v2/workspaces/ws-1", async (route) => {
      if (!holdInitialWorkspace) {
        await route.fallback();
        return;
      }
      holdInitialWorkspace = false;
      holdWorkspace?.(route);
      await workspaceReleased;
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(lateWorkspace)
      });
    });
    await page.getByRole("main").getByRole("button", { name: "刷新", exact: true }).click();
    await workspaceHeld;

    let releaseLogout: (() => void) | undefined;
    const logoutReleased = new Promise<void>((resolve) => { releaseLogout = resolve; });
    let holdLogout: ((route: Route) => void) | undefined;
    const logoutHeld = new Promise<Route>((resolve) => { holdLogout = resolve; });
    await page.route("**/api/v2/auth/logout", async (route) => {
      holdLogout?.(route);
      await logoutReleased;
      await route.fulfill({
        status: 503,
        contentType: "application/json",
        body: JSON.stringify({ error: "state_persist_failed" })
      });
    });
    await page.locator(".topbar-actions").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await logoutHeld;
    await page.getByRole("heading", { name: "正在安全退出", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText(password, { exact: true }).count(), 0);
    assert.equal(await page.getByText(CONSOLE_DEMO_CREDENTIALS.customer.email, { exact: true }).count(), 0);
    assert.equal(await page.getByText("Pilot Workspace", { exact: true }).count(), 0);

    releaseLogout?.();
    await page.getByRole("heading", { name: "退出未确认", exact: true }).waitFor({ state: "visible" });

    assert.match(page.url(), /\/console\/workspaces\/ws-1$/);
    assert.equal(await page.getByText(password, { exact: true }).count(), 0);
    assert.equal(await page.getByText(CONSOLE_DEMO_CREDENTIALS.customer.email, { exact: true }).count(), 0);
    assert.equal(await page.getByText("Pilot Workspace", { exact: true }).count(), 0);

    releaseWorkspace?.();
    await page.waitForFunction(() => new Promise<void>((resolve) => {
      requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
    }));
    await page.getByRole("button", { name: "重试退出", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("LATE-ACCOUNT-RESULT / LATE-WORKSPACE-RESULT", { exact: true }).count(), 0);

    await page.unroute("**/api/v2/auth/logout");
    await page.getByRole("button", { name: "重试退出", exact: true }).click();
    await page.waitForURL(new RegExp(`${demo.origin.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}/?$`));
    assert.equal(await page.getByRole("heading", { name: "退出未确认", exact: true }).count(), 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("a late login response cannot restore an account or cancel logout", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page);
    await page.addInitScript(() => {
      const originalFetch = window.fetch.bind(window);
      let holdFirstLogin = true;
      let releaseFirstLogin: (() => void) | undefined;
      Object.assign(window, {
        releaseFirstLogin: () => releaseFirstLogin?.()
      });
      window.fetch = (input, init) => {
        const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
        if (holdFirstLogin && new URL(url, window.location.origin).pathname === "/api/v2/auth/login") {
          holdFirstLogin = false;
          return new Promise<Response>((resolve) => {
            releaseFirstLogin = () => resolve(new Response(JSON.stringify({
              actorId: "user-late",
              tenantId: "acct-late",
              displayName: "late@example.com",
              role: "owner",
              permissions: [],
              csrfToken: "csrf-late",
              expiresAt: "2099-01-01T00:00:00Z"
            }), { status: 200, headers: { "content-type": "application/json" } }));
          });
        }
        return originalFetch(input, init);
      };
    });

    await page.goto(`${demo.origin}/login`, { waitUntil: "domcontentloaded" });
    await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
    await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();

    await page.getByRole("button", { name: "返回", exact: true }).click();
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.admin.email);
    await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.admin.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/console\/overview$/);
    await page.getByRole("link", { name: "OPL Gateway", exact: true }).click();
    await page.getByText("余额历史", { exact: true }).waitFor({ state: "visible" });
    await page.locator(".topbar-actions").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await page.waitForURL(`${demo.origin}/`);

    await page.evaluate(() => (window as Window & { releaseFirstLogin?: () => void }).releaseFirstLogin?.());
    await page.evaluate(() => new Promise<void>((resolve) => {
      requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
    }));
    assert.equal(page.url(), `${demo.origin}/`);
    assert.equal(await page.getByText("late@example.com", { exact: true }).count(), 0);
    assert.equal(await page.getByText(CONSOLE_DEMO_CREDENTIALS.admin.email, { exact: true }).count(), 0);
    await page.getByRole("button", { name: "登录", exact: true }).waitFor({ state: "visible" });
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("the application credentials panel rejects a late reveal and expires the secret after sixty seconds", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.clock.install();
    await routeCloudConsole(page);
    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "networkidle" });

    let releaseReveal: (() => void) | undefined;
    const revealReleased = new Promise<void>((resolve) => { releaseReveal = resolve; });
    let holdReveal: ((route: Route) => void) | undefined;
    const revealHeld = new Promise<Route>((resolve) => { holdReveal = resolve; });
    await page.route("**/api/v2/workspaces/ws-1/application-credentials/reveal", async (route) => {
      holdReveal?.(route);
      await revealReleased;
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ workspaceId: "ws-1", runtimeInstanceId: "runtime-late", username: "owner", password: "late-workspace-secret" })
      });
    });

    const panel = page.locator("section[aria-label='应用登录凭据']");
    await panel.getByRole("button", { name: "查看登录凭据", exact: true }).click();
    await revealHeld;
    // Hiding the panel aborts the pending reveal, so a late answer can never
    // restore a secret the customer already dismissed.
    await panel.getByRole("button", { name: "隐藏登录凭据", exact: true }).click();
    releaseReveal?.();
    await page.waitForFunction(() => new Promise<void>((resolve) => {
      requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
    }));
    assert.equal(await page.getByText("late-workspace-secret", { exact: true }).count(), 0);
    await page.unroute("**/api/v2/workspaces/ws-1/application-credentials/reveal");

    await revealCredentials(page);
    const passwordRow = page.locator(".workspace-credentials-list > div").filter({ hasText: "登录密码" }).first();
    const currentPassword = String(await passwordRow.locator("code").textContent());
    assert.ok(currentPassword && !currentPassword.includes("••"));
    assert.notEqual(currentPassword, "late-workspace-secret");

    // The panel counts the sixty seconds down on a one-second interval, so the
    // clock has to run the interval, not jump over it.
    await page.clock.runFor(60_000);
    await panel.getByRole("button", { name: "查看登录凭据", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText(currentPassword, { exact: true }).count(), 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});
