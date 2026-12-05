import type { FeatureKey, RuntimeFeatureCategory } from "../api/features-api.ts";
import type { ConsoleNavigationId, ConsoleRoute } from "./console-router.ts";

export const FEATURE_CATEGORY_ORDER: ReadonlyArray<{ key: RuntimeFeatureCategory; label: string }> = [
  { key: "billing", label: "账单与网关" },
  { key: "workspace", label: "工作空间与智能体" },
  { key: "auth", label: "认证与集成" },
  { key: "desktop", label: "桌面与本地能力" },
  { key: "platform", label: "平台与系统治理" }
];

export const FEATURE_DISPLAY_NAMES: Readonly<Record<FeatureKey, string>> = {
  gateway_api_keys: "Gateway 密钥与用量",
  usage_archive_export: "用量归档导出",
  billing_and_receipts: "费用账单与回执",
  workspaces_and_agents: "工作空间与托管运行",
  agent_publishing: "智能体发布与构建",
  runtime_catalog_management: "运行基座与资源目录",
  oidc_provider: "OIDC 身份提供方",
  oidc_dynamic_registration: "OIDC 动态客户端注册",
  companion_service_grants: "配套服务授权",
  agent_local_credentials: "Agent 本机连接凭证",
  restricted_software_delivery: "受限软件交付",
  link_relay_entitlements: "Link Relay 权益",
  announcements: "平台公告",
  tenant_governance: "租户与成员治理",
  system_self_update: "平台自更新"
};

export const ROUTE_REQUIRED_FEATURE: Partial<Record<ConsoleRoute["kind"], FeatureKey>> = {
  "customer.workspaces": "workspaces_and_agents",
  "customer.workspace-new": "workspaces_and_agents",
  "customer.workspace-detail": "workspaces_and_agents",
  "customer.workspace-models": "workspaces_and_agents",
  "customer.agents": "agent_publishing",
  "customer.agent-detail": "agent_publishing",
  "customer.publisher": "agent_publishing",
  "customer.api.overview": "gateway_api_keys",
  "customer.api.keys": "gateway_api_keys",
  "customer.api.usage": "gateway_api_keys",
  "customer.billing": "billing_and_receipts",
  "customer.announcements": "announcements",
  "admin.resources": "workspaces_and_agents",
  "admin.receipts": "billing_and_receipts",
  "admin.announcements": "announcements",
  "admin.tenants": "tenant_governance"
};

export const NAV_REQUIRED_FEATURE: Partial<Record<ConsoleNavigationId, FeatureKey>> = {
  "customer.workspaces": "workspaces_and_agents",
  "customer.agents": "agent_publishing",
  "customer.api": "gateway_api_keys",
  "customer.billing": "billing_and_receipts",
  "customer.announcements": "announcements",
  "admin.resources": "workspaces_and_agents",
  "admin.receipts": "billing_and_receipts"
};

export function isControllerFeatureEnabled(
  controller: { isFeatureEnabled?: (key: FeatureKey) => boolean } | null | undefined,
  key: FeatureKey
): boolean {
  return controller?.isFeatureEnabled ? controller.isFeatureEnabled(key) : true;
}

export function isDesktopCapabilitiesEnabled(isFeatureEnabled?: (key: FeatureKey) => boolean): boolean {
  const enabled = isFeatureEnabled ?? (() => true);
  return enabled("link_relay_entitlements")
    || enabled("companion_service_grants")
    || enabled("restricted_software_delivery")
    || enabled("agent_local_credentials");
}

export function isPrefetchReadEnabled(path: string, isFeatureEnabled?: (key: FeatureKey) => boolean): boolean {
  const enabled = isFeatureEnabled ?? (() => true);
  if (path.startsWith("/api/v2/workspaces")) return enabled("workspaces_and_agents");
  if (path.startsWith("/api/v2/operator/workspaces")) return enabled("workspaces_and_agents");
  if (path.startsWith("/api/v2/gateway/keys") || path.startsWith("/api/v2/gateway/groups")
    || path.startsWith("/api/v2/gateway/endpoint") || path.startsWith("/api/v2/usage/summary")) {
    return enabled("gateway_api_keys");
  }
  if (path.startsWith("/api/v2/announcements") || path.startsWith("/api/v2/operator/announcements")) {
    return enabled("announcements");
  }
  if (path.startsWith("/api/v2/admin/receipts") || path.startsWith("/api/v2/tenant/transactions")) {
    return enabled("billing_and_receipts");
  }
  if (path.startsWith("/api/v2/admin/tenants")) return enabled("tenant_governance");
  if (path.startsWith("/api/v2/operator/services")) return enabled("companion_service_grants");
  if (path.startsWith("/api/v2/operator/oidc-clients")) return enabled("oidc_provider");
  if (path.startsWith("/api/v2/operator/software-packages")) return enabled("restricted_software_delivery");
  return true;
}

export interface RouteDisabledModuleInfo {
  featureKey?: FeatureKey;
  title: string;
  description: string;
  featureName: string;
}

export function getRouteDisabledModuleInfo(
  route: ConsoleRoute,
  isFeatureEnabled?: (key: FeatureKey) => boolean,
  isOperator = false
): RouteDisabledModuleInfo | null {
  const enabled = isFeatureEnabled ?? (() => true);
  if (route.kind === "customer.connections") {
    if (isDesktopCapabilitiesEnabled(enabled)) return null;
    return {
      featureName: "桌面与本地能力",
      title: "「桌面与本地能力」功能模块已停用",
      description: isOperator
        ? "当前实例尚未启用 Link Relay、配套服务授权、受限软件或 Agent 凭证能力，可前往系统能力开关按需开启。"
        : "管理员暂未开启当前实例的桌面与本地客户端连接能力，如需使用请联系平台管理员。"
    };
  }
  const required = ROUTE_REQUIRED_FEATURE[route.kind];
  if (!required || enabled(required)) return null;
  const featureName = FEATURE_DISPLAY_NAMES[required];
  return {
    featureKey: required,
    featureName,
    title: `「${featureName}」功能模块未启用`,
    description: isOperator
      ? `当前实例已停用「${featureName}」模块，相关业务请求与页面入口已安全收起；可在「系统状态 → 能力开关与用量」随时启用。`
      : `当前实例暂未开启「${featureName}」功能，其他已启用服务仍可正常使用；如需开通请联系管理员。`
  };
}
