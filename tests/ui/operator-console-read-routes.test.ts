import * as operatorApi from "../../apps/console-ui/src/api/console-read-api.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { afterEach, test } from "node:test";

import {
  getOperatorAccounts,
  getOperatorAccountsPage,
  getOperatorAnnouncements,
  getOperatorOverview,
  getOperatorWorkspace,
  getOperatorWorkspaces,
  getOperatorReconciliation,
  getOperatorHealth,
  getOperatorRuntimeObservations,
  getWalletAdjustment,
  getWorkspaceLaunchRecovery,
  operatorReadRoute
} from "../../apps/console-ui/src/api/console-read-api.ts";
import {
  authorizationFailureState,
  isAuthorizationFailure
} from "../../apps/console-ui/src/app/authorization-error.ts";
import { cloudIdentity } from "../../apps/console-ui/src/app/console-identity.ts";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

function stubSourceEnvelope() {
  const requests: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    requests.push(String(input));
    return new Response(JSON.stringify({
      source: "control-plane",
      status: "empty",
      available: true,
      fetchedAt: "2026-10-20T00:00:00Z",
      data: {}
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  return requests;
}

// #986: the operator console authenticates with CloudIdentity, so every operator
// read it renders must reach the BFF route that authorizes that same session.
// These are the exact callers the admin pages use; a future edit that sends one
// back to /api/operator/* fails here instead of only on an installed product.
test("operator console reads resolve to the Cloud BFF under CloudIdentity", async () => {
  assert.equal(cloudIdentity, false, "the Node lane has no baked cloud identity");
  assert.equal(operatorReadRoute(true), "/api/v2/operator");
  assert.equal(operatorReadRoute(false), "/api/operator");

  const requests = stubSourceEnvelope();
  await getOperatorAccounts(true);
  await getOperatorOverview(undefined, true);
  await getOperatorAccountsPage(2, 20, undefined, true);
  await getOperatorAccountsPage(1, 20, undefined, true, "alice");
  await getOperatorWorkspaces(1, 20, undefined, true);
  await getOperatorWorkspace("ws/1", undefined, true);
  await getOperatorAnnouncements(1, 20, undefined, true);

  assert.deepEqual(requests, [
    "/api/v2/operator/accounts",
    "/api/v2/operator/overview",
    "/api/v2/operator/accounts?page=2&pageSize=20",
    "/api/v2/operator/accounts?page=1&pageSize=20&search=alice",
    "/api/v2/operator/workspaces?page=1&pageSize=20",
    "/api/v2/operator/workspaces/ws%2F1",
    "/api/v2/operator/announcements?page=1&pageSize=20",
  ]);
});

test("a retained build keeps the Control Plane operator reads", async () => {
  const requests = stubSourceEnvelope();
  await getOperatorOverview(undefined, false);
  await getOperatorAccounts(false);
  await getOperatorAnnouncements(1, 20, undefined, false);
  assert.deepEqual(requests, [
    "/api/operator/overview",
    "/api/operator/accounts",
    "/api/operator/announcements?page=1&pageSize=20",
  ]);
});

// #996: the last two operator reads must select the BFF route in a Cloud build.
// The file may still contain hardcoded POST/PUT operator commands (writes are
// out of scope), but no read may hardcode /api/operator/. This scans the exact
// two read functions so a future edit cannot quietly restore the retained path.
test("console-read-api.ts keeps no hardcoded operator read path", () => {
  const source = readFileSync(new URL("../../apps/console-ui/src/api/console-read-api.ts", import.meta.url), "utf8");
  // Every live legacy/control-plane operator GET selects the identity route at build time.
  for (const name of [
    "getOperatorAccounts",
    "getOperatorOverview",
    "getOperatorAccountsPage",
    "getOperatorWorkspaces",
    "getOperatorWorkspace",
    "getOperatorAnnouncements",
    "getOperatorReconciliation",
    "getOperatorHealth",
    "getOperatorRuntimeObservations",
    "getWorkspaceLaunchRecovery",
  ]) {
    const start = source.indexOf(`export function ${name}`);
    assert.notEqual(start, -1, `${name} must exist`);
    const end = source.indexOf("\nexport ", start + 1);
    const body = source.slice(start, end === -1 ? undefined : end);
    assert.doesNotMatch(body, /`\/api\/operator\//, `${name} must not hardcode a retained operator read`);
    assert.match(body, /operatorReadRoute\(cloud\)/, `${name} must select the build-time operator route`);
  }
  const walletReadStart = source.indexOf("export function getWalletAdjustment");
  assert.notEqual(walletReadStart, -1, "getWalletAdjustment must exist");
  const walletReadEnd = source.indexOf("\nexport ", walletReadStart + 1);
  const walletReadBody = source.slice(walletReadStart, walletReadEnd === -1 ? undefined : walletReadEnd);
  assert.doesNotMatch(walletReadBody, /`\/api\/operator\//, "getWalletAdjustment must not hardcode a retained operator read");
  assert.match(walletReadBody, /\/api\/v2\/operations\/gateway\//, "getWalletAdjustment must read Gateway operations in Cloud mode");
  assert.match(walletReadBody, /operatorReadRoute\(false\)/, "getWalletAdjustment must preserve operatorReadRoute(false) for legacy mode");
});

// A refused read is an authorization decision. It must reach the controllers as
// 401/403 with no synthesized source envelope, otherwise a missing operator
// privilege renders as a dead Control Plane instead of a forbidden action.
test("operator authorization failures are not flattened into an unavailable source", async () => {
  for (const [status, message] of [[401, "登录已失效，请重新登录"], [403, "没有权限访问运营数据"]] as const) {
    globalThis.fetch = (async () => new Response(JSON.stringify({
      code: status === 401 ? "UNAUTHENTICATED" : "FORBIDDEN",
      message: "operator privilege required"
    }), { status, headers: { "content-type": "application/json" } })) as typeof fetch;

    const error = await getOperatorOverview(undefined, true).then(() => null, (cause: unknown) => cause);
    assert.ok(error, `status ${status} must reject`);
    assert.equal(isAuthorizationFailure(error), true);
    assert.deepEqual(authorizationFailureState(error), { value: null, loading: false, error: message });
    assert.equal((error as { status?: number }).status, status);
    assert.equal((error as { payload?: unknown }).payload !== undefined, true, "the BFF error body is preserved");
  }
});

test("remaining operator GET callers use the same CloudIdentity BFF", async () => {
 const requests: string[] = [];
 globalThis.fetch = (async (input: RequestInfo | URL) => {
  const path = String(input); requests.push(path);
  const body = path.endsWith("/recovery") ? { operationId: "op-1", launchVersion: 1, status: "pending", stage: "accepted", allowedActions: [] } : { status: "available", available: true, source: "control-plane", fetchedAt: "2026-10-21T00:00:00Z", data: {} };
  return new Response(JSON.stringify(body), {status: 200});
 }) as typeof fetch;
 await getOperatorHealth(undefined, true);
 await getOperatorRuntimeObservations(undefined, true);
 // The reconciliation list and the workspace launch recovery were the retired
 // Control Plane's own rows. The cloud build refuses them before any request
 // instead of asking a route that no longer exists. The wallet adjustment
 // receipt is not among them: that operation belongs to the Gateway owner now,
 // and the cloud build reads the owner's own operation route.
 await assert.rejects(async () => getOperatorReconciliation(1, 20, undefined, true), /operator_reconciliation_not_served/);
 await assert.rejects(async () => getWorkspaceLaunchRecovery("op-1", undefined, true), /workspace_launch_recovery_not_served/);
 assert.deepEqual(requests, [
  "/api/v2/operator/health", "/api/v2/operator/runtime-observations",
 ]);
 // A retained build keeps the Control Plane reads it authenticated against.
 await getOperatorReconciliation(1, 20, undefined, false);
 await getWorkspaceLaunchRecovery("op-1", undefined, false);
 await getWalletAdjustment("op/1", undefined, false);
 assert.deepEqual(requests.slice(2), [
  "/api/operator/reconciliation?page=1&pageSize=20", "/api/operator/workspace-launches/op-1/recovery",
  "/api/operator/wallet-adjustments/op%2F1",
 ]);
});

const operatorCommands: Array<[string, string, (cloud: boolean) => Promise<unknown>]> = [
  ["wallet recovery", "/wallet-adjustments/op/recover", cloud => operatorApi.recoverWalletAdjustment("op", {} as never, "csrf", "key", cloud)],
  ["disable account", "/accounts/acct/disable", cloud => operatorApi.disableOperatorAccount("acct", "reason", "csrf", "key", cloud)],
  ["billing review", "/billing-reviews/workspace/ws/resolve", cloud => operatorApi.resolveBillingReview("workspace", "ws", {} as never, "csrf", "key", cloud)],
  ["launch recovery", "/workspace-launches/op/recover", cloud => operatorApi.recoverWorkspaceLaunch("op", {} as never, "csrf", "key", cloud)],
];

// The announcement owner publishes one announcement per command and keeps no
// draft state, so the cloud build reaches the owner's own publish and
// withdraw commands. The owner has no update command and no command that
// publishes an announcement it already holds, so those fail closed by name.
test("announcement commands reach the announcement owner's own routes", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      id: "announcement-a", title: "t", body: "b", status: "published",
      createdAt: "2026-11-29T00:00:00Z", updatedAt: "2026-11-29T00:00:00Z", read: false
    }), { status: 201, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await operatorApi.createOperatorAnnouncement({ title: "t", body: "b" }, "csrf", "key", true);
  await operatorApi.withdrawOperatorAnnouncement("announcement-a", "csrf", "key", true);
  assert.deepEqual(calls, [
    "/api/v2/admin/announcements",
    "/api/v2/admin/announcements/announcement-a/withdraw"
  ]);

  calls.length = 0;
  await assert.rejects(
    async () => operatorApi.updateOperatorAnnouncement("announcement-a", { title: "t", body: "b" }, "csrf", "key", true),
    /announcement_update_unavailable/
  );
  await assert.rejects(
    async () => operatorApi.publishOperatorAnnouncement("announcement-a", { startsAt: "2026-11-29T00:00:00Z" }, "csrf", "key", true),
    /announcement_publish_unavailable/
  );
  assert.deepEqual(calls, []);
});

test("the retained Console keeps the Control Plane announcement commands", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      id: "announcement-a", title: "t", body: "b", status: "draft",
      createdAt: "2026-11-29T00:00:00Z", updatedAt: "2026-11-29T00:00:00Z", read: false
    }), { status: 201, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await operatorApi.createOperatorAnnouncement({ title: "t", body: "b" }, "csrf", "key", false);
  await operatorApi.updateOperatorAnnouncement("announcement-a", { title: "t", body: "b" }, "csrf", "key", false);
  await operatorApi.publishOperatorAnnouncement("announcement-a", { startsAt: "2026-11-29T00:00:00Z" }, "csrf", "key", false);
  await operatorApi.withdrawOperatorAnnouncement("announcement-a", "csrf", "key", false);
  assert.deepEqual(calls, [
    "/api/operator/announcements",
    "/api/operator/announcements/announcement-a",
    "/api/operator/announcements/announcement-a/publish",
    "/api/operator/announcements/announcement-a/withdraw"
  ]);
});

// The administrator's balance change is the Gateway owner's own money command
// and it is addressed to a Tenant, because a Tenant's wallet is the fact it
// changes. The owner's own record of the change is read back from the same
// owner's wallet operation list.
test("the administrator's balance change reaches the Gateway owner's tenant-scoped command", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      operationId: "wallet-op-1", owner: "gateway", kind: "wallet_adjustment",
      resourceId: "tenant-alpha", status: "succeeded", stage: "succeeded",
      requestId: "req-1", createdAt: "2026-11-29T00:00:00Z", updatedAt: "2026-11-29T00:00:00Z"
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  const operation = await operatorApi.createAdminWalletAdjustment(
    "tenant-alpha",
    { kind: "recharge", amountUSDMicros: "2500000", reason: "support correction" },
    "csrf",
    "key",
    true
  );
  assert.equal(operation.resourceId, "tenant-alpha");
  assert.deepEqual(calls, ["/api/v2/admin/tenants/tenant-alpha/wallet-adjustments"]);

  calls.length = 0;
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      items: [{
        id: "wallet-op-1", kind: "recharge", amountUSDMicros: "2500000", status: "confirmed",
        createdAt: "2026-11-29T00:00:00Z", updatedAt: "2026-11-29T00:00:00Z"
      }]
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  const records = await operatorApi.getAdminWalletAdjustments("tenant-alpha", "", undefined, true);
  assert.equal(records.available, true);
  assert.equal(records.available && records.data.items[0].id, "wallet-op-1");
  assert.deepEqual(calls, ["/api/v2/admin/recharge-records?tenantId=tenant-alpha"]);

  calls.length = 0;
  await assert.rejects(
    async () => operatorApi.createAdminWalletAdjustment(
      "tenant-alpha",
      { kind: "recharge", amountUSDMicros: "2500000", reason: "support correction" },
      "csrf",
      "key",
      false
    ),
    /wallet_adjustment_cloud_only/
  );
  await assert.rejects(
    async () => operatorApi.getAdminWalletAdjustments("tenant-alpha", "", undefined, false),
    /wallet_adjustment_cloud_only/
  );
  assert.deepEqual(calls, []);
});

// A balance change the owner answers for another Tenant is not this command's
// answer, so the Console refuses it instead of showing it as this Tenant's
// balance change.
test("a balance change whose Operation names another Tenant is refused", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      operationId: "wallet-op-1", owner: "gateway", kind: "wallet_adjustment",
      resourceId: "tenant-beta", status: "succeeded", stage: "succeeded",
      requestId: "req-1", createdAt: "2026-11-29T00:00:00Z", updatedAt: "2026-11-29T00:00:00Z"
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await assert.rejects(
    async () => operatorApi.createAdminWalletAdjustment(
      "tenant-alpha",
      { kind: "recharge", amountUSDMicros: "2500000", reason: "support correction" },
      "csrf",
      "key",
      true
    ),
    /invalid_admin_wallet_adjustment_operation/
  );
  assert.deepEqual(calls, ["/api/v2/admin/tenants/tenant-alpha/wallet-adjustments"]);
});

// The owner's Operation is read through the contract's own published route, and
// a value the contract cannot describe is refused instead of rendered as a
// plausible step. The vocabulary is closed on purpose: the contract names every
// owner, kind, status and observation it publishes.
test("the owner's Operation is read through the contract's published route", async () => {
  const calls: string[] = [];
  const legal = {
    operationId: "wallet-op-1", owner: "gateway", kind: "wallet_adjustment",
    resourceId: "tenant-alpha", status: "accepted", stage: "payment_authorization",
    requestId: "req-1", createdAt: "2026-11-29T00:00:00Z", updatedAt: "2026-11-29T00:00:00Z",
    pollAfterSeconds: 5
  };
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify(legal), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  const operation = await operatorApi.getAdminOperation("gateway", "wallet-op-1");
  assert.equal(operation.operationId, "wallet-op-1");
  assert.equal(operation.kind, "wallet_adjustment");
  assert.equal(operation.stage, "payment_authorization");
  assert.deepEqual(calls, ["/api/v2/operations/gateway/wallet-op-1"]);

  const refused: Array<[string, Record<string, unknown>]> = [
    ["a kind the contract does not name", { kind: "invented_kind" }],
    ["an owner the contract does not name", { owner: "invented_owner" }],
    ["a status the contract does not name", { status: "invented_status" }],
    ["an observation the contract does not name", { observationResult: "invented_observation" }],
    ["a poll cadence outside the contract's range", { pollAfterSeconds: 0 }],
    ["a poll cadence above the contract's range", { pollAfterSeconds: 301 }],
    ["a poll cadence that is not a whole number", { pollAfterSeconds: 1.5 }]
  ];
  for (const [name, overrides] of refused) {
    calls.length = 0;
    globalThis.fetch = (async (url: string | URL | Request) => {
      calls.push(String(url));
      return new Response(JSON.stringify({ ...legal, ...overrides }), {
        status: 200,
        headers: { "content-type": "application/json" }
      });
    }) as typeof fetch;
    await assert.rejects(
      async () => operatorApi.getAdminOperation("gateway", "wallet-op-1"),
      /invalid_admin_operation/,
      `${name} must be refused`
    );
    assert.deepEqual(calls, ["/api/v2/operations/gateway/wallet-op-1"]);
  }
});

test("Cloud wallet adjustment uses exact USD-to-micros conversion, Gateway owner routes and recharge records", async () => {
  assert.equal(operatorApi.usdDecimalToMicros("2.5"), "2500000");
  assert.equal(operatorApi.usdDecimalToMicros("0.000001"), "1");
  for (const invalid of ["0", "-1", "1.1234567", "abc", ""]) {
    assert.throws(() => operatorApi.usdDecimalToMicros(invalid), /invalid_usd_amount/);
  }

  const calls: Array<{ url: string; method: string; body?: Record<string, unknown> }> = [];
  globalThis.fetch = (async (url: string | URL | Request, init?: RequestInit) => {
    const rawBody = typeof init?.body === "string" ? JSON.parse(init.body) as Record<string, unknown> : undefined;
    calls.push({ url: String(url), method: init?.method || "GET", body: rawBody });
    if (String(url).startsWith("/api/v2/admin/recharge-records")) {
      return new Response(JSON.stringify({ items: [{ id: "rec-1", kind: "recharge", amountUSDMicros: "2500000", status: "confirmed", actorId: "admin-1", reason: "vip", createdAt: "2026-11-28T00:00:00Z", updatedAt: "2026-11-28T00:00:00Z" }] }), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response(JSON.stringify({
      operationId: "gw-op-1",
      owner: "gateway",
      kind: "wallet_adjustment",
      resourceId: "tenant-42",
      status: "accepted",
      stage: "gateway_requested",
      requestId: "req-1",
      createdAt: "2026-11-28T00:00:00Z",
      updatedAt: "2026-11-28T00:00:00Z",
      pollAfterSeconds: 2
    }), { status: 202, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await assert.rejects(
    async () => operatorApi.createWalletAdjustment("42", { kind: "recharge", amountUsd: "2.5", reason: "vip", confirmationAccountId: "42" }, "csrf", "key-unbound", true),
    /wallet_binding_required/
  );
  assert.deepEqual(calls, []);

  const op = await operatorApi.createWalletAdjustment("42", {
    kind: "recharge",
    amountUsd: "2.5",
    reason: "vip",
    confirmationAccountId: "42",
    tenantId: "tenant-42"
  }, "csrf", "key-bound", true);
  assert.equal(op.operationId, "gw-op-1");
  assert.equal(op.status, "pending");
  assert.equal(op.tenantId, "tenant-42");

  await operatorApi.getWalletAdjustment("gw-op-1", undefined, true, op);
  const records = await operatorApi.listAdminRechargeRecords("tenant-42", 10, undefined, undefined, true);
  assert.equal(records.items.length, 1);
  assert.deepEqual(calls, [
    { url: "/api/v2/admin/tenants/tenant-42/wallet-adjustments", method: "POST", body: { kind: "recharge", amountUSDMicros: "2500000", reason: "vip" } },
    { url: "/api/v2/operations/gateway/gw-op-1", method: "GET", body: undefined },
    { url: "/api/v2/admin/recharge-records?limit=10&tenantId=tenant-42", method: "GET", body: undefined }
  ]);
});

for (const [name, path, invoke] of operatorCommands) {
  test(`${name} refuses Cloud before fetch and preserves its legacy command`, async () => {
    const calls: string[] = [];
    globalThis.fetch = (async (url: string | URL | Request) => {
      calls.push(String(url));
      return new Response(JSON.stringify({ operationId: "op", launchVersion: 1, status: "manual_review", stage: "closeout", allowedActions: [] }), { status: 200, headers: { "content-type": "application/json" } });
    }) as typeof fetch;
    await assert.rejects(async () => invoke(true), /operator_write_unavailable/);
    assert.deepEqual(calls, []);
    await invoke(false);
    assert.deepEqual(calls, [`/api/operator${path}`]);
  });
}

test("workspace purchase eligibility routes to Cloud BFF in cloud mode and Control Plane in legacy mode", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({ operationId: "op-elig", accountId: "42", status: "succeeded", workspacePurchaseEnabled: true }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await operatorApi.setOperatorWorkspacePurchaseEligibility("42", true, "operator_requested", "csrf", "key-cloud", true);
  await operatorApi.setOperatorWorkspacePurchaseEligibility("acct", false, "operator_requested", "csrf", "key-legacy", false);
  assert.deepEqual(calls, [
    "/api/v2/operator/accounts/42/workspace-purchase-eligibility",
    "/api/operator/accounts/acct/workspace-purchase-eligibility"
  ]);
});

test("service entitlements route exclusively through Cloud BFF", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      operationId: "op-se",
      accountId: "42",
      serviceId: "netfleet_cloud",
      status: "succeeded",
      enabled: true,
      effectiveEnabled: true,
      role: "user"
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await operatorApi.setOperatorServiceEntitlement("42", "netfleet_cloud", true, "operator_requested", "csrf", "key-se", true);
  assert.deepEqual(calls, ["/api/v2/operator/accounts/42/service-entitlements/netfleet_cloud"]);
  await assert.rejects(
    async () => operatorApi.setOperatorServiceEntitlement("42", "netfleet_cloud", true, "operator_requested", "csrf", "key-se-legacy", false),
    /service_entitlements_cloud_only/
  );
});

test("activation uses its Cloud BFF owner and refuses the retired legacy route", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    // The owner's own receipt for the accepted command: the operation the
    // browser polls, the account the command is about, the granted eligibility
    // and the owner's poll cadence while the command is open.
    return new Response(JSON.stringify({
      operationId: "op_provision_1",
      accountId: "acct-1",
      status: "awaiting_confirmation",
      workspacePurchaseEnabled: false,
      pollAfterSeconds: 5
    }), { status: 202, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await assert.rejects(async () => operatorApi.provisionOperatorAccount({} as never, "csrf", "key", false), /activation_moved/);
  assert.deepEqual(calls, []);
  await operatorApi.provisionOperatorAccount({} as never, "csrf", "key", true);
  assert.deepEqual(calls, ["/api/v2/operator/accounts"]);
});

test("platform admin delegation uses Cloud BFF route and refuses legacy builds", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      operationId: "platform-admin-1", accountId: "45", status: "succeeded",
      platformAdminEnabled: true, isBootstrapAdmin: false
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await assert.rejects(async () => operatorApi.setOperatorPlatformAdmin("45", true, "operator_requested", "csrf", "key", false), /operator_write_unavailable/);
  assert.deepEqual(calls, []);
  await operatorApi.setOperatorPlatformAdmin("45", true, "operator_requested", "csrf", "key", true);
  assert.deepEqual(calls, ["/api/v2/operator/accounts/45/platform-admin"]);
});

test("link relay entitlement write and seed routes target Cloud BFF and refuse legacy builds", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    if (String(url).endsWith("/seed-active-users")) {
      return new Response(JSON.stringify({
        operationId: "link-relay-seed-1", status: "succeeded",
        scannedCount: 5, seededCount: 4, existingCount: 1
      }), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response(JSON.stringify({
      operationId: "link-relay-1", accountId: "45", status: "succeeded",
      linkRelayEnabled: true
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await assert.rejects(async () => operatorApi.setOperatorLinkRelayEntitlement("45", true, "operator_requested", "csrf", "key", false), /operator_write_unavailable/);
  await assert.rejects(async () => operatorApi.seedActiveGatewayLinkRelayEntitlements("initial_seed", "csrf", "key", false), /operator_write_unavailable/);
  assert.deepEqual(calls, []);
  await operatorApi.setOperatorLinkRelayEntitlement("45", true, "operator_requested", "csrf", "key", true);
  await operatorApi.seedActiveGatewayLinkRelayEntitlements("initial_seed", "csrf", "key", true);
  assert.deepEqual(calls, [
    "/api/v2/operator/accounts/45/link-relay-entitlement",
    "/api/v2/operator/link-relay/seed-active-users"
  ]);
});

test("operator software package catalog and entitlement write routes target Cloud BFF and refuse legacy writes", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    if (String(url).endsWith("/software-packages")) {
      return new Response(JSON.stringify({
        source: "console-bff",
        status: "available",
        available: true,
        fetchedAt: "2026-11-28T06:00:00Z",
        data: { configured: true, items: [] }
      }), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response(JSON.stringify({
      operationId: "pkg-entitlement-1",
      accountId: "45",
      packageId: "occ",
      status: "succeeded",
      enabled: true
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await assert.rejects(
    async () => operatorApi.setOperatorPackageEntitlement("45", "occ", true, "operator_requested", "csrf", "key", false),
    /operator_write_unavailable/
  );
  await assert.rejects(
    async () => operatorApi.getOperatorSoftwarePackages(undefined, false),
    /operator_read_unavailable/
  );
  assert.deepEqual(calls, []);
  await operatorApi.getOperatorSoftwarePackages(undefined, true);
  await operatorApi.setOperatorPackageEntitlement("45", "occ", true, "operator_requested", "csrf", "key", true);
  assert.deepEqual(calls, [
    "/api/v2/operator/software-packages",
    "/api/v2/operator/accounts/45/package-entitlements"
  ]);
});
