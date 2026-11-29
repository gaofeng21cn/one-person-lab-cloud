import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import {
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

// The personal historical fee records were retired with the Control Plane
// bridge that read them. The Console has one track now: it announces that the
// history is not served instead of asking a route that no longer exists or
// showing an empty list that reads as "no bills".

async function fulfill(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
}

interface CloudBillingProbe {
  retired: string[];
  requested: string[];
}

async function routeCloudBilling(page: Page, probe: CloudBillingProbe): Promise<void> {
  await page.route((url) => url.pathname.startsWith("/api/"), async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (!path.startsWith("/api/v2/")) {
      probe.retired.push(path);
      return fulfill(route, { error: "retired_route_removed" }, 404);
    }
    probe.requested.push(path);
    if (path === "/api/v2/auth/session") {
      return fulfill(route, {
        actorId: "cloud-owner-without-tenant", displayName: "Original owner", permissions: [],
        csrfToken: "cloud-csrf", expiresAt: "2099-01-01T00:00:00Z"
      });
    }
    if (path === "/api/v2/gateway/balance-history") {
      return fulfill(route, { source: "gateway", status: "available", available: true, fetchedAt: "2026-10-16T00:00:00Z", data: { items: [{ type: "balance", valueUsdMicros: "1230000", status: "used", usedAt: null, createdAt: "2026-10-16T00:00:00Z" }], total: 1, page: 1, pageSize: 20, pages: 1 } });
    }
    return fulfill(route, { code: "isolated_owner_unavailable" }, 503);
  });
}

test("Cloud billing refuses the retired personal history and says so", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const probe: CloudBillingProbe = { retired: [], requested: [] };
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudBilling(page, probe);
    await page.goto(`${demo.origin}/console/billing`, { waitUntil: "domcontentloaded" });
    await page.getByRole("radio", { name: "个人历史账单", exact: true }).click();
    await page.getByRole("heading", { name: "个人历史账单", exact: true }).waitFor({ state: "visible" });
    await page.getByText("历史账单不再提供", { exact: true }).waitFor({ state: "visible" });
    await page.getByText("个人历史账单已停止提供，这条历史不再由任何 Owner 提供。API 消费明细可在 OPL Gateway 中查看。", { exact: true }).waitFor({ state: "visible" });
    // The cloud billing page asks for no personal history route at all: the
    // retired surface is announced instead of read. The session is the only
    // /api/v2/ route the page asks for.
    assert.deepEqual([...new Set(probe.requested)], ["/api/v2/auth/session"]);
    await page.goto(`${demo.origin}/console/api`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "余额历史", exact: true }).waitFor({ state: "visible" });
    await page.getByText("$1.23", { exact: true }).waitFor({ state: "visible" });
    assert.ok(probe.requested.includes("/api/v2/gateway/balance-history"));
    assert.deepEqual(probe.retired, []);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("The retired personal history renders a refusal instead of an empty bill list", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const probe: CloudBillingProbe = { retired: [], requested: [] };
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudBilling(page, probe);
    await page.goto(`${demo.origin}/console/billing`, { waitUntil: "domcontentloaded" });
    await page.getByRole("radio", { name: "个人历史账单", exact: true }).click();
    await page.getByText("历史账单不再提供", { exact: true }).waitFor({ state: "visible" });
    // An empty table would read as "this customer has no bills", which is the
    // outcome the named refusal exists to prevent.
    assert.equal(await page.locator(".billing-table-desktop tbody tr").count(), 0);
    assert.equal(await page.getByText("暂无账单记录", { exact: true }).count(), 0);
    assert.equal(await page.getByText("没有账单记录", { exact: true }).count(), 0);
    assert.deepEqual(probe.retired, []);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("The Console never asks for a retired billing route on the billing or overview page", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const probe: CloudBillingProbe = { retired: [], requested: [] };
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await routeCloudBilling(page, probe);
    for (const path of ["/console/billing", "/console/overview"]) {
      await page.goto(`${demo.origin}${path}`, { waitUntil: "domcontentloaded" });
      await page.waitForTimeout(300);
    }
    // The retired Control Plane billing and settlement routes have no owner
    // any more, so the single track must never ask for one.
    assert.deepEqual(probe.retired, []);
    assert.equal(probe.requested.some((path) => path.startsWith("/api/v2/billing/")), false);
  } finally {
    await browser.close();
    await demo.close();
  }
});
