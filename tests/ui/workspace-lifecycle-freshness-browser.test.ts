import assert from "node:assert/strict";
import test from "node:test";

import type { Page } from "playwright";

import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { cloudWorkspaceOwner } from "./cloud-browser-session.ts";

// The Console reads the customer Workspace from the Workspace owner. A refresh
// asks the owner again, so the projection the customer sees is always the
// owner's newest answer.

async function login(page: Page, origin: string) {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
  await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

test("Workspace refresh asks the owner again and keeps the newest projection", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let reads = 0;
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path !== "/api/v2/workspaces/ws-1") return route.fallback();
      reads += 1;
      return route.fulfill({ json: cloudWorkspaceOwner({ name: `Owner Workspace Read ${reads}` }) });
    });

    await login(page, demo.origin);
    await page.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: "Owner Workspace Read 1", exact: true }).waitFor({ state: "visible" });

    await page.locator(".workspace-identity-panel").getByRole("button", { name: "刷新", exact: true }).click();
    await page.getByRole("heading", { name: "Owner Workspace Read 2", exact: true }).waitFor({ state: "visible" });

    assert.ok(reads >= 2, `the refresh must ask the owner again, saw ${reads} reads`);
    assert.equal(await page.getByRole("heading", { name: "Owner Workspace Read 1", exact: true }).count(), 0);
    assert.equal(await page.getByRole("heading", { name: "Owner Workspace Read 2", exact: true }).count(), 1);
  } finally {
    await browser.close();
    await demo.close();
  }
});
