import type {
  SourceEnvelope,
  WorkspaceDeleteCommandResult,
  WorkspaceDeleteResponse,
  WorkspaceDeletionDTO,
  WorkspaceListData,
  WorkspaceDTO,
  WorkspaceModelConfigurationDTO,
  WorkspaceModelSelectionDTO,
  WorkspaceModelUpdateRequest
} from "./dtos.ts";
import { deleteJson, postJson, putJson, getJson } from "./console-api.ts";
import { sortRuntimeVersions } from "./runtime-version-sort.ts";
import type {
  CapabilityVersionPageDTO,
  ComputePlanPageDTO,
  GatewayWalletReadbackDTO,
  LaunchModelPageDTO,
  RuntimeVersionPageDTO,
  StoragePlanPageDTO,
  WorkspaceOwnerAccessDTO,
  WorkspaceOwnerDTO,
  WorkspaceOwnerDeletionDTO,
  WorkspaceOwnerOperationDTO,
  WorkspaceQuoteDTO,
  WorkspaceQuoteRequestDTO
} from "./dtos.ts";

function requirePage<T>(value: unknown, name: string): { items: T[]; nextCursor?: string } {
  if (!value || typeof value !== "object" || !Array.isArray((value as { items?: unknown }).items)) {
    throw new Error(`invalid_${name}_page`);
  }
  const page = value as { items: T[]; nextCursor?: unknown };
  if (page.nextCursor !== undefined && (typeof page.nextCursor !== "string" || !page.nextCursor.trim())) {
    throw new Error(`invalid_${name}_cursor`);
  }
  return { items: page.items, ...(typeof page.nextCursor === "string" ? { nextCursor: page.nextCursor } : {}) };
}

async function listAllOwnerPages<T>(path: string, name: string): Promise<T[]> {
  const items: T[] = [];
  const seenCursors = new Set<string>();
  let cursor: string | undefined;
  do {
    const separator = path.includes("?") ? "&" : "?";
    const query = new URLSearchParams({ limit: "100" });
    if (cursor) query.set("cursor", cursor);
    const page = requirePage<T>(await getJson<unknown>(`${path}${separator}${query}`), name);
    items.push(...page.items);
    cursor = page.nextCursor;
    if (cursor && seenCursors.has(cursor)) throw new Error(`repeated_${name}_cursor`);
    if (cursor) seenCursors.add(cursor);
  } while (cursor);
  return items;
}

// F07 owner reads. These paths intentionally target the v2 BFF only. If an
// owner route is not deployed yet, the request rejects and the launch remains
// unavailable instead of consulting legacy catalog data or fixtures.
export async function listReadyCapabilityVersions(): Promise<CapabilityVersionPageDTO["items"]> {
  return listAllOwnerPages<CapabilityVersionPageDTO["items"][number]>("/api/v2/capability-versions?status=ready", "capability_version");
}

// listApprovedRuntimeVersions reads the approved default-OPL-App releases. The
// Runtime Control owner is the authority; an unapproved release is never offered
// as a choosable default App.
export async function listApprovedRuntimeVersions(): Promise<RuntimeVersionPageDTO["items"]> {
  const items = await listAllOwnerPages<RuntimeVersionPageDTO["items"][number]>("/api/v2/catalog/runtime-versions", "runtime_version");
  return sortRuntimeVersions(items);
}

export async function listAvailableComputePlans(storagePlanId?: string): Promise<ComputePlanPageDTO["items"]> {
  const query = new URLSearchParams();
  if (storagePlanId) query.set("storagePlanId", storagePlanId);
  const path = `/api/v2/catalog/compute-plans${query.size ? `?${query}` : ""}`;
  const plans = await listAllOwnerPages<ComputePlanPageDTO["items"][number]>(path, "compute_plan");
  for (const plan of plans) {
    if (plan.workspaceOffers === undefined) continue;
    if (!Array.isArray(plan.workspaceOffers)) throw new Error("invalid_workspace_offers");
    const seen = new Set<string>();
    for (const offer of plan.workspaceOffers) {
      if (!offer || typeof offer.storagePlanId !== "string" || !offer.storagePlanId.trim()
        || typeof offer.storageName !== "string" || !offer.storageName.trim()
        || !Number.isInteger(offer.storageCapacityGiB) || offer.storageCapacityGiB <= 0
        || typeof offer.pricePolicyVersionId !== "string" || !offer.pricePolicyVersionId.trim()
        || typeof offer.monthlyUSDMicros !== "string" || !/^(0|[1-9]\d*)$/.test(offer.monthlyUSDMicros)
        || BigInt(offer.monthlyUSDMicros) > 9223372036854775807n
        || (offer.dailyUSDMicros !== undefined && (typeof offer.dailyUSDMicros !== "string" || !/^(0|[1-9]\d*)$/.test(offer.dailyUSDMicros) || BigInt(offer.dailyUSDMicros) > 9223372036854775807n))
        || (offer.allowedPeriodDays !== undefined && (!Array.isArray(offer.allowedPeriodDays) || offer.allowedPeriodDays.length === 0 || offer.allowedPeriodDays.some((d) => !Number.isInteger(d) || d < 1 || d > 31)))
        || seen.has(offer.storagePlanId)) throw new Error("invalid_workspace_offer");
      seen.add(offer.storagePlanId);
    }
  }
  return plans;
}

export async function listAvailableStoragePlans(computePlanId?: string): Promise<StoragePlanPageDTO["items"]> {
  const query = new URLSearchParams();
  if (computePlanId) query.set("computePlanId", computePlanId);
  const path = `/api/v2/catalog/storage-plans${query.size ? `?${query}` : ""}`;
  return listAllOwnerPages<StoragePlanPageDTO["items"][number]>(path, "storage_plan");
}

export async function listAvailableLaunchModels(): Promise<LaunchModelPageDTO["items"]> {
  return listAllOwnerPages<LaunchModelPageDTO["items"][number]>("/api/v2/catalog/models", "model");
}

// getLaunchPayerWallet reads the Tenant's own paying balance: the account an
// accepted Workspace order is actually charged to. The launch page compares the
// price against this balance, never against the caller's personal wallet,
// because the order is funded by the Tenant.
export async function getLaunchPayerWallet(): Promise<GatewayWalletReadbackDTO> {
  const wallet = await getJson<unknown>("/api/v2/tenant/wallet");
  if (!wallet || typeof wallet !== "object") throw new Error("invalid_gateway_wallet_readback");
  const value = wallet as Record<string, unknown>;
  if (value.source !== "gateway" || value.status !== "available" || value.currency !== "USD"
    || typeof value.balanceUSDMicros !== "string" || !/^(0|[1-9]\d*)$/.test(value.balanceUSDMicros)
    || typeof value.fetchedAt !== "string" || !value.fetchedAt.trim()) {
    throw new Error("invalid_gateway_wallet_readback");
  }
  return value as unknown as GatewayWalletReadbackDTO;
}

export async function createWorkspaceQuote(
  input: WorkspaceQuoteRequestDTO,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceQuoteDTO> {
  const quote = await postJson<unknown>("/api/v2/quotes", input, csrfToken, idempotencyKey);
  if (!quote || typeof quote !== "object") throw new Error("invalid_workspace_quote");
  const value = quote as WorkspaceQuoteDTO;
  // The owner freezes exactly the selection the caller sent: a built Agent returns
  // the same CapabilityVersion, the default App returns the same Runtime Release.
  const selectionMatches = input.applicationSelection.kind === "agent"
    ? value.capabilityVersionId === input.applicationSelection.capabilityVersionId && value.runtimeVersionId === undefined
    : value.runtimeVersionId === input.applicationSelection.runtimeVersionId && value.capabilityVersionId === undefined;
  const periodMatches = input.periodDays !== undefined
    ? value.periodDays === input.periodDays && (value.periodMonths === 1 || value.periodMonths === 0)
    : value.periodMonths === 1;
  if (!value.id || value.purpose !== "deploy" || value.status !== "offered"
    || !selectionMatches
    || value.computePlanId !== input.computePlanId || value.storagePlanId !== input.storagePlanId
    || !periodMatches || !Array.isArray(value.modelSelections)
    || value.modelSelections.length !== input.modelSelections.length
    || typeof value.totalUSDMicros !== "string" || !/^(0|[1-9]\d*)$/.test(value.totalUSDMicros)
    || !value.expiresAt || !value.periodStart || !value.periodEnd
    || !value.pricePolicyVersionId || !value.refundPolicyVersionId || !value.retentionPolicyVersionId
    || !value.refundTerms || !value.retentionTerms || !Array.isArray(value.lineItems)) {
    throw new Error("invalid_workspace_quote");
  }
  return value;
}

export async function getWorkspaceQuote(quoteId: string): Promise<WorkspaceQuoteDTO> {
  const value = await getJson<unknown>(`/api/v2/quotes/${encodeURIComponent(quoteId)}`);
  if (!value || typeof value !== "object" || (value as WorkspaceQuoteDTO).id !== quoteId) {
    throw new Error("invalid_workspace_quote_readback");
  }
  return value as WorkspaceQuoteDTO;
}

export async function createAgentWorkspace(
  input: { name: string; quoteId: string; renewalMode: "manual" | "automatic"; automaticRenewalConsent?: true },
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceOwnerOperationDTO> {
  const value = await postJson<unknown>("/api/v2/workspaces", input, csrfToken, idempotencyKey, 60_000);
  if (!value || typeof value !== "object") throw new Error("invalid_workspace_operation");
  const operation = value as WorkspaceOwnerOperationDTO;
  if (!operation.operationId || operation.owner !== "workspace" || operation.kind !== "create_workspace"
    || !operation.resourceId || !operation.status || !operation.stage) {
    throw new Error("invalid_workspace_operation");
  }
  return operation;
}

// The model configuration is the Workspace owner's own persisted fact. The
// Console only renders what that owner returned: an unconfirmed change keeps its
// own version and status instead of being projected as applied here.
function workspaceModelSelections(value: unknown): WorkspaceModelSelectionDTO[] {
  if (!Array.isArray(value)) throw new Error("invalid_workspace_models_readback");
  const seenSlots = new Set<string>();
  return value.map((entry) => {
    if (!entry || typeof entry !== "object") throw new Error("invalid_workspace_models_readback");
    const selection = entry as Record<string, unknown>;
    const slot = String(selection.slot ?? "");
    const modelId = String(selection.modelId ?? "");
    if (!slot.trim() || !modelId.trim() || seenSlots.has(slot)) throw new Error("invalid_workspace_models_readback");
    seenSlots.add(slot);
    return { slot, modelId };
  });
}

export function decodeWorkspaceModelConfiguration(value: unknown, workspaceId: string): WorkspaceModelConfigurationDTO {
  if (!value || typeof value !== "object") throw new Error("invalid_workspace_models_readback");
  const configuration = value as Record<string, unknown>;
  const version = String(configuration.version ?? "");
  const appliedVersion = configuration.appliedVersion === undefined ? undefined : String(configuration.appliedVersion);
  const operationId = configuration.operationId === undefined ? undefined : String(configuration.operationId);
  const status = configuration.status;
  if (configuration.workspaceId !== workspaceId
    || !/^(0|[1-9]\d*)$/.test(version)
    || appliedVersion !== undefined && !/^(0|[1-9]\d*)$/.test(appliedVersion)
    || operationId !== undefined && !operationId.trim()
    || (status !== "pending" && status !== "applied" && status !== "failed" && status !== "needs_attention")
    || typeof configuration.updatedAt !== "string" || !configuration.updatedAt.trim()) {
    throw new Error("invalid_workspace_models_readback");
  }
  return {
    workspaceId,
    version,
    ...(appliedVersion !== undefined ? { appliedVersion } : {}),
    selections: workspaceModelSelections(configuration.selections),
    status,
    ...(operationId !== undefined ? { operationId } : {}),
    updatedAt: configuration.updatedAt
  };
}

export async function getWorkspaceModels(workspaceId: string): Promise<WorkspaceModelConfigurationDTO> {
  return decodeWorkspaceModelConfiguration(
    await getJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/models`),
    workspaceId
  );
}

export async function updateWorkspaceModels(
  workspaceId: string,
  input: WorkspaceModelUpdateRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceOwnerOperationDTO> {
  const value = await putJson<unknown>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/models`,
    input,
    csrfToken,
    idempotencyKey
  );
  if (!value || typeof value !== "object") throw new Error("invalid_workspace_models_operation");
  const operation = value as WorkspaceOwnerOperationDTO;
  if (operation.operationId === undefined || operation.owner !== "workspace" || operation.kind !== "update_models"
    || !operation.resourceId || !operation.status || !operation.stage) {
    throw new Error("invalid_workspace_models_operation");
  }
  return operation;
}

// decodeWorkspaceOwnerOperation validates the canonical public Operation the
// Workspace owner returns. `operationId` is supplied when the caller already
// knows the identity it is polling; a command response learns it from the
// owner's own answer.
function decodeWorkspaceOwnerOperation(value: unknown, operationId?: string): WorkspaceOwnerOperationDTO {
  if (!value || typeof value !== "object") throw new Error("invalid_workspace_operation_readback");
  const operation = value as WorkspaceOwnerOperationDTO;
  if (typeof operation.operationId !== "string" || !operation.operationId.trim()
    || operationId !== undefined && operation.operationId !== operationId
    || operation.owner !== "workspace" || !operation.status || !operation.stage
    || typeof operation.resourceId !== "string" || typeof operation.kind !== "string") {
    throw new Error("invalid_workspace_operation_readback");
  }
  return operation;
}

export async function getWorkspaceOwnerOperation(operationId: string): Promise<WorkspaceOwnerOperationDTO> {
  return decodeWorkspaceOwnerOperation(
    await getJson<unknown>(`/api/v2/operations/workspace/${encodeURIComponent(operationId)}`),
    operationId
  );
}

export async function getWorkspaceOwner(workspaceId: string): Promise<WorkspaceOwnerDTO> {
  const value = await getJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}`);
  if (!value || typeof value !== "object" || (value as WorkspaceOwnerDTO).id !== workspaceId) {
    throw new Error("invalid_workspace_readback");
  }
  return value as WorkspaceOwnerDTO;
}

export async function listWorkspaceOwnerRows(): Promise<WorkspaceOwnerDTO[]> {
  return listAllOwnerPages<WorkspaceOwnerDTO>("/api/v2/workspaces", "workspace");
}

// The Workspace owner is the authority for a cloud-identity Console's customer
// Workspace read. That Workspace lives in the owner's own database, so the
// Control Plane projection the legacy Console lists from does not contain it.
// The owner pages by cursor and carries neither the Control Plane plan fields
// nor an owner-account pair, so the complete owner list is projected once into
// the Console's page model and every column the owner does not return is
// rendered as unavailable rather than filled from another owner.
export const CUSTOMER_WORKSPACE_OWNER_SOURCE = "workspace";

export function projectCustomerWorkspace(workspace: WorkspaceOwnerDTO): WorkspaceDTO {
  if (!workspace.id || !workspace.createdAt || !workspace.updatedAt) {
    throw new Error("invalid_workspace_owner_identity");
  }
  return {
    id: workspace.id,
    state: workspace.status,
    computePlanId: workspace.computePlanId,
    storagePlanId: workspace.storagePlanId,
    createdAt: workspace.createdAt,
    updatedAt: workspace.updatedAt,
    ...(workspace.name ? { name: workspace.name } : {}),
    ...(workspace.accessUrl ? { url: workspace.accessUrl } : {}),
    ...(workspace.currentPeriodEnd ? { paidThrough: workspace.currentPeriodEnd } : {}),
    ...(workspace.deliveryModel ? { deliveryModel: workspace.deliveryModel } : {}),
    ...(workspace.resourceReadiness ? { resourceReadiness: workspace.resourceReadiness } : {}),
    ...(workspace.applicationAvailability ? { applicationAvailability: workspace.applicationAvailability } : {}),
    ...(workspace.billingMode ? { billingMode: workspace.billingMode } : {}),
    ...(workspace.tierCode ? { tierCode: workspace.tierCode } : {}),
    ...(workspace.fabricTargetId ? { fabricTargetId: workspace.fabricTargetId } : {}),
    ...(workspace.region ? { region: workspace.region } : {}),
    ...(workspace.stoppedAt ? { stoppedAt: workspace.stoppedAt } : {}),
    ...(workspace.hotRetentionUntil ? { hotRetentionUntil: workspace.hotRetentionUntil } : {}),
    ...(workspace.archivedAt ? { archivedAt: workspace.archivedAt } : {}),
    ...(workspace.coldRetentionUntil ? { coldRetentionUntil: workspace.coldRetentionUntil } : {}),
    ...(workspace.archiveSizeBytes ? { archiveSizeBytes: workspace.archiveSizeBytes } : {}),
    ...(workspace.archiveSha256 ? { archiveSha256: workspace.archiveSha256 } : {}),
    ...(workspace.dailyUSDMicros ? { dailyUSDMicros: workspace.dailyUSDMicros } : {}),
    ...(workspace.currentPeriodDays !== undefined ? { currentPeriodDays: workspace.currentPeriodDays } : {})
  };
}

export async function readCustomerWorkspaceOwnerList(
  page: number,
  pageSize: number
): Promise<SourceEnvelope<WorkspaceListData>> {
  if (!Number.isSafeInteger(page) || page < 1 || !Number.isSafeInteger(pageSize) || pageSize < 1) {
    throw new Error("customer_workspace_page_invalid");
  }
  const items = (await listWorkspaceOwnerRows()).map(projectCustomerWorkspace);
  return {
    source: CUSTOMER_WORKSPACE_OWNER_SOURCE,
    status: items.length === 0 ? "empty" : "available",
    available: true,
    fetchedAt: new Date().toISOString(),
    data: {
      items: items.slice((page - 1) * pageSize, (page - 1) * pageSize + pageSize),
      total: items.length,
      page,
      pageSize
    }
  };
}

export async function readCustomerWorkspaceOwnerDetail(
  workspaceId: string
): Promise<SourceEnvelope<WorkspaceDTO | null>> {
  const workspace = projectCustomerWorkspace(await getWorkspaceOwner(workspaceId));
  return {
    source: CUSTOMER_WORKSPACE_OWNER_SOURCE,
    status: "available",
    available: true,
    fetchedAt: new Date().toISOString(),
    data: workspace
  };
}

export async function getWorkspaceOwnerAccess(
  workspaceId: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceOwnerAccessDTO> {
  const value = await postJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/access`, {}, csrfToken, idempotencyKey);
  if (!value || typeof value !== "object") throw new Error("invalid_workspace_access_readback");
  const access = value as WorkspaceOwnerAccessDTO;
  if (access.workspaceId !== workspaceId || typeof access.deploymentId !== "string" || !access.deploymentId.trim()
    || typeof access.url !== "string" || !/^https?:\/\//.test(access.url)) {
    throw new Error("invalid_workspace_access_readback");
  }
  return access;
}

export function workspaceLaunchIdempotencyKey(): string {
  return `workspace-launch:${crypto.randomUUID()}`;
}

export function workspaceDeleteIdempotencyKey(workspaceId: string): string {
  return `workspace-delete:${workspaceId}:${crypto.randomUUID()}`;
}

// The delete command reaches the Workspace owner through the migrated BFF
// surface. The owner owns the deletion, the refund and the operation; Console
// forwards the caller's exact Workspace name and explicit data-destruction
// acknowledgement rather than deciding either itself, then reports the owner's
// own operation status.
export async function deleteWorkspace(
  workspaceId: string,
  workspaceName: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceDeleteCommandResult> {
  if (!workspaceName.trim()) throw new Error("workspace_delete_name_required");
  const operation = decodeWorkspaceOwnerOperation(await deleteJson<unknown>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}`,
    csrfToken,
    idempotencyKey,
    { confirmationName: workspaceName, acknowledgeDataDestruction: true }
  ));
  if (operation.kind !== "delete_workspace" || operation.resourceId !== workspaceId) {
    throw new Error("invalid_workspace_delete_response");
  }
  return {
    available: true,
    data: { workspaceId, status: operation.status, operationId: operation.operationId } satisfies WorkspaceDeleteResponse
  };
}

const workspaceOwnerDeletionFacts = ["pending", "confirmed", "rejected", "unknown"] as const;
const workspaceOwnerRefundFacts = ["not_applicable", "requested", "confirmed", "rejected", "unknown"] as const;
const workspaceOwnerDeletionRefundStates: Record<string, WorkspaceDeletionDTO["refundStatus"]> = {
  not_applicable: "not_due",
  requested: "pending",
  confirmed: "succeeded",
  rejected: "manual_review",
  unknown: "manual_review"
};

function decodeWorkspaceOwnerDeletion(value: unknown, workspaceId: string): WorkspaceOwnerDeletionDTO {
  if (!value || typeof value !== "object") throw new Error("invalid_workspace_deletion_response");
  const deletion = value as WorkspaceOwnerDeletionDTO;
  if (deletion.workspaceId !== workspaceId || typeof deletion.operationId !== "string" || !deletion.operationId.trim()
    || !workspaceOwnerDeletionFacts.includes(deletion.resourceDeletionStatus)
    || !workspaceOwnerDeletionFacts.includes(deletion.dataDeletionStatus)
    || !workspaceOwnerRefundFacts.includes(deletion.refundStatus)
    || typeof deletion.updatedAt !== "string" || Number.isNaN(new Date(deletion.updatedAt).getTime())
    || deletion.refundOperationId !== undefined
      && (typeof deletion.refundOperationId !== "string" || !deletion.refundOperationId.trim())) {
    throw new Error("invalid_workspace_deletion_response");
  }
  return deletion;
}

// projectWorkspaceOwnerDeletion maps the Workspace owner's own deletion and
// operation facts onto the Console presentation model. `status` and `pageState`
// are deterministic projections of those facts; `phase` is the operation's own
// stage. The owner's polling interval is preserved. Console-specific stage tokens
// and timestamps stay absent instead of being invented.
export function projectWorkspaceOwnerDeletion(
  deletion: WorkspaceOwnerDeletionDTO,
  operation: WorkspaceOwnerOperationDTO
): WorkspaceDeletionDTO {
  if (operation.operationId !== deletion.operationId || operation.resourceId !== deletion.workspaceId
    || operation.kind !== "delete_workspace") {
    throw new Error("invalid_workspace_deletion_response");
  }
  const confirmed = deletion.resourceDeletionStatus === "confirmed" && deletion.dataDeletionStatus === "confirmed";
  const rejected = deletion.resourceDeletionStatus === "rejected" || deletion.dataDeletionStatus === "rejected";
  const terminal = ["succeeded", "failed", "cancelled"].includes(operation.status);
  if (!terminal && (!Number.isInteger(operation.pollAfterSeconds) || operation.pollAfterSeconds! < 1 || operation.pollAfterSeconds! > 300)) {
    throw new Error("invalid_workspace_operation_readback");
  }
  const unknown = deletion.resourceDeletionStatus === "unknown" || deletion.dataDeletionStatus === "unknown";
  const refundUnknown = deletion.refundStatus === "unknown";
  const attention = operation.status === "needs_attention" || operation.status === "failed" || operation.status === "cancelled";
  const blocked = rejected || unknown || refundUnknown || attention;
  const status: WorkspaceDeletionDTO["status"] = confirmed && !attention ? "deleted" : blocked ? "manual_review" : "pending";
  // Resource/data absence can be confirmed while the original refund is still
  // pending. Only the owner's succeeded operation establishes full completion.
  const pageState: WorkspaceDeletionDTO["pageState"] = blocked ? "blocked"
    : confirmed && operation.status === "succeeded" ? "completed"
      : operation.status === "awaiting_confirmation" ? "retrying" : "waiting";
  const refundStatus = workspaceOwnerDeletionRefundStates[deletion.refundStatus];
  return {
    workspaceId: deletion.workspaceId,
    operationId: deletion.operationId,
    status,
    phase: operation.stage,
    pageState,
    ...(!terminal ? { pollAfterSeconds: operation.pollAfterSeconds } : {}),
    ...(refundStatus ? { refundStatus } : {}),
    ...(deletion.refundOperationId ? { refundOperationId: deletion.refundOperationId } : {})
  };
}

export async function getWorkspaceDeletion(workspaceId: string): Promise<WorkspaceDeletionDTO | null> {
  // The BFF normalizes an existing Workspace with no accepted deletion to
  // `200 null`; a remaining 404 therefore means the Workspace itself was
  // not found and must stay visible to the caller.
  const value = await getJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/deletion`);
  if (value === null) return null;
  const deletion = decodeWorkspaceOwnerDeletion(value, workspaceId);
  return projectWorkspaceOwnerDeletion(deletion, await getWorkspaceOwnerOperation(deletion.operationId));
}
