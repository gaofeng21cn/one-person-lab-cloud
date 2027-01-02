import { AlertCircle, ChevronDown, ChevronLeft, ExternalLink, LockKeyhole, RefreshCw, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";

import type { ConsoleController } from "../../app/use-console-controller.ts";
import { buildOplProductUrl } from "../brand/OplBrandChrome.tsx";
import {
  presentWorkspaceApplicationAvailability,
  presentWorkspaceDeliveryModel, presentWorkspaceLifecycle,
  presentWorkspaceResourceReadiness
} from "../../app/workspace-experience-model.ts";
import { presentWorkspaceDelete } from "../../app/workspace-delete-controller-model.ts";
import { Alert, Badge, Button, SegmentedControl } from "../ui/index.ts";
import { AgentDeliveryPanel } from "./AgentDeliveryPanel.tsx";
import { WorkspaceServerlessLifecyclePanel } from "./WorkspaceServerlessLifecyclePanel.tsx";
import { WorkspaceSubscriptionPanel } from "./WorkspaceSubscriptionPanel.tsx";
import { WorkspaceTransactionsPanel } from "./WorkspaceTransactionsPanel.tsx";
import { WorkspaceApplicationCredentialsPanel } from "./WorkspaceApplicationCredentialsPanel.tsx";
import { NativeDefaultAppUpgrade } from "./NativeDefaultAppUpgrade.tsx";
import { ServeStackWizardPanel } from "./ServeStackWizardPanel.tsx";
import { formatDate } from "../../console-model.ts";

type WorkspaceDetailController = Pick<ConsoleController,
  | "session"
  | "customerWorkspaceRead"
  | "deleteCurrentWorkspace"
  | "navigate"
  | "refreshCurrentPage"
  | "refreshWorkspaceDeletion"
  | "sources"
  | "workspaceDeleteBusy"
  | "workspaceDeleteIssue"
  | "workspaceDeletion"
  | "workspaceDeletionLoading"
>;

// The Console reads the customer Workspace from the Workspace owner and its
// delivery chain; deletion uses that same owner through the shared controller.
export function WorkspaceDetailPage({ controller }: { controller: WorkspaceDetailController }) {
  return <WorkspaceOwnerDetailPage controller={controller} />;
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
  const accessRunnable = detail.state === "active" || detail.state === "running";
  const accessUrl = accessRunnable && detail.url && /^https?:\/\//.test(detail.url) ? detail.url : null;
  const accessSubtitle = detail.state === "stopped_hot"
    ? "已关机节省费用，热保留期内可一键开机。"
    : detail.state === "archiving"
      ? "正在加密校验归档数据，请稍后刷新查看。"
      : detail.state === "archived_cold"
        ? "已转入 90 天冷归档保护，可下载备份或恢复并开机。"
        : detail.state === "restoring"
          ? "正在从冷归档恢复数据并开机，完成后即可访问。"
          : accessUrl
            ? "已就绪，可直接打开。"
            : "入口准备中，请稍后刷新。";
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
        <section className="panel workspace-identity-panel"><div className="workspace-heading"><div><h2>{detail.name || "未命名工作空间"}</h2><div className={`workspace-availability workspace-availability--${lifecycle.known ? lifecycle.kind : "pending"}`}><strong>{lifecycle.label}</strong><span>{accessSubtitle}</span></div></div><div className="workspace-entry-actions"><Button color="primary" disabled={!accessUrl} onClick={() => accessUrl && window.open(accessUrl, "_blank", "noopener,noreferrer")}>打开工作空间<ExternalLink aria-hidden size={16} /></Button><Button onClick={() => window.open(buildOplProductUrl("link"), "_blank", "noopener,noreferrer")} variant="outline">在 OPL Link 中连接<ExternalLink aria-hidden size={15} /></Button><Button onClick={() => controller.navigate(`/console/workspaces/${encodeURIComponent(detail.id)}/models`)} variant="outline">模型配置</Button><Button onClick={() => void controller.refreshCurrentPage()} variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button></div></div><dl className="workspace-primary-facts"><div><dt>交付模式</dt><dd>{presentWorkspaceDeliveryModel(detail.deliveryModel)}</dd></div><div><dt>资源就绪</dt><dd>{presentWorkspaceResourceReadiness(detail.resourceReadiness)}</dd></div><div><dt>应用可用</dt><dd>{presentWorkspaceApplicationAvailability(detail.applicationAvailability)}</dd></div><div><dt>权益截止</dt><dd>{formatDate(detail.paidThrough)}</dd></div></dl></section>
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
          <WorkspaceServerlessLifecyclePanel onRefresh={controller.refreshCurrentPage} onWorkspaceChanged={controller.refreshCurrentPage} session={controller.session} workspace={detail} />
          <WorkspaceApplicationCredentialsPanel session={controller.session} workspaceId={detail.id} />
          {controller.session && detail.state === "active" ? (
            <NativeDefaultAppUpgrade
              actorId={controller.session.user.id}
              csrfToken={controller.session.csrfToken}
              initialCapabilityVersionId={new URLSearchParams(window.location.search).get("deployCapabilityVersionId") || undefined}
              onUpgraded={async () => {
                const url = new URL(window.location.href);
                if (url.searchParams.has("deployCapabilityVersionId")) {
                  url.searchParams.delete("deployCapabilityVersionId");
                  window.history.replaceState(null, "", `${url.pathname}${url.search}${url.hash}`);
                }
                await controller.refreshCurrentPage();
              }}
              workspaceId={detail.id}
            />
          ) : null}
          {controller.session ? (
            <ServeStackWizardPanel
              accessUrl={accessUrl}
              csrfToken={controller.session.csrfToken}
              workspaceId={detail.id}
            />
          ) : null}
          <section className="panel workspace-technical-panel"><details className="workspace-technical-details"><summary><span>技术详情</span><ChevronDown aria-hidden size={16} /></summary><div className="workspace-technical-details__body">
            <dl className="data-list">
              <div><dt>工作空间编号</dt><dd><code>{detail.id}</code></dd></div>
              <div><dt>运行状态</dt><dd><code>{detail.state}</code></dd></div>
              {detail.billingMode ? <div><dt>计费模式</dt><dd><code>{detail.billingMode}</code></dd></div> : null}
              {detail.tierCode ? <div><dt>档位代码</dt><dd><code>{detail.tierCode}</code></dd></div> : null}
              {detail.region ? <div><dt>部署地域</dt><dd><code>{detail.region}</code></dd></div> : null}
              {detail.hotRetentionUntil ? <div><dt>热保留至</dt><dd><code>{detail.hotRetentionUntil}</code></dd></div> : null}
              {detail.coldRetentionUntil ? <div><dt>冷归档至</dt><dd><code>{detail.coldRetentionUntil}</code></dd></div> : null}
              {detail.archiveSizeBytes ? <div><dt>归档大小（字节）</dt><dd><code>{detail.archiveSizeBytes}</code></dd></div> : null}
              {detail.archiveSha256 ? <div><dt>归档校验（SHA-256）</dt><dd><code>{detail.archiveSha256}</code></dd></div> : null}
              <div><dt>交付模式</dt><dd><code>{detail.deliveryModel || "-"}</code></dd></div>
              <div><dt>资源就绪</dt><dd><code>{detail.resourceReadiness || "-"}</code></dd></div>
              <div><dt>应用可用</dt><dd><code>{detail.applicationAvailability || "-"}</code></dd></div>
              <div><dt>访问地址</dt><dd>{accessUrl ? <a href={accessUrl} rel="noreferrer" target="_blank"><code>{accessUrl}</code><ExternalLink aria-hidden size={14} /></a> : "-"}</dd></div>
            </dl>
            <div className="workspace-delivery-details" data-agent-delivery>
              <h3>交付状态</h3>
              <AgentDeliveryPanel workspaceId={detail.id} />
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
            <div className="panel-body"><p>配置该工作空间可用的模型。</p></div>
          </section>
          <WorkspaceDeletePanel controller={controller} />
        </> : null}
      </div>
    </section>
  );
}

function WorkspaceDeletePanel({ controller }: { controller: WorkspaceDetailController }) {
  const refundNotice = "资源删除与退款分别确认；符合原单退款政策时自动处理，退款结果以原单回读为准。";
  return <section className="panel workspace-delete-panel"><div className="workspace-settings-heading"><h3>删除工作空间</h3><p>请先自行下载需要的数据。删除后数据无法恢复，关闭页面后仍会继续处理。{refundNotice}</p></div>{controller.workspaceDeleteIssue === "unavailable" ? <Alert color="warning" indicator={<AlertCircle size={18} />} title="工作空间删除暂不可用" description="当前无法执行删除，请稍后重试。" /> : null}<Button busy={controller.workspaceDeleteBusy} color="danger" onClick={() => void controller.deleteCurrentWorkspace()} variant="outline"><Trash2 aria-hidden size={16} />删除工作空间</Button></section>;
}

function WorkspaceDeletionProgress({ controller }: { controller: WorkspaceDetailController }) {
  const deletion = controller.workspaceDeletion;
  const presentation = presentWorkspaceDelete(deletion);
  const title = controller.workspaceDeleteBusy ? "正在提交删除请求"
    : controller.workspaceDeleteIssue === "unconfirmed" ? "删除状态暂不可读"
    : controller.workspaceDeletionLoading && deletion?.pageState === "completed" ? "正在确认工作空间状态"
    : deletion?.status === "deleted" && (deletion.pageState === "waiting" || deletion.pageState === "retrying") ? "资源与数据已删除，操作仍在处理"
    : presentation ? presentation.title
    : "正在确认工作空间状态";
  const description = controller.workspaceDeleteIssue === "unconfirmed" ? "暂时无法确认原删除操作，请刷新状态。请勿重复删除或另行申请退款。"
    : presentation ? deletion?.status === "deleted"
      ? "资源与数据删除已确认。退款结果以原单回读为准。"
      : deletion?.status === "manual_review" ? "删除操作已暂停。请由有删除权限的管理员重新确认，系统会继续原操作；资源删除与退款分别确认。"
        : "删除在后台继续处理，可以关闭页面后再查看。资源删除与退款分别确认。"
      : presentation ? presentation.detail
        : "正在读取工作空间是否有未完成的删除操作。";
  const deleteStatusTone = deletion?.status === "deleted" ? "success" : deletion?.status === "manual_review" ? "warning" : "info";
  const deleteStatusBadge = deletion?.status === "deleted" ? "已确认" : deletion?.status === "manual_review" ? "需核对" : "处理中";
  return <section className="workspace-detail-page" data-slide="C-WS-05">
    <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />工作空间列表</Button>
    <section className="panel workspace-delete-panel"><div className="panel-title"><div><h2>{title}</h2><p>{description}</p></div><Badge color={deleteStatusTone}>{deleteStatusBadge}</Badge></div>
      <dl className="data-list" data-workspace-delete-progress>
        <div><dt>删除操作</dt><dd><code>{deletion?.operationId || "-"}</code></dd></div>
        <div><dt>资源与数据删除</dt><dd>{deletion ? deletion.status === "deleted" ? "已确认" : deletion.status === "manual_review" ? "需要核对" : "待确认" : "尚未确认"}</dd></div>
        <div><dt>退款状态</dt><dd>{presentation?.refundLabel || "退款状态未知"}</dd></div>
        <div><dt>退款操作</dt><dd><code>{deletion?.refundOperationId || "-"}</code></dd></div>
        <div><dt>原操作阶段</dt><dd><code>{deletion?.phase || "-"}</code></dd></div>
      </dl>
      <div className="panel-body">
        <div className="panel-actions">
          {deletion?.status === "manual_review" ? <Button busy={controller.workspaceDeleteBusy} disabled={controller.workspaceDeletionLoading} onClick={() => void controller.deleteCurrentWorkspace()} variant="outline">重新核对并继续删除</Button> : null}
          <Button busy={controller.workspaceDeletionLoading} disabled={controller.workspaceDeleteBusy} onClick={() => void controller.refreshWorkspaceDeletion()} variant="outline">刷新删除状态</Button>
        </div>
      </div>
    </section>
  </section>;
}
