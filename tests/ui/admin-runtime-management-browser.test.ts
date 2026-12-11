import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { viteClientWithoutHmrTransport } from "../../tools/console-browser-qa.ts";
import type { AdminRuntimeVersion, RuntimeAdmission } from "../../apps/console-ui/src/api/admin-runtime-api.ts";

const schema = JSON.parse(await readFile(new URL("../../docs/spec/target/contracts/publisher-contract.schema.json", import.meta.url), "utf8"));
const originalContract = schema.examples.find((entry: { kind: string }) => entry.kind === "runtime");
const contract = structuredClone(originalContract);
contract.image.digest = "sha256:" + "e".repeat(64);
contract.applicationRevisionTemplate.image = `${contract.image.repository}@${contract.image.digest}`;
const input: RuntimeAdmission = { name: "opl-app", versionLabel: "2.0.0", publisherNamespaceId: contract.publisherNamespaceId, admissionReceiptId: "receipt-new", publisherContract: contract };
function version(id: string, label: string): AdminRuntimeVersion {
  return { ...input, id, versionLabel: label, artifactDigest: contract.image.digest, status: "approved", runtimeAbiVersion: contract.runtimeAbiVersion,
    defaultForNewBuilds: id === "runtime-old", publisherContractDigest: "sha256:" + "c".repeat(64), publisherContractObjectRef: `runtime-contract:${id}`, createdAt: "2026-11-12T00:00:00Z" };
}
const old = { ...version("runtime-old", "1.0.0"), artifactDigest: originalContract.image.digest, publisherContract: originalContract };
const admitted = version("runtime-new", "2.0.0");

function gate() {
  let release!: () => void;
  const promise = new Promise<void>(resolve => { release = resolve; });
  return { promise, release };
}

test("Admin Runtime management uses immutable admission and owner readback only", { timeout: 180_000 }, async t => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    async function scenario(options: { holdReadback?: boolean; readFailure?: number | "network"; loseCommand?: boolean; reject?: number; rejectOnce?: boolean; mismatch?: boolean; member?: boolean; empty?: boolean; listFails?: boolean; management?: boolean; navigation?: boolean } = {}) {
      const context = await browser.newContext();
      await context.addInitScript(() => {
        // Scenarios below exercise foreground requests with manually controlled readbacks.
        window.requestIdleCallback = () => 0;
      });
      const page = await context.newPage();
      page.setDefaultTimeout(12_000);
      const requests: { method: string; path: string; body?: unknown; key?: string; csrf?: string }[] = [];
      const unexpected: string[] = [];
      const pageErrors: string[] = [];
      const readbackEntered = gate(); const readbackResponse = gate();
      let commands = 0; let readbacks = 0; let listFails = options.listFails;
      let admittedVersion = admitted;
      let policyVersion = "policy-v1";
      let defaultRuntime = old.id;
      let catalogReadGate: ReturnType<typeof gate> | undefined;
      const deprecated = new Set<string>();
      const catalogRows = () => [
        { ...admitted, defaultForNewBuilds: defaultRuntime === admitted.id, status: deprecated.has(admitted.id) ? "deprecated" : "approved" },
        { ...old, defaultForNewBuilds: defaultRuntime === old.id, status: deprecated.has(old.id) ? "deprecated" : "approved" },
        { ...old, id: "revoked", versionLabel: "0.1.0", status: "revoked", defaultForNewBuilds: false, createdAt: "2027-01-01T00:00:00Z" },
        { ...old, id: "newer", versionLabel: "3.0.0", defaultForNewBuilds: false, createdAt: "2026-11-15T00:00:00Z" }
      ];
      page.on("pageerror", error => pageErrors.push(error.message));
      await context.route("**/*", async route => {
        const request = route.request();
        const url = new URL(request.url());
        const path = url.pathname;
        const method = request.method();
        const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
        if (url.origin !== server.origin) { unexpected.push(request.url()); return route.abort("blockedbyclient"); }
        if (path === "/@vite/client") return route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport });
        if (!path.startsWith("/api/")) return route.continue();
        if (path === "/api/v2/auth/session") return json({ actorId: "admin-1", displayName: "Admin", permissions: options.member ? [] : ["createPublisherNamespace", "registerRuntimeVersion"], csrfToken: "csrf-admin", expiresAt: "2099-01-01T00:00:00Z" });
        if (path === "/api/v2/runtime/features") return json({ features: {}, entries: [] });
        if (path === "/api/v2/operator/health") return json({ source: "control-plane", status: "unavailable", available: false, fetchedAt: "2026-11-12T00:00:00Z", reasonCode: "owner_unavailable" });
        if (path === "/api/v2/admin/system/update-status") return json({ currentVersion: "dev", updateMode: "readonly", updateAvailable: false, previousVersions: [], checkedAt: "2026-11-12T00:00:00Z" });
        requests.push({ method, path, ...(method !== "GET" ? { body: request.postDataJSON(), key: request.headers()["idempotency-key"], csrf: request.headers()["x-csrf-token"] } : {}) });
        if (options.navigation && method === "GET" && path === "/api/v2/operator/workspaces") {
          return json({ source: "workspace", status: "empty", available: true, fetchedAt: "2026-11-30T00:00:00Z",
            data: { items: [], total: 0, page: 1, pageSize: 20 } });
        }
        if (method === "POST" && path === "/api/v2/admin/catalog/runtime-versions") {
          commands++;
          if (options.reject && (!options.rejectOnce || commands === 1)) return json({ message: options.reject === 404 ? "publisher namespace not found" : "publisher contract fails approved schema" }, options.reject);
          if (options.loseCommand && commands === 1) return route.abort("failed");
          admittedVersion = { ...admitted, ...(request.postDataJSON() as RuntimeAdmission) };
          return json(admittedVersion, 201);
        }
        if (options.management && path === "/api/v2/admin/catalog/build-policy") {
          if (method === "GET") return json({ runtimeVersionId: defaultRuntime, policyVersion, defaultWebuiVersionId: "webui-current", id: "policy-row-id" });
          const body = request.postDataJSON();
          if (method !== "PUT" || body.expectedPolicyVersionId !== policyVersion || body.defaultWebuiVersionId !== "webui-current") {
            return json({ message: "wrong policy revision or WebUI" }, 409);
          }
          defaultRuntime = body.runtimeVersionId;
          policyVersion = "policy-v2";
          return json({ runtimeVersionId: defaultRuntime, policyVersion, defaultWebuiVersionId: "webui-current" });
        }
        if (options.management && method === "PUT" && path === `/api/v2/admin/catalog/runtime-versions/${old.id}/status`) {
          const body = request.postDataJSON();
          if (body.status !== "deprecated" || !body.reason) return json({ message: "wrong catalog status" }, 400);
          deprecated.add(old.id);
          return json({ ...old, status: body.status });
        }
        if (method === "GET" && path === "/api/v2/catalog/runtime-versions") {
          if (listFails) return json({ message: "runtime catalog unavailable" }, 503);
          if (options.management) {
            await catalogReadGate?.promise;
            return json({ items: catalogRows() });
          }
          if (url.searchParams.get("cursor") === "after-old") {
            if (commands > 0) {
              readbacks++; readbackEntered.release();
              if (options.holdReadback && readbacks === 1) await readbackResponse.promise;
              if (options.readFailure && readbacks === 1) {
                if (options.readFailure === "network") return route.abort("failed");
                return json({ message: "runtime catalog unavailable" }, options.readFailure);
              }
              return json({ items: options.mismatch ? [] : [admittedVersion] });
            }
            return json({ items: [] });
          }
          return json({ items: options.empty ? [] : [old], ...(options.empty ? {} : { nextCursor: "after-old" }) });
        }
        unexpected.push(`${method} ${path}`);
        return json({ message: "unexpected runtime management request" }, 500);
      });
      await page.goto(`${server.origin}/admin/system`, { waitUntil: "networkidle" });
      if (!options.member) {
        await page.getByRole("tab", { name: "应用运行基座", exact: true }).click();
      }
      const panel = page.getByRole("region", { name: "应用运行基座", exact: true });
      async function fill() {
        await panel.getByRole("button", { name: "新增基座版本" }).click();
        await panel.getByLabel("Runtime 名称", { exact: true }).fill(input.name);
        await panel.getByLabel("版本标签", { exact: true }).fill(input.versionLabel);
        await panel.getByText("工程准入参数", { exact: true }).click();
        await panel.getByLabel("发布者命名空间 ID", { exact: true }).fill(input.publisherNamespaceId);
        await panel.getByLabel("准入回执 ID", { exact: true }).fill(input.admissionReceiptId);
        await panel.getByLabel("Runtime 发布契约 JSON").fill(JSON.stringify(contract));
      }
      return { page, panel, requests, fill, readbackEntered, readbackResponse, recoverList: () => { listFails = false; },
        holdCatalog: () => { catalogReadGate = gate(); return catalogReadGate.release; }, close: async () => {
        readbackResponse.release();
        assert.deepEqual(unexpected, []);
        assert.deepEqual(pageErrors, []);
        await context.close();
      } };
    }

    await t.test("entry reads all pages and success waits for exact catalog readback", async () => {
      const s = await scenario({ holdReadback: true });
      try {
        await s.panel.getByText("当前默认", { exact: true }).waitFor();
        await s.fill();
        await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.readbackEntered.promise;
        assert.equal(await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).count(), 0);
        assert.equal(await s.panel.getByRole("button", { name: "提交新版本准入" }).isDisabled(), true);
        s.readbackResponse.release();
        await s.panel.getByText(/已从 Runtime Control 目录确认新版本：opl-app \/ 2.0.0（runtime-new）/).waitFor();
        const writes = s.requests.filter(request => request.method !== "GET");
        assert.equal(writes.length, 1);
        assert.deepEqual(writes[0].body, input);
        assert.equal(writes[0].csrf, "csrf-admin");
        assert.ok(writes[0].key);
        assert.equal(await s.panel.getByRole("row").count(), 3);
        const rows = s.panel.getByRole("row");
        await rows.nth(1).getByText("查看技术详情", { exact: true }).click();
        await rows.nth(1).getByText(originalContract.image.digest, { exact: true }).waitFor();
        await rows.nth(2).getByText("查看技术详情", { exact: true }).click();
        await rows.nth(2).getByText(contract.image.digest, { exact: true }).waitFor();
        assert.equal(await s.panel.getByRole("button", { name: "弃用", exact: true, includeHidden: true }).count(), 2);
        assert.equal(await s.panel.locator(".runtime-versions-mobile").count(), 0);
        assert.ok(await s.panel.locator(".runtime-versions-desktop").evaluate(el => el.scrollWidth <= el.clientWidth + 1));
        await s.page.setViewportSize({ width: 390, height: 844 });
        const mobileList = s.panel.locator(".runtime-versions-mobile");
        await mobileList.waitFor();
        assert.equal(await s.panel.locator(".runtime-versions-desktop").count(), 0);
        assert.equal(await mobileList.locator("article").count(), 2);
        assert.equal(await s.panel.getByRole("button", { name: "弃用", exact: true, includeHidden: true }).count(), 2);
        const mobileVersion = mobileList.locator("article").filter({ hasText: input.versionLabel });
        await mobileVersion.getByText("展开技术详情").click();
        await mobileVersion.getByText(contract.image.digest, { exact: true }).waitFor();
        assert.ok(await mobileList.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
        assert.ok(await s.page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
      } finally { await s.close(); }
    });

    for (const readFailure of [503, 404, "network"] as const) await t.test(`readback ${readFailure} retains the admission and retries reads only`, async () => {
      const s = await scenario({ readFailure });
      try {
        await s.fill(); await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.panel.getByRole("button", { name: "重试本次准入与读回" }).waitFor();
        assert.equal(await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).count(), 0);
        assert.equal(await s.panel.getByLabel("Runtime 名称", { exact: true }).isDisabled(), true);
        assert.equal(await s.panel.getByLabel("发布者命名空间 ID", { exact: true }).isDisabled(), true);
        assert.equal(await s.panel.getByRole("button", { name: "提交新版本准入" }).isDisabled(), true);
        const readsBeforeRetry = s.requests.filter(request => request.method === "GET").length;
        await s.panel.getByRole("button", { name: "重试本次准入与读回" }).click();
        await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).waitFor();
        assert.equal(s.requests.filter(request => request.method === "POST").length, 1);
        assert.ok(s.requests.filter(request => request.method === "GET").length > readsBeforeRetry);
        await s.panel.getByRole("button", { name: "新增基座版本" }).click();
        assert.equal(await s.panel.getByLabel("Runtime 名称", { exact: true }).isEnabled(), true);
      } finally { await s.close(); }
    });

    await t.test("lost command response retries the exact body and original idempotency key", async () => {
      const s = await scenario({ loseCommand: true });
      try {
        await s.fill(); await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.panel.getByRole("button", { name: "重试本次准入与读回" }).waitFor();
        assert.equal(await s.panel.getByLabel("Runtime 名称", { exact: true }).isDisabled(), true);
        assert.equal(await s.panel.getByLabel("发布者命名空间 ID", { exact: true }).isDisabled(), true);
        assert.equal(await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).count(), 0);
        await s.panel.getByRole("button", { name: "重试本次准入与读回" }).click();
        await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).waitFor();
        const writes = s.requests.filter(request => request.method === "POST");
        assert.equal(writes.length, 2);
        assert.deepEqual(writes[0], writes[1]);
      } finally { await s.close(); }
    });

    await t.test("command 404 releases the form and corrected publisher admission uses a new attempt", async () => {
      const s = await scenario({ reject: 404, rejectOnce: true });
      try {
        await s.fill(); await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.panel.getByRole("alert").waitFor();
        assert.equal(await s.panel.getByLabel("发布者命名空间 ID", { exact: true }).isEnabled(), true);
        assert.equal(await s.panel.getByLabel("Runtime 发布契约 JSON").isEnabled(), true);
        assert.equal(await s.panel.getByRole("button", { name: "提交新版本准入" }).isEnabled(), true);
        assert.match(await s.panel.getByRole("alert").innerText(), /发布者命名空间.*重新提交/);
        assert.equal(await s.panel.getByRole("button", { name: "重试本次准入与读回" }).count(), 0);
        assert.equal(await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).count(), 0);
        assert.equal(await s.panel.getByLabel("Runtime 名称", { exact: true }).inputValue(), input.name);
        const readsBeforeCorrection = s.requests.filter(request => request.method === "GET").length;
        const correctedPublisher = "publisher-corrected";
        const correctedContract = { ...contract, publisherNamespaceId: correctedPublisher };
        await s.panel.getByLabel("发布者命名空间 ID", { exact: true }).fill(correctedPublisher);
        await s.panel.getByLabel("Runtime 发布契约 JSON").fill(JSON.stringify(correctedContract));
        await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).waitFor();
        const writes = s.requests.filter(request => request.method === "POST");
        assert.equal(writes.length, 2);
        assert.deepEqual(writes[0].body, input);
        assert.deepEqual(writes[1].body, { ...input, publisherNamespaceId: correctedPublisher, publisherContract: correctedContract });
        assert.ok(writes[0].key); assert.ok(writes[1].key);
        assert.notEqual(writes[0].key, writes[1].key);
        assert.ok(s.requests.filter(request => request.method === "GET").length > readsBeforeCorrection);
        assert.equal(await s.panel.getByRole("button", { name: "重试本次准入与读回" }).count(), 0);
      } finally { await s.close(); }
    });

    for (const status of [400, 403, 409]) await t.test(`owner ${status} rejection is actionable and never succeeds`, async () => {
      const s = await scenario({ reject: status });
      try {
        await s.fill(); await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.panel.getByRole("alert").waitFor();
        assert.match(await s.panel.getByRole("alert").innerText(), status === 403 ? /平台管理员权限/ : status === 409 ? /刷新目录/ : /完整发布契约/);
        assert.equal(await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).count(), 0);
        assert.equal(await s.panel.getByLabel("Runtime 名称", { exact: true }).isEnabled(), true);
      } finally { await s.close(); }
    });

    await t.test("missing new version in readback stays unconfirmed", async () => {
      const s = await scenario({ mismatch: true });
      try {
        await s.fill(); await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.panel.getByRole("button", { name: "重试本次准入与读回" }).waitFor();
        assert.equal(await s.panel.getByText(/已从 Runtime Control 目录确认新版本/).count(), 0);
        assert.match(await s.panel.getByRole("alert").innerText(), /尚未从 Runtime 目录确认/);
      } finally { await s.close(); }
    });

    await t.test("invalid JSON is rejected before any mutation", async () => {
      const s = await scenario();
      try {
        await s.fill();
        await s.panel.getByLabel("Runtime 发布契约 JSON").fill("{");
        await s.panel.getByRole("button", { name: "提交新版本准入" }).click();
        await s.panel.getByRole("alert").waitFor();
        assert.equal(s.requests.filter(request => request.method === "POST").length, 0);
      } finally { await s.close(); }
    });

    await t.test("unavailable catalog offers refresh and recovers to authoritative empty state", async () => {
      const s = await scenario({ listFails: true, empty: true });
      try {
        await s.panel.getByRole("alert").waitFor();
        assert.equal(await s.panel.getByText(/目录暂无版本/).count(), 0);
        s.recoverList();
        await s.panel.getByRole("button", { name: "刷新基座目录" }).click();
        await s.panel.getByText(/应用运行基座目录暂无版本/).waitFor();
        assert.equal(s.requests.filter(request => request.method !== "GET").length, 0);
      } finally { await s.close(); }
    });

    await t.test("filter and stable order, policy CAS, and deprecation are confirmed by the catalog", async () => {
      const s = await scenario({ management: true });
      try {
        const rows = s.panel.getByRole("row");
        await s.panel.getByText("当前默认", { exact: true }).waitFor();
        const versions = async () => (await rows.locator("td:first-child small").allTextContents());
        assert.deepEqual(await versions(), ["1.0.0", "3.0.0", "2.0.0"]);
        const listBefore = s.requests.filter((request) => request.path === "/api/v2/catalog/runtime-versions").length;
        const release = s.holdCatalog();
        try {
          await Promise.all([
            s.page.waitForRequest("**/api/v2/catalog/runtime-versions?cursor="),
            s.page.getByRole("button", { name: "刷新", exact: true }).first().click()
          ]);
          assert.deepEqual(await versions(), ["1.0.0", "3.0.0", "2.0.0"]);
        } finally { release(); }
        assert.ok(s.requests.filter((request) => request.path === "/api/v2/catalog/runtime-versions").length > listBefore);

        await rows.filter({ hasText: "2.0.0" }).getByRole("button", { name: "设为默认构建" }).click();
        const dialog = s.page.getByRole("dialog");
        await dialog.getByRole("button", { name: "设为默认构建" }).click();
        await s.panel.getByText(/已从目录确认.*2.0.0/).waitFor();
        assert.deepEqual(await versions(), ["2.0.0", "3.0.0", "1.0.0"]);
        const [policyRead, policyWrite] = s.requests.filter((request) => request.path === "/api/v2/admin/catalog/build-policy");
        assert.equal(policyRead.method, "GET");
        assert.equal(policyWrite.method, "PUT");
        assert.deepEqual(policyWrite.body, { runtimeVersionId: "runtime-new", expectedPolicyVersionId: "policy-v1", defaultWebuiVersionId: "webui-current" });
        assert.equal(policyWrite.csrf, "csrf-admin");
        assert.ok(policyWrite.key);

        await rows.filter({ hasText: "1.0.0" }).getByRole("button", { name: "弃用", exact: true }).click();
        await dialog.getByRole("button", { name: "弃用", exact: true }).click();
        await s.panel.getByText(/已从目录确认.*1.0.0/).waitFor();
        assert.deepEqual(await versions(), ["2.0.0", "3.0.0"]);
        await s.panel.getByText("全部（含已弃用/撤销）", { exact: true }).click();
        assert.deepEqual(await versions(), ["2.0.0", "3.0.0", "1.0.0", "0.1.0"]);
        const statusWrite = s.requests.find((request) => request.path.endsWith("/runtime-old/status"));
        assert.equal(statusWrite?.method, "PUT");
        assert.equal((statusWrite?.body as { status: string }).status, "deprecated");
        assert.equal(statusWrite?.csrf, "csrf-admin");
        assert.ok(statusWrite?.key);
      } finally { await s.close(); }
    });

    await t.test("navigation keeps the shell and consumes one prefetched first page", async () => {
      const s = await scenario({ navigation: true });
      try {
        const shell = await s.page.locator(".app-shell").elementHandle();
        const link = s.page.locator(".side-nav").getByRole("link", { name: "资源状态" });
        const path = "/api/v2/operator/workspaces";
        await Promise.all([s.page.waitForResponse((response) => new URL(response.url()).pathname === path), link.focus()]);
        await link.hover();
        await s.page.evaluate(() => {
          document.body.style.minHeight = "2500px";
          window.scrollTo(0, 400);
        });
        assert.ok(await s.page.evaluate(() => window.scrollY > 0));
        await link.press("Enter");
        await s.page.waitForURL("**/admin/resources");
        await s.page.getByText("暂无 Workspace", { exact: true }).waitFor();
        assert.equal(await shell?.evaluate((node) => node.isConnected && node === document.querySelector(".app-shell")), true);
        assert.equal(await s.page.evaluate(() => window.scrollY), 0);
        assert.equal(s.requests.filter((request) => request.path === path).length, 1);
      } finally { await s.close(); }
    });

    await t.test("member session cannot enter admin management or fetch the runtime directory", async () => {
      const s = await scenario({ member: true });
      try {
        assert.equal(new URL(s.page.url()).pathname, "/403");
        assert.equal(await s.panel.count(), 0);
        assert.deepEqual(s.requests, []);
      } finally { await s.close(); }
    });
  } finally {
    await browser.close(); await server.close();
  }
});

test("Admin Catalog tab renders with zero horizontal overflow at 390x844 mobile viewport", { timeout: 60_000 }, async () => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
    const page = await context.newPage();
    page.setDefaultTimeout(10_000);
    await context.route("**/*", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      const path = url.pathname;
      const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (url.origin !== server.origin) return route.abort("blockedbyclient");
      if (path === "/@vite/client") return route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport });
      if (!path.startsWith("/api/")) return route.continue();
      if (path === "/api/v2/auth/session") return json({ actorId: "admin-1", displayName: "Admin", permissions: ["createPublisherNamespace", "registerRuntimeVersion"], csrfToken: "csrf-admin", expiresAt: "2099-01-01T00:00:00Z" });
      if (path === "/api/v2/runtime/features") return json({ features: { runtime_catalog_management: true }, entries: [{ key: "runtime_catalog_management", enabled: true }] });
      if (path === "/api/v2/operator/health") return json({ source: "control-plane", status: "available", available: true, fetchedAt: "2026-12-10T00:00:00Z" });
      if (path === "/api/v2/admin/system/update-status") return json({ currentVersion: "v0.9.4", updateMode: "readonly", updateAvailable: false, previousVersions: [], checkedAt: "2026-12-10T00:00:00Z" });
      if (path === "/api/v2/operator/workspaces") return json({ source: "workspace", status: "empty", available: true, fetchedAt: "2026-12-10T00:00:00Z", data: { items: [], total: 0, page: 1, pageSize: 20 } });
      if (path === "/api/v2/catalog/compute-plans") return json({ items: [{ id: "cp-air-long-id", name: "air-2c4g-30g", region: "na-siliconvalley", vcpus: 2, memoryMiB: 4096, availability: "available", billingMode: "serverless_ceiling", workspaceOffers: [{ storagePlanId: "sp-air", storageName: "air-cbs-30gi", storageCapacityGiB: 30, pricePolicyVersionId: "price-air", monthlyUSDMicros: "60000000", dailyUSDMicros: "2000000", allowedPeriodDays: [7, 30] }] }] });
      if (path === "/api/v2/catalog/storage-plans") return json({ items: [{ id: "sp-air", name: "air-cbs-30gi", capacityGiB: 30, availability: "available" }] });
      if (path === "/api/v2/admin/catalog/price-policies") return json({ items: [{ id: "price-air", versionLabel: "air-daily-v1", computePlanId: "cp-air-long-id", storagePlanId: "sp-air", computeMonthlyUSDMicros: "48000000", storageMonthlyUSDMicros: "6000000", productMonthlyUSDMicros: "6000000", currency: "USD", periodMonths: 1, dailyUSDMicros: "2000000", allowedPeriodDays: [7, 30], validFrom: "2026-01-01T00:00:00Z", createdAt: "2026-01-01T00:00:00Z" }] });
      if (path === "/api/v2/admin/catalog/refund-policies") return json({ items: [{ id: "refund-1", versionLabel: "serverless-stop-refund-v1", algorithm: "workspace-serverless-stop-refund-v1", retentionPolicyVersionId: "ret-1", customerTerms: "按实际使用整天计费", validFrom: "2026-01-01T00:00:00Z", createdAt: "2026-01-01T00:00:00Z" }] });
      if (path === "/api/v2/admin/catalog/retention-policies") return json({ items: [{ id: "ret-1", versionLabel: "serverless-24h-90d", hotRetentionHours: 24, coldRetentionDays: 90, customerTerms: "确认删除后销毁", createdAt: "2026-01-01T00:00:00Z" }] });
      if (path === "/api/v2/catalog/webui-versions") return json({ items: [{ id: "webui_d7cb16075b307719ff7cbe53dcf6fe0a", name: "one-person-lab-app", versionLabel: "1.0.3", status: "approved" }] });
      if (path === "/api/v2/catalog/runtime-versions") return json({ items: [{ id: "webui_d7cb16075b307719ff7cbe53dcf6fe0a", name: "one-person-lab-app", versionLabel: "1.0.3", status: "approved", artifactDigest: `sha256:${"a".repeat(64)}`, defaultForNewBuilds: true }] });
      if (path === "/api/v2/admin/catalog/build-policy") return json({ id: "policy-1", runtimeVersionId: "webui_d7cb16075b307719ff7cbe53dcf6fe0a", policyVersion: "policy-v1", defaultWebuiVersionId: "webui_d7cb16075b307719ff7cbe53dcf6fe0a" });
      return json({ message: "unexpected catalog request" }, 500);
    });
    await page.goto(`${server.origin}/admin/system?tab=catalog`, { waitUntil: "networkidle" });
    await page.getByRole("heading", { name: "默认构建交互界面（WebUI）", exact: true }).waitFor();
    await page.getByRole("heading", { name: "工作空间套餐与定价", exact: true }).waitFor();
    const layout = await page.evaluate(() => ({
      scrollWidth: document.documentElement.scrollWidth,
      innerWidth: window.innerWidth
    }));
    assert.ok(layout.scrollWidth <= layout.innerWidth, `mobile /admin/system?tab=catalog overflowed: ${layout.scrollWidth} > ${layout.innerWidth}`);
    await context.close();
  } finally {
    await browser.close();
    await server.close();
  }
});
