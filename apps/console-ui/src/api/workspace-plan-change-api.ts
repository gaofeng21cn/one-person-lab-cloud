import { getJson, postJson } from "./console-api.ts";
import type {
  OpenAPICancelPlanChangeRequest,
  OpenAPIOperation,
  OpenAPIPlanChange,
  OpenAPIPlanChangeCalculation,
  OpenAPIPlanChangePage,
  OpenAPIQuote
} from "./dtos.ts";

// Workspace owns plan-change execution, scheduled period obligations and
// cancellation CAS; Resource Catalog owns resize quote calculation. The browser
// submits no calculated proration or dates of its own.

export type WorkspaceResizeQuoteRequest = {
  workspaceId: string;
  computePlanId: string;
  storagePlanId: string;
};

export type WorkspaceResizeQuote = OpenAPIQuote & {
  purpose: "resize";
  workspaceId: string;
  planChangeCalculation: OpenAPIPlanChangeCalculation;
};

const planChangeKinds = new Set(["upgrade_immediate", "downgrade_next_period"]);
const planChangeStatuses = new Set([
  "requested",
  "scheduled",
  "awaiting_payment",
  "applying",
  "applied",
  "failed",
  "needs_attention",
  "cancelled"
]);
const chargeStatuses = new Set(["not_required", "not_requested", "requested", "confirmed", "rejected", "unknown"]);
const observationResults = new Set(["confirmed", "rejected", "unknown"]);
const deliveryOutcomes = new Set(["pending", "applied", "failed", "unknown"]);
const resourceOutcomes = new Set(["unchanged", "target_confirmed", "restored", "irreversible_residual", "unknown"]);
const runtimeRequirements = new Set(["required", "not_applicable"]);
const requirementValidations = new Set(["valid", "at_risk", "not_checked"]);

function text(value: unknown): value is string {
  return typeof value === "string" && value.trim() !== "";
}

function optionalText(value: unknown): boolean {
  return value === undefined || text(value);
}

function nonnegativeInt64(value: unknown): value is string {
  return typeof value === "string" && /^(0|[1-9][0-9]{0,18})$/.test(value) && BigInt(value) <= 9223372036854775807n;
}

function instant(value: unknown): number | undefined {
  if (typeof value !== "string" || !value.trim()) return undefined;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : undefined;
}

function optionalInstant(value: unknown): boolean {
  return value === undefined || instant(value) !== undefined;
}

function asObject(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function validateCalculation(
  value: unknown,
  computePlanId: string,
  storagePlanId: string,
  quoteTotalUSDMicros: string
): boolean {
  const calc = asObject(value);
  if (!calc) return false;
  if (calc.policyVersion !== "workspace-plan-change-v1" || !planChangeKinds.has(String(calc.kind ?? ""))) {
    return false;
  }
  for (const field of [
    "transitionId", "sourceSubscriptionId", "sourcePeriodId",
    "sourceComputePlanId", "sourceStoragePlanId",
    "targetComputePlanId", "targetStoragePlanId",
    "sourcePricePolicyVersionId", "targetPricePolicyVersionId",
    "executionPlanId", "executionPlanDigest", "sourceFinancialSnapshotDigest"
  ]) {
    if (!text(calc[field])) return false;
  }
  if (calc.targetComputePlanId !== computePlanId || calc.targetStoragePlanId !== storagePlanId) {
    return false;
  }
  for (const field of [
    "sourceSubscriptionVersion", "quoteAtMilliseconds",
    "periodStartMilliseconds", "periodEndMilliseconds"
  ]) {
    if (!nonnegativeInt64(calc[field])) return false;
  }
  for (const field of ["sourceMonthlyUSDMicros", "targetMonthlyUSDMicros", "chargeUSDMicros"]) {
    if (!nonnegativeInt64(calc[field])) return false;
  }
  for (const field of ["quoteAt", "periodStart", "periodEnd", "plannedEffectiveAt"]) {
    if (instant(calc[field]) === undefined) return false;
  }
  if (calc.kind === "upgrade_immediate") {
    if (calc.chargeUSDMicros !== quoteTotalUSDMicros) return false;
    if (calc.upgradeProration !== undefined) {
      const proration = asObject(calc.upgradeProration);
      if (!proration || !nonnegativeInt64(proration.periodMilliseconds) || !nonnegativeInt64(proration.remainingMilliseconds)
        || !nonnegativeInt64(proration.priceDeltaUSDMicros) || proration.rounding !== "ceil_once_usd_micro") {
        return false;
      }
    }
  } else {
    if (calc.chargeUSDMicros !== "0") return false;
    const nextPeriod = asObject(calc.nextPeriod);
    if (!nextPeriod || instant(nextPeriod.periodStart) === undefined || instant(nextPeriod.periodEnd) === undefined
      || !nonnegativeInt64(nextPeriod.totalUSDMicros) || !text(nextPeriod.pricePolicyVersionId)) {
      return false;
    }
    if (quoteTotalUSDMicros !== "0" && quoteTotalUSDMicros !== nextPeriod.totalUSDMicros) {
      return false;
    }
  }
  return true;
}

function validatePlanChange(value: unknown, expectedWorkspaceId: string, expectedPlanChangeId?: string): OpenAPIPlanChange {
  const invalid = () => new Error("invalid_workspace_plan_change");
  const pc = asObject(value);
  if (!pc) throw invalid();
  if (!text(pc.id) || pc.workspaceId !== expectedWorkspaceId) throw invalid();
  if (expectedPlanChangeId !== undefined && pc.id !== expectedPlanChangeId) throw invalid();
  if (!planChangeKinds.has(String(pc.kind ?? "")) || !planChangeStatuses.has(String(pc.status ?? ""))) throw invalid();
  if (pc.policyVersion !== "workspace-plan-change-v1") throw invalid();
  for (const field of [
    "sourceComputePlanId", "sourceStoragePlanId",
    "targetComputePlanId", "targetStoragePlanId",
    "sourcePricePolicyVersionId", "targetPricePolicyVersionId",
    "sourceSubscriptionId", "sourcePeriodId", "quoteId", "operationId",
    "executionPlanId", "executionPlanDigest", "sourceFinancialSnapshotDigest"
  ]) {
    if (!text(pc[field])) throw invalid();
  }
  for (const field of [
    "executionOperationId", "cancellationOperationId", "chargeOperationId",
    "nextPeriodObligationId", "nextPeriodChargeOperationId", "errorCode", "riskCode"
  ]) {
    if (!optionalText(pc[field])) throw invalid();
  }
  for (const field of [
    "sourceSubscriptionVersion", "scheduleVersion",
    "quoteAtMilliseconds", "periodStartMilliseconds", "periodEndMilliseconds"
  ]) {
    if (!nonnegativeInt64(pc[field])) throw invalid();
  }
  for (const field of ["sourceMonthlyUSDMicros", "targetMonthlyUSDMicros", "chargeUSDMicros"]) {
    if (!nonnegativeInt64(pc[field])) throw invalid();
  }
  if (pc.nextPeriodChargeUSDMicros !== undefined && !nonnegativeInt64(pc.nextPeriodChargeUSDMicros)) throw invalid();
  for (const field of ["quoteAt", "periodStart", "periodEnd", "plannedEffectiveAt", "createdAt", "updatedAt"]) {
    if (instant(pc[field]) === undefined) throw invalid();
  }
  for (const field of ["appliedAt", "nextPeriodStart", "nextPeriodEnd", "lastValidatedAt"]) {
    if (!optionalInstant(pc[field])) throw invalid();
  }
  if (!chargeStatuses.has(String(pc.chargeStatus ?? ""))
    || (pc.nextPeriodChargeStatus !== undefined && !chargeStatuses.has(String(pc.nextPeriodChargeStatus)))
    || !observationResults.has(String(pc.observationResult ?? ""))
    || !deliveryOutcomes.has(String(pc.deliveryOutcome ?? ""))
    || !resourceOutcomes.has(String(pc.resourceOutcome ?? ""))
    || !runtimeRequirements.has(String(pc.runtimeReadbackRequirement ?? ""))
    || !requirementValidations.has(String(pc.currentRequirementValidation ?? ""))
    || typeof pc.cancellable !== "boolean") {
    throw invalid();
  }
  if (pc.kind === "downgrade_next_period" && (pc.chargeUSDMicros !== "0" || pc.chargeStatus !== "not_required")) {
    throw invalid();
  }
  if (pc.refundOperationIds !== undefined) {
    if (!Array.isArray(pc.refundOperationIds) || !pc.refundOperationIds.every((item) => text(item))) {
      throw invalid();
    }
  }
  return {
    ...(pc as unknown as OpenAPIPlanChange),
    refundOperationIds: Array.isArray(pc.refundOperationIds) ? (pc.refundOperationIds as string[]) : []
  };
}

export function resizeQuoteRequest(input: WorkspaceResizeQuoteRequest) {
  return {
    purpose: "resize" as const,
    workspaceId: input.workspaceId,
    computePlanId: input.computePlanId,
    storagePlanId: input.storagePlanId,
    modelSelections: [],
    periodMonths: 1 as const
  };
}

export async function createWorkspaceResizeQuote(
  input: WorkspaceResizeQuoteRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<WorkspaceResizeQuote> {
  const value = await postJson<unknown>("/api/v2/quotes", resizeQuoteRequest(input), csrfToken, idempotencyKey);
  const invalid = () => new Error("invalid_workspace_resize_quote");
  const quote = asObject(value);
  if (!quote) throw invalid();
  if (!text(quote.id) || quote.purpose !== "resize" || quote.workspaceId !== input.workspaceId
    || quote.computePlanId !== input.computePlanId || quote.storagePlanId !== input.storagePlanId
    || quote.periodMonths !== 1 || quote.status !== "offered"
    || !Array.isArray(quote.modelSelections) || quote.modelSelections.length !== 0
    || !Array.isArray(quote.lineItems)
    || !nonnegativeInt64(quote.totalUSDMicros)
    || !nonnegativeInt64(quote.sourceSubscriptionVersion)
    || !text(quote.pricePolicyVersionId) || !text(quote.refundPolicyVersionId) || !text(quote.retentionPolicyVersionId)
    || !text(quote.refundTerms) || !text(quote.retentionTerms) || !text(quote.expectedInterruption)
    || !runtimeRequirements.has(String(quote.runtimeReadbackRequirement ?? ""))
    || instant(quote.periodStart) === undefined || instant(quote.periodEnd) === undefined
    || instant(quote.expiresAt) === undefined || instant(quote.createdAt) === undefined) {
    throw invalid();
  }
  if (!validateCalculation(
    quote.planChangeCalculation,
    input.computePlanId,
    input.storagePlanId,
    quote.totalUSDMicros
  )) {
    throw invalid();
  }
  return quote as unknown as WorkspaceResizeQuote;
}

export async function resizeWorkspace(
  workspaceId: string,
  quoteId: string,
  csrfToken: string,
  idempotencyKey: string
): Promise<OpenAPIOperation> {
  if (!text(workspaceId) || !text(quoteId)) throw new Error("invalid_workspace_resize_request");
  const value = await postJson<unknown>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/resize`,
    { quoteId },
    csrfToken,
    idempotencyKey,
    60_000
  );
  const invalid = () => new Error("invalid_workspace_resize_operation");
  const operation = asObject(value);
  if (!operation || !text(operation.operationId) || operation.owner !== "workspace"
    || operation.kind !== "resize_workspace" || !text(operation.resourceId)
    || !text(operation.status) || !text(operation.stage)) {
    throw invalid();
  }
  return operation as unknown as OpenAPIOperation;
}

export async function listWorkspacePlanChanges(
  workspaceId: string,
  options: { cursor?: string; limit?: number; signal?: AbortSignal } = {}
): Promise<OpenAPIPlanChangePage> {
  if (!text(workspaceId)) throw new Error("invalid_workspace_plan_change_page");
  const query = new URLSearchParams();
  if (options.cursor) query.set("cursor", options.cursor);
  if (options.limit !== undefined) query.set("limit", String(options.limit));
  const value = await getJson<unknown>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/plan-changes${query.size ? `?${query}` : ""}`,
    { signal: options.signal }
  );
  const invalid = () => new Error("invalid_workspace_plan_change_page");
  const page = asObject(value);
  if (!page || !Array.isArray(page.items) || !optionalText(page.nextCursor)) throw invalid();
  let items: OpenAPIPlanChange[];
  try {
    items = page.items.map((item) => validatePlanChange(item, workspaceId));
  } catch {
    throw invalid();
  }
  return {
    items,
    ...(page.nextCursor !== undefined ? { nextCursor: page.nextCursor as string } : {})
  };
}

export async function getWorkspacePlanChange(
  workspaceId: string,
  planChangeId: string,
  signal?: AbortSignal
): Promise<OpenAPIPlanChange> {
  if (!text(workspaceId) || !text(planChangeId)) throw new Error("invalid_workspace_plan_change");
  const value = await getJson<unknown>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/plan-changes/${encodeURIComponent(planChangeId)}`,
    { signal }
  );
  return validatePlanChange(value, workspaceId, planChangeId);
}

export async function cancelWorkspacePlanChange(
  workspaceId: string,
  planChangeId: string,
  body: OpenAPICancelPlanChangeRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<OpenAPIOperation> {
  if (!text(workspaceId) || !text(planChangeId) || !nonnegativeInt64(body.expectedScheduleVersion) || !text(body.reason)) {
    throw new Error("invalid_cancel_plan_change_request");
  }
  const value = await postJson<unknown>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/plan-changes/${encodeURIComponent(planChangeId)}/cancel`,
    { expectedScheduleVersion: body.expectedScheduleVersion, reason: body.reason.trim() },
    csrfToken,
    idempotencyKey
  );
  const invalid = () => new Error("invalid_cancel_plan_change_operation");
  const operation = asObject(value);
  if (!operation || !text(operation.operationId) || operation.owner !== "workspace"
    || operation.kind !== "cancel_plan_change" || operation.resourceId !== planChangeId
    || !text(operation.status) || !text(operation.stage)) {
    throw invalid();
  }
  return operation as unknown as OpenAPIOperation;
}
