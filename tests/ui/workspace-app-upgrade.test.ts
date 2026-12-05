import assert from "node:assert/strict";
import test from "node:test";
import {
  listDeployableAgentCandidates,
  readNativeAppUpgradeContext,
  readServeReplacementOperation,
  rollbackWorkspaceApplication,
  updateNativeDefaultApp,
  updateWorkspaceCustomAgent
} from "../../apps/console-ui/src/api/workspace-app-upgrade-api.ts";

const reply = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
const intent = { workspaceId: "ws_native/1042", expectedCurrentDeploymentId: "dep-original", runtimeVersionId: "rv-next", idempotencyKey: "upgrade-original" };
const operation = { owner: "serve", kind: "update_workspace", operationId: "op-upgrade", status: "running", pollAfterSeconds: 1 };

test("native upgrade reads a unique Serve selection, rollback targets and approved RuntimeVersions", async () => {
  const previous = globalThis.fetch;
  const seen: string[] = [];
  globalThis.fetch = (async (input) => {
    const path = String(input); seen.push(path);
    if (path.startsWith("/api/v2/catalog/")) return reply({ items: [{ id: "rv-next", status: "approved" }, { id: "revoked", status: "revoked" }] });
    return reply({
      items: [
        { id: "newer-failed-attempt", workspaceId: intent.workspaceId, status: "failed" },
        { id: "dep-prev", workspaceId: intent.workspaceId, status: "superseded", runtimeVersionId: "rv-old" }
      ],
      nextCursor: "next",
      currentDeployment: { id: "dep-original", workspaceId: intent.workspaceId, status: "active", previousDeploymentId: "dep-prev" }
    });
  }) as typeof fetch;
  try {
    const result = await readNativeAppUpgradeContext(intent.workspaceId);
    assert.equal(result.currentDeploymentId, "dep-original");
    assert.deepEqual(result.releases.map((release) => release.id), ["rv-next"]);
    assert.deepEqual(result.rollbackTargets.map((item) => item.id), ["dep-prev"]);
    assert.ok(seen.some((path) => path.includes("ws_native%2F1042/deployments")));
    assert.ok(seen.every((path) => path.startsWith("/api/v2/")));
    assert.equal(seen.filter((path) => path.includes("/deployments")).length, 1);
    assert.ok(seen.every((path) => !path.includes("cursor=")));
  } finally { globalThis.fetch = previous; }
});

test("native upgrade replays the exact typed command and key after a lost response", async () => {
  const previous = globalThis.fetch;
  const requests: RequestInit[] = [];
  globalThis.fetch = (async (input, init) => {
    assert.equal(String(input), "/api/v2/workspaces/ws_native%2F1042/update");
    requests.push(init!);
    if (requests.length === 1) throw new TypeError("response lost");
    return reply(operation, 202);
  }) as typeof fetch;
  try {
    await assert.rejects(updateNativeDefaultApp(intent, "csrf"), /response lost/);
    assert.equal((await updateNativeDefaultApp(intent, "csrf")).operationId, operation.operationId);
    for (const request of requests) {
      assert.equal(request.method, "POST");
      assert.equal((request.headers as Record<string, string>)["Idempotency-Key"], intent.idempotencyKey);
      assert.equal((request.headers as Record<string, string>)["X-CSRF-Token"], "csrf");
      assert.deepEqual(JSON.parse(String(request.body)), { applicationSelection: { kind: "opl_app", runtimeVersionId: "rv-next" }, expectedCurrentDeploymentId: "dep-original" });
    }
  } finally { globalThis.fetch = previous; }
});

test("custom agent switch and rollback preserve typed Serve payloads and read Serve operations", async () => {
  const previous = globalThis.fetch;
  const calls: Array<{ url: string; method: string; body?: unknown }> = [];
  globalThis.fetch = (async (input, init) => {
    const url = String(input);
    const method = init?.method || "GET";
    calls.push({ url, method, ...(init?.body ? { body: JSON.parse(String(init.body)) } : {}) });
    if (url.startsWith("/api/v2/packages")) return reply({ items: [{ id: "pkg-research", name: "科研智能体" }] });
    if (url.startsWith("/api/v2/capability-versions")) return reply({ items: [{ id: "capv-1", packageId: "pkg-research", versionLabel: "1.2.0", status: "ready", provenance: "build" }] });
    if (url.endsWith("/update")) return reply({ owner: "serve", kind: "update_workspace", operationId: "op-agent", status: "succeeded" }, 202);
    if (url.endsWith("/rollback")) return reply({ owner: "serve", kind: "rollback_workspace", operationId: "op-rollback", status: "running", pollAfterSeconds: 2 }, 202);
    if (url === "/api/v2/operations/serve/op-rollback") return reply({ owner: "serve", kind: "rollback_workspace", operationId: "op-rollback", status: "succeeded" }, 200);
    return reply({ error: "unexpected" }, 500);
  }) as typeof fetch;
  try {
    const candidates = await listDeployableAgentCandidates();
    assert.deepEqual(candidates, [{ id: "capv-1", packageId: "pkg-research", packageName: "科研智能体", versionLabel: "1.2.0", provenance: "build" }]);

    const agentOp = await updateWorkspaceCustomAgent({
      workspaceId: "ws_native/1042",
      expectedCurrentDeploymentId: "dep-original",
      capabilityVersionId: "capv-1",
      idempotencyKey: "agent-switch-1"
    }, "csrf");
    assert.equal(agentOp.operationId, "op-agent");

    const rollbackOp = await rollbackWorkspaceApplication({
      workspaceId: "ws_native/1042",
      expectedCurrentDeploymentId: "dep-agent",
      targetDeploymentId: "dep-original",
      idempotencyKey: "rollback-1"
    }, "csrf");
    assert.equal(rollbackOp.operationId, "op-rollback");
    assert.equal(rollbackOp.pollAfterSeconds, 2);

    const polled = await readServeReplacementOperation("op-rollback");
    assert.equal(polled.status, "succeeded");

    assert.deepEqual(calls.find((c) => c.url.endsWith("/update"))?.body, {
      applicationSelection: { kind: "agent", capabilityVersionId: "capv-1" },
      expectedCurrentDeploymentId: "dep-original"
    });
    assert.deepEqual(calls.find((c) => c.url.endsWith("/rollback"))?.body, {
      targetDeploymentId: "dep-original",
      expectedCurrentDeploymentId: "dep-agent"
    });
  } finally { globalThis.fetch = previous; }
});

test("native upgrade refuses ambiguous/current foreign deployments and malformed owner operations", async () => {
  const previous = globalThis.fetch;
  try {
    for (const page of [
      { items: [] },
      { items: [{ id: "historical-active", workspaceId: intent.workspaceId, status: "active" }] },
      { items: [], currentDeployment: { id: "dep-a", workspaceId: "foreign", status: "active" } },
      { items: [], currentDeployment: { id: "", workspaceId: intent.workspaceId, status: "active" } },
      { items: [], currentDeployment: { id: "dep-a", workspaceId: intent.workspaceId, status: "queued" } }
    ]) {
      globalThis.fetch = (async (input) => reply(String(input).includes("catalog") ? { items: [] } : page)) as typeof fetch;
      await assert.rejects(readNativeAppUpgradeContext(intent.workspaceId));
    }
    for (const value of [{ ...operation, owner: "workspace" }, { ...operation, pollAfterSeconds: 0 }, { ...operation, status: "unknown" }]) {
      globalThis.fetch = (async () => reply(value, 202)) as typeof fetch;
      await assert.rejects(updateNativeDefaultApp(intent, "csrf"));
    }
    globalThis.fetch = (async () => reply({ error: "current_deployment_conflict" }, 409)) as typeof fetch;
    await assert.rejects(updateNativeDefaultApp(intent, "csrf"), /current_deployment_conflict/);
  } finally { globalThis.fetch = previous; }
});
