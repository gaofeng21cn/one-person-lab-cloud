import type { OpenAPIOperation, OpenAPIPlanChange } from "../api/dtos.ts";
import type { WorkspaceResizeQuote } from "../api/workspace-plan-change-api.ts";
import { formatWorkspaceTransactionAmount } from "./workspace-experience-model.ts";

export type PlanChangeBadgeTone = "success" | "warning" | "danger" | "info" | "secondary";

export type PlanChangeOperationState = {
  operationId: string;
  resourceId: string;
  status: string;
  errorCode?: string;
  pollAfterSeconds?: number;
};

const terminalOperationStatuses = new Set(["succeeded", "failed", "cancelled", "needs_attention"]);
const unfinishedPlanChangeStatuses = new Set(["requested", "scheduled", "awaiting_payment", "applying", "needs_attention"]);

export function planChangeOperationIsTerminal(operation: Pick<OpenAPIOperation | PlanChangeOperationState, "status">): boolean {
  return terminalOperationStatuses.has(operation.status);
}

export function planChangeQuoteIsCurrent(quote: WorkspaceResizeQuote, now: number): boolean {
  const expiresAt = Date.parse(quote.expiresAt);
  return Number.isFinite(expiresAt) && expiresAt > now;
}

export function isUnfinishedPlanChange(planChange: Pick<OpenAPIPlanChange, "status">): boolean {
  return unfinishedPlanChangeStatuses.has(planChange.status);
}

export function activePlanChangeOf(items: ReadonlyArray<OpenAPIPlanChange>): OpenAPIPlanChange | null {
  return items.find((item) => isUnfinishedPlanChange(item)) ?? null;
}

export function presentPlanChangeKind(kind: OpenAPIPlanChange["kind"]): string {
  return kind === "upgrade_immediate" ? "立即升级" : "下期生效降配";
}

export function presentPlanChangeStatus(status: OpenAPIPlanChange["status"]): { label: string; tone: PlanChangeBadgeTone } {
  switch (status) {
    case "requested":
      return { label: "已受理", tone: "info" };
    case "scheduled":
      return { label: "已预约下期生效", tone: "info" };
    case "awaiting_payment":
      return { label: "等待扣款确认", tone: "warning" };
    case "applying":
      return { label: "变更执行中", tone: "warning" };
    case "applied":
      return { label: "已生效", tone: "success" };
    case "failed":
      return { label: "已失败未生效", tone: "danger" };
    case "needs_attention":
      return { label: "结果待核对", tone: "danger" };
    case "cancelled":
      return { label: "已取消", tone: "secondary" };
  }
}

export function presentPlanChangeChargeStatus(status: OpenAPIPlanChange["chargeStatus"]): string {
  switch (status) {
    case "not_required":
      return "本期无需补差";
    case "not_requested":
      return "尚未扣款";
    case "requested":
      return "扣款处理中";
    case "confirmed":
      return "已扣款确认";
    case "rejected":
      return "扣款未通过（未扣费）";
    case "unknown":
      return "扣款结果待核对";
  }
}

export function presentPlanChangeResourceOutcome(outcome: OpenAPIPlanChange["resourceOutcome"]): string {
  switch (outcome) {
    case "unchanged":
      return "原资源配置保持不变";
    case "target_confirmed":
      return "已切换为目标配置并就绪";
    case "restored":
      return "已回退至原资源配置";
    case "irreversible_residual":
      return "部分资源未回退，需核对";
    case "unknown":
      return "资源状态待确认";
  }
}

export function presentPlanChangeDeliveryOutcome(outcome: OpenAPIPlanChange["deliveryOutcome"]): string {
  switch (outcome) {
    case "pending":
      return "等待变更";
    case "applied":
      return "应用已就绪";
    case "failed":
      return "未应用目标配置";
    case "unknown":
      return "应用就绪待确认";
  }
}

export function planChangeErrorCode(error: unknown): string {
  if (typeof error === "string") return error;
  const payload = error && typeof error === "object" && "payload" in error
    ? (error as { payload?: unknown }).payload
    : null;
  if (!payload || typeof payload !== "object") return "";
  const envelope = payload as { code?: unknown; error?: unknown };
  return String(envelope.code ?? envelope.error ?? "");
}

export function planChangeErrorText(codeOrError: unknown): string {
  const code = planChangeErrorCode(codeOrError);
  switch (code) {
    case "PLAN_CHANGE_EXISTS":
      return "当前已有未完成的套餐变更或已预约的下期降配，请先等待完成或取消原预约后再操作。";
    case "PLAN_CHANGE_NO_OP":
      return "目标计算方案和存储方案与当前完全一致，无需变更。";
    case "PLAN_TRANSITION_MIXED":
      return "不支持在同一笔变更中混合升级与降配，请分别调整后提交。";
    case "STORAGE_SHRINK_UNSUPPORTED":
      return "为保障已挂载数据安全，当前不支持缩小存储容量。";
    case "PLAN_TRANSITION_NOT_SUPPORTED":
      return "所选方案组合暂不支持变更，请换用其他可用方案。";
    case "PLAN_CHANGE_QUOTE_STALE":
    case "QUOTE_EXPIRED":
    case "QUOTE_MISMATCH":
      return "套餐变更报价已失效或与当前订阅不匹配，请重新获取报价后再试。";
    case "PLAN_CHANGE_PERIOD_ELAPSED":
      return "当前付费期已结束，无法基于本期发起变更，请先续费或刷新订阅。";
    case "SUBSCRIPTION_VERSION_CONFLICT":
    case "VERSION_CONFLICT":
      return "订阅或变更记录版本已更新，请刷新订阅状态后重试。";
    case "FUTURE_PERIOD_COMMITTED":
      return "下一付费周期已有已确认的续费或变更义务，当前周期暂不可新发起套餐变更。";
    case "PLAN_CHANGE_NOT_CANCELLABLE":
      return "该变更已进入执行或终态，当前不可取消。";
    case "INSUFFICIENT_BALANCE":
      return "账户可用余额不足，本次升级尚未扣款。";
    case "CAPACITY_UNAVAILABLE":
      return "目标计算或存储容量暂时不足，未能完成升级。";
    case "EXTERNAL_OUTCOME_UNKNOWN":
      return "资源或扣款结果暂未确认，系统正在继续核对状态，请勿重复提交。";
    case "DEPENDENCY_UNAVAILABLE":
    case "OWNER_CAPABILITY_UNAVAILABLE":
      return "计价或资源服务暂不可用，请稍后重试。";
    default:
      return "套餐变更暂未能完成，请刷新状态后重试。";
  }
}

export function resizeSubmitButtonLabel(quote: WorkspaceResizeQuote): string {
  const calc = quote.planChangeCalculation;
  if (calc.kind === "downgrade_next_period") {
    return "确认预约下期降配（本期不扣费）";
  }
  if (calc.chargeUSDMicros === "0") {
    return "确认立即升级（无需补差）";
  }
  return `确认升级并支付 ${formatWorkspaceTransactionAmount(calc.chargeUSDMicros)}`;
}

export function resizeInterruptionText(interruption: string): string {
  switch (interruption) {
    case "none":
      return "无需重启，业务可连续运行。";
    case "brief_runtime_restart":
      return "变配期间工作空间会短暂重启，完成后自动恢复可用。";
    case "restart_required":
      return "需要重启工作空间以切换至目标配置，已挂载持久数据保持不变。";
    default:
      return interruption;
  }
}
