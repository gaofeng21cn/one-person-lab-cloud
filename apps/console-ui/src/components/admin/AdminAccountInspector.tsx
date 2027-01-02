import {
  ChevronDown,
  Download,
  Plus,
  RefreshCw,
  UserCheck,
  WalletCards,
  X
} from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";

import { formatDynamicServiceLabel, formatUsageDurationCompact } from "../../api/admin-services-api.ts";
import { exportOperatorAccountUsageCsv, getOperatorAccountUsageMonths } from "../../api/features-api.ts";
import { isControllerFeatureEnabled } from "../../app/feature-modules.ts";
import type {
  EnrollableAccountSegment,
  OperatorAccountDTO,
  OperatorAccountSegment,
  OperatorServiceEntitlementDTO,
  SourceEnvelope
} from "../../api/dtos.ts";
import {
  adminWalletAdjustmentBody,
  adminWalletAdjustmentOutcome,
  adminWalletRecordOutcome,
  usdAmountToMicros,
  type AdminWalletAdjustmentKind
} from "../../app/admin-wallet-controller-model.ts";
import {
  cloudAdoptionLabel,
  isOperatorBootstrapAdmin,
  isOperatorPlatformAdmin,
  operatorAccountExplicitDisplayName,
  operatorAccountPrimaryName,
  packageEntitlementIdPattern,
  segmentLabel,
  segmentTone
} from "../../app/operator-account-controller-model.ts";
import type { ConsoleController } from "../../app/use-console-controller.ts";
import { Alert, Badge, Button, Field, InfoPopover, SegmentedControl, Select, Switch } from "../ui/index.ts";
import { formatCount, formatDate, formatUsdMicros } from "../../console-model.ts";

type BadgeTone = "danger" | "info" | "secondary" | "success" | "warning";
type InspectorTab = "capabilities" | "wallet" | "lifecycle";

export function sourceStatusLabel(status?: string) {
  return ({ available: "可用", empty: "暂无数据", unavailable: "暂不可用" } as Record<string, string>)[status || ""] || "暂不可用";
}

export function sourceTone(status?: string): BadgeTone {
  if (status === "available") return "success";
  if (status === "empty") return "secondary";
  return "warning";
}

function statusLabel(status?: string) {
  return ({
    active: "正常",
    disabled: "已停用",
    suspended: "已暂停",
    succeeded: "已完成",
    failed: "失败",
    processing: "处理中"
  } as Record<string, string>)[status || ""] || (status || "暂不可用");
}

function statusTone(status?: string): BadgeTone {
  if (["active", "succeeded"].includes(status || "")) return "success";
  if (["disabled", "failed", "suspended"].includes(status || "")) return "danger";
  return "secondary";
}

export function walletOperationKindLabel(kind: string) {
  return ({
    recharge: "充值",
    debit: "扣减",
    business_refund: "业务退款",
    charge: "消费扣款",
    refund: "系统退款"
  } as Record<string, string>)[kind] || kind;
}

export function walletOperationStatusLabel(status: string) {
  return ({
    confirmed: "已确认",
    requested: "处理中",
    rejected: "已拒绝",
    unknown: "结果待确认"
  } as Record<string, string>)[status] || status;
}

function formatServiceEntitlementUsage30d(
  entitlement: OperatorServiceEntitlementDTO | undefined,
  effectiveEnabled: boolean
): string {
  const authEvents = Number(entitlement?.usage30dAuthEvents || 0);
  const activeDays = Number(entitlement?.usage30dActiveDays || 0);
  const clientSec = Number(entitlement?.usage30dClientActiveSeconds || 0);
  const hostSec = Number(entitlement?.usage30dHostOnlineSeconds || 0);
  const lastUsedAt = entitlement?.lastUsedAt || "";
  const hasActivity = authEvents > 0 || activeDays > 0 || clientSec > 0 || hostSec > 0 || Boolean(lastUsedAt);
  if (hasActivity) {
    const parts = [`近 30 天 ${formatCount(authEvents)} 次（${formatCount(Math.max(activeDays, authEvents > 0 ? 1 : 0))} 天）`];
    const clientDur = formatUsageDurationCompact(clientSec);
    if (clientDur) parts.push(`客户端活跃 ${clientDur}`);
    const hostDur = formatUsageDurationCompact(hostSec);
    if (hostDur) parts.push(`宿主在线 ${hostDur}`);
    if (lastUsedAt) parts.push(`最近 ${formatDate(lastUsedAt, true)}`);
    return parts.join(" · ");
  }
  return effectiveEnabled ? "已授权 · 近 30 天无使用记录" : "未授权 · 暂无使用记录";
}



export function AccountFact<T>({ source, children }: { source: SourceEnvelope<T>; children: (data: T) => ReactNode }) {
  if (!source.available) return <span className="account-fact-unavailable">暂不可用</span>;
  return children(source.data);
}

function AccountSourceSummary({ account }: { account: OperatorAccountDTO }) {
  const sources = [
    { label: "身份", source: account.gatewayIdentity },
    { label: "余额", source: account.wallet },
    { label: "Key", source: account.keyCount },
    { label: "API", source: account.usage }
  ];
  return (
    <div className="account-source-summary">
      {sources.map(({ label, source }) => (
        <div className="account-source-summary__item" key={label}>
          <span>{label}</span>
          <Badge color={sourceTone(source.status)}>{sourceStatusLabel(source.status)}</Badge>
          <small>{source.source} · {formatDate(source.fetchedAt, true)}</small>
        </div>
      ))}
    </div>
  );
}

function SourceValue<T>({ source, children }: { source: SourceEnvelope<T>; children: (data: T) => ReactNode }) {
  if (source.status === "unavailable") return <>暂不可用</>;
  if (source.status === "empty") return <>暂无数据</>;
  return <>{children(source.data)}</>;
}

export function WalletOperationReadback({ controller, tenantId }: { controller: ConsoleController; tenantId: string }) {
  const wallet = controller.adminWallet;
  const operation = wallet.operation && (!tenantId || wallet.operation.resourceId === tenantId) ? wallet.operation : null;
  if (!operation) return null;
  const outcome = adminWalletAdjustmentOutcome(operation);
  const settled = outcome === "succeeded" || outcome === "failed";
  const record = wallet.record;
  const bannerTitle = outcome === "succeeded"
    ? "操作完成"
    : outcome === "failed"
      ? "余额操作被拒绝"
      : outcome === "needs_attention"
        ? "余额结果待核对"
        : "余额操作处理中";
  const facts = [
    { label: "操作 ID", value: operation.operationId },
    { label: "租户 ID", value: operation.resourceId || tenantId || "—" },
    { label: "状态", value: operation.status },
    { label: "阶段", value: operation.stage || "—" },
    { label: "错误码", value: operation.errorCode || "—" },
    { label: "回执金额", value: record ? formatUsdMicros(record.amountUSDMicros) : "—" },
    { label: "原因", value: record?.reason || "—" },
    { label: "记录状态", value: record ? walletOperationStatusLabel(adminWalletRecordOutcome(record)) : "—" }
  ];
  return (
    <section className="wallet-adjustment-readback">
      <div className="wallet-readback-banner" data-status={operation.status}>
        <div className="wallet-readback-banner__main">
          <strong>{bannerTitle}</strong>
          <small>操作 ID {operation.operationId} · {statusLabel(operation.status)}</small>
        </div>
        {settled ? null : (
          <div className="table-actions">
            <Button onClick={() => void wallet.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />刷新</Button>
            <Button busy={wallet.busy} color="primary" onClick={() => void wallet.reverify()} size="sm" variant="outline">重新核验</Button>
          </div>
        )}
      </div>
      <details className="wallet-readback-facts" open={!settled}>
        <summary>操作详情与证据引用</summary>
        <dl className="wallet-readback-grid">
          {facts.map((fact) => <div key={fact.label}><dt>{fact.label}</dt><dd>{fact.value}</dd></div>)}
        </dl>
      </details>
    </section>
  );
}

export function AdminAccountInspector({ account, controller, onClose, onOpenWallet }: {
  account: OperatorAccountDTO | null;
  controller: ConsoleController;
  onClose: () => void;
  onOpenWallet: (account: OperatorAccountDTO) => void;
}) {
  const [activeTab, setActiveTab] = useState<InspectorTab>("capabilities");
  const [customPackageId, setCustomPackageId] = useState("");
  const [packageTouched, setPackageTouched] = useState(false);

  const [classForm, setClassForm] = useState<{
    segment: OperatorAccountSegment;
    billingGroup: string;
    notes: string;
    reason: string;
  }>({ segment: "unclassified", billingGroup: "", notes: "", reason: "" });

  const [enrollOpen, setEnrollOpen] = useState(false);
  const [enrollForm, setEnrollForm] = useState<{
    segment: EnrollableAccountSegment;
    name: string;
    billingGroup: string;
    notes: string;
    reason: string;
  }>({ segment: "external_commercial", name: "", billingGroup: "", notes: "", reason: "operator_enroll_cloud" });

  const [walletForm, setWalletForm] = useState<{
    kind: AdminWalletAdjustmentKind;
    amountUsd: string;
    reason: string;
    originalChargeOperationId: string;
  }>({ kind: "recharge", amountUsd: "", reason: "", originalChargeOperationId: "" });
  const [exportPeriod, setExportPeriod] = useState("month");
  const [exportMonths, setExportMonths] = useState<string[]>([]);
  const [exportingUsage, setExportingUsage] = useState(false);

  const packageErrorId = useId();
  const drawerRef = useRef<HTMLElement>(null);
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const activeAccountId = account?.accountId || "";
  const activeTenantId = account?.tenantId?.trim() || "";
  const activeSub2apiUserId = account?.sub2apiUserId?.trim() || "";
  const activeWalletBinding = Boolean(activeTenantId && account?.walletBindingActive);
  const usageArchiveEnabled = isControllerFeatureEnabled(controller, "usage_archive_export");

  useEffect(() => {
    setCustomPackageId("");
    setPackageTouched(false);
    setActiveTab("capabilities");
    setEnrollOpen(false);
    setExportPeriod("month");
    setExportMonths([]);
    setExportingUsage(false);
    if (account) {
      setClassForm({
        segment: account.segment ?? "unclassified",
        billingGroup: account.billingGroup ?? "",
        notes: account.classificationNotes ?? "",
        reason: ""
      });
      setEnrollForm({
        segment: account.segment && account.segment !== "unclassified" ? account.segment : "other",
        name: "",
        billingGroup: account.billingGroup ?? "",
        notes: account.classificationNotes ?? "",
        reason: "operator_enroll_cloud"
      });
      setWalletForm({ kind: "recharge", amountUsd: "", reason: "", originalChargeOperationId: "" });
    }
  }, [activeAccountId, account?.segment, account?.billingGroup, account?.classificationNotes]);

  useEffect(() => {
    if (activeTab !== "wallet" || !activeWalletBinding || !activeTenantId) return;
    void controller.adminWallet.load(activeTenantId);
  }, [activeTab, activeTenantId, activeWalletBinding, controller.adminWallet.load]);

  useEffect(() => {
    if (!usageArchiveEnabled || !activeSub2apiUserId) {
      setExportMonths([]);
      return;
    }
    let cancelled = false;
    const abortController = new AbortController();
    void getOperatorAccountUsageMonths(activeSub2apiUserId, abortController.signal)
      .then((res) => {
        if (cancelled) return;
        const normalized = Array.from(
          new Set(res.archivedMonths.map((item) => item.trim()).filter(Boolean))
        ).sort((a, b) => b.localeCompare(a));
        setExportMonths(normalized);
      })
      .catch(() => {
        if (!cancelled) setExportMonths([]);
      });
    return () => {
      cancelled = true;
      abortController.abort();
    };
  }, [activeSub2apiUserId, usageArchiveEnabled]);

  useEffect(() => {
    if (!activeAccountId) return;
    const focused = document.activeElement;
    if (focused instanceof HTMLElement && !drawerRef.current?.contains(focused)) {
      returnFocusRef.current = focused;
    }
    drawerRef.current?.focus();
    return () => {
      const target = returnFocusRef.current;
      returnFocusRef.current = null;
      if (target?.isConnected && target.getClientRects().length) target.focus();
    };
  }, [activeAccountId]);

  useEffect(() => {
    if (!account) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (document.querySelector('[role="dialog"], dialog[open]')) return;
      event.preventDefault();
      onClose();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [account, onClose]);

  if (!account) return null;

  const isAdmin = isOperatorPlatformAdmin(account);
  const bootstrapAdmin = isOperatorBootstrapAdmin(account);
  const selfAccount = Boolean(
    controller.session && (
      (account.sub2apiUserId && account.sub2apiUserId === controller.session.user.id)
      || account.email.toLowerCase() === controller.session.user.email.toLowerCase()
    )
  );
  const busy = controller.operatorAccounts.busyAccountIds.includes(account.accountId);
  const active = account.status === "active";
  const effectiveSegment = account.segment ?? "unclassified";
  const canAdjustWallet = Boolean(account.tenantId?.trim() && account.walletBindingActive);
  const needsEnrollment = account.cloudAdoption !== "cloud_activated" || !canAdjustWallet;
  const needsCloudWalletNow = effectiveSegment === "external_commercial" || account.workspacePurchaseEnabled;

  const catalogItems = controller.operatorAccounts.accounts.value?.available
    ? (controller.operatorAccounts.accounts.value.data.serviceCatalog ?? [])
    : [];
  const catalogById = new Map(catalogItems.map((entry) => [entry.serviceId, entry]));
  const serviceById = new Map((account.serviceEntitlements ?? []).map((item) => [item.serviceId, item]));
  const gatewayEntitlement = serviceById.get("llm_gateway");
  const gatewayEnabled = gatewayEntitlement ? gatewayEntitlement.effectiveEnabled : active;
  const linkRemoteEntitlement = serviceById.get("link_remote");
  const linkRemoteEnabled = linkRemoteEntitlement ? linkRemoteEntitlement.effectiveEnabled : active;
  const coreManagedIds = new Set(["link_relay", "llm_gateway", "link_remote"]);
  const companionServiceIds = Array.from(new Set([
    ...catalogItems.filter((entry) => entry.enabled && !coreManagedIds.has(entry.serviceId)).map((entry) => entry.serviceId),
    ...(account.serviceEntitlements ?? []).filter((item) => !coreManagedIds.has(item.serviceId)).map((item) => item.serviceId)
  ]));

  const submitClassification = (event: FormEvent) => {
    event.preventDefault();
    if (busy) return;
    void controller.operatorAccounts.setAccountClassification(account.accountId, {
      segment: classForm.segment,
      billingGroup: classForm.billingGroup,
      notes: classForm.notes
    });
  };

  const submitEnroll = (event: FormEvent) => {
    event.preventDefault();
    if (busy) return;
    void controller.operatorAccounts.enrollGatewayAccount(account.accountId, {
      segment: enrollForm.segment,
      ...(enrollForm.name.trim() ? { name: enrollForm.name.trim() } : {}),
      billingGroup: enrollForm.billingGroup,
      notes: enrollForm.notes
    }).then((ok) => {
      if (ok) setEnrollOpen(false);
    });
  };

  const inlineWallet = controller.adminWallet;
  const walletRecords = inlineWallet.records.value?.available ? inlineWallet.records.value.data.items : [];
  const activeWalletOp = inlineWallet.operation && inlineWallet.operation.resourceId === activeTenantId ? inlineWallet.operation : null;
  const amountMicros = usdAmountToMicros(walletForm.amountUsd);
  const inlineWalletBody = adminWalletAdjustmentBody(
    walletForm.kind,
    amountMicros || "",
    walletForm.reason,
    walletForm.originalChargeOperationId
  );

  const submitInlineWallet = (event: FormEvent) => {
    event.preventDefault();
    if (!canAdjustWallet || !activeTenantId || !inlineWalletBody) return;
    void inlineWallet.submit(activeTenantId, inlineWalletBody).then((answer) => {
      if (answer && adminWalletAdjustmentOutcome(answer) === "succeeded") {
        void controller.operatorAccounts.refresh();
      }
    });
  };

  const workspaceStrategyText = account.workspacePurchaseExplicit
    ? (account.workspacePurchaseEnabled ? "单人显式开启" : "单人显式关闭")
    : (effectiveSegment === "external_commercial" ? "商业客户默认开启" : "非商业分组默认关闭");
  const linkRelayStrategyText = account.linkRelayExplicit
    ? (account.linkRelayEnabled ? "单人显式开启" : "单人显式关闭")
    : (isAdmin
      ? "管理员默认开启"
      : effectiveSegment === "external_commercial" || effectiveSegment === "internal_staff"
        ? "当前分组默认开启"
        : "「其他」分组默认关闭");

  const adminLockReason = bootstrapAdmin
    ? "引导根管理员由实例配置固定，不支持在控制台移除"
    : isAdmin && selfAccount
      ? "不可移除当前登录账户自身的管理员角色"
      : "";

  return (
    <>
      <div aria-hidden="true" className="account-inspector-scrim" onClick={onClose} />
      <aside aria-label="用户详情与权限" className="account-inspector-drawer" data-slide="A-ACC-03" ref={drawerRef} tabIndex={-1}>
        <header className="account-inspector-drawer__header">
          <div className="account-inspector-drawer__identity">
            <span aria-hidden="true" className={`account-avatar account-avatar--lg ${isAdmin ? "account-avatar--admin" : ""}`}>
              {(operatorAccountPrimaryName(account)[0] || account.email[0] || "?").toUpperCase()}
            </span>
            <div className="account-inspector-drawer__title">
              <strong title={`${operatorAccountPrimaryName(account)} (${account.email})`}>{operatorAccountPrimaryName(account)}</strong>
              <span className="account-inspector-drawer__sub" title={account.email}>{account.email}</span>
              <span className="account-identity-meta">
                <Badge color={segmentTone(effectiveSegment)}>{segmentLabel(effectiveSegment)}</Badge>
                <span className={`account-role-pill ${isAdmin ? "account-role-pill--admin" : ""}`}>
                  {bootstrapAdmin ? "引导根管理员" : isAdmin ? "管理员" : "普通用户"}
                </span>
                <code className="account-subject-chip">#{account.sub2apiUserId}</code>
                <Badge color={statusTone(account.status)}>
                  <span aria-hidden="true" className={`ss-dot ${active ? "ss-dot--ok" : "ss-dot--bad"}`} />
                  {statusLabel(account.status)}
                </Badge>
              </span>
            </div>
          </div>
          <Button aria-label="关闭详情" color="secondary" onClick={onClose} size="sm" uniform variant="ghost">
            <X aria-hidden size={18} />
          </Button>
        </header>

        <div className="account-inspector-tabs" role="tablist" aria-label="用户检查器视图">
          <button
            aria-selected={activeTab === "capabilities"}
            className={`account-inspector-tab ${activeTab === "capabilities" ? "is-active" : ""}`}
            onClick={() => setActiveTab("capabilities")}
            role="tab"
            type="button"
          >
            能力与分类
          </button>
          <button
            aria-selected={activeTab === "wallet"}
            className={`account-inspector-tab ${activeTab === "wallet" ? "is-active" : ""}`}
            onClick={() => setActiveTab("wallet")}
            role="tab"
            type="button"
          >
            余额与账本
          </button>
          <button
            aria-selected={activeTab === "lifecycle"}
            className={`account-inspector-tab ${activeTab === "lifecycle" ? "is-active" : ""}`}
            onClick={() => setActiveTab("lifecycle")}
            role="tab"
            type="button"
          >
            生命周期
          </button>
        </div>

        <div className="account-inspector-drawer__body">
          {activeTab === "capabilities" ? (
            <>
              <section className="inspector-section">
                <div className="inspector-section__head">
                  <div className="inspector-capability-row__title">
                    <h3>商业分组</h3>
                    <InfoPopover label="查看商业分组与纳管规则" title="商业分组与 Cloud 纳管">
                      <p><strong>OPL Cloud 客户</strong>：计入商业汇总，默认开放全部自助能力。</p>
                      <p><strong>内部用户</strong>：不计入商业汇总，默认开放 Gateway 与 Link 中转。</p>
                      <p><strong>其他</strong>：测试或试用账号，默认开放 Gateway 与 Link 直连。</p>
                      <p>纯 API 与 OPL Link 无需绑定个人租户钱包；仅开通 Workspace 或执行 Cloud 调账时按需绑定。</p>
                    </InfoPopover>
                  </div>
                  <small>{cloudAdoptionLabel(account.cloudAdoption)}</small>
                </div>
                <form className="inspector-classification-form" onSubmit={submitClassification}>
                  <div className="inspector-classification-grid">
                    <Select
                      label="商业运营分组"
                      onChange={(value) => setClassForm((cur) => ({ ...cur, segment: value as OperatorAccountSegment }))}
                      options={[
                        { value: "external_commercial", label: "OPL Cloud 客户" },
                        { value: "internal_staff", label: "内部用户" },
                        { value: "other", label: "其他" },
                        ...(classForm.segment === "sandbox_test" || account.segment === "sandbox_test"
                          ? [{ value: "sandbox_test", label: "其他 · 历史测试" }]
                          : []),
                        ...(classForm.segment === "unclassified" || account.segment === "unclassified"
                          ? [{ value: "unclassified", label: "其他 · 未归类" }]
                          : [])
                      ]}
                      value={classForm.segment}
                    />
                    <Field
                      label="客户 / 团队标签"
                      maxLength={64}
                      onChange={(event) => {
                        const value = event.currentTarget.value;
                        setClassForm((cur) => ({ ...cur, billingGroup: value }));
                      }}
                      optional
                      placeholder="如：企业客户 A、内部研发"
                      value={classForm.billingGroup}
                    />
                  </div>
                  <Field
                    label="分组备注"
                    maxLength={500}
                    onChange={(event) => {
                      const value = event.currentTarget.value;
                      setClassForm((cur) => ({ ...cur, notes: value }));
                    }}
                    optional
                    placeholder="客户来源或用途备注"
                    value={classForm.notes}
                  />
                  <div className="inspector-classification-actions">
                    <Button busy={busy} color="primary" disabled={busy} size="sm" type="submit">
                      保存分组
                    </Button>
                  </div>
                </form>

                {needsCloudWalletNow && needsEnrollment && active ? (
                  <div className="inspector-enroll-box">
                    <div className="inspector-enroll-box__head">
                      <div className="inspector-capability-row__title">
                        <strong>待绑定租户钱包</strong>
                        <InfoPopover label="查看租户钱包绑定说明" title="个人租户钱包绑定">
                          <p>为已有 Gateway 主体补建 Cloud 账户与 1:1 个人租户钱包，用于 Workspace 扣费与 Cloud 调账（不重复创建上游 Sub2API 用户）。</p>
                        </InfoPopover>
                      </div>
                      <Button onClick={() => setEnrollOpen((open) => !open)} size="sm" variant="outline">
                        <UserCheck aria-hidden size={14} />
                        {enrollOpen ? "收起" : "绑定租户钱包"}
                      </Button>
                    </div>
                    {enrollOpen ? (
                      <form className="inspector-classification-form" onSubmit={submitEnroll}>
                        <div className="inspector-classification-grid">
                          <Select
                            label="绑定归属分组"
                            onChange={(value) => setEnrollForm((cur) => ({ ...cur, segment: value as EnrollableAccountSegment }))}
                            options={[
                              { value: "external_commercial", label: "OPL Cloud 客户" },
                              { value: "internal_staff", label: "内部用户" },
                              { value: "other", label: "其他" },
                              ...(enrollForm.segment === "sandbox_test" ? [{ value: "sandbox_test", label: "其他 · 历史测试" }] : [])
                            ]}
                            value={enrollForm.segment}
                          />
                          <Field
                            label="显示名称"
                            maxLength={100}
                            onChange={(event) => {
                              const value = event.currentTarget.value;
                              setEnrollForm((cur) => ({ ...cur, name: value }));
                            }}
                            optional
                            placeholder="默认取邮箱前缀"
                            value={enrollForm.name}
                          />
                        </div>
                        <div className="inspector-classification-actions">
                          <Button busy={busy} color="primary" disabled={busy} size="sm" type="submit">
                            确认绑定
                          </Button>
                        </div>
                      </form>
                    ) : null}
                  </div>
                ) : null}
              </section>

              <section className="inspector-section">
                <div className="inspector-section__head">
                  <div className="inspector-capability-row__title">
                    <h3>能力与权限</h3>
                    <InfoPopover label="查看权限控制说明" title="手动覆写与默认策略">
                      <p>所有功能权限均支持管理员按单用户手动开启或关闭，手动覆写优先于商业分组默认策略。</p>
                      <p>平台管理员与私有软件白名单为严格白名单，不随分组自动开放。</p>
                    </InfoPopover>
                  </div>
                  {!active ? <Badge color="danger">账户已停用</Badge> : null}
                </div>

                <div className="inspector-capability-row inspector-capability-row--compact" data-service-row="llm_gateway">
                  <div className="inspector-capability-row__main">
                    <div className="inspector-capability-row__title">
                      <strong>OPL Gateway</strong>
                      {gatewayEntitlement?.hasExplicitOverride ? <Badge color="info">手动覆写</Badge> : null}
                      <InfoPopover label="OPL Gateway 权限说明" title="OPL Gateway">
                        <p>控制 API 密钥、模型网关接入与关联服务统一身份准入。</p>
                        <p>当前状态：{gatewayEntitlement?.hasExplicitOverride ? (gatewayEnabled ? "已手动开启" : "已手动关闭") : "活跃账号默认开启"}。</p>
                      </InfoPopover>
                    </div>
                    <small className="inspector-capability-row__usage">
                      {formatServiceEntitlementUsage30d(gatewayEntitlement, gatewayEnabled)}
                    </small>
                  </div>
                  <div className="inspector-capability-row__control">
                    <Switch
                      ariaLabel="OPL Gateway 准入"
                      busy={busy}
                      checked={gatewayEnabled}
                      disabled={!active}
                      onChange={(next) => void controller.operatorAccounts.setServiceEntitlement(account.accountId, "llm_gateway", next)}
                    />
                  </div>
                </div>

                <div className="inspector-capability-row inspector-capability-row--compact">
                  <div className="inspector-capability-row__title">
                    <strong>Workspace 新购资格</strong>
                    {account.workspacePurchaseExplicit ? <Badge color="info">手动覆写</Badge> : null}
                    <InfoPopover label="Workspace 新购资格说明" title="Workspace 新购资格">
                      <p>控制是否允许新购云端 Workspace；关闭后不影响已运行的工作空间。</p>
                      <p>当前策略：{workspaceStrategyText}。</p>
                    </InfoPopover>
                  </div>
                  <div className="inspector-capability-row__control">
                    <Switch
                      ariaLabel="云端 Workspace 新购权限"
                      busy={busy}
                      checked={account.workspacePurchaseEnabled}
                      disabled={!active}
                      onChange={(next) => void controller.operatorAccounts.setWorkspacePurchaseEligibility(account.accountId, next)}
                    />
                  </div>
                </div>

                <div className="inspector-capability-row inspector-capability-row--compact" data-service-row="link_remote">
                  <div className="inspector-capability-row__main">
                    <div className="inspector-capability-row__title">
                      <strong>OPL Link 直连</strong>
                      {linkRemoteEntitlement?.hasExplicitOverride ? <Badge color="info">手动覆写</Badge> : null}
                      <InfoPopover label="OPL Link 直连说明" title="OPL Link Remote（控制面与直连）">
                        <p>控制设备登记、同账号发现与局域网 / P2P 直连协商。关闭后将同步阻断云端中转签发。</p>
                        <p>当前状态：{linkRemoteEntitlement?.hasExplicitOverride ? (linkRemoteEnabled ? "已手动开启" : "已手动关闭") : "活跃账号默认开启"}。</p>
                      </InfoPopover>
                    </div>
                    <small className="inspector-capability-row__usage">
                      {formatServiceEntitlementUsage30d(linkRemoteEntitlement, linkRemoteEnabled)}
                    </small>
                  </div>
                  <div className="inspector-capability-row__control">
                    <Switch
                      ariaLabel="OPL Link 直连准入"
                      busy={busy}
                      checked={linkRemoteEnabled}
                      disabled={!active}
                      onChange={(next) => void controller.operatorAccounts.setServiceEntitlement(account.accountId, "link_remote", next)}
                    />
                  </div>
                </div>

                <div className="inspector-capability-row inspector-capability-row--compact" data-service-row="link_relay">
                  <div className="inspector-capability-row__main">
                    <div className="inspector-capability-row__title">
                      <strong>OPL Link 云端中转</strong>
                      {account.linkRelayExplicit ? <Badge color="info">手动覆写</Badge> : null}
                      <InfoPopover label="OPL Link 云端中转说明" title="OPL Link 云端中转（Relay / TURN）">
                        <p>控制 P2P 不可达时的服务器 TURN / WSS 流量转发与网页端远程访问。</p>
                        <p>当前策略：{linkRelayStrategyText}。</p>
                      </InfoPopover>
                    </div>
                    <small className="inspector-capability-row__usage">
                      {formatServiceEntitlementUsage30d(serviceById.get("link_relay"), Boolean(account.linkRelayEnabled))}
                    </small>
                  </div>
                  <div className="inspector-capability-row__control">
                    <Switch
                      ariaLabel="OPL Link Relay 转发准入"
                      busy={busy}
                      checked={Boolean(account.linkRelayEnabled)}
                      disabled={!active}
                      onChange={(next) => void controller.operatorAccounts.setLinkRelayEntitlement(account.accountId, next)}
                    />
                  </div>
                </div>

                {companionServiceIds.map((serviceId) => {
                  const item = serviceById.get(serviceId);
                  const catalogEntry = catalogById.get(serviceId);
                  const title = formatDynamicServiceLabel(serviceId, item?.displayName || catalogEntry?.displayName);
                  const subtitle = (item?.description || catalogEntry?.description || "").trim()
                    || "受 CloudIdentity 统一准入控制的扩展配套服务。";
                  const admissionMode = item?.admissionMode || catalogEntry?.admissionMode || "active_gateway_default_with_overrides";
                  const defaultAllowed = admissionMode === "allowlist_only"
                    ? false
                    : admissionMode === "commercial_customer_default_with_overrides"
                      ? effectiveSegment === "external_commercial"
                      : admissionMode === "commercial_and_internal_default_with_overrides"
                        ? effectiveSegment === "external_commercial" || effectiveSegment === "internal_staff"
                        : true;
                  const effectiveEnabled = item ? item.effectiveEnabled : (active && defaultAllowed);
                  const currentRole = (item?.role || "user").trim().toLowerCase() === "admin" ? "admin" : "user";
                  const isServiceAdmin = effectiveEnabled && currentRole === "admin";
                  const origin = item?.origin || catalogEntry?.defaultOrigin || "";
                  const modeHint = admissionMode === "allowlist_only"
                    ? "严格白名单"
                    : admissionMode === "commercial_customer_default_with_overrides"
                      ? (effectiveSegment === "external_commercial" ? "商业默认开启" : "非商业默认关闭")
                      : admissionMode === "commercial_and_internal_default_with_overrides"
                        ? (effectiveSegment === "external_commercial" || effectiveSegment === "internal_staff"
                          ? "OPL Cloud/内部默认开启"
                          : "其他分组默认关闭")
                        : "默认开启";
                  return (
                    <div className="inspector-capability-row inspector-capability-row--compact" data-service-row={serviceId} key={serviceId}>
                      <div className="inspector-capability-row__main">
                        <div className="inspector-capability-row__title">
                          <strong>{title}</strong>
                          {isServiceAdmin ? <Badge color="warning">管理员</Badge> : null}
                          {item?.hasExplicitOverride ? <Badge color="info">手动覆写</Badge> : null}
                          <InfoPopover label={`${title} 权限说明`} title={title}>
                            <p>{subtitle}</p>
                            <p>准入策略：{modeHint}{origin ? ` · 入口 ${origin}` : ""}。</p>
                            <p>当前角色：{isServiceAdmin ? "管理员 (admin)" : "普通成员 (user)"}。</p>
                          </InfoPopover>
                        </div>
                        <small className="inspector-capability-row__usage">
                          {formatServiceEntitlementUsage30d(item, effectiveEnabled)}
                        </small>
                      </div>
                      <div className="inspector-capability-row__control">
                        {effectiveEnabled ? (
                          <div aria-label={`${title}角色`} className="service-role-toggle" role="group">
                            <button
                              aria-pressed={!isServiceAdmin}
                              className={`service-role-toggle__btn ${!isServiceAdmin ? "is-active" : ""}`}
                              disabled={!active || busy}
                              onClick={() => {
                                if (isServiceAdmin) {
                                  void controller.operatorAccounts.setServiceEntitlement(account.accountId, serviceId, true, "user");
                                }
                              }}
                              type="button"
                            >
                              成员
                            </button>
                            <button
                              aria-pressed={isServiceAdmin}
                              className={`service-role-toggle__btn ${isServiceAdmin ? "is-active is-admin" : ""}`}
                              disabled={!active || busy}
                              onClick={() => {
                                if (!isServiceAdmin) {
                                  void controller.operatorAccounts.setServiceEntitlement(account.accountId, serviceId, true, "admin");
                                }
                              }}
                              type="button"
                            >
                              管理
                            </button>
                          </div>
                        ) : null}
                        <Switch
                          ariaLabel={`${title}准入`}
                          busy={busy}
                          checked={effectiveEnabled}
                          disabled={!active}
                          onChange={(next) => void controller.operatorAccounts.setServiceEntitlement(account.accountId, serviceId, next)}
                        />
                      </div>
                    </div>
                  );
                })}

                <div className="inspector-capability-row inspector-capability-row--compact">
                  <div className="inspector-capability-row__title">
                    <strong>平台管理员</strong>
                    {bootstrapAdmin ? <Badge color="warning">根管理员</Badge> : null}
                    <InfoPopover label="平台管理员说明" title="平台管理员角色">
                      <p>拥有运营控制台访问、用户分组、余额调账与权限委派能力，永不随商业分组自动开放。</p>
                      {adminLockReason ? <p>{adminLockReason}。</p> : null}
                    </InfoPopover>
                  </div>
                  <div className="inspector-capability-row__control">
                    <Switch
                      ariaLabel="平台管理员角色"
                      busy={busy}
                      checked={isAdmin}
                      disabled={!active || Boolean(adminLockReason)}
                      onChange={(next) => void controller.operatorAccounts.setPlatformAdmin(account.accountId, next)}
                    />
                  </div>
                </div>

                {(() => {
                  const catalogState = controller.operatorAccounts.softwarePackages;
                  const catalogUnavailable = catalogState.value?.available === false;
                  const catalogError = catalogState.error || (catalogUnavailable ? "目录暂不可用，仍可手动输入包 ID 授权。" : "");
                  const catalogItems = catalogState.value?.available ? catalogState.value.data.items : [];
                  const entitlementByPackage = new Map((account.packageEntitlements || []).map((entry) => [entry.packageId, entry]));
                  const packageRows: Array<{
                    packageId: string;
                    displayName: string;
                    summary: string;
                    version: string;
                    expiresAt: string;
                    entitled: boolean;
                    expired: boolean;
                  }> = [];
                  const seenPackages = new Set<string>();
                  const nowMs = Date.now();
                  const isEntryActive = (enabled?: boolean, expiresAt?: string) => {
                    if (!enabled) return false;
                    if (!expiresAt) return true;
                    const ms = Date.parse(expiresAt);
                    return Number.isFinite(ms) && ms > nowMs;
                  };
                  const isEntryExpired = (enabled?: boolean, expiresAt?: string) => {
                    if (!enabled || !expiresAt) return false;
                    const ms = Date.parse(expiresAt);
                    return !Number.isFinite(ms) || ms <= nowMs;
                  };
                  for (const item of catalogItems) {
                    seenPackages.add(item.packageId);
                    const entry = entitlementByPackage.get(item.packageId);
                    packageRows.push({
                      packageId: item.packageId,
                      displayName: item.displayName || item.packageId,
                      summary: item.summary || "",
                      version: item.version ? `v${item.version}` : "",
                      expiresAt: entry?.expiresAt || "",
                      entitled: isEntryActive(entry?.enabled, entry?.expiresAt),
                      expired: isEntryExpired(entry?.enabled, entry?.expiresAt)
                    });
                  }
                  for (const entry of account.packageEntitlements || []) {
                    if (seenPackages.has(entry.packageId)) continue;
                    seenPackages.add(entry.packageId);
                    packageRows.push({
                      packageId: entry.packageId,
                      displayName: entry.packageId,
                      summary: "",
                      version: "",
                      expiresAt: entry.expiresAt || "",
                      entitled: isEntryActive(entry.enabled, entry.expiresAt),
                      expired: isEntryExpired(entry?.enabled, entry?.expiresAt)
                    });
                  }
                  const trimmedCustomPackage = customPackageId.trim().toLowerCase();
                  const validCustomPackage = packageEntitlementIdPattern.test(trimmedCustomPackage);
                  const packageInvalid = packageTouched && trimmedCustomPackage.length > 0 && !validCustomPackage;
                  const submitCustomPackage = (event: FormEvent) => {
                    event.preventDefault();
                    setPackageTouched(true);
                    if (!validCustomPackage || !active || busy) return;
                    void controller.operatorAccounts.setPackageEntitlement(account.accountId, trimmedCustomPackage, true)
                      .then((ok) => {
                        if (ok) {
                          setCustomPackageId("");
                          setPackageTouched(false);
                        }
                      });
                  };
                  const entitledCount = packageRows.filter((row) => row.entitled).length;
                  return (
                    <div className="inspector-package-panel">
                      <div className="inspector-capability-row inspector-capability-row--compact">
                        <div className="inspector-capability-row__title">
                          <strong>私有软件白名单</strong>
                          <InfoPopover label="私有软件白名单说明" title="私有软件白名单">
                            <p>控制受限客户端与工具包（如 occ）在软件中心的可见性与签名归档下载权限。</p>
                          </InfoPopover>
                        </div>
                        <Badge color={entitledCount > 0 ? "info" : "secondary"}>
                          {`${entitledCount} 项已授权`}
                        </Badge>
                      </div>
                      {catalogError ? <Alert color="warning" description={catalogError} title="软件目录暂不可用" /> : null}
                      {packageRows.length > 0 ? (
                        <ul className="inspector-package-list">
                          {packageRows.map((pkg) => (
                            <li className="inspector-package-item" data-package-id={pkg.packageId} key={pkg.packageId}>
                              <div className="inspector-package-item__meta">
                                <span className="inspector-package-item__title">
                                  <strong>{pkg.displayName}</strong>
                                  {pkg.displayName !== pkg.packageId ? <code className="account-subject-chip">{pkg.packageId}</code> : null}
                                  {pkg.version ? <small className="inspector-package-item__version">{pkg.version}</small> : null}
                                  {pkg.expired ? <Badge color="warning">已过期</Badge> : null}
                                  {pkg.summary || pkg.expiresAt ? (
                                    <InfoPopover label={`${pkg.displayName} 说明`} title={pkg.displayName}>
                                      {pkg.summary ? <p>{pkg.summary}</p> : null}
                                      {pkg.expiresAt ? <p>到期时间：{formatDate(pkg.expiresAt, true)}</p> : null}
                                    </InfoPopover>
                                  ) : null}
                                </span>
                              </div>
                              <div className="inspector-package-item__control">
                                <Switch
                                  ariaLabel={`${pkg.packageId} 软件包准入`}
                                  busy={busy}
                                  checked={pkg.entitled}
                                  disabled={!active}
                                  onChange={(next) => void controller.operatorAccounts.setPackageEntitlement(account.accountId, pkg.packageId, next)}
                                />
                              </div>
                            </li>
                          ))}
                        </ul>
                      ) : catalogState.loading ? (
                        <p className="inspector-package-empty">正在读取软件目录…</p>
                      ) : null}
                      {active ? (
                        <>
                          <form className="inspector-package-custom" onSubmit={submitCustomPackage}>
                            <input
                              aria-describedby={packageInvalid ? packageErrorId : undefined}
                              aria-invalid={packageInvalid || undefined}
                              aria-label="自定义受限软件包 ID"
                              className="inspector-package-custom__input"
                              onBlur={() => setPackageTouched(true)}
                              onChange={(event) => {
                                setCustomPackageId(event.currentTarget.value);
                                if (packageTouched && packageEntitlementIdPattern.test(event.currentTarget.value.trim().toLowerCase())) {
                                  setPackageTouched(false);
                                }
                              }}
                              placeholder="输入软件包 ID（如 occ）"
                              value={customPackageId}
                            />
                            <Button
                              color="secondary"
                              disabled={busy || !trimmedCustomPackage}
                              size="sm"
                              type="submit"
                              variant="outline"
                            >
                              <Plus aria-hidden size={14} />
                              授予软件
                            </Button>
                          </form>
                          {packageInvalid ? (
                            <p className="inspector-package-custom__error" id={packageErrorId} role="status">
                              软件包 ID 仅支持小写字母、数字、点、短横线或下划线
                            </p>
                          ) : null}
                        </>
                      ) : null}
                    </div>
                  );
                })()}
              </section>

              <section className="inspector-section">
                <div className="inspector-section__head">
                  <div className="inspector-capability-row__title">
                    <h3>用量与快捷操作</h3>
                    {!canAdjustWallet ? (
                      <InfoPopover label="余额操作前置说明" title="未绑定租户钱包">
                        <p>当前账号尚未绑定个人租户钱包。如需执行 Cloud 审计调账，请切换至「余额与账本」标签页按需绑定。</p>
                      </InfoPopover>
                    ) : null}
                  </div>
                </div>
                <div className="account-detail-metrics">
                  <div><span>钱包余额</span><strong><AccountFact source={account.wallet}>{(data) => formatUsdMicros(data.usdMicros)}</AccountFact></strong></div>
                  <div><span>今日 API</span><strong><AccountFact source={account.usage}>{(data) => formatUsdMicros(data.todayActualCostUsdMicros)}</AccountFact></strong></div>
                  <div title="近 30 天实际消费"><span>近 30 天 API</span><strong><AccountFact source={account.usage}>{(data) => formatUsdMicros(data.totalActualCostUsdMicros)}</AccountFact></strong></div>
                  <div><span>API 密钥</span><strong><AccountFact source={account.keyCount}>{formatCount}</AccountFact></strong></div>
                </div>
                <div className="inspector-actions-bar">
                  <Button disabled={!canAdjustWallet} onClick={() => onOpenWallet(account)} size="sm" variant="outline">
                    <WalletCards aria-hidden size={14} />
                    余额操作
                  </Button>
                  {!canAdjustWallet ? <small className="account-read-only">未绑定租户钱包</small> : null}
                </div>
                {usageArchiveEnabled && activeSub2apiUserId ? (
                  <div className="inspector-usage-export">
                    <Select
                      ariaLabel="账单导出周期"
                      block={false}
                      label="导出用户脱敏账单"
                      onChange={setExportPeriod}
                      options={[
                        { value: "month", label: "本月明细" },
                        { value: "week", label: "本周明细" },
                        { value: "today", label: "今日明细" },
                        { value: "all", label: "全部历史归档" },
                        ...exportMonths.map((month) => ({ value: month, label: `${month} 月账单` }))
                      ]}
                      value={exportPeriod}
                    />
                    <Button
                      busy={exportingUsage}
                      disabled={exportingUsage}
                      onClick={() => {
                        if (exportingUsage) return;
                        setExportingUsage(true);
                        void exportOperatorAccountUsageCsv(activeSub2apiUserId, exportPeriod)
                          .then((filename) => {
                            controller.flash(`已导出用户 #${activeSub2apiUserId} 账单：${filename}`);
                          })
                          .catch((err) => {
                            controller.flash(err instanceof Error ? err.message : "导出账单失败", "danger");
                          })
                          .finally(() => {
                            setExportingUsage(false);
                          });
                      }}
                      size="sm"
                      variant="outline"
                    >
                      <Download aria-hidden size={14} />
                      导出 12 列 CSV
                    </Button>
                  </div>
                ) : null}
              </section>

              <details className="inspector-tech-details">
                <summary>
                  <span>技术映射与来源读回</span>
                  <ChevronDown aria-hidden size={15} />
                </summary>
                <div className="inspector-tech-details__content">
                  <section className="data-section"><h4>OPL Gateway 主体映射</h4><dl className="data-list">
                    <div><dt>Gateway Subject ID</dt><dd>{account.sub2apiUserId}</dd></div>
                    <div><dt>平台角色</dt><dd>{bootstrapAdmin ? "引导根管理员" : isAdmin ? "委派管理员" : "普通用户"}</dd></div>
                    <div><dt>商业分组</dt><dd>{segmentLabel(effectiveSegment)}{account.segmentExplicit ? "（已明确设置）" : "（默认）"}</dd></div>
                    <div><dt>租户 ID</dt><dd>{account.tenantId || "未绑定"}</dd></div>
                    <div><dt>钱包绑定状态</dt><dd>{account.walletBindingActive ? "已绑定" : "未绑定"}</dd></div>
                    <div><dt>来源</dt><dd>{account.gatewayIdentity.source}</dd></div>
                  </dl></section>
                  <section className="data-section"><h4>Gateway 权威读回</h4><dl className="data-list">
                    <div><dt>Sub2API 实时映射</dt><dd><SourceValue source={account.gatewayIdentity}>{(data) => `${data.userId} · ${data.email} · ${data.status}`}</SourceValue></dd></div>
                    <div><dt>钱包余额</dt><dd><SourceValue source={account.wallet}>{(data) => `${formatUsdMicros(data.usdMicros)} · ${data.status}`}</SourceValue></dd></div>
                    <div><dt>Key 汇总</dt><dd><SourceValue source={account.keyCount}>{formatCount}</SourceValue></dd></div>
                    <div><dt>API Usage</dt><dd><SourceValue source={account.usage}>{(data) => `今日 ${formatUsdMicros(data.todayActualCostUsdMicros)} · 近 30 天 ${formatUsdMicros(data.totalActualCostUsdMicros)}`}</SourceValue></dd></div>
                  </dl></section>
                  <section className="data-section account-source-detail"><h4>来源状态与读回时间</h4><AccountSourceSummary account={account} /></section>
                </div>
              </details>
            </>
          ) : null}

          {activeTab === "wallet" ? (
            <section className="inspector-section">
              <div className="inspector-section__head">
                <h3>余额调整与账本记录</h3>
                <small>{activeTenantId ? `租户 ${activeTenantId}` : "未绑定租户钱包"}</small>
              </div>
              {!canAdjustWallet ? (
                <div className="inspector-empty-guidance">
                  <p className="account-read-only">尚未绑定个人租户钱包；绑定后可执行 Cloud 审计调账与开通 Workspace。</p>
                  {active ? (
                    <>
                      <Button onClick={() => setEnrollOpen((open) => !open)} size="sm" variant="outline">
                        <UserCheck aria-hidden size={14} />
                        {enrollOpen ? "收起绑定表单" : "按需绑定租户钱包"}
                      </Button>
                      {enrollOpen ? (
                        <form className="inspector-classification-form" onSubmit={submitEnroll}>
                          <div className="inspector-classification-grid">
                            <Select
                              label="绑定归属分组"
                              onChange={(value) => setEnrollForm((cur) => ({ ...cur, segment: value as EnrollableAccountSegment }))}
                              options={[
                                { value: "external_commercial", label: "OPL Cloud 客户" },
                                { value: "internal_staff", label: "内部用户" },
                                { value: "other", label: "其他" },
                                ...(enrollForm.segment === "sandbox_test" ? [{ value: "sandbox_test", label: "其他 · 历史测试" }] : [])
                              ]}
                              value={enrollForm.segment}
                            />
                            <Field
                              label="显示名称"
                              maxLength={100}
                              onChange={(event) => {
                                const value = event.currentTarget.value;
                                setEnrollForm((cur) => ({ ...cur, name: value }));
                              }}
                              optional
                              placeholder="默认取邮箱前缀"
                              value={enrollForm.name}
                            />
                          </div>
                          <div className="inspector-classification-actions">
                            <Button busy={busy} color="primary" disabled={busy} size="sm" type="submit">
                              确认绑定
                            </Button>
                          </div>
                        </form>
                      ) : null}
                    </>
                  ) : <span className="account-read-only">账户已停用</span>}
                </div>
              ) : (
                <div className="inspector-wallet-inline">
                  <div className="wallet-target-card">
                    <div className="wallet-target-card__id"><small>目标用户 / 绑定租户</small><strong>{operatorAccountPrimaryName(account)}</strong><code>{activeTenantId}</code></div>
                    <div className="wallet-target-card__balance">
                      <AccountFact source={account.wallet}>{(data) => <><small>当前余额</small><strong>{formatUsdMicros(data.usdMicros)}</strong></>}</AccountFact>
                    </div>
                  </div>

                  {activeWalletOp ? (
                    <div className="inspector-wallet-inline__op">
                      <WalletOperationReadback controller={controller} tenantId={activeTenantId} />
                      <Button onClick={() => inlineWallet.reset()} size="sm" variant="outline">继续新操作</Button>
                    </div>
                  ) : (
                    <form className="inspector-classification-form" onSubmit={submitInlineWallet}>
                      <div className="wallet-kind-picker">
                        <span className="wallet-kind-picker__label">操作类型</span>
                        <SegmentedControl
                          ariaLabel="抽屉余额操作类型"
                          block
                          onChange={(kind) => setWalletForm((v) => ({ ...v, kind: kind as AdminWalletAdjustmentKind }))}
                          options={[
                            { value: "recharge", label: "充值" },
                            { value: "debit", label: "扣减" },
                            { value: "business_refund", label: "业务退款" }
                          ]}
                          value={walletForm.kind}
                        />
                      </div>
                      <Field
                        inputMode="decimal"
                        label="金额（USD）"
                        min="0.000001"
                        onChange={(event) => {
                          const value = event.currentTarget.value;
                          setWalletForm((v) => ({ ...v, amountUsd: value }));
                        }}
                        required
                        step="0.000001"
                        type="number"
                        value={walletForm.amountUsd}
                      />
                      <Field
                        label="业务原因"
                        maxLength={1024}
                        multiline
                        onChange={(event) => {
                          const value = event.currentTarget.value;
                          setWalletForm((v) => ({ ...v, reason: value }));
                        }}
                        required
                        rows={2}
                        value={walletForm.reason}
                      />
                      {walletForm.kind === "business_refund" ? (
                        <Field
                          label="原扣款流水 ID"
                          onChange={(event) => {
                            const value = event.currentTarget.value;
                            setWalletForm((v) => ({ ...v, originalChargeOperationId: value }));
                          }}
                          required
                          value={walletForm.originalChargeOperationId}
                        />
                      ) : null}
                      <Button busy={inlineWallet.busy} color="primary" disabled={!inlineWalletBody || inlineWallet.busy} size="sm" type="submit">
                        确认余额操作
                      </Button>
                    </form>
                  )}

                  <details className="wallet-readback-facts" open>
                    <summary>最近充值与调账记录</summary>
                    {inlineWallet.records.loading && walletRecords.length === 0 ? <p className="account-read-only">正在读取流水记录…</p> : null}
                    {inlineWallet.records.error ? <p className="account-read-only">{inlineWallet.records.error}</p> : null}
                    {!inlineWallet.records.loading && !inlineWallet.records.error && walletRecords.length === 0 ? <p className="account-read-only">暂无充值与调账流水</p> : null}
                    {walletRecords.length > 0 ? (
                      <ul className="inspector-ledger-list" aria-label="最近充值与调账记录">
                        {walletRecords.map((item) => (
                          <li className="inspector-ledger-item" key={item.id}>
                            <div className="inspector-ledger-item__top">
                              <span>
                                <strong>{walletOperationKindLabel(item.kind)}</strong>
                                <Badge color={item.status === "confirmed" ? "success" : item.status === "rejected" ? "danger" : "warning"}>
                                  {walletOperationStatusLabel(item.status)}
                                </Badge>
                              </span>
                              <strong className="mono-num">{formatUsdMicros(item.amountUSDMicros)}</strong>
                            </div>
                            <div className="inspector-ledger-item__meta">
                              <small>{formatDate(item.createdAt, true)}</small>
                              <small title={item.reason || ""}>{item.reason || "—"}</small>
                            </div>
                          </li>
                        ))}
                      </ul>
                    ) : null}
                  </details>
                </div>
              )}
            </section>
          ) : null}

          {activeTab === "lifecycle" ? (
            <section className="inspector-section">
              <div className="inspector-section__head">
                <h3>个人租户生命周期</h3>
                <small>{activeTenantId || "未开通"}</small>
              </div>
              <dl className="data-list">
                <div><dt>显示名称</dt><dd>{operatorAccountExplicitDisplayName(account) || operatorAccountPrimaryName(account)}</dd></div>
                <div><dt>Cloud 纳管状态</dt><dd>{cloudAdoptionLabel(account.cloudAdoption)}</dd></div>
                <div><dt>个人租户 ID</dt><dd>{activeTenantId || "未创建"}</dd></div>
                <div><dt>租户名称</dt><dd>{account.tenantName || "—"}</dd></div>
                <div><dt>租户状态</dt><dd>{account.tenantStatus ? statusLabel(account.tenantStatus) : "未创建"}</dd></div>
                <div><dt>钱包绑定</dt><dd>{account.walletBindingActive ? "已绑定" : "未绑定"}</dd></div>
              </dl>
              {activeTenantId ? (
                <div className="inspector-actions-bar">
                  {account.tenantStatus === "suspended" ? (
                    <Button
                      busy={busy}
                      color="primary"
                      disabled={busy}
                      onClick={() => void controller.operatorAccounts.reenableTenantLifecycle(activeTenantId, account.accountId, "")}
                      size="sm"
                    >
                      恢复个人租户
                    </Button>
                  ) : (
                    <Button
                      busy={busy}
                      color="danger"
                      disabled={busy}
                      onClick={() => void controller.operatorAccounts.suspendTenantLifecycle(activeTenantId, account.accountId, "")}
                      size="sm"
                      variant="outline"
                    >
                      停用个人租户
                    </Button>
                  )}
                </div>
              ) : (
                <p className="account-read-only">尚未创建个人租户，在「余额与账本」绑定后可管理租户启停。</p>
              )}
            </section>
          ) : null}
        </div>
      </aside>
    </>
  );
}
