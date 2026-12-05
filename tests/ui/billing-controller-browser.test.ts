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

const fetchedAt = "2026-10-16T00:00:00Z";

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
    await page.getByRole("heading", { name: "网关余额历史", exact: true }).waitFor({ state: "visible" });
    await page.getByText("$1.23", { exact: true }).waitFor({ state: "visible" });
    // The personal historical fee records were retired with the Control Plane
    // bridge that read them: the cloud build says the history is not served
    // instead of asking a route that no longer exists. The archive view is
    // therefore absent and no personal history route is asked for.
    await page.getByText("历史账单不再提供", { exact: true }).waitFor({ state: "visible" });
    await page.getByText("旧版个人账单已停止提供。API 消费明细可在 OPL Gateway 中查看。", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("radio", { name: "历史账单归档", exact: true }).count(), 0);
    assert.deepEqual(probe.requested.filter((path) => path.includes("legacy-billing")), []);
    assert.equal(probe.requested.some((path) => path.startsWith("/api/v2/billing/")), false);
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

test("Cloud tenant billing displays tenant-wide transactions, deleted workspaces, and operator recharges", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const reads: string[] = [];
  const days = Array.from({ length: 14 }, (_, i) => {
    const start = new Date(Date.UTC(2026, 10, 1 + i));
    return {
      date: start.toISOString().slice(0, 10),
      confirmedChargeUSDMicros: i === 13 ? "5000000" : "0",
      confirmedRefundUSDMicros: "0"
    };
  });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      reads.push(url.pathname);
      if (url.pathname === "/api/v2/auth/session") {
        return fulfill(route, {
          actorId: "actor-101", tenantId: "tenant-1", role: "owner",
          displayName: "owner@example.com", permissions: [], csrfToken: "csrf-tenant", expiresAt: "2099-01-01T00:00:00Z"
        });
      }
      if (url.pathname === "/api/v2/wallet") {
        return fulfill(route, { source: "gateway", status: "available", currency: "USD", balanceUSDMicros: "15000000", fetchedAt });
      }
      if (url.pathname === "/api/v2/usage/summary") {
        return fulfill(route, { totalRequests: "10", totalInputTokens: "100", totalOutputTokens: "50", totalTokens: "150", totalActualCostUSDMicros: "500000" });
      }
      if (url.pathname === "/api/v2/workspaces") {
        return fulfill(route, { items: [], nextCursor: undefined });
      }
      if (url.pathname === "/api/v2/announcements" || url.pathname === "/api/v2/gateway/balance-history") {
        return fulfill(route, { source: "control-plane", status: "empty", available: true, fetchedAt, data: { items: [], total: 0, page: 1, pageSize: 20, pages: 1 } });
      }
      if (url.pathname === "/api/v2/runtime/features") {
        return fulfill(route, {
          features: {
            usage_archive_export: false,
            oidc_provider: true,
            oidc_dynamic_registration: true,
            companion_service_grants: true,
            agent_local_credentials: true,
            restricted_software_delivery: true,
            link_relay_entitlements: true,
            workspaces_and_agents: true,
            announcements: true
          },
          entries: []
        });
      }
      if (url.pathname === "/api/v2/account/entitlements") {
        return fulfill(route, {
          actorId: "actor-101", hasWorkspaceTenant: true,
          linkRelay: { available: true, enabled: true },
          services: { available: true, items: [] },
          softwarePackages: { available: true, catalogConfigured: false, items: [] }
        });
      }
      if (url.pathname === "/api/v2/tenant/transactions") {
        return fulfill(route, {
          items: [
            { id: "tx-recharge", kind: "recharge", amountUSDMicros: "10000000", status: "confirmed", actorId: "admin-1", reason: "manual_topup", createdAt: fetchedAt, updatedAt: fetchedAt },
            { id: "tx-deleted-ws", workspaceId: "ws-deleted", kind: "charge", amountUSDMicros: "5000000", status: "confirmed", purpose: "base_period", createdAt: fetchedAt, updatedAt: fetchedAt }
          ]
        });
      }
      if (url.pathname === "/api/v2/tenant/transactions/trend") {
        return fulfill(route, {
          tenantId: "tenant-1",
          periodStart: "2026-11-01T00:00:00Z",
          periodEnd: "2026-11-15T00:00:00Z",
          days,
          unknownChargeUSDMicros: "0",
          unknownRefundUSDMicros: "0",
          requestedChargeUSDMicros: "0",
          requestedRefundUSDMicros: "0"
        });
      }
      return route.fulfill({ status: 404, contentType: "application/json", body: "{}" });
    });

    await page.goto(`${demo.origin}/console/overview`, { waitUntil: "networkidle" });
    await page.getByText("管理员充值", { exact: true }).first().waitFor({ state: "visible" });
    await page.getByText("$10.00", { exact: true }).first().waitFor({ state: "visible" });
    assert.equal(await page.getByText("历史账单归档", { exact: true }).count(), 0);

    await page.goto(`${demo.origin}/console/billing`, { waitUntil: "networkidle" });
    await page.getByRole("radio", { name: "账单流水", exact: true }).click();
    await page.getByRole("heading", { name: "账户资金流水", exact: true }).waitFor({ state: "visible" });
    await page.locator(".billing-table-desktop").getByText("manual_topup", { exact: true }).waitFor({ state: "visible" });
    await page.locator(".billing-table-desktop").getByText("工作空间 ws-deleted", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("radio", { name: "历史账单归档", exact: true }).count(), 0);
    assert.ok(reads.includes("/api/v2/tenant/transactions"));
    assert.ok(reads.includes("/api/v2/tenant/transactions/trend"));
  } finally {
    await browser.close();
    await demo.close();
  }
});
