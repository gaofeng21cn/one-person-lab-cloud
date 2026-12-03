import { useEffect, useState } from "react";

import type { AuthSession } from "../../api/dtos.ts";
import type { ApiError } from "../../api/console-api.ts";
import { getWorkspaceTransactions, getWorkspaceTransactionTrend, getWorkspaceFinancialReceipt, type WorkspaceFinancialReceipt, type WorkspaceTransaction, type WorkspaceTransactionTrend, type WorkspaceTransactionPage } from "../../api/workspace-transactions-api.ts";
import { useMobileViewport } from "../../app/use-mobile-viewport.ts";
import { formatWorkspaceTransactionAmount } from "../../app/workspace-experience-model.ts";
import { formatDate } from "../../console-model.ts";
import { Alert, Button } from "../ui/index.ts";

const statusLabels = { requested: "等待确认", confirmed: "已确认", rejected: "已拒绝", unknown: "结果未确认" };
const kindLabels: Record<string, string> = {
  charge: "扣款",
  refund: "退款",
  recharge: "充值",
  debit: "扣减",
  business_refund: "业务退款",
  stop_refund: "停机剩余整天退费"
};
const purposeLabels: Record<string, string> = {
  base_period: "订阅周期", upgrade_supplement: "升级补差", base_period_delete: "删除退款",
  upgrade_failure_full: "升级失败退款", supplement_delete_unused: "未用补差退款",
  next_period_plan_failure_full: "下周期变更失败退款", recharge: "充值",
  serverless_ceiling: "按日封顶预付", serverless_stop_refund: "关机退回剩余整天"
};

type ReadState = { session: AuthSession | null; workspaceId: string; cursor: string; revision: number; page?: WorkspaceTransactionPage; error?: string };

export function WorkspaceTransactionsPanel({ session, workspaceId }: { session: AuthSession | null; workspaceId: string }) {
  const isMobile = useMobileViewport();
  const allowed = Boolean(session?.user.accountId && (session.user.role === "admin" || session.user.role === "owner"));
  const [query, setQuery] = useState({ session, workspaceId, cursor: "" });
  const [revision, setRevision] = useState(0);
  const [state, setState] = useState<ReadState>();
  // Changing User, Tenant, session or Workspace immediately hides the previous
  // projection, even before React runs the abort cleanup for the old request.
  const cursor = query.session === session && query.workspaceId === workspaceId ? query.cursor : "";
  const current = state?.session === session && state.workspaceId === workspaceId && state.cursor === cursor && state.revision === revision ? state : undefined;
  useEffect(() => {
    if (!allowed) return;
    const controller = new AbortController();
    const scope = { session, workspaceId, cursor, revision };
    getWorkspaceTransactions(workspaceId, cursor, controller.signal).then((page) => {
      if (!controller.signal.aborted) setState({ ...scope, page });
    }).catch((error: ApiError) => {
      if (!controller.signal.aborted) setState({ ...scope, error: error.status === 403 ? "当前账号无权查看团队交易。" : "暂时无法读取交易记录，请重试。" });
    });
    return () => controller.abort();
  }, [allowed, session, workspaceId, cursor, revision]);

  return <section className="panel" aria-label="工作空间交易记录">
    <div className="panel-title"><h2>团队交易记录</h2>{allowed ? <Button size="sm" variant="outline" onClick={() => setRevision((value) => value + 1)}>刷新交易</Button> : null}</div>
    {allowed ? <WorkspaceTransactionTrendView session={session} workspaceId={workspaceId} revision={revision} /> : null}
    {!allowed ? <Alert color="info" title="无权查看团队交易" description="团队交易仅向本团队管理员和所有者开放。" /> : current?.error ? <Alert color="warning" title="交易记录暂不可用" description={current.error} /> : !current?.page ? <div className="source-loading" role="status">正在读取交易记录…</div> : <>
      {current.page.items.length === 0 ? <p>暂无交易记录。</p> : (isMobile ? (
      <div className="tx-list-mobile">
        {current.page.items.map((item) => (
          <article className="tx-card" key={item.id}>
            <div className="tx-card__head">
              <div>
                <strong>{kindLabels[item.kind]}</strong>
                <small>{formatDate(item.createdAt, true)}</small>
              </div>
              <div className="tx-card__amount">
                <strong>{formatWorkspaceTransactionAmount(item.amountUSDMicros)}</strong>
                <small>{statusLabels[item.status]}</small>
              </div>
            </div>
            <details>
              <summary>展开交易明细</summary>
              <dl className="data-list">
                <div><dt>交易编号</dt><dd>{item.id}</dd></div>
                <div><dt>工作空间编号</dt><dd>{item.workspaceId}</dd></div>
                <div><dt>用途</dt><dd>{item.purpose ? purposeLabels[item.purpose] || item.purpose : "未提供"}</dd></div>
                <div><dt>最近记录时间</dt><dd>{formatDate(item.updatedAt, true)}</dd></div>
                {item.originalChargeOperationId ? <div><dt>原扣款编号</dt><dd>{item.originalChargeOperationId}</dd></div> : null}
                {item.externalReference ? <div><dt>支付凭据编号</dt><dd>{item.externalReference}</dd></div> : null}
                {item.receiptId ? <div><dt>收据编号</dt><dd>{item.receiptId}</dd></div> : null}
                {item.coverageStart && item.coverageEnd ? <div><dt>对应费用期间</dt><dd>{formatDate(item.coverageStart, true)} 至 {formatDate(item.coverageEnd, true)}</dd></div> : null}
                {item.planChangeId ? <div><dt>方案变更编号</dt><dd>{item.planChangeId}</dd></div> : null}
              </dl>
              {item.receiptId ? <WorkspaceFinancialReceiptView session={session} workspaceId={workspaceId} transaction={item} /> : null}
            </details>
          </article>
        ))}
      </div>
      ) : (
      <div className="table-wrap tx-table-desktop"><table><thead><tr><th>记录时间</th><th>类型</th><th>金额（美元）</th><th>状态</th><th>详情</th></tr></thead><tbody>
        {current.page.items.map((item) => <tr key={item.id}><td>{formatDate(item.createdAt, true)}</td><td>{kindLabels[item.kind]}</td><td>{formatWorkspaceTransactionAmount(item.amountUSDMicros)}</td><td>{statusLabels[item.status]}</td><td><details><summary>查看交易详情</summary><dl className="data-list">
          <div><dt>交易编号</dt><dd>{item.id}</dd></div>
          <div><dt>工作空间编号</dt><dd>{item.workspaceId}</dd></div>
          <div><dt>用途</dt><dd>{item.purpose ? purposeLabels[item.purpose] || item.purpose : "未提供"}</dd></div>
          <div><dt>最近记录时间</dt><dd>{formatDate(item.updatedAt, true)}</dd></div>
          {item.originalChargeOperationId ? <div><dt>原扣款编号</dt><dd>{item.originalChargeOperationId}</dd></div> : null}
          {item.externalReference ? <div><dt>支付凭据编号</dt><dd>{item.externalReference}</dd></div> : null}
          {item.receiptId ? <div><dt>收据编号</dt><dd>{item.receiptId}</dd></div> : null}
          {item.coverageStart && item.coverageEnd ? <div><dt>对应费用期间</dt><dd>{formatDate(item.coverageStart, true)} 至 {formatDate(item.coverageEnd, true)}</dd></div> : null}
          {item.planChangeId ? <div><dt>方案变更编号</dt><dd>{item.planChangeId}</dd></div> : null}
        </dl>{item.receiptId ? <WorkspaceFinancialReceiptView session={session} workspaceId={workspaceId} transaction={item} /> : null}</details></td></tr>)}
      </tbody></table></div>
      ))}
      <div className="workspace-actions">
        {cursor ? <Button onClick={() => setQuery({ session, workspaceId, cursor: "" })} variant="outline">返回第一页</Button> : null}
        {current.page.nextCursor ? <Button onClick={() => setQuery({ session, workspaceId, cursor: current.page!.nextCursor! })} variant="outline">下一页交易</Button> : null}
      </div>
    </>}
  </section>;
}

function sumMicros(values: string[]): string {
  let total = 0n;
  for (const raw of values) {
    if (/^(0|[1-9]\d{0,18})$/.test(raw)) total += BigInt(raw);
  }
  return total.toString();
}

function WorkspaceTransactionTrendView({ session, workspaceId, revision }: { session: AuthSession | null; workspaceId: string; revision: number }) {
  const [state, setState] = useState<{ session: AuthSession | null; workspaceId: string; revision: number; value?: WorkspaceTransactionTrend; error?: string }>();
  const current = state?.session === session && state.workspaceId === workspaceId && state.revision === revision ? state : undefined;
  useEffect(() => {
    const controller = new AbortController();
    const scope = { session, workspaceId, revision };
    getWorkspaceTransactionTrend(workspaceId, controller.signal).then((value) => {
      if (!controller.signal.aborted) setState({ ...scope, value });
    }).catch((error: ApiError) => {
      if (!controller.signal.aborted) setState({ ...scope, error: error.status === 403 ? "当前账号无权查看团队结算趋势。" : "暂时无法读取结算趋势，请刷新重试。" });
    });
    return () => controller.abort();
  }, [session, workspaceId, revision]);

  const value = current?.value;
  const totalCharge = value ? sumMicros(value.days.map((day) => day.confirmedChargeUSDMicros)) : "0";
  const totalRefund = value ? sumMicros(value.days.map((day) => day.confirmedRefundUSDMicros)) : "0";
  const peak = value ? value.days.reduce((max, day) => {
    const charge = /^(0|[1-9]\d{0,18})$/.test(day.confirmedChargeUSDMicros) ? BigInt(day.confirmedChargeUSDMicros) : 0n;
    const refund = /^(0|[1-9]\d{0,18})$/.test(day.confirmedRefundUSDMicros) ? BigInt(day.confirmedRefundUSDMicros) : 0n;
    const net = charge > refund ? charge - refund : refund - charge;
    return net > max ? net : max;
  }, 0n) : 0n;
  const peakLabel = formatWorkspaceTransactionAmount(peak.toString());
  const midLabel = peak > 0n ? formatWorkspaceTransactionAmount((peak / 2n).toString()) : "";
  const zeroLabel = formatWorkspaceTransactionAmount("0");
  const hasRefundDay = value ? value.days.some((day) => {
    const charge = /^(0|[1-9]\d{0,18})$/.test(day.confirmedChargeUSDMicros) ? BigInt(day.confirmedChargeUSDMicros) : 0n;
    const refund = /^(0|[1-9]\d{0,18})$/.test(day.confirmedRefundUSDMicros) ? BigInt(day.confirmedRefundUSDMicros) : 0n;
    return charge - refund < 0n;
  }) : false;
  const axisIndices = value && value.days.length > 0
    ? Array.from(new Set(value.days.length === 1 ? [0] : [0, Math.floor((value.days.length - 1) / 3), Math.floor(((value.days.length - 1) * 2) / 3), value.days.length - 1]))
    : [];

  return <section className="workspace-trend-section" aria-label="最近14天结算趋势">
    <h3>最近 14 天结算趋势</h3>
    {current?.error ? <Alert color="warning" title="结算趋势暂不可用" description={current.error} /> : !value ? <div className="source-loading" role="status">正在读取结算趋势…</div> : <>
      <div className="workspace-trend-summary">
        <span>已确认扣款 <strong>{formatWorkspaceTransactionAmount(totalCharge)}</strong></span>
        <span>已确认退款 <strong>{formatWorkspaceTransactionAmount(totalRefund)}</strong></span>
        <small>UTC 统计，截至 {formatDate(value.periodEnd, true)}</small>
      </div>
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
          <span>{zeroLabel}</span>
        </div>
        <div className="trend-chart" role="img" aria-label={`最近 ${value.days.length} 天已确认资金变动趋势`}>
        {value.days.map((day) => {
          const charge = /^(0|[1-9]\d{0,18})$/.test(day.confirmedChargeUSDMicros) ? BigInt(day.confirmedChargeUSDMicros) : 0n;
          const refund = /^(0|[1-9]\d{0,18})$/.test(day.confirmedRefundUSDMicros) ? BigInt(day.confirmedRefundUSDMicros) : 0n;
          const net = charge - refund;
          const abs = net < 0n ? -net : net;
          const height = peak > 0n && abs > 0n ? Number((abs * 100n) / peak) : 0;
          return (
            <div className="trend-col" key={day.date} title={`${day.date} · 扣款 ${formatWorkspaceTransactionAmount(day.confirmedChargeUSDMicros)} · 退款 ${formatWorkspaceTransactionAmount(day.confirmedRefundUSDMicros)}`}>
              <span className="trend-bar" data-empty={abs === 0n} data-refund={net < 0n} style={abs > 0n ? { height: `${Math.max(6, Math.min(100, height))}%` } : undefined} />
            </div>
          );
        })}
      </div>
      {axisIndices.length > 0 ? (
        <div className="trend-x-axis" aria-hidden="true">
          {axisIndices.map((idx) => {
            const d = value.days[idx];
            if (!d) return null;
            const [, month, day] = d.date.split("-");
            return <span key={d.date}>{month && day ? `${Number(month)}/${Number(day)}` : d.date}</span>;
          })}
        </div>
      ) : null}
      </div>
      {(BigInt(value.unknownChargeUSDMicros || "0") > 0n || BigInt(value.unknownRefundUSDMicros || "0") > 0n) ? <p className="trend-note trend-note--warning">待核实：扣款 {formatWorkspaceTransactionAmount(value.unknownChargeUSDMicros)} · 退款 {formatWorkspaceTransactionAmount(value.unknownRefundUSDMicros)}</p> : null}
      {(BigInt(value.requestedChargeUSDMicros || "0") > 0n || BigInt(value.requestedRefundUSDMicros || "0") > 0n) ? <p className="trend-note">处理中：扣款 {formatWorkspaceTransactionAmount(value.requestedChargeUSDMicros)} · 退款 {formatWorkspaceTransactionAmount(value.requestedRefundUSDMicros)}</p> : null}
      <details className="workspace-trend-details">
        <summary>查看 14 天每日明细（UTC）</summary>
        <div className="table-wrap"><table><thead><tr><th>日期（UTC）</th><th>已确认扣款</th><th>已确认退款</th></tr></thead><tbody>{value.days.map((day) => <tr key={day.date}><td>{day.date}</td><td>{formatWorkspaceTransactionAmount(day.confirmedChargeUSDMicros)}</td><td>{formatWorkspaceTransactionAmount(day.confirmedRefundUSDMicros)}</td></tr>)}</tbody></table></div>
      </details>
    </>}
  </section>;
}

function WorkspaceFinancialReceiptView({ session, workspaceId, transaction }: { session: AuthSession | null; workspaceId: string; transaction: WorkspaceTransaction }) {
  const [requested, setRequested] = useState(false);
  const [state, setState] = useState<{ session: AuthSession | null; workspaceId: string; transaction: WorkspaceTransaction; value?: WorkspaceFinancialReceipt; error?: string }>();
  const current = state?.session === session && state.workspaceId === workspaceId && state.transaction === transaction ? state : undefined;
  useEffect(() => {
    if (!requested) return;
    const controller = new AbortController();
    const scope = { session, workspaceId, transaction };
    getWorkspaceFinancialReceipt(workspaceId, transaction, controller.signal).then((value) => {
      if (!controller.signal.aborted) setState({ ...scope, value });
    }).catch((error: ApiError) => {
      if (!controller.signal.aborted) setState({ ...scope, error: error.status === 404 ? "此交易尚无可读取的原始财务收据。" : error.status === 403 ? "当前账号无权读取此收据。" : "原始财务收据暂不可用，请稍后重试。" });
    });
    return () => controller.abort();
  }, [requested, session, workspaceId, transaction]);
  if (!requested) return <Button size="sm" variant="outline" onClick={() => setRequested(true)}>读取原始财务收据</Button>;
  if (current?.error) return <Alert color="warning" title="财务收据暂不可用" description={current.error} />;
  if (!current?.value) return <div className="source-loading" role="status">正在读取原始财务收据…</div>;
  const value = current.value;
  return <section aria-label="原始财务收据"><dl className="data-list">
    <div><dt>收据时间</dt><dd>{formatDate(value.receipt.createdAt, true)}</dd></div>
    <div><dt>原报价编号</dt><dd>{value.quote.id}</dd></div>
    <div><dt>原报价金额（美元）</dt><dd>{formatWorkspaceTransactionAmount(value.quote.totalUSDMicros)}</dd></div>
    <div><dt>原始说明</dt><dd>{value.receipt.evidenceSummary}</dd></div>
  </dl><ul>{value.quote.lineItems.map((line, index) => <li key={index}>{({ compute: "计算资源", storage: "存储资源" } as Record<string, string>)[line.kind] || line.kind}：{formatWorkspaceTransactionAmount(line.amountUSDMicros)}</li>)}</ul></section>;
}
