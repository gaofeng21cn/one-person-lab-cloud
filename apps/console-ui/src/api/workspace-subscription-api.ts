import { getJson, putJson } from "./console-api.ts";
import type { OpenAPIOperation, OpenAPISubscription } from "./dtos.ts";

// Read model of the generated OpenAPI Subscription schema. Workspace remains the sole
// writer of accepted price, period, renewal and provenance facts.
export type WorkspaceSubscription = OpenAPISubscription;

export type UpdateWorkspaceRenewalSettingsRequest = {
  renewalMode: "manual" | "automatic";
  expectedRenewalSettingsVersion: string;
  automaticRenewalConsent?: true;
};

function nonnegativeInt64(value: unknown): value is string {
  return typeof value === "string" && /^(0|[1-9][0-9]{0,18})$/.test(value) && BigInt(value) <= 9223372036854775807n;
}

export async function getWorkspaceSubscription(workspaceId: string, signal?: AbortSignal): Promise<WorkspaceSubscription> {
  const value = await getJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/subscription`, { signal });
  const invalid = () => new Error("invalid_workspace_subscription");
  if (!value || typeof value !== "object" || Array.isArray(value)) throw invalid();
  const subscription = value as Record<string, unknown>;
  const ids = ["id", "workspaceId", "acceptedQuoteId", "legacyPurchaseId", "renewalOperationId", "renewalConsentId", "refundPolicyVersionId", "retentionPolicyVersionId", "currentPricePolicyVersionId"];
  const fields = [...ids, "currentPeriodStart", "currentPeriodEnd", "periodMonths", "status", "createdAt", "renewalMode", "renewalSettingsVersion", "version", "provenance", "refundTerms", "retentionTerms", "currentMonthlyUSDMicros", "periodDays", "dailyUSDMicros", "billingMode"];
  if (Object.keys(subscription).some((field) => !fields.includes(field)) || subscription.workspaceId !== workspaceId) throw invalid();
  for (const field of ["id", "workspaceId", "currentPeriodStart", "currentPeriodEnd", "createdAt", "status", "renewalMode", "provenance"]) {
    if (typeof subscription[field] !== "string" || !subscription[field].trim()) throw invalid();
  }
  for (const field of ids) {
    if (subscription[field] !== undefined && (typeof subscription[field] !== "string" || !subscription[field].trim() || subscription[field].length > 256)) throw invalid();
  }
  for (const field of ["currentPeriodStart", "currentPeriodEnd", "createdAt"]) {
    if (!Number.isFinite(Date.parse(subscription[field] as string))) throw invalid();
  }
  if (Date.parse(subscription.currentPeriodEnd as string) <= Date.parse(subscription.currentPeriodStart as string)
    || !Number.isInteger(subscription.periodMonths) || (subscription.periodMonths as number) < 1 || (subscription.periodMonths as number) > 2147483647
    || !nonnegativeInt64(subscription.renewalSettingsVersion) || !nonnegativeInt64(subscription.version)
    || !["pending", "active", "expired", "terminated"].includes(subscription.status as string)
    || !["quoted", "legacy_import"].includes(subscription.provenance as string)
    || !["manual", "automatic"].includes(subscription.renewalMode as string)) throw invalid();
  for (const field of ["refundTerms", "retentionTerms"]) {
    if (subscription[field] !== undefined && (typeof subscription[field] !== "string" || !subscription[field].trim())) throw invalid();
  }
  const price = subscription.currentMonthlyUSDMicros;
  const policy = subscription.currentPricePolicyVersionId;
  if ((price !== undefined && !nonnegativeInt64(price)) || (price === undefined) !== (policy === undefined)) throw invalid();
  if (subscription.periodDays !== undefined && (!Number.isInteger(subscription.periodDays) || (subscription.periodDays as number) < 1 || (subscription.periodDays as number) > 31)) throw invalid();
  if (subscription.dailyUSDMicros !== undefined && !nonnegativeInt64(subscription.dailyUSDMicros)) throw invalid();
  if (subscription.billingMode !== undefined && !["prepaid_monthly", "local_no_charge", "serverless_ceiling"].includes(subscription.billingMode as string)) throw invalid();
  if (subscription.provenance === "quoted") {
    if (price === undefined || subscription.legacyPurchaseId !== undefined
      || ["acceptedQuoteId", "refundPolicyVersionId", "retentionPolicyVersionId", "refundTerms", "retentionTerms"].some((field) => subscription[field] === undefined)) throw invalid();
  } else if (subscription.legacyPurchaseId === undefined || subscription.acceptedQuoteId !== undefined) throw invalid();
  if (subscription.renewalMode === "automatic" && subscription.renewalConsentId === undefined) throw invalid();
  return subscription as unknown as WorkspaceSubscription;
}

export async function updateWorkspaceRenewalSettings(
  workspaceId: string,
  body: UpdateWorkspaceRenewalSettingsRequest,
  csrfToken: string,
  idempotencyKey: string
): Promise<OpenAPIOperation> {
  if (!workspaceId.trim()
    || (body.renewalMode !== "manual" && body.renewalMode !== "automatic")
    || !nonnegativeInt64(body.expectedRenewalSettingsVersion)
    || (body.renewalMode === "automatic" ? body.automaticRenewalConsent !== true : body.automaticRenewalConsent !== undefined)) {
    throw new Error("invalid_renewal_settings_request");
  }
  const payload = body.renewalMode === "automatic"
    ? { renewalMode: "automatic", expectedRenewalSettingsVersion: body.expectedRenewalSettingsVersion, automaticRenewalConsent: true }
    : { renewalMode: "manual", expectedRenewalSettingsVersion: body.expectedRenewalSettingsVersion };
  const value = await putJson<unknown>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/subscription/renewal`,
    payload,
    csrfToken,
    idempotencyKey
  );
  const invalid = () => new Error("invalid_renewal_settings_operation");
  if (!value || typeof value !== "object" || Array.isArray(value)) throw invalid();
  const operation = value as Record<string, unknown>;
  const text = (v: unknown) => typeof v === "string" && v.trim() !== "";
  if (!text(operation.operationId) || operation.owner !== "workspace" || operation.kind !== "update_renewal_settings"
    || !text(operation.status) || !text(operation.stage)) {
    throw invalid();
  }
  return operation as unknown as OpenAPIOperation;
}
