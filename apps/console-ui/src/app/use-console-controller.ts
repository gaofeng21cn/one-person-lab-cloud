import { useEffect, useRef, useState } from "react";

import {
  getAccountEntitlements,
  type AccountEntitlementsDTO
} from "../api/account-entitlements-api.ts";
import { currentSession, login as loginRequest, logoutAndConfirm } from "../api/auth-api.ts";
import { authenticateWithPasskey } from "../api/passkey-api.ts";
import {
  DEFAULT_RUNTIME_FEATURES,
  loadRuntimeFeaturesOrDefault,
  type FeatureKey
} from "../api/features-api.ts";
import {
  getOperatorHealth,
  getOperatorOverview
} from "../api/console-read-api.ts";
import type {
  AuthSession,
  SourceEnvelope
} from "../api/dtos.ts";
import { clearConsoleReadPrefetches, consoleReadPrefetchTTL, prefetchConsoleRead } from "../api/console-api.ts";
import { authorizationFailureState, hasCloudTenantAccess } from "./authorization-error.ts";
import { getRouteDisabledModuleInfo, isPrefetchReadEnabled } from "./feature-modules.ts";
import {
  clearConsoleViewCache,
  consoleSessionCacheKey,
  deleteConsoleViewCache,
  readConsoleViewCache,
  writeConsoleViewCache
} from "./console-read-cache.ts";
import { safeSameOriginReturnTo } from "../console-model.ts";
import { parseConsoleRoute, useConsoleRouter, type ConsoleRoute } from "./console-router.ts";
import type {
  AdminWalletController,
  AuthStatus,
  BillingController,
  ConsoleSources,
  CustomerAnnouncementController,
  CustomerWorkspaceReadController,
  GatewayAccountReadController,
  GatewayUsageController,
  GlobalSlide,
  OperatorAccountController,
  OperatorAnnouncementController,
  OperatorResourceReadController,
  RemoteState,
  TenantLifecycleController,
  WorkspaceDeleteController,
  WorkspaceLaunchController,
  WorkspaceModelsController,
} from "./console-controller-types.ts";
import type { CustomerWorkspaceRouteScope } from "./customer-workspace-read-controller-model.ts";
import type { GatewayAccountReadRouteScope } from "./gateway-account-read-controller-model.ts";
import { useAdminWalletController } from "./use-admin-wallet-controller.ts";
import { useBillingController } from "./use-billing-controller.ts";
import { useCustomerAnnouncementController } from "./use-customer-announcement-controller.ts";
import { useCustomerWorkspaceReadController } from "./use-customer-workspace-read-controller.ts";
import { useGatewayAccountReadController } from "./use-gateway-account-read-controller.ts";
import { useGatewayUsageController } from "./use-gateway-usage-controller.ts";
import { useOperatorAccountController } from "./use-operator-account-controller.ts";
import { useOperatorAnnouncementController } from "./use-operator-announcement-controller.ts";
import { useOperatorResourceReadController } from "./use-operator-resource-read-controller.ts";
import { useTenantLifecycleController } from "./use-tenant-lifecycle-controller.ts";
import { useWorkspaceDeleteController } from "./use-workspace-delete-controller.ts";
import { useWorkspaceLaunchController } from "./use-workspace-launch-controller.ts";
import { useWorkspaceModelsController } from "./use-workspace-models-controller.ts";

const emptyRemote = <T,>(): RemoteState<T> => ({ value: null, loading: false, error: "" });
const BACKGROUND_WARMUP_DELAY_MS = 1_200;
const VISIBILITY_REVALIDATE_MIN_AGE_MS = 30_000;
const ACCOUNT_ENTITLEMENTS_CACHE_KEY = "account:entitlements";

const routePrefetchReads: Readonly<Record<string, readonly string[]>> = {
  "/admin/overview": ["/api/v2/operator/overview", "/api/v2/operator/announcements?page=1&pageSize=20"],
  "/admin/accounts": ["/api/v2/operator/accounts?page=1&pageSize=20&segment=external_commercial", "/api/v2/operator/software-packages"],
  "/admin/resources": ["/api/v2/operator/workspaces?page=1&pageSize=20"],
  "/admin/receipts": ["/api/v2/admin/receipts?limit=30"],
  "/admin/announcements": ["/api/v2/operator/announcements?page=1&pageSize=20"],
  "/admin/services": ["/api/v2/operator/services?includeDisabled=true", "/api/v2/operator/oidc-clients?includeDisabled=true"],
  "/admin/tenants": ["/api/v2/admin/tenants"],
  "/admin/system": ["/api/v2/operator/health"],
  "/console/overview": ["/api/v2/workspaces?limit=100", "/api/v2/wallet", "/api/v2/announcements?page=1&pageSize=3", "/api/v2/account/entitlements", "/api/v2/tenant/transactions?limit=5", "/api/v2/tenant/transactions/trend"],
  "/console/workspaces": ["/api/v2/workspaces?limit=100"],
  "/console/announcements": ["/api/v2/announcements?page=1&pageSize=20"],
  "/console/billing": ["/api/v2/wallet", "/api/v2/gateway/balance-history?page=1&pageSize=20", "/api/v2/workspaces?limit=100"],
  "/console/api": ["/api/v2/wallet", "/api/v2/usage/summary?period=month", "/api/v2/gateway/balance-history?page=1&pageSize=20", "/api/v2/gateway/endpoint"],
  "/console/api/keys": ["/api/v2/gateway/keys?page=1&pageSize=20&sortBy=createdAt&sortOrder=desc", "/api/v2/gateway/groups", "/api/v2/gateway/endpoint"],
  "/console/api/usage": ["/api/v2/gateway/keys?page=1&pageSize=20"]
};

function initialSources(): ConsoleSources {
  return {
    operatorOverview: emptyRemote(),
    operatorHealth: emptyRemote()
  };
}

function requestInterruption(error: unknown) {
  if (error && typeof error === "object" && "name" in error) {
    if (error.name === "TimeoutError") return "request_timeout";
    if (error.name === "AbortError") return "request_cancelled";
  }
}

export function unavailableSource<T>(source: string, error?: unknown): SourceEnvelope<T> {
  const normalizedSource = source.trim().toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_+|_+$/g, "") || "unknown";
  return {
    source,
    status: "unavailable",
    available: false,
    fetchedAt: new Date().toISOString(),
    reasonCode: requestInterruption(error) ?? `${normalizedSource}_unavailable`
  };
}

export function friendlyError(error: unknown) {
  const interruption = requestInterruption(error);
  if (interruption === "request_timeout") return "请求超时，请稍后重试";
  if (interruption === "request_cancelled") return "请求已取消";
  const payload = error && typeof error === "object" && "payload" in error
    ? (error as { payload?: unknown }).payload
    : null;
  const payloadObj = payload && typeof payload === "object" ? payload as { code?: unknown; error?: unknown } : null;
  const payloadCode = typeof payloadObj?.code === "string"
    ? payloadObj.code.trim()
    : typeof payloadObj?.error === "string"
      ? payloadObj.error.trim()
      : "";
  const raw = String(error && typeof error === "object" && "message" in error ? error.message : error || "request_failed");
  const messages: Record<string, string> = {
    not_authenticated: "登录已失效，请重新登录",
    invalid_credentials: "邮箱或密码错误，请检查后重试",
    UNAUTHENTICATED: "邮箱或密码错误，请检查后重试",
    RATE_LIMITED: "登录尝试过于频繁，请稍后再试",
    DEPENDENCY_UNAVAILABLE: "身份服务暂不可用，请稍后重试",
    CSRF_INVALID: "登录会话已过期，请刷新页面后重试",
    FORBIDDEN: "当前账号暂无此操作权限",
    account_scope_forbidden: "没有权限访问该资源",
    workspace_purchase_not_enabled: "该账户尚未获得 Workspace 新购资格",
    insufficient_balance: "可用余额不足",
    monthly_balance_insufficient: "可用余额不足",
    gateway_key_missing: "API Key 尚未就绪",
    gateway_key_ambiguous: "API Key 状态异常，请联系管理员",
    monthly_account_unmapped: "API 服务尚未开通",
    authentication_unavailable: "身份服务暂不可用，请稍后重试",
    workspace_not_found: "Workspace 不存在或无权访问",
    workspace_credentials_unavailable: "Workspace 凭证暂不可用",
    workspace_not_running: "Workspace 尚未就绪",
    workspace_reactivation_required: "Workspace 已到期，需先完成重新激活",
    upstream_unavailable: "服务暂不可用，请稍后重试"
  };
  if (payloadCode && messages[payloadCode]) return messages[payloadCode];
  if (messages[raw]) return messages[raw];
  if (/invalid (credentials|email|username|password)/i.test(raw)) return "邮箱或密码错误，请检查后重试";
  return raw.includes("failed") || raw.includes("_") ? "请求失败，请重试" : raw;
}

function assertNever(value: never): never {
  throw new Error(`Unhandled Console route: ${JSON.stringify(value)}`);
}

function authenticatedRedirect(requested: string | null, isOperator: boolean) {
  if (!requested?.startsWith("/") || requested.startsWith("//")) return "";
  try {
    const redirectUrl = new URL(requested, window.location.origin);
    const requestedRoute = redirectUrl.origin === window.location.origin ? parseConsoleRoute(redirectUrl.pathname) : null;
    return requestedRoute?.requiresSession === true
      && (requestedRoute.surface === "customer" || isOperator)
      ? requested
      : "";
  } catch {
    return "";
  }
}

function apiErrorCode(error: unknown) {
  const payload = error && typeof error === "object" && "payload" in error
    ? (error as { payload?: unknown }).payload
    : null;
  return payload && typeof payload === "object" ? String((payload as { error?: unknown }).error || "") : "";
}

function mutationError(error: unknown) {
  const code = apiErrorCode(error);
  return code ? friendlyError(code) : "结果待确认，请刷新操作状态，不要重复提交";
}

export function useConsoleController() {
  const { path, search, route, navigate } = useConsoleRouter();
  const currentRouteRef = useRef<ConsoleRoute | null>(route);
  currentRouteRef.current = route;
  const [session, setSession] = useState<AuthSession | null>(null);
  const [authStatus, setAuthStatus] = useState<AuthStatus>(route?.requiresSession ? "checking" : "public");
  const [authError, setAuthError] = useState("");
  const [sources, setSources] = useState<ConsoleSources>(initialSources);
  const [toast, setToast] = useState<{ text: string; tone: "good" | "danger" }>({ text: "", tone: "good" });
  const [refreshNonce, setRefreshNonce] = useState(0);
  const [isRefreshing, setIsRefreshing] = useState(false);
  const prefetches = useRef(new Map<string, number>());
  const prefetchSession = useRef<AbortController | null>(null);
  const warmupTimer = useRef<number | undefined>(undefined);
  const lastRouteLoadAtRef = useRef(0);
  const [globalSlide, setGlobalSlide] = useState<GlobalSlide>("");
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [accountEntitlements, setAccountEntitlements] = useState<RemoteState<AccountEntitlementsDTO>>(emptyRemote);
  const entitlementsGeneration = useRef(0);
  const [runtimeFeatures, setRuntimeFeatures] = useState<Record<FeatureKey, boolean>>(() => ({ ...DEFAULT_RUNTIME_FEATURES }));
  const featuresGeneration = useRef(0);
  const loadedFeaturesUserIdRef = useRef("");

  const requestGeneration = useRef(0);
  const sessionGeneration = useRef(0);
  const loginAttemptGeneration = useRef(0);
  const loginAbortController = useRef<AbortController | null>(null);
  const logoutAttemptGeneration = useRef(0);
  const logoutInFlight = useRef(false);
  const logoutState = useRef<"idle" | "pending" | "unconfirmed">("idle");
  const sessionRef = useRef<AuthSession | null>(null);
  const toastTimer = useRef<number | undefined>(undefined);

  const updateSource = <K extends keyof ConsoleSources>(key: K, patch: Partial<RemoteState<ConsoleSources[K]["value"]>>) => {
    setSources((current) => ({ ...current, [key]: { ...current[key], ...patch } } as ConsoleSources));
  };

  const beginSource = <K extends keyof ConsoleSources>(key: K) => updateSource(key, { loading: true, error: "" });

  const failSource = <K extends keyof ConsoleSources>(key: K, error: unknown) => {
    updateSource(key, { loading: false, error: friendlyError(error) });
  };

  const flash = (text: string, tone: "good" | "danger" = "good") => {
    setToast({ text, tone });
    if (toastTimer.current) window.clearTimeout(toastTimer.current);
    toastTimer.current = window.setTimeout(() => setToast({ text: "", tone: "good" }), 3200);
  };

  const cancelBackgroundWarmup = () => {
    if (warmupTimer.current !== undefined) {
      window.clearTimeout(warmupTimer.current);
      warmupTimer.current = undefined;
    }
  };

  const resetConsoleState = () => {
    cancelBackgroundWarmup();
    prefetchSession.current?.abort();
    prefetchSession.current = null;
    prefetches.current.clear();
    clearConsoleReadPrefetches();
    clearConsoleViewCache();
    lastRouteLoadAtRef.current = 0;
    setIsRefreshing(false);
    setSources(initialSources());
    setGlobalSlide("");
    workspaceLaunchCapability.reset();
    workspaceDeleteCapability.reset();
    gatewayUsageCapability.reset();
    billingCapability.reset();
    operatorAccountCapability.reset();
    operatorAnnouncementCapability.reset();
    operatorResourceReadCapability.reset();
    tenantLifecycleCapability.reset();
    customerAnnouncementCapability.reset();
    gatewayAccountReadCapability.reset();
    customerWorkspaceReadCapability.reset();
    workspaceModelsCapability.reset();
    entitlementsGeneration.current += 1;
    setAccountEntitlements(emptyRemote());
    featuresGeneration.current += 1;
    loadedFeaturesUserIdRef.current = "";
    setRuntimeFeatures({ ...DEFAULT_RUNTIME_FEATURES });
  };

  const invalidateLoginAttempt = () => {
    loginAttemptGeneration.current += 1;
    loginAbortController.current?.abort();
    loginAbortController.current = null;
  };

  const replaceSession = (next: AuthSession | null) => {
    invalidateLoginAttempt();
    logoutAttemptGeneration.current += 1;
    logoutInFlight.current = false;
    logoutState.current = "idle";
    sessionGeneration.current += 1;
    requestGeneration.current += 1;
    resetConsoleState();
    sessionRef.current = next;
    setSession(next);
  };

  const refreshRuntimeFeatures = async () => {
    const activeSession = sessionRef.current;
    if (!activeSession) {
      setRuntimeFeatures({ ...DEFAULT_RUNTIME_FEATURES });
      return;
    }
    const featureGen = ++featuresGeneration.current;
    const expectedUserId = activeSession.user.id;
    const next = await loadRuntimeFeaturesOrDefault();
    if (featureGen !== featuresGeneration.current || sessionRef.current?.user.id !== expectedUserId) return;
    loadedFeaturesUserIdRef.current = expectedUserId;
    setRuntimeFeatures(next);
  };

  const ensureRuntimeFeatures = (activeSession: AuthSession) => {
    if (loadedFeaturesUserIdRef.current === activeSession.user.id) return;
    void refreshRuntimeFeatures();
  };

  const isFeatureEnabled = (key: FeatureKey) => runtimeFeatures[key] === true;

  const isRequestCurrent = (generation: number, userId?: string) => generation === requestGeneration.current
    && (!userId || sessionRef.current?.user.id === userId);

  const currentMutationRequest = () => {
    const generation = sessionGeneration.current;
    const userId = sessionRef.current?.user.id;
    return () => generation === sessionGeneration.current && userId === sessionRef.current?.user.id;
  };

  const activeWorkspaceId = route?.kind === "customer.workspace-detail" || route?.kind === "customer.workspace-models" ? route.workspaceId : "";
  const gatewayAccountReadScope: GatewayAccountReadRouteScope = route?.kind === "customer.overview"
    ? "overview"
    : route?.kind === "customer.workspace-new"
      ? "workspace_launch"
      : route?.kind === "customer.billing"
        ? "billing"
        : route?.kind === "customer.api.overview"
          ? "api_overview"
          : route?.kind === "customer.api.keys" ? "keys" : "inactive";
  const customerWorkspaceReadScope: CustomerWorkspaceRouteScope = route?.kind === "customer.overview"
    ? { kind: "overview" }
    : route?.kind === "customer.workspaces"
      ? { kind: "list" }
      : route?.kind === "customer.workspace-detail"
        ? { kind: "detail", workspaceId: activeWorkspaceId }
        : route?.kind === "customer.workspace-models"
          ? { kind: "models", workspaceId: activeWorkspaceId }
          : route?.kind === "customer.billing" ? { kind: "terms" } : { kind: "inactive" };

  const gatewayAccountReadCapability = useGatewayAccountReadController({
    scope: gatewayAccountReadScope,
    currentSession: () => sessionRef.current,
    friendlyError,
    unavailableSource
  });
  const gatewayAccountRead: GatewayAccountReadController = gatewayAccountReadCapability;

  const customerWorkspaceReadCapability = useCustomerWorkspaceReadController({
    scope: customerWorkspaceReadScope,
    currentSession: () => sessionRef.current,
    friendlyError,
    unavailableSource
  });
  const customerWorkspaceRead: CustomerWorkspaceReadController = customerWorkspaceReadCapability;

  const workspaceModelsCapability = useWorkspaceModelsController({
    active: route?.kind === "customer.workspace-models",
    workspaceId: activeWorkspaceId,
    currentSession: () => sessionRef.current,
    friendlyError,
    unavailableSource,
    flash
  });
  const workspaceModels: WorkspaceModelsController = workspaceModelsCapability;

  const activeWorkspace = customerWorkspaceRead.activeWorkspace;

  const workspaceLaunchCapability = useWorkspaceLaunchController({
    session,
    wallet: gatewayAccountRead.wallet,
    isRequestCurrent,
    currentMutationRequest,
    currentRequestGeneration: () => requestGeneration.current,
    flash,
    friendlyError
  });
  const workspaceLaunch: WorkspaceLaunchController = workspaceLaunchCapability;

  // Deletion selects the authenticated Workspace owner through its API adapter.
  const workspaceDeleteCapability = useWorkspaceDeleteController({
    session,
    workspace: activeWorkspace,
    activeWorkspaceId: route?.kind !== "customer.workspace-detail" ? "" : activeWorkspaceId,
    currentMutationRequest,
    flash,
    friendlyError
  });
  const workspaceDelete: WorkspaceDeleteController = workspaceDeleteCapability;

  const operatorAccountCapability = useOperatorAccountController({
    active: route?.kind === "admin.accounts",
    currentSession: () => sessionRef.current,
    flash,
    friendlyError,
    mutationError,
    unavailableSource
  });
  const operatorAccounts: OperatorAccountController = operatorAccountCapability;

  const customerAnnouncementCapability = useCustomerAnnouncementController({
    scope: route?.kind === "customer.overview"
      ? "overview"
      : route?.kind === "customer.announcements" ? "list" : "",
    currentSession: () => sessionRef.current,
    flash,
    friendlyError,
    unavailableSource
  });
  const customerAnnouncements: CustomerAnnouncementController = customerAnnouncementCapability;

  const operatorAnnouncementCapability = useOperatorAnnouncementController({
    active: route?.kind === "admin.overview" || route?.kind === "admin.announcements",
    currentSession: () => sessionRef.current,
    flash,
    friendlyError,
    mutationError,
    unavailableSource
  });
  const operatorAnnouncements: OperatorAnnouncementController = operatorAnnouncementCapability;

  const operatorResourceReadCapability = useOperatorResourceReadController({
    active: route?.kind === "admin.resources",
    currentSession: () => sessionRef.current,
    friendlyError,
    unavailableSource
  });
  const operatorResourceRead: OperatorResourceReadController = operatorResourceReadCapability;

  // The tenant lifecycle reads the Tenant owner's own status.
  const tenantLifecycleCapability = useTenantLifecycleController({
    active: route?.kind === "admin.tenants",
    currentSession: () => sessionRef.current,
    flash,
    friendlyError,
    mutationError,
    unavailableSource
  });
  const tenantLifecycle: TenantLifecycleController = tenantLifecycleCapability;

  // The administrator's balance change is the Gateway owner's own money
  // command, addressed to a Tenant.
  const adminWalletCapability = useAdminWalletController({
    active: route?.kind === "admin.tenants" || route?.kind === "admin.accounts",
    currentSession: () => sessionRef.current,
    flash,
    friendlyError,
    mutationError,
    unavailableSource
  });
  const adminWallet: AdminWalletController = adminWalletCapability;

  const billingCapability = useBillingController({
    route: route?.kind === "customer.overview"
      ? "overview"
      : route?.kind === "customer.billing" ? "billing" : "",
    currentSession: () => sessionRef.current,
    friendlyError,
    unavailableSource
  });
  const billing: BillingController = billingCapability;

  const requestedUsageKeyId = route?.kind === "customer.api.usage"
    ? (new URLSearchParams(search).get("keyId")?.trim() || "")
    : "";
  const gatewayUsageCapability = useGatewayUsageController({
    active: route?.kind === "customer.api.usage",
    requestedKeyId: requestedUsageKeyId,
    usageArchiveEnabled: runtimeFeatures.usage_archive_export,
    onFlash: flash,
    currentSession: () => sessionRef.current,
    friendlyError
  });
  const gatewayUsage: GatewayUsageController = gatewayUsageCapability;

  const loadWorkspaceAccess = async () => {
    // The Console reads the whole customer Workspace projection from the
    // Workspace owner, including its access URL and delivery state. The
    // Control Plane runtime-status and gateway-budget routes describe a
    // Workspace that owner does not have, so they are not read for an owner
    // Workspace.
    await customerWorkspaceReadCapability.load();
  };

  const loadOperatorOverview = async (generation: number, activeSession: AuthSession) => {
    beginSource("operatorOverview");
    try {
      const result = await getOperatorOverview();
      if (isRequestCurrent(generation, activeSession.user.id)) updateSource("operatorOverview", { value: result, loading: false, error: "" });
    } catch (error) {
      if (!isRequestCurrent(generation, activeSession.user.id)) return;
      const authorization = authorizationFailureState(error);
      if (authorization) updateSource("operatorOverview", authorization);
      else failSource("operatorOverview", error);
    }
  };

  const loadOperatorHealth = async (generation: number, activeSession: AuthSession) => {
    beginSource("operatorHealth");
    try {
      const result = await getOperatorHealth();
      if (isRequestCurrent(generation, activeSession.user.id)) updateSource("operatorHealth", { value: result, loading: false, error: "" });
    } catch (error) {
      if (!isRequestCurrent(generation, activeSession.user.id)) return;
      const authorization = authorizationFailureState(error);
      if (authorization) updateSource("operatorHealth", authorization);
      else failSource("operatorHealth", error);
    }
  };

  const loadAccountEntitlements = async (generation: number, activeSession: AuthSession) => {
    const entGen = ++entitlementsGeneration.current;
    const sessionKey = consoleSessionCacheKey(activeSession);
    const cached = readConsoleViewCache<AccountEntitlementsDTO>(sessionKey, ACCOUNT_ENTITLEMENTS_CACHE_KEY);
    setAccountEntitlements((current) => ({ ...current, value: current.value ?? cached, loading: true, error: "" }));
    try {
      const value = await getAccountEntitlements();
      if (entGen !== entitlementsGeneration.current || !isRequestCurrent(generation, activeSession.user.id)) return;
      writeConsoleViewCache(sessionKey, ACCOUNT_ENTITLEMENTS_CACHE_KEY, value);
      setAccountEntitlements({ value, loading: false, error: "" });
    } catch (error) {
      if (entGen !== entitlementsGeneration.current || !isRequestCurrent(generation, activeSession.user.id)) return;
      deleteConsoleViewCache(sessionKey, ACCOUNT_ENTITLEMENTS_CACHE_KEY);
      setAccountEntitlements((current) => ({ ...current, ...authorizationFailureState(error), loading: false, error: friendlyError(error) }));
    }
  };

  const loadRoute = async (generation: number, activeSession: AuthSession, activeRoute: ConsoleRoute) => {
    if (getRouteDisabledModuleInfo(activeRoute, isFeatureEnabled, activeSession.isOperator === true)) {
      return;
    }
    switch (activeRoute.kind) {
      case "public.home":
      case "public.login":
      case "public.forbidden":
      case "customer.publisher":
      case "customer.agents":
      case "customer.agent-detail":
        return;
      case "customer.overview":
        await Promise.all([
          ...(isFeatureEnabled("workspaces_and_agents") ? [customerWorkspaceReadCapability.load()] : []),
          gatewayAccountReadCapability.load(),
          ...(isFeatureEnabled("billing_and_receipts") ? [billingCapability.loadOverview()] : []),
          ...(isFeatureEnabled("announcements") ? [customerAnnouncementCapability.load()] : []),
          loadAccountEntitlements(generation, activeSession)
        ]);
        return;
      case "customer.connections":
        await loadAccountEntitlements(generation, activeSession);
        return;
      case "customer.workspaces":
        await Promise.all([customerWorkspaceReadCapability.load(), workspaceLaunchCapability.recover(generation, activeSession)]);
        return;
      case "customer.workspace-new":
        await Promise.all([gatewayAccountReadCapability.load(), workspaceLaunchCapability.loadCatalog(generation, activeSession), workspaceLaunchCapability.recover(generation, activeSession)]);
        return;
      case "customer.workspace-detail":
        await loadWorkspaceAccess();
        return;
      case "customer.workspace-models":
        await Promise.all([customerWorkspaceReadCapability.load(), workspaceModelsCapability.load()]);
        return;
      case "customer.api.overview":
        await gatewayAccountReadCapability.load();
        return;
      case "customer.api.usage":
        await gatewayUsageCapability.load();
        return;
      case "customer.api.keys":
        await gatewayAccountReadCapability.load();
        return;
      case "customer.billing":
        await Promise.all([
          ...(isFeatureEnabled("workspaces_and_agents") ? [customerWorkspaceReadCapability.load()] : []),
          gatewayAccountReadCapability.load(),
          billingCapability.loadBilling()
        ]);
        return;
      case "customer.announcements":
        await customerAnnouncementCapability.load();
        return;
      case "admin.overview":
        await Promise.all([
          loadOperatorOverview(generation, activeSession),
          ...(isFeatureEnabled("announcements") ? [operatorAnnouncementCapability.load()] : [])
        ]);
        return;
      case "admin.accounts":
        await operatorAccountCapability.load();
        return;
      case "admin.billing":
        return;
      case "admin.resources":
        await operatorResourceReadCapability.load();
        return;
      case "admin.receipts":
        return;
      case "admin.system":
        await loadOperatorHealth(generation, activeSession);
        return;
      case "admin.announcements":
        await operatorAnnouncementCapability.load();
        return;
      case "admin.services":
        return;
      case "admin.tenants":
        await tenantLifecycleCapability.load();
        return;
      default:
        assertNever(activeRoute);
    }
  };

  useEffect(() => {
    if (route?.kind !== "public.login") invalidateLoginAttempt();
    cancelBackgroundWarmup();
    const generation = ++requestGeneration.current;
    setSidebarOpen(false);
    setGlobalSlide("");
    if (logoutState.current !== "idle") return;
    if (!route?.requiresSession) {
      setIsRefreshing(false);
      setAuthStatus("public");
      setAuthError("");
      if (route?.kind === "public.home") {
        const safeReturnTo = safeSameOriginReturnTo(new URLSearchParams(window.location.search).get("return_to"), window.location.origin);
        if (safeReturnTo) {
          navigate(`/login?return_to=${encodeURIComponent(safeReturnTo)}`, true);
        }
      }
      return;
    }
    if (!sessionRef.current) setAuthStatus("checking");
    setAuthError("");
    const run = async () => {
      let activeSession = sessionRef.current;
      try {
        if (!activeSession) {
          activeSession = await currentSession();
          if (generation !== requestGeneration.current) return;
          if (!activeSession) {
            navigate(`/login?redirect=${encodeURIComponent(window.location.pathname + window.location.search)}`);
            return;
          }
          sessionRef.current = activeSession;
          setSession(activeSession);
        }
        if (route.surface === "admin" && activeSession.isOperator !== true) {
          navigate("/403");
          return;
        }
        setAuthStatus("ready");
        ensureRuntimeFeatures(activeSession);
      } catch (error) {
        if (generation === requestGeneration.current) {
          setIsRefreshing(false);
          setAuthStatus("error");
          setAuthError(friendlyError(error));
        }
        return;
      }
      setIsRefreshing(true);
      try {
        await loadRoute(generation, activeSession, route);
      } finally {
        if (generation === requestGeneration.current) {
          lastRouteLoadAtRef.current = Date.now();
          setIsRefreshing(false);
        }
      }
      if (
        generation === requestGeneration.current
        && route.kind === "customer.overview"
        && logoutState.current === "idle"
      ) {
        warmupTimer.current = window.setTimeout(() => {
          warmupTimer.current = undefined;
          if (
            generation !== requestGeneration.current
            || currentRouteRef.current?.kind !== "customer.overview"
            || sessionRef.current?.user.id !== activeSession.user.id
            || logoutState.current !== "idle"
          ) return;
          void Promise.allSettled([
            prefetchRoute("/console/api"),
            prefetchRoute("/console/api/keys"),
            prefetchRoute("/console/announcements")
          ]);
        }, BACKGROUND_WARMUP_DELAY_MS);
      }
    };
    void run().catch((error: unknown) => {
      if (generation === requestGeneration.current) flash(friendlyError(error), "danger");
    });
  }, [path, search]);

  const prefetchRoute = async (targetPath: string) => {
    const target = parseConsoleRoute(targetPath);
    const current = currentRouteRef.current;
    const activeSession = sessionRef.current;
    if (!target || target.kind === current?.kind || !current?.requiresSession
        || !activeSession || logoutState.current !== "idle" || (target.surface === "admin" && !activeSession.isOperator)) return;
    const reads = routePrefetchReads[target.path];
    if (!reads || (prefetches.current.get(target.path) ?? 0) > Date.now()) return;
    prefetches.current.set(target.path, Date.now() + consoleReadPrefetchTTL);
    const branch = prefetchSession.current ??= new AbortController();
    const foreground = routePrefetchReads[current.path === "/admin" || current.path === "/console" ? `${current.path}/overview` : current.path];
    const eligibleReads = reads.filter((read) => !foreground?.includes(read)
      && isPrefetchReadEnabled(read, isFeatureEnabled)
      && ((!read.startsWith("/api/v2/workspaces") && !read.startsWith("/api/v2/tenant/")) || hasCloudTenantAccess(activeSession)));
    await Promise.all(eligibleReads.map((read) => prefetchConsoleRead(read, branch.signal)));
  };

  const loadRouteRef = useRef(loadRoute);
  loadRouteRef.current = loadRoute;

  useEffect(() => {
    const onVisibilityChange = () => {
      if (document.visibilityState !== "visible") return;
      if (logoutState.current !== "idle") return;
      const activeSession = sessionRef.current;
      const activeRoute = currentRouteRef.current;
      if (!activeSession || !activeRoute?.requiresSession) return;
      if (Date.now() - lastRouteLoadAtRef.current < VISIBILITY_REVALIDATE_MIN_AGE_MS) return;
      const activeElement = document.activeElement;
      if (activeElement?.matches('input, textarea, select, [contenteditable="true"], [contenteditable=""]')) return;
      if (document.querySelector("dialog[open]")) return;
      const generation = ++requestGeneration.current;
      setIsRefreshing(true);
      void loadRouteRef.current(generation, activeSession, activeRoute)
        .catch(() => {})
        .finally(() => {
          if (generation === requestGeneration.current) {
            lastRouteLoadAtRef.current = Date.now();
            setIsRefreshing(false);
          }
        });
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => document.removeEventListener("visibilitychange", onVisibilityChange);
  }, []);

  useEffect(() => () => {
    cancelBackgroundWarmup();
    invalidateLoginAttempt();
    logoutAttemptGeneration.current += 1;
    logoutInFlight.current = false;
    requestGeneration.current += 1;
    sessionGeneration.current += 1;
    if (toastTimer.current) window.clearTimeout(toastTimer.current);
  }, []);

  const completeAuthenticatedSession = (next: AuthSession) => {
    replaceSession(next);
    setAuthStatus("ready");
    const params = new URLSearchParams(window.location.search);
    const safeReturnTo = safeSameOriginReturnTo(params.get("return_to"), window.location.origin);
    if (safeReturnTo) {
      window.location.assign(safeReturnTo);
      return;
    }
    const requested = params.get("redirect");
    navigate(authenticatedRedirect(requested, next.isOperator === true) || "/console/overview");
  };

  const submitLogin = async (email: string, password: string, rememberMe = true) => {
    invalidateLoginAttempt();
    const attempt = loginAttemptGeneration.current;
    const abortController = new AbortController();
    loginAbortController.current = abortController;
    setAuthError("");
    setAuthStatus("checking");
    try {
      const next = await loginRequest({ email, password, rememberMe }, abortController.signal);
      if (attempt !== loginAttemptGeneration.current || abortController.signal.aborted || logoutState.current !== "idle" || currentRouteRef.current?.kind !== "public.login") return;
      completeAuthenticatedSession(next);
    } catch (error) {
      if (attempt !== loginAttemptGeneration.current || abortController.signal.aborted) return;
      setAuthStatus("public");
      setAuthError(friendlyError(error));
    } finally {
      if (attempt === loginAttemptGeneration.current) loginAbortController.current = null;
    }
  };

  const completePasskeySession = (next: AuthSession) => {
    invalidateLoginAttempt();
    if (logoutState.current !== "idle" || currentRouteRef.current?.kind !== "public.login") return;
    setAuthError("");
    completeAuthenticatedSession(next);
  };

  const submitPasskeyLogin = async (rememberMe = true) => {
    invalidateLoginAttempt();
    const attempt = loginAttemptGeneration.current;
    const abortController = new AbortController();
    loginAbortController.current = abortController;
    setAuthError("");
    setAuthStatus("checking");
    try {
      const result = await authenticateWithPasskey({ conditional: false, rememberMe, signal: abortController.signal });
      if (attempt !== loginAttemptGeneration.current || abortController.signal.aborted || logoutState.current !== "idle" || currentRouteRef.current?.kind !== "public.login") return;
      if (result.status === "cancelled") {
        setAuthStatus("public");
        return;
      }
      completeAuthenticatedSession(result.session);
    } catch (error) {
      if (attempt !== loginAttemptGeneration.current || abortController.signal.aborted) return;
      setAuthStatus("public");
      setAuthError(friendlyError(error));
    } finally {
      if (attempt === loginAttemptGeneration.current) loginAbortController.current = null;
    }
  };

  const signOut = async () => {
    const activeSession = sessionRef.current;
    if (!activeSession || logoutInFlight.current) return;
    invalidateLoginAttempt();
    logoutInFlight.current = true;
    const attempt = ++logoutAttemptGeneration.current;
    logoutState.current = "pending";
    requestGeneration.current += 1;
    sessionGeneration.current += 1;
    resetConsoleState();
    setAuthError("");
    setAuthStatus("logout_pending");

    const result = await logoutAndConfirm(activeSession.csrfToken);
    if (attempt !== logoutAttemptGeneration.current) return;
    logoutInFlight.current = false;
    if (result.state === "confirmed") {
      replaceSession(null);
      setAuthStatus("public");
      navigate("/", true);
      return;
    }

    logoutState.current = "unconfirmed";
    if (result.session) {
      sessionRef.current = result.session;
      setSession(result.session);
    }
    setAuthError(result.reason === "session_still_active"
      ? "服务器仍报告当前登录会话有效。受保护内容已隐藏，请重试退出。"
      : "无法确认服务器会话是否已撤销。受保护内容已隐藏，请重试退出。");
    setAuthStatus("logout_unconfirmed");
  };

  const refreshCurrentPage = async () => {
    if (!session || !route) return;
    clearConsoleReadPrefetches();
    setRefreshNonce((current) => current + 1);
    const generation = ++requestGeneration.current;
    setIsRefreshing(true);
    try {
      await Promise.all([
        loadRoute(generation, session, route),
        refreshRuntimeFeatures()
      ]);
    } finally {
      if (generation === requestGeneration.current) {
        lastRouteLoadAtRef.current = Date.now();
        setIsRefreshing(false);
      }
    }
  };

  const copyText = async (value: string | undefined, message: string) => {
    if (!value) return;
    try {
      await navigator.clipboard.writeText(value);
      flash(message);
    } catch {
      flash("复制失败，请重试", "danger");
    }
  };

  const isAdminRoute = route?.surface === "admin";
  const isKnownRoute = route !== null;
  const pageTitle = route?.title ?? "页面不存在";

  return {
    path,
    route,
    navigate,
    session,
    authStatus,
    authError,
    sources,
    toast,
    search,
    pageTitle,
    isAdminRoute,
    isKnownRoute,
    sidebarOpen,
    setSidebarOpen,
    globalSlide,
    setGlobalSlide: (slide: GlobalSlide) => setGlobalSlide(slide),
    submitLogin,
    submitPasskeyLogin,
    completePasskeySession,
    signOut,
    refreshCurrentPage,
    refreshNonce,
    isRefreshing,
    prefetchRoute,
    gatewayAccountRead,
    customerWorkspaceRead,
    workspaceModels,
    workspaceLaunch,
    workspaceDeleteBusy: workspaceDelete.busy,
    workspaceDeleteIssue: workspaceDelete.issue,
    workspaceDeletion: workspaceDelete.operation,
    workspaceDeletionLoading: workspaceDelete.loading,
    refreshWorkspaceDeletion: workspaceDelete.refresh,
    deleteCurrentWorkspace: workspaceDelete.deleteCurrentWorkspace,
    copyText,
    flash,
    accountEntitlements,
    runtimeFeatures,
    isFeatureEnabled,
    refreshRuntimeFeatures,
    billing,
    customerAnnouncements,
    gatewayUsage,
    operatorAccounts,
    operatorAnnouncements,
    operatorResourceRead,
    tenantLifecycle,
    adminWallet,
  };
}

export type ConsoleController = ReturnType<typeof useConsoleController>;
