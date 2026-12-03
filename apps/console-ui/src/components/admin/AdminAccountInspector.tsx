import {
  ChevronDown,
  Plus,
  RefreshCw,
  ShieldCheck,
  ShieldOff,
  UserCheck,
  WalletCards,
  X
} from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";

import type {
  EnrollableAccountSegment,
  OperatorAccountDTO,
  OperatorAccountSegment,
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
  packageEntitlementIdPattern,
  segmentLabel,
  segmentTone
} from "../../app/operator-account-controller-model.ts";
import type { ConsoleController } from "../../app/use-console-controller.ts";
import { Alert, Badge, Button, Field, SegmentedControl, Select, Switch } from "../ui/index.ts";
import { formatCount, formatDate, formatUsdMicros } from "../../console-model.ts";

type BadgeTone = "danger" | "info" | "secondary" | "success" | "warning";
type InspectorTab = "capabilities" | "wallet" | "lifecycle";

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

function serviceEntitlementMeta(serviceId: string): { title: string; subtitle: string } {
  switch (serviceId) {
    case "netfleet_cloud":
      return {
        title: "OPL NetFleet Cloud",
        subtitle: "多站点网络监视与加密订阅同步控制面，支持 OPL Gateway 账号免地址自动纳管。"
      };
    case "link_relay":
      return {
        title: "OPL Link Relay（服务目录 Grant）",
        subtitle: "伴生服务目录发现与 Ed25519 短期 Grant 令牌准入控制。"
      };
    default:
      return {
        title: serviceId,
        subtitle: "受 CloudIdentity 统一准入控制的伴生服务。"
      };
  }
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
        ? "余额结果待所有者核对"
        : "余额操作已提交，等待所有者确认";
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
          <small>操作 ID {operation.operationId} · 当前状态：{statusLabel(operation.status)}</small>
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

  const packageErrorId = useId();
  const drawerRef = useRef<HTMLElement>(null);
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const activeAccountId = account?.accountId || "";
  const activeTenantId = account?.tenantId?.trim() || "";
  const activeWalletBinding = Boolean(activeTenantId && account?.walletBindingActive);

  useEffect(() => {
    setCustomPackageId("");
    setPackageTouched(false);
    setActiveTab("capabilities");
    setEnrollOpen(false);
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

  const submitClassification = (event: FormEvent) => {
    event.preventDefault();
    if (busy || !classForm.reason.trim()) return;
    void controller.operatorAccounts.setAccountClassification(account.accountId, {
      segment: classForm.segment,
      billingGroup: classForm.billingGroup,
      notes: classForm.notes,
      reason: classForm.reason
    }).then((ok) => {
      if (ok) setClassForm((cur) => ({ ...cur, reason: "" }));
    });
  };

  const submitEnroll = (event: FormEvent) => {
    event.preventDefault();
    if (busy || !enrollForm.reason.trim()) return;
    void controller.operatorAccounts.enrollGatewayAccount(account.accountId, {
      segment: enrollForm.segment,
      ...(enrollForm.name.trim() ? { name: enrollForm.name.trim() } : {}),
      billingGroup: enrollForm.billingGroup,
      notes: enrollForm.notes,
      reason: enrollForm.reason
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

  const workspaceDefaultCopy = account.workspacePurchaseExplicit
    ? (account.workspacePurchaseEnabled ? "已显式授予" : "已显式撤销")
    : (effectiveSegment === "external_commercial" ? "OPL Cloud 默认开放" : "非商业默认关闭");
  const linkRelayDefaultCopy = account.linkRelayExplicit
    ? (account.linkRelayEnabled ? "已显式允许" : "已显式撤销")
    : (isAdmin
      ? "管理员默认开放"
      : effectiveSegment === "external_commercial"
        ? "OPL Cloud 默认开放"
        : effectiveSegment === "internal_staff"
          ? "内部用户默认开放"
          : "「其他」组默认关闭（仅直连）");

  return (
    <>
      <div aria-hidden="true" className="account-inspector-scrim" onClick={onClose} />
      <aside aria-label="用户详情与权限" className="account-inspector-drawer" data-slide="A-ACC-03" ref={drawerRef} tabIndex={-1}>
        <header className="account-inspector-drawer__header">
          <div className="account-inspector-drawer__identity">
            <span aria-hidden="true" className={`account-avatar account-avatar--lg ${isAdmin ? "account-avatar--admin" : ""}`}>
              {(account.email[0] || "?").toUpperCase()}
            </span>
            <div className="account-inspector-drawer__title">
              <strong>{account.email}</strong>
              <span className="account-identity-meta">
                <Badge color={segmentTone(effectiveSegment)}>{segmentLabel(effectiveSegment)}</Badge>
                <span className={`account-role-pill ${isAdmin ? "account-role-pill--admin" : ""}`}>
                  {bootstrapAdmin ? "引导根管理员" : isAdmin ? "管理员" : "普通用户"}
                </span>
                <code className="account-subject-chip">Sub2API #{account.sub2apiUserId}</code>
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
                  <h3>商业分组与 Cloud 纳管</h3>
                  <small>{cloudAdoptionLabel(account.cloudAdoption)}</small>
                </div>
                <form className="inspector-classification-form" onSubmit={submitClassification}>
                  <div className="inspector-classification-grid">
                    <Select
                      label="商业运营分组"
                      onChange={(value) => setClassForm((cur) => ({ ...cur, segment: value as OperatorAccountSegment }))}
                      options={[
                        { value: "external_commercial", label: "OPL Cloud 客户（计入商业汇总 · 默认全自助权益）" },
                        { value: "internal_staff", label: "内部用户（不计入商业汇总 · 默认 Gateway + Link 中转）" },
                        { value: "other", label: "其他（测试 / 非付费外部 / 试用 · 默认 Gateway + Link 仅直连）" },
                        ...(classForm.segment === "sandbox_test" || account.segment === "sandbox_test"
                          ? [{ value: "sandbox_test", label: "其他 · 历史测试分组" }]
                          : []),
                        ...(classForm.segment === "unclassified" || account.segment === "unclassified"
                          ? [{ value: "unclassified", label: "其他 · 未归类（按邮箱域名规则自动判别）" }]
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
                      placeholder="例如：企业客户 A、内部研发"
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
                    placeholder="记录客户来源、测试用途或特殊说明"
                    value={classForm.notes}
                  />
                  <div className="inspector-classification-actions">
                    <Field
                      label="分类变更原因"
                      maxLength={200}
                      onChange={(event) => {
                        const value = event.currentTarget.value;
                        setClassForm((cur) => ({ ...cur, reason: value }));
                      }}
                      placeholder="例如：确认首笔充值转入 OPL Cloud 商业客户"
                      required
                      value={classForm.reason}
                    />
                    <Button busy={busy} color="primary" disabled={busy || !classForm.reason.trim()} size="sm" type="submit">
                      保存分组
                    </Button>
                  </div>
                </form>

                {needsCloudWalletNow && needsEnrollment && active ? (
                  <div className="inspector-enroll-box">
                    <div className="inspector-enroll-box__head">
                      <div>
                        <strong>需要绑定个人租户钱包（用于 Workspace 扣费与 Cloud 调账）</strong>
                        <small>为已有 OPL Gateway 主体补建 Cloud 账户与 1:1 个人租户钱包（不重复创建上游 Sub2API 用户）。</small>
                      </div>
                      <Button onClick={() => setEnrollOpen((open) => !open)} size="sm" variant="outline">
                        <UserCheck aria-hidden size={14} />
                        {enrollOpen ? "收起" : "完成租户与钱包绑定"}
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
                              ...(enrollForm.segment === "sandbox_test" ? [{ value: "sandbox_test", label: "其他 · 历史测试分组" }] : [])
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
                          <Field
                            label="绑定原因"
                            maxLength={200}
                            onChange={(event) => {
                              const value = event.currentTarget.value;
                              setEnrollForm((cur) => ({ ...cur, reason: value }));
                            }}
                            required
                            value={enrollForm.reason}
                          />
                          <Button busy={busy} color="primary" disabled={busy || !enrollForm.reason.trim()} size="sm" type="submit">
                            确认绑定
                          </Button>
                        </div>
                      </form>
                    ) : null}
                  </div>
                ) : !needsCloudWalletNow && needsEnrollment ? (
                  <p className="account-read-only">纯 Gateway 主体 · 无需 Cloud 钱包绑定即可使用 API 与 OPL Link（仅开通 Workspace 或使用 Cloud 调账时需按需绑定）。</p>
                ) : null}
              </section>

              <section className="inspector-section">
                <div className="inspector-section__head">
                  <h3>能力与权限</h3>
                  <small>按商业分组默认策略 + 单人显式覆写控制；高敏白名单永不自动开放</small>
                </div>

                <div className="inspector-capability-row">
                  <div className="inspector-capability-row__copy">
                    <strong>OPL Gateway</strong>
                    <small>API 密钥、模型用量与账户余额随 Gateway 主体默认可用（非商业账号余额仅可用于 LLM API）。</small>
                  </div>
                  <Badge color="success">
                    <span aria-hidden="true" className="ss-dot ss-dot--ok" />
                    已开通
                  </Badge>
                </div>

                <div className="inspector-capability-row">
                  <div className="inspector-capability-row__copy">
                    <strong>Workspace 新购资格</strong>
                    <small>控制是否可新购云端 Workspace（当前策略：{workspaceDefaultCopy}）。已有工作空间不受撤销影响。</small>
                  </div>
                  <div className="inspector-capability-row__control">
                    {bootstrapAdmin ? (
                      <>
                        <Badge color={account.workspacePurchaseEnabled ? "success" : "secondary"}>
                          <span aria-hidden="true" className={`ss-dot ${account.workspacePurchaseEnabled ? "ss-dot--ok" : "ss-dot--muted"}`} />
                          {account.workspacePurchaseEnabled ? "可新购 Workspace" : "不可新购 Workspace"}
                        </Badge>
                        <span className="account-read-only">默认拥有平台权限</span>
                      </>
                    ) : active ? (
                      <Switch
                        ariaLabel="云端 Workspace 新购权限"
                        busy={busy}
                        checked={account.workspacePurchaseEnabled}
                        label={account.workspacePurchaseEnabled ? "已允许新购" : "不可新购"}
                        onChange={(next) => void controller.operatorAccounts.setWorkspacePurchaseEligibility(account.accountId, next)}
                      />
                    ) : (
                      <>
                        <Badge color={account.workspacePurchaseEnabled ? "success" : "secondary"}>
                          <span aria-hidden="true" className={`ss-dot ${account.workspacePurchaseEnabled ? "ss-dot--ok" : "ss-dot--muted"}`} />
                          {account.workspacePurchaseEnabled ? "可新购 Workspace" : "不可新购 Workspace"}
                        </Badge>
                        <span className="account-read-only">账户已停用</span>
                      </>
                    )}
                  </div>
                </div>

                <div className="inspector-capability-row">
                  <div className="inspector-capability-row__copy">
                    <strong>OPL Link Remote（控制面与直连）</strong>
                    <small>所有活跃 Gateway 账号默认开放：支持电脑登记、同账号发现与局域网 / P2P 直连协商。</small>
                  </div>
                  <Badge color={active ? "success" : "secondary"}>
                    <span aria-hidden="true" className={`ss-dot ${active ? "ss-dot--ok" : "ss-dot--muted"}`} />
                    {active ? "已默认开放" : "账户已停用"}
                  </Badge>
                </div>

                <div className="inspector-capability-row">
                  <div className="inspector-capability-row__copy">
                    <strong>OPL Link 云端中转（Relay / TURN）</strong>
                    <small>控制直连/P2P 不可达时的服务器中转（TURN 与 WSS 流量转发，含网页端访问；当前策略：{linkRelayDefaultCopy}）。</small>
                  </div>
                  <div className="inspector-capability-row__control">
                    {bootstrapAdmin && account.linkRelayEnabled ? (
                      <>
                        <Badge color="success">
                          <span aria-hidden="true" className="ss-dot ss-dot--ok" />
                          已允许中转
                        </Badge>
                        <span className="account-read-only">默认拥有平台权限</span>
                      </>
                    ) : active ? (
                      <Switch
                        ariaLabel="OPL Link Relay 转发准入"
                        busy={busy}
                        checked={account.linkRelayEnabled}
                        label={account.linkRelayEnabled ? "已允许中转" : "仅直连（无中转）"}
                        onChange={(next) => void controller.operatorAccounts.setLinkRelayEntitlement(account.accountId, next)}
                      />
                    ) : (
                      <>
                        <Badge color={account.linkRelayEnabled ? "success" : "secondary"}>
                          <span aria-hidden="true" className={`ss-dot ${account.linkRelayEnabled ? "ss-dot--ok" : "ss-dot--muted"}`} />
                          {account.linkRelayEnabled ? "已允许中转" : "仅直连（无中转）"}
                        </Badge>
                        <span className="account-read-only">账户已停用</span>
                      </>
                    )}
                  </div>
                </div>

                {(account.serviceEntitlements ?? []).filter((item) => item.serviceId !== "link_relay").map((item) => {
                  const meta = serviceEntitlementMeta(item.serviceId);
                  const modeHint = item.admissionMode === "allowlist_only"
                    ? "严格白名单（永不自动开放）"
                    : item.admissionMode === "commercial_customer_default_with_overrides"
                      ? (effectiveSegment === "external_commercial" ? "商业默认开放" : "非商业默认关闭")
                      : "默认开放";
                  const statusText = item.effectiveEnabled
                    ? (item.hasExplicitOverride ? "已开通" : "默认开通")
                    : "已停用";
                  return (
                    <div className="inspector-capability-row" key={item.serviceId}>
                      <div className="inspector-capability-row__copy">
                        <strong>{meta.title}</strong>
                        <small>{meta.subtitle} · 策略：{modeHint}</small>
                      </div>
                      <div className="inspector-capability-row__control">
                        {active ? (
                          <Switch
                            ariaLabel={`${meta.title}准入`}
                            busy={busy}
                            checked={item.effectiveEnabled}
                            label={statusText}
                            onChange={(next) => void controller.operatorAccounts.setServiceEntitlement(account.accountId, item.serviceId, next)}
                          />
                        ) : (
                          <>
                            <Badge color={item.effectiveEnabled ? "success" : "secondary"}>
                              <span aria-hidden="true" className={`ss-dot ${item.effectiveEnabled ? "ss-dot--ok" : "ss-dot--muted"}`} />
                              {statusText}
                            </Badge>
                            <span className="account-read-only">账户已停用</span>
                          </>
                        )}
                      </div>
                    </div>
                  );
                })}

                {!(account.serviceEntitlements && account.serviceEntitlements.some((item) => item.serviceId !== "link_relay")) && (
                  <p className="inspector-roadmap-note">
                    当前实例尚未配置伴生服务目录；接入 Service Catalog 后将自动在此展示与控制各服务准入。
                  </p>
                )}

                <div className="inspector-capability-row">
                  <div className="inspector-capability-row__copy">
                    <strong>平台角色（高敏白名单 · 永不自动开放）</strong>
                    <small>{bootstrapAdmin ? "引导根管理员（环境配置固定，不可撤销）。" : isAdmin ? "委派平台管理员：拥有平台管理界面与操作委派权限。" : "普通 OPL Gateway 用户，绝不随商业分组自动升级。"}</small>
                  </div>
                  <div className="inspector-capability-row__control">
                    <span className={`account-role-pill ${isAdmin ? "account-role-pill--admin" : ""}`}>{bootstrapAdmin ? "引导根管理员" : isAdmin ? "管理员" : "普通用户"}</span>
                    {bootstrapAdmin
                      ? <span className="account-read-only">根管理员不可撤销</span>
                      : isAdmin && selfAccount
                        ? <span className="account-read-only">不可撤销当前登录账户</span>
                        : active
                          ? <Button
                              className="account-permission-toggle"
                              color={isAdmin ? "danger" : "secondary"}
                              disabled={busy}
                              onClick={() => void controller.operatorAccounts.setPlatformAdmin(account.accountId, !isAdmin)}
                              size="sm"
                              variant="outline"
                            >
                              {isAdmin ? <ShieldOff aria-hidden size={14} /> : <ShieldCheck aria-hidden size={14} />}
                              {isAdmin ? "撤销管理员" : "授予管理员"}
                            </Button>
                          : <span className="account-read-only">账户已停用</span>}
                  </div>
                </div>

                {(() => {
                  const catalogState = controller.operatorAccounts.softwarePackages;
                  const catalogUnavailable = catalogState.value?.available === false;
                  const catalogError = catalogState.error || (catalogUnavailable ? "软件包目录暂不可用，可先查看已授权项或手动输入包 ID。" : "");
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
                      summary: "已按软件包 ID 单独授权（实例目录暂无说明）",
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
                  return (
                    <div className="inspector-package-panel">
                      <div className="inspector-capability-row">
                        <div className="inspector-capability-row__copy">
                          <strong>私有软件白名单</strong>
                          <small>控制软件中心仅授权包（如 occ）的可见性与签名归档下载准入（永不自动开放）。</small>
                        </div>
                        <Badge color={packageRows.some((row) => row.entitled) ? "info" : "secondary"}>
                          {`已授权 ${packageRows.filter((row) => row.entitled).length} 项`}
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
                                </span>
                                {pkg.summary ? <small className="inspector-package-item__summary">{pkg.summary}</small> : null}
                                {pkg.expiresAt ? <small className="inspector-package-item__summary">到期：{formatDate(pkg.expiresAt, true)}</small> : null}
                              </div>
                              <div className="inspector-package-item__control">
                                {active ? (
                                  <Switch
                                    ariaLabel={`${pkg.packageId} 软件包准入`}
                                    busy={busy}
                                    checked={pkg.entitled}
                                    label={pkg.entitled ? "已授权" : pkg.expired ? "已过期" : "未授权"}
                                    onChange={(next) => void controller.operatorAccounts.setPackageEntitlement(account.accountId, pkg.packageId, next)}
                                  />
                                ) : (
                                  <>
                                    <Badge color={pkg.entitled ? "success" : pkg.expired ? "warning" : "secondary"}>
                                      <span aria-hidden="true" className={`ss-dot ${pkg.entitled ? "ss-dot--ok" : "ss-dot--muted"}`} />
                                      {pkg.entitled ? "已授权" : pkg.expired ? "已过期" : "未授权"}
                                    </Badge>
                                    <span className="account-read-only">账户已停用</span>
                                  </>
                                )}
                              </div>
                            </li>
                          ))}
                        </ul>
                      ) : (
                        <p className="inspector-package-empty">
                          {catalogState.loading ? "正在读取实例软件包目录…" : "当前实例暂未预设受限软件目录；可直接在下方输入软件包 ID 授予白名单。"}
                        </p>
                      )}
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
                              placeholder="输入受限包 ID（如 occ）"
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
                  <h3>账户概览与操作</h3>
                </div>
                <div className="account-detail-metrics">
                  <div><span>钱包余额</span><strong><AccountFact source={account.wallet}>{(data) => formatUsdMicros(data.usdMicros)}</AccountFact></strong></div>
                  <div><span>今日 API 费用</span><strong><AccountFact source={account.usage}>{(data) => formatUsdMicros(data.todayActualCostUsdMicros)}</AccountFact></strong></div>
                  <div title="Gateway 的累计实际消费统计范围为近 30 天。"><span>近 30 天 API 费用</span><strong><AccountFact source={account.usage}>{(data) => formatUsdMicros(data.totalActualCostUsdMicros)}</AccountFact></strong></div>
                  <div><span>API 密钥</span><strong><AccountFact source={account.keyCount}>{formatCount}</AccountFact></strong></div>
                </div>
                <div className="inspector-actions-bar">
                  <Button disabled={!canAdjustWallet} onClick={() => onOpenWallet(account)} size="sm" variant="outline">
                    <WalletCards aria-hidden size={14} />
                    余额操作
                  </Button>
                </div>
                {!canAdjustWallet ? (
                  <p className="account-read-only">当前未绑定个人租户钱包（纯 API 与 OPL Link 无需绑定；如需通过 Cloud 审计调账或开通 Workspace，可在「余额与账本」标签页按需绑定）。</p>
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
                <small>{activeTenantId ? `绑定租户 ${activeTenantId}` : "未绑定租户钱包"}</small>
              </div>
              {!canAdjustWallet ? (
                <div className="inspector-empty-guidance">
                  <p className="account-read-only">该账户尚未绑定 Cloud 个人租户钱包。纯 API 与 OPL Link 使用无需绑定；仅在使用 Cloud 审计调账或开通 Workspace 时需要按需绑定。</p>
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
                                ...(enrollForm.segment === "sandbox_test" ? [{ value: "sandbox_test", label: "其他 · 历史测试分组" }] : [])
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
                            <Field
                              label="绑定原因"
                              maxLength={200}
                              onChange={(event) => {
                                const value = event.currentTarget.value;
                                setEnrollForm((cur) => ({ ...cur, reason: value }));
                              }}
                              required
                              value={enrollForm.reason}
                            />
                            <Button busy={busy} color="primary" disabled={busy || !enrollForm.reason.trim()} size="sm" type="submit">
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
                    <div className="wallet-target-card__id"><small>绑定租户</small><code>{activeTenantId}</code></div>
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
                      <div className="table-wrap">
                        <table>
                          <thead><tr><th>时间</th><th>类型</th><th>金额</th><th>状态</th><th>原因</th></tr></thead>
                          <tbody>
                            {walletRecords.map((item) => (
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
                </div>
              )}
            </section>
          ) : null}

          {activeTab === "lifecycle" ? (
            <section className="inspector-section">
              <div className="inspector-section__head">
                <h3>个人租户生命周期</h3>
                <small>{activeTenantId || "未开通个人租户"}</small>
              </div>
              <dl className="data-list">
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
                <p className="account-read-only">该账户为仅 Gateway 主体，尚无 Cloud 个人租户；完成纳管后可管理其租户启停生命周期。</p>
              )}
            </section>
          ) : null}
        </div>
      </aside>
    </>
  );
}
