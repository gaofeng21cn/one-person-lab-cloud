import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { cloudWorkspaceOwner, routeCloudConsole } from "./cloud-browser-session.ts";

// The Console reads customer Workspaces from the Workspace owner. The owner
// publishes the list by cursor and the detail of one Workspace, so the browser
// lane exercises those two reads and the rules that keep a late answer from
// replacing a newer one.

function ownerWorkspace(id: string, name: string, overrides: Record<string, unknown> = {}) {
  return cloudWorkspaceOwner({ id, name, ...overrides });
}

async function login(page: Page, origin: string) {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

async function waitForRequest(requests: string[], needle: string): Promise<void> {
  for (let attempt = 0; attempt < 100; attempt += 1) {
    if (requests.some((entry) => entry.includes(needle))) return;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  assert.fail(`expected a request for ${needle}, saw ${requests.join(" | ")}`);
}

async function settle(page: Page): Promise<void> {
  await page.waitForFunction(() => new Promise<void>((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  }));
}

test("Customer Workspace routes read the owner's list and the owner's own detail", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    const requests: string[] = [];
    await routeCloudConsole(page, {
      onRequest: (method, path) => { if (method === "GET") requests.push(path); },
      workspaces: [ownerWorkspace("ws-1", "Pilot Workspace")]
    });

    await login(page, demo.origin);
    await waitForRequest(requests, "/api/v2/workspaces");
    const overviewReads = requests.filter((path) => path === "/api/v2/workspaces").length;
    assert.ok(overviewReads >= 1, `expected the owner list on the overview, saw ${requests.join(" | ")}`);

    requests.length = 0;
    await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "domcontentloaded" });
    await page.locator(".workspace-list-row").first().waitFor();
    assert.deepEqual([...new Set(requests.filter((path) => path === "/api/v2/workspaces" || path.startsWith("/api/v2/workspaces/")))], ["/api/v2/workspaces"]);

    requests.length = 0;
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "Pilot Workspace", exact: true }).waitFor();
    // The detail route reads the Workspace the owner publishes for it, not the
    // list the owner publishes for the account.
    assert.deepEqual([...new Set(requests.filter((path) => path === "/api/v2/workspaces" || path.startsWith("/api/v2/workspaces/")))], ["/api/v2/workspaces/ws-1", "/api/v2/workspaces/ws-1/deletion"]);

    requests.length = 0;
    await page.goto(`${demo.origin}/console/billing`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "订阅与续费", exact: true }).waitFor();
    // The billing route reads the owner's list and the owner's own subscription
    // for each Workspace it shows, so both reads belong to this route.
    await waitForRequest(requests, "/api/v2/workspaces/ws-1/subscription");
    assert.deepEqual([...new Set(requests.filter((path) => path === "/api/v2/workspaces" || path.startsWith("/api/v2/workspaces/")))], ["/api/v2/workspaces", "/api/v2/workspaces/ws-1/subscription"]);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("a late owner page response cannot replace a newer page selection on the same route", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let ownerReads = 0;
  let onListPage = false;
  let releaseStalePage: (() => void) | undefined;
  const stalePageReleased = new Promise<void>((resolve) => { releaseStalePage = resolve; });
  let stalePageHeld: ((route: Route) => void) | undefined;
  const stalePageWaiting = new Promise<Route>((resolve) => { stalePageHeld = resolve; });
  const rows = Array.from({ length: 30 }, (_, index) => ownerWorkspace(`ws-${index + 1}`, `Owner Workspace ${index + 1}`));
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    const requests: string[] = [];
    await routeCloudConsole(page, {
      workspaces: rows,
      onRequest: (method, path) => { if (method === "GET") requests.push(path); },
      overrides: [async (route, path) => {
        if (!onListPage || path !== "/api/v2/workspaces" || route.request().method() !== "GET") return false;
        ownerReads += 1;
        // The Console reads the owner's list again for every page it shows,
        // so the stale answer is the read behind the second page change.
        if (ownerReads !== 3) return false;
        stalePageHeld?.(route);
        await stalePageReleased;
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({ items: [ownerWorkspace("ws-stale", "Stale Owner Workspace")] })
        });
        return true;
      }]
    });

    await login(page, demo.origin);
    // The overview reads the owner's list too. The list page's own read is the
    // one the stale answer competes with.
    await waitForRequest(requests, "/api/v2/workspaces");
    onListPage = true;
    await page.goto(`${demo.origin}/console/workspaces`, { waitUntil: "domcontentloaded" });
    const pagination = page.getByRole("navigation", { name: "工作空间分页" });
    await page.getByText("Owner Workspace 1", { exact: true }).waitFor();
    await pagination.getByRole("button", { name: "下一页" }).click();
    await page.getByText("Owner Workspace 11", { exact: true }).waitFor();
    await pagination.getByText("第 2 / 3 页", { exact: true }).waitFor();

    await pagination.getByRole("button", { name: "下一页" }).click();
    await stalePageWaiting;
    await pagination.getByRole("button", { name: "上一页" }).click();
    await page.getByText("Owner Workspace 1", { exact: true }).waitFor();
    await pagination.getByText("第 1 / 3 页", { exact: true }).waitFor();

    releaseStalePage?.();
    await settle(page);

    assert.equal(await pagination.getByText("第 1 / 3 页", { exact: true }).count(), 1);
    assert.equal(await page.getByText("Owner Workspace 1", { exact: true }).count(), 1);
    assert.equal(await page.getByText("Owner Workspace 11", { exact: true }).count(), 0);
    assert.equal(await page.getByText("Stale Owner Workspace", { exact: true }).count(), 0);
  } finally {
    releaseStalePage?.();
    await browser.close();
    await demo.close();
  }
});

test("the owner's subscription settles independently from the owner's Workspace detail", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      workspaces: [ownerWorkspace("ws-1", "Pilot Workspace")],
      overrides: [async (route, path) => {
        if (path !== "/api/v2/workspaces/ws-1/subscription") return false;
        await route.fulfill({
          status: 503,
          contentType: "application/json",
          body: JSON.stringify({ error: "owner_unavailable" })
        });
        return true;
      }]
    });

    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "Pilot Workspace", exact: true }).waitFor();
    await page.getByRole("radio", { name: "订阅与费用", exact: true }).click();
    // The subscription read fails on its own surface. The Workspace detail the
    // owner published stays on screen.
    await page.getByText("订阅暂不可用", { exact: true }).waitFor();
    assert.equal(await page.getByRole("heading", { name: "Pilot Workspace", exact: true }).count(), 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("the application credentials reveal uses the owner's route and changes no projection", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const secretReads: string[] = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      workspaces: [ownerWorkspace("ws-1", "Workspace Credentials")],
      overrides: [async (route, path, method) => {
        if (path !== "/api/v2/workspaces/ws-1/application-credentials/reveal" || method !== "POST") return false;
        secretReads.push(path);
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({ workspaceId: "ws-1", runtimeInstanceId: "runtime-ws-1", username: "workspace-owner", password: "current-workspace-password" })
        });
        return true;
      }]
    });

    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "Workspace Credentials", exact: true }).waitFor();

    const panel = page.locator("section[aria-label='应用登录凭据']");
    assert.deepEqual(secretReads, []);
    assert.equal(await panel.getByText("current-workspace-password", { exact: true }).count(), 0);
    await panel.getByRole("button", { name: "查看登录凭据", exact: true }).click();
    await panel.locator("dt", { hasText: "登录密码" }).waitFor({ state: "visible" });
    assert.deepEqual(secretReads, ["/api/v2/workspaces/ws-1/application-credentials/reveal"]);
    // Reading a secret does not change the Workspace the owner published.
    assert.equal(await page.getByRole("heading", { name: "Workspace Credentials", exact: true }).count(), 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("a failed owner detail read settles on its own and names the owner's reason", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudConsole(page, {
      overrides: [async (route, path) => {
        if (path !== "/api/v2/workspaces/ws-1" || route.request().method() !== "GET") return false;
        await route.fulfill({
          status: 503,
          contentType: "application/json",
          body: JSON.stringify({ error: "owner_unavailable" })
        });
        return true;
      }]
    });

    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "domcontentloaded" });
    await page.getByText("工作空间详情暂不可用", { exact: true }).waitFor();
    const technical = page.locator("details.workspace-technical-details");
    await technical.locator("summary").click();
    await technical.getByText("workspace_unavailable", { exact: true }).waitFor({ state: "visible" });
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("a late owner detail cannot replace the current route Workspace", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let releaseStaleRead: (() => void) | undefined;
  const staleReadReleased = new Promise<void>((resolve) => { releaseStaleRead = resolve; });
  let staleReadHeld: ((route: Route) => void) | undefined;
  const staleReadWaiting = new Promise<Route>((resolve) => { staleReadHeld = resolve; });
  let detailReads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    const requests: string[] = [];
    await routeCloudConsole(page, {
      workspaces: [
        ownerWorkspace("ws-1", "Stale Owner Workspace"),
        ownerWorkspace("ws-2", "Second Owner Workspace")
      ],
      onRequest: (method, path) => { if (method === "GET") requests.push(path); },
      overrides: [async (route, path) => {
        if (path !== "/api/v2/workspaces/ws-1" || route.request().method() !== "GET") return false;
        detailReads += 1;
        if (detailReads !== 1) return false;
        staleReadHeld?.(route);
        await staleReadReleased;
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify(ownerWorkspace("ws-1", "Stale Owner Workspace"))
        });
        return true;
      }]
    });

    await login(page, demo.origin);
    // The overview reads the owner's list too. Let it settle before the detail
    // route claims the Workspace.
    await waitForRequest(requests, "/api/v2/workspaces");
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "domcontentloaded" });
    await staleReadWaiting;
    // The detail page is still reading, so the customer leaves through the
    // shell navigation instead of a detail control that is not there yet.
    await page.locator(".side-nav").getByRole("link", { name: "工作空间", exact: true }).click();
    await page.waitForURL(/\/console\/workspaces$/);
    await page.getByRole("link", { name: /Second Owner Workspace/ }).first().click();
    await page.waitForURL(/\/console\/workspaces\/ws-2$/);
    await page.getByRole("heading", { name: "Second Owner Workspace", exact: true }).waitFor();

    releaseStaleRead?.();
    await settle(page);

    assert.match(page.url(), /\/console\/workspaces\/ws-2$/);
    assert.equal(await page.getByRole("heading", { name: "Second Owner Workspace", exact: true }).count(), 1);
    assert.equal(await page.getByRole("heading", { name: "Stale Owner Workspace", exact: true }).count(), 0);
  } finally {
    releaseStaleRead?.();
    await browser.close();
    await demo.close();
  }
});
