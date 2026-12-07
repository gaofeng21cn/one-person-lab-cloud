import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import type {
  OperatorOidcClientEntryDTO,
  OperatorServiceCatalogEntryDTO,
  OperatorServiceUsageUserItemDTO
} from "../../apps/console-ui/src/api/admin-services-api.ts";
import { cloudOperatorSession, fulfillJson, routeCloudConsole } from "./cloud-browser-session.ts";

test("Admin services & OIDC page renders usage telemetry, fail-closed onboarding self-grant, usage drill-down drawer, and OIDC clients", { timeout: 180_000 }, async () => {
  const shotDir = process.env.QA_SHOT_DIR ? path.resolve(process.env.QA_SHOT_DIR) : "";
  if (shotDir) fs.mkdirSync(shotDir, { recursive: true });
  const snap = async (target: { screenshot: (opts: { path: string; fullPage?: boolean }) => Promise<unknown> }, name: string, fullPage = false) => {
    if (!shotDir) return;
    await target.screenshot({ path: path.join(shotDir, name), fullPage });
  };

  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });

  const services: OperatorServiceCatalogEntryDTO[] = [
    {
      serviceId: "link_relay",
      displayName: "Relay Acceleration",
      description: "TURN and encrypted relay transport.",
      defaultOrigin: "https://link.example.invalid",
      audience: "opl-link-relay",
      admissionMode: "allowlist_only",
      homepageUrl: "https://link.example.invalid",
      iconKey: "radio",
      showInConsole: true,
      allowDcr: false,
      dcrAllowedRedirectHosts: [],
      enabled: true,
      hasTelemetryToken: false,
      sortOrder: 10,
      configSource: "env_seed"
    },
    {
      serviceId: "mailx_web",
      displayName: "Mailx Web",
      description: "Webmail and remote MCP workspace integration.",
      defaultOrigin: "https://mailx.example.invalid",
      audience: "mailx-web",
      admissionMode: "active_gateway_default_with_overrides",
      homepageUrl: "https://mailx.example.invalid",
      iconKey: "mail",
      showInConsole: true,
      allowDcr: false,
      dcrAllowedRedirectHosts: [],
      enabled: true,
      hasTelemetryToken: false,
      sortOrder: 20,
      configSource: "env_seed"
    },
    {
      serviceId: "legacy_seed",
      displayName: "Netfleet Cloud",
      description: "Tombstoned seed service awaiting re-enable.",
      defaultOrigin: "https://mesh.example.invalid",
      audience: "opl-mesh",
      admissionMode: "commercial_customer_default_with_overrides",
      homepageUrl: "https://mesh.example.invalid",
      iconKey: "network",
      showInConsole: false,
      allowDcr: false,
      dcrAllowedRedirectHosts: [],
      enabled: false,
      hasTelemetryToken: false,
      sortOrder: 30,
      configSource: "env_seed"
    }
  ];

  const clients: OperatorOidcClientEntryDTO[] = [
    {
      clientId: "mailx-web-sso",
      displayName: "Mailx Web SSO",
      redirectUris: ["https://mailx.example.invalid/api/v1/auth/oidc/callback"],
      scopes: ["openid", "profile", "email", "offline_access"],
      serviceId: "mailx_web",
      public: false,
      registrationSource: "operator",
      enabled: true,
      configSource: "env_seed",
      hasClientSecret: true,
      lastUsedAt: "2026-12-04T08:00:00Z"
    }
  ];

  let mailxUsers: OperatorServiceUsageUserItemDTO[] = [
    {
      actorId: "43",
      email: "operator@example.com",
      displayName: "Operator",
      segment: "internal_staff",
      accountStatus: "active",
      entitled: true,
      entitlementSource: "explicit_enabled",
      role: "admin",
      activeDays: 5,
      authEvents: 14,
      grantIssues: 2,
      oidcLogins: 6,
      oidcRefreshes: 6,
      sessionCount: 4,
      clientActiveSeconds: 7200,
      hostOnlineSeconds: 0,
      firstUsedAt: "2026-12-01T08:00:00Z",
      lastUsedAt: "2026-12-06T10:00:00Z"
    },
    {
      actorId: "102",
      email: "unused-customer@example.com",
      displayName: "Unused Customer",
      segment: "external_commercial",
      accountStatus: "active",
      entitled: true,
      entitlementSource: "default_enabled",
      role: "user",
      activeDays: 0,
      authEvents: 0,
      grantIssues: 0,
      oidcLogins: 0,
      oidcRefreshes: 0,
      sessionCount: 0,
      clientActiveSeconds: 0,
      hostOnlineSeconds: 0
    },
    {
      actorId: "103",
      email: "qa-sandbox@example.com",
      displayName: "QA Sandbox",
      segment: "sandbox_test",
      accountStatus: "active",
      entitled: true,
      entitlementSource: "default_enabled",
      role: "user",
      activeDays: 0,
      authEvents: 0,
      grantIssues: 0,
      oidcLogins: 0,
      oidcRefreshes: 0,
      sessionCount: 0,
      clientActiveSeconds: 0,
      hostOnlineSeconds: 0
    }
  ];

  const seenSummaryWindows: number[] = [];
  const createdServicePayloads: Array<Record<string, unknown>> = [];
  const entitlementCommands: Array<{ actorId: string; serviceId: string; enabled: boolean }> = [];

  try {
    const context = await browser.newContext({ viewport: { width: 1366, height: 902 }, deviceScaleFactor: 2, permissions: ["clipboard-read", "clipboard-write"] });
    const page = await context.newPage();
    await routeCloudConsole(page, {
      session: cloudOperatorSession,
      overrides: [
        async (route, pathname, method) => {
          if (pathname === "/api/v2/operator/services" && method === "GET") {
            await fulfillJson(route, { items: services });
            return true;
          }
          if (pathname === "/api/v2/operator/services/usage-summary" && method === "GET") {
            const url = new URL(route.request().url());
            const windowDays = Number(url.searchParams.get("windowDays") || "30");
            seenSummaryWindows.push(windowDays);
            const entitledCount = mailxUsers.filter((u) => u.entitled).length;
            const activeCount = mailxUsers.filter((u) => u.authEvents > 0).length;
            const unusedCount = mailxUsers.filter((u) => u.entitled && u.authEvents === 0).length;
            await fulfillJson(route, {
              windowDays,
              items: [
                {
                  serviceId: "link_relay",
                  entitledUserCount: 2,
                  activeUserCount: 1,
                  entitledUnusedCount: 1,
                  totalAuthEvents: 9,
                  totalSessions: 2,
                  totalClientActiveSeconds: 3600,
                  totalHostOnlineSeconds: 86400,
                  lastUsedAt: "2026-12-06T09:00:00Z",
                  hasDurationTelemetry: true
                },
                {
                  serviceId: "mailx_web",
                  entitledUserCount: entitledCount,
                  activeUserCount: activeCount,
                  entitledUnusedCount: unusedCount,
                  totalAuthEvents: windowDays === 7 ? 5 : 14,
                  totalSessions: 4,
                  totalClientActiveSeconds: 7200,
                  totalHostOnlineSeconds: 0,
                  lastUsedAt: "2026-12-06T10:00:00Z",
                  hasDurationTelemetry: true
                }
              ]
            });
            return true;
          }
          if (pathname === "/api/v2/operator/services/mailx_web/usage-users" && method === "GET") {
            const url = new URL(route.request().url());
            const windowDays = Number(url.searchParams.get("windowDays") || "30");
            const usageFilter = url.searchParams.get("usageFilter") || "all";
            const hideTest = url.searchParams.get("hideTestAccounts") === "true";
            let pool = [...mailxUsers];
            if (hideTest) {
              pool = pool.filter((u) => u.segment !== "other" && u.segment !== "sandbox_test");
            }
            const activeTotal = pool.filter((u) => u.authEvents > 0).length;
            const unusedTotal = pool.filter((u) => u.entitled && u.authEvents === 0).length;
            const allTotal = pool.length;
            const items = pool.filter((u) => {
              if (usageFilter === "active") return u.authEvents > 0;
              if (usageFilter === "unused") return u.entitled && u.authEvents === 0;
              return true;
            });
            await fulfillJson(route, {
              serviceId: "mailx_web",
              windowDays,
              total: items.length,
              page: 1,
              pageSize: 50,
              activeTotal,
              unusedTotal,
              allTotal,
              items
            });
            return true;
          }
          const entMatch = /^\/api\/v2\/operator\/accounts\/([^/]+)\/service-entitlements\/([^/]+)$/.exec(pathname);
          if (entMatch && method === "POST") {
            const actorId = decodeURIComponent(entMatch[1]);
            const serviceId = decodeURIComponent(entMatch[2]);
            const body = route.request().postDataJSON() as { enabled: boolean };
            entitlementCommands.push({ actorId, serviceId, enabled: Boolean(body.enabled) });
            mailxUsers = mailxUsers.map((u) =>
              u.actorId === actorId
                ? {
                    ...u,
                    entitled: Boolean(body.enabled),
                    entitlementSource: body.enabled ? "explicit_enabled" : "explicit_disabled"
                  }
                : u
            );
            await fulfillJson(route, {
              operationId: `op-ent-${actorId}`,
              accountId: actorId,
              serviceId,
              status: "succeeded",
              enabled: Boolean(body.enabled),
              effectiveEnabled: Boolean(body.enabled),
              role: "user"
            });
            return true;
          }
          if (pathname === "/api/v2/operator/services" && method === "POST") {
            const body = route.request().postDataJSON() as Record<string, unknown>;
            createdServicePayloads.push(body);
            const created: OperatorServiceCatalogEntryDTO = {
              serviceId: String(body.serviceId),
              displayName: String(body.displayName || body.serviceId),
              description: String(body.description || ""),
              defaultOrigin: String(body.defaultOrigin || ""),
              audience: String(body.audience || ""),
              admissionMode: String(body.admissionMode || "allowlist_only"),
              homepageUrl: String(body.homepageUrl || ""),
              iconKey: String(body.iconKey || "globe"),
              showInConsole: Boolean(body.showInConsole),
              allowDcr: Boolean(body.allowDcr),
              dcrAllowedRedirectHosts: Array.isArray(body.dcrAllowedRedirectHosts) ? body.dcrAllowedRedirectHosts.map(String) : [],
              enabled: body.enabled !== false,
              hasTelemetryToken: false,
              sortOrder: Number(body.sortOrder || 100),
              configSource: "database"
            };
            services.push(created);
            await fulfillJson(route, { operationId: "op-svc-create", status: "succeeded", entry: created }, 201);
            return true;
          }
          if (pathname === "/api/v2/operator/services/mailx_mcp/rotate-telemetry-token" && method === "POST") {
            assert.equal(route.request().headers()["x-csrf-token"], cloudOperatorSession.csrfToken);
            assert.match(route.request().headers()["idempotency-key"], /^svc-telemetry:mailx_mcp:/);
            const entry = services.find((service) => service.serviceId === "mailx_mcp")!;
            const issuedTelemetryToken = entry.hasTelemetryToken ? "fixture-replacement-token" : "fixture-initial-token";
            entry.hasTelemetryToken = true;
            await fulfillJson(route, { operationId: "op-telemetry-rotate", status: "succeeded", entry, issuedTelemetryToken });
            return true;
          }
          if (pathname.startsWith("/api/v2/operator/services/") && method === "PUT") {
            const svcId = decodeURIComponent(pathname.slice("/api/v2/operator/services/".length));
            const body = route.request().postDataJSON() as Record<string, unknown>;
            const idx = services.findIndex((item) => item.serviceId === svcId);
            if (idx >= 0) {
              services[idx] = {
                ...services[idx],
                enabled: Boolean(body.enabled),
                displayName: String(body.displayName || services[idx].displayName),
                configSource: "database"
              };
              await fulfillJson(route, { operationId: "op-svc-put", status: "succeeded", entry: services[idx] });
              return true;
            }
          }
          if (pathname === "/api/v2/operator/oidc-clients" && method === "GET") {
            await fulfillJson(route, { items: clients });
            return true;
          }
          if (pathname === "/api/v2/operator/oidc-clients" && method === "POST") {
            const body = route.request().postDataJSON() as Record<string, unknown>;
            const created: OperatorOidcClientEntryDTO = {
              clientId: String(body.clientId || "generated-client-id"),
              displayName: String(body.displayName || "Generated Client"),
              redirectUris: Array.isArray(body.redirectUris) ? body.redirectUris.map(String) : [],
              scopes: Array.isArray(body.scopes) ? body.scopes.map(String) : ["openid"],
              serviceId: String(body.serviceId || ""),
              public: Boolean(body.public),
              registrationSource: "operator",
              enabled: body.enabled !== false,
              configSource: "database",
              hasClientSecret: !body.public
            };
            clients.push(created);
            await fulfillJson(route, {
              operationId: "op-cli-create",
              status: "succeeded",
              client: created,
              issuedClientSecret: created.public ? undefined : "oplcs_live_secret_once"
            }, 201);
            return true;
          }
          return false;
        }
      ]
    });

    await page.goto(`${demo.origin}/login`, { waitUntil: "domcontentloaded" });
    await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.admin.email);
    await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.admin.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/console\/overview$/);

    await page.goto(`${demo.origin}/admin/services`, { waitUntil: "networkidle" });
    const panel = page.getByRole("region", { name: "应用接入与单点登录" });
    await panel.waitFor({ state: "visible" });

    // Brand label normalization ("Mailx Web" -> "MailX Web", "Netfleet Cloud" -> "NetFleet Cloud")
    await panel.getByText("MailX Web", { exact: true }).waitFor({ state: "visible" });
    await panel.getByText("NetFleet Cloud", { exact: true }).waitFor({ state: "visible" });

    // Verify usage overview column renders active/entitled counts and client vs host durations
    const mailxRow = panel.locator("tbody tr").filter({ hasText: "mailx_web" });
    await mailxRow.getByText("活跃 1 / 授权 3 人", { exact: true }).waitFor({ state: "visible" });
    await mailxRow.getByText(/登录\/授权 14 次 · 客户端活跃 2h/).waitFor({ state: "visible" });
    const relayRow = panel.locator("tbody tr").filter({ hasText: "link_relay" });
    await relayRow.getByText(/客户端活跃 1h · 宿主在线 24h/).waitFor({ state: "visible" });
    await snap(page, "01-desktop-1366-services.png", true);

    // Switch statistical window 30d -> 7d -> 30d
    await panel.getByRole("radio", { name: "近 7 天", exact: true }).click();
    await panel.getByRole("columnheader", { name: "近 7 天使用", exact: true }).waitFor({ state: "visible" });
    await mailxRow.getByText(/登录\/授权 5 次/).waitFor({ state: "visible" });
    await panel.getByRole("radio", { name: "近 30 天", exact: true }).click();
    await mailxRow.getByText(/登录\/授权 14 次/).waitFor({ state: "visible" });
    assert.ok(seenSummaryWindows.includes(7) && seenSummaryWindows.includes(30));

    // Open 使用明细 slide-over drawer, filter active vs unused, hide test accounts, and revoke unused user
    await mailxRow.getByRole("button", { name: "使用明细" }).click();
    const usageDrawer = page.getByRole("dialog", { name: "使用明细 · MailX Web" });
    await usageDrawer.waitFor({ state: "visible" });
    await usageDrawer.getByText("unused-customer@example.com · #102", { exact: true }).waitFor({ state: "visible" });
    await usageDrawer.getByText("qa-sandbox@example.com · #103", { exact: true }).waitFor({ state: "visible" });

    await usageDrawer.getByRole("radio", { name: /实际使用/ }).click();
    await usageDrawer.getByText("operator@example.com · #43", { exact: true }).waitFor({ state: "visible" });
    await usageDrawer.getByText("unused-customer@example.com · #102", { exact: true }).waitFor({ state: "detached" });

    await usageDrawer.getByRole("radio", { name: /仅授权未使用/ }).click();
    await usageDrawer.getByText("unused-customer@example.com · #102", { exact: true }).waitFor({ state: "visible" });
    await usageDrawer.getByText("qa-sandbox@example.com · #103", { exact: true }).waitFor({ state: "visible" });

    await usageDrawer.getByLabel("隐藏测试/其他账号").check();
    await page.waitForFunction(() => !document.body.textContent?.includes("qa-sandbox@example.com"));
    await usageDrawer.getByRole("button", { name: "撤销授权", exact: true }).click();
    await usageDrawer.getByText("当前筛选条件下暂无匹配的已授权或活跃用户。", { exact: true }).waitFor({ state: "visible" });
    await usageDrawer.getByRole("button", { name: "关闭使用明细", exact: true }).click();
    assert.deepEqual(entitlementCommands, [{ actorId: "102", serviceId: "mailx_web", enabled: false }]);

    // Live KPI band metrics update
    await page.locator(".account-band").getByText("2 已启用", { exact: true }).waitFor({ state: "visible" });
    await page.locator(".account-band").getByText("1 有效", { exact: true }).waitFor({ state: "visible" });

    // SegmentedControl does not emit nested duplicate radiogroup roles
    const nestedRadiogroups = await page.evaluate(() =>
      document.querySelectorAll("[role='radiogroup'] [role='radiogroup']").length
    );
    assert.equal(nestedRadiogroups, 0, "SegmentedControl should not nest duplicate radiogroups");

    // 1-click re-enable on tombstoned seed service
    const tombstonedRow = panel.locator("tbody tr").filter({ hasText: "legacy_seed" });
    await tombstonedRow.getByRole("button", { name: "启用", exact: true }).click();
    await panel.getByText(/服务「NetFleet Cloud」已恢复启用/).waitFor({ state: "visible" });
    await page.locator(".account-band").getByText("3 已启用", { exact: true }).waitFor({ state: "visible" });

    // Modal defaults to fail-closed allowlist_only AND checked self-grant checkbox!
    await panel.getByRole("button", { name: "接入新应用" }).click();
    const serviceDialog = page.locator("dialog.console-modal[open]");
    await serviceDialog.waitFor({ state: "visible" });
    assert.equal(await serviceDialog.getByLabel("默认准入模式").inputValue(), "allowlist_only");
    const selfGrantBox = serviceDialog.getByRole("checkbox", { name: /同时授权当前管理员用于开发测试/ });
    assert.equal(await selfGrantBox.isChecked(), true);

    await serviceDialog.getByLabel("服务标识 (service_id)").fill("mailx_mcp");
    await serviceDialog.getByLabel("显示名称").fill("MailX 远程 MCP");
    await serviceDialog.getByLabel("默认服务入口 (default_origin)").fill("https://mcp.example.invalid");
    await serviceDialog.getByLabel("令牌受众标识 (audience)").fill("mailx-mcp");
    await serviceDialog.getByLabel("图标键 (icon_key)").selectOption("mail");
    await serviceDialog.getByLabel("启用受控 RFC 7591 动态客户端注册").check();
    await serviceDialog.getByLabel(/DCR 允许回调域名白名单/).fill("claude.ai\n127.0.0.1");
    await snap(page, "02-modal-service.png");
    await serviceDialog.getByRole("button", { name: "保存并即时生效" }).click();
    await panel.getByText(/服务「MailX 远程 MCP」已即时生效/).waitFor({ state: "visible" });
    await page.locator(".account-band").getByText("已开启", { exact: true }).waitFor({ state: "visible" });
    assert.equal(createdServicePayloads.length, 1);
    assert.equal(createdServicePayloads[0].admissionMode, "allowlist_only");
    assert.equal(createdServicePayloads[0].grantCallerAccess, true);

    const serviceRow = panel.locator("tbody tr").filter({ hasText: "mailx_mcp" });
    await serviceRow.getByRole("button", { name: "编辑", exact: true }).click();
    const editor = page.getByRole("dialog", { name: "编辑接入应用 · mailx_mcp" });
    for (const [action, token] of [
      ["生成遥测密钥", "fixture-initial-token"],
      ["轮换遥测密钥", "fixture-replacement-token"]
    ]) {
      await editor.getByRole("button", { name: action, exact: true }).click();
      await page.getByRole("button", { name: `确认${action}`, exact: true }).click();
      const tokenDialog = page.getByRole("dialog", { name: "一次性展示遥测密钥" });
      await tokenDialog.getByText(token, { exact: true }).waitFor({ state: "visible" });
      await tokenDialog.getByRole("button", { name: "复制 遥测密钥", exact: true }).click();
      await page.waitForFunction(async (expected) => (await navigator.clipboard.readText()) === expected, token);
      await tokenDialog.getByRole("button", { name: "我已妥善保存" }).click();
      await page.getByText(token, { exact: true }).waitFor({ state: "detached" });
    }
    await editor.getByRole("button", { name: "取消", exact: true }).click();

    // Switch to OIDC Clients view, verify zero .api-endpoint-row class collision & create confidential client
    await panel.getByRole("radio", { name: /登录客户端/ }).click();
    await panel.getByText("MailX Web SSO", { exact: true }).waitFor({ state: "visible" });
    const endpointCollisionCount = await panel.locator(".api-endpoint-row").count();
    assert.equal(endpointCollisionCount, 0, "OIDC table must not reuse .api-endpoint-row layout class");
    await snap(page, "03-desktop-1366-oidc.png", true);

    await panel.getByRole("button", { name: "新增登录客户端" }).click();
    const clientDialog = page.locator("dialog.console-modal[open]");
    await clientDialog.waitFor({ state: "visible" });
    await clientDialog.getByLabel("Client ID（留空自动生成）").fill("mailx-mcp-confidential");
    await clientDialog.getByLabel("客户端显示名称").fill("MailX MCP Confidential");
    await clientDialog.getByLabel("关联配套服务（受该服务准入权限约束）").selectOption("mailx_mcp");
    await clientDialog.getByLabel("回调地址列表 (redirect_uris)").fill("https://mcp.example.invalid/oauth/callback");
    await snap(page, "04-modal-oidc-client.png");
    await clientDialog.getByRole("button", { name: "保存客户端" }).click();

    // Verify one-time issued secret modal
    const secretDialog = page.locator("dialog.console-modal[open]").filter({ hasText: "一次性展示客户端密钥" });
    await secretDialog.waitFor({ state: "visible" });
    await secretDialog.getByText("oplcs_live_secret_once", { exact: true }).waitFor({ state: "visible" });
    await snap(page, "05-modal-issued-secret.png");
    await secretDialog.getByRole("button", { name: "我已妥善保存" }).click();

    // Mobile viewport (390x844) cards keep horizontal bounds and panel insets
    await page.setViewportSize({ width: 390, height: 844 });
    await panel.locator(".runtime-versions-mobile").waitFor({ state: "visible" });
    await snap(page, "06-mobile-390-oidc.png", true);
    await panel.getByRole("radio", { name: /已接入应用/ }).click();
    await page.waitForTimeout(150);
    await snap(page, "07-mobile-390-services.png", true);
    const mobileOverflow = await page.evaluate(() => ({
      docScroll: document.documentElement.scrollWidth,
      innerWidth: window.innerWidth
    }));
    assert.ok(mobileOverflow.docScroll <= mobileOverflow.innerWidth + 1, "Mobile /admin/services must not overflow horizontally");

    await context.close();
  } finally {
    await browser.close();
    await demo.close();
  }
});
