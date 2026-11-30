import { getJson } from "./console-api.ts";
import type {
  OpenAPITenantTransactionTrend,
  OpenAPIWalletOperation,
  OpenAPIWorkspaceTransactionTrend,
  OpenAPIWorkspaceTransactionTrendDay
} from "./dtos.ts";

// Projection of the generated OpenAPI Gateway WalletOperation contract. Gateway remains
// the record owner; the browser never recomputes settlement from these pages.
export type WorkspaceTransaction = Omit<OpenAPIWalletOperation, "workspaceId"> & {
  workspaceId: string;
};

export interface WorkspaceTransactionPage {
  items: WorkspaceTransaction[];
  nextCursor?: string;
}

export type TenantTransaction = OpenAPIWalletOperation;

export interface TenantTransactionPage {
  items: TenantTransaction[];
  nextCursor?: string;
}

const VALID_WALLET_KINDS = new Set(["charge", "refund", "recharge", "debit", "business_refund", "stop_refund"]);
const VALID_WALLET_STATUSES = new Set(["requested", "confirmed", "rejected", "unknown"]);
const OPTIONAL_TX_STRING_FIELDS = [
  "purpose",
  "originalChargeOperationId",
  "externalReference",
  "receiptId",
  "errorCode",
  "planChangeId",
  "coverageStart",
  "coverageEnd",
  "actorId",
  "reason"
] as const;

function decodeWalletOperationPage(value: unknown, requiredWorkspaceId?: string, errorCode = "invalid_workspace_transactions"): TenantTransactionPage {
  const invalid = () => new Error(errorCode);
  if (!value || typeof value !== "object" || Array.isArray(value)) throw invalid();
  const page = value as Record<string, unknown>;
  if (!Array.isArray(page.items) || (page.nextCursor !== undefined && (typeof page.nextCursor !== "string" || !page.nextCursor.trim()))) throw invalid();
  const ids = new Set<string>();
  const items = page.items.map((raw) => {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw invalid();
    const item = raw as Record<string, unknown>;
    if (typeof item.id !== "string" || !item.id || ids.has(item.id)
      || !VALID_WALLET_KINDS.has(String(item.kind))
      || !VALID_WALLET_STATUSES.has(String(item.status))
      || typeof item.amountUSDMicros !== "string" || !/^[1-9]\d{0,18}$/.test(item.amountUSDMicros) || BigInt(item.amountUSDMicros) > 9223372036854775807n
      || typeof item.createdAt !== "string" || !Number.isFinite(Date.parse(item.createdAt))
      || typeof item.updatedAt !== "string" || !Number.isFinite(Date.parse(item.updatedAt))) throw invalid();
    if (requiredWorkspaceId !== undefined) {
      if (item.workspaceId !== requiredWorkspaceId) throw invalid();
    } else if (item.workspaceId !== undefined && (typeof item.workspaceId !== "string" || !item.workspaceId)) {
      throw invalid();
    }
    for (const field of OPTIONAL_TX_STRING_FIELDS) {
      if (item[field] !== undefined && (typeof item[field] !== "string" || !item[field])) throw invalid();
    }
    ids.add(item.id);
    return item as unknown as TenantTransaction;
  });
  return { items, ...(typeof page.nextCursor === "string" ? { nextCursor: page.nextCursor } : {}) };
}

export function decodeWorkspaceTransactions(value: unknown, workspaceId: string): WorkspaceTransactionPage {
  return decodeWalletOperationPage(value, workspaceId, "invalid_workspace_transactions") as WorkspaceTransactionPage;
}

export function decodeTenantTransactions(value: unknown): TenantTransactionPage {
  return decodeWalletOperationPage(value, undefined, "invalid_tenant_transactions");
}

export async function getWorkspaceTransactions(workspaceId: string, cursor: string, signal: AbortSignal): Promise<WorkspaceTransactionPage> {
  const query = new URLSearchParams({ limit: "25" });
  if (cursor) query.set("cursor", cursor);
  const page = decodeWorkspaceTransactions(await getJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/transactions?${query}`, { signal }), workspaceId);
  if (cursor && page.nextCursor === cursor) throw new Error("repeated_workspace_transaction_cursor");
  return page;
}

export async function getTenantTransactions(cursor = "", signal?: AbortSignal, limit = 25): Promise<TenantTransactionPage> {
  const query = new URLSearchParams({ limit: String(limit) });
  if (cursor) query.set("cursor", cursor);
  const page = decodeTenantTransactions(await getJson<unknown>(`/api/v2/tenant/transactions?${query}`, { signal }));
  if (cursor && page.nextCursor === cursor) throw new Error("repeated_tenant_transaction_cursor");
  return page;
}

export type WorkspaceTransactionTrendDay = OpenAPIWorkspaceTransactionTrendDay;
export type WorkspaceTransactionTrend = OpenAPIWorkspaceTransactionTrend;
export type TenantTransactionTrend = OpenAPITenantTransactionTrend;

function validTrendAmount(value: unknown): value is string {
  return typeof value === "string" && /^(0|[1-9]\d{0,18})$/.test(value) && BigInt(value) <= 9223372036854775807n;
}

function decodeTransactionTrendBody(
  value: unknown,
  scopeKey: "workspaceId" | "tenantId",
  expectedId: string | undefined,
  errorCode: string
): Record<string, unknown> {
  const invalid = () => new Error(errorCode);
  if (!value || typeof value !== "object" || Array.isArray(value)) throw invalid();
  const trend = value as Record<string, unknown>;
  const scopeVal = trend[scopeKey];
  if (typeof scopeVal !== "string" || !scopeVal || (expectedId !== undefined && scopeVal !== expectedId)) throw invalid();
  if (typeof trend.periodStart !== "string" || typeof trend.periodEnd !== "string" || !Array.isArray(trend.days) || trend.days.length !== 14) throw invalid();
  const start = Date.parse(trend.periodStart), end = Date.parse(trend.periodEnd);
  const dayMillis = 86_400_000;
  if (!Number.isFinite(start) || !Number.isFinite(end) || start % dayMillis !== 0 || end < start + 13 * dayMillis || end >= start + 14 * dayMillis) throw invalid();
  for (const field of ["unknownChargeUSDMicros", "unknownRefundUSDMicros", "requestedChargeUSDMicros", "requestedRefundUSDMicros"]) {
    if (!validTrendAmount(trend[field])) throw invalid();
  }
  for (const [index, raw] of trend.days.entries()) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw invalid();
    const day = raw as Record<string, unknown>;
    if (day.date !== new Date(start + index * dayMillis).toISOString().slice(0, 10) || !validTrendAmount(day.confirmedChargeUSDMicros) || !validTrendAmount(day.confirmedRefundUSDMicros)) throw invalid();
  }
  return trend;
}

export function decodeWorkspaceTransactionTrend(value: unknown, workspaceId: string): WorkspaceTransactionTrend {
  return decodeTransactionTrendBody(value, "workspaceId", workspaceId, "invalid_workspace_transaction_trend") as unknown as WorkspaceTransactionTrend;
}

export function decodeTenantTransactionTrend(value: unknown): TenantTransactionTrend {
  return decodeTransactionTrendBody(value, "tenantId", undefined, "invalid_tenant_transaction_trend") as unknown as TenantTransactionTrend;
}

export async function getWorkspaceTransactionTrend(workspaceId: string, signal: AbortSignal): Promise<WorkspaceTransactionTrend> {
  return decodeWorkspaceTransactionTrend(await getJson<unknown>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/transactions/trend`, { signal }), workspaceId);
}

export async function getTenantTransactionTrend(signal?: AbortSignal): Promise<TenantTransactionTrend> {
  return decodeTenantTransactionTrend(await getJson<unknown>("/api/v2/tenant/transactions/trend", { signal }));
}

export interface WorkspaceFinancialReceipt {
  workspaceId: string;
  receipt: { id: string; kind: string; owner: string; outcome: string; evidenceSummary: string; createdAt: string };
  walletOperation: WorkspaceTransaction;
  quote: { id: string; totalUSDMicros: string; lineItems: { kind: string; amountUSDMicros: string }[] };
  evidenceDigest: string;
}

export async function getWorkspaceFinancialReceipt(workspaceId: string, transaction: WorkspaceTransaction, signal: AbortSignal): Promise<WorkspaceFinancialReceipt> {
  const raw = await getJson<WorkspaceFinancialReceipt>(`/api/v2/workspaces/${encodeURIComponent(workspaceId)}/financial-receipts/${encodeURIComponent(transaction.receiptId || "")}`, { signal });
  if (raw?.workspaceId !== workspaceId || raw.receipt?.id !== transaction.receiptId || raw.receipt?.kind !== "wallet_action"
    || raw.receipt.outcome !== "confirmed" || typeof raw.receipt.evidenceSummary !== "string" || !Number.isFinite(Date.parse(raw.receipt.createdAt))
    || raw.walletOperation?.id !== transaction.id || raw.walletOperation.workspaceId !== workspaceId || raw.walletOperation.receiptId !== transaction.receiptId
    || raw.walletOperation.amountUSDMicros !== transaction.amountUSDMicros || raw.walletOperation.status !== "confirmed"
    || !raw.quote?.id || raw.quote.totalUSDMicros !== transaction.amountUSDMicros || !Array.isArray(raw.quote.lineItems)
    || raw.quote.lineItems.some((line) => !line || typeof line.kind !== "string" || !validTrendAmount(line.amountUSDMicros))
    || !/^sha256:[0-9a-f]{64}$/.test(raw.evidenceDigest)) throw new Error("invalid_workspace_financial_receipt");
  return raw;
}
