import assert from "node:assert/strict";
import test from "node:test";

import type { Page } from "playwright";

import type {
  OperatorAccountDTO,
  OperatorAccountPageDTO,
  OperatorOverviewDTO,
  OperatorWorkspacePageDTO,
  SourceEnvelope
} from "../../apps/console-ui/src/api/dtos.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { cloudOperatorSession, routeCloudConsole } from "./cloud-browser-session.ts";

const fetchedAt = "2026-12-03T00:00:00Z";

function available<T>(data: T): SourceEnvelope<T> {
  return {
    source: "control-plane+sub2api",
    status: "available",
    available: true,
    fetchedAt,
    data
  };
}

function makeAccountsPayload(): SourceEnvelope<OperatorAccountPageDTO> {
  const accounts: OperatorAccountDTO[] = [
    {
      accountId: "acct-live-root",
      consoleUserId: "user-root",
      role: "owner",
      platformRole: "bootstrap_admin",
      segment: "internal_staff",
      cloudAdoption: "cloud_activated",
      billingGroup: "internal-ops",
      sub2apiUserId: "1",
      email: "gf@fenggaolab.org",
      status: "active",
      workspacePurchaseEnabled: true,
      linkRelayEnabled: true,
      serviceEntitlements: [
        { serviceId: "llm_gateway", displayName: "OPL Gateway", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://gateway.medopl.com" },
        { serviceId: "link_remote", displayName: "OPL Link 直连", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://remote.medopl.com" },
        { serviceId: "netfleet_cloud", displayName: "OPL NetFleet", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://netfleet.medopl.com" },
        { serviceId: "opl_desk", displayName: "OPL Desk", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://desk.medopl.com" },
        { serviceId: "mailx_cloud", displayName: "MailX Cloud", admissionMode: "active_gateway_default_with_overrides", hasExplicitOverride: false, enabled: true, effectiveEnabled: true, role: "user", origin: "https://mailx.medopl.com" },
        { serviceId: "opl_status", displayName: "OPL Status", admissionMode: "allowlist_only", hasExplicitOverride: true, enabled: true, effectiveEnabled: true, role: "admin", origin: "https://status.medopl.com" }
      ],
      tenantId: "tenant-root-01",
      walletBindingActive: true,
      gatewayIdentity: available({ userId: "1", email: "gf@fenggaolab.org", status: "active" }),
      wallet: available({ userId: "1", currency: "USD", usdMicros: "125000000", status: "active" }),
      keyCount: available(3),
      usage: available({ todayActualCostUsdMicros: 2400000, totalActualCostUsdMicros: 45800000 }),
      workspaceCount: available(2)
    },
    {
      accountId: "acct-gateway-only-unclassified",
      consoleUserId: "",
      role: "customer",
      platformRole: "user",
      segment: "unclassified",
      cloudAdoption: "gateway_only_unactivated",
      sub2apiUserId: "88",
      email: "sandbox-heavy-test-account@medopl.com",
      status: "active",
      workspacePurchaseEnabled: false,
      linkRelayEnabled: false,
      gatewayIdentity: available({ userId: "88", email: "sandbox-heavy-test-account@medopl.com", status: "active" }),
      wallet: available({ userId: "88", currency: "USD", usdMicros: "15000000", status: "active" }),
      keyCount: available(1),
      usage: available({ todayActualCostUsdMicros: 0, totalActualCostUsdMicros: 120000 }),
      workspaceCount: available(0)
    }
  ];

  return available({
    items: accounts,
    total: accounts.length,
    page: 1,
    pageSize: 20,
    summary: {
      totalGatewayUsers: 12,
      externalCommercialCount: 5,
      unclassifiedCount: 4,
      unclassifiedWithBalanceCount: 2,
      internalStaffCount: 2,
      sandboxTestCount: 1,
      commercialActiveCount: 5,
      commercialDisabledCount: 0,
      commercialTotalBalanceUsdMicros: "98000000",
      commercialTodayActualCostUsdMicros: "320000",
      commercialTotalActualCostUsdMicros: "14500000"
    }
  });
}

function makeOverviewPayload(): SourceEnvelope<OperatorOverviewDTO> {
  return available({
    accounts: available({
      total: 5,
      active: 5,
      disabled: 0,
      unclassifiedCount: 4,
      unclassifiedWithBalanceCount: 2
    }),
    wallet: available({ currency: "USD", usdMicros: "98000000" }),
    keys: available({ total: 11 }),
    usage: available({ todayActualCostUsdMicros: 320000, totalActualCostUsdMicros: 14500000 }),
    workspaces: available({ total: 4 }),
    resources: available({ total: 8 }),
    health: {
      source: "control-plane",
      status: "available",
      available: true,
      fetchedAt,
      data: {
        overallStatus: "healthy",
        services: {
          controlPlane: { status: "healthy" },
          gateway: { status: "healthy" },
          fabric: { status: "healthy" },
          billing: { status: "healthy" }
        }
      }
    }
  });
}

function makeWorkspacesPayload(): SourceEnvelope<OperatorWorkspacePageDTO> {
  return available({
    items: [
      {
        workspace: available({
          id: "ws-unifi-long-plan-1",
          name: "Clinical AI Production Workspace",
          ownerAccountId: "acct-live-root",
          ownerConsoleUserId: "user-root",
          ownerEmail: "gf@fenggaolab.org",
          state: "running",
          resourceReadiness: "ready",
          applicationAvailability: "available",
          computePlanId: "compute_8c_32g_dedicated",
          storagePlanId: "storage_200g_cloud_bssd",
          dailyUSDMicros: "1200000",
          paidThrough: "2026-12-31T00:00:00Z"
        }),
        fabricObservations: available({
          status: "healthy",
          nodeName: "tke-super-node-01",
          podPhase: "Running"
        })
      }
    ],
    total: 1,
    page: 1,
    pageSize: 20
  });
}

async function loginAdmin(page: Page, origin: string) {
  await routeCloudConsole(page, { session: cloudOperatorSession });
  await page.route("**/api/v2/operator/overview", async (route) => {
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(makeOverviewPayload()) });
  });
  await page.route("**/api/v2/operator/accounts?*", async (route) => {
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(makeAccountsPayload()) });
  });
  await page.route("**/api/v2/operator/accounts/*/wallet-records*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(available({
        items: [
          {
            id: "wop-very-long-idempotency-operation-9001",
            kind: "recharge",
            amountUSDMicros: "25000000",
            status: "succeeded",
            reason: "Monthly UniFi UI verification credit allocation",
            createdAt: fetchedAt
          }
        ],
        total: 1
      }))
    });
  });
  await page.route("**/api/v2/operator/workspaces?*", async (route) => {
    await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(makeWorkspacesPayload()) });
  });
  await page.route("**/api/v2/operator/workspaces/*", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(available({
        workspace: available({
          id: "ws-unifi-long-plan-1",
          name: "Clinical AI Production Workspace",
          ownerAccountId: "acct-live-root",
          ownerConsoleUserId: "user-root",
          ownerEmail: "gf@fenggaolab.org",
          state: "running",
          resourceReadiness: "ready",
          applicationAvailability: "available",
          computePlanId: "compute_8c_32g_dedicated",
          storagePlanId: "storage_200g_cloud_bssd",
          dailyUSDMicros: "1200000",
          paidThrough: "2026-12-31T00:00:00Z"
        }),
        resources: [
          {
            kind: "pod",
            name: "ws-unifi-long-plan-1-app",
            status: "Running",
            providerResourceId: "pod/opl-ws-unifi-long-plan-1/main-container-0"
          }
        ],
        resourcesReadback: { status: "verified", outcome: "present", absenceConfirmed: false }
      }))
    });
  });

  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.admin.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.admin.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForFunction(() => window.location.pathname === "/console/overview");
}

async function measureDrawerBounds(page: Page) {
  return page.evaluate(() => {
    const issues: string[] = [];
    const doc = document.documentElement;
    if (doc.scrollWidth > doc.clientWidth + 1) {
      issues.push(`document overflow ${doc.scrollWidth} > ${doc.clientWidth}`);
    }
    const drawer = document.querySelector<HTMLElement>("aside.account-inspector-drawer");
    if (!drawer) {
      return ["missing .account-inspector-drawer"];
    }
    const dRect = drawer.getBoundingClientRect();
    if (dRect.left < -1 || dRect.right > window.innerWidth + 1) {
      issues.push(`drawer out of viewport left=${dRect.left.toFixed(1)} right=${dRect.right.toFixed(1)} vw=${window.innerWidth}`);
    }
    const selectors = [
      ".account-inspector-drawer__header",
      ".account-inspector-tabs",
      ".inspector-section",
      ".account-read-only",
      ".account-detail-metrics",
      ".inspector-actions-bar",
      ".inspector-empty-guidance",
      "dl.data-list",
      "dl.data-list > div",
      "dl.data-list dd",
      "dl.data-list code"
    ];
    for (const sel of selectors) {
      for (const el of drawer.querySelectorAll<HTMLElement>(sel)) {
        const rect = el.getBoundingClientRect();
        if (rect.width <= 0 || rect.height <= 0) continue;
        if (rect.left < dRect.left - 2 || rect.right > dRect.right + 2) {
          issues.push(`${sel} extends outside drawer (${rect.left.toFixed(1)}..${rect.right.toFixed(1)} vs ${dRect.left.toFixed(1)}..${dRect.right.toFixed(1)}) text=${(el.textContent || "").trim().slice(0, 24)}`);
        }
        const style = getComputedStyle(el);
        const scrollable = style.overflowX === "auto" || style.overflowX === "scroll";
        if (!scrollable && el.scrollWidth > el.clientWidth + 2 && style.textOverflow !== "ellipsis") {
          issues.push(`${sel} scrollWidth=${el.scrollWidth} > clientWidth=${el.clientWidth}`);
        }
      }
    }
    return issues;
  });
}

test("UniFi Admin Overview, Accounts table + 3-tab Inspector Drawer, and Resources keep zero overflow across desktop and mobile", { timeout: 180_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });

  try {
    for (const vp of [
      { width: 1112, height: 900 },
      { width: 1280, height: 900 },
      { width: 1440, height: 900 },
      { width: 390, height: 844 }
    ]) {
      const context = await browser.newContext({ viewport: vp });
      const page = await context.newPage();
      await loginAdmin(page, demo.origin);

      // 1. /admin/overview KPI strip check
      await page.goto(`${demo.origin}/admin/overview`, { waitUntil: "networkidle" });
      await page.getByText("对外付费客户余额池").first().waitFor({ state: "visible" });
      const overviewAudit = await page.evaluate((vw) => {
        const problems: string[] = [];
        const doc = document.documentElement;
        if (doc.scrollWidth > doc.clientWidth + 1) {
          problems.push(`overview overflow ${doc.scrollWidth} > ${doc.clientWidth}`);
        }
        const cards = Array.from(document.querySelectorAll<HTMLElement>(".metric-row article"));
        for (const card of cards) {
          const rect = card.getBoundingClientRect();
          if (vw >= 1100 && rect.width < 218) {
            problems.push(`${vw}px metric card too narrow: ${rect.width}`);
          }
        }
        return problems;
      }, vp.width);
      assert.deepEqual(overviewAudit, [], `${vp.width}px /admin/overview layout failed`);

      // 2. /admin/accounts table + inspector drawer across all 3 tabs for both gateway-only and activated accounts
      await page.goto(`${demo.origin}/admin/accounts`, { waitUntil: "networkidle" });
      await page.getByRole("tab", { name: /全部 Gateway 用户/ }).click();
      const gwTrigger = vp.width >= 821
        ? page.locator(".operator-account-table tbody tr").filter({ hasText: "sandbox-heavy-test-account@medopl.com" })
        : page.locator(".operator-account-mobile-card").filter({ hasText: "sandbox-heavy-test-account@medopl.com" });
      await gwTrigger.waitFor({ state: "visible" });

      if (vp.width >= 821) {
        const tableAudit = await page.evaluate(() => {
          const issues: string[] = [];
          const panel = document.querySelector<HTMLElement>(".accounts-master-detail > .panel");
          const panelRight = panel ? panel.getBoundingClientRect().right : window.innerWidth;
          for (const matrix of document.querySelectorAll<HTMLElement>(".operator-account-table .capability-icon-matrix")) {
            const cell = matrix.closest("td");
            if (cell) {
              const mRect = matrix.getBoundingClientRect();
              const cRect = cell.getBoundingClientRect();
              if (mRect.right > cRect.right + 1) {
                issues.push(`capability icons overflow cell (${mRect.right.toFixed(1)} > ${cRect.right.toFixed(1)})`);
              }
            }
          }
          for (const btn of document.querySelectorAll<HTMLElement>(".operator-account-table td.table-actions button")) {
            const bRect = btn.getBoundingClientRect();
            if (bRect.right > panelRight + 1) {
              issues.push(`detail button overflows panel (${bRect.right.toFixed(1)} > ${panelRight.toFixed(1)})`);
            }
          }
          for (const tag of document.querySelectorAll<HTMLElement>(".account-heuristic-tag")) {
            const tRect = tag.getBoundingClientRect();
            if (tRect.height > 34) {
              issues.push(`heuristic tag wrapped vertically h=${tRect.height.toFixed(1)}`);
            }
          }
          return issues;
        });
        assert.deepEqual(tableAudit, [], `${vp.width}px /admin/accounts table alignment failed`);
      }

      // Open drawer for gateway-only user (triggers long .account-read-only paragraphs in wallet + lifecycle tabs)
      await gwTrigger.click();
      const drawer = page.locator("aside.account-inspector-drawer");
      await drawer.waitFor({ state: "visible" });
      await page.waitForTimeout(240);

      assert.deepEqual(await measureDrawerBounds(page), [], `${vp.width}px gateway user Tab 1 bounds failed`);
      await drawer.getByRole("tab", { name: "余额与账本", exact: true }).click();
      await drawer.getByText(/尚未绑定.*个人租户钱包/).waitFor({ state: "visible" });
      assert.deepEqual(await measureDrawerBounds(page), [], `${vp.width}px gateway user Tab 2 bounds failed`);
      await drawer.getByRole("tab", { name: "生命周期", exact: true }).click();
      await drawer.getByText(/尚未创建.*个人租户/).waitFor({ state: "visible" });
      assert.deepEqual(await measureDrawerBounds(page), [], `${vp.width}px gateway user Tab 3 bounds failed`);
      await drawer.getByRole("button", { name: "关闭详情", exact: true }).click();

      // Open drawer for activated user (tests Tab 2 wallet table + Tab 3 active tenant details + Tab 1 tech details)
      const rootTrigger = vp.width >= 821
        ? page.locator(".operator-account-table tbody tr").filter({ hasText: "gf@fenggaolab.org" })
        : page.locator(".operator-account-mobile-card").filter({ hasText: "gf@fenggaolab.org" });
      await rootTrigger.click();
      await drawer.waitFor({ state: "visible" });
      await page.waitForTimeout(240);
      await drawer.getByRole("tab", { name: "能力与分类", exact: true }).click();
      await drawer.getByText("技术映射与来源读回", { exact: true }).click();
      assert.deepEqual(await measureDrawerBounds(page), [], `${vp.width}px active user Tab 1 tech details failed`);
      if (vp.width >= 821) {
        await page.locator(".operator-account-table tbody tr").filter({ hasText: "gf@fenggaolab.org" })
          .locator(".capability-overflow-chip[data-capability-overflow]")
          .waitFor({ state: "visible" });
        await drawer.locator('[data-service-row="opl_status"] .service-role-toggle').waitFor({ state: "visible" });
      }
      await drawer.getByRole("tab", { name: "余额与账本", exact: true }).click();
      await drawer.getByText("tenant-root-01", { exact: true }).first().waitFor({ state: "visible" });
      assert.deepEqual(await measureDrawerBounds(page), [], `${vp.width}px active user Tab 2 bounds failed`);
      await drawer.getByRole("tab", { name: "生命周期", exact: true }).click();
      assert.deepEqual(await measureDrawerBounds(page), [], `${vp.width}px active user Tab 3 bounds failed`);

      // 3. /admin/resources long plan ID truncation in table & full display in drawer
      await page.goto(`${demo.origin}/admin/resources`, { waitUntil: "networkidle" });
      const wsTrigger = (vp.width >= 821
        ? page.locator(".operator-workspace-table tbody tr")
        : page.locator(".operator-workspace-mobile-card")
      ).filter({ hasText: "Clinical AI Production Workspace" });
      await wsTrigger.waitFor({ state: "visible" });
      if (vp.width >= 821) {
        const resAudit = await page.evaluate(() => {
          const issues: string[] = [];
          if (document.documentElement.scrollWidth > document.documentElement.clientWidth + 1) {
            issues.push("resources document overflow");
          }
          const plan = document.querySelector<HTMLElement>(".operator-workspace-table .workspace-identifier[title*='compute_8c_32g_dedicated']");
          if (!plan) {
            issues.push("missing .workspace-identifier on plan column");
          } else if (plan.getBoundingClientRect().height > 32) {
            issues.push(`workspace plan wrapped tall h=${plan.getBoundingClientRect().height.toFixed(1)}`);
          }
          const row = document.querySelector<HTMLElement>(".operator-workspace-table tbody tr");
          if (row && row.getBoundingClientRect().height > 145) {
            issues.push(`workspace row too tall h=${row.getBoundingClientRect().height.toFixed(1)}`);
          }
          return issues;
        });
        assert.deepEqual(resAudit, [], `${vp.width}px /admin/resources table layout failed`);
      }

      await page.getByRole("button", { name: "查看资源", exact: true }).first().click();
      const resDrawer = page.locator("aside.resource-inspector-drawer");
      await resDrawer.waitFor({ state: "visible" });
      await page.waitForTimeout(240);
      await resDrawer.getByText("compute_8c_32g_dedicated / storage_200g_cloud_bssd").first().waitFor({ state: "visible" });
      assert.deepEqual(await measureDrawerBounds(page), [], `${vp.width}px /admin/resources drawer bounds failed`);

      await context.close();
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});
