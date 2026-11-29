import { AlertCircle, ChevronDown, ChevronLeft, Copy, ExternalLink, Eye, EyeOff, LockKeyhole, RefreshCw, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";

import type { WorkspaceSecretController } from "../../app/console-controller-types.ts";
import type { ConsoleController } from "../../app/use-console-controller.ts";
import {
  formatWorkspaceBudgetUsdInput, parseWorkspaceBudgetUsdInput,
  presentWorkspaceApplicationAvailability, presentWorkspaceApplicationBinding, presentWorkspaceApplicationInstallation, presentWorkspaceBudget,
  presentWorkspaceDeliveryModel, presentWorkspaceLifecycle, presentWorkspaceRecovery, presentWorkspaceRenewal,
  presentWorkspaceResourceReadiness, presentWorkspaceRuntime
} from "../../app/workspace-experience-model.ts";
import { presentWorkspaceDelete, presentWorkspaceDeleteReason } from "../../app/workspace-delete-controller-model.ts";
import type { WorkspaceDTO, WorkspaceGatewayBudgetDTO, WorkspaceGatewayBudgetUpdateRequest, WorkspaceRuntimeDTO } from "../../api/dtos.ts";
import { Alert, Badge, Button, Checkbox, Field, SegmentedControl, requestConfirm } from "../ui/index.ts";
import { AgentDeliveryPanel } from "./AgentDeliveryPanel.tsx";
import { WorkspaceSubscriptionPanel } from "./WorkspaceSubscriptionPanel.tsx";
import { WorkspaceTransactionsPanel } from "./WorkspaceTransactionsPanel.tsx";
import { WorkspaceApplicationCredentialsPanel } from "./WorkspaceApplicationCredentialsPanel.tsx";
import { NativeDefaultAppUpgrade } from "./NativeDefaultAppUpgrade.tsx";
import { cloudIdentity } from "../../app/console-identity.ts";
import { formatDate, formatUsdMicros } from "../../console-model.ts";
import { sourceData } from "./workspace-shared.tsx";

type WorkspaceDetailController = Pick<ConsoleController,
  | "session"
  | "customerWorkspaceRead"
  | "deleteCurrentWorkspace"
  | "fabricRuntimeRead"
  | "navigate"
  | "refreshCurrentPage"
  | "refreshWorkspaceDeletion"
  | "refreshWorkspaceRenewal"
  | "sources"
  | "updateCurrentWorkspaceRenewal"
  | "updateWorkspaceBudget"
  | "workspaceBudgetBusy"
  | "workspaceDeleteBusy"
  | "workspaceDeleteIssue"
  | "workspaceDeletion"
  | "workspaceDeletionLoading"
  | "workspaceRenewalBusy"
  | "workspaceRenewalIssue"
  | "workspaceRenewalRead"
  | "workspaceRenewalLoading"
  | "workspaceSecrets"
>;
type WorkspaceBudgetViewController = Pick<WorkspaceDetailController, "refreshCurrentPage" | "sources" | "updateWorkspaceBudget" | "workspaceBudgetBusy">;
type WorkspaceMaintenanceController = Pick<WorkspaceDetailController, "updateWorkspaceBudget" | "workspaceBudgetBusy">;
type WorkspaceTechnicalViewController = Pick<WorkspaceDetailController, "fabricRuntimeRead" | "sources" | "workspaceDeleteIssue" | "workspaceDeletion" | "workspaceRenewalIssue">;

function SecretRow({ busy, label, purpose, onCopy, onHide, onReveal, revealed, value }: { busy: boolean; label: string; purpose: string; onCopy: () => void; onHide: () => void; onReveal: () => void; revealed: boolean; value?: string }) {
  return <div><dt><span>{label}</span><small>{purpose}</small></dt><dd className="credential-actions"><code>{revealed ? value || "-" : "••••••••••••"}</code>{revealed ? <><Button aria-label="隐藏" onClick={onHide} size="sm" uniform variant="ghost"><EyeOff aria-hidden size={16} /></Button><Button aria-label="复制" onClick={onCopy} size="sm" uniform variant="ghost"><Copy aria-hidden size={16} /></Button></> : <Button aria-label="显示" busy={busy} onClick={onReveal} size="sm" variant="outline"><Eye aria-hidden size={16} />显示</Button>}</dd></div>;
}

type WorkspaceBudgetLimitField = "quotaUsdMicros" | "rateLimit5hUsdMicros" | "rateLimit1dUsdMicros" | "rateLimit7dUsdMicros";
type WorkspaceBudgetForm = Record<WorkspaceBudgetLimitField, string> & { enabled: boolean };

const workspaceBudgetLimitFields: ReadonlyArray<{ field: WorkspaceBudgetLimitField; label: string }> = [
  { field: "quotaUsdMicros", label: "总额度（美元）" },
  { field: "rateLimit5hUsdMicros", label: "5 小时限额（美元）" },
  { field: "rateLimit1dUsdMicros", label: "1 天限额（美元）" },
  { field: "rateLimit7dUsdMicros", label: "7 天限额（美元）" }
];

function workspaceBudgetForm(budget: WorkspaceGatewayBudgetDTO | null): WorkspaceBudgetForm {
  return {
    quotaUsdMicros: formatWorkspaceBudgetUsdInput(budget?.quotaUsdMicros),
    rateLimit5hUsdMicros: formatWorkspaceBudgetUsdInput(budget?.rateLimit5hUsdMicros),
    rateLimit1dUsdMicros: formatWorkspaceBudgetUsdInput(budget?.rateLimit1dUsdMicros),
    rateLimit7dUsdMicros: formatWorkspaceBudgetUsdInput(budget?.rateLimit7dUsdMicros),
    enabled: budget?.enabled ?? false
  };
}

function WorkspaceBudgetPanel({ controller }: { controller: WorkspaceBudgetViewController }) {
  const budget = sourceData(controller.sources.workspaceBudget.value);
  const [form, setForm] = useState<WorkspaceBudgetForm>(() => workspaceBudgetForm(budget));
  const [errors, setErrors] = useState<Partial<Record<WorkspaceBudgetLimitField, string>>>({});

  useEffect(() => {
    setForm(workspaceBudgetForm(budget));
    setErrors({});
  }, [budget]);

  const updateLimit = (field: WorkspaceBudgetLimitField, value: string) => {
    setForm((current) => ({ ...current, [field]: value }));
    setErrors((current) => ({ ...current, [field]: "" }));
  };

  const save = () => {
    const input: WorkspaceGatewayBudgetUpdateRequest = { enabled: form.enabled };
    const nextErrors: Partial<Record<WorkspaceBudgetLimitField, string>> = {};
    for (const { field } of workspaceBudgetLimitFields) {
      const value = parseWorkspaceBudgetUsdInput(form[field]);
      if (value === null) nextErrors[field] = "请输入非负美元金额，最多 6 位小数";
      else input[field] = value;
    }
    setErrors(nextErrors);
    if (Object.keys(nextErrors).length > 0) return;
    void controller.updateWorkspaceBudget(input);
  };

  return <div className="workspace-budget-panel">
    <div className="workspace-settings-heading"><h3>预算设置</h3><p>设置 API 密钥的消费上限。</p></div>
    {budget ? <div className="workspace-details key-form">
        <div className="key-form-grid">
          {workspaceBudgetLimitFields.map(({ field, label }) => <Field description="0 表示不限额，最多 6 位小数" disabled={controller.workspaceBudgetBusy} error={errors[field]} inputMode="decimal" key={field} label={label} max="9007199254.740991" min="0" onChange={(event) => updateLimit(field, event.currentTarget.value)} required step="0.000001" type="number" value={form[field]} />)}
        </div>
        <Checkbox checked={form.enabled} disabled={controller.workspaceBudgetBusy} label="启用 API 密钥" onChange={(enabled) => setForm((current) => ({ ...current, enabled }))} />
        <dl className="data-list">
          <div><dt>状态</dt><dd>{presentWorkspaceBudget(budget.status).label}</dd></div>
          <div><dt>总额度已用</dt><dd>{formatUsdMicros(budget.quotaUsedUsdMicros)}</dd></div>
          <div><dt>5 小时已用</dt><dd>{formatUsdMicros(budget.usage5hUsdMicros)}</dd></div>
          <div><dt>1 天已用</dt><dd>{formatUsdMicros(budget.usage1dUsdMicros)}</dd></div>
          <div><dt>7 天已用</dt><dd>{formatUsdMicros(budget.usage7dUsdMicros)}</dd></div>
          <div><dt>更新时间</dt><dd>{budget.updatedAt ? formatDate(budget.updatedAt, true) : "-"}</dd></div>
        </dl>
        <div className="workspace-actions">
          <Button busy={controller.workspaceBudgetBusy} color="primary" onClick={save}>保存预算</Button>
        </div>
      </div> : controller.sources.workspaceBudget.loading && !controller.sources.workspaceBudget.value ? <div className="source-loading" aria-live="polite"><span className="spinner" />正在读取</div> : controller.sources.workspaceBudget.value?.available === false ? <Alert color="warning" indicator={<AlertCircle size={18} />} title="模型预算暂不可用" description="暂时无法确认预算设置，请稍后刷新。" actions={<Button onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button>} /> : controller.sources.workspaceBudget.error ? <Alert color="danger" title="模型预算暂不可用" description="暂时无法确认预算设置，请稍后刷新。" actions={<Button onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button>} /> : <div className="source-loading" aria-live="polite"><span className="spinner" />等待读取</div>}
  </div>;
}

function WorkspaceMaintenancePanel({ controller }: { controller: WorkspaceMaintenanceController }) {
  return <section className="workspace-maintenance-panel" aria-labelledby="workspace-maintenance-heading">
    <div className="workspace-settings-heading"><h3 id="workspace-maintenance-heading">用量维护</h3><p>仅在需要重新开始统计时重置用量。</p></div>
    <div className="workspace-actions">
      <Button busy={controller.workspaceBudgetBusy} onClick={() => void controller.updateWorkspaceBudget({ resetQuota: true })} variant="outline">重置总额度用量</Button>
      <Button busy={controller.workspaceBudgetBusy} onClick={() => void controller.updateWorkspaceBudget({ resetRateLimitUsage: true })} variant="outline">重置滚动窗口用量</Button>
    </div>
  </section>;
}

function WorkspaceAccessRows({ controller, runtime, credentials, gateway }: {
  controller: WorkspaceSecretController;
  runtime: WorkspaceRuntimeDTO;
  credentials: boolean;
  gateway: boolean;
}) {
  return <dl className="data-list">{credentials ? <><div><dt><span>登录账号</span><small>用于登录工作空间</small></dt><dd>{runtime.access?.username || controller.credential?.username || "-"}</dd></div>
    <SecretRow busy={controller.workspaceBusy} label="登录密码" purpose="用于登录工作空间" onCopy={() => void controller.copyWorkspacePassword()} onHide={controller.clear} onReveal={() => void controller.revealWorkspacePassword()} revealed={Boolean(controller.credential)} value={controller.credential?.password} /></> : null}
    {gateway ? <SecretRow busy={controller.gatewayKeyBusy} label="API 密钥" purpose="用于 Gateway API 调用" onCopy={() => void controller.copyWorkspaceKey()} onHide={controller.clear} onReveal={() => void controller.revealWorkspaceKey()} revealed={Boolean(controller.gatewayKey)} value={controller.gatewayKey?.value} /> : null}
  </dl>;
}

function WorkspaceTechnicalDetails({ controller, detail, runtime }: {
  controller: WorkspaceTechnicalViewController;
  detail: WorkspaceDTO;
  runtime: WorkspaceRuntimeDTO | null;
}) {
  const runtimeSource = controller.fabricRuntimeRead.runtime.value;
  const budgetSource = controller.sources.workspaceBudget.value;
  const budget = sourceData(budgetSource);
  return <details className="workspace-technical-details">
    <summary><span>技术详情</span><ChevronDown aria-hidden size={16} /></summary>
    <div className="workspace-technical-details__body">
      <dl className="data-list">
        <div><dt>工作空间编号</dt><dd><code>{detail.id}</code></dd></div>
        <div><dt>priceVersion</dt><dd><code>{detail.priceVersion || "-"}</code></dd></div>
        <div><dt>lifecycle status</dt><dd><code>{detail.state}</code></dd></div>
        <div><dt>renewal status</dt><dd><code>{detail.renewalStatus || "-"}</code></dd></div>
        <div><dt>runtime status</dt><dd><code>{runtime?.status || "-"}</code></dd></div>
        <div><dt>Runtime ready</dt><dd><code>{runtime ? String(runtime.ready) : "-"}</code></dd></div>
        <div><dt>Runtime ID</dt><dd><code>{runtime?.runtimeId || "-"}</code></dd></div>
        <div><dt>Runtime URL</dt><dd>{runtime?.url ? <a href={runtime.url} rel="noreferrer" target="_blank"><code>{runtime.url}</code><ExternalLink aria-hidden size={14} /></a> : "-"}</dd></div>
        <div><dt>serviceName</dt><dd><code>{runtime?.serviceName || "-"}</code></dd></div>
        <div><dt>Workspace Key ID</dt><dd><code>{budget?.keyId || detail.workspaceApiKeyId || "-"}</code></dd></div>
        <div><dt>budget status</dt><dd><code>{budget?.status || "-"}</code></dd></div>
        <div><dt>quotaUsdMicros</dt><dd><code>{budget?.quotaUsdMicros || "-"}</code></dd></div>
        <div><dt>quotaUsedUsdMicros</dt><dd><code>{budget?.quotaUsedUsdMicros || "-"}</code></dd></div>
        <div><dt>runtime source reason</dt><dd><code>{runtimeSource?.available === false ? runtimeSource.reasonCode : controller.fabricRuntimeRead.runtime.error || "-"}</code></dd></div>
        <div><dt>budget source reason</dt><dd><code>{budgetSource?.available === false ? budgetSource.reasonCode : controller.sources.workspaceBudget.error || "-"}</code></dd></div>
        <div><dt>delete reason</dt><dd><code>{controller.workspaceDeleteIssue === "unavailable" ? "workspace_delete_unavailable" : controller.workspaceDeleteIssue || "-"}</code></dd></div>
        <div><dt>delete stage</dt><dd><code>{controller.workspaceDeletion?.stage || "-"}</code></dd></div>
        <div><dt>delete phase</dt><dd><code>{controller.workspaceDeletion?.phase || "-"}</code></dd></div>
        <div><dt>delete block reason</dt><dd><code>{controller.workspaceDeletion?.reasonCode || "-"}</code></dd></div>
        <div><dt>delete last readback</dt><dd><code>{controller.workspaceDeletion?.lastReadbackAt || "-"}</code></dd></div>
        <div><dt>delete next retry</dt><dd><code>{controller.workspaceDeletion?.nextRetryAt || "-"}</code></dd></div>
        <div><dt>refund status</dt><dd><code>{controller.workspaceDeletion?.refundStatus || "-"}</code></dd></div>
        <div><dt>refund receipt</dt><dd><code>{controller.workspaceDeletion?.refundReceiptId || "-"}</code></dd></div>
        <div><dt>renewal issue</dt><dd><code>{controller.workspaceRenewalIssue || "-"}</code></dd></div>
      </dl>
      <div className="workspace-runtime-checks">
        <h3>Runtime checks</h3>
        {runtime?.checks.length ? <ul>{runtime.checks.map((check) => <li key={check.name}><code>{check.name}</code><span>{check.ok ? "true" : "false"}</span></li>)}</ul> : <p>暂无检查记录</p>}
      </div>
      {cloudIdentity ? <div className="workspace-delivery-details" data-agent-delivery>
        <h3>交付状态</h3>
        <AgentDeliveryPanel workspaceId={detail.id} />
      </div> : null}
    </div>
  </details>;
}

// The two Console identities read the customer Workspace from two owners, so
// each one renders the facts its owner actually returns. The cloud identity
// reads the Workspace owner and its delivery chain; deletion uses that same
// owner through the shared controller. The legacy identity keeps the Control
// Plane plan, renewal, budget and deletion projections.
export function WorkspaceDetailPage({ controller }: { controller: WorkspaceDetailController }) {
  return cloudIdentity
    ? <WorkspaceOwnerDetailPage controller={controller} />
    : <ControlPlaneWorkspaceDetailPage controller={controller} />;
}

type OwnerDetailTab = "overview" | "billing" | "security";

function initialOwnerDetailTab(): OwnerDetailTab {
  const value = new URLSearchParams(window.location.search).get("tab");
  return value === "billing" || value === "security" ? value : "overview";
}

function WorkspaceOwnerDetailPage({ controller }: { controller: WorkspaceDetailController }) {
  const [activeTab, setActiveTab] = useState<OwnerDetailTab>(initialOwnerDetailTab);
  const workspaceSource = controller.customerWorkspaceRead.detail.value;
  const activeWorkspaceId = workspaceSource?.available && workspaceSource.data ? workspaceSource.data.id : "";
  useEffect(() => {
    setActiveTab(initialOwnerDetailTab());
  }, [activeWorkspaceId]);

  if (controller.workspaceDeletion || controller.workspaceDeleteBusy || controller.workspaceDeletionLoading || controller.workspaceDeleteIssue === "unconfirmed") return <WorkspaceDeletionProgress controller={controller} />;
  const workspacesForbidden = controller.customerWorkspaceRead.access === "forbidden";
  const workspacesRestricted = controller.customerWorkspaceRead.access === "not_enabled" || workspacesForbidden;
  if (workspacesRestricted && !workspaceSource) return <section className="workspace-detail-page">
    <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button>
    <section className="panel">
      <div className="source-notice" data-notice-kind="permission" role="status">
        <span className="source-notice__icon" aria-hidden="true"><LockKeyhole size={20} /></span>
        <h3>{workspacesForbidden ? "无权查看工作空间" : "工作空间尚未开通"}</h3>
        <p>{workspacesForbidden ? "当前账号角色暂无工作空间访问权限，请联系管理员。" : "工作空间按白名单开通，当前账号可正常使用 OPL Gateway 与 API 余额；如需开通请联系管理员。"}</p>
        <div className="source-notice__action"><Button onClick={() => controller.navigate("/console/overview")} size="sm" variant="outline">返回概览</Button></div>
      </div>
    </section>
  </section>;
  if (controller.customerWorkspaceRead.detail.loading && !workspaceSource) return <section className="workspace-detail-page"><div className="source-loading" aria-live="polite"><span className="spinner" />正在读取</div></section>;
  if (!workspaceSource) return <section className="workspace-detail-page"><div className="source-loading" aria-live="polite"><span className="spinner" />等待读取</div></section>;
  if (workspaceSource.available === false) return <section className="workspace-detail-page">
    <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button>
    <Alert color="warning" indicator={<AlertCircle size={18} />} title="工作空间详情暂不可用" description="暂时无法确认该工作空间，请稍后重试。" actions={<Button onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button>} />
    <section className="panel workspace-technical-panel"><details className="workspace-technical-details"><summary><span>技术详情</span><ChevronDown aria-hidden size={16} /></summary><div className="workspace-technical-details__body"><dl className="data-list"><div><dt>workspace source reason</dt><dd><code>{workspaceSource.reasonCode}</code></dd></div></dl></div></details></section>
  </section>;
  if (workspaceSource.data === null) return <section className="workspace-detail-page"><div className="empty-panel"><AlertCircle /><h2>工作空间不存在</h2><p>该工作空间不存在或当前账号无权访问。</p><Button onClick={() => controller.navigate("/console/workspaces")} variant="outline">返回列表</Button></div></section>;
  const detail = workspaceSource.data;
  const lifecycle = presentWorkspaceLifecycle(detail.state);
  const accessUrl = detail.url && /^https?:\/\//.test(detail.url) ? detail.url : null;
  const selectTab = (next: OwnerDetailTab) => {
    setActiveTab(next);
    const url = new URL(window.location.href);
    if (next === "overview") url.searchParams.delete("tab");
    else url.searchParams.set("tab", next);
    window.history.replaceState(null, "", `${url.pathname}${url.search}${url.hash}`);
  };
  return (
    <section className="workspace-detail-page" data-slide="C-WS-05">
      <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button>
      <div className="workspace-detail-content">
        <section className="panel workspace-identity-panel"><div className="workspace-heading"><div><h2>{detail.name || "未命名工作空间"}</h2><div className={`workspace-availability workspace-availability--${lifecycle.known ? lifecycle.kind : "pending"}`}><strong>{lifecycle.label}</strong><span>{accessUrl ? "已就绪，可直接打开。" : "入口准备中，请稍后刷新。"}</span></div></div><div className="workspace-entry-actions"><Button color="primary" disabled={!accessUrl} onClick={() => accessUrl && window.open(accessUrl, "_blank", "noopener,noreferrer")}>打开工作空间<ExternalLink aria-hidden size={16} /></Button><Button onClick={() => controller.navigate(`/console/workspaces/${encodeURIComponent(detail.id)}/models`)} variant="outline">模型配置</Button><Button onClick={() => void controller.refreshCurrentPage()} variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button></div></div><dl className="workspace-primary-facts"><div><dt>交付模式</dt><dd>{presentWorkspaceDeliveryModel(detail.deliveryModel)}</dd></div><div><dt>资源就绪</dt><dd>{presentWorkspaceResourceReadiness(detail.resourceReadiness)}</dd></div><div><dt>应用可用</dt><dd>{presentWorkspaceApplicationAvailability(detail.applicationAvailability)}</dd></div><div><dt>权益截止</dt><dd>{formatDate(detail.paidThrough)}</dd></div></dl></section>
        <div className="workspace-detail-tabs">
          <SegmentedControl<OwnerDetailTab>
            ariaLabel="工作空间详情分类"
            onChange={selectTab}
            options={[
              { value: "overview", label: "概览与访问" },
              { value: "billing", label: "订阅与费用" },
              { value: "security", label: "安全与删除" }
            ]}
            value={activeTab}
          />
        </div>
        {activeTab === "overview" ? <>
          <WorkspaceApplicationCredentialsPanel session={controller.session} workspaceId={detail.id} />
          {controller.session && detail.state === "active" ? <NativeDefaultAppUpgrade actorId={controller.session.user.id} csrfToken={controller.session.csrfToken} onUpgraded={controller.refreshCurrentPage} workspaceId={detail.id} /> : null}
          <section className="panel workspace-technical-panel"><details className="workspace-technical-details"><summary><span>技术详情</span><ChevronDown aria-hidden size={16} /></summary><div className="workspace-technical-details__body">
            <dl className="data-list">
              <div><dt>工作空间编号</dt><dd><code>{detail.id}</code></dd></div>
              <div><dt>lifecycle status</dt><dd><code>{detail.state}</code></dd></div>
              <div><dt>delivery model</dt><dd><code>{detail.deliveryModel || "-"}</code></dd></div>
              <div><dt>resource readiness</dt><dd><code>{detail.resourceReadiness || "-"}</code></dd></div>
              <div><dt>application availability</dt><dd><code>{detail.applicationAvailability || "-"}</code></dd></div>
              <div><dt>access URL</dt><dd>{accessUrl ? <a href={accessUrl} rel="noreferrer" target="_blank"><code>{accessUrl}</code><ExternalLink aria-hidden size={14} /></a> : "-"}</dd></div>
            </dl>
            <div className="workspace-delivery-details" data-agent-delivery>
              <h3>交付状态</h3>
              <dl className="data-list"><AgentDeliveryPanel workspaceId={detail.id} /></dl>
            </div>
          </div></details></section>
        </> : null}
        {activeTab === "billing" ? <>
          <WorkspaceSubscriptionPanel onWorkspaceChanged={() => void controller.refreshCurrentPage()} session={controller.session} workspace={detail} />
          <WorkspaceTransactionsPanel session={controller.session} workspaceId={detail.id} />
        </> : null}
        {activeTab === "security" ? <>
          <section className="panel workspace-models-shortcut">
            <div className="panel-title"><h2>模型访问配置</h2><Button onClick={() => controller.navigate(`/console/workspaces/${encodeURIComponent(detail.id)}/models`)} size="sm" variant="outline">前往配置</Button></div>
            <p>配置该工作空间可用的模型。</p>
          </section>
          <WorkspaceDeletePanel controller={controller} />
        </> : null}
      </div>
    </section>
  );
}

function WorkspaceDeletePanel({ controller }: { controller: WorkspaceDetailController }) {
  const refundNotice = cloudIdentity
    ? "资源删除与退款分别确认；符合原单退款政策时自动处理，退款结果以原单回读为准。"
    : "删除和退款是独立操作；删除完成不代表退款完成，退款结果以原单回读为准。";
  return <section className="panel workspace-delete-panel"><div className="workspace-settings-heading"><h3>删除工作空间</h3><p>请先自行下载需要的数据。删除后数据无法恢复，关闭页面后仍会继续处理。{refundNotice}</p></div>{controller.workspaceDeleteIssue === "unavailable" ? <Alert color="warning" indicator={<AlertCircle size={18} />} title="工作空间删除暂不可用" description="当前无法执行删除，请稍后重试。" /> : null}<Button busy={controller.workspaceDeleteBusy} color="danger" disabled={controller.workspaceRenewalBusy || controller.workspaceRenewalRead?.recovery.state === "pending"} onClick={() => void controller.deleteCurrentWorkspace()} variant="outline"><Trash2 aria-hidden size={16} />删除工作空间</Button></section>;
}

function WorkspaceDeletionProgress({ controller }: { controller: WorkspaceDetailController }) {
  const deletion = controller.workspaceDeletion;
  const presentation = presentWorkspaceDelete(deletion);
  const title = controller.workspaceDeleteBusy ? "正在提交删除请求"
    : controller.workspaceDeleteIssue === "unconfirmed" ? "删除状态暂不可读"
    : cloudIdentity && controller.workspaceDeletionLoading && deletion?.pageState === "completed" ? "正在确认工作空间状态"
    : cloudIdentity && deletion?.status === "deleted" && (deletion.pageState === "waiting" || deletion.pageState === "retrying") ? "资源与数据已删除，操作仍在处理"
    : presentation ? presentation.title
    : "正在确认工作空间状态";
  const description = controller.workspaceDeleteIssue === "unconfirmed" ? "暂时无法确认原删除操作，请刷新状态。请勿重复删除或另行申请退款。"
    : cloudIdentity && presentation ? deletion?.status === "deleted"
      ? "资源与数据删除已确认。退款结果以原单回读为准。"
      : deletion?.status === "manual_review" ? "删除操作已暂停。请由有删除权限的管理员重新确认，系统会继续原操作；资源删除与退款分别确认。"
        : "删除在后台继续处理，可以关闭页面后再查看。资源删除与退款分别确认。"
      : presentation ? presentation.detail
        : "正在读取工作空间是否有未完成的删除操作。";
  const deleteReasonText = presentWorkspaceDeleteReason(deletion?.reasonCode);
  const deleteRetryText = deletion?.nextRetryAt ? `将于 ${formatDate(deletion.nextRetryAt)} 自动重试`
    : deletion?.pageState === "blocked" ? "已暂停，等待管理员核对"
    : deletion?.pageState === "completed" ? "无需重试"
    : "等待下一次自动重试";
  const deleteStatusTone = deletion?.status === "deleted" ? "success" : deletion?.status === "manual_review" ? "warning" : "info";
  const deleteStatusBadge = deletion?.status === "deleted" ? "已确认" : deletion?.status === "manual_review" ? "需核对" : "处理中";
  return <section className="workspace-detail-page" data-slide="C-WS-05">
    <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button>
    <section className="panel workspace-delete-panel"><div className="panel-title"><div><h2>{title}</h2><p>{description}</p></div><Badge color={deleteStatusTone}>{deleteStatusBadge}</Badge></div>
      <dl className="data-list" data-workspace-delete-progress>
        {cloudIdentity ? <>
          <div><dt>删除操作</dt><dd><code>{deletion?.operationId || "-"}</code></dd></div>
          <div><dt>资源与数据删除</dt><dd>{deletion ? deletion.status === "deleted" ? "已确认" : deletion.status === "manual_review" ? "需要核对" : "待确认" : "尚未确认"}</dd></div>
        </> : <>
          <div><dt>删除阶段</dt><dd>{presentation?.stageLabel ?? "-"}</dd></div>
          <div><dt>稳定原因</dt><dd><code>{deletion?.reasonCode || "-"}</code>{deleteReasonText ? ` ${deleteReasonText}` : ""}</dd></div>
          <div><dt>最近读回</dt><dd>{presentation?.lastReadbackLabel || "-"}</dd></div>
          <div><dt>自动重试</dt><dd>{deleteRetryText}</dd></div>
        </>}
        <div><dt>退款状态</dt><dd>{presentation?.refundLabel || (cloudIdentity ? "退款状态未知" : "尚未进入退款")}</dd></div>
        {cloudIdentity ? <>
          <div><dt>退款操作</dt><dd><code>{deletion?.refundOperationId || "-"}</code></dd></div>
          <div><dt>原操作阶段</dt><dd><code>{deletion?.phase || "-"}</code></dd></div>
        </> : <div><dt>删除回执</dt><dd><code>{deletion?.receiptId || "-"}</code></dd></div>}
      </dl>
      {cloudIdentity && deletion?.status === "manual_review" ? <Button busy={controller.workspaceDeleteBusy} disabled={controller.workspaceDeletionLoading} onClick={() => void controller.deleteCurrentWorkspace()} variant="outline">重新核对并继续删除</Button> : null}
      <Button busy={controller.workspaceDeletionLoading} disabled={controller.workspaceDeleteBusy} onClick={() => void controller.refreshWorkspaceDeletion()} variant="outline">刷新删除状态</Button>
    </section>
  </section>;
}

function ControlPlaneWorkspaceDetailPage({ controller }: { controller: WorkspaceDetailController }) {
  const workspaceRead = controller.customerWorkspaceRead;
  const runtimeRead = controller.fabricRuntimeRead;
  const workspaceSource = workspaceRead.detail.value;
  const runtime = sourceData(runtimeRead.runtime.value);
  if (controller.workspaceDeletion || controller.workspaceDeleteBusy || controller.workspaceDeletionLoading || controller.workspaceDeleteIssue === "unconfirmed") return <WorkspaceDeletionProgress controller={controller} />;
  if (workspaceRead.detail.loading && !workspaceSource) return <section className="workspace-detail-page"><div className="source-loading" aria-live="polite"><span className="spinner" />正在读取</div></section>;
  if (workspaceSource?.available === false) return <section className="workspace-detail-page">
    <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button>
    <Alert color="warning" indicator={<AlertCircle size={18} />} title="工作空间详情暂不可用" description="暂时无法确认该工作空间，请稍后重试。" actions={<Button onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button>} />
    <section className="panel workspace-technical-panel"><details className="workspace-technical-details"><summary><span>技术详情</span><ChevronDown aria-hidden size={16} /></summary><div className="workspace-technical-details__body"><dl className="data-list"><div><dt>workspace source reason</dt><dd><code>{workspaceSource.reasonCode}</code></dd></div></dl></div></details></section>
  </section>;
  if (workspaceRead.detail.error && !workspaceSource) return <section className="workspace-detail-page"><Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button><Alert color="danger" title="工作空间详情暂不可用" description="暂时无法确认该工作空间，请稍后重试。" actions={<Button onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button>} /><section className="panel workspace-technical-panel"><details className="workspace-technical-details"><summary><span>技术详情</span><ChevronDown aria-hidden size={16} /></summary><div className="workspace-technical-details__body"><dl className="data-list"><div><dt>workspace read error</dt><dd><code>{workspaceRead.detail.error}</code></dd></div></dl></div></details></section></section>;
  if (!workspaceSource) return <section className="workspace-detail-page"><div className="source-loading" aria-live="polite"><span className="spinner" />等待读取</div></section>;
  if (workspaceSource?.available && workspaceSource.data === null) return <section className="workspace-detail-page"><div className="empty-panel"><AlertCircle /><h2>工作空间不存在</h2><p>该工作空间不存在或当前账号无权访问。</p><Button onClick={() => controller.navigate("/console/workspaces")} variant="outline">返回列表</Button></div></section>;
  const detail = workspaceSource.data;
  const installation = detail.applicationInstallation ? presentWorkspaceApplicationInstallation(detail.applicationInstallation) : null;
  const runtimePresentation = runtime ? presentWorkspaceRuntime(runtime, detail.currentApplication ?? null) : null;
  const credentials = detail.currentApplication ? detail.currentApplication.capabilities.credentials : detail.applicationBinding !== "empty" && Boolean(runtime?.access);
  const gateway = detail.currentApplication ? detail.currentApplication.capabilities.gateway : detail.applicationBinding !== "empty" && Boolean(detail.workspaceApiKeyId);
  const currentRuntime = runtime?.currentApplication?.operationId === detail.currentApplication?.operationId;
  const renewalPresentation = presentWorkspaceRenewal(detail.renewalStatus);
  const recovery = controller.workspaceRenewalRead?.recovery;
  const recoveryPresentation = recovery ? presentWorkspaceRecovery(recovery) : null;
  const paidAccess = recovery?.state === "not_required" && detail.renewalStatus !== "expired_unpaid" && !["suspended", "stopped", "data_deleted"].includes(detail.state);
  const runtimeUnavailable = runtimeRead.runtime.value?.available === false;
  const runtimeLabel = !paidAccess ? recovery?.state === "pending" ? "正在恢复" : recovery ? "暂不可使用" : "正在确认" : runtimePresentation?.label || (runtimeUnavailable ? "入口暂不可用" : "正在确认");
  const runtimeDescription = !paidAccess ? recoveryPresentation?.description || "正在确认工作空间的使用权益，请查看续费状态。" : runtimePresentation?.description || (runtimeUnavailable ? "暂时无法确认工作空间入口，请稍后刷新。" : "正在确认工作空间是否可用。");
  const runtimeUrl = paidAccess && runtimePresentation?.canOpen ? runtimePresentation.url : null;
  return (
    <section className="workspace-detail-page" data-slide="C-WS-05">
      <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button>
      <div className="workspace-detail-content">
        {installation ? <Alert color={installation.tone} title={installation.title} description={installation.description} /> : null}
        <section className="panel workspace-identity-panel"><div className="workspace-heading"><div><h2>{detail.name || "未命名工作空间"}</h2><div className={`workspace-availability workspace-availability--${runtimePresentation?.kind || "pending"}`}><strong>{runtimeLabel}</strong><span>{runtimeDescription}</span></div></div><div className="workspace-entry-actions"><Button color="primary" disabled={!runtimeUrl} onClick={() => runtimeUrl && window.open(runtimeUrl, "_blank", "noopener,noreferrer")}>打开工作空间<ExternalLink aria-hidden size={16} /></Button><Button onClick={() => void controller.refreshCurrentPage()} variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button></div></div><dl className="workspace-primary-facts"><div><dt>应用</dt><dd>{presentWorkspaceApplicationBinding(detail.applicationBinding, detail.currentApplication).label}</dd></div><div><dt>套餐</dt><dd>{detail.packageId?.toUpperCase() || "-"}</dd></div><div><dt>实际月费</dt><dd>{formatUsdMicros(detail.totalUsdMicros)}</dd></div><div><dt>权益截止</dt><dd>{formatDate(detail.paidThrough)}</dd></div></dl></section>
        {credentials || gateway ? <section className="panel workspace-access-panel"><div className="panel-title"><h2>访问凭据</h2><span>敏感信息将在 60 秒后自动隐藏</span></div>
          {runtime && paidAccess && currentRuntime ? <WorkspaceAccessRows controller={controller.workspaceSecrets} runtime={runtime} credentials={credentials} gateway={gateway} /> : runtimeRead.runtime.loading && !runtimeRead.runtime.value ? <div className="source-loading" aria-live="polite"><span className="spinner" />正在读取</div> : <Alert color="warning" indicator={<AlertCircle size={18} />} title="访问凭据暂不可用" description={paidAccess ? "暂时无法确认登录信息，请稍后刷新。" : "使用权益尚未恢复，请先查看续费状态。"} actions={<Button onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button>} />}
        </section> : null}
        <section className="panel workspace-plan-panel">
          <div className="panel-title"><h2>续费与存储</h2></div>
          {controller.workspaceRenewalIssue === "unconfirmed" ? <Alert color="warning" indicator={<AlertCircle size={18} />} title="续费结果待确认" description="工作空间的续费设置尚未获得确认，请稍后刷新。" /> : null}
          {recoveryPresentation ? <Alert color="warning" title={recoveryPresentation.title} description={recoveryPresentation.description} /> : null}
          {recovery?.state !== "not_required" || controller.workspaceRenewalIssue ? <div className="workspace-actions">
            {recovery?.state === "recoverable" ? <Button busy={controller.workspaceRenewalBusy} color="primary" disabled={controller.workspaceRenewalLoading || controller.workspaceRenewalIssue === "unconfirmed" || !Number.isSafeInteger(detail.totalUsdMicros) || (detail.totalUsdMicros || 0) < 0} onClick={() => void requestConfirm({ title: "续费并恢复工作空间", description: `确认支付 ${formatUsdMicros(detail.totalUsdMicros)} 续费并恢复原工作空间？这会开启后续自动续费。充值本身不会恢复使用，原数据不提供恢复保证。`, confirmLabel: "确认续费" }).then((confirmed) => { if (confirmed) void controller.updateCurrentWorkspaceRenewal(true); })}>续费并恢复</Button> : null}
            <Button busy={controller.workspaceRenewalLoading} disabled={controller.workspaceRenewalBusy} onClick={() => void controller.refreshWorkspaceRenewal()} variant="outline">刷新续费条件</Button>
          </div> : null}
          <dl className="data-list"><div><dt>{renewalPresentation.kind === "manual" ? "续费方式" : "续费状态"}</dt><dd>{renewalPresentation.label}</dd></div>{renewalPresentation.kind === "active" && recovery?.state === "not_required" ? <div><dt>自动续费</dt><dd><Checkbox checked={detail.autoRenew === true} disabled={controller.workspaceRenewalBusy || controller.workspaceRenewalLoading || controller.workspaceDeleteBusy} label={detail.autoRenew ? "已开启" : "已关闭"} onChange={() => void controller.updateCurrentWorkspaceRenewal(!detail.autoRenew)} /></dd></div> : null}<div><dt>持久存储</dt><dd>{detail.storageGb ? `${detail.storageGb} GB` : "-"}</dd></div></dl>
          {renewalPresentation.kind === "expired_unpaid"
            ? <Alert color="warning" title="到期后的数据责任" description="数据应在到期前由您自行下载并妥善保存。到期后，平台不承担数据保管或恢复责任。" />
            : renewalPresentation.kind !== "not_applicable" ? <p>请在权益到期前自行从工作空间下载并妥善保存数据。到期后，平台不承担数据保管或恢复责任。</p> : null}
        </section>
        {paidAccess && gateway && currentRuntime ? <section className="panel workspace-settings-panel"><details className="workspace-advanced-details"><summary><span>预算与用量</span><ChevronDown aria-hidden size={16} /></summary><div className="workspace-advanced-details__body"><WorkspaceBudgetPanel controller={controller} /><WorkspaceMaintenancePanel controller={controller} /></div></details></section> : null}
        <WorkspaceDeletePanel controller={controller} />
        <section className="panel workspace-technical-panel"><WorkspaceTechnicalDetails controller={controller} detail={detail} runtime={runtime} /></section>
      </div>
    </section>
  );
}
