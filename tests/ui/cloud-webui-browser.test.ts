import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer, type ServerResponse } from "node:http";
import test from "node:test";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";

const digest = "sha256:" + "a".repeat(64);

function runtimeState(modelReady = true, extraAgents = false) {
  const entries = [{
    package_id: "local-agent", display_name: "Local Agent", package_role: "standard_agent",
    readiness: { operational_ready: true, launch_allowed: true },
    capability_metadata: { required_skill_ids: ["ibd-evidence"] },
    home_shortcuts: [{ shortcut_id: "ask", route: {
      route_kind: "agent_package_shortcut", executor: "codex_cli", codex_visible_entry: "$local-agent"
    } }]
  }];
  if (extraAgents) {
    entries.push({
      package_id: "second-agent", display_name: "Second Agent", package_role: "standard_agent",
      readiness: { operational_ready: true, launch_allowed: true },
      capability_metadata: { required_skill_ids: [] },
      home_shortcuts: [{ shortcut_id: "run", route: {
        route_kind: "agent_package_shortcut", executor: "codex_cli", codex_visible_entry: "$second-agent"
      } }]
    });
  }
  return { app_state: { version: "g2", app_state: {
    schema_version: "opl_app_state.v1",
    core: { codex: { model_access_ready: modelReady } },
    agent_packages: { directory: { entries } }
  } } };
}

function runtimeReply(turnId: string, finalMessage: string) {
  return {
    executor: "codex_app_server", threadId: "thread-local", turnId, finalMessage,
    canonicalThread: { id: "thread-local", turns: [{ id: turnId, status: "completed" }] }
  };
}

async function startAgentWebuiServer(state = runtimeState(), options: { authStatus?: number; authBody?: unknown } = {}) {
  const messages: { body: unknown; csrfToken: string | string[] | undefined; response: ServerResponse }[] = [];
  const requests: string[] = [];
  const firstMessage = Promise.withResolvers<void>();
  const secondMessage = Promise.withResolvers<void>();
  const files = new Map(await Promise.all([
    ["/", "index.html", "text/html"],
    ["/app.js", "app.js", "text/javascript"],
    ["/runtime-api.js", "runtime-api.js", "text/javascript"],
    ["/style.css", "style.css", "text/css"]
  ].map(async ([path, file, type]) => [path, { type, body: await readFile(new URL(`../../webui/cloud-agent/${file}`, import.meta.url)) }] as const)));
  const server = createServer(async (request, response) => {
    const pathname = new URL(request.url || "/", "http://127.0.0.1").pathname;
    requests.push(`${request.method} ${request.url}`);
    const reply = (body: unknown, statusCode = 200) => {
      response.writeHead(statusCode, { "content-type": "application/json" });
      response.end(JSON.stringify(body));
    };
    if (request.method === "GET" && pathname === "/api/auth/user") {
      return reply(options.authBody ?? { csrfToken: "local-csrf" }, options.authStatus ?? 200);
    }
    if (request.method === "GET" && request.url === "/api/opl/state?profile=fast") return reply(state);
    if (request.method === "POST" && pathname === "/api/send-message") {
      let body = "";
      for await (const chunk of request) body += chunk;
      messages.push({ body: JSON.parse(body), csrfToken: request.headers["x-csrf-token"], response });
      firstMessage.resolve();
      if (messages.length === 2) secondMessage.resolve();
      // Keep the HTTP response pending until the test supplies the canonical turn.
      return;
    }
    const file = files.get(pathname);
    response.writeHead(file ? 200 : 404, { "content-type": file?.type || "text/plain" });
    response.end(file?.body);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  assert.ok(address && typeof address !== "string");
  return {
    origin: `http://127.0.0.1:${address.port}`, messages, requests, firstMessage: firstMessage.promise, secondMessage: secondMessage.promise,
    complete(index: number, body: unknown) {
      messages[index].response.writeHead(200, { "content-type": "application/json" });
      messages[index].response.end(JSON.stringify(body));
    },
    async close() {
      server.closeAllConnections();
      await new Promise<void>((resolve, reject) => server.close((error) => error ? reject(error) : resolve()));
    }
  };
}

test("Cloud Agent keeps the current turn locked until the Runtime completes it", { timeout: 30_000 }, async () => {
  const server = await startAgentWebuiServer();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage();
    await page.goto(`${server.origin}/`);
    await page.getByText("运行就绪", { exact: true }).waitFor();
    assert.ok(server.requests.includes("GET /runtime-api.js"));
    const send = page.getByRole("button", { name: "发送", exact: true });
    const prompt = page.getByLabel("输入任务", { exact: true });
    const agent = page.getByLabel("智能体", { exact: true });
    assert.equal(await agent.locator("option").textContent(), "Local Agent");
    await prompt.fill("First task");
    await send.click();
    await server.firstMessage;
    assert.deepEqual(server.messages[0].body, {
      prompt: "First task",
      agentSelection: {
        package_id: "local-agent", shortcut_id: "ask", codex_visible_entry: "$local-agent", required_skill_ids: ["ibd-evidence"]
      }
    });
    assert.equal(server.messages[0].csrfToken, "local-csrf");
    assert.equal(server.messages[0].response.writableEnded, false);
    assert.equal(await send.isDisabled(), true, "Only Runtime completion may unlock a turn");
    assert.equal(await prompt.isDisabled(), true);
    assert.equal(await agent.isDisabled(), true);
    assert.deepEqual(await page.locator(".message.assistant").allTextContents(), ["智能体正在思考…"]);
    // Supply a nonempty prompt so an empty field cannot mask an overlap bug.
    await prompt.evaluate((element: HTMLTextAreaElement) => { element.value = "Overlapping task"; });
    await page.locator("#composer").dispatchEvent("submit");
    // The in-flight guard must also survive a forced submit with the button enabled.
    await send.evaluate((element: HTMLButtonElement) => { element.disabled = false; });
    await page.locator("#composer").dispatchEvent("submit");
    await send.evaluate((element: HTMLButtonElement) => { element.disabled = true; });
    assert.deepEqual(await page.locator(".message.user").allTextContents(), ["First task"]);
    assert.deepEqual(await page.locator(".message.assistant").allTextContents(), ["智能体正在思考…"]);
    assert.equal(server.messages.length, 1, "No overlapping Agent message is submitted");
    const firstResponse = page.waitForResponse("**/api/send-message");
    server.complete(0, runtimeReply("turn-first", "First answer"));
    await firstResponse;
    await page.getByText("First answer", { exact: true }).waitFor();
    assert.equal(await send.isEnabled(), true);
    assert.equal(await prompt.isEnabled(), true);
    assert.equal(await agent.isEnabled(), true);
    await prompt.fill("Second task");
    const secondRequest = page.waitForRequest("**/api/send-message");
    await send.click();
    const request = await secondRequest;
    assert.deepEqual(request.postDataJSON(), { prompt: "Second task", threadId: "thread-local" });
    await server.secondMessage;
    assert.deepEqual(server.messages[1].body, { prompt: "Second task", threadId: "thread-local" });
    assert.equal(server.messages[1].csrfToken, "local-csrf");
    server.complete(1, runtimeReply("turn-second", "Second answer"));
    await page.getByText("Second answer", { exact: true }).waitFor();
    assert.deepEqual(await page.locator(".message.assistant").allTextContents(), ["First answer", "Second answer"]);
    assert.equal(await page.getByRole("button", { name: "新建对话", exact: true }).isEnabled(), true);
    assert.equal(await page.getByRole("button", { name: "导出会话", exact: true }).isEnabled(), true);
    assert.equal(server.messages.length, 2);
    assert.deepEqual(server.requests.filter((request) => request.startsWith("POST ")), [
      "POST /api/send-message", "POST /api/send-message"
    ]);
  } finally {
    await server.close();
    await browser.close();
  }
});

test("Cloud Agent with missing model access never sends a message and never guesses console URLs", { timeout: 30_000 }, async () => {
  const server = await startAgentWebuiServer(runtimeState(false));
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
    await page.goto(`${server.origin}/`);
    await page.getByText("需配置模型", { exact: true }).waitFor();
    await page.getByText("尚未配置可用模型", { exact: true }).waitFor();
    assert.equal(await page.getByRole("link", { name: "前往控制台配置模型", exact: true }).count(), 0, "must not guess same-host /console URL when Runtime omits consoleUrl");
    assert.equal(await page.getByRole("link", { name: "返回控制台", exact: true }).count(), 0);
    assert.equal(await page.locator("#console-link").isVisible(), false, "#console-link[hidden] must stay display:none when consoleUrl is omitted");
    const prompt = page.getByLabel("输入任务", { exact: true });
    assert.equal(await page.getByLabel("智能体", { exact: true }).isEnabled(), true);
    assert.equal(await prompt.isDisabled(), true);
    assert.equal(await page.getByRole("button", { name: "发送", exact: true }).isDisabled(), true);
    await prompt.evaluate((element: HTMLTextAreaElement) => { element.value = "Must not be sent"; });
    await page.locator("#composer").dispatchEvent("submit");
    assert.equal(await page.locator(".message").count(), 0);
    assert.equal(server.messages.length, 0);
    assert.equal(server.requests.some((request) => request.startsWith("POST ")), false);
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
  } finally {
    await server.close();
    await browser.close();
  }

  const linkedServer = await startAgentWebuiServer(runtimeState(false), {
    authBody: { csrfToken: "local-csrf", consoleUrl: "https://console.example.test", workspaceId: "ws-42", workspaceName: "研究助手空间" }
  });
  const linkedBrowser = await launchBrowser({ headless: true });
  try {
    const page = await linkedBrowser.newPage({ viewport: { width: 390, height: 844 } });
    await page.goto(`${linkedServer.origin}/`);
    await page.getByText("尚未配置可用模型", { exact: true }).waitFor();
    assert.equal(await page.getByRole("heading", { name: "研究助手空间", exact: true }).isVisible(), true);
    assert.equal(await page.getByRole("link", { name: "前往控制台配置模型", exact: true }).getAttribute("href"), "https://console.example.test/console/workspaces/ws-42/models");
    assert.equal(await page.getByRole("link", { name: "返回控制台", exact: true }).getAttribute("href"), "https://console.example.test/console/workspaces/ws-42");
  } finally {
    await linkedServer.close();
    await linkedBrowser.close();
  }
});

test("Cloud Agent renders safe Markdown, resets thread on new chat, and shows friendly 401 guidance", { timeout: 30_000 }, async () => {
  const server = await startAgentWebuiServer();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage();
    await page.goto(`${server.origin}/`);
    await page.getByText("运行就绪", { exact: true }).waitFor();
    await page.getByLabel("输入任务", { exact: true }).fill("Show markdown");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await server.firstMessage;
    server.complete(0, runtimeReply("turn-md", "### 结论\n\n<script>window.__xss=1</script>\n\n```js\nconsole.log(1)\n```"));
    await page.getByRole("button", { name: "复制代码", exact: true }).waitFor();
    assert.equal(await page.evaluate(() => (window as unknown as { __xss?: number }).__xss), undefined);
    assert.equal(await page.locator(".md-code-block code").textContent(), "console.log(1)");

    await page.getByRole("button", { name: "新建对话", exact: true }).click();
    await page.getByText("开始对话", { exact: true }).waitFor();
    await page.getByLabel("输入任务", { exact: true }).fill("Fresh thread");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await server.secondMessage;
    assert.ok("agentSelection" in (server.messages[1].body as Record<string, unknown>), "New chat must start a new thread with agentSelection");
    assert.equal("threadId" in (server.messages[1].body as Record<string, unknown>), false);
    server.complete(1, runtimeReply("turn-fresh", "Fresh answer"));
    await page.getByText("Fresh answer", { exact: true }).waitFor();
  } finally {
    await server.close();
    await browser.close();
  }

  const switchServer = await startAgentWebuiServer(runtimeState(true, true));
  const browserSwitch = await launchBrowser({ headless: true });
  try {
    const page = await browserSwitch.newPage();
    await page.goto(`${switchServer.origin}/`);
    await page.getByText("运行就绪", { exact: true }).waitFor();
    await page.getByLabel("输入任务", { exact: true }).fill("Thread on first agent");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await switchServer.firstMessage;
    switchServer.complete(0, runtimeReply("turn-agent1", "Agent one reply"));
    await page.getByText("Agent one reply", { exact: true }).waitFor();

    await page.getByLabel("智能体", { exact: true }).selectOption({ index: 1 });
    await page.getByText("开始对话", { exact: true }).waitFor();
    assert.equal(await page.getByText("Agent one reply", { exact: true }).count(), 0);
    await page.getByLabel("输入任务", { exact: true }).fill("Turn on second agent");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await switchServer.secondMessage;
    const secondPayload = switchServer.messages[1].body as Record<string, unknown>;
    assert.equal("threadId" in secondPayload, false, "switching agent must clear threadId");
    switchServer.complete(1, runtimeReply("turn-agent2", "Agent two reply"));
    await page.getByText("Agent two reply", { exact: true }).waitFor();
  } finally {
    await switchServer.close();
    await browserSwitch.close();
  }

  const unauthorizedServer = await startAgentWebuiServer(runtimeState(), { authStatus: 401, authBody: { error: { message: "Unauthorized" } } });
  const browser2 = await launchBrowser({ headless: true });
  try {
    const page = await browser2.newPage();
    await page.goto(`${unauthorizedServer.origin}/`);
    await page.getByText("登录状态已失效", { exact: true }).waitFor();
    assert.equal(await page.getByText("HTTP 401", { exact: false }).isVisible().catch(() => false), false);
    assert.equal(await page.getByRole("button", { name: "刷新页面", exact: true }).isVisible(), true);
  } finally {
    await unauthorizedServer.close();
    await browser2.close();
  }
});

test("Cloud Agent rejects a failed canonical turn even when the reply contains an answer", { timeout: 30_000 }, async () => {
  const server = await startAgentWebuiServer();
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage();
    await page.goto(`${server.origin}/`);
    await page.getByText("运行就绪", { exact: true }).waitFor();
    await page.getByLabel("输入任务", { exact: true }).fill("Fail this task");
    await page.getByRole("button", { name: "发送", exact: true }).click();
    await server.firstMessage;
    server.complete(0, {
      ...runtimeReply("turn-failed", "This must not appear as success"),
      canonicalThread: { id: "thread-local", turns: [
        { id: "previous-turn", status: "completed" },
        { id: "turn-failed", status: "failed", error: { message: "Model execution failed" } }
      ] }
    });
    await page.locator(".message.error").getByText("Model execution failed", { exact: true }).waitFor();
    assert.equal(await page.getByRole("button", { name: "重试发送", exact: true }).isVisible(), true);
    assert.equal(await page.locator(".message.assistant").count(), 0);
    assert.equal(await page.getByText("This must not appear as success", { exact: true }).count(), 0);
    assert.deepEqual(await page.locator(".message.user").allTextContents(), ["Fail this task"]);
    assert.equal(await page.getByRole("button", { name: "发送", exact: true }).isEnabled(), true);
    assert.equal(await page.getByLabel("智能体", { exact: true }).isEnabled(), true);
    assert.equal(await page.getByLabel("输入任务", { exact: true }).isEnabled(), true);
    assert.equal(server.messages.length, 1);
  } finally {
    await server.close();
    await browser.close();
  }
});

test("Publisher presents one customer task with the owner facts behind technical details", { timeout: 30_000 }, async () => {
  const previousIdentity = process.env.VITE_CONSOLE_IDENTITY;
  process.env.VITE_CONSOLE_IDENTITY = "cloud";
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  let policyActive = true;
  // Publisher commands only: an unavailable platform default must not reach
  // upload or build, and the page must never substitute a catalog row.
  const commands: string[] = [];
  const stateChanging = (method: string, path: string) => method !== "GET" && /^\/api\/v2\/(builds|uploads|packages|namespaces|capability-versions)/.test(path);
  try {
    const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (stateChanging(request.method(), url.pathname)) commands.push(`${request.method()} ${url.pathname}`);
      if (url.pathname === "/api/v2/auth/context") return json({ csrfToken: "csrf-fixture" });
      if (url.pathname === "/api/v2/auth/login") return json({ actorId: "user-customer", tenantId: "tenant-fixture", displayName: "Customer", permissions: [], csrfToken: "csrf-fixture", expiresAt: "2099-01-01T00:00:00Z" });
      if (url.pathname === "/api/v2/auth/session") return json({ actorId: "user-customer", tenantId: "tenant-fixture", displayName: "Customer", permissions: [], csrfToken: "csrf-fixture", expiresAt: "2099-01-01T00:00:00Z" });
      if (url.pathname === "/api/v2/namespaces") return json({ items: [{ id: "ns-1", name: "fixture", status: "active" }] });
      if (url.pathname === "/api/v2/packages") return json({ items: [{ id: "pkg-1", name: "fixture-agent", status: "ready" }] });
      // Runtime Control projects the one Runtime its effective policy names onto
      // this member-readable catalog. The policy default here is deliberately the
      // second approved row, so a page that picks the first catalog entry fails.
      if (url.pathname === "/api/v2/catalog/build-policy") return json({ runtimeVersionId: "runtime-default", defaultWebuiVersionId: "webui-default" });
      if (url.pathname === "/api/v2/catalog/webui-versions") return json({ items: [] });
      if (url.pathname === "/api/v2/catalog/runtime-versions") return json({ items: [
        { id: "runtime-first", name: "First catalog row", versionLabel: "0.0.1", status: "approved", artifactDigest: "sha256:" + "b".repeat(64) },
        { id: "runtime-default", name: "OPL App Runtime default", versionLabel: "26.9.26", status: "approved", artifactDigest: digest, defaultForNewBuilds: policyActive },
        { id: "runtime-latest", name: "mutable", versionLabel: "latest", status: "approved", artifactDigest: "ghcr.io/example/runtime:latest" },
        { id: "runtime-revoked", name: "revoked", versionLabel: "0.0.1", status: "revoked", artifactDigest: digest, defaultForNewBuilds: false }
      ] });
      return json({ error: "unexpected_cloud_webui_browser_request", path: url.pathname }, 500);
    });
    await page.goto(`${server.origin}/login`, { waitUntil: "networkidle" });
    await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
    await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await page.goto(`${server.origin}/console/publisher`, { waitUntil: "networkidle" });

    // The page is one customer task: none of the development vocabulary is on the
    // customer-visible surface, while the collapsed disclosure may carry the real
    // owner facts in technical wording.
    const pageRegion = page.locator(".publisher-page");
    await pageRegion.getByRole("heading", { name: "上传智能体", exact: true }).waitFor({ state: "visible" });
    for (const jargon of ["Draft / fixture-aware", "Fail-closed boundary", "owner readback", "Runtime Control 生效策略"]) {
      const matches = page.getByText(jargon, { exact: false });
      let visible = 0;
      for (let index = 0; index < await matches.count(); index += 1) if (await matches.nth(index).isVisible()) visible += 1;
      assert.equal(visible, 0, `${jargon} must not be customer-visible`);
    }

    // The customer supplies Package/name/version only: the platform resolves the
    // Runtime and WebUI, and no picker is offered.
    assert.equal(await page.getByLabel("Runtime Release").count(), 0);
    assert.equal(await page.getByLabel("WebUI").count(), 0);

    // The installed readback belongs behind one labelled disclosure, closed first.
    const details = pageRegion.locator("details.publisher-technical-details");
    assert.equal(await details.count(), 1, "the page must expose exactly one technical disclosure");
    assert.equal(await details.evaluate((element: HTMLDetailsElement) => element.open), false, "technical details start closed");
    assert.equal(await details.getByText("运行底座", { exact: false }).isVisible(), false);

    // The unavailable owner fact is stated as one actionable customer sentence,
    // never together with a contradictory loading message.
    const blocked = pageRegion.getByRole("status").filter({ hasText: "暂时无法开始构建" });
    await blocked.first().waitFor({ state: "visible" });
    assert.equal(await page.getByText("正在检查构建环境…", { exact: true }).count(), 0, "loading and unavailable states must not coexist");

    const submit = page.getByRole("button", { name: "上传并构建" });
    assert.equal(await submit.isDisabled(), true);
    assert.equal(commands.length, 0);

    // The fixed tab bar must render every task on one row: a wrapped bar grows
    // past the space the shell reserves and covers the page's last actions.
    const navigationLinks = page.locator(".mobile-bottom-nav a");
    assert.equal(await navigationLinks.count(), 5, "the cloud customer surface exposes five mobile tasks");
    const navigationRows = await navigationLinks.evaluateAll((links) =>
      [...new Set(links.map((link) => Math.round(link.getBoundingClientRect().y)))]);
    assert.equal(navigationRows.length, 1, `mobile navigation must render one row: ${JSON.stringify(navigationRows)}`);

    // Expanding the disclosure reveals the real owner facts, including that the
    // effective default WebUI half has no member-authorized read yet.
    const summary = details.locator("summary");
    await summary.click();
    await details.getByText("运行底座", { exact: false }).waitFor({ state: "visible" });
    const facts = (await details.textContent()) || "";
    assert.match(facts, /OPL App Runtime default/);
    assert.doesNotMatch(facts, /First catalog row/);

    // The primary action stays reachable above mobile navigation and focusable by keyboard.
    const navigation = page.locator(".mobile-bottom-nav");
    await submit.scrollIntoViewIfNeeded();
    const [submitBox, navigationBox] = await Promise.all([submit.boundingBox(), navigation.boundingBox()]);
    assert.ok(submitBox && navigationBox);
    assert.ok(submitBox.height >= 44, `primary action must be a usable touch target: ${JSON.stringify(submitBox)}`);
    assert.ok(submitBox.y + submitBox.height <= navigationBox.y + 1, `primary action is obscured by navigation: ${JSON.stringify({ submitBox, navigationBox })}`);
    await summary.scrollIntoViewIfNeeded();
    const [summaryBox, navigationBoxAtSummary] = await Promise.all([summary.boundingBox(), navigation.boundingBox()]);
    assert.ok(summaryBox && navigationBoxAtSummary);
    assert.ok(summaryBox.y + summaryBox.height <= navigationBoxAtSummary.y + 1, `technical details are obscured by navigation: ${JSON.stringify({ summaryBox, navigationBoxAtSummary })}`);
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
    assert.equal(await page.evaluate(() => localStorage.length), 0);
    assert.equal(await page.evaluate(() => JSON.stringify(sessionStorage)), "{}");

    // An inactive default policy is still reported as the same customer state.
    policyActive = false;
    await page.reload({ waitUntil: "networkidle" });
    await pageRegion.getByRole("status").filter({ hasText: "暂时无法开始构建" }).first().waitFor({ state: "visible" });
    assert.equal(await submit.isDisabled(), true);
    assert.equal(commands.length, 0);
  } finally {
    await browser.close();
    await server.close();
    if (previousIdentity === undefined) delete process.env.VITE_CONSOLE_IDENTITY;
    else process.env.VITE_CONSOLE_IDENTITY = previousIdentity;
  }
});
