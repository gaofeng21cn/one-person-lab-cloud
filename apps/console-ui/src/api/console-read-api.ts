import { decodeDto, decodeSource } from "./dtos.ts";
import type {
  AdminTenantDTO,
  AdminTenantPageDTO,
  AnnouncementPageDTO,
  AnnouncementDTO,
  AnnouncementReadDTO,
  BillingReceipt,
  BillingReceiptPage,
  WorkspaceSettlementTrend,
  CreateGatewayKeyRequest,
  GatewayAccountUsageSummaryDTO,
  GatewayBalanceHistoryPageDTO,
  GatewayEndpointDTO,
  GatewayGroupPageDTO,
  GatewayUsagePeriod,
  GatewayKeyListQuery,
  GatewayKeyPageDTO,
  GatewayKeySecretDTO,
  GatewayKeySummaryDTO,
  GatewayKeyUsagePageDTO,
  GatewayUsageItem,
  UnavailableSource,
  GatewayUsageSummaryDTO,
  GatewayWallet,
  GatewayWalletReadbackDTO,
  AnnouncementDraftRequest,
  AnnouncementScheduleRequest,
  BillingReviewResolutionRequest,
  ProvisionAccountRequest,
  OperatorAccountCommandDTO,
  OperatorLinkRelayEntitlementCommandDTO,
  OperatorPackageEntitlementCommandDTO,
  OperatorPlatformAdminCommandDTO,
  OperatorProvisionAccountCommandDTO,
  OperatorAccountPageDTO,
  OperatorAccountSegmentFilter,
  OperatorSeedLinkRelayEntitlementsCommandDTO,
  OperatorSoftwarePackageCatalogDTO,
  OperatorServiceEntitlementCommandDTO,
  OperatorWorkspacePurchaseEligibilityCommandDTO,
  SetAccountClassificationRequest,
  AccountClassificationCommandDTO,
  BatchSetAccountClassificationsRequest,
  BatchAccountClassificationCommandDTO,
  EnrollGatewayAccountRequest,
  EnrollGatewayAccountCommandDTO,
  OperatorAnnouncementPageDTO,
  OperatorHealthDTO,
  OperatorOverviewDTO,
  OperatorRuntimeObservationsDTO,
  OperatorReconciliationPageDTO,
  OperatorWorkspaceDTO,
  OperatorWorkspacePageDTO,
  TenantLifecycleOperationDTO,
  AdminOperationDTO,
  AdminReceiptDTO,
  AdminReceiptPageDTO,
  AdminWalletAdjustmentOperationDTO,
  AdminWalletAdjustmentRequest,
  AdminWalletOperationDTO,
  AdminWalletOperationPageDTO,
  WorkspaceLaunchRecoveryDTO,
  WorkspaceLaunchRecoveryRequest,
  OperatorAccountsData,
  OperationStatusDTO,
  SourceEnvelope,
  UpdateGatewayKeyRequest
} from "./dtos.ts";
import { deleteJson, getJson, patchJson, postJson, putJson, type ApiError } from "./console-api.ts";
import {
  adminOperationKinds,
  adminOperationObservations,
  adminOperationOwners,
  adminOperationStatuses
} from "./admin-operation-vocabulary.ts";

const nonnegativeInt64 = /^(?:0|[1-9][0-9]{0,17}|[1-8][0-9]{18}|9[0-1][0-9]{17}|92[0-1][0-9]{16}|922[0-2][0-9]{15}|9223[0-2][0-9]{14}|92233[0-6][0-9]{13}|922337[0-1][0-9]{12}|92233720[0-2][0-9]{10}|922337203[0-5][0-9]{9}|9223372036[0-7][0-9]{8}|92233720368[0-4][0-9]{7}|922337203685[0-3][0-9]{6}|9223372036854[0-6][0-9]{5}|92233720368547[0-6][0-9]{4}|922337203685477[0-4][0-9]{3}|9223372036854775[0-7][0-9]{2}|92233720368547758[0-6]|922337203685477580[0-7]|922337203685477580[0-6]|922337203685477580[0-7])$/;

function decodeConsoleSource<T>(value: unknown): SourceEnvelope<T> {
  if (value && typeof value === "object" && !Array.isArray(value)) {
    const dto = value as Record<string, unknown>;
    if (dto.status === "unavailable" && dto.available === false && !("data" in dto)
      && dto.reasonCode === undefined && typeof dto.source === "string" && dto.source.trim()) {
      const source = dto.source.trim().toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_+|_+$/g, "") || "unknown";
      return decodeSource<T>({ ...dto, reasonCode: `${source}_unavailable` });
    }
  }
  return decodeSource<T>(value);
}

async function sourceGet<T>(path: string, signal?: AbortSignal): Promise<SourceEnvelope<T>> {
  try {
    return decodeConsoleSource<T>(await getJson<unknown>(path, { signal }));
  } catch (error) {
    const payload = (error as ApiError).payload;
    if (payload !== undefined) {
      try {
        return decodeConsoleSource<T>(payload);
      } catch {
        // Preserve the transport error when the server did not return a source envelope.
      }
    }
    throw error;
  }
}

// A valid readback is a nonnegative balance, including the zero a charge leaves
// behind. Rejecting zero would report an unavailable balance instead of an empty
// one, so the sufficiency decision belongs at the purchase-before boundary.
export function decodeGatewayWalletReadback(value: unknown): GatewayWallet {
  if (!value || typeof value !== "object") throw new Error("invalid_gateway_wallet_readback");
  const readback = value as GatewayWalletReadbackDTO;
  if (readback.source !== "gateway" || readback.status !== "available" || readback.currency !== "USD"
    || typeof readback.balanceUSDMicros !== "string" || !nonnegativeInt64.test(readback.balanceUSDMicros)
    || typeof readback.fetchedAt !== "string" || !readback.fetchedAt.trim()) {
    throw new Error("invalid_gateway_wallet_readback");
  }
  return { currency: readback.currency, usdMicros: readback.balanceUSDMicros, status: "active" };
}

export function getGatewayWallet(signal?: AbortSignal): Promise<SourceEnvelope<GatewayWallet>> {
  // The Console authenticates through CloudIdentity on the BFF, which serves the
  // Gateway owner readback. This is a baked decision, not a fallback path.
  return getJson<unknown>("/api/v2/wallet", { signal }).then((value) => ({
    source: "gateway",
    status: "available" as const,
    available: true as const,
    fetchedAt: (value as { fetchedAt: string }).fetchedAt,
    data: decodeGatewayWalletReadback(value)
  }));
}

type PersonalGatewayKeyReadback = Omit<GatewayKeySummaryDTO,
  "quotaUsdMicros" | "quotaUsedUsdMicros" | "todayActualCostUsdMicros" | "totalActualCostUsdMicros" |
  "rateLimit5hUsdMicros" | "rateLimit1dUsdMicros" | "rateLimit7dUsdMicros" |
  "usage5hUsdMicros" | "usage1dUsdMicros" | "usage7dUsdMicros" | "groupId" | "lastUsedAt" | "lastUsedIp" | "expiresAt" | "createdAt" | "updatedAt"> & {
  quotaUSDMicros: string; quotaUsedUSDMicros: string;
  todayActualCostUSDMicros?: string; totalActualCostUSDMicros?: string;
  rateLimit5hUSDMicros: string; rateLimit1dUSDMicros: string; rateLimit7dUSDMicros: string;
  usage5hUSDMicros: string; usage1dUSDMicros: string; usage7dUSDMicros: string;
  groupId?: string; lastUsedAt?: string; lastUsedIp?: string;
  expiresAt?: string; createdAt?: string; updatedAt?: string;
};
type PersonalGatewayKeyPageReadback = Omit<GatewayKeyPageDTO, "items" | "total"> & { items: PersonalGatewayKeyReadback[]; total: string };
type PersonalGatewayUsageReadback = Omit<GatewayUsageItem, "inputTokens" | "outputTokens" | "cacheCreationTokens" | "cacheReadTokens" | "actualCostUsdMicros" | "durationMs" | "firstTokenMs"> & {
  inputTokens: string; outputTokens: string; cacheCreationTokens: string; cacheReadTokens: string;
  actualCostUSDMicros: string; durationMs?: string; firstTokenMs?: string;
};
type PersonalGatewayKeyUsagePageReadback = Omit<GatewayKeyUsagePageDTO, "items" | "total"> & { items: PersonalGatewayUsageReadback[]; total: string };
// The Gateway owner answers an explicit reveal with the Key and its raw
// secret. The secret is handed back once and is never kept by the Console.
// The create answer carries the Key summary only: the plaintext never reaches
// the browser.
type PersonalGatewayKeySecretReadback = { key: PersonalGatewayKeyReadback; secret: string };
// The Gateway owner answers a revoke with its own operation. The operation is
// already terminal, because the owner confirms the Key's absence itself.
type PersonalGatewayOperationReadback = {
  operationId: string; kind: string; status: string; stage?: string; requestId?: string; createdAt?: string; updatedAt?: string;
};

function personalGatewayNumber(value: unknown): number {
  if (typeof value !== "string" || !/^(0|[1-9][0-9]*)$/.test(value)) throw new Error("invalid_personal_gateway_integer");
  const number = Number(value);
  if (!Number.isSafeInteger(number)) throw new Error("unsafe_personal_gateway_integer");
  return number;
}

function personalGatewayMoney(value: unknown): string {
  if (typeof value !== "string" || !/^(0|[1-9][0-9]{0,18})$/.test(value) || BigInt(value) > 9223372036854775807n) {
    throw new Error("invalid_personal_gateway_money");
  }
  return value;
}

function decodePersonalGatewayKey(value: PersonalGatewayKeyReadback): GatewayKeySummaryDTO {
  return {
    id: value.id, name: value.name, groupId: value.groupId ?? null, status: value.status, kind: value.kind,
    manageable: value.manageable, deletable: value.deletable,
    ipWhitelist: value.ipWhitelist, ipBlacklist: value.ipBlacklist,
    quotaUsdMicros: personalGatewayMoney(value.quotaUSDMicros), quotaUsedUsdMicros: personalGatewayMoney(value.quotaUsedUSDMicros),
    ...(value.todayActualCostUSDMicros !== undefined ? { todayActualCostUsdMicros: personalGatewayMoney(value.todayActualCostUSDMicros) } : {}),
    ...(value.totalActualCostUSDMicros !== undefined ? { totalActualCostUsdMicros: personalGatewayMoney(value.totalActualCostUSDMicros) } : {}),
    rateLimit5hUsdMicros: personalGatewayMoney(value.rateLimit5hUSDMicros),
    rateLimit1dUsdMicros: personalGatewayMoney(value.rateLimit1dUSDMicros),
    rateLimit7dUsdMicros: personalGatewayMoney(value.rateLimit7dUSDMicros),
    usage5hUsdMicros: personalGatewayMoney(value.usage5hUSDMicros), usage1dUsdMicros: personalGatewayMoney(value.usage1dUSDMicros),
    usage7dUsdMicros: personalGatewayMoney(value.usage7dUSDMicros), currentConcurrency: value.currentConcurrency,
    lastUsedAt: value.lastUsedAt ?? null, lastUsedIp: value.lastUsedIp ?? null, expiresAt: value.expiresAt ?? null,
    createdAt: value.createdAt ?? null, updatedAt: value.updatedAt ?? null
  };
}

async function personalGatewayGet<Wire, Data>(path: string, decode: (value: Wire) => Data, empty: (data: Data) => boolean, signal?: AbortSignal): Promise<SourceEnvelope<Data>> {
  const data = decode(await getJson<Wire>(path, { signal }));
  return { source: "gateway", available: true, status: empty(data) ? "empty" : "available", fetchedAt: new Date().toISOString(), data };
}

function personalGatewayUnavailable(reasonCode: string): UnavailableSource {
  return { source: "gateway", available: false, status: "unavailable", fetchedAt: new Date().toISOString(), reasonCode };
}

// personalGatewayWrite carries one personal Key command to the Gateway owner and
// projects the owner's answer. It is the write counterpart of personalGatewayGet:
// the route is the owner's, the state is the owner's, and a failed command never
// becomes an available envelope.
async function personalGatewayWrite<Wire, Data>(request: () => Promise<Wire>, decode: (value: Wire) => Data): Promise<SourceEnvelope<Data>> {
  const data = decode(await request());
  return { source: "gateway", available: true, status: "available", fetchedAt: new Date().toISOString(), data };
}

// personalGatewayRequestMoney renders one exact USD micros amount as the decimal
// string the personal Gateway contract publishes. The amount is a safe integer,
// so the rendering never loses a digit.
function personalGatewayRequestMoney(value: number): string {
  if (!Number.isSafeInteger(value) || value < 0) throw new Error("invalid_personal_gateway_money");
  return String(value);
}

// personalGatewayCreateBody is the create command in the personal Gateway
// contract's own spelling: the money is an exact decimal string and the address
// lists are plain lists.
export function personalGatewayCreateBody(input: CreateGatewayKeyRequest): Record<string, unknown> {
  const body: Record<string, unknown> = {
    name: input.name,
    groupId: input.groupId,
    quotaUSDMicros: personalGatewayRequestMoney(input.quotaUsdMicros)
  };
  if (input.ipWhitelist) body.ipWhitelist = input.ipWhitelist;
  if (input.ipBlacklist) body.ipBlacklist = input.ipBlacklist;
  if (input.expiresInDays !== undefined) body.expiresInDays = input.expiresInDays;
  if (input.rateLimit5hUsdMicros !== undefined) body.rateLimit5hUSDMicros = personalGatewayRequestMoney(input.rateLimit5hUsdMicros);
  if (input.rateLimit1dUsdMicros !== undefined) body.rateLimit1dUSDMicros = personalGatewayRequestMoney(input.rateLimit1dUsdMicros);
  if (input.rateLimit7dUsdMicros !== undefined) body.rateLimit7dUSDMicros = personalGatewayRequestMoney(input.rateLimit7dUsdMicros);
  return body;
}

// personalGatewayUpdateBody is the update command in the personal Gateway
// contract's own spelling. An absent property leaves that fact unchanged, an
// address list replaces the Key's list, and an empty expiry is stated as the
// explicit instruction to clear it.
export function personalGatewayUpdateBody(input: UpdateGatewayKeyRequest): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  if (input.name !== undefined) body.name = input.name;
  if (input.groupId !== undefined) body.groupId = input.groupId;
  if (input.ipWhitelist !== undefined) body.ipWhitelist = { values: input.ipWhitelist };
  if (input.ipBlacklist !== undefined) body.ipBlacklist = { values: input.ipBlacklist };
  if (input.quotaUsdMicros !== undefined) body.quotaUSDMicros = personalGatewayRequestMoney(input.quotaUsdMicros);
  if (input.expiresAt !== undefined) {
    if (input.expiresAt) body.expiresAt = new Date(input.expiresAt).toISOString();
    else body.clearExpiresAt = true;
  }
  if (input.rateLimit5hUsdMicros !== undefined) body.rateLimit5hUSDMicros = personalGatewayRequestMoney(input.rateLimit5hUsdMicros);
  if (input.rateLimit1dUsdMicros !== undefined) body.rateLimit1dUSDMicros = personalGatewayRequestMoney(input.rateLimit1dUsdMicros);
  if (input.rateLimit7dUsdMicros !== undefined) body.rateLimit7dUSDMicros = personalGatewayRequestMoney(input.rateLimit7dUsdMicros);
  if (input.resetQuota !== undefined) body.resetQuota = input.resetQuota;
  if (input.resetRateLimitUsage !== undefined) body.resetRateLimitUsage = input.resetRateLimitUsage;
  if (input.enabled !== undefined) body.enabled = input.enabled;
  return body;
}

// decodePersonalGatewayKeySecret projects the owner's create or reveal answer
// into the Console's secret vocabulary. The secret is carried as it is and is
// never retained beyond this answer.
export function decodePersonalGatewayKeySecret(value: PersonalGatewayKeySecretReadback): GatewayKeySecretDTO {
  const key = decodePersonalGatewayKey(value.key);
  if (typeof value.secret !== "string" || !value.secret) throw new Error("invalid_personal_gateway_secret");
  return { id: key.id, name: key.name, status: key.status, value: value.secret };
}

// decodePersonalGatewayKeyOperation projects the owner's terminal revoke operation
// into the Console's delete vocabulary. The owner confirmed the Key's absence
// itself, so the delete is the reported outcome and not the Console's guess.
export function decodePersonalGatewayKeyOperation(value: PersonalGatewayOperationReadback): OperationStatusDTO {
  if (typeof value.operationId !== "string" || !value.operationId || value.kind !== "revoke_key" || value.status !== "succeeded") {
    throw new Error("invalid_personal_gateway_operation");
  }
  return {
    operationId: value.operationId,
    status: "deleted",
    ...(value.stage ? { phase: value.stage } : {}),
    ...(value.createdAt ? { createdAt: value.createdAt } : {}),
    ...(value.updatedAt ? { updatedAt: value.updatedAt } : {})
  };
}

export function gatewayKeyReadFailure(error: unknown): UnavailableSource {
  const payload = (error as ApiError)?.payload as { code?: string; error?: string } | undefined;
  const reauthentication = (payload?.code ?? payload?.error)?.toUpperCase() === "REAUTHENTICATION_REQUIRED";
  return { ...personalGatewayUnavailable(reauthentication ? "REAUTHENTICATION_REQUIRED" : "gateway_key_read_unavailable"),
    source: "gateway" };
}

export function getGatewayKeys(query: GatewayKeyListQuery = {}, signal?: AbortSignal): Promise<SourceEnvelope<GatewayKeyPageDTO>> {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined && value !== "") params.set(key, String(value));
  }
  const suffix = params.size > 0 ? `?${params}` : "";
  return personalGatewayGet(`/api/v2/gateway/keys${suffix}`, (value: PersonalGatewayKeyPageReadback) => ({
    items: value.items.map(decodePersonalGatewayKey), total: personalGatewayNumber(value.total),
    page: value.page, pageSize: value.pageSize, pages: value.pages
  }), (data) => data.items.length === 0, signal);
}

export function getGatewayGroups(signal?: AbortSignal): Promise<SourceEnvelope<GatewayGroupPageDTO>> {
  return personalGatewayGet("/api/v2/gateway/groups", (value: GatewayGroupPageDTO) => ({
    items: value.items.map(({ id, name, description, platform, rateMultiplier, subscriptionType, status }) => ({
      id, name, description, platform, rateMultiplier, subscriptionType, status
    })), total: value.total
  }), (data) => data.items.length === 0, signal);
}

export function getGatewayEndpoint(signal?: AbortSignal): Promise<SourceEnvelope<GatewayEndpointDTO>> {
  return sourceGet<GatewayEndpointDTO>("/api/v2/gateway/endpoint", signal);
}

export function getGatewayKey(keyId: string, signal?: AbortSignal): Promise<SourceEnvelope<GatewayKeySummaryDTO>> {
  return personalGatewayGet(`/api/v2/gateway/keys/${encodeURIComponent(keyId)}`, decodePersonalGatewayKey, () => false, signal);
}

export function createGatewayKey(input: CreateGatewayKeyRequest, csrfToken: string, idempotencyKey: string): Promise<SourceEnvelope<GatewayKeySummaryDTO>> {
  // The Console asks the Gateway owner through the BFF, so the Key is created by
  // the owner that owns Gateway Key mappings. This is a baked decision, not a
  // fallback path.
  return personalGatewayWrite(
    // The owner's create answer is the Key summary. The plaintext never crosses
    // this boundary: the customer takes the secret from the explicit reveal,
    // which is the surface that hands a secret back once.
    () => postJson<PersonalGatewayKeyReadback>("/api/v2/gateway/keys", personalGatewayCreateBody(input), csrfToken, idempotencyKey),
    decodePersonalGatewayKey
  );
}

export function updateGatewayKey(keyId: string, input: UpdateGatewayKeyRequest, csrfToken: string, idempotencyKey: string): Promise<SourceEnvelope<GatewayKeySummaryDTO>> {
  return personalGatewayWrite(
    () => patchJson<PersonalGatewayKeyReadback>(`/api/v2/gateway/keys/${encodeURIComponent(keyId)}`, personalGatewayUpdateBody(input), csrfToken, idempotencyKey),
    decodePersonalGatewayKey
  );
}

export function deleteGatewayKey(keyId: string, csrfToken: string, idempotencyKey: string): Promise<SourceEnvelope<OperationStatusDTO>> {
  return personalGatewayWrite(
    () => deleteJson<PersonalGatewayOperationReadback>(`/api/v2/gateway/keys/${encodeURIComponent(keyId)}`, csrfToken, idempotencyKey),
    decodePersonalGatewayKeyOperation
  );
}

export function getGatewayBalanceHistory(page = 1, pageSize = 20, signal?: AbortSignal): Promise<SourceEnvelope<GatewayBalanceHistoryPageDTO>> {
  const params = new URLSearchParams({ page: String(page), pageSize: String(pageSize) });
  return sourceGet<GatewayBalanceHistoryPageDTO>(`/api/v2/gateway/balance-history?${params}`, signal);
}

export function revealGatewayKey(keyId: string, csrfToken: string): Promise<SourceEnvelope<GatewayKeySecretDTO>> {
  // The BFF guards every write with the caller's own idempotency key. A reveal
  // asks the owner again for the secret, so a fresh key names this one reveal.
  return personalGatewayWrite(
    () => postJson<PersonalGatewayKeySecretReadback>(`/api/v2/gateway/keys/${encodeURIComponent(keyId)}/reveal`, {}, csrfToken, crypto.randomUUID()),
    decodePersonalGatewayKeySecret
  );
}

function decodePersonalGatewayUsagePage(value: PersonalGatewayKeyUsagePageReadback): GatewayKeyUsagePageDTO {
  return {
    items: value.items.map((item) => ({
      apiKeyId: item.apiKeyId,
      ...(item.apiKeyName ? { apiKeyName: item.apiKeyName } : {}),
      requestId: item.requestId, createdAt: item.createdAt, model: item.model,
      inboundEndpoint: item.inboundEndpoint, requestType: item.requestType,
      inputTokens: personalGatewayNumber(item.inputTokens), outputTokens: personalGatewayNumber(item.outputTokens),
      cacheCreationTokens: personalGatewayNumber(item.cacheCreationTokens), cacheReadTokens: personalGatewayNumber(item.cacheReadTokens),
      actualCostUsdMicros: personalGatewayMoney(item.actualCostUSDMicros),
      durationMs: item.durationMs === undefined ? null : personalGatewayNumber(item.durationMs),
      firstTokenMs: item.firstTokenMs === undefined ? null : personalGatewayNumber(item.firstTokenMs)
    })),
    total: personalGatewayNumber(value.total),
    page: value.page,
    pageSize: value.pageSize,
    pages: value.pages
  };
}

export function getGatewayUsage(page = 1, pageSize = 20, period: GatewayUsagePeriod = "month", keyId?: string, signal?: AbortSignal): Promise<SourceEnvelope<GatewayKeyUsagePageDTO>> {
  const params = new URLSearchParams({ page: String(page), pageSize: String(pageSize), period });
  if (keyId?.trim()) params.set("keyId", keyId.trim());
  return personalGatewayGet(`/api/v2/gateway/usage?${params}`, decodePersonalGatewayUsagePage, (data) => data.items.length === 0, signal);
}

export function getGatewayUsageSummary(period: GatewayUsagePeriod = "month", keyId?: string, signal?: AbortSignal): Promise<SourceEnvelope<GatewayUsageSummaryDTO>> {
  const params = new URLSearchParams({ period });
  if (keyId?.trim()) params.set("keyId", keyId.trim());
  return personalGatewayGet(`/api/v2/gateway/usage-summary?${params}`, decodeGatewayUsageSummaryReadback, () => false, signal);
}

export function getGatewayKeyUsage(keyId: string, page = 1, pageSize = 20, period: GatewayUsagePeriod = "month", signal?: AbortSignal): Promise<SourceEnvelope<GatewayKeyUsagePageDTO>> {
  const params = new URLSearchParams({ page: String(page), pageSize: String(pageSize), period });
  return personalGatewayGet(`/api/v2/gateway/keys/${encodeURIComponent(keyId)}/usage?${params}`, decodePersonalGatewayUsagePage, (data) => data.items.length === 0, signal);
}

export function getGatewayKeyUsageSummary(keyId: string, period: GatewayUsagePeriod = "month", signal?: AbortSignal): Promise<SourceEnvelope<GatewayUsageSummaryDTO>> {
  return personalGatewayGet(`/api/v2/gateway/keys/${encodeURIComponent(keyId)}/usage-summary?${new URLSearchParams({ period })}`,
    decodeGatewayUsageSummaryReadback, () => false, signal);
}

function decodeGatewayUsageCount(value: unknown, field: string): number {
  if (typeof value !== "string" || !nonnegativeInt64.test(value)) throw new Error(`invalid_gateway_usage_summary_${field}`);
  const decoded = Number(value);
  if (!Number.isSafeInteger(decoded)) throw new Error(`invalid_gateway_usage_summary_${field}`);
  return decoded;
}

export function decodeGatewayUsageSummaryReadback(value: unknown): GatewayAccountUsageSummaryDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_gateway_usage_summary");
  const readback = value as Record<string, unknown>;
  return {
    totalRequests: decodeGatewayUsageCount(readback.totalRequests, "requests"),
    totalInputTokens: decodeGatewayUsageCount(readback.totalInputTokens, "input_tokens"),
    totalOutputTokens: decodeGatewayUsageCount(readback.totalOutputTokens, "output_tokens"),
    totalTokens: decodeGatewayUsageCount(readback.totalTokens, "tokens"),
    totalActualCostUsdMicros: personalGatewayMoney(readback.totalActualCostUSDMicros)
  };
}

export function getGatewayAccountUsageSummary(period: GatewayUsagePeriod = "month", signal?: AbortSignal): Promise<SourceEnvelope<GatewayAccountUsageSummaryDTO>> {
  const path = `/api/v2/usage/summary?${new URLSearchParams({ period })}`;
  return getJson<unknown>(path, { signal }).then((value) => ({
    source: "gateway",
    status: "available" as const,
    available: true as const,
    fetchedAt: new Date().toISOString(),
    data: decodeGatewayUsageSummaryReadback(value)
  }));
}

// The personal financial history of a retired account has no owner that serves
// it any more. The read refuses before it reaches the network, so the customer
// page says the history is not served instead of showing an empty bill list
// that reads as "no bills".
function refuseHistoricalBilling(): never {
  throw new Error("historical_billing_not_served");
}

export function getBillingReceipts(_cursor = "", _limit = 20, _signal?: AbortSignal): Promise<SourceEnvelope<BillingReceiptPage>> {
  refuseHistoricalBilling();
}

/** Reads the owner's confirmed Workspace wallet movements for its fixed window. */
export function getWorkspaceSettlementTrend(_signal?: AbortSignal): Promise<SourceEnvelope<WorkspaceSettlementTrend>> {
  refuseHistoricalBilling();
}

export function getBillingReceipt(_receiptId: string, _signal?: AbortSignal): Promise<SourceEnvelope<BillingReceipt>> {
  refuseHistoricalBilling();
}

export function getAnnouncements(page = 1, pageSize = 20, signal?: AbortSignal): Promise<SourceEnvelope<AnnouncementPageDTO>> {
  return sourceGet<AnnouncementPageDTO>(`/api/v2/announcements?${new URLSearchParams({ page: String(page), pageSize: String(pageSize) })}`, signal);
}

export function markAnnouncementRead(announcementId: string, csrfToken: string, idempotencyKey: string): Promise<AnnouncementReadDTO> {
  return postJson<unknown>(`/api/v2/announcements/${encodeURIComponent(announcementId)}/read`, {}, csrfToken, idempotencyKey).then(decodeDto<AnnouncementReadDTO>);
}

// The Control Plane published a package-pricing catalog and a price preview
// until the R6 withdrawal. The Resource Catalog is the pricing owner now: it
// publishes the plan reads and quotes a purchase (`POST /api/v2/quotes`), and
// the cloud launch surface prices through it.

// The operator console reads reach the BFF, which authorizes the CloudIdentity
// session as a platform operator.
const OPERATOR_READ_ROUTE = "/api/v2/operator";

// Only activation has a Cloud BFF command owner. The other operator commands
// have no Cloud BFF route, so a Cloud session must never be sent to those
// state-changing Control Plane routes: they refuse by name instead.
function refuseOperatorWrite(): never {
  throw new Error("operator_write_unavailable");
}

export function operatorPurchaseEligibilityRoute(targetId: string): string {
  return `/api/v2/operator/accounts/${encodeURIComponent(targetId)}/workspace-purchase-eligibility`;
}

export function operatorServiceEntitlementRoute(targetId: string, serviceId: string): string {
  return `/api/v2/operator/accounts/${encodeURIComponent(targetId)}/service-entitlements/${encodeURIComponent(serviceId)}`;
}

export function operatorPlatformAdminRoute(targetId: string): string {
  return `/api/v2/operator/accounts/${encodeURIComponent(targetId)}/platform-admin`;
}

export function operatorLinkRelayEntitlementRoute(targetId: string): string {
  return `/api/v2/operator/accounts/${encodeURIComponent(targetId)}/link-relay-entitlement`;
}

export function operatorPackageEntitlementRoute(targetId: string): string {
  return `/api/v2/operator/accounts/${encodeURIComponent(targetId)}/package-entitlements`;
}

export function operatorAccountClassificationRoute(targetId: string): string {
  return `/api/v2/operator/accounts/${encodeURIComponent(targetId)}/classification`;
}

export function operatorBatchAccountClassificationRoute(): string {
  return "/api/v2/operator/accounts/classifications/batch";
}

export function operatorAccountEnrollRoute(targetId: string): string {
  return `/api/v2/operator/accounts/${encodeURIComponent(targetId)}/enroll`;
}

export function getOperatorAccounts(): Promise<SourceEnvelope<OperatorAccountsData>> {
  return sourceGet<OperatorAccountsData>(`${OPERATOR_READ_ROUTE}/accounts`);
}

export function getOperatorOverview(signal?: AbortSignal): Promise<SourceEnvelope<OperatorOverviewDTO>> {
  return sourceGet<OperatorOverviewDTO>(`${OPERATOR_READ_ROUTE}/overview`, signal);
}

export function getOperatorAccountsPage(
  page = 1,
  pageSize = 20,
  signal?: AbortSignal,
  search?: string,
  segment?: OperatorAccountSegmentFilter
): Promise<SourceEnvelope<OperatorAccountPageDTO>> {
  const params = new URLSearchParams({ page: String(page), pageSize: String(pageSize) });
  const trimmedSearch = search?.trim();
  if (trimmedSearch) params.set("search", trimmedSearch);
  if (segment) params.set("segment", segment);
  return sourceGet<OperatorAccountPageDTO>(`${OPERATOR_READ_ROUTE}/accounts?${params}`, signal);
}

export function getOperatorWorkspaces(page = 1, pageSize = 20, signal?: AbortSignal): Promise<SourceEnvelope<OperatorWorkspacePageDTO>> {
  const params = new URLSearchParams({ page: String(page), pageSize: String(pageSize) });
  return sourceGet<OperatorWorkspacePageDTO>(`${OPERATOR_READ_ROUTE}/workspaces?${params}`, signal);
}

export function getOperatorWorkspace(workspaceId: string, signal?: AbortSignal): Promise<SourceEnvelope<OperatorWorkspaceDTO>> {
  return sourceGet<OperatorWorkspaceDTO>(`${OPERATOR_READ_ROUTE}/workspaces/${encodeURIComponent(workspaceId)}`, signal);
}

// The billing reconciliation rows the retired Control Plane kept have no owner
// any more, so the read refuses instead of asking a route that no longer
// exists. The refusal is a decision, not a fallback to another path.
export function getOperatorReconciliation(): Promise<SourceEnvelope<OperatorReconciliationPageDTO>> {
  throw new Error("operator_reconciliation_not_served");
}

export function getOperatorHealth(signal?: AbortSignal): Promise<SourceEnvelope<OperatorHealthDTO>> {
  return sourceGet<OperatorHealthDTO>(`${OPERATOR_READ_ROUTE}/health`, signal);
}

export function getOperatorRuntimeObservations(signal?: AbortSignal): Promise<SourceEnvelope<OperatorRuntimeObservationsDTO>> {
  return sourceGet<OperatorRuntimeObservationsDTO>(`${OPERATOR_READ_ROUTE}/runtime-observations`, signal);
}

export function getOperatorAnnouncements(page = 1, pageSize = 20, signal?: AbortSignal): Promise<SourceEnvelope<OperatorAnnouncementPageDTO>> {
  const params = new URLSearchParams({ page: String(page), pageSize: String(pageSize) });
  return sourceGet<OperatorAnnouncementPageDTO>(`${OPERATOR_READ_ROUTE}/announcements?${params}`, signal);
}

// The owner's own receipt for one account-opening command.
//
// The owner accepts the command and answers with the operation it writes, the
// account the command is about, the eligibility it granted and its own poll
// cadence while the command is still open. A receipt that names no operation
// or no account is not an answer.
function decodeOperatorAccountCommand(value: unknown): OperatorProvisionAccountCommandDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_account_provision_receipt");
  const receipt = value as Record<string, unknown>;
  if (typeof receipt.operationId !== "string" || !receipt.operationId.trim()
    || typeof receipt.accountId !== "string" || !receipt.accountId.trim()
    || typeof receipt.status !== "string" || !receipt.status.trim()
    || typeof receipt.workspacePurchaseEnabled !== "boolean") {
    throw new Error("invalid_account_provision_receipt");
  }
  if (receipt.pollAfterSeconds !== undefined
    && (!Number.isInteger(receipt.pollAfterSeconds) || (receipt.pollAfterSeconds as number) < 1 || (receipt.pollAfterSeconds as number) > 300)) {
    throw new Error("invalid_account_provision_receipt");
  }
  return {
    operationId: receipt.operationId,
    accountId: receipt.accountId,
    status: receipt.status,
    workspacePurchaseEnabled: receipt.workspacePurchaseEnabled,
    ...(receipt.pollAfterSeconds !== undefined ? { pollAfterSeconds: receipt.pollAfterSeconds as number } : {})
  };
}

export function provisionOperatorAccount(input: ProvisionAccountRequest, csrfToken: string, idempotencyKey: string): Promise<OperatorProvisionAccountCommandDTO> {
  return postJson<unknown>("/api/v2/operator/accounts", input, csrfToken, idempotencyKey).then(decodeOperatorAccountCommand);
}

export function disableOperatorAccount(_accountId: string, _reason: string, _csrfToken: string, _idempotencyKey: string): Promise<OperatorAccountCommandDTO> {
  refuseOperatorWrite();
}

export function setOperatorWorkspacePurchaseEligibility(accountId: string, enabled: boolean, reason: string, csrfToken: string, idempotencyKey: string): Promise<OperatorWorkspacePurchaseEligibilityCommandDTO> {
  return postJson<unknown>(operatorPurchaseEligibilityRoute(accountId), { confirmationAccountId: accountId, enabled, reason }, csrfToken, idempotencyKey).then(decodeDto<OperatorWorkspacePurchaseEligibilityCommandDTO>);
}

export function setOperatorServiceEntitlement(accountId: string, serviceId: string, enabled: boolean, reason: string, csrfToken: string, idempotencyKey: string, role?: string): Promise<OperatorServiceEntitlementCommandDTO> {
  const payload: {
    confirmationAccountId: string;
    serviceId: string;
    enabled: boolean;
    reason: string;
    role?: string;
  } = { confirmationAccountId: accountId, serviceId, enabled, reason };
  if (role?.trim()) {
    payload.role = role.trim();
  }
  return postJson<unknown>(operatorServiceEntitlementRoute(accountId, serviceId), payload, csrfToken, idempotencyKey).then(decodeDto<OperatorServiceEntitlementCommandDTO>);
}

export function setOperatorPlatformAdmin(accountId: string, enabled: boolean, reason: string, csrfToken: string, idempotencyKey: string): Promise<OperatorPlatformAdminCommandDTO> {
  return postJson<unknown>(operatorPlatformAdminRoute(accountId), { confirmationAccountId: accountId, enabled, reason }, csrfToken, idempotencyKey).then(decodeDto<OperatorPlatformAdminCommandDTO>);
}

export function setOperatorLinkRelayEntitlement(accountId: string, enabled: boolean, reason: string, csrfToken: string, idempotencyKey: string): Promise<OperatorLinkRelayEntitlementCommandDTO> {
  return postJson<unknown>(operatorLinkRelayEntitlementRoute(accountId), { confirmationAccountId: accountId, enabled, reason }, csrfToken, idempotencyKey).then(decodeDto<OperatorLinkRelayEntitlementCommandDTO>);
}

export function seedActiveGatewayLinkRelayEntitlements(reason: string, csrfToken: string, idempotencyKey: string): Promise<OperatorSeedLinkRelayEntitlementsCommandDTO> {
  return postJson<unknown>("/api/v2/operator/link-relay/seed-active-users", { reason }, csrfToken, idempotencyKey).then(decodeDto<OperatorSeedLinkRelayEntitlementsCommandDTO>);
}

export function getOperatorSoftwarePackages(signal?: AbortSignal): Promise<SourceEnvelope<OperatorSoftwarePackageCatalogDTO>> {
  return sourceGet<OperatorSoftwarePackageCatalogDTO>("/api/v2/operator/software-packages", signal);
}

export function setOperatorPackageEntitlement(accountId: string, packageId: string, enabled: boolean, reason: string, csrfToken: string, idempotencyKey: string): Promise<OperatorPackageEntitlementCommandDTO> {
  return postJson<unknown>(operatorPackageEntitlementRoute(accountId), { confirmationAccountId: accountId, packageId, enabled, reason }, csrfToken, idempotencyKey).then(decodeDto<OperatorPackageEntitlementCommandDTO>);
}

export function setOperatorAccountClassification(
  accountId: string,
  input: Omit<SetAccountClassificationRequest, "confirmationAccountId">,
  csrfToken: string,
  idempotencyKey: string
): Promise<AccountClassificationCommandDTO> {
  return putJson<unknown>(
    operatorAccountClassificationRoute(accountId),
    { ...input, confirmationAccountId: accountId },
    csrfToken,
    idempotencyKey
  ).then(decodeDto<AccountClassificationCommandDTO>);
}

export function batchSetOperatorAccountClassifications(
  input: BatchSetAccountClassificationsRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<BatchAccountClassificationCommandDTO> {
  return postJson<unknown>(
    operatorBatchAccountClassificationRoute(),
    input,
    csrfToken,
    idempotencyKey
  ).then(decodeDto<BatchAccountClassificationCommandDTO>);
}

export function enrollOperatorGatewayAccount(
  accountId: string,
  input: Omit<EnrollGatewayAccountRequest, "confirmationAccountId">,
  csrfToken: string,
  idempotencyKey: string
): Promise<EnrollGatewayAccountCommandDTO> {
  return postJson<unknown>(
    operatorAccountEnrollRoute(accountId),
    { ...input, confirmationAccountId: accountId },
    csrfToken,
    idempotencyKey
  ).then(decodeDto<EnrollGatewayAccountCommandDTO>);
}

export function resolveBillingReview(_resourceType: string, _resourceId: string, _input: BillingReviewResolutionRequest, _csrfToken: string, _idempotencyKey: string): Promise<OperationStatusDTO> {
  refuseOperatorWrite();
}


// The workspace launch operation the recovery read served was the retired
// Control Plane's own row, so the read refuses instead of asking a route that
// no longer exists.
export function getWorkspaceLaunchRecovery(_operationId: string): Promise<WorkspaceLaunchRecoveryDTO> {
  throw new Error("workspace_launch_recovery_not_served");
}

export function recoverWorkspaceLaunch(_operationId: string, _input: WorkspaceLaunchRecoveryRequest, _csrfToken: string, _idempotencyKey: string): Promise<WorkspaceLaunchRecoveryDTO> {
  refuseOperatorWrite();
}

// The platform announcement commands follow the owner's own vocabulary.
//
// The announcement owner publishes one announcement per command: its row is
// published as soon as the command lands and it carries no draft state, so
// there is no separate publish step for an announcement it already published.
export function announcementWithdrawRoute(announcementId: string): string {
  return `/api/v2/admin/announcements/${encodeURIComponent(announcementId)}/withdraw`;
}

// Editing a published announcement has no owner command: the announcement
// owner publishes and withdraws, and it never rewrites a published row, so the
// write fails closed instead of naming a route the owner does not serve.
export function announcementUpdateRoute(): string {
  throw new Error("announcement_update_unavailable");
}

// Publishing an announcement the owner already holds has no owner command
// either: the owner's publish command is the one that creates the row, so the
// write fails closed rather than inventing a second publish path.
export function announcementPublishExistingRoute(): string {
  throw new Error("announcement_publish_unavailable");
}

export function createOperatorAnnouncement(input: AnnouncementDraftRequest, csrfToken: string, idempotencyKey: string): Promise<AnnouncementDTO> {
  return postJson<unknown>("/api/v2/admin/announcements", input, csrfToken, idempotencyKey).then(decodeDto<AnnouncementDTO>);
}

export function updateOperatorAnnouncement(_announcementId: string, input: AnnouncementDraftRequest, csrfToken: string, idempotencyKey: string): Promise<AnnouncementDTO> {
  return putJson<unknown>(announcementUpdateRoute(), input, csrfToken, idempotencyKey).then(decodeDto<AnnouncementDTO>);
}

export function publishOperatorAnnouncement(_announcementId: string, input: AnnouncementScheduleRequest, csrfToken: string, idempotencyKey: string): Promise<AnnouncementDTO> {
  return postJson<unknown>(announcementPublishExistingRoute(), input, csrfToken, idempotencyKey).then(decodeDto<AnnouncementDTO>);
}

export function withdrawOperatorAnnouncement(announcementId: string, csrfToken: string, idempotencyKey: string): Promise<AnnouncementDTO> {
  return postJson<unknown>(announcementWithdrawRoute(announcementId), {}, csrfToken, idempotencyKey).then(decodeDto<AnnouncementDTO>);
}

// The administrator's tenant reads and the tenant lifecycle commands.
//
// A personal customer owns exactly one Tenant, so suspending that Tenant is
// what suspends the customer account. The Tenant owner owns those facts, and
// it is the only owner that serves them.
export function adminTenantListRoute(): "/api/v2/admin/tenants" {
  return "/api/v2/admin/tenants";
}

export function adminTenantRoute(tenantId: string): string {
  return `/api/v2/admin/tenants/${encodeURIComponent(tenantId)}`;
}

const adminTenantStatuses = ["active", "suspended", "deleting", "deleted"];

// The owner's own Tenant projection is decoded strictly: a row the contract
// cannot describe is refused rather than shown as a half known tenant.
export function decodeAdminTenantPage(value: unknown): AdminTenantPageDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_admin_tenant_page");
  const page = value as { items?: unknown; nextCursor?: unknown };
  if (!Array.isArray(page.items)) throw new Error("invalid_admin_tenant_page");
  const items = page.items.map((item) => decodeAdminTenant(item));
  const nextCursor = typeof page.nextCursor === "string" && page.nextCursor.trim() ? page.nextCursor : undefined;
  return { items, ...(nextCursor ? { nextCursor } : {}) };
}

function decodeAdminTenant(value: unknown): AdminTenantDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_admin_tenant");
  const tenant = value as Record<string, unknown>;
  if (typeof tenant.id !== "string" || !tenant.id.trim()
    || typeof tenant.name !== "string"
    || typeof tenant.status !== "string" || !adminTenantStatuses.includes(tenant.status)
    || typeof tenant.assetCustodyStatus !== "string" || !tenant.assetCustodyStatus.trim()
    || typeof tenant.createdAt !== "string" || !tenant.createdAt.trim()
    || typeof tenant.updatedAt !== "string" || !tenant.updatedAt.trim()) {
    throw new Error("invalid_admin_tenant");
  }
  return {
    id: tenant.id,
    name: tenant.name,
    status: tenant.status as AdminTenantDTO["status"],
    assetCustodyStatus: tenant.assetCustodyStatus as AdminTenantDTO["assetCustodyStatus"],
    createdAt: tenant.createdAt,
    updatedAt: tenant.updatedAt
  };
}

/** Reads the platform administrator's tenant page from the Tenant owner. */
export function getAdminTenants(cursor = "", signal?: AbortSignal): Promise<SourceEnvelope<AdminTenantPageDTO>> {
  const tenantListPath = cursor.trim()
    ? `${adminTenantListRoute()}?cursor=${encodeURIComponent(cursor.trim())}`
    : adminTenantListRoute();
  return getJson<unknown>(tenantListPath, { signal }).then((value) => ({
    source: "tenant",
    status: "available" as const,
    available: true as const,
    fetchedAt: new Date().toISOString(),
    data: decodeAdminTenantPage(value)
  }));
}

/** Suspends one Tenant. The owner owns the write and the reason it records. */
export function suspendAdminTenant(tenantId: string, reason: string, csrfToken: string, idempotencyKey: string): Promise<TenantLifecycleOperationDTO> {
  return postJson<unknown>(`${adminTenantRoute(tenantId)}/suspend`, { reason }, csrfToken, idempotencyKey).then(decodeDto<TenantLifecycleOperationDTO>);
}

/** Re-enables one suspended Tenant. The owner owns the write and the reason it records. */
export function reenableAdminTenant(tenantId: string, reason: string, csrfToken: string, idempotencyKey: string): Promise<TenantLifecycleOperationDTO> {
  return postJson<unknown>(`${adminTenantRoute(tenantId)}/reenable`, { reason }, csrfToken, idempotencyKey).then(decodeDto<TenantLifecycleOperationDTO>);
}

// The administrator's balance change.
//
// The Gateway owner owns the money, and the balance it changes belongs to a
// Tenant. The operator account list carries no Tenant, so the Console reads
// the Tenant from the Tenant owner and addresses the owner's command with that
// Tenant's id. The command is the owner's own: the Console derives no amount,
// no balance and no status of its own.
//
// The retained Control Plane product owns an account-scoped command instead,
// and it is retired with that product, so a retained build fails closed rather
// than naming a route the Gateway owner does not serve.
export function adminWalletAdjustmentRoute(tenantId: string): string {
  const tenant = tenantId.trim();
  if (!tenant) throw new Error("wallet_adjustment_tenant_required");
  return `/api/v2/admin/tenants/${encodeURIComponent(tenant)}/wallet-adjustments`;
}

/** The owner's own record of the balance changes it made. */
// The operation kinds and statuses the published contract names. A value the
// contract cannot describe is refused instead of rendered as a plausible step.
// The vocabulary itself lives in its own module, and a contract that gains a
// value turns that module's drift guard red.
function decodeAdminOperation(value: unknown): AdminOperationDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_admin_operation");
  const operation = value as Record<string, unknown>;
  if (typeof operation.operationId !== "string" || !operation.operationId.trim()
    || typeof operation.owner !== "string" || !adminOperationOwners.includes(operation.owner as typeof adminOperationOwners[number])
    || typeof operation.kind !== "string" || !adminOperationKinds.includes(operation.kind as typeof adminOperationKinds[number])
    || typeof operation.resourceId !== "string"
    || typeof operation.status !== "string" || !adminOperationStatuses.includes(operation.status as typeof adminOperationStatuses[number])
    || typeof operation.stage !== "string" || !operation.stage.trim()
    || typeof operation.requestId !== "string"
    || typeof operation.createdAt !== "string" || !operation.createdAt.trim()
    || typeof operation.updatedAt !== "string" || !operation.updatedAt.trim()) {
    throw new Error("invalid_admin_operation");
  }
  if (operation.observationResult !== undefined
    && (typeof operation.observationResult !== "string"
      || !adminOperationObservations.includes(operation.observationResult as typeof adminOperationObservations[number]))) {
    throw new Error("invalid_admin_operation");
  }
  if (operation.errorCode !== undefined && typeof operation.errorCode !== "string") {
    throw new Error("invalid_admin_operation");
  }
  if (operation.pollAfterSeconds !== undefined
    && (!Number.isInteger(operation.pollAfterSeconds) || (operation.pollAfterSeconds as number) < 1 || (operation.pollAfterSeconds as number) > 300)) {
    throw new Error("invalid_admin_operation");
  }
  // The contract's own published Operation, checked value by value above.
  return value as unknown as AdminOperationDTO;
}

// The owner's own Operation for one administrator balance change. The owner
// names the Tenant it changed, so an Operation about another Tenant is refused
// instead of being shown as this command's answer.
function decodeAdminWalletAdjustmentOperation(value: unknown, tenantId: string): AdminWalletAdjustmentOperationDTO {
  const operation = decodeAdminOperation(value);
  if (operation.owner !== "gateway" || operation.kind !== "wallet_adjustment"
    || operation.resourceId !== tenantId) {
    throw new Error("invalid_admin_wallet_adjustment_operation");
  }
  return operation;
}

function decodeAdminWalletOperationPage(value: unknown): AdminWalletOperationPageDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_admin_wallet_operation_page");
  const page = value as { items?: unknown; nextCursor?: unknown };
  if (!Array.isArray(page.items)) throw new Error("invalid_admin_wallet_operation_page");
  const items = page.items.map((item) => {
    if (!item || typeof item !== "object" || Array.isArray(item)) throw new Error("invalid_admin_wallet_operation");
    const record = item as Record<string, unknown>;
    if (typeof record.id !== "string" || !record.id.trim()
      || typeof record.kind !== "string" || !record.kind.trim()
      || typeof record.amountUSDMicros !== "string" || !/^(?:0|[1-9][0-9]*)$/.test(record.amountUSDMicros)
      || typeof record.status !== "string" || !record.status.trim()
      || typeof record.createdAt !== "string" || !record.createdAt.trim()
      || typeof record.updatedAt !== "string" || !record.updatedAt.trim()) {
      throw new Error("invalid_admin_wallet_operation");
    }
    return record as unknown as AdminWalletOperationDTO;
  });
  const nextCursor = typeof page.nextCursor === "string" && page.nextCursor.trim() ? page.nextCursor : undefined;
  return { items, ...(nextCursor ? { nextCursor } : {}) };
}

/**
 * Orders one administrator balance change against one Tenant. The Gateway
 * owner answers with its own Operation, which names the Tenant it changed.
 */
export function createAdminWalletAdjustment(
  tenantId: string,
  input: AdminWalletAdjustmentRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<AdminWalletAdjustmentOperationDTO> {
  return postJson<unknown>(adminWalletAdjustmentRoute(tenantId), input, csrfToken, idempotencyKey)
    .then((value) => decodeAdminWalletAdjustmentOperation(value, tenantId.trim()));
}

/**
 * Reads the owner's own record of the balance changes it made. The owner's
 * wallet operation rows carry no Tenant column, so the Console reads the rows
 * for the Tenant it addressed and never shows a row it did not ask for.
 */
export function getAdminWalletAdjustments(
  tenantId: string,
  cursor = "",
  signal?: AbortSignal
): Promise<SourceEnvelope<AdminWalletOperationPageDTO>> {
  const tenant = tenantId.trim();
  const params = new URLSearchParams();
  if (tenant) params.set("tenantId", tenant);
  if (cursor.trim()) params.set("cursor", cursor.trim());
  const suffix = params.size > 0 ? `?${params}` : "";
  return getJson<unknown>(`/api/v2/admin/recharge-records${suffix}`, { signal }).then((value) => ({
    source: "gateway",
    status: "available" as const,
    available: true as const,
    fetchedAt: new Date().toISOString(),
    data: decodeAdminWalletOperationPage(value)
  }));
}

/**
 * Reads one owner Operation. The contract publishes this route for every owner
 * that writes operations, and the owner answers with its own row.
 */
export function getAdminOperation(owner: string, operationId: string, signal?: AbortSignal): Promise<AdminOperationDTO> {
  return getJson<unknown>(`/api/v2/operations/${encodeURIComponent(owner)}/${encodeURIComponent(operationId)}`, { signal })
    .then(decodeAdminOperation);
}

const receiptOutcomes = new Set(["confirmed", "rejected", "unknown"]);

function decodeAdminReceipt(value: unknown): AdminReceiptDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_admin_receipt");
  const item = value as Record<string, unknown>;
  if (typeof item.id !== "string" || !item.id.trim()
    || typeof item.kind !== "string" || !item.kind.trim()
    || typeof item.owner !== "string" || !item.owner.trim()
    || typeof item.outcome !== "string" || !receiptOutcomes.has(item.outcome)
    || typeof item.evidenceSummary !== "string"
    || typeof item.createdAt !== "string" || !item.createdAt.trim()) {
    throw new Error("invalid_admin_receipt");
  }
  return item as unknown as AdminReceiptDTO;
}

function decodeAdminReceiptPage(value: unknown): AdminReceiptPageDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("invalid_admin_receipt_page");
  const page = value as { items?: unknown; nextCursor?: unknown };
  if (!Array.isArray(page.items)) throw new Error("invalid_admin_receipt_page");
  const items = page.items.map(decodeAdminReceipt);
  const nextCursor = typeof page.nextCursor === "string" && page.nextCursor.trim() ? page.nextCursor : undefined;
  return { items, ...(nextCursor ? { nextCursor } : {}) };
}

export function getAdminReceipts(
  options: { cursor?: string; limit?: number; artifactDigest?: string; signal?: AbortSignal } = {}
): Promise<AdminReceiptPageDTO> {
  const params = new URLSearchParams();
  if (options.limit !== undefined) params.set("limit", String(options.limit));
  if (options.cursor?.trim()) params.set("cursor", options.cursor.trim());
  if (options.artifactDigest?.trim()) params.set("artifactDigest", options.artifactDigest.trim());
  const suffix = params.size > 0 ? `?${params}` : "";
  return getJson<unknown>(`/api/v2/admin/receipts${suffix}`, { signal: options.signal }).then(decodeAdminReceiptPage);
}

export function getAdminReceipt(receiptId: string, signal?: AbortSignal): Promise<AdminReceiptDTO> {
  return getJson<unknown>(`/api/v2/admin/receipts/${encodeURIComponent(receiptId.trim())}`, { signal })
    .then(decodeAdminReceipt);
}
