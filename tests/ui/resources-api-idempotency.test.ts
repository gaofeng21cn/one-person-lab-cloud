import assert from "node:assert/strict";
import { afterEach, test } from "node:test";

import * as workspaceApi from "../../apps/console-ui/src/api/workspaces-api.ts";
import { revealWorkspaceApplicationCredentials } from "../../apps/console-ui/src/api/workspace-application-credentials-api.ts";
import { renewWorkspace } from "../../apps/console-ui/src/api/workspace-renewal-api.ts";

const originalFetch = globalThis.fetch;

afterEach(() => { globalThis.fetch = originalFetch; });

function response(payload: unknown, status = 200) {
  return new Response(JSON.stringify(payload), { status, headers: { "content-type": "application/json" } });
}

// The owner's own operation. The Console publishes what the owner published and
// never derives a launch fact of its own.
function ownerOperation(overrides: Record<string, unknown> = {}) {
  return {
    operationId: "operation-alpha",
    owner: "workspace",
    kind: "create_workspace",
    resourceId: "workspace-alpha",
    status: "accepted",
    stage: "accepted",
    requestId: "request-alpha",
    createdAt: "2026-11-29T00:00:00Z",
    updatedAt: "2026-11-29T00:00:00Z",
    ...overrides
  };
}

// The owner's own quote. The Catalog prices it and the owner freezes exactly
// the selection the caller sent.
function ownerQuote(overrides: Record<string, unknown> = {}) {
  return {
    id: "quote-alpha",
    purpose: "deploy",
    computePlanId: "compute-1",
    storagePlanId: "storage-1",
    modelSelections: [],
    periodMonths: 1,
    periodStart: "2026-11-29T00:00:00Z",
    periodEnd: "2026-12-29T00:00:00Z",
    pricePolicyVersionId: "policy-today",
    refundPolicyVersionId: "refund-today",
    retentionPolicyVersionId: "retention-today",
    refundTerms: "退款条款",
    retentionTerms: "保留条款",
    lineItems: [{ kind: "product", description: "月度套餐", quantity: 1, amountUSDMicros: "52580000" }],
    totalUSDMicros: "52580000",
    status: "offered",
    expiresAt: "2099-01-01T00:00:00Z",
    createdAt: "2026-11-29T00:00:00Z",
    runtimeReadbackRequirement: "required",
    runtimeVersionId: "runtime-1",
    ...overrides
  };
}

test("the native launch command sends one durable request with the caller's idempotency key", async () => {
  const requests: Array<{ url: string; init?: RequestInit }> = [];
  globalThis.fetch = async (input, init) => {
    requests.push({ url: String(input), init });
    return response(ownerOperation(), 202);
  };

  const input = { name: "Alpha", quoteId: "quote-alpha", renewalMode: "manual" as const };
  await workspaceApi.createAgentWorkspace(input, "csrf-alpha", "launch-once");
  await workspaceApi.createAgentWorkspace(input, "csrf-alpha", "launch-once");

  assert.deepEqual(requests.map(({ url }) => url), ["/api/v2/workspaces", "/api/v2/workspaces"]);
  assert.deepEqual(requests.map(({ init }) => new Headers(init?.headers).get("Idempotency-Key")), ["launch-once", "launch-once"]);
  assert.deepEqual(requests.map(({ init }) => JSON.parse(String(init?.body))), [input, input]);
  assert.deepEqual(requests.map(({ init }) => new Headers(init?.headers).get("X-CSRF-Token")), ["csrf-alpha", "csrf-alpha"]);
});

test("the native launch command alone uses a sixty second client deadline", async () => {
  const deadlines: number[] = [];
  const originalTimeout = AbortSignal.timeout;
  AbortSignal.timeout = ((milliseconds: number) => {
    deadlines.push(milliseconds);
    return originalTimeout(milliseconds);
  }) as typeof AbortSignal.timeout;
  try {
    globalThis.fetch = async () => response(ownerOperation(), 202);
    await workspaceApi.createAgentWorkspace({ name: "Alpha", quoteId: "quote-alpha", renewalMode: "manual" }, "csrf-alpha", "launch-once");
  } finally {
    AbortSignal.timeout = originalTimeout;
  }
  assert.deepEqual(deadlines, [60_000]);
});

test("the native operation read addresses the owner's own operation route", async () => {
  let url = "";
  globalThis.fetch = async (input) => {
    url = String(input);
    return response(ownerOperation({ status: "succeeded", stage: "completed" }));
  };

  const operation = await workspaceApi.getWorkspaceOwnerOperation("operation-alpha");
  assert.equal(url, "/api/v2/operations/workspace/operation-alpha");
  assert.equal(operation.status, "succeeded");
  assert.equal(operation.owner, "workspace");
  assert.equal(operation.resourceId, "workspace-alpha");
});

test("the native quote command carries the caller's idempotency key and the quote read names the owner's quote", async () => {
  const requests: Array<{ url: string; init?: RequestInit }> = [];
  globalThis.fetch = async (input, init) => {
    requests.push({ url: String(input), init });
    return response(ownerQuote(), 201);
  };

  const input = {
    purpose: "deploy" as const,
    applicationSelection: { kind: "opl_app" as const, runtimeVersionId: "runtime-1" },
    computePlanId: "compute-1",
    storagePlanId: "storage-1",
    modelSelections: [],
    periodMonths: 1
  };
  const quote = await workspaceApi.createWorkspaceQuote(input, "csrf-alpha", "quote-once");
  assert.deepEqual(requests.map(({ url }) => url), ["/api/v2/quotes"]);
  assert.equal(new Headers(requests[0]?.init?.headers).get("Idempotency-Key"), "quote-once");
  assert.equal(quote.id, "quote-alpha");

  globalThis.fetch = async (input) => {
    requests.push({ url: String(input) });
    return response(ownerQuote());
  };
  await workspaceApi.getWorkspaceQuote("quote-alpha");
  assert.equal(requests.at(-1)?.url, "/api/v2/quotes/quote-alpha");
});

test("the native credential reveal and the native renewal address their own owner routes", async () => {
  const requests: Array<{ url: string; init?: RequestInit }> = [];
  globalThis.fetch = async (input, init) => {
    requests.push({ url: String(input), init });
    if (String(input).includes("/renew")) {
      return response({
        operationId: "renew-operation",
        owner: "workspace",
        kind: "renew_workspace",
        resourceId: "workspace-alpha",
        status: "accepted",
        stage: "accepted"
      }, 202);
    }
    return response({
      workspaceId: "workspace-alpha",
      runtimeInstanceId: "runtime-alpha",
      username: "owner",
      password: "secret"
    });
  };

  const credentials = await revealWorkspaceApplicationCredentials("workspace-alpha", "csrf-alpha");
  const renewal = await renewWorkspace("workspace-alpha", "quote-alpha", "csrf-alpha", "renew-once");

  assert.deepEqual(requests.map(({ url }) => url), [
    "/api/v2/workspaces/workspace-alpha/application-credentials/reveal",
    "/api/v2/workspaces/workspace-alpha/renew"
  ]);
  assert.equal(credentials.workspaceId, "workspace-alpha");
  assert.equal(renewal.operationId, "renew-operation");
  assert.deepEqual(JSON.parse(String(requests[1]?.init?.body)), { quoteId: "quote-alpha" });
  assert.equal(new Headers(requests[1]?.init?.headers).get("Idempotency-Key"), "renew-once");
});
