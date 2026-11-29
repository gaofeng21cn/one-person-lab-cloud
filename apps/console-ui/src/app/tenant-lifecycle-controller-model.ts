import type { AdminTenantDTO, TenantLifecycleOperationDTO } from "../api/dtos.ts";

// The administrator's tenant lifecycle decisions.
//
// A personal customer owns exactly one Tenant, so the Tenant's status is the
// customer's account status. The Console never decides that status itself: it
// reads it from the Tenant owner and offers only the command the owner will
// accept for the status it just read.

// The reason the owner records with the command. The published contract bounds
// it, so the Console refuses a longer one rather than asking the owner to store
// a fact the contract cannot describe.
export const tenantLifecycleReasonLimit = 1024;

export type TenantLifecycleAction = "suspend" | "reenable";

export interface TenantLifecycleIntent {
  readonly tenantId: string;
  readonly action: TenantLifecycleAction;
  readonly reason: string;
  readonly idempotencyKey: string;
}

/**
 * The command the owner accepts for a Tenant in the given status. A Tenant
 * that is deleting or deleted has no lifecycle command, so the Console offers
 * none rather than a command the owner would refuse.
 */
export function tenantLifecycleAction(status: string): TenantLifecycleAction | "" {
  if (status === "active") return "suspend";
  if (status === "suspended") return "reenable";
  return "";
}

/** The reason is required by the contract, and it is bounded. */
export function tenantLifecycleReasonValid(reason: string): boolean {
  const trimmed = reason.trim();
  if (!trimmed) return false;
  return [...trimmed].length <= tenantLifecycleReasonLimit;
}

export function sameTenantLifecycleIntent(left: TenantLifecycleIntent, right: TenantLifecycleIntent): boolean {
  return left.tenantId === right.tenantId
    && left.action === right.action
    && left.reason.trim() === right.reason.trim();
}

/**
 * Reuses the idempotency key of an unchanged command, so a retried command is
 * the owner's own replay rather than a second write.
 */
export function resolveTenantLifecycleIntent(
  current: TenantLifecycleIntent | null,
  tenantId: string,
  action: TenantLifecycleAction,
  reason: string,
  createIdempotencyKey: () => string
): TenantLifecycleIntent {
  const intent: TenantLifecycleIntent = { tenantId, action, reason: reason.trim(), idempotencyKey: "" };
  if (current && sameTenantLifecycleIntent(current, intent)) return current;
  return { ...intent, idempotencyKey: createIdempotencyKey() };
}

/** The row the administrator sees: the owner's own Tenant facts, nothing more. */
export function tenantLifecycleRow(tenant: AdminTenantDTO): { id: string; name: string; status: string } {
  return { id: tenant.id, name: tenant.name, status: tenant.status };
}

/**
 * The owner's own terminal Operation confirms the command: it names the Tenant
 * the command was about and reports the command as succeeded. An Operation that
 * says anything else is not a confirmation.
 */
export function tenantLifecycleCommandConfirmed(operation: TenantLifecycleOperationDTO, tenantId: string): boolean {
  return Boolean(operation?.operationId?.trim())
    && operation.resourceId === tenantId
    && operation.status === "succeeded";
}
