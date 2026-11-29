import assert from "node:assert/strict";
import test from "node:test";

import type {
  AdminWalletAdjustmentOperationDTO,
  AdminWalletOperationDTO
} from "../../apps/console-ui/src/api/dtos.ts";
import {
  adminWalletAdjustmentBody,
  adminWalletAdjustmentCommandConfirmed,
  adminWalletAdjustmentOutcome,
  adminWalletRecordForOperation,
  adminWalletRecordOutcome,
  resolveAdminWalletAdjustmentIntent,
  sameAdminWalletAdjustmentInput,
  usdAmountToMicros,
  walletAdjustmentReasonValid,
  type AdminWalletAdjustmentIntent
} from "../../apps/console-ui/src/app/admin-wallet-controller-model.ts";

function operation(overrides: Partial<AdminWalletAdjustmentOperationDTO> = {}): AdminWalletAdjustmentOperationDTO {
  return {
    operationId: "wallet-op-1",
    owner: "gateway",
    kind: "wallet_adjustment",
    resourceId: "tenant-alpha",
    status: "accepted",
    stage: "payment_authorization",
    requestId: "req-1",
    createdAt: "2026-11-29T00:00:00Z",
    updatedAt: "2026-11-29T00:00:00Z",
    ...overrides
  };
}

function record(overrides: Partial<AdminWalletOperationDTO> = {}): AdminWalletOperationDTO {
  return {
    id: "wallet-op-1",
    kind: "recharge",
    amountUSDMicros: "2500000",
    status: "confirmed",
    createdAt: "2026-11-29T00:00:00Z",
    updatedAt: "2026-11-29T00:00:01Z",
    ...overrides
  };
}

test("the administrator's amount is rendered as exact USD micros", () => {
  assert.equal(usdAmountToMicros("10"), "10000000");
  assert.equal(usdAmountToMicros("10.5"), "10500000");
  assert.equal(usdAmountToMicros("0.000001"), "1");
  assert.equal(usdAmountToMicros(" 2.25 "), "2250000");
});

test("an amount the owner's contract cannot describe is refused instead of rounded", () => {
  // More than six fractional digits is not an exact USD micros amount.
  assert.equal(usdAmountToMicros("0.0000001"), null);
  // The owner refuses a non-positive amount.
  assert.equal(usdAmountToMicros("0"), null);
  assert.equal(usdAmountToMicros("0.000000"), null);
  assert.equal(usdAmountToMicros("-1"), null);
  assert.equal(usdAmountToMicros("abc"), null);
  assert.equal(usdAmountToMicros(""), null);
  // The signed 64-bit range is the owner's own limit.
  assert.equal(usdAmountToMicros("9223372036854.775807"), "9223372036854775807");
  assert.equal(usdAmountToMicros("9223372036854.775808"), null);
});

test("the reason is required and bounded by the published contract", () => {
  assert.equal(walletAdjustmentReasonValid("support correction"), true);
  assert.equal(walletAdjustmentReasonValid("   "), false);
  assert.equal(walletAdjustmentReasonValid("x".repeat(1024)), true);
  assert.equal(walletAdjustmentReasonValid("x".repeat(1025)), false);
});

test("the owner's command body names the original charge only for a business refund", () => {
  assert.deepEqual(adminWalletAdjustmentBody("recharge", "2500000", "support correction"), {
    kind: "recharge",
    amountUSDMicros: "2500000",
    reason: "support correction"
  });
  assert.deepEqual(adminWalletAdjustmentBody("debit", "2500000", "overcharge", "wallet-op-9"), null);
  assert.equal(adminWalletAdjustmentBody("business_refund", "2500000", "refund", ""), null);
  assert.deepEqual(adminWalletAdjustmentBody("business_refund", "2500000", "refund", " wallet-op-9 "), {
    kind: "business_refund",
    amountUSDMicros: "2500000",
    reason: "refund",
    originalChargeOperationId: "wallet-op-9"
  });
  assert.equal(adminWalletAdjustmentBody("recharge", "0", "support correction"), null);
  assert.equal(adminWalletAdjustmentBody("recharge", "2500000", "   "), null);
});

test("an unchanged command reuses the original idempotency intent", () => {
  const input = { kind: "recharge" as const, amountUSDMicros: "2500000", reason: "support correction" };
  const current: AdminWalletAdjustmentIntent = {
    tenantId: "tenant-alpha",
    input,
    idempotencyKey: "wallet-adjustment:tenant-alpha:existing"
  };
  let keysCreated = 0;

  const result = resolveAdminWalletAdjustmentIntent(current, "tenant-alpha", { ...input }, () => {
    keysCreated += 1;
    return "wallet-adjustment:tenant-alpha:new";
  });

  assert.equal(result, current);
  assert.equal(keysCreated, 0);
});

test("a changed tenant, kind, amount or reason creates a new idempotency intent", () => {
  const input = { kind: "recharge" as const, amountUSDMicros: "2500000", reason: "support correction" };
  const current: AdminWalletAdjustmentIntent = {
    tenantId: "tenant-alpha",
    input,
    idempotencyKey: "wallet-adjustment:tenant-alpha:existing"
  };
  let keysCreated = 0;

  const result = resolveAdminWalletAdjustmentIntent(current, "tenant-beta", { ...input, amountUSDMicros: "3000000" }, () => {
    keysCreated += 1;
    return "wallet-adjustment:tenant-beta:new";
  });

  assert.deepEqual(result, {
    tenantId: "tenant-beta",
    input: { ...input, amountUSDMicros: "3000000" },
    idempotencyKey: "wallet-adjustment:tenant-beta:new"
  });
  assert.equal(keysCreated, 1);
  assert.equal(sameAdminWalletAdjustmentInput(input, { ...input, amountUSDMicros: "3000000" }), false);
  assert.equal(sameAdminWalletAdjustmentInput(input, { ...input }), true);
});

test("the owner's operation names the outcome, and only its own success confirms the command", () => {
  assert.equal(adminWalletAdjustmentOutcome(operation({ status: "succeeded" })), "succeeded");
  assert.equal(adminWalletAdjustmentOutcome(operation({ status: "failed" })), "failed");
  assert.equal(adminWalletAdjustmentOutcome(operation({ status: "needs_attention" })), "needs_attention");
  assert.equal(adminWalletAdjustmentOutcome(operation({ status: "accepted" })), "pending");
  assert.equal(adminWalletAdjustmentOutcome(operation({ status: "awaiting_confirmation" })), "pending");

  const confirmed = operation({ status: "succeeded", stage: "succeeded" });
  assert.equal(adminWalletAdjustmentCommandConfirmed(confirmed, "tenant-alpha"), true);
  assert.equal(adminWalletAdjustmentCommandConfirmed(confirmed, "tenant-beta"), false);
  assert.equal(adminWalletAdjustmentCommandConfirmed(operation({ status: "accepted" }), "tenant-alpha"), false);
  assert.equal(adminWalletAdjustmentCommandConfirmed({ ...confirmed, owner: "tenant" }, "tenant-alpha"), false);
  assert.equal(adminWalletAdjustmentCommandConfirmed({ ...confirmed, kind: "create_tenant" }, "tenant-alpha"), false);
  assert.equal(adminWalletAdjustmentCommandConfirmed({ ...confirmed, operationId: "" }, "tenant-alpha"), false);
});

test("the owner's own wallet operation row is the record of the command", () => {
  const page = { items: [record({ id: "wallet-op-0" }), record()] };
  assert.equal(adminWalletRecordForOperation(page, "wallet-op-1")?.id, "wallet-op-1");
  assert.equal(adminWalletRecordForOperation(page, "wallet-op-9"), null);
  assert.equal(adminWalletRecordForOperation(null, "wallet-op-1"), null);
});

test("the owner's own record outcome stays unknown until the owner observed the money", () => {
  assert.equal(adminWalletRecordOutcome(record({ status: "confirmed" })), "confirmed");
  assert.equal(adminWalletRecordOutcome(record({ status: "rejected" })), "rejected");
  assert.equal(adminWalletRecordOutcome(record({ status: "unknown" })), "unknown");
  assert.equal(adminWalletRecordOutcome(record({ status: "requested" })), "requested");
});
