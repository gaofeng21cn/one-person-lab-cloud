import type {
  ComputePlanDTO,
  WorkspaceCurrentApplicationDTO,
  WorkspaceApplicationInstallationDTO,
  WorkspaceDTO,
  WorkspaceGatewayBudgetDTO,
  WorkspaceLaunchCloseoutDTO,
  WorkspaceLaunchResponse,
  WorkspaceRenewalReadDTO,
  WorkspaceRuntimeDTO
} from "../api/dtos.ts";
import { formatDate, formatUsdMicros } from "../console-model.ts";

export type WorkspaceExperienceTone = "info" | "success" | "warning" | "danger";

type KnownWorkspaceLaunchPresentation = {
  kind: "pending" | "manual_review" | "succeeded" | "failed" | "refunded";
  title: string;
  summary: string;
  tone: WorkspaceExperienceTone;
  canOpenWorkspace: boolean;
};

type UnconfirmedWorkspaceLaunchPresentation = {
  kind: "unconfirmed";
  title: "结果待确认";
  summary: string;
  tone: "warning";
  canOpenWorkspace: false;
  rawValue: string;
};

export type WorkspaceLaunchPresentation =
  | KnownWorkspaceLaunchPresentation
  | UnconfirmedWorkspaceLaunchPresentation;

export function presentWorkspaceLaunchCloseout(closeout: WorkspaceLaunchCloseoutDTO, launchStatus: string) {
  if (closeout.pendingConfirmation) {
    return { title: "结案结果仍在核对", summary: closeout.refundedUsdMicros > 0 ? `已确认退回原账户余额 ${formatUsdMicros(closeout.refundedUsdMicros)}。请稍后查看结案结果，无需重复提交。` : "原订单的结案结果尚未确认。请稍后查看，无需重复提交或另行退款。" };
  }
  switch (closeout.status) {
    case "confirming":
      return { title: "正在核对结案条件", summary: "正在确认原订单和扣款结果，尚未确认退款。可以关闭页面后再查看。" };
    case "closing":
      return { title: "正在结束未完成的开通", summary: "正在结束本次开通，处理完成后会核对并退回应退费用，请勿重复购买。" };
    case "refunding":
      return { title: "退款处理中", summary: "正在将应退费用退回原账户余额，请等待到账确认。" };
    case "recording":
      return { title: "正在记录结案结果", summary: closeout.refundedUsdMicros > 0 ? `已退回原账户余额 ${formatUsdMicros(closeout.refundedUsdMicros)}，正在完成结案记录。` : "正在完成本次开通的结案记录，请稍后查看。" };
    case "closed":
      return { title: "开通未完成，已结案", summary: launchStatus === "refunded" ? `已退回原账户余额 ${formatUsdMicros(closeout.refundedUsdMicros)}。可查看费用记录。` : launchStatus === "failed" ? "本次开通未扣款。可查看费用记录。" : "正在确认结案后的订单状态，请稍后刷新。" };
    case "fulfilled":
      return { title: launchStatus === "succeeded" ? "工作空间资源已开通" : "正在完成开通记录", summary: launchStatus === "succeeded" ? "原订单的资源已开通，可进入详情查看应用安装与运行状态。" : "资源已就绪，正在完成原订单的开通记录。" };
  }
}

export function presentWorkspaceLaunch(
  operation: Pick<WorkspaceLaunchResponse, "status" | "workspaceId" | "closeout">
): WorkspaceLaunchPresentation {
  if (operation.closeout) {
    const presentation = presentWorkspaceLaunchCloseout(operation.closeout, operation.status);
    if (presentation && Number.isSafeInteger(operation.closeout.refundedUsdMicros) && operation.closeout.refundedUsdMicros >= 0) {
      if (operation.closeout.status === "closed" && ["failed", "refunded"].includes(operation.status)) {
        return { ...presentation, kind: operation.status as "failed" | "refunded", tone: "info", canOpenWorkspace: false };
      }
      if (operation.status === "pending" || operation.status === "manual_review") {
        return { ...presentation, kind: operation.status === "pending" ? "pending" : "manual_review", tone: "info", canOpenWorkspace: false };
      }
      if (operation.closeout.status === "fulfilled" && operation.status === "succeeded" && operation.workspaceId?.trim()) {
        return { ...presentation, kind: "succeeded", tone: "success", canOpenWorkspace: true };
      }
    }
    return { kind: "unconfirmed", title: "结果待确认", summary: "正在确认结案后的订单状态，请刷新查看，暂勿重复购买。", tone: "warning", canOpenWorkspace: false, rawValue: operation.status };
  }
  switch (operation.status) {
    case "pending":
      return {
        kind: "pending",
        title: "正在准备工作空间",
        summary: "系统正在后台准备所需资源。可以关闭页面，稍后回来查看，无需重复购买。",
        tone: "info",
        canOpenWorkspace: false
      };
    case "manual_review":
      return {
        kind: "manual_review",
        title: "订单待核验",
        summary: "原订单已保留，请勿重复购买。核验结果后再继续处理，可稍后刷新查看。",
        tone: "warning",
        canOpenWorkspace: false
      };
    case "succeeded":
      if (!operation.workspaceId?.trim()) break;
      return {
        kind: "succeeded",
        title: "工作空间资源已开通",
        summary: "计算与存储资源已开通，可进入详情查看应用安装与运行状态。",
        tone: "success",
        canOpenWorkspace: true
      };
    case "failed":
      return {
        kind: "failed",
        title: "开通失败",
        summary: "工作空间未能完成开通，请查看技术详情并重试。",
        tone: "danger",
        canOpenWorkspace: false
      };
    case "refunded":
      return {
        kind: "refunded",
        title: "开通失败，费用已退回",
        summary: "工作空间未能完成开通，本次费用已退回。",
        tone: "danger",
        canOpenWorkspace: false
      };
    default:
      break;
  }
  return {
    kind: "unconfirmed",
    title: "结果待确认",
    summary: "当前开通结果尚未确认，请刷新状态，暂勿重复购买。",
    tone: "warning",
    canOpenWorkspace: false,
    rawValue: operation.status
  };
}

export function presentWorkspaceOperationStatus(status?: string, canOpen?: boolean): string {
  switch (status) {
    case "succeeded":
      return canOpen ? "已就绪" : "确认中";
    case "needs_attention":
      return "需管理员处理";
    case "failed":
      return "开通失败";
    case "cancelled":
      return "已取消";
    case "accepted":
    case "running":
    case "awaiting_confirmation":
    case "pending":
      return "同步确认中";
    default:
      return "状态待确认";
  }
}

type KnownWorkspaceLaunchStage =
  | "key"
  | "debit"
  | "ensure_compute_allocation"
  | "storage"
  | "attachment"
  | "secret"
  | "runtime"
  | "activation"
  | "receipt"
  | "succeeded";

export type WorkspaceLaunchStagePresentation =
  | {
      known: true;
      kind: KnownWorkspaceLaunchStage;
      label: string;
    }
  | {
      known: false;
      kind: "unknown";
      label: "等待服务更新处理阶段";
      rawValue: string;
    };

export function presentWorkspaceLaunchStage(stage: string): WorkspaceLaunchStagePresentation {
  switch (stage) {
    case "key":
      return { known: true, kind: "key", label: "准备访问凭据" };
    case "debit":
      return { known: true, kind: "debit", label: "确认费用" };
    case "ensure_compute_allocation":
      return { known: true, kind: "ensure_compute_allocation", label: "准备计算资源" };
    case "storage":
      return { known: true, kind: "storage", label: "准备存储空间" };
    case "attachment":
      return { known: true, kind: "attachment", label: "连接存储空间" };
    case "secret":
      return { known: true, kind: "secret", label: "配置登录凭据" };
    case "runtime":
      return { known: true, kind: "runtime", label: "启动工作空间" };
    case "activation":
      return { known: true, kind: "activation", label: "确认工作空间可用" };
    case "receipt":
      return { known: true, kind: "receipt", label: "记录开通结果" };
    case "succeeded":
      return { known: true, kind: "succeeded", label: "开通完成" };
    default:
      return {
        known: false,
        kind: "unknown",
        label: "等待服务更新处理阶段",
        rawValue: stage
      };
  }
}

export type WorkspaceRuntimePresentation =
  | {
      kind: "ready" | "unready" | "not_found" | "destroyed" | "failed";
      label: string;
      description: string;
      canOpen: boolean;
      url: string | null;
    }
  | {
      kind: "unconfirmed";
      label: "入口待确认" | "状态待确认";
      description: string;
      canOpen: false;
      url: null;
      rawValue?: string;
    };

export function presentWorkspaceRuntime(runtime: WorkspaceRuntimeDTO, expectedApplication?: WorkspaceCurrentApplicationDTO | null): WorkspaceRuntimePresentation {
  const application = runtime.currentApplication;
  if (expectedApplication !== undefined && application?.operationId !== expectedApplication?.operationId) {
    return { kind: "unconfirmed", label: "状态待确认", description: "正在确认当前应用的运行状态，请刷新。", canOpen: false, url: null };
  }
  if (application) {
    switch (application.status) {
      case "ready":
        if (!runtime.ready) return { kind: "unready", label: "正在准备", description: "应用尚未完成就绪检查，请稍后刷新。", canOpen: false, url: null };
        return application.entryUrl
          ? { kind: "ready", label: "可使用", description: "当前应用已就绪，可以打开。", canOpen: true, url: application.entryUrl }
          : { kind: "ready", label: "运行中", description: "应用已运行，未配置网页入口。", canOpen: false, url: null };
      case "pending":
        return { kind: "unready", label: "应用正在部署", description: "计算与存储资源已保留，应用正在准备中。", canOpen: false, url: null };
      case "absent":
        return { kind: "not_found", label: "应用尚未运行", description: "尚未发现当前应用的运行实例，计算与存储资源仍独立保留。", canOpen: false, url: null };
      case "failed":
        return { kind: "failed", label: "应用运行失败", description: "请联系管理员查看应用部署记录，无需重新购买资源。", canOpen: false, url: null };
      case "suspended":
        return { kind: "destroyed", label: "应用已暂停", description: "当前应用已暂停运行，暂时无法打开。", canOpen: false, url: null };
      default:
        return { kind: "unconfirmed", label: "状态待确认", description: "当前应用状态尚未确认，请刷新状态。", canOpen: false, url: null };
    }
  }
  switch (runtime.status) {
    case "running":
      if (runtime.ready !== true) {
        return {
          kind: "unready",
          label: "正在准备",
          description: "运行环境尚未就绪，请稍后刷新。",
          canOpen: false,
          url: null
        };
      }
      if (runtime.url === undefined || runtime.url === "") {
        return {
          kind: "unconfirmed",
          label: "入口待确认",
          description: "运行环境已就绪，但访问入口尚未确认，请刷新状态。",
          canOpen: false,
          url: null
        };
      }
      return {
        kind: "ready",
        label: "可使用",
        description: "工作空间已就绪，可以打开。",
        canOpen: true,
        url: runtime.url
      };
    case "unready":
      return {
        kind: "unready",
        label: "正在准备",
        description: "运行环境尚未就绪，请稍后刷新。",
        canOpen: false,
        url: null
      };
    case "not_found":
      return {
        kind: "not_found",
        label: "运行环境不存在",
        description: "尚未找到该工作空间的运行环境。",
        canOpen: false,
        url: null
      };
    case "destroyed":
      return {
        kind: "destroyed",
        label: "已停止",
        description: "工作空间的运行环境已销毁，无法打开。",
        canOpen: false,
        url: null
      };
    default:
      return {
        kind: "unconfirmed",
        label: "状态待确认",
        description: "运行环境状态尚未确认，请刷新状态。",
        canOpen: false,
        url: null,
        rawValue: (runtime as { status: string }).status
      };
  }
}

// The Control Plane projection reports its lifecycle/creating/running states;
// the Workspace owner reports provisioning/updating/deleting/deleted/
// needs_attention. Both sets are current owner values, so both are named.
type KnownWorkspaceLifecycle =
  | "active"
  | "archived_cold"
  | "archiving"
  | "creating"
  | "data_deleted"
  | "deleted"
  | "deleting"
  | "expired"
  | "failed"
  | "needs_attention"
  | "pending"
  | "provisioning"
  | "restoring"
  | "running"
  | "stopped_hot"
  | "suspended"
  | "updating";

export type WorkspaceLifecyclePresentation =
  | { known: true; kind: KnownWorkspaceLifecycle; label: string }
  | { known: false; kind: "unknown"; label: "待确认"; rawValue: string }
  | { known: false; kind: "unavailable"; label: "暂不可用" };

// The Workspace owner names how it delivers the Workspace. The Control Plane
// projection carries no delivery model, so this is presentational only when the
// providing owner returns one.
export function presentWorkspaceDeliveryModel(model: string | undefined): string {
  switch (model) {
    case "agent_saas":
      return "智能体应用";
    case "imported_application":
      return "已导入应用";
    case "legacy_resource_only":
      return "仅资源";
    case undefined:
    case "":
      return "暂不可用";
    default:
      return "待确认";
  }
}

export function presentWorkspaceResourceReadiness(value: string | undefined): string {
  switch (value) {
    case "pending":
      return "处理中";
    case "ready":
      return "已就绪";
    case "unavailable":
      return "不可用";
    case "unknown":
      return "待确认";
    case undefined:
    case "":
      return "暂不可用";
    default:
      return "待确认";
  }
}

export function presentWorkspaceApplicationAvailability(value: string | undefined): string {
  switch (value) {
    case "pending":
      return "处理中";
    case "available":
      return "可用";
    case "unavailable":
      return "不可用";
    case "unknown":
      return "待确认";
    case undefined:
    case "":
      return "暂不可用";
    default:
      return "待确认";
  }
}

export function presentAgentStatus(value: string | undefined): string {
  switch (value) {
    case "active":
      return "已启用";
    case "ready":
      return "可部署";
    case "uploaded":
      return "已上传";
    case "pending":
      return "处理中";
    case "queued":
      return "排队中";
    case "building":
    case "running":
      return "构建中";
    case "registering":
      return "登记中";
    case "succeeded":
      return "已完成";
    case "failed":
      return "失败";
    case "revoked":
      return "已撤销";
    case "deprecated":
      return "已停用";
    case "archived":
      return "已归档";
    case undefined:
    case "":
      return "暂不可用";
    default:
      return "待确认";
  }
}

export function presentWorkspaceLifecycle(
  state: WorkspaceDTO["state"] | undefined
): WorkspaceLifecyclePresentation {
  switch (state) {
    case "active":
      return { known: true, kind: "active", label: "已激活" };
    case "stopped_hot":
      return { known: true, kind: "stopped_hot", label: "已关机・数据热保留" };
    case "archiving":
      return { known: true, kind: "archiving", label: "数据归档中" };
    case "archived_cold":
      return { known: true, kind: "archived_cold", label: "已归档・冷存保护" };
    case "restoring":
      return { known: true, kind: "restoring", label: "正在恢复数据并开机" };
    case "creating":
      return { known: true, kind: "creating", label: "开通中" };
    case "data_deleted":
      return { known: true, kind: "data_deleted", label: "数据已删除" };
    case "expired":
      return { known: true, kind: "expired", label: "已到期" };
    case "failed":
      return { known: true, kind: "failed", label: "已失败" };
    case "pending":
      return { known: true, kind: "pending", label: "待开通" };
    case "running":
      return { known: true, kind: "running", label: "运行中" };
    case "suspended":
      return { known: true, kind: "suspended", label: "已暂停" };
    case "provisioning":
      return { known: true, kind: "provisioning", label: "开通中" };
    case "updating":
      return { known: true, kind: "updating", label: "更新中" };
    case "deleting":
      return { known: true, kind: "deleting", label: "删除中" };
    case "deleted":
      return { known: true, kind: "deleted", label: "已删除" };
    case "needs_attention":
      return { known: true, kind: "needs_attention", label: "待处理" };
    case undefined:
    case "":
      return { known: false, kind: "unavailable", label: "暂不可用" };
    default:
      return { known: false, kind: "unknown", label: "待确认", rawValue: state };
  }
}

type KnownWorkspaceRenewalStatus = "active" | "not_applicable" | "expired_unpaid" | "manual";

export type WorkspaceRenewalPresentation =
  | { known: true; kind: KnownWorkspaceRenewalStatus; label: string }
  | { known: false; kind: "unknown"; label: "待确认"; rawValue?: string };

export function presentWorkspaceRenewal(
  status: WorkspaceDTO["renewalStatus"]
): WorkspaceRenewalPresentation {
  switch (status) {
    case "active":
      return { known: true, kind: "active", label: "有效" };
    case "not_applicable":
      return { known: true, kind: "not_applicable", label: "不适用" };
    case "expired_unpaid":
      return { known: true, kind: "expired_unpaid", label: "已到期，未续费" };
    case "manual":
      return { known: true, kind: "manual", label: "手动续费" };
    default:
      return status === undefined
        ? { known: false, kind: "unknown", label: "待确认" }
        : { known: false, kind: "unknown", label: "待确认", rawValue: status };
  }
}

export function presentWorkspaceRecovery(recovery: WorkspaceRenewalReadDTO["recovery"]) {
  switch (recovery.state) {
    case "not_required": return null;
    case "recoverable": return { title: "可以续费恢复", description: "确认续费并完成扣款后，系统将恢复原工作空间。充值本身不会恢复使用。" };
    case "pending": return { title: "正在处理续费恢复", description: "原续费请求正在处理，请勿重复提交。可以关闭页面后再查看；工作空间显示可使用后才能打开。" };
    case "reclaimed": return { title: "原工作空间无法恢复", description: "原工作空间资源已回收，无法续费恢复。原数据不提供恢复。" };
    case "unavailable": {
      const reasons: Record<string, string> = {
        workspace_renewal_insufficient_balance: "余额不足。请补足余额后刷新续费条件；充值不会自动恢复工作空间。",
        workspace_renewal_account_unavailable: "暂时无法确认账户余额，请稍后刷新续费条件。",
        workspace_renewal_provider_truth_unavailable: "暂时无法确认原工作空间资源，请稍后刷新续费条件。",
        workspace_renewal_identity_mismatch: "原工作空间的续费条件需要管理员核对，请联系管理员处理。",
        workspace_renewal_manual_review: "原续费结果需要管理员核对，请勿重复付款。",
        workspace_renewal_period_elapsed: "原续费期间已过，当前无法续费恢复。",
        workspace_delete_in_progress: "工作空间正在删除，不能续费恢复。"
      };
      return { title: "暂时无法续费恢复", description: reasons[recovery.reason] || "暂时无法确认续费恢复条件，请稍后刷新。" };
    }
  }
}

type KnownWorkspaceBudgetStatus = WorkspaceGatewayBudgetDTO["status"];

export type WorkspaceBudgetPresentation =
  | { known: true; kind: KnownWorkspaceBudgetStatus; label: string }
  | { known: false; kind: "unknown"; label: "待确认"; rawValue: string };

const USD_MICROS_PER_DOLLAR = 1_000_000n;
const MAX_SAFE_USD_MICROS = BigInt(Number.MAX_SAFE_INTEGER);

export function formatWorkspaceBudgetUsdInput(value?: string): string {
  if (!value || !/^(0|[1-9]\d*)$/.test(value)) return "";
  const micros = BigInt(value);
  const dollars = micros / USD_MICROS_PER_DOLLAR;
  const remainder = micros % USD_MICROS_PER_DOLLAR;
  if (remainder === 0n) return String(dollars);
  const fraction = String(remainder).padStart(6, "0").replace(/0+$/, "");
  return `${dollars}.${fraction}`;
}

export function parseWorkspaceBudgetUsdInput(value: string): number | null {
  const match = /^(0|[1-9]\d*)(?:\.(\d{1,6}))?$/.exec(value.trim());
  if (!match) return null;
  const micros = BigInt(match[1]) * USD_MICROS_PER_DOLLAR
    + BigInt((match[2] || "").padEnd(6, "0"));
  return micros <= MAX_SAFE_USD_MICROS ? Number(micros) : null;
}

export function presentWorkspaceBudget(status: string): WorkspaceBudgetPresentation {
  switch (status) {
    case "active":
      return { known: true, kind: "active", label: "已启用" };
    case "disabled":
      return { known: true, kind: "disabled", label: "已停用" };
    case "quota_exhausted":
      return { known: true, kind: "quota_exhausted", label: "额度已用尽" };
    case "expired":
      return { known: true, kind: "expired", label: "已过期" };
    default:
      return { known: false, kind: "unknown", label: "待确认", rawValue: status };
  }
}

export interface WorkspaceApplicationBindingPresentation {
  known: boolean;
  label: string;
}

export function presentWorkspaceApplicationInstallation(installation: WorkspaceApplicationInstallationDTO): { title: string; description: string; tone: "info" | "warning" } {
  const target = `${installation.applicationId} · ${installation.revision}`;
  switch (installation.status) {
    case "pending": return { title: "应用等待安装", description: `${target} 已提交安装，计算与存储资源独立保留。`, tone: "info" };
    case "running": return { title: "应用安装中", description: `${target} 正在安装，可以稍后刷新查看。无需重新购买资源。`, tone: "info" };
    case "manual_review": return { title: "应用安装需要处理", description: `${target} 的安装需要管理员处理，已开通的资源和原购买记录保留。`, tone: "warning" };
    default: return { title: "应用安装状态待确认", description: "暂时无法确认安装结果，请刷新查看。", tone: "warning" };
  }
}

export function presentWorkspaceApplicationBinding(binding: string | undefined, application?: WorkspaceCurrentApplicationDTO): WorkspaceApplicationBindingPresentation {
  if (application) return { known: true, label: `${application.applicationId} · ${application.revision}` };
  switch (binding) {
    case "empty":
      return { known: true, label: "未安装应用" };
    // A historical Workspace records only the platform default application's
    // binding; the label names the application, which is the one case a binding
    // value is all the Console knows.
    case "opl_app":
      return { known: true, label: "OPL App" };
    default:
      if (binding && /^[a-z][a-z0-9-]{0,62}@[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$/.test(binding)) {
        const [applicationId, revision] = binding.split("@");
        return { known: true, label: `${applicationId} · ${revision}` };
      }
      return { known: false, label: "待确认" };
  }
}

// Preserve every USD micro in financial history, including amounts beyond the
// JavaScript safe integer range. Ordinary price cards may round to cents.
export function formatWorkspaceTransactionAmount(micros: string): string {
  if (!/^(0|[1-9]\d{0,18})$/.test(micros) || BigInt(micros) > 9223372036854775807n) return "-";
  const value = BigInt(micros);
  const whole = new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 }).format(value / 1_000_000n);
  const fraction = String(value % 1_000_000n).padStart(6, "0").replace(/0+$/, "").padEnd(2, "0");
  return `$${whole}.${fraction}`;
}

export function formatDailyUsdPrice(dailyUSDMicros: string): string {
  if (!/^(0|[1-9]\d{0,18})$/.test(dailyUSDMicros) || BigInt(dailyUSDMicros) > 9223372036854775807n) return "-";
  const value = BigInt(dailyUSDMicros);
  const dollars = value / USD_MICROS_PER_DOLLAR;
  const remainder = value % USD_MICROS_PER_DOLLAR;
  const whole = new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 }).format(dollars);
  if (remainder === 0n) return `$${whole} / 天`;
  const fraction = String(remainder).padStart(6, "0").replace(/0+$/, "").padEnd(2, "0");
  return `$${whole}.${fraction} / 天`;
}

export function computeServerlessCeilingMicros(dailyUSDMicros: string, periodDays: number): string | null {
  if (!/^(0|[1-9]\d{0,18})$/.test(dailyUSDMicros) || !Number.isInteger(periodDays) || periodDays < 1 || periodDays > 31) {
    return null;
  }
  const total = BigInt(dailyUSDMicros) * BigInt(periodDays);
  return total <= 9223372036854775807n ? total.toString() : null;
}

export interface WholeDayStopRefundPreview {
  usedDays: number;
  refundedDays: number;
  periodDays: number;
  refundUsdMicros: string;
}

// Match packages/contracts/go/serverless_settlement.go byte-for-byte with
// integer ceiling elapsed days and one single final floor division.
export function previewWholeDayStopRefund(input: {
  ceilingUsdMicros: string;
  periodDays: number;
  periodStartIso: string;
  nowMs?: number;
}): WholeDayStopRefundPreview | null {
  if (!/^(0|[1-9]\d{0,18})$/.test(input.ceilingUsdMicros)
    || !Number.isInteger(input.periodDays) || input.periodDays < 1 || input.periodDays > 31) {
    return null;
  }
  const startMs = Date.parse(input.periodStartIso);
  if (!Number.isFinite(startMs)) return null;
  const nowMs = input.nowMs ?? Date.now();
  if (!Number.isFinite(nowMs)) return null;
  const ceiling = BigInt(input.ceilingUsdMicros);
  if (ceiling > 9223372036854775807n) return null;

  const dayMs = 86_400_000n;
  const elapsedMs = BigInt(Math.max(0, Math.trunc(nowMs) - Math.trunc(startMs)));
  let elapsedDays = elapsedMs / dayMs;
  if (elapsedMs % dayMs !== 0n) elapsedDays += 1n;
  if (elapsedDays < 1n) elapsedDays = 1n;
  const periodN = BigInt(input.periodDays);
  const usedDays = Number(elapsedDays > periodN ? periodN : elapsedDays);
  const refundedDays = input.periodDays - usedDays;
  const refundUsdMicros = ((ceiling * BigInt(refundedDays)) / periodN).toString();
  return {
    usedDays,
    refundedDays,
    periodDays: input.periodDays,
    refundUsdMicros
  };
}

export function presentServerlessTierMeta(
  plan: Pick<ComputePlanDTO, "id" | "tierCode" | "name" | "vcpus" | "memoryMiB" | "gpuType" | "gpuCount" | "gpuVramGiB">
): { badge: string; title: string; subtitle: string } {
  const code = (plan.tierCode || plan.id || "").toLowerCase();
  const hasGpu = Number.isInteger(plan.gpuCount) && (plan.gpuCount ?? 0) > 0;
  const gpuSpec = hasGpu
    ? `独享整卡加速（${plan.gpuVramGiB ? `${plan.gpuVramGiB} GiB 显存` : "AI 科研专用"}）`
    : `${plan.vcpus} 核 CPU · ${plan.memoryMiB / 1024} GiB 内存`;
  if (code.includes("air")) {
    return { badge: "Air", title: plan.name || "Air 轻享版", subtitle: `${gpuSpec}，轻量办公与常规 Agent 常驻` };
  }
  if (code.includes("ultra") || hasGpu) {
    return { badge: "Ultra", title: plan.name || "Ultra 智算版", subtitle: `${gpuSpec} · ${plan.vcpus} 核 ${plan.memoryMiB / 1024} GiB 内存` };
  }
  if (code.includes("pro")) {
    return { badge: "Pro", title: plan.name || "Pro 专业版", subtitle: `${gpuSpec}，高并发多工具任务与研发主力` };
  }
  return { badge: "套餐", title: plan.name, subtitle: gpuSpec };
}

export function formatArchiveSizeBytes(bytes?: string | number): string {
  if (bytes === undefined || bytes === null || bytes === "") return "-";
  const value = typeof bytes === "number"
    ? (Number.isFinite(bytes) && bytes >= 0 ? BigInt(Math.trunc(bytes)) : null)
    : (/^(0|[1-9]\d{0,18})$/.test(bytes) ? BigInt(bytes) : null);
  if (value === null) return "-";
  if (value < 1024n) return `${value.toString()} B`;
  if (value < 1024n * 1024n) return `${(Number(value) / 1024).toFixed(1)} KB`;
  if (value < 1024n * 1024n * 1024n) return `${(Number(value) / (1024 * 1024)).toFixed(1)} MB`;
  return `${(Number(value) / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function presentServerlessCustodyBanner(
  workspace: Pick<WorkspaceDTO, "state" | "billingMode" | "stoppedAt" | "hotRetentionUntil" | "archivedAt" | "coldRetentionUntil" | "archiveSizeBytes">
): { tone: WorkspaceExperienceTone; title: string; description: string } | null {
  if (workspace.state === "stopped_hot") {
    const hotDeadline = workspace.hotRetentionUntil ? `热保留至 ${formatDate(workspace.hotRetentionUntil, true)}` : "关机后默认热保留 24 小时";
    return {
      tone: "info",
      title: "已关机・数据热保留",
      description: `已停止计费；${hotDeadline}，期间可一键秒级开机，超时将自动加密压缩转入 90 天冷归档。`
    };
  }
  if (workspace.state === "archiving") {
    return {
      tone: "warning",
      title: "数据归档中",
      description: "正在校验并生成数据冷归档包。归档校验完成前，原有存储卷与工作区数据不会被提前释放。"
    };
  }
  if (workspace.state === "archived_cold") {
    const coldDeadline = workspace.coldRetentionUntil ? `冷存保护至 ${formatDate(workspace.coldRetentionUntil)}` : "冷存保护 90 天";
    const sizeText = workspace.archiveSizeBytes ? `（归档包大小 ${formatArchiveSizeBytes(workspace.archiveSizeBytes)}）` : "";
    return {
      tone: "info",
      title: "已归档・冷存保护",
      description: `数据已完整备份至私有归档${sizeText}，当前零算力零热盘费用；${coldDeadline}，可随时恢复开机或下载压缩备份。`
    };
  }
  if (workspace.state === "restoring") {
    return {
      tone: "warning",
      title: "正在恢复数据并开机",
      description: "系统正在校验归档完整性并恢复全部文件与运行环境，完成后即可直接打开访问。"
    };
  }
  if (workspace.billingMode === "serverless_ceiling" && (workspace.state === "active" || workspace.state === "running")) {
    return {
      tone: "success",
      title: "7×24 持续运行（不自动休眠）",
      description: "已预付当前周期封顶费用，长时间智能体任务不会因无访问而中断；随时手动关机省钱，剩余整天费用将原路退回账户余额。"
    };
  }
  return null;
}
