import assert from "node:assert/strict";
import test from "node:test";

import type { TenantLifecycleOperationDTO } from "../../apps/console-ui/src/api/dtos.ts";
import {
  resolveTenantLifecycleIntent,
  sameTenantLifecycleIntent,
  tenantLifecycleAction,
  tenantLifecycleCommandConfirmed,
  tenantLifecycleReasonValid,
  type TenantLifecycleIntent
} from "../../apps/console-ui/src/app/tenant-lifecycle-controller-model.ts";

test("an active tenant offers the suspend command and a suspended one the re-enable command", () => {
  assert.equal(tenantLifecycleAction("active"), "suspend");
  assert.equal(tenantLifecycleAction("suspended"), "reenable");
});

test("a tenant that is deleting or deleted offers no lifecycle command", () => {
  assert.equal(tenantLifecycleAction("deleting"), "");
  assert.equal(tenantLifecycleAction("deleted"), "");
  assert.equal(tenantLifecycleAction(""), "");
});

test("the reason is required and bounded", () => {
  assert.equal(tenantLifecycleReasonValid("customer requested a pause"), true);
  assert.equal(tenantLifecycleReasonValid("   "), false);
  assert.equal(tenantLifecycleReasonValid(""), false);
  assert.equal(tenantLifecycleReasonValid("x".repeat(1024)), true);
  assert.equal(tenantLifecycleReasonValid("x".repeat(1025)), false);
});

test("an unchanged command reuses the original idempotency intent", () => {
  const current: TenantLifecycleIntent = {
    tenantId: "tenant-alpha",
    action: "suspend",
    reason: "customer requested a pause",
    idempotencyKey: "tenant-suspend:existing"
  };
  let keysCreated = 0;

  const result = resolveTenantLifecycleIntent(current, "tenant-alpha", "suspend", " customer requested a pause ", () => {
    keysCreated += 1;
    return "tenant-suspend:new";
  });

  assert.equal(result, current);
  assert.equal(keysCreated, 0);
});

test("a changed tenant, action or reason creates a new idempotency intent", () => {
  const current: TenantLifecycleIntent = {
    tenantId: "tenant-alpha",
    action: "suspend",
    reason: "customer requested a pause",
    idempotencyKey: "tenant-suspend:existing"
  };
  let keysCreated = 0;

  const result = resolveTenantLifecycleIntent(current, "tenant-beta", "reenable", "customer returned", () => {
    keysCreated += 1;
    return "tenant-reenable:new";
  });

  assert.deepEqual(result, {
    tenantId: "tenant-beta",
    action: "reenable",
    reason: "customer returned",
    idempotencyKey: "tenant-reenable:new"
  });
  assert.equal(keysCreated, 1);
  assert.equal(sameTenantLifecycleIntent(current, result), false);
});

test("only the owner's own terminal operation confirms the command", () => {
  const confirmed: TenantLifecycleOperationDTO = {
    operationId: "op-1",
    owner: "tenant",
    kind: "suspend_tenant",
    resourceId: "tenant-alpha",
    status: "succeeded"
  };
  assert.equal(tenantLifecycleCommandConfirmed(confirmed, "tenant-alpha"), true);
  assert.equal(tenantLifecycleCommandConfirmed(confirmed, "tenant-beta"), false);
  assert.equal(tenantLifecycleCommandConfirmed({ ...confirmed, status: "failed" }, "tenant-alpha"), false);
  assert.equal(tenantLifecycleCommandConfirmed({ ...confirmed, operationId: "" }, "tenant-alpha"), false);
});
