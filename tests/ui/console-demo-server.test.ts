import assert from "node:assert/strict";
import { createServer as createHttpServer } from "node:http";
import { connect } from "node:net";
import test from "node:test";


import type {
  OperatorAccountPageDTO,
  SourceEnvelope
} from "../../apps/console-ui/src/api/dtos.ts";
import {
  CONSOLE_DEMO_CREDENTIALS,
  startConsoleDemoServer
} from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

class DemoClient {
  cookie = "";
  origin: string;

  constructor(origin: string) {
    this.origin = origin;
  }

  async request(path: string, init: RequestInit = {}) {
    const headers = new Headers(init.headers);
    if (this.cookie) headers.set("cookie", this.cookie);
    const response = await fetch(`${this.origin}${path}`, { ...init, headers });
    const setCookie = response.headers.get("set-cookie");
    if (setCookie) this.cookie = setCookie.split(";", 1)[0];
    return response;
  }

  postJson(path: string, body: unknown, headers: HeadersInit = {}) {
    const requestHeaders = new Headers(headers);
    requestHeaders.set("content-type", "application/json");
    return this.request(path, {
      method: "POST",
      headers: requestHeaders,
      body: JSON.stringify(body)
    });
  }

  postCommandJson(path: string, body: unknown, idempotencyKey: string) {
    return this.postJson(path, body, { "idempotency-key": idempotencyKey });
  }
}

function loginBody(credentials: { email: string; password: string }) {
  return { username: credentials.email, password: credentials.password };
}

async function listen(server: ReturnType<typeof createHttpServer>) {
  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      server.off("error", reject);
      resolve();
    });
  });
  const address = server.address();
  assert.ok(address && typeof address !== "string");
  return `http://127.0.0.1:${address.port}`;
}

async function closeHttpServer(server: ReturnType<typeof createHttpServer>) {
  await new Promise<void>((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
}

test("Console demo isolates customer, Admin, and anonymous sessions", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    assert.match(demo.origin, /^http:\/\/127\.0\.0\.1:\d+$/);
    const customerClient = new DemoClient(demo.origin);
    const adminClient = new DemoClient(demo.origin);
    const anonymousClient = new DemoClient(demo.origin);

    const anonymous = await anonymousClient.request("/api/v2/auth/session");
    assert.equal(anonymous.status, 401);
    assert.equal((await anonymousClient.request("/api/v2/workspaces?limit=100")).status, 401);

    const customerLogin = await customerClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.customer));
    assert.equal(customerLogin.status, 200);
    const customer = await customerLogin.json();
    assert.equal(customer.role, "owner");
    assert.equal(customer.permissions.includes("createPublisherNamespace"), false);

    const customerSession = await customerClient.request("/api/v2/auth/session");
    assert.equal(customerSession.status, 200);
    assert.equal((await customerSession.json()).role, "owner");
    assert.equal((await customerClient.request("/api/v2/operator/overview")).status, 403);
    assert.equal((await anonymousClient.request("/api/v2/auth/session")).status, 401);

    const adminLogin = await adminClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.admin));
    assert.equal(adminLogin.status, 200);
    const admin = await adminLogin.json();
    assert.equal(admin.role, "admin");
    assert.equal(admin.permissions.includes("createPublisherNamespace"), true);
    assert.equal((await adminClient.request("/api/v2/operator/overview")).status, 200);
    assert.equal((await customerClient.request("/api/v2/auth/session")).status, 200);

    const logout = await customerClient.postJson("/api/v2/auth/logout", {});
    assert.equal(logout.status, 200);
    assert.equal((await customerClient.request("/api/v2/auth/session")).status, 401);
    assert.equal((await adminClient.request("/api/v2/auth/session")).status, 200);
  } finally {
    await demo.close();
  }
});

test("Console demo rotates a caller-supplied Session ID during login", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    const victimClient = new DemoClient(demo.origin);
    const attackerClient = new DemoClient(demo.origin);
    victimClient.cookie = "opl_console_demo_session=attacker-chosen";
    attackerClient.cookie = "opl_console_demo_session=attacker-chosen";

    assert.equal((await attackerClient.request("/api/v2/auth/session")).status, 401);
    assert.equal((await victimClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.admin))).status, 200);
    assert.notEqual(victimClient.cookie, attackerClient.cookie);
    assert.equal((await victimClient.request("/api/v2/auth/session")).status, 200);
    assert.equal((await attackerClient.request("/api/v2/auth/session")).status, 401);
  } finally {
    await demo.close();
  }
});

test("Console demo projects an existing active gateway-only account without granting Workspace purchases", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    const activatedAccount = demo.state.operatorAccounts.find((item) => item.accountId === "acct-1");
    assert.ok(activatedAccount);
    activatedAccount.workspacePurchaseEnabled = false;
    const expectedAccount = structuredClone(activatedAccount);
    const adminClient = new DemoClient(demo.origin);
    assert.equal((await adminClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.admin))).status, 200);
    const projectionResponse = await adminClient.request("/api/v2/operator/accounts?page=1&pageSize=20");
    assert.equal(projectionResponse.status, 200);
    const projection = await projectionResponse.json() as SourceEnvelope<OperatorAccountPageDTO>;
    assert.equal(projection.available, true);
    if (!projection.available) assert.fail("operator account projection unavailable");
    const account = projection.data.items.find((item) => item.accountId === expectedAccount.accountId);
    assert.ok(account);
    assert.equal(account.status, "active");
    assert.equal(account.role, "owner");
    assert.equal(account.email, expectedAccount.email);
    assert.equal(account.workspacePurchaseEnabled, false);
    assert.deepEqual(account, expectedAccount);
  } finally {
    await demo.close();
  }
});

test("Console demo assigns unique owner-scoped general API Keys", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    const customerClient = new DemoClient(demo.origin);
    const adminClient = new DemoClient(demo.origin);
    assert.equal((await customerClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.customer))).status, 200);
    assert.equal((await adminClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.admin))).status, 200);

    const customerCreate = await customerClient.postCommandJson(
      "/api/v2/gateway/keys",
      { name: "customer-key", groupId: "101" },
      "customer-key-create"
    );
    const adminCreate = await adminClient.postCommandJson(
      "/api/v2/gateway/keys",
      { name: "admin-key", groupId: "101" },
      "admin-key-create"
    );
    assert.equal(customerCreate.status, 200);
    assert.equal(adminCreate.status, 200);
    const customerKey = (await customerCreate.json());
    const adminKey = (await adminCreate.json());
    assert.equal(customerKey.name, "customer-key");
    assert.equal(adminKey.name, "admin-key");
    assert.notEqual(customerKey.id, adminKey.id);
    assert.equal(Object.hasOwn(customerKey, "ownerAccountId"), false);
    assert.equal(Object.hasOwn(customerKey, "secret"), false);

    const customerKeys = (await (await customerClient.request("/api/v2/gateway/keys")).json()).items;
    const adminKeys = (await (await adminClient.request("/api/v2/gateway/keys")).json()).items;
    assert.deepEqual(customerKeys.map((item) => item.name), ["General fixture key", "customer-key"]);
    assert.deepEqual(adminKeys.map((item) => item.name), ["admin-key"]);

    assert.equal((await customerClient.postJson(`/api/v2/gateway/keys/${adminKey.id}/reveal`, {})).status, 404);
    assert.equal((await adminClient.postJson(`/api/v2/gateway/keys/${customerKey.id}/reveal`, {})).status, 404);
    const customerSecret = (await (await customerClient.postJson(`/api/v2/gateway/keys/${customerKey.id}/reveal`, {})).json()).secret;
    const adminSecret = (await (await adminClient.postJson(`/api/v2/gateway/keys/${adminKey.id}/reveal`, {})).json()).secret;
    assert.notEqual(customerSecret, adminSecret);
  } finally {
    await demo.close();
  }
});

test("Console demo keeps a unique persistent application credential per Workspace", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    const customerClient = new DemoClient(demo.origin);
    const adminClient = new DemoClient(demo.origin);
    assert.equal((await customerClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.customer))).status, 200);
    assert.equal((await adminClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.admin))).status, 200);

    const beforeReplay = structuredClone(demo.state);
    // Both fixture Workspaces belong to the customer; the operator owns none.
    assert.equal((await customerClient.postJson("/api/v2/workspaces/ws-2/application-credentials/reveal", {})).status, 200);
    assert.equal((await adminClient.postJson("/api/v2/workspaces/ws-2/application-credentials/reveal", {})).status, 404);
    assert.equal((await adminClient.postJson("/api/v2/workspaces/ws-1/application-credentials/reveal", {})).status, 404);
    const customerInitial = await (await customerClient.postJson("/api/v2/workspaces/ws-1/application-credentials/reveal", {})).json();
    const customerSecond = await (await customerClient.postJson("/api/v2/workspaces/ws-2/application-credentials/reveal", {})).json();
    assert.notEqual(customerInitial.password, customerSecond.password);
    const adminInitial = await (await adminClient.postJson("/api/v2/workspaces/ws-1/application-credentials/reveal", {})).json();
    assert.equal(adminInitial.error, "workspace_not_found");

    const customerReadback = await (await customerClient.postJson("/api/v2/workspaces/ws-1/application-credentials/reveal", {})).json();
    assert.deepEqual(customerReadback, customerInitial);
    assert.ok(customerReadback.password);
    assert.deepEqual(demo.state.workspacePasswords, beforeReplay.workspacePasswords);
    assert.deepEqual(demo.state.workspaceCredentialVersions, beforeReplay.workspaceCredentialVersions);
    assert.deepEqual(demo.state.workspaces, beforeReplay.workspaces);
    assert.deepEqual(demo.state.workspaceSecretReads, new Map([["ws-1", 2], ["ws-2", 1]]));
  } finally {
    await demo.close();
  }
});

test("Console demo publishes the customer Workspaces the owner names", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    const customerClient = new DemoClient(demo.origin);
    const adminClient = new DemoClient(demo.origin);
    assert.equal((await customerClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.customer))).status, 200);
    assert.equal((await adminClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.admin))).status, 200);

    const customerWorkspaces = (await (await customerClient.request("/api/v2/workspaces?limit=100")).json()).items;
    const adminWorkspaces = (await (await adminClient.request("/api/v2/workspaces?limit=100")).json()).items;
    assert.deepEqual(customerWorkspaces.map((item) => item.id), ["ws-1", "ws-2"]);
    assert.deepEqual(adminWorkspaces.map((item) => item.id), []);
    // The owner publishes the Workspace, not the retired Control Plane fields.
    assert.equal(Object.hasOwn(customerWorkspaces[0], "ownerAccountId"), false);
    assert.equal(Object.hasOwn(customerWorkspaces[0], "workspaceApiKeyId"), false);
    assert.equal(customerWorkspaces[0].computePlanId, "basic");
    assert.equal(customerWorkspaces[1].computePlanId, "pro");
  } finally {
    await demo.close();
  }
});

test("Console demo forbids Admin access to another account Workspace secret", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    const customerClient = new DemoClient(demo.origin);
    const adminClient = new DemoClient(demo.origin);
    assert.equal((await customerClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.customer))).status, 200);
    assert.equal((await adminClient.postJson("/api/v2/auth/login", loginBody(CONSOLE_DEMO_CREDENTIALS.admin))).status, 200);

    assert.equal((await customerClient.postJson("/api/v2/workspaces/ws-1/application-credentials/reveal", {})).status, 200);
    assert.equal((await adminClient.postJson("/api/v2/workspaces/ws-1/application-credentials/reveal", {})).status, 404);
  } finally {
    await demo.close();
  }
});

test("Console demo fails closed for every API-like path without using the configured Vite proxy", async () => {
  let proxyHits = 0;
  const proxy = createHttpServer((_request, response) => {
    proxyHits += 1;
    response.statusCode = 418;
    response.end("external proxy reached");
  });
  const proxyOrigin = await listen(proxy);
  const previousOrigin = process.env.OPL_CONSOLE_API_ORIGIN;
  process.env.OPL_CONSOLE_API_ORIGIN = proxyOrigin;
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  try {
    for (const path of ["/api", "/api?probe=1", "/apiX", "/api%2Foperator%2Faccounts"]) {
      const response = await fetch(`${demo.origin}${path}`);
      assert.equal(response.status, 404, path);
      assert.deepEqual(await response.json(), { error: "console_demo_api_not_found" });
    }
    assert.equal(proxyHits, 0);
  } finally {
    await demo.close();
    await closeHttpServer(proxy);
    if (previousOrigin === undefined) delete process.env.OPL_CONSOLE_API_ORIGIN;
    else process.env.OPL_CONSOLE_API_ORIGIN = previousOrigin;
  }
});

test("Console demo closes within a bounded time when a client leaves a request body incomplete", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const port = Number(new URL(demo.origin).port);
  const socket = connect({ host: "127.0.0.1", port });
  await new Promise<void>((resolve, reject) => {
    socket.once("connect", resolve);
    socket.once("error", reject);
  });
  socket.write([
    "POST /api/v2/auth/login HTTP/1.1",
    `Host: 127.0.0.1:${port}`,
    "Content-Type: application/json",
    "Content-Length: 1000",
    "",
    "{"
  ].join("\r\n"));

  const closing = demo.close();
  try {
    await Promise.race([
      closing,
      new Promise((_, reject) => setTimeout(() => reject(new Error("console_demo_close_timeout")), 750))
    ]);
  } finally {
    socket.destroy();
    await closing;
  }
});

test("Console demo is clickable in a normal browser for customer and Admin", async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.goto(`${demo.origin}/login`, { waitUntil: "networkidle" });
    await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
    await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/console\/overview$/);
    await page.getByRole("link", { name: "工作空间", exact: true }).click();
    await page.getByText("Pilot Workspace", { exact: true }).waitFor({ state: "visible" });
    await page.getByRole("link", { name: "OPL Gateway", exact: true }).click();
    await page.getByText("余额历史", { exact: true }).waitFor({ state: "visible" });

    await page.locator(".topbar-actions").getByRole("button", { name: "账号信息", exact: true }).click();
    await page.getByRole("complementary", { name: "账号信息", exact: true }).getByRole("button", { name: "退出登录", exact: true }).click();
    await page.waitForURL(new RegExp(`${demo.origin.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}/?$`));
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/login$/);
    await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.admin.email);
    await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.admin.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.waitForURL(/\/console\/overview$/);
    await page.getByRole("link", { name: "运维概览", exact: true }).click();
    await page.waitForURL(/\/admin\/overview$/);
    await page.getByRole("heading", { name: "运维概览", exact: true }).waitFor({ state: "visible" });
  } finally {
    await browser.close();
    await demo.close();
  }
});
