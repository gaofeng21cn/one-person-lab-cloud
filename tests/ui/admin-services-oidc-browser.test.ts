import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import type {
  OperatorOidcClientEntryDTO,
  OperatorServiceCatalogEntryDTO
} from "../../apps/console-ui/src/api/admin-services-api.ts";
import { cloudOperatorSession, fulfillJson, routeCloudConsole } from "./cloud-browser-session.ts";

test("Admin services & OIDC page aligns tables, normalizes brand labels, and keeps dialog Select interactive", { timeout: 180_000 }, async () => {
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

  try {
    const context = await browser.newContext({ viewport: { width: 1366, height: 902 }, deviceScaleFactor: 2 });
    const page = await context.newPage();
    await routeCloudConsole(page, {
      session: cloudOperatorSession,
      overrides: [
        async (route, pathname, method) => {
          if (pathname === "/api/v2/operator/services" && method === "GET") {
            await fulfillJson(route, { items: services });
            return true;
          }
          if (pathname === "/api/v2/operator/services" && method === "POST") {
            const body = route.request().postDataJSON() as Record<string, unknown>;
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
              sortOrder: Number(body.sortOrder || 100),
              configSource: "database"
            };
            services.push(created);
            await fulfillJson(route, { operationId: "op-svc-create", status: "succeeded", entry: created }, 201);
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
    const panel = page.getByRole("region", { name: "配套服务目录与 OIDC 接入" });
    await panel.waitFor({ state: "visible" });

    // Brand label normalization ("Mailx Web" -> "MailX Web", "Netfleet Cloud" -> "NetFleet Cloud")
    await panel.getByText("MailX Web", { exact: true }).waitFor({ state: "visible" });
    await panel.getByText("NetFleet Cloud", { exact: true }).waitFor({ state: "visible" });
    await snap(page, "01-desktop-1366-services.png", true);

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

    // Modal <Select> inside <dialog> #top-layer works cleanly without portal backdrop occlusion
    await panel.getByRole("button", { name: "注册配套服务" }).click();
    const serviceDialog = page.locator("dialog.console-modal[open]");
    await serviceDialog.waitFor({ state: "visible" });
    await serviceDialog.getByLabel("服务标识 (service_id)").fill("mailx_mcp");
    await serviceDialog.getByLabel("显示名称").fill("MailX 远程 MCP");
    await serviceDialog.getByLabel("默认服务入口 (default_origin)").fill("https://mcp.example.invalid");
    await serviceDialog.getByLabel("令牌受众标识 (audience)").fill("mailx-mcp");
    await serviceDialog.getByLabel("默认准入模式").selectOption("allowlist_only");
    await serviceDialog.getByLabel("图标键 (icon_key)").selectOption("mail");
    await serviceDialog.getByLabel("启用受控 RFC 7591 动态客户端注册").check();
    await serviceDialog.getByLabel(/DCR 允许回调域名白名单/).fill("claude.ai\n127.0.0.1");
    await snap(page, "02-modal-service.png");
    await serviceDialog.getByRole("button", { name: "保存并即时生效" }).click();
    await panel.getByText(/服务「MailX 远程 MCP」已即时生效/).waitFor({ state: "visible" });
    await page.locator(".account-band").getByText("已激活", { exact: true }).waitFor({ state: "visible" });

    // Switch to OIDC Clients view, verify zero .api-endpoint-row class collision & create confidential client
    await panel.getByRole("radio", { name: /OAuth 2\.1 \/ OIDC 客户端/ }).click();
    await panel.getByText("MailX Web SSO", { exact: true }).waitFor({ state: "visible" });
    const endpointCollisionCount = await panel.locator(".api-endpoint-row").count();
    assert.equal(endpointCollisionCount, 0, "OIDC table must not reuse .api-endpoint-row layout class");
    await snap(page, "03-desktop-1366-oidc.png", true);

    await panel.getByRole("button", { name: "新增 OIDC 客户端" }).click();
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
    await panel.getByRole("radio", { name: /配套服务目录/ }).click();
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
