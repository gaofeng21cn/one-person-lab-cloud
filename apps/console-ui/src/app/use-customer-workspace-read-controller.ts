import { useCallback, useEffect, useRef, useState } from "react";

import type {
  AuthSession,
  SourceEnvelope,
  WorkspaceDTO,
  WorkspaceListData
} from "../api/dtos.ts";
import {
  readCustomerWorkspaceOwnerDetail,
  readCustomerWorkspaceOwnerList
} from "../api/workspaces-api.ts";
import { hasCloudTenantAccess, isPermissionDeniedError } from "./authorization-error.ts";
import type { CustomerWorkspaceReadController, WorkspaceSourceProjectionLease } from "./console-controller-types.ts";
import {
  consoleSessionCacheKey,
  deleteConsoleViewCache,
  readConsoleViewCache,
  writeConsoleViewCache
} from "./console-read-cache.ts";
import {
  CUSTOMER_WORKSPACE_LIST_PAGE_SIZE,
  applyCustomerWorkspaceAccessDenied,
  applyCustomerWorkspaceCompletion,
  commitCustomerWorkspaceDetailProjectionLease,
  createCustomerWorkspaceDetailScope,
  createCustomerWorkspaceDetailProjectionLease,
  createCustomerWorkspaceListScope,
  createCustomerWorkspaceReadState,
  customerWorkspaceRouteReadPlan,
  customerWorkspaceRouteScopeKey,
  customerWorkspaceDetailProjectionLeaseIsCurrent,
  customerWorkspaceScopeIsCurrent,
  customerWorkspaceSourceMatchesScope,
  isValidCustomerWorkspacePage,
  settleCustomerWorkspacePage,
  type CustomerWorkspaceDetailScope,
  type CustomerWorkspaceListScope,
  type CustomerWorkspaceReadEpoch,
  type CustomerWorkspaceReadState,
  type CustomerWorkspaceRouteScope,
  type CustomerWorkspaceSourceOwner
} from "./customer-workspace-read-controller-model.ts";

interface CustomerWorkspaceReadDependencies {
  scope: CustomerWorkspaceRouteScope;
  currentSession: () => AuthSession | null;
  friendlyError: (error: unknown) => string;
  unavailableSource: <T>(source: string) => SourceEnvelope<T>;
}

export interface CustomerWorkspaceReadCapability extends CustomerWorkspaceReadController {
  load: () => Promise<SourceEnvelope<WorkspaceDTO | null> | null>;
  workspaceDetailProjectionLease: () => WorkspaceSourceProjectionLease;
  applyWorkspaceReadback: (readback: SourceEnvelope<WorkspaceDTO | null>) => boolean;
  reset: () => void;
}

// The Console creates and reads customer Workspaces through the Workspace
// owner's own /api/v2 surface.
const customerWorkspaceSourceOwner: CustomerWorkspaceSourceOwner = "workspace";

function sessionKey(session: AuthSession | null): string {
  return session ? `${session.user.id}\u0000${session.csrfToken}` : "";
}

function workspaceListCacheKey(page: number, pageSize: number): string {
  return `workspaces:list:${page}:${pageSize}`;
}

function workspaceDetailCacheKey(workspaceId: string): string {
  return `workspaces:detail:${workspaceId}`;
}

export function useCustomerWorkspaceReadController({
  scope,
  currentSession,
  friendlyError,
  unavailableSource
}: CustomerWorkspaceReadDependencies): CustomerWorkspaceReadCapability {
  const [state, setState] = useState(createCustomerWorkspaceReadState);
  const [page, setPage] = useState(1);

  const scopeRef = useRef(scope);
  const routeKeyRef = useRef(customerWorkspaceRouteScopeKey(scope));
  const sessionIdentityRef = useRef("");
  const sessionGeneration = useRef(0);
  const routeGeneration = useRef(0);
  const listGeneration = useRef(0);
  const detailGeneration = useRef(0);
  const committedPageRef = useRef(1);
  const listRequestedPageRef = useRef(1);
  const listRequestedPageSizeRef = useRef<number>(CUSTOMER_WORKSPACE_LIST_PAGE_SIZE);
  scopeRef.current = scope;

  const clearProjection = useCallback(() => {
    committedPageRef.current = 1;
    listRequestedPageRef.current = 1;
    listRequestedPageSizeRef.current = CUSTOMER_WORKSPACE_LIST_PAGE_SIZE;
    setPage(1);
    setState(createCustomerWorkspaceReadState());
  }, []);

  const reset = useCallback(() => {
    sessionGeneration.current += 1;
    routeGeneration.current += 1;
    listGeneration.current += 1;
    detailGeneration.current += 1;
    sessionIdentityRef.current = "";
    clearProjection();
  }, [clearProjection]);

  const syncSessionBoundary = useCallback((session: AuthSession | null) => {
    const nextKey = sessionKey(session);
    if (nextKey === sessionIdentityRef.current) return;
    sessionIdentityRef.current = nextKey;
    sessionGeneration.current += 1;
    listGeneration.current += 1;
    detailGeneration.current += 1;
    clearProjection();
  }, [clearProjection]);

  const syncRouteBoundary = useCallback((nextRouteKey: string) => {
    if (nextRouteKey === routeKeyRef.current) return;
    routeKeyRef.current = nextRouteKey;
    routeGeneration.current += 1;
    listGeneration.current += 1;
    detailGeneration.current += 1;
    setState((current) => ({
      ...current,
      detail: { value: null, loading: false, error: "" },
      workspaces: { ...current.workspaces, loading: false }
    }));
    if (scopeRef.current.kind === "inactive") {
      committedPageRef.current = 1;
      listRequestedPageRef.current = 1;
      setPage(1);
    }
  }, []);

  useEffect(() => {
    syncRouteBoundary(customerWorkspaceRouteScopeKey(scope));
  }, [scope, syncRouteBoundary]);

  useEffect(() => () => {
    reset();
  }, [reset]);

  const currentEpoch = useCallback((): CustomerWorkspaceReadEpoch => ({
    sessionGeneration: sessionGeneration.current,
    routeGeneration: routeGeneration.current
  }), []);

  const requestOwnsScope = useCallback((
    requestScope: CustomerWorkspaceListScope | CustomerWorkspaceDetailScope,
    userId: string,
    csrfToken: string,
    requestRouteKey: string
  ): boolean => {
    const session = currentSession();
    if (session?.user.id !== userId || session.csrfToken !== csrfToken
      || customerWorkspaceRouteScopeKey(scopeRef.current) !== requestRouteKey) return false;

    const activeScope = requestScope.kind === "list"
      ? createCustomerWorkspaceListScope({
          ...currentEpoch(),
          requestGeneration: listGeneration.current,
          page: listRequestedPageRef.current,
          pageSize: listRequestedPageSizeRef.current
        })
      : scopeRef.current.kind === "detail"
        ? createCustomerWorkspaceDetailScope({
            ...currentEpoch(),
            requestGeneration: detailGeneration.current,
            workspaceId: scopeRef.current.workspaceId
          })
        : null;
    return activeScope !== null && customerWorkspaceScopeIsCurrent(requestScope, activeScope);
  }, [currentEpoch, currentSession]);

  const beginProjection = useCallback((kind: "list" | "detail") => {
    setState((current) => ({
      ...current,
      [kind === "list" ? "workspaces" : "detail"]: {
        ...current[kind === "list" ? "workspaces" : "detail"],
        loading: true,
        error: ""
      }
    } as CustomerWorkspaceReadState));
  }, []);

  const commitList = useCallback((
    requestScope: CustomerWorkspaceListScope,
    source: SourceEnvelope<WorkspaceListData>,
    error = ""
  ) => {
    setState((current) => applyCustomerWorkspaceCompletion(current, {
      kind: "list",
      sourceOwner: customerWorkspaceSourceOwner,
      activeScope: requestScope,
      responseScope: requestScope,
      source,
      ...(error ? { error } : {})
    }) ?? current);
  }, []);

  const commitDetail = useCallback((
    requestScope: CustomerWorkspaceDetailScope,
    source: SourceEnvelope<WorkspaceDTO | null>,
    error = ""
  ) => {
    setState((current) => applyCustomerWorkspaceCompletion(current, {
      kind: "detail",
      sourceOwner: customerWorkspaceSourceOwner,
      activeScope: requestScope,
      responseScope: requestScope,
      source,
      ...(error ? { error } : {})
    }) ?? current);
  }, []);

  const commitListAccessDenied = useCallback((
    requestScope: CustomerWorkspaceListScope,
    access: "not_enabled" | "forbidden"
  ) => {
    setState((current) => applyCustomerWorkspaceAccessDenied(current, {
      kind: "list",
      activeScope: requestScope,
      responseScope: requestScope,
      access
    }) ?? current);
  }, []);

  const commitDetailAccessDenied = useCallback((
    requestScope: CustomerWorkspaceDetailScope,
    access: "not_enabled" | "forbidden"
  ) => {
    setState((current) => applyCustomerWorkspaceAccessDenied(current, {
      kind: "detail",
      activeScope: requestScope,
      responseScope: requestScope,
      access
    }) ?? current);
  }, []);

  const loadList = useCallback(async (
    requestedPage: number,
    requestedPageSize: number
  ): Promise<void> => {
    const activeSession = currentSession();
    if (!activeSession) return;
    syncSessionBoundary(activeSession);
    const requestRouteKey = customerWorkspaceRouteScopeKey(scopeRef.current);
    syncRouteBoundary(requestRouteKey);
    const requestScope = createCustomerWorkspaceListScope({
      ...currentEpoch(),
      requestGeneration: ++listGeneration.current,
      page: requestedPage,
      pageSize: requestedPageSize
    });
    if (!hasCloudTenantAccess(activeSession)) {
      committedPageRef.current = 1;
      listRequestedPageRef.current = 1;
      commitListAccessDenied(requestScope, "not_enabled");
      return;
    }
    listRequestedPageRef.current = requestedPage;
    listRequestedPageSizeRef.current = requestedPageSize;
    const userId = activeSession.user.id;
    const csrfToken = activeSession.csrfToken;
    const cacheScope = consoleSessionCacheKey(activeSession);
    const listCacheKey = workspaceListCacheKey(requestedPage, requestedPageSize);
    const cachedList = readConsoleViewCache<SourceEnvelope<WorkspaceListData>>(cacheScope, listCacheKey);
    if (cachedList) {
      setState((current) => ({
        ...current,
        workspaces: { value: cachedList, loading: true, error: "" }
      }));
    } else {
      beginProjection("list");
    }

    try {
      const result = await readCustomerWorkspaceOwnerList(requestedPage, requestedPageSize);
      if (!requestOwnsScope(requestScope, userId, csrfToken, requestRouteKey)) return;
      if (!customerWorkspaceSourceMatchesScope({
        kind: "list",
        sourceOwner: customerWorkspaceSourceOwner,
        scope: requestScope,
        source: result
      })) {
        throw new Error("customer_workspace_list_identity_mismatch");
      }
      if (result.status === "unavailable") {
        deleteConsoleViewCache(cacheScope, listCacheKey);
      } else {
        writeConsoleViewCache(cacheScope, listCacheKey, result);
      }
      commitList(requestScope, result);
      const settled = settleCustomerWorkspacePage(
        { page: committedPageRef.current, requestPage: listRequestedPageRef.current },
        requestedPage,
        requestedPageSize,
        result
      );
      committedPageRef.current = settled.page;
      listRequestedPageRef.current = settled.requestPage;
      setPage(settled.page);
    } catch (error) {
      if (!requestOwnsScope(requestScope, userId, csrfToken, requestRouteKey)) return;
      deleteConsoleViewCache(cacheScope, listCacheKey);
      listRequestedPageRef.current = committedPageRef.current;
      if (isPermissionDeniedError(error)) {
        commitListAccessDenied(requestScope, hasCloudTenantAccess(activeSession) ? "forbidden" : "not_enabled");
        return;
      }
      commitList(
        requestScope,
        unavailableSource<WorkspaceListData>(customerWorkspaceSourceOwner),
        friendlyError(error)
      );
    }
  }, [beginProjection, commitList, commitListAccessDenied, currentEpoch, currentSession, friendlyError, requestOwnsScope, syncRouteBoundary, syncSessionBoundary, unavailableSource]);

  const loadDetail = useCallback(async (
    workspaceId: string
  ): Promise<SourceEnvelope<WorkspaceDTO | null> | null> => {
    const activeSession = currentSession();
    if (!activeSession || !workspaceId) return null;
    syncSessionBoundary(activeSession);
    const requestRouteKey = customerWorkspaceRouteScopeKey(scopeRef.current);
    syncRouteBoundary(requestRouteKey);
    const requestScope = createCustomerWorkspaceDetailScope({
      ...currentEpoch(),
      requestGeneration: ++detailGeneration.current,
      workspaceId
    });
    if (!hasCloudTenantAccess(activeSession)) {
      commitDetailAccessDenied(requestScope, "not_enabled");
      return null;
    }
    const userId = activeSession.user.id;
    const csrfToken = activeSession.csrfToken;
    const cacheScope = consoleSessionCacheKey(activeSession);
    const detailCacheKey = workspaceDetailCacheKey(workspaceId);
    const cachedDetail = readConsoleViewCache<SourceEnvelope<WorkspaceDTO | null>>(cacheScope, detailCacheKey);
    if (cachedDetail) {
      setState((current) => ({
        ...current,
        detail: { value: cachedDetail, loading: true, error: "" }
      }));
    } else {
      beginProjection("detail");
    }

    try {
      const result = await readCustomerWorkspaceOwnerDetail(workspaceId);
      if (!requestOwnsScope(requestScope, userId, csrfToken, requestRouteKey)) return null;
      if (!customerWorkspaceSourceMatchesScope({
        kind: "detail",
        sourceOwner: customerWorkspaceSourceOwner,
        scope: requestScope,
        source: result
      })) {
        throw new Error("customer_workspace_detail_identity_mismatch");
      }
      if (result.status === "unavailable") {
        deleteConsoleViewCache(cacheScope, detailCacheKey);
      } else {
        writeConsoleViewCache(cacheScope, detailCacheKey, result);
      }
      commitDetail(requestScope, result);
      return result;
    } catch (error) {
      if (!requestOwnsScope(requestScope, userId, csrfToken, requestRouteKey)) return null;
      deleteConsoleViewCache(cacheScope, detailCacheKey);
      if (isPermissionDeniedError(error)) {
        commitDetailAccessDenied(requestScope, hasCloudTenantAccess(activeSession) ? "forbidden" : "not_enabled");
        return null;
      }
      const fallback = unavailableSource<WorkspaceDTO | null>(customerWorkspaceSourceOwner);
      commitDetail(requestScope, fallback, friendlyError(error));
      return fallback;
    }
  }, [beginProjection, commitDetail, commitDetailAccessDenied, currentEpoch, currentSession, friendlyError, requestOwnsScope, syncRouteBoundary, syncSessionBoundary, unavailableSource]);

  const load = useCallback(async (): Promise<SourceEnvelope<WorkspaceDTO | null> | null> => {
    const plan = customerWorkspaceRouteReadPlan(scopeRef.current, committedPageRef.current);
    if (!plan) return null;
    if (plan.kind === "detail") return loadDetail(plan.workspaceId);
    await loadList(plan.page, plan.pageSize);
    return null;
  }, [loadDetail, loadList]);

  const changePage = useCallback(async (nextPage: number) => {
    if (!isValidCustomerWorkspacePage(nextPage)
      || !["list", "terms"].includes(scopeRef.current.kind)) return;
    await loadList(nextPage, CUSTOMER_WORKSPACE_LIST_PAGE_SIZE);
  }, [loadList]);

  const workspaceDetailProjectionLease = useCallback((): WorkspaceSourceProjectionLease => {
    const activeSession = currentSession();
    const activeScope = scopeRef.current;
    const requestRouteKey = customerWorkspaceRouteScopeKey(activeScope);
    const epoch = currentEpoch();
    const userId = activeSession?.user.id || "";
    const csrfToken = activeSession?.csrfToken || "";
    const workspaceId = activeScope.kind === "detail" ? activeScope.workspaceId : "";

    const currentDetailScope = () => createCustomerWorkspaceDetailScope({
      sessionGeneration: sessionGeneration.current,
      routeGeneration: routeGeneration.current,
      requestGeneration: detailGeneration.current,
      workspaceId
    });
    const lease = createCustomerWorkspaceDetailProjectionLease(createCustomerWorkspaceDetailScope({
      ...epoch,
      requestGeneration: detailGeneration.current,
      workspaceId
    }));

    const isCurrent = () => {
      const session = currentSession();
      return Boolean(workspaceId)
        && session?.user.id === userId
        && session.csrfToken === csrfToken
        && customerWorkspaceRouteScopeKey(scopeRef.current) === requestRouteKey
        && sessionGeneration.current === epoch.sessionGeneration
        && routeGeneration.current === epoch.routeGeneration
        && customerWorkspaceDetailProjectionLeaseIsCurrent(lease, currentDetailScope());
    };

    return {
      isCurrent,
      commit: () => {
        if (!isCurrent()) return false;
        const committedScope = commitCustomerWorkspaceDetailProjectionLease(lease, currentDetailScope());
        if (!committedScope) return false;
        detailGeneration.current = committedScope.requestGeneration;
        return true;
      }
    };
  }, [currentEpoch, currentSession]);

  const applyWorkspaceReadback = useCallback((
    readback: SourceEnvelope<WorkspaceDTO | null>
  ): boolean => {
    const activeScope = scopeRef.current;
    if (activeScope.kind !== "detail" || !readback.available || !readback.data) return false;
    const validationScope = createCustomerWorkspaceDetailScope({
      ...currentEpoch(),
      requestGeneration: detailGeneration.current,
      workspaceId: activeScope.workspaceId
    });
    if (!customerWorkspaceSourceMatchesScope({
      kind: "detail",
      sourceOwner: customerWorkspaceSourceOwner,
      scope: validationScope,
      source: readback
    })) return false;

    const workspace = readback.data;
    writeConsoleViewCache(consoleSessionCacheKey(currentSession()), workspaceDetailCacheKey(workspace.id), readback);
    setState((current) => {
      const list = current.workspaces.value;
      const workspaces = list?.available
        ? {
            ...current.workspaces,
            value: {
              ...list,
              data: {
                ...list.data,
                items: list.data.items.map((item) => item.id === workspace.id ? workspace : item)
              }
            }
          }
        : current.workspaces;
      return {
        ...current,
        workspaces,
        detail: { value: readback, loading: false, error: "" }
      };
    });
    return true;
  }, [currentEpoch]);

  const cacheScope = consoleSessionCacheKey(currentSession());
  const detailWorkspaceId = scope.kind === "detail" || scope.kind === "models" ? scope.workspaceId : "";
  const cachedDetail = detailWorkspaceId && !state.detail.value && !state.detail.error
    ? readConsoleViewCache<SourceEnvelope<WorkspaceDTO | null>>(cacheScope, workspaceDetailCacheKey(detailWorkspaceId))
    : null;
  const effectiveDetail = cachedDetail
    ? { value: cachedDetail, loading: state.detail.loading, error: "" }
    : state.detail;
  const activeWorkspace = scope.kind === "detail"
    && effectiveDetail.value?.available
    && effectiveDetail.value.data?.id === scope.workspaceId
    ? effectiveDetail.value.data
    : null;
  const plan = customerWorkspaceRouteReadPlan(scope, committedPageRef.current);
  const list = state.workspaces.value;
  const matchesList = plan?.kind === "list" && (!list?.available ||
    (list.data.page === plan.page && list.data.pageSize === plan.pageSize));
  const cachedPlanList = !matchesList && plan?.kind === "list"
    ? readConsoleViewCache<SourceEnvelope<WorkspaceListData>>(cacheScope, workspaceListCacheKey(plan.page, plan.pageSize))
    : null;
  const workspaces = matchesList
    ? state.workspaces
    : cachedPlanList
      ? { value: cachedPlanList, loading: state.workspaces.loading, error: "" }
      : { value: null, loading: state.workspaces.loading, error: "" };
  const pages = workspaces.value?.available
    ? Math.ceil(workspaces.value.data.total / workspaces.value.data.pageSize)
    : 0;

  return {
    access: state.access,
    workspaces,
    detail: effectiveDetail,
    page,
    pages,
    activeWorkspace,
    load,
    refresh: load,
    changePage,
    workspaceDetailProjectionLease,
    applyWorkspaceReadback,
    reset
  };
}
