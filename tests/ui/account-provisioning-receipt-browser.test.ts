import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";

// The account-opening receipt over the real Console.
//
// The owner accepts the command and answers with its own receipt: the operation
// it writes, the account the command is about, the eligibility it granted and
// its own poll cadence. A receipt that is not yet succeeded is an open command,
// so the Console shows the receipt and the operation to poll instead of an
// account the owner has not opened.

const operatorSession = {
  actorId: "admin-1",
  displayName: "Operator",
  permissions: ["createPublisherNamespace"],
  csrfToken: "csrf-fixture",
  expiresAt: "2099-01-01T00:00:00Z"
};

function source(data: unknown) {
  return {
    source: "tenant+sub2api",
    status: "available",
    available: true,
    fetchedAt: "2026-11-29T00:00:00Z",
    data
  };
}

function operatorAccount(accountId: string, email: string, status: string) {
  return {
    accountId,
    actorId: accountId,
    consoleUserId: "",
    role: "user",
    sub2apiUserId: accountId,
    email,
    status,
    workspacePurchaseEnabled: true,
    platformAdminEnabled: false,
    isBootstrapAdmin: false,
    linkRelayEnabled: false,
    packageEntitlements: [],
    serviceEntitlements: [],
    gatewayIdentity: source({ userId: accountId, email, status }),
    wallet: source({ userId: accountId, currency: "USD", usdMicros: "0", status }),
    keyCount: source(0),
    usage: source({ todayActualCostUsdMicros: 0, totalActualCostUsdMicros: 0 }),
    workspaceCount: source(0)
  };
}

async function fulfill(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
}

async function loginOperator(page: Page, origin: string) {
  const session = await page.request.post(`${origin}/api/v2/auth/login`, { data: { username: CONSOLE_DEMO_CREDENTIALS.admin.email, password: CONSOLE_DEMO_CREDENTIALS.admin.password } });
  assert.equal(session.ok(), true);
}

async function openProvisionDialog(page: Page, origin: string) {
  await page.goto(`${origin}/admin/accounts`, { waitUntil: "domcontentloaded" });
  await page.getByRole("heading", { level: 2, name: "用户与权限", exact: true }).waitFor({ state: "visible" });
  await page.getByRole("button", { name: "开通用户", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "开通用户" });
  await dialog.waitFor({ state: "visible" });
  return dialog;
}

test("Cloud 开户 shows the owner's own receipt while the command is still open", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const commands: Array<{ path: string; body: unknown }> = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, operatorSession);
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
      if (url.pathname === "/api/v2/operator/accounts" && route.request().method() === "GET") {
        return fulfill(route, source({ items: [], total: 0, page: 1, pageSize: 20 }));
      }
      if (url.pathname === "/api/v2/operator/accounts" && route.request().method() === "POST") {
        commands.push({ path: url.pathname, body: route.request().postDataJSON() });
        // The owner accepted the command and answered with its own receipt. The
        // command is still open, so the receipt carries the poll cadence.
        return fulfill(route, {
          operationId: "op_provision_alpha",
          accountId: "acct-alpha",
          status: "pending",
          workspacePurchaseEnabled: false,
          pollAfterSeconds: 5
        }, 202);
      }
      if (url.pathname === "/api/v2/operations/tenant/op_provision_alpha") {
        return fulfill(route, {
          operationId: "op_provision_alpha",
          owner: "tenant",
          kind: "provision_account",
          resourceId: "acct-alpha",
          status: "running",
          stage: "activation",
          observationResult: "unknown",
          requestId: "req-provision-1",
          createdAt: "2026-11-29T00:00:00Z",
          updatedAt: "2026-11-29T00:00:00Z",
          pollAfterSeconds: 5
        });
      }
      return fulfill(route, { error: "unexpected_provision_request", path: url.pathname }, 500);
    });

    await loginOperator(page, server.origin);
    const dialog = await openProvisionDialog(page, server.origin);
    await dialog.getByLabel("登录邮箱").fill("owner@example.com");
    await dialog.getByLabel("初始密码").fill("CorrectHorseBatteryStaple!");
    await dialog.getByRole("button", { name: "开通用户", exact: true }).click();

    // The owner's receipt is the answer: the operation to poll, the command
    // status and the owner's own poll cadence.
    await dialog.getByText("op_provision_alpha", { exact: true }).waitFor({ state: "visible" });
    await dialog.getByText("pending", { exact: true }).waitFor({ state: "visible" });
    await dialog.getByText("5", { exact: true }).waitFor({ state: "visible" });
    // The owner's own step is shown when the owner answers the operation read.
    await dialog.getByText("activation · unknown", { exact: true }).waitFor({ state: "visible" });

    assert.equal(commands.length, 1);
    assert.equal(commands[0].path, "/api/v2/operator/accounts");
    assert.deepEqual(commands[0].body, {
      email: "owner@example.com",
      password: "CorrectHorseBatteryStaple!",
      admission: "full_cloud_customer"
    });

    // The command is still open, so the Console never reports an opened
    // account.
    assert.equal(await dialog.getByText("账户映射已完成权威读回", { exact: true }).count(), 0);
    assert.equal(await page.getByText("用户已开通", { exact: true }).count(), 0);
    assert.equal(await dialog.getByText("开户命令已受理，正在开通中", { exact: true }).count(), 1);
  } finally {
    await browser.close();
    await server.close();
  }
});

test("Cloud 开户 keeps the step unavailable when the owner cannot answer the operation read", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, operatorSession);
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
      if (url.pathname === "/api/v2/operator/accounts" && route.request().method() === "GET") {
        return fulfill(route, source({ items: [], total: 0, page: 1, pageSize: 20 }));
      }
      if (url.pathname === "/api/v2/operator/accounts" && route.request().method() === "POST") {
        return fulfill(route, {
          operationId: "op_provision_beta",
          accountId: "acct-beta",
          status: "awaiting_confirmation",
          workspacePurchaseEnabled: false,
          pollAfterSeconds: 5
        }, 202);
      }
      if (url.pathname === "/api/v2/operations/tenant/op_provision_beta") {
        return fulfill(route, { ok: false, error: "owner_unconfigured" }, 503);
      }
      return fulfill(route, { error: "unexpected_provision_request", path: url.pathname }, 500);
    });

    await loginOperator(page, server.origin);
    const dialog = await openProvisionDialog(page, server.origin);
    await dialog.getByLabel("登录邮箱").fill("owner@example.com");
    await dialog.getByLabel("初始密码").fill("CorrectHorseBatteryStaple!");
    await dialog.getByRole("button", { name: "开通用户", exact: true }).click();

    await dialog.getByText("op_provision_beta", { exact: true }).waitFor({ state: "visible" });
    // The owner cannot answer the operation read, so the Console says the step
    // is unavailable instead of showing an empty success.
    await dialog.getByText("暂不可用", { exact: true }).first().waitFor({ state: "visible" });
    await dialog.getByText("开户命令已受理，等待所有者确认结果", { exact: true }).waitFor({ state: "visible" });
    await dialog.getByRole("button", { name: "刷新步骤", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText("用户已开通", { exact: true }).count(), 0);
  } finally {
    await browser.close();
    await server.close();
  }
});
