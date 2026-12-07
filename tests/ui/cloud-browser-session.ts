import { createServiceTelemetryFixture } from "../../tools/console-browser-qa.ts";
import type { Page, Route } from "playwright";

// The Console has one track: the CloudIdentity session lives on the BFF and
// every read and write is addressed to the owner through `/api/v2/**`. The
// browser lane therefore answers the BFF surface itself instead of relying on
// the retired Control Plane routes the demo fixture still serves.
export interface CloudBrowserSession {
  actorId: string;
  tenantId: string;
  displayName: string;
  role: string;
  permissions: string[];
  csrfToken: string;
  expiresAt: string;
}

export const cloudBrowserSession: CloudBrowserSession = {
  actorId: "user-customer",
  tenantId: "tenant-fixture",
  displayName: "fixture@example.com",
  role: "owner",
  permissions: [],
  csrfToken: "csrf-fixture",
  expiresAt: "2099-01-01T00:00:00Z"
};

export const cloudOperatorSession: CloudBrowserSession = {
  ...cloudBrowserSession,
  actorId: "user-operator",
  displayName: "operator@example.com",
  role: "admin",
  permissions: ["createPublisherNamespace"]
};

export interface CloudAuthAnswer {
  status: number;
  body: unknown;
}

// Answers the BFF auth surface.
export function cloudAuthAnswer(
  path: string,
  method: string,
  session: CloudBrowserSession = cloudBrowserSession
): CloudAuthAnswer | null {
  if (path === "/api/v2/auth/context" && method === "GET") {
    return { status: 200, body: { csrfToken: session.csrfToken } };
  }
  if (path === "/api/v2/auth/login" && method === "POST") {
    return { status: 200, body: session };
  }
  if (path === "/api/v2/auth/session" && method === "GET") {
    return { status: 200, body: session };
  }
  if (path === "/api/v2/auth/passkeys/login/options" && method === "POST") {
    return { status: 200, body: { rpId: "localhost", publicKey: { challenge: "Y2hhbGxlbmdl", rpId: "localhost", allowCredentials: [], userVerification: "preferred" } } };
  }
  if (path === "/api/v2/auth/passkeys" && method === "GET") {
    return { status: 200, body: { enabled: true, rpId: "localhost", userHandle: "b3BsLWFjdG9yOmFjdG9yLTE", items: [] } };
  }
  if (path === "/api/v2/auth/notification-email" && method === "GET") {
    return { status: 200, body: { email: "", verified: false, pendingEmail: "", mailerConfigured: true } };
  }
  if (path === "/api/v2/auth/logout" && method === "POST") {
    return { status: 200, body: { ok: true } };
  }
  return null;
}

export async function fulfillJson(route: Route, body: unknown, status = 200): Promise<void> {
  await route.fulfill({
    status,
    contentType: "application/json",
    body: JSON.stringify(body)
  });
}

const fetchedAt = "2026-08-27T00:00:00Z";

export function cloudSource<T>(data: T, source = "gateway"): Record<string, unknown> {
  return { source, status: "available", available: true, fetchedAt, data };
}

export function cloudEmptySource<T>(data: T, source = "gateway"): Record<string, unknown> {
  return { source, status: "empty", available: true, fetchedAt, data };
}

// The customer Workspace owner publishes its own projection. A Workspace it
// does not name is absent, so the Console never reads it.
export function cloudWorkspaceOwner(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    id: "ws-1",
    name: "Browser Workspace",
    status: "active",
    computePlanId: "compute-opaque",
    storagePlanId: "disk-opaque",
    deliveryModel: "agent_saas",
    resourceReadiness: "ready",
    applicationAvailability: "available",
    accessUrl: "https://workspace.example.invalid/w/ws-1/",
    currentPeriodEnd: "2026-09-27T00:00:00Z",
    createdAt: fetchedAt,
    updatedAt: fetchedAt,
    ...overrides
  };
}

// The owner pages its own list by cursor. The Console reads every page once and
// projects the rows it got.
export function cloudWorkspaceOwnerPage(
  items: Array<Record<string, unknown>>,
  nextCursor?: string
): Record<string, unknown> {
  return {
    items,
    ...(nextCursor ? { nextCursor } : {})
  };
}

// The Workspace owner publishes the deletion it accepted. A Workspace with no
// accepted deletion answers `null`, which is not the same as "deleted".
export const cloudWorkspaceWithoutDeletion = null;

export const cloudGatewayKey = {
  id: "71",
  name: "Browser Personal Key",
  groupId: "4",
  status: "active",
  kind: "general",
  manageable: true,
  deletable: true,
  ipWhitelist: [] as string[],
  ipBlacklist: [] as string[],
  quotaUSDMicros: "0",
  quotaUsedUSDMicros: "0",
  rateLimit5hUSDMicros: "0",
  rateLimit1dUSDMicros: "0",
  rateLimit7dUSDMicros: "0",
  usage5hUSDMicros: "0",
  usage1dUSDMicros: "0",
  usage7dUSDMicros: "0",
  currentConcurrency: 0,
  lastUsedAt: null,
  lastUsedIp: null,
  expiresAt: null,
  createdAt: "2026-08-27T00:00:00.000Z",
  updatedAt: "2026-08-27T00:00:00.000Z"
};

export const cloudGatewayGroups = {
  items: [{
    id: "4",
    name: "Browser Group",
    description: "browser group",
    platform: "openai",
    rateMultiplier: 1,
    subscriptionType: "standard",
    status: "active"
  }],
  total: 1
};

export const cloudUsageSummary = {
  totalRequests: "7",
  totalInputTokens: "70",
  totalOutputTokens: "14",
  totalTokens: "84",
  totalActualCostUSDMicros: "125001"
};

export const cloudWalletReadback = {
  source: "gateway",
  status: "available",
  currency: "USD",
  balanceUSDMicros: "500000000",
  fetchedAt
};

// The operator accounts page reads the account list the operator owner
// publishes, including the Gateway identity of each account.
export const cloudOperatorAccount = {
  accountId: "tenant-fixture",
  actorId: "user-customer",
  consoleUserId: "user-customer",
  role: "owner",
  sub2apiUserId: "sub2api-user",
  email: "customer@example.com",
  status: "active",
  workspacePurchaseEnabled: true,
  gatewayIdentity: cloudSource({ userId: "sub2api-user", email: "customer@example.com", status: "active" }),
  wallet: cloudSource({ userId: "sub2api-user", currency: "USD", usdMicros: "500000000", status: "active" }),
  keyCount: cloudSource(1),
  usage: cloudSource({ todayActualCostUsdMicros: 10_000, totalActualCostUsdMicros: 25_000 }),
  workspaceCount: cloudSource(1)
};

// A route the Console may answer differently in one test. The key is the
// request path; the responder decides the answer.
export type CloudRouteOverride = (route: Route, path: string, method: string) => Promise<boolean>;

export interface CloudConsoleOptions {
  session?: CloudBrowserSession;
  workspaces?: Array<Record<string, unknown>>;
  overrides?: CloudRouteOverride[];
  onRequest?: (method: string, path: string) => void;
}

export function cloudOperatorHealth() {
  return cloudSource({
    gateway: cloudSource({ ready: true }, "gateway"),
    fabric: cloudSource({ ready: true, observedWorkspaces: 1 }, "fabric"),
    runtime: cloudSource({
      ready: true,
      observedAt: fetchedAt,
      businessTotal: 1,
      observedTotal: 1,
      runningCount: 1,
      suspendedCount: 0,
      pendingCount: 0,
      attentionCount: 0,
      unmatchedCount: 0
    }, "workspace"),
    ledger: cloudSource({ ready: true }, "ledger")
  });
}

// Answers the whole `/api/v2/**` surface the Console reads. A route the
// Console never asks for is refused loudly, so a test that expects a request
// still sees it.
export async function routeCloudConsole(page: Page, options: CloudConsoleOptions = {}): Promise<string[]> {
  const session = options.session ?? cloudBrowserSession;
  const workspaces = options.workspaces ?? [cloudWorkspaceOwner()];
  const services = [
    {
      serviceId: "llm_gateway",
      displayName: "LLM Gateway",
      description: "Unified OpenAI/Anthropic compatible inference gateway.",
      defaultOrigin: "",
      audience: "opl-gateway",
      admissionMode: "active_gateway_default_with_overrides",
      homepageUrl: "",
      iconKey: "cpu",
      showInConsole: true,
      allowDcr: false,
      dcrAllowedRedirectHosts: [],
      enabled: true,
      hasTelemetryToken: false,
      sortOrder: 10,
      configSource: "core_default"
    },
    {
      serviceId: "mailx_web",
      displayName: "Mailx Web",
      description: "Companion webmail and remote MCP access.",
      defaultOrigin: "https://mailx.example.invalid",
      audience: "mailx-web",
      admissionMode: "active_gateway_default_with_overrides",
      homepageUrl: "https://mailx.example.invalid",
      iconKey: "mail",
      showInConsole: true,
      allowDcr: true,
      dcrAllowedRedirectHosts: ["claude.ai", "127.0.0.1"],
      enabled: true,
      hasTelemetryToken: false,
      sortOrder: 40,
      configSource: "env_seed"
    }
  ];
  const rotateTelemetry = createServiceTelemetryFixture(services);
  const requests: string[] = [];
  // The session the BFF reports is the one the Console can act on. A logout
  // ends it, and a new login starts it again.
  let signedOut = false;
  await page.route("**/api/v2/**", async (route: Route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const method = request.method();
    requests.push(`${method} ${path}`);
    options.onRequest?.(method, path);
    for (const override of options.overrides ?? []) {
      if (await override(route, path, method)) return;
    }
    const json = (body: unknown, status = 200) => fulfillJson(route, body, status);

    if (path === "/api/v2/auth/context" && method === "GET") {
      return json({ csrfToken: session.csrfToken });
    }
    if (path === "/api/v2/auth/login" && method === "POST") {
      signedOut = false;
      return json(session);
    }
    if (path === "/api/v2/auth/session" && method === "GET") {
      if (signedOut) return json({ error: "session_expired" }, 401);
      return json(session);
    }
    if (path === "/api/v2/auth/logout" && method === "POST") {
      signedOut = true;
      return json({ ok: true });
    }
    if (path === "/api/v2/auth/passkeys/login/options" && method === "POST") {
      return json({ rpId: "localhost", publicKey: { challenge: "Y2hhbGxlbmdl", rpId: "localhost", allowCredentials: [], userVerification: "preferred" } });
    }
    if (path === "/api/v2/auth/passkeys" && method === "GET") {
      return json({ enabled: true, rpId: "localhost", userHandle: "b3BsLWFjdG9yOmFjdG9yLTE", items: [] });
    }
    if (path === "/api/v2/auth/notification-email" && method === "GET") {
      return json({ email: "", verified: false, pendingEmail: "", mailerConfigured: true });
    }

    if (path === "/api/v2/wallet" && method === "GET") return json(cloudWalletReadback);
    if (path === "/api/v2/usage/summary" && method === "GET") return json(cloudUsageSummary);
    if (path === "/api/v2/gateway/endpoint" && method === "GET") {
      return json(cloudSource({ baseUrl: "https://api.example.invalid" }));
    }
    if (path === "/api/v2/gateway/balance-history" && method === "GET") {
      return json(cloudSource({
        items: [{ type: "balance", valueUsdMicros: "1000000", status: "used", usedAt: null, createdAt: fetchedAt }],
        total: 1,
        page: 1,
        pageSize: 20,
        pages: 1
      }));
    }
    if (path === "/api/v2/gateway/groups" && method === "GET") return json(cloudGatewayGroups);
    if (path === "/api/v2/gateway/keys" && method === "GET") {
      return json({ items: [cloudGatewayKey], total: "1", page: 1, pageSize: 20, pages: 1 });
    }
    if (path === `/api/v2/gateway/keys/${cloudGatewayKey.id}` && method === "GET") return json(cloudGatewayKey);
    if ((path === "/api/v2/gateway/usage" || path === `/api/v2/gateway/keys/${cloudGatewayKey.id}/usage`) && method === "GET") {
      return json({ items: [], total: "0", page: 1, pageSize: 20, pages: 1 });
    }
    if ((path === "/api/v2/gateway/usage-summary" || path === `/api/v2/gateway/keys/${cloudGatewayKey.id}/usage-summary`) && method === "GET") {
      return json(cloudUsageSummary);
    }
    if (path === "/api/v2/announcements" && method === "GET") {
      return json(cloudEmptySource({ items: [], page: 1, pageSize: 20, total: 0 }));
    }
    if (path === "/api/v2/workspaces" && method === "GET") return json(cloudWorkspaceOwnerPage(workspaces));
    if (path.startsWith("/api/v2/workspaces/") && method === "GET" && !path.includes("/deletion")) {
      const workspaceId = decodeURIComponent(path.slice("/api/v2/workspaces/".length));
      const workspace = workspaces.find((item) => item.id === workspaceId) ?? workspaces[0] ?? cloudWorkspaceOwner();
      return json(workspace);
    }
    if (/^\/api\/v2\/workspaces\/[^/]+\/deletion$/.test(path) && method === "GET") return json(cloudWorkspaceWithoutDeletion);
    if (path === "/api/v2/workspaces/ws-1/application-credentials/reveal" && method === "POST") {
      return json({ workspaceId: "ws-1", runtimeInstanceId: "runtime-1", username: "owner", password: "workspace-secret" });
    }
    if (path === "/api/v2/delivery/ws-1" && method === "GET") {
      return json({
        workspaceId: "ws-1",
        workspace: { owner: "workspace", state: "ready", details: { accessUrl: "https://workspace.example.invalid/w/ws-1/" } },
        capabilityVersion: { owner: "capability", state: "ready", details: { artifactDigest: "sha256:capability" } },
        build: { owner: "build", state: "ready", details: { artifactDigest: "sha256:build" } },
        serve: { owner: "serve", state: "ready", details: {} }
      });
    }
    if (path === "/api/v2/tenant/wallet" && method === "GET") return json(cloudWalletReadback);
    if (path === "/api/v2/operator/overview" && method === "GET") {
      return json(cloudSource({
        accounts: cloudSource({ total: 1, active: 1, disabled: 0 }),
        wallet: cloudSource({ currency: "USD", usdMicros: "50000000" }),
        keys: cloudSource({ total: 1 }),
        usage: cloudSource({ todayActualCostUsdMicros: 10_000, totalActualCostUsdMicros: 25_000 }),
        workspaces: cloudSource({ total: 1 }),
        resources: cloudSource({ total: 1 }),
        reconciliation: cloudSource({ total: 0 }),
        health: cloudOperatorHealth()
      }));
    }
    if (path === "/api/v2/operator/accounts" && method === "GET") {
      return json(cloudSource({ items: [cloudOperatorAccount], total: 1, page: 1, pageSize: 20 }));
    }
    if (path === "/api/v2/operator/workspaces" && method === "GET") {
      return json(cloudSource({ items: [], total: 0, page: 1, pageSize: 20 }));
    }
    if (path === "/api/v2/operator/announcements" && method === "GET") {
      return json(cloudEmptySource({ items: [], total: 0, page: 1, pageSize: 20 }));
    }
    if (path === "/api/v2/operator/health" && method === "GET") {
      return json(cloudOperatorHealth());
    }
    if (path === "/api/v2/operator/runtime-observations" && method === "GET") {
      return json(cloudSource({ observations: [] }));
    }
    if (path === "/api/v2/operator/software-packages" && method === "GET") {
      return json(cloudSource({ configured: true, items: [] }));
    }
    if (path === "/api/v2/operator/services" && method === "GET") {
      return json({ items: services });
    }
    const telemetryMatch = /^\/api\/v2\/operator\/services\/([^/]+)\/rotate-telemetry-token$/.exec(path);
    if (telemetryMatch && method === "POST") {
      const key = request.headers()["idempotency-key"];
      if (request.headers()["x-csrf-token"] !== session.csrfToken) return json({ error: "invalid_csrf" }, 403);
      if (!key) return json({ error: "idempotency_key_required" }, 400);
      const result = rotateTelemetry(decodeURIComponent(telemetryMatch[1]), key, request.postDataJSON().reason);
      return json(result.body, result.status);
    }
    if (path === "/api/v2/operator/services/usage-summary" && method === "GET") {
      const url = new URL(request.url());
      const windowDays = Number(url.searchParams.get("windowDays") || "30");
      return json({
        windowDays,
        items: [
          {
            serviceId: "llm_gateway",
            entitledUserCount: 4,
            activeUserCount: 3,
            entitledUnusedCount: 1,
            totalAuthEvents: 42,
            totalSessions: 0,
            totalClientActiveSeconds: 0,
            totalHostOnlineSeconds: 0,
            lastUsedAt: fetchedAt,
            hasDurationTelemetry: false
          },
          {
            serviceId: "mailx_web",
            entitledUserCount: 4,
            activeUserCount: 2,
            entitledUnusedCount: 2,
            totalAuthEvents: 15,
            totalSessions: 6,
            totalClientActiveSeconds: 7200,
            totalHostOnlineSeconds: 0,
            lastUsedAt: fetchedAt,
            hasDurationTelemetry: true
          }
        ]
      });
    }
    const usageUsersMatch = /^\/api\/v2\/operator\/services\/([^/]+)\/usage-users$/.exec(path);
    if (usageUsersMatch && method === "GET") {
      const url = new URL(request.url());
      const windowDays = Number(url.searchParams.get("windowDays") || "30");
      return json({
        serviceId: decodeURIComponent(usageUsersMatch[1]),
        windowDays,
        total: 1,
        page: 1,
        pageSize: 50,
        activeTotal: 1,
        unusedTotal: 0,
        allTotal: 1,
        items: [
          {
            actorId: "user-operator",
            email: "operator@example.com",
            displayName: "Operator",
            segment: "internal_staff",
            accountStatus: "active",
            entitled: true,
            entitlementSource: "explicit_enabled",
            role: "admin",
            activeDays: 3,
            authEvents: 9,
            grantIssues: 2,
            oidcLogins: 4,
            oidcRefreshes: 3,
            sessionCount: 2,
            clientActiveSeconds: 3600,
            hostOnlineSeconds: 0,
            firstUsedAt: fetchedAt,
            lastUsedAt: fetchedAt
          }
        ]
      });
    }
    if (path === "/api/v2/operator/oidc-clients" && method === "GET") {
      return json({
        items: [
          {
            clientId: "mailx-web",
            displayName: "Mailx Web SSO",
            redirectUris: ["https://mailx.example.invalid/api/v1/auth/oidc/callback"],
            scopes: ["openid", "profile", "email", "offline_access"],
            serviceId: "mailx_web",
            public: false,
            registrationSource: "operator",
            enabled: true,
            configSource: "env_seed",
            hasClientSecret: true,
            lastUsedAt: fetchedAt
          }
        ]
      });
    }
    if (path === "/api/v2/runtime/features" && method === "GET") {
      return json({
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
    if (path === "/api/v2/admin/system/update-status" && method === "GET") {
      return json({ currentVersion: "v0.1.55", updateAvailable: false });
    }
    if (path === "/api/v2/admin/tenants" && method === "GET") {
      return json(cloudSource({ items: [], total: 0, nextCursor: undefined }));
    }
    if (path === "/api/v2/admin/recharge-records" && method === "GET") {
      return json({ items: [] });
    }
    if (path === "/api/v2/admin/receipts" && method === "GET") {
      return json({ items: [] });
    }
    if (path.startsWith("/api/v2/admin/receipts/") && method === "GET") {
      return json({ error: "receipt_not_found" }, 404);
    }
    if (path === "/api/v2/gateway/usage/months" && method === "GET") {
      return json({ currentMonth: "2026-12", archivedMonths: ["2026-11"] });
    }
    if (path === "/api/v2/account/entitlements" && method === "GET") {
      return json({
        actorId: session.actorId,
        hasWorkspaceTenant: Boolean(session.tenantId),
        linkRelay: { available: true, enabled: true },
        services: { available: true, items: [] },
        softwarePackages: { available: true, catalogConfigured: true, items: [] }
      });
    }
    if (path === "/api/v2/software/entitlements" && method === "GET") {
      return json({ catalogConfigured: true, items: [] });
    }
    if (path === "/api/v2/auth/agent-credentials" && method === "GET") {
      return json({ items: [] });
    }
    if (path === "/api/v2/tenant/transactions" && method === "GET") {
      return json({ items: [] });
    }
    if (path === "/api/v2/tenant/transactions/trend" && method === "GET") {
      const startMs = Date.parse("2026-08-14T00:00:00Z");
      const days = Array.from({ length: 14 }, (_, index) => ({
        date: new Date(startMs + index * 86_400_000).toISOString().slice(0, 10),
        confirmedChargeUSDMicros: "0",
        confirmedRefundUSDMicros: "0"
      }));
      return json({
        tenantId: session.tenantId || "tenant-fixture",
        periodStart: "2026-08-14T00:00:00Z",
        periodEnd: "2026-08-27T23:59:59Z",
        unknownChargeUSDMicros: "0",
        unknownRefundUSDMicros: "0",
        requestedChargeUSDMicros: "0",
        requestedRefundUSDMicros: "0",
        days
      });
    }
    if (path === "/api/v2/operator/features" && method === "GET") {
      return json({
        items: [
          {
            featureKey: "gateway_api_keys",
            displayName: "Gateway API Key",
            description: "API Key 管理与网关用量明细查询",
            category: "billing",
            enabled: true,
            configSource: "default",
            prerequisiteMet: true,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_GATEWAY_API_KEYS",
            calls30d: 42,
            uniqueActors30d: 4,
            calls90d: 120,
            uniqueActors90d: 8,
            calls180d: 210,
            uniqueActors180d: 10,
            lastUsedAt: fetchedAt
          },
          {
            featureKey: "usage_archive_export",
            displayName: "历史用量归档导出",
            description: "按月归档并流式导出网关消费 CSV",
            category: "billing",
            enabled: false,
            configSource: "unconfigured",
            prerequisiteMet: false,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_USAGE_ARCHIVE_EXPORT",
            parentFeatureKey: "gateway_api_keys",
            calls30d: 0,
            uniqueActors30d: 0,
            calls90d: 0,
            uniqueActors90d: 0,
            calls180d: 0,
            uniqueActors180d: 0
          },
          {
            featureKey: "billing_and_receipts",
            displayName: "账单流水与收据",
            description: "余额变动、扣款流水与调账收据管理",
            category: "billing",
            enabled: true,
            configSource: "default",
            prerequisiteMet: true,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_BILLING_AND_RECEIPTS",
            calls30d: 18,
            uniqueActors30d: 3,
            calls90d: 64,
            uniqueActors90d: 6,
            calls180d: 96,
            uniqueActors180d: 7,
            lastUsedAt: fetchedAt
          },
          {
            featureKey: "workspaces_and_agents",
            displayName: "工作空间与智能体",
            description: "工作空间创建、实例生命周期与应用凭据",
            category: "workspace",
            enabled: true,
            configSource: "default",
            prerequisiteMet: true,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_WORKSPACES_AND_AGENTS",
            calls30d: 31,
            uniqueActors30d: 3,
            calls90d: 88,
            uniqueActors90d: 5,
            calls180d: 145,
            uniqueActors180d: 6,
            lastUsedAt: fetchedAt
          },
          {
            featureKey: "oidc_provider",
            displayName: "OIDC 单点登录",
            description: "统一身份认证与附属应用 OIDC 授权",
            category: "auth",
            enabled: true,
            configSource: "default",
            prerequisiteMet: true,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_OIDC_PROVIDER",
            calls30d: 12,
            uniqueActors30d: 2,
            calls90d: 40,
            uniqueActors90d: 4,
            calls180d: 75,
            uniqueActors180d: 5,
            lastUsedAt: fetchedAt
          },
          {
            featureKey: "oidc_dynamic_registration",
            displayName: "OIDC 动态注册 (DCR)",
            description: "允许本地客户端动态注册 OIDC Client",
            category: "auth",
            enabled: true,
            configSource: "database",
            prerequisiteMet: true,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_OIDC_DYNAMIC_REGISTRATION",
            parentFeatureKey: "oidc_provider",
            calls30d: 2,
            uniqueActors30d: 1,
            calls90d: 5,
            uniqueActors90d: 2,
            calls180d: 9,
            uniqueActors180d: 2,
            lastUsedAt: fetchedAt
          },
          {
            featureKey: "restricted_software_delivery",
            displayName: "受限软件包分发",
            description: "桌面端受限软件目录与签名归档下载",
            category: "desktop",
            enabled: true,
            configSource: "default",
            prerequisiteMet: true,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_RESTRICTED_SOFTWARE_DELIVERY",
            calls30d: 4,
            uniqueActors30d: 1,
            calls90d: 11,
            uniqueActors90d: 2,
            calls180d: 19,
            uniqueActors180d: 3,
            lastUsedAt: fetchedAt
          },
          {
            featureKey: "announcements",
            displayName: "平台公告",
            description: "控制台与概览公告发布与阅读",
            category: "platform",
            enabled: true,
            configSource: "default",
            prerequisiteMet: true,
            defaultEnabled: true,
            envVar: "OPL_FEATURE_ANNOUNCEMENTS",
            calls30d: 9,
            uniqueActors30d: 3,
            calls90d: 24,
            uniqueActors90d: 5,
            calls180d: 41,
            uniqueActors180d: 6,
            lastUsedAt: fetchedAt
          }
        ]
      });
    }
    return json({ error: "unexpected_cloud_route", path }, 404);
  });
  return requests;
}

export async function loginThroughCloudBff(page: Page, origin: string): Promise<void> {
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  const email = page.getByLabel("邮箱");
  if (await email.count() === 0) return;
  await email.fill("customer@example.com");
  await page.getByLabel("密码").fill("customer-password");
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}
