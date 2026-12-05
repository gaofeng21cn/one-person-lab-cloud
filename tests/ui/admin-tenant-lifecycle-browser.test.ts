import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { startConsoleDemoServer } from "../../tools/start-console-demo.ts";

// The administrator's tenant page over the real Console.
//
// The Tenant owner publishes the Tenant's own status, and the Console only
// offers the command the owner accepts for the status it just read. After the
// command the list is read again, so the row shows the owner's readback rather
// than a local guess.

const operatorSession = {
  actorId: "admin-1",
  displayName: "Operator",
  permissions: ["createPublisherNamespace"],
  csrfToken: "csrf-fixture",
  expiresAt: "2099-01-01T00:00:00Z"
};

function tenant(id: string, name: string, status: string) {
  return {
    id,
    name,
    status,
    assetCustodyStatus: "tenant_owned",
    createdAt: "2026-11-01T00:00:00Z",
    updatedAt: "2026-11-02T00:00:00Z"
  };
}

async function fulfill(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
}

test("Cloud 租户管理 suspends a tenant and reads the owner's status back", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let status = "active";
  let reads = 0;
  const cursors: string[] = [];
  const commands: Array<{ path: string; body: unknown }> = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, operatorSession);
      if (url.pathname === "/api/v2/runtime/features") return fulfill(route, { features: {}, entries: [] });
      if (url.pathname === "/api/v2/admin/tenants" && route.request().method() === "GET") {
        reads += 1;
        const cursor = url.searchParams.get("cursor") || "";
        cursors.push(cursor);
        if (!cursor) {
          return fulfill(route, {
            items: [tenant("tenant-alpha", "Alpha customer", status)],
            nextCursor: "tenant-alpha"
          });
        }
        return fulfill(route, { items: [tenant("tenant-beta", "Beta customer", "active")] });
      }
      if (url.pathname === "/api/v2/admin/tenants/tenant-alpha/suspend" && route.request().method() === "POST") {
        commands.push({ path: url.pathname, body: route.request().postDataJSON() });
        status = "suspended";
        return fulfill(route, {
          operationId: "op-suspend-1",
          owner: "tenant",
          kind: "suspend_tenant",
          resourceId: "tenant-alpha",
          status: "succeeded",
          stage: "succeeded"
        });
      }
      return fulfill(route, { error: "unexpected_tenant_request", path: url.pathname }, 500);
    });

    await page.goto(`${server.origin}/admin/tenants`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { level: 2, name: "租户管理", exact: true }).waitFor({ state: "visible" });
    const row = page.locator(".admin-tenant-table tbody tr").filter({ hasText: "tenant-alpha" });
    await row.waitFor({ state: "visible" });
    assert.equal(await row.getByText("Alpha customer", { exact: true }).count(), 1);
    assert.equal(await row.getByText("正常", { exact: true }).count(), 1);

    // The owner's next page is reachable, so an installation with more tenants
    // than one page does not hide them.
    await page.getByRole("button", { name: "加载更多租户", exact: true }).click();
    await page.locator(".admin-tenant-table tbody tr").filter({ hasText: "tenant-beta" })
      .waitFor({ state: "visible" });
    assert.deepEqual(cursors, ["", "tenant-alpha"]);

    await row.getByRole("button", { name: "停用", exact: true }).click();
    await page.getByLabel("原因").fill("customer requested a pause");
    await page.getByRole("button", { name: "确认停用", exact: true }).click();

    await page.getByText("租户已停用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(commands.length, 1);
    assert.equal(commands[0].path, "/api/v2/admin/tenants/tenant-alpha/suspend");
    assert.deepEqual(commands[0].body, { reason: "customer requested a pause" });
    // The list is read again from the owner, so the row shows the owner's own
    // status rather than a locally invented one.
    assert.ok(reads >= 3, `expected the list to be read again, reads=${reads}`);
    await page.locator(".admin-tenant-table tbody tr").filter({ hasText: "tenant-alpha" })
      .getByText("已停用", { exact: true }).waitFor({ state: "visible" });
    assert.equal(
      await page.locator(".admin-tenant-table tbody tr").filter({ hasText: "tenant-alpha" })
        .getByRole("button", { name: "恢复", exact: true }).count(),
      1
    );
  } finally {
    await browser.close();
    await server.close();
  }
});

test("The Console always serves the tenant page and never reads a retired tenant route", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const retired: string[] = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
      const url = new URL(route.request().url());
      // The retired Control Plane tenant surface has no route of its own any
      // more, so the single track must never ask for one.
      if (!url.pathname.startsWith("/api/v2/")) retired.push(url.pathname);
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, operatorSession);
      if (url.pathname === "/api/v2/runtime/features") return fulfill(route, { features: {}, entries: [] });
      if (url.pathname === "/api/v2/admin/tenants" && route.request().method() === "GET") {
        return fulfill(route, { items: [tenant("tenant-alpha", "Alpha customer", "active")] });
      }
      return fulfill(route, { error: "unexpected_tenant_request", path: url.pathname }, 500);
    });

    await page.goto(`${server.origin}/admin/tenants`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { level: 2, name: "租户管理", exact: true }).waitFor({ state: "visible" });
    await page.locator(".admin-tenant-table tbody tr").filter({ hasText: "tenant-alpha" })
      .waitFor({ state: "visible" });
    // The tenant page is not behind an identity switch any more: the owner read
    // is the only path to it.
    assert.equal(await page.getByText("租户管理仅在 Cloud 身份 Console 中可用", { exact: true }).count(), 0);
    assert.equal(await page.getByRole("button", { name: "停用", exact: true }).count(), 1);
    assert.deepEqual(retired, []);
  } finally {
    await browser.close();
    await server.close();
  }
});
