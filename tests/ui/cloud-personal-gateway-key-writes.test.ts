import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { afterEach, test } from "node:test";

import {
  createGatewayKey,
  decodePersonalGatewayKeyOperation,
  decodePersonalGatewayKeySecret,
  deleteGatewayKey,
  personalGatewayCreateBody,
  personalGatewayUpdateBody,
  revealGatewayKey,
  updateGatewayKey
} from "../../apps/console-ui/src/api/console-read-api.ts";
import { isoToLocalDateTimeInput, localDateTimeInputToIso } from "../../apps/console-ui/src/console-model.ts";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

// The four personal Key writes are the same decision as the personal reads: the
// Console asks the Gateway owner through the BFF. There is no second route to
// fall back to.
test("the personal Gateway Key writes name only the Gateway owner routes", () => {
  const readApi = readFileSync(
    new URL("../../apps/console-ui/src/api/console-read-api.ts", import.meta.url),
    "utf8"
  );

  for (const route of [
    "/api/v2/gateway/keys",
    "/api/v2/gateway/keys/${encodeURIComponent(keyId)}",
    "/api/v2/gateway/keys/${encodeURIComponent(keyId)}/reveal"
  ]) {
    assert.ok(readApi.includes(route), `the personal Key write never reaches ${route}`);
  }
  assert.equal(readApi.includes("/api/gateway/keys"), false,
    "the personal Key writes still name a retired Control Plane route");
});

test("the personal Gateway Key create command uses the owner contract's own spelling", () => {
  const body = personalGatewayCreateBody({
    name: "personal key",
    groupId: "4",
    ipWhitelist: ["10.0.0.0/8"],
    ipBlacklist: ["192.168.1.1"],
    quotaUsdMicros: 1_500_000,
    expiresInDays: 30,
    rateLimit5hUsdMicros: 2_000_000,
    rateLimit1dUsdMicros: 3_000_000,
    rateLimit7dUsdMicros: 4_000_000
  });

  assert.deepEqual(body, {
    name: "personal key",
    groupId: "4",
    quotaUSDMicros: "1500000",
    ipWhitelist: ["10.0.0.0/8"],
    ipBlacklist: ["192.168.1.1"],
    expiresInDays: 30,
    rateLimit5hUSDMicros: "2000000",
    rateLimit1dUSDMicros: "3000000",
    rateLimit7dUSDMicros: "4000000"
  });
  // The money is an exact decimal string, never a lossy JSON number.
  assert.equal(typeof body.quotaUSDMicros, "string");
});

test("the personal Gateway Key update command states a cleared expiry explicitly", () => {
  const cleared = personalGatewayUpdateBody({
    name: "renamed personal key",
    groupId: "4",
    ipWhitelist: ["10.0.0.0/8"],
    ipBlacklist: [],
    quotaUsdMicros: 2_000_000,
    expiresAt: "",
    rateLimit5hUsdMicros: 5_000_000,
    resetQuota: true,
    resetRateLimitUsage: true,
    enabled: false
  });

  assert.equal(cleared.clearExpiresAt, true);
  assert.equal("expiresAt" in cleared, false, "a cleared expiry never travels as an instant");
  assert.deepEqual(cleared.ipWhitelist, { values: ["10.0.0.0/8"] });
  assert.deepEqual(cleared.ipBlacklist, { values: [] });
  assert.equal(cleared.quotaUSDMicros, "2000000");
  assert.equal(cleared.resetQuota, true);
  assert.equal(cleared.resetRateLimitUsage, true);
  assert.equal(cleared.enabled, false);

  const set = personalGatewayUpdateBody({ expiresAt: "2026-12-01T00:00:00Z" });
  assert.equal(set.expiresAt, "2026-12-01T00:00:00.000Z");
  assert.equal("clearExpiresAt" in set, false);

  const unchanged = personalGatewayUpdateBody({ name: "renamed personal key" });
  assert.deepEqual(unchanged, { name: "renamed personal key" });
});

test("the personal Gateway Key secret projection carries the owner's answer once", () => {
  const key = {
    id: "71",
    name: "personal key",
    groupId: "4",
    status: "active",
    kind: "general",
    manageable: false,
    deletable: false,
    ipWhitelist: [],
    ipBlacklist: [],
    quotaUSDMicros: "1500000",
    quotaUsedUSDMicros: "0",
    rateLimit5hUSDMicros: "2000000",
    rateLimit1dUSDMicros: "3000000",
    rateLimit7dUSDMicros: "4000000",
    usage5hUSDMicros: "0",
    usage1dUSDMicros: "0",
    usage7dUSDMicros: "0",
    currentConcurrency: 0
  };
  const secret = decodePersonalGatewayKeySecret({ key, secret: "raw-secret" });

  assert.equal(secret.id, "71");
  assert.equal(secret.name, "personal key");
  assert.equal(secret.status, "active");
  assert.equal(secret.value, "raw-secret");
  assert.throws(() => decodePersonalGatewayKeySecret({ key, secret: "" }), /invalid_personal_gateway_secret/);
});

test("the personal Gateway Key revoke projection reports the owner's terminal operation", () => {
  const operation = decodePersonalGatewayKeyOperation({
    operationId: "71",
    kind: "revoke_key",
    status: "succeeded",
    stage: "succeeded",
    requestId: "request-1",
    createdAt: "2026-12-01T00:00:00Z",
    updatedAt: "2026-12-01T00:00:00Z"
  });

  assert.equal(operation.operationId, "71");
  assert.equal(operation.status, "deleted");
  assert.equal(operation.phase, "succeeded");
  assert.equal(operation.createdAt, "2026-12-01T00:00:00Z");
  // An operation the owner did not confirm as a revoke is never reported as a
  // finished delete.
  assert.throws(() => decodePersonalGatewayKeyOperation({ operationId: "71", kind: "revoke_key", status: "accepted" }), /invalid_personal_gateway_operation/);
});

test("the personal Gateway Key writes reach the Gateway owner through the BFF", async () => {
  const requested: Array<{ path: string; method: string; idempotency: string | null }> = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const headers = new Headers(init?.headers);
    const path = String(input);
    requested.push({
      path,
      method: String(init?.method ?? "GET"),
      idempotency: headers.get("Idempotency-Key")
    });
    const key = {
      id: "71",
      name: "personal key",
      groupId: "4",
      status: "active",
      kind: "general",
      manageable: true,
      deletable: true,
      ipWhitelist: [],
      ipBlacklist: [],
      quotaUSDMicros: "1500000",
      quotaUsedUSDMicros: "0",
      rateLimit5hUSDMicros: "2000000",
      rateLimit1dUSDMicros: "3000000",
      rateLimit7dUSDMicros: "4000000",
      usage5hUSDMicros: "0",
      usage1dUSDMicros: "0",
      usage7dUSDMicros: "0",
      currentConcurrency: 0
    };
    if (path.endsWith("/reveal")) return new Response(JSON.stringify({ key, secret: "raw-secret" }), { status: 200, headers: { "content-type": "application/json" } });
    if (String(init?.method ?? "GET") === "DELETE") {
      return new Response(JSON.stringify({
        operationId: "71",
        kind: "revoke_key",
        status: "succeeded",
        stage: "succeeded",
        requestId: "request-1",
        createdAt: "2026-12-01T00:00:00Z",
        updatedAt: "2026-12-01T00:00:00Z"
      }), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response(JSON.stringify(key), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await createGatewayKey({ name: "personal key", groupId: "4", quotaUsdMicros: 0 }, "csrf-1", "create-1");
  await updateGatewayKey("71", { quotaUsdMicros: 1 }, "csrf-1", "update-1");
  await deleteGatewayKey("71", "csrf-1", "delete-1");
  await revealGatewayKey("71", "csrf-1");

  assert.deepEqual(requested.map((row) => `${row.method} ${row.path}`), [
    "POST /api/v2/gateway/keys",
    "PATCH /api/v2/gateway/keys/71",
    "DELETE /api/v2/gateway/keys/71",
    "POST /api/v2/gateway/keys/71/reveal"
  ]);
  // The BFF guards every write with the caller's own idempotency key. The
  // reveal asks the owner again for the secret, so it carries a fresh key of
  // its own rather than reusing the caller's.
  assert.ok(requested[3].idempotency, "the reveal must carry its own idempotency key");
  assert.notEqual(requested[3].idempotency, requested[0].idempotency);
  assert.equal(requested[0].idempotency, "create-1");
});

// The refusal the Console used to answer is gone: it asks the Gateway owner
// through the BFF instead.
test("the personal Gateway Key writes are not refused", () => {
  const readApi = readFileSync(
    new URL("../../apps/console-ui/src/api/console-read-api.ts", import.meta.url),
    "utf8"
  );

  assert.equal(readApi.includes("gateway_key_capability_unavailable"), false,
    "the personal Gateway Key writes still refuse");
  assert.equal(readApi.includes("cloudIdentity"), false,
    "the personal Gateway Key writes still read a baked identity");
});

// The Console reaches the Gateway owner through the BFF, so the personal Key
// management actions are the customer's. The owner decides which Key may be
// managed; the Console never withholds the action.
test("the personal Key management actions are not withheld", () => {
  const keysPanel = readFileSync(
    new URL("../../apps/console-ui/src/components/keys/KeysPanel.tsx", import.meta.url),
    "utf8"
  );

  assert.equal(keysPanel.includes("仅供查看"), false,
    "the Console still answers with a read-only personal Key surface");
  assert.equal(keysPanel.includes("API 密钥仅供查看"), false,
    "the Console still shows the read-only personal Key notice");
  assert.equal(keysPanel.includes("cloudIdentity"), false,
    "the personal Key management actions are still gated on a baked identity");
  // The owner owns the fact that decides whether a Key may be managed, and the
  // Console asks it.
  assert.ok(keysPanel.includes("key.manageable"), "the Console ignores the owner's manageable fact");
  assert.ok(keysPanel.includes("key.deletable"), "the Console ignores the owner's deletable fact");
});

test("personal Gateway Key expiry helpers preserve instant across local datetime-local round-trips", () => {
  assert.equal(isoToLocalDateTimeInput(""), "");
  assert.equal(isoToLocalDateTimeInput(undefined), "");
  assert.equal(localDateTimeInputToIso(""), "");

  for (const iso of ["2026-01-15T23:30:00.000Z", "2026-07-15T18:45:00.000Z"]) {
    const localValue = isoToLocalDateTimeInput(iso);
    assert.match(localValue, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/);
    assert.equal(localDateTimeInputToIso(localValue), iso);
  }
});
