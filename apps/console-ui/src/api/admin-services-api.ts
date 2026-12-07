import { deleteJson, getJson, postJson, putJson } from "./console-api.ts";
import { decodeDto, type OperatorServiceEntitlementCommandDTO, type OperatorLinkRelayEntitlementCommandDTO } from "./dtos.ts";

export interface OperatorServiceCatalogEntryDTO {
  serviceId: string;
  displayName: string;
  description: string;
  defaultOrigin: string;
  audience: string;
  admissionMode: string;
  defaultLimits?: Record<string, unknown>;
  homepageUrl: string;
  iconKey: string;
  showInConsole: boolean;
  allowDcr: boolean;
  dcrAllowedRedirectHosts: string[];
  enabled: boolean;
  hasTelemetryToken: boolean;
  sortOrder: number;
  configSource: string;
  updatedBy?: string;
  updatedAt?: string;
}

export interface OperatorServiceCatalogUpsertInput {
  serviceId?: string;
  displayName?: string;
  description?: string;
  defaultOrigin: string;
  audience: string;
  admissionMode: string;
  defaultLimits?: Record<string, unknown>;
  homepageUrl?: string;
  iconKey?: string;
  showInConsole?: boolean;
  allowDcr?: boolean;
  dcrAllowedRedirectHosts?: string[];
  enabled?: boolean;
  sortOrder?: number;
  grantCallerAccess?: boolean;
  reason: string;
}

export interface OperatorServiceCatalogCommandDTO {
  operationId: string;
  status: string;
  entry: OperatorServiceCatalogEntryDTO;
}

export interface OperatorServiceCatalogDeleteDTO {
  operationId: string;
  serviceId: string;
  status: string;
  deleted: boolean;
  tombstoned: boolean;
}

export type ServiceUsageWindowDays = 7 | 30 | 90 | 180;
export type ServiceUsageFilter = "all" | "active" | "unused";
export type ServiceEntitlementSource =
  | "explicit_enabled"
  | "default_enabled"
  | "explicit_disabled"
  | "not_entitled";

export interface OperatorServiceUsageSummaryItemDTO {
  serviceId: string;
  entitledUserCount: number;
  activeUserCount: number;
  entitledUnusedCount: number;
  totalAuthEvents: number;
  totalSessions: number;
  totalClientActiveSeconds: number;
  totalHostOnlineSeconds: number;
  lastUsedAt?: string | null;
  hasDurationTelemetry: boolean;
}

export interface OperatorServicesUsageSummaryDTO {
  windowDays: number;
  items: OperatorServiceUsageSummaryItemDTO[];
}

export interface OperatorServiceUsageUserItemDTO {
  actorId: string;
  email: string;
  displayName: string;
  segment: string;
  accountStatus: string;
  entitled: boolean;
  entitlementSource: ServiceEntitlementSource;
  role: string;
  activeDays: number;
  authEvents: number;
  grantIssues: number;
  oidcLogins: number;
  oidcRefreshes: number;
  sessionCount: number;
  clientActiveSeconds: number;
  hostOnlineSeconds: number;
  firstUsedAt?: string | null;
  lastUsedAt?: string | null;
}

export interface OperatorServiceUsageUsersPageDTO {
  serviceId: string;
  windowDays: number;
  total: number;
  page: number;
  pageSize: number;
  activeTotal: number;
  unusedTotal: number;
  allTotal: number;
  items: OperatorServiceUsageUserItemDTO[];
}

export interface OperatorOidcClientEntryDTO {
  clientId: string;
  displayName: string;
  redirectUris: string[];
  scopes: string[];
  serviceId?: string;
  public: boolean;
  registrationSource: string;
  ownerActorId?: string;
  enabled: boolean;
  configSource: string;
  hasClientSecret: boolean;
  expiresAt?: string;
  lastUsedAt?: string;
  updatedBy?: string;
  updatedAt?: string;
}

export interface OperatorOidcClientUpsertInput {
  clientId?: string;
  displayName?: string;
  redirectUris: string[];
  scopes?: string[];
  serviceId?: string;
  public?: boolean;
  enabled?: boolean;
  clientSecret?: string;
  expiresAt?: string;
  clearExpiresAt?: boolean;
  reason: string;
}

export interface OperatorOidcClientCommandDTO {
  operationId: string;
  status: string;
  client: OperatorOidcClientEntryDTO;
  issuedClientSecret?: string;
}

export interface OperatorOidcClientDeleteDTO {
  operationId: string;
  clientId: string;
  status: string;
  deleted: boolean;
  tombstoned: boolean;
}

const BRAND_TOKEN_LABELS: Readonly<Record<string, string>> = {
  llm: "LLM",
  mcp: "MCP",
  oidc: "OIDC",
  oauth: "OAuth",
  api: "API",
  sso: "SSO",
  ui: "UI",
  ai: "AI",
  dns: "DNS",
  vpn: "VPN",
  pkce: "PKCE",
  dcr: "DCR",
  turn: "TURN",
  p2p: "P2P",
  opl: "OPL",
  mailx: "MailX",
  netfleet: "NetFleet"
};

export function formatDynamicServiceLabel(
  serviceId: string,
  displayName?: string
): string {
  const trimmedName = displayName?.trim();
  if (trimmedName) {
    return trimmedName
      .replace(/\bMailx\b/g, "MailX")
      .replace(/\bNetfleet\b/g, "NetFleet");
  }
  const normalized = serviceId.trim();
  if (!normalized) return "未命名服务";
  return normalized
    .split("_")
    .filter(Boolean)
    .map((part) => {
      const lower = part.toLowerCase();
      if (BRAND_TOKEN_LABELS[lower]) {
        return BRAND_TOKEN_LABELS[lower];
      }
      return lower.charAt(0).toUpperCase() + lower.slice(1);
    })
    .join(" ");
}

export function formatUsageDurationCompact(seconds?: number): string {
  const total = Math.max(0, Math.floor(Number(seconds || 0)));
  if (total <= 0) return "";
  if (total < 60) return `${total}s`;
  if (total < 3600) return `${Math.max(1, Math.round(total / 60))}m`;
  const hours = total / 3600;
  return `${hours >= 10 ? Math.round(hours) : hours.toFixed(1).replace(/\.0$/, "")}h`;
}

export async function listOperatorServices(
  includeDisabled = true,
  signal?: AbortSignal
): Promise<{ items: OperatorServiceCatalogEntryDTO[] }> {
  const query = includeDisabled ? "?includeDisabled=true" : "?includeDisabled=false";
  const raw = decodeDto<{ items: OperatorServiceCatalogEntryDTO[] }>(
    await getJson<unknown>(`/api/v2/operator/services${query}`, { signal })
  );
  if (!raw || !Array.isArray(raw.items)) {
    throw new Error("invalid_operator_services_response");
  }
  return raw;
}

export async function getOperatorServicesUsageSummary(
  windowDays: ServiceUsageWindowDays = 30,
  signal?: AbortSignal
): Promise<OperatorServicesUsageSummaryDTO> {
  const raw = decodeDto<OperatorServicesUsageSummaryDTO>(
    await getJson<unknown>(`/api/v2/operator/services/usage-summary?windowDays=${windowDays}`, { signal })
  );
  if (!raw || !Array.isArray(raw.items)) {
    throw new Error("invalid_operator_services_usage_summary_response");
  }
  return raw;
}

export async function listOperatorServiceUsageUsers(
  serviceId: string,
  options: {
    windowDays?: ServiceUsageWindowDays;
    usageFilter?: ServiceUsageFilter;
    segment?: string;
    hideTestAccounts?: boolean;
    search?: string;
    page?: number;
    pageSize?: number;
  } = {},
  signal?: AbortSignal
): Promise<OperatorServiceUsageUsersPageDTO> {
  const params = new URLSearchParams();
  params.set("windowDays", String(options.windowDays ?? 30));
  params.set("usageFilter", options.usageFilter ?? "all");
  if (options.segment?.trim() && options.segment.trim() !== "all") {
    params.set("segment", options.segment.trim());
  }
  if (options.hideTestAccounts) {
    params.set("hideTestAccounts", "true");
  }
  if (options.search?.trim()) {
    params.set("search", options.search.trim());
  }
  params.set("page", String(options.page ?? 1));
  params.set("pageSize", String(options.pageSize ?? 50));
  const raw = decodeDto<OperatorServiceUsageUsersPageDTO>(
    await getJson<unknown>(
      `/api/v2/operator/services/${encodeURIComponent(serviceId)}/usage-users?${params.toString()}`,
      { signal }
    )
  );
  if (!raw || !Array.isArray(raw.items)) {
    throw new Error("invalid_operator_service_usage_users_response");
  }
  return raw;
}

export async function setOperatorServiceAccountAccess(
  actorId: string,
  serviceId: string,
  enabled: boolean,
  reason: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorServiceEntitlementCommandDTO | OperatorLinkRelayEntitlementCommandDTO> {
  if (serviceId === "link_relay") {
    return decodeDto<OperatorLinkRelayEntitlementCommandDTO>(
      await postJson<unknown>(
        `/api/v2/operator/accounts/${encodeURIComponent(actorId)}/link-relay-entitlement`,
        {
          confirmationAccountId: actorId,
          enabled,
          reason
        },
        csrfToken,
        idempotencyKey
      )
    );
  }
  return decodeDto<OperatorServiceEntitlementCommandDTO>(
    await postJson<unknown>(
      `/api/v2/operator/accounts/${encodeURIComponent(actorId)}/service-entitlements/${encodeURIComponent(serviceId)}`,
      {
        confirmationAccountId: actorId,
        enabled,
        reason
      },
      csrfToken,
      idempotencyKey
    )
  );
}

export async function createOperatorService(
  input: OperatorServiceCatalogUpsertInput,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorServiceCatalogCommandDTO> {
  return decodeDto<OperatorServiceCatalogCommandDTO>(
    await postJson<unknown>("/api/v2/operator/services", input, csrfToken, idempotencyKey)
  );
}

export async function upsertOperatorService(
  serviceId: string,
  input: OperatorServiceCatalogUpsertInput,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorServiceCatalogCommandDTO> {
  return decodeDto<OperatorServiceCatalogCommandDTO>(
    await putJson<unknown>(
      `/api/v2/operator/services/${encodeURIComponent(serviceId)}`,
      input,
      csrfToken,
      idempotencyKey
    )
  );
}

export async function rotateOperatorServiceTelemetryToken(
  serviceId: string,
  reason: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorServiceCatalogCommandDTO & { issuedTelemetryToken?: string }> {
  return postJson(
    `/api/v2/operator/services/${encodeURIComponent(serviceId)}/rotate-telemetry-token`,
    { reason },
    csrfToken,
    idempotencyKey
  );
}

export async function deleteOperatorService(
  serviceId: string,
  reason: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorServiceCatalogDeleteDTO> {
  return decodeDto<OperatorServiceCatalogDeleteDTO>(
    await deleteJson<unknown>(
      `/api/v2/operator/services/${encodeURIComponent(serviceId)}`,
      csrfToken,
      idempotencyKey,
      { reason }
    )
  );
}

export async function listOperatorOidcClients(
  options: { includeDisabled?: boolean; serviceId?: string; registrationSource?: string } = {},
  signal?: AbortSignal
): Promise<{ items: OperatorOidcClientEntryDTO[] }> {
  const params = new URLSearchParams();
  params.set("includeDisabled", options.includeDisabled === false ? "false" : "true");
  if (options.serviceId?.trim()) params.set("serviceId", options.serviceId.trim());
  if (options.registrationSource?.trim()) params.set("registrationSource", options.registrationSource.trim());
  const raw = decodeDto<{ items: OperatorOidcClientEntryDTO[] }>(
    await getJson<unknown>(`/api/v2/operator/oidc-clients?${params.toString()}`, { signal })
  );
  if (!raw || !Array.isArray(raw.items)) {
    throw new Error("invalid_operator_oidc_clients_response");
  }
  return raw;
}

export async function createOperatorOidcClient(
  input: OperatorOidcClientUpsertInput,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorOidcClientCommandDTO> {
  return decodeDto<OperatorOidcClientCommandDTO>(
    await postJson<unknown>("/api/v2/operator/oidc-clients", input, csrfToken, idempotencyKey)
  );
}

export async function upsertOperatorOidcClient(
  clientId: string,
  input: OperatorOidcClientUpsertInput,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorOidcClientCommandDTO> {
  return decodeDto<OperatorOidcClientCommandDTO>(
    await putJson<unknown>(
      `/api/v2/operator/oidc-clients/${encodeURIComponent(clientId)}`,
      input,
      csrfToken,
      idempotencyKey
    )
  );
}

export async function rotateOperatorOidcClientSecret(
  clientId: string,
  reason: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorOidcClientCommandDTO> {
  return decodeDto<OperatorOidcClientCommandDTO>(
    await postJson<unknown>(
      `/api/v2/operator/oidc-clients/${encodeURIComponent(clientId)}/rotate-secret`,
      { reason },
      csrfToken,
      idempotencyKey
    )
  );
}

export async function deleteOperatorOidcClient(
  clientId: string,
  reason: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<OperatorOidcClientDeleteDTO> {
  return decodeDto<OperatorOidcClientDeleteDTO>(
    await deleteJson<unknown>(
      `/api/v2/operator/oidc-clients/${encodeURIComponent(clientId)}`,
      csrfToken,
      idempotencyKey,
      { reason }
    )
  );
}
