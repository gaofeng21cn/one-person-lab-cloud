import { useEffect, useRef, useState } from "react";

import type { ApiError } from "../../api/console-api.ts";
import type { AuthSession } from "../../api/dtos.ts";
import { updateWorkspaceRenewalSettings } from "../../api/workspace-subscription-api.ts";
import { requestConfirm } from "../../app/confirm-dialog-store.ts";
import { renewalErrorCode } from "../../app/workspace-manual-renewal-model.ts";
import { formatDailyUsdPrice, formatWorkspaceTransactionAmount } from "../../app/workspace-experience-model.ts";
import { useWorkspaceManualRenewal } from "../../app/use-workspace-manual-renewal.ts";
import { useWorkspacePlanChange } from "../../app/use-workspace-plan-change.ts";
import { useWorkspaceSubscription } from "../../app/use-workspace-subscription.ts";
import { useWorkspaceSubscriptionPlans, type WorkspaceSubscriptionPlans } from "../../app/use-workspace-subscription-plans.ts";
import { formatDate } from "../../console-model.ts";
import { Alert, Badge, Button, Switch } from "../ui/index.ts";
import { WorkspacePlanChangeModal } from "./WorkspacePlanChangeModal.tsx";
import { WorkspacePlanChangeSection } from "./WorkspacePlanChangeSection.tsx";
import "./workspace-subscription.css";

type Props = {
  session: AuthSession | null;
  workspace: { id: string; computePlanId?: string; storagePlanId?: string; state?: string; status?: string };
  layout?: "detail" | "billing";
  plans?: WorkspaceSubscriptionPlans;
  onWorkspaceChanged?: () => void;
};

const statusLabels = { pending: "待确认", active: "生效中", expired: "已到期", terminated: "已终止" };
const renewalLabels = { manual: "手动续费", automatic: "自动续费" };
const provenanceLabels = { quoted: "已接受报价", legacy_import: "原订阅导入" };

function computeDescription(source: WorkspaceSubscriptionPlans["compute"], id?: string) {
  if (!id) return "套餐信息暂不可用";
  if (source.status === "loading") return "正在读取套餐信息…";
  if (source.status !== "available") return "套餐信息暂不可用";
  const matches = source.items.filter((plan) => plan?.id === id);
  const plan = matches.length === 1 ? matches[0] : undefined;
  if (!plan || typeof plan.name !== "string" || !plan.name.trim() || !Number.isSafeInteger(plan.vcpus) || plan.vcpus < 1 || !Number.isSafeInteger(plan.memoryMiB) || plan.memoryMiB < 1) return "套餐信息暂不可用";
  return `${plan.name} · ${plan.vcpus} 核 / ${plan.memoryMiB / 1024} GiB 内存`;
}

function storageDescription(source: WorkspaceSubscriptionPlans["storage"], id?: string) {
  if (!id) return "套餐信息暂不可用";
  if (source.status === "loading") return "正在读取套餐信息…";
  if (source.status !== "available") return "套餐信息暂不可用";
  const matches = source.items.filter((plan) => plan?.id === id);
  const plan = matches.length === 1 ? matches[0] : undefined;
  if (!plan || typeof plan.name !== "string" || !plan.name.trim() || !Number.isSafeInteger(plan.capacityGiB) || plan.capacityGiB < 1) return "套餐信息暂不可用";
  return `${plan.name} · ${plan.capacityGiB} GiB`;
}

export function WorkspaceSubscriptionPanel({ session, workspace, layout = "detail", plans, onWorkspaceChanged }: Props) {
  const read = useWorkspaceSubscription(session, workspace.id);
  const ownPlans = useWorkspaceSubscriptionPlans(session, plans === undefined);
  const catalog = plans ?? ownPlans;
  const renewal = useWorkspaceManualRenewal({
    session,
    workspaceId: workspace.id,
    computePlanId: workspace.computePlanId,
    storagePlanId: workspace.storagePlanId,
    mode: "renew",
    onRenewed: read.refresh
  });
  const revive = useWorkspaceManualRenewal({
    session,
    workspaceId: workspace.id,
    computePlanId: workspace.computePlanId,
    storagePlanId: workspace.storagePlanId,
    mode: "revive",
    onRenewed: () => {
      read.refresh();
      onWorkspaceChanged?.();
    }
  });
  const planChange = useWorkspacePlanChange({
    session,
    workspaceId: workspace.id,
    enabled: layout === "detail" && read.status === "available",
    onChanged: () => {
      read.refresh();
      onWorkspaceChanged?.();
    }
  });
  const [planChangeOpen, setPlanChangeOpen] = useState(false);
  const [settingsBusy, setSettingsBusy] = useState(false);
  const [settingsNotice, setSettingsNotice] = useState<{ tone: "info" | "danger"; text: string } | null>(null);
  const settingsGen = useRef(0);
  const scopeRef = useRef({ userId: session?.user.id || "", csrfToken: session?.csrfToken || "", workspaceId: workspace.id });
  scopeRef.current = { userId: session?.user.id || "", csrfToken: session?.csrfToken || "", workspaceId: workspace.id };
  useEffect(() => {
    settingsGen.current += 1;
    setSettingsBusy(false);
    setSettingsNotice(null);
    setPlanChangeOpen(false);
  }, [session?.csrfToken, session?.user.id, workspace.id]);

  const switchRenewalMode = async (targetMode: "manual" | "automatic", version: string) => {
    if (!session || settingsBusy || renewal.busy) return;
    const confirmed = await requestConfirm(
      targetMode === "automatic"
        ? {
            title: "开启自动续费",
            description: "开启后，系统将在当前付费期到期前按当前订阅方案自动扣费续期 1 个月，并记录自动续费授权。确认开启？",
            confirmLabel: "确认开启",
            cancelLabel: "取消"
          }
        : {
            title: "切换为手动续费",
            description: "切换为手动续费后，将取消自动续费授权，当前付费期到期后不再自动扣费。确认切换？",
            confirmLabel: "确认切换",
            cancelLabel: "取消"
          }
    );
    if (!confirmed) return;
    const attempt = ++settingsGen.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    const targetWorkspaceId = workspace.id;
    const owns = () => settingsGen.current === attempt
      && scopeRef.current.userId === userId
      && scopeRef.current.csrfToken === csrfToken
      && scopeRef.current.workspaceId === targetWorkspaceId;
    if (!owns()) return;
    setSettingsBusy(true);
    setSettingsNotice(null);
    try {
      await updateWorkspaceRenewalSettings(
        targetWorkspaceId,
        targetMode === "automatic"
          ? { renewalMode: "automatic", expectedRenewalSettingsVersion: version, automaticRenewalConsent: true }
          : { renewalMode: "manual", expectedRenewalSettingsVersion: version },
        csrfToken,
        `workspace-renewal-settings:${targetWorkspaceId}:${crypto.randomUUID()}`
      );
      if (!owns()) return;
      setSettingsBusy(false);
      setSettingsNotice({
        tone: "info",
        text: targetMode === "automatic" ? "已开启自动续费，订阅状态已刷新。" : "已切换为手动续费，订阅状态已刷新。"
      });
      read.refresh();
    } catch (error) {
      if (!owns()) return;
      setSettingsBusy(false);
      const code = renewalErrorCode(error);
      const httpStatus = (error as ApiError)?.status;
      if (code === "VERSION_CONFLICT" || code === "SUBSCRIPTION_VERSION_CONFLICT" || httpStatus === 409) {
        read.refresh();
        setSettingsNotice({ tone: "danger", text: "订阅设置版本已更新，已刷新最新订阅状态，请重试。" });
      } else if (httpStatus === 403) {
        setSettingsNotice({ tone: "danger", text: "仅租户所有者或管理员可更改续费设置。" });
      } else {
        setSettingsNotice({ tone: "danger", text: "更新续费设置失败，请稍后重试。" });
      }
    }
  };

  let content;
  if (read.status === "loading") content = <div className="source-loading" role="status"><span className="spinner" />正在读取订阅…</div>;
  else if (read.status === "unauthenticated") content = <p role="status">请先登录后查看订阅。</p>;
  else if (read.status === "forbidden") content = <p role="status">仅租户所有者或管理员可查看订阅与费用。</p>;
  else if (read.status === "absent") content = <p role="status">暂无订阅记录。</p>;
  else if (read.status === "unavailable") content = <Alert actions={<Button onClick={read.refresh} size="sm" variant="outline">重试读取订阅</Button>} color="danger" description="订阅暂不可用，请重试。" title="订阅暂不可用" />;
  else if (read.status === "available") {
    const subscription = read.subscription;
    const statusTone = subscription.status === "active" ? "success" : subscription.status === "pending" ? "warning" : subscription.status === "terminated" ? "danger" : "secondary";
    const workspaceLifecycle = workspace.state ?? workspace.status;
    const isServerlessCeiling = subscription.billingMode === "serverless_ceiling";
    const serverlessCustodyState = workspaceLifecycle === "stopped_hot" || workspaceLifecycle === "archiving" || workspaceLifecycle === "archived_cold" || workspaceLifecycle === "restoring";
    const canManualRenew = !isServerlessCeiling && !serverlessCustodyState && subscription.status === "active" && subscription.renewalMode === "manual" && Boolean(workspace.computePlanId && workspace.storagePlanId);
    const canReviveWorkspace = !isServerlessCeiling && !serverlessCustodyState && subscription.status === "expired" && workspaceLifecycle !== "deleted" && workspaceLifecycle !== "deleting" && Boolean(workspace.computePlanId && workspace.storagePlanId) && Boolean(session);
    const canResizePlan = !isServerlessCeiling && !serverlessCustodyState && layout === "detail" && subscription.status === "active" && Boolean(workspace.computePlanId && workspace.storagePlanId) && Boolean(session);
    const canToggleMode = !serverlessCustodyState && subscription.status === "active" && Boolean(session);
    const actionBusy = renewal.busy || revive.busy || settingsBusy || planChange.submitBusy || planChange.cancelBusy;
    const serverlessCeilingAmount = isServerlessCeiling && subscription.dailyUSDMicros && subscription.periodDays
      ? (BigInt(subscription.dailyUSDMicros) * BigInt(subscription.periodDays)).toString()
      : subscription.currentMonthlyUSDMicros;
    content = <>
      <dl className={layout === "detail" ? "data-list" : "workspace-primary-facts"}>
        <div><dt>计算方案</dt><dd>{computeDescription(catalog.compute, workspace.computePlanId)}</dd></div>
        <div><dt>存储方案</dt><dd>{storageDescription(catalog.storage, workspace.storagePlanId)}</dd></div>
        {isServerlessCeiling ? (
          <>
            <div><dt>日封顶单价</dt><dd>{subscription.dailyUSDMicros ? formatDailyUsdPrice(subscription.dailyUSDMicros) : "-"}</dd></div>
            <div><dt>{subscription.periodDays ? `${subscription.periodDays} 天封顶总额` : "周期封顶总额"}</dt><dd>{serverlessCeilingAmount === undefined ? "待核对" : formatWorkspaceTransactionAmount(serverlessCeilingAmount)}</dd></div>
          </>
        ) : (
          <div><dt>月度总价</dt><dd>{subscription.currentMonthlyUSDMicros === undefined ? "待核对" : formatWorkspaceTransactionAmount(subscription.currentMonthlyUSDMicros)}</dd></div>
        )}
        <div><dt>计费周期</dt><dd>{formatDate(subscription.currentPeriodStart)} 至 {formatDate(subscription.currentPeriodEnd)}</dd></div>
        <div><dt>订阅状态</dt><dd><Badge color={statusTone}>{statusLabels[subscription.status]}</Badge></dd></div>
        <div>
          <dt>续费方式</dt>
          <dd>
            {canToggleMode ? (
              <Switch
                ariaLabel="自动续费开关"
                busy={settingsBusy}
                checked={subscription.renewalMode === "automatic"}
                disabled={actionBusy}
                label={renewalLabels[subscription.renewalMode]}
                onChange={(next) => void switchRenewalMode(next ? "automatic" : "manual", subscription.renewalSettingsVersion)}
              />
            ) : renewalLabels[subscription.renewalMode]}
          </dd>
        </div>
      </dl>
      {canManualRenew || canReviveWorkspace || canResizePlan || canToggleMode ? (
        <div className="workspace-actions">
          {canManualRenew ? (
            <Button busy={renewal.busy} color="primary" disabled={actionBusy} onClick={() => void renewal.start()} size="sm">立即续费</Button>
          ) : null}
          {canReviveWorkspace ? (
            <Button busy={revive.busy} color="primary" disabled={actionBusy} onClick={() => void revive.start()} size="sm">续费并恢复运行</Button>
          ) : null}
          {canResizePlan ? (
            <Button
              disabled={actionBusy || planChange.active !== null}
              onClick={() => {
                planChange.clearQuote();
                setPlanChangeOpen(true);
              }}
              size="sm"
              title={planChange.active ? "存在未完成的套餐变更或已预约的下期降配" : undefined}
              type="button"
              variant="outline"
            >
              变更套餐
            </Button>
          ) : null}
          {canToggleMode ? (
            subscription.renewalMode === "manual" ? (
              <Button busy={settingsBusy} disabled={actionBusy} onClick={() => void switchRenewalMode("automatic", subscription.renewalSettingsVersion)} size="sm" variant="outline">开启自动续费</Button>
            ) : (
              <Button busy={settingsBusy} disabled={actionBusy} onClick={() => void switchRenewalMode("manual", subscription.renewalSettingsVersion)} size="sm" variant="outline">切换为手动续费</Button>
            )
          ) : null}
        </div>
      ) : null}
      {renewal.message ? <div role="status"><Alert color="info" title={renewal.message} /></div> : null}
      {revive.message ? <div role="status"><Alert color={revive.stage === "failed" ? "danger" : "info"} title={revive.message} /></div> : null}
      {settingsNotice ? <div role="status"><Alert color={settingsNotice.tone} title={settingsNotice.text} /></div> : null}
      {catalog.compute.status === "unavailable" || catalog.storage.status === "unavailable" ? <div className="workspace-actions"><Button onClick={catalog.refresh} size="sm" variant="outline">重试套餐信息</Button></div> : null}
      {layout === "detail" ? (
        <WorkspacePlanChangeSection
          active={planChange.active}
          cancelBusy={planChange.cancelBusy}
          catalog={catalog}
          items={planChange.items}
          listStatus={planChange.listStatus}
          notice={planChange.notice}
          onCancelScheduled={planChange.cancelScheduled}
          onClearSelected={planChange.clearSelected}
          onInspect={planChange.inspectPlanChange}
          onRefresh={planChange.refresh}
          selected={planChange.selected}
          selectedBusy={planChange.selectedBusy}
          selectedError={planChange.selectedError}
        />
      ) : null}
      {layout === "detail" && workspace.computePlanId && workspace.storagePlanId ? (
        <WorkspacePlanChangeModal
          catalog={catalog}
          currentComputePlanId={workspace.computePlanId}
          currentStoragePlanId={workspace.storagePlanId}
          onApplyQuote={planChange.applyQuote}
          onClearQuote={planChange.clearQuote}
          onClose={() => setPlanChangeOpen(false)}
          onRequestQuote={planChange.requestQuote}
          open={planChangeOpen}
          quote={planChange.quote}
          quoteBusy={planChange.quoteBusy}
          quoteError={planChange.quoteError}
          submitBusy={planChange.submitBusy}
        />
      ) : null}
      <details className="workspace-technical-details workspace-subscription-details">
        <summary>订阅技术详情</summary>
        <dl className="data-list">
          <div><dt>计算方案 ID</dt><dd><code>{workspace.computePlanId || "未提供"}</code></dd></div>
          <div><dt>存储方案 ID</dt><dd><code>{workspace.storagePlanId || "未提供"}</code></dd></div>
          <div><dt>价格政策版本</dt><dd><code>{subscription.currentPricePolicyVersionId || "待核对"}</code></dd></div>
          <div><dt>订阅来源</dt><dd>{provenanceLabels[subscription.provenance]}（<code>{subscription.provenance}</code>）</dd></div>
        </dl>
      </details>
    </>;
  }
  return <section aria-label="工作空间订阅" className={layout === "detail" ? "panel workspace-subscription-panel" : "workspace-subscription-panel"}>
    {layout === "detail" ? <div className="panel-title"><h2>订阅与费用</h2>{read.status !== "forbidden" && read.status !== "unauthenticated" ? <Button onClick={read.refresh} size="sm" variant="outline">刷新订阅</Button> : null}</div> : null}
    {content}
    {layout === "billing" && (read.status === "available" || read.status === "absent") ? <div className="workspace-actions"><Button onClick={read.refresh} size="sm" variant="outline">刷新订阅</Button></div> : null}
  </section>;
}
