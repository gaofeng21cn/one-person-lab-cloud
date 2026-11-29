import assert from "node:assert/strict";
import test from "node:test";

import {
  cancelWorkspacePlanChange,
  createWorkspaceResizeQuote,
  getWorkspacePlanChange,
  listWorkspacePlanChanges,
  resizeQuoteRequest,
  resizeWorkspace
} from "../../apps/console-ui/src/api/workspace-plan-change-api.ts";
import {
  activePlanChangeOf,
  planChangeErrorText,
  presentPlanChangeChargeStatus,
  presentPlanChangeDeliveryOutcome,
  presentPlanChangeKind,
  presentPlanChangeResourceOutcome,
  presentPlanChangeStatus,
  resizeSubmitButtonLabel
} from "../../apps/console-ui/src/app/workspace-plan-change-model.ts";

function makeUpgradeQuote(overrides: Record<string, unknown> = {}) {
  return {
    id: "quote-up-1",
    purpose: "resize",
    workspaceId: "ws-1",
    computePlanId: "compute-large",
    storagePlanId: "storage-100",
    modelSelections: [],
    periodMonths: 1,
    periodStart: "2026-11-01T00:00:00Z",
    periodEnd: "2026-12-01T00:00:00Z",
    pricePolicyVersionId: "price-2",
    refundPolicyVersionId: "refund-1",
    retentionPolicyVersionId: "retention-1",
    refundTerms: "升级补差按剩余时间比例计费",
    retentionTerms: "数据保留条款",
    expectedInterruption: "brief_runtime_restart",
    lineItems: [{ kind: "product", description: "本期套餐升级补差", quantity: 1, amountUSDMicros: "12340000" }],
    totalUSDMicros: "12340000",
    status: "offered",
    expiresAt: "2099-01-01T00:00:00Z",
    createdAt: "2026-11-15T00:00:00Z",
    sourceSubscriptionVersion: "2",
    runtimeReadbackRequirement: "required",
    planChangeCalculation: {
      policyVersion: "workspace-plan-change-v1",
      kind: "upgrade_immediate",
      transitionId: "tr-up-1",
      sourceSubscriptionId: "sub-1",
      sourceSubscriptionVersion: "2",
      sourcePeriodId: "period-1",
      sourceComputePlanId: "compute-small",
      sourceStoragePlanId: "storage-100",
      targetComputePlanId: "compute-large",
      targetStoragePlanId: "storage-100",
      sourcePricePolicyVersionId: "price-1",
      targetPricePolicyVersionId: "price-2",
      sourceMonthlyUSDMicros: "10000000",
      targetMonthlyUSDMicros: "30000000",
      quoteAt: "2026-11-15T00:00:00Z",
      periodStart: "2026-11-01T00:00:00Z",
      periodEnd: "2026-12-01T00:00:00Z",
      chargeUSDMicros: "12340000",
      plannedEffectiveAt: "2026-11-15T00:00:00Z",
      upgradeProration: {
        periodMilliseconds: "2592000000",
        remainingMilliseconds: "1599264000",
        priceDeltaUSDMicros: "20000000",
        rounding: "ceil_once_usd_micro"
      },
      executionPlanId: "exec-up-1",
      executionPlanDigest: "sha256:exec",
      quoteAtMilliseconds: "1794700800000",
      periodStartMilliseconds: "1793491200000",
      periodEndMilliseconds: "1796083200000",
      sourceFinancialSnapshotDigest: "sha256:snap"
    },
    ...overrides
  };
}

function makeDowngradeQuote(totalUSDMicros = "14000000") {
  return makeUpgradeQuote({
    id: "quote-down-1",
    computePlanId: "compute-small",
    totalUSDMicros,
    lineItems: [{ kind: "compute", description: "compute", quantity: 1, amountUSDMicros: "14000000" }],
    planChangeCalculation: {
      policyVersion: "workspace-plan-change-v1",
      kind: "downgrade_next_period",
      transitionId: "tr-down-1",
      sourceSubscriptionId: "sub-1",
      sourceSubscriptionVersion: "2",
      sourcePeriodId: "period-1",
      sourceComputePlanId: "compute-large",
      sourceStoragePlanId: "storage-100",
      targetComputePlanId: "compute-small",
      targetStoragePlanId: "storage-100",
      sourcePricePolicyVersionId: "price-2",
      targetPricePolicyVersionId: "price-1",
      sourceMonthlyUSDMicros: "30000000",
      targetMonthlyUSDMicros: "14000000",
      quoteAt: "2026-11-15T00:00:00Z",
      periodStart: "2026-11-01T00:00:00Z",
      periodEnd: "2026-12-01T00:00:00Z",
      chargeUSDMicros: "0",
      plannedEffectiveAt: "2026-12-01T00:00:00Z",
      nextPeriod: {
        periodStart: "2026-12-01T00:00:00Z",
        periodEnd: "2027-01-01T00:00:00Z",
        totalUSDMicros: "14000000",
        pricePolicyVersionId: "price-1"
      },
      executionPlanId: "exec-down-1",
      executionPlanDigest: "sha256:exec",
      quoteAtMilliseconds: "1794700800000",
      periodStartMilliseconds: "1793491200000",
      periodEndMilliseconds: "1796083200000",
      sourceFinancialSnapshotDigest: "sha256:snap"
    }
  });
}

function makePlanChange(overrides: Record<string, unknown> = {}) {
  return {
    id: "pc-1",
    workspaceId: "ws-1",
    kind: "downgrade_next_period",
    status: "scheduled",
    sourceComputePlanId: "compute-large",
    sourceStoragePlanId: "storage-100",
    targetComputePlanId: "compute-small",
    targetStoragePlanId: "storage-100",
    sourcePricePolicyVersionId: "price-2",
    targetPricePolicyVersionId: "price-1",
    sourceSubscriptionId: "sub-1",
    sourceSubscriptionVersion: "2",
    sourcePeriodId: "period-1",
    sourceMonthlyUSDMicros: "30000000",
    targetMonthlyUSDMicros: "14000000",
    quoteId: "quote-down-1",
    policyVersion: "workspace-plan-change-v1",
    quoteAt: "2026-11-15T00:00:00Z",
    periodStart: "2026-11-01T00:00:00Z",
    periodEnd: "2026-12-01T00:00:00Z",
    chargeUSDMicros: "0",
    plannedEffectiveAt: "2026-12-01T00:00:00Z",
    operationId: "op-resize-1",
    chargeStatus: "not_required",
    nextPeriodStart: "2026-12-01T00:00:00Z",
    nextPeriodEnd: "2027-01-01T00:00:00Z",
    nextPeriodChargeUSDMicros: "14000000",
    nextPeriodChargeStatus: "not_requested",
    refundOperationIds: [],
    scheduleVersion: "0",
    observationResult: "confirmed",
    cancellable: true,
    createdAt: "2026-11-15T00:00:00Z",
    updatedAt: "2026-11-15T00:00:00Z",
    deliveryOutcome: "pending",
    resourceOutcome: "unchanged",
    runtimeReadbackRequirement: "required",
    currentRequirementValidation: "valid",
    executionPlanId: "exec-down-1",
    executionPlanDigest: "sha256:exec",
    quoteAtMilliseconds: "1794700800000",
    periodStartMilliseconds: "1793491200000",
    periodEndMilliseconds: "1796083200000",
    sourceFinancialSnapshotDigest: "sha256:snap",
    ...overrides
  };
}

test("resize quote, command, readback and cancel API validate responses and reject invalid payloads", async () => {
  assert.deepEqual(resizeQuoteRequest({ workspaceId: "ws-1", computePlanId: "c2", storagePlanId: "s1" }), {
    purpose: "resize",
    workspaceId: "ws-1",
    computePlanId: "c2",
    storagePlanId: "s1",
    modelSelections: [],
    periodMonths: 1
  });

  const original = globalThis.fetch;
  let reply: unknown = makeUpgradeQuote();
  const requests: Array<{ path: string; method?: string; body?: unknown }> = [];
  globalThis.fetch = async (input, init) => {
    requests.push({
      path: String(input),
      method: init?.method,
      body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined
    });
    return Response.json(reply);
  };

  try {
    const up = await createWorkspaceResizeQuote(
      { workspaceId: "ws-1", computePlanId: "compute-large", storagePlanId: "storage-100" },
      "csrf-1",
      "idem-up"
    );
    assert.equal(up.planChangeCalculation.chargeUSDMicros, "12340000");
    assert.equal(resizeSubmitButtonLabel(up), "确认升级并支付 $12.34");

    reply = makeDowngradeQuote("14000000");
    const downCatalogTotal = await createWorkspaceResizeQuote(
      { workspaceId: "ws-1", computePlanId: "compute-small", storagePlanId: "storage-100" },
      "csrf-1",
      "idem-down-1"
    );
    assert.equal(downCatalogTotal.planChangeCalculation.chargeUSDMicros, "0");
    assert.equal(resizeSubmitButtonLabel(downCatalogTotal), "确认预约下期降配（本期不扣费）");

    reply = makeDowngradeQuote("0");
    const downZeroTotal = await createWorkspaceResizeQuote(
      { workspaceId: "ws-1", computePlanId: "compute-small", storagePlanId: "storage-100" },
      "csrf-1",
      "idem-down-2"
    );
    assert.equal(downZeroTotal.totalUSDMicros, "0");

    reply = makeUpgradeQuote({ totalUSDMicros: "0", planChangeCalculation: { ...makeUpgradeQuote().planChangeCalculation, chargeUSDMicros: "0" } });
    const zeroUpgrade = await createWorkspaceResizeQuote(
      { workspaceId: "ws-1", computePlanId: "compute-large", storagePlanId: "storage-100" },
      "csrf-1",
      "idem-up-0"
    );
    assert.equal(resizeSubmitButtonLabel(zeroUpgrade), "确认立即升级（无需补差）");

    for (const invalidQuote of [
      null,
      makeUpgradeQuote({ workspaceId: "foreign" }),
      makeUpgradeQuote({ purpose: "renew" }),
      makeUpgradeQuote({ totalUSDMicros: "999" }),
      makeUpgradeQuote({ planChangeCalculation: { ...makeUpgradeQuote().planChangeCalculation, policyVersion: "v0" } }),
      makeDowngradeQuote("999999")
    ]) {
      reply = invalidQuote;
      await assert.rejects(
        createWorkspaceResizeQuote({ workspaceId: "ws-1", computePlanId: "compute-large", storagePlanId: "storage-100" }, "csrf-1", "idem-bad"),
        /invalid_workspace_resize_quote/
      );
    }

    reply = {
      operationId: "op-resize-1",
      owner: "workspace",
      kind: "resize_workspace",
      resourceId: "pc-1",
      status: "accepted",
      stage: "quote_binding",
      requestId: "req-1",
      createdAt: "2026-11-15T00:00:00Z",
      updatedAt: "2026-11-15T00:00:00Z"
    };
    const resizeOp = await resizeWorkspace("ws 1/a", "quote-up-1", "csrf-1", "idem-resize");
    assert.equal(resizeOp.operationId, "op-resize-1");
    assert.equal(requests.at(-1)?.path, "/api/v2/workspaces/ws%201%2Fa/resize");

    reply = { operationId: "op-1", owner: "workspace", kind: "renew_workspace", resourceId: "ws-1", status: "accepted", stage: "s" };
    await assert.rejects(resizeWorkspace("ws-1", "quote-up-1", "csrf-1", "idem-bad"), /invalid_workspace_resize_operation/);

    reply = { items: [makePlanChange()], nextCursor: "pc-0" };
    const page = await listWorkspacePlanChanges("ws-1", { limit: 10, cursor: "c1" });
    assert.equal(page.items.length, 1);
    assert.equal(page.nextCursor, "pc-0");
    assert.equal(requests.at(-1)?.path, "/api/v2/workspaces/ws-1/plan-changes?cursor=c1&limit=10");

    reply = { items: [makePlanChange({ workspaceId: "other-ws" })] };
    await assert.rejects(listWorkspacePlanChanges("ws-1"), /invalid_workspace_plan_change_page/);

    reply = makePlanChange({ id: "pc-1", status: "needs_attention" });
    const single = await getWorkspacePlanChange("ws-1", "pc-1");
    assert.equal(single.status, "needs_attention");
    assert.equal(activePlanChangeOf([single])?.id, "pc-1");

    reply = makePlanChange({ id: "pc-other" });
    await assert.rejects(getWorkspacePlanChange("ws-1", "pc-1"), /invalid_workspace_plan_change/);

    reply = {
      operationId: "op-cancel-1",
      owner: "workspace",
      kind: "cancel_plan_change",
      resourceId: "pc-1",
      status: "succeeded",
      stage: "schedule_cancel",
      requestId: "req-c",
      createdAt: "2026-11-15T00:00:00Z",
      updatedAt: "2026-11-15T00:00:00Z"
    };
    const cancelOp = await cancelWorkspacePlanChange("ws-1", "pc-1", { expectedScheduleVersion: "0", reason: "  user_cancel " }, "csrf-1", "idem-c");
    assert.equal(cancelOp.kind, "cancel_plan_change");
    assert.deepEqual(requests.at(-1)?.body, { expectedScheduleVersion: "0", reason: "user_cancel" });

    await assert.rejects(
      cancelWorkspacePlanChange("ws-1", "pc-1", { expectedScheduleVersion: "-1", reason: "x" }, "csrf-1", "idem-bad"),
      /invalid_cancel_plan_change_request/
    );
    await assert.rejects(
      cancelWorkspacePlanChange("ws-1", "pc-1", { expectedScheduleVersion: "0", reason: "   " }, "csrf-1", "idem-bad"),
      /invalid_cancel_plan_change_request/
    );
  } finally {
    globalThis.fetch = original;
  }
});

test("PlanChange presenter and D17 error mappings produce clear Chinese customer messages", () => {
  assert.equal(presentPlanChangeKind("upgrade_immediate"), "立即升级");
  assert.equal(presentPlanChangeKind("downgrade_next_period"), "下期生效降配");
  assert.deepEqual(presentPlanChangeStatus("applied"), { label: "已生效", tone: "success" });
  assert.deepEqual(presentPlanChangeStatus("needs_attention"), { label: "结果待核对", tone: "danger" });
  assert.equal(presentPlanChangeChargeStatus("not_required"), "本期无需补差");
  assert.equal(presentPlanChangeResourceOutcome("restored"), "已回退至原资源配置");
  assert.equal(presentPlanChangeDeliveryOutcome("applied"), "应用已就绪");

  assert.match(planChangeErrorText({ payload: { code: "STORAGE_SHRINK_UNSUPPORTED" } }), /不支持缩小存储/);
  assert.match(planChangeErrorText({ payload: { code: "PLAN_CHANGE_EXISTS" } }), /未完成的套餐变更/);
  assert.match(planChangeErrorText({ payload: { code: "PLAN_TRANSITION_MIXED" } }), /混合升级与降配/);
  assert.match(planChangeErrorText({ payload: { code: "SUBSCRIPTION_VERSION_CONFLICT" } }), /版本已更新/);
  assert.match(planChangeErrorText({ payload: { code: "EXTERNAL_OUTCOME_UNKNOWN" } }), /请勿重复提交/);
  assert.match(planChangeErrorText({ payload: { error: "INSUFFICIENT_BALANCE" } }), /余额不足/);
});
