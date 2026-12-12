import { getJson, postJson } from "./console-api.ts";
import { listApprovedRuntimeVersions } from "./workspaces-api.ts";
import type { RuntimeVersionDTO, WorkspaceOwnerOperationDTO } from "./dtos.ts";

// Serve can wait for the previous workload to finish terminating before replying.
const WORKSPACE_REPLACEMENT_TIMEOUT_MS = 90_000;

export interface ServeDeploymentSummary {
  id: string;
  workspaceId: string;
  status: string;
  capabilityVersionId?: string;
  runtimeVersionId?: string;
  previousDeploymentId?: string;
  createdAt?: string;
}

export interface DeployableAgentOption {
  id: string;
  packageId: string;
  packageName: string;
  versionLabel: string;
  provenance: string;
}

export interface NativeAppUpgradeContext {
  currentDeploymentId: string;
  currentDeployment: ServeDeploymentSummary;
  releases: RuntimeVersionDTO[];
  rollbackTargets: ServeDeploymentSummary[];
}

export interface NativeAppUpgradeIntent {
  workspaceId: string;
  expectedCurrentDeploymentId: string;
  runtimeVersionId: string;
  idempotencyKey: string;
}

export interface CustomAgentUpgradeIntent {
  workspaceId: string;
  expectedCurrentDeploymentId: string;
  capabilityVersionId: string;
  idempotencyKey: string;
}

export interface WorkspaceRollbackIntent {
  workspaceId: string;
  expectedCurrentDeploymentId: string;
  targetDeploymentId: string;
  idempotencyKey: string;
}

interface UpgradeAgentPackageSummary {
  id: string;
  name?: string;
  status?: string;
}

interface UpgradeCapabilityVersionItem {
  id: string;
  packageId?: string;
  versionLabel?: string;
  status?: string;
  provenance?: string;
}

const VALID_SERVE_OPERATION_STATUSES = [
  "accepted",
  "running",
  "awaiting_confirmation",
  "succeeded",
  "failed",
  "needs_attention",
  "cancelled"
] as const;

const PENDING_SERVE_OPERATION_STATUSES = new Set([
  "accepted",
  "running",
  "awaiting_confirmation"
]);

function validateServeOperation(
  operation: WorkspaceOwnerOperationDTO | null | undefined,
  expectedKinds: readonly string[]
): WorkspaceOwnerOperationDTO {
  if (
    !operation ||
    operation.owner !== "serve" ||
    !expectedKinds.includes(operation.kind) ||
    !operation.operationId ||
    !VALID_SERVE_OPERATION_STATUSES.includes(operation.status as (typeof VALID_SERVE_OPERATION_STATUSES)[number])
  ) {
    throw new Error("invalid_app_upgrade_operation");
  }
  if (
    PENDING_SERVE_OPERATION_STATUSES.has(operation.status) &&
    (!Number.isInteger(operation.pollAfterSeconds) || operation.pollAfterSeconds! < 1 || operation.pollAfterSeconds! > 300)
  ) {
    throw new Error("invalid_app_upgrade_poll_interval");
  }
  return operation;
}

async function listAllUpgradePages<T>(basePath: string, signal?: AbortSignal): Promise<T[]> {
  const items: T[] = [];
  const seenCursors = new Set<string>();
  let cursor = "";
  do {
    const separator = basePath.includes("?") ? "&" : "?";
    const query = new URLSearchParams({ limit: "100" });
    if (cursor) query.set("cursor", cursor);
    const page = await getJson<{ items?: T[]; nextCursor?: string }>(`${basePath}${separator}${query.toString()}`, { signal });
    if (!page || !Array.isArray(page.items)) {
      throw new Error("invalid_upgrade_catalog_page");
    }
    items.push(...page.items);
    cursor = typeof page.nextCursor === "string" ? page.nextCursor.trim() : "";
    if (cursor && seenCursors.has(cursor)) {
      throw new Error("repeated_upgrade_catalog_cursor");
    }
    if (cursor) seenCursors.add(cursor);
  } while (cursor);
  return items;
}

// Both the current selection and all candidate releases come from their owners.
// No version is inferred from the original purchase or a mutable image tag.
export async function readNativeAppUpgradeContext(workspaceId: string, signal?: AbortSignal): Promise<NativeAppUpgradeContext> {
  const [releases, deploymentState] = await Promise.all([
    listApprovedRuntimeVersions(),
    readServeDeploymentState(workspaceId, signal)
  ]);
  return {
    currentDeploymentId: deploymentState.currentDeployment.id,
    currentDeployment: deploymentState.currentDeployment,
    releases: releases.filter((release) => release.status === "approved"),
    rollbackTargets: deploymentState.rollbackTargets
  };
}

async function readServeDeploymentState(
  workspaceId: string,
  signal?: AbortSignal
): Promise<{ currentDeployment: ServeDeploymentSummary; rollbackTargets: ServeDeploymentSummary[] }> {
  const page = await getJson<{ items: ServeDeploymentSummary[]; currentDeployment?: ServeDeploymentSummary }>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/deployments?limit=20`,
    { signal }
  );
  if (!page || !Array.isArray(page.items)) throw new Error("invalid_serve_deployment_page");
  // The owner's current selection is independent of history pagination. Never
  // derive a command predecessor from attempts or combine multiple page reads.
  const current = page.currentDeployment;
  if (!current || current.status !== "active") {
    throw new Error("当前没有唯一可升级的应用部署，请先确认原应用状态。");
  }
  if (current.workspaceId !== workspaceId || typeof current.id !== "string" || !current.id.trim()) {
    throw new Error("invalid_serve_deployment_identity");
  }

  const seenIds = new Set<string>();
  const rollbackTargets: ServeDeploymentSummary[] = [];
  for (const item of page.items) {
    if (
      item &&
      typeof item.id === "string" &&
      item.id.trim() &&
      item.id !== current.id &&
      item.workspaceId === workspaceId &&
      (item.status === "superseded" || item.status === "rolled_back") &&
      !seenIds.has(item.id)
    ) {
      seenIds.add(item.id);
      rollbackTargets.push(item);
    }
  }
  if (
    typeof current.previousDeploymentId === "string" &&
    current.previousDeploymentId.trim() &&
    current.previousDeploymentId !== current.id &&
    !seenIds.has(current.previousDeploymentId)
  ) {
    rollbackTargets.unshift({
      id: current.previousDeploymentId,
      workspaceId,
      status: "superseded"
    });
  }

  return { currentDeployment: current, rollbackTargets };
}

export async function listDeployableAgentCandidates(signal?: AbortSignal): Promise<DeployableAgentOption[]> {
  const [packages, versions] = await Promise.all([
    listAllUpgradePages<UpgradeAgentPackageSummary>("/api/v2/packages", signal),
    listAllUpgradePages<UpgradeCapabilityVersionItem>("/api/v2/capability-versions?status=ready", signal)
  ]);
  const packageNames = new Map<string, string>();
  for (const pkg of packages) {
    if (pkg && typeof pkg.id === "string" && pkg.id.trim()) {
      packageNames.set(pkg.id, (pkg.name || "").trim() || pkg.id);
    }
  }
  return versions
    .filter((item) => item && typeof item.id === "string" && item.id.trim() && item.status === "ready")
    .map((item) => {
      const packageId = (item.packageId || "").trim();
      const packageName = (packageId && packageNames.get(packageId)) || "我的智能体";
      const versionLabel = (item.versionLabel || "").trim() || item.id.slice(0, 12);
      return {
        id: item.id,
        packageId,
        packageName,
        versionLabel,
        provenance: item.provenance || "build"
      };
    });
}

// Replaying this exact intent resumes the same accepted replacement. An unknown
// response never changes its key, target release or expected predecessor.
export async function updateNativeDefaultApp(
  intent: NativeAppUpgradeIntent,
  csrfToken: string,
  signal?: AbortSignal
): Promise<WorkspaceOwnerOperationDTO> {
  if (!intent.workspaceId || !intent.expectedCurrentDeploymentId || !intent.runtimeVersionId || !intent.idempotencyKey || !csrfToken) {
    throw new Error("invalid_native_app_upgrade_intent");
  }
  const operation = await postJson<WorkspaceOwnerOperationDTO>(
    `/api/v2/workspaces/${encodeURIComponent(intent.workspaceId)}/update`,
    {
      applicationSelection: { kind: "opl_app", runtimeVersionId: intent.runtimeVersionId },
      expectedCurrentDeploymentId: intent.expectedCurrentDeploymentId
    },
    csrfToken,
    intent.idempotencyKey,
    WORKSPACE_REPLACEMENT_TIMEOUT_MS,
    signal
  );
  return validateServeOperation(operation, ["update_workspace"]);
}

export async function updateWorkspaceCustomAgent(
  intent: CustomAgentUpgradeIntent,
  csrfToken: string,
  signal?: AbortSignal
): Promise<WorkspaceOwnerOperationDTO> {
  if (!intent.workspaceId || !intent.expectedCurrentDeploymentId || !intent.capabilityVersionId || !intent.idempotencyKey || !csrfToken) {
    throw new Error("invalid_custom_agent_upgrade_intent");
  }
  const operation = await postJson<WorkspaceOwnerOperationDTO>(
    `/api/v2/workspaces/${encodeURIComponent(intent.workspaceId)}/update`,
    {
      applicationSelection: { kind: "agent", capabilityVersionId: intent.capabilityVersionId },
      expectedCurrentDeploymentId: intent.expectedCurrentDeploymentId
    },
    csrfToken,
    intent.idempotencyKey,
    WORKSPACE_REPLACEMENT_TIMEOUT_MS,
    signal
  );
  return validateServeOperation(operation, ["update_workspace"]);
}

export async function rollbackWorkspaceApplication(
  intent: WorkspaceRollbackIntent,
  csrfToken: string,
  signal?: AbortSignal
): Promise<WorkspaceOwnerOperationDTO> {
  if (!intent.workspaceId || !intent.expectedCurrentDeploymentId || !intent.targetDeploymentId || !intent.idempotencyKey || !csrfToken) {
    throw new Error("invalid_workspace_rollback_intent");
  }
  const operation = await postJson<WorkspaceOwnerOperationDTO>(
    `/api/v2/workspaces/${encodeURIComponent(intent.workspaceId)}/rollback`,
    {
      targetDeploymentId: intent.targetDeploymentId,
      expectedCurrentDeploymentId: intent.expectedCurrentDeploymentId
    },
    csrfToken,
    intent.idempotencyKey,
    WORKSPACE_REPLACEMENT_TIMEOUT_MS,
    signal
  );
  return validateServeOperation(operation, ["rollback_workspace"]);
}

export async function readServeReplacementOperation(
  operationId: string,
  signal?: AbortSignal
): Promise<WorkspaceOwnerOperationDTO> {
  if (!operationId.trim()) throw new Error("invalid_serve_operation_id");
  const operation = await getJson<WorkspaceOwnerOperationDTO>(
    `/api/v2/operations/serve/${encodeURIComponent(operationId)}`,
    { signal }
  );
  return validateServeOperation(operation, ["update_workspace", "rollback_workspace"]);
}
