import {
  Activity,
  Boxes,
  ChevronLeft,
  ChevronRight,
  CircleDollarSign,
  Database,
  ExternalLink,
  Globe,
  KeyRound,
  Mail,
  MonitorSmartphone,
  PackageCheck,
  Plus,
  Radar,
  Radio,
  RefreshCw,
  Search,
  Server,
  ShieldCheck,
  WalletCards,
  Waypoints,
  X
} from "lucide-react";
import { useEffect, useState, type FormEvent, type ReactNode } from "react";

import type { BatchAccountCapabilityKey, OperatorAnnouncementController, OperatorResourceReadController } from "../app/console-controller-types.ts";
import {
  activePackageEntitlementIds,
  heuristicClassificationSuggestion,
  isOperatorPlatformAdmin,
  operatorAccountPrimaryName,
  operatorSegmentFilterOptions,
  resolveOperatorSubjectDisplay,
  segmentLabel,
  segmentTone
} from "../app/operator-account-controller-model.ts";
import type { AdminConsoleRoute } from "../app/console-router.ts";
import { getRouteDisabledModuleInfo, isControllerFeatureEnabled } from "../app/feature-modules.ts";
import { useMobileViewport } from "../app/use-mobile-viewport.ts";
import type { ConsoleController } from "../app/use-console-controller.ts";
import {
  adminWalletAdjustmentBody,
  adminWalletAdjustmentOutcome,
  usdAmountToMicros,
  type AdminWalletAdjustmentKind
} from "../app/admin-wallet-controller-model.ts";
import {
  formatDailyUsdPrice,
  presentWorkspaceApplicationAvailability,
  presentWorkspaceLifecycle,
  presentWorkspaceResourceReadiness
} from "../app/workspace-experience-model.ts";
import { formatDynamicServiceLabel } from "../api/admin-services-api.ts";
import { AdminFeatureFlagsManager } from "./AdminFeatureFlagsManager.tsx";
import type {
  AnnouncementDTO,
  AnnouncementDraftRequest,
  AuthSession,
  EnrollableAccountSegment,
  OperatorAccountDTO,
  OperatorAccountSegment,
  OperatorHealthDTO,
  OperatorFabricHealthDTO,
  OperatorRuntimeHealthDTO,
  OperatorResourceDTO,
  OperatorServiceCatalogSummaryDTO,
  OperatorWorkspaceDTO,
  ReadinessFact,
  SourceEnvelope,
  WorkspaceDTO
} from "../api/dtos.ts";
import { AccountFact, AdminAccountInspector, WalletOperationReadback } from "../components/admin/AdminAccountInspector.tsx";
import { SourceState } from "../components/source/SourceState.tsx";
import { Badge, Button, Checkbox, FeatureDisabledPanel, Field, InfoPopover, Modal, SegmentedControl, Select, Tabs, Tooltip, type TabItem } from "../components/ui/index.ts";

import { formatCount, formatDate, formatUsdMicros } from "../console-model.ts";
import { AdminCatalogManager } from "./AdminCatalogManager.tsx";
import { AdminReceiptsPage } from "./AdminReceiptsPage.tsx";
import { AdminRuntimeManager } from "./AdminRuntimeManager.tsx";
import { AdminServiceOidcManager } from "./AdminServiceOidcManager.tsx";
import { AdminTenantPage } from "./AdminTenantPage.tsx";
import { OperatorRuntimeObservations } from "./OperatorRuntimeObservations.tsx";
import { observationLabel, observationReason } from "./operator-observation-presentation.ts";

import "./operator-resources.css";

type SystemDomainTab = "health" | "features" | "runtime" | "catalog" | "services" | "announcements";

const systemDomainTabs: ReadonlyArray<TabItem<SystemDomainTab>> = [
  { id: "health", label: "服务健康" },
  { id: "features", label: "能力开关与用量" },
  { id: "runtime", label: "应用运行基座" },
  { id: "catalog", label: "套餐与构建配置" },
  { id: "services", label: "应用接入与单点登录" },
  { id: "announcements", label: "平台公告" }
];

function visibleSystemDomainTabs(controller: ConsoleController): ReadonlyArray<TabItem<SystemDomainTab>> {
  const runtimeEnabled = isControllerFeatureEnabled(controller, "runtime_catalog_management");
  const announcementsEnabled = isControllerFeatureEnabled(controller, "announcements");
  return systemDomainTabs.filter((tab) => (
    ((tab.id !== "runtime" && tab.id !== "catalog") || runtimeEnabled)
    && (tab.id !== "announcements" || announcementsEnabled)
  ));
}

function systemDomainTabPath(tab: SystemDomainTab): string {
  if (tab === "announcements") return "/admin/announcements";
  if (tab === "services") return "/admin/services";
  if (tab === "features") return "/admin/system?tab=features";
  if (tab === "runtime") return "/admin/system?tab=runtime";
  if (tab === "catalog") return "/admin/system?tab=catalog";
  return "/admin/system";
}

function companionServiceIcon(iconKey?: string) {
  switch ((iconKey || "").trim().toLowerCase()) {
    case "mail":
      return Mail;
    case "network":
    case "radar":
      return Radar;
    case "radio":
      return Radio;
    case "monitor":
      return MonitorSmartphone;
    case "cpu":
      return Server;
    default:
      return Globe;
  }
}

type BadgeTone = "danger" | "info" | "secondary" | "success" | "warning";

function assertNever(value: never): never {
  throw new Error(`Unhandled admin Console route: ${JSON.stringify(value)}`);
}

function sourceData<T>(source: SourceEnvelope<T> | null | undefined): T | null {
  return source?.available ? source.data : null;
}

function sourceStatusLabel(status?: string) {
  return ({ available: "可用", empty: "暂无数据", unavailable: "暂不可用" } as Record<string, string>)[status || ""] || "暂不可用";
}

function sourceTone(status?: string): BadgeTone {
  if (status === "available") return "success";
  if (status === "empty") return "secondary";
  return "warning";
}

function statusLabel(status?: string) {
  return ({
    active: "正常",
    disabled: "已停用",
    draft: "草稿",
    failed: "失败",
    manual_review: "待人工确认",
    processing: "处理中",
    published: "已发布",
    queued: "等待处理",
    running: "运行中",
    suspended: "已暂停",
    data_deleted: "数据已删除",
    provisioning: "开通中",
    expired_unpaid: "到期未续费",
    deleting: "删除中",
    scheduled: "已排期",
    started: "已提交",
    succeeded: "已完成",
    withdrawn: "已撤下"
  } as Record<string, string>)[status || ""] || (status || "暂不可用");
}

function statusTone(status?: string): BadgeTone {
  if (["active", "published", "succeeded", "ready", "running"].includes(status || "")) return "success";
  if (["disabled", "failed"].includes(status || "")) return "danger";
  if (["manual_review", "scheduled", "processing", "queued"].includes(status || "")) return "warning";
  return "secondary";
}

function resourceKindLabel(kind?: string) {
  return ({ compute: "计算资源", storage: "存储", attachment: "挂载", runtime: "运行环境", execution: "运行资源", network: "网络", workspace_runtime: "运行环境", gateway_secret_binding: "密钥绑定", storage_attachment: "存储挂载" } as Record<string, string>)[kind || ""] || kind || "资源类型暂不可用";
}

function walletOperationKindLabel(kind: string) {
  return ({
    recharge: "充值",
    debit: "扣减",
    business_refund: "业务退款",
    charge: "消费扣款",
    refund: "系统退款"
  } as Record<string, string>)[kind] || kind;
}

function walletOperationStatusLabel(status: string) {
  return ({
    confirmed: "已确认",
    requested: "处理中",
    rejected: "已拒绝",
    unknown: "结果待确认"
  } as Record<string, string>)[status] || status;
}

function resourcesUnavailable(item: OperatorWorkspaceDTO): boolean {
  return !item.resourcesReadback?.available;
}

function WorkspaceOwnerFacts({ item }: { item: OperatorWorkspaceDTO }) {
  const facts = [
    { label: "业务状态", read: (workspace: WorkspaceDTO) => presentWorkspaceLifecycle(workspace.state).label },
    { label: "资源就绪", read: (workspace: WorkspaceDTO) => presentWorkspaceResourceReadiness(workspace.resourceReadiness) },
    { label: "应用可用", read: (workspace: WorkspaceDTO) => presentWorkspaceApplicationAvailability(workspace.applicationAvailability) }
  ];
  return <>{facts.map(({ label, read }) => <div key={label}>
    <dt>{label}</dt><dd><SourceOwner source={item.workspace} /><SourceValue source={item.workspace}>{read}</SourceValue></dd>
  </div>)}</>;
}

function OwnershipSources({
  item,
  accounts = [],
  session = null
}: {
  item: OperatorWorkspaceDTO;
  accounts?: ReadonlyArray<OperatorAccountDTO>;
  session?: AuthSession | null;
}) {
  const owner = sourceData(item.tenant)?.id;
  const creator = sourceData(item.createdBy)?.id;
  const ownerResolved = resolveOperatorSubjectDisplay(owner, accounts, session);
  const creatorResolved = resolveOperatorSubjectDisplay(creator, accounts, session);
  const ownerLabel = ownerResolved.name ? `${ownerResolved.name} · ${owner}` : (owner || "归属未知");
  const creatorLabel = creator
    ? (creatorResolved.name ? `${creatorResolved.name} (#${creator})` : creator)
    : "";
  return <div className="workspace-cell-stack">
    <span className="workspace-identifier" title={ownerLabel}>{ownerResolved.name || owner || "归属未知"}</span>
    {ownerResolved.name && owner ? <small className="workspace-identifier" title={owner}>{owner}</small> : null}
    {creator ? <small className="workspace-identifier" title={creatorLabel}>创建者 <span>{creatorLabel}</span></small> : null}
  </div>;
}

function SourceBadge({ source }: { source: SourceEnvelope<unknown> | null | undefined }) {
  const tone = sourceTone(source?.status);
  const dot = tone === "success" ? "ss-dot--ok" : tone === "danger" ? "ss-dot--bad" : tone === "warning" ? "ss-dot--warn" : "ss-dot--muted";
  return <Badge color={tone}><span aria-hidden="true" className={`ss-dot ${dot}`} />{sourceStatusLabel(source?.status)}</Badge>;
}

function SourceValue<T>({ source, children, detail = false }: { source: SourceEnvelope<T> | null | undefined; children: (data: T) => ReactNode; detail?: boolean }) {
  if (!source?.available) return <span className="source-value source-value--unavailable">暂不可用{source?.status === "unavailable" ? <small>{observationReason(source.reasonCode)}</small> : null}</span>;
  if (!detail) return <span className="source-value"><strong>{children(source.data)}</strong></span>;
  return (
    <span className="source-value">
      <strong>{children(source.data)}</strong>
      <small>{source.source} · {sourceStatusLabel(source.status)}{source.fetchedAt ? ` · ${formatDate(source.fetchedAt, true)}` : ""}</small>
    </span>
  );
}

function Pagination({ current, label, onChange, pages }: { current: number; label: string; onChange: (page: number) => void; pages: number }) {
  if (pages <= 1) return null;
  return (
    <nav aria-label={label} className="pagination">
      <Button disabled={current <= 1} onClick={() => onChange(current - 1)} size="sm" variant="outline"><ChevronLeft aria-hidden size={16} />上一页</Button>
      <span>第 {current} / {pages} 页</span>
      <Button disabled={current >= pages} onClick={() => onChange(current + 1)} size="sm" variant="outline">下一页<ChevronRight aria-hidden size={16} /></Button>
    </nav>
  );
}

function Metric({ label, note, value }: { label: string; note: string; value: string }) {
  return <article className="band-metric"><span>{label}</span><strong>{value}</strong><small>{note}</small></article>;
}

function healthStatus(source: SourceEnvelope<ReadinessFact> | null | undefined) {
  if (!source?.available || source.status === "empty") return { label: "暂不可用", tone: "warning" as BadgeTone };
  const ready = source.data.ready;
  if (ready === true) return { label: "正常", tone: "success" as BadgeTone };
  if (ready === false) return { label: "需处理", tone: "danger" as BadgeTone };
  return { label: "暂不可用", tone: "warning" as BadgeTone };
}

function overallHealth(source: SourceEnvelope<OperatorHealthDTO> | null | undefined) {
  if (!source?.available || source.status === "empty") return { label: "暂不可用", tone: "warning" as BadgeTone };
  const statuses = healthServices.map(({ key }) => healthStatus(source.data[key]));
  return statuses.find(({ tone }) => tone === "danger") ?? statuses.find(({ tone }) => tone === "warning") ?? statuses[0];
}

function SourceTable({ rows }: { rows: Array<{ label: string; source: SourceEnvelope<unknown> }> }) {
  return (
    <div aria-label="权威来源状态列表" className="table-wrap" role="region" tabIndex={0}>
      <table className="ops-table source-table">
        <thead><tr><th>来源</th><th>状态</th><th>Console 读回</th><th>权威更新时间</th></tr></thead>
        <tbody>{rows.map(({ label, source }) => (
          <tr key={label} data-state={source.status === "available" ? "active" : source.status === "empty" ? "" : "manual_review"}>
            <td><strong>{label}</strong><small>{source.source}</small></td>
            <td><SourceBadge source={source} /></td>
            <td>{source.fetchedAt ? formatDate(source.fetchedAt, true) : "暂不可用"}</td>
            <td>{source.sourceUpdatedAt ? formatDate(source.sourceUpdatedAt, true) : source.available ? "未提供时间" : "—"}</td>
          </tr>
        ))}</tbody>
      </table>
    </div>
  );
}

// The announcement vocabulary follows the owner's own commands.
//
// The Cloud announcement owner publishes one announcement per command and keeps
// The announcement owner publishes straight from the form: there is no draft
// state behind the announcement command.
const announcementCreateLabel = "发布公告";
const announcementSubmitLabel = "确认发布";
const announcementModalTitle = "发布公告";
const announcementModalDescription = "公告由公告所有者发布，发布后对所有已登录用户可见；撤下会单独确认并写入审计。";

function AnnouncementList({ announcements, controller }: {
  announcements: AnnouncementDTO[];
  controller: OperatorAnnouncementController;
}) {
  return (
    <div className="announcement-list">
      {announcements.map((announcement) => {
        const tone = statusTone(announcement.status);
        const dot = tone === "success" ? "ss-dot--ok" : tone === "danger" ? "ss-dot--bad" : tone === "warning" ? "ss-dot--warn" : "ss-dot--muted";
        return (
          <article className="announcement-item" key={announcement.id}>
            <header>
              <div><h3>{announcement.title}</h3><Badge color={tone}><span aria-hidden="true" className={`ss-dot ${dot}`} />{statusLabel(announcement.status)}</Badge></div>
              <span>{formatDate(announcement.updatedAt, true)}</span>
            </header>
            <p>{announcement.body}</p>
            <footer className="announcement-item__footer">
              <div className="announcement-item__schedule">
                <span>开始 {announcement.startsAt ? formatDate(announcement.startsAt, true) : "未设置"}</span>
                <span aria-hidden="true">·</span>
                <span>结束 {announcement.endsAt ? formatDate(announcement.endsAt, true) : "未设置"}</span>
              </div>
              <div className="table-actions">
                {announcement.status === "published" ? <Button busy={controller.busyAnnouncementIds.includes(announcement.id)} color="danger" onClick={() => void controller.withdraw(announcement.id)} size="sm" variant="outline">撤下</Button> : null}
              </div>
            </footer>
          </article>
        );
      })}
    </div>
  );
}

function AnnouncementDraftModal({ controller, onClose, open }: { controller: OperatorAnnouncementController; onClose: () => void; open: boolean }) {
  const [form, setForm] = useState<AnnouncementDraftRequest>({ title: "", body: "", startsAt: "", endsAt: "" });
  const updateForm = (field: keyof AnnouncementDraftRequest, value: string) => setForm((current) => ({ ...current, [field]: value }));
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!form.title.trim() || !form.body.trim()) return;
    const ok = await controller.create({
      title: form.title.trim(),
      body: form.body.trim(),
      ...(form.startsAt?.trim() ? { startsAt: form.startsAt.trim() } : {}),
      ...(form.endsAt?.trim() ? { endsAt: form.endsAt.trim() } : {})
    });
    if (ok) {
      setForm({ title: "", body: "", startsAt: "", endsAt: "" });
      onClose();
    }
  };
  return (
    <Modal
      className="modal"
      description={announcementModalDescription}
      footer={<><Button disabled={controller.createBusy} onClick={onClose} variant="outline">取消</Button><Button busy={controller.createBusy} color="primary" form="announcement-draft-form" type="submit">{announcementSubmitLabel}</Button></>}
      onClose={onClose}
      open={open}
      title={announcementModalTitle}
    >
      <form id="announcement-draft-form" onSubmit={submit}>
        <Field autoFocus label="标题" maxLength={120} onChange={(event) => updateForm("title", event.currentTarget.value)} required value={form.title} />
        <Field label="正文" maxLength={4000} multiline onChange={(event) => updateForm("body", event.currentTarget.value)} required rows={7} value={form.body} />
        <Field label="开始时间" onChange={(event) => updateForm("startsAt", event.currentTarget.value)} optional placeholder="2026-07-30T09:00:00Z" value={form.startsAt} />
        <Field label="结束时间" onChange={(event) => updateForm("endsAt", event.currentTarget.value)} optional placeholder="2026-08-01T09:00:00Z" value={form.endsAt} />
      </form>
    </Modal>
  );
}

function OverviewPage({ controller }: { controller: ConsoleController }) {
  const [draftOpen, setDraftOpen] = useState(false);
  const overviewSource = controller.sources.operatorOverview.value;
  const overview = sourceData(overviewSource);
  const announcementController = controller.operatorAnnouncements;
  const announcements = sourceData(announcementController.announcements.value)?.items || [];
  const health = overallHealth(overview?.health);
  const healthSource = overview?.health;
  const healthyDomainCount = healthSource?.available
    ? healthServices.filter(({ key }) => healthStatus(healthSource.data[key]).label === "正常").length
    : 0;
  const healthRatio = Math.max(12, Math.round((healthyDomainCount / healthServices.length) * 100));
  const accountsTotal = overview?.accounts.available ? overview.accounts.data.total : null;
  const accountsActive = overview?.accounts.available ? overview.accounts.data.active : null;
  const accountsDisabled = overview?.accounts.available ? overview.accounts.data.disabled : null;
  const unclassifiedCount = overview?.accounts.available ? (overview.accounts.data.unclassifiedCount ?? 0) : 0;
  const unclassifiedWithBalance = overview?.accounts.available ? (overview.accounts.data.unclassifiedWithBalanceCount ?? 0) : 0;
  const healthOk = health.label === "正常";
  const attentionPath = !healthOk ? "/admin/system" : unclassifiedWithBalance > 0 ? "/admin/accounts?segment=other" : "";
  const rows = overview ? [
    { label: "OPL Cloud 客户", source: overview.accounts },
    { label: "对外付费客户余额池", source: overview.wallet },
    { label: "OPL 账户 Gateway Key", source: overview.keys },
    { label: "对外客户 API 实际消费", source: overview.usage },
    { label: "Workspace", source: overview.workspaces },
    { label: "Fabric 资源", source: overview.resources },
    { label: "系统健康", source: overview.health }
  ] : [];
  const attentionItems = [
    !healthOk ? { key: "health", tone: "danger", title: `系统健康：${health.label}`, description: "四个服务域按最差真实状态汇总。", actionLabel: "看详情", path: "/admin/system" } : null,
    unclassifiedWithBalance > 0
      ? {
          key: "unclassified",
          tone: "warning",
          title: `${formatCount(unclassifiedWithBalance)} 位未归类高余额账号待核对`,
          description: "「其他」与内部用户不计入对外商业客户余额池；请核对有余额的未归类账号归属。",
          actionLabel: "去核对",
          path: "/admin/accounts?segment=other"
        }
      : null,
    rows.some(({ source }) => source.status === "unavailable") ? { key: "sources", tone: "warning", title: "部分权威来源暂不可用", description: "相关值未显示为零，避免误读。", actionLabel: "", path: "" } : null
  ].filter(Boolean) as Array<{ key: string; tone: "warning" | "danger"; title: string; description: string; actionLabel: string; path: string }>;

  return (
    <section className="admin-dashboard" data-slide="A-OV-01 A-OV-02">
      <section className="account-band">
        <div className="account-band-copy"><h2>运维概览</h2></div>
        <div className="band-metrics operator-metrics">
          <Metric
            label="OPL Cloud 客户"
            note={accountsTotal === null
              ? "来源暂不可用"
              : `正常 ${formatCount(accountsActive ?? 0)} · 停用 ${formatCount(accountsDisabled ?? 0)}${unclassifiedCount > 0 ? ` · 未归类 ${formatCount(unclassifiedCount)}` : ""}`}
            value={accountsTotal === null ? "暂不可用" : formatCount(accountsTotal)}
          />
          <Metric label="Workspace" note="Workspace owner" value={overview?.workspaces.available ? formatCount(overview.workspaces.data.total) : "暂不可用"} />
          <Metric label="资源" note="Fabric 聚合" value={overview?.resources.available ? formatCount(overview.resources.data.total) : "暂不可用"} />
        </div>
      </section>

      <SourceState error={controller.sources.operatorOverview.error} loading={controller.sources.operatorOverview.loading} onRetry={() => void controller.refreshCurrentPage()} showReasonCode source={overviewSource} unavailableTitle="运营概览暂不可用">
        {(data) => (
          <>
            <section className="metric-row">
              <article className="metric-card--sky"><WalletCards aria-hidden size={20} /><span>对外付费客户余额池<strong>{data.wallet.available ? formatUsdMicros(data.wallet.data.usdMicros) : "暂不可用"}</strong><small>{accountsTotal !== null ? `仅统计 ${formatCount(accountsTotal)} 位对外商业客户 · 不含内部与其他账户` : "仅统计对外商业客户 · 不含内部与其他账户"}</small>{data.wallet.status === "unavailable" ? <small>{observationReason(data.wallet.reasonCode)}</small> : null}</span></article>
              <article><Server aria-hidden size={20} /><span>Key 总数<strong>{data.keys.available ? formatCount(data.keys.data.total) : "暂不可用"}</strong><small>OPL 账户 · Gateway Key 汇总</small>{data.keys.status === "unavailable" ? <small>{observationReason(data.keys.reasonCode)}</small> : null}</span></article>
              <article><CircleDollarSign aria-hidden size={20} /><span>对外客户 API 实际消费<strong>{data.usage.available ? formatUsdMicros(data.usage.data.totalActualCostUsdMicros) : "暂不可用"}</strong><small>对外商业客户 · {data.usage.available ? `今日 ${formatUsdMicros(data.usage.data.todayActualCostUsdMicros)}` : data.usage.status === "unavailable" ? observationReason(data.usage.reasonCode) : "暂不可用"}</small></span></article>
              <article className={healthOk ? "metric-ok" : "metric-warn"}><Activity aria-hidden size={20} /><span>总体健康<strong>{health.label}</strong><small>四个服务域的最差真实状态</small><span className="metric-gauge" aria-hidden="true"><span className={`metric-gauge__fill ${healthOk ? "is-ok" : "is-warn"}`} style={{ width: `${healthOk ? 100 : healthRatio}%` }} /></span></span></article>
            </section>

            <section className="panel">
              <div className="panel-title"><div><h2>注意事项</h2><span>系统健康与数据来源</span></div>{attentionPath ? <Button color="primary" onClick={() => controller.navigate(attentionPath)} size="sm">进入处理</Button> : null}</div>
              {attentionItems.length ? <div className="attention-list">{attentionItems.map((item) => (
                <div className={`attention-card attention-card--${item.tone}`} key={item.key}>
                  <span className="attention-card__dot" aria-hidden="true" />
                  <div className="attention-card__body"><strong>{item.title}</strong><small>{item.description}</small></div>
                  {item.actionLabel && item.path ? <Button onClick={() => controller.navigate(item.path)} size="sm" variant="outline">{item.actionLabel}</Button> : null}
                </div>
              ))}</div> : <div className="attention-empty"><span aria-hidden="true" className="ss-dot ss-dot--ok" /><span>当前没有待处理事项。</span></div>}
            </section>

            <section className="panel">
              <div className="panel-title"><h2>来源状态</h2></div>
              <SourceTable rows={rows} />
            </section>
          </>
        )}
      </SourceState>

      <section className="panel" data-slide="A-OV-02">
        <div className="panel-title"><div><h2>公告管理</h2></div><div className="table-actions"><Button onClick={() => controller.navigate("/admin/announcements")} size="sm" variant="outline">管理全部公告</Button><Button color="primary" onClick={() => setDraftOpen(true)} size="sm"><Plus aria-hidden size={16} />{announcementCreateLabel}</Button></div></div>
        <SourceState empty={announcements.length === 0} emptyTitle="暂无公告" error={announcementController.announcements.error} loading={announcementController.announcements.loading} onRetry={() => void announcementController.refresh()} showReasonCode source={announcementController.announcements.value} unavailableTitle="公告暂不可用">
          {() => <AnnouncementList announcements={announcements} controller={announcementController} />}
        </SourceState>
      </section>
      <AnnouncementDraftModal controller={announcementController} onClose={() => setDraftOpen(false)} open={draftOpen} />
    </section>
  );
}

function AnnouncementsPage({ controller }: { controller: ConsoleController }) {
  const [draftOpen, setDraftOpen] = useState(false);
  const announcementController = controller.operatorAnnouncements;
  const announcements = sourceData(announcementController.announcements.value)?.items || [];
  return (
    <section className="admin-dashboard" data-slide="A-ANN-01">
      <section className="account-band">
        <div className="account-band-copy">
          <h2>系统状态</h2>
          <p>统一管理服务健康、OMA 应用运行基座、应用接入授权与平台公告发布。</p>
        </div>
      </section>
      <Tabs
        ariaLabel="系统状态分类"
        items={visibleSystemDomainTabs(controller)}
        onChange={(next) => {
          if (next === "announcements") return;
          controller.navigate(systemDomainTabPath(next));
        }}
        value="announcements"
      />
      <section className="panel">
        <div className="panel-title">
          <div><h2>公告管理</h2><span>{announcements.length ? `${announcements.length} 条` : ""}</span></div>
          <div className="table-actions">
            <Button onClick={() => void announcementController.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button>
            <Button color="primary" onClick={() => setDraftOpen(true)} size="sm"><Plus aria-hidden size={16} />{announcementCreateLabel}</Button>
          </div>
        </div>
        <SourceState empty={announcements.length === 0} emptyTitle="暂无公告" error={announcementController.announcements.error} loading={announcementController.announcements.loading} onRetry={() => void announcementController.refresh()} showReasonCode source={announcementController.announcements.value} unavailableTitle="公告暂不可用">
          {() => <AnnouncementList announcements={announcements} controller={announcementController} />}
        </SourceState>
      </section>
      <AnnouncementDraftModal controller={announcementController} onClose={() => setDraftOpen(false)} open={draftOpen} />
    </section>
  );
}

function ServicesPage({ controller }: { controller: ConsoleController }) {
  const [summary, setSummary] = useState<{
    ready: boolean;
    totalServices: number;
    enabledServices: number;
    totalClients: number;
    activeClients: number;
    dcrClients: number;
    dcrServices: number;
  }>({
    ready: false,
    totalServices: 0,
    enabledServices: 0,
    totalClients: 0,
    activeClients: 0,
    dcrClients: 0,
    dcrServices: 0
  });

  return (
    <section className="admin-dashboard" data-slide="A-SVC-01">
      <section className="account-band">
        <div className="account-band-copy">
          <h2>系统状态</h2>
          <p>统一管理生态应用的单点登录权限、默认开放范围，以及外部 AI 工具自助接入（保存即生效，无需重启）。</p>
        </div>
        <div className="band-metrics">
          <Metric
            label="已接入应用"
            note={summary.ready ? `共 ${formatCount(summary.totalServices)} 项应用` : "实时目录"}
            value={summary.ready ? `${formatCount(summary.enabledServices)} 已启用` : "读取中"}
          />
          <Metric
            label="登录客户端"
            note={summary.ready ? `管理员 ${formatCount(summary.totalClients - summary.dcrClients)} · AI 自助 ${formatCount(summary.dcrClients)}` : "SSO 与 MCP"}
            value={summary.ready ? `${formatCount(summary.activeClients)} 有效` : "读取中"}
          />
          <Metric
            label="外部 AI 自助接入"
            note={summary.ready ? (summary.dcrServices > 0 ? `${formatCount(summary.dcrServices)} 项开放白名单` : "默认全部关闭") : "受控 DCR"}
            value={summary.ready ? (summary.dcrServices > 0 ? "已开启" : "未开启") : "读取中"}
          />
        </div>
      </section>
      <Tabs
        ariaLabel="系统状态分类"
        items={visibleSystemDomainTabs(controller)}
        onChange={(next) => {
          if (next === "services") return;
          controller.navigate(systemDomainTabPath(next));
        }}
        value="services"
      />
      {controller.session?.isOperator ? (
        <AdminServiceOidcManager
          companionGrantsEnabled={isControllerFeatureEnabled(controller, "companion_service_grants")}
          csrfToken={controller.session.csrfToken}
          key={`${controller.session.user.id}:${controller.session.csrfToken}`}
          oidcDcrEnabled={isControllerFeatureEnabled(controller, "oidc_dynamic_registration")}
          oidcProviderEnabled={isControllerFeatureEnabled(controller, "oidc_provider")}
          onCopyText={controller.copyText}
          onSummaryChange={setSummary}
          refreshNonce={controller.refreshNonce}
        />
      ) : null}
    </section>
  );
}

type AccountDialog = "provision" | "wallet" | "";

function AccountCapabilityIcons({
  account,
  serviceCatalog = [],
  variant = "table"
}: {
  account: OperatorAccountDTO;
  serviceCatalog?: ReadonlyArray<OperatorServiceCatalogSummaryDTO>;
  variant?: "table" | "card";
}) {
  const active = account.status === "active";
  const catalogById = new Map(serviceCatalog.map((entry) => [entry.serviceId, entry]));
  const serviceById = new Map((account.serviceEntitlements ?? []).map((item) => [item.serviceId, item]));
  const gatewayEnt = serviceById.get("llm_gateway");
  const linkRemoteEnt = serviceById.get("link_remote");
  const activePackages = activePackageEntitlementIds(account);
  const coreIds = new Set(["llm_gateway", "link_remote", "link_relay"]);
  const companionIds = Array.from(new Set([
    ...serviceCatalog.filter((entry) => entry.enabled && !coreIds.has(entry.serviceId)).map((entry) => entry.serviceId),
    ...(account.serviceEntitlements ?? []).filter((item) => !coreIds.has(item.serviceId)).map((item) => item.serviceId)
  ]));

  const companionSlots = companionIds.map((serviceId) => {
    const ent = serviceById.get(serviceId);
    const cat = catalogById.get(serviceId);
    const label = formatDynamicServiceLabel(serviceId, ent?.displayName || cat?.displayName);
    const mode = ent?.admissionMode || cat?.admissionMode || "active_gateway_default_with_overrides";
    const defaultEnabled = mode === "allowlist_only"
      ? false
      : mode === "commercial_customer_default_with_overrides"
        ? account.segment === "external_commercial"
        : mode === "commercial_and_internal_default_with_overrides"
          ? account.segment === "external_commercial" || account.segment === "internal_staff"
          : true;
    const enabled = active && (ent ? ent.effectiveEnabled : defaultEnabled);
    const isAdminRole = enabled && (ent?.role || "user").trim().toLowerCase() === "admin";
    const override = Boolean(ent?.hasExplicitOverride);
    const suffixParts = [
      ...(isAdminRole ? ["管理员"] : []),
      ...(override ? ["手动覆写"] : [])
    ];
    return {
      key: serviceId,
      label,
      icon: companionServiceIcon(ent?.iconKey || cat?.iconKey),
      enabled,
      override,
      isAdminRole,
      detailLabel: suffixParts.length > 0 ? `${label}（${suffixParts.join(" · ")}）` : label,
      tip: `${label}：${enabled ? (isAdminRole ? "已启用（管理员）" : "已启用") : "已停用"}`
    };
  });

  const slots = [
    {
      key: "gateway",
      label: "OPL Gateway",
      icon: KeyRound,
      enabled: active && (gatewayEnt ? gatewayEnt.effectiveEnabled : true),
      override: Boolean(gatewayEnt?.hasExplicitOverride),
      isAdminRole: false,
      detailLabel: gatewayEnt?.hasExplicitOverride ? "OPL Gateway（手动覆写）" : "OPL Gateway",
      tip: `OPL Gateway：${active && (gatewayEnt ? gatewayEnt.effectiveEnabled : true) ? "已启用" : "已停用"}`
    },
    {
      key: "workspace",
      label: "Workspace 新购",
      icon: Boxes,
      enabled: active && Boolean(account.workspacePurchaseEnabled),
      override: Boolean(account.workspacePurchaseExplicit),
      isAdminRole: false,
      detailLabel: account.workspacePurchaseExplicit ? "Workspace 新购（手动覆写）" : "Workspace 新购",
      tip: `Workspace 新购：${active && account.workspacePurchaseEnabled ? "可新购 Workspace" : "不可新购 Workspace"}`
    },
    {
      key: "link_remote",
      label: "OPL Link 直连",
      icon: MonitorSmartphone,
      enabled: active && (linkRemoteEnt ? linkRemoteEnt.effectiveEnabled : true),
      override: Boolean(linkRemoteEnt?.hasExplicitOverride),
      isAdminRole: false,
      detailLabel: linkRemoteEnt?.hasExplicitOverride ? "OPL Link 直连（手动覆写）" : "OPL Link 直连",
      tip: `OPL Link 直连：${active && (linkRemoteEnt ? linkRemoteEnt.effectiveEnabled : true) ? "已启用" : "已停用"}`
    },
    {
      key: "link_relay",
      label: "OPL Link 云端中转",
      icon: Waypoints,
      enabled: active && Boolean(account.linkRelayEnabled),
      override: Boolean(account.linkRelayExplicit),
      isAdminRole: false,
      detailLabel: account.linkRelayExplicit ? "OPL Link 云端中转（手动覆写）" : "OPL Link 云端中转",
      tip: `OPL Link 云端中转：${active && account.linkRelayEnabled ? "已启用" : "仅直连"}`
    },
    ...companionSlots,
    {
      key: "packages",
      label: "私有软件白名单",
      icon: PackageCheck,
      enabled: active && activePackages.length > 0,
      override: activePackages.length > 0,
      isAdminRole: false,
      detailLabel: activePackages.length > 0 ? `私有软件白名单（${activePackages.join("、")}）` : "私有软件白名单",
      tip: activePackages.length > 0 ? `私有软件白名单：${activePackages.join("、")}` : "私有软件白名单：未授权"
    }
  ];

  const enabledSlots = slots.filter((slot) => slot.enabled);
  if (enabledSlots.length === 0) {
    return (
      <span aria-label="已开放能力：未开放" className="capability-icon-matrix" role="list">
        <span className="capability-empty" data-capability-empty="true">未开放</span>
      </span>
    );
  }

  const collapseOverflow = variant === "table" && enabledSlots.length > 6;
  const visibleSlots = collapseOverflow ? enabledSlots.slice(0, 5) : enabledSlots;
  const hiddenSlots = collapseOverflow ? enabledSlots.slice(5) : [];

  return (
    <span aria-label="已开放能力" className="capability-icon-matrix" role="list">
      {visibleSlots.map(({ key, icon: Icon, override, isAdminRole, tip }) => (
        <Tooltip compact content={tip} key={key}>
          <span
            aria-label={tip}
            className={`capability-icon-slot is-enabled ${override ? "is-override" : ""} ${isAdminRole ? "is-admin-role" : ""}`}
            data-capability={key}
            data-enabled="true"
            role="listitem"
          >
            <Icon aria-hidden size={14} />
          </span>
        </Tooltip>
      ))}
      {hiddenSlots.length > 0 ? (
        <Tooltip
          content={(
            <div className="capability-overflow-list">
              <strong>其余已启用能力（{hiddenSlots.length}）</strong>
              <ul>
                {hiddenSlots.map((slot) => (
                  <li key={slot.key}>{slot.detailLabel}</li>
                ))}
              </ul>
            </div>
          )}
        >
          <button
            aria-label={`其余 ${hiddenSlots.length} 项已启用能力：${hiddenSlots.map((slot) => slot.detailLabel).join("、")}`}
            className="capability-overflow-chip"
            data-capability-overflow={String(hiddenSlots.length)}
            onClick={(event) => event.stopPropagation()}
            type="button"
          >
            +{hiddenSlots.length}
          </button>
        </Tooltip>
      ) : null}
    </span>
  );
}

function OperatorAccountMobileCard({ account, serviceCatalog, checked, selected, onInspect, onToggleSelect }: {
  account: OperatorAccountDTO;
  serviceCatalog?: ReadonlyArray<OperatorServiceCatalogSummaryDTO>;
  checked: boolean;
  selected: boolean;
  onInspect: (account: OperatorAccountDTO) => void;
  onToggleSelect: (accountId: string, checked: boolean) => void;
}) {
  const isAdmin = isOperatorPlatformAdmin(account);
  const suggestion = heuristicClassificationSuggestion(account);
  const primaryName = operatorAccountPrimaryName(account);
  return (
    <article
      className={`operator-object-card operator-account-mobile-card ${selected ? "is-selected" : ""}`}
      onClick={() => onInspect(account)}
    >
      <header className="operator-object-card__header">
        <span className="operator-account-mobile-card__identity">
          <span className="account-select-box" onClick={(event) => event.stopPropagation()}>
            <Checkbox
              checked={checked}
              label={<span className="sr-only">选择 {account.email}</span>}
              onChange={(nextChecked) => onToggleSelect(account.accountId, nextChecked)}
            />
          </span>
          <span>
            <strong>{primaryName}</strong>
            <span className="account-identity-sub">
              <span title={account.email}>{account.email}</span>
              {account.sub2apiUserId ? <code>#{account.sub2apiUserId}</code> : null}
            </span>
            <small className="account-identity-meta">
              {isAdmin ? <span className="account-role-pill account-role-pill--admin">管理员</span> : null}
              <Badge color={segmentTone(account.segment)}>{segmentLabel(account.segment)}</Badge>
              {suggestion ? <span className="account-heuristic-tag">{suggestion.badge}</span> : null}
            </small>
          </span>
        </span>
        <Badge color={statusTone(account.status)}>
          <span aria-hidden="true" className={`ss-dot ${account.status === "active" ? "ss-dot--ok" : "ss-dot--bad"}`} />
          {statusLabel(account.status)}
        </Badge>
      </header>
      <dl className="operator-object-card__facts operator-account-mobile-facts">
        <div className="operator-object-card__wide"><dt>已开放能力</dt><dd><AccountCapabilityIcons account={account} serviceCatalog={serviceCatalog} variant="card" /></dd></div>
        <div><dt>可用余额</dt><dd><AccountFact source={account.wallet}>{(wallet) => <strong>{formatUsdMicros(wallet.usdMicros)}</strong>}</AccountFact></dd></div>
        <div title="近 30 天实际消费"><dt>近 30 天 API 消费</dt><dd><AccountFact source={account.usage}>{(usage) => <strong>{formatUsdMicros(usage.totalActualCostUsdMicros)}</strong>}</AccountFact></dd></div>
      </dl>
      <div className="operator-card-actions">
        <Button
          aria-label={`查看 ${account.email} 详情与权限`}
          onClick={(event) => { event.stopPropagation(); onInspect(account); }}
          size="sm"
          variant="outline"
        >
          管理权限<ChevronRight aria-hidden size={14} />
        </Button>
      </div>
    </article>
  );
}

// The account-opening receipt.
//
// The owner accepts the command and answers with its own receipt: the
// operation it writes, the account the command is about, the eligibility it
// granted and its own poll cadence. A receipt that is not yet succeeded is an
// open command, so the Console shows the receipt and the operation to poll
// instead of an account the owner has not opened.
function ProvisionAccountReceipt({ controller, email, account }: {
  controller: ConsoleController;
  email: string;
  account: OperatorAccountDTO | null;
}) {
  const receipt = controller.operatorAccounts.provisionOperation;
  const step = controller.operatorAccounts.provisionStep;
  if (!receipt) return null;
  const succeeded = receipt.status === "succeeded";
  return (
    <section className="wallet-adjustment-readback" data-slide="A-ACC-02">
      <div className="inline-notice">
        <span>
          {succeeded
            ? "账户映射已完成权威读回"
            : receipt.status === "awaiting_confirmation"
              ? "开户命令已受理，等待所有者确认结果"
              : "开户命令已受理，正在开通中"}
        </span>
      </div>
      <dl className="data-list">
        <div><dt>登录邮箱</dt><dd>{email}</dd></div>
        <div><dt>Account ID</dt><dd>{receipt.accountId}</dd></div>
        <div><dt>operation ID</dt><dd>{receipt.operationId}</dd></div>
        <div><dt>命令状态</dt><dd>{receipt.status}</dd></div>
        <div><dt>授予的 Workspace 购买资格</dt><dd>{receipt.workspacePurchaseEnabled ? "是" : "否"}</dd></div>
        <div><dt>轮询间隔（秒）</dt><dd>{receipt.pollAfterSeconds ? String(receipt.pollAfterSeconds) : "终态，已停止轮询"}</dd></div>
        <div><dt>步骤</dt><dd>{step ? `${step.stage} · ${step.observationResult || step.status}` : "暂不可用"}</dd></div>
        <div><dt>步骤错误码</dt><dd>{step?.errorCode || "—"}</dd></div>
        {account?.consoleUserId ? <div><dt>Console User ID</dt><dd>{account.consoleUserId}</dd></div> : null}
        <div><dt>Sub2API User ID</dt><dd>{account?.gatewayIdentity.available ? account.gatewayIdentity.data.userId : account?.sub2apiUserId || "暂不可用"}</dd></div>
      </dl>
      {!succeeded ? (
        <div className="page-actions">
          <span>该命令尚未完成，请按 operation ID 轮询所有者结果。</span>
          <Button busy={controller.operatorAccounts.provisionBusy} onClick={() => void controller.operatorAccounts.refreshProvisionStep()} size="sm" variant="outline">
            <RefreshCw aria-hidden size={14} />刷新步骤
          </Button>
        </div>
      ) : null}
    </section>
  );
}

function ProvisionAccountModal({ controller, onClose, open }: { controller: ConsoleController; onClose: () => void; open: boolean }) {
  const [form, setForm] = useState({
    email: "",
    password: "",
    name: "",
    admission: "full_cloud_customer" as "full_cloud_customer" | "gateway_only",
    segment: "external_commercial" as EnrollableAccountSegment
  });
  const [submittedEmail, setSubmittedEmail] = useState("");
  const [account, setAccount] = useState<OperatorAccountDTO | null>(null);
  const updateForm = (field: keyof typeof form, value: string) => setForm((current) => ({ ...current, [field]: value }));
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!form.email.trim() || !form.password) return;
    const email = form.email.trim();
    controller.operatorAccounts.setProvisionOperation(null);
    const operation = await controller.operatorAccounts.provision({
      email,
      password: form.password,
      admission: form.admission,
      ...(form.segment !== "external_commercial" ? { segment: form.segment } : {}),
      ...(form.name.trim() ? { name: form.name.trim() } : {})
    });
    if (operation) {
      setSubmittedEmail(email);
      setAccount(operation.account);
      setForm((value) => ({ ...value, password: "" }));
    }
  };
  const close = () => {
    setForm({ email: "", password: "", name: "", admission: "full_cloud_customer", segment: "external_commercial" });
    setSubmittedEmail("");
    setAccount(null);
    controller.operatorAccounts.setProvisionOperation(null);
    onClose();
  };
  const receipt = controller.operatorAccounts.provisionOperation;
  return (
    <Modal
      className="modal"
      description="将创建 Account、Console User、Sub2API 身份及一对一映射；产品范围与商业分组决定默认开放的能力。"
      footer={receipt
        ? <Button onClick={close} variant="outline">完成</Button>
        : <><Button disabled={controller.operatorAccounts.provisionBusy} onClick={close} variant="outline">取消</Button><Button busy={controller.operatorAccounts.provisionBusy} color="primary" form="provision-account-form" type="submit">开通用户</Button></>}
      onClose={close}
      open={open}
      title="开通用户"
    >
      {receipt ? (
        <ProvisionAccountReceipt account={account} controller={controller} email={submittedEmail} />
      ) : (
        <form id="provision-account-form" onSubmit={submit}>
          <Field autoComplete="email" autoFocus label="登录邮箱" onChange={(event) => updateForm("email", event.currentTarget.value)} required type="email" value={form.email} />
          <Field autoComplete="new-password" label="初始密码" onChange={(event) => updateForm("password", event.currentTarget.value)} required type="password" value={form.password} />
          <Field label="姓名" onChange={(event) => updateForm("name", event.currentTarget.value)} optional value={form.name} />
          <div className="provision-admission-field">
            <div className="inspector-capability-row__title">
              <span>商业运营分组</span>
              <InfoPopover label="查看分组默认权限策略" title="商业分组默认策略">
                <p><strong>OPL Cloud 客户</strong>：计入商业汇总，默认开放全部自助能力。</p>
                <p><strong>内部用户</strong>：不计入商业汇总，默认开放 Gateway 与 Link 中转。</p>
                <p><strong>其他</strong>：默认开放 Gateway 与 Link 直连，可在用户详情按需覆写。</p>
              </InfoPopover>
            </div>
            <Select
              aria-label="商业运营分组"
              onChange={(value) => updateForm("segment", value as EnrollableAccountSegment)}
              options={[
                { value: "external_commercial", label: "OPL Cloud 客户" },
                { value: "internal_staff", label: "内部用户" },
                { value: "other", label: "其他" }
              ]}
              value={form.segment}
            />
          </div>
          <div className="provision-admission-field">
            <span>产品范围</span>
            <SegmentedControl
              ariaLabel="账户产品范围"
              block
              onChange={(value) => updateForm("admission", value)}
              options={[
                { value: "full_cloud_customer", label: "完整 Cloud 客户" },
                { value: "gateway_only", label: "仅 Gateway" }
              ]}
              value={form.admission}
            />
          </div>
        </form>
      )}
    </Modal>
  );
}

type PermissionFilter = "all" | "eligible" | "relay" | "restricted" | "admin" | "disabled";

function WalletAdjustmentModal({ account, controller, onClose }: { account: OperatorAccountDTO | null; controller: ConsoleController; onClose: () => void }) {
  const [form, setForm] = useState<{ kind: AdminWalletAdjustmentKind; amountUsd: string; reason: string; originalChargeOperationId: string }>({
    kind: "recharge",
    amountUsd: "",
    reason: "",
    originalChargeOperationId: ""
  });
  const wallet = controller.adminWallet;
  const open = Boolean(account);
  const tenantId = account?.tenantId?.trim() || "";

  useEffect(() => {
    if (!open || !tenantId) return;
    void wallet.load(tenantId);
  }, [open, tenantId, wallet.load]);

  const updateForm = (field: keyof typeof form, value: string) => setForm((current) => ({ ...current, [field]: value }));
  const reset = () => {
    setForm({ kind: "recharge", amountUsd: "", reason: "", originalChargeOperationId: "" });
    wallet.reset();
    onClose();
  };
  const boundReady = Boolean(account?.tenantId?.trim() && account.walletBindingActive);
  const amountMicros = usdAmountToMicros(form.amountUsd);
  const body = adminWalletAdjustmentBody(
    form.kind,
    amountMicros || "",
    form.reason,
    form.originalChargeOperationId
  );
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!account || !boundReady || !tenantId || !body) return;
    void wallet.submit(tenantId, body).then((answer) => {
      if (answer && adminWalletAdjustmentOutcome(answer) === "succeeded") {
        void controller.operatorAccounts.refresh();
      }
    });
  };
  const valid = Boolean(account && boundReady && body);
  const records = wallet.records.value?.available ? wallet.records.value.data.items : [];
  const activeOperation = wallet.operation && wallet.operation.resourceId === tenantId ? wallet.operation : null;
  const targetName = account ? operatorAccountPrimaryName(account) : "";
  return (
    <Modal
      className="modal wallet-adjustment-modal"
      description={account ? `目标用户：${targetName}（${account.email} · #${account.sub2apiUserId || account.accountId}）` : undefined}
      footer={<><Button disabled={wallet.busy} onClick={reset} variant="outline">关闭</Button>{activeOperation ? null : <Button busy={wallet.busy} color="primary" disabled={!valid} form="wallet-adjustment-form" type="submit">确认操作</Button>}</>}
      onClose={reset}
      open={open}
      title="余额操作"
    >
      {account ? (
        <div data-slide="A-ACC-03">
          {activeOperation ? null : <>
            <div className="wallet-target-card">
              <div className="wallet-target-card__id"><small>{tenantId ? "目标用户 / 绑定租户" : "目标用户"}</small><strong>{targetName}</strong><code>{tenantId ? `${account.email} · ${tenantId}` : `${account.email} · #${account.sub2apiUserId || account.accountId}`}</code></div>
              <div className="wallet-target-card__balance"><AccountFact source={account.wallet}>{(data) => <><small>当前余额</small><strong>{formatUsdMicros(data.usdMicros)}</strong></>}</AccountFact></div>
            </div>
            <form id="wallet-adjustment-form" onSubmit={submit}>
              <div className="wallet-kind-picker">
                <span className="wallet-kind-picker__label">操作类型</span>
                <SegmentedControl ariaLabel="操作类型" block onChange={(kind) => setForm((value) => ({ ...value, kind: kind as AdminWalletAdjustmentKind }))} options={[{ value: "recharge", label: "充值" }, { value: "debit", label: "扣减" }, { value: "business_refund", label: "业务退款" }]} value={form.kind} />
              </div>
              <div className="wallet-amount-row">
                <Field inputMode="decimal" label="金额（USD）" min="0.000001" onChange={(event) => updateForm("amountUsd", event.currentTarget.value)} required step="0.000001" type="number" value={form.amountUsd} />
              </div>
              <Field label="业务原因" maxLength={1024} multiline onChange={(event) => updateForm("reason", event.currentTarget.value)} required rows={3} value={form.reason} />
              {form.kind === "business_refund" ? <Field label="原扣款流水 ID" onChange={(event) => updateForm("originalChargeOperationId", event.currentTarget.value)} required value={form.originalChargeOperationId} /> : null}
            </form>
          </>}
          <WalletOperationReadback controller={controller} tenantId={tenantId} />
          {tenantId ? (
            <details className="wallet-readback-facts" open>
              <summary>最近充值与调账记录</summary>
              {wallet.records.loading && records.length === 0 ? <p className="account-read-only">正在读取流水记录…</p> : null}
              {wallet.records.error ? <p className="account-read-only">{wallet.records.error}</p> : null}
              {!wallet.records.loading && !wallet.records.error && records.length === 0 ? <p className="account-read-only">暂无充值与调账流水</p> : null}
              {records.length > 0 ? (
                <div className="table-wrap">
                  <table>
                    <thead><tr><th>时间</th><th>类型</th><th>金额</th><th>状态</th><th>原因</th></tr></thead>
                    <tbody>
                      {records.map((item) => (
                        <tr key={item.id}>
                          <td>{formatDate(item.createdAt, true)}</td>
                          <td>{walletOperationKindLabel(item.kind)}</td>
                          <td>{formatUsdMicros(item.amountUSDMicros)}</td>
                          <td>{walletOperationStatusLabel(item.status)}</td>
                          <td>{item.reason || "—"}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : null}
            </details>
          ) : null}
        </div>
      ) : null}
    </Modal>
  );
}
function AccountsPage({ controller }: { controller: ConsoleController }) {
  const [dialog, setDialog] = useState<AccountDialog>("");
  const [inspectedAccountId, setInspectedAccountId] = useState("");
  const [walletAccountId, setWalletAccountId] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [permissionFilter, setPermissionFilter] = useState<PermissionFilter>("all");
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [batchMode, setBatchMode] = useState<"segment" | "capability">("segment");
  const [batchSegment, setBatchSegment] = useState<OperatorAccountSegment>("internal_staff");
  const [batchBillingGroup, setBatchBillingGroup] = useState("");
  const [batchCapability, setBatchCapability] = useState<BatchAccountCapabilityKey>("workspace_purchase");
  const accountController = controller.operatorAccounts;
  const pageData = sourceData(accountController.accounts.value);
  const accounts = pageData?.items || [];
  const summary = pageData?.summary;
  const inspectedAccount = accounts.find((account) => account.accountId === inspectedAccountId) || null;
  const walletAccount = accounts.find((account) => account.accountId === walletAccountId) || null;

  useEffect(() => {
    setSelectedIds((prev) => prev.filter((id) => accounts.some((account) => account.accountId === id)));
  }, [accounts]);

  const openInspector = (account: OperatorAccountDTO) => {
    setInspectedAccountId(account.accountId);
  };
  const openWallet = (account: OperatorAccountDTO) => {
    setWalletAccountId(account.accountId);
    setDialog("wallet");
  };
  const resetFilters = () => {
    setSearchQuery("");
    setPermissionFilter("all");
    if (accountController.searchQuery) {
      void accountController.searchAccounts("");
    }
  };
  const toggleSelected = (accountId: string, checked: boolean) => {
    setSelectedIds((current) => (
      checked
        ? (current.includes(accountId) ? current : [...current, accountId])
        : current.filter((id) => id !== accountId)
    ));
  };
  const submitBatchClassification = async (event: FormEvent) => {
    event.preventDefault();
    if (selectedIds.length === 0 || accountController.batchBusy) return;
    const ok = await accountController.batchSetAccountClassifications(selectedIds, {
      segment: batchSegment,
      ...(batchBillingGroup.trim() ? { billingGroup: batchBillingGroup.trim() } : {})
    });
    if (ok) {
      setSelectedIds([]);
      setBatchBillingGroup("");
    }
  };
  const submitBatchCapability = async (enabled: boolean) => {
    if (selectedIds.length === 0 || accountController.batchBusy) return;
    const ok = await accountController.batchSetAccountCapability(selectedIds, batchCapability, enabled);
    if (ok) {
      setSelectedIds([]);
    }
  };

  const segmentCountFor = (id: string): number | undefined => {
    if (!summary) return undefined;
    switch (id) {
      case "external_commercial":
        return summary.externalCommercialCount;
      case "internal_staff":
        return summary.internalStaffCount;
      case "other":
        return (summary.otherCount ?? 0) + summary.sandboxTestCount + summary.unclassifiedCount;
      case "all":
        return summary.totalGatewayUsers;
      default:
        return undefined;
    }
  };

  return (
    <>
      <div className={`accounts-master-detail ${inspectedAccount ? "has-inspector" : ""}`}>
        <section className="panel" data-slide="A-ACC-01 A-ACC-02 A-ACC-03">
          <div className="panel-title operator-accounts-panel-title">
            <div className="operator-accounts-title"><h2>用户与权限</h2></div>
            <div className="operator-accounts-panel-actions">
              {accountController.accounts.loading && accountController.accounts.value ? <small role="status" aria-busy="true">正在读取账户…</small> : null}
              <Button aria-label="刷新账户列表" disabled={accountController.accounts.loading} onClick={() => void accountController.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />刷新</Button>
              <Button disabled={accountController.relaySeedBusy || accountController.accounts.loading} onClick={() => void accountController.seedActiveLinkRelayEntitlements()} size="sm" variant="outline"><ShieldCheck aria-hidden size={14} />{accountController.relaySeedBusy ? "补录中…" : "补录存量 Relay 白名单"}</Button>
              <Button color="primary" onClick={() => setDialog("provision")}><Plus aria-hidden size={16} />开通用户</Button>
            </div>
          </div>

          <div aria-label="商业运营分组" className="operator-accounts-segments" role="tablist">
            {operatorSegmentFilterOptions.map((option) => {
              const count = segmentCountFor(option.id);
              const active = accountController.segment === option.id;
              return (
                <button
                  aria-selected={active}
                  className={`operator-accounts-segment-tab ${active ? "is-active" : ""}`}
                  key={option.id}
                  onClick={() => {
                    setSelectedIds([]);
                    void accountController.changeSegment(option.id);
                  }}
                  role="tab"
                  type="button"
                >
                  <span>{option.label}</span>
                  {typeof count === "number" ? <span className="ss-filter-chip__count">{formatCount(count)}</span> : null}
                </button>
              );
            })}
          </div>

          <SourceState empty={accounts.length === 0 && !accountController.searchQuery} emptyTitle={accountController.segment === "unclassified" ? "当前没有待分类用户" : "当前分组暂无用户"} error={accountController.accounts.error} loading={accountController.accounts.loading} onRetry={() => void accountController.refresh()} showReasonCode unavailableDescription={accountController.accounts.error || undefined} source={accountController.accounts.value} unavailableTitle="账户数据暂不可用">
            {(data) => {
              const items = data.items;
              const activeCount = items.filter((item) => item.status === "active").length;
              const disabledCount = items.filter((item) => item.status !== "active").length;
              const eligibleCount = items.filter((item) => item.workspacePurchaseEnabled).length;
              const relayCount = items.filter((item) => Boolean(item.linkRelayEnabled)).length;
              const restrictedCount = items.filter((item) => !item.workspacePurchaseEnabled && !item.linkRelayEnabled && activePackageEntitlementIds(item).length === 0 && item.status === "active" && !isOperatorPlatformAdmin(item)).length;
              const adminCount = items.filter(isOperatorPlatformAdmin).length;
              const normalizedQuery = searchQuery.trim().toLowerCase();
              const filterOptions: Array<{ id: PermissionFilter; label: string; count: number }> = [
                { id: "all", label: "全部", count: items.length },
                { id: "eligible", label: "已开放 Workspace", count: eligibleCount },
                { id: "relay" as const, label: "Link 中转", count: relayCount },
                { id: "restricted", label: "仅 Gateway", count: restrictedCount },
                { id: "admin", label: "管理员", count: adminCount },
                { id: "disabled", label: "已停用", count: disabledCount }
              ];
              const filteredItems = items.filter((item) => {
                if (permissionFilter === "eligible" && !item.workspacePurchaseEnabled) return false;
                if (permissionFilter === "relay" && !item.linkRelayEnabled) return false;
                if (permissionFilter === "restricted" && (item.workspacePurchaseEnabled || Boolean(item.linkRelayEnabled) || activePackageEntitlementIds(item).length > 0 || item.status !== "active" || isOperatorPlatformAdmin(item))) return false;
                if (permissionFilter === "admin" && !isOperatorPlatformAdmin(item)) return false;
                if (permissionFilter === "disabled" && item.status === "active") return false;
                if (!normalizedQuery) return true;
                return [item.displayName, item.tenantName, operatorAccountPrimaryName(item), item.email, item.accountId, item.consoleUserId, item.sub2apiUserId]
                  .some((value) => String(value || "").toLowerCase().includes(normalizedQuery));
              });
              const selectableIds = filteredItems.map((item) => item.accountId);
              const allVisibleSelected = selectableIds.length > 0 && selectableIds.every((id) => selectedIds.includes(id));
              const showBatchControls = selectedIds.length > 0;
              const catalogList = data.serviceCatalog ?? [];
              const batchServiceOptionsMap = new Map<string, string>();
              for (const svc of catalogList) {
                if (!svc.enabled || svc.serviceId === "link_relay") continue;
                batchServiceOptionsMap.set(svc.serviceId, formatDynamicServiceLabel(svc.serviceId, svc.displayName));
              }
              for (const item of items) {
                for (const ent of item.serviceEntitlements ?? []) {
                  if (ent.serviceId === "link_relay" || batchServiceOptionsMap.has(ent.serviceId)) continue;
                  batchServiceOptionsMap.set(ent.serviceId, formatDynamicServiceLabel(ent.serviceId, ent.displayName));
                }
              }
              const batchCapabilityOptions = [
                { value: "workspace_purchase", label: "Workspace 新购资格" },
                { value: "link_relay", label: "OPL Link 云端中转" },
                ...Array.from(batchServiceOptionsMap.entries()).map(([value, label]) => ({ value, label }))
              ];

              return <>
                <div className="operator-accounts-summary">
                  <div className="operator-accounts-summary__cell">
                    <span className="operator-accounts-summary__label">当前筛选总数</span>
                    <strong className="operator-accounts-summary__value">{formatCount(data.total)}</strong>
                    <span className="ss-telemetry-note">全站 Gateway {formatCount(data.summary?.totalGatewayUsers ?? data.total)} 位 · 本页 {formatCount(items.length)}</span>
                  </div>
                  <div className="operator-accounts-summary__cell">
                    <span className="operator-accounts-summary__label">活跃状态</span>
                    <strong className="operator-accounts-summary__value">{formatCount(activeCount)} / {formatCount(items.length)}</strong>
                    <span className="ss-telemetry-note"><span aria-hidden="true" className="ss-dot ss-dot--ok" />正常 · 停用 {formatCount(disabledCount)}</span>
                  </div>
                  <div className="operator-accounts-summary__cell">
                    <span className="operator-accounts-summary__label">Workspace 白名单</span>
                    <strong className="operator-accounts-summary__value">{formatCount(eligibleCount)} / {formatCount(items.length)}</strong>
                    <span className="ss-telemetry-note"><span aria-hidden="true" className="ss-dot ss-dot--ok" />中转 {formatCount(relayCount)} 位</span>
                  </div>
                  <div className="operator-accounts-summary__cell">
                    <span className="operator-accounts-summary__label">未归类 / 平台管理员</span>
                    <strong className="operator-accounts-summary__value">{formatCount(data.summary?.unclassifiedCount ?? 0)} / {formatCount(adminCount)}</strong>
                    <span className="ss-telemetry-note"><span aria-hidden="true" className="ss-dot ss-dot--sky" />有余额未归类 {formatCount(data.summary?.unclassifiedWithBalanceCount ?? 0)} 位</span>
                  </div>
                </div>

                {showBatchControls ? (
                  <form className="operator-accounts-batchbar" onSubmit={submitBatchClassification}>
                    <div className="operator-accounts-batchbar__head">
                      <div className="operator-accounts-batchbar__head-left">
                        <Checkbox
                          checked={allVisibleSelected}
                          label={`全选当前筛选 (${formatCount(filteredItems.length)})`}
                          onChange={(checked) => setSelectedIds(checked ? selectableIds : [])}
                        />
                        <Badge color="info">已选 {formatCount(selectedIds.length)} 位</Badge>
                        <SegmentedControl
                          ariaLabel="批量操作模式"
                          onChange={(mode) => setBatchMode(mode as "segment" | "capability")}
                          options={[
                            { value: "segment", label: "批量改分组" },
                            { value: "capability", label: "批量改权限" }
                          ]}
                          value={batchMode}
                        />
                      </div>
                      <Button onClick={() => setSelectedIds([])} size="sm" variant="ghost" type="button">
                        清空选择
                      </Button>
                    </div>
                    {batchMode === "segment" ? (
                      <div className="operator-accounts-batchbar__controls">
                        <Select
                          label="目标商业分组"
                          onChange={(value) => setBatchSegment(value as OperatorAccountSegment)}
                          options={[
                            { value: "external_commercial", label: "OPL Cloud 客户" },
                            { value: "internal_staff", label: "内部用户" },
                            { value: "other", label: "其他" }
                          ]}
                          value={batchSegment}
                        />
                        <Field
                          label="客户 / 团队标签"
                          maxLength={64}
                          onChange={(event) => setBatchBillingGroup(event.currentTarget.value)}
                          optional
                          placeholder="例如：内部研发"
                          value={batchBillingGroup}
                        />
                        <div className="operator-accounts-batchbar__actions">
                          <Button busy={accountController.batchBusy} color="primary" disabled={accountController.batchBusy} size="sm" type="submit">
                            批量确认分类（{formatCount(selectedIds.length)}）
                          </Button>
                        </div>
                      </div>
                    ) : (
                      <div className="operator-accounts-batchbar__controls">
                        <Select
                          label="目标能力权限"
                          onChange={(value) => setBatchCapability(value as BatchAccountCapabilityKey)}
                          options={batchCapabilityOptions}
                          value={batchCapability}
                        />
                        <div className="operator-accounts-batchbar__actions">
                          <Button
                            busy={accountController.batchBusy}
                            color="primary"
                            disabled={accountController.batchBusy}
                            onClick={() => void submitBatchCapability(true)}
                            size="sm"
                            type="button"
                          >
                            批量开启（{formatCount(selectedIds.length)}）
                          </Button>
                          <Button
                            busy={accountController.batchBusy}
                            disabled={accountController.batchBusy}
                            onClick={() => void submitBatchCapability(false)}
                            size="sm"
                            type="button"
                            variant="outline"
                          >
                            批量关闭（{formatCount(selectedIds.length)}）
                          </Button>
                        </div>
                      </div>
                    )}
                  </form>
                ) : null}

                {items.length > 0 || accountController.searchQuery ? (
                  <div className="operator-accounts-toolbar">
                    <form
                      className="operator-accounts-search"
                      onSubmit={(event) => {
                        event.preventDefault();
                        void accountController.searchAccounts(searchQuery);
                      }}
                    >
                      <Search aria-hidden size={15} />
                      <input
                        aria-label="筛选当前页用户"
                        onChange={(event) => {
                          const next = event.currentTarget.value;
                          setSearchQuery(next);
                          if (!next && accountController.searchQuery) void accountController.searchAccounts("");
                        }}
                        placeholder="搜索显示名称、邮箱或用户 ID"
                        type="search"
                        value={searchQuery}
                      />
                      {searchQuery ? (
                        <button
                          aria-label="清除搜索"
                          className="operator-accounts-search__clear"
                          onClick={() => {
                            setSearchQuery("");
                            if (accountController.searchQuery) void accountController.searchAccounts("");
                          }}
                          type="button"
                        >
                          <X aria-hidden size={14} />
                        </button>
                      ) : null}
                      <Button className="operator-accounts-search__submit" size="sm" type="submit" variant="outline">搜索</Button>
                    </form>
                    <div aria-label="按权限与状态筛选" className="ss-filter-bar" role="group">
                      {filterOptions.map((option) => (
                        <button
                          aria-pressed={permissionFilter === option.id}
                          className="ss-filter-chip"
                          key={option.id}
                          onClick={() => setPermissionFilter(option.id)}
                          type="button"
                        >
                          <span>{option.label}</span>
                          <span className="ss-filter-chip__count">{formatCount(option.count)}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                ) : null}

                {filteredItems.length === 0 ? (
                  <div className="operator-accounts-filter-empty">
                    <span>{accountController.searchQuery ? "全量用户检索无匹配结果" : "当前页没有匹配筛选条件的用户"}</span>
                    <Button onClick={resetFilters} size="sm" variant="outline">重置筛选</Button>
                  </div>
                ) : <>
                  <div aria-label="用户与权限列表" className="table-wrap operator-account-table" role="region" tabIndex={0}><table className="ops-table"><thead><tr><th><span className="operator-account-th-user"><span className="account-select-box" onClick={(event) => event.stopPropagation()}><Checkbox checked={allVisibleSelected} label={<span className="sr-only">全选当前筛选用户</span>} onChange={(checked) => setSelectedIds(checked ? selectableIds : [])} /></span><span>用户</span></span></th><th>已开放能力</th><th>余额与消费</th><th>状态</th><th>操作</th></tr></thead><tbody>{filteredItems.map((account) => {
                    const isAdmin = isOperatorPlatformAdmin(account);
                    const selected = inspectedAccount?.accountId === account.accountId;
                    const checked = selectedIds.includes(account.accountId);
                    const active = account.status === "active";
                    const suggestion = heuristicClassificationSuggestion(account);
                    return (
                      <tr
                        className={selected ? "is-selected" : undefined}
                        data-state={account.status}
                        key={account.accountId}
                        onClick={() => openInspector(account)}
                      >
                        <td>
                          <span className="operator-account-identity">
                            <span className="account-select-box" onClick={(event) => event.stopPropagation()}>
                              <Checkbox
                                checked={checked}
                                label={<span className="sr-only">选择 {account.email}</span>}
                                onChange={(nextChecked) => toggleSelected(account.accountId, nextChecked)}
                              />
                            </span>
                            <span className={`account-avatar ${isAdmin ? "account-avatar--admin" : ""}`} aria-hidden="true">{(operatorAccountPrimaryName(account)[0] || account.email[0] || "?").toUpperCase()}</span>
                            <span className="operator-account-identity__text">
                              <strong title={`${operatorAccountPrimaryName(account)} (${account.email})`}>{operatorAccountPrimaryName(account)}</strong>
                              <span className="account-identity-sub">
                                <span title={account.email}>{account.email}</span>
                                {account.sub2apiUserId ? <code>#{account.sub2apiUserId}</code> : null}
                              </span>
                              <small className="account-identity-meta">
                                {isAdmin ? <span className="account-role-pill account-role-pill--admin">管理员</span> : null}
                                <Badge color={segmentTone(account.segment)}>{segmentLabel(account.segment)}</Badge>
                                {suggestion ? <span className="account-heuristic-tag">{suggestion.badge}</span> : null}
                              </small>
                            </span>
                          </span>
                        </td>
                        <td><AccountCapabilityIcons account={account} serviceCatalog={catalogList} /></td>
                        <td>
                          <span className="account-balance-merged">
                            <AccountFact source={account.wallet}>{(wallet) => <strong>{formatUsdMicros(wallet.usdMicros)}</strong>}</AccountFact>
                            <AccountFact source={account.usage}>{(usage) => <small title="Gateway 的累计实际消费统计范围为近 30 天。">近 30 天 {formatUsdMicros(usage.totalActualCostUsdMicros)} · 今日 {formatUsdMicros(usage.todayActualCostUsdMicros)}</small>}</AccountFact>
                          </span>
                        </td>
                        <td>
                          <span className="account-status-stack">
                            <Badge color={statusTone(account.status)}>
                              <span aria-hidden="true" className={`ss-dot ${active ? "ss-dot--ok" : "ss-dot--bad"}`} />
                              {statusLabel(account.status)}
                            </Badge>
                          </span>
                        </td>
                        <td className="table-actions">
                          <Button
                            aria-label={`查看 ${account.email} 详情与权限`}
                            onClick={(event) => { event.stopPropagation(); openInspector(account); }}
                            size="sm"
                            variant="ghost"
                          >
                            详情<ChevronRight aria-hidden size={14} />
                          </Button>
                        </td>
                      </tr>
                    );
                  })}</tbody></table></div>
                  <div className="operator-account-mobile-list">{filteredItems.map((account) => (
                    <OperatorAccountMobileCard
                      account={account}
                      checked={selectedIds.includes(account.accountId)}
                      key={account.accountId}
                      onInspect={openInspector}
                      onToggleSelect={toggleSelected}
                      selected={inspectedAccount?.accountId === account.accountId}
                      serviceCatalog={catalogList}
                    />
                  ))}</div>
                </>}
              </>;
            }}
          </SourceState>
          <Pagination current={accountController.page} label="账号分页" onChange={(page) => void accountController.changePage(page)} pages={accountController.pages} />
        </section>
        <AdminAccountInspector account={inspectedAccount} controller={controller} onClose={() => setInspectedAccountId("")} onOpenWallet={openWallet} />
      </div>
      <ProvisionAccountModal controller={controller} onClose={() => setDialog("")} open={dialog === "provision"} />
      <WalletAdjustmentModal account={dialog === "wallet" ? walletAccount : null} controller={controller} onClose={() => { setDialog(""); setWalletAccountId(""); }} />
    </>
  );
}

function RetiredBillingPage({ controller }: { controller: ConsoleController }) {
  return <section className="panel">
    <div className="panel-title"><div><h2>计费复核已下线</h2><span>原有人工复核队列已收归只读账本回执与调账流水审计</span></div></div>
    <div className="panel-body">
      <p className="workspace-launch-note">如需排查历史扣款、退款或调账记录，请前往「流水与回执」查看不可变账本回执。</p>
      <div className="retired-billing-actions">
        <Button color="primary" onClick={() => controller.navigate("/admin/receipts")}>前往流水与回执</Button>
        <Button onClick={() => controller.navigate("/admin/overview")} variant="outline">返回运维概览</Button>
      </div>
    </div>
  </section>;
}

function SourceOwner({ source }: { source: SourceEnvelope<unknown> | undefined }) {
  return source ? <small>来源：{source.source}</small> : null;
}

function fabricObservationLabel(state: string) {
  return ({ confirmed: "已确认", rejected: "已拒绝", not_dispatched: "尚未下发" } as Record<string, string>)[state] || observationLabel(state);
}

function FabricReadbackWarning({ item }: { item: OperatorWorkspaceDTO }) {
  const readback = item.resourcesReadback;
  return <div className="workspace-cell-stack">
    <strong>资源读回暂不可用</strong>
    <small>{readback?.available === false ? observationReason(readback.reasonCode) : "Workspace 响应缺少资源读回"}</small>
    <SourceOwner source={readback} />
  </div>;
}

function WorkspaceFabricSummary({ item }: { item: OperatorWorkspaceDTO }) {
  if (resourcesUnavailable(item)) return <FabricReadbackWarning item={item} />;
  const readback = sourceData(item.resourcesReadback);
  const counts = new Map<string, number>();
  for (const resource of item.resources) {
    const label = resource.status.available ? fabricObservationLabel(resource.status.data) : "状态未知";
    counts.set(label, (counts.get(label) ?? 0) + 1);
  }
  const summary = [...counts].map(([label, count]) => count + " 项" + label).join(" · ");
  const emptyLabel = readback?.outcome === "unknown" ? "资源事实尚未核验" : "Fabric 未返回资源事实";
  return <div className="workspace-cell-stack">
    {readback ? <strong>Fabric 观测：{fabricObservationLabel(readback.outcome)}</strong> : null}
    <span>{readback?.absenceConfirmed ? "Fabric 已确认资源不存在" : summary || emptyLabel}</span>
    {readback ? <small>来源：{item.resourcesReadback?.source} · {readback.observedAt ? formatDate(readback.observedAt, true) : "时间未知"}</small> : null}
  </div>;
}

function ResourceReadback({ item }: { item: OperatorWorkspaceDTO }) {
  if (resourcesUnavailable(item)) return <FabricReadbackWarning item={item} />;
  const data = sourceData(item.resourcesReadback);
  if (!data) return null;
  const placement = data.placement;
  const spec = [placement?.computePackageId, placement?.cpuMillicores && placement.cpuMillicores + " mCPU", placement?.memoryMiB && placement.memoryMiB + " MiB", placement?.gpuType, placement?.gpuCount && placement.gpuCount + " GPU"].filter(Boolean).join(" · ");
  return <section className="workspace-observation">
    <h3>Fabric 观测：{fabricObservationLabel(data.outcome)}</h3>
    <dl className="workspace-observation-grid">
      <div><dt>来源</dt><dd>{item.resourcesReadback?.source}</dd></div>
      <div><dt>观测时间</dt><dd>{data.observedAt ? formatDate(data.observedAt, true) : "时间未知"}</dd></div>
      <div><dt>资源版本</dt><dd>{data.resourceVersion}</dd></div>
      {placement?.region ? <div><dt>区域</dt><dd>{placement.region}</dd></div> : null}
      {placement?.availabilityZones?.length ? <div><dt>可用区</dt><dd>{placement.availabilityZones.join("、")}</dd></div> : null}
      {placement?.executionSubstrate ? <div><dt>执行环境</dt><dd>{placement.executionSubstrate}</dd></div> : null}
      {spec ? <div><dt>计算规格</dt><dd>{spec}</dd></div> : null}
    </dl>
    {data.absenceConfirmed ? <strong>Fabric 已确认资源不存在</strong> : null}
  </section>;
}

function ResourceCard({ resource }: { resource: OperatorResourceDTO }) {
  const errorCode = sourceData(resource.providerErrorCode);
  return <article className="workspace-resource-card">
    <header>
      <strong>{resourceKindLabel(sourceData(resource.resourceType) ?? undefined)}</strong>
      <SourceValue source={resource.status}>{fabricObservationLabel}</SourceValue>
    </header>
    {errorCode ? <small>{observationReason(errorCode)}</small> : null}
    <dl className="workspace-observation-grid">
      <div><dt>服务商编号</dt><dd>{sourceData(resource.providerId) || "—"}</dd></div>
      <div><dt>最近读回时间</dt><dd>{resource.lastReadAt.available ? formatDate(resource.lastReadAt.data, true) : "时间未知"}</dd></div>
      {resource.operationRef.available ? <div><dt>操作引用</dt><dd>{resource.operationRef.data}</dd></div> : null}
      {resource.receiptRef.available ? <div><dt>回执引用</dt><dd>{resource.receiptRef.data}</dd></div> : null}
    </dl>
  </article>;
}

function WorkspacePlan({ workspace }: { workspace: WorkspaceDTO | null }) {
  const plan = workspace?.tierCode || [workspace?.computePlanId, workspace?.storagePlanId].filter(Boolean).join(" / ") || workspace?.packageId?.toUpperCase();
  const rate = workspace?.dailyUSDMicros ? "日封顶 " + formatDailyUsdPrice(workspace.dailyUSDMicros)
    : workspace?.totalUsdMicros !== undefined ? formatUsdMicros(workspace.totalUsdMicros) + " / 月" : "";
  return <div className="workspace-cell-stack">
    <span className="workspace-identifier" title={plan || undefined}>{plan || "—"}</span>
    {rate ? <small>{rate}</small> : null}
    {workspace?.paidThrough ? <small>至 {formatDate(workspace.paidThrough)}</small> : null}
  </div>;
}

function ResourceDetail({
  controller,
  accounts,
  session,
  onClose
}: {
  controller: OperatorResourceReadController;
  accounts: ReadonlyArray<OperatorAccountDTO>;
  session: AuthSession | null;
  onClose: () => void;
}) {
  const selected = controller.selectedWorkspaceId;
  return <section className="unifi-drawer__panel" data-slide="A-RES-02">
    <div className="panel-title">
      <div><h2>资源详情</h2></div>
      <Button aria-label="关闭资源详情" onClick={onClose} size="sm" uniform variant="ghost"><X aria-hidden size={16} /></Button>
    </div>
    <SourceState error={controller.detail.error} loading={controller.detail.loading} onRetry={() => void controller.refreshWorkspace(selected)} showReasonCode source={controller.detail.value} unavailableTitle="资源详情暂不可用">
      {(detail) => {
        const workspace = sourceData(detail.workspace);
        const readback = sourceData(detail.resourcesReadback);
        return <>
          <dl className="data-list">
            <div><dt>Workspace</dt><dd><SourceValue source={detail.workspace}>{(value) => [value.name, value.id].filter(Boolean).join(" · ")}</SourceValue></dd></div>
            <div><dt>归属</dt><dd><OwnershipSources accounts={accounts} item={detail} session={session} /></dd></div>
            <WorkspaceOwnerFacts item={detail} />
            <div><dt>规格 / 周期</dt><dd><WorkspacePlan workspace={workspace} /></dd></div>
            {workspace?.url ? <div><dt>访问入口</dt><dd><a href={workspace.url} rel="noreferrer" target="_blank">打开 Workspace <ExternalLink aria-hidden size={12} /></a></dd></div> : null}
          </dl>
          <ResourceReadback item={detail} />
          {!resourcesUnavailable(detail) && detail.resources.length > 0 ? <section aria-label="Workspace 底层资源列表" className="workspace-resource-details">
            <h3>底层资源 · {detail.resources.length}</h3>
            {detail.resources.map((resource, index) => <ResourceCard key={index} resource={resource} />)}
          </section> : null}
          {!resourcesUnavailable(detail) && detail.resources.length === 0 && !readback?.absenceConfirmed
            ? <p>{readback?.outcome === "unknown" ? "资源事实尚未核验" : "Fabric 未返回资源事实"}</p> : null}
        </>;
      }}
    </SourceState>
  </section>;
}

function WorkspaceRegisterItem({
  item,
  accounts,
  session,
  mobile,
  selected,
  onSelect
}: {
  item: OperatorWorkspaceDTO;
  accounts: ReadonlyArray<OperatorAccountDTO>;
  session: AuthSession | null;
  mobile: boolean;
  selected: boolean;
  onSelect: (id: string) => void;
}) {
  const workspace = sourceData(item.workspace);
  const id = workspace?.id;
  const name = workspace?.name || id || "Workspace 暂不可用";
  const identity = <div className="workspace-cell-stack">
    <strong className="workspace-identifier" title={name}>{name}</strong>
    {id ? <small className="workspace-identifier" title={id}>{id}</small> : null}
    {workspace?.url ? <a href={workspace.url} onClick={(event) => event.stopPropagation()} rel="noreferrer" target="_blank">打开 <ExternalLink aria-hidden size={12} /></a> : null}
  </div>;
  const status = <div className="workspace-cell-stack">
    <Badge color={statusTone(workspace?.state)}>{presentWorkspaceLifecycle(workspace?.state).label}</Badge>
    <small className="workspace-status-meta">
      <span className="workspace-status-meta__item">资源 {presentWorkspaceResourceReadiness(workspace?.resourceReadiness)}</span>
      {" · "}
      <span className="workspace-status-meta__item">应用 {presentWorkspaceApplicationAvailability(workspace?.applicationAvailability)}</span>
    </small>
    <SourceOwner source={item.workspace} />
  </div>;
  const details = <Button aria-label="查看资源" disabled={!id} onClick={(event) => { event.stopPropagation(); if (id) onSelect(id); }} size="sm" variant="ghost"><span className="workspace-details-label">详情</span><ChevronRight aria-hidden size={14} /></Button>;
  if (mobile) return <article className="operator-object-card operator-workspace-mobile-card" data-state={workspace?.state}>
    <header className="operator-object-card__header">{identity}{details}</header>
    <dl className="operator-object-card__facts">
      <div><dt>归属</dt><dd><OwnershipSources accounts={accounts} item={item} session={session} /></dd></div>
      <div><dt>规格 / 周期</dt><dd><WorkspacePlan workspace={workspace} /></dd></div>
      <div><dt>Workspace 状态</dt><dd>{status}</dd></div>
      <div><dt>Fabric 观测</dt><dd><WorkspaceFabricSummary item={item} /></dd></div>
    </dl>
  </article>;
  return <tr className={selected ? "is-selected" : undefined} data-state={workspace?.state || ""} onClick={() => id && onSelect(id)}>
    <td>{identity}</td><td><OwnershipSources accounts={accounts} item={item} session={session} /></td><td><WorkspacePlan workspace={workspace} /></td>
    <td>{status}</td><td><WorkspaceFabricSummary item={item} /></td><td>{details}</td>
  </tr>;
}

function ResourcesPage({
  controller,
  accounts = [],
  session = null
}: {
  controller: OperatorResourceReadController;
  accounts?: ReadonlyArray<OperatorAccountDTO>;
  session?: AuthSession | null;
}) {
  const [drawerOpen, setDrawerOpen] = useState(false);
  const mobile = useMobileViewport();
  const workspaces = sourceData(controller.workspaces.value)?.items || [];

  useEffect(() => {
    if (!drawerOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setDrawerOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [drawerOpen]);

  const openResourceDrawer = (id: string) => {
    setDrawerOpen(true);
    void controller.selectWorkspace(id);
  };

  return (
    <section className="admin-dashboard" data-slide="A-RES-01 A-RES-02">
      <div className={`resources-master-detail ${drawerOpen ? "has-inspector" : ""}`}>
        <section className="panel">
          <div className="panel-title"><div><h2>Workspace 资源列表</h2></div><span>当前页资源状态</span></div>
          <SourceState empty={workspaces.length === 0} emptyTitle="暂无 Workspace" error={controller.workspaces.error} loading={controller.workspaces.loading} onRetry={() => void controller.refresh()} showReasonCode source={controller.workspaces.value} unavailableTitle="Workspace 资源暂不可用">
            {(data) => {
              const records = data.items.map((item, index) => {
                const id = sourceData(item.workspace)?.id;
                return <WorkspaceRegisterItem accounts={accounts} key={id || index} item={item} mobile={mobile} selected={drawerOpen && controller.selectedWorkspaceId === id} session={session} onSelect={openResourceDrawer} />;
              });
              if (mobile) return <div className="workspace-register-cards">{records}</div>;
              return <div aria-label="Workspace 资源列表" className="table-wrap operator-workspace-table workspace-register" role="region" tabIndex={0}>
                <table className="ops-table">
                  <colgroup><col className="workspace-col-id" /><col className="workspace-col-owner" /><col className="workspace-col-plan" /><col className="workspace-col-status" /><col /><col className="workspace-col-action" /></colgroup>
                  <thead><tr><th scope="col">Workspace</th><th scope="col">归属</th><th scope="col">规格 / 周期</th><th scope="col">Workspace 状态</th><th scope="col">Fabric 观测</th><th scope="col">操作</th></tr></thead>
                  <tbody>{records}</tbody>
                </table>
              </div>;
            }}
          </SourceState>
          <Pagination current={controller.page} label="Workspace 分页" onChange={(page) => void controller.changePage(page)} pages={controller.pages} />
        </section>
        {drawerOpen ? (
          <>
            <div className="account-inspector-scrim" onClick={() => setDrawerOpen(false)} />
            <aside aria-label="资源详情" className="account-inspector-drawer resource-inspector-drawer" data-slide="A-RES-02" role="dialog">
              <ResourceDetail accounts={accounts} controller={controller} onClose={() => setDrawerOpen(false)} session={session} />
            </aside>
          </>
        ) : null}
      </div>
    </section>
  );
}

const healthServices = [
  { key: "gateway", name: "API 服务 / Sub2API Gateway", icon: Server },
  { key: "fabric", name: "Fabric 资源服务", icon: Database },
  { key: "runtime", name: "Workspace Runtime 服务", icon: Activity },
  { key: "ledger", name: "Ledger 账单记录", icon: CircleDollarSign }
] as const;

function HealthDiagnostics({ service, serviceKey }: { service: SourceEnvelope<ReadinessFact> | undefined; serviceKey: string }) {
  if (!service) return <span>{observationReason(undefined)}</span>;
  if (service.status === "unavailable") return <span>{observationReason(service.reasonCode)}</span>;
  if (!service.available) return <span>{observationReason(undefined)}</span>;
  if (serviceKey === "fabric") {
    const facts = service.data as OperatorFabricHealthDTO;
    return <span>已读回 {formatCount(facts.observedWorkspaces)} 个 Workspace 的资源记录</span>;
  }
  if (serviceKey === "runtime") {
    const facts = service.data as OperatorRuntimeHealthDTO;
    return <div className="operator-health-diagnostics">
      <span>业务 Workspace {formatCount(facts.businessTotal)} · 实际运行对象 {formatCount(facts.observedTotal)}</span>
      <small>运行正常 {formatCount(facts.runningCount)} · 正常暂停 {formatCount(facts.suspendedCount)} · 处理中 {formatCount(facts.pendingCount)}</small>
      <small>需处理 {formatCount(facts.attentionCount)} · 无当前业务记录对象 {formatCount(facts.unmatchedCount)}</small>
    </div>;
  }
  return <span>{service.data.ready === true ? "服务就绪" : "服务就绪检查未通过"}</span>;
}

function healthObservationTime(service: SourceEnvelope<ReadinessFact> | undefined, key: string) {
  if (!service?.available) return "—";
  const timestamp = key === "runtime" ? (service.data as OperatorRuntimeHealthDTO).observedAt : service.sourceUpdatedAt || service.data.generatedAt || service.data.updatedAt;
  if (timestamp) return formatDate(timestamp, true);
  return service.data.ready === true ? "实时探活" : "未提供时间";
}

function OperatorHealthMobileCard({ controller, name, service, serviceKey, onRuntimeDetails, icon: Icon }: {
  controller: ConsoleController;
  name: string;
  service: SourceEnvelope<ReadinessFact> | undefined;
  serviceKey: string;
  onRuntimeDetails: () => void;
  icon: typeof Activity;
}) {
  const state = healthStatus(service);
  return (
    <article className="operator-object-card operator-health-mobile-card">
      <header className="operator-object-card__header">
        <span className="resource-type"><Icon aria-hidden size={16} /><strong>{name}</strong></span>
        <Badge color={state.tone}>{state.label}</Badge>
      </header>
      <dl className="operator-object-card__facts">
        <div><dt>来源观测时间</dt><dd>{healthObservationTime(service, serviceKey)}</dd></div>
        <div><dt>Console 读回时间</dt><dd>{service?.fetchedAt ? formatDate(service.fetchedAt, true) : "暂不可用"}</dd></div>
        <div className="operator-object-card__wide"><dt>诊断</dt><dd><HealthDiagnostics service={service} serviceKey={serviceKey} /></dd></div>
      </dl>
      <div className="operator-card-actions">{serviceKey === "runtime" ? <Button onClick={onRuntimeDetails} size="sm" variant="outline">查看 Runtime 明细</Button> : null}<Button aria-label={`刷新 ${name}`} onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={15} />刷新</Button></div>
    </article>
  );
}

function SystemPage({ controller }: { controller: ConsoleController }) {
  const runtimeCatalogEnabled = isControllerFeatureEnabled(controller, "runtime_catalog_management");
  const [activeTab, setActiveTab] = useState<SystemDomainTab>(() => {
    if (typeof window === "undefined") return "health";
    const tab = new URLSearchParams(window.location.search).get("tab");
    if (tab === "features") return "features";
    if (tab === "runtime") return "runtime";
    if (tab === "catalog") return "catalog";
    return "health";
  });
  const [runtimeDetailsOpen, setRuntimeDetailsOpen] = useState(false);
  const healthSource = controller.sources.operatorHealth.value;
  const healthLoading = controller.sources.operatorHealth.loading && !healthSource;
  const summary = overallHealth(healthSource);
  const effectiveTab: SystemDomainTab = (activeTab === "runtime" || activeTab === "catalog") && !runtimeCatalogEnabled ? "health" : activeTab;

  useEffect(() => {
    const rawSearch = controller.search || (typeof window !== "undefined" ? window.location.search : "");
    const tab = new URLSearchParams(rawSearch).get("tab");
    if (tab === "features") {
      setActiveTab("features");
    } else if (tab === "runtime" && runtimeCatalogEnabled) {
      setActiveTab("runtime");
    } else if (tab === "catalog" && runtimeCatalogEnabled) {
      setActiveTab("catalog");
    } else {
      setActiveTab("health");
    }
  }, [controller.route?.path, controller.search, runtimeCatalogEnabled]);

  return (
    <section className="admin-dashboard" data-slide="A-SYS-01">
      <section className="account-band">
        <div className="account-band-copy"><h2>系统状态</h2></div>
        <div className="band-metrics">
          <Metric label="总体状态" note="按最差真实状态" value={healthLoading ? "读取中" : summary.label} />
          <Metric label="服务域" note="服务探活" value={String(healthServices.length)} />
          <Metric label="Console 读回" note="最近读取" value={healthLoading ? "读取中" : (healthSource?.fetchedAt ? formatDate(healthSource.fetchedAt, true) : "暂不可用")} />
        </div>
      </section>
      <Tabs
        ariaLabel="系统状态分类"
        items={visibleSystemDomainTabs(controller)}
        onChange={(next) => {
          if (next === "announcements") {
            controller.navigate("/admin/announcements");
            return;
          }
          if (next === "services") {
            controller.navigate("/admin/services");
            return;
          }
          setActiveTab(next);
          controller.navigate(systemDomainTabPath(next), true);
        }}
        value={effectiveTab}
      />
      {effectiveTab === "health" ? (
        <>
          <section className="panel">
            <div className="panel-title">
              <div className="panel-title__inline">
                <h2>服务健康</h2>
                <Badge color={healthLoading ? "secondary" : summary.tone}>
                  <span aria-hidden="true" className={`ss-dot ${healthLoading ? "ss-dot--muted" : summary.tone === "success" ? "ss-dot--ok" : summary.tone === "danger" ? "ss-dot--bad" : "ss-dot--warn"}`} />
                  {healthLoading ? "读取中" : summary.label}
                </Badge>
              </div>
              <Button onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button>
            </div>
            <SourceState error={controller.sources.operatorHealth.error} loading={controller.sources.operatorHealth.loading} onRetry={() => void controller.refreshCurrentPage()} showReasonCode source={healthSource} unavailableTitle="系统状态暂不可用">
              {(health) => <>
                <div className="operator-health-table">
                  <table className="ops-table health-cards">
                    <thead><tr className="sr-only"><th>服务</th><th>状态</th><th>来源观测时间</th><th>Console 读回时间</th><th>诊断</th><th>操作</th></tr></thead><tbody>{healthServices.map(({ key, name, icon: Icon }) => {
                  const service = health[key];
                  const state = healthStatus(service);
                  const stateKey = state.tone === "success" ? "active" : state.tone === "danger" ? "disabled" : "manual_review";
                  return <tr key={key} data-state={stateKey} className="health-card-row"><td colSpan={6}>
                    <div className="health-card">
                      <span className={`health-card__icon health-card__icon--${state.tone}`} aria-hidden="true"><Icon size={20} /></span>
                      <div className="health-card__main">
                        <div className="health-card__head"><strong>{name}</strong><Badge color={state.tone}>{state.label}</Badge></div>
                        <HealthDiagnostics service={service} serviceKey={key} />
                      </div>
                      <div className="health-card__meta">
                        <small>来源观测：{healthObservationTime(service, key)}</small>
                        <small>Console 读回：{service?.fetchedAt ? formatDate(service.fetchedAt, true) : "暂不可用"}</small>
                      </div>
                      <div className="operator-card-actions">
                        {key === "runtime" ? <Button onClick={() => setRuntimeDetailsOpen(true)} size="sm" variant="outline">查看 Runtime 明细</Button> : null}
                        <Button aria-label={`刷新 ${name}`} onClick={() => void controller.refreshCurrentPage()} size="sm" variant="outline"><RefreshCw aria-hidden size={15} />刷新</Button>
                      </div>
                    </div>
                  </td></tr>;
                })}</tbody></table></div>
                <div className="operator-health-mobile-list">{healthServices.map(({ key, name, icon }) => <OperatorHealthMobileCard controller={controller} icon={icon} key={key} name={name} onRuntimeDetails={() => setRuntimeDetailsOpen(true)} service={health[key]} serviceKey={key} />)}</div>
              </>}
            </SourceState>
          </section>
          {runtimeDetailsOpen && controller.session ? <OperatorRuntimeObservations key={`${controller.session.user.id}:${controller.session.csrfToken}`} onClose={() => setRuntimeDetailsOpen(false)} refreshKey={controller.refreshNonce} sessionIdentity={`${controller.session.user.id}:${controller.session.csrfToken}`} /> : null}
        </>
      ) : effectiveTab === "features" ? (
        controller.session?.isOperator ? (
          <AdminFeatureFlagsManager
            csrfToken={controller.session.csrfToken}
            key={`features:${controller.session.user.id}`}
            onFeaturesChanged={controller.refreshRuntimeFeatures}
            onFlash={controller.flash}
            refreshNonce={controller.refreshNonce}
          />
        ) : null
      ) : effectiveTab === "catalog" ? (
        controller.session?.isOperator ? <AdminCatalogManager key={`${controller.session.user.id}:${controller.session.csrfToken}`} csrfToken={controller.session.csrfToken} refreshNonce={controller.refreshNonce} /> : null
      ) : (
        controller.session?.isOperator ? <AdminRuntimeManager key={`${controller.session.user.id}:${controller.session.csrfToken}`} csrfToken={controller.session.csrfToken} refreshNonce={controller.refreshNonce} /> : null
      )}
    </section>
  );
}

export function AdminPages({ controller, route }: { controller: ConsoleController; route: AdminConsoleRoute }) {
  const disabledInfo = getRouteDisabledModuleInfo(route, controller.isFeatureEnabled, true);
  if (disabledInfo) {
    return (
      <FeatureDisabledPanel
        info={disabledInfo}
        isOperator
        onBack={() => controller.navigate("/admin/overview")}
        onManageFeatures={() => controller.navigate("/admin/system?tab=features")}
      />
    );
  }
  switch (route.kind) {
    case "admin.overview":
      return <OverviewPage controller={controller} />;
    case "admin.accounts":
      return <AccountsPage controller={controller} />;
    case "admin.billing":
      return <RetiredBillingPage controller={controller} />;
    case "admin.resources":
      return <ResourcesPage accounts={sourceData(controller.operatorAccounts?.accounts?.value)?.items || []} controller={controller.operatorResourceRead} session={controller.session ?? null} />;
    case "admin.receipts":
      return <AdminReceiptsPage controller={controller} />;
    case "admin.system":
      return <SystemPage controller={controller} />;
    case "admin.services":
      return <ServicesPage controller={controller} />;
    case "admin.announcements":
      return <AnnouncementsPage controller={controller} />;
    case "admin.tenants":
      return <AdminTenantPage controller={controller.tenantLifecycle} wallet={controller.adminWallet} />;
    default:
      return assertNever(route);
  }
}
