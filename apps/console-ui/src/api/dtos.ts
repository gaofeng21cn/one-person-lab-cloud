import type { components, paths } from "./openapi.generated.ts";

// Canonical OpenAPI v2 contract types generated from docs/spec/target/03_api_contract_complete.yaml.
// Legacy /api/* DTOs below remain separate while the v2 wire surface consumes these generated schemas.
export type OpenAPIPaths = paths;
export type OpenAPISchemas = components["schemas"];
export type OpenAPILoginContext = OpenAPISchemas["LoginContext"];
export type OpenAPILoginRequest = OpenAPISchemas["LoginRequest"];
export type OpenAPISession = OpenAPISchemas["Session"];
export type OpenAPIPasskeyCredential = OpenAPISchemas["PasskeyCredential"];
export type OpenAPIPasskeyListResponse = OpenAPISchemas["PasskeyListResponse"];
export type OpenAPIPasskeyOptionsResponse = OpenAPISchemas["PasskeyOptionsResponse"];
export type OpenAPINotificationEmailState = OpenAPISchemas["NotificationEmailState"];
export type OpenAPIError = OpenAPISchemas["Error"];
export type OpenAPIOperation = OpenAPISchemas["Operation"];
export type OpenAPISubscription = OpenAPISchemas["Subscription"];
export type OpenAPIWalletOperation = OpenAPISchemas["WalletOperation"];
export type OpenAPIWorkspaceTransactionTrend = OpenAPISchemas["WorkspaceTransactionTrend"];
export type OpenAPITenantTransactionTrend = OpenAPISchemas["TenantTransactionTrend"];
export type OpenAPIWorkspaceTransactionTrendDay = OpenAPISchemas["WorkspaceTransactionTrendDay"];
export type OpenAPICapabilityVersion = OpenAPISchemas["CapabilityVersion"];
export type OpenAPIComputePlan = OpenAPISchemas["ComputePlan"];
export type OpenAPIStoragePlan = OpenAPISchemas["StoragePlan"];
export type OpenAPIQuote = OpenAPISchemas["Quote"];
export type OpenAPIPlanChange = OpenAPISchemas["PlanChange"];
export type OpenAPIPlanChangePage = OpenAPISchemas["PlanChangePage"];
export type OpenAPIPlanChangeCalculation = OpenAPISchemas["PlanChangeCalculation"];
export type OpenAPICancelPlanChangeRequest = OpenAPISchemas["CancelPlanChangeRequest"];
export type OpenAPIStopWorkspaceRequest = OpenAPISchemas["StopWorkspaceRequest"];
export type OpenAPIArchiveWorkspaceRequest = OpenAPISchemas["ArchiveWorkspaceRequest"];
export type OpenAPIWorkspaceArchiveDownloadLink = OpenAPISchemas["WorkspaceArchiveDownloadLink"];
export type WorkspaceBillingMode = "prepaid_monthly" | "local_no_charge" | "serverless_ceiling";

export type SourceStatus = "available" | "empty" | "unavailable";
export type SourceValueStatus = Exclude<SourceStatus, "unavailable">;

export interface AvailableSource<T> {
  source: string;
  status: SourceValueStatus;
  available: true;
  fetchedAt: string;
  sourceUpdatedAt?: string;
  data: T;
}

export interface UnavailableSource {
  source: string;
  status: "unavailable";
  available: false;
  fetchedAt: string;
  sourceUpdatedAt?: string;
  reasonCode: string;
}

export type SourceEnvelope<T> = AvailableSource<T> | UnavailableSource;

export interface MoneyDTO {
  currency: "USD";
  usdMicros: string;
}

export interface OperationStatusDTO {
  operationId: string;
  status: string;
  phase?: string;
  errorCode?: string;
  createdAt?: string;
  updatedAt?: string;
}

export interface AuthIdentity {
  id: string;
  consoleUserId?: string;
  accountId: string;
  role: string;
  email: string;
  status: "active" | "disabled";
  name?: string;
  sub2apiUserId?: string;
}

export interface AuthSession {
  user: AuthIdentity;
  isOperator: boolean;
  csrfToken: string;
  expiresAt?: string;
}

export interface AuthMeData {
  consoleUserId: string;
  accountId: string;
  role: string;
  sub2apiUserId: string;
  email: string;
  status: "active" | "disabled";
}

export type SessionDTO = AuthSession;
export type CurrentAccountDTO = AuthMeData;

export interface LoginRequest {
  email: string;
  password: string;
  rememberMe?: boolean;
}

export interface Workspace {
  id: string;
  // The Control Plane projection names the account and user that own the
  // Workspace. The Workspace owner derives them from the authenticated caller
  // instead of storing them on the resource, so the Console renders whichever
  // facts the providing owner returns and leaves these two absent otherwise.
  ownerAccountId?: string;
  ownerUserId?: string;
  state: string;
  createdAt: string;
  updatedAt: string;
  name?: string;
  url?: string;
  // The Workspace owner's own delivery facts. Its resource carries no plan and
  // no owner-account pair, so a Console reading that owner renders these
  // instead of the Control Plane plan columns.
  deliveryModel?: string;
  resourceReadiness?: string;
  applicationAvailability?: string;
  applicationBinding?: string;
  currentApplication?: WorkspaceCurrentApplicationDTO;
  applicationInstallation?: WorkspaceApplicationInstallationDTO;
  storageId?: string;
  currentComputeAllocationId?: string;
  currentAttachmentId?: string;
  runtimeId?: string;
  packageId?: "basic" | "pro";
  storageGb?: number;
  autoRenew?: boolean;
  priceVersion?: string;
  currency?: "USD";
  totalUsdMicros?: number;
  periodStart?: string;
  paidThrough?: string;
  nextRenewalAt?: string;
  renewalStatus?: string;
  billingMode?: WorkspaceBillingMode;
  tierCode?: string;
  fabricTargetId?: string;
  region?: string;
  stoppedAt?: string;
  hotRetentionUntil?: string;
  archivedAt?: string;
  coldRetentionUntil?: string;
  archiveSizeBytes?: string;
  archiveSha256?: string;
  dailyUSDMicros?: string;
  currentPeriodDays?: number;
}

export interface WorkspaceDTO extends Workspace {
  computePlanId?: string;
  storagePlanId?: string;
  workspaceApiKeyId?: string;
}

export interface WorkspaceListData {
  items: WorkspaceDTO[];
  total: number;
  page: number;
  pageSize: number;
}

export type PlanId = "basic" | "pro";

// W16 customer Agent launch consumes the typed v2 owner APIs. These DTOs are
// intentionally separate from the retained resource_only launch DTOs below.
export interface AgentModelRequirementDTO {
  slot: string;
  required: boolean;
  capability: string;
  allowedModelIds: string[];
}

export interface CapabilityVersionDTO {
  id: string;
  versionLabel: string;
  artifactDigest: string;
  status: "ready" | "deprecated" | "deleting" | "deleted";
  modelRequirements: AgentModelRequirementDTO[];
  provenance: "build" | "legacy_application";
}

export interface CapabilityVersionPageDTO {
  items: CapabilityVersionDTO[];
  nextCursor?: string;
}

export interface WorkspacePlanOfferDTO {
  storagePlanId: string;
  storageName: string;
  storageCapacityGiB: number;
  pricePolicyVersionId: string;
  monthlyUSDMicros: string;
  dailyUSDMicros?: string;
  allowedPeriodDays?: number[];
  tierCode?: string;
  fabricTargetId?: string;
  region?: string;
  hotRetentionHours?: number;
  coldRetentionDays?: number;
}

export interface ComputePlanDTO {
  id: string;
  name: string;
  vcpus: number;
  memoryMiB: number;
  workspaceOffers?: WorkspacePlanOfferDTO[];
  availability: "available" | "unavailable" | "retired";
  billingMode: WorkspaceBillingMode;
  monthlyPriceUSDMicros?: string;
  pricePolicyVersionId?: string;
  tierCode?: string;
  gpuType?: string;
  gpuCount?: number;
  gpuVramGiB?: number;
  fabricTargetId?: string;
  region?: string;
}

export interface ComputePlanPageDTO { items: ComputePlanDTO[]; nextCursor?: string; }

export interface StoragePlanDTO {
  id: string;
  name: string;
  capacityGiB: number;
  availability: "available" | "unavailable" | "retired";
  billingMode: WorkspaceBillingMode;
  monthlyPriceUSDMicros?: string;
  pricePolicyVersionId?: string;
  fabricTargetId?: string;
  region?: string;
}

export interface StoragePlanPageDTO { items: StoragePlanDTO[]; nextCursor?: string; }

export interface LaunchModelDTO {
  id: string;
  name: string;
  capabilities: string[];
  available: boolean;
  fetchedAt: string;
}

export interface LaunchModelPageDTO { items: LaunchModelDTO[]; nextCursor?: string; }

export type WorkspaceApplicationKindDTO = "opl_app" | "agent";

// Explicit, immutable application source. A deploy order names exactly one:
// the default OPL App (an approved Runtime Release) or a built Agent (a
// CapabilityVersion). The two id forms are mutually exclusive; kind is the
// discriminator and neither is implicit.
export interface WorkspaceApplicationSelectionDTO {
  kind: WorkspaceApplicationKindDTO;
  runtimeVersionId?: string;
  capabilityVersionId?: string;
}

export interface RuntimeVersionDTO {
  id: string;
  name: string;
  versionLabel: string;
  artifactDigest: string;
  status: "approved" | "deprecated" | "revoked" | "unspecified";
  defaultForNewBuilds: boolean;
}

export interface RuntimeVersionPageDTO {
  items: RuntimeVersionDTO[];
  nextCursor?: string;
}

export interface WorkspaceQuoteRequestDTO {
  purpose: "deploy";
  applicationSelection: WorkspaceApplicationSelectionDTO;
  computePlanId: string;
  storagePlanId: string;
  modelSelections: Array<{ slot: string; modelId: string }>;
  periodMonths: 1;
  periodDays?: number;
}

export interface WorkspaceQuoteDTO {
  id: string;
  purpose: "deploy";
  runtimeVersionId?: string;
  capabilityVersionId?: string;
  computePlanId: string;
  storagePlanId: string;
  modelSelections: Array<{ slot: string; modelId: string }>;
  periodMonths: number;
  periodDays?: number;
  dailyUSDMicros?: string;
  hotRetentionHours?: number;
  coldRetentionDays?: number;
  periodStart: string;
  periodEnd: string;
  pricePolicyVersionId: string;
  refundPolicyVersionId: string;
  retentionPolicyVersionId: string;
  refundTerms: string;
  retentionTerms: string;
  expectedInterruption: string;
  lineItems: Array<{ kind: string; description: string; quantity: number; amountUSDMicros: string }>;
  totalUSDMicros: string;
  status: "offered" | "accepted" | "expired";
  expiresAt: string;
  createdAt: string;
  runtimeReadbackRequirement: "required" | "not_applicable";
}

export interface WorkspaceServerlessQuoteRequestDTO {
  purpose: "start" | "restore";
  workspaceId: string;
  computePlanId: string;
  storagePlanId: string;
  modelSelections: Array<{ slot: string; modelId: string }>;
  periodMonths: 1;
  periodDays?: number;
}

export interface WorkspaceServerlessQuoteDTO extends Omit<WorkspaceQuoteDTO, "purpose"> {
  purpose: "start" | "restore";
  workspaceId?: string;
}

export interface WorkspaceArchiveDownloadLinkDTO {
  workspaceId: string;
  downloadUrl: string;
  expiresAt: string;
  archiveSha256: string;
  archiveSizeBytes: string;
}

export interface WorkspaceOwnerOperationDTO {
  operationId: string;
  owner: string;
  kind: string;
  resourceId: string;
  status: "accepted" | "running" | "awaiting_confirmation" | "succeeded" | "failed" | "needs_attention" | "cancelled";
  stage: string;
  observationResult?: "confirmed" | "rejected" | "unknown";
  errorCode?: string;
  requestId: string;
  createdAt: string;
  updatedAt: string;
  pollAfterSeconds?: number;
  serverlessCapacityPreflight?: {
    stage: "resource_preflight";
    observedAt: string;
    fabricTargetId: string;
    region: string;
    zones: Array<{ zone: string; available: boolean }>;
    networkIsolationReady: boolean;
    sourceSha?: string;
  };
  serverlessStopSettlement?: {
    periodStart: string;
    stoppedAt: string;
    periodDays: number;
    usedDays: number;
    unusedDays: number;
    ceilingUsdMicros: string;
    stopRefundUsdMicros: string;
    walletRefundOperationId?: string;
    receiptId?: string;
  };
}

export interface WorkspaceOwnerPageDTO { items: WorkspaceOwnerDTO[]; nextCursor?: string; }

// The canonical WorkspaceDeletion response the BFF serves for
// GET /api/v2/workspaces/{workspaceId}/deletion. Each field is the Workspace
// owner's own accepted deletion and refund fact; it carries no stage, page state,
// retry schedule or readback time, so Console never invents them.
export interface WorkspaceOwnerDeletionDTO {
  workspaceId: string;
  operationId: string;
  resourceDeletionStatus: "pending" | "confirmed" | "rejected" | "unknown";
  dataDeletionStatus: "pending" | "confirmed" | "rejected" | "unknown";
  refundOperationId?: string;
  refundStatus: "not_applicable" | "requested" | "confirmed" | "rejected" | "unknown";
  updatedAt: string;
}

// The Workspace owner's model configuration: `version` is the persisted intent
// version, `appliedVersion` only advances after the runtime confirmed a real
// reload, and the status is the owner's own derivation of the two. Both version
// fields are the contract's NonnegativeInt64 decimal strings.
export interface WorkspaceModelSelectionDTO {
  slot: string;
  modelId: string;
}

export interface WorkspaceModelConfigurationDTO {
  workspaceId: string;
  version: string;
  appliedVersion?: string;
  selections: WorkspaceModelSelectionDTO[];
  status: "pending" | "applied" | "failed" | "needs_attention";
  operationId?: string;
  updatedAt: string;
}

export interface WorkspaceModelUpdateRequest {
  expectedVersion: string;
  selections: WorkspaceModelSelectionDTO[];
}

export interface WorkspaceOwnerDTO {
  id: string;
  name: string;
  capabilityVersionId?: string;
  computePlanId: string;
  storagePlanId: string;
  deliveryModel: "legacy_resource_only" | "imported_application" | "agent_saas";
  status: string;
  resourceReadiness: string;
  applicationAvailability: string;
  currentPeriodEnd?: string;
  accessUrl?: string;
  createdAt: string;
  updatedAt: string;
  version: string;
  billingMode?: WorkspaceBillingMode;
  tierCode?: string;
  fabricTargetId?: string;
  region?: string;
  stoppedAt?: string;
  hotRetentionUntil?: string;
  archivedAt?: string;
  coldRetentionUntil?: string;
  archiveSizeBytes?: string;
  archiveSha256?: string;
  dailyUSDMicros?: string;
  currentPeriodDays?: number;
}

export interface WorkspaceOwnerAccessDTO {
  workspaceId: string;
  deploymentId: string;
  url: string;
  authenticationMode: "application_login" | "cloud_private" | "anonymous";
  expiresAt?: string;
  applicationCredentialsAvailable?: boolean;
}

export interface GatewayWalletReadbackDTO {
  source: "gateway";
  status: "available";
  balanceUSDMicros: string;
  currency: "USD";
  fetchedAt: string;
}

// WorkspaceProvisioningMode is the Control Plane's provisioning shape for one
// Launch. Console always opens resources only: compute, storage and attachment
// are delivered without installing an application. The retained full mode
// belongs to the operator qualification tools, not to this customer request.
export type WorkspaceProvisioningMode = "full" | "resource_only";

export interface WorkspaceLaunchRequest {
  name: string;
  packageId: PlanId;
  autoRenew: boolean;
  provisioningMode: WorkspaceProvisioningMode;
}

export interface WorkspaceLaunchResponse {
  operationId: string;
  status: string;
  phase: string;
  accountId: string;
  workspaceId?: string;
  name: string;
  packageId: PlanId;
  sizeGb: number;
  autoRenew: boolean;
  priceVersion: string;
  currency: "USD";
  totalChargeUsdMicros: number;
  computeAllocationId?: string;
  storageId?: string;
  attachmentId?: string;
  runtimeServiceName?: string;
  url?: string;
  receiptId?: string;
  errorCode?: string;
  failureStage?: string;
  blockReason?: string;
  checks?: RuntimeCheck[];
  createdAt?: string;
  updatedAt?: string;
  closeout?: WorkspaceLaunchCloseoutDTO;
  applicationInstallation?: WorkspaceApplicationInstallationDTO;
}

export interface WorkspaceLaunchCloseoutDTO {
  status: "confirming" | "closing" | "refunding" | "recording" | "closed" | "fulfilled";
  refundedUsdMicros: number;
  receiptId?: string;
  pendingConfirmation?: boolean;
}

export interface WorkspaceDeleteResponse {
  workspaceId: string;
  status: string;
  operationId?: string;
}

// Platform deletion stage vocabulary. Control Plane projects its durable
// operation phase onto these stages; Console never interprets the phase itself.
export type WorkspaceDeletionStage =
  | "runtime_absent"
  | "attachment_absent"
  | "storage_absent"
  | "compute_absent"
  | "workspace_absent"
  | "receipt_recorded";

export type WorkspaceDeletionPageState = "waiting" | "retrying" | "blocked" | "completed";

export interface WorkspaceDeletionDTO {
  /** Next read interval published by the current Operation owner. */
  pollAfterSeconds?: number;
  workspaceId: string;
  operationId: string;
  status: "pending" | "manual_review" | "deleted";
  /** Platform deletion stage reached by this operation. */
  stage?: WorkspaceDeletionStage;
  /** Durable operation phase, retained for the technical panel only. */
  phase: string;
  /** Customer-visible progress state. */
  pageState?: WorkspaceDeletionPageState;
  /** Stable block reason when the operation stopped. */
  reasonCode?: string;
  /** Most recent observation recorded by the persisted stage evidence. */
  lastReadbackAt?: string;
  /** When the worker's next scheduled readback is due. */
  nextRetryAt?: string;
  receiptId?: string;
  /** Resource deletion and the platform refund are reported separately. */
  refundStatus?: "blocked" | "pending" | "manual_review" | "succeeded" | "not_due";
  refundReasonCode?: string;
  refundOperationId?: string;
  refundReceiptId?: string;
  refundUsdMicros?: number;
  originalChargeUsdMicros?: number;
  refundPolicyVersion?: string;
}

export type WorkspaceDeleteCommandResult =
  | { available: true; data: WorkspaceDeleteResponse }
  | { available: false; reasonCode: "workspace_delete_unavailable" };

export interface WorkspaceLaunchOperationDTO extends WorkspaceLaunchResponse {
  workspaceApiKeyId?: string;
  workspaceKeyStatus?: string;
  workspaceKeyFingerprint?: string;
}

export type WorkspaceLaunchListResponse = WorkspaceLaunchResponse[];

export interface WorkspaceRenewalRequest {
  autoRenew: boolean;
}

export interface WorkspaceRenewalResponse {
  autoRenew: boolean;
  effectiveAfter: string;
  nextRenewalAt: string;
  paidThrough: string;
  renewalStatus: string;
}

export interface WorkspaceRenewalReadDTO extends WorkspaceRenewalResponse {
  recovery: {
    state: "not_required" | "recoverable" | "pending" | "unavailable" | "reclaimed";
    reason: string;
  };
}

export type WorkspaceAutoRenewRequest = WorkspaceRenewalRequest;
export type WorkspaceAutoRenewCommandDTO = WorkspaceRenewalResponse;

export interface RuntimeCheck {
  name: string;
  ok: boolean;
}

export interface RuntimeAccessSummary {
  username?: string;
  credentialStatus?: string;
  credentialVersion?: string;
}

export interface WorkspaceRuntimeDTO {
  workspaceId: string;
  status: "running" | "unready" | "not_found" | "destroyed";
  ready: boolean;
  checks: RuntimeCheck[];
  runtimeId?: string;
  url?: string;
  serviceName?: string;
  access?: RuntimeAccessSummary;
  currentApplication?: WorkspaceCurrentApplicationDTO;
}

export interface WorkspaceCurrentApplicationDTO {
  operationId: string;
  applicationId: string;
  revision: string;
  status: "absent" | "pending" | "ready" | "failed" | "suspended";
  entryUrl?: string;
  capabilities: { credentials: boolean; gateway: boolean };
}

export interface WorkspaceApplicationInstallationDTO {
  operationId: string;
  applicationId: string;
  revision: string;
  status: "pending" | "running" | "manual_review";
  canRetry?: boolean;
}

export interface WorkspaceGatewayBudgetDTO {
  workspaceId: string;
  keyId: string;
  status: "active" | "disabled" | "quota_exhausted" | "expired";
  quotaUsdMicros: string;
  quotaUsedUsdMicros: string;
  rateLimit5hUsdMicros: string;
  rateLimit1dUsdMicros: string;
  rateLimit7dUsdMicros: string;
  usage5hUsdMicros: string;
  usage1dUsdMicros: string;
  usage7dUsdMicros: string;
  enabled: boolean;
  updatedAt: string | null;
}

export interface WorkspaceGatewayBudgetUpdateRequest {
  quotaUsdMicros?: number;
  rateLimit5hUsdMicros?: number;
  rateLimit1dUsdMicros?: number;
  rateLimit7dUsdMicros?: number;
  enabled?: boolean;
  resetQuota?: boolean;
  resetRateLimitUsage?: boolean;
}

export interface RuntimeCredentialAccess {
  account: string;
  username: string;
  password: string;
  credentialStatus: string;
  credentialVersion: string;
}

export type WorkspaceCredentialAccess = RuntimeCredentialAccess;

export interface RuntimeCredentialResponse {
  workspaceId: string;
  access: RuntimeCredentialAccess;
  receiptId?: string;
}

export type WorkspaceRuntimeCredentialDTO = RuntimeCredentialResponse;

export interface WorkspaceFileEntryDTO {
  name: string;
  relativePath: string;
  kind: "file" | "directory";
  sizeBytes?: number;
  updatedAt: string;
}

export interface WorkspaceFilePageDTO {
  path: string;
  items: WorkspaceFileEntryDTO[];
  nextCursor: string | null;
  sourceUpdatedAt?: string;
}

export interface WorkspaceFilesystemUsageDTO {
  totalBytes: number;
  usedBytes: number;
  availableBytes: number;
  measuredAt: string;
}

export interface GatewayWallet {
  // The Gateway owner readback that now serves this projection carries no user
  // identifier; the projection is already scoped to the caller's own session.
  userId?: string;
  currency: "USD";
  usdMicros: string;
  status: string;
}

export type GatewayWalletDTO = GatewayWallet;

export interface CreateGatewayKeyRequest {
  name: string;
  groupId: string;
  ipWhitelist?: string[];
  ipBlacklist?: string[];
  quotaUsdMicros: number;
  expiresInDays?: number;
  rateLimit5hUsdMicros?: number;
  rateLimit1dUsdMicros?: number;
  rateLimit7dUsdMicros?: number;
}

export interface UpdateGatewayKeyRequest {
  name?: string;
  groupId?: string;
  ipWhitelist?: string[];
  ipBlacklist?: string[];
  quotaUsdMicros?: number;
  expiresAt?: string;
  rateLimit5hUsdMicros?: number;
  rateLimit1dUsdMicros?: number;
  rateLimit7dUsdMicros?: number;
  resetQuota?: boolean;
  resetRateLimitUsage?: boolean;
  enabled?: boolean;
}

export interface GatewayEndpointDTO {
  baseUrl: string;
}

export interface GatewayGroupDTO {
  id: string;
  name: string;
  description: string;
  platform: string;
  rateMultiplier: number;
  subscriptionType: string;
  status: string;
}

export interface GatewayGroupPageDTO {
  items: GatewayGroupDTO[];
  total: number;
}

export interface GatewayKeyListQuery {
  page?: number;
  pageSize?: number;
  search?: string;
  status?: "active" | "disabled" | "quota_exhausted" | "expired" | "";
  groupId?: string;
  sortBy?: "name" | "id" | "currentConcurrency" | "expiresAt" | "status" | "lastUsedAt" | "createdAt";
  sortOrder?: "asc" | "desc";
}

export interface GatewayKey {
  id: string;
  name: string;
  groupId: string | null;
  status: "active" | "disabled" | "quota_exhausted" | "expired";
  ipWhitelist: string[];
  ipBlacklist: string[];
  quotaUsdMicros: string | number;
  quotaUsedUsdMicros: string | number;
  todayActualCostUsdMicros?: string | number | null;
  totalActualCostUsdMicros?: string | number | null;
  rateLimit5hUsdMicros: string | number;
  rateLimit1dUsdMicros: string | number;
  rateLimit7dUsdMicros: string | number;
  usage5hUsdMicros: string | number;
  usage1dUsdMicros: string | number;
  usage7dUsdMicros: string | number;
  currentConcurrency: number;
  lastUsedAt: string | null;
  lastUsedIp: string | null;
  expiresAt: string | null;
  createdAt: string | null;
  updatedAt: string | null;
}

export interface GatewayKeySummaryDTO extends GatewayKey {
  kind: "general" | "workspace";
  manageable: boolean;
  deletable: boolean;
}

export interface GatewayKeyPageDTO {
  items: GatewayKeySummaryDTO[];
  total: number;
  page: number;
  pageSize: number;
  pages: number;
}

export interface GatewayKeysData {
  items: GatewayKey[];
  total: number;
}

export interface GatewayKeySecretDTO {
  id: string;
  name: string;
  // A revealed Key carries the owner's own status. The personal Gateway surface
  // publishes the same statuses the Key list publishes, so a revealed Key that
  // has exhausted its quota is not reported as an active one.
  status: "active" | "disabled" | "quota_exhausted" | "expired";
  value: string;
}

export interface GatewayUsageItem {
  apiKeyId: string;
  apiKeyName?: string;
  requestId: string;
  createdAt: string;
  model: string;
  inboundEndpoint: string;
  requestType: string;
  inputTokens: number;
  outputTokens: number;
  cacheCreationTokens: number;
  cacheReadTokens: number;
  actualCostUsdMicros: string | number;
  durationMs: number | null;
  firstTokenMs: number | null;
}

export type GatewayUsagePeriod = "today" | "week" | "month" | "all" | (string & {});

export interface GatewayKeyUsagePageDTO {
  items: GatewayUsageItem[];
  total: number;
  page: number;
  pageSize: number;
  pages: number;
}

export interface GatewayUsageSummaryDTO {
  totalRequests: number;
  totalInputTokens: number;
  totalOutputTokens: number;
  totalTokens: number;
  totalActualCostUsdMicros: string | number;
}

export type GatewayAccountUsageSummaryDTO = GatewayUsageSummaryDTO;

export interface BalanceHistoryEntry {
  type: string;
  valueUsdMicros: string;
  status: string;
  usedAt: string | null;
  createdAt: string;
}

export interface GatewayBalanceHistoryPageDTO {
  items: BalanceHistoryEntry[];
  total: number;
  page: number;
  pageSize: number;
  pages: number;
}

export interface BillingReceipt {
  receiptId: string;
  operationId?: string;
  relatedOperationId?: string;
  kind?: "business_refund";
  type: string;
  status: string;
  workspaceId: string;
  createdAt: string;
  resourceType: string;
  resourceId: string;
  priceVersion: string;
  currency: "USD";
  periodStart: string;
  paidThrough: string;
  chargeUsdMicros?: string | number;
  totalUsdMicros?: string | number;
  refundUsdMicros?: string | number;
  chargeReference?: string;
  components?: {
    compute: { resourceType: "compute"; resourceId: string; chargeUsdMicros: string | number };
    storage: { resourceType: "storage"; resourceId: string; sizeGb: number; chargeUsdMicros: string | number };
  };
  fulfillment?: {
    computeAllocationId: string;
    storageId: string;
    attachmentId?: string;
    workspaceApiKeyId?: string;
    runtimeId?: string;
  };
}

export interface BillingReceiptPage {
  receipts: BillingReceipt[];
  nextCursor: string;
  hasMore: boolean;
}

/**
 * Control Plane projection of confirmed Workspace wallet movement. The owner
 * dates each movement by the wallet record that applied the money and buckets it
 * in `timezone`; Console renders the returned days without re-bucketing.
 */
export interface WorkspaceSettlementTrendDay {
  date: string;
  chargedUsdMicros: string | number;
  refundedUsdMicros: string | number;
  netUsdMicros: string | number;
  chargeCount: number;
  refundCount: number;
}

export interface WorkspaceSettlementTrend {
  timezone: string;
  asOf: string;
  windowStart: string;
  windowEnd: string;
  days: WorkspaceSettlementTrendDay[];
  chargedUsdMicros: string | number;
  refundedUsdMicros: string | number;
  netUsdMicros: string | number;
  settledCount: number;
  inFlightCount: number;
  unconfirmedCount: number;
  unattributedCount: number;
  outOfWindowCount: number;
  complete: boolean;
}

export interface WorkspaceBillingReceiptDTO {
  receiptId: string;
  type: "billing.workspace_purchased.v1" | "billing.workspace_renewed.v1" |
    "billing.workspace_expired.v1" | "billing.workspace_refunded.v1";
  status: string;
  workspaceId: string;
  createdAt: string;
  priceVersion: string;
  currency: "USD";
  periodStart: string;
  paidThrough: string;
  totalUsdMicros: number;
  chargeReference?: string;
  components: {
    compute: { resourceType: "compute"; resourceId: string; chargeUsdMicros: number };
    storage: { resourceType: "storage"; resourceId: string; sizeGb: number; chargeUsdMicros: number };
  };
  fulfillment?: {
    computeAllocationId: string;
    storageId: string;
    attachmentId?: string;
    workspaceApiKeyId?: string;
    runtimeId?: string;
  };
  refundUsdMicros?: number;
}

export interface BillingReceiptPageDTO {
  receipts: WorkspaceBillingReceiptDTO[];
  nextCursor: string;
  hasMore: boolean;
}

export interface OperatorServiceCatalogSummaryDTO {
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
  sortOrder: number;
  configSource: string;
  updatedBy?: string;
  updatedAt?: string;
}

export interface OperatorServiceEntitlementDTO {
  serviceId: string;
  displayName?: string;
  description?: string;
  homepageUrl?: string;
  iconKey?: string;
  showInConsole?: boolean;
  allowDcr?: boolean;
  sortOrder?: number;
  admissionMode: string;
  hasExplicitOverride: boolean;
  enabled: boolean;
  effectiveEnabled: boolean;
  role: string;
  origin: string;
  originOverride?: string;
  limits?: Record<string, unknown>;
  expiresAt?: string;
  reason?: string;
  updatedBy?: string;
  updatedAt?: string;
  usage30dAuthEvents?: number;
  usage30dActiveDays?: number;
  usage30dClientActiveSeconds?: number;
  usage30dHostOnlineSeconds?: number;
  lastUsedAt?: string;
}

export type OperatorAccountSegment = "external_commercial" | "internal_staff" | "other" | "sandbox_test" | "unclassified";

export type OperatorAccountSegmentFilter =
  | "all"
  | "external_commercial"
  | "internal_staff"
  | "other"
  | "unclassified"
  | "internal_and_test"
  | "sandbox_test";

export type EnrollableAccountSegment = Exclude<OperatorAccountSegment, "unclassified">;

export type OperatorAccountCloudAdoption = "cloud_activated" | "gateway_only_unactivated";

export interface OperatorAccountSegmentSummaryDTO {
  externalCommercialCount: number;
  unclassifiedCount: number;
  internalStaffCount: number;
  otherCount?: number;
  sandboxTestCount: number;
  unclassifiedWithBalanceCount: number;
  totalGatewayUsers: number;
}

export interface OperatorAccount {
  accountId: string;
  actorId?: string;
  consoleUserId: string;
  role: string;
  sub2apiUserId: string;
  email: string;
  displayName?: string;
  status: "active" | "disabled";
  tenantId?: string;
  tenantStatus?: string;
  tenantName?: string;
  walletBindingActive?: boolean;
  workspacePurchaseEnabled: boolean;
  workspacePurchaseExplicit?: boolean;
  serviceEntitlements?: OperatorServiceEntitlementDTO[];
  platformAdminEnabled?: boolean;
  isBootstrapAdmin?: boolean;
  linkRelayEnabled?: boolean;
  linkRelayExplicit?: boolean;
  segment?: OperatorAccountSegment;
  segmentExplicit?: boolean;
  billingGroup?: string;
  classificationNotes?: string;
  cloudAdoption?: OperatorAccountCloudAdoption;
  packageEntitlements?: OperatorPackageEntitlementDTO[];
}

export interface OperatorAccountsData {
  items: OperatorAccount[];
  total: number;
}

export interface OperatorUsageCostDTO {
  todayActualCostUsdMicros: number;
  totalActualCostUsdMicros: number;
  byPlatform?: Array<{
    platform: string;
    todayActualCostUsdMicros: number;
    totalActualCostUsdMicros: number;
  }>;
}

export interface OperatorAccountDTO extends OperatorAccount {
  gatewayIdentity: SourceEnvelope<{ userId: string; email: string; displayName?: string; status: "active" | "disabled" }>;
  wallet: SourceEnvelope<GatewayWalletDTO>;
  keyCount: SourceEnvelope<number>;
  usage: SourceEnvelope<OperatorUsageCostDTO>;
  workspaceCount: SourceEnvelope<number>;
}

export interface OperatorAccountPageDTO {
  items: OperatorAccountDTO[];
  total: number;
  page: number;
  pageSize: number;
  summary?: OperatorAccountSegmentSummaryDTO;
  serviceCatalog?: OperatorServiceCatalogSummaryDTO[];
}

export interface ProvisionAccountRequest {
  email: string;
  password: string;
  name?: string;
  admission?: "full_cloud_customer" | "gateway_only";
  segment?: OperatorAccountSegment;
}

export interface SetAccountClassificationRequest {
  confirmationAccountId: string;
  segment: OperatorAccountSegment;
  billingGroup?: string;
  notes?: string;
  reason: string;
}

export interface AccountClassificationCommandDTO extends OperationStatusDTO {
  accountId: string;
  segment: OperatorAccountSegment;
  billingGroup: string;
  notes: string;
  workspacePurchaseEnabled: boolean;
  linkRelayEnabled: boolean;
}

export interface BatchSetAccountClassificationsRequest {
  actorIds: string[];
  segment: OperatorAccountSegment;
  billingGroup?: string;
  reason: string;
}

export interface BatchAccountClassificationCommandDTO extends OperationStatusDTO {
  segment: OperatorAccountSegment;
  updatedCount: number;
}

export interface EnrollGatewayAccountRequest {
  confirmationAccountId: string;
  segment: EnrollableAccountSegment;
  name?: string;
  billingGroup?: string;
  notes?: string;
  reason: string;
}

export interface EnrollGatewayAccountCommandDTO extends OperationStatusDTO {
  accountId: string;
  actorId: string;
  tenantId: string;
  segment: EnrollableAccountSegment;
  cloudAdoption: OperatorAccountCloudAdoption;
  walletBindingActive: boolean;
  workspacePurchaseEnabled: boolean;
  linkRelayEnabled: boolean;
}

export interface OperatorAccountCommandDTO extends OperationStatusDTO {
  accountId: string;
}

export interface OperatorProvisionAccountCommandDTO extends OperatorAccountCommandDTO {
  sub2apiUserId?: string;
  workspacePurchaseEnabled: boolean;
  /** The owner's own poll cadence while the command is still open. */
  pollAfterSeconds?: number;
}

export interface OperatorWorkspacePurchaseEligibilityCommandDTO extends OperatorAccountCommandDTO {
  workspacePurchaseEnabled: boolean;
}

export interface OperatorServiceEntitlementCommandDTO extends OperatorAccountCommandDTO {
  serviceId: string;
  enabled: boolean;
  effectiveEnabled: boolean;
  role: string;
  origin?: string;
  originOverride?: string;
  limits?: Record<string, unknown>;
  expiresAt?: string;
}

export interface OperatorPlatformAdminCommandDTO extends OperatorAccountCommandDTO {
  platformAdminEnabled: boolean;
  isBootstrapAdmin: boolean;
}

export interface OperatorLinkRelayEntitlementCommandDTO extends OperatorAccountCommandDTO {
  linkRelayEnabled: boolean;
}

export interface OperatorSeedLinkRelayEntitlementsCommandDTO extends OperationStatusDTO {
  scannedCount: number;
  seededCount: number;
  existingCount: number;
}

export interface LinkRelayEntitlementReadbackDTO {
  actorId: string;
  email: string;
  linkRelayEnabled: boolean;
  isBootstrapAdmin: boolean;
  isPlatformAdmin: boolean;
  reason: string;
  updatedAt?: string;
}

export interface OperatorPackageEntitlementDTO {
  packageId: string;
  enabled: boolean;
  reason: string;
  expiresAt?: string;
  updatedAt?: string;
}

export interface OperatorSoftwarePackageDTO {
  packageId: string;
  displayName: string;
  summary?: string;
  version: string;
  sha256: string;
  sizeBytes?: number;
  filename?: string;
}

export interface OperatorSoftwarePackageCatalogDTO {
  configured: boolean;
  items: OperatorSoftwarePackageDTO[];
}

export interface OperatorPackageEntitlementCommandDTO extends OperationStatusDTO {
  accountId: string;
  packageId: string;
  enabled: boolean;
  expiresAt?: string;
}

export interface ResourceFact {
  id: string;
  accountId?: string;
  workspaceId?: string;
  name?: string;
  status?: string;
  billingStatus?: string;
  updatedAt?: string;
  createdAt?: string;
  chargeUsdMicros?: number;
}

export interface OperatorResourceDTO {
  workspace: SourceEnvelope<{ id: string; name?: string }>;
  resourceType: SourceEnvelope<string>;
  providerErrorCode?: SourceEnvelope<string>;
  providerId: SourceEnvelope<string>;
  status: SourceEnvelope<string>;
  lastReadAt: SourceEnvelope<string>;
  operationRef: SourceEnvelope<string>;
  receiptRef: SourceEnvelope<string>;
}

export interface OperatorResourcesPlacementDTO {
  region?: string;
  availabilityZones?: string[];
  executionSubstrate?: string;
  computePackageId?: string;
  cpuMillicores?: number;
  memoryMiB?: number;
  gpuType?: string;
  gpuCount?: number;
}

export interface OperatorResourcesReadbackDTO {
  resourceSetId: string;
  workspaceId: string;
  outcome: string;
  absenceConfirmed: boolean;
  resourceVersion: string;
  observedAt?: string;
  placement?: OperatorResourcesPlacementDTO;
}

export interface OperatorWorkspaceDTO {
  workspace: SourceEnvelope<WorkspaceDTO>;
  tenant?: SourceEnvelope<{ id: string }>;
  createdBy?: SourceEnvelope<{ id: string }>;
  resourcesReadback?: SourceEnvelope<OperatorResourcesReadbackDTO>;
  resources: OperatorResourceDTO[];
}

export interface OperatorWorkspacePageDTO {
  items: OperatorWorkspaceDTO[];
  total: number;
  page: number;
  pageSize: number;
}

export interface AnnouncementDTO {
  id: string;
  title: string;
  body: string;
  status: "draft" | "scheduled" | "published" | "withdrawn";
  startsAt?: string;
  endsAt?: string;
  publishedAt?: string;
  createdAt: string;
  updatedAt: string;
  read: boolean;
}

export interface AnnouncementPageDTO {
  items: AnnouncementDTO[];
  total: number;
  page: number;
  pageSize: number;
}

export interface AnnouncementReadDTO {
  announcementId: string;
  readAt: string;
}

export type OperatorAnnouncementPageDTO = AnnouncementPageDTO;

// The administrator's tenant reads are the canonical contract's own Tenant
// projection: the Tenant id, the name, the status and the timestamps the Tenant
// owner owns. The tenant's billing subject is not on the Tenant row, so the
// Console never shows one it has not read.
export type OpenAPITenant = OpenAPISchemas["Tenant"];
export type OpenAPITenantPage = OpenAPISchemas["TenantPage"];
export type AdminTenantDTO = OpenAPITenant;
export type AdminTenantPageDTO = OpenAPITenantPage;

export interface TenantActionRequestDTO {
  reason: string;
}

// The owner's own terminal Operation for a tenant lifecycle command. The
// Console reads it back rather than assuming the write took effect.
export interface TenantLifecycleOperationDTO {
  operationId: string;
  owner: string;
  kind: string;
  resourceId: string;
  status: string;
  stage?: string;
  requestId?: string;
  createdAt?: string;
  updatedAt?: string;
}

// The administrator's balance-change command. The Gateway owner owns the
// money: it types the amount as exact USD micros and names the Tenant whose
// balance changes in the route, not in the body.
export type AdminWalletAdjustmentRequest = OpenAPISchemas["WalletAdjustmentRequest"];

// The owner's own wallet operation row. It names the operation, the kind, the
// amount, the owner's own outcome and the operator that ordered it. The row
// carries no Tenant column, so the Console only shows the records it read for
// the Tenant it addressed.
export type AdminWalletOperationDTO = OpenAPIWalletOperation;
export type AdminWalletOperationPageDTO = OpenAPISchemas["WalletOperationPage"];

// The owner's own Operation for one administrator balance change. Its resource
// is the Tenant whose balance changed, so an Operation about another Tenant is
// not this command's answer.
//
// The generated Operation narrows `kind` and `stage` per operation kind through
// the contract's stage table, and that table does not name the wallet
// adjustment and account opening kinds yet, so the narrowed union cannot
// describe the operations the Gateway and Tenant owners now write. The Console
// therefore reads the generated Operation's own fields and keeps the
// contract's own `OperationKind` and `OperationStage` vocabularies for the two
// values the table does not narrow.
type PublishedOperationFields<T> = T extends unknown ? Omit<T, "kind" | "stage"> : never;

export type AdminOperationDTO = PublishedOperationFields<OpenAPIOperation> & {
  kind: OpenAPISchemas["OperationKind"];
  stage: OpenAPISchemas["OperationStage"];
};

// The balance change answers with the same published contract type.
export type AdminWalletAdjustmentOperationDTO = AdminOperationDTO;

export interface AnnouncementDraftRequest {
  title: string;
  body: string;
  startsAt?: string;
  endsAt?: string;
}

export interface AnnouncementScheduleRequest {
  startsAt: string;
  endsAt?: string;
}

export interface OperatorOverviewAccountsDTO {
  total: number;
  active: number;
  disabled: number;
  scope?: string;
  totalGatewayUsers?: number;
  unclassifiedCount?: number;
  unclassifiedWithBalanceCount?: number;
  internalAndTestCount?: number;
  otherCount?: number;
}

export interface OperatorOverviewDTO {
  accounts: SourceEnvelope<OperatorOverviewAccountsDTO>;
  wallet: SourceEnvelope<MoneyDTO>;
  keys: SourceEnvelope<{ total: number }>;
  usage: SourceEnvelope<OperatorUsageCostDTO>;
  workspaces: SourceEnvelope<{ total: number }>;
  resources: SourceEnvelope<{ total: number }>;
  reconciliation: SourceEnvelope<{ total: number }>;
  health: SourceEnvelope<OperatorHealthDTO>;
}

export interface OperatorReconciliationItemDTO {
  id: string;
  resourceType: "workspace" | "compute" | "storage";
  status: string;
  accountId: string;
  billingOperationId: string;
  phase: string;
  errorCode: string;
  progressionOwner: "control_plane_launch_reconciler" | "operator_recovery" | "none";
  allowedActions: Array<"resume_workspace_launch" | "resolve_billing_review">;
  operationRef?: string;
  receiptRef?: string;
}

export interface OperatorReconciliationPageDTO {
  items: OperatorReconciliationItemDTO[];
  total: number;
  page: number;
  pageSize: number;
}

export interface WorkspaceLaunchRecoveryDTO {
  operationId: string;
  launchVersion: number;
  status: string;
  stage: string;
  allowedActions: Array<"check_result" | "close_unfulfilled">;
  closeout?: WorkspaceLaunchCloseoutDTO;
}

export interface WorkspaceLaunchRecoveryRequest {
  action: "check_result" | "close_unfulfilled";
  launchVersion: number;
  reason: string;
}

export interface BillingReviewResolutionRequest {
  accountId: string;
  billingOperationId: string;
  decision: "activate_charged_resource" | "terminate_uncharged_absent" | "refund_charged_absent";
  evidenceRef: string;
}

export interface ReadinessFact {
  ready?: boolean;
  generatedAt?: string;
  updatedAt?: string;
}

export interface OperatorFabricHealthDTO extends ReadinessFact {
  ready: boolean;
  observedWorkspaces: number;
}

export interface OperatorRuntimeHealthDTO extends ReadinessFact {
  observedAt: string;
  ready: boolean;
  businessTotal: number;
  observedTotal: number;
  runningCount: number;
  suspendedCount: number;
  pendingCount: number;
  attentionCount: number;
  unmatchedCount: number;
}

export interface OperatorRuntimeObservationDTO {
  objectRef?: string;
  workspaceId?: string;
  runtimeId?: string;
  businessState?: string;
  desiredState?: string;
  observedState?: string;
  ownership?: string;
  status: "running" | "suspended" | "pending" | "attention";
  reasonCode?: string;
  /** Persisted deletion progress, published by Control Plane from the operation. */
  deleteStage?: WorkspaceDeletionStage;
  deletePageState?: WorkspaceDeletionPageState;
  deleteReasonCode?: string;
  deleteLastReadbackAt?: string;
  deleteNextRetryAt?: string;
  deleteReceiptId?: string;
}

export interface OperatorRuntimeObservationsDTO extends OperatorRuntimeHealthDTO {
  ownershipScope: "workspaces_and_retained_operations";
  items: OperatorRuntimeObservationDTO[];
}

export interface OperatorHealthDTO {
  gateway: SourceEnvelope<ReadinessFact>;
  fabric: SourceEnvelope<OperatorFabricHealthDTO>;
  runtime: SourceEnvelope<OperatorRuntimeHealthDTO>;
  ledger: SourceEnvelope<ReadinessFact>;
}

export type AdminReceiptKind =
  | "source_check"
  | "candidate"
  | "qualification"
  | "deployment"
  | "rollback"
  | "release"
  | "provider_action"
  | "wallet_action"
  | "plan_change"
  | "supplemental_charge"
  | "plan_change_failure_compensation"
  | "supplemental_deletion_refund"
  | "next_period_plan_settlement"
  | "local_no_charge"
  | "gateway_wallet_adjustment";

export type AdminReceiptOutcome = "confirmed" | "rejected" | "unknown";

export interface AdminReceiptDTO {
  id: string;
  kind: AdminReceiptKind | string;
  owner: string;
  sourceSha?: string;
  artifactDigest?: string;
  operationId?: string;
  workflowRunId?: string;
  outcome: AdminReceiptOutcome;
  evidenceSummary: string;
  createdAt: string;
}

export interface AdminReceiptPageDTO {
  items: AdminReceiptDTO[];
  nextCursor?: string;
}

export function decodeDto<T>(value: unknown): T {
  if (!value || typeof value !== "object") throw new Error("invalid_dto");
  return value as T;
}

export function decodeSource<T>(value: unknown): SourceEnvelope<T> {
  const dto = decodeDto<Record<string, unknown>>(value);
  if (typeof dto.source !== "string" || !dto.source.trim()
    || typeof dto.fetchedAt !== "string" || !dto.fetchedAt.trim()
    || dto.sourceUpdatedAt !== undefined && typeof dto.sourceUpdatedAt !== "string") {
    throw new Error("invalid_source_envelope");
  }
  const sourceUpdatedAt = typeof dto.sourceUpdatedAt === "string" ? dto.sourceUpdatedAt : undefined;
  if (dto.status === "unavailable") {
    if (dto.available !== false || "data" in dto || typeof dto.reasonCode !== "string" || !dto.reasonCode.trim()) {
      throw new Error("invalid_source_envelope");
    }
    return {
      source: dto.source,
      status: "unavailable",
      available: false,
      fetchedAt: dto.fetchedAt,
      ...(sourceUpdatedAt !== undefined ? { sourceUpdatedAt } : {}),
      reasonCode: dto.reasonCode
    };
  }
  if ((dto.status !== "available" && dto.status !== "empty") || dto.available !== true || !("data" in dto)) {
    throw new Error("invalid_source_envelope");
  }
  return {
    source: dto.source,
    status: dto.status,
    available: true,
    fetchedAt: dto.fetchedAt,
    ...(sourceUpdatedAt !== undefined ? { sourceUpdatedAt } : {}),
    data: dto.data as T
  };
}
