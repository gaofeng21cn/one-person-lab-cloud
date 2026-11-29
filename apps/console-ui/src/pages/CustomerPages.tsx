import { PublisherPage } from "./PublisherPage.tsx";
import { AgentPages } from "./AgentPages.tsx";
import { DesktopCapabilitiesPage } from "./DesktopCapabilitiesPage.tsx";
import {
  ArrowRight,
  ChevronLeft,
  ChevronRight,
  CircleDollarSign,
  Copy,
  MonitorSmartphone,
  RefreshCw,
  Server,
  WalletCards
} from "lucide-react";
import { useEffect, useRef, type ReactNode } from "react";
import { useMobileViewport } from "../app/use-mobile-viewport.ts";

import type { BillingController, CustomerAnnouncementController } from "../app/console-controller-types.ts";
import type { CustomerConsoleRoute } from "../app/console-router.ts";
import type { ConsoleController } from "../app/use-console-controller.ts";
import { hasCloudTenantAccess } from "../app/authorization-error.ts";
import {
  presentBalanceHistoryStatus,
  presentBalanceHistoryType,
  presentBillingReceiptType,
  presentBillingReceiptAmount,
  presentBillingStatus
} from "../app/customer-experience-model.ts";
import { formatWorkspaceTransactionAmount, presentWorkspaceRenewal } from "../app/workspace-experience-model.ts";
import type { TenantTransactionTrend } from "../api/workspace-transactions-api.ts";
import type { AnnouncementDTO, SourceEnvelope, WorkspaceSettlementTrend } from "../api/dtos.ts";
import { GatewayUsagePage } from "../components/gateway-usage/GatewayUsagePage.tsx";
import { KeysPanel } from "../components/keys/KeysPanel.tsx";
import { useWorkspaceSubscriptionPlans } from "../app/use-workspace-subscription-plans.ts";
import { WorkspaceSubscriptionPanel } from "../components/workspaces/WorkspaceSubscriptionPanel.tsx";
import { WorkspaceDetailPage } from "../components/workspaces/WorkspaceDetailPage.tsx";
import { WorkspaceLaunchPage } from "../components/workspaces/WorkspaceLaunchPage.tsx";
import { cloudIdentity } from "../app/console-identity.ts";
import { WorkspaceListPage, WorkspaceSummaryRow } from "../components/workspaces/WorkspaceListPage.tsx";
import { WorkspaceModelsPage } from "../components/workspaces/WorkspaceModelsPage.tsx";
import { SourceState } from "../components/source/SourceState.tsx";
import { Alert, Badge, Button, SegmentedControl } from "../components/ui/index.ts";
import { apiMenu, formatCount, formatDate, formatUsdMicros, parseUsdMicros } from "../console-model.ts";

type CustomerApiRoute = Extract<CustomerConsoleRoute, { navigationId: "customer.api" }>;

function assertNever(value: never): never {
  throw new Error(`Unhandled customer Console route: ${JSON.stringify(value)}`);
}

function sourceData<T>(source: SourceEnvelope<T> | null | undefined): T | null {
  return source?.available ? source.data : null;
}

function ReceiptWorkspaceIdentity({ workspaceId, workspaceName }: { workspaceId?: string; workspaceName: string }) {
  return <span className="billing-receipt-workspace"><strong>{workspaceName}</strong><small>工作空间编号：{workspaceId || "暂不可用"}</small></span>;
}

function Metric({ label, value, note, emphasis }: { label: string; value: string; note: string; emphasis?: boolean }) {
  return <article className={`band-metric ${emphasis ? "available-metric" : ""}`}><span>{label}</span><strong>{value}</strong><small>{note}</small></article>;
}

/**
 * Workspace net charges over the owner's fixed window. Bars show the net amount
 * the wallet actually moved on the day the money was applied; a net refund day
 * keeps its own colour so a reversal is never read as a charge.
 */
function TrendChart({ trend }: { trend: WorkspaceSettlementTrend }) {
  const peak = trend.days.reduce((max, day) => {
    const value = parseUsdMicros(day.netUsdMicros);
    if (value === null) return max;
    const absolute = value < 0n ? -value : value;
    return absolute > max ? absolute : max;
  }, 0n);
  const mixedLabel = trend.timezone === "Asia/Shanghai" ? "北京时间" : trend.timezone;
  // 资金结果未知时，图上只可能是「已确认部分」，不能宣称没有扣款。
  const incomplete = trend.complete === false;
  const chartLabel = incomplete
    ? `工作空间近 ${trend.days.length} 天每日净扣款条形图（已确认部分），另有 ${trend.unconfirmedCount} 笔资金结果待确认`
    : `工作空间近 ${trend.days.length} 天每日净扣款条形图，最高 ${peak > 0n ? formatUsdMicros(peak) : "无扣款"}`;
  const peakLabel = peak > 0n ? formatUsdMicros(peak) : "$0.00";
  const midLabel = peak > 0n ? formatUsdMicros(peak / 2n) : "";
  const hasRefundDay = trend.days.some((day) => (parseUsdMicros(day.netUsdMicros) ?? 0n) < 0n);
  const axisTicks = settlementAxisTicks(trend.days);
  return <>
    <div className="trend-chart-header" aria-hidden="true">
      <div className="trend-legend">
        <span><i className="ss-dot ss-dot--sky" />净扣款</span>
        {hasRefundDay ? <span><i className="ss-dot ss-dot--ok" />净退款</span> : null}
        <span><i className="ss-dot ss-dot--muted" />无变动</span>
      </div>
      <span className="trend-peak-label">峰值 {peakLabel}</span>
    </div>
    <div className="trend-chart-frame">
      <div className="trend-y-axis" aria-hidden="true">
        <span>{peakLabel}</span>
        <span>{midLabel}</span>
        <span>$0.00</span>
      </div>
      <div className="trend-chart" role="img" aria-label={chartLabel}>
        {trend.days.map((day) => (
          <div className="trend-col" key={day.date} title={`${settlementDayLabel(day.date)} · 扣款 ${formatUsdMicros(day.chargedUsdMicros)} · 退款 ${formatUsdMicros(day.refundedUsdMicros)} · 净额 ${formatUsdMicros(day.netUsdMicros)}`}>
            <span
              className="trend-bar"
              data-empty={parseUsdMicros(day.netUsdMicros) === 0n}
              data-refund={(parseUsdMicros(day.netUsdMicros) ?? 0n) < 0n}
              style={(() => {
                const value = parseUsdMicros(day.netUsdMicros);
                if (value === null || value === 0n || peak === 0n) return undefined;
                const absolute = value < 0n ? -value : value;
                const height = Number((absolute * 100n) / peak);
                return { height: `${Math.max(6, Math.min(100, height))}%` };
              })()}
            />
          </div>
        ))}
      </div>
      {axisTicks.length > 0 ? <div className="trend-x-axis" aria-hidden="true">{axisTicks.map((tick) => <span key={tick.date}>{tick.label}</span>)}</div> : null}
    </div>
    <p className={`trend-note${incomplete ? " trend-note--warning" : ""}`}>
      近 {trend.days.length} 天{incomplete ? "已确认部分：" : ""}扣款 {formatUsdMicros(trend.chargedUsdMicros)}、退款 {formatUsdMicros(trend.refundedUsdMicros)}，净额 {formatUsdMicros(trend.netUsdMicros)}
      （按资金发生日 · {mixedLabel}）
    </p>
    {trend.unconfirmedCount > 0
      ? <p className="trend-note trend-note--warning">另有 {trend.unconfirmedCount} 笔资金结果待确认（请求已发出，钱包记录尚不可用），未计入上述汇总；这些笔可能已经发生扣款或退款。</p>
      : null}
    {trend.inFlightCount > 0
      ? <p className="trend-note">另有 {trend.inFlightCount} 笔开通或续费仍在处理中，尚未发出扣款请求。</p>
      : null}
    {trend.unattributedCount > 0
      ? <p className="trend-note">另有 {trend.unattributedCount} 笔人工余额调整没有工作空间订单归属，不属于本趋势范围。</p>
      : null}
    {trend.outOfWindowCount > 0
      ? <p className="trend-note">另有 {trend.outOfWindowCount} 笔已确认的资金变动发生在这 14 天之前，未计入上述汇总。</p>
      : null}
  </>;
}

/** Settlement days arrive as owner-dated `YYYY-MM-DD` keys; Console only labels them. */
function settlementDayLabel(date: string): string {
  const [year, month, day] = date.split("-");
  return year && month && day ? `${Number(month)}/${Number(day)}` : date;
}

function settlementAxisTicks(days: readonly { date: string }[]): Array<{ date: string; label: string }> {
  const n = days.length;
  if (n === 0) return [];
  const raw = n === 1 ? [0] : [0, Math.floor((n - 1) / 3), Math.floor(((n - 1) * 2) / 3), n - 1];
  const seen = new Set<number>();
  const ticks: Array<{ date: string; label: string }> = [];
  for (const idx of raw) {
    if (seen.has(idx) || !days[idx]) continue;
    seen.add(idx);
    ticks.push({ date: days[idx].date, label: settlementDayLabel(days[idx].date) });
  }
  return ticks;
}

function tenantTxKindLabel(kind: string): string {
  return ({
    charge: "工作空间消费",
    refund: "工作空间退款",
    recharge: "管理员充值",
    debit: "余额扣减",
    business_refund: "业务退款"
  } as Record<string, string>)[kind] || kind;
}

function tenantTxStatusLabel(status: string): string {
  return ({
    confirmed: "已确认",
    requested: "处理中",
    rejected: "已拒绝",
    unknown: "结果待确认"
  } as Record<string, string>)[status] || status;
}

function sumTenantTrendMicros(values: string[]): bigint {
  let total = 0n;
  for (const raw of values) {
    if (/^(0|[1-9]\d{0,18})$/.test(raw)) total += BigInt(raw);
  }
  return total;
}

function TenantTrendChart({ trend }: { trend: TenantTransactionTrend }) {
  const chargeTotal = sumTenantTrendMicros(trend.days.map((day) => day.confirmedChargeUSDMicros));
  const refundTotal = sumTenantTrendMicros(trend.days.map((day) => day.confirmedRefundUSDMicros));
  const netSigned = chargeTotal - refundTotal;
  const peak = trend.days.reduce((max, day) => {
    const charge = /^(0|[1-9]\d{0,18})$/.test(day.confirmedChargeUSDMicros) ? BigInt(day.confirmedChargeUSDMicros) : 0n;
    const refund = /^(0|[1-9]\d{0,18})$/.test(day.confirmedRefundUSDMicros) ? BigInt(day.confirmedRefundUSDMicros) : 0n;
    const abs = charge >= refund ? charge - refund : refund - charge;
    return abs > max ? abs : max;
  }, 0n);
  const hasRefundDay = trend.days.some((day) => {
    const charge = /^(0|[1-9]\d{0,18})$/.test(day.confirmedChargeUSDMicros) ? BigInt(day.confirmedChargeUSDMicros) : 0n;
    const refund = /^(0|[1-9]\d{0,18})$/.test(day.confirmedRefundUSDMicros) ? BigInt(day.confirmedRefundUSDMicros) : 0n;
    return refund > charge;
  });
  const peakLabel = peak > 0n ? formatWorkspaceTransactionAmount(peak.toString()) : "$0.00";
  const midLabel = peak > 0n ? formatWorkspaceTransactionAmount((peak / 2n).toString()) : "";
  const axisTicks = settlementAxisTicks(trend.days);
  const netLabel = netSigned < 0n ? `-${formatWorkspaceTransactionAmount((-netSigned).toString())}` : formatWorkspaceTransactionAmount(netSigned.toString());
  const pendingUnknown = /^(0|[1-9]\d{0,18})$/.test(trend.unknownChargeUSDMicros) && BigInt(trend.unknownChargeUSDMicros) > 0n
    || /^(0|[1-9]\d{0,18})$/.test(trend.unknownRefundUSDMicros) && BigInt(trend.unknownRefundUSDMicros) > 0n;
  const pendingRequested = /^(0|[1-9]\d{0,18})$/.test(trend.requestedChargeUSDMicros) && BigInt(trend.requestedChargeUSDMicros) > 0n
    || /^(0|[1-9]\d{0,18})$/.test(trend.requestedRefundUSDMicros) && BigInt(trend.requestedRefundUSDMicros) > 0n;
  return (
    <>
      <div className="trend-chart-header" aria-hidden="true">
        <div className="trend-legend">
          <span><i className="ss-dot ss-dot--sky" />净扣款</span>
          {hasRefundDay ? <span><i className="ss-dot ss-dot--ok" />净退款</span> : null}
          <span><i className="ss-dot ss-dot--muted" />无变动</span>
        </div>
        <span className="trend-peak-label">峰值 {peakLabel}</span>
      </div>
      <div className="trend-chart-frame">
        <div className="trend-y-axis" aria-hidden="true">
          <span>{peakLabel}</span>
          <span>{midLabel}</span>
          <span>$0.00</span>
        </div>
        <div className="trend-chart" role="img" aria-label={`账户近 ${trend.days.length} 天每日净扣款趋势，峰值 ${peakLabel}`}>
          {trend.days.map((day) => {
            const charge = /^(0|[1-9]\d{0,18})$/.test(day.confirmedChargeUSDMicros) ? BigInt(day.confirmedChargeUSDMicros) : 0n;
            const refund = /^(0|[1-9]\d{0,18})$/.test(day.confirmedRefundUSDMicros) ? BigInt(day.confirmedRefundUSDMicros) : 0n;
            const net = charge - refund;
            const abs = net < 0n ? -net : net;
            const height = peak > 0n && abs > 0n ? Number((abs * 100n) / peak) : 0;
            return (
              <div className="trend-col" key={day.date} title={`${settlementDayLabel(day.date)} · 扣款 ${formatWorkspaceTransactionAmount(day.confirmedChargeUSDMicros)} · 退款 ${formatWorkspaceTransactionAmount(day.confirmedRefundUSDMicros)}`}>
                <span className="trend-bar" data-empty={abs === 0n} data-refund={net < 0n} style={abs > 0n ? { height: `${Math.max(6, Math.min(100, height))}%` } : undefined} />
              </div>
            );
          })}
        </div>
        {axisTicks.length > 0 ? <div className="trend-x-axis" aria-hidden="true">{axisTicks.map((tick) => <span key={tick.date}>{tick.label}</span>)}</div> : null}
      </div>
      <p className={`trend-note${pendingUnknown ? " trend-note--warning" : ""}`}>
        近 {trend.days.length} 天{pendingUnknown ? "已确认部分：" : ""}扣款 {formatWorkspaceTransactionAmount(chargeTotal.toString())}、退款 {formatWorkspaceTransactionAmount(refundTotal.toString())}，净额 {netLabel}（UTC · 含已删除工作空间历史）
      </p>
      {pendingUnknown ? <p className="trend-note trend-note--warning">另有待核实交易：扣款 {formatWorkspaceTransactionAmount(trend.unknownChargeUSDMicros)}、退款 {formatWorkspaceTransactionAmount(trend.unknownRefundUSDMicros)}，未计入已确认汇总。</p> : null}
      {pendingRequested ? <p className="trend-note">另有处理中交易：扣款 {formatWorkspaceTransactionAmount(trend.requestedChargeUSDMicros)}、退款 {formatWorkspaceTransactionAmount(trend.requestedRefundUSDMicros)}。</p> : null}
    </>
  );
}

function DesktopCapabilitiesSummaryCard({ controller }: { controller: ConsoleController }) {
  const entState = controller.accountEntitlements;
  const entitlements = entState?.value;
  const enabledServices = entitlements?.services.available
    ? entitlements.services.items.filter((item) => item.effectiveEnabled).length
    : null;
  const enabledPackages = entitlements?.softwarePackages.available
    ? entitlements.softwarePackages.items.filter((item) => item.enabled).length
    : null;
  const relayLabel = !entitlements
    ? (entState?.loading ? "读取中" : "查看详情")
    : !entitlements.linkRelay.available
      ? "查看详情"
      : entitlements.linkRelay.enabled ? "已开通" : "未开通";
  return (
    <section className="panel" aria-label="桌面与本地能力">
      <div className="panel-title">
        <div>
          <h2><MonitorSmartphone aria-hidden size={18} /> 桌面与本地能力</h2>
          <span>远程桌面中继、配套云服务与 OPL App / Codex MCP 凭据</span>
        </div>
        <Button onClick={() => controller.navigate("/console/connections")} size="sm" variant="outline">
          管理连接与授权<ArrowRight aria-hidden size={15} />
        </Button>
      </div>
      <dl className="data-list">
        <div><dt>OPL Link Relay</dt><dd>{relayLabel}</dd></div>
        <div><dt>配套云服务</dt><dd>{enabledServices !== null ? `${formatCount(enabledServices)} 项可用` : "查看详情"}</dd></div>
        <div><dt>受限软件授权</dt><dd>{enabledPackages !== null ? `${formatCount(enabledPackages)} 项已授权` : "查看详情"}</dd></div>
      </dl>
    </section>
  );
}

function PageLink({ children, controller, path, className = "" }: { children: ReactNode; controller: ConsoleController; path: string; className?: string }) {
  return <a className={className} href={path} onClick={(event) => { event.preventDefault(); controller.navigate(path); }}>{children}</a>;
}

function Pagination({ current, pages, onChange, label }: { current: number; pages: number; onChange: (page: number) => void; label: string }) {
  if (pages <= 1) return null;
  return (
    <nav aria-label={label} className="pagination">
      <Button disabled={current <= 1} onClick={() => onChange(current - 1)} size="sm" variant="outline"><ChevronLeft aria-hidden size={16} />上一页</Button>
      <span>第 {current} / {pages} 页</span>
      <Button disabled={current >= pages} onClick={() => onChange(current + 1)} size="sm" variant="outline">下一页<ChevronRight aria-hidden size={16} /></Button>
    </nav>
  );
}

function OverviewPage({ controller }: { controller: ConsoleController }) {
  const workspaceRead = controller.customerWorkspaceRead;
  const gatewayAccountRead = controller.gatewayAccountRead;
  const billing = controller.billing;
  const workspaces = sourceData(workspaceRead.workspaces.value);
  const wallet = sourceData(gatewayAccountRead.wallet.value);
  const usage = sourceData(gatewayAccountRead.accountUsage.value);
  const receipts = sourceData(billing.receipts.value)?.receipts || [];
  const hasTenant = hasCloudTenantAccess(controller.session);
  const announcementController = controller.customerAnnouncements;
  const announcements = sourceData(announcementController.announcements.value)?.items || [];
  const primaryWorkspace = workspaces?.items[0];
  const primaryPath = primaryWorkspace ? `/console/workspaces/${encodeURIComponent(primaryWorkspace.id)}` : "/console/workspaces/new";
  const workspacesForbidden = workspaceRead.access === "forbidden";
  const workspacesRestricted = workspaceRead.access === "not_enabled" || workspacesForbidden;
  const workspacesUnavailable = !workspacesRestricted && (workspaceRead.workspaces.value?.status === "unavailable" || Boolean(workspaceRead.workspaces.error));
  const workspacesPending = !workspacesRestricted && (!workspaceRead.workspaces.value || workspaceRead.workspaces.loading);
  const workspaceCountLabel = workspaces
    ? `当前账户共 ${formatCount(workspaces.total)} 个`
    : workspacesRestricted
      ? (workspacesForbidden ? "当前账号无权查看工作空间" : "当前账号尚未开通工作空间白名单")
      : workspacesPending && !workspacesUnavailable
        ? "正在读取工作空间总数"
        : "工作空间总数暂不可用";
  const workspaceMetricValue = workspaces ? formatCount(workspaces.total) : workspacesRestricted ? (workspacesForbidden ? "无权限" : "未开通") : "暂不可用";
  const workspaceMetricNote = workspacesRestricted ? (workspacesForbidden ? "当前角色无访问权限" : "需管理员开通白名单") : "全部工作空间";

  return (
    <section className="overview-page" data-slide="C-OV-01">
      <section className="overview-summary" aria-label="账户关键指标">
        <Metric emphasis label="可用余额" note="用于工作空间与 API" value={wallet ? formatUsdMicros(wallet.usdMicros) : "暂不可用"} />
        <Metric label="本月 API 实际费用" note="请求实际消费" value={usage ? formatUsdMicros(usage.totalActualCostUsdMicros) : "暂不可用"} />
        <Metric label="本月请求次数" note="本月累计" value={usage ? formatCount(usage.totalRequests) : "暂不可用"} />
        <Metric label="工作空间" note={workspaceMetricNote} value={workspaceMetricValue} />
      </section>

      <div className="overview-grid">
        <section className="panel overview-workspaces">
          <div className="panel-title overview-workspace-title">
            <div><h2>工作空间</h2><span>{workspaceCountLabel}</span></div>
            <div className="overview-workspace-actions">
              {workspacesRestricted ? (
                <Button onClick={() => controller.navigate("/console/api")} size="sm" variant="outline">前往 OPL Gateway<ArrowRight aria-hidden size={15} /></Button>
              ) : (
                <>
                  <Button onClick={() => controller.navigate("/console/workspaces")} size="sm" variant="ghost">全部</Button>
                  <Button color="primary" disabled={workspacesPending && !workspacesUnavailable} onClick={() => workspacesUnavailable ? void workspaceRead.refresh() : controller.navigate(primaryPath)} size="sm">
                    {workspacesUnavailable ? "重试读取工作空间" : primaryWorkspace ? "查看工作空间" : workspacesPending ? "正在读取工作空间" : "新建工作空间"}
                    {workspacesUnavailable ? <RefreshCw aria-hidden size={16} /> : <ArrowRight aria-hidden size={16} />}
                  </Button>
                </>
              )}
            </div>
          </div>
          <SourceState
            empty={workspaceRead.workspaces.value?.status === "empty" || Boolean(workspaces && workspaces.items.length === 0)}
            emptyDescription="当前账号暂无运行中的工作空间，可前往工作空间列表查看详情。"
            emptyTitle="暂无工作空间"
            error={workspaceRead.workspaces.error}
            errorDescription="暂时无法读取工作空间，请稍后重试。"
            loading={workspaceRead.workspaces.loading}
            notice={workspacesRestricted}
            noticeDescription={workspacesForbidden ? "当前账号角色暂无工作空间访问权限，请联系管理员。" : "工作空间按白名单开通，当前账号可正常使用 OPL Gateway 与 API 余额；如需开通请联系管理员。"}
            noticeKind="permission"
            noticeTitle={workspacesForbidden ? "无权查看工作空间" : "工作空间尚未开通"}
            onRetry={() => void workspaceRead.refresh()}
            source={workspaceRead.workspaces.value}
            unavailableDescription="暂时无法读取工作空间，请稍后重试。"
          >
            {(data) => (
              <div className="overview-workspace-table table-wrap">
                <table><thead><tr><th>工作空间</th><th>{cloudIdentity ? "交付模式" : "套餐"}</th><th>当前状态</th><th>已付至</th><th /></tr></thead><tbody>
                  {data.items.map((workspace) => <WorkspaceSummaryRow controller={controller} key={workspace.id} workspace={workspace} />)}
                </tbody></table>
              </div>
            )}
          </SourceState>
        </section>

        {cloudIdentity && hasTenant ? (
          <>
            <section className="panel overview-trend" aria-label="账户扣款趋势">
              <div className="panel-title">
                <div><h2>账户消费与扣款趋势</h2><span>近 14 天 · 含全部工作空间与关联退款</span></div>
                <Button onClick={() => { billing.setView("ledger"); controller.navigate("/console/billing"); }} size="sm" variant="ghost">查看账单流水<ArrowRight aria-hidden size={15} /></Button>
              </div>
              {billing.tenantTrendPermissionDenied ? (
                <div className="source-notice" data-notice-kind="permission" role="status"><p>仅账户所有者或管理员可查看消费趋势；API 用量与个人余额可正常使用。</p></div>
              ) : billing.tenantTrend?.error ? (
                <div className="source-notice" role="status">
                  <h3>工作空间扣款趋势暂不可用</h3>
                  <p>暂时无法从钱包资金记录确认扣款与退款，请稍后重试。</p>
                  <div className="source-notice__action"><Button onClick={() => void billing.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button></div>
                </div>
              ) : billing.tenantTrend?.loading && !billing.tenantTrend.value ? (
                <div className="source-loading" aria-live="polite"><span className="spinner" />正在读取消费趋势</div>
              ) : billing.tenantTrend?.value ? (
                <TenantTrendChart trend={billing.tenantTrend.value} />
              ) : (
                <p className="workspace-launch-note">近 14 天暂无资金变动记录。</p>
              )}
            </section>
            <section className="panel overview-receipts">
              <div className="panel-title">
                <h2>最近账户流水</h2>
                <Button onClick={() => { billing.setView("ledger"); controller.navigate("/console/billing"); }} size="sm" variant="ghost">全部</Button>
              </div>
              {billing.tenantTransactionsPermissionDenied ? (
                <div className="source-notice" data-notice-kind="permission" role="status"><p>仅账户所有者或管理员可查看账户资金流水。</p></div>
              ) : billing.tenantTransactions?.error ? (
                <div className="source-notice" role="status">
                  <h3>费用记录暂不可用</h3>
                  <p>暂时无法读取费用记录，请稍后重试。</p>
                  <div className="source-notice__action"><Button onClick={() => void billing.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button></div>
                </div>
              ) : billing.tenantTransactions?.loading && !billing.tenantTransactions.value ? (
                <div className="source-loading" aria-live="polite"><span className="spinner" />正在读取流水记录</div>
              ) : billing.tenantTransactions?.value?.items.length ? (
                <div className="overview-receipt-list">
                  {billing.tenantTransactions.value.items.slice(0, 5).map((tx) => (
                    <button key={tx.id} onClick={() => { billing.setView("ledger"); controller.navigate("/console/billing"); }} type="button">
                      <span><strong>{tenantTxKindLabel(tx.kind)}</strong><small>{formatDate(tx.createdAt, true)}</small></span>
                      <span><strong>{formatWorkspaceTransactionAmount(tx.amountUSDMicros)}</strong><small>{tenantTxStatusLabel(tx.status)}</small></span>
                      <ChevronRight aria-hidden size={17} />
                    </button>
                  ))}
                </div>
              ) : (
                <p className="workspace-launch-note">暂无账户资金流水记录。</p>
              )}
            </section>
          </>
        ) : null}

        <>
          <section className="panel overview-trend" aria-label="工作空间净扣款趋势">
            <div className="panel-title">
              <div><h2>{cloudIdentity ? "个人历史工作空间净扣款" : "工作空间净扣款趋势"}</h2><span>近 14 天 · 开通与续费扣款、关联退款（按资金发生日）</span></div>
              <Button onClick={() => { controller.billing.setView("receipts"); controller.navigate("/console/billing"); }} size="sm" variant="ghost">查看账单记录<ArrowRight aria-hidden size={15} /></Button>
            </div>
            <SourceState
              emptyDescription="这段时间内该账户没有工作空间开通、续费扣款或关联退款。"
              emptyTitle="近 14 天没有工作空间扣款或退款"
              error={controller.billing.trend.error}
              errorDescription="暂时无法确认工作空间扣款与退款，请稍后重试。"
              loading={controller.billing.trend.loading}
              notice={controller.billing.trendNoLegacyAccount || controller.billing.historicalBillingRetired}
              noticeDescription={controller.billing.historicalBillingRetired ? "个人历史账单已停止提供，这条历史不再由任何 Owner 提供。API 用量与余额仍可正常查看。" : "当前账号没有旧版个人工作空间扣款记录，API 用量与余额可正常查看。"}
              noticeKind="info"
              noticeTitle={controller.billing.historicalBillingRetired ? "工作空间扣款记录不再提供" : "无历史工作空间扣款记录"}
              onRetry={() => void controller.billing.refresh()}
              source={controller.billing.trend.value}
              unavailableDescription="暂时无法从钱包资金记录确认工作空间扣款与退款，请稍后重试。"
              unavailableTitle="工作空间扣款趋势暂不可用"
            >
              {(trend) => <TrendChart trend={trend} />}
            </SourceState>
          </section>
          <section className="panel overview-receipts">
            <div className="panel-title"><h2>{cloudIdentity ? "个人历史费用" : "最近费用"}</h2><Button onClick={() => controller.navigate("/console/billing")} size="sm" variant="ghost">全部</Button></div>
            <SourceState
              empty={controller.billing.receipts.value?.status === "empty"}
              emptyTitle="暂无费用记录"
              error={controller.billing.receipts.error}
              errorDescription="暂时无法读取费用记录，请稍后重试。"
              loading={controller.billing.receipts.loading}
              notice={controller.billing.receiptsNoLegacyAccount || controller.billing.historicalBillingRetired}
              noticeDescription={controller.billing.historicalBillingRetired ? "个人历史账单已停止提供，这条历史不再由任何 Owner 提供。" : "当前账号没有旧版个人费用记录。"}
              noticeKind="info"
              noticeTitle={controller.billing.historicalBillingRetired ? "历史账单不再提供" : "无历史费用记录"}
              onRetry={() => void controller.billing.refresh()}
              source={controller.billing.receipts.value}
              unavailableDescription="暂时无法读取费用记录，请稍后重试。"
              unavailableTitle="费用记录暂不可用"
            >
              {() => <div className="overview-receipt-list">{receipts.map((receipt) => (
                <button key={receipt.receiptId} onClick={() => { controller.billing.setView("receipts"); controller.navigate("/console/billing"); }} type="button">
                  <span><strong>{presentBillingReceiptType(receipt.type, receipt.kind).label}</strong><small>{formatDate(receipt.createdAt, true)}</small></span>
                  <span><strong>{presentBillingReceiptAmount(receipt)}</strong><small>{presentBillingStatus(receipt.status).label}</small></span>
                  <ChevronRight aria-hidden size={17} />
                </button>
              ))}</div>}
            </SourceState>
          </section>
        </>

        {cloudIdentity ? <DesktopCapabilitiesSummaryCard controller={controller} /> : null}

        <section className="panel overview-announcements">
          <div className="panel-title"><h2>消息</h2><Button onClick={() => controller.navigate("/console/announcements")} size="sm" variant="ghost">全部</Button></div>
          <SourceState
            empty={announcementController.announcements.value?.status === "empty"}
            emptyTitle="暂无消息"
            error={announcementController.announcements.error}
            errorDescription="暂时无法读取消息，请稍后重试。"
            loading={announcementController.announcements.loading}
            onRetry={() => void announcementController.refresh()}
            source={announcementController.announcements.value}
            unavailableDescription="暂时无法读取消息，请稍后重试。"
          >
            {() => <AnnouncementRows announcements={announcements} controller={announcementController} compact />}
          </SourceState>
        </section>
      </div>
    </section>
  );
}

function ApiTabs({ controller, route }: { controller: ConsoleController; route: CustomerApiRoute }) {
  return <nav aria-label="API 服务导航" className="gateway-tabs">{apiMenu.map((item) => <PageLink className={route.kind === item.kind ? "active" : ""} controller={controller} key={item.path} path={item.path}>{item.label}</PageLink>)}</nav>;
}

function ApiOverview({ controller }: { controller: ConsoleController }) {
  const gatewayAccountRead = controller.gatewayAccountRead;
  const isMobile = useMobileViewport();
  const wallet = sourceData(gatewayAccountRead.wallet.value);
  const usage = sourceData(gatewayAccountRead.accountUsage.value);
  const endpointSource = gatewayAccountRead.endpoint.value;
  return <div className="api-overview" data-slide="C-API-01">
    <section className="spend-strip"><div><WalletCards aria-hidden size={19} /><span>可用余额</span><strong>{wallet ? formatUsdMicros(wallet.usdMicros) : "暂不可用"}</strong></div><div><CircleDollarSign aria-hidden size={19} /><span>本月实际费用</span><strong>{usage ? formatUsdMicros(usage.totalActualCostUsdMicros) : "暂不可用"}</strong></div><div><Server aria-hidden size={19} /><span>本月请求次数</span><strong>{usage ? formatCount(usage.totalRequests) : "暂不可用"}</strong></div></section>
    <section className="panel gateway-detail">
      <div className="panel-title"><h2>API 地址</h2></div>
      <SourceState emptyTitle="API 地址暂不可用" error={gatewayAccountRead.endpoint.error} errorDescription="暂时无法读取 API 地址，请稍后重试。" loading={gatewayAccountRead.endpoint.loading} onRetry={() => void gatewayAccountRead.refresh()} source={endpointSource} unavailableDescription="暂时无法读取 API 地址，请稍后重试。" unavailableTitle="API 地址暂不可用">
        {(endpoint) => <div className="api-endpoint-row"><div><span>OpenAI 兼容地址</span><code>{endpoint.baseUrl}</code></div><Button aria-label="复制 API 地址" disabled={!endpoint.baseUrl} onClick={() => void controller.copyText(endpoint.baseUrl, "API 地址已复制")} size="sm" title="复制 API 地址" uniform variant="outline"><Copy aria-hidden size={16} /></Button></div>}
      </SourceState>
    </section>
    <section className="panel"><div className="panel-title"><h2>余额历史</h2></div><SourceState emptyTitle="暂无余额历史" error={gatewayAccountRead.balanceHistory.error} errorDescription="暂时无法读取余额历史，请稍后重试。" loading={gatewayAccountRead.balanceHistory.loading} onRetry={() => void gatewayAccountRead.refresh()} source={gatewayAccountRead.balanceHistory.value} unavailableDescription="暂时无法读取余额历史，请稍后重试。" unavailableTitle="余额历史暂不可用">{(data) => <>{isMobile ? <div className="api-balance-mobile">{data.items.map((item, index) => <article className="tx-card" key={`${item.createdAt}-${index}`}><div className="tx-card__head"><div><strong>{presentBalanceHistoryType(item.type).label}</strong><small>{formatDate(item.usedAt || item.createdAt, true)}</small></div><div className="tx-card__amount"><strong>{formatUsdMicros(item.valueUsdMicros)}</strong><small>{presentBalanceHistoryStatus(item.status).label}</small></div></div></article>)}</div> : <div className="table-wrap api-balance-table-desktop"><table><thead><tr><th>时间</th><th>类型</th><th>金额</th><th>状态</th></tr></thead><tbody>{data.items.map((item, index) => <tr key={`${item.createdAt}-${index}`}><td>{formatDate(item.usedAt || item.createdAt, true)}</td><td>{presentBalanceHistoryType(item.type).label}</td><td>{formatUsdMicros(item.valueUsdMicros)}</td><td>{presentBalanceHistoryStatus(item.status).label}</td></tr>)}</tbody></table></div>}<Pagination current={data.page} label="余额历史分页" onChange={(page) => void gatewayAccountRead.changeBalancePage(page)} pages={data.pages} /></>}</SourceState></section>
  </div>;
}

function ApiPage({ controller, route }: { controller: ConsoleController; route: CustomerApiRoute }) {
  let content: ReactNode;
  switch (route.kind) {
    case "customer.api.overview":
      content = <ApiOverview controller={controller} />;
      break;
    case "customer.api.usage":
      content = <GatewayUsagePage controller={controller.gatewayUsage} onCopyRequestId={(requestId) => void controller.copyText(requestId, "请求 ID 已复制")} onOpenKeys={() => controller.navigate("/console/api/keys")} />;
      break;
    case "customer.api.keys":
      content = <KeysPanel csrfToken={controller.session?.csrfToken || ""} endpoint={controller.gatewayAccountRead.endpoint} refreshEndpoint={controller.gatewayAccountRead.refresh} />;
      break;
    default:
      return assertNever(route);
  }
  return <section className="gateway-page api-page"><ApiTabs controller={controller} route={route} />{content}</section>;
}

function BillingPage({ controller }: { controller: ConsoleController }) {
  const billing = controller.billing;
  const workspaceRead = controller.customerWorkspaceRead;
  const gatewayAccountRead = controller.gatewayAccountRead;
  const isMobile = useMobileViewport();
  const hasTenant = hasCloudTenantAccess(controller.session);
  const receipts = sourceData(billing.receipts.value)?.receipts || [];
  const hasLegacyArchive = billing.hasLegacyArchive ?? receipts.length > 0;
  const receipt = sourceData(billing.detail.value);
  const workspaces = sourceData(workspaceRead.workspaces.value)?.items || [];
  const gatewayWallet = sourceData(gatewayAccountRead?.wallet?.value);
  const subscriptionPlans = useWorkspaceSubscriptionPlans(controller.session, cloudIdentity && billing.view === "terms" && workspaces.length > 0);
  const workspaceName = (workspaceId?: string) => workspaces.find((item) => item.id === workspaceId)?.name || (workspaceId ? `工作空间 ${workspaceId}` : "账户余额变动");
  const workspacesForbidden = workspaceRead.access === "forbidden";
  const workspacesRestricted = workspaceRead.access === "not_enabled" || workspacesForbidden;

  if (cloudIdentity && !hasTenant) {
    const gwHistory = sourceData(gatewayAccountRead?.balanceHistory?.value);
    const activeGatewayView = hasLegacyArchive && billing.view === "receipts" ? "receipts" : "terms";
    return (
      <section className="billing-page">
        <p>当前账号主要使用 OPL Gateway（API 与本地能力），余额与 API 消费明细始终可用。<PageLink controller={controller} path="/console/api/usage">查看 API 用量</PageLink></p>
        {billing.historicalBillingRetired ? (
          <div className="source-notice" data-notice-kind="info" role="status">
            <h3>历史账单不再提供</h3>
            <p>个人历史账单已停止提供，这条历史不再由任何 Owner 提供。API 消费明细可在 OPL Gateway 中查看。</p>
          </div>
        ) : null}
        {hasLegacyArchive ? (
          <SegmentedControl
            ariaLabel="费用视图"
            onChange={(value) => billing.setView(value)}
            options={[{ value: "terms", label: "余额与订阅" }, { value: "receipts", label: "历史账单归档" }]}
            value={activeGatewayView}
          />
        ) : null}
        {activeGatewayView === "terms" ? (
          <>
            <section className="spend-strip">
              <div><WalletCards aria-hidden size={19} /><span>可用余额</span><strong>{gatewayWallet ? formatUsdMicros(gatewayWallet.usdMicros) : "暂不可用"}</strong></div>
              <div><Button onClick={() => controller.navigate("/console/api")} size="sm" variant="outline">前往 OPL Gateway</Button></div>
            </section>
            <section className="panel billing-surface" data-slide="C-BIL-01">
              <div className="source-notice" data-notice-kind="permission" role="status">
                <h3>工作空间订阅尚未开通</h3>
                <p>当前账号尚未开通工作空间白名单，暂无订阅与续费信息；API 用量与余额仍可正常使用。</p>
              </div>
            </section>
            {gatewayAccountRead ? (
              <section className="panel billing-surface" data-slide="C-BIL-02">
                <div className="panel-title"><h2>网关余额历史</h2></div>
                {gwHistory ? (
                  <>
                    {isMobile ? (
                      <div className="api-balance-mobile">
                        {gwHistory.items.map((item, index) => (
                          <article className="tx-card" key={`${item.createdAt}-${index}`}>
                            <div className="tx-card__head">
                              <div><strong>{presentBalanceHistoryType(item.type).label}</strong><small>{formatDate(item.usedAt || item.createdAt, true)}</small></div>
                              <div className="tx-card__amount"><strong>{formatUsdMicros(item.valueUsdMicros)}</strong><small>{presentBalanceHistoryStatus(item.status).label}</small></div>
                            </div>
                          </article>
                        ))}
                      </div>
                    ) : (
                      <div className="table-wrap api-balance-table-desktop">
                        <table>
                          <thead><tr><th>时间</th><th>类型</th><th>金额</th><th>状态</th></tr></thead>
                          <tbody>{gwHistory.items.map((item, index) => <tr key={`${item.createdAt}-${index}`}><td>{formatDate(item.usedAt || item.createdAt, true)}</td><td>{presentBalanceHistoryType(item.type).label}</td><td>{formatUsdMicros(item.valueUsdMicros)}</td><td>{presentBalanceHistoryStatus(item.status).label}</td></tr>)}</tbody>
                        </table>
                      </div>
                    )}
                    <Pagination current={gwHistory.page} label="余额历史分页" onChange={(page) => void gatewayAccountRead.changeBalancePage(page)} pages={gwHistory.pages} />
                  </>
                ) : (
                  <p className="workspace-launch-note">当前暂无网关余额历史，可前往 <PageLink controller={controller} path="/console/api">OPL Gateway</PageLink> 查看密钥与实时用量。</p>
                )}
              </section>
            ) : null}
          </>
        ) : (
          <>
            <section className="panel billing-surface" data-slide="C-BIL-02">
              <div className="panel-title"><h2>历史账单归档</h2><span>历史工作空间与账户归档记录</span></div>
              <div className="table-wrap billing-table-desktop"><table><thead><tr><th>时间</th><th>类型</th><th>工作空间</th><th>金额</th><th>状态</th><th>操作</th></tr></thead><tbody>{receipts.map((item) => <tr key={item.receiptId}><td>{formatDate(item.createdAt, true)}</td><td>{presentBillingReceiptType(item.type, item.kind).label}</td><td><ReceiptWorkspaceIdentity workspaceId={item.workspaceId} workspaceName={workspaceName(item.workspaceId)} /></td><td>{presentBillingReceiptAmount(item)}</td><td>{presentBillingStatus(item.status).label}</td><td><Button onClick={() => void billing.openReceipt(item.receiptId)} size="sm" variant="ghost">查看</Button></td></tr>)}</tbody></table></div>
              <div className="billing-list-mobile" role="list">{receipts.map((item) => <button key={item.receiptId} onClick={() => void billing.openReceipt(item.receiptId)} role="listitem"><span className="billing-receipt-mobile__identity"><strong>{presentBillingReceiptType(item.type, item.kind).label}</strong><ReceiptWorkspaceIdentity workspaceId={item.workspaceId} workspaceName={workspaceName(item.workspaceId)} /><small>{formatDate(item.createdAt, true)}</small></span><span className="billing-receipt-mobile__result"><strong>{presentBillingReceiptAmount(item)}</strong><small>{presentBillingStatus(item.status).label}</small></span><ChevronRight aria-hidden size={18} /></button>)}</div>
              <ReceiptCursorNotice controller={billing} />
            </section>
            {billing.selectedReceiptId ? <ReceiptDetail controller={billing} workspaceName={workspaceName(receipt?.workspaceId)} /> : null}
          </>
        )}
      </section>
    );
  }

  const activeCloudView = cloudIdentity && billing.view === "receipts" && !hasLegacyArchive ? "terms" : billing.view;
  const viewOptions = cloudIdentity
    ? [
      { value: "terms" as const, label: "订阅与续费" },
      { value: "ledger" as const, label: "账单流水" },
      ...(hasLegacyArchive ? [{ value: "receipts" as const, label: "历史账单归档" }] : [])
    ]
    : [{ value: "terms" as const, label: "订阅与续费" }, { value: "receipts" as const, label: "账单记录" }];

  return <section className="billing-page">
    <p>工作空间月费与 API 用量从同一账户余额扣除；退款退回原账户余额。<PageLink controller={controller} path="/console/api/usage">查看 API 用量</PageLink></p>
    {cloudIdentity && gatewayWallet ? (
      <section className="spend-strip">
        <div><WalletCards aria-hidden size={19} /><span>当前可用余额</span><strong>{formatUsdMicros(gatewayWallet.usdMicros)}</strong></div>
      </section>
    ) : null}
    {cloudIdentity && billing.historicalBillingRetired ? (
      <div className="source-notice" data-notice-kind="info" role="status">
        <h3>历史账单不再提供</h3>
        <p>个人历史账单已停止提供，这条历史不再由任何 Owner 提供。API 用量与余额仍可正常查看。</p>
      </div>
    ) : null}
    <SegmentedControl ariaLabel="费用视图" onChange={(value) => billing.setView(value)} options={viewOptions} value={activeCloudView} />
    {activeCloudView === "terms" ? <section className="panel billing-surface" data-slide="C-BIL-01"><div className="panel-title"><h2>订阅与续费</h2></div><SourceState source={workspaceRead.workspaces.value} empty={workspaceRead.workspaces.value?.status === "empty"} emptyTitle="暂无订阅" error={workspaceRead.workspaces.error} errorDescription="暂时无法读取订阅与续费信息，请稍后重试。" loading={workspaceRead.workspaces.loading} notice={workspacesRestricted} noticeDescription={workspacesForbidden ? "当前账号暂无工作空间访问权限，请联系管理员。" : "当前账号尚未开通工作空间白名单，暂无订阅与续费信息；API 用量与余额仍可正常使用。"} noticeKind="permission" noticeTitle={workspacesForbidden ? "无权查看工作空间订阅" : "工作空间订阅尚未开通"} onRetry={() => void workspaceRead.refresh()} unavailableDescription="暂时无法读取订阅与续费信息，请稍后重试。" unavailableTitle="订阅与续费暂不可用">{(data) => <>{cloudIdentity ? <div className="billing-subscriptions" role="list">{data.items.map((item) => <article className="billing-subscription-row" key={item.id} role="listitem"><header className="billing-subscription-row__heading"><h3><PageLink controller={controller} path={`/console/workspaces/${encodeURIComponent(item.id)}`}>{item.name || "未命名工作空间"}</PageLink></h3></header><WorkspaceSubscriptionPanel layout="billing" plans={subscriptionPlans} session={controller.session} workspace={item} /></article>)}</div> : <><div className="table-wrap billing-table-desktop"><table><thead><tr><th>工作空间</th><th>套餐</th><th>月度总价</th><th>计费周期</th><th>续费状态</th><th>自动续费</th></tr></thead><tbody>{data.items.map((item) => <tr key={item.id}><td><PageLink controller={controller} path={`/console/workspaces/${encodeURIComponent(item.id)}`}>{item.name || "未命名工作空间"}</PageLink></td><td>{item.packageId?.toUpperCase() || "-"}</td><td>{formatUsdMicros(item.totalUsdMicros)}</td><td>{item.periodStart && item.paidThrough ? `${formatDate(item.periodStart)} 至 ${formatDate(item.paidThrough)}` : "-"}</td><td>{presentWorkspaceRenewal(item.renewalStatus).label}</td><td>{item.autoRenew === true ? "开启" : item.autoRenew === false ? "关闭" : "-"}</td></tr>)}</tbody></table></div><div className="billing-list-mobile" role="list">{data.items.map((item) => {
      const path = item.id ? `/console/workspaces/${encodeURIComponent(item.id)}` : null;
      const card = <>
        <div className="billing-subscription-mobile__identity"><strong>{item.name || "未命名工作空间"}</strong><small>工作空间编号：{item.id || "暂不可用"}</small></div>
        <div className="billing-subscription-mobile__plan"><div><small>套餐</small><strong>{item.packageId?.toUpperCase() || "暂不可用"}</strong></div><div className="billing-subscription-mobile__amount"><small>月度总价</small><strong>{formatUsdMicros(item.totalUsdMicros)}</strong></div></div>
        <div className="billing-subscription-mobile__period"><small>计费周期</small><strong>{item.periodStart && item.paidThrough ? `${formatDate(item.periodStart)} 至 ${formatDate(item.paidThrough)}` : "暂不可用"}</strong></div>
        <div className="billing-subscription-mobile__renewal"><div><small>续费状态</small><strong>{presentWorkspaceRenewal(item.renewalStatus).label}</strong></div><div><small>自动续费</small><strong>{item.autoRenew === true ? "开启" : item.autoRenew === false ? "关闭" : "暂不可用"}</strong></div></div>
        {path ? <ChevronRight aria-hidden className="billing-subscription-mobile__chevron" size={18} /> : null}
      </>;
      return path
        ? <PageLink className="billing-subscription-mobile" controller={controller} key={item.id} path={path}>{card}</PageLink>
        : <div className="billing-subscription-mobile billing-subscription-mobile--static" key={item.id || item.name} role="listitem">{card}</div>;
    })}</div></>}<Pagination current={workspaceRead.page} label="订阅分页" onChange={(page) => void workspaceRead.changePage(page)} pages={workspaceRead.pages} /></>}</SourceState></section> : activeCloudView === "ledger" ? (
      <>
        <section className="panel billing-surface" data-slide="C-BIL-02">
          <div className="panel-title"><h2>近 14 天消费趋势</h2><span>涵盖工作空间开通、续费与退款</span></div>
          {billing.tenantTrendPermissionDenied ? (
            <Alert color="info" description="仅账户所有者或管理员可查看消费趋势与全部资金流水。" title="无权查看账户趋势" />
          ) : billing.tenantTrend?.error ? (
            <Alert actions={<Button onClick={() => void billing.refresh()} size="sm" variant="outline">重试</Button>} color="warning" description={billing.tenantTrend.error} title="消费趋势暂不可用" />
          ) : billing.tenantTrend?.value ? (
            <TenantTrendChart trend={billing.tenantTrend.value} />
          ) : billing.tenantTrend?.loading ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取消费趋势</div>
          ) : null}
        </section>
        <section className="panel billing-surface" data-slide="C-BIL-02">
          <div className="panel-title">
            <h2>账户资金流水</h2>
            <Button onClick={() => void billing.resetTenantTransactions?.()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />刷新</Button>
          </div>
          {billing.tenantTransactionsPermissionDenied ? (
            <Alert color="info" description="账户资金流水（含已删除工作空间历史和充值记录）仅向所有者与管理员开放。" title="无权查看资金流水" />
          ) : billing.tenantTransactions?.error ? (
            <Alert actions={<Button onClick={() => void billing.refresh()} size="sm" variant="outline">重试</Button>} color="warning" description={billing.tenantTransactions.error} title="资金流水暂不可用" />
          ) : billing.tenantTransactions?.loading && !billing.tenantTransactions.value ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取资金流水</div>
          ) : !billing.tenantTransactions?.value?.items.length ? (
            <p className="workspace-launch-note">暂无账户资金流水记录。</p>
          ) : (
            <>
              <div className="table-wrap billing-table-desktop">
                <table>
                  <thead><tr><th>时间</th><th>类型</th><th>工作空间 / 来源</th><th>金额</th><th>状态</th><th>备注与明细</th></tr></thead>
                  <tbody>
                    {billing.tenantTransactions.value.items.map((item) => (
                      <tr key={item.id}>
                        <td>{formatDate(item.createdAt, true)}</td>
                        <td>{tenantTxKindLabel(item.kind)}</td>
                        <td>{workspaceName(item.workspaceId)}</td>
                        <td>{formatWorkspaceTransactionAmount(item.amountUSDMicros)}</td>
                        <td>{tenantTxStatusLabel(item.status)}</td>
                        <td>{item.reason || item.purpose || item.receiptId || "—"}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <div className="billing-list-mobile" role="list">
                {billing.tenantTransactions.value.items.map((item) => (
                  <article className="tx-card" key={item.id} role="listitem">
                    <div className="tx-card__head">
                      <div><strong>{tenantTxKindLabel(item.kind)}</strong><small>{workspaceName(item.workspaceId)} · {formatDate(item.createdAt, true)}</small></div>
                      <div className="tx-card__amount"><strong>{formatWorkspaceTransactionAmount(item.amountUSDMicros)}</strong><small>{tenantTxStatusLabel(item.status)}</small></div>
                    </div>
                  </article>
                ))}
              </div>
              {billing.tenantTransactionsHasMore ? (
                <div className="workspace-actions">
                  <Button busy={billing.tenantTransactions.loading} onClick={() => void billing.loadMoreTenantTransactions?.()} size="sm" variant="outline">加载更多流水</Button>
                </div>
              ) : null}
            </>
          )}
        </section>
      </>
    ) : <>
      <section className="panel billing-surface" data-slide="C-BIL-02"><div className="panel-title"><h2>{cloudIdentity ? "历史账单归档" : "账单记录"}</h2><span>{cloudIdentity ? "历史归档账单记录" : "按时间顺序分页"}</span></div><SourceState source={billing.receipts.value} empty={billing.receipts.value?.status === "empty"} emptyTitle="暂无账单记录" error={billing.receipts.error} errorDescription="暂时无法读取账单记录，请稍后重试。" loading={billing.receipts.loading} notice={billing.receiptsNoLegacyAccount || billing.historicalBillingRetired} noticeDescription={billing.historicalBillingRetired ? "个人历史账单已停止提供，这条历史不再由任何 Owner 提供。API 消费明细可在 OPL Gateway 中查看。" : "当前账号没有旧版个人账单记录，API 消费明细可在 OPL Gateway 中查看。"} noticeKind="info" noticeTitle={billing.historicalBillingRetired ? "历史账单不再提供" : "无历史账单记录"} onRetry={() => void billing.refresh()} unavailableDescription="暂时无法读取账单记录，请稍后重试。" unavailableTitle="账单记录暂不可用">{() => <><div className="table-wrap billing-table-desktop"><table><thead><tr><th>时间</th><th>类型</th><th>工作空间</th><th>金额</th><th>状态</th><th>操作</th></tr></thead><tbody>{receipts.map((item) => <tr key={item.receiptId}><td>{formatDate(item.createdAt, true)}</td><td>{presentBillingReceiptType(item.type, item.kind).label}</td><td><ReceiptWorkspaceIdentity workspaceId={item.workspaceId} workspaceName={workspaceName(item.workspaceId)} /></td><td>{presentBillingReceiptAmount(item)}</td><td>{presentBillingStatus(item.status).label}</td><td><Button onClick={() => void billing.openReceipt(item.receiptId)} size="sm" variant="ghost">查看</Button></td></tr>)}</tbody></table></div><div className="billing-list-mobile" role="list">{receipts.map((item) => <button key={item.receiptId} onClick={() => void billing.openReceipt(item.receiptId)} role="listitem"><span className="billing-receipt-mobile__identity"><strong>{presentBillingReceiptType(item.type, item.kind).label}</strong><ReceiptWorkspaceIdentity workspaceId={item.workspaceId} workspaceName={workspaceName(item.workspaceId)} /><small>{formatDate(item.createdAt, true)}</small></span><span className="billing-receipt-mobile__result"><strong>{presentBillingReceiptAmount(item)}</strong><small>{presentBillingStatus(item.status).label}</small></span><ChevronRight aria-hidden size={18} /></button>)}</div><ReceiptCursorNotice controller={billing} /></>}</SourceState></section>
      {billing.selectedReceiptId ? <ReceiptDetail controller={billing} workspaceName={workspaceName(receipt?.workspaceId)} /> : null}
    </>}
  </section>;
}

function ReceiptCursorNotice({ controller }: { controller: BillingController }) {
  const page = sourceData(controller.receipts.value);
  if (!page || (controller.pageNumber === 1 && !page.hasMore)) return null;
  return <nav aria-label="账单记录分页" className="pagination"><Button disabled={!controller.canPrevious} onClick={() => void controller.previousPage()} size="sm" variant="outline"><ChevronLeft aria-hidden size={16} />上一页</Button><span>第 {controller.pageNumber} 页</span><Button disabled={!controller.canNext} onClick={() => void controller.nextPage()} size="sm" variant="outline">下一页<ChevronRight aria-hidden size={16} /></Button></nav>;
}

function ReceiptDetail({ controller, workspaceName }: { controller: BillingController; workspaceName: string }) {
  const sectionRef = useRef<HTMLElement>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    if (!controller.selectedReceiptId) return;
    const reduced = typeof window !== "undefined" && window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    sectionRef.current?.scrollIntoView({ behavior: reduced ? "auto" : "smooth", block: "nearest" });
    headingRef.current?.focus();
  }, [controller.selectedReceiptId]);
  return <section className="panel receipt-detail" data-slide="C-BIL-03" ref={sectionRef}><div className="panel-title"><h2 ref={headingRef} tabIndex={-1}>收据详情</h2><Button aria-label="关闭收据详情" onClick={controller.closeReceipt} size="sm" variant="ghost">关闭</Button></div><SourceState error={controller.detail.error} errorDescription="暂时无法读取收据详情，请稍后重试。" loading={controller.detail.loading} onRetry={() => controller.selectedReceiptId && void controller.openReceipt(controller.selectedReceiptId)} source={controller.detail.value} unavailableDescription="暂时无法读取收据详情，请稍后重试。" unavailableTitle="收据详情暂不可用">{(detail) => <dl className="data-list"><div><dt>类型</dt><dd>{presentBillingReceiptType(detail.type, detail.kind).label}</dd></div><div><dt>状态</dt><dd>{presentBillingStatus(detail.status).label}</dd></div><div><dt>日期</dt><dd>{formatDate(detail.createdAt, true)}</dd></div><div><dt>金额</dt><dd>{presentBillingReceiptAmount(detail)}</dd></div><div><dt>计费周期</dt><dd>{detail.periodStart && detail.paidThrough ? `${formatDate(detail.periodStart)} 至 ${formatDate(detail.paidThrough)}` : detail.type === "billing.workspace_closed.v1" && !detail.periodStart && !detail.paidThrough ? "未开始计费" : "-"}</dd></div><div><dt>工作空间</dt><dd><ReceiptWorkspaceIdentity workspaceId={detail.workspaceId} workspaceName={workspaceName} /></dd></div>{detail.operationId ? <div><dt>订单编号</dt><dd>{detail.operationId}</dd></div> : null}{detail.relatedOperationId ? <div><dt>原订单编号</dt><dd>{detail.relatedOperationId}</dd></div> : null}{detail.refundUsdMicros !== undefined ? <div><dt>退款去向</dt><dd>原账户余额</dd></div> : null}</dl>}</SourceState></section>;
}

function AnnouncementRows({ announcements, compact, controller }: { announcements: AnnouncementDTO[]; compact?: boolean; controller: CustomerAnnouncementController }) {
  return <div className={compact ? "compact-announcement-list" : "announcement-list"}>{announcements.map((announcement) => <article className="announcement-item" key={announcement.id}><header><div><h3>{announcement.title}</h3><Badge color={announcement.read ? "secondary" : "info"}><span aria-hidden="true" className={`ss-dot ${announcement.read ? "ss-dot--muted" : "ss-dot--info"}`} />{announcement.read ? "已读" : "未读"}</Badge></div><span>{formatDate(announcement.publishedAt || announcement.startsAt || announcement.updatedAt, true)}</span></header><p>{announcement.body}</p>{announcement.read ? null : <Button busy={controller.busyAnnouncementId === announcement.id} onClick={() => void controller.markRead(announcement.id)} size="sm" variant="outline">标记已读</Button>}</article>)}</div>;
}

function AnnouncementsPage({ controller }: { controller: ConsoleController }) {
  const announcementController = controller.customerAnnouncements;
  const announcements = sourceData(announcementController.announcements.value)?.items || [];
  return <section className="announcements-page" data-slide="C-ANN-01"><section className="panel"><div className="panel-title"><div><h2>消息列表</h2><span>{announcements.length ? `${announcements.length} 条` : ""}</span></div><Button onClick={() => void announcementController.refresh()} variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button></div><SourceState empty={announcementController.announcements.value?.status === "empty"} emptyTitle="暂无消息" error={announcementController.announcements.error} errorDescription="暂时无法读取消息，请稍后重试。" loading={announcementController.announcements.loading} onRetry={() => void announcementController.refresh()} source={announcementController.announcements.value} unavailableDescription="暂时无法读取消息，请稍后重试。" unavailableTitle="消息暂不可用">{() => <AnnouncementRows announcements={announcements} controller={announcementController} />}</SourceState></section></section>;
}

export function CustomerPages({ controller, route }: { controller: ConsoleController; route: CustomerConsoleRoute }) {
  switch (route.kind) {
    case "customer.publisher":
      return <PublisherPage key={controller.session?.user.id} onNavigate={controller.navigate} session={controller.session} />;
    case "customer.agents":
    case "customer.agent-detail":
      return <AgentPages controller={controller} route={route} />;
    case "customer.overview":
      return <OverviewPage controller={controller} />;
    case "customer.workspaces":
      return <WorkspaceListPage controller={controller} />;
    case "customer.workspace-new":
      return <WorkspaceLaunchPage controller={controller.workspaceLaunch} onBack={() => controller.navigate("/console/workspaces")} onRefresh={controller.refreshCurrentPage} />;
    case "customer.workspace-detail":
      return <WorkspaceDetailPage controller={controller} />;
    case "customer.workspace-models":
      return <WorkspaceModelsPage controller={controller} />;
    case "customer.api.overview":
    case "customer.api.usage":
    case "customer.api.keys":
      return <ApiPage controller={controller} route={route} />;
    case "customer.billing":
      return <BillingPage controller={controller} />;
    case "customer.announcements":
      return <AnnouncementsPage controller={controller} />;
    case "customer.connections":
      return <DesktopCapabilitiesPage controller={controller} />;
    default:
      return assertNever(route);
  }
}
