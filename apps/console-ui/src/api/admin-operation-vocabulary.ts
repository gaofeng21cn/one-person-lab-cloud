// The contract's own vocabulary for one owner Operation.
//
// The published contract is the source of truth for these values.
// `tests/ui/admin-operation-vocabulary.test.ts` compares this list with the
// contract value by value, so a contract that gains an owner, a kind, a status
// or an observation turns this list red instead of silently refusing a legal
// operation in the Console.
//
// The kinds are a closed vocabulary too: the contract names every operation
// kind it publishes, so the Console refuses a kind it cannot describe rather
// than rendering it as an unknown step.

export const adminOperationOwners = [
  "tenant",
  "capability",
  "build",
  "workspace",
  "runtime_control",
  "fabric",
  "gateway",
  "resource_catalog",
  "serve"
] as const;

export const adminOperationKinds = [
  "complete_upload",
  "build",
  "delete_capability_version",
  "create_workspace",
  "update_models",
  "update_workspace",
  "rollback_workspace",
  "resize_workspace",
  "renew_workspace",
  "revive_workspace",
  "stop_workspace",
  "start_workspace",
  "archive_workspace",
  "restore_workspace",
  "delete_workspace",
  "create_tenant",
  "bind_tenant_wallet",
  "suspend_tenant",
  "delete_tenant",
  "restore_tenant",
  "revoke_key",
  "reconcile",
  "adopt_workspace",
  "resource_provision",
  "resource_resize",
  "resource_renew",
  "resource_suspend",
  "resource_resume",
  "resource_delete",
  "runtime_deploy",
  "runtime_reload",
  "runtime_retire",
  "reenable_tenant",
  "migration",
  "update_renewal_settings",
  "apply_scheduled_plan_change",
  "cancel_plan_change",
  "compensate_plan_change",
  "refund_supplement_on_delete",
  "wallet_adjustment",
  "provision_account"
] as const;

export const adminOperationStatuses = [
  "accepted",
  "running",
  "awaiting_confirmation",
  "succeeded",
  "failed",
  "needs_attention",
  "cancelled"
] as const;

export const adminOperationObservations = [
  "confirmed",
  "rejected",
  "unknown"
] as const;
