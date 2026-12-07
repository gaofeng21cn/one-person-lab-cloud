import { clearConsoleReadPrefetches, prefetchConsoleRead } from "../../apps/console-ui/src/api/console-api.ts";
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
  getWorkspaceLaunchRecovery
} from "../../apps/console-ui/src/api/console-read-api.ts";
import {
  authorizationFailureState,
  isAuthorizationFailure
} from "../../apps/console-ui/src/app/authorization-error.ts";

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
test("operator console reads resolve to the Cloud BFF", async () => {
  const requests = stubSourceEnvelope();
  await getOperatorAccounts();
  await getOperatorOverview();
  await getOperatorAccountsPage(2, 20);
  await getOperatorAccountsPage(1, 20, undefined, "alice");
  await getOperatorAccountsPage(1, 20, undefined, "", "unclassified");
  await getOperatorWorkspaces(1, 20);
  await getOperatorWorkspace("ws/1");
  await getOperatorAnnouncements(1, 20);

  assert.deepEqual(requests, [
    "/api/v2/operator/accounts",
    "/api/v2/operator/overview",
    "/api/v2/operator/accounts?page=2&pageSize=20",
    "/api/v2/operator/accounts?page=1&pageSize=20&search=alice",
    "/api/v2/operator/accounts?page=1&pageSize=20&segment=unclassified",
    "/api/v2/operator/workspaces?page=1&pageSize=20",
    "/api/v2/operator/workspaces/ws%2F1",
    "/api/v2/operator/announcements?page=1&pageSize=20",
  ]);
});

// #996: every operator read must select the BFF route. The file may still
// contain hardcoded POST/PUT operator commands (writes are out of scope), but no
// read may hardcode /api/operator/. This scans the exact read functions so a
// future edit cannot quietly restore the retired path.
test("console-read-api.ts keeps no hardcoded operator read path", () => {
  const source = readFileSync(new URL("../../apps/console-ui/src/api/console-read-api.ts", import.meta.url), "utf8");
  // Every live operator GET selects the BFF operator route.
  for (const name of [
    "getOperatorAccounts",
    "getOperatorOverview",
    "getOperatorAccountsPage",
    "getOperatorWorkspaces",
    "getOperatorWorkspace",
    "getOperatorAnnouncements",
    "getOperatorHealth",
    "getOperatorRuntimeObservations",
  ]) {
    const start = source.indexOf(`export function ${name}`);
    assert.notEqual(start, -1, `${name} must exist`);
    const end = source.indexOf("\nexport ", start + 1);
    const body = source.slice(start, end === -1 ? undefined : end);
    assert.doesNotMatch(body, /`\/api\/operator\//, `${name} must not hardcode a retired operator read`);
    assert.match(body, /OPERATOR_READ_ROUTE/, `${name} must select the BFF operator route`);
  }
  // The reads whose owner is gone refuse by name instead of naming a route.
  for (const [name, refusal] of [
    ["getOperatorReconciliation", "operator_reconciliation_not_served"],
    ["getWorkspaceLaunchRecovery", "workspace_launch_recovery_not_served"],
  ] as const) {
    const start = source.indexOf(`export function ${name}`);
    assert.notEqual(start, -1, `${name} must exist`);
    const end = source.indexOf("\nexport ", start + 1);
    const body = source.slice(start, end === -1 ? undefined : end);
    assert.match(body, new RegExp(refusal), `${name} must refuse by name`);
    assert.doesNotMatch(body, /`\/api\/operator\//, `${name} must not name a retired operator read`);
  }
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

    const error = await getOperatorOverview().then(() => null, (cause: unknown) => cause);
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
  const body = { status: "available", available: true, source: "control-plane", fetchedAt: "2026-10-21T00:00:00Z", data: {} };
  return new Response(JSON.stringify(body), {status: 200});
 }) as typeof fetch;
 await getOperatorHealth();
 await getOperatorRuntimeObservations();
 // The reconciliation list and the workspace launch recovery were the retired
 // Control Plane's own rows. The Console refuses them before any request
 // instead of asking a route that no longer exists.
 assert.throws(() => getOperatorReconciliation(), /operator_reconciliation_not_served/);
 assert.throws(() => getWorkspaceLaunchRecovery("op-1"), /workspace_launch_recovery_not_served/);
 assert.deepEqual(requests, [
  "/api/v2/operator/health", "/api/v2/operator/runtime-observations",
 ]);
});

const operatorCommands: Array<[string, () => Promise<unknown>]> = [
  ["disable account", () => operatorApi.disableOperatorAccount("acct", "reason", "csrf", "key")],
  ["billing review", () => operatorApi.resolveBillingReview("workspace", "ws", {} as never, "csrf", "key")],
  ["launch recovery", () => operatorApi.recoverWorkspaceLaunch("op", {} as never, "csrf", "key")],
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

  await operatorApi.createOperatorAnnouncement({ title: "t", body: "b" }, "csrf", "key");
  await operatorApi.withdrawOperatorAnnouncement("announcement-a", "csrf", "key");
  assert.deepEqual(calls, [
    "/api/v2/admin/announcements",
    "/api/v2/admin/announcements/announcement-a/withdraw"
  ]);

  calls.length = 0;
  assert.throws(
    () => operatorApi.updateOperatorAnnouncement("announcement-a", { title: "t", body: "b" }, "csrf", "key"),
    /announcement_update_unavailable/
  );
  assert.throws(
    () => operatorApi.publishOperatorAnnouncement("announcement-a", { startsAt: "2026-11-29T00:00:00Z" }, "csrf", "key"),
    /announcement_publish_unavailable/
  );
  assert.deepEqual(calls, []);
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
    "key"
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
  const records = await operatorApi.getAdminWalletAdjustments("tenant-alpha", "", undefined);
  assert.equal(records.available, true);
  assert.equal(records.available && records.data.items[0].id, "wallet-op-1");
  assert.deepEqual(calls, ["/api/v2/admin/recharge-records?tenantId=tenant-alpha"]);

  // The owner's command refuses a Tenant it does not name.
  calls.length = 0;
  assert.throws(
    () => operatorApi.createAdminWalletAdjustment(
      "",
      { kind: "recharge", amountUSDMicros: "2500000", reason: "support correction" },
      "csrf",
      "key"
    ),
    /wallet_adjustment_tenant_required/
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
      "key"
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

// The operator writes have no BFF command owner. The Console refuses them by
// name before any request instead of naming a route that no longer exists.
for (const [name, invoke] of operatorCommands) {
  test(`${name} refuses by name before any request`, async () => {
    const calls: string[] = [];
    globalThis.fetch = (async (url: string | URL | Request) => {
      calls.push(String(url));
      return new Response(JSON.stringify({ operationId: "op", launchVersion: 1, status: "manual_review", stage: "closeout", allowedActions: [] }), { status: 200, headers: { "content-type": "application/json" } });
    }) as typeof fetch;
    assert.throws(() => invoke(), /operator_write_unavailable/);
    assert.deepEqual(calls, []);
  });
}

test("workspace purchase eligibility routes to the Cloud BFF", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({ operationId: "op-elig", accountId: "42", status: "succeeded", workspacePurchaseEnabled: true }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await operatorApi.setOperatorWorkspacePurchaseEligibility("42", true, "operator_requested", "csrf", "key-cloud");
  assert.deepEqual(calls, [
    "/api/v2/operator/accounts/42/workspace-purchase-eligibility"
  ]);
});

test("service entitlements route exclusively through Cloud BFF", async () => {
  const calls: string[] = [];
  const bodies: unknown[] = [];
  globalThis.fetch = (async (url: string | URL | Request, init?: RequestInit) => {
    calls.push(String(url));
    bodies.push(init?.body ? JSON.parse(String(init.body)) : null);
    return new Response(JSON.stringify({
      operationId: "op-se",
      accountId: "42",
      serviceId: "netfleet_cloud",
      status: "succeeded",
      enabled: true,
      effectiveEnabled: true,
      role: "admin"
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await operatorApi.setOperatorServiceEntitlement("42", "netfleet_cloud", true, "operator_requested", "csrf", "key-se");
  await operatorApi.setOperatorServiceEntitlement("42", "opl_status", true, "operator_requested", "csrf", "key-se-admin", "admin");
  assert.deepEqual(calls, [
    "/api/v2/operator/accounts/42/service-entitlements/netfleet_cloud",
    "/api/v2/operator/accounts/42/service-entitlements/opl_status"
  ]);
  assert.deepEqual(bodies, [
    { confirmationAccountId: "42", serviceId: "netfleet_cloud", enabled: true, reason: "operator_requested" },
    { confirmationAccountId: "42", serviceId: "opl_status", enabled: true, reason: "operator_requested", role: "admin" }
  ]);
});

test("activation uses its Cloud BFF owner", async () => {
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
  await operatorApi.provisionOperatorAccount({} as never, "csrf", "key");
  assert.deepEqual(calls, ["/api/v2/operator/accounts"]);
});

test("platform admin delegation uses the Cloud BFF route", async () => {
  const calls: string[] = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    calls.push(String(url));
    return new Response(JSON.stringify({
      operationId: "platform-admin-1", accountId: "45", status: "succeeded",
      platformAdminEnabled: true, isBootstrapAdmin: false
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  await operatorApi.setOperatorPlatformAdmin("45", true, "operator_requested", "csrf", "key");
  assert.deepEqual(calls, ["/api/v2/operator/accounts/45/platform-admin"]);
});

test("link relay entitlement write and seed routes target the Cloud BFF", async () => {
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
  await operatorApi.setOperatorLinkRelayEntitlement("45", true, "operator_requested", "csrf", "key");
  await operatorApi.seedActiveGatewayLinkRelayEntitlements("initial_seed", "csrf", "key");
  assert.deepEqual(calls, [
    "/api/v2/operator/accounts/45/link-relay-entitlement",
    "/api/v2/operator/link-relay/seed-active-users"
  ]);
});

test("operator software package catalog and entitlement write routes target the Cloud BFF", async () => {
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

  await operatorApi.getOperatorSoftwarePackages();
  await operatorApi.setOperatorPackageEntitlement("45", "occ", true, "operator_requested", "csrf", "key");
  assert.deepEqual(calls, [
    "/api/v2/operator/software-packages",
    "/api/v2/operator/accounts/45/package-entitlements"
  ]);
});

test("operator navigation consumes one matching prefetch and revalidates on the next read", async (t) => {
  clearConsoleReadPrefetches();
  t.after(clearConsoleReadPrefetches);
  const path = "/api/v2/operator/health";
  let hits = 0;
  let complete!: () => void;
  const gate = new Promise<void>((resolve) => { complete = resolve; });
  t.mock.method(globalThis, "fetch", async (request: string) => {
    assert.equal(request, path);
    const revision = ++hits;
    await gate;
    return new Response(JSON.stringify({ source: "gateway", status: "available", available: true, fetchedAt: String(revision), data: {} }));
  });
  const { signal } = new AbortController();
  const pending = prefetchConsoleRead(path, signal);
  await prefetchConsoleRead(path, signal);
  const usePrefetch = getOperatorHealth();
  assert.equal(hits, 1);
  complete();
  await pending;
  assert.equal((await usePrefetch).fetchedAt, "1");
  assert.equal((await getOperatorHealth()).fetchedAt, "2");
  await prefetchConsoleRead(path, signal);
  clearConsoleReadPrefetches();
  assert.equal((await getOperatorHealth()).fetchedAt, "4");
});

test("operator account classification, batch triage, and Gateway enroll commands hit BFF routes with confirmationAccountId", async () => {
  const calls: Array<{ url: string; method: string; body: unknown }> = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method || "GET";
    const body = typeof init?.body === "string" ? JSON.parse(init.body) : null;
    calls.push({ url, method, body });
    if (url.endsWith("/classification")) {
      return new Response(JSON.stringify({
        operationId: "cls-1",
        accountId: "45",
        actorId: "45",
        segment: "internal_staff",
        billingGroup: "ops",
        status: "succeeded"
      }), { status: 200, headers: { "content-type": "application/json" } });
    }
    if (url.endsWith("/classifications/batch")) {
      return new Response(JSON.stringify({
        operationId: "cls-batch-1",
        updatedCount: 2,
        skippedCount: 0,
        updatedAccountIds: ["45", "46"],
        segment: "sandbox_test",
        status: "succeeded"
      }), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response(JSON.stringify({
      operationId: "enroll-1",
      accountId: "acct-45",
      actorId: "45",
      tenantId: "tenant-45",
      segment: "external_commercial",
      cloudAdoption: "cloud_activated",
      walletBindingActive: true,
      status: "succeeded"
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await operatorApi.setOperatorAccountClassification("45", {
    segment: "internal_staff",
    billingGroup: "ops",
    notes: "team member",
    reason: "verify internal group"
  }, "csrf", "idem-1");

  await operatorApi.batchSetOperatorAccountClassifications({
    actorIds: ["45", "46"],
    segment: "sandbox_test",
    billingGroup: "qa",
    reason: "bulk sandbox cleanup"
  }, "csrf", "idem-2");

  await operatorApi.enrollOperatorGatewayAccount("45", {
    segment: "external_commercial",
    name: "VIP Customer",
    reason: "onboard customer"
  }, "csrf", "idem-3");

  assert.deepEqual(calls, [
    {
      url: "/api/v2/operator/accounts/45/classification",
      method: "PUT",
      body: {
        segment: "internal_staff",
        billingGroup: "ops",
        notes: "team member",
        reason: "verify internal group",
        confirmationAccountId: "45"
      }
    },
    {
      url: "/api/v2/operator/accounts/classifications/batch",
      method: "POST",
      body: {
        actorIds: ["45", "46"],
        segment: "sandbox_test",
        billingGroup: "qa",
        reason: "bulk sandbox cleanup"
      }
    },
    {
      url: "/api/v2/operator/accounts/45/enroll",
      method: "POST",
      body: {
        segment: "external_commercial",
        name: "VIP Customer",
        reason: "onboard customer",
        confirmationAccountId: "45"
      }
    }
  ]);
});
