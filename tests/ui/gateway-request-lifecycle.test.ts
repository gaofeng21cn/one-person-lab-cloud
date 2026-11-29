import assert from "node:assert/strict";
import { afterEach, test } from "node:test";

import * as authApi from "../../apps/console-ui/src/api/auth-api.ts";
import * as readApi from "../../apps/console-ui/src/api/console-read-api.ts";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function activeSessionResponse() {
  return new Response(JSON.stringify({
    actorId: "usr-alpha",
    tenantId: "acct-alpha",
    displayName: "owner@example.com",
    role: "owner",
    permissions: [],
    csrfToken: "csrf-readback",
    expiresAt: "2026-07-31T00:00:00Z"
  }), {
    status: 200,
    headers: { "content-type": "application/json" }
  });
}

test("logout confirms immediately only after the server accepts revocation", async () => {
  const requests: Array<{ url: string; init?: RequestInit }> = [];
  globalThis.fetch = async (input, init) => {
    requests.push({ url: String(input), init });
    return new Response(JSON.stringify({ ok: true }), {
      status: 200,
      headers: { "content-type": "application/json" }
    });
  };

  assert.deepEqual(await authApi.logoutAndConfirm("csrf-alpha"), { state: "confirmed", via: "logout" });
  assert.deepEqual(requests.map(({ url }) => url), ["/api/v2/auth/logout"]);
  assert.equal(new Headers(requests[0]?.init?.headers).get("X-CSRF-Token"), "csrf-alpha");
});

test("logout closes an invalid Session only after authoritative readback", async () => {
  const requests: string[] = [];
  globalThis.fetch = async (input) => {
    requests.push(String(input));
    return new Response(JSON.stringify({ error: "not_authenticated" }), {
      status: 401,
      headers: { "content-type": "application/json" }
    });
  };

  assert.deepEqual(await authApi.logoutAndConfirm("csrf-expired"), {
    state: "confirmed",
    via: "session_readback"
  });
  assert.deepEqual(requests, ["/api/v2/auth/logout", "/api/v2/auth/session"]);
});

test("ambiguous revocation stays unconfirmed", async (t) => {
  const cases: Array<[string, () => Promise<Response>]> = [
    ["network failure", async () => { throw new TypeError("fetch failed"); }],
    ["server failure", async () => new Response(JSON.stringify({ error: "state_persist_failed" }), {
      status: 503,
      headers: { "content-type": "application/json" }
    })],
    ["csrf failure", async () => new Response(JSON.stringify({ error: "csrf_invalid" }), {
      status: 403,
      headers: { "content-type": "application/json" }
    })]
  ];

  for (const [name, firstResponse] of cases) {
    await t.test(name, async () => {
      let requestCount = 0;
      globalThis.fetch = async () => {
        requestCount += 1;
        if (requestCount === 1) return firstResponse();
        return activeSessionResponse();
      };

      const result = await authApi.logoutAndConfirm("csrf-alpha");
      assert.equal(result.state, "unconfirmed");
      assert.equal(result.reason, "session_still_active");
      assert.equal(result.session.user.accountId, "acct-alpha");
      assert.equal(requestCount, 2);
    });
  }
});

test("a lost logout response closes when readback proves the Session is gone", async () => {
  let requestCount = 0;
  globalThis.fetch = async () => {
    requestCount += 1;
    if (requestCount === 1) throw new TypeError("response lost");
    return new Response(JSON.stringify({ error: "not_authenticated" }), {
      status: 401,
      headers: { "content-type": "application/json" }
    });
  };

  assert.deepEqual(await authApi.logoutAndConfirm("csrf-alpha"), {
    state: "confirmed",
    via: "session_readback"
  });
});

test("logout remains unconfirmed when readback is unavailable", async () => {
  globalThis.fetch = async () => { throw new TypeError("network unavailable"); };

  assert.deepEqual(await authApi.logoutAndConfirm("csrf-alpha"), {
    state: "unconfirmed",
    reason: "readback_unavailable",
    session: null
  });
});

test("balance history requests one explicit page", async () => {
  let requestedUrl = "";
  globalThis.fetch = async (input) => {
    requestedUrl = String(input);
    return new Response(JSON.stringify({
      source: "gateway",
      status: "available",
      available: true,
      fetchedAt: "2026-07-24T00:00:00Z",
      data: { items: [], total: 41, page: 3, pageSize: 20, pages: 3 }
    }), { status: 200, headers: { "content-type": "application/json" } });
  };

  const result = await readApi.getGatewayBalanceHistory(3, 20);
  assert.equal(requestedUrl, "/api/v2/gateway/balance-history?page=3&pageSize=20");
  assert.equal(result.data.page, 3);
  assert.equal(result.data.pageSize, 20);
  assert.equal(result.data.pages, 3);
});

test("general API Key writes carry CSRF and caller idempotency keys", async () => {
  const requests: Array<{ url: string; init?: RequestInit }> = [];
  globalThis.fetch = async (input, init) => {
    requests.push({ url: String(input), init });
    if (init?.method === "DELETE") {
      return new Response(JSON.stringify({
        operationId: "op-delete",
        kind: "revoke_key",
        status: "succeeded",
        stage: "succeeded",
        requestId: "request-1",
        createdAt: "2026-07-20T00:00:00Z",
        updatedAt: "2026-07-20T00:00:00Z"
      }), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response(JSON.stringify({
      id: "41", name: "personal", kind: "general", status: "active", groupId: "101",
      ipWhitelist: [], ipBlacklist: [],
      quotaUSDMicros: "1000000", quotaUsedUSDMicros: "0",
      rateLimit5hUSDMicros: "0", rateLimit1dUSDMicros: "0", rateLimit7dUSDMicros: "0",
      usage5hUSDMicros: "0", usage1dUSDMicros: "0", usage7dUSDMicros: "0",
      currentConcurrency: 0, lastUsedAt: null, lastUsedIp: null,
      expiresAt: "2026-08-19T00:00:00Z", createdAt: "2026-07-20T00:00:00Z",
      updatedAt: "2026-07-20T00:00:00Z", manageable: true, deletable: true
    }), { status: 200, headers: { "content-type": "application/json" } });
  };

  await readApi.createGatewayKey(
    { name: "personal", groupId: "101", quotaUsdMicros: 1_000_000, expiresInDays: 30 },
    "csrf-key",
    "key-create:opaque"
  );
  await readApi.updateGatewayKey("41", { enabled: false }, "csrf-key", "key-toggle:opaque");
  await readApi.deleteGatewayKey("41", "csrf-key", "key-delete:opaque");

  assert.deepEqual(requests.map(({ url }) => url), [
    "/api/v2/gateway/keys",
    "/api/v2/gateway/keys/41",
    "/api/v2/gateway/keys/41"
  ]);
  assert.deepEqual(requests.map(({ init }) => init?.method), ["POST", "PATCH", "DELETE"]);
  assert.deepEqual(requests.map(({ init }) => new Headers(init?.headers).get("X-CSRF-Token")), [
    "csrf-key", "csrf-key", "csrf-key"
  ]);
  assert.deepEqual(requests.map(({ init }) => new Headers(init?.headers).get("Idempotency-Key")), [
    "key-create:opaque", "key-toggle:opaque", "key-delete:opaque"
  ]);
});
