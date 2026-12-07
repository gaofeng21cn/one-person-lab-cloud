import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import type { BrowserContext, Page } from "playwright";
import type { OperatorRuntimeObservationsDTO, WorkspaceLaunchRecoveryDTO } from "../apps/console-ui/src/api/dtos.ts";
import { launchBrowser } from "./launch-browser.ts";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const NOW = "2026-07-19T12:00:00Z";
export const viteClientWithoutHmrTransport = `
const styles = new Map();
export class ErrorOverlay extends HTMLElement {}
export function createHotContext() {
  return {
    data: {}, accept() {}, acceptExports() {}, decline() {}, dispose() {}, invalidate() {},
    off() {}, on() {}, prune() {}, send() {}
  };
}
export function injectQuery(url) { return url; }
export function updateStyle(id, content) {
  let style = styles.get(id);
  if (!style) {
    style = document.createElement("style");
    style.setAttribute("data-vite-dev-id", id);
    document.head.appendChild(style);
    styles.set(id, style);
  }
  style.textContent = content;
}
export function removeStyle(id) {
  const style = styles.get(id);
  if (!style) return;
  style.remove();
  styles.delete(id);
}
`;
export const CONSOLE_DEMO_CREDENTIALS = Object.freeze({
  customer: Object.freeze({ email: "fixture@example.com", password: "fixture-password" }),
  admin: Object.freeze({ email: "operator@example.com", password: "operator-password" })
});
const WORKSPACE_PASSWORDS = Object.freeze({
  "ws-1": "fixture-workspace-password",
  "ws-2": "fixture-second-workspace-password"
});
const WORKSPACE_KEYS = Object.freeze({
  "9": "sk-fixture-workspace-key",
  "19": "sk-fixture-second-workspace-key"
});
const GENERAL_KEY = "sk-fixture-general-key";
const WORKSPACE_IMAGE_DIGEST = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const WORKSPACE_IMAGE = `registry.example.invalid/opl/workspace@${WORKSPACE_IMAGE_DIGEST}`;
const VIEWPORTS = Object.freeze({
  desktop: Object.freeze({ width: 1440, height: 1024 }),
  mobile: Object.freeze({ width: 390, height: 844 })
});
const CUSTOMER_ROUTES = Object.freeze([
  "/login",
  "/console/overview",
  "/console/workspaces",
  "/console/workspaces/new",
  "/console/workspaces/ws-1",
  "/console/workspaces/ws-2",
  "/console/api",
  "/console/api/usage",
  "/console/api/keys",
  "/console/billing",
  "/console/announcements"
]);

function fixtureIdentity(role = "customer") {
  const operator = role === "operator";
  return {
    authenticated: true,
    role,
    accountId: operator ? "acct-operator" : "acct-1",
    consoleUserId: operator ? "user-operator" : "user-customer",
    sub2apiUserId: operator ? "10" : "9",
    email: operator ? CONSOLE_DEMO_CREDENTIALS.admin.email : CONSOLE_DEMO_CREDENTIALS.customer.email
  };
}

export function createConsoleFixtureSession() {
  return {
    authenticated: false,
    role: "customer",
    accountId: "",
    consoleUserId: "",
    sub2apiUserId: "",
    email: ""
  };
}

function authenticateFixtureSession(session, role) {
  Object.assign(session, fixtureIdentity(role));
}

function clearFixtureSession(session) {
  Object.assign(session, createConsoleFixtureSession());
}

function source(data, name = "control-plane", status = "available") {
  return { source: name, status, available: true, fetchedAt: NOW, data };
}

function parseFixturePagination(url: URL, defaultPage = 1, defaultPageSize = 20) {
  const rawPage = Number(url.searchParams.get("page"));
  const rawPageSize = Number(url.searchParams.get("pageSize"));
  const page = Number.isInteger(rawPage) && rawPage > 0 ? rawPage : defaultPage;
  const pageSize = Number.isInteger(rawPageSize) && rawPageSize > 0 ? rawPageSize : defaultPageSize;
  return { page, pageSize };
}

function operatorRuntimeObservations(): OperatorRuntimeObservationsDTO {
  return {
    ownershipScope: "workspaces_and_retained_operations",
    observedAt: NOW, ready: true, businessTotal: 1, observedTotal: 1,
    runningCount: 1, suspendedCount: 0, pendingCount: 0, attentionCount: 0, unmatchedCount: 0,
    items: [{ workspaceId: "ws-1", runtimeId: "runtime-fixture", objectRef: "object-fixture", businessState: "running", desiredState: "running", observedState: "running", ownership: "verified", status: "running" }]
  };
}

function operatorHealth() {
  const { items: _items, ...runtime } = operatorRuntimeObservations();
  return {
    gateway: source({ ready: true }, "sub2api"), ledger: source({ ready: true }, "ledger"),
    fabric: source({ ready: true, observedWorkspaces: 1 }, "fabric"),
    runtime: source(runtime, "fabric")
  };
}

function unavailable(name) {
  const normalizedName = name.trim().toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_+|_+$/g, "") || "unknown";
  return { source: name, status: "unavailable", available: false, fetchedAt: NOW, reasonCode: `${normalizedName}_unavailable` };
}

function gatewayKey(id = "11", name = "General fixture key", input = {}, identity = {}) {
  const kind = identity.kind || (Object.hasOwn(WORKSPACE_KEYS, id) ? "workspace" : "general");
  return {
    id, name, kind, status: "active",
    groupId: input.groupId || "101", ipWhitelist: input.ipWhitelist || [], ipBlacklist: input.ipBlacklist || [],
    quotaUsdMicros: input.quotaUsdMicros ?? 10_000_000, quotaUsedUsdMicros: 250_000,
    todayActualCostUsdMicros: input.todayActualCostUsdMicros ?? 10_000, totalActualCostUsdMicros: input.totalActualCostUsdMicros ?? 250_000,
    rateLimit5hUsdMicros: input.rateLimit5hUsdMicros || 0, rateLimit1dUsdMicros: input.rateLimit1dUsdMicros || 0,
    rateLimit7dUsdMicros: input.rateLimit7dUsdMicros || 0,
    usage5hUsdMicros: 0, usage1dUsdMicros: 10_000, usage7dUsdMicros: 25_000, currentConcurrency: 0,
    expiresAt: "2026-08-18T12:00:00.000Z", lastUsedAt: NOW, lastUsedIp: "127.0.0.1", createdAt: NOW, updatedAt: NOW,
    manageable: kind === "general", deletable: kind === "general",
    ownerAccountId: identity.ownerAccountId || "acct-1",
    secret: identity.secret || WORKSPACE_KEYS[id] || GENERAL_KEY
  };
}

function gatewayKeyView(key) {
  return Object.fromEntries(Object.entries(key).filter(([field]) => !["ownerAccountId", "secret"].includes(field)));
}

function allGatewayKeys(state) {
  return [...state.keys, ...state.workspaceKeys];
}

function findGatewayKey(state, keyId, accountId) {
  return allGatewayKeys(state).find((key) => key.id === keyId && key.ownerAccountId === accountId);
}

function allocateGatewayKeyId(state) {
  while (allGatewayKeys(state).some((key) => key.id === String(state.nextKeyId))) state.nextKeyId += 1;
  const keyId = String(state.nextKeyId);
  state.nextKeyId += 1;
  return keyId;
}

function workspace(id = "ws-1") {
  if (id === "ws-2") {
    return {
      id, ownerAccountId: "acct-1", ownerUserId: "user-customer", state: "running",
      createdAt: "2026-07-15T00:00:00Z", updatedAt: NOW, name: "Second Workspace",
      url: "https://workspace.example.invalid/w/ws-2/", packageId: "pro", storageGb: 100,
      autoRenew: false, priceVersion: "pilot-usd-2026-07-v1", currency: "USD", totalUsdMicros: 240_080_000,
      periodStart: "2026-07-15T00:00:00Z", paidThrough: "2026-08-15T00:00:00Z",
      renewalStatus: "manual", workspaceApiKeyId: "19"
    };
  }
  return {
    id: "ws-1", ownerAccountId: "acct-1", ownerUserId: "user-customer", state: "running",
    createdAt: "2026-07-01T00:00:00Z", updatedAt: NOW, name: "Pilot Workspace",
    url: "https://workspace.example.invalid/w/ws-1/", packageId: "basic", storageGb: 10,
    autoRenew: false, priceVersion: "pilot-usd-2026-07-v1", currency: "USD", totalUsdMicros: 52_580_000,
    periodStart: "2026-07-01T00:00:00Z", paidThrough: "2026-08-01T00:00:00Z",
    renewalStatus: "manual", workspaceApiKeyId: "9"
  };
}

function billingReceipt() {
  return {
    receiptId: "receipt-fixture", type: "billing.workspace_purchased.v1", status: "succeeded",
    workspaceId: "ws-1", createdAt: NOW, resourceType: "workspace", resourceId: "ws-1",
    priceVersion: "pilot-usd-2026-07-v1", currency: "USD", periodStart: "2026-07-01T00:00:00Z",
    paidThrough: "2026-08-01T00:00:00Z", totalUsdMicros: 52_580_000
  };
}

function billingSettlementDay(offset: number) {
  const date = new Date(NOW);
  date.setUTCDate(date.getUTCDate() - offset);
  return date.toISOString().slice(0, 10);
}

function billingSettlementTrend() {
  const days = Array.from({ length: 14 }, (_, index) => {
    const offset = 13 - index;
    const date = billingSettlementDay(offset);
    // 近 3 天有一笔开通扣款，昨天有一笔关联退款
    const charged = offset === 2 ? 52_580_000 : 0;
    const refunded = offset === 1 ? 3_000_000 : 0;
    return { date, chargedUsdMicros: charged, refundedUsdMicros: refunded, netUsdMicros: charged - refunded, chargeCount: charged ? 1 : 0, refundCount: refunded ? 1 : 0 };
  });
  const chargedUsdMicros = days.reduce((total, day) => total + day.chargedUsdMicros, 0);
  const refundedUsdMicros = days.reduce((total, day) => total + day.refundedUsdMicros, 0);
  return {
    timezone: "Asia/Shanghai",
    asOf: NOW,
    windowStart: `${days[0].date}T00:00:00+08:00`,
    windowEnd: `${billingSettlementDay(-1)}T00:00:00+08:00`,
    days,
    chargedUsdMicros,
    refundedUsdMicros,
    netUsdMicros: chargedUsdMicros - refundedUsdMicros,
    settledCount: days.filter((day) => day.chargeCount + day.refundCount > 0).length,
    inFlightCount: 0,
    unconfirmedCount: 0,
    unattributedCount: 0,
    outOfWindowCount: 0,
    complete: true
  };
}

function operatorAccount(accountId, status, overrides = {}) {
  const disabled = status === "disabled";
  const userId = overrides.sub2apiUserId || (disabled ? "11" : "9");
  const email = overrides.email || (disabled ? "stopped@example.com" : "pilot@example.com");
  const displayName = overrides.displayName ?? (disabled ? "Stopped Demo" : "Pilot Customer");
  const segment = overrides.segment ?? "external_commercial";
  return {
    accountId, consoleUserId: overrides.consoleUserId || (disabled ? "user-stopped" : "user-customer"), role: "owner", sub2apiUserId: userId, email, ...(displayName ? { displayName } : {}), status,
    workspacePurchaseEnabled: overrides.workspacePurchaseEnabled ?? (!disabled && segment === "external_commercial"),
    workspacePurchaseExplicit: overrides.workspacePurchaseExplicit ?? false,
    linkRelayEnabled: overrides.linkRelayEnabled ?? (!disabled && (segment === "external_commercial" || segment === "internal_staff")),
    linkRelayExplicit: overrides.linkRelayExplicit ?? false,
    segment,
    segmentExplicit: overrides.segmentExplicit ?? true,
    billingGroup: overrides.billingGroup ?? "",
    classificationNotes: overrides.classificationNotes ?? "",
    cloudAdoption: overrides.cloudAdoption ?? "cloud_activated",
    gatewayIdentity: source({ userId, email, ...(displayName ? { displayName } : {}), status }, "sub2api"),
    wallet: source({ userId, currency: "USD", usdMicros: disabled ? "0" : "50000000", status: "active" }, "sub2api"),
    keyCount: source(disabled ? 0 : 2, "sub2api"),
    usage: source({ todayActualCostUsdMicros: disabled ? 0 : 10_000, totalActualCostUsdMicros: disabled ? 0 : 25_000 }, "sub2api"),
    workspaceCount: source(disabled ? 0 : 1)
  };
}

function operatorWorkspaceFor(currentWorkspace) {
  return {
    workspace: source(currentWorkspace, "workspace"),
    tenant: source({ id: "tenant-fixture" }, "workspace"),
    createdBy: source({ id: currentWorkspace.ownerUserId }, "workspace"),
    resourcesReadback: source({
      resourceSetId: "set-" + currentWorkspace.id, workspaceId: currentWorkspace.id, outcome: "confirmed",
      absenceConfirmed: false, observedAt: NOW, resourceVersion: "fixture"
    }, "fabric"),
    resources: [{
      workspace: source({ id: currentWorkspace.id, name: currentWorkspace.name }, "workspace"),
      resourceType: source("compute", "fabric"), providerId: source("ins-fixture", "fabric"),
      status: source("running", "fabric"), lastReadAt: source(NOW, "fabric"),
      operationRef: source("workspace-launch:fixture", "workspace"), receiptRef: source("receipt-fixture", "fabric")
    }]
  };
}

function operatorWorkspace() {
  return operatorWorkspaceFor(workspace());
}

function sourceForState(state, data, name) {
  if (state.sourceState === "error") return null;
  if (state.sourceState === "unavailable") return unavailable(name);
  if (state.sourceState === "empty") return source(data, name, "empty");
  return source(data, name);
}

function demoAnnouncement(id = "announcement-demo-1") {
  return {
    id,
    title: "OPL Cloud 演示环境已就绪",
    body: "这是 localhost 内存数据，用于查看公告、已读状态和 Console 信息层级。",
    status: "published",
    startsAt: NOW,
    publishedAt: NOW,
    createdAt: NOW,
    updatedAt: NOW,
    read: false
  };
}

export function createServiceTelemetryFixture(services) {
  const rotations = new Map();
  return (serviceId, idempotencyKey, reason) => {
    const previous = rotations.get(idempotencyKey);
    if (previous) {
      return previous.serviceId === serviceId && previous.reason === reason
        ? { status: 200, body: previous.result }
        : { status: 409, body: { error: "idempotency_conflict" } };
    }
    const service = services.find((entry) => entry.serviceId === serviceId);
    if (!service) return { status: 404, body: { error: "service_not_found" } };
    if (!service.enabled) return { status: 422, body: { error: "service_disabled" } };
    Object.assign(service, { hasTelemetryToken: true, configSource: "database" });
    const result = { operationId: `demo-telemetry-${rotations.size + 1}`, status: "succeeded", entry: { ...service } };
    rotations.set(idempotencyKey, { serviceId, reason, result });
    return { status: 200, body: { ...result, issuedTelemetryToken: `fixture-telemetry-${rotations.size}` } };
  };
}

export function createConsoleFixtureState({ faultInjection = true, seedDemoData = false } = {}) {
  const services = [{
    serviceId: "demo_service", displayName: "Demo Service", description: "",
    defaultOrigin: "https://companion.example.invalid", audience: "demo-service",
    admissionMode: "allowlist_only", homepageUrl: "", iconKey: "globe",
    showInConsole: false, allowDcr: false, dcrAllowedRedirectHosts: [],
    enabled: true, hasTelemetryToken: false, sortOrder: 10, configSource: "env_seed"
  }];
  return {
    ...createConsoleFixtureSession(),
    sourceState: "available",
    services, rotateTelemetry: createServiceTelemetryFixture(services),
    keys: seedDemoData ? [gatewayKey()] : [],
    workspaceKeys: [
      gatewayKey("9", "Workspace Key", {}, { kind: "workspace", ownerAccountId: "acct-1", secret: WORKSPACE_KEYS["9"] }),
      gatewayKey("19", "Workspace Key", {}, { kind: "workspace", ownerAccountId: "acct-1", secret: WORKSPACE_KEYS["19"] })
    ],
    nextKeyId: 12,
    gatewayWriteResults: new Map(),
    announcementCreateWriteResults: new Map(),
    announcementPublishWriteResults: new Map(),
    announcementWithdrawWriteResults: new Map(),
    workspaces: [workspace(), workspace("ws-2")],
    workspacePasswords: new Map(Object.entries(WORKSPACE_PASSWORDS)),
    workspaceCredentialVersions: new Map(Object.keys(WORKSPACE_PASSWORDS).map((workspaceId) => [workspaceId, 1])),
    announcements: seedDemoData ? [demoAnnouncement()] : [],
    faultInjection,
    operatorAccounts: [operatorAccount("acct-1", "active"), operatorAccount("acct-2", "disabled")],
    gatewayWrites: new Set(), walletWrites: new Set(), lostGatewayResponses: new Set(), lostWalletResponses: new Set(),
    walletAttempts: new Map(), walletWriteResults: new Map(), walletRecords: new Map(),
    announcementCreateWrites: new Set(),
    announcementPublishWrites: new Set(), announcementWithdrawWrites: new Set(),
    announcementCreateAttempts: new Map(),
    announcementPublishAttempts: new Map(), announcementWithdrawAttempts: new Map(),
    lostAnnouncementCreateResponses: new Set(),
    lostAnnouncementPublishResponses: new Set(), lostAnnouncementWithdrawResponses: new Set(),
    announcementReadbackStatuses: new Map(),
    operatorDisableWrites: new Set(),
    gatewayMutationWrites: new Set(), gatewayActions: [], revealCalls: new Map(), emptyGatewayReadbacks: 0,
    runtimeReads: new Map(), workspaceSecretReads: new Map(), workspaceDetailReads: new Map(), workspaceListReads: [],
    customerRoutes: new Set(),
    operatorPageReads: [],
    unexpectedApi: [], externalRequests: 0, pageErrors: [], consoleErrors: [], expectedNetworkConsoleErrors: [], expectedConsole404s: new Map<string, number>(), dialogMessages: []
  };
}

async function defaultServerFactory() {
  const { createServer } = await import("vite");
  const server = await createServer({
    root: ROOT,
    configFile: resolve(ROOT, "vite.config.ts"),
    ...(process.env.OPL_VITE_CACHE_DIR ? { cacheDir: process.env.OPL_VITE_CACHE_DIR } : {}),
    logLevel: "silent",
    server: { host: "127.0.0.1", port: 0, strictPort: true }
  });
  await server.listen();
  const address = server.httpServer?.address();
  if (!address || typeof address === "string") throw new Error("console_browser_server_address_missing");
  return { origin: `http://127.0.0.1:${address.port}`, close: () => server.close() };
}

async function defaultBrowserFactory() {
  return launchBrowser({ headless: true });
}

async function fulfillJson(route, payload, status = 200, headers = {}) {
  await route.fulfill({
    status,
    contentType: "application/json",
    headers,
    body: JSON.stringify(payload)
  });
}

function recordWriteAttempt(writes, attempts, identity) {
  writes.add(identity);
  attempts.set(identity, (attempts.get(identity) || 0) + 1);
}

// The Console has one track: every read and write is addressed to the owner
// through the BFF's /api/v2/ surface. The fake serves that surface and nothing
// else - a route the retired Control Plane used to own is not stubbed here
// either, so a Console that still asks for one is caught instead of answered.
const CLOUD_OPERATOR_READS = new Set([
  "/api/v2/operator/overview",
  "/api/v2/operator/accounts",
  "/api/v2/operator/workspaces",
  "/api/v2/operator/workspaces/ws-1",
  "/api/v2/operator/announcements",
  "/api/v2/operator/health",
  "/api/v2/operator/runtime-observations",
  "/api/v2/operator/software-packages"
]);

// cloudSessionPayload is the session the BFF reports to the Console.
function cloudSessionPayload(state) {
  const operator = state.role === "operator";
  return {
    actorId: operator ? "user-operator" : "user-customer",
    tenantId: operator ? "acct-operator" : "acct-1",
    displayName: state.email,
    role: operator ? "admin" : "owner",
    permissions: operator ? ["createPublisherNamespace"] : [],
    csrfToken: "csrf-fixture",
    expiresAt: "2099-01-01T00:00:00Z"
  };
}

// ownerWorkspace projects a fixture Workspace into the Workspace owner's own
// projection. The owner publishes no plan fields of its own, so the Console
// renders what the owner names and nothing else.
function ownerWorkspace(workspace) {
  return {
    id: workspace.id,
    status: workspace.state === "running" ? "active" : workspace.state,
    computePlanId: workspace.packageId,
    storagePlanId: `${workspace.packageId}-storage`,
    createdAt: workspace.createdAt,
    updatedAt: workspace.updatedAt,
    name: workspace.name,
    accessUrl: workspace.url,
    currentPeriodEnd: workspace.paidThrough,
    deliveryModel: "agent_saas",
    resourceReadiness: "ready",
    applicationAvailability: "available"
  };
}

// personalGatewayKey is the Gateway owner's own readback for one Key.
function personalGatewayKey(key) {
  return {
    id: key.id,
    name: key.name,
    kind: key.kind,
    status: key.status,
    groupId: key.groupId,
    manageable: key.manageable,
    deletable: key.deletable,
    ipWhitelist: key.ipWhitelist,
    ipBlacklist: key.ipBlacklist,
    quotaUSDMicros: String(key.quotaUsdMicros),
    quotaUsedUSDMicros: String(key.quotaUsedUsdMicros),
    todayActualCostUSDMicros: String(key.todayActualCostUsdMicros ?? 10_000),
    totalActualCostUSDMicros: String(key.totalActualCostUsdMicros ?? 250_000),
    rateLimit5hUSDMicros: String(key.rateLimit5hUsdMicros),
    rateLimit1dUSDMicros: String(key.rateLimit1dUsdMicros),
    rateLimit7dUSDMicros: String(key.rateLimit7dUsdMicros),
    usage5hUSDMicros: String(key.usage5hUsdMicros),
    usage1dUSDMicros: String(key.usage1dUsdMicros),
    usage7dUSDMicros: String(key.usage7dUsdMicros),
    currentConcurrency: key.currentConcurrency,
    lastUsedAt: key.lastUsedAt,
    lastUsedIp: key.lastUsedIp,
    expiresAt: key.expiresAt,
    createdAt: key.createdAt,
    updatedAt: key.updatedAt
  };
}

function personalGatewaySecret(key) {
  return { key: personalGatewayKey(key), secret: key.secret };
}

function personalGatewayUsage() {
  return {
    items: [{
      apiKeyId: "11",
      requestId: "request-fixture",
      createdAt: NOW,
      model: "gpt-5-mini",
      inboundEndpoint: "https://gateway.medopl.com/v1",
      requestType: "chat",
      inputTokens: "120",
      outputTokens: "36",
      cacheCreationTokens: "24",
      cacheReadTokens: "8",
      actualCostUSDMicros: "30000",
      durationMs: "860",
      firstTokenMs: "140"
    }, {
      apiKeyId: "11",
      requestId: "request-null-latency",
      createdAt: "2026-07-29T22:00:00Z",
      model: "gpt-5-mini",
      inboundEndpoint: "https://gateway.medopl.com/v1",
      requestType: "chat",
      inputTokens: "48",
      outputTokens: "12",
      cacheCreationTokens: "0",
      cacheReadTokens: "0",
      actualCostUSDMicros: "9000"
    }],
    total: "2",
    page: 1,
    pageSize: 20,
    pages: 1
  };
}

export async function apiFixture(route, state, session = state) {
  const request = route.request();
  const url = new URL(request.url());
  const path = url.pathname;
  const method = request.method();
  if (method === "GET" && CLOUD_OPERATOR_READS.has(path)) state.operatorPageReads.push(path + url.search);

  // The BFF owns the session. The Console authenticates on /api/v2/auth/ and
  // reads its session back on /api/v2/auth/session.
  if (path === "/api/v2/auth/context" && method === "GET") {
    return fulfillJson(route, { csrfToken: "csrf-fixture" });
  }
  if (path === "/api/v2/auth/login" && method === "POST") {
    const input = request.postDataJSON();
    const role = input.username === CONSOLE_DEMO_CREDENTIALS.customer.email && input.password === CONSOLE_DEMO_CREDENTIALS.customer.password
      ? "customer"
      : input.username === CONSOLE_DEMO_CREDENTIALS.admin.email && input.password === CONSOLE_DEMO_CREDENTIALS.admin.password
        ? "operator"
        : "";
    if (!role) return fulfillJson(route, { error: "invalid_credentials" }, 401);
    authenticateFixtureSession(session, role);
    return fulfillJson(route, cloudSessionPayload(session));
  }
  if (path === "/api/v2/auth/session" && method === "GET") {
    if (!session.authenticated) return fulfillJson(route, { error: "not_authenticated" }, 401);
    return fulfillJson(route, cloudSessionPayload(session));
  }
  if (path === "/api/v2/auth/passkeys/login/options" && method === "POST") {
    return fulfillJson(route, { rpId: "localhost", publicKey: { challenge: "Y2hhbGxlbmdl", rpId: "localhost", allowCredentials: [], userVerification: "preferred" } });
  }
  if (path === "/api/v2/auth/passkeys" && method === "GET") {
    if (!session.authenticated) return fulfillJson(route, { error: "not_authenticated" }, 401);
    return fulfillJson(route, { enabled: true, rpId: "localhost", userHandle: "b3BsLWFjdG9yOmFjdG9yLTE", items: [] });
  }
  if (path === "/api/v2/auth/logout" && method === "POST") {
    clearFixtureSession(session);
    return fulfillJson(route, { ok: true });
  }
  if (!session.authenticated) return fulfillJson(route, { error: "not_authenticated" }, 401);
  if (path.startsWith("/api/v2/operator/") || path.startsWith("/api/v2/admin/")) {
    if (session.role !== "operator") return fulfillJson(route, { error: "operator_required" }, 403);
  }

  // The Gateway owner answers the customer's own Gateway reads.
  if (path === "/api/v2/wallet" && method === "GET") {
    return fulfillJson(route, { source: "gateway", status: "available", currency: "USD", balanceUSDMicros: "50000000", fetchedAt: NOW });
  }
  if (path === "/api/v2/runtime/features" && method === "GET") {
    return fulfillJson(route, {
      features: {
        gateway_api_keys: true,
        usage_archive_export: false,
        billing_and_receipts: true,
        workspaces_and_agents: true,
        agent_publishing: true,
        runtime_catalog_management: true,
        oidc_provider: true,
        oidc_dynamic_registration: true,
        companion_service_grants: true,
        agent_local_credentials: true,
        restricted_software_delivery: true,
        link_relay_entitlements: true,
        announcements: true,
        tenant_governance: true,
        system_self_update: true
      },
      entries: []
    });
  }
  if (path === "/api/v2/account/entitlements" && method === "GET") {
    const { actorId, tenantId } = cloudSessionPayload(session);
    return fulfillJson(route, {
      actorId,
      hasWorkspaceTenant: Boolean(tenantId),
      linkRelay: { available: true, enabled: false },
      services: { available: true, items: [] },
      softwarePackages: { available: true, catalogConfigured: false, items: [] }
    });
  }
  if (path === "/api/v2/tenant/transactions" && method === "GET") {
    return fulfillJson(route, { items: [] });
  }
  if (path === "/api/v2/tenant/transactions/trend" && method === "GET") {
    const periodStart = "2026-07-06T00:00:00Z";
    return fulfillJson(route, {
      tenantId: cloudSessionPayload(session).tenantId,
      periodStart,
      periodEnd: NOW,
      days: Array.from({ length: 14 }, (_, index) => ({
        date: new Date(Date.parse(periodStart) + index * 86_400_000).toISOString().slice(0, 10),
        confirmedChargeUSDMicros: "0", confirmedRefundUSDMicros: "0"
      })),
      unknownChargeUSDMicros: "0", unknownRefundUSDMicros: "0",
      requestedChargeUSDMicros: "0", requestedRefundUSDMicros: "0"
    });
  }
  if (path === "/api/v2/tenant/wallet" && method === "GET") {
    return fulfillJson(route, { source: "gateway", status: "available", currency: "USD", balanceUSDMicros: "50000000", fetchedAt: NOW });
  }
  if (path === "/api/v2/usage/summary" && method === "GET") {
    return fulfillJson(route, {
      totalRequests: "1",
      totalInputTokens: "10",
      totalOutputTokens: "2",
      totalTokens: "12",
      totalActualCostUSDMicros: "25000"
    });
  }
  if (path === "/api/v2/gateway/endpoint" && method === "GET") {
    return fulfillJson(route, source({ baseUrl: "https://gateway.medopl.com/v1" }, "gateway"));
  }
  if (path === "/api/v2/gateway/groups" && method === "GET") {
    return fulfillJson(route, {
      items: [
        { id: "101", name: "General group", description: "fixture group", platform: "openai", rateMultiplier: 1, subscriptionType: "standard", status: "active" },
        { id: "202", name: "priority", description: "fixture priority group", platform: "anthropic", rateMultiplier: 1, subscriptionType: "standard", status: "active" }
      ],
      total: 2
    });
  }
  if (path === "/api/v2/gateway/balance-history" && method === "GET") {
    const { page, pageSize } = parseFixturePagination(url);
    return fulfillJson(route, source({
      items: [{ type: "balance", valueUsdMicros: "1000000", status: "used", usedAt: NOW, createdAt: NOW }],
      total: 1,
      page,
      pageSize,
      pages: 1
    }, "gateway"));
  }
  const gatewayKeyListMatch = path === "/api/v2/gateway/keys" && method === "GET";
  if (gatewayKeyListMatch) {
    const { page, pageSize } = parseFixturePagination(url);
    const owned = state.keys.filter((item) => item.ownerAccountId === session.accountId);
    if (state.sourceState === "unavailable") {
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return fulfillJson(route, { error: "gateway_key_read_unavailable" }, 503);
    }
    if (state.sourceState === "error") {
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return fulfillJson(route, { error: "gateway_key_read_failed" }, 500);
    }
    const items = owned.slice((page - 1) * pageSize, (page - 1) * pageSize + pageSize);
    if (!items.length) state.emptyGatewayReadbacks += 1;
    return fulfillJson(route, { items: items.map(personalGatewayKey), total: String(owned.length), page, pageSize, pages: Math.max(1, Math.ceil(owned.length / pageSize)) });
  }
  if (path === "/api/v2/gateway/keys" && method === "POST") {
    const idempotencyKey = request.headers()["idempotency-key"] || "";
    if (!idempotencyKey) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
    const input = request.postDataJSON();
    const existing = state.gatewayWriteResults.get(idempotencyKey);
    if (existing) return fulfillJson(route, existing, 200);
    const keyId = allocateGatewayKeyId(state);
    const key = gatewayKey(keyId, input.name, {
      groupId: input.groupId,
      quotaUsdMicros: input.quotaUSDMicros === undefined ? undefined : Number(input.quotaUSDMicros),
      ipWhitelist: input.ipWhitelist,
      ipBlacklist: input.ipBlacklist
    }, { ownerAccountId: session.accountId, secret: `sk-fixture-created-${keyId}` });
    state.keys.push(key);
    const readback = personalGatewayKey(key);
    state.gatewayWriteResults.set(idempotencyKey, readback);
    state.gatewayWrites.add(`gateway-key:${idempotencyKey}`);
    if (state.faultInjection && !state.lostGatewayResponses.has(idempotencyKey)) {
      state.lostGatewayResponses.add(idempotencyKey);
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return route.abort("failed");
    }
    return fulfillJson(route, readback, 200);
  }
  const gatewayKeyMatch = path.match(/^\/api\/v2\/gateway\/keys\/([^/]+)$/);
  if (gatewayKeyMatch) {
    const key = findGatewayKey(state, decodeURIComponent(gatewayKeyMatch[1]), session.accountId);
    if (!key) {
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return fulfillJson(route, { error: "gateway_key_not_found" }, 404);
    }
    if (method === "GET") return fulfillJson(route, personalGatewayKey(key));
    if (method === "PATCH") {
      const idempotencyKey = request.headers()["idempotency-key"] || "";
      if (!idempotencyKey) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
      const input = request.postDataJSON();
      if (input.name !== undefined && input.name !== key.name) { key.name = input.name; state.gatewayActions.push("edit"); }
      if (input.groupId !== undefined && input.groupId !== key.groupId) { key.groupId = input.groupId; state.gatewayActions.push("group"); }
      if (input.quotaUSDMicros !== undefined) key.quotaUsdMicros = Number(input.quotaUSDMicros);
      if (input.expiresAt !== undefined) key.expiresAt = input.expiresAt ? new Date(input.expiresAt).toISOString() : null;
      if (input.clearExpiresAt) key.expiresAt = null;
      if (input.resetQuota) { key.quotaUsedUsdMicros = 0; state.gatewayActions.push("quota-reset"); }
      if (input.resetRateLimitUsage) { key.usage5hUsdMicros = 0; key.usage1dUsdMicros = 0; key.usage7dUsdMicros = 0; state.gatewayActions.push("rate-reset"); }
      if (input.enabled !== undefined) { key.status = input.enabled ? "active" : "disabled"; state.gatewayActions.push(input.enabled ? "enable" : "disable"); }
      const readback = personalGatewayKey(key);
      state.gatewayWriteResults.set(idempotencyKey, readback);
      state.gatewayMutationWrites.add(`gateway-key:${idempotencyKey}`);
      return fulfillJson(route, readback);
    }
    if (method === "DELETE") {
      const idempotencyKey = request.headers()["idempotency-key"] || "";
      if (!idempotencyKey) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
      state.keys = state.keys.filter((item) => item.id !== key.id);
      state.gatewayActions.push("delete");
      state.gatewayMutationWrites.add(`gateway-key-delete:${idempotencyKey}`);
      return fulfillJson(route, { operationId: `gateway-key-delete-${key.id}`, kind: "revoke_key", status: "succeeded" });
    }
  }
  const gatewayKeyRevealMatch = path.match(/^\/api\/v2\/gateway\/keys\/([^/]+)\/reveal$/);
  if (gatewayKeyRevealMatch && method === "POST") {
    const key = findGatewayKey(state, decodeURIComponent(gatewayKeyRevealMatch[1]), session.accountId);
    if (!key) return fulfillJson(route, { error: "gateway_key_not_found" }, 404);
    state.revealCalls.set(key.id, (state.revealCalls.get(key.id) || 0) + 1);
    return fulfillJson(route, personalGatewaySecret(key));
  }
  const gatewayKeyUsageMatch = path.match(/^\/api\/v2\/gateway\/keys\/([^/]+)\/usage$/);
  if ((path === "/api/v2/gateway/usage" || gatewayKeyUsageMatch) && method === "GET") {
    return fulfillJson(route, personalGatewayUsage());
  }
  const gatewayKeyUsageSummaryMatch = path.match(/^\/api\/v2\/gateway\/keys\/([^/]+)\/usage-summary$/);
  if ((path === "/api/v2/gateway/usage-summary" || gatewayKeyUsageSummaryMatch) && method === "GET") {
    return fulfillJson(route, {
      totalRequests: "1",
      totalInputTokens: "10",
      totalOutputTokens: "2",
      totalTokens: "12",
      totalActualCostUSDMicros: "25000"
    });
  }

  // The catalog owners publish what the launch page offers. The purchase entry
  // is retired on this track, so the fake publishes an empty catalog.
  if (path === "/api/v2/capability-versions" && method === "GET") return fulfillJson(route, { items: [] });
  if (path === "/api/v2/catalog/runtime-versions" && method === "GET") return fulfillJson(route, { items: [] });
  if (path === "/api/v2/catalog/compute-plans" && method === "GET") return fulfillJson(route, { items: [] });
  if (path === "/api/v2/catalog/storage-plans" && method === "GET") return fulfillJson(route, { items: [] });
  if (path === "/api/v2/catalog/models" && method === "GET") return fulfillJson(route, { items: [] });

  // The Workspace owner publishes the Workspaces it owns.
  if (path === "/api/v2/workspaces" && method === "GET") {
    const owned = state.workspaces.filter((item) => item.ownerAccountId === session.accountId);
    state.workspaceListReads.push({ limit: Number(url.searchParams.get("limit") || 0), count: owned.length });
    return fulfillJson(route, { items: owned.map(ownerWorkspace) });
  }
  const workspaceMatch = path.match(/^\/api\/v2\/workspaces\/([^/]+)$/);
  if (workspaceMatch && method === "GET") {
    const currentWorkspace = state.workspaces.find((item) => item.id === decodeURIComponent(workspaceMatch[1]) && item.ownerAccountId === session.accountId);
    if (!currentWorkspace) return fulfillJson(route, { error: "workspace_not_found" }, 404);
    state.workspaceDetailReads.set(currentWorkspace.id, (state.workspaceDetailReads.get(currentWorkspace.id) || 0) + 1);
    return fulfillJson(route, ownerWorkspace(currentWorkspace));
  }
  const workspaceDeletionMatch = path.match(/^\/api\/v2\/workspaces\/([^/]+)\/deletion$/);
  if (workspaceDeletionMatch && method === "GET") return fulfillJson(route, null);
  const workspaceCredentialMatch = path.match(/^\/api\/v2\/workspaces\/([^/]+)\/application-credentials\/reveal$/);
  if (workspaceCredentialMatch && method === "POST") {
    const workspaceId = decodeURIComponent(workspaceCredentialMatch[1]);
    if (!state.workspaces.some((item) => item.id === workspaceId && item.ownerAccountId === session.accountId)) {
      return fulfillJson(route, { error: "workspace_not_found" }, 404);
    }
    const password = state.workspacePasswords.get(workspaceId);
    if (!password) return fulfillJson(route, { error: "runtime_credentials_unavailable" }, 503);
    state.workspaceSecretReads.set(workspaceId, (state.workspaceSecretReads.get(workspaceId) || 0) + 1);
    return fulfillJson(route, { workspaceId, runtimeInstanceId: `runtime-${workspaceId}`, username: "opl", password });
  }
  const deliveryMatch = path.match(/^\/api\/v2\/delivery\/([^/]+)$/);
  if (deliveryMatch && method === "GET") {
    const workspaceId = decodeURIComponent(deliveryMatch[1]);
    const currentWorkspace = state.workspaces.find((item) => item.id === workspaceId && item.ownerAccountId === session.accountId);
    if (!currentWorkspace) return fulfillJson(route, { error: "workspace_not_found" }, 404);
    return fulfillJson(route, {
      workspaceId,
      workspace: {
        owner: "workspace", state: "ready",
        details: { computePlanId: currentWorkspace.packageId, storagePlanId: `${currentWorkspace.packageId}-storage`, resourceReadiness: "READY", capabilityVersion: "capability-fixture-v1" }
      },
      serve: {
        owner: "serve", state: "active",
        details: { deploymentId: `deployment-${workspaceId}`, capabilityVersionId: "capability-fixture-v1", accessUrl: currentWorkspace.url, accessAuthenticationMode: "workspace_credentials", applicationCredentialsAvailable: true }
      },
      capabilityVersion: {
        owner: "capability", state: "ready",
        details: { capabilityVersionId: "capability-fixture-v1", artifactDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", artifactRepository: "registry.example.invalid/opl/agent", deploymentDescriptorDigest: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", buildJobId: `build-${workspaceId}` }
      },
      build: {
        owner: "build", state: "succeeded",
        details: { buildId: `build-${workspaceId}`, stage: "published", artifactDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", operationId: `operation-${workspaceId}` }
      }
    });
  }
  const workspaceSubscriptionMatch = path.match(/^\/api\/v2\/workspaces\/([^/]+)\/subscription$/);  if (workspaceSubscriptionMatch && method === "GET") {
    const workspaceId = decodeURIComponent(workspaceSubscriptionMatch[1]);
    const currentWorkspace = state.workspaces.find((item) => item.id === workspaceId && item.ownerAccountId === session.accountId);
    if (!currentWorkspace) return fulfillJson(route, { error: "subscription_not_found" }, 404);
    return fulfillJson(route, {
      id: `sub-${workspaceId}`,
      workspaceId,
      currentPeriodStart: currentWorkspace.periodStart,
      currentPeriodEnd: currentWorkspace.paidThrough,
      periodMonths: 1,
      status: "active",
      createdAt: currentWorkspace.createdAt,
      provenance: "quoted",
      acceptedQuoteId: "quote-fixture",
      refundPolicyVersionId: "refund-fixture",
      retentionPolicyVersionId: "retention-fixture",
      refundTerms: "fixture refund terms",
      retentionTerms: "fixture retention terms",
      renewalMode: "manual",
      renewalSettingsVersion: "1",
      version: "1",
      currentPricePolicyVersionId: "policy-fixture",
      currentMonthlyUSDMicros: String(currentWorkspace.totalUsdMicros)
    });
  }
  const workspaceTransactionsMatch = path.match(/^\/api\/v2\/workspaces\/([^/]+)\/transactions$/);
  if (workspaceTransactionsMatch && method === "GET") {
    return fulfillJson(route, { items: [], total: 0, page: 1, pageSize: 20, pages: 1 });
  }

  // The Gateway owner publishes the announcements the customer reads.
  if (path === "/api/v2/announcements" && method === "GET") {
    const { page, pageSize } = parseFixturePagination(url);
    const start = (page - 1) * pageSize;
    const data = {
      items: state.announcements.slice(start, start + pageSize),
      total: state.announcements.length,
      page,
      pageSize
    };
    return fulfillJson(route, source(data, "gateway", state.announcements.length ? "available" : "empty"));
  }
  const announcementReadMatch = path.match(/^\/api\/v2\/announcements\/([^/]+)\/read$/);
  if (announcementReadMatch && method === "POST") {
    const announcement = state.announcements.find((item) => item.id === decodeURIComponent(announcementReadMatch[1]));
    if (!announcement) return fulfillJson(route, { error: "announcement_not_found" }, 404);
    announcement.read = true;
    return fulfillJson(route, { ok: true });
  }

  // The operator surfaces the Console reads.
  if (path === "/api/v2/operator/overview" && method === "GET") {
    const commercial = state.operatorAccounts.filter((item) => (item.segment || "external_commercial") === "external_commercial");
    const unclassified = state.operatorAccounts.filter((item) => item.segment === "unclassified");
    const unclassifiedWithBalanceCount = unclassified.filter((item) => item.wallet?.available && Number(item.wallet.data.usdMicros) > 0).length;
    const internalAndTestCount = state.operatorAccounts.filter((item) => item.segment === "internal_staff" || item.segment === "sandbox_test").length;
    const otherCount = state.operatorAccounts.filter((item) => item.segment === "other" || item.segment === "sandbox_test" || item.segment === "unclassified").length;
    return fulfillJson(route, source({
      accounts: source({
        total: commercial.length,
        active: commercial.filter((item) => item.status === "active").length,
        disabled: commercial.filter((item) => item.status !== "active").length,
        scope: "external_commercial",
        totalGatewayUsers: state.operatorAccounts.length,
        unclassifiedCount: unclassified.length,
        unclassifiedWithBalanceCount,
        internalAndTestCount,
        otherCount
      }),
      wallet: source({ currency: "USD", usdMicros: "50000000" }, "gateway"),
      keys: source({ total: state.keys.length }),
      usage: source({ todayActualCostUsdMicros: 10_000, totalActualCostUsdMicros: 25_000 }),
      workspaces: source({ total: state.workspaces.length }),
      resources: source({ total: state.workspaces.length }),
      reconciliation: source({ total: 0 }),
      health: source(operatorHealth(), "gateway+workspace+fabric+ledger")
    }, "gateway"));
  }
  if (path === "/api/v2/operator/accounts" && method === "GET") {
    const { page, pageSize } = parseFixturePagination(url);
    const segment = url.searchParams.get("segment") || "";
    const search = (url.searchParams.get("search") || "").trim().toLowerCase();
    const summary = {
      externalCommercialCount: state.operatorAccounts.filter((item) => (item.segment || "external_commercial") === "external_commercial").length,
      unclassifiedCount: state.operatorAccounts.filter((item) => item.segment === "unclassified").length,
      internalStaffCount: state.operatorAccounts.filter((item) => item.segment === "internal_staff").length,
      sandboxTestCount: state.operatorAccounts.filter((item) => item.segment === "sandbox_test").length,
      otherCount: state.operatorAccounts.filter((item) => item.segment === "other").length,
      unclassifiedWithBalanceCount: state.operatorAccounts.filter((item) => item.segment === "unclassified" && item.wallet?.available && Number(item.wallet.data.usdMicros) > 0).length,
      totalGatewayUsers: state.operatorAccounts.length
    };
    const matched = state.operatorAccounts.filter((item) => {
      const itemSegment = item.segment || "external_commercial";
      if (segment === "external_commercial" && itemSegment !== "external_commercial") return false;
      if (segment === "unclassified" && itemSegment !== "unclassified") return false;
      if (segment === "other" && itemSegment !== "other" && itemSegment !== "sandbox_test" && itemSegment !== "unclassified") return false;
      if (segment === "internal_and_test" && itemSegment !== "internal_staff" && itemSegment !== "sandbox_test") return false;
      if (segment === "internal_staff" && itemSegment !== "internal_staff") return false;
      if (segment === "sandbox_test" && itemSegment !== "sandbox_test") return false;
      if (search && ![item.email, item.accountId, item.sub2apiUserId].some((v) => String(v || "").toLowerCase().includes(search))) return false;
      return true;
    });
    const items = matched.slice((page - 1) * pageSize, (page - 1) * pageSize + pageSize);
    return fulfillJson(route, source({ items, total: matched.length, page, pageSize, summary }));
  }
  if (path === "/api/v2/operator/accounts" && method === "POST") {
    const idempotencyKey = request.headers()["idempotency-key"] || "";
    if (!idempotencyKey) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
    const input = request.postDataJSON();
    const accountId = `acct-${state.operatorAccounts.length + 1}`;
    const segment = input.segment || (input.admission === "gateway_only" ? "unclassified" : "external_commercial");
    const account = operatorAccount(accountId, "active", {
      email: input.email,
      segment,
      cloudAdoption: input.admission === "gateway_only" ? "gateway_only_unactivated" : "cloud_activated"
    });
    state.operatorAccounts.push(account);
    state.operatorDisableWrites.add(`operator-provision:${idempotencyKey}`);
    return fulfillJson(route, {
      operationId: `operator-provision-${idempotencyKey}`,
      accountId,
      owner: "operator",
      kind: "provision_account",
      resourceId: accountId,
      status: "succeeded",
      stage: "succeeded"
    }, 202);
  }
  const accountClassMatch = path.match(/^\/api\/v2\/operator\/accounts\/([^/]+)\/classification$/);
  if (accountClassMatch && method === "PUT") {
    const actorId = decodeURIComponent(accountClassMatch[1]);
    const input = request.postDataJSON();
    const target = state.operatorAccounts.find((item) => item.sub2apiUserId === actorId || item.accountId === actorId);
    if (!target) return fulfillJson(route, { error: "account_not_found" }, 404);
    target.segment = input.segment;
    target.segmentExplicit = true;
    target.billingGroup = input.billingGroup || "";
    target.classificationNotes = input.notes || "";
    if (!target.workspacePurchaseExplicit) target.workspacePurchaseEnabled = input.segment === "external_commercial";
    if (!target.linkRelayExplicit) target.linkRelayEnabled = input.segment === "external_commercial" || input.segment === "internal_staff";
    return fulfillJson(route, {
      operationId: `classification-${actorId}`,
      accountId: target.accountId,
      actorId: target.sub2apiUserId,
      segment: target.segment,
      billingGroup: target.billingGroup,
      status: "succeeded"
    });
  }
  if (path === "/api/v2/operator/accounts/classifications/batch" && method === "POST") {
    const input = request.postDataJSON();
    const updatedAccountIds: string[] = [];
    for (const actorId of input.actorIds || []) {
      const target = state.operatorAccounts.find((item) => item.sub2apiUserId === actorId || item.accountId === actorId);
      if (target) {
        target.segment = input.segment;
        target.segmentExplicit = true;
        target.billingGroup = input.billingGroup || "";
        if (!target.workspacePurchaseExplicit) target.workspacePurchaseEnabled = input.segment === "external_commercial";
        if (!target.linkRelayExplicit) target.linkRelayEnabled = input.segment === "external_commercial" || input.segment === "internal_staff";
        updatedAccountIds.push(target.accountId);
      }
    }
    return fulfillJson(route, {
      operationId: "batch-classification-fixture",
      updatedCount: updatedAccountIds.length,
      skippedCount: 0,
      updatedAccountIds,
      segment: input.segment,
      status: "succeeded"
    });
  }
  const accountEnrollMatch = path.match(/^\/api\/v2\/operator\/accounts\/([^/]+)\/enroll$/);
  if (accountEnrollMatch && method === "POST") {
    const actorId = decodeURIComponent(accountEnrollMatch[1]);
    const input = request.postDataJSON();
    const target = state.operatorAccounts.find((item) => item.sub2apiUserId === actorId || item.accountId === actorId);
    if (!target) return fulfillJson(route, { error: "account_not_found" }, 404);
    target.segment = input.segment;
    target.segmentExplicit = true;
    target.cloudAdoption = "cloud_activated";
    target.tenantId = target.tenantId || `tenant-${target.sub2apiUserId}`;
    target.tenantStatus = "active";
    target.walletBindingActive = true;
    if (!target.workspacePurchaseExplicit) target.workspacePurchaseEnabled = input.segment === "external_commercial";
    return fulfillJson(route, {
      operationId: `enroll-${actorId}`,
      accountId: target.accountId,
      actorId: target.sub2apiUserId,
      tenantId: target.tenantId,
      segment: target.segment,
      cloudAdoption: "cloud_activated",
      walletBindingActive: true,
      status: "succeeded"
    });
  }
  if (path === "/api/v2/operator/workspaces" && method === "GET") {
    if (state.sourceState === "unavailable") {
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return fulfillJson(route, { error: "operator_workspaces_unavailable" }, 503);
    }
    if (state.sourceState === "error") {
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return fulfillJson(route, { error: "operator_workspaces_failed" }, 500);
    }
    const { page, pageSize } = parseFixturePagination(url);
    if (state.sourceState === "empty") {
      return fulfillJson(route, source({ items: [], total: 0, page, pageSize }, "gateway", "empty"));
    }
    const items = state.workspaces.slice((page - 1) * pageSize, (page - 1) * pageSize + pageSize);
    return fulfillJson(route, source({ items: items.map(operatorWorkspaceFor), total: state.workspaces.length, page, pageSize }));
  }
  const operatorWorkspaceMatch = path.match(/^\/api\/v2\/operator\/workspaces\/([^/]+)$/);
  if (operatorWorkspaceMatch && method === "GET") {
    const currentWorkspace = state.workspaces.find((item) => item.id === decodeURIComponent(operatorWorkspaceMatch[1]));
    if (!currentWorkspace) return fulfillJson(route, { error: "workspace_not_found" }, 404);
    return fulfillJson(route, source(operatorWorkspaceFor(currentWorkspace)));
  }
  if (path === "/api/v2/operator/announcements" && method === "GET") {
    const { page, pageSize } = parseFixturePagination(url);
    // The owner's own list is the authoritative readback of every announcement
    // status the administrator has seen.
    for (const item of state.announcements) {
      const statuses = state.announcementReadbackStatuses.get(item.id) || new Set();
      statuses.add(item.status);
      state.announcementReadbackStatuses.set(item.id, statuses);
    }
    const start = (page - 1) * pageSize;
    const data = {
      items: state.announcements.slice(start, start + pageSize),
      total: state.announcements.length,
      page,
      pageSize
    };
    return fulfillJson(route, source(data, "gateway", state.announcements.length ? "available" : "empty"));
  }
  if (path === "/api/v2/operator/health" && method === "GET") {
    return fulfillJson(route, source(operatorHealth(), "gateway"));
  }
  if (path === "/api/v2/operator/runtime-observations" && method === "GET") {
    return fulfillJson(route, source(operatorRuntimeObservations(), "gateway"));
  }
  if (path === "/api/v2/operator/services" && method === "GET") {
    return fulfillJson(route, { items: state.services });
  }
  if (path === "/api/v2/operator/services/usage-summary" && method === "GET") {
    return fulfillJson(route, { items: [], windowDays: Number(url.searchParams.get("windowDays") || "30") });
  }
  if (path === "/api/v2/operator/oidc-clients" && method === "GET") {
    return fulfillJson(route, { items: [] });
  }
  const telemetryMatch = /^\/api\/v2\/operator\/services\/([^/]+)\/rotate-telemetry-token$/.exec(path);
  if (telemetryMatch && method === "POST") {
    const key = request.headers()["idempotency-key"];
    if (request.headers()["x-csrf-token"] !== "csrf-fixture") return fulfillJson(route, { error: "invalid_csrf" }, 403);
    if (!key) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
    const result = state.rotateTelemetry(decodeURIComponent(telemetryMatch[1]), key, request.postDataJSON().reason);
    return fulfillJson(route, result.body, result.status, { "cache-control": "private, no-store" });
  }
  if (path === "/api/v2/operator/software-packages" && method === "GET") {
    return fulfillJson(route, source({ configured: true, items: [] }, "gateway"));
  }
  if (path === "/api/v2/admin/system/update-status" && method === "GET") {
    return fulfillJson(route, {
      currentVersion: "v0.1.32",
      currentSha: "61a9a7b3492ef75b74ce8fbe83a46d618cbcda0f",
      buildType: "release",
      updateMode: "readonly",
      latestVersion: "v0.1.32",
      hasUpdate: false,
      cached: false,
      needRestart: false,
      backupAvailable: false,
      rollbackVersions: [],
      upgradeCommandHint: "gh workflow run install-upgrade.yml --repo gaofeng21cn/opl-instance-medopl --ref main -f installation_mode=upgrade -f release_tag=v0.1.32"
    });
  }
  if (path === "/api/v2/admin/announcements" && method === "POST") {
    const idempotencyKey = request.headers()["idempotency-key"] || "";
    if (!idempotencyKey) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
    const input = request.postDataJSON();
    // The announcement owner publishes. There is no draft command on this track:
    // the create command is the publish command.
    const announcement = {
      id: `announcement-${idempotencyKey}`,
      title: input.title,
      body: input.body,
      status: "published",
      // The owner publishes the schedule the administrator sent, so the
      // announcement's own times are the command's own times.
      ...(input.startsAt ? { startsAt: input.startsAt } : {}),
      ...(input.endsAt ? { endsAt: input.endsAt } : {}),
      publishedAt: NOW,
      createdAt: NOW,
      updatedAt: NOW,
      read: false
    };
    // The owner records one announcement per command, so a retried command
    // does not publish a second row.
    if (!state.announcements.some((item) => item.id === announcement.id)) state.announcements.push(announcement);
    state.announcementCreateWrites.add(`announcement-create:${idempotencyKey}`);
    state.announcementCreateAttempts.set(`announcement-create:${idempotencyKey}`, (state.announcementCreateAttempts.get(`announcement-create:${idempotencyKey}`) || 0) + 1);
    state.announcementCreateWriteResults.set(announcement.id, announcement);
    if (state.faultInjection && !state.lostAnnouncementCreateResponses.has(idempotencyKey)) {
      state.lostAnnouncementCreateResponses.add(idempotencyKey);
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return route.abort("failed");
    }
    return fulfillJson(route, announcement, 202);
  }
  const announcementWithdrawMatch = path.match(/^\/api\/v2\/admin\/announcements\/([^/]+)\/withdraw$/);
  if (announcementWithdrawMatch && method === "POST") {
    const idempotencyKey = request.headers()["idempotency-key"] || "";
    if (!idempotencyKey) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
    const announcement = state.announcements.find((item) => item.id === decodeURIComponent(announcementWithdrawMatch[1]));
    if (!announcement) return fulfillJson(route, { error: "announcement_not_found" }, 404);
    announcement.status = "withdrawn";
    announcement.updatedAt = NOW;
    state.announcementWithdrawWrites.add(`announcement-withdraw:${idempotencyKey}`);
    state.announcementWithdrawAttempts.set(`announcement-withdraw:${idempotencyKey}`, (state.announcementWithdrawAttempts.get(`announcement-withdraw:${idempotencyKey}`) || 0) + 1);
    state.announcementWithdrawWriteResults.set(announcement.id, announcement);
    if (state.faultInjection && !state.lostAnnouncementWithdrawResponses.has(idempotencyKey)) {
      state.lostAnnouncementWithdrawResponses.add(idempotencyKey);
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return route.abort("failed");
    }
    return fulfillJson(route, announcement, 202);
  }
  if (path === "/api/v2/admin/tenants" && method === "GET") {
    return fulfillJson(route, {
      items: state.operatorAccounts.map((account) => ({
        id: account.accountId,
        name: account.email,
        status: account.status === "disabled" ? "suspended" : "active",
        assetCustodyStatus: "tenant_owned",
        createdAt: NOW,
        updatedAt: NOW
      })),
      nextCursor: undefined
    });
  }
  if (path === "/api/v2/admin/receipts" && method === "GET") {
    const digestFilter = url.searchParams.get("artifactDigest") || "";
    const receipts = [
      {
        id: "receipt-fixture-wallet-1",
        kind: "gateway_wallet_adjustment",
        owner: "gateway",
        operationId: "wallet-adjustment-fixture",
        outcome: "confirmed",
        evidenceSummary: "Gateway admin wallet recharge confirmed (+$5.00).",
        createdAt: NOW
      },
      {
        id: "receipt-fixture-release-1",
        kind: "deployment",
        owner: "control-plane",
        artifactDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
        workflowRunId: "run-demo-1001",
        outcome: "confirmed",
        evidenceSummary: "Runtime release verified and live on instance.",
        createdAt: NOW
      }
    ].filter((item) => !digestFilter || item.artifactDigest === digestFilter);
    return fulfillJson(route, { items: receipts });
  }
  const receiptDetailMatch = path.match(/^\/api\/v2\/admin\/receipts\/([^/]+)$/);
  if (receiptDetailMatch && method === "GET") {
    const receiptId = decodeURIComponent(receiptDetailMatch[1]);
    if (receiptId === "receipt-fixture-wallet-1") {
      return fulfillJson(route, {
        id: "receipt-fixture-wallet-1",
        kind: "gateway_wallet_adjustment",
        owner: "gateway",
        operationId: "wallet-adjustment-fixture",
        outcome: "confirmed",
        evidenceSummary: "Gateway admin wallet recharge confirmed (+$5.00).",
        createdAt: NOW
      });
    }
    if (receiptId === "receipt-fixture-release-1") {
      return fulfillJson(route, {
        id: "receipt-fixture-release-1",
        kind: "deployment",
        owner: "control-plane",
        artifactDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
        workflowRunId: "run-demo-1001",
        outcome: "confirmed",
        evidenceSummary: "Runtime release verified and live on instance.",
        createdAt: NOW
      });
    }
    return fulfillJson(route, { error: "receipt_not_found" }, 404);
  }
  if (path === "/api/v2/admin/recharge-records" && method === "GET") {
    const tenantId = url.searchParams.get("tenantId") || "";
    if (!tenantId) {
      return fulfillJson(route, { items: Array.from(state.walletRecords.values()) });
    }
    const record = state.walletRecords.get(tenantId);
    return fulfillJson(route, { items: record ? [record] : [] });
  }
  const tenantWalletAdjustmentMatch = path.match(/^\/api\/v2\/admin\/tenants\/([^/]+)\/wallet-adjustments$/);
  if (tenantWalletAdjustmentMatch && method === "POST") {
    const idempotencyKey = request.headers()["idempotency-key"] || "";
    if (!idempotencyKey) return fulfillJson(route, { error: "idempotency_key_required" }, 400);
    const tenantId = decodeURIComponent(tenantWalletAdjustmentMatch[1]);
    state.walletWrites.add(`wallet-adjustment:${idempotencyKey}`);
    state.walletAttempts.set(`wallet-adjustment:${idempotencyKey}`, (state.walletAttempts.get(`wallet-adjustment:${idempotencyKey}`) || 0) + 1);
    state.walletWriteResults.set(`wallet-adjustment:${tenantId}`, {
      operationId: "wallet-adjustment-fixture",
      owner: "gateway",
      kind: "wallet_adjustment",
      resourceId: tenantId,
      status: "succeeded",
      stage: "succeeded",
      requestId: `req-${idempotencyKey}`,
      createdAt: NOW,
      updatedAt: NOW
    });
    state.walletRecords.set(tenantId, {
      id: "wallet-adjustment-fixture",
      kind: "recharge",
      amountUSDMicros: "5000000",
      status: "confirmed",
      actorId: "user-operator",
      reason: "browser retry",
      createdAt: NOW,
      updatedAt: NOW
    });
    if (state.faultInjection && !state.lostWalletResponses.has(idempotencyKey)) {
      state.lostWalletResponses.add(idempotencyKey);
      state.expectedConsole404s.set(path, (state.expectedConsole404s.get(path) || 0) + 1);
      return route.abort("failed");
    }
    return fulfillJson(route, state.walletWriteResults.get(`wallet-adjustment:${tenantId}`), 202);
  }

  state.unexpectedApi.push(`${method} ${path}`);
  return fulfillJson(route, { error: "unexpected_browser_fixture_request" }, 500);
}

async function installFixturePage(page, state, serverOrigin) {
  const fixturePort = new URL(serverOrigin).port;
  page.on("pageerror", (error) => state.pageErrors.push(error.stack || error.message));
  page.on("console", (message) => {
    if (message.type() !== "error") return;
    const text = message.text();
    const location = message.location().url;
    const diagnosticText = location ? `${text} @ ${location}` : text;
    const locationPath = location ? new URL(location).pathname : "";
    // The fake injects failures on purpose: a lost answer, a retired source
    // state and the owner's own not-found answer. The fixture registers the
    // path it failed, and only that path is expected noise.
    const remainingFailures = state.expectedConsole404s.get(locationPath) || 0;
    const expectedFailure = remainingFailures > 0;
    if (expectedFailure) state.expectedConsole404s.set(locationPath, remainingFailures - 1);
    const isInjectedFailure = /^Failed to load resource: (?:net::ERR_FAILED|the server responded with a status of (?:404|500|503))/.test(text);
    if (isInjectedFailure && expectedFailure) {
      state.expectedNetworkConsoleErrors.push(diagnosticText);
    } else {
      state.consoleErrors.push(diagnosticText);
    }
  });
  page.on("dialog", (dialog) => {
    state.dialogMessages.push(dialog.message());
    void dialog.accept();
  });
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    const local = url.hostname === "127.0.0.1" && url.port === fixturePort;
    if (!local) {
      state.externalRequests += 1;
      return route.abort("blockedbyclient");
    }
    if (url.pathname === "/@vite/client") {
      return route.fulfill({ status: 200, contentType: "application/javascript", body: viteClientWithoutHmrTransport });
    }
    if (url.pathname.startsWith("/api/")) return apiFixture(route, state);
    return route.continue();
  });
}

async function waitForText(page, text) {
  const locator = page.getByText(text, { exact: false }).filter({ visible: true }).first();
  try {
    await locator.waitFor({ state: "visible", timeout: 15_000 });
  } catch (error) {
    const diagnostic = await locator.evaluate((element) => {
      const ancestors = [];
      for (let current = element; current && ancestors.length < 12; current = current.parentElement) {
        const style = getComputedStyle(current);
        ancestors.push({ tag: current.tagName, className: current.className, display: style.display, visibility: style.visibility, opacity: style.opacity, width: current.clientWidth, height: current.clientHeight });
      }
      return {
        viewport: { innerWidth, innerHeight, bodyWidth: document.body.clientWidth, rootWidth: document.documentElement.clientWidth },
        ancestors, body: document.body.innerText.slice(0, 1000), path: location.pathname
      };
    }).catch(() => page.evaluate(() => ({
      viewport: { innerWidth, innerHeight, bodyWidth: document.body.clientWidth, rootWidth: document.documentElement.clientWidth },
      body: document.body.innerText.slice(0, 1000), path: location.pathname
    })).catch(() => ({ missing: true })));
    throw new Error(`console_browser_text_hidden:${text}:${JSON.stringify(diagnostic)}`, { cause: error });
  }
}

async function assertNoViewportOverflow(page) {
  const diagnostic = await page.evaluate(() => {
    const overflow = document.documentElement.scrollWidth - document.documentElement.clientWidth;
    const clippedWorkspaceRows = [...document.querySelectorAll(".workspace-list > a")]
      .map((element) => {
        const rect = element.getBoundingClientRect();
        return { left: Math.round(rect.left), right: Math.round(rect.right), width: Math.round(rect.width) };
      })
      .filter((item) => item.left < -1 || item.right > innerWidth + 1);
    const ancestors = [];
    for (let element = document.querySelector(".overview-workspace-table table"); element && ancestors.length < 8; element = element.parentElement) {
      const rect = element.getBoundingClientRect();
      const style = getComputedStyle(element);
      ancestors.push({ tag: element.tagName, className: element.className, left: Math.round(rect.left), right: Math.round(rect.right), width: Math.round(rect.width), clientWidth: element.clientWidth, scrollWidth: element.scrollWidth, overflowX: style.overflowX, minWidth: style.minWidth, gridTemplateColumns: style.gridTemplateColumns });
    }
    const offenders = [...document.querySelectorAll("body *")]
      .map((element) => {
        const rect = element.getBoundingClientRect();
        const style = getComputedStyle(element);
        return { tag: element.tagName, className: element.className, left: Math.round(rect.left), right: Math.round(rect.right), width: Math.round(rect.width), scrollWidth: element.scrollWidth, overflowX: style.overflowX, position: style.position };
      })
      .filter((item) => item.right > innerWidth + 1 || item.left < -1)
      .sort((left, right) => right.right - left.right)
      .slice(0, 8);
    return { overflow, path: location.pathname, width: innerWidth, scrollWidth: document.documentElement.scrollWidth, clippedWorkspaceRows, ancestors, offenders };
  });
  if (diagnostic.overflow > 1 || diagnostic.clippedWorkspaceRows.length) {
    throw new Error(`console_browser_viewport_overflow:${JSON.stringify(diagnostic)}`);
  }
}

async function captureFixtureScreenshot(page, screenshotDir, screen, viewportName) {
  if (!screenshotDir) return;
  await mkdir(screenshotDir, { recursive: true });
  const screenshotPath = join(screenshotDir, `fixture-${screen}-${viewportName}.png`);
  await page.screenshot({ path: screenshotPath });
}

const OPERATOR_SPECULATIVE_READS = new Set([
  "/api/v2/operator/overview",
  "/api/v2/operator/accounts?page=1&pageSize=20&segment=external_commercial",
  "/api/v2/operator/software-packages",
  "/api/v2/operator/workspaces?page=1&pageSize=20",
  "/api/v2/operator/announcements?page=1&pageSize=20",
  "/api/v2/operator/health"
]);

function assertOperatorPageReads(state, start, expected) {
  const actual = state.operatorPageReads.slice(start);
  const remaining = [...expected];
  const speculative = new Set<string>();
  for (const read of actual) {
    const index = remaining.indexOf(read.split("?")[0]);
    if (index >= 0) remaining.splice(index, 1);
    else if (OPERATOR_SPECULATIVE_READS.has(read) && !speculative.has(read)) speculative.add(read);
    else throw new Error(`console_browser_unexpected_operator_read:${JSON.stringify({ expected, actual, read })}`);
  }
  if (remaining.length) {
    throw new Error(`console_browser_missing_operator_read:${JSON.stringify({ expected, actual, remaining })}`);
  }
}

// The Console renders exactly one Workspace projection: the one the Workspace
// owner publishes. The retired Control Plane runtime surface is not part of it,
// so its absence is asserted instead of assumed.
async function assertWorkspaceOwnerDetail(page, workspaceId) {
  await page.getByRole("heading", { name: "应用登录凭据", exact: true }).waitFor({ state: "visible" });
  const technical = page.locator("details.workspace-technical-details");
  await technical.locator("summary").click();
  await technical.getByText("工作空间编号", { exact: true }).waitFor({ state: "visible" });
  await technical.getByText(workspaceId, { exact: true }).waitFor({ state: "visible" });
  if (await technical.getByText("Runtime URL", { exact: true }).count()) {
    throw new Error("console_browser_retired_runtime_url_present");
  }
  if (await page.locator(".workspace-access-panel").count()) {
    throw new Error("console_browser_retired_workspace_access_panel_present");
  }
}

// The Workspace owner hands out the application credentials. They live in the
// panel's own state, so the driver reads the value the panel shows, copies it,
// and lets the sixty second countdown take it away again.
async function exerciseWorkspaceCredentials(page, workspaceId) {
  const panel = page.locator("section[aria-label='应用登录凭据']");
  await panel.getByRole("button", { name: "查看登录凭据", exact: true }).click();
  const passwordRow = page.locator(".workspace-credentials-list > div").filter({ hasText: "登录密码" }).first();
  await passwordRow.waitFor({ state: "visible" });
  const password = String(await passwordRow.locator("code").textContent());
  if (!password) throw new Error(`console_browser_workspace_credential_missing:${workspaceId}`);
  await panel.getByRole("button", { name: "复制登录密码", exact: true }).click();
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  if (copied !== password) throw new Error(`console_browser_workspace_credential_copy_failed:${workspaceId}`);
  // The panel counts the sixty seconds down on a one second interval, so the
  // clock has to run the interval instead of jumping over it.
  await page.clock.runFor(60_000);
  await panel.getByRole("button", { name: "查看登录凭据", exact: true }).waitFor({ state: "visible" });
  if (await panel.getByText(password, { exact: true }).count()) {
    throw new Error(`console_browser_workspace_credential_expiry_failed:${workspaceId}`);
  }
  return password;
}

async function exerciseGatewayKeyLifecycle(page, state) {
  await page.getByRole("button", { name: "创建 API 密钥", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "创建 API 密钥", exact: true });
  await dialog.getByLabel("名称").fill("Browser retry key");
  const submit = dialog.getByRole("button", { name: "创建", exact: true });
  await submit.click();
  await page.waitForFunction(() => [...document.querySelectorAll("button")].some((button) => button.textContent?.trim() === "创建" && !button.disabled));
  await submit.click();
  await waitForText(page, "API 密钥已创建");

  const secretStatus = page.locator(".keys-secret");
  await secretStatus.waitFor({ state: "visible" });
  const createdSecret = String(await secretStatus.locator("code").textContent());
  if (!createdSecret) throw new Error("console_browser_created_key_secret_missing");
  await secretStatus.getByRole("button", { name: "复制", exact: true }).click();
  if (await page.evaluate(() => navigator.clipboard.readText()) !== createdSecret) throw new Error("console_browser_created_key_copy_failed");
  await page.clock.fastForward(59_999);
  if (!await secretStatus.getByText(createdSecret, { exact: true }).isVisible()) {
    throw new Error("console_browser_created_key_secret_expired_early");
  }
  await page.clock.fastForward(1);
  if (await secretStatus.count()) {
    throw new Error("console_browser_created_key_secret_expiry_failed");
  }

  let keyRow = page.getByRole("row").filter({ hasText: "Browser retry key" }).first();
  const clickMoreAction = async (name: string) => {
    const moreActions = keyRow.locator("details.key-more-actions");
    if (await moreActions.getAttribute("open") === null) await moreActions.locator("summary").click();
    await moreActions.getByRole("button", { name, exact: true }).click();
  };
  await keyRow.getByRole("button", { name: "显示 API 密钥", exact: true }).click();
  await waitForText(page, createdSecret);
  await keyRow.getByRole("button", { name: "使用说明", exact: true }).click();
  const useDialog = page.getByRole("dialog", { name: "API 密钥使用说明", exact: true });
  const useTechnicalDetails = useDialog.locator("details.key-use-technical-details");
  await useTechnicalDetails.locator("summary").click();
  await useTechnicalDetails.getByText("openai", { exact: true }).waitFor({ state: "visible" });
  await waitForText(useDialog, "https://gateway.medopl.com/v1");
  await waitForText(useDialog, createdSecret);
  await useDialog.getByRole("button", { name: "复制配置", exact: true }).click();
  const copiedConfiguration = await page.evaluate(() => navigator.clipboard.readText());
  for (const value of ["https://gateway.medopl.com/v1", createdSecret]) {
    if (!copiedConfiguration.includes(value)) throw new Error(`console_browser_key_configuration_missing:${value}`);
  }
  await useDialog.getByRole("button", { name: "关闭", exact: true }).last().click();

  await clickMoreAction("编辑");
  const editDialog = page.getByRole("dialog", { name: "编辑 API 密钥", exact: true });
  await editDialog.getByLabel("名称").fill("Browser edited key");
  await editDialog.getByRole("button", { name: "保存", exact: true }).click();
  await waitForText(page, "API 密钥已更新");

  keyRow = page.getByRole("row").filter({ hasText: "Browser edited key" }).first();
  await keyRow.getByRole("button", { name: "密钥详情", exact: true }).click();
  const keyDrawer = page.getByRole("dialog", { name: "API 密钥详情", exact: true });
  await keyDrawer.waitFor({ state: "visible" });
  await keyDrawer.locator(".console-select").getByRole("button").click();
  await page.getByRole("option", { name: "priority", exact: true }).click();
  await waitForText(page, "服务分组已更新");
  await keyDrawer.getByRole("button", { name: "关闭密钥详情", exact: true }).click();
  keyRow = page.getByRole("row").filter({ hasText: "Browser edited key" }).first();
  await clickMoreAction("停用");
  await waitForText(page, "API 密钥已停用");
  keyRow = page.getByRole("row").filter({ hasText: "Browser edited key" }).first();
  await clickMoreAction("启用");
  await waitForText(page, "API 密钥已启用");
  keyRow = page.getByRole("row").filter({ hasText: "Browser edited key" }).first();
  await clickMoreAction("重置配额用量");
  await waitForText(page, "配额用量已重置");
  keyRow = page.getByRole("row").filter({ hasText: "Browser edited key" }).first();
  await clickMoreAction("重置消费限额用量");
  await waitForText(page, "消费限额用量已重置");
  keyRow = page.getByRole("row").filter({ hasText: "Browser edited key" }).first();
  await clickMoreAction("删除");
  const deleteDialog = page.getByRole("dialog", { name: "删除 API 密钥", exact: true });
  await deleteDialog.getByRole("button", { name: "删除", exact: true }).click();
  await waitForText(page, "API 密钥已删除");
  await waitForText(page, "暂无数据");

  if (state.keys.length !== 0 || state.emptyGatewayReadbacks < 1) throw new Error("console_browser_gateway_empty_readback_failed");
}

// The Gateway owner owns the money and the balance it changes belongs to a
// Tenant. The Console addresses the owner's own tenant scoped command and reads
// the owner's own record back, so the driver asserts the owner's receipt.
async function exerciseWalletAdjustment(page, state, screenshotDir, viewportName, { submit = false } = {}) {
  const tenantRow = page.locator(".admin-tenant-table tbody tr").filter({ hasText: "acct-1" }).first();
  await tenantRow.getByRole("button", { name: "余额操作", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "余额操作", exact: true });
  await dialog.getByLabel("金额（USD）").fill("5");
  await dialog.getByLabel("业务原因").fill("browser retry");
  await assertNoViewportOverflow(page);
  const footerDiagnostic = await dialog.locator(".console-modal__footer").evaluate((footer) => {
    const footerRect = footer.getBoundingClientRect();
    const actions = [...footer.children].map((element) => {
      const rect = element.getBoundingClientRect();
      return { left: rect.left, right: rect.right, width: rect.width };
    });
    return { left: footerRect.left, right: footerRect.right, width: footerRect.width, actions };
  });
  if (footerDiagnostic.actions.some((action) => action.left < footerDiagnostic.left - 1 || action.right > footerDiagnostic.right + 1)) {
    throw new Error(`console_browser_modal_footer_overflow:${JSON.stringify(footerDiagnostic)}`);
  }
  await captureFixtureScreenshot(page, screenshotDir, "admin-balance-operation", viewportName);
  if (!submit) {
    await dialog.getByRole("button", { name: "关闭", exact: true }).last().click();
    return;
  }
  const confirmAdjustment = async () => {
    await dialog.getByRole("button", { name: "确认操作", exact: true }).click();
    const confirmDialog = page.getByRole("dialog").filter({ hasText: "确认充值" });
    await confirmDialog.getByRole("button", { name: "确认充值", exact: true }).click();
  };
  // The first answer is lost. The Console keeps the same intent and asks the
  // owner again, and the owner records the balance change once.
  await confirmAdjustment();
  await page.waitForTimeout(500);
  await confirmAdjustment();
  await waitForText(page, "余额操作已完成");
  await dialog.getByRole("region", { name: "余额操作记录" }).getByText("wallet-adjustment-fixture", { exact: true }).waitFor({ state: "visible" });
  if (state.walletWrites.size !== 1) throw new Error(`console_browser_wallet_write_count:${state.walletWrites.size}`);
  if ([...state.walletAttempts.values()][0] !== 2) throw new Error(`console_browser_wallet_write_attempts:${JSON.stringify([...state.walletAttempts.values()])}`);
}

async function openWorkspaceFromList(page, workspaceName) {
  const workspaceList = page.locator(".workspace-list");
  await workspaceList.locator(".workspace-list-row").filter({ hasText: workspaceName }).click();
  await page.waitForURL(/\/console\/workspaces\/ws-[12]$/);
}

async function assertUsageRecordFields(page, viewportName) {
  const expectedHeaders = ["时间", "模型", "Token", "实际费用", "操作"];
  const surface = viewportName === "desktop"
    ? page.locator(".request-table-desktop")
    : page.locator(".request-list-mobile");
  const completeRow = viewportName === "desktop"
    ? surface.locator(".usage-request-entry").filter({ hasText: "request-fixture" })
    : surface.getByRole("listitem").filter({ hasText: "request-fixture" });
  await completeRow.waitFor({ state: "visible" });
  if (viewportName === "desktop") {
    const headers = (await surface.locator("th").allTextContents()).map((label) => label.trim());
    if (JSON.stringify(headers) !== JSON.stringify(expectedHeaders)) {
      throw new Error(`console_browser_request_fields:${JSON.stringify(headers)}`);
    }
  }

  for (const value of ["输入 120", "输出 36", "$0.03"]) {
    await completeRow.getByText(value, { exact: true }).waitFor({ state: "visible" });
  }
  if (await completeRow.getByText("API 路径", { exact: true }).isVisible()) {
    throw new Error("console_browser_request_technical_details_open_by_default");
  }
  if (viewportName === "desktop") {
    await completeRow.getByRole("button", { name: "查看详情", exact: true }).click();
  } else {
    await completeRow.locator("summary").click();
  }
  for (const label of ["API 路径", "缓存读取 Token", "缓存写入 Token", "首个 Token 延迟", "总耗时", "请求 ID"]) {
    await completeRow.getByText(label, { exact: true }).waitFor({ state: "visible" });
  }
  for (const value of ["8", "24", "140 ms", "860 ms"]) {
    await completeRow.getByText(value, { exact: true }).waitFor({ state: "visible" });
  }
  if (await completeRow.locator("time").count() !== 1 || await completeRow.getByRole("button", { name: /复制请求 ID request-fixture/ }).count() !== 1) {
    throw new Error("console_browser_request_time_or_copy_missing");
  }

  const nullLatencyRow = viewportName === "desktop"
    ? surface.locator(".usage-request-entry").filter({ hasText: "request-null-latency" })
    : surface.getByRole("listitem").filter({ hasText: "request-null-latency" });
  await nullLatencyRow.waitFor({ state: "visible" });
  if (viewportName === "desktop") {
    await nullLatencyRow.getByRole("button", { name: "查看详情", exact: true }).click();
  } else {
    await nullLatencyRow.locator("summary").click();
  }
  for (const label of ["首个 Token 延迟", "总耗时"]) {
    await nullLatencyRow.getByText(label, { exact: true }).locator("..").getByText("-", { exact: true }).waitFor({ state: "visible" });
  }
  for (const label of ["缓存读取 Token", "缓存写入 Token"]) {
    await nullLatencyRow.getByText(label, { exact: true }).locator("..").getByText("0", { exact: true }).waitFor({ state: "visible" });
  }
  if (await nullLatencyRow.getByText("0 ms", { exact: true }).count()) {
    throw new Error("console_browser_null_latency_rendered_as_zero");
  }
}

// The operator writes on this track are the owner's own commands: the
// announcement owner publishes and withdraws, and the Gateway owner changes a
// Tenant's balance. Every one of them is idempotent, so a lost answer is
// retried with the same intent and lands as one write.
async function exerciseHighRiskWriteFlows(browser, serverOrigin) {
  const state = createConsoleFixtureState();
  const context = await browser.newContext({ viewport: VIEWPORTS.desktop, permissions: ["clipboard-read", "clipboard-write"] });
  const page = await context.newPage();
  await installFixturePage(page, state, serverOrigin);
  const unknownWriteMessage = "结果待确认，请刷新操作状态，不要重复提交";

  try {
    authenticateFixtureSession(state, "customer");
    await page.goto(`${serverOrigin}/console/workspaces/new`, { waitUntil: "networkidle" });
    await waitForText(page, "工作空间套餐");
    if (await page.getByTestId("workspace-launch-retired").count()) {
      throw new Error("console_browser_retired_launch_entry_present");
    }
    authenticateFixtureSession(state, "operator");
    await page.goto(`${serverOrigin}/admin/announcements`, { waitUntil: "networkidle" });
    await waitForText(page, "公告管理");
    await page.getByRole("button", { name: "发布公告", exact: true }).first().click();
    const announcementDialog = page.getByRole("dialog", { name: "发布公告", exact: true });
    await announcementDialog.getByLabel("标题").fill("Browser lifecycle announcement");
    await announcementDialog.getByLabel("正文").fill("Publish and withdraw through the operator UI.");
    await announcementDialog.getByLabel("开始时间").fill("2026-07-19T12:00:00Z");
    await announcementDialog.getByLabel("结束时间").fill("2026-08-19T12:00:00Z");
    const publishAnnouncementButton = announcementDialog.getByRole("button", { name: "确认发布", exact: true });
    await publishAnnouncementButton.click();
    await waitForText(page, unknownWriteMessage);
    await publishAnnouncementButton.click();
    const announcement = page.locator(".announcement-item").filter({ hasText: "Browser lifecycle announcement" });
    await announcement.getByText("已发布", { exact: true }).waitFor({ state: "visible" });
    const withdrawButton = announcement.getByRole("button", { name: "撤下", exact: true });
    const confirmWithdraw = async () => {
      await withdrawButton.click();
      const confirmDialog = page.getByRole("dialog").filter({ hasText: "确认撤下该公告" });
      await confirmDialog.getByRole("button", { name: "确认撤下", exact: true }).click();
    };
    // The first answer is lost. The administrator confirms the same withdrawal
    // again, and the owner withdraws the announcement once.
    await confirmWithdraw();
    await waitForText(page, unknownWriteMessage);
    await confirmWithdraw();
    await announcement.getByText("已撤下", { exact: true }).waitFor({ state: "visible" });

    await page.goto(`${serverOrigin}/admin/tenants`, { waitUntil: "networkidle" });
    await exerciseWalletAdjustment(page, state, "", "desktop", { submit: true });
  } finally {
    await context.close();
  }

  return state;
}

function highRiskWriteEvidence(state) {
  const writeContracts = [
    ["announcement_create", state.announcementCreateWrites, state.announcementCreateAttempts, state.announcementCreateWriteResults, state.lostAnnouncementCreateResponses],
    ["announcement_withdraw", state.announcementWithdrawWrites, state.announcementWithdrawAttempts, state.announcementWithdrawWriteResults, state.lostAnnouncementWithdrawResponses]
  ];
  for (const [name, writes, attempts, results, lostResponses] of writeContracts) {
    const identity = [...writes][0] || "";
    const idempotencyKey = identity.slice(identity.indexOf(":") + 1);
    if (writes.size !== 1 || attempts.size !== 1 || [...attempts.values()][0] !== 2 || results.size !== 1 || lostResponses.size !== 1 || !idempotencyKey) {
      throw new Error(`console_browser_high_risk_idempotency_failed:${name}`);
    }
  }
  if (state.unexpectedApi.length) throw new Error(`console_browser_high_risk_unexpected_api:${state.unexpectedApi.join(",")}`);
  if (state.pageErrors.length) throw new Error(`console_browser_high_risk_page_error:${state.pageErrors.join(",")}`);
  if (state.consoleErrors.length) throw new Error(`console_browser_high_risk_console_error:${state.consoleErrors.join(",")}`);
  if (state.externalRequests !== 0) throw new Error(`console_browser_high_risk_external_request:${state.externalRequests}`);

  const announcementId = [...state.announcementCreateWriteResults.keys()][0];
  const announcementStatuses = state.announcementReadbackStatuses.get(announcementId) || new Set();
  // The announcement owner publishes straight from the form. There is no draft
  // state behind the command on this track, so the lifecycle is published and
  // withdrawn, and the owner's own readback carries both.
  const announcementLifecycle = announcementStatuses.has("published") && announcementStatuses.has("withdrawn")
    && state.announcements.find((item) => item.id === announcementId)?.status === "withdrawn";
  if (!announcementLifecycle) {
    throw new Error("console_browser_high_risk_authoritative_readback_failed");
  }

  return {
    highRiskWrites: {
      operatorProvision: state.operatorDisableWrites.size,
      announcementCreate: state.announcementCreateWrites.size,
      // The announcement owner publishes with the create command. There is no
      // separate publish command to count.
      announcementPublish: 0,
      announcementWithdraw: state.announcementWithdrawWrites.size
    },
    announcementLifecycle
  };
}

export async function runConsoleBrowserQa({
  network,
  serverFactory = defaultServerFactory,
  browserFactory = defaultBrowserFactory,
  screenshotDir = ""
} = {}) {
  if (network !== "fake-only") throw new Error("console_browser_fake_only_required");

  const server = await serverFactory();
  let browser;
  const state = createConsoleFixtureState();
  try {
    browser = await browserFactory();
    for (const [name, viewport] of Object.entries(VIEWPORTS)) {
      const context = await browser.newContext({ viewport, permissions: ["clipboard-read", "clipboard-write"] });
      const page = await context.newPage();
      await installFixturePage(page, state, server.origin);

      state.role = "customer";
      authenticateFixtureSession(state, "customer");
      state.sourceState = "available";
      await page.goto(`${server.origin}/`, { waitUntil: "networkidle" });
      await waitForText(page, "在云端持续运行");
      const logoLoaded = await page.locator(".public-nav").getByAltText("OPL Cloud").evaluate((image) => image.complete && image.naturalWidth > 0);
      if (!logoLoaded) throw new Error("console_browser_logo_missing");
      await page.goto(`${server.origin}/login`, { waitUntil: "networkidle" });
      await waitForText(page, "登录 OPL Cloud");
      state.customerRoutes.add("/login");
      await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
      await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
      await page.getByRole("button", { name: "登录", exact: true }).click();
      await page.waitForURL(/\/console\/overview$/);
      await waitForText(page, "可用余额");
      state.customerRoutes.add("/console/overview");

      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "console-overview", name);
      await page.goto(`${server.origin}/console/workspaces?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "Pilot Workspace");
      await waitForText(page, "Second Workspace");
      state.customerRoutes.add("/console/workspaces");
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "workspace-list", name);
      await page.goto(`${server.origin}/console/workspaces/new`, { waitUntil: "networkidle" });
      await waitForText(page, "工作空间套餐");
      // The retired native purchase entry is not what the customer reaches: the
      // only purchase surface is the owner's own application selection.
      if (await page.getByTestId("workspace-launch-retired").count()) {
        throw new Error("console_browser_retired_launch_entry_present");
      }
      state.customerRoutes.add("/console/workspaces/new");
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "workspace-new", name);
      await page.goto(`${server.origin}/console/workspaces?after-progress=${name}`, { waitUntil: "networkidle" });
      await openWorkspaceFromList(page, "Pilot Workspace");
      state.customerRoutes.add("/console/workspaces/ws-1");
      await page.goto(`${server.origin}/console/workspaces/ws-1?direct=${name}`, { waitUntil: "networkidle" });
      await assertWorkspaceOwnerDetail(page, "ws-1");
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "workspace-detail", name);

      await page.clock.install();
      await page.clock.pauseAt(new Date());
      const firstWorkspacePassword = await exerciseWorkspaceCredentials(page, "ws-1");

      await page.getByRole("button", { name: "工作空间列表", exact: true }).click();
      await page.waitForURL(/\/console\/workspaces$/);
      await openWorkspaceFromList(page, "Second Workspace");
      state.customerRoutes.add("/console/workspaces/ws-2");
      await page.goto(`${server.origin}/console/workspaces/ws-2?direct=${name}`, { waitUntil: "networkidle" });
      await assertWorkspaceOwnerDetail(page, "ws-2");
      if (await page.getByText(firstWorkspacePassword, { exact: true }).count()) {
        throw new Error("console_browser_workspace_navigation_secret_cleanup_failed");
      }
      const secondWorkspacePassword = await exerciseWorkspaceCredentials(page, "ws-2");
      if (await page.getByText(firstWorkspacePassword, { exact: true }).count()) {
        throw new Error("console_browser_workspace_navigation_secret_cleanup_failed");
      }
      await page.clock.resume();
      await assertNoViewportOverflow(page);

      await page.goto(`${server.origin}/console/api?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "余额历史");
      state.customerRoutes.add("/console/api");
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "api-overview", name);

      state.keys = [gatewayKey()];
      await page.goto(`${server.origin}/console/api/usage?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "全部 API 密钥");
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "api-usage-all", name);
      await page.getByRole("button", { name: "筛选 API 密钥", exact: true }).click();
      await page.getByRole("dialog", { name: "筛选 API 密钥", exact: true }).getByRole("button", { name: /General fixture key/ }).click();
      await assertUsageRecordFields(page, name);
      state.customerRoutes.add("/console/api/usage");
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "api-usage", name);

      state.keys = [gatewayKey()];
      await page.goto(`${server.origin}/console/api/keys?viewport=${name}`, { waitUntil: "networkidle" });
      const keySurface = name === "desktop" ? page.locator(".keys-table-wrap") : page.locator(".mobile-key-list");
      try {
        await keySurface.getByText("General fixture key", { exact: true }).waitFor({ state: "visible" });
      } catch (error) {
        const diagnostic = await page.evaluate(() => ({
          url: window.location.href,
          bodyText: document.body.textContent?.replace(/\s+/g, " ").trim().slice(0, 1200) || "",
          rootHtml: document.querySelector("#root")?.innerHTML.slice(0, 1200) || "",
          panelText: document.querySelector(".keys-panel")?.textContent?.replace(/\s+/g, " ").trim() || "",
          sourceLoading: document.querySelectorAll(".keys-panel .source-loading").length,
          sourceEmpty: document.querySelectorAll(".keys-panel .source-empty").length,
          alerts: [...document.querySelectorAll(".keys-panel [role='alert']")].map((element) => element.textContent?.replace(/\s+/g, " ").trim()),
          desktopDisplay: getComputedStyle(document.querySelector(".keys-table-wrap") || document.body).display,
          mobileDisplay: getComputedStyle(document.querySelector(".mobile-key-list") || document.body).display
        }));
        throw new Error(`console_browser_key_surface_missing:${JSON.stringify({ fixtureKeys: state.keys.map((key) => key.id), pageErrors: state.pageErrors, consoleErrors: state.consoleErrors, diagnostic })}`, { cause: error });
      }
      const keyInspectButton = keySurface.getByRole("button", { name: "密钥详情", exact: true }).first();
      await keyInspectButton.waitFor({ state: "visible" });
      if (name === "mobile") {
        const inspectHeight = await keyInspectButton.evaluate((element) => element.getBoundingClientRect().height);
        if (inspectHeight < 44) throw new Error(`console_browser_key_inspect_button_height:${inspectHeight}`);
      }
      await assertNoViewportOverflow(page);
      if (name === "mobile") await page.locator(".mobile-key-card").scrollIntoViewIfNeeded();
      await captureFixtureScreenshot(page, screenshotDir, "api-keys", name);
      await keyInspectButton.click();
      const inspectorDrawer = page.getByRole("dialog", { name: "API 密钥详情", exact: true });
      await inspectorDrawer.waitFor({ state: "visible" });
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "api-key-inspector", name);
      await inspectorDrawer.getByRole("button", { name: "关闭密钥详情", exact: true }).click();
      await page.getByRole("button", { name: "创建 API 密钥", exact: true }).click();
      await page.getByRole("dialog", { name: "创建 API 密钥", exact: true }).waitFor({ state: "visible" });
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "api-key-create", name);
      await page.getByRole("dialog", { name: "创建 API 密钥", exact: true }).getByRole("button", { name: "关闭", exact: true }).click();
      state.keys = [];
      await page.goto(`${server.origin}/console/api/keys?empty=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "暂无数据");
      state.customerRoutes.add("/console/api/keys");
      if (name === "desktop") {
        let lifecycleContext: BrowserContext | undefined;
        let lifecyclePage: Page | undefined;
        let lifecycleClockInstalled = false;
        try {
          lifecycleContext = await browser.newContext({ viewport: VIEWPORTS.desktop, permissions: ["clipboard-read", "clipboard-write"] });
          lifecyclePage = await lifecycleContext.newPage();
          await installFixturePage(lifecyclePage, state, server.origin);
          authenticateFixtureSession(state, "customer");
          await lifecyclePage.goto(`${server.origin}/console/api/keys?write=1`, { waitUntil: "networkidle" });
          await lifecyclePage.clock.install();
          lifecycleClockInstalled = true;
          await lifecyclePage.clock.pauseAt(new Date());
          await exerciseGatewayKeyLifecycle(lifecyclePage, state);
        } finally {
          if (lifecyclePage && lifecycleClockInstalled) await lifecyclePage.clock.resume();
          await lifecycleContext?.close();
        }
      }

      await page.goto(`${server.origin}/console/billing?viewport=${name}`, { waitUntil: "networkidle" });
      await page.getByRole("heading", { name: "订阅与续费", exact: true }).waitFor({ state: "visible" });
      state.customerRoutes.add("/console/billing");
      if (await page.getByText(firstWorkspacePassword, { exact: true }).count() || await page.getByText(secondWorkspacePassword, { exact: true }).count()) {
        throw new Error("console_browser_secret_cleanup_failed");
      }
      // The personal financial history of a retired account has no owner that
      // serves it. The Console says so instead of rendering an empty bill list.
      await page.getByRole("radio", { name: "旧版个人账单", exact: true }).click();
      await waitForText(page, "历史账单不再提供");
      if (await page.locator(".billing-table-desktop").count() || await page.locator(".billing-list-mobile").count()) {
        throw new Error("console_browser_customer_billing_rendered_a_retired_surface");
      }
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "billing", name);

      await page.goto(`${server.origin}/console/announcements?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "暂无消息");
      state.customerRoutes.add("/console/announcements");
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "announcements", name);

      for (const sourceState of ["empty", "unavailable", "error"]) {
        state.sourceState = sourceState;
        await page.goto(`${server.origin}/console/api/keys?state=${sourceState}&viewport=${name}`, { waitUntil: "networkidle" });
        await waitForText(page, sourceState === "empty" ? "暂无数据" : "API 密钥暂不可用");
        if (sourceState !== "empty") {
          const sourceTechnicalDetails = page.locator("details.keys-source-technical-details");
          await sourceTechnicalDetails.locator("summary").click();
          await sourceTechnicalDetails.getByText("gateway_key_read_unavailable", { exact: true }).waitFor({ state: "visible" });
        }
      }

      state.role = "operator";
      authenticateFixtureSession(state, "operator");
      state.sourceState = "available";
      let operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/overview?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page.locator(".main-column"), "运维概览");
      assertOperatorPageReads(state, operatorReadStart, ["/api/v2/operator/overview", "/api/v2/operator/announcements"]);
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "admin-overview", name);
      // A bookmarked route explains retirement and links back to the dashboard.
      operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/billing?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "计费复核已下线");
      await page.getByRole("button", { name: "返回运维概览" }).waitFor();
      assertOperatorPageReads(state, operatorReadStart, []);
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "admin-reconciliation", name);
      operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/receipts?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "流水与回执");
      await waitForText(page, "计费与系统回执");
      await page.getByRole("button", { name: "查看详情", exact: true }).first().click();
      await waitForText(page, "回执详情");
      await page.getByRole("button", { name: "关闭回执详情", exact: true }).click();
      assertOperatorPageReads(state, operatorReadStart, []);
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "admin-receipts", name);
      operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/system?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "系统状态");
      await waitForText(page, "服务健康");
      assertOperatorPageReads(state, operatorReadStart, ["/api/v2/operator/health"]);
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "admin-system", name);
      operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/announcements?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "公告管理");
      assertOperatorPageReads(state, operatorReadStart, ["/api/v2/operator/announcements"]);
      operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/resources?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "Workspace 资源列表");
      assertOperatorPageReads(state, operatorReadStart, ["/api/v2/operator/workspaces"]);
      operatorReadStart = state.operatorPageReads.length;
      await page.getByRole("button", { name: "查看资源", exact: true }).first().click();
      await waitForText(page, "服务商编号");
      await waitForText(page, "最近读回时间");
      assertOperatorPageReads(state, operatorReadStart, ["/api/v2/operator/workspaces/ws-1"]);
      await page.evaluate(() => {
        window.scrollTo({ top: 0 });
        document.querySelectorAll(".table-wrap").forEach((element) => {
          element.scrollLeft = 0;
        });
      });
      await captureFixtureScreenshot(page, screenshotDir, "admin-resources", name);
      if (name === "mobile") {
        state.operatorAccounts = [operatorAccount("acct-1", "active"), operatorAccount("acct-2", "disabled")];
      }
      operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/accounts?viewport=${name}`, { waitUntil: "networkidle" });
      assertOperatorPageReads(state, operatorReadStart, ["/api/v2/operator/accounts", "/api/v2/operator/software-packages"]);
      const accountSurface = name === "desktop"
        ? page.locator(".operator-account-table tbody tr:visible")
        : page.locator(".operator-account-mobile-card:visible");
      const activeAccountRow = accountSurface.filter({ hasText: "pilot@example.com" });
      const disabledAccountRow = accountSurface.filter({ hasText: "stopped@example.com" });
      if (name === "desktop") {
        const accountHeaders = await page.locator(".operator-account-table th").evaluateAll((cells) =>
          cells.map((cell) => {
            const clone = cell.cloneNode(true) as HTMLElement;
            clone.querySelectorAll(".sr-only").forEach((el) => el.remove());
            return (clone.textContent || "").trim();
          })
        );
        const expectedAccountHeaders = ["用户", "已开放能力", "余额与消费", "状态", "操作"];
        if (JSON.stringify(accountHeaders) !== JSON.stringify(expectedAccountHeaders)) {
          throw new Error(`console_browser_account_fields:${JSON.stringify(accountHeaders)}`);
        }
      }
      await activeAccountRow.getByText("正常", { exact: true }).last().waitFor({ state: "visible" });
      await disabledAccountRow.getByText("已停用", { exact: true }).last().waitFor({ state: "visible" });
      if (await page.getByText("归档", { exact: false }).count() || await page.getByRole("radio", { name: "已归档", exact: true }).count()) {
        throw new Error("console_browser_archive_semantics_present");
      }
      await assertNoViewportOverflow(page);
      await captureFixtureScreenshot(page, screenshotDir, "admin-accounts", name);
      operatorReadStart = state.operatorPageReads.length;
      await page.goto(`${server.origin}/admin/tenants?viewport=${name}`, { waitUntil: "networkidle" });
      await waitForText(page, "租户管理");
      await exerciseWalletAdjustment(page, state, screenshotDir, name, { submit: name === "desktop" });
      assertOperatorPageReads(state, operatorReadStart, []);
      for (const sourceState of ["empty", "unavailable", "error"]) {
        state.sourceState = sourceState;
        operatorReadStart = state.operatorPageReads.length;
        await page.goto(`${server.origin}/admin/resources?state=${sourceState}&viewport=${name}`, { waitUntil: "networkidle" });
        await waitForText(page, sourceState === "empty" ? "暂无 Workspace" : "Workspace 资源暂不可用");
        if (sourceState !== "empty") await waitForText(page, "原因代码：workspace_fabric_serve_unavailable");
        assertOperatorPageReads(state, operatorReadStart, ["/api/v2/operator/workspaces"]);
      }
      await assertNoViewportOverflow(page);
      await context.close();
    }

    const highRiskEvidence = highRiskWriteEvidence(await exerciseHighRiskWriteFlows(browser, server.origin));

    if (state.unexpectedApi.length) throw new Error(`console_browser_unexpected_api:${state.unexpectedApi.join(",")}`);
    if (state.pageErrors.length) throw new Error(`console_browser_page_error:${state.pageErrors.join(",")}`);
    if (state.consoleErrors.length) throw new Error(`console_browser_console_error:${state.consoleErrors.join(",")}`);
    if (state.gatewayWrites.size !== 1 || state.walletWrites.size !== 1) throw new Error("console_browser_idempotency_failed");
    const expectedGatewayActions = ["edit", "group", "disable", "enable", "quota-reset", "rate-reset", "delete"];
    if (state.gatewayMutationWrites.size !== expectedGatewayActions.length || JSON.stringify(state.gatewayActions) !== JSON.stringify(expectedGatewayActions)) {
      throw new Error(`console_browser_gateway_lifecycle_failed:${JSON.stringify(state.gatewayActions)}`);
    }
    if (state.revealCalls.get("12") !== 2) throw new Error(`console_browser_created_key_reveal_failed:${state.revealCalls.get("12") || 0}`);
    // The customer claims the credentials of each Workspace once per viewport.
    if (state.workspaceSecretReads.get("ws-1") !== 2 || state.workspaceSecretReads.get("ws-2") !== 2) throw new Error(`console_browser_workspace_secret_scope_failed:${JSON.stringify(Object.fromEntries(state.workspaceSecretReads))}`);
    const missingCustomerRoutes = CUSTOMER_ROUTES.filter((route) => !state.customerRoutes.has(route));
    if (missingCustomerRoutes.length) throw new Error(`console_browser_customer_route_missing:${missingCustomerRoutes.join(",")}`);
    if (state.externalRequests !== 0) throw new Error(`console_browser_external_request:${state.externalRequests}`);
    // The Workspace owner serves the customer Workspaces. The Console reads the
    // owner's own list in one page and renders every row it published.
    const workspaceListRead = state.workspaceListReads.some((read) => read.limit === 100 && read.count === 2);
    if (!workspaceListRead) throw new Error(`console_browser_workspace_list_read_failed:${JSON.stringify(state.workspaceListReads)}`);
    return {
      ok: true,
      network: "fake-only",
      viewports: Object.keys(VIEWPORTS),
      roles: ["customer", "operator"],
      sourceStates: ["available", "empty", "unavailable", "error"],
      repeatedWrites: { gatewayKey: state.gatewayWrites.size, walletAdjustment: state.walletWrites.size },
      ...highRiskEvidence,
      workspaceNavigation: state.workspaceDetailReads.has("ws-1") && state.workspaceDetailReads.has("ws-2"),
      workspaceListRead,
      directDetailRefresh: (state.workspaceDetailReads.get("ws-1") || 0) > 1,
      // The personal history and the operator reconciliation have no owner. The
      // Console refuses both by name instead of rendering an empty surface.
      retiredSurfacesRefused: true,
      secretCleanup: true,
      externalRequests: state.externalRequests,
      consoleErrors: state.consoleErrors
    };
  } finally {
    if (browser) await browser.close();
    await server.close();
  }
}
function networkArg(argv) {
  if (argv.length !== 1 || !argv[0].startsWith("--network=")) return "";
  return argv[0].slice("--network=".length);
}

if (import.meta.url === pathToFileURL(process.argv[1] || "").href) {
  runConsoleBrowserQa({
    network: networkArg(process.argv.slice(2)),
    screenshotDir: process.env.OPL_CONSOLE_QA_SCREENSHOT_DIR || ""
  })
    .then((result) => process.stdout.write(`${JSON.stringify(result, null, 2)}\n`))
    .catch((error) => {
      process.stderr.write(`${JSON.stringify({ ok: false, error: error.message }, null, 2)}\n`);
      process.exitCode = 1;
    });
}
