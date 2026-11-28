import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";

// The platform announcement management over the real Console.
//
// The Cloud announcement owner publishes one announcement per command and
// keeps no draft state, so the cloud build publishes straight from the form
// and withdraws through the owner's withdraw command. The Console shows the
// owner's own announcement and never a locally invented status.

const operatorSession = {
  actorId: "admin-1",
  displayName: "Operator",
  permissions: ["createPublisherNamespace"],
  csrfToken: "csrf-fixture",
  expiresAt: "2099-01-01T00:00:00Z"
};

function announcement(id: string, title: string, status: string, overrides: Record<string, unknown> = {}) {
  return {
    id,
    title,
    body: `${title} body`,
    status,
    createdAt: "2026-11-29T00:00:00Z",
    updatedAt: "2026-11-29T00:00:00Z",
    read: false,
    ...overrides
  };
}

function announcementPage(items: unknown[]) {
  return {
    source: "cloud-identity",
    status: items.length ? "available" : "empty",
    available: true,
    fetchedAt: "2026-11-29T00:00:00Z",
    data: { items, total: items.length, page: 1, pageSize: 20 }
  };
}

async function fulfill(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
}

async function loginOperator(page: Page, origin: string) {
  const session = await page.request.post(`${origin}/api/auth/login`, { data: CONSOLE_DEMO_CREDENTIALS.admin });
  assert.equal(session.ok(), true);
}

test("Cloud 公告管理 publishes and withdraws through the announcement owner's own commands", { timeout: 60_000 }, async () => {
  const previousIdentity = process.env.VITE_CONSOLE_IDENTITY;
  process.env.VITE_CONSOLE_IDENTITY = "cloud";
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const commands: Array<{ path: string; body: unknown }> = [];
  let projection: unknown[] = [announcement("announcement-alpha", "Existing announcement", "published")];
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.route("**/api/v2/**", async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/v2/auth/session") return fulfill(route, operatorSession);
      if (url.pathname === "/api/v2/operator/announcements" && route.request().method() === "GET") {
        return fulfill(route, announcementPage(projection));
      }
      if (url.pathname === "/api/v2/admin/announcements" && route.request().method() === "POST") {
        const body = route.request().postDataJSON() as { title: string; body: string };
        commands.push({ path: url.pathname, body });
        // The owner publishes the announcement the command carries, so the
        // answer is the command's own title and body.
        const published = announcement("announcement-beta", body.title, "published", { body: body.body });
        projection = [...projection, published];
        return fulfill(route, published, 201);
      }
      if (url.pathname === "/api/v2/admin/announcements/announcement-alpha/withdraw" && route.request().method() === "POST") {
        commands.push({ path: url.pathname, body: route.request().postDataJSON() });
        const withdrawn = announcement("announcement-alpha", "Existing announcement", "withdrawn");
        projection = projection.map((item) => (item as { id: string }).id === "announcement-alpha" ? withdrawn : item);
        return fulfill(route, withdrawn);
      }
      return fulfill(route, { error: "unexpected_announcement_request", path: url.pathname }, 500);
    });

    await loginOperator(page, server.origin);
    await page.goto(`${server.origin}/admin/announcements`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { level: 2, name: "公告管理", exact: true }).waitFor({ state: "visible" });

    // The cloud build publishes through the owner's own command, so the draft
    // button of the retained product is not the one it shows.
    const create = page.getByRole("button", { name: "发布公告", exact: true });
    await create.waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "新建草稿", exact: true }).count(), 0);

    await create.click();
    const dialog = page.getByRole("dialog", { name: "发布公告" });
    await dialog.getByLabel("标题").fill("Published announcement");
    await dialog.getByLabel("正文").fill("Published body");
    await dialog.getByRole("button", { name: "确认发布", exact: true }).click();

    await page.locator(".announcement-item").filter({ hasText: "Published announcement" })
      .getByText("已发布", { exact: true }).waitFor({ state: "visible" });
    assert.equal(commands.length, 1);
    assert.equal(commands[0].path, "/api/v2/admin/announcements");
    assert.deepEqual(commands[0].body, { title: "Published announcement", body: "Published body" });

    // The published announcement is withdrawn through the owner's own withdraw
    // command.
    const card = page.locator(".announcement-item").filter({ hasText: "Existing announcement" });
    await card.getByRole("button", { name: "撤下", exact: true }).click();
    await page.getByRole("dialog", { name: "撤下公告" }).getByRole("button", { name: "确认撤下", exact: true }).click();
    await card.getByText("已撤下", { exact: true }).waitFor({ state: "visible" });
    assert.equal(commands.length, 2);
    assert.equal(commands[1].path, "/api/v2/admin/announcements/announcement-alpha/withdraw");
  } finally {
    await browser.close();
    await server.close();
    if (previousIdentity === undefined) delete process.env.VITE_CONSOLE_IDENTITY;
    else process.env.VITE_CONSOLE_IDENTITY = previousIdentity;
  }
});

test("The retained Console keeps its own draft announcement command", { timeout: 60_000 }, async () => {
  const previousIdentity = process.env.VITE_CONSOLE_IDENTITY;
  delete process.env.VITE_CONSOLE_IDENTITY;
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await loginOperator(page, server.origin);
    await page.goto(`${server.origin}/admin/announcements`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { level: 2, name: "公告管理", exact: true }).waitFor({ state: "visible" });
    await page.getByRole("button", { name: "新建草稿", exact: true }).waitFor({ state: "visible" });
    assert.equal(await page.getByRole("button", { name: "发布公告", exact: true }).count(), 0);
  } finally {
    await browser.close();
    await server.close();
    if (previousIdentity === undefined) delete process.env.VITE_CONSOLE_IDENTITY;
    else process.env.VITE_CONSOLE_IDENTITY = previousIdentity;
  }
});
