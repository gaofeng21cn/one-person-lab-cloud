import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import test from "node:test";

import {
  createOperatorOidcClient,
  createOperatorService,
  deleteOperatorOidcClient,
  deleteOperatorService,
  formatDynamicServiceLabel,
  formatUsageDurationCompact,
  getOperatorServicesUsageSummary,
  listOperatorOidcClients,
  listOperatorServiceUsageUsers,
  listOperatorServices,
  rotateOperatorOidcClientSecret,
  rotateOperatorServiceTelemetryToken,
  setOperatorServiceAccountAccess,
  upsertOperatorOidcClient,
  upsertOperatorService
} from "../../apps/console-ui/src/api/admin-services-api.ts";

const response = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" }
  });

test("formatDynamicServiceLabel prefers explicit displayName, normalizes brand casing, and humanizes snake_case service IDs", () => {
  assert.equal(formatDynamicServiceLabel("mailx_mcp", "MailX 远程 MCP"), "MailX 远程 MCP");
  assert.equal(formatDynamicServiceLabel("mailx_web", "Mailx Web"), "MailX Web");
  assert.equal(formatDynamicServiceLabel("companion_mesh", "Netfleet Cloud"), "NetFleet Cloud");
  assert.equal(formatDynamicServiceLabel("mailx_mcp", "   "), "MailX MCP");
  assert.equal(formatDynamicServiceLabel("opl_turn_p2p"), "OPL TURN P2P");
  assert.equal(formatDynamicServiceLabel("llm_gateway"), "LLM Gateway");
  assert.equal(formatDynamicServiceLabel("custom_sso_ui"), "Custom SSO UI");
  assert.equal(formatDynamicServiceLabel(""), "未命名服务");
});

test("formatUsageDurationCompact formats seconds into compact human durations", () => {
  assert.equal(formatUsageDurationCompact(0), "");
  assert.equal(formatUsageDurationCompact(undefined), "");
  assert.equal(formatUsageDurationCompact(45), "45s");
  assert.equal(formatUsageDurationCompact(900), "15m");
  assert.equal(formatUsageDurationCompact(15120), "4.2h");
  assert.equal(formatUsageDurationCompact(36000), "10h");
});

test("Operator service catalog, usage telemetry, and OIDC client API routes hit canonical BFF endpoints with CSRF and Idempotency-Key", async (t) => {
  const calls: Array<{ path: string; method: string; csrf?: string; idem?: string; body?: unknown }> = [];
  t.mock.method(globalThis, "fetch", async (input: string, options?: RequestInit) => {
    const headers = (options?.headers || {}) as Record<string, string>;
    calls.push({
      path: String(input),
      method: options?.method || "GET",
      csrf: headers["X-CSRF-Token"],
      idem: headers["Idempotency-Key"],
      body: typeof options?.body === "string" ? JSON.parse(options.body) : undefined
    });
    if (String(input).startsWith("/api/v2/operator/services/usage-summary") && (options?.method || "GET") === "GET") {
      return response({ windowDays: 90, items: [{ serviceId: "mailx_mcp", entitledUserCount: 3, activeUserCount: 1, entitledUnusedCount: 2, totalAuthEvents: 8, totalSessions: 0, totalClientActiveSeconds: 0, totalHostOnlineSeconds: 0, hasDurationTelemetry: false }] });
    }
    if (String(input).includes("/usage-users?") && (options?.method || "GET") === "GET") {
      return response({ serviceId: "mailx_mcp", windowDays: 30, total: 1, page: 1, pageSize: 50, activeTotal: 1, unusedTotal: 0, allTotal: 1, items: [{ actorId: "43", email: "operator@example.test", displayName: "Operator", segment: "internal_staff", accountStatus: "active", entitled: true, entitlementSource: "explicit_enabled", role: "admin", activeDays: 2, authEvents: 5, grantIssues: 1, oidcLogins: 2, oidcRefreshes: 2, sessionCount: 0, clientActiveSeconds: 0, hostOnlineSeconds: 0 }] });
    }
    if (String(input).includes("/service-entitlements/") && options?.method === "POST") {
      return response({ operationId: "op-ent-1", accountId: "43", serviceId: "mailx_mcp", status: "succeeded", enabled: false, effectiveEnabled: false, role: "user" });
    }
    if (String(input).includes("/link-relay-entitlement") && options?.method === "POST") {
      return response({ operationId: "op-lr-1", accountId: "43", status: "succeeded", linkRelayEnabled: true });
    }
    if (String(input).startsWith("/api/v2/operator/services") && (options?.method || "GET") === "GET") {
      return response({ items: [{ serviceId: "mailx_mcp", displayName: "MailX MCP", enabled: true }] });
    }
    if (String(input).startsWith("/api/v2/operator/services") && options?.method === "DELETE") {
      return response({ operationId: "op-svc-del", serviceId: "mailx_mcp", status: "succeeded", deleted: false, tombstoned: true });
    }
    if (String(input).endsWith("/rotate-telemetry-token")) {
      return response({ operationId: "op-telemetry-rotate", status: "succeeded", entry: { serviceId: "mailx_mcp", hasTelemetryToken: true }, issuedTelemetryToken: "fixture-telemetry-token" });
    }
    if (String(input).startsWith("/api/v2/operator/services")) {
      return response({ operationId: "op-svc-up", status: "succeeded", entry: { serviceId: "mailx_mcp", displayName: "MailX MCP", enabled: true } });
    }
    if (String(input).startsWith("/api/v2/operator/oidc-clients") && (options?.method || "GET") === "GET") {
      return response({ items: [{ clientId: "mailx-web", displayName: "MailX Web", public: false, enabled: true }] });
    }
    if (String(input).endsWith("/rotate-secret")) {
      return response({ operationId: "op-rot", status: "succeeded", client: { clientId: "mailx-web" }, issuedClientSecret: "oplcs_new" });
    }
    if (String(input).startsWith("/api/v2/operator/oidc-clients") && options?.method === "DELETE") {
      return response({ operationId: "op-cli-del", clientId: "mailx-web", status: "succeeded", deleted: true, tombstoned: false });
    }
    return response({ operationId: "op-cli-up", status: "succeeded", client: { clientId: "mailx-web" }, issuedClientSecret: "oplcs_init" }, 201);
  });

  const svcList = await listOperatorServices(true);
  assert.equal(svcList.items.length, 1);

  const usageSum = await getOperatorServicesUsageSummary(90);
  assert.equal(usageSum.windowDays, 90);

  const usageUsers = await listOperatorServiceUsageUsers("mailx_mcp", {
    windowDays: 30,
    usageFilter: "unused",
    segment: "internal_staff",
    hideTestAccounts: true,
    search: "operator"
  });
  assert.equal(usageUsers.items.length, 1);

  await setOperatorServiceAccountAccess("43", "mailx_mcp", false, "revoke_unused", "csrf-1", "idem-ent-1");
  await setOperatorServiceAccountAccess("43", "link_relay", true, "grant_relay", "csrf-1", "idem-ent-2");

  await createOperatorService({
    serviceId: "mailx_mcp",
    displayName: "MailX MCP",
    defaultOrigin: "https://mail.example.test",
    audience: "mailx-mcp",
    admissionMode: "allowlist_only",
    grantCallerAccess: true,
    allowDcr: true,
    dcrAllowedRedirectHosts: ["claude.ai"],
    reason: "onboard_mailx"
  }, "csrf-1", "idem-1");

  await upsertOperatorService("mailx_mcp", {
    displayName: "MailX MCP Updated",
    defaultOrigin: "https://mail.example.test",
    audience: "mailx-mcp",
    admissionMode: "allowlist_only",
    reason: "tighten_policy"
  }, "csrf-1", "idem-2");

  const delSvc = await deleteOperatorService("mailx_mcp", "retire_seed", "csrf-1", "idem-3");
  assert.equal(delSvc.tombstoned, true);

  const telemetry = await rotateOperatorServiceTelemetryToken("mailx_mcp", "configure_reporter", "csrf-1", "idem-telemetry");
  assert.equal(telemetry.issuedTelemetryToken, "fixture-telemetry-token");
  assert.equal(telemetry.entry.hasTelemetryToken, true);
  assert.deepEqual(calls.at(-1)?.body, { reason: "configure_reporter" });

  const cliList = await listOperatorOidcClients({ includeDisabled: true, serviceId: "mailx_mcp", registrationSource: "dcr" });
  assert.equal(cliList.items.length, 1);

  const createdCli = await createOperatorOidcClient({
    clientId: "mailx-web",
    displayName: "MailX Web",
    redirectUris: ["https://mail.example.test/api/v1/auth/oidc/callback"],
    serviceId: "mailx_mcp",
    public: false,
    reason: "create_client"
  }, "csrf-1", "idem-4");
  assert.equal(createdCli.issuedClientSecret, "oplcs_init");

  await upsertOperatorOidcClient("mailx-web", {
    displayName: "MailX Web SSO",
    redirectUris: ["https://mail.example.test/api/v1/auth/oidc/callback"],
    reason: "update_client"
  }, "csrf-1", "idem-5");

  const rotated = await rotateOperatorOidcClientSecret("mailx-web", "periodic_rotation", "csrf-1", "idem-6");
  assert.equal(rotated.issuedClientSecret, "oplcs_new");

  const delCli = await deleteOperatorOidcClient("mailx-web", "remove_client", "csrf-1", "idem-7");
  assert.equal(delCli.deleted, true);

  assert.deepEqual(
    calls.map((c) => `${c.method} ${c.path}`),
    [
      "GET /api/v2/operator/services?includeDisabled=true",
      "GET /api/v2/operator/services/usage-summary?windowDays=90",
      "GET /api/v2/operator/services/mailx_mcp/usage-users?windowDays=30&usageFilter=unused&segment=internal_staff&hideTestAccounts=true&search=operator&page=1&pageSize=50",
      "POST /api/v2/operator/accounts/43/service-entitlements/mailx_mcp",
      "POST /api/v2/operator/accounts/43/link-relay-entitlement",
      "POST /api/v2/operator/services",
      "PUT /api/v2/operator/services/mailx_mcp",
      "DELETE /api/v2/operator/services/mailx_mcp",
      "POST /api/v2/operator/services/mailx_mcp/rotate-telemetry-token",
      "GET /api/v2/operator/oidc-clients?includeDisabled=true&serviceId=mailx_mcp&registrationSource=dcr",
      "POST /api/v2/operator/oidc-clients",
      "PUT /api/v2/operator/oidc-clients/mailx-web",
      "POST /api/v2/operator/oidc-clients/mailx-web/rotate-secret",
      "DELETE /api/v2/operator/oidc-clients/mailx-web"
    ]
  );
  const createSvcCall = calls.find((c) => c.method === "POST" && c.path === "/api/v2/operator/services");
  assert.equal((createSvcCall?.body as Record<string, unknown>)?.grantCallerAccess, true);
  for (const mutating of calls.filter((c) => c.method !== "GET")) {
    assert.equal(mutating.csrf, "csrf-1");
    assert.ok(mutating.idem?.startsWith("idem-"));
  }
});

test("Wave 1 UI de-hardcoding guard: zero hardcoded companion service IDs across Console UI sources", () => {
  const uiRoot = path.resolve(import.meta.dirname, "../../apps/console-ui/src");
  const guardedFiles = [
    "app/console-controller-types.ts",
    "app/use-operator-account-controller.ts",
    "components/admin/AdminAccountInspector.tsx",
    "pages/DesktopCapabilitiesPage.tsx",
    "pages/AdminPages.tsx",
    "pages/AdminServiceOidcManager.tsx"
  ];
  for (const rel of guardedFiles) {
    const src = readFileSync(path.join(uiRoot, rel), "utf8");
    assert.equal(
      src.includes("netfleet_cloud"),
      false,
      `${rel} must not hardcode companion service ID netfleet_cloud`
    );
    assert.equal(
      src.includes("presentServiceName"),
      false,
      `${rel} must not retain hardcoded presentServiceName dictionary`
    );
    assert.equal(
      src.includes("serviceEntitlementMeta"),
      false,
      `${rel} must not retain hardcoded serviceEntitlementMeta switch`
    );
  }
});
