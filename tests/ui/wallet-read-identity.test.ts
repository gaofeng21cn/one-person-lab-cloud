import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";
import test from "node:test";

import type { GatewayAccountUsageSummaryDTO, GatewayWallet, SourceEnvelope } from "../../apps/console-ui/src/api/dtos.ts";
import {
  decodeGatewayUsageSummaryReadback,
  decodeGatewayWalletReadback,
  getGatewayWallet
} from "../../apps/console-ui/src/api/console-read-api.ts";
import {
  applyGatewayAccountReadCompletion,
  beginGatewayAccountReadProjection,
  createGatewayAccountReadRequestScope,
  createGatewayAccountReadState,
  gatewayAccountReadSourceMatchesScope,
  gatewayAccountReadSourceTag,
  type GatewayAccountReadCompletion,
  type GatewayAccountReadState
} from "../../apps/console-ui/src/app/gateway-account-read-controller-model.ts";

const fetchedAt = "2026-10-14T00:00:00Z";

const wallet: GatewayWallet = { userId: "41", currency: "USD", usdMicros: "25000000", status: "active" };

// What the Console gets back from the BFF: the Gateway owner answered.
function gatewayWalletEnvelope(): SourceEnvelope<GatewayWallet> {
  return { source: gatewayAccountReadSourceTag.wallet, status: "available", available: true, fetchedAt, data: wallet };
}

// The owner that no longer serves the Console's reads. A completion that names
// it must still be refused by the apply guard.
function retiredWalletEnvelope(): SourceEnvelope<GatewayWallet> {
  return { source: "sub2api", status: "available", available: true, fetchedAt, data: wallet };
}

function walletScope() {
  return createGatewayAccountReadRequestScope("wallet", {
    sessionGeneration: 3,
    routeGeneration: 5,
    routeScope: "workspace_launch",
    requestGeneration: 1
  });
}

function loadingWallet(): GatewayAccountReadState {
  return beginGatewayAccountReadProjection(createGatewayAccountReadState(), "wallet");
}

function walletCompletion(source: SourceEnvelope<GatewayWallet>): GatewayAccountReadCompletion {
  const scope = walletScope();
  return { kind: "wallet", activeScope: scope, responseScope: scope, source };
}

// Records the routes the reader actually requests instead of pinning the
// expression that decides them. The Console has one track: it asks the Gateway
// owner through the BFF.
async function recordRequestedRoutes<T>(run: () => Promise<T>): Promise<{ requested: string[]; result: T }> {
  const originalFetch = globalThis.fetch;
  const requested: string[] = [];
  globalThis.fetch = (async (input: string | URL | Request) => {
    requested.push(String(input));
    return new Response(JSON.stringify({
      source: gatewayAccountReadSourceTag.wallet,
      status: "available",
      currency: "USD",
      balanceUSDMicros: "25000000",
      fetchedAt
    }), {
      status: 200,
      headers: { "content-type": "application/json" }
    });
  }) as typeof globalThis.fetch;
  try {
    return { requested, result: await run() };
  } finally {
    globalThis.fetch = originalFetch;
  }
}

// The reader is the caller behind the owner decision. The Console has one
// track, so the wallet read asks the Gateway owner through the BFF and the
// settle layer accepts that owner's own answer.
test("the wallet read requests the Gateway owner route and answers with the Gateway owner", async () => {
  const { requested, result } = await recordRequestedRoutes(() => getGatewayWallet());

  assert.deepEqual(requested, ["/api/v2/wallet"]);
  assert.equal(result.source, gatewayAccountReadSourceTag.wallet);
  assert.equal(result.available, true);
  assert.equal(result.data?.usdMicros, "25000000");
  // The settle layer accepts the reader's own answer.
  assert.equal(gatewayAccountReadSourceMatchesScope(walletScope(), result), true);
});

// Every customer Gateway projection names the Gateway owner.
test("every customer Gateway projection names the Gateway owner", () => {
  assert.equal(gatewayAccountReadSourceTag.wallet, "gateway");
  assert.equal(gatewayAccountReadSourceTag.accountUsage, "gateway");
  assert.equal(gatewayAccountReadSourceTag.balanceHistory, "gateway");
  assert.equal(gatewayAccountReadSourceTag.endpoint, "gateway");
});

// The apply guard is the only write path into the projection state. It must
// accept the Gateway owner's answer: dropping it made the completion return
// null, and commit()'s `?? current` left the projection loading forever with no
// error and no message.
test("the apply guard settles a Gateway wallet completion", () => {
  const settled = applyGatewayAccountReadCompletion(loadingWallet(), walletCompletion(gatewayWalletEnvelope()));

  assert.ok(settled, "a Gateway wallet completion must not be dropped by the apply guard");
  assert.equal(settled.wallet.loading, false);
  assert.equal(settled.wallet.error, "");
  assert.equal(settled.wallet.value?.source, "gateway");
  assert.equal(settled.wallet.value?.data?.usdMicros, "25000000");
});

test("the apply guard still refuses a wallet completion from a retired owner", () => {
  assert.equal(
    applyGatewayAccountReadCompletion(loadingWallet(), walletCompletion(retiredWalletEnvelope())),
    null,
    "the Console must not commit a wallet completion from an owner that no longer serves it"
  );
});

// The behaviour above proves the guard, but not that the controller hands it
// the same owner the settle layer validates with: a React hook cannot run in
// this Node lane. This pins the seam itself, so dropping the owner check fails
// here instead of at runtime.
test("the controller commits with the same owner the settle layer validates with", async () => {
  const controller = await readFile(
    resolve(import.meta.dirname, "../../apps/console-ui/src/app/use-gateway-account-read-controller.ts"),
    "utf8"
  );

  assert.doesNotMatch(controller, /cloudIdentity/);
  const applyCalls = [...controller.matchAll(/applyGatewayAccountReadCompletion\(([^()]*)\)/g)]
    .map((match) => match[1].trim());
  assert.deepEqual(applyCalls, ["current, completion"]);
  assert.match(controller, /gatewayAccountReadSourceMatchesScope\(requestScope, result\)/);
  assert.match(controller, /gatewayAccountReadSourceTag\.wallet/);
});

// The decoder previously used /^[1-9][0-9]*$/, which rejected the zero a charge
// leaves behind even though the contract's USDMicros pattern permits it.
test("the usage decoder accepts canonical decimal int64 strings and rejects unsafe or malformed values", () => {
  const readback = (overrides: Partial<Record<string, unknown>> = {}) => ({
    totalRequests: "17",
    totalInputTokens: "170",
    totalOutputTokens: "34",
    totalTokens: "204",
    totalActualCostUSDMicros: "125001",
    ...overrides
  });
  const decoded: GatewayAccountUsageSummaryDTO = decodeGatewayUsageSummaryReadback(readback());
  assert.deepEqual(decoded, {
    totalRequests: 17,
    totalInputTokens: 170,
    totalOutputTokens: 34,
    totalTokens: 204,
    totalActualCostUsdMicros: "125001"
  });
  for (const invalid of [
    { totalRequests: "-1" },
    { totalInputTokens: "01" },
    { totalOutputTokens: "1.5" },
    { totalTokens: 9223372036854775807 },
    { totalActualCostUSDMicros: "" }
  ]) {
    assert.throws(() => decodeGatewayUsageSummaryReadback(readback(invalid)), /invalid_gateway_usage_summary|invalid_personal_gateway_money/);
  }
});

test("the wallet decoder accepts a nonnegative balance including zero", () => {
  const readback = (micros: string) => ({ source: "gateway", status: "available", currency: "USD", balanceUSDMicros: micros, fetchedAt: "2026-10-14T00:00:00Z" });
  assert.equal(decodeGatewayWalletReadback(readback("0")).usdMicros, "0");
  assert.equal(decodeGatewayWalletReadback(readback("25000000")).usdMicros, "25000000");
  assert.equal(decodeGatewayWalletReadback(readback("9223372036854775807")).usdMicros, "9223372036854775807");
  for (const invalid of ["-1", "01", "1.5", "", " 1"]) {
    assert.throws(() => decodeGatewayWalletReadback(readback(invalid)), /invalid_gateway_wallet_readback/, `accepted ${invalid}`);
  }
});

test("Cloud usage summary retains exact legal int64 money while refusing unsafe numeric counts", () => {
  const readback = { totalRequests: "7", totalInputTokens: "70", totalOutputTokens: "14", totalTokens: "84", totalActualCostUSDMicros: "9223372036854775807" };
  assert.equal(decodeGatewayUsageSummaryReadback(readback).totalActualCostUsdMicros, "9223372036854775807");
  assert.equal(decodeGatewayUsageSummaryReadback({ ...readback, totalActualCostUSDMicros: "9007199254740993" }).totalActualCostUsdMicros, "9007199254740993");
  assert.throws(() => decodeGatewayUsageSummaryReadback({ ...readback, totalRequests: "9007199254740993" }), /invalid_gateway_usage_summary_requests/);
});
