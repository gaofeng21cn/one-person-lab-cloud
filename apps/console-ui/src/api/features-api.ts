import { consoleApiPath, customerSafeMessage, deleteJson, getJson, putJson, type ApiError } from "./console-api.ts";
import { decodeDto } from "./dtos.ts";

export type FeatureKey =
  | "gateway_api_keys"
  | "usage_archive_export"
  | "billing_and_receipts"
  | "workspaces_and_agents"
  | "agent_publishing"
  | "runtime_catalog_management"
  | "oidc_provider"
  | "oidc_dynamic_registration"
  | "companion_service_grants"
  | "agent_local_credentials"
  | "restricted_software_delivery"
  | "link_relay_entitlements"
  | "announcements"
  | "tenant_governance"
  | "system_self_update";

export const FEATURE_KEYS: ReadonlyArray<FeatureKey> = [
  "gateway_api_keys",
  "usage_archive_export",
  "billing_and_receipts",
  "workspaces_and_agents",
  "agent_publishing",
  "runtime_catalog_management",
  "oidc_provider",
  "oidc_dynamic_registration",
  "companion_service_grants",
  "agent_local_credentials",
  "restricted_software_delivery",
  "link_relay_entitlements",
  "announcements",
  "tenant_governance",
  "system_self_update"
];

// All non-archive capabilities default to true so legacy test mocks that do
// not stub /api/v2/runtime/features keep working; usage_archive_export stays
// false until the backend confirms archive support is configured and enabled.
export const DEFAULT_RUNTIME_FEATURES: Readonly<Record<FeatureKey, boolean>> = {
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
};

export type RuntimeFeatureCategory = "billing" | "workspace" | "auth" | "desktop" | "platform";
export type FeatureConfigSource = "unconfigured" | "database" | "env" | "default";
export type FeatureStatsWindowDays = 30 | 90 | 180;

export interface RuntimeFeatureEntryDTO {
  featureKey: FeatureKey | (string & {});
  displayName: string;
  description: string;
  category: RuntimeFeatureCategory;
  enabled: boolean;
  configSource: FeatureConfigSource;
  prerequisiteMet: boolean;
  parentFeatureKey?: FeatureKey | (string & {});
}

export interface RuntimeFeaturesDTO {
  features: Record<string, boolean>;
  entries: RuntimeFeatureEntryDTO[];
}

export interface OperatorFeatureEntryDTO {
  featureKey: FeatureKey | (string & {});
  displayName: string;
  description: string;
  category: RuntimeFeatureCategory;
  enabled: boolean;
  configSource: FeatureConfigSource;
  prerequisiteMet: boolean;
  defaultEnabled: boolean;
  envVar: string;
  parentFeatureKey?: FeatureKey | (string & {});
  calls30d: number;
  uniqueActors30d: number;
  calls90d: number;
  uniqueActors90d: number;
  calls180d: number;
  uniqueActors180d: number;
  lastUsedAt?: string;
  updatedBy?: string;
  updatedAt?: string;
  reason?: string;
}

export interface OperatorFeatureListDTO {
  items: OperatorFeatureEntryDTO[];
}

export interface UsageArchiveMonthsDTO {
  currentMonth: string;
  archivedMonths: string[];
}

export function normalizeRuntimeFeatureMap(
  rawFeatures?: Readonly<Record<string, boolean>> | null
): Record<FeatureKey, boolean> {
  const normalized: Record<FeatureKey, boolean> = { ...DEFAULT_RUNTIME_FEATURES };
  if (!rawFeatures || typeof rawFeatures !== "object") return normalized;
  for (const key of FEATURE_KEYS) {
    if (typeof rawFeatures[key] === "boolean") {
      normalized[key] = rawFeatures[key];
    }
  }
  return normalized;
}

export function normalizeFeatureStats(
  item: Pick<
    OperatorFeatureEntryDTO,
    "calls30d" | "uniqueActors30d" | "calls90d" | "uniqueActors90d" | "calls180d" | "uniqueActors180d"
  >,
  windowDays: FeatureStatsWindowDays
): { calls: number; uniqueActors: number } {
  switch (windowDays) {
    case 30:
      return { calls: Number(item.calls30d ?? 0), uniqueActors: Number(item.uniqueActors30d ?? 0) };
    case 180:
      return { calls: Number(item.calls180d ?? 0), uniqueActors: Number(item.uniqueActors180d ?? 0) };
    case 90:
    default:
      return { calls: Number(item.calls90d ?? 0), uniqueActors: Number(item.uniqueActors90d ?? 0) };
  }
}

export async function getRuntimeFeatures(signal?: AbortSignal): Promise<RuntimeFeaturesDTO> {
  const raw = decodeDto<RuntimeFeaturesDTO>(await getJson<unknown>("/api/v2/runtime/features", { signal }));
  if (!raw || typeof raw !== "object" || typeof raw.features !== "object") {
    throw new Error("invalid_runtime_features_response");
  }
  return {
    features: raw.features,
    entries: Array.isArray(raw.entries) ? raw.entries : []
  };
}

export async function loadRuntimeFeaturesOrDefault(signal?: AbortSignal): Promise<Record<FeatureKey, boolean>> {
  try {
    const response = await getRuntimeFeatures(signal);
    return normalizeRuntimeFeatureMap(response.features);
  } catch (error) {
    if (signal?.aborted) throw error;
    return { ...DEFAULT_RUNTIME_FEATURES };
  }
}

export async function listOperatorFeatures(
  windowDays: FeatureStatsWindowDays = 90,
  signal?: AbortSignal
): Promise<OperatorFeatureListDTO> {
  const raw = decodeDto<OperatorFeatureListDTO>(
    await getJson<unknown>(`/api/v2/operator/features?windowDays=${windowDays}`, { signal })
  );
  if (!raw || !Array.isArray(raw.items)) {
    throw new Error("invalid_operator_features_response");
  }
  return raw;
}

export async function upsertOperatorFeature(
  featureKey: string,
  input: { enabled: boolean; reason?: string },
  csrfToken: string,
  idempotencyKey = crypto.randomUUID()
): Promise<OperatorFeatureEntryDTO> {
  const body = input.reason?.trim() ? { enabled: input.enabled, reason: input.reason.trim() } : { enabled: input.enabled };
  return decodeDto<OperatorFeatureEntryDTO>(
    await putJson<unknown>(
      `/api/v2/operator/features/${encodeURIComponent(featureKey)}`,
      body,
      csrfToken,
      idempotencyKey
    )
  );
}

export async function deleteOperatorFeatureOverride(
  featureKey: string,
  reason: string | undefined,
  csrfToken: string,
  idempotencyKey = crypto.randomUUID()
): Promise<OperatorFeatureEntryDTO> {
  const body = reason?.trim() ? { reason: reason.trim() } : {};
  return decodeDto<OperatorFeatureEntryDTO>(
    await deleteJson<unknown>(
      `/api/v2/operator/features/${encodeURIComponent(featureKey)}`,
      csrfToken,
      idempotencyKey,
      body
    )
  );
}

export async function getPersonalGatewayUsageMonths(signal?: AbortSignal): Promise<UsageArchiveMonthsDTO> {
  const raw = decodeDto<UsageArchiveMonthsDTO>(await getJson<unknown>("/api/v2/gateway/usage/months", { signal }));
  if (!raw || typeof raw.currentMonth !== "string" || !Array.isArray(raw.archivedMonths)) {
    throw new Error("invalid_usage_months_response");
  }
  return raw;
}

export async function getOperatorAccountUsageMonths(
  sub2apiUserId: string,
  signal?: AbortSignal
): Promise<UsageArchiveMonthsDTO> {
  const raw = decodeDto<UsageArchiveMonthsDTO>(
    await getJson<unknown>(`/api/v2/operator/accounts/${encodeURIComponent(sub2apiUserId)}/usage/months`, { signal })
  );
  if (!raw || typeof raw.currentMonth !== "string" || !Array.isArray(raw.archivedMonths)) {
    throw new Error("invalid_operator_usage_months_response");
  }
  return raw;
}

export function buildUsageExportQuery(period: string, keyId?: string): string {
  const params = new URLSearchParams({ period });
  if (keyId?.trim()) params.set("keyId", keyId.trim());
  return params.toString();
}

export function parseCsvDownloadFilename(headerValue: string | null, fallback: string): string {
  if (!headerValue) return fallback;
  const quoted = /filename="([^"]+)"/i.exec(headerValue);
  const plain = /filename=([^;\s]+)/i.exec(headerValue);
  const raw = (quoted?.[1] ?? plain?.[1] ?? "").trim();
  const base = raw.split(/[\\/]/).pop()?.trim() ?? "";
  return /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,100}\.csv$/i.test(base) ? base : fallback;
}

function triggerCsvDownload(blob: Blob, filename: string): void {
  if (typeof document === "undefined" || typeof URL === "undefined" || typeof URL.createObjectURL !== "function") {
    return;
  }
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  anchor.rel = "noopener";
  anchor.style.display = "none";
  document.body.append(anchor);
  try {
    anchor.click();
  } finally {
    anchor.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}

async function consumeCsvDownloadResponse(response: Response, fallbackFilename: string): Promise<string> {
  if (!response.ok) {
    let payload: unknown = null;
    try {
      payload = await response.json();
    } catch {
      payload = null;
    }
    const error: ApiError = new Error(customerSafeMessage(payload));
    error.payload = payload;
    error.status = response.status;
    throw error;
  }
  const filename = parseCsvDownloadFilename(response.headers.get("Content-Disposition"), fallbackFilename);
  const blob = await response.blob();
  triggerCsvDownload(blob, filename);
  return filename;
}

export async function exportPersonalGatewayUsageCsv(
  period: string,
  keyId?: string,
  signal?: AbortSignal
): Promise<string> {
  const query = buildUsageExportQuery(period, keyId);
  consoleApiPath(`/api/v2/gateway/usage/export?${query}`);
  const timeout = AbortSignal.timeout(60_000);
  const requestSignal = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const response = await fetch(`/api/v2/gateway/usage/export?${query}`, { signal: requestSignal });
  return consumeCsvDownloadResponse(response, `gateway-usage-${period}.csv`);
}

export async function exportOperatorAccountUsageCsv(
  sub2apiUserId: string,
  period: string,
  keyId?: string,
  signal?: AbortSignal
): Promise<string> {
  const query = buildUsageExportQuery(period, keyId);
  const encodedUser = encodeURIComponent(sub2apiUserId);
  consoleApiPath(`/api/v2/operator/accounts/${encodedUser}/usage/export?${query}`);
  const timeout = AbortSignal.timeout(60_000);
  const requestSignal = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const response = await fetch(`/api/v2/operator/accounts/${encodedUser}/usage/export?${query}`, {
    signal: requestSignal
  });
  return consumeCsvDownloadResponse(response, `gateway-account-${encodedUser}-usage-${period}.csv`);
}
