import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { afterEach, test } from "node:test";

import { decodeSource } from "../../apps/console-ui/src/api/dtos.ts";
import {
  getAnnouncements,
  getBillingReceipts,
  getGatewayAccountUsageSummary,
  getGatewayWallet
} from "../../apps/console-ui/src/api/console-read-api.ts";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

// #840: the Console session must read the BFF owner surfaces, never the
// retired Control Plane routes that answer it with 401. These are the same
// decisions the readers use, so a future edit that swaps either side fails here
// instead of only on an installed product.
test("every customer read requests a BFF owner route", async () => {
  const requested: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const path = String(input);
    requested.push(path);
    const json = (body: unknown) => new Response(JSON.stringify(body), {
      status: 200,
      headers: { "content-type": "application/json" }
    });
    if (path.startsWith("/api/v2/wallet")) {
      return json({
        source: "gateway",
        status: "available",
        currency: "USD",
        balanceUSDMicros: "25000000",
        fetchedAt: "2026-10-18T00:00:00Z"
      });
    }
    if (path.startsWith("/api/v2/usage/summary")) {
      return json({
        totalRequests: "1",
        totalInputTokens: "1",
        totalOutputTokens: "1",
        totalTokens: "3",
        totalActualCostUSDMicros: "1000"
      });
    }
    return json({
      source: "gateway",
      status: "empty",
      available: true,
      fetchedAt: "2026-10-18T00:00:00Z",
      data: { items: [], page: 1, pageSize: 20, total: 0 }
    });
  }) as typeof fetch;

  await getGatewayWallet();
  await getGatewayAccountUsageSummary();
  await getAnnouncements();

  assert.deepEqual(requested, [
    "/api/v2/wallet",
    "/api/v2/usage/summary?period=month",
    "/api/v2/announcements?page=1&pageSize=20"
  ]);
  for (const route of requested) assert.match(route, /^\/api\/v2\//);
});

// The personal historical fee records of a retired account have no owner that
// serves them any more. The Console refuses the read before it reaches the
// network instead of asking a route that no longer exists, and never answers
// with an empty bill list that reads as "no bills".
test("the Console refuses the retired personal billing history", async () => {
  const requested: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    requested.push(String(input));
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  assert.throws(() => getBillingReceipts(), /historical_billing_not_served/);
  assert.deepEqual(requested, [], "the refused read must not reach the network");
});

test("the announcement reader uses the BFF owner route and no other", async () => {
  const requested: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    requested.push(String(input));
    return new Response(JSON.stringify({
      source: "gateway",
      status: "empty",
      available: true,
      fetchedAt: "2026-10-18T00:00:00Z",
      data: { items: [], page: 1, pageSize: 20, total: 0 }
    }), { status: 200, headers: { "content-type": "application/json" } });
  }) as typeof fetch;

  await getAnnouncements();
  assert.deepEqual(requested, ["/api/v2/announcements?page=1&pageSize=20"]);
});

// The Control Plane withdrew its package-pricing catalog and preview in the
// R6 slice: the Resource Catalog prices new resources. The Console must not
// ask the retired routes for a price again.
test("the launch controller no longer reads the retired package pricing routes", () => {
  const controller = readFileSync(
    new URL("../../apps/console-ui/src/app/use-workspace-launch-controller.ts", import.meta.url),
    "utf8"
  );
  const readApi = readFileSync(
    new URL("../../apps/console-ui/src/api/console-read-api.ts", import.meta.url),
    "utf8"
  );

  for (const retired of ["/api/pricing/catalog", "/api/pricing/preview", "getPricingCatalog", "previewPricing", "packagePricingReadPlan"]) {
    assert.equal(controller.includes(retired), false, `the launch controller still reaches ${retired}`);
    assert.equal(readApi.includes(retired), false, `the read API still reaches ${retired}`);
  }
});

test("an unavailable owner answer stays an explicit unavailable source with no data", () => {
  const envelope = decodeSource<unknown>({
    source: "gateway",
    status: "unavailable",
    available: false,
    fetchedAt: "2026-10-18T00:00:00Z",
    reasonCode: "gateway_unavailable"
  });

  assert.equal(envelope.status, "unavailable");
  if (envelope.status !== "unavailable") throw new Error("expected an unavailable source envelope");
  assert.equal(envelope.available, false);
  assert.equal(envelope.reasonCode, "gateway_unavailable");
  assert.equal("data" in envelope, false);
});

test("the Console source has no baked identity switch left", () => {
  const readApi = readFileSync(
    new URL("../../apps/console-ui/src/api/console-read-api.ts", import.meta.url),
    "utf8"
  );

  assert.equal(readApi.includes("cloudIdentity"), false, "the read API still reads a baked identity");
  assert.equal(readApi.includes("VITE_CONSOLE_IDENTITY"), false, "the read API still reads a legacy build flag");
});


test("Workspace offers preserve owner-fixed pairs and exact full USD micros", async () => {
  const { listAvailableComputePlans } = await import("../../apps/console-ui/src/api/workspaces-api.ts");
  const offer = { storagePlanId: "disk-owned-pair", storageName: "Included disk", storageCapacityGiB: 10, pricePolicyVersionId: "price-exact", monthlyUSDMicros: "9007199254740993" };
  globalThis.fetch = (async () => new Response(JSON.stringify({ items: [{ id: "compute-opaque", name: "Basic", workspaceOffers: [offer] }] }), { headers: { "content-type": "application/json" } })) as typeof fetch;
  assert.deepEqual((await listAvailableComputePlans())[0].workspaceOffers, [offer]);
  for (const invalid of [
    { ...offer, monthlyUSDMicros: 52580000 }, { ...offer, monthlyUSDMicros: "-1" },
    { ...offer, monthlyUSDMicros: "9223372036854775808" }, { ...offer, storageCapacityGiB: 0 },
    { ...offer, pricePolicyVersionId: "" }, { ...offer, storagePlanId: "" }
  ]) {
    globalThis.fetch = (async () => new Response(JSON.stringify({ items: [{ workspaceOffers: [invalid] }] }))) as typeof fetch;
    await assert.rejects(listAvailableComputePlans(), /invalid_workspace_offer/);
  }
  globalThis.fetch = (async () => new Response(JSON.stringify({ items: [{ workspaceOffers: [offer, offer] }] }))) as typeof fetch;
  await assert.rejects(listAvailableComputePlans(), /invalid_workspace_offer/);
});

test("Workspace projection keeps exact plan references without inventing financial facts", async () => {
  const { projectCustomerWorkspace } = await import("../../apps/console-ui/src/api/workspaces-api.ts");
  const workspace = projectCustomerWorkspace({ id: "workspace-1", name: "Workspace", computePlanId: "compute-opaque", storagePlanId: "disk-opaque", status: "active", deliveryModel: "agent_saas", resourceReadiness: "ready", applicationAvailability: "available", createdAt: "2026-11-12T00:00:00Z", updatedAt: "2026-11-12T00:00:00Z", version: "1" });
  assert.equal(workspace.computePlanId, "compute-opaque");
  assert.equal(workspace.storagePlanId, "disk-opaque");
  assert.equal(workspace.totalUsdMicros, undefined);
  assert.equal(workspace.autoRenew, undefined);
});
