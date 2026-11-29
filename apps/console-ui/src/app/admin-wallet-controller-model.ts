import type {
  AdminWalletAdjustmentOperationDTO,
  AdminWalletAdjustmentRequest,
  AdminWalletOperationDTO,
  AdminWalletOperationPageDTO
} from "../api/dtos.ts";

// The administrator's balance-change decisions.
//
// The Gateway owner owns the money. The Console sends the owner's command and
// shows the owner's own answer: it never derives a balance, a status or a
// receipt of its own, and it never moves money by writing anything but that
// command.

// The published contract bounds the reason the owner records with the command,
// so the Console refuses a longer one rather than asking the owner to store a
// fact the contract cannot describe.
export const walletAdjustmentReasonLimit = 1024;

// The kinds the owner accepts for an administrator-initiated balance change.
// They are distinct from a Workspace obligation kind, so an administrator
// action can never be read as a purchase or as a deletion refund.
export const adminWalletAdjustmentKinds = ["recharge", "debit", "business_refund"] as const;

export type AdminWalletAdjustmentKind = (typeof adminWalletAdjustmentKinds)[number];

export interface AdminWalletAdjustmentIntent {
  readonly tenantId: string;
  readonly input: AdminWalletAdjustmentRequest;
  readonly idempotencyKey: string;
}

/**
 * The reason is required by the contract, and it is bounded.
 */
export function walletAdjustmentReasonValid(reason: string): boolean {
  const trimmed = reason.trim();
  if (!trimmed) return false;
  return [...trimmed].length <= walletAdjustmentReasonLimit;
}

/**
 * Renders the administrator's decimal amount as the exact USD micros the
 * owner's command carries.
 *
 * The conversion is exact: an amount with more than six fractional digits, a
 * non-positive amount or an amount the contract cannot describe is refused
 * rather than rounded into a different amount of money. The owner refuses a
 * non-positive amount and an amount above the signed 64-bit range anyway.
 */
export function usdAmountToMicros(value: string): string | null {
  const normalized = value.trim();
  if (!/^(?:0|[1-9][0-9]*)(?:\.[0-9]{1,6})?$/.test(normalized)) return null;
  const [whole, fraction = ""] = normalized.split(".");
  const micros = BigInt(whole) * 1_000_000n + BigInt(fraction.padEnd(6, "0"));
  if (micros <= 0n) return null;
  if (micros > 9223372036854775807n) return null;
  return micros.toString();
}

/**
 * Builds the owner's command body. A business refund names the original
 * charge it refunds; the other kinds must not name one, because the owner
 * refuses an amount that is not a refund of a confirmed charge.
 */
export function adminWalletAdjustmentBody(
  kind: AdminWalletAdjustmentKind,
  amountMicros: string,
  reason: string,
  originalChargeOperationId = ""
): AdminWalletAdjustmentRequest | null {
  if (!adminWalletAdjustmentKinds.includes(kind)) return null;
  if (!/^[1-9][0-9]*$/.test(amountMicros)) return null;
  const trimmedReason = reason.trim();
  if (!walletAdjustmentReasonValid(trimmedReason)) return null;
  const original = originalChargeOperationId.trim();
  if (kind === "business_refund") {
    if (!original) return null;
    return { kind, amountUSDMicros: amountMicros, reason: trimmedReason, originalChargeOperationId: original };
  }
  if (original) return null;
  return { kind, amountUSDMicros: amountMicros, reason: trimmedReason };
}

export function sameAdminWalletAdjustmentInput(left: AdminWalletAdjustmentRequest, right: AdminWalletAdjustmentRequest): boolean {
  return left.kind === right.kind
    && left.amountUSDMicros === right.amountUSDMicros
    && left.reason.trim() === right.reason.trim()
    && (left.originalChargeOperationId ?? "") === (right.originalChargeOperationId ?? "");
}

/**
 * Reuses the idempotency key of an unchanged command, so a retried command is
 * the owner's own replay rather than a second balance change.
 */
export function resolveAdminWalletAdjustmentIntent(
  current: AdminWalletAdjustmentIntent | null,
  tenantId: string,
  input: AdminWalletAdjustmentRequest,
  createIdempotencyKey: () => string
): AdminWalletAdjustmentIntent {
  if (current && current.tenantId === tenantId && sameAdminWalletAdjustmentInput(current.input, input)) {
    return current;
  }
  return { tenantId, input, idempotencyKey: createIdempotencyKey() };
}

/**
 * The owner's own outcome for one balance change.
 *
 * `succeeded` is the owner's confirmation that the balance moved. `failed` is
 * its refusal. `needs_attention` is a balance change whose external outcome
 * was never observed, and every other status is a command that is still open.
 */
export type AdminWalletAdjustmentOutcome = "succeeded" | "failed" | "needs_attention" | "pending";

export function adminWalletAdjustmentOutcome(operation: AdminWalletAdjustmentOperationDTO): AdminWalletAdjustmentOutcome {
  if (operation.status === "succeeded") return "succeeded";
  if (operation.status === "failed") return "failed";
  if (operation.status === "needs_attention") return "needs_attention";
  return "pending";
}

/**
 * The owner's own terminal Operation confirms the command: it names the Tenant
 * the command was about and reports the balance change as succeeded. An
 * Operation that says anything else is not a confirmation.
 */
export function adminWalletAdjustmentCommandConfirmed(
  operation: AdminWalletAdjustmentOperationDTO,
  tenantId: string
): boolean {
  return Boolean(operation?.operationId?.trim())
    && operation.owner === "gateway"
    && operation.kind === "wallet_adjustment"
    && operation.resourceId === tenantId
    && operation.status === "succeeded";
}

/**
 * The owner's own record of one balance change.
 *
 * The owner's wallet operation row is the durable fact: the operation id is the
 * wallet operation's own id, so the row the owner lists is the same fact the
 * command answered with. A row that names another operation is not this
 * command's record.
 */
export function adminWalletRecordForOperation(
  page: AdminWalletOperationPageDTO | null,
  operationId: string
): AdminWalletOperationDTO | null {
  if (!page || !operationId.trim()) return null;
  return page.items.find((item) => item.id === operationId) ?? null;
}

/**
 * The owner's own outcome for one balance change, read from its wallet
 * operation row. A confirmed row means the owner observed the money move; an
 * unknown row means the outcome was never observed and stays unknown.
 */
export function adminWalletRecordOutcome(record: AdminWalletOperationDTO): "confirmed" | "rejected" | "unknown" | "requested" {
  if (record.status === "confirmed") return "confirmed";
  if (record.status === "rejected") return "rejected";
  if (record.status === "unknown") return "unknown";
  return "requested";
}
