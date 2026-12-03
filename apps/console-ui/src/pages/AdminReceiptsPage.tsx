import { ExternalLink, RefreshCw, Search, X } from "lucide-react";
import { useEffect, useState, type FormEvent } from "react";

import { getAdminReceipt, getAdminReceipts, getAdminWalletAdjustments } from "../api/console-read-api.ts";
import type { AdminReceiptDTO, AdminWalletOperationDTO } from "../api/dtos.ts";
import {
  consoleSessionCacheKey,
  deleteConsoleViewCache,
  readConsoleViewCache,
  writeConsoleViewCache
} from "../app/console-read-cache.ts";
import { resolveOperatorSubjectDisplay } from "../app/operator-account-controller-model.ts";
import type { ConsoleController } from "../app/use-console-controller.ts";
import { useMobileViewport } from "../app/use-mobile-viewport.ts";
import "./admin-directory-tables.css";
import { formatCount, formatDate, formatUsdMicros } from "../console-model.ts";
import { Alert, Badge, Button, Field, Tabs, type TabItem } from "../components/ui/index.ts";

type ReceiptsTab = "receipts" | "adjustments";
type ReceiptGroupFilter = "all" | "billing" | "release";

const receiptsTabItems: ReadonlyArray<TabItem<ReceiptsTab>> = [
  { id: "receipts", label: "计费与系统回执" },
  { id: "adjustments", label: "余额调账流水" }
];

const receiptKindLabels: Record<string, string> = {
  source_check: "源码校验",
  candidate: "构建候选",
  qualification: "上线核验",
  deployment: "部署发布",
  rollback: "版本回滚",
  release: "正式发布",
  provider_action: "云资源操作",
  wallet_action: "钱包资金动作",
  plan_change: "套餐变更",
  supplemental_charge: "补差扣费",
  plan_change_failure_compensation: "变更失败补偿",
  supplemental_deletion_refund: "删除余期退款",
  next_period_plan_settlement: "下期套餐结算",
  local_no_charge: "零费用记录",
  gateway_wallet_adjustment: "Gateway 余额调账"
};

const billingKinds = new Set([
  "wallet_action",
  "plan_change",
  "supplemental_charge",
  "plan_change_failure_compensation",
  "supplemental_deletion_refund",
  "next_period_plan_settlement",
  "local_no_charge",
  "gateway_wallet_adjustment"
]);

const walletOpKinds: Record<string, string> = {
  charge: "扣费",
  refund: "退款",
  recharge: "充值 / 赠金",
  debit: "人工扣减",
  business_refund: "业务退费"
};

const walletOpStatuses: Record<string, { label: string; tone: "success" | "warning" | "danger" | "secondary" }> = {
  confirmed: { label: "已确认", tone: "success" },
  requested: { label: "处理中", tone: "warning" },
  rejected: { label: "已拒绝", tone: "danger" },
  unknown: { label: "待确认", tone: "warning" }
};

function receiptOutcomeMeta(outcome: AdminReceiptDTO["outcome"]): { label: string; tone: "success" | "danger" | "warning" } {
  switch (outcome) {
    case "confirmed":
      return { label: "已确认", tone: "success" };
    case "rejected":
      return { label: "已拒绝", tone: "danger" };
    default:
      return { label: "待确认", tone: "warning" };
  }
}

function receiptGroupMatch(kind: string, filter: ReceiptGroupFilter): boolean {
  if (filter === "all") return true;
  if (filter === "billing") return billingKinds.has(kind);
  return !billingKinds.has(kind);
}

function friendlyErrorMessage(error: unknown, fallback: string): string {
  return error instanceof Error && error.message.trim() ? error.message : fallback;
}

function receiptsListCacheKey(cursor: string, digestQuery: string): string {
  return `admin-receipts:list:${cursor}:${digestQuery}`;
}

function adjustmentsListCacheKey(tenantQuery: string, cursor: string): string {
  return `admin-receipts:adjustments:${tenantQuery}:${cursor}`;
}

export function AdminReceiptsPage({ controller }: { controller: ConsoleController }) {
  const isMobile = useMobileViewport();
  const sessionScope = consoleSessionCacheKey(controller.session);
  const initialReceiptCache = readConsoleViewCache<{ items: AdminReceiptDTO[]; nextCursor?: string }>(
    sessionScope,
    receiptsListCacheKey("", "")
  );
  const [activeTab, setActiveTab] = useState<ReceiptsTab>("receipts");

  const [receiptItems, setReceiptItems] = useState<AdminReceiptDTO[]>(() => initialReceiptCache?.items ?? []);
  const [receiptCursor, setReceiptCursor] = useState("");
  const [receiptCursorHistory, setReceiptCursorHistory] = useState<string[]>([]);
  const [receiptNextCursor, setReceiptNextCursor] = useState<string | undefined>(() => initialReceiptCache?.nextCursor);
  const [digestDraft, setDigestDraft] = useState("");
  const [digestQuery, setDigestQuery] = useState("");
  const [groupFilter, setGroupFilter] = useState<ReceiptGroupFilter>("all");
  const [receiptLoading, setReceiptLoading] = useState(!initialReceiptCache);
  const [receiptError, setReceiptError] = useState("");
  const [receiptNonce, setReceiptNonce] = useState(0);

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [selectedSummary, setSelectedSummary] = useState<AdminReceiptDTO | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [detailValue, setDetailValue] = useState<AdminReceiptDTO | null>(null);

  const [tenantDraft, setTenantDraft] = useState("");
  const [tenantQuery, setTenantQuery] = useState("");
  const [adjustmentCursor, setAdjustmentCursor] = useState("");
  const [adjustmentCursorHistory, setAdjustmentCursorHistory] = useState<string[]>([]);
  const [adjustmentItems, setAdjustmentItems] = useState<AdminWalletOperationDTO[]>([]);
  const [adjustmentNextCursor, setAdjustmentNextCursor] = useState<string | undefined>(undefined);
  const [adjustmentLoading, setAdjustmentLoading] = useState(false);
  const [adjustmentError, setAdjustmentError] = useState("");
  const [adjustmentNonce, setAdjustmentNonce] = useState(0);

  useEffect(() => {
    const abort = new AbortController();
    const cacheKey = receiptsListCacheKey(receiptCursor, digestQuery);
    const cached = readConsoleViewCache<{ items: AdminReceiptDTO[]; nextCursor?: string }>(sessionScope, cacheKey);
    if (cached) {
      setReceiptItems(cached.items);
      setReceiptNextCursor(cached.nextCursor);
    }
    setReceiptLoading(true);
    setReceiptError("");
    void getAdminReceipts({
      cursor: receiptCursor,
      limit: 30,
      artifactDigest: digestQuery,
      signal: abort.signal
    })
      .then((page) => {
        if (abort.signal.aborted) return;
        writeConsoleViewCache(sessionScope, cacheKey, { items: page.items, nextCursor: page.nextCursor });
        setReceiptItems(page.items);
        setReceiptNextCursor(page.nextCursor);
        setReceiptLoading(false);
      })
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        deleteConsoleViewCache(sessionScope, cacheKey);
        setReceiptError(friendlyErrorMessage(error, "暂时无法读取回执记录，请稍后重试。"));
        setReceiptLoading(false);
      });
    return () => abort.abort();
  }, [receiptCursor, digestQuery, receiptNonce, controller.refreshNonce, sessionScope]);

  useEffect(() => {
    if (activeTab !== "adjustments") return;
    const abort = new AbortController();
    const cacheKey = adjustmentsListCacheKey(tenantQuery, adjustmentCursor);
    const cached = readConsoleViewCache<{ items: AdminWalletOperationDTO[]; nextCursor?: string }>(sessionScope, cacheKey);
    if (cached) {
      setAdjustmentItems(cached.items);
      setAdjustmentNextCursor(cached.nextCursor);
    }
    setAdjustmentLoading(true);
    setAdjustmentError("");
    void getAdminWalletAdjustments(tenantQuery, adjustmentCursor, abort.signal)
      .then((envelope) => {
        if (abort.signal.aborted) return;
        if (envelope.status === "unavailable") {
          deleteConsoleViewCache(sessionScope, cacheKey);
          setAdjustmentItems([]);
          setAdjustmentNextCursor(undefined);
          setAdjustmentError(envelope.reasonCode || "调账流水暂不可用");
        } else {
          writeConsoleViewCache(sessionScope, cacheKey, {
            items: envelope.data.items,
            nextCursor: envelope.data.nextCursor
          });
          setAdjustmentItems(envelope.data.items);
          setAdjustmentNextCursor(envelope.data.nextCursor);
        }
        setAdjustmentLoading(false);
      })
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        deleteConsoleViewCache(sessionScope, cacheKey);
        setAdjustmentError(friendlyErrorMessage(error, "暂时无法读取余额调账流水，请稍后重试。"));
        setAdjustmentLoading(false);
      });
    return () => abort.abort();
  }, [activeTab, tenantQuery, adjustmentCursor, adjustmentNonce, controller.refreshNonce, sessionScope]);

  useEffect(() => {
    if (!drawerOpen || !selectedSummary) return;
    const abort = new AbortController();
    setDetailLoading(true);
    setDetailError("");
    setDetailValue(null);
    void getAdminReceipt(selectedSummary.id, abort.signal)
      .then((receipt) => {
        if (abort.signal.aborted) return;
        setDetailValue(receipt);
        setDetailLoading(false);
      })
      .catch((error: unknown) => {
        if (abort.signal.aborted) return;
        setDetailError(friendlyErrorMessage(error, "暂时无法读取回执详情。"));
        setDetailLoading(false);
      });
    return () => abort.abort();
  }, [drawerOpen, selectedSummary]);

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

  const filteredReceipts = receiptItems.filter((item) => receiptGroupMatch(item.kind, groupFilter));
  const detailRecord = detailValue || selectedSummary;

  const submitDigestSearch = (event: FormEvent) => {
    event.preventDefault();
    setReceiptCursorHistory([]);
    setReceiptCursor("");
    setDigestQuery(digestDraft.trim());
  };

  const submitTenantSearch = (event: FormEvent) => {
    event.preventDefault();
    setAdjustmentCursorHistory([]);
    setAdjustmentCursor("");
    setTenantQuery(tenantDraft.trim());
  };

  const openReceiptDrawer = (receipt: AdminReceiptDTO) => {
    setSelectedSummary(receipt);
    setDrawerOpen(true);
  };

  return (
    <section className="admin-dashboard" data-slide="A-RCP-01">
      <section className="account-band">
        <div className="account-band-copy">
          <h2>流水与回执</h2>
        </div>
        <div className="band-metrics operator-metrics">
          <div className="band-metric">
            <span>当前页回执</span>
            <strong>{receiptLoading && receiptItems.length === 0 ? "读取中" : formatCount(filteredReceipts.length)}</strong>
            <small>{groupFilter === "all" ? "全部类型" : groupFilter === "billing" ? "钱包与结算" : "发布与基础设施"}</small>
          </div>
          <div className="band-metric">
            <span>调账流水</span>
            <strong>{activeTab === "adjustments" ? (adjustmentLoading && adjustmentItems.length === 0 ? "读取中" : formatCount(adjustmentItems.length)) : "待查询"}</strong>
            <small>{tenantQuery ? `租户：${tenantQuery}` : "全平台记录"}</small>
          </div>
          <div className="band-metric">
            <span>权威来源</span>
            <strong>Ledger</strong>
            <small>只读原始证据</small>
          </div>
        </div>
      </section>

      <Tabs
        ariaLabel="流水与回执分类"
        items={receiptsTabItems}
        onChange={(next) => setActiveTab(next)}
        value={activeTab}
      />

      {activeTab === "receipts" ? (
        <section className="panel" aria-label="计费与系统回执">
          <div className="panel-title">
            <div>
              <h2>计费与系统回执</h2>
              <span>来自 Ledger 只读回执账本（按时间倒序）</span>
            </div>
            <Button
              busy={receiptLoading}
              onClick={() => setReceiptNonce((n) => n + 1)}
              size="sm"
              variant="outline"
            >
              <RefreshCw aria-hidden size={15} />刷新
            </Button>
          </div>

          <div className="operator-accounts-toolbar">
            <div className="ss-filter-bar" role="group" aria-label="按回执类别筛选">
              {([
                { id: "all", label: "全部" },
                { id: "billing", label: "钱包与结算" },
                { id: "release", label: "发布与部署" }
              ] as const).map((chip) => (
                <button
                  aria-pressed={groupFilter === chip.id}
                  className={`ss-filter-chip ${groupFilter === chip.id ? "is-active" : ""}`}
                  key={chip.id}
                  onClick={() => setGroupFilter(chip.id)}
                  type="button"
                >
                  {chip.label}
                </button>
              ))}
            </div>
            <form className="operator-accounts-search" onSubmit={submitDigestSearch}>
              <Search aria-hidden size={15} />
              <input
                aria-label="按制品摘要搜索"
                onChange={(event) => setDigestDraft(event.currentTarget.value)}
                placeholder="按 artifactDigest 筛选（可选）"
                type="search"
                value={digestDraft}
              />
              <Button size="sm" type="submit" variant="outline">筛选</Button>
            </form>
          </div>

          {receiptError ? (
            <div className="receipts-alert-wrap">
              <Alert
                actions={<Button onClick={() => setReceiptNonce((n) => n + 1)} size="sm" variant="outline">重试</Button>}
                color="warning"
                description={receiptError}
                title="回执目录暂不可用"
              />
            </div>
          ) : null}

          {receiptLoading && receiptItems.length === 0 ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取账本回执…</div>
          ) : !receiptError && filteredReceipts.length === 0 ? (
            <div className="empty-panel">当前筛选条件下暂无回执记录。</div>
          ) : filteredReceipts.length > 0 ? (
            <>
              {!isMobile ? (
                <div className="table-wrap operator-receipt-table" aria-label="系统回执记录" role="region" tabIndex={0}>
                  <table className="ops-table">
                    <colgroup>
                      <col />
                      <col style={{ width: "12%" }} />
                      <col style={{ width: "max(80px, 10%)" }} />
                      <col style={{ width: "30%" }} />
                      <col style={{ width: "14%" }} />
                      <col style={{ width: "max(80px, 10%)" }} />
                    </colgroup>
                    <thead>
                      <tr>
                        <th>回执编号 / 类型</th>
                        <th>权威 Owner</th>
                        <th>结论</th>
                        <th>证据摘要</th>
                        <th>记录时间</th>
                        <th>操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredReceipts.map((item) => {
                        const outcome = receiptOutcomeMeta(item.outcome);
                        return (
                          <tr key={item.id}>
                            <td>
                              <strong>{receiptKindLabels[item.kind] || item.kind}</strong>
                              <small className="receipt-id mono-wrap" title={item.id}>{item.id}</small>
                            </td>
                            <td><code>{item.owner}</code></td>
                            <td><Badge color={outcome.tone}>{outcome.label}</Badge></td>
                            <td className="receipt-summary-cell"><span className="receipt-summary-preview" title={item.evidenceSummary}>{item.evidenceSummary || "—"}</span></td>
                            <td>{formatDate(item.createdAt, true)}</td>
                            <td>
                              <Button aria-label="查看详情" onClick={() => openReceiptDrawer(item)} size="sm" variant="ghost">详情</Button>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : (
                <div className="operator-receipt-mobile-list">
                  {filteredReceipts.map((item) => {
                    const outcome = receiptOutcomeMeta(item.outcome);
                    return (
                      <article className="operator-object-card" key={item.id}>
                        <header className="operator-object-card__header">
                          <span>
                            <strong>{receiptKindLabels[item.kind] || item.kind}</strong>
                            <small className="receipt-id mono-wrap" title={item.id}>{item.id}</small>
                          </span>
                          <Badge color={outcome.tone}>{outcome.label}</Badge>
                        </header>
                        <dl className="operator-object-card__facts">
                          <div><dt>权威 Owner</dt><dd><code>{item.owner}</code></dd></div>
                          <div><dt>时间</dt><dd>{formatDate(item.createdAt, true)}</dd></div>
                          <div className="operator-object-card__wide"><dt>证据摘要</dt><dd className="receipt-summary-preview">{item.evidenceSummary || "—"}</dd></div>
                        </dl>
                        <div className="operator-card-actions">
                          <Button aria-label="查看详情" onClick={() => openReceiptDrawer(item)} size="sm" variant="ghost">详情</Button>
                        </div>
                      </article>
                    );
                  })}
                </div>
              )}

              <div className="receipts-cursor-bar">
                <Button
                  disabled={receiptCursorHistory.length === 0 || receiptLoading}
                  onClick={() => {
                    const prev = receiptCursorHistory[receiptCursorHistory.length - 1] ?? "";
                    setReceiptCursorHistory((hist) => hist.slice(0, -1));
                    setReceiptCursor(prev);
                  }}
                  size="sm"
                  variant="outline"
                >
                  上一页
                </Button>
                <Button
                  disabled={!receiptNextCursor || receiptLoading}
                  onClick={() => {
                    if (!receiptNextCursor) return;
                    setReceiptCursorHistory((hist) => [...hist, receiptCursor]);
                    setReceiptCursor(receiptNextCursor);
                  }}
                  size="sm"
                  variant="outline"
                >
                  下一页
                </Button>
              </div>
            </>
          ) : null}
        </section>
      ) : (
        <section className="panel" aria-label="余额调账流水">
          <div className="panel-title">
            <div>
              <h2>余额调账流水</h2>
              <span>来自 Gateway 钱包操作权威流水（人工充值与扣减）</span>
            </div>
            <div className="table-actions">
              <Button onClick={() => controller.navigate("/admin/accounts")} size="sm" variant="outline">
                前往用户账户调账<ExternalLink aria-hidden size={14} />
              </Button>
              <Button
                busy={adjustmentLoading}
                onClick={() => setAdjustmentNonce((n) => n + 1)}
                size="sm"
                variant="outline"
              >
                <RefreshCw aria-hidden size={15} />刷新
              </Button>
            </div>
          </div>

          <form className="operator-accounts-toolbar operator-accounts-toolbar--form" onSubmit={submitTenantSearch}>
            <Field
              label="按租户 ID 筛选（可选）"
              onChange={(event) => setTenantDraft(event.currentTarget.value)}
              placeholder="输入 tenantId 或留空查看全部"
              value={tenantDraft}
            />
            <Button size="sm" type="submit" variant="outline">查询流水</Button>
          </form>

          {adjustmentError ? (
            <div className="receipts-alert-wrap">
              <Alert
                actions={<Button onClick={() => setAdjustmentNonce((n) => n + 1)} size="sm" variant="outline">重试</Button>}
                color="warning"
                description={adjustmentError}
                title="余额调账流水暂不可用"
              />
            </div>
          ) : null}

          {adjustmentLoading && adjustmentItems.length === 0 ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取钱包调账流水…</div>
          ) : !adjustmentError && adjustmentItems.length === 0 ? (
            <div className="empty-panel">当前条件下暂无余额调账流水记录。</div>
          ) : adjustmentItems.length > 0 ? (
            <>
              {!isMobile ? (
                <div className="table-wrap operator-receipt-table" aria-label="调账流水记录" role="region" tabIndex={0}>
                  <table className="ops-table">
                    <colgroup>
                      <col />
                      <col style={{ width: "12%" }} />
                      <col style={{ width: "max(80px, 10%)" }} />
                      <col style={{ width: "28%" }} />
                      <col style={{ width: "12%" }} />
                      <col style={{ width: "14%" }} />
                    </colgroup>
                    <thead>
                      <tr>
                        <th>操作编号 / 类型</th>
                        <th>金额</th>
                        <th>状态</th>
                        <th>关联回执 / 说明</th>
                        <th>操作人</th>
                        <th>时间</th>
                      </tr>
                    </thead>
                    <tbody>
                      {adjustmentItems.map((op) => {
                        const statusMeta = walletOpStatuses[op.status] || { label: op.status, tone: "secondary" as const };
                        const cachedAccounts = controller.operatorAccounts?.accounts?.value?.available ? controller.operatorAccounts.accounts.value.data.items : [];
                        const actorDisplay = resolveOperatorSubjectDisplay(op.actorId, cachedAccounts, controller.session);
                        return (
                          <tr key={op.id}>
                            <td>
                              <strong>{walletOpKinds[op.kind] || op.kind}</strong>
                              <small className="mono-wrap">{op.id}</small>
                            </td>
                            <td className="mono-num">{formatUsdMicros(op.amountUSDMicros)}</td>
                            <td><Badge color={statusMeta.tone}>{statusMeta.label}</Badge></td>
                            <td>
                              <span>{op.reason || "-"}</span>
                              {op.receiptId ? <small className="mono-wrap">{op.receiptId}</small> : null}
                            </td>
                            <td>
                              {actorDisplay.name ? <><strong>{actorDisplay.name}</strong><small className="mono-wrap">#{op.actorId}</small></> : <code>{op.actorId || "-"}</code>}
                            </td>
                            <td>{formatDate(op.createdAt, true)}</td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : (
                <div className="operator-receipt-mobile-list">
                  {adjustmentItems.map((op) => {
                    const statusMeta = walletOpStatuses[op.status] || { label: op.status, tone: "secondary" as const };
                    const cachedAccounts = controller.operatorAccounts?.accounts?.value?.available ? controller.operatorAccounts.accounts.value.data.items : [];
                    const actorDisplay = resolveOperatorSubjectDisplay(op.actorId, cachedAccounts, controller.session);
                    return (
                      <article className="operator-object-card" key={op.id}>
                        <header className="operator-object-card__header">
                          <span>
                            <strong>{walletOpKinds[op.kind] || op.kind} · {formatUsdMicros(op.amountUSDMicros)}</strong>
                            <small className="mono-wrap">{op.id}</small>
                          </span>
                          <Badge color={statusMeta.tone}>{statusMeta.label}</Badge>
                        </header>
                        <dl className="operator-object-card__facts">
                          <div><dt>操作人</dt><dd>{actorDisplay.name ? `${actorDisplay.name} (#${op.actorId})` : <code>{op.actorId || "-"}</code>}</dd></div>
                          <div><dt>时间</dt><dd>{formatDate(op.createdAt, true)}</dd></div>
                          {op.reason ? <div className="operator-object-card__wide"><dt>说明</dt><dd>{op.reason}</dd></div> : null}
                          {op.receiptId ? <div className="operator-object-card__wide"><dt>关联回执</dt><dd className="mono-wrap">{op.receiptId}</dd></div> : null}
                        </dl>
                      </article>
                    );
                  })}
                </div>
              )}

              <div className="receipts-cursor-bar">
                <Button
                  disabled={adjustmentCursorHistory.length === 0 || adjustmentLoading}
                  onClick={() => {
                    const prev = adjustmentCursorHistory[adjustmentCursorHistory.length - 1] ?? "";
                    setAdjustmentCursorHistory((hist) => hist.slice(0, -1));
                    setAdjustmentCursor(prev);
                  }}
                  size="sm"
                  variant="outline"
                >
                  上一页
                </Button>
                <Button
                  disabled={!adjustmentNextCursor || adjustmentLoading}
                  onClick={() => {
                    if (!adjustmentNextCursor) return;
                    setAdjustmentCursorHistory((hist) => [...hist, adjustmentCursor]);
                    setAdjustmentCursor(adjustmentNextCursor);
                  }}
                  size="sm"
                  variant="outline"
                >
                  下一页
                </Button>
              </div>
            </>
          ) : null}
        </section>
      )}

      {drawerOpen && detailRecord ? (
        <>
          <div className="unifi-drawer-backdrop" onClick={() => setDrawerOpen(false)} />
          <aside aria-label="回执详情" className="unifi-drawer receipt-drawer" data-slide="A-RCP-02" role="dialog">
            <header className="unifi-drawer__header">
              <div>
                <h3>回执详情</h3>
                <small className="mono-wrap">{detailRecord.id}</small>
              </div>
              <Button aria-label="关闭回执详情" onClick={() => setDrawerOpen(false)} size="sm" uniform variant="ghost">
                <X aria-hidden size={16} />
              </Button>
            </header>
            <div className="unifi-drawer__body">
              {detailLoading ? <div className="source-loading" role="status"><span className="spinner" />正在读取回执明细…</div> : null}
              {detailError ? <Alert color="warning" description={detailError} title="读取完整回执失败" /> : null}
              <dl className="data-list">
                <div><dt>回执类型</dt><dd><span>{receiptKindLabels[detailRecord.kind] || detailRecord.kind}</span><small className="mono-wrap" style={{ display: "block" }}>{detailRecord.kind}</small></dd></div>
                <div><dt>权威 Owner</dt><dd><code>{detailRecord.owner}</code></dd></div>
                <div><dt>确认结论</dt><dd><Badge color={receiptOutcomeMeta(detailRecord.outcome).tone}>{receiptOutcomeMeta(detailRecord.outcome).label}</Badge></dd></div>
                <div><dt>记录时间</dt><dd>{formatDate(detailRecord.createdAt, true)}</dd></div>
                {detailRecord.operationId ? <div><dt>关联操作</dt><dd><code>{detailRecord.operationId}</code></dd></div> : null}
                {detailRecord.workflowRunId ? <div><dt>Workflow Run</dt><dd><code>{detailRecord.workflowRunId}</code></dd></div> : null}
                {detailRecord.sourceSha ? <div><dt>Source SHA</dt><dd><code>{detailRecord.sourceSha}</code></dd></div> : null}
                {detailRecord.artifactDigest ? <div><dt>Artifact Digest</dt><dd><code>{detailRecord.artifactDigest}</code></dd></div> : null}
                <div><dt>证据摘要</dt><dd>{detailRecord.evidenceSummary || "-"}</dd></div>
              </dl>
            </div>
          </aside>
        </>
      ) : null}
    </section>
  );
}
