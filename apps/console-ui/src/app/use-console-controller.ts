import { useEffect, useRef, useState } from "react";

import {
  getAccountEntitlements,
  type AccountEntitlementsDTO
} from "../api/account-entitlements-api.ts";
import { currentSession, login as loginRequest, logoutAndConfirm } from "../api/auth-api.ts";
import {
  getOperatorHealth,
  getOperatorOverview,
  getOperatorReconciliation
} from "../api/console-read-api.ts";
import type {
  AuthSession,
  SourceEnvelope
} from "../api/dtos.ts";
import {
  getWorkspaceGatewayBudget
} from "../api/workspaces-api.ts";
import { authorizationFailureState } from "./authorization-error.ts";
import { cloudIdentity } from "./console-identity.ts";
import { parseConsoleRoute, useConsoleRouter, type ConsoleRoute } from "./console-router.ts";
import type {
  AdminWalletController,
  AuthStatus,
  BillingController,
  ConsoleSources,
  CustomerAnnouncementController,
  CustomerWorkspaceReadController,
  FabricRuntimeReadController,
  GatewayAccountReadController,
  GatewayUsageController,
  GlobalSlide,
  OperatorAccountController,
  OperatorAnnouncementController,
  OperatorResourceReadController,
  RemoteState,
  TenantLifecycleController,
  WalletAdjustmentController,
  WorkspaceBudgetController,
  WorkspaceDeleteController,
  WorkspaceLaunchController,
  WorkspaceModelsController,
  WorkspaceRenewalController,
  WorkspaceSecretController,
  WorkspaceSourceProjectionLease
} from "./console-controller-types.ts";
import type { CustomerWorkspaceRouteScope } from "./customer-workspace-read-controller-model.ts";
import type { GatewayAccountReadRouteScope } from "./gateway-account-read-controller-model.ts";
import { useAdminWalletController } from "./use-admin-wallet-controller.ts";
import { useBillingController } from "./use-billing-controller.ts";
import { useCustomerAnnouncementController } from "./use-customer-announcement-controller.ts";
import { useCustomerWorkspaceReadController } from "./use-customer-workspace-read-controller.ts";
import { useFabricRuntimeReadController } from "./use-fabric-runtime-read-controller.ts";
import { useGatewayAccountReadController } from "./use-gateway-account-read-controller.ts";
import { useGatewayUsageController } from "./use-gateway-usage-controller.ts";
import { useOperatorAccountController } from "./use-operator-account-controller.ts";
import { useOperatorAnnouncementController } from "./use-operator-announcement-controller.ts";
import { useOperatorResourceReadController } from "./use-operator-resource-read-controller.ts";
import { useTenantLifecycleController } from "./use-tenant-lifecycle-controller.ts";
import { useWorkspaceBudgetController } from "./use-workspace-budget-controller.ts";
import { useWorkspaceDeleteController } from "./use-workspace-delete-controller.ts";
import { useWorkspaceLaunchController } from "./use-workspace-launch-controller.ts";
import { useWorkspaceModelsController } from "./use-workspace-models-controller.ts";
import { useWorkspaceRenewalController } from "./use-workspace-renewal-controller.ts";
import { useWorkspaceSecretController } from "./use-workspace-secret-controller.ts";
import { useWalletAdjustmentController } from "./use-wallet-adjustment-controller.ts";

const emptyRemote = <T,>(): RemoteState<T> => ({ value: null, loading: false, error: "" });

function initialSources(): ConsoleSources {
  return {
    workspaceBudget: emptyRemote(),
    operatorOverview: emptyRemote(),
    operatorReconciliation: emptyRemote(),
    operatorHealth: emptyRemote()
  };
}

export function unavailableSource<T>(source: string): SourceEnvelope<T> {
  const normalizedSource = source.trim().toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_+|_+$/g, "") || "unknown";
  return {
    source,
    status: "unavailable",
    available: false,
    fetchedAt: new Date().toISOString(),
    reasonCode: `${normalizedSource}_unavailable`
  };
}

export function friendlyError(error: unknown) {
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
  const { path, route, navigate } = useConsoleRouter();
  const currentRouteRef = useRef<ConsoleRoute | null>(route);
  currentRouteRef.current = route;
  const [session, setSession] = useState<AuthSession | null>(null);
  const [authStatus, setAuthStatus] = useState<AuthStatus>(route?.requiresSession ? "checking" : "public");
  const [authError, setAuthError] = useState("");
  const [sources, setSources] = useState<ConsoleSources>(initialSources);
  const [toast, setToast] = useState<{ text: string; tone: "good" | "danger" }>({ text: "", tone: "good" });
  const [globalSlide, setGlobalSlide] = useState<GlobalSlide>("");
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [accountEntitlements, setAccountEntitlements] = useState<RemoteState<AccountEntitlementsDTO>>(emptyRemote);
  const entitlementsGeneration = useRef(0);

  const requestGeneration = useRef(0);
  const sessionGeneration = useRef(0);
  const loginAttemptGeneration = useRef(0);
  const loginAbortController = useRef<AbortController | null>(null);
  const logoutAttemptGeneration = useRef(0);
  const logoutInFlight = useRef(false);
  const logoutState = useRef<"idle" | "pending" | "unconfirmed">("idle");
  const sessionRef = useRef<AuthSession | null>(null);
  const workspaceBudgetRequestGeneration = useRef(0);
  const toastTimer = useRef<number | undefined>(undefined);

  const updateSource = <K extends keyof ConsoleSources>(key: K, patch: Partial<RemoteState<ConsoleSources[K]["value"]>>) => {
    setSources((current) => ({ ...current, [key]: { ...current[key], ...patch } } as ConsoleSources));
  };

  const beginSource = <K extends keyof ConsoleSources>(key: K) => updateSource(key, { loading: true, error: "" });

  const failSource = <K extends keyof ConsoleSources>(key: K, error: unknown, fallback?: ConsoleSources[K]["value"]) => {
    updateSource(key, { loading: false, error: friendlyError(error), ...(fallback !== undefined ? { value: fallback } : {}) });
  };

  const flash = (text: string, tone: "good" | "danger" = "good") => {
    setToast({ text, tone });
    if (toastTimer.current) window.clearTimeout(toastTimer.current);
    toastTimer.current = window.setTimeout(() => setToast({ text: "", tone: "good" }), 3200);
  };

  const resetConsoleState = () => {
    workspaceSecretCapability.reset();
    setSources(initialSources());
    setGlobalSlide("");
    workspaceLaunchCapability.reset();
    walletAdjustmentCapability.reset();
    workspaceDeleteCapability.reset();
    workspaceRenewalCapability.reset();
    workspaceBudgetCapability.reset();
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
    fabricRuntimeReadCapability.reset();
    entitlementsGeneration.current += 1;
    setAccountEntitlements(emptyRemote());
    workspaceBudgetRequestGeneration.current += 1;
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

  const isRequestCurrent = (generation: number, userId?: string) => generation === requestGeneration.current
    && (!userId || sessionRef.current?.user.id === userId);

  const currentMutationRequest = () => {
    const generation = sessionGeneration.current;
    const userId = sessionRef.current?.user.id;
    return () => generation === sessionGeneration.current && userId === sessionRef.current?.user.id;
  };

  const workspaceBudgetProjectionLease = (): WorkspaceSourceProjectionLease => {
    const generation = workspaceBudgetRequestGeneration.current;
    return {
      isCurrent: () => generation === workspaceBudgetRequestGeneration.current,
      commit: () => {
        if (generation !== workspaceBudgetRequestGeneration.current) return false;
        workspaceBudgetRequestGeneration.current += 1;
        return true;
      }
    };
  };

  const activeWorkspaceId = route?.kind === "customer.workspace-detail" || route?.kind === "customer.workspace-models" ? route.workspaceId : "";
  const gatewayAccountReadScope: GatewayAccountReadRouteScope = route?.kind === "customer.overview"
    ? "overview"
    : route?.kind === "customer.workspace-new" && cloudIdentity
      ? "workspace_launch"
      : route?.kind === "customer.billing" && cloudIdentity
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

  const fabricRuntimeReadCapability = useFabricRuntimeReadController({
    active: customerWorkspaceReadScope.kind === "detail",
    workspaceId: activeWorkspaceId,
    currentSession: () => sessionRef.current,
    friendlyError,
    unavailableSource
  });
  const fabricRuntimeRead: FabricRuntimeReadController = fabricRuntimeReadCapability;
  const activeWorkspace = customerWorkspaceRead.activeWorkspace;
  // The Control Plane's credential, renewal and budget controllers all act on
  // a Workspace the Control Plane owns. A cloud-identity Workspace belongs
  // to the Workspace owner, so those
  // controllers receive no Workspace under that identity instead of addressing
  // Control Plane routes that do not describe it.
  const controlPlaneWorkspace = cloudIdentity ? null : activeWorkspace;
  const controlPlaneWorkspaceId = cloudIdentity ? "" : activeWorkspaceId;

  const workspaceSecretCapability = useWorkspaceSecretController({
    session,
    workspace: controlPlaneWorkspace,
    activeWorkspaceId: controlPlaneWorkspaceId,
    currentMutationRequest,
    flash,
    friendlyError
  });
  const workspaceSecrets: WorkspaceSecretController = workspaceSecretCapability;

  const workspaceLaunchCapability = useWorkspaceLaunchController({
    session,
    wallet: gatewayAccountRead.wallet,
    isRequestCurrent,
    currentMutationRequest,
    currentRequestGeneration: () => requestGeneration.current,
    navigate,
    flash,
    friendlyError
  });
  const workspaceLaunch: WorkspaceLaunchController = workspaceLaunchCapability;

  // Deletion selects the authenticated Workspace owner through its API adapter.
  const workspaceDeleteCapability = useWorkspaceDeleteController({
    session,
    workspace: activeWorkspace,
    activeWorkspaceId: cloudIdentity && route?.kind !== "customer.workspace-detail" ? "" : activeWorkspaceId,
    currentMutationRequest,
    navigate,
    flash,
    friendlyError
  });
  const workspaceDelete: WorkspaceDeleteController = workspaceDeleteCapability;

  const workspaceRenewalCapability = useWorkspaceRenewalController({
    session,
    workspace: controlPlaneWorkspace,
    activeWorkspaceId: controlPlaneWorkspaceId,
    currentMutationRequest,
    workspaceDetailProjectionLease: customerWorkspaceReadCapability.workspaceDetailProjectionLease,
    onWorkspaceReadback: customerWorkspaceReadCapability.applyWorkspaceReadback,
    onRecovered: () => refreshCurrentPage(),
    flash,
    mutationError
  });
  const workspaceRenewal: WorkspaceRenewalController = workspaceRenewalCapability;

  const workspaceBudgetCapability = useWorkspaceBudgetController({
    session,
    workspace: controlPlaneWorkspace,
    budget: sources.workspaceBudget.value,
    activeWorkspaceId: controlPlaneWorkspaceId,
    currentMutationRequest,
    workspaceBudgetProjectionLease,
    updateBudgetSource: (value) => updateSource("workspaceBudget", { value, loading: false, error: "" }),
    flash,
    mutationError
  });
  const workspaceBudget: WorkspaceBudgetController = workspaceBudgetCapability;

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

  // The tenant lifecycle reads the Tenant owner's own status. The retained
  // Console has no Tenant owner to read, so the controller stays inactive there
  // and the page says so rather than showing an empty tenant list.
  const tenantLifecycleCapability = useTenantLifecycleController({
    active: cloudIdentity && route?.kind === "admin.tenants",
    currentSession: () => sessionRef.current,
    flash,
    friendlyError,
    mutationError,
    unavailableSource
  });
  const tenantLifecycle: TenantLifecycleController = tenantLifecycleCapability;

  // The administrator's balance change is the Gateway owner's own money
  // command, addressed to a Tenant. The retained Console has no Gateway owner
  // to order a balance change through, so the controller stays inactive there.
  const adminWalletCapability = useAdminWalletController({
    active: cloudIdentity && route?.kind === "admin.tenants",
    currentSession: () => sessionRef.current,
    flash,
    friendlyError,
    mutationError,
    unavailableSource
  });
  const adminWallet: AdminWalletController = adminWalletCapability;

  const walletAdjustmentCapability = useWalletAdjustmentController({
    session,
    currentMutationRequest,
    refreshAccounts: operatorAccountCapability.refresh,
    flash,
    friendlyError,
    mutationError
  });
  const walletAdjustment: WalletAdjustmentController = walletAdjustmentCapability;

  const billingCapability = useBillingController({
    route: route?.kind === "customer.overview"
      ? "overview"
      : route?.kind === "customer.billing" ? "billing" : "",
    currentSession: () => sessionRef.current,
    friendlyError,
    unavailableSource
  });
  const billing: BillingController = billingCapability;

  const gatewayUsageCapability = useGatewayUsageController({
    active: route?.kind === "customer.api.usage",
    currentSession: () => sessionRef.current,
    friendlyError
  });
  const gatewayUsage: GatewayUsageController = gatewayUsageCapability;

  const loadWorkspaceAccess = async (generation: number, activeSession: AuthSession, workspaceId: string) => {
    // A cloud-identity Console reads the whole customer Workspace projection from
    // the Workspace owner, including its access URL and delivery state. The
    // Control Plane runtime-status and gateway-budget routes describe a Workspace
    // that owner does not have, so they are not read for an owner Workspace.
    if (cloudIdentity) {
      await customerWorkspaceReadCapability.load();
      return;
    }
    const workspaceBudgetGeneration = ++workspaceBudgetRequestGeneration.current;
    const budgetReadStillCurrent = () => {
      const currentRoute = currentRouteRef.current;
      return isRequestCurrent(generation, activeSession.user.id)
        && workspaceBudgetGeneration === workspaceBudgetRequestGeneration.current
        && currentRoute?.kind === "customer.workspace-detail"
        && currentRoute.workspaceId === workspaceId;
    };
    updateSource("workspaceBudget", { value: null, loading: false, error: "" });
    const detailRead = customerWorkspaceReadCapability.load();
    const runtimeRead = fabricRuntimeReadCapability.load();
    try {
      const detail = await detailRead;
      if (!budgetReadStillCurrent()) return;
      if (!detail?.available || detail.data === null || detail.data.id !== workspaceId) {
        updateSource("workspaceBudget", { value: unavailableSource("sub2api"), loading: false, error: "" });
        return;
      }
      if (detail.data.currentApplication?.capabilities.gateway === false || detail.data.applicationBinding === "empty" || !detail.data.workspaceApiKeyId) return;
      beginSource("workspaceBudget");
      try {
        const result = await getWorkspaceGatewayBudget(workspaceId, detail.data.workspaceApiKeyId || "");
        if (budgetReadStillCurrent()) updateSource("workspaceBudget", { value: result, loading: false, error: "" });
      } catch (error) {
        if (budgetReadStillCurrent()) failSource("workspaceBudget", error, unavailableSource("sub2api"));
      }
    } finally {
      await runtimeRead;
    }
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
      else failSource("operatorOverview", error, unavailableSource("control-plane"));
    }
  };

  const loadOperatorReconciliation = async (generation: number, activeSession: AuthSession) => {
    beginSource("operatorReconciliation");
    try {
      const result = await getOperatorReconciliation();
      if (isRequestCurrent(generation, activeSession.user.id)) updateSource("operatorReconciliation", { value: result, loading: false, error: "" });
    } catch (error) {
      if (!isRequestCurrent(generation, activeSession.user.id)) return;
      const authorization = authorizationFailureState(error);
      if (authorization) updateSource("operatorReconciliation", authorization);
      else failSource("operatorReconciliation", error, unavailableSource("control-plane"));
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
      else failSource("operatorHealth", error, unavailableSource("control-plane"));
    }
  };

  const loadAccountEntitlements = async (generation: number, activeSession: AuthSession) => {
    if (!cloudIdentity) return;
    const entGen = ++entitlementsGeneration.current;
    setAccountEntitlements((current) => ({ ...current, loading: true, error: "" }));
    try {
      const value = await getAccountEntitlements();
      if (entGen !== entitlementsGeneration.current || !isRequestCurrent(generation, activeSession.user.id)) return;
      setAccountEntitlements({ value, loading: false, error: "" });
    } catch (error) {
      if (entGen !== entitlementsGeneration.current || !isRequestCurrent(generation, activeSession.user.id)) return;
      setAccountEntitlements({ value: null, loading: false, error: friendlyError(error) });
    }
  };

  const loadRoute = async (generation: number, activeSession: AuthSession, activeRoute: ConsoleRoute) => {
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
          customerWorkspaceReadCapability.load(),
          gatewayAccountReadCapability.load(),
          billingCapability.loadOverview(),
          customerAnnouncementCapability.load(),
          ...(cloudIdentity ? [loadAccountEntitlements(generation, activeSession)] : [])
        ]);
        return;
      case "customer.connections":
        await loadAccountEntitlements(generation, activeSession);
        return;
      case "customer.workspaces":
        await Promise.all([customerWorkspaceReadCapability.load(), workspaceLaunchCapability.recover(generation, activeSession)]);
        return;
      case "customer.workspace-new":
        if (cloudIdentity) {
          await Promise.all([gatewayAccountReadCapability.load(), workspaceLaunchCapability.loadCatalog(generation, activeSession), workspaceLaunchCapability.recover(generation, activeSession)]);
        }
        return;
      case "customer.workspace-detail":
        await loadWorkspaceAccess(generation, activeSession, activeRoute.workspaceId);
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
          customerWorkspaceReadCapability.load(),
          ...(cloudIdentity ? [gatewayAccountReadCapability.load()] : []),
          billingCapability.loadBilling()
        ]);
        return;
      case "customer.announcements":
        await customerAnnouncementCapability.load();
        return;
      case "admin.overview":
        await Promise.all([loadOperatorOverview(generation, activeSession), operatorAnnouncementCapability.load()]);
        return;
      case "admin.accounts":
        await operatorAccountCapability.load();
        return;
      case "admin.billing":
        await loadOperatorReconciliation(generation, activeSession);
        return;
      case "admin.resources":
        await operatorResourceReadCapability.load();
        return;
      case "admin.system":
        await loadOperatorHealth(generation, activeSession);
        return;
      case "admin.announcements":
        await operatorAnnouncementCapability.load();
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
    const generation = ++requestGeneration.current;
    workspaceSecretCapability.clear();
    setSidebarOpen(false);
    setGlobalSlide("");
    if (logoutState.current !== "idle") return;
    if (!route?.requiresSession) {
      setAuthStatus("public");
      setAuthError("");
      return;
    }
    setAuthStatus("checking");
    setAuthError("");
    const run = async () => {
      let activeSession = session;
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
        await loadRoute(generation, activeSession, route);
      } catch (error) {
        if (generation === requestGeneration.current) {
          setAuthStatus("error");
          setAuthError(friendlyError(error));
        }
      }
    };
    void run();
  }, [path]);

  useEffect(() => () => {
    invalidateLoginAttempt();
    logoutAttemptGeneration.current += 1;
    logoutInFlight.current = false;
    requestGeneration.current += 1;
    sessionGeneration.current += 1;
    if (toastTimer.current) window.clearTimeout(toastTimer.current);
  }, []);

  const submitLogin = async (email: string, password: string) => {
    invalidateLoginAttempt();
    const attempt = loginAttemptGeneration.current;
    const abortController = new AbortController();
    loginAbortController.current = abortController;
    setAuthError("");
    setAuthStatus("checking");
    try {
      const next = await loginRequest({ email, password }, abortController.signal);
      if (attempt !== loginAttemptGeneration.current || abortController.signal.aborted || logoutState.current !== "idle" || currentRouteRef.current?.kind !== "public.login") return;
      replaceSession(next);
      setAuthStatus("ready");
      const requested = new URLSearchParams(window.location.search).get("redirect");
      navigate(authenticatedRedirect(requested, next.isOperator === true) || "/console/overview");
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
    const generation = ++requestGeneration.current;
    workspaceSecretCapability.clear();
    await loadRoute(generation, session, route);
  };

  useEffect(() => {
    const installation = controlPlaneWorkspace?.applicationInstallation;
    if (!session || !controlPlaneWorkspace?.currentApplication || !controlPlaneWorkspaceId
      || !installation || !["pending", "running"].includes(installation.status)) return;
    const workspaceId = controlPlaneWorkspaceId;
    const { id: userId } = session.user;
    const csrfToken = session.csrfToken;
    const timer = window.setTimeout(() => {
      const activeSession = sessionRef.current;
      const activeRoute = currentRouteRef.current;
      if (!activeSession || activeSession.user.id !== userId || activeSession.csrfToken !== csrfToken
        || activeRoute?.kind !== "customer.workspace-detail" || activeRoute.workspaceId !== workspaceId) return;
      void loadWorkspaceAccess(requestGeneration.current, activeSession, workspaceId);
    }, 2000);
    return () => window.clearTimeout(timer);
  }, [controlPlaneWorkspace, controlPlaneWorkspaceId, session, loadWorkspaceAccess]);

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
    pageTitle,
    isAdminRoute,
    isKnownRoute,
    sidebarOpen,
    setSidebarOpen,
    globalSlide,
    setGlobalSlide: (slide: GlobalSlide) => setGlobalSlide(slide),
    submitLogin,
    signOut,
    refreshCurrentPage,
    gatewayAccountRead,
    customerWorkspaceRead,
    workspaceModels,
    fabricRuntimeRead,
    workspaceLaunch,
    workspaceDeleteBusy: workspaceDelete.busy,
    workspaceDeleteIssue: workspaceDelete.issue,
    workspaceDeletion: workspaceDelete.operation,
    workspaceDeletionLoading: workspaceDelete.loading,
    refreshWorkspaceDeletion: workspaceDelete.refresh,
    deleteCurrentWorkspace: workspaceDelete.deleteCurrentWorkspace,
    workspaceRenewalBusy: workspaceRenewal.busy,
    workspaceRenewalIssue: workspaceRenewal.issue,
    workspaceRenewalRead: workspaceRenewal.renewal,
    workspaceRenewalLoading: workspaceRenewal.loading,
    refreshWorkspaceRenewal: workspaceRenewal.refresh,
    updateCurrentWorkspaceRenewal: workspaceRenewal.updateCurrentWorkspaceRenewal,
    workspaceSecrets,
    workspaceBudgetBusy: workspaceBudget.busy,
    updateWorkspaceBudget: workspaceBudget.update,
    copyText,
    flash,
    accountEntitlements,
    billing,
    customerAnnouncements,
    gatewayUsage,
    operatorAccounts,
    operatorAnnouncements,
    operatorResourceRead,
    tenantLifecycle,
    adminWallet,
    walletAdjustmentOperation: walletAdjustment.operation,
    setWalletAdjustmentOperation: walletAdjustment.setOperation,
    submitWalletAdjustment: walletAdjustment.submit,
    refreshWalletOperation: walletAdjustment.refresh,
    recoverWalletOperation: walletAdjustment.recover,
    walletAdjustmentBusy: walletAdjustment.busy
  };
}

export type ConsoleController = ReturnType<typeof useConsoleController>;
