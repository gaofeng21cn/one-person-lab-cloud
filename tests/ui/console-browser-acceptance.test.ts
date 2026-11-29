import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { apiFixture, createConsoleFixtureState } from "../../tools/console-browser-qa.ts";

async function runConsoleBrowserQa(options) {
  const harness = await import("../../tools/console-browser-qa.ts");
  return harness.runConsoleBrowserQa(options);
}

test("Console browser covers customer and operator journeys at desktop and mobile", { timeout: 180_000 }, async (t) => {
  const configuredScreenshotDir = process.env.OPL_CONSOLE_QA_SCREENSHOT_DIR;
  const screenshotDir = configuredScreenshotDir || await mkdtemp(join(tmpdir(), "opl-console-fixture-"));
  if (!configuredScreenshotDir) t.after(() => rm(screenshotDir, { recursive: true, force: true }));
  const result = await runConsoleBrowserQa({ network: "fake-only", screenshotDir });

  assert.equal(result.ok, true);
  assert.equal(result.network, "fake-only");
  assert.deepEqual(result.viewports, ["desktop", "mobile"]);
  assert.deepEqual(result.roles, ["customer", "operator"]);
  assert.deepEqual(result.sourceStates, ["available", "empty", "unavailable", "error"]);
  // A lost answer is retried with the same intent, and the owner records one
  // write for it.
  assert.deepEqual(result.repeatedWrites, { gatewayKey: 1, walletAdjustment: 1 });
  assert.deepEqual(result.highRiskWrites, {
    operatorProvision: 0,
    announcementCreate: 1,
    // The announcement owner publishes with the create command. There is no
    // separate publish command to count.
    announcementPublish: 0,
    announcementWithdraw: 1
  });
  assert.equal(result.announcementLifecycle, true);
  assert.equal(result.workspaceNavigation, true);
  assert.equal(result.workspaceListRead, true);
  assert.equal(result.directDetailRefresh, true);
  // The personal financial history and the operator reconciliation have no
  // owner. The Console refuses both by name instead of rendering an empty
  // surface.
  assert.equal(result.retiredSurfacesRefused, true);
  assert.equal(result.secretCleanup, true);
  assert.equal(result.externalRequests, 0);
  assert.deepEqual(result.consoleErrors, []);

  const screens = [
    "console-overview",
    "workspace-list",
    "api-overview",
    "api-usage",
    "billing",
    "announcements",
    "admin-overview",
    "admin-accounts",
    "admin-balance-operation",
    "admin-reconciliation",
    "admin-resources",
    "admin-system"
  ];
  await Promise.all(screens.flatMap((screen) => ["desktop", "mobile"].map((viewport) => (
    stat(join(screenshotDir, `fixture-${screen}-${viewport}.png`))
  ))));
});

test("Console fake serves the Workspace owner's own surface and refuses a retired route without writes", async () => {
  const state = createConsoleFixtureState();
  const session = { authenticated: true, role: "customer", accountId: "acct-1", consoleUserId: "user-customer" };
  async function request(path: string, method = "GET") {
    let result: { status: number; body: unknown } | undefined;
    await apiFixture({
      request: () => ({ url: () => `http://127.0.0.1${path}`, method: () => method, headers: () => ({}), postDataJSON: () => ({}) }),
      fulfill: async (response) => { result = { status: response.status, body: JSON.parse(response.body) }; },
      abort: async () => { assert.fail("the fake must not lose this answer"); }
    }, state, session);
    assert.ok(result);
    return result;
  }

  // The Workspace owner publishes the customer Workspaces, and the Console
  // reads that owner and nothing else.
  const list = await request("/api/v2/workspaces");
  assert.equal(list.status, 200);
  assert.deepEqual((list.body as { items: Array<{ id: string }> }).items.map((item) => item.id), ["ws-1", "ws-2"]);
  const detail = await request("/api/v2/workspaces/ws-1");
  assert.equal(detail.status, 200);
  assert.equal((detail.body as { id: string }).id, "ws-1");

  // A route the retired Control Plane used to own is not stubbed. The fake
  // refuses it as an unknown route and allocates no Workspace, Key or
  // announcement for it.
  const keysBefore = state.keys.length;
  const announcementsBefore = state.announcements.length;
  const retired = await request("/api/workspaces");
  assert.equal(retired.status, 500);
  assert.deepEqual(retired.body, { error: "unexpected_browser_fixture_request" });
  assert.deepEqual(state.unexpectedApi, ["GET /api/workspaces"]);
  assert.equal(state.keys.length, keysBefore);
  assert.equal(state.announcements.length, announcementsBefore);
});

test("Console browser refuses non-fixture network access before startup", async () => {
  let started = 0;
  await assert.rejects(() => runConsoleBrowserQa({
    network: "production",
    serverFactory: async () => { started += 1; },
    browserFactory: async () => { started += 1; }
  }), /console_browser_fake_only_required/);
  assert.equal(started, 0);
});

test("Console browser CLI refuses non-fixture network access", async () => {
  const child = spawn(process.execPath, ["tools/console-browser-qa.ts", "--network=production"], {
    cwd: process.cwd(),
    stdio: ["ignore", "pipe", "pipe"]
  });
  let stdout = "";
  let stderr = "";
  child.stdout.setEncoding("utf8");
  child.stderr.setEncoding("utf8");
  child.stdout.on("data", (chunk) => { stdout += chunk; });
  child.stderr.on("data", (chunk) => { stderr += chunk; });
  const [exitCode] = await once(child, "close");

  assert.equal(exitCode, 1);
  assert.equal(stdout, "");
  assert.match(stderr, /console_browser_fake_only_required/);
});
