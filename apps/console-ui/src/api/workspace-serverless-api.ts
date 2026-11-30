import { getJson, postJson } from "./console-api.ts";
import type {
  OpenAPIArchiveWorkspaceRequest,
  OpenAPIStopWorkspaceRequest,
  WorkspaceArchiveDownloadLinkDTO,
  WorkspaceOwnerOperationDTO,
  WorkspaceServerlessQuoteDTO,
  WorkspaceServerlessQuoteRequestDTO
} from "./dtos.ts";

function decodeLifecycleOperation(
  value: unknown,
  expectedKind: "stop_workspace" | "start_workspace" | "archive_workspace" | "restore_workspace",
  workspaceId: string
): WorkspaceOwnerOperationDTO {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("invalid_workspace_lifecycle_operation");
  }
  const operation = value as WorkspaceOwnerOperationDTO;
  if (typeof operation.operationId !== "string" || !operation.operationId.trim()
    || operation.owner !== "workspace"
    || operation.kind !== expectedKind
    || operation.resourceId !== workspaceId
    || typeof operation.status !== "string" || !operation.status.trim()
    || typeof operation.stage !== "string" || !operation.stage.trim()) {
    throw new Error("invalid_workspace_lifecycle_operation");
  }
  return operation;
}

export function workspaceServerlessIdempotencyKey(action: "stop" | "start" | "archive" | "restore" | "quote", workspaceId: string): string {
  return `workspace-${action}:${workspaceId}:${crypto.randomUUID()}`;
}

export async function createServerlessLifecycleQuote(
  input: Omit<WorkspaceServerlessQuoteRequestDTO, "modelSelections" | "periodMonths">,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceServerlessQuoteDTO> {
  const payload: WorkspaceServerlessQuoteRequestDTO = {
    purpose: input.purpose,
    workspaceId: input.workspaceId,
    computePlanId: input.computePlanId,
    storagePlanId: input.storagePlanId,
    modelSelections: [],
    periodMonths: 1,
    ...(input.periodDays !== undefined ? { periodDays: input.periodDays } : {})
  };
  const quote = await postJson<unknown>("/api/v2/quotes", payload, csrfToken, idempotencyKey);
  if (!quote || typeof quote !== "object" || Array.isArray(quote)) {
    throw new Error("invalid_workspace_serverless_quote");
  }
  const value = quote as WorkspaceServerlessQuoteDTO;
  const periodMatches = input.periodDays !== undefined
    ? value.periodDays === input.periodDays && (value.periodMonths === 1 || value.periodMonths === 0)
    : value.periodMonths === 1;
  if (typeof value.id !== "string" || !value.id.trim()
    || value.purpose !== input.purpose
    || value.status !== "offered"
    || (value.workspaceId !== undefined && value.workspaceId !== input.workspaceId)
    || value.computePlanId !== input.computePlanId
    || value.storagePlanId !== input.storagePlanId
    || !periodMatches
    || typeof value.totalUSDMicros !== "string" || !/^(0|[1-9]\d*)$/.test(value.totalUSDMicros)
    || BigInt(value.totalUSDMicros) > 9223372036854775807n
    || !value.expiresAt || !value.periodStart || !value.periodEnd
    || !value.pricePolicyVersionId || !value.refundPolicyVersionId || !value.retentionPolicyVersionId
    || !value.refundTerms || !value.retentionTerms || !Array.isArray(value.lineItems)) {
    throw new Error("invalid_workspace_serverless_quote");
  }
  return value;
}

export async function stopWorkspace(
  workspaceId: string,
  input: OpenAPIStopWorkspaceRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceOwnerOperationDTO> {
  return decodeLifecycleOperation(
    await postJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/stop`, input, csrfToken, idempotencyKey, 60_000),
    "stop_workspace",
    workspaceId
  );
}

export async function startWorkspace(
  workspaceId: string,
  quoteId: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceOwnerOperationDTO> {
  return decodeLifecycleOperation(
    await postJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/start`, { quoteId }, csrfToken, idempotencyKey, 60_000),
    "start_workspace",
    workspaceId
  );
}

export async function archiveWorkspace(
  workspaceId: string,
  input: OpenAPIArchiveWorkspaceRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceOwnerOperationDTO> {
  return decodeLifecycleOperation(
    await postJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/archive`, input, csrfToken, idempotencyKey, 60_000),
    "archive_workspace",
    workspaceId
  );
}

export async function restoreWorkspace(
  workspaceId: string,
  quoteId: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceOwnerOperationDTO> {
  return decodeLifecycleOperation(
    await postJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/restore`, { quoteId }, csrfToken, idempotencyKey, 60_000),
    "restore_workspace",
    workspaceId
  );
}

export async function getWorkspaceArchiveDownloadLink(workspaceId: string): Promise<WorkspaceArchiveDownloadLinkDTO> {
  const raw = await getJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/archive-download-link`);
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    throw new Error("invalid_workspace_archive_download_link");
  }
  const value = raw as WorkspaceArchiveDownloadLinkDTO;
  if (value.workspaceId !== workspaceId
    || typeof value.downloadUrl !== "string" || !/^https?:\/\//.test(value.downloadUrl)
    || typeof value.expiresAt !== "string" || !Number.isFinite(Date.parse(value.expiresAt))
    || typeof value.archiveSha256 !== "string" || !value.archiveSha256.trim()
    || typeof value.archiveSizeBytes !== "string" || !/^(0|[1-9]\d{0,18})$/.test(value.archiveSizeBytes)
    || BigInt(value.archiveSizeBytes) > 9223372036854775807n) {
    throw new Error("invalid_workspace_archive_download_link");
  }
  return value;
}
