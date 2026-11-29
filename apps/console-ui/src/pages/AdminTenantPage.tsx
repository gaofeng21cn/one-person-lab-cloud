import { useEffect, useState, type FormEvent } from "react";
import { CircleDollarSign, RefreshCw } from "lucide-react";

import type { AdminTenantDTO } from "../api/dtos.ts";
import { cloudIdentity } from "../app/console-identity.ts";
import {
  adminWalletAdjustmentBody,
  adminWalletAdjustmentOutcome,
  adminWalletRecordOutcome,
  usdAmountToMicros,
  type AdminWalletAdjustmentKind
} from "../app/admin-wallet-controller-model.ts";
import type { AdminWalletController, TenantLifecycleController } from "../app/console-controller-types.ts";
import { tenantLifecycleAction } from "../app/tenant-lifecycle-controller-model.ts";
import { SourceState } from "../components/source/SourceState.tsx";
import { Alert, Badge, Button, Field, Modal, SegmentedControl } from "../components/ui/index.ts";
import { formatDate, formatUsdMicros } from "../console-model.ts";

// The administrator's tenant page.
//
// A personal customer owns exactly one Tenant, so the Tenant's status is the
// customer's account status. The row shows the Tenant's own facts and nothing
// else: the tenant's billing subject is not on the Tenant row, so the Console
// never shows a customer field it has not read from the owner.
//
// The Tenant is also the balance the Gateway owner changes, so the row carries
// the owner's balance-change command. The command names the Tenant in its
// route, because a Tenant's wallet is the fact it changes.

function tenantStatusLabel(status: string) {
  return ({
    active: "正常",
    suspended: "已停用",
    deleting: "删除中",
    deleted: "已删除"
  } as Record<string, string>)[status] || status || "暂不可用";
}

function tenantStatusTone(status: string): "danger" | "secondary" | "success" | "warning" {
  if (status === "active") return "success";
  if (status === "suspended") return "danger";
  if (status === "deleting") return "warning";
  return "secondary";
}

function walletOutcomeLabel(outcome: string) {
  return ({
    confirmed: "已确认",
    rejected: "已拒绝",
    unknown: "结果未知",
    requested: "已提交"
  } as Record<string, string>)[outcome] || outcome || "暂不可用";
}

function walletOutcomeTone(outcome: string): "danger" | "secondary" | "success" | "warning" {
  if (outcome === "confirmed") return "success";
  if (outcome === "rejected") return "danger";
  if (outcome === "unknown") return "warning";
  return "secondary";
}

function TenantRow({
  controller,
  tenant,
  wallet,
  onOpenWallet
}: {
  controller: TenantLifecycleController;
  tenant: AdminTenantDTO;
  wallet: AdminWalletController;
  onOpenWallet: (tenant: AdminTenantDTO) => void;
}) {
  const action = tenantLifecycleAction(tenant.status);
  const busy = controller.busyTenantIds.includes(tenant.id);
  const walletBusy = wallet.busyTenantIds.includes(tenant.id);
  return (
    <tr data-state={tenant.status}>
      <td><code className="account-subject-chip">{tenant.id}</code></td>
      <td><strong>{tenant.name}</strong></td>
      <td>
        <Badge color={tenantStatusTone(tenant.status)}>
          <span aria-hidden="true" className={`ss-dot ${tenant.status === "active" ? "ss-dot--ok" : tenant.status === "suspended" ? "ss-dot--bad" : "ss-dot--muted"}`} />
          {tenantStatusLabel(tenant.status)}
        </Badge>
      </td>
      <td>{formatDate(tenant.createdAt, true)}</td>
      <td>
        <div className="table-actions">
          <Button busy={walletBusy} onClick={() => onOpenWallet(tenant)} size="sm" variant="outline">
            <CircleDollarSign aria-hidden size={14} />余额操作
          </Button>
          {action === "suspend" ? (
            <Button busy={busy} color="danger" onClick={() => void controller.suspend(tenant.id)} size="sm" variant="outline">停用</Button>
          ) : null}
          {action === "reenable" ? (
            <Button busy={busy} onClick={() => void controller.reenable(tenant.id)} size="sm" variant="outline">恢复</Button>
          ) : null}
        </div>
      </td>
    </tr>
  );
}

function TenantTable({
  controller,
  tenants,
  wallet,
  onOpenWallet
}: {
  controller: TenantLifecycleController;
  tenants: AdminTenantDTO[];
  wallet: AdminWalletController;
  onOpenWallet: (tenant: AdminTenantDTO) => void;
}) {
  return (
    <div aria-label="租户列表" className="table-wrap" role="region" tabIndex={0}>
      <table className="ops-table admin-tenant-table">
        <thead><tr><th>租户 ID</th><th>名称</th><th>状态</th><th>创建时间</th><th>操作</th></tr></thead>
        <tbody>
          {tenants.map((tenant) => (
            <TenantRow controller={controller} key={tenant.id} onOpenWallet={onOpenWallet} tenant={tenant} wallet={wallet} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

// The owner's own record of one balance change. The owner writes the row, so
// the Console shows the owner's outcome and never a local guess.
function WalletReadback({ wallet }: { wallet: AdminWalletController }) {
  const operation = wallet.operation;
  if (!operation) return null;
  const outcome = adminWalletAdjustmentOutcome(operation);
  const settled = outcome === "succeeded" || outcome === "failed";
  const record = wallet.record;
  const facts = [
    { label: "操作 ID", value: operation.operationId },
    { label: "租户", value: operation.resourceId },
    { label: "所有者", value: operation.owner },
    { label: "状态", value: operation.status },
    { label: "阶段", value: operation.stage },
    { label: "观察结果", value: operation.observationResult || "—" },
    { label: "错误码", value: operation.errorCode || "—" },
    { label: "轮询间隔（秒）", value: operation.pollAfterSeconds ? String(operation.pollAfterSeconds) : "—" },
    { label: "所有者记录", value: record ? `${walletOutcomeLabel(adminWalletRecordOutcome(record))} · ${formatUsdMicros(record.amountUSDMicros)}` : "暂不可用" },
    { label: "回执 ID", value: record?.receiptId || "—" },
    { label: "操作人", value: record?.actorId || "—" },
    { label: "原因", value: record?.reason || "—" }
  ];
  return (
    <section className="wallet-adjustment-readback">
      <div className="wallet-readback-banner" data-status={operation.status}>
        <div className="wallet-readback-banner__main">
          <strong>
            {outcome === "succeeded" ? "余额操作已完成"
              : outcome === "failed" ? "余额操作被拒绝"
                : outcome === "needs_attention" ? "余额结果待所有者核对"
                  : "余额操作已提交，等待所有者确认"}
          </strong>
          <small>操作 ID {operation.operationId} · 当前状态：{operation.status}</small>
        </div>
        {settled ? null : (
          <div className="table-actions">
            <Button onClick={() => void wallet.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />刷新</Button>
            <Button busy={wallet.busy} color="primary" onClick={() => void wallet.reverify()} size="sm" variant="outline">重新核验</Button>
          </div>
        )}
      </div>
      <details className="wallet-readback-facts" open={settled ? false : true}>
        <summary>操作详情与证据引用</summary>
        <dl className="wallet-readback-grid">
          {facts.map((fact) => <div key={fact.label}><dt>{fact.label}</dt><dd>{fact.value}</dd></div>)}
        </dl>
      </details>
    </section>
  );
}

function WalletRecords({ wallet, tenantId }: { wallet: AdminWalletController; tenantId: string }) {
  const records = wallet.records.value?.available ? wallet.records.value.data.items : [];
  return (
    <section className="panel" data-slide="A-TEN-02">
      <div className="panel-title">
        <div><h3>余额操作记录</h3><span>{records.length ? `${records.length} 条` : ""}</span></div>
        <div className="table-actions">
          <Button onClick={() => void wallet.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button>
        </div>
      </div>
      <SourceState
        empty={records.length === 0}
        emptyDescription="当前没有该租户的余额操作记录。"
        emptyTitle="暂无余额操作记录"
        error={wallet.records.error}
        loading={wallet.records.loading}
        onRetry={() => void wallet.refresh()}
        source={wallet.records.value}
        unavailableTitle="余额操作记录暂不可用"
      >
        {() => (
          <div aria-label="余额操作记录" className="table-wrap" role="region" tabIndex={0}>
            <table className="ops-table admin-tenant-table">
              <thead><tr><th>操作 ID</th><th>类型</th><th>金额</th><th>结果</th><th>更新时间</th></tr></thead>
              <tbody>
                {records.map((record) => (
                  <tr key={record.id}>
                    <td><code className="account-subject-chip">{record.id}</code></td>
                    <td>{record.kind}</td>
                    <td>{formatUsdMicros(record.amountUSDMicros)}</td>
                    <td>
                      <Badge color={walletOutcomeTone(adminWalletRecordOutcome(record))}>
                        {walletOutcomeLabel(adminWalletRecordOutcome(record))}
                      </Badge>
                    </td>
                    <td>{formatDate(record.updatedAt, true)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </SourceState>
      <p className="account-read-only">记录来自 Gateway 所有者的钱包操作表，仅显示租户 {tenantId} 的记录。</p>
    </section>
  );
}
function AdminWalletModal({
  wallet,
  tenant,
  onClose
}: {
  wallet: AdminWalletController;
  tenant: AdminTenantDTO | null;
  onClose: () => void;
}) {
  const [form, setForm] = useState({
    kind: "recharge" as AdminWalletAdjustmentKind,
    amountUsd: "",
    reason: "",
    originalChargeOperationId: ""
  });
  const tenantId = tenant?.id || "";
  const updateForm = (field: keyof typeof form, value: string) => setForm((current) => ({ ...current, [field]: value }));
  // The owner's own records are read for the Tenant this modal addresses, so
  // the administrator never sees a balance change of another Tenant.
  useEffect(() => {
    if (!tenantId) return;
    void wallet.load(tenantId);
  }, [tenantId, wallet.load]);
  const amountMicros = usdAmountToMicros(form.amountUsd);
  const body = adminWalletAdjustmentBody(
    form.kind,
    amountMicros || "",
    form.reason,
    form.originalChargeOperationId
  );
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!tenant || !body) return;
    void wallet.submit(tenant.id, body);
  };
  const reset = () => {
    setForm({ kind: "recharge", amountUsd: "", reason: "", originalChargeOperationId: "" });
    onClose();
  };
  return (
    <Modal
      className="modal wallet-adjustment-modal"
      description={tenant ? `目标租户：${tenant.id}` : undefined}
      footer={<><Button disabled={wallet.busy} onClick={reset} variant="outline">关闭</Button>{wallet.operation ? null : <Button busy={wallet.busy} color="primary" disabled={!body} form="admin-wallet-adjustment-form" type="submit">确认操作</Button>}</>}
      onClose={reset}
      open={Boolean(tenant)}
      title="余额操作"
    >
      {tenant ? (
        <div data-slide="A-TEN-02">
          {wallet.operation ? null : (
            <form id="admin-wallet-adjustment-form" onSubmit={submit}>
              <div className="wallet-kind-picker">
                <span className="wallet-kind-picker__label">操作类型</span>
                <SegmentedControl
                  ariaLabel="操作类型"
                  block
                  onChange={(kind) => setForm((value) => ({ ...value, kind: kind as AdminWalletAdjustmentKind }))}
                  options={[{ value: "recharge", label: "充值" }, { value: "debit", label: "扣减" }, { value: "business_refund", label: "业务退款" }]}
                  value={form.kind}
                />
              </div>
              <div className="wallet-amount-row">
                <Field inputMode="decimal" label="金额（USD）" min="0.000001" onChange={(event) => updateForm("amountUsd", event.currentTarget.value)} required step="0.000001" type="number" value={form.amountUsd} />
              </div>
              <Field label="业务原因" maxLength={1024} multiline onChange={(event) => updateForm("reason", event.currentTarget.value)} required rows={3} value={form.reason} />
              {form.kind === "business_refund" ? <Field label="关联 operation ID" onChange={(event) => updateForm("originalChargeOperationId", event.currentTarget.value)} required value={form.originalChargeOperationId || ""} /> : null}
            </form>
          )}
          <WalletReadback wallet={wallet} />
          {tenantId ? <WalletRecords tenantId={tenantId} wallet={wallet} /> : null}
        </div>
      ) : null}
    </Modal>
  );
}

export function AdminTenantPage({
  controller,
  wallet
}: {
  controller: TenantLifecycleController;
  wallet: AdminWalletController;
}) {
  const [walletTenantId, setWalletTenantId] = useState("");
  const tenants = controller.tenants.value?.available ? controller.tenants.value.data.items : [];
  const nextCursor = controller.tenants.value?.available ? controller.tenants.value.data.nextCursor : undefined;
  const walletTenant = tenants.find((tenant) => tenant.id === walletTenantId) ?? null;
  return (
    <section className="admin-dashboard" data-slide="A-TEN-01">
      <section className="panel">
        <div className="panel-title">
          <div><h2>租户管理</h2><span>{tenants.length ? `${tenants.length} 个租户` : ""}</span></div>
          <div className="table-actions">
            <Button onClick={() => void controller.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button>
          </div>
        </div>
        {cloudIdentity ? (
          <SourceState
            empty={tenants.length === 0}
            emptyDescription="当前没有租户。"
            emptyTitle="暂无租户"
            error={controller.tenants.error}
            loading={controller.tenants.loading}
            onRetry={() => void controller.refresh()}
            source={controller.tenants.value}
            unavailableTitle="租户列表暂不可用"
          >
            {() => (
              <>
                <TenantTable controller={controller} onOpenWallet={(tenant) => setWalletTenantId(tenant.id)} tenants={tenants} wallet={wallet} />
                {nextCursor ? (
                  <div className="table-actions">
                    <Button onClick={() => void controller.loadMore()} size="sm" variant="outline">加载更多租户</Button>
                  </div>
                ) : null}
              </>
            )}
          </SourceState>
        ) : (
          <Alert
            color="info"
            description="当前构建直连 Control Plane，没有可以读取或停用租户的租户所有者。此处不提供任何替代路由。"
            title="租户管理仅在 Cloud 身份 Console 中可用"
          />
        )}
      </section>
      <AdminWalletModal onClose={() => setWalletTenantId("")} tenant={walletTenant} wallet={wallet} />
    </section>
  );
}
