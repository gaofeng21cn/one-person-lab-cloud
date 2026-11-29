import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";

// The administrator's balance change over the real Console.
//
// The Gateway owner owns the money, and the balance it changes belongs to a
// Tenant. The Console addresses the owner's own tenant-scoped command with the
// Tenant it read from the Tenant owner, and it shows the owner's own answer:
// the Operation the owner published and the owner's own wallet operation row.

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

function walletOperation(overrides: Record<string, unknown> = {}) {
  return {
    operationId: "wallet-op-alpha",
    owner: "gateway",
    kind: "wallet_adjustment",
    resourceId: "tenant-alpha",
    status: "succeeded",
    stage: "succeeded",
    requestId: "req-adjust-wallet-1",
    createdAt: "2026-11-29T00:00:00Z",
    updatedAt: "2026-11-29T00:00:01Z",
    ...overrides
  };
}

function walletRecord(overrides: Record<string, unknown> = {}) {
  return {
    id: "wallet-op-alpha",
    kind: "recharge",
    amountUSDMicros: "10500000",
    status: "confirmed",
    actorId: "admin-1",
    reason: "support correction",
    createdAt: "2026-11-29T00:00:00Z",
    updatedAt: "2026-11-29T00:00:01Z",
    ...overrides
  };
}

async function fulfill(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
}

async function loginOperator(page: Page, origin: string) {
  const session = await page.request.post(`${origin}/api/auth/login`, { data: CONSOLE_DEMO_CREDENTIALS.admin });
  assert.equal(session.ok(), true);
}

test("Cloud 租户管理 orders a Gateway balance change against the Tenant it read", { timeout: 60_000 }, async () => {
  const previousIdentity = process.env.VITE_CONSOLE_IDENTITY;
  process.env.VITE_CONSOLE_IDENTITY = "cloud";
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const commands: Array<{ path: string; body: unknown }> = [];
  const recordReads: string[] = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, operatorSession);
      if (url.pathname === "/api/v2/admin/tenants" && route.request().method() === "GET") {
        return fulfill(route, { items: [tenant("tenant-alpha", "Alpha customer", "active")] });
      }
      if (url.pathname === "/api/v2/admin/tenants/tenant-alpha/wallet-adjustments" && route.request().method() === "POST") {
        commands.push({ path: url.pathname, body: route.request().postDataJSON() });
        return fulfill(route, walletOperation());
      }
      if (url.pathname === "/api/v2/admin/recharge-records" && route.request().method() === "GET") {
        recordReads.push(`${url.pathname}${url.search}`);
        return fulfill(route, { items: [walletRecord()] });
      }
      return fulfill(route, { error: "unexpected_wallet_request", path: url.pathname }, 500);
    });

    await loginOperator(page, server.origin);
    await page.goto(`${server.origin}/admin/tenants`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { level: 2, name: "租户管理", exact: true }).waitFor({ state: "visible" });
    const row = page.locator(".admin-tenant-table tbody tr").filter({ hasText: "tenant-alpha" });
    await row.waitFor({ state: "visible" });

    await row.getByRole("button", { name: "余额操作", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "余额操作" });
    await dialog.waitFor({ state: "visible" });
    // The owner's own records are read for the addressed Tenant, so the Console
    // never shows a balance change of another Tenant.
    await dialog.getByRole("region", { name: "余额操作记录" }).waitFor({ state: "visible" });

    await dialog.getByLabel("金额（USD）").fill("10.5");
    await dialog.getByLabel("业务原因").fill("support correction");
    await dialog.getByRole("button", { name: "确认操作", exact: true }).click();
    await page.getByRole("dialog", { name: "确认充值" }).getByRole("button", { name: "确认充值", exact: true }).click();

    await page.locator(".toast").getByText("余额操作已完成", { exact: true }).waitFor({ state: "visible" });
    assert.equal(commands.length, 1);
    assert.equal(commands[0].path, "/api/v2/admin/tenants/tenant-alpha/wallet-adjustments");
    assert.deepEqual(commands[0].body, {
      kind: "recharge",
      amountUSDMicros: "10500000",
      reason: "support correction"
    });
    assert.ok(
      recordReads.every((read) => read === "/api/v2/admin/recharge-records?tenantId=tenant-alpha"),
      `unexpected record reads: ${JSON.stringify(recordReads)}`
    );
    assert.ok(recordReads.length >= 1, "the owner's own records are read back");

    // The owner's own wallet operation row is visible in the owner's record list.
    const records = dialog.getByRole("region", { name: "余额操作记录" });
    await records.getByText("wallet-op-alpha", { exact: true }).waitFor({ state: "visible" });
    // The owner's own outcome is shown, not a locally invented one.
    await records.getByText("已确认", { exact: true }).waitFor({ state: "visible" });
    // The owner's own Operation names the operation the browser polls.
    await dialog.locator("details summary").click();
    await dialog.locator(".wallet-readback-grid").getByText("wallet-op-alpha", { exact: true })
      .waitFor({ state: "visible" });
  } finally {
    await browser.close();
    await server.close();
    if (previousIdentity === undefined) delete process.env.VITE_CONSOLE_IDENTITY;
    else process.env.VITE_CONSOLE_IDENTITY = previousIdentity;
  }
});

test("Cloud 租户管理 keeps an unconfirmed balance change open instead of calling it done", { timeout: 60_000 }, async () => {
  const previousIdentity = process.env.VITE_CONSOLE_IDENTITY;
  process.env.VITE_CONSOLE_IDENTITY = "cloud";
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const commands: Array<{ path: string; body: unknown }> = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, operatorSession);
      if (url.pathname === "/api/v2/admin/tenants" && route.request().method() === "GET") {
        return fulfill(route, { items: [tenant("tenant-alpha", "Alpha customer", "active")] });
      }
      if (url.pathname === "/api/v2/admin/tenants/tenant-alpha/wallet-adjustments" && route.request().method() === "POST") {
        commands.push({ path: url.pathname, body: route.request().postDataJSON() });
        // The owner answered that the external outcome was never observed, so
        // the operation is not terminal.
        return fulfill(route, walletOperation({
          status: "needs_attention",
          stage: "reconciliation",
          errorCode: "EXTERNAL_OUTCOME_UNKNOWN",
          pollAfterSeconds: 5
        }));
      }
      if (url.pathname === "/api/v2/admin/recharge-records" && route.request().method() === "GET") {
        return fulfill(route, { items: [walletRecord({ status: "unknown" })] });
      }
      return fulfill(route, { error: "unexpected_wallet_request", path: url.pathname }, 500);
    });

    await loginOperator(page, server.origin);
    await page.goto(`${server.origin}/admin/tenants`, { waitUntil: "domcontentloaded" });
    const row = page.locator(".admin-tenant-table tbody tr").filter({ hasText: "tenant-alpha" });
    await row.waitFor({ state: "visible" });
    await row.getByRole("button", { name: "余额操作", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "余额操作" });
    await dialog.getByLabel("金额（USD）").fill("10.5");
    await dialog.getByLabel("业务原因").fill("support correction");
    await dialog.getByRole("button", { name: "确认操作", exact: true }).click();
    await page.getByRole("dialog", { name: "确认充值" }).getByRole("button", { name: "确认充值", exact: true }).click();

    await page.getByText("余额结果待所有者核对", { exact: true }).waitFor({ state: "visible" });
    assert.equal(commands.length, 1);
    // The command is still open, so the Console offers the owner's own
    // convergence path instead of reporting a completed balance change.
    await page.getByRole("button", { name: "重新核验", exact: true }).waitFor({ state: "visible" });
    await page.getByText("结果未知", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("余额操作已完成", { exact: true }).count(), 0);
  } finally {
    await browser.close();
    await server.close();
    if (previousIdentity === undefined) delete process.env.VITE_CONSOLE_IDENTITY;
    else process.env.VITE_CONSOLE_IDENTITY = previousIdentity;
  }
});
