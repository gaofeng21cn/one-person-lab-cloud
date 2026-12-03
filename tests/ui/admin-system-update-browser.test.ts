import assert from "node:assert/strict";
import test from "node:test";
import type { Page, Route } from "playwright";

import type { AdminSystemUpdateStatus } from "../../apps/console-ui/src/api/admin-system-update-api.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";

async function fulfill<T>(route: Route, body: T, status = 200) {
  await route.fulfill({
    status,
    contentType: "application/json",
    body: JSON.stringify(body)
  });
}

async function login(page: Page, origin: string, admin: boolean) {
  const creds = admin ? CONSOLE_DEMO_CREDENTIALS.admin : CONSOLE_DEMO_CREDENTIALS.customer;
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(creds.email);
  await page.getByLabel("密码").fill(creds.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForFunction(() => window.location.pathname === "/console/overview");
}

function makeStatus(overrides: Partial<AdminSystemUpdateStatus> = {}): AdminSystemUpdateStatus {
  return {
    currentVersion: "v0.1.32",
    currentSha: "61a9a7b3492ef75b74ce8fbe83a46d618cbcda0f",
    buildType: "release",
    updateMode: "in_place",
    latestVersion: "v0.1.33",
    hasUpdate: true,
    cached: false,
    needRestart: false,
    backupAvailable: true,
    releaseInfo: {
      tagName: "v0.1.33",
      name: "OPL Cloud v0.1.33",
      body: "- Forward automated release\n- In-console self update",
      publishedAt: "2026-12-02T00:00:00Z",
      htmlUrl: "https://github.com/gaofeng21cn/one-person-lab-cloud/releases/tag/v0.1.33"
    },
    rollbackVersions: [
      {
        tagName: "v0.1.31",
        name: "OPL Cloud v0.1.31",
        publishedAt: "2026-12-01T08:46:00Z",
        htmlUrl: "https://github.com/gaofeng21cn/one-person-lab-cloud/releases/tag/v0.1.31"
      }
    ],
    upgradeCommandHint:
      "gh workflow run install-upgrade.yml --repo gaofeng21cn/opl-instance-medopl --ref main -f installation_mode=upgrade -f release_tag=v0.1.33",
    ...overrides
  };
}

test("AdminVersionBadge hides on customer surface and supports in_place upgrade, restart, rollback, github_workflow, readonly, and responsive typography", async () => {
  const demo = await startConsoleDemoServer();
  const browser = await launchBrowser();

  try {
    // 1. Customer account never sees AdminVersionBadge or triggers admin system update call
    {
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
      const page = await context.newPage();
      let adminUpdateFetched = false;
      await page.route("**/api/v2/admin/system/**", async (route) => {
        adminUpdateFetched = true;
        await fulfill(route, { error: "forbidden" }, 403);
      });
      await login(page, demo.origin, false);
      assert.equal(await page.locator(".admin-version-trigger").count(), 0);
      assert.equal(adminUpdateFetched, false);
      await context.close();
    }

    // 2. Operator on customer route hides badge; switching to /admin/overview reveals in_place flow
    {
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
      const page = await context.newPage();
      let currentState = makeStatus();
      const calls: Array<{ url: string; csrf?: string; body?: unknown }> = [];

      await page.route("**/api/v2/admin/system/**", async (route) => {
        const req = route.request();
        const url = new URL(req.url());
        if (url.pathname === "/api/v2/admin/system/update-status" && req.method() === "GET") {
          return fulfill(route, currentState);
        }
        calls.push({
          url: url.pathname,
          csrf: req.headers()["x-csrf-token"],
          body: req.postDataJSON()
        });
        if (url.pathname === "/api/v2/admin/system/update") {
          currentState = makeStatus({ needRestart: true, hasUpdate: false });
          return fulfill(route, {
            status: "applied",
            targetVersion: "v0.1.33",
            needRestart: true,
            message: "已下载并原子替换至 v0.1.33，请重启服务生效。"
          });
        }
        if (url.pathname === "/api/v2/admin/system/restart") {
          return fulfill(route, {
            status: "restarting",
            message: "Service restart initiated"
          });
        }
        if (url.pathname === "/api/v2/admin/system/rollback") {
          currentState = makeStatus({ needRestart: true, hasUpdate: false });
          return fulfill(route, {
            status: "applied",
            targetVersion: "v0.1.31",
            needRestart: true,
            message: "已回滚至 v0.1.31，请重启生效。"
          });
        }
        return fulfill(route, { error: "not_found" }, 404);
      });

      await login(page, demo.origin, true);
      assert.equal(await page.locator(".admin-version-trigger").count(), 0);

      await page.goto(`${demo.origin}/admin/overview`, { waitUntil: "domcontentloaded" });
      const trigger = page.getByRole("button", { name: /系统版本 v0\.1\.32/ });
      await trigger.waitFor({ state: "visible" });
      assert.match(await trigger.innerText(), /v0\.1\.32/);
      assert.equal(await trigger.locator(".admin-version-dot").count(), 1);

      await trigger.click();
      const popover = page.getByRole("dialog", { name: "系统版本与升级" });
      await popover.waitFor({ state: "visible" });
      await popover.getByText("Docker 原地升级").waitFor({ state: "visible" });

      // Two-step inline upgrade confirmation
      await popover.getByRole("button", { name: /一键升级到 v0\.1\.33/ }).click();
      await popover.getByRole("button", { name: "确认升级", exact: true }).click();
      await popover.getByRole("button", { name: "立即重启生效" }).waitFor({ state: "visible" });
      assert.equal(calls[0]?.url, "/api/v2/admin/system/update");
      assert.ok(calls[0]?.csrf, "POST update must include X-CSRF-Token");

      // Trigger restart
      await popover.getByRole("button", { name: "立即重启生效" }).click();
      await popover.getByText(/正在重启中/).waitFor({ state: "visible" });
      assert.equal(calls[1]?.url, "/api/v2/admin/system/restart");

      // Rollback drawer check (reset state for rollback test)
      currentState = makeStatus({ needRestart: false, hasUpdate: false, latestVersion: "v0.1.32" });
      await popover.getByRole("button", { name: "检查更新" }).click();
      await popover.getByRole("button", { name: "历史版本与回滚" }).click();
      await popover.getByText("本地上一版本备份 (.backup)").waitFor({ state: "visible" });
      await popover.getByRole("button", { name: "回滚到此版本" }).click();
      await popover.getByRole("button", { name: "确认回滚", exact: true }).click();
      await popover.getByRole("button", { name: "立即重启生效" }).waitFor({ state: "visible" });
      assert.deepEqual(calls[2]?.body, { version: "v0.1.31" });

      await context.close();
    }

    // 3. github_workflow + readonly modes & mobile 390px overflow + >=13px font check
    {
      const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
      const page = await context.newPage();
      let workflowState = makeStatus({
        updateMode: "github_workflow",
        backupAvailable: false,
        rollbackVersions: []
      });

      await page.route("**/api/v2/admin/system/**", async (route) => {
        const req = route.request();
        const url = new URL(req.url());
        if (url.pathname === "/api/v2/admin/system/update-status" && req.method() === "GET") {
          return fulfill(route, workflowState);
        }
        if (url.pathname === "/api/v2/admin/system/update") {
          const runUrl = "https://github.com/gaofeng21cn/opl-instance-medopl/actions/runs/987654";
          workflowState = makeStatus({
            updateMode: "github_workflow",
            backupAvailable: false,
            rollbackVersions: [],
            activeOperation: {
              kind: "update",
              targetVersion: "v0.1.33",
              status: "in_progress",
              message: "GitHub Actions 正在执行 TKE 滚动升级",
              workflowUrl: runUrl,
              startedAt: "2026-12-02T00:05:00Z"
            }
          });
          return fulfill(route, {
            status: "dispatched",
            targetVersion: "v0.1.33",
            needRestart: false,
            message: "已触发 TKE 升级流水线",
            workflowUrl: runUrl
          });
        }
        return fulfill(route, { error: "not_found" }, 404);
      });

      await login(page, demo.origin, true);
      await page.goto(`${demo.origin}/admin/overview`, { waitUntil: "domcontentloaded" });
      const trigger = page.getByRole("button", { name: /系统版本 v0\.1\.32/ });
      await trigger.waitFor({ state: "visible" });
      await trigger.click();
      const popover = page.getByRole("dialog", { name: "系统版本与升级" });
      await popover.getByText("TKE 流水线升级").waitFor({ state: "visible" });
      await popover.getByRole("button", { name: /一键升级到 v0\.1\.33/ }).click();
      await popover.getByRole("button", { name: "确认升级", exact: true }).click();
      await popover.getByRole("link", { name: /打开 GitHub Actions 运行记录/ }).waitFor({ state: "visible" });

      // Mobile 390px layout & typography audit with popover open
      const mobileAudit = await page.evaluate(() => {
        const problems: string[] = [];
        const doc = document.documentElement;
        if (doc.scrollWidth > doc.clientWidth + 1) {
          problems.push(`mobile overflow scrollWidth=${doc.scrollWidth} > clientWidth=${doc.clientWidth}`);
        }
        const pop = document.querySelector(".admin-version-popover");
        if (pop) {
          const rect = pop.getBoundingClientRect();
          if (rect.left < 0 || rect.right > window.innerWidth + 1) {
            problems.push(`popover clipped: left=${rect.left}, right=${rect.right}`);
          }
          const walker = document.createTreeWalker(pop, NodeFilter.SHOW_TEXT);
          let tn: Node | null;
          while ((tn = walker.nextNode())) {
            if (!tn.textContent?.trim()) continue;
            const el = tn.parentElement;
            if (!el) continue;
            const fs = parseFloat(getComputedStyle(el).fontSize);
            if (fs < 12.9) problems.push(`popover sub-13px font-size=${fs} on ${el.tagName}`);
          }
        }
        return problems;
      });
      assert.deepEqual(mobileAudit, [], `Mobile AdminVersionBadge audit failed: ${mobileAudit.join("; ")}`);

      // Readonly mode check
      workflowState = makeStatus({ updateMode: "readonly", activeOperation: undefined });
      await popover.getByRole("button", { name: "检查更新" }).click();
      await popover.getByText("只读模式", { exact: true }).waitFor({ state: "visible" });
      await popover.getByRole("button", { name: "复制升级命令" }).waitFor({ state: "visible" });
      assert.equal(await popover.getByRole("button", { name: /一键升级/ }).count(), 0);

      await context.close();
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("AdminVersionBadge renders queued/dispatched states, locks concurrent actions, and polls silently until version advances", async () => {
  const demo = await startConsoleDemoServer();
  const browser = await launchBrowser();

  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    const page = await context.newPage();

    // Compress >= 10s polling intervals in browser test so closed-popover background polling fires quickly.
    await page.addInitScript(() => {
      const nativeSetInterval = window.setInterval.bind(window);
      window.setInterval = ((handler: TimerHandler, timeout?: number, ...args: unknown[]) => {
        const nextDelay = typeof timeout === "number" && timeout >= 10_000 ? 60 : timeout;
        return nativeSetInterval(handler, nextDelay, ...(args as []));
      }) as typeof window.setInterval;
    });

    let pollCount = 0;
    let currentState = makeStatus({
      currentVersion: "v0.1.37",
      latestVersion: "v0.1.39",
      updateMode: "github_workflow",
      backupAvailable: false,
      releaseInfo: {
        tagName: "v0.1.39",
        name: "OPL Cloud v0.1.39",
        body: "- UniFi drawer & pipeline hardening",
        publishedAt: "2026-12-03T00:00:00Z",
        htmlUrl: "https://github.com/gaofeng21cn/one-person-lab-cloud/releases/tag/v0.1.39"
      },
      rollbackVersions: [
        {
          tagName: "v0.1.36",
          name: "OPL Cloud v0.1.36",
          publishedAt: "2026-12-01T00:00:00Z",
          htmlUrl: "https://github.com/gaofeng21cn/one-person-lab-cloud/releases/tag/v0.1.36"
        }
      ],
      activeOperation: {
        kind: "update",
        targetVersion: "v0.1.39",
        status: "queued",
        message: "GitHub Actions 已接收一键升级请求（排队等待中），请等待当前运行完成。",
        workflowUrl: "https://github.com/gaofeng21cn/opl-instance-medopl/actions/runs/555666",
        startedAt: "2026-12-03T00:05:00Z"
      }
    });

    await page.route("**/api/v2/admin/system/update-status*", async (route) => {
      pollCount += 1;
      if (pollCount >= 3) {
        currentState = makeStatus({
          currentVersion: "v0.1.39",
          latestVersion: "v0.1.39",
          hasUpdate: false,
          updateMode: "github_workflow",
          backupAvailable: false,
          rollbackVersions: [],
          activeOperation: undefined
        });
      }
      return fulfill(route, currentState);
    });

    await login(page, demo.origin, true);
    await page.goto(`${demo.origin}/admin/overview`, { waitUntil: "domcontentloaded" });

    const trigger = page.locator(".admin-version-trigger");
    await trigger.waitFor({ state: "visible" });
    await trigger.click();

    const popover = page.getByRole("dialog", { name: "系统版本与升级" });
    await popover.getByText("排队等待中", { exact: true }).waitFor({ state: "visible" });

    const upgradeBtn = popover.getByRole("button", { name: /一键升级到 v0\.1\.39/ });
    assert.equal(await upgradeBtn.isDisabled(), true, "upgrade button must be disabled while operation is queued");
    await popover.getByText(/当前已有升级或回滚流水线在执行/).waitFor({ state: "visible" });

    await popover.getByRole("button", { name: /历史版本与回滚/ }).click();
    const rollbackBtn = popover.getByRole("button", { name: "回滚到此版本", exact: true });
    assert.equal(await rollbackBtn.isDisabled(), true, "rollback button must be disabled while operation is queued");

    // Close popover and wait for silent background polling to detect backend v0.1.39 arrival.
    await popover.getByRole("button", { name: "关闭版本面板" }).click();
    await page.waitForFunction(() => {
      const btn = document.querySelector(".admin-version-trigger");
      return btn?.textContent?.includes("v0.1.39") && btn.classList.contains("version-advanced");
    });

    await page.locator(".admin-version-trigger").click();
    const upgradedPopover = page.getByRole("dialog", { name: "系统版本与升级" });
    await upgradedPopover.getByText(/后端已切换至 v0\.1\.39/).waitFor({ state: "visible" });
    await upgradedPopover.getByRole("button", { name: "刷新页面", exact: true }).waitFor({ state: "visible" });

    await context.close();
  } finally {
    await browser.close();
    await demo.close();
  }
});
