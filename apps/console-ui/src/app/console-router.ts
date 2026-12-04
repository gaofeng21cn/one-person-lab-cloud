import { useCallback, useEffect, useState } from "react";

export type ConsoleRouteSurface = "public" | "customer" | "admin";

export type ConsoleNavigationId =
  | "customer.overview"
  | "customer.workspaces"
  | "customer.agents"
  | "customer.api"
  | "customer.billing"
  | "customer.announcements"
  | "admin.overview"
  | "admin.accounts"
  | "admin.resources"
  | "admin.receipts"
  | "admin.system"
  | "admin.tenants";

type ConsoleRouteDefinition = {
  kind: string;
  surface: ConsoleRouteSurface;
  title: string;
  requiresSession: boolean;
  navigationId: ConsoleNavigationId | null;
};

const CANONICAL_STATIC_ROUTE_DEFINITIONS = {
  "/": {
    kind: "public.home",
    surface: "public",
    title: "OPL Cloud",
    requiresSession: false,
    navigationId: null
  },
  "/login": {
    kind: "public.login",
    surface: "public",
    title: "登录",
    requiresSession: false,
    navigationId: null
  },
  "/403": {
    kind: "public.forbidden",
    surface: "public",
    title: "无权访问",
    requiresSession: false,
    navigationId: null
  },
  "/console/overview": {
    kind: "customer.overview",
    surface: "customer",
    title: "概览",
    requiresSession: true,
    navigationId: "customer.overview"
  },
  "/console/publisher": { kind: "customer.publisher", surface: "customer", title: "上传智能体", requiresSession: true, navigationId: "customer.agents" },
  "/console/agents": { kind: "customer.agents", surface: "customer", title: "我的智能体", requiresSession: true, navigationId: "customer.agents" },
  "/console/workspaces": {
    kind: "customer.workspaces",
    surface: "customer",
    title: "工作空间",
    requiresSession: true,
    navigationId: "customer.workspaces"
  },
  "/console/workspaces/new": {
    kind: "customer.workspace-new",
    surface: "customer",
    title: "工作空间",
    requiresSession: true,
    navigationId: "customer.workspaces"
  },
  "/console/api": {
    kind: "customer.api.overview",
    surface: "customer",
    title: "OPL Gateway",
    requiresSession: true,
    navigationId: "customer.api"
  },
  "/console/api/usage": {
    kind: "customer.api.usage",
    surface: "customer",
    title: "OPL Gateway",
    requiresSession: true,
    navigationId: "customer.api"
  },
  "/console/api/keys": {
    kind: "customer.api.keys",
    surface: "customer",
    title: "OPL Gateway",
    requiresSession: true,
    navigationId: "customer.api"
  },
  "/console/billing": {
    kind: "customer.billing",
    surface: "customer",
    title: "费用",
    requiresSession: true,
    navigationId: "customer.billing"
  },
  "/console/announcements": {
    kind: "customer.announcements",
    surface: "customer",
    title: "消息",
    requiresSession: true,
    navigationId: "customer.announcements"
  },
  "/console/connections": {
    kind: "customer.connections",
    surface: "customer",
    title: "桌面与本地能力",
    requiresSession: true,
    navigationId: "customer.overview"
  },
  "/admin/overview": {
    kind: "admin.overview",
    surface: "admin",
    title: "运维概览",
    requiresSession: true,
    navigationId: "admin.overview"
  },
  "/admin/accounts": {
    kind: "admin.accounts",
    surface: "admin",
    title: "用户与权限",
    requiresSession: true,
    navigationId: "admin.accounts"
  },
  "/admin/billing": {
    kind: "admin.billing",
    surface: "admin",
    title: "计费复核",
    requiresSession: true,
    navigationId: null
  },
  "/admin/resources": {
    kind: "admin.resources",
    surface: "admin",
    title: "资源状态",
    requiresSession: true,
    navigationId: "admin.resources"
  },
  "/admin/receipts": {
    kind: "admin.receipts",
    surface: "admin",
    title: "流水与回执",
    requiresSession: true,
    navigationId: "admin.receipts"
  },
  "/admin/system": {
    kind: "admin.system",
    surface: "admin",
    title: "系统状态",
    requiresSession: true,
    navigationId: "admin.system"
  },
  "/admin/announcements": {
    kind: "admin.announcements",
    surface: "admin",
    title: "公告管理",
    requiresSession: true,
    navigationId: "admin.system"
  },
  "/admin/services": {
    kind: "admin.services",
    surface: "admin",
    title: "服务与 OIDC 接入",
    requiresSession: true,
    navigationId: "admin.system"
  },
  "/admin/tenants": {
    kind: "admin.tenants",
    surface: "admin",
    title: "租户管理",
    requiresSession: true,
    navigationId: "admin.tenants"
  }
} as const satisfies Record<string, ConsoleRouteDefinition>;

type CanonicalStaticConsolePath = keyof typeof CANONICAL_STATIC_ROUTE_DEFINITIONS;

const STATIC_ROUTE_ALIASES = {
  "/console": "/console/overview",
  "/admin": "/admin/overview"
} as const satisfies Record<string, CanonicalStaticConsolePath>;

type StaticRouteAliasPath = keyof typeof STATIC_ROUTE_ALIASES;
type CanonicalStaticConsoleRoute = {
  [Path in CanonicalStaticConsolePath]: typeof CANONICAL_STATIC_ROUTE_DEFINITIONS[Path] & { path: Path }
}[CanonicalStaticConsolePath];
type AliasedStaticConsoleRoute = {
  [Path in StaticRouteAliasPath]: typeof CANONICAL_STATIC_ROUTE_DEFINITIONS[typeof STATIC_ROUTE_ALIASES[Path]] & { path: Path }
}[StaticRouteAliasPath];
type StaticConsoleRoute = CanonicalStaticConsoleRoute | AliasedStaticConsoleRoute;

// The model configuration page reads and updates the Workspace owner's own
// model configuration. It has no equivalent owner route elsewhere, and the
// Console never substitutes one for the other.
type WorkspaceModelsRoute = {
  kind: "customer.workspace-models";
  path: string;
  surface: "customer";
  title: "模型配置";
  requiresSession: true;
  navigationId: "customer.workspaces";
  workspaceId: string;
};

type AgentDetailRoute = {
  kind: "customer.agent-detail";
  path: string;
  surface: "customer";
  title: "智能体详情";
  requiresSession: true;
  navigationId: "customer.agents";
  packageId: string;
};

type WorkspaceDetailRoute = {
  kind: "customer.workspace-detail";
  path: string;
  surface: "customer";
  title: "工作空间";
  requiresSession: true;
  navigationId: "customer.workspaces";
  workspaceId: string;
};

export type ConsoleRoute = StaticConsoleRoute | AgentDetailRoute | WorkspaceDetailRoute | WorkspaceModelsRoute;
export type ConsoleRouteKind = ConsoleRoute["kind"];
export type PublicConsoleRoute = Extract<ConsoleRoute, { surface: "public" }>;
export type CustomerConsoleRoute = Extract<ConsoleRoute, { surface: "customer" }>;
export type AdminConsoleRoute = Extract<ConsoleRoute, { surface: "admin" }>;

function normalizePath(pathname: string) {
  const withoutTrailingSlash = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  if (withoutTrailingSlash === "/console/gateway" || withoutTrailingSlash.startsWith("/console/gateway/")) {
    return `/console/api${withoutTrailingSlash.slice("/console/gateway".length)}`;
  }
  return withoutTrailingSlash;
}

export function parseConsoleRoute(pathname: string): ConsoleRoute | null {
  const path = normalizePath(pathname);
  const canonicalPath = STATIC_ROUTE_ALIASES[path as StaticRouteAliasPath] ?? path;
  const staticDefinition = CANONICAL_STATIC_ROUTE_DEFINITIONS[canonicalPath as CanonicalStaticConsolePath];
  if (staticDefinition) {
    return { ...staticDefinition, path } as StaticConsoleRoute;
  }

  const agentDetailPrefix = "/console/agents/";
  if (path.startsWith(agentDetailPrefix)) {
    const encodedPackageId = path.slice(agentDetailPrefix.length);
    if (!encodedPackageId || encodedPackageId.includes("/")) return null;
    let packageId: string;
    try {
      packageId = decodeURIComponent(encodedPackageId);
    } catch {
      return null;
    }
    if (!packageId || packageId.includes("/")) return null;
    return { kind: "customer.agent-detail", path, surface: "customer", title: "智能体详情", requiresSession: true, navigationId: "customer.agents", packageId };
  }

  const workspaceDetailPrefix = "/console/workspaces/";
  if (!path.startsWith(workspaceDetailPrefix)) return null;

  if (path.endsWith("/models")) {
    const encodedModelsWorkspaceId = path.slice(workspaceDetailPrefix.length, path.length - "/models".length);
    if (!encodedModelsWorkspaceId || encodedModelsWorkspaceId.includes("/")) return null;
    let modelsWorkspaceId: string;
    try {
      modelsWorkspaceId = decodeURIComponent(encodedModelsWorkspaceId);
    } catch {
      return null;
    }
    if (!modelsWorkspaceId || modelsWorkspaceId.includes("/")) return null;
    return {
      kind: "customer.workspace-models",
      path,
      surface: "customer",
      title: "模型配置",
      requiresSession: true,
      navigationId: "customer.workspaces",
      workspaceId: modelsWorkspaceId
    };
  }

  const encodedWorkspaceId = path.slice(workspaceDetailPrefix.length);
  if (!encodedWorkspaceId || encodedWorkspaceId.includes("/")) return null;

  let workspaceId: string;
  try {
    workspaceId = decodeURIComponent(encodedWorkspaceId);
  } catch {
    return null;
  }
  if (!workspaceId || workspaceId.includes("/")) return null;

  return {
    kind: "customer.workspace-detail",
    path,
    surface: "customer",
    title: "工作空间",
    requiresSession: true,
    navigationId: "customer.workspaces",
    workspaceId
  };
}

export function useConsoleRouter() {
  const [path, setPath] = useState(() => normalizePath(window.location.pathname));
  const [search, setSearch] = useState(() => window.location.search);

  useEffect(() => {
    const onPopState = () => {
      setPath(normalizePath(window.location.pathname));
      setSearch(window.location.search);
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  const navigate = useCallback((next: string, replace = false) => {
    const previous = window.location.pathname;
    const targetUrl = new URL(next, window.location.origin);
    const normalizedPath = normalizePath(targetUrl.pathname);
    const normalizedTarget = `${normalizedPath}${targetUrl.search}${targetUrl.hash}`;
    if (replace) window.history.replaceState({}, "", normalizedTarget);
    else window.history.pushState({}, "", normalizedTarget);
    setPath(normalizePath(window.location.pathname));
    setSearch(window.location.search);
    if (previous !== window.location.pathname) window.scrollTo(0, 0);
  }, []);

  return { path, search, route: parseConsoleRoute(path), navigate };
}
