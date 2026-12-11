import assert from "node:assert/strict";
import test from "node:test";

import type { Page } from "playwright";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { viteClientWithoutHmrTransport } from "../../tools/console-browser-qa.ts";

const fetchedAt = "2026-11-27T12:00:00Z";

interface CloudStubOptions {
  tenantId?: string;
  loginReject?: boolean;
  passkeyLoginStatus?: number;
  workspaceMode?: "forbidden" | "unavailable";
  tenantBillingMode?: "ok" | "unavailable" | "forbidden";
  onRestrictedCall?: (path: string) => void;
  onLoginBody?: (body: Record<string, unknown>) => void;
}

async function installCloudRoutes(page: Page, origin: string, options: CloudStubOptions = {}) {
  const {
    tenantId,
    loginReject = false,
    passkeyLoginStatus = 200,
    workspaceMode = "forbidden",
    tenantBillingMode = "ok",
    onRestrictedCall,
    onLoginBody
  } = options;
  let signedIn = false;
  let agentCreds: Array<{ id: string; label: string; audience: string; issuedAt: string; expiresAt: string; revokedAt?: string }> = [];
  let passkeys: Array<{
    id: string;
    credentialId: string;
    label: string;
    aaguid: string;
    deviceType: string;
    backedUp: boolean;
    transports: string[];
    createdAt: string;
    lastUsedAt?: string;
  }> = [
    {
      id: "pk-initial",
      credentialId: "cred-initial-1",
      label: "已有通行密钥",
      aaguid: "00000000-0000-0000-0000-000000000000",
      deviceType: "multiDevice",
      backedUp: true,
      transports: ["internal", "hybrid"],
      createdAt: fetchedAt
    }
  ];
  let notifState: {
    email: string;
    verified: boolean;
    verifiedAt?: string;
    pendingEmail: string;
    pendingExpiresAt?: string;
    mailerConfigured: boolean;
  } = {
    email: "",
    verified: false,
    pendingEmail: "",
    mailerConfigured: true
  };

  await page.route("**/*", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin !== origin) {
      await route.abort("blockedbyclient");
      return;
    }
    if (url.pathname === "/@vite/client") {
      await route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport });
      return;
    }
    if (!url.pathname.startsWith("/api/v2/")) {
      await route.continue();
      return;
    }

    const json = (body: unknown, status = 200) => route.fulfill({
      status,
      contentType: "application/json",
      body: JSON.stringify(body)
    });

    const sessionPayload = {
      actorId: "120",
      ...(tenantId ? { tenantId } : {}),
      displayName: CONSOLE_DEMO_CREDENTIALS.customer.email,
      ...(tenantId ? { role: "member" } : {}),
      permissions: [],
      csrfToken: "csrf-cloud-test",
      expiresAt: "2099-01-01T00:00:00Z"
    };

    if (url.pathname === "/api/v2/auth/context") return json({ csrfToken: "csrf-login", expiresAt: "2099-01-01T00:00:00Z" });
    if (url.pathname === "/api/v2/auth/login") {
      onLoginBody?.((request.postDataJSON() as Record<string, unknown>) || {});
      if (loginReject) {
        return json({ code: "UNAUTHENTICATED", message: "invalid credentials", requestId: "req-login" }, 401);
      }
      signedIn = true;
      return json(sessionPayload);
    }
    if (url.pathname === "/api/v2/auth/passkeys/login/options" && request.method() === "POST") {
      return json({
        rpId: "cloud.medopl.com",
        publicKey: {
          challenge: "Y2hhbGxlbmdlLTE",
          rpId: "cloud.medopl.com",
          allowCredentials: [],
          userVerification: "preferred"
        }
      });
    }
    if (url.pathname === "/api/v2/auth/passkeys/login/verify" && request.method() === "POST") {
      onLoginBody?.((request.postDataJSON() as Record<string, unknown>) || {});
      if (passkeyLoginStatus === 404) {
        return json({ code: "NOT_FOUND", message: "passkey credential not found", requestId: "req-pk-404" }, 404);
      }
      if (passkeyLoginStatus !== 200) {
        return json({ code: "UNAUTHENTICATED", message: "passkey verification failed", requestId: "req-pk-err" }, passkeyLoginStatus);
      }
      signedIn = true;
      return json(sessionPayload);
    }
    if (url.pathname === "/api/v2/auth/passkeys" && request.method() === "GET") {
      if (!signedIn) return json({ code: "UNAUTHENTICATED", message: "session required", requestId: "req-session" }, 401);
      return json({
        enabled: true,
        rpId: "cloud.medopl.com",
        userHandle: "b3BsLWFjdG9yOjEyMA",
        items: passkeys
      });
    }
    if (url.pathname === "/api/v2/auth/passkeys/register/options" && request.method() === "POST") {
      return json({
        rpId: "cloud.medopl.com",
        publicKey: {
          challenge: "cmVnLWNoYWxsZW5nZQ",
          rp: { id: "cloud.medopl.com", name: "OPL Cloud" },
          user: { id: "b3BsLWFjdG9yOjEyMA", name: CONSOLE_DEMO_CREDENTIALS.customer.email, displayName: "Customer" },
          pubKeyCredParams: [{ type: "public-key", alg: -7 }],
          authenticatorSelection: { residentKey: "required", requireResidentKey: true, userVerification: "preferred" }
        }
      });
    }
    if (url.pathname === "/api/v2/auth/passkeys/register/verify" && request.method() === "POST") {
      const body = (request.postDataJSON() as { label?: string }) || {};
      const created = {
        id: `pk-added-${passkeys.length + 1}`,
        credentialId: `cred-added-${passkeys.length + 1}`,
        label: body.label?.trim() || "通行密钥",
        aaguid: "00000000-0000-0000-0000-000000000000",
        deviceType: "multiDevice",
        backedUp: true,
        transports: ["internal", "hybrid"],
        createdAt: fetchedAt
      };
      passkeys = [created, ...passkeys];
      return json(created);
    }
    if (url.pathname.startsWith("/api/v2/auth/passkeys/") && request.method() === "DELETE") {
      const id = decodeURIComponent(url.pathname.slice("/api/v2/auth/passkeys/".length));
      passkeys = passkeys.filter((item) => item.id !== id);
      return json({}, 204);
    }
    if (url.pathname === "/api/v2/auth/notification-email" && request.method() === "GET") {
      if (!signedIn) return json({ code: "UNAUTHENTICATED", message: "session required", requestId: "req-session" }, 401);
      return json(notifState);
    }
    if (url.pathname === "/api/v2/auth/notification-email/start" && request.method() === "POST") {
      const body = (request.postDataJSON() as { email?: string }) || {};
      notifState = {
        ...notifState,
        pendingEmail: String(body.email || "").trim().toLowerCase(),
        pendingExpiresAt: "2099-01-01T00:10:00Z"
      };
      return json(notifState);
    }
    if (url.pathname === "/api/v2/auth/notification-email/verify" && request.method() === "POST") {
      const boundEmail = notifState.pendingEmail || "alerts@example.test";
      notifState = {
        email: boundEmail,
        verified: true,
        verifiedAt: fetchedAt,
        pendingEmail: "",
        mailerConfigured: true
      };
      return json(notifState);
    }
    if (url.pathname === "/api/v2/auth/notification-email" && request.method() === "DELETE") {
      notifState = { email: "", verified: false, pendingEmail: "", mailerConfigured: true };
      return json({}, 204);
    }
    if (url.pathname === "/api/v2/auth/session") {
      if (!signedIn) return json({ code: "UNAUTHENTICATED", message: "session required", requestId: "req-session" }, 401);
      return json(sessionPayload);
    }
    if (url.pathname === "/api/v2/auth/logout") {
      signedIn = false;
      return json({}, 204);
    }

    if (url.pathname === "/api/v2/wallet") {
      return json({
        source: "gateway",
        status: "available",
        currency: "USD",
        balanceUSDMicros: "54097710000",
        fetchedAt
      });
    }
    if (url.pathname === "/api/v2/usage/summary") {
      return json({
        totalRequests: "221566",
        totalInputTokens: "120000",
        totalOutputTokens: "80000",
        totalTokens: "200000",
        totalActualCostUSDMicros: "27211730000"
      });
    }
    if (url.pathname === "/api/v2/announcements") {
      const pageNum = Number(url.searchParams.get("page") || "1");
      const pageSize = Number(url.searchParams.get("pageSize") || "20");
      return json({
        source: "control-plane",
        status: "empty",
        available: true,
        fetchedAt,
        data: { items: [], total: 0, page: pageNum, pageSize }
      });
    }

    if (url.pathname === "/api/v2/runtime/features") {
      return json({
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
      return json({
        actorId: "120",
        hasWorkspaceTenant: Boolean(tenantId),
        linkRelay: { available: true, enabled: true, updatedAt: fetchedAt },
        services: {
          available: true,
          items: [
            {
              serviceId: "netfleet_cloud",
              displayName: "OPL NetFleet 算力与设备网络",
              admissionMode: "active_gateway_default_with_overrides",
              enabled: true,
              effectiveEnabled: true,
              role: "user",
              origin: "https://netfleet.example.test"
            }
          ]
        },
        softwarePackages: {
          available: true,
          catalogConfigured: true,
          items: [
            {
              packageId: "occ",
              enabled: true,
              catalogAvailable: true,
              displayName: "OPL Claude Code",
              summary: "受限 AI 命令行客户端",
              version: "1.2.3",
              sha256: "a".repeat(64),
              sizeBytes: 2048,
              filename: "occ-1.2.3.tar.gz"
            }
          ]
        }
      });
    }

    if (url.pathname === "/api/v2/gateway/balance-history") {
      return json({
        source: "gateway",
        status: "empty",
        available: true,
        fetchedAt,
        data: { items: [], total: 0, page: 1, pageSize: 20, pages: 1 }
      });
    }

    if (url.pathname === "/api/v2/auth/agent-credentials" && request.method() === "GET") {
      return json({ items: agentCreds });
    }
    if (url.pathname === "/api/v2/auth/agent-credentials" && request.method() === "POST") {
      const body = request.postDataJSON() as { label: string };
      const created = {
        id: "cred-cloud-1",
        label: body.label,
        audience: "opl-cloud-mcp",
        issuedAt: fetchedAt,
        expiresAt: "2099-01-01T00:00:00Z"
      };
      agentCreds = [created, ...agentCreds];
      return json({ ...created, credential: "secret-agent-token-once" }, 201);
    }
    const revokeMatch = /^\/api\/v2\/auth\/agent-credentials\/([^/]+)$/.exec(url.pathname);
    if (revokeMatch && request.method() === "DELETE") {
      const targetId = decodeURIComponent(revokeMatch[1]);
      agentCreds = agentCreds.map((entry) => entry.id === targetId ? { ...entry, revokedAt: fetchedAt } : entry);
      return route.fulfill({ status: 204 });
    }

    if (url.pathname === "/api/v2/tenant/transactions" || url.pathname === "/api/v2/tenant/transactions/trend") {
      if (!tenantId) {
        onRestrictedCall?.(url.pathname);
        return json({ code: "FORBIDDEN", message: "action is not authorized", requestId: "req-tx-403" }, 403);
      }
      if (tenantBillingMode === "forbidden") {
        return json({ code: "FORBIDDEN", message: "action is not authorized", requestId: "req-tx-403" }, 403);
      }
      if (tenantBillingMode === "unavailable") {
        return json({ code: "DEPENDENCY_UNAVAILABLE", message: "publisher request could not be completed", requestId: "req-tx-503" }, 503);
      }
      if (url.pathname.endsWith("/trend")) {
        const days = Array.from({ length: 14 }, (_, idx) => ({
          date: new Date(Date.UTC(2026, 10, 1 + idx)).toISOString().slice(0, 10),
          confirmedChargeUSDMicros: "0",
          confirmedRefundUSDMicros: "0"
        }));
        return json({
          tenantId,
          periodStart: "2026-11-01T00:00:00Z",
          periodEnd: "2026-11-15T00:00:00Z",
          days,
          unknownChargeUSDMicros: "0",
          unknownRefundUSDMicros: "0",
          requestedChargeUSDMicros: "0",
          requestedRefundUSDMicros: "0"
        });
      }
      return json({ items: [] });
    }

    if (url.pathname.startsWith("/api/v2/workspaces")
      || url.pathname.startsWith("/api/v2/packages")
      || url.pathname.startsWith("/api/v2/namespaces")
      || url.pathname.startsWith("/api/v2/catalog/compute-plans")) {
      onRestrictedCall?.(url.pathname);
      if (workspaceMode === "unavailable") {
        return json({ code: "DEPENDENCY_UNAVAILABLE", message: "publisher request could not be completed", requestId: "req-ws-503" }, 503);
      }
      return json({ code: "FORBIDDEN", message: "action is not authorized", requestId: "req-ws-403" }, 403);
    }

    return json({ code: "NOT_FOUND", message: `unexpected ${url.pathname}`, requestId: "req-unexpected" }, 404);
  });
}

async function loginOnPage(page: Page, origin: string) {
  await page.goto(`${origin}/login`, { waitUntil: "networkidle" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

test("PublicHome and split LoginPage enforce generic OPL Cloud UX, accessibility, and auth error mapping", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
      const page = await browser.newPage({ viewport });
      const pageErrors: string[] = [];
      page.on("pageerror", (error) => pageErrors.push(error.message));
      await installCloudRoutes(page, server.origin, { loginReject: true });

      await page.goto(`${server.origin}/`, { waitUntil: "networkidle" });
      await page.getByRole("heading", { name: "让 One Person Lab 在云端持续运行", exact: true }).waitFor({ state: "visible" });
      await page.getByRole("button", { name: "登录", exact: true }).waitFor({ state: "visible" });
      const homeText = (await page.evaluate(() => document.body.innerText)).toLowerCase();
      assert.equal(homeText.includes("medopl"), false, "PublicHome must remain instance-neutral");
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth), false, "PublicHome must not overflow horizontally");

      await page.getByRole("button", { name: "登录", exact: true }).click();
      await page.waitForURL(/\/login$/);
      await page.getByRole("heading", { name: "登录 OPL Cloud", exact: true }).waitFor({ state: "visible" });

      if (viewport.width >= 960) {
        assert.equal(await page.locator(".login-showcase").isVisible(), true);
        assert.equal(await page.locator(".login-mobile-bar").isVisible(), false);
      } else {
        assert.equal(await page.locator(".login-showcase").isVisible(), false);
        assert.equal(await page.locator(".login-mobile-bar").isVisible(), true);
      }

      const email = page.getByLabel("邮箱");
      const password = page.getByLabel("密码");
      assert.equal(await email.getAttribute("type"), "email");
      assert.equal(await email.getAttribute("autocomplete"), "username webauthn");
      assert.equal(await password.getAttribute("type"), "password");
      assert.equal(await password.getAttribute("autocomplete"), "current-password");
      assert.equal(await page.getByLabel("保持登录（30 天）").isChecked(), true);
      const rememberBox = await page.getByLabel("保持登录（30 天）").evaluate((el) => {
        const rect = el.getBoundingClientRect();
        const style = getComputedStyle(el);
        return {
          width: rect.width,
          height: rect.height,
          borderTopWidth: parseFloat(style.borderTopWidth),
          backgroundColor: style.backgroundColor
        };
      });
      assert.ok(rememberBox.width >= 14 && rememberBox.height >= 14, `remember checkbox box should be visible: ${JSON.stringify(rememberBox)}`);
      assert.ok(rememberBox.borderTopWidth > 0 && rememberBox.backgroundColor !== "rgba(0, 0, 0, 0)", `remember checkbox must render visible fill/border: ${JSON.stringify(rememberBox)}`);

      await password.fill("secret-pass");
      await page.getByRole("button", { name: "显示明文", exact: true }).click();
      assert.equal(await password.getAttribute("type"), "text");
      const hideToggle = page.getByRole("button", { name: "隐藏明文", exact: true });
      assert.equal(await hideToggle.getAttribute("aria-pressed"), "true");
      await hideToggle.click();
      assert.equal(await password.getAttribute("type"), "password");

      await email.fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
      await page.getByRole("button", { name: "登录", exact: true }).click();
      await page.getByRole("alert").getByText("邮箱或密码错误，请检查后重试", { exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth), false, "LoginPage must not overflow horizontally");
      assert.deepEqual(pageErrors, []);
      await page.close();
    }
  } finally {
    await browser.close();
    await server.close();
  }
});

test("Non-whitelisted CloudIdentity users see calm notices instead of unavailable retry alerts", { timeout: 90_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    for (const viewport of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
      const restrictedCalls: string[] = [];
      const page = await browser.newPage({ viewport });
      const pageErrors: string[] = [];
      page.on("pageerror", (error) => pageErrors.push(error.message));
      await installCloudRoutes(page, server.origin, {
        onRestrictedCall: (path) => restrictedCalls.push(path)
      });

      await loginOnPage(page, server.origin);
      await page.getByText("$54,097.71", { exact: true }).waitFor({ state: "visible" });
      await page.getByText("$27,211.73", { exact: true }).waitFor({ state: "visible" });
      await page.getByText("221,566", { exact: true }).waitFor({ state: "visible" });
      await page.getByText("暂无消息", { exact: true }).waitFor({ state: "visible" });
      await page.getByText("工作空间尚未开通", { exact: true }).waitFor({ state: "visible" });
      // The personal history of a retired account is not served any more: the
      // overview announces it instead of showing an empty bill collection.
      await page.getByText("历史账单不再提供", { exact: true }).waitFor({ state: "visible" });
      await page.getByRole("heading", { name: /桌面与本地能力/ }).waitFor({ state: "visible" });
      await page.getByText("OPL Link 跨设备连接", { exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.getByText("无历史工作空间扣款记录", { exact: true }).count(), 0);
      assert.equal(await page.getByText("无历史费用记录", { exact: true }).count(), 0);
      assert.equal(await page.locator('.side-nav a[href="/console/workspaces"]').getAttribute("data-nav-muted"), "true");
      assert.equal(await page.locator('.side-nav a[href="/console/agents"]').getAttribute("data-nav-muted"), "true");
      assert.equal(await page.locator(".overview-summary").getByText("未开通", { exact: true }).count(), 1);
      assert.equal(await page.locator('[role="alert"]').count(), 0);
      assert.equal(await page.getByText("暂不可用", { exact: false }).count(), 0);
      assert.equal(await page.getByText("请稍后重试", { exact: false }).count(), 0);
      assert.equal(await page.getByRole("button", { name: "重试", exact: true }).count(), 0);
      assert.equal(await page.getByRole("button", { name: "重试读取工作空间" }).count(), 0);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth), false);

      // Navigate to /console/connections (Desktop Capabilities & Agent Credentials)
      await page.getByRole("button", { name: /管理连接与授权/ }).click();
      await page.waitForURL(/\/console\/connections$/);
      await page.getByRole("heading", { name: /OPL Link 跨设备工作台与连接中继/ }).waitFor({ state: "visible" });
      await page.getByText("OPL NetFleet 算力与设备网络", { exact: true }).waitFor({ state: "visible" });
      await page.getByText("OPL Claude Code", { exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.locator('a[href="/api/v2/agent/connections"]').getAttribute("target"), "_blank");
      const recordRole = viewport.width === 390 ? "list" : "table";
      for (const label of ["配套服务权限明细", "软件包明细"]) {
        await page.getByRole(recordRole, { name: label }).waitFor({ state: "visible" });
      }
      await page.getByLabel("连接名称").fill("MacBook OPL App");
      await page.getByRole("button", { name: /签发连接凭据/ }).click();
      await page.getByText("连接凭据已就绪", { exact: true }).waitFor({ state: "visible" });
      await page.getByRole(recordRole, { name: "本地连接凭据列表" }).waitFor({ state: "visible" });
      await page.getByRole("button", { name: "撤销", exact: true }).first().click();
      await page.getByRole("dialog", { name: "撤销本地连接凭据" }).getByRole("button", { name: "确认撤销", exact: true }).click();
      await page.getByText("连接凭据已撤销", { exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.locator(".desktop-capabilities-stack .table-wrap").evaluateAll((tables) =>
        tables.some((table) => table.scrollWidth > table.clientWidth)), false, "capability table overflow");
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth), false, "/console/connections overflow");

      // Workspace list, Launch, Agents, Publisher stay calm with zero alerts.
      for (const routePath of ["/console/workspaces", "/console/workspaces/new", "/console/agents", "/console/publisher"]) {
        await page.goto(`${server.origin}${routePath}`, { waitUntil: "networkidle" });
        await page.locator('.source-notice[data-notice-kind="permission"]').waitFor({ state: "visible" });
        if (routePath === "/console/workspaces") {
          assert.equal(await page.locator(".workspace-list-head").count(), 0, "restricted workspaces have no table headers");
        }
        assert.equal(await page.locator('[role="alert"]').count(), 0, `${routePath} must not show alerts`);
        assert.equal(await page.getByText("读取失败", { exact: true }).count(), 0, `${routePath} must not show 读取失败`);
        assert.equal(await page.getByText("无法继续", { exact: true }).count(), 0, `${routePath} must not show 无法继续`);
        assert.equal(await page.getByText("暂不可用", { exact: false }).count(), 0, `${routePath} must not say 暂不可用`);
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth), false, `${routePath} overflow`);
      }

      await page.goto(`${server.origin}/console/billing`, { waitUntil: "networkidle" });
      await page.getByText("工作空间订阅尚未开通", { exact: true }).waitFor({ state: "visible" });
      await page.getByRole("heading", { name: "网关余额历史", exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.getByRole("radio", { name: "个人历史账单", exact: true }).count(), 0);
      assert.equal(await page.getByRole("radio", { name: "历史账单归档", exact: true }).count(), 0);
      // The personal history of a retired account is announced, not read: the
      // retired Control Plane route is never asked for.
      await page.getByText("历史账单不再提供", { exact: true }).waitFor({ state: "visible" });
      assert.equal(await page.locator('[role="alert"]').count(), 0);
      assert.equal(await page.getByText("暂不可用", { exact: false }).count(), 0);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth), false);

      assert.deepEqual(restrictedCalls, [], "CloudIdentity session without tenantId must not send doomed 403 workspace/package requests");
      assert.deepEqual(pageErrors, []);
      await page.close();
    }
  } finally {
    await browser.close();
    await server.close();
  }
});

test("Real upstream failures and role denials remain explicit and fail-closed for whitelisted tenants", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    // Case 1: Real 503 outage stays unavailable with retry buttons
    const outagePage = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await installCloudRoutes(outagePage, server.origin, {
      tenantId: "tenant-1",
      workspaceMode: "unavailable",
      tenantBillingMode: "unavailable"
    });
    await loginOnPage(outagePage, server.origin);
    await outagePage.locator(".overview-workspaces").getByText("暂时无法读取工作空间，请稍后重试。", { exact: true }).waitFor({ state: "visible" });
    // The tenant-wide trend and transaction reads are the live owner reads, so
    // their outage stays explicit with a retry. The personal history of a
    // retired account is announced instead of retried.
    await outagePage.getByText("工作空间扣款趋势暂不可用", { exact: true }).waitFor({ state: "visible" });
    await outagePage.getByText("费用记录暂不可用", { exact: true }).waitFor({ state: "visible" });
    await outagePage.getByRole("heading", { name: "最近账户流水", exact: true }).waitFor({ state: "visible" });
    await outagePage.getByRole("button", { name: "重试读取工作空间" }).waitFor({ state: "visible" });
    assert.equal(await outagePage.getByRole("button", { name: "重试", exact: true }).count(), 3);
    await outagePage.close();

    // Case 2: 403 forbidden role keeps permission notices calm without outage retries
    const mixedPage = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await installCloudRoutes(mixedPage, server.origin, {
      tenantId: "tenant-1",
      workspaceMode: "forbidden",
      tenantBillingMode: "forbidden"
    });
    await loginOnPage(mixedPage, server.origin);
    await mixedPage.getByText("无权查看工作空间", { exact: true }).waitFor({ state: "visible" });
    await mixedPage.getByText("仅账户所有者或管理员可查看消费趋势；API 用量与个人余额可正常使用。", { exact: true }).waitFor({ state: "visible" });
    await mixedPage.getByText("仅账户所有者或管理员可查看账户资金流水。", { exact: true }).waitFor({ state: "visible" });
    await mixedPage.getByRole("heading", { name: "最近账户流水", exact: true }).waitFor({ state: "visible" });
    assert.equal(await mixedPage.getByRole("button", { name: "重试读取工作空间" }).count(), 0);
    await mixedPage.close();
  } finally {
    await browser.close();
    await server.close();
  }
});

test("LoginPage supports Passkey authentication, rememberMe toggle, 404 Signal API cleanup, and Account drawer management", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const installWebAuthnMock = async (page: Page) => {
      await page.addInitScript(() => {
        const w = window as unknown as Record<string, unknown>;
        w.__webauthnCalls = { unknownSignals: [], acceptedSignals: [] };
        class MockPublicKeyCredential {
          toJSON() {
            return {};
          }
          static async getClientCapabilities() {
            return { conditionalGet: true, passkeyPlatformAuthenticator: true };
          }
          static parseRequestOptionsFromJSON(json: Record<string, unknown>) {
            return json;
          }
          static parseCreationOptionsFromJSON(json: Record<string, unknown>) {
            return json;
          }
          static async signalUnknownCredential(arg: unknown) {
            (w.__webauthnCalls as { unknownSignals: unknown[] }).unknownSignals.push(arg);
          }
          static async signalAllAcceptedCredentials(arg: unknown) {
            (w.__webauthnCalls as { acceptedSignals: unknown[] }).acceptedSignals.push(arg);
          }
        }
        Object.defineProperty(window, "PublicKeyCredential", { value: MockPublicKeyCredential, configurable: true });
        const mockGet = async (opts: { mediation?: string }) => {
          if (opts?.mediation === "conditional") {
            return await new Promise<null>(() => {});
          }
          return {
            id: "cred-mock-1",
            type: "public-key",
            toJSON: () => ({ id: "cred-mock-1", rawId: "cred-mock-1", type: "public-key", response: {} })
          };
        };
        const mockCreate = async () => ({
          id: "cred-mock-new",
          type: "public-key",
          toJSON: () => ({ id: "cred-mock-new", rawId: "cred-mock-new", type: "public-key", response: {} })
        });
        Object.defineProperty(navigator, "credentials", {
          value: { get: mockGet, create: mockCreate },
          configurable: true
        });
      });
    };

    // Case 1: 404 from verify triggers signalUnknownCredential with server rpId
    const unknownPage = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await installWebAuthnMock(unknownPage);
    await installCloudRoutes(unknownPage, server.origin, { passkeyLoginStatus: 404 });
    await unknownPage.goto(`${server.origin}/login`, { waitUntil: "networkidle" });
    await unknownPage.getByRole("button", { name: "使用通行密钥免密登录", exact: true }).click();
    await unknownPage.getByRole("alert").getByText("该通行密钥已不存在或已被移除，请改用邮箱密码登录后重新添加。", { exact: true }).waitFor({ state: "visible" });
    const unknownSignals = await unknownPage.evaluate(() => (window as unknown as { __webauthnCalls: { unknownSignals: Array<{ rpId: string; credentialId: string }> } }).__webauthnCalls.unknownSignals);
    assert.deepEqual(unknownSignals, [{ rpId: "cloud.medopl.com", credentialId: "cred-mock-1" }]);
    await unknownPage.close();

    // Case 2: Successful passkey login + Account drawer passkey registration and deletion
    const loginBodies: Array<Record<string, unknown>> = [];
    const okPage = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    const okErrors: string[] = [];
    okPage.on("pageerror", (e) => okErrors.push(e.message));
    await installWebAuthnMock(okPage);
    await installCloudRoutes(okPage, server.origin, {
      passkeyLoginStatus: 200,
      onLoginBody: (body) => loginBodies.push(body)
    });
    await okPage.goto(`${server.origin}/login`, { waitUntil: "networkidle" });
    await okPage.getByLabel("保持登录（30 天）").uncheck();
    await okPage.getByRole("button", { name: "使用通行密钥免密登录", exact: true }).click();
    await okPage.waitForURL(/\/console\/overview$/);
    assert.equal(loginBodies[0]?.rememberMe, false);

    // Open Account drawer -> verify and unbind notification email -> register & delete passkey
    await okPage.getByRole("button", { name: "账号信息", exact: true }).first().click();
    await okPage.locator(".account-notif-email").getByLabel("接收通知的邮箱地址").fill("alerts@example.test");
    await okPage.locator(".account-notif-email").getByRole("button", { name: "发送验证码", exact: true }).click();
    await okPage.locator(".account-notif-email").getByLabel("6 位邮箱验证码").fill("123456");
    await okPage.locator(".account-notif-email").getByRole("button", { name: "确认验证", exact: true }).click();
    await okPage.locator(".account-notif-email").getByText("alerts@example.test", { exact: true }).waitFor({ state: "visible" });
    await okPage.getByRole("button", { name: "解绑通知邮箱 alerts@example.test", exact: true }).click();
    await okPage.locator(".account-notif-email").getByText("未绑定", { exact: true }).waitFor({ state: "visible" });

    await okPage.locator(".account-passkeys").getByText("已有通行密钥", { exact: true }).waitFor({ state: "visible" });
    await okPage.getByLabel("新通行密钥名称").fill("MacBook Touch ID");
    await okPage.getByRole("button", { name: "添加通行密钥", exact: true }).click();
    await okPage.locator(".account-passkeys").getByText("MacBook Touch ID", { exact: true }).waitFor({ state: "visible" });

    await okPage.getByRole("button", { name: "移除通行密钥 已有通行密钥", exact: true }).click();
    await okPage.locator(".account-passkeys").getByText("已有通行密钥", { exact: true }).waitFor({ state: "detached" });
    const acceptedSignals = await okPage.evaluate(() => (window as unknown as { __webauthnCalls: { acceptedSignals: Array<{ rpId: string; userId: string; allAcceptedCredentialIds: string[] }> } }).__webauthnCalls.acceptedSignals);
    assert.deepEqual(acceptedSignals, [{ rpId: "cloud.medopl.com", userId: "b3BsLWFjdG9yOjEyMA", allAcceptedCredentialIds: ["cred-added-2"] }]);
    assert.deepEqual(okErrors, []);
    await okPage.close();
  } finally {
    await browser.close();
    await server.close();
  }
});
