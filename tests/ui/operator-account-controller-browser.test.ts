import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import type {
  OperatorAccountCommandDTO,
  OperatorAccountDTO,
  OperatorAccountPageDTO,
  OperatorOverviewDTO,
  OperatorPlatformAdminCommandDTO,
  OperatorProvisionAccountCommandDTO,
  OperatorWorkspacePurchaseEligibilityCommandDTO,
  SourceEnvelope
} from "../../apps/console-ui/src/api/dtos.ts";
import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

const fetchedAt = "2026-08-26T00:00:00Z";
const unknownWriteMessage = "结果待确认，请刷新操作状态，不要重复提交";

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => { resolve = done; });
  return { promise, resolve };
}

function source<T>(data: T): SourceEnvelope<T> {
  return {
    source: "control-plane+sub2api",
    status: "available",
    available: true,
    fetchedAt,
    data
  };
}

function unavailable<T>(): SourceEnvelope<T> {
  return {
    source: "control-plane+sub2api",
    status: "unavailable",
    available: false,
    fetchedAt,
    reasonCode: "control_plane_sub2api_unavailable"
  };
}

function account(
  accountId: string,
  email: string,
  overrides: Partial<Pick<OperatorAccountDTO, "status" | "workspacePurchaseEnabled">> = {}
): OperatorAccountDTO {
  const suffix = accountId.replace(/[^a-z0-9]/gi, "");
  const status = overrides.status ?? "active";
  const workspacePurchaseEnabled = overrides.workspacePurchaseEnabled ?? true;
  return {
    accountId,
    consoleUserId: `user-${suffix}`,
    role: "owner",
    sub2apiUserId: `gateway-${suffix}`,
    email,
    status,
    workspacePurchaseEnabled,
    gatewayIdentity: {
      source: "sub2api",
      status: "available",
      available: true,
      fetchedAt,
      data: { userId: `gateway-${suffix}`, email, status: "active" }
    },
    wallet: {
      source: "sub2api",
      status: "available",
      available: true,
      fetchedAt,
      data: { userId: `gateway-${suffix}`, currency: "USD", usdMicros: "0", status: "active" }
    },
    keyCount: { source: "sub2api", status: "available", available: true, fetchedAt, data: 0 },
    usage: {
      source: "sub2api",
      status: "available",
      available: true,
      fetchedAt,
      data: { todayActualCostUsdMicros: 0, totalActualCostUsdMicros: 0 }
    },
    workspaceCount: { source: "control-plane", status: "available", available: true, fetchedAt, data: 0 }
  };
}

function accountPage(items: OperatorAccountDTO[], page = 1, total = items.length): SourceEnvelope<OperatorAccountPageDTO> {
  return source({ items, total, page, pageSize: 20 });
}

async function fulfill<T>(route: Route, body: T, status = 200) {
  await route.fulfill({
    status,
    contentType: "application/json",
    body: JSON.stringify(body)
  });
}

async function login(page: Page, origin: string) {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.admin.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.admin.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForFunction(() => window.location.pathname === "/console/overview");
}

async function openAccounts(page: Page, origin: string) {
  await page.goto(`${origin}/admin/accounts`, { waitUntil: "domcontentloaded" });
  await page.getByRole("heading", { level: 2, name: "用户与权限", exact: true }).waitFor({ state: "visible" });
}

function accountRow(page: Page, email: string) {
  return page.locator(".operator-account-table tbody tr").filter({ hasText: email });
}

async function openInspector(page: Page, email: string) {
  const row = accountRow(page, email);
  await row.waitFor({ state: "visible" });
  await row.click();
  const inspector = page.locator(".account-inspector-drawer");
  await inspector.waitFor({ state: "visible" });
  return inspector;
}

async function settle(page: Page) {
  await page.evaluate(() => new Promise<void>((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  }));
}

test("Operator Account rejects an older retry result for the same page", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const oldRequestHeld = deferred();
  const releaseOldRequest = deferred();
  const oldRequestSettled = deferred();
  let reads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/operator/accounts?*", async (route) => {
      reads += 1;
      if (reads === 1) return fulfill(route, unavailable<OperatorAccountPageDTO>());
      if (reads === 2) {
        oldRequestHeld.resolve();
        await releaseOldRequest.promise;
        await fulfill(route, accountPage([account("acct-old", "old@example.com")]));
        oldRequestSettled.resolve();
        return;
      }
      await fulfill(route, accountPage([account("acct-new", "new@example.com")]));
    });

    await login(page, demo.origin);
    await openAccounts(page, demo.origin);
    const retry = page.getByRole("button", { name: "重试", exact: true });
    await retry.click();
    await oldRequestHeld.promise;
    await retry.click();
    await accountRow(page, "new@example.com").waitFor({ state: "visible" });

    releaseOldRequest.resolve();
    await oldRequestSettled.promise;
    await settle(page);
    assert.equal(await accountRow(page, "new@example.com").count(), 1);
    assert.equal(await accountRow(page, "old@example.com").count(), 0);
  } finally {
    releaseOldRequest.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Operator Account invalidates a pending list completion after route exit", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const firstRequestHeld = deferred();
  const releaseFirstRequest = deferred();
  const firstRequestSettled = deferred();
  const secondRequestHeld = deferred();
  const releaseSecondRequest = deferred();
  let reads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/operator/accounts?*", async (route) => {
      reads += 1;
      if (reads === 1) {
        firstRequestHeld.resolve();
        await releaseFirstRequest.promise;
        await fulfill(route, accountPage([account("acct-old", "old-route@example.com")]));
        firstRequestSettled.resolve();
        return;
      }
      secondRequestHeld.resolve();
      await releaseSecondRequest.promise;
      await fulfill(route, accountPage([account("acct-new", "new-route@example.com")]));
    });

    await login(page, demo.origin);
    await openAccounts(page, demo.origin);
    await firstRequestHeld.promise;
    await page.locator(".side-nav").getByRole("link", { name: "运维概览", exact: true }).click();
    await page.waitForURL(/\/admin\/overview$/);
    releaseFirstRequest.resolve();
    await firstRequestSettled.promise;

    await page.locator(".side-nav").getByRole("link", { name: "用户与权限", exact: true }).click();
    await secondRequestHeld.promise;
    assert.equal(await accountRow(page, "old-route@example.com").count(), 0);
    releaseSecondRequest.resolve();
    await accountRow(page, "new-route@example.com").waitFor({ state: "visible" });
  } finally {
    releaseFirstRequest.resolve();
    releaseSecondRequest.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Operator Account suppresses a pending command completion after route exit", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const commandHeld = deferred();
  const releaseCommand = deferred();
  const commandSettled = deferred();
  const active = account("acct-route-command", "route-command@example.com");
  let reads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/operator/accounts?*", async (route) => {
      reads += 1;
      await fulfill(route, accountPage([active]));
    });
    await page.route("**/api/v2/operator/accounts/*/workspace-purchase-eligibility", async (route) => {
      commandHeld.resolve();
      await releaseCommand.promise;
      const result: OperatorWorkspacePurchaseEligibilityCommandDTO = {
        operationId: "workspace-purchase-eligibility-route-exit",
        accountId: active.sub2apiUserId,
        status: "succeeded",
        workspacePurchaseEnabled: false
      };
      await fulfill(route, result);
      commandSettled.resolve();
    });

    await login(page, demo.origin);
    await openAccounts(page, demo.origin);
    const inspector = await openInspector(page, active.email);
    await inspector.getByRole("switch", { name: "云端 Workspace 新购权限", exact: true }).click();
    await page.getByRole("dialog", { name: "撤销工作空间购买资格" }).getByRole("button", { name: "确认撤销", exact: true }).click();
    await commandHeld.promise;
    await page.locator(".side-nav").getByRole("link", { name: "运维概览", exact: true }).click();
    await page.waitForFunction(() => window.location.pathname === "/admin/overview");
    releaseCommand.resolve();
    await commandSettled.promise;
    await settle(page);

    assert.equal(reads, 1);
    assert.equal(await page.getByText("已撤销 Workspace 新购资格", { exact: true }).count(), 0);
    assert.equal(await page.getByText(unknownWriteMessage, { exact: true }).count(), 0);
  } finally {
    releaseCommand.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Operator Account provision retries response loss with the original normalized intent", { timeout: 60_000 }, async (t) => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const base = account("acct-base", "base@example.com");
  const provisioned = account("acct-provisioned", "retry@example.com");
  const keys: string[] = [];
  let commandSucceeded = false;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/operator/accounts?*", (route) => fulfill(
      route,
      accountPage(commandSucceeded ? [base, provisioned] : [base])
    ));
    await page.route("**/api/v2/operator/accounts", async (route) => {
      if (route.request().method() !== "POST") return route.fallback();
      keys.push(route.request().headers()["idempotency-key"] || "");
      const input = route.request().postDataJSON() as { email: string; name?: string; admission?: string };
      assert.deepEqual(input, {
        email: "retry@example.com",
        password: "browser-retry-password",
        name: "Retry Owner",
        admission: "full_cloud_customer"
      });
      if (keys.length === 1) return route.abort("failed");
      commandSucceeded = true;
      const result: OperatorProvisionAccountCommandDTO = {
        operationId: "account-provision-retry",
        accountId: provisioned.accountId,
        status: "succeeded",
        workspacePurchaseEnabled: true
      };
      await fulfill(route, result);
    });

    await page.route("**/api/v2/auth/session", route => fulfill(route, { actorId: "operator", displayName: "Operator", permissions: ["createPublisherNamespace"], csrfToken: "csrf-fixture", expiresAt: "2099-01-01T00:00:00Z" }));
    await openAccounts(page, demo.origin);
    await page.getByRole("button", { name: "开通用户", exact: true }).first().click();
    const dialog = page.getByRole("dialog", { name: "开通用户" });
    await dialog.getByLabel("登录邮箱").fill(" Retry@Example.COM ");
    await dialog.getByLabel("初始密码").fill("browser-retry-password");
    await dialog.getByLabel("姓名").fill("  Retry Owner  ");
    const submit = dialog.getByRole("button", { name: "开通用户", exact: true });
    await submit.click();
    await page.getByText(unknownWriteMessage, { exact: true }).waitFor({ state: "visible" });
    await submit.click();
    await dialog.getByText("账户映射已完成权威读回", { exact: true }).waitFor({ state: "visible" });

    assert.equal(keys.length, 2);
    assert.ok(keys[0]);
    assert.equal(keys[1], keys[0]);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Operator Account keeps a pending provision claimed when its Modal closes and reopens", { timeout: 60_000 }, async (t) => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const base = account("acct-provision-claim-base", "provision-claim-base@example.com");
  const provisioned = account("acct-provision-claim-created", "provision-claim@example.com");
  const firstRequestHeld = deferred();
  const releaseFirstRequest = deferred();
  const firstRequestSettled = deferred();
  const keys: string[] = [];
  let projection = base;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/operator/accounts?*", (route) => fulfill(route, accountPage([projection])));
    await page.route("**/api/v2/operator/accounts", async (route) => {
      if (route.request().method() !== "POST") return route.fallback();
      keys.push(route.request().headers()["idempotency-key"] || "");
      if (keys.length === 1) {
        firstRequestHeld.resolve();
        await releaseFirstRequest.promise;
        await route.abort("failed");
        firstRequestSettled.resolve();
        return;
      }
      projection = provisioned;
      const result: OperatorProvisionAccountCommandDTO = {
        operationId: "account-provision-claim",
        accountId: provisioned.accountId,
        status: "succeeded",
        workspacePurchaseEnabled: true
      };
      await fulfill(route, result);
    });

    await page.route("**/api/v2/auth/session", route => fulfill(route, { actorId: "operator", displayName: "Operator", permissions: ["createPublisherNamespace"], csrfToken: "csrf-fixture", expiresAt: "2099-01-01T00:00:00Z" }));
    await openAccounts(page, demo.origin);
    await page.getByRole("button", { name: "开通用户", exact: true }).first().click();
    let dialog = page.getByRole("dialog", { name: "开通用户" });
    await dialog.getByLabel("登录邮箱").fill(provisioned.email);
    await dialog.getByLabel("初始密码").fill("pending-provision-password");
    await dialog.getByRole("button", { name: "开通用户", exact: true }).click();
    await firstRequestHeld.promise;

    await dialog.getByRole("button", { name: "关闭", exact: true }).click();
    await page.getByRole("button", { name: "开通用户", exact: true }).first().click();
    dialog = page.getByRole("dialog", { name: "开通用户" });
    await dialog.getByLabel("登录邮箱").fill(provisioned.email);
    await dialog.getByLabel("初始密码").fill("pending-provision-password");
    const reopenedSubmit = dialog.getByRole("button", { name: "开通用户", exact: true });
    assert.equal(await reopenedSubmit.isDisabled(), true);
    assert.equal(keys.length, 1);

    releaseFirstRequest.resolve();
    await firstRequestSettled.promise;
    await page.waitForFunction(() => {
      const modal = document.querySelector<HTMLElement>("dialog[open], [role='dialog']");
      const button = [...(modal?.querySelectorAll<HTMLButtonElement>("button") || [])]
        .find((candidate) => candidate.textContent?.trim() === "开通用户");
      return Boolean(button && !button.disabled);
    });
    await reopenedSubmit.click();
    await dialog.getByText("账户映射已完成权威读回", { exact: true }).waitFor({ state: "visible" });

    assert.equal(keys.length, 2);
    assert.ok(keys[0]);
    assert.equal(keys[1], keys[0]);
  } finally {
    releaseFirstRequest.resolve();
    await browser.close();
    await demo.close();
  }
});

test("Operator Account eligibility retains its key across command and readback mismatches", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const eligible = account("acct-eligibility-stale", "eligibility-stale@example.com", {
    workspacePurchaseEnabled: true
  });
  let projection = eligible;
  let attempts = 0;
  const keys: string[] = [];
  let reads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/operator/accounts?*", async (route) => {
      reads += 1;
      await fulfill(route, accountPage([projection]));
    });
    await page.route("**/api/v2/operator/accounts/*/workspace-purchase-eligibility", async (route) => {
      attempts += 1;
      keys.push(route.request().headers()["idempotency-key"] || "");
      // The owner accepts the command, but the account list still reports the
      // old eligibility until the third attempt's readback catches up.
      if (attempts === 3) projection = { ...eligible, workspacePurchaseEnabled: false };
      const result: OperatorWorkspacePurchaseEligibilityCommandDTO = {
        operationId: `workspace-purchase-eligibility-${attempts}`,
        accountId: eligible.sub2apiUserId,
        status: "succeeded",
        workspacePurchaseEnabled: false
      };
      await fulfill(route, result);
    });

    await login(page, demo.origin);
    await openAccounts(page, demo.origin);
    const inspector = await openInspector(page, eligible.email);
    const revoke = inspector.getByRole("switch", { name: "云端 Workspace 新购权限", exact: true });
    const confirmRevoke = async () => {
      await revoke.click();
      await page.getByRole("dialog", { name: "撤销工作空间购买资格" }).getByRole("button", { name: "确认撤销", exact: true }).click();
    };
    // The command is accepted, so the Console reads the account list back.
    // The list still reports the old eligibility, so the readback does not
    // match and the Console keeps its intent instead of claiming a revocation.
    await confirmRevoke();
    await page.getByText(unknownWriteMessage, { exact: true }).waitFor({ state: "visible" });
    assert.equal(reads, 2);
    assert.equal(await page.getByText("已撤销 Workspace 新购资格", { exact: true }).count(), 0);

    await revoke.click();
    await Promise.all([
      page.waitForResponse((response) => response.request().method() === "GET"
        && new URL(response.url()).pathname === "/api/v2/operator/accounts"),
      page.getByRole("dialog", { name: "撤销工作空间购买资格" }).getByRole("button", { name: "确认撤销", exact: true }).click()
    ]);
    await page.getByText(unknownWriteMessage, { exact: true }).waitFor({ state: "visible" });
    assert.equal(reads, 3);
    assert.equal(await page.getByText("已撤销 Workspace 新购资格", { exact: true }).count(), 0);

    await confirmRevoke();
    await page.getByText("已撤销 Workspace 新购资格", { exact: true }).waitFor({ state: "visible" });

    assert.equal(keys.length, 3);
    assert.ok(keys[0]);
    assert.deepEqual(keys, [keys[0], keys[0], keys[0]]);
    assert.equal(reads, 4);
    await accountRow(page, eligible.email).locator('[data-capability="workspace"]').waitFor({ state: "detached" });
    assert.equal(await accountRow(page, eligible.email).locator('[data-capability="workspace"]').count(), 0);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Operator Account session reset discards a stale eligibility intent", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const ineligible = account("acct-eligibility", "eligibility@example.com", { workspacePurchaseEnabled: false });
  let projection = ineligible;
  const keys: string[] = [];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/operator/accounts?*", (route) => fulfill(route, accountPage([projection])));
    await page.route("**/api/v2/operator/accounts/*/workspace-purchase-eligibility", async (route) => {
      keys.push(route.request().headers()["idempotency-key"] || "");
      if (keys.length === 2) projection = { ...ineligible, workspacePurchaseEnabled: true };
      const result: OperatorWorkspacePurchaseEligibilityCommandDTO = {
        operationId: `workspace-purchase-eligibility-${keys.length}`,
        accountId: ineligible.sub2apiUserId,
        status: "succeeded",
        workspacePurchaseEnabled: true
      };
      await fulfill(route, result);
    });

    await login(page, demo.origin);
    await openAccounts(page, demo.origin);
    const firstInspector = await openInspector(page, ineligible.email);
    await firstInspector.getByRole("switch", { name: "云端 Workspace 新购权限", exact: true }).click();
    await page.getByRole("dialog", { name: "授予工作空间购买资格" }).getByRole("button", { name: "确认授予", exact: true }).click();
    await page.getByText(unknownWriteMessage, { exact: true }).waitFor({ state: "visible" });

    await page.getByRole("button", { name: "退出登录", exact: true }).click();
    await page.waitForFunction(() => window.location.pathname === "/");
    await login(page, demo.origin);
    await openAccounts(page, demo.origin);
    const secondInspector = await openInspector(page, ineligible.email);
    await secondInspector.getByRole("switch", { name: "云端 Workspace 新购权限", exact: true }).click();
    await page.getByRole("dialog", { name: "授予工作空间购买资格" }).getByRole("button", { name: "确认授予", exact: true }).click();
    await page.getByText("已授予 Workspace 新购资格", { exact: true }).waitFor({ state: "visible" });

    assert.equal(keys.length, 2);
    assert.ok(keys[0]);
    assert.ok(keys[1]);
    assert.notEqual(keys[1], keys[0]);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Cloud operator pages expose reads, activation and purchase eligibility without retained write controls", { timeout: 60_000 }, async (t) => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage();
    // Authenticate only the isolated fixture. UI identity is the Cloud session
    // returned below; no production cookie or identity translation is used.
    await page.request.post(`${demo.origin}/api/v2/auth/login`, { data: { username: CONSOLE_DEMO_CREDENTIALS.admin.email, password: CONSOLE_DEMO_CREDENTIALS.admin.password } });
    const legacyWrites: string[] = [];
    const cloudEligibilityWrites: string[] = [];
    let revokedActorId = "";
    page.on("request", request => {
      if (request.method() !== "GET" && new URL(request.url()).pathname.startsWith("/api/operator/")) legacyWrites.push(request.url());
    });
    await page.route("**/api/v2/**", async route => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, { actorId: "operator", displayName: "Operator", permissions: ["createPublisherNamespace"], csrfToken: "csrf-fixture", expiresAt: "2099-01-01T00:00:00Z" });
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
      const eligMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/workspace-purchase-eligibility$/.exec(url.pathname);
      if (eligMatch && route.request().method() === "POST") {
        const actorId = decodeURIComponent(eligMatch[1]);
        const body = route.request().postDataJSON() as { confirmationAccountId: string; enabled: boolean; reason: string };
        cloudEligibilityWrites.push(url.pathname);
        if (!body.enabled) revokedActorId = actorId;
        return fulfill(route, {
          operationId: "workspace-purchase-eligibility-cloud-1",
          accountId: actorId,
          status: "succeeded",
          workspacePurchaseEnabled: body.enabled
        });
      }
      if (url.pathname.startsWith("/api/v2/operator/")) {
        // The operator reads come from the owner's own routes; the demo
        // fixture answers them and the test only reflects the revocation it
        // just commanded.
        const response = await page.request.get(route.request().url());
        if (url.pathname === "/api/v2/operator/accounts" && revokedActorId) {
          const payload = await response.json();
          for (const item of payload?.data?.items ?? []) {
            if (String(item.sub2apiUserId) === revokedActorId) item.workspacePurchaseEnabled = false;
          }
          return fulfill(route, payload);
        }
        return route.fulfill({ response });
      }
      return fulfill(route, { error: "fixture_read_unavailable" }, 503);
    });
    for (const path of ["accounts", "announcements", "billing", "resources"]) {
      await page.goto(`${demo.origin}/admin/${path}`, { waitUntil: "networkidle" });
      // The cloud build carries no Control Plane write control. The announcement
      // owner's own publish and withdraw commands are not that: they are the
      // owner's own commands, so the cloud build reaches them, and the retained
      // product's draft command is what stays behind.
      const retainedOnly = ["余额操作", "停用", "新建草稿", "发布", "结束未完成开通并退款", "解析 digest", "提交准入", "设为新开通默认版本", "更新 / 回滚当前 Workspace"];
      for (const name of retainedOnly) {
        assert.equal(await page.getByRole("button", { name, exact: true }).count(), 0, `${path}: ${name}`);
      }
      if (path === "announcements") {
        // The owner publishes one announcement per command, so the cloud build
        // publishes straight from the form and withdraws a published one.
        assert.ok(await page.getByRole("button", { name: "发布公告", exact: true }).count() > 0, "announcements: the owner's publish command");
        assert.ok(await page.getByRole("button", { name: "撤下", exact: true }).count() > 0, "announcements: the owner's withdraw command");
      } else {
        assert.equal(await page.getByRole("button", { name: "撤下", exact: true }).count(), 0, `${path}: 撤下`);
      }
      if (path === "accounts") {
        await page.getByRole("button", { name: "开通用户", exact: true }).waitFor();
        await page.locator(".operator-account-table tbody tr").first().click();
        const inspector = page.locator(".account-inspector-drawer");
        await inspector.waitFor({ state: "visible" });
        for (const forbidden of ["停用"]) {
          assert.equal(await inspector.getByRole("button", { name: forbidden, exact: true }).count(), 0, `drawer: ${forbidden}`);
        }
        const walletButton = inspector.getByRole("button", { name: "余额操作", exact: true });
        await walletButton.waitFor({ state: "visible" });
        assert.equal(await walletButton.isDisabled(), true, "unbound Cloud demo account must keep wallet button disabled");
        await inspector.getByRole("switch", { name: "云端 Workspace 新购权限", exact: true }).click();
        await page.getByRole("button", { name: "确认撤销", exact: true }).click();
        await page.getByText("已撤销 Workspace 新购资格", { exact: true }).waitFor();
      }
    }
    assert.equal(cloudEligibilityWrites.length, 1);
    assert.match(cloudEligibilityWrites[0], /^\/api\/v2\/operator\/accounts\/[^/]+\/workspace-purchase-eligibility$/);
    assert.deepEqual(legacyWrites, []);
  } finally { await browser.close(); await demo.close(); }
});

test("Cloud operator accounts list renders Gateway-only users, supports server search and delegated platform admin toggle", { timeout: 60_000 }, async (t) => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });

  let rootAdmin: OperatorAccountDTO = {
    ...account("43", "operator@example.com"),
    actorId: "43",
    consoleUserId: "",
    role: "admin",
    sub2apiUserId: "43",
    tenantId: "tenant-43",
    walletBindingActive: true,
    platformAdminEnabled: true,
    isBootstrapAdmin: true,
    workspacePurchaseEnabled: true,
    linkRelayEnabled: true,
    serviceEntitlements: [
      {
        serviceId: "netfleet_cloud",
        admissionMode: "active_gateway_default_with_overrides",
        hasExplicitOverride: false,
        enabled: true,
        effectiveEnabled: true,
        role: "user",
        origin: "https://netfleet.example.test",
        usage30dAuthEvents: 18,
        usage30dActiveDays: 7,
        usage30dClientActiveSeconds: 15120,
        usage30dHostOnlineSeconds: 0,
        lastUsedAt: fetchedAt
      }
    ],
    gatewayIdentity: { source: "sub2api", status: "available", available: true, fetchedAt, data: { userId: "43", email: "operator@example.com", status: "active" } },
    wallet: { source: "sub2api", status: "available", available: true, fetchedAt, data: { userId: "43", currency: "USD", usdMicros: "50000000", status: "active" } },
    workspaceCount: { source: "workspace", status: "unavailable", available: false, fetchedAt, reasonCode: "workspace_count_not_read" }
  };
  let gatewayUser: OperatorAccountDTO = {
    ...account("45", "gatewayonly@example.com", { workspacePurchaseEnabled: false }),
    actorId: "45",
    consoleUserId: "",
    role: "user",
    sub2apiUserId: "45",
    platformAdminEnabled: false,
    isBootstrapAdmin: false,
    linkRelayEnabled: false,
    serviceEntitlements: [],
    gatewayIdentity: { source: "sub2api", status: "available", available: true, fetchedAt, data: { userId: "45", email: "gatewayonly@example.com", status: "active" } },
    wallet: { source: "sub2api", status: "available", available: true, fetchedAt, data: { userId: "45", currency: "USD", usdMicros: "12000000", status: "active" } },
    workspaceCount: { source: "workspace", status: "unavailable", available: false, fetchedAt, reasonCode: "workspace_count_not_read" }
  };
  const searchQueries: string[] = [];
  const adminCommands: Array<{ actorId: string; enabled: boolean }> = [];
  const relayCommands: Array<{ actorId: string; enabled: boolean }> = [];
  const packageCommands: Array<{ actorId: string; packageId: string; enabled: boolean }> = [];
  const walletAdjustments: Array<{ tenantId: string; kind: string; amountUSDMicros: string; reason: string }> = [];
  let rechargeRecords: Array<Record<string, unknown>> = [];
  let seedCalls = 0;

  let catalogUnavailable = false;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") {
        return fulfill(route, {
          actorId: "43",
          displayName: "Operator",
          email: "operator@example.com",
          permissions: ["createPublisherNamespace", "listOperatorAccounts", "setPlatformAdmin", "setWorkspacePurchaseEligibility"],
          csrfToken: "csrf-fixture",
          expiresAt: "2099-01-01T00:00:00Z"
        });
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
      if (url.pathname === "/api/v2/operator/accounts" && route.request().method() === "GET") {
        const search = url.searchParams.get("search") || "";
        searchQueries.push(search);
        const all = [rootAdmin, gatewayUser];
        const filtered = search
          ? all.filter((item) => item.email.includes(search) || item.sub2apiUserId === search)
          : all;
        return fulfill(route, {
          source: "tenant+sub2api",
          status: filtered.length ? "available" : "empty",
          available: true,
          fetchedAt,
          data: { items: filtered, total: filtered.length, page: 1, pageSize: 20 }
        });
      }
      const adminMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/platform-admin$/.exec(url.pathname);
      if (adminMatch && route.request().method() === "POST") {
        const actorId = decodeURIComponent(adminMatch[1]);
        const body = route.request().postDataJSON() as { confirmationAccountId: string; enabled: boolean; reason: string };
        assert.equal(body.confirmationAccountId, actorId);
        adminCommands.push({ actorId, enabled: body.enabled });
        gatewayUser = {
          ...gatewayUser,
          platformAdminEnabled: body.enabled,
          role: body.enabled ? "admin" : "user"
        };
        const result: OperatorPlatformAdminCommandDTO = {
          operationId: "platform-admin-cloud-45",
          accountId: actorId,
          status: "succeeded",
          platformAdminEnabled: body.enabled,
          isBootstrapAdmin: false
        };
        return fulfill(route, result);
      }
      const relayMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/link-relay-entitlement$/.exec(url.pathname);
      if (relayMatch && route.request().method() === "POST") {
        const actorId = decodeURIComponent(relayMatch[1]);
        const body = route.request().postDataJSON() as { confirmationAccountId: string; enabled: boolean; reason: string };
        assert.equal(body.confirmationAccountId, actorId);
        relayCommands.push({ actorId, enabled: body.enabled });
        gatewayUser = { ...gatewayUser, linkRelayEnabled: body.enabled };
        return fulfill(route, {
          operationId: "link-relay-cloud-45",
          accountId: actorId,
          status: "succeeded",
          linkRelayEnabled: body.enabled
        });
      }
      if (url.pathname === "/api/v2/operator/software-packages" && route.request().method() === "GET") {
        if (catalogUnavailable) {
          return fulfill(route, {
            source: "console-bff",
            status: "unavailable",
            available: false,
            fetchedAt,
            reasonCode: "catalog_unavailable"
          });
        }
        return fulfill(route, {
          source: "console-bff",
          status: "available",
          available: true,
          fetchedAt,
          data: {
            configured: true,
            items: [
              {
                packageId: "occ",
                displayName: "OPL Claude Code",
                summary: "受限 AI 命令行客户端",
                version: "1.2.3",
                sha256: "a".repeat(64)
              },
              {
                packageId: "glkvm-native",
                displayName: "GLKVM Native",
                summary: "受限硬件控制客户端",
                version: "2.0.0",
                sha256: "b".repeat(64)
              }
            ]
          }
        });
      }
      const pkgMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/package-entitlements$/.exec(url.pathname);
      if (pkgMatch && route.request().method() === "POST") {
        const actorId = decodeURIComponent(pkgMatch[1]);
        const body = route.request().postDataJSON() as { confirmationAccountId: string; packageId: string; enabled: boolean; reason: string };
        assert.equal(body.confirmationAccountId, actorId);
        packageCommands.push({ actorId, packageId: body.packageId, enabled: body.enabled });
        const existing = (gatewayUser.packageEntitlements ?? []).filter((entry) => entry.packageId !== body.packageId);
        existing.push({ packageId: body.packageId, enabled: body.enabled, reason: body.reason });
        gatewayUser = { ...gatewayUser, packageEntitlements: existing };
        return fulfill(route, {
          operationId: `pkg-entitlement-cloud-${actorId}-${body.packageId}`,
          accountId: actorId,
          packageId: body.packageId,
          status: "succeeded",
          enabled: body.enabled
        });
      }
      if (url.pathname === "/api/v2/operator/link-relay/seed-active-users" && route.request().method() === "POST") {
        seedCalls += 1;
        gatewayUser = { ...gatewayUser, linkRelayEnabled: true };
        return fulfill(route, {
          operationId: "link-relay-seed-cloud-1",
          status: "succeeded",
          scannedCount: 2,
          seededCount: 1,
          existingCount: 1
        });
      }
      const walletAdjustMatch = /^\/api\/v2\/admin\/tenants\/([^/]+)\/wallet-adjustments$/.exec(url.pathname);
      if (walletAdjustMatch && route.request().method() === "POST") {
        const tenantId = decodeURIComponent(walletAdjustMatch[1]);
        const body = route.request().postDataJSON() as { kind: string; amountUSDMicros: string; reason: string };
        walletAdjustments.push({ tenantId, ...body });
        rootAdmin = {
          ...rootAdmin,
          wallet: { ...rootAdmin.wallet, available: true, status: "available", data: { userId: "43", currency: "USD", usdMicros: "52500000", status: "active" } }
        };
        rechargeRecords = [{
          id: "wallet-op-43-1",
          kind: body.kind,
          amountUSDMicros: body.amountUSDMicros,
          status: "confirmed",
          actorId: "43",
          reason: body.reason,
          createdAt: fetchedAt,
          updatedAt: fetchedAt
        }];
        return fulfill(route, {
          operationId: "wallet-adjust-op-43",
          owner: "gateway",
          kind: "wallet_adjustment",
          resourceId: tenantId,
          status: "succeeded",
          stage: "succeeded",
          requestId: "req-wallet-43",
          createdAt: fetchedAt,
          updatedAt: fetchedAt
        }, 202);
      }
      if (url.pathname === "/api/v2/admin/recharge-records" && route.request().method() === "GET") {
        return fulfill(route, { items: rechargeRecords });
      }
      return fulfill(route, { error: "fixture_read_unavailable" }, 503);
    });

    await openAccounts(page, demo.origin);

    // Bootstrap root admin role switch is locked while functional capabilities remain manually toggleable, and a bound Cloud tenant allows wallet adjustments + recharge readback.
    const rootInspector = await openInspector(page, rootAdmin.email);
    await rootInspector.getByText("引导根管理员", { exact: true }).first().waitFor({ state: "visible" });
    await rootInspector.locator('[data-service-row="netfleet_cloud"]').getByText(/近 30 天 18 次（7 天） · 客户端活跃 4\.2h/).waitFor({ state: "visible" });
    await rootInspector.locator('[data-service-row="llm_gateway"]').getByText("已授权 · 近 30 天无使用记录", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await rootInspector.getByRole("switch", { name: "平台管理员角色", exact: true }).isDisabled(), true);
    assert.equal(await rootInspector.getByRole("switch", { name: "云端 Workspace 新购权限", exact: true }).isDisabled(), false);
    assert.equal(await rootInspector.getByRole("switch", { name: "OPL Link Relay 转发准入", exact: true }).isDisabled(), false);

    // Verify inspector tabs are never vertically clipped and InfoPopover opens on click.
    const tabGeom = await rootInspector.locator(".account-inspector-tabs").evaluate((el) => ({
      clientHeight: el.clientHeight,
      scrollHeight: el.scrollHeight
    }));
    assert.ok(tabGeom.clientHeight >= 40 && tabGeom.scrollHeight <= tabGeom.clientHeight + 2, `inspector tabs clipped: ${JSON.stringify(tabGeom)}`);
    await rootInspector.getByRole("button", { name: "平台管理员说明", exact: true }).click();
    await page.getByRole("dialog", { name: "平台管理员说明", exact: true }).getByText(/引导根管理员由实例配置固定/).waitFor({ state: "visible" });
    await rootInspector.getByRole("button", { name: "平台管理员说明", exact: true }).click();

    await rootInspector.getByRole("button", { name: "余额操作", exact: true }).click();
    const walletModal = page.getByRole("dialog", { name: "余额操作" });
    await walletModal.getByLabel("金额（USD）").fill("2.5");
    await walletModal.getByLabel("业务原因").fill("vip_topup");
    await walletModal.getByRole("button", { name: "确认操作", exact: true }).click();
    await page.getByRole("dialog", { name: "确认充值" }).getByRole("button", { name: "确认充值", exact: true }).click();
    await page.getByText("余额操作已完成", { exact: true }).waitFor({ state: "visible" });
    await walletModal.getByRole("cell", { name: "vip_topup", exact: true }).waitFor({ state: "visible" });
    await walletModal.getByRole("button", { name: "关闭", exact: true }).first().click();
    await rootInspector.getByRole("button", { name: "关闭详情", exact: true }).click();

    // Gateway-only user omits legacy Control Plane mapping ids, keeps wallet disabled with concise note + InfoPopover, and allows manual switches across all capabilities.
    const gwInspector = await openInspector(page, gatewayUser.email);
    assert.equal(await gwInspector.getByRole("button", { name: "余额操作", exact: true }).isDisabled(), true);
    assert.equal(await gwInspector.getByText("尚未完成 Cloud 钱包绑定").count(), 0);
    assert.equal(await gwInspector.getByText("需要绑定个人租户钱包（用于 Workspace 扣费与 Cloud 调账）").count(), 0);
    await gwInspector.getByText("未绑定租户钱包", { exact: true }).waitFor({ state: "visible" });
    await gwInspector.getByRole("switch", { name: "OPL Gateway 准入", exact: true }).waitFor({ state: "visible" });
    await gwInspector.getByRole("switch", { name: "OPL Link 直连准入", exact: true }).waitFor({ state: "visible" });
    await gwInspector.getByText("OPL Link 云端中转", { exact: true }).waitFor({ state: "visible" });
    await gwInspector.getByText("技术映射与来源读回").click();
    await gwInspector.getByText("OPL Gateway 主体映射", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await gwInspector.getByText("Control Plane 映射", { exact: true }).count(), 0);

    await gwInspector.getByRole("switch", { name: "平台管理员角色", exact: true }).click();
    await page.getByRole("dialog", { name: "授予平台管理员角色" }).getByRole("button", { name: "确认授予", exact: true }).click();
    await page.getByText("已授予平台管理员权限", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await gwInspector.getByRole("switch", { name: "平台管理员角色", exact: true }).isChecked(), true);
    assert.equal(await gwInspector.getByRole("switch", { name: "云端 Workspace 新购权限", exact: true }).isChecked(), false);

    // Grant & revoke Link Relay entitlement from the Inspector Drawer.
    await gwInspector.getByRole("switch", { name: "OPL Link Relay 转发准入", exact: true }).click();
    await page.getByRole("dialog", { name: "授予 OPL Link Relay 转发准入" }).getByRole("button", { name: "确认授予", exact: true }).click();
    await page.getByText("已授予 OPL Link Relay 转发准入", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await gwInspector.getByRole("switch", { name: "OPL Link Relay 转发准入", exact: true }).isChecked(), true);

    await gwInspector.getByRole("switch", { name: "OPL Link Relay 转发准入", exact: true }).click();
    await page.getByRole("dialog", { name: "撤销 OPL Link Relay 转发准入" }).getByRole("button", { name: "确认撤销", exact: true }).click();
    await page.getByText("已撤销 OPL Link Relay 转发准入", { exact: true }).waitFor({ state: "visible" });

    // Obsolete software-whitelist placeholder note is gone, while private software whitelist controls and UniFi 6-slot icons are live.
    assert.equal(await gwInspector.getByText("私有软件（如 occ）白名单接入后，将统一在此管理。", { exact: true }).count(), 0);
    await gwInspector.getByText("私有软件白名单", { exact: true }).waitFor({ state: "visible" });
    await gwInspector.getByRole("switch", { name: "occ 软件包准入", exact: true }).click();
    await page.getByRole("dialog", { name: "授予软件「occ」白名单" }).getByRole("button", { name: "确认授予", exact: true }).click();
    await page.getByText("已授予 occ 准入", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await gwInspector.getByRole("switch", { name: "occ 软件包准入", exact: true }).isChecked(), true);
    await accountRow(page, gatewayUser.email).locator('[data-capability="packages"][data-enabled="true"]').waitFor({ state: "visible" });

    const customPackageInput = gwInspector.getByRole("textbox", { name: "自定义受限软件包 ID" });
    await customPackageInput.fill("Bad Pack!");
    await customPackageInput.blur();
    await gwInspector.getByText("软件包 ID 仅支持小写字母、数字、点、短横线或下划线", { exact: true }).waitFor({ state: "visible" });

    await customPackageInput.fill("keep-pack");
    await gwInspector.getByRole("button", { name: "授予软件", exact: true }).click();
    await page.getByRole("dialog", { name: "授予软件「keep-pack」白名单" }).getByRole("button", { name: "取消", exact: true }).click();
    assert.equal(await customPackageInput.inputValue(), "keep-pack", "cancelling custom package confirmation must preserve typed ID");

    await customPackageInput.fill("custom-pack");
    await gwInspector.getByRole("button", { name: "授予软件", exact: true }).click();
    await page.getByRole("dialog", { name: "授予软件「custom-pack」白名单" }).getByRole("button", { name: "确认授予", exact: true }).click();
    await page.getByText("已授予 custom-pack 准入", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await gwInspector.getByRole("switch", { name: "custom-pack 软件包准入", exact: true }).isChecked(), true);

    await gwInspector.getByRole("switch", { name: "occ 软件包准入", exact: true }).click();
    await page.getByRole("dialog", { name: "撤销软件「occ」白名单" }).getByRole("button", { name: "确认撤销", exact: true }).click();
    await page.getByText("已撤销 occ 准入", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await gwInspector.getByRole("switch", { name: "occ 软件包准入", exact: true }).isChecked(), false);

    // Backfill active Gateway users into Link Relay allowlist and filter via Link Relay chip.
    await page.getByRole("button", { name: "补录存量 Relay 白名单", exact: true }).click();
    await page.getByRole("dialog", { name: "补录存量 Gateway 用户 Link Relay 白名单" }).getByRole("button", { name: "确认补录", exact: true }).click();
    await page.getByText("已扫描 2 位活跃用户：新增 1 位，已有 1 位", { exact: true }).waitFor({ state: "visible" });
    await page.getByRole("button", { name: /Link 中转/ }).click();
    await accountRow(page, gatewayUser.email).waitFor({ state: "visible" });

    // Search input submits server search in Cloud mode.
    const searchBox = page.getByRole("searchbox", { name: "筛选当前页用户" });
    await searchBox.fill("gatewayonly");
    await searchBox.press("Enter");
    await accountRow(page, gatewayUser.email).waitFor({ state: "visible" });
    await page.waitForFunction(() => document.querySelectorAll(".operator-account-table tbody tr").length === 1);

    assert.deepEqual(adminCommands, [{ actorId: "45", enabled: true }]);
    assert.deepEqual(relayCommands, [{ actorId: "45", enabled: true }, { actorId: "45", enabled: false }]);
    assert.deepEqual(packageCommands, [
      { actorId: "45", packageId: "occ", enabled: true },
      { actorId: "45", packageId: "custom-pack", enabled: true },
      { actorId: "45", packageId: "occ", enabled: false }
    ]);
    assert.deepEqual(walletAdjustments, [{ tenantId: "tenant-43", kind: "recharge", amountUSDMicros: "2500000", reason: "vip_topup" }]);
    assert.equal(seedCalls, 1);
    assert.ok(searchQueries.includes("gatewayonly"));

    catalogUnavailable = true;
    await openAccounts(page, demo.origin);
    const unavailableInspector = await openInspector(page, gatewayUser.email);
    await unavailableInspector.getByText("软件目录暂不可用", { exact: true }).waitFor({ state: "visible" });
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Operator Console supports commercial segmentation tabs, Overview classification link, batch triage, Gateway enrollment, and converged inspector tabs", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });

  const commercialCustomer: OperatorAccountDTO = {
    ...account("acct-comm-1", "paying@example.com"),
    sub2apiUserId: "101",
    segment: "external_commercial",
    segmentExplicit: true,
    cloudAdoption: "cloud_activated",
    tenantId: "tenant-101",
    tenantName: "Paying Customer",
    tenantStatus: "active",
    walletBindingActive: true,
    workspacePurchaseEnabled: true,
    linkRelayEnabled: true,
    wallet: source({ userId: "101", currency: "USD", usdMicros: "12000000", status: "active" })
  };

  let unclassifiedGatewayUser: OperatorAccountDTO = {
    ...account("102", "big-test@example.com", { workspacePurchaseEnabled: false }),
    sub2apiUserId: "102",
    consoleUserId: "",
    segment: "unclassified",
    segmentExplicit: false,
    cloudAdoption: "gateway_only_unactivated",
    linkRelayEnabled: false,
    wallet: source({ userId: "102", currency: "USD", usdMicros: "5000000000", status: "active" })
  };

  const batchPayloads: Array<{ actorIds: string[]; segment: string; reason: string }> = [];
  const enrollPayloads: Array<{ actorId: string; segment: string; reason: string }> = [];
  const suspendCalls: string[] = [];

  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") {
        return fulfill(route, {
          actorId: "43",
          displayName: "Operator",
          email: "operator@example.com",
          isOperator: true,
          permissions: ["createPublisherNamespace", "listOperatorAccounts", "setPlatformAdmin", "setWorkspacePurchaseEligibility"],
          csrfToken: "csrf-fixture",
          expiresAt: "2099-01-01T00:00:00Z"
        });
      }
      if (url.pathname === "/api/v2/operator/software-packages") {
        return fulfill(route, source({ configured: true, items: [] }));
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
      if (url.pathname === "/api/v2/operator/announcements") {
        return fulfill(route, source({ items: [], total: 0, page: 1, pageSize: 20 }));
      }
      if (url.pathname === "/api/v2/operator/overview") {
        const unclassifiedCount = unclassifiedGatewayUser.segment === "unclassified" ? 1 : 0;
        const otherCount = ["other", "sandbox_test", "unclassified"].includes(unclassifiedGatewayUser.segment || "") ? 1 : 0;
        const overview: OperatorOverviewDTO = {
          accounts: source({
            total: 1,
            active: 1,
            disabled: 0,
            scope: "external_commercial",
            totalGatewayUsers: 2,
            unclassifiedCount,
            unclassifiedWithBalanceCount: unclassifiedCount,
            internalAndTestCount: unclassifiedGatewayUser.segment === "sandbox_test" ? 1 : 0,
            otherCount
          }),
          wallet: source({ currency: "USD", usdMicros: "12000000" }),
          keys: source({ total: 2 }),
          usage: source({ todayActualCostUsdMicros: 0, totalActualCostUsdMicros: 50000 }),
          workspaces: source({ total: 1 }),
          resources: source({ total: 1 }),
          reconciliation: source({ total: 0 }),
          health: source({
            controlPlane: { status: "healthy", observedAt: fetchedAt, latencyMs: 10 },
            sub2api: { status: "healthy", observedAt: fetchedAt, latencyMs: 12 },
            workspace: { status: "healthy", observedAt: fetchedAt, latencyMs: 8 },
            fabric: { status: "healthy", observedAt: fetchedAt, latencyMs: 15 },
            runtime: { status: "healthy", observedAt: fetchedAt, latencyMs: 9 }
          })
        };
        return fulfill(route, source(overview));
      }
      if (url.pathname === "/api/v2/operator/accounts" && route.request().method() === "GET") {
        const segment = url.searchParams.get("segment") || "external_commercial";
        const all = [commercialCustomer, unclassifiedGatewayUser];
        const items = all.filter((entry) => {
          if (segment === "external_commercial") return entry.segment === "external_commercial";
          if (segment === "unclassified") return entry.segment === "unclassified";
          if (segment === "other") return entry.segment === "other" || entry.segment === "sandbox_test" || entry.segment === "unclassified";
          if (segment === "internal_and_test") return entry.segment === "internal_staff" || entry.segment === "sandbox_test";
          return true;
        });
        return fulfill(route, source({
          items,
          total: items.length,
          page: 1,
          pageSize: 20,
          summary: {
            externalCommercialCount: all.filter((entry) => entry.segment === "external_commercial").length,
            unclassifiedCount: all.filter((entry) => entry.segment === "unclassified").length,
            internalStaffCount: all.filter((entry) => entry.segment === "internal_staff").length,
            sandboxTestCount: all.filter((entry) => entry.segment === "sandbox_test").length,
            otherCount: all.filter((entry) => entry.segment === "other").length,
            unclassifiedWithBalanceCount: all.filter((entry) => entry.segment === "unclassified").length,
            totalGatewayUsers: all.length
          }
        }));
      }
      const singleClassMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/classification$/.exec(url.pathname);
      if (singleClassMatch && route.request().method() === "POST") {
        const actorId = decodeURIComponent(singleClassMatch[1]);
        const body = route.request().postDataJSON() as { segment: OperatorAccountDTO["segment"]; billingGroup?: string; reason: string };
        batchPayloads.push({ actorIds: [actorId], segment: String(body.segment), reason: body.reason });
        unclassifiedGatewayUser = {
          ...unclassifiedGatewayUser,
          segment: body.segment,
          segmentExplicit: true,
          billingGroup: body.billingGroup
        };
        return fulfill(route, {
          operationId: "single-class-op-102",
          accountId: actorId,
          actorId,
          segment: body.segment,
          cloudAdoption: unclassifiedGatewayUser.cloudAdoption || "gateway_only_unactivated",
          walletBindingActive: Boolean(unclassifiedGatewayUser.walletBindingActive),
          status: "succeeded"
        });
      }
      const relayBatchMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/link-relay-entitlement$/.exec(url.pathname);
      if (relayBatchMatch && route.request().method() === "POST") {
        const actorId = decodeURIComponent(relayBatchMatch[1]);
        const body = route.request().postDataJSON() as { enabled: boolean; reason: string };
        assert.ok(body.reason.length > 0);
        if (actorId === "101") {
          commercialCustomer.linkRelayEnabled = body.enabled;
        } else {
          unclassifiedGatewayUser = { ...unclassifiedGatewayUser, linkRelayEnabled: body.enabled };
        }
        return fulfill(route, {
          operationId: `relay-batch-${actorId}`,
          accountId: actorId,
          status: "succeeded",
          linkRelayEnabled: body.enabled
        });
      }
      if (url.pathname === "/api/v2/operator/accounts/classifications/batch" && route.request().method() === "POST") {
        const body = route.request().postDataJSON() as { actorIds: string[]; segment: "other"; reason: string };
        batchPayloads.push(body);
        unclassifiedGatewayUser = {
          ...unclassifiedGatewayUser,
          segment: body.segment,
          segmentExplicit: true
        };
        return fulfill(route, {
          operationId: "batch-op-1",
          updatedCount: 1,
          skippedCount: 0,
          updatedAccountIds: ["102"],
          segment: body.segment,
          status: "succeeded"
        });
      }
      if (url.pathname === "/api/v2/operator/accounts/102/enroll" && route.request().method() === "POST") {
        const body = route.request().postDataJSON() as { segment: "external_commercial"; reason: string };
        enrollPayloads.push({ actorId: "102", segment: body.segment, reason: body.reason });
        unclassifiedGatewayUser = {
          ...unclassifiedGatewayUser,
          accountId: "acct-enrolled-102",
          segment: body.segment,
          segmentExplicit: true,
          cloudAdoption: "cloud_activated",
          tenantId: "tenant-102",
          tenantName: "Enrolled Customer",
          tenantStatus: "active",
          walletBindingActive: true,
          workspacePurchaseEnabled: true
        };
        return fulfill(route, {
          operationId: "enroll-op-102",
          accountId: "acct-enrolled-102",
          actorId: "102",
          tenantId: "tenant-102",
          segment: body.segment,
          cloudAdoption: "cloud_activated",
          walletBindingActive: true,
          status: "succeeded"
        });
      }
      if (url.pathname === "/api/v2/admin/recharge-records" && route.request().method() === "GET") {
        return fulfill(route, { items: [] });
      }
      if (url.pathname === "/api/v2/admin/tenants/tenant-102/suspend" && route.request().method() === "POST") {
        const body = route.request().postDataJSON() as { reason: string };
        assert.equal(body.reason, "operator_console");
        suspendCalls.push("tenant-102");
        unclassifiedGatewayUser = { ...unclassifiedGatewayUser, tenantStatus: "suspended" };
        return fulfill(route, {
          operationId: "op-suspend-102",
          owner: "tenant",
          kind: "tenant_suspend",
          resourceId: "tenant-102",
          status: "succeeded",
          stage: "succeeded",
          requestId: "req-suspend-102",
          createdAt: fetchedAt,
          updatedAt: fetchedAt
        });
      }
      return fulfill(route, { error: `unexpected_route:${url.pathname}` }, 500);
    });

    await page.goto(`${demo.origin}/admin/overview`, { waitUntil: "domcontentloaded" });
    await page.getByText("1 位未归类高余额账号待核对", { exact: true }).waitFor({ state: "visible" });
    await page.getByRole("button", { name: "去核对", exact: true }).click();
    await page.waitForFunction(() => window.location.pathname === "/admin/accounts" && window.location.search.includes("segment=other"));

    const otherTab = page.getByRole("tab", { name: /其他/ });
    assert.equal(await otherTab.getAttribute("aria-selected"), "true");
    await accountRow(page, "big-test@example.com").getByText(/建议：归入其他（高余额/).waitFor({ state: "visible" });

    // Batch classify the high-balance Gateway user into other without requiring any reason input.
    await accountRow(page, "big-test@example.com").getByRole("checkbox", { name: "选择 big-test@example.com" }).click();
    assert.equal(await page.getByLabel("批处理原因").count(), 0);
    await page.locator(".operator-accounts-batchbar .console-field")
      .filter({ has: page.getByText("目标商业分组", { exact: true }) })
      .locator(".console-select")
      .getByRole("button")
      .click();
    await page.getByRole("option", { name: "其他", exact: true }).click();
    await page.getByRole("button", { name: "批量确认分类（1）", exact: true }).click();
    await page.getByRole("dialog", { name: "批量归类 1 位用户" }).getByRole("button", { name: "确认批量归类", exact: true }).click();
    await accountRow(page, "big-test@example.com").getByText("其他", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByText(/建议：归入其他（高余额/).count(), 0);

    // Batch capability toggle works on selected users too.
    await accountRow(page, "big-test@example.com").getByRole("checkbox", { name: "选择 big-test@example.com" }).click();
    await page.getByRole("radio", { name: "批量改权限", exact: true }).click();
    await page.locator(".operator-accounts-batchbar .console-field")
      .filter({ has: page.getByText("目标能力权限", { exact: true }) })
      .locator(".console-select")
      .getByRole("button")
      .click();
    await page.getByRole("option", { name: "OPL Link 云端中转", exact: true }).click();
    await page.getByRole("button", { name: "批量开启（1）", exact: true }).click();
    await page.getByRole("dialog", { name: /批量开启「OPL Link 云端中转」/ }).getByRole("button", { name: "确认批量开启", exact: true }).click();
    await page.getByText("已批量开启 1 位用户的「OPL Link 云端中转」", { exact: true }).waitFor({ state: "visible" });

    // Open Inspector inside 其他 tab: single-account classification & wallet binding require zero reason input.
    const inspector = await openInspector(page, "big-test@example.com");
    assert.equal(await inspector.getByLabel("分类变更原因").count(), 0);
    assert.equal(await inspector.getByRole("button", { name: "保存分组", exact: true }).isDisabled(), false);
    assert.equal(await inspector.getByText("需要绑定个人租户钱包（用于 Workspace 扣费与 Cloud 调账）").count(), 0);
    await inspector.getByRole("button", { name: "查看商业分组与纳管规则", exact: true }).click();
    await page.getByRole("dialog", { name: "查看商业分组与纳管规则", exact: true }).getByText(/纯 API 与 OPL Link 无需绑定个人租户钱包/).waitFor({ state: "visible" });
    await inspector.getByRole("button", { name: "查看商业分组与纳管规则", exact: true }).click();
    await inspector.getByRole("tab", { name: "余额与账本", exact: true }).click();
    await inspector.getByRole("button", { name: "按需绑定租户钱包", exact: true }).click();
    assert.equal(await inspector.getByLabel("绑定原因").count(), 0);
    await inspector.locator(".inspector-empty-guidance .console-field")
      .filter({ has: page.getByText("绑定归属分组", { exact: true }) })
      .locator(".console-select")
      .getByRole("button")
      .click();
    await page.getByRole("option", { name: "OPL Cloud 客户", exact: true }).click();
    await inspector.getByRole("button", { name: "确认绑定", exact: true }).click();

    await page.getByRole("tab", { name: /OPL Cloud 客户/ }).click();
    // Commercial segment rows also expose multi-select checkboxes now.
    await accountRow(page, "paying@example.com").getByRole("checkbox", { name: "选择 paying@example.com" }).waitFor({ state: "attached" });
    const enrolledInspector = await openInspector(page, "big-test@example.com");
    await enrolledInspector.getByRole("tab", { name: "余额与账本", exact: true }).click();
    await enrolledInspector.getByText("tenant-102", { exact: true }).first().waitFor({ state: "visible" });

    await enrolledInspector.getByRole("tab", { name: "生命周期", exact: true }).click();
    await enrolledInspector.getByRole("button", { name: "停用个人租户", exact: true }).click();
    const suspendDialog = page.getByRole("dialog", { name: "停用个人租户" });
    assert.equal(await suspendDialog.getByRole("button", { name: "确认停用", exact: true }).isDisabled(), false);
    await suspendDialog.getByRole("button", { name: "确认停用", exact: true }).click();
    await enrolledInspector.getByRole("button", { name: "恢复个人租户", exact: true }).waitFor({ state: "visible" });

    assert.equal(batchPayloads.length, 1);
    assert.deepEqual(batchPayloads[0], { actorIds: ["102"], segment: "other", reason: "operator_batch_console" });
    assert.deepEqual(enrollPayloads, [{ actorId: "102", segment: "external_commercial", reason: "operator_enroll_cloud" }]);
    assert.deepEqual(suspendCalls, ["tenant-102"]);
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Operator Account exposes service role switching (user/admin) and collapses >6 enabled capabilities cleanly", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const servicePayloads: Array<{ actorId: string; serviceId: string; enabled: boolean; role?: string }> = [];
  let adminAccount: OperatorAccountDTO = {
    ...account("acct-admin-1", "gf@fenggaolab.org", { workspacePurchaseEnabled: true }),
    sub2apiUserId: "6",
    segment: "internal_staff",
    linkRelayEnabled: true,
    serviceEntitlements: [
      { serviceId: "llm_gateway", displayName: "OPL Gateway", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://gateway.medopl.com" },
      { serviceId: "link_remote", displayName: "OPL Link 直连", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://remote.medopl.com" },
      { serviceId: "netfleet_cloud", displayName: "OPL NetFleet", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://netfleet.medopl.com" },
      { serviceId: "opl_desk", displayName: "OPL Desk", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://desk.medopl.com" },
      { serviceId: "mailx_cloud", displayName: "MailX Cloud", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://mailx.medopl.com" },
      { serviceId: "opl_status", displayName: "OPL Status", admissionMode: "allowlist_only", hasExplicitOverride: true, enabled: true, effectiveEnabled: true, role: "user", origin: "https://status.medopl.com" }
    ]
  };
  let disabledAccount: OperatorAccountDTO = {
    ...account("acct-disabled-1", "disabled@example.com", { status: "disabled", workspacePurchaseEnabled: false }),
    sub2apiUserId: "7",
    segment: "internal_staff"
  };

  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await login(page, demo.origin);
    await page.route("**/api/v2/operator/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/operator/accounts" && route.request().method() === "GET") {
        return fulfill(route, source({
          items: [adminAccount, disabledAccount],
          total: 2,
          page: 1,
          pageSize: 20,
          serviceCatalog: [
            { serviceId: "netfleet_cloud", displayName: "OPL NetFleet", enabled: true, admissionMode: "active_gateway_default_with_overrides", defaultOrigin: "https://netfleet.medopl.com", showInConsole: true, allowDcr: false, sortOrder: 10 },
            { serviceId: "opl_desk", displayName: "OPL Desk", enabled: true, admissionMode: "active_gateway_default_with_overrides", defaultOrigin: "https://desk.medopl.com", showInConsole: true, allowDcr: false, sortOrder: 20 },
            { serviceId: "mailx_cloud", displayName: "MailX Cloud", enabled: true, admissionMode: "active_gateway_default_with_overrides", defaultOrigin: "https://mailx.medopl.com", showInConsole: true, allowDcr: false, sortOrder: 30 },
            { serviceId: "opl_status", displayName: "OPL Status", enabled: true, admissionMode: "allowlist_only", defaultOrigin: "https://status.medopl.com", showInConsole: true, allowDcr: false, sortOrder: 40 }
          ],
          summary: {
            externalCommercialCount: 0,
            unclassifiedCount: 0,
            internalStaffCount: 2,
            sandboxTestCount: 0,
            otherCount: 0,
            unclassifiedWithBalanceCount: 0,
            totalGatewayUsers: 2
          }
        }));
      }
      if (url.pathname === "/api/v2/operator/software-packages") {
        return fulfill(route, source({ items: [] }));
      }
      const seMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/service-entitlements\/([^/]+)$/.exec(url.pathname);
      if (seMatch && route.request().method() === "POST") {
        const [, actorId, serviceId] = seMatch;
        const body = route.request().postDataJSON() as { enabled: boolean; role?: string };
        servicePayloads.push({ actorId, serviceId, enabled: body.enabled, role: body.role });
        adminAccount = {
          ...adminAccount,
          serviceEntitlements: (adminAccount.serviceEntitlements || []).map((entry) =>
            entry.serviceId === serviceId
              ? { ...entry, hasExplicitOverride: true, enabled: body.enabled, effectiveEnabled: body.enabled, role: body.role || entry.role }
              : entry
          )
        };
        return fulfill(route, {
          operationId: `op-se-${serviceId}`,
          accountId: actorId,
          serviceId,
          status: "succeeded",
          enabled: body.enabled,
          effectiveEnabled: body.enabled,
          role: body.role || "user"
        });
      }
      return fulfill(route, { error: `unexpected_route:${url.pathname}` }, 500);
    });

    await openAccounts(page, demo.origin);
    await page.getByRole("tab", { name: /内部用户/ }).click();

    const adminRow = accountRow(page, "gf@fenggaolab.org");
    await adminRow.waitFor({ state: "visible" });
    assert.equal(await adminRow.locator(".capability-icon-slot.is-disabled").count(), 0);
    assert.equal(await adminRow.locator(".capability-icon-slot.is-enabled").count(), 5);
    assert.equal(await adminRow.locator('.capability-overflow-chip[data-capability-overflow="3"]').textContent(), "+3");

    const disabledRow = accountRow(page, "disabled@example.com");
    assert.equal(await disabledRow.locator('[data-capability-empty="true"]').textContent(), "未开放");

    const overflowRatio = await page.evaluate(() => {
      const matrix = document.querySelector<HTMLElement>(".operator-account-table .capability-icon-matrix");
      const cell = matrix?.closest("td");
      if (!matrix || !cell) return 999;
      return matrix.getBoundingClientRect().right - cell.getBoundingClientRect().right;
    });
    assert.ok(overflowRatio <= 1, `expected no cell overflow, got delta=${overflowRatio}`);

    const inspector = await openInspector(page, "gf@fenggaolab.org");
    const statusRow = inspector.locator('[data-service-row="opl_status"]');
    await statusRow.getByRole("button", { name: "管理", exact: true }).click();
    await page.getByRole("dialog", { name: "调整 OPL Status 角色为管理员" }).getByRole("button", { name: "设为管理员", exact: true }).click();
    await page.getByText("已将 OPL Status 角色设为管理员", { exact: true }).waitFor({ state: "visible" });

    assert.deepEqual(servicePayloads, [{ actorId: "6", serviceId: "opl_status", enabled: true, role: "admin" }]);
    await statusRow.getByText("管理员", { exact: true }).waitFor({ state: "visible" });
    assert.equal(await statusRow.getByRole("button", { name: "管理", exact: true }).getAttribute("aria-pressed"), "true");
  } finally {
    await browser.close();
    await demo.close();
  }
});
