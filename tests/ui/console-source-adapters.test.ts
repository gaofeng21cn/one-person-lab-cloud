import assert from "node:assert/strict";
import test from "node:test";

import * as readApi from "../../apps/console-ui/src/api/console-read-api.ts";
import { decodeSource } from "../../apps/console-ui/src/api/dtos.ts";
import type { WorkspaceOwnerOperationDTO, WorkspaceOwnerDeletionDTO } from "../../apps/console-ui/src/api/dtos.ts";
import { friendlyError, unavailableSource } from "../../apps/console-ui/src/app/use-console-controller.ts";
import * as workspaceApi from "../../apps/console-ui/src/api/workspaces-api.ts";

test("unavailable source adapters preserve the authoritative reason code", () => {
  const source = decodeSource({
    source: "sub2api",
    status: "unavailable",
    available: false,
    fetchedAt: "2026-08-02T00:00:00Z",
    sourceUpdatedAt: "2026-08-01T23:59:59Z",
    reasonCode: "sub2api_unavailable"
  });

  assert.deepEqual(source, {
    source: "sub2api",
    status: "unavailable",
    available: false,
    fetchedAt: "2026-08-02T00:00:00Z",
    sourceUpdatedAt: "2026-08-01T23:59:59Z",
    reasonCode: "sub2api_unavailable"
  });
});

test("unavailable source adapters reject a missing reason code", () => {
  assert.throws(() => decodeSource({
    source: "sub2api",
    status: "unavailable",
    available: false,
    fetchedAt: "2026-08-02T00:00:00Z"
  }), /invalid_source_envelope/);
});

test("source adapters reject contradictory availability states", () => {
  assert.throws(() => decodeSource({
    source: "sub2api",
    status: "available",
    available: false,
    fetchedAt: "2026-08-02T00:00:00Z",
    reasonCode: "sub2api_unavailable"
  }), /invalid_source_envelope/);
  assert.throws(() => decodeSource({
    source: "sub2api",
    status: "unavailable",
    available: true,
    fetchedAt: "2026-08-02T00:00:00Z",
    reasonCode: "sub2api_unavailable"
  }), /invalid_source_envelope/);
});

test("unavailable source adapters reject data disguised as an unavailable source", () => {
  assert.throws(() => decodeSource({
    source: "sub2api",
    status: "unavailable",
    available: false,
    fetchedAt: "2026-08-02T00:00:00Z",
    reasonCode: "sub2api_unavailable",
    data: { total: 0, items: [] }
  }), /invalid_source_envelope/);
});

test("source adapters require non-empty source and fetchedAt fields", () => {
  for (const input of [
    { source: "", status: "empty", available: true, fetchedAt: "2026-08-02T00:00:00Z", data: [] },
    { source: "sub2api", status: "empty", available: true, fetchedAt: "", data: [] }
  ]) {
    assert.throws(() => decodeSource(input), /invalid_source_envelope/);
  }
});

test("local unavailable fallbacks keep a stable reason code and a real fetch timestamp", () => {
  const fallback = unavailableSource("Control Plane + Ledger");
  assert.equal(fallback.status, "unavailable");
  assert.equal(fallback.reasonCode, "control_plane_ledger_unavailable");
  assert.ok(fallback.fetchedAt);
  assert.ok(Number.isFinite(Date.parse(fallback.fetchedAt)));
});

test("operator accounts distinguish a local read deadline from cancellation, including while reading the body", async (t) => {
  const request = new AbortController();
  const timeout = new DOMException("response body deadline", "TimeoutError");
  t.mock.method(globalThis, "fetch", async () => ({
    ok: true,
    async json() {
      request.abort(timeout);
      throw new DOMException("body stopped", "AbortError");
    }
  } as Response));

  await assert.rejects(readApi.getOperatorAccountsPage(1, 20, request.signal), (error) => {
    assert.equal(error, timeout);
    assert.equal(unavailableSource("tenant+sub2api", error).reasonCode, "request_timeout");
    assert.match(friendlyError(error), /超时/);
    return true;
  });
  const cancelled = new DOMException("navigation", "AbortError");
  assert.equal(unavailableSource("tenant+sub2api", cancelled).reasonCode, "request_cancelled");
  assert.match(friendlyError(cancelled), /已取消/);
});

test("monthly balance failures use the specific customer-facing balance message", () => {
  assert.equal(friendlyError("monthly_balance_insufficient"), "可用余额不足");
});

test("Console read adapters normalize an unavailable envelope with a stable reason code", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async () => new Response(JSON.stringify({
    source: "control-plane+fabric+ledger",
    status: "unavailable",
    available: false,
    fetchedAt: "2026-08-02T00:00:00Z"
  }), { status: 502, headers: { "content-type": "application/json" } })) as typeof fetch;

  try {
    assert.deepEqual(await readApi.getAnnouncements(), {
      source: "control-plane+fabric+ledger",
      status: "unavailable",
      available: false,
      fetchedAt: "2026-08-02T00:00:00Z",
      reasonCode: "control_plane_fabric_ledger_unavailable"
    });
  } finally {
    globalThis.fetch = originalFetch;
  }
});

// The personal financial history of a retired account has no owner that serves
// it any more. The Console refuses the read by name instead of asking a route
// that no longer exists, and never answers with an empty bill list.
test("the personal financial history refuses by name and never reaches the network", async () => {
  const originalFetch = globalThis.fetch;
  const calls: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    calls.push(String(input));
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  try {
    assert.throws(() => readApi.getBillingReceipts(), /historical_billing_not_served/);
    assert.throws(() => readApi.getWorkspaceSettlementTrend(), /historical_billing_not_served/);
    assert.throws(() => readApi.getBillingReceipt("receipt-1"), /historical_billing_not_served/);
    assert.deepEqual(calls, []);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("per-Key usage list and summary send the same canonical period", async () => {
  const requested: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request) => {
    const path = String(input);
    requested.push(path);
    if (path.includes("/usage-summary")) {
      return new Response(JSON.stringify({
        totalRequests: "7",
        totalInputTokens: "70",
        totalOutputTokens: "14",
        totalTokens: "84",
        totalActualCostUSDMicros: "125001"
      }), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response(JSON.stringify({
      items: [], total: "0", page: 1, pageSize: 20, pages: 1
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  try {
    await readApi.getGatewayKeyUsage("key / 1", 1, 20, "today");
    await readApi.getGatewayKeyUsageSummary("key / 1", "today");
    assert.deepEqual(requested, [
      "/api/v2/gateway/keys/key%20%2F%201/usage?page=1&pageSize=20&period=today",
      "/api/v2/gateway/keys/key%20%2F%201/usage-summary?period=today"
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("the customer Workspace list reads the owner's own list and pages it", async () => {
  const requested: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request) => {
    const path = String(input);
    requested.push(path);
    const first = !path.includes("cursor=");
    return new Response(JSON.stringify({
      items: [{ id: "ws-alpha", name: "Alpha", computePlanId: "compute-1", storagePlanId: "storage-1", deliveryModel: "agent_saas", status: "active", resourceReadiness: "ready", applicationAvailability: "available", createdAt: "2026-07-01T00:00:00Z", updatedAt: "2026-07-01T00:00:00Z", version: "1" }],
      ...(first ? { nextCursor: "cursor-next" } : {})
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  try {
    const list = await workspaceApi.readCustomerWorkspaceOwnerList(1, 20);
    assert.equal(list.available, true);
    assert.equal(list.data.items[0]?.id, "ws-alpha");
    assert.deepEqual(requested, [
      "/api/v2/workspaces?limit=100",
      "/api/v2/workspaces?limit=100&cursor=cursor-next"
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("Key reauthentication follows typed error codes without interpreting messages", () => {
  for (const payload of [{ code: "REAUTHENTICATION_REQUIRED" }, { error: "reauthentication_required" }]) {
    assert.equal(readApi.gatewayKeyReadFailure(Object.assign(new Error("opaque"), { payload })).reasonCode, "REAUTHENTICATION_REQUIRED");
  }
  for (const error of [new Error("REAUTHENTICATION_REQUIRED"), Object.assign(new Error("reauthentication_required"), { payload: { code: "UNAUTHENTICATED" } })]) {
    const result = readApi.gatewayKeyReadFailure(error);
    assert.equal(result.reasonCode, "gateway_key_read_unavailable");
    assert.equal(result.source, "gateway");
    assert.equal(result.available, false);
  }
});

test("Workspace owner deletion facts project onto the Console progress model without invented fields", () => {
  const operation = {
    operationId: "op-delete-1", owner: "workspace", kind: "delete_workspace", resourceId: "ws-1",
    status: "succeeded" as const, stage: "succeeded", requestId: "request-1",
    createdAt: "2026-10-01T00:00:00Z", updatedAt: "2026-10-01T00:00:05Z"
  } satisfies WorkspaceOwnerOperationDTO;
  const deletion = {
    workspaceId: "ws-1", operationId: "op-delete-1",
    resourceDeletionStatus: "confirmed" as const, dataDeletionStatus: "confirmed" as const,
    refundOperationId: "refund-1", refundStatus: "confirmed" as const,
    updatedAt: "2026-10-01T00:00:05Z"
  } satisfies WorkspaceOwnerDeletionDTO;

  const completed = workspaceApi.projectWorkspaceOwnerDeletion(deletion, operation);
  assert.equal(completed.status, "deleted");
  assert.equal(completed.pageState, "completed");
  assert.equal(completed.phase, "succeeded");
  assert.equal(completed.pollAfterSeconds, undefined);
  assert.equal(completed.refundStatus, "succeeded");
  assert.equal(completed.refundOperationId, "refund-1");
  assert.equal("stage" in completed, false);
  assert.equal("lastReadbackAt" in completed, false);
  assert.equal("nextRetryAt" in completed, false);

  const blocked = workspaceApi.projectWorkspaceOwnerDeletion(
    { ...deletion, resourceDeletionStatus: "rejected", dataDeletionStatus: "rejected", refundStatus: "not_applicable", refundOperationId: undefined },
    { ...operation, status: "needs_attention", stage: "storage_deletion", pollAfterSeconds: 5 }
  );
  assert.equal(blocked.status, "manual_review");
  assert.equal(blocked.pageState, "blocked");
  assert.equal(blocked.refundStatus, "not_due");

  const retrying = workspaceApi.projectWorkspaceOwnerDeletion(
    { ...deletion, resourceDeletionStatus: "unknown", dataDeletionStatus: "unknown", refundStatus: "requested", refundOperationId: undefined },
    { ...operation, status: "awaiting_confirmation", stage: "refund", pollAfterSeconds: 30 }
  );
  assert.equal(retrying.status, "manual_review");
  assert.equal(retrying.pageState, "blocked");
  assert.equal(retrying.refundStatus, "pending");
  assert.equal(retrying.pollAfterSeconds, 30);

  const unknownRefund = workspaceApi.projectWorkspaceOwnerDeletion(
    { ...deletion, refundStatus: "unknown", refundOperationId: undefined },
    { ...operation, status: "succeeded", stage: "succeeded" }
  );
  assert.equal(unknownRefund.status, "deleted");
  assert.equal(unknownRefund.pageState, "blocked");
  assert.equal(unknownRefund.refundStatus, "manual_review");

  const cancelled = workspaceApi.projectWorkspaceOwnerDeletion(
    deletion,
    { ...operation, status: "cancelled", stage: "refund" }
  );
  assert.equal(cancelled.status, "manual_review");
  assert.equal(cancelled.pageState, "blocked");

  assert.throws(() => workspaceApi.projectWorkspaceOwnerDeletion(
    deletion, { ...operation, resourceId: "ws-other" }
  ), /invalid_workspace_deletion_response/);
  assert.throws(() => workspaceApi.projectWorkspaceOwnerDeletion(
    deletion, { ...operation, status: "running" }
  ), /invalid_workspace_operation_readback/);
});
