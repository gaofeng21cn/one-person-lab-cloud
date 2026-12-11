import {
  AlertCircle, ChevronLeft, LockKeyhole, RefreshCw
} from "lucide-react";
import { RadioGroup } from "@openai/apps-sdk-ui/components/RadioGroup";

import type { WorkspaceLaunchController } from "../../app/console-controller-types.ts";
import { isAgentLaunchSurface } from "../../app/workspace-launch-controller-model.ts";
import type { AgentWorkspaceLaunchController } from "../../app/use-workspace-launch-controller.ts";
import {
  computeServerlessCeilingMicros,
  formatDailyUsdPrice,
  presentServerlessTierMeta,
  presentWorkspaceApplicationAvailability,
  presentWorkspaceLaunchStage,
  presentWorkspaceOperationStatus,
  presentWorkspaceResourceReadiness
} from "../../app/workspace-experience-model.ts";
import { resizeInterruptionText } from "../../app/workspace-plan-change-model.ts";
import { Alert, Badge, Button, Checkbox, Field, InfoPopover, SegmentedControl } from "../ui/index.ts";
import { formatRuntimeVersionOptionLabel } from "../../api/runtime-version-sort.ts";
import { formatDate, formatUsdMicros } from "../../console-model.ts";

function launchInterruptionText(value: string): string {
  switch (value) {
    case "none":
    case "brief_runtime_restart":
    case "restart_required":
      return resizeInterruptionText(value);
    case "none_before_execution":
      return "当前未触发变更中断，可执行开通。";
    case "none_before_period_update":
      return "周期更新前不影响当前运行。";
    case "resume_from_suspended":
      return "将从暂停状态恢复运行。";
    default:
      return value;
  }
}

function presentQuoteLineDescription(kind: string | undefined, description: string | undefined): string {
  const raw = description ?? "";
  const normalized = raw.trim().toLowerCase();
  switch (normalized) {
    case "compute monthly":
      return "计算资源（按月）";
    case "storage monthly":
      return "存储资源（按月）";
    case "product monthly":
      return "应用与服务（按月）";
    case "compute ceiling period":
      return "计算封顶周期费用";
    case "storage ceiling period":
      return "存储封顶周期费用";
    case "product ceiling period":
      return "应用与服务封顶周期费用";
    case "upgrade prorated supplement":
      return "升级差额补缴";
    default:
      if (normalized.endsWith(" ceiling period")) {
        if (kind === "compute") return "计算封顶周期费用";
        if (kind === "storage") return "存储封顶周期费用";
        if (kind === "product") return "应用与服务封顶周期费用";
      }
      return raw;
  }
}

function presentPolicyTerms(terms: string | undefined): string {
  const raw = terms ?? "";
  const normalized = raw.trim().toLowerCase();
  if (normalized === "data destroyed after confirmed deletion" || normalized === "data destroyed after confirmed deletion.") {
    return "确认删除后销毁工作空间数据。";
  }
  return raw;
}

function WorkspaceLaunchSteps({ current }: { current: "configure" | "confirm" | "operation" }) {
  const steps = [
    ["configure", "选择配置"],
    ["confirm", "核对订单"],
    ["operation", "开通进度"]
  ] as const;
  return (
    <ol aria-label="工作空间开通步骤" className="workspace-launch-steps">
      {steps.map(([step, label], index) => (
        <li aria-current={current === step ? "step" : undefined} className={current === step ? "active" : ""} key={step}>
          <span>{index + 1}</span><strong>{label}</strong>
        </li>
      ))}
    </ol>
  );
}


function AgentLaunchPage({
  controller,
  onBack,
  onRefresh
}: {
  controller: AgentWorkspaceLaunchController;
  onBack: () => void;
  onRefresh: () => Promise<void>;
}) {
  const version = controller.agentCapabilityVersions.find((item) => item.id === controller.agentCapabilityVersionId);
  const release = controller.agentRuntimeVersions.find((item) => item.id === controller.agentRuntimeVersionId);
  const isDefaultApp = controller.agentApplicationKind === "opl_app";
  const compute = controller.agentComputePlans.find((item) => item.id === controller.agentComputePlanId);
  const storage = controller.agentStoragePlans.find((item) => item.id === controller.agentStoragePlanId);
  const offer = compute?.workspaceOffers?.find((item) => item.storagePlanId === controller.agentStoragePlanId);
  const isServerlessOffer = compute?.billingMode === "serverless_ceiling" && Boolean(offer?.dailyUSDMicros);
  const effectivePeriodDays = isServerlessOffer
    ? (controller.agentPeriodDays ?? (offer?.allowedPeriodDays?.includes(30) ? 30 : offer?.allowedPeriodDays?.at(-1)) ?? 30)
    : undefined;
  const offerTotalMicros = offer
    ? (isServerlessOffer && offer.dailyUSDMicros && effectivePeriodDays !== undefined
      ? (computeServerlessCeilingMicros(offer.dailyUSDMicros, effectivePeriodDays) || offer.monthlyUSDMicros)
      : offer.monthlyUSDMicros)
    : null;
  const quote = controller.agentQuote;
  const operation = controller.agentOperation;
  const operationDone = operation && ["succeeded", "failed", "needs_attention", "cancelled"].includes(operation.status);
  const canOpen = Boolean(controller.agentAccess?.url);
  const modelFor = (id: string) => controller.agentModels.find((model) => model.id === id)?.name || id;

  if (controller.agentRecoveryPending && !operation) {
    return <section className="workspace-launch-page" data-slide="C-WS-04">
      <Button className="workspace-launch-back" onClick={onBack} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />返回工作空间列表</Button>
      <Alert color="warning" title="正在核对原开通请求" description={controller.agentRecoveryActionable ? "上次请求可能已被接受。只能使用原报价和原请求继续核对，请勿重新开通。" : "原开通请求需由提交账户核对，请返回原账户；当前账户不能重复开通。"} actions={controller.agentRecoveryActionable ? <Button busy={controller.agentBusy} onClick={() => void controller.retryAgentLaunch()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />核对原请求</Button> : undefined} />
    </section>;
  }

  if (operation) {
    return (
      <section className="workspace-launch-page" data-slide="C-WS-04">
        <Button className="workspace-launch-back" onClick={onBack} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />返回工作空间列表</Button>
        <WorkspaceLaunchSteps current="operation" />
        <div className="workspace-launch-layout workspace-launch-layout--operation">
          <section className="launch-operation">
            <div className="launch-operation-head"><div><h2>{operation.status === "succeeded" && canOpen ? "工作空间已就绪" : operation.status === "succeeded" ? "正在完成开通" : operation.status === "needs_attention" ? "需要管理员处理" : operation.status === "failed" ? "工作空间开通失败" : operation.status === "cancelled" ? "工作空间开通已取消" : "正在开通工作空间"}</h2><p>{operation.status === "succeeded" && canOpen ? "现在可以打开使用；后台订单同步与最终确认将在片刻内完成。" : operation.status === "succeeded" ? "正在同步订单与应用状态，请刷新查看进度，暂勿重复提交。" : operation.status === "needs_attention" ? "本次开通需要管理员核实，请勿重复提交。" : operation.status === "failed" ? "开通未完成，请联系管理员查看原因。" : operation.status === "cancelled" ? "该次开通已取消，可重新配置并新建工作空间。" : "正在准备资源并部署应用。"}</p></div></div>
            <details className="launch-diagnostic"><summary>技术详情</summary><dl className="operation-readback"><div><dt>操作编号</dt><dd>{operation.operationId}</dd></div><div><dt>阶段</dt><dd>{presentWorkspaceLaunchStage(operation.stage).label}</dd></div><div><dt>状态</dt><dd>{presentWorkspaceOperationStatus(operation.status, canOpen)}</dd></div></dl></details>
            {controller.agentPollIssue === "unknown" ? <Alert color="warning" title="进度同步中" description="暂时无法获取最新进度，请勿重复提交；稍后刷新即可继续查看。" /> : null}
            {controller.agentPollIssue === "timeout" ? <Alert color="warning" title="仍在处理中" description="处理时间较长，请稍后刷新查看进度。" /> : null}
            {controller.agentWorkspace ? <details className="launch-diagnostic"><summary>工作空间详情</summary><dl className="operation-readback"><div><dt>工作空间</dt><dd>{controller.agentWorkspace.name}</dd></div><div><dt>资源</dt><dd>{presentWorkspaceResourceReadiness(controller.agentWorkspace.resourceReadiness)}</dd></div><div><dt>应用</dt><dd>{presentWorkspaceApplicationAvailability(controller.agentWorkspace.applicationAvailability)}</dd></div><div><dt>订单状态</dt><dd>{presentWorkspaceOperationStatus(operation.status, canOpen)}</dd></div></dl></details> : null}
            <div className="launch-operation-actions">
              {canOpen ? <Button color="primary" onClick={controller.openAgentWorkspace}>打开应用</Button> : null}
              {operation.status === "cancelled" || operation.status === "failed" ? <Button color="primary" onClick={controller.startAnotherAgentLaunch}>重新配置工作空间</Button> : null}
              {operation.status === "succeeded" && canOpen ? <Button onClick={controller.startAnotherAgentLaunch} variant="outline">创建另一个工作空间</Button> : null}
              {operation.status !== "cancelled" ? <Button onClick={() => void onRefresh()} variant="outline"><RefreshCw aria-hidden size={16} />刷新状态</Button> : null}
              {operationDone && !canOpen && operation.status !== "cancelled" && operation.status !== "failed" ? <span className="inline-error">应用入口仍在准备中，请稍后刷新。</span> : null}
            </div>
          </section>
          <aside className="workspace-order-summary"><header><span>订单与资源</span><strong>{controller.agentWorkspace?.name || controller.launchName || "工作空间"}</strong></header><dl className="workspace-order-summary__facts"><div><dt>报价</dt><dd>{quote ? formatUsdMicros(quote.totalUSDMicros) : "读取中"}</dd></div><div><dt>套餐</dt><dd>{compute?.name || "暂不可用"} / {storage?.name || "暂不可用"}</dd></div><div><dt>应用来源</dt><dd>{isDefaultApp ? `默认应用 · ${release?.versionLabel || release?.name || "暂不可用"}` : `自定义智能体 · ${version?.versionLabel || "暂不可用"}`}</dd></div><div><dt>模型</dt><dd>{isDefaultApp ? "应用内置配置" : (quote?.modelSelections.map((selection) => `${selection.slot}: ${modelFor(selection.modelId)}`).join("、") || "暂不可用")}</dd></div></dl></aside>
        </div>
      </section>
    );
  }

  if (controller.agentWorkspaceRestricted) {
    return (
      <section className="workspace-launch-page" data-slide="C-WS-02">
        <Button className="workspace-launch-back" onClick={onBack} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />返回工作空间列表</Button>
        <section className="panel">
          <div className="source-notice" data-notice-kind="permission" role="status">
            <span className="source-notice__icon" aria-hidden="true"><LockKeyhole size={20} /></span>
            <h3>工作空间尚未开通</h3>
            <p>当前账号尚未开通工作空间白名单，暂无法新建工作空间，请联系管理员；OPL Gateway 与 API 余额仍可正常使用。</p>
            <div className="source-notice__action"><Button onClick={onBack} size="sm" variant="outline">返回工作空间列表</Button></div>
          </div>
        </section>
      </section>
    );
  }

  return (
    <section className="workspace-launch-page workspace-launch-page--native" data-slide={controller.agentStep === "quote" ? "C-WS-03" : "C-WS-02"}>
      <Button className="workspace-launch-back" onClick={onBack} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />返回工作空间列表</Button>
      <WorkspaceLaunchSteps current={controller.agentStep === "quote" ? "confirm" : "configure"} />
      {controller.agentSourceLoading ? <div className="source-loading" aria-live="polite"><span className="spinner" />正在加载应用与套餐</div> : null}
      {controller.agentSourceError ? <>
        <Alert color="warning" title="开通入口暂不可用" description="无法读取套餐，请稍后重试。" actions={<Button onClick={() => void onRefresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={14} />重试</Button>} />
        <details className="launch-diagnostic"><summary>技术详情</summary><p>{controller.agentSourceError}</p></details>
      </> : null}
      {controller.agentStep === "quote" && quote ? (
        <div className="workspace-launch-layout">
          <section className="workspace-launch-review">
            <header><h2>确认订单</h2></header>
            <dl className="launch-confirm-list">
              <div><dt>{isDefaultApp ? "应用版本" : "智能体版本"}</dt><dd>{isDefaultApp ? (release?.versionLabel || release?.name || release?.id) : (version?.versionLabel || version?.id)}</dd></div>
              <div><dt>工作空间套餐</dt><dd>{compute?.name}</dd></div>
              {compute?.region ? <div><dt>部署地域</dt><dd><code>{compute.region}</code></dd></div> : null}
              <div><dt>包含存储</dt><dd>{offer ? `${offer.storageCapacityGiB} GiB` : "待核对"}</dd></div>
              <div><dt>模型</dt><dd>{isDefaultApp ? "应用内置配置" : quote.modelSelections.map((selection) => `${selection.slot}: ${modelFor(selection.modelId)}`).join("、") || "无需配置"}</dd></div>
              <div><dt>计费周期</dt><dd>{quote.periodDays ? `${quote.periodDays} 天封顶（${formatDate(quote.periodStart)} 至 ${formatDate(quote.periodEnd)}）` : `${formatDate(quote.periodStart)} 至 ${formatDate(quote.periodEnd)}`}</dd></div>
              {quote.dailyUSDMicros ? <div><dt>日封顶单价</dt><dd>{formatDailyUsdPrice(quote.dailyUSDMicros)}</dd></div> : null}
              <div><dt>报价有效至</dt><dd>{formatDate(quote.expiresAt, true)}</dd></div>
            </dl>
            <div className="workspace-launch-terms"><p>{presentPolicyTerms(quote.refundTerms)}</p><p>{presentPolicyTerms(quote.retentionTerms)}</p>{quote.expectedInterruption ? <p>{launchInterruptionText(quote.expectedInterruption)}</p> : null}</div>
            {controller.agentPayerWallet && BigInt(controller.agentPayerWallet.balanceUSDMicros) < BigInt(quote.totalUSDMicros) ? <Alert color="warning" title="可用余额不足" description="当前可用余额不足以支付本次费用，请联系管理员充值后重新获取报价。" /> : null}
            <div className="launch-confirm-check"><Checkbox checked={controller.agentConfirmed} label="我确认以上配置、费用与数据政策，同意开通工作空间。" onChange={controller.setAgentConfirmed} /></div>
            <footer><Button onClick={() => { controller.setLaunchStep("configure"); controller.setAgentConfirmed(false); }} variant="outline">返回修改</Button></footer>
          </section>
          <aside className="workspace-order-summary">
            <header><span>本次应付</span><strong>{formatUsdMicros(quote.totalUSDMicros)}</strong></header>
            <dl className="workspace-order-summary__facts">
              {quote.lineItems.map((item) => <div key={`${item.kind}:${item.description}`}><dt>{presentQuoteLineDescription(item.kind, item.description)}</dt><dd>{formatUsdMicros(item.amountUSDMicros)}</dd></div>)}
              <div><dt>当前可用余额</dt><dd>{controller.agentPayerWallet ? formatUsdMicros(controller.agentPayerWallet.balanceUSDMicros) : "暂不可用"}</dd></div>
            </dl>
            <div className="workspace-order-summary__action"><Button busy={controller.agentBusy} color="primary" disabled={!controller.agentConfirmed || !controller.agentPayerWallet || BigInt(controller.agentPayerWallet.balanceUSDMicros) < BigInt(quote.totalUSDMicros)} onClick={() => void controller.submitAgentLaunch()}>确认并开通工作空间</Button></div>
          </aside>
        </div>
      ) : (
        <div className="workspace-launch-layout">
          <section className="workspace-launch-config">
            <header><h2>新建工作空间</h2></header>
            <Field label="工作空间名称" maxLength={256} onChange={(event) => controller.setLaunchName(event.currentTarget.value)} placeholder="例如：研究助手" required value={controller.launchName} />
            <fieldset><legend>应用</legend>
              <RadioGroup<"opl_app" | "agent"> aria-label="应用" className="workspace-application-options" direction="row" name="agent-application-kind" onChange={controller.setAgentApplicationKind} value={controller.agentApplicationKind}>
                <RadioGroup.Item block value="opl_app">OPL App</RadioGroup.Item>
                <RadioGroup.Item block value="agent">已构建智能体</RadioGroup.Item>
              </RadioGroup>
              <p className="workspace-launch-note">
                {isDefaultApp
                  ? "OPL App：开箱即用的云端工作环境，内置常用工具与模型接入。"
                  : "已构建智能体：将你在「我的智能体」上传并获批的专属智能体部署为独立工作空间。"}
              </p>
            </fieldset>
            {isDefaultApp ? controller.agentReadLoading.app ? <p className="workspace-launch-note" role="status">正在读取应用…</p> : controller.agentReadErrors.app ? <Alert color="warning" title="应用目录暂不可用" description="请刷新后重试。" /> : controller.agentRuntimeVersions.length > 1 ? <details className="launch-diagnostic"><summary>应用版本 · {release?.versionLabel || release?.name}</summary>
              <select aria-label="应用版本" className="console-native-select" onChange={(event) => controller.setAgentRuntimeVersionId(event.currentTarget.value)} value={controller.agentRuntimeVersionId}>
                {controller.agentRuntimeVersions.map((item) => <option key={item.id} value={item.id}>{formatRuntimeVersionOptionLabel(item)}</option>)}
              </select>
            </details> : !controller.agentSourceLoading && !release ? <p className="workspace-launch-note">暂无可用应用，请联系管理员。</p> : null : <fieldset><legend>智能体版本</legend>
              {controller.agentReadLoading.agent ? <p className="workspace-launch-note" role="status">正在读取智能体…</p> : controller.agentReadErrors.agent ? <Alert color="warning" title="智能体目录暂不可用" description="请刷新后重试。" /> : <>
                <select aria-label="智能体版本" className="console-native-select" disabled={!controller.agentCapabilityVersions.length} onChange={(event) => controller.setAgentCapabilityVersionId(event.currentTarget.value)} value={controller.agentCapabilityVersionId}>
                  <option value="">请选择智能体</option>{controller.agentCapabilityVersions.map((item) => <option key={item.id} value={item.id}>{item.versionLabel}</option>)}
                </select>
                {!controller.agentReadLoading.agent && !controller.agentCapabilityVersions.length ? <p className="workspace-launch-note">还没有可用智能体。<a href="/console/publisher" onClick={(event) => { if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return; event.preventDefault(); window.history.pushState(null, "", "/console/publisher"); window.dispatchEvent(new PopStateEvent("popstate")); }}>前往上传智能体</a></p> : null}
              </>}
            </fieldset>}
            <fieldset><legend>工作空间套餐</legend>
              <RadioGroup<string> aria-label="工作空间套餐" className="workspace-plan-list workspace-native-plans" direction="col" name="agent-workspace-plan" onChange={(key) => {
                const choice = controller.agentComputePlans.flatMap((plan) => (plan.workspaceOffers ?? []).map((item) => ({ plan, item }))).find(({ item }) => item.pricePolicyVersionId === key);
                if (choice) controller.setAgentWorkspaceOffer(choice.plan.id, choice.item.storagePlanId);
              }} value={offer?.pricePolicyVersionId || ""}>
                {controller.agentComputePlans.flatMap((item) => item.workspaceOffers?.length ? item.workspaceOffers.map((included) => {
                  const isServerlessPlan = item.billingMode === "serverless_ceiling" && Boolean(included.dailyUSDMicros);
                  const tierMeta = isServerlessPlan ? presentServerlessTierMeta(item) : null;
                  const cardPeriodDays = isServerlessPlan
                    ? (item.id === controller.agentComputePlanId && included.storagePlanId === controller.agentStoragePlanId && effectivePeriodDays
                      ? effectivePeriodDays
                      : (included.allowedPeriodDays?.includes(30) ? 30 : (included.allowedPeriodDays?.at(-1) ?? 30)))
                    : undefined;
                  const cardCeilingMicros = isServerlessPlan && included.dailyUSDMicros && cardPeriodDays
                    ? (computeServerlessCeilingMicros(included.dailyUSDMicros, cardPeriodDays) || included.monthlyUSDMicros)
                    : included.monthlyUSDMicros;
                  return <RadioGroup.Item block key={included.pricePolicyVersionId} value={included.pricePolicyVersionId}>
                    <span className="workspace-native-plan">
                      <span>
                        <span className="workspace-native-plan__headline">
                          <strong>{tierMeta ? tierMeta.title : item.name}</strong>
                          {tierMeta ? <Badge color={tierMeta.badge === "Ultra" ? "info" : "secondary"}>{tierMeta.badge}</Badge> : null}
                        </span>
                        <small>
                          {tierMeta
                            ? `${tierMeta.subtitle} · 一体化含 ${included.storageCapacityGiB} GiB 高速存储`
                            : `${item.vcpus} 核 · ${item.memoryMiB / 1024} GiB · 含 ${included.storageCapacityGiB} GiB 存储`}
                        </small>
                      </span>
                      <span className="workspace-native-plan__price">
                        {isServerlessPlan && included.dailyUSDMicros ? (
                          <>
                            <strong>{formatDailyUsdPrice(included.dailyUSDMicros)}</strong>
                            <small>{cardPeriodDays} 天封顶 {formatUsdMicros(cardCeilingMicros)}</small>
                          </>
                        ) : (
                          <>
                            {formatUsdMicros(included.monthlyUSDMicros)}<small> / 月</small>
                          </>
                        )}
                      </span>
                    </span>
                  </RadioGroup.Item>;
                }) : [<RadioGroup.Item block disabled key={item.id} value={`unpriced:${item.id}`}>
                  <span className="workspace-native-plan"><span><strong>{item.name}</strong><small>{item.vcpus} 核 · {item.memoryMiB / 1024} GiB</small></span><span className="workspace-native-plan__price"><small>套餐待配置</small></span></span>
                </RadioGroup.Item>])}
              </RadioGroup>
              {isServerlessOffer && offer?.allowedPeriodDays && offer.allowedPeriodDays.length > 1 && effectivePeriodDays !== undefined ? (
                <div className="workspace-period-selector">
                  <span>封顶周期</span>
                  <SegmentedControl<string>
                    ariaLabel="选择封顶周期天数"
                    onChange={(value) => controller.setAgentPeriodDays(Number(value))}
                    options={offer.allowedPeriodDays.map((days) => ({
                      value: String(days),
                      label: `${days} 天封顶`
                    }))}
                    value={String(effectivePeriodDays)}
                  />
                </div>
              ) : null}
              {isServerlessOffer ? (
                <div className="inspector-capability-row__title">
                  <small className="workspace-launch-note">算力与存储一体化交付 · 7×24 常驻运行 · 关机按整天退费</small>
                  <InfoPopover label="计费与数据托管规则" title="计费与数据托管">
                    <p>套餐已含高速存储，无需单独选购磁盘。</p>
                    <p>运行期间 7×24 在线不自动休眠；手动关机按整天退还剩余费用，热数据保留 24 小时后自动转入 90 天免费冷归档。</p>
                  </InfoPopover>
                </div>
              ) : null}
              {!controller.agentSourceLoading && !controller.agentComputePlans.length && !controller.agentSourceError ? <p className="workspace-launch-note">暂无可用套餐，请联系管理员。</p> : null}
            </fieldset>
            {!isDefaultApp && controller.agentReadErrors.models && version?.modelRequirements.length ? <Alert color="warning" title="模型目录暂不可用" description="请刷新后重试。" /> : null}
            {!isDefaultApp && version?.modelRequirements.map((requirement) => <fieldset key={requirement.slot}><legend>{requirement.slot}{requirement.required ? "（必选）" : "（可选）"}</legend><select aria-label={requirement.slot} className="console-native-select" onChange={(event) => controller.setAgentModelSelection(requirement.slot, event.currentTarget.value)} value={controller.agentModelSelections[requirement.slot] || ""}><option value="">请选择模型</option>{controller.agentModels.filter((model) => requirement.allowedModelIds.includes(model.id)).map((model) => <option key={model.id} value={model.id}>{model.name}</option>)}</select></fieldset>)}
          </section>
          <aside className="workspace-order-summary">
            <header><strong>{isDefaultApp ? (release?.name || "OPL App") : (version?.versionLabel || "未选择智能体")}</strong>{isDefaultApp && release?.versionLabel ? <span>版本 {release.versionLabel}</span> : null}</header>
            <dl className="workspace-order-summary__facts"><div><dt>套餐</dt><dd>{compute?.name || "未选择"}</dd></div>{compute?.region ? <div><dt>部署地域</dt><dd><code>{compute.region}</code></dd></div> : null}<div><dt>包含存储</dt><dd>{offer ? `${offer.storageCapacityGiB} GiB` : "未选择"}</dd></div>{isServerlessOffer && offer?.dailyUSDMicros ? <div><dt>日封顶单价</dt><dd>{formatDailyUsdPrice(offer.dailyUSDMicros)}</dd></div> : null}<div><dt>{isServerlessOffer ? `${effectivePeriodDays ?? 30} 天封顶合计` : "每月合计"}</dt><dd>{offerTotalMicros ? formatUsdMicros(offerTotalMicros) : "未选择"}</dd></div><div><dt>可用余额</dt><dd>{controller.agentPayerWallet ? formatUsdMicros(controller.agentPayerWallet.balanceUSDMicros) : controller.agentReadLoading.wallet ? "读取中" : "暂不可用"}</dd></div></dl>
            {controller.agentReadErrors.wallet ? <p className="workspace-launch-note" role="status">可用余额暂不可用，请刷新后重试。</p> : null}
            {controller.agentPayerWallet && offerTotalMicros && BigInt(controller.agentPayerWallet.balanceUSDMicros) < BigInt(offerTotalMicros) ? (
              <Alert color="info" description="你仍可先查看精确报价，确认下单前请联系管理员充值。" title={isServerlessOffer ? "当前可用余额低于所选套餐封顶费用" : "当前可用余额低于所选套餐月费"} />
            ) : controller.agentPayerWallet && BigInt(controller.agentPayerWallet.balanceUSDMicros) <= 0n ? (
              <Alert color="info" description="你仍可先查看精确报价，确认下单前请联系管理员充值。" title="当前可用余额为 $0.00" />
            ) : null}
            <div className="workspace-order-summary__action"><Button busy={controller.agentBusy} color="primary" disabled={!controller.agentCanQuote} onClick={controller.reviewAgentLaunch}>查看报价</Button></div>
          </aside>
        </div>
      )}
    </section>
  );
}

export function WorkspaceLaunchPage({
  controller,
  onBack,
  onRefresh
}: {
  controller: WorkspaceLaunchController;
  onBack: () => void;
  onRefresh: () => Promise<void>;
}) {
  const agentController = controller as WorkspaceLaunchController & Partial<AgentWorkspaceLaunchController>;
  if (isAgentLaunchSurface(agentController)) {
    return <AgentLaunchPage controller={agentController as AgentWorkspaceLaunchController} onBack={onBack} onRefresh={onRefresh} />;
  }

  return (
    <section className="workspace-launch-page workspace-launch-page--retired" data-slide="C-WS-02" data-testid="workspace-launch-retired">
      <Button className="workspace-launch-back" onClick={onBack} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />返回工作空间列表</Button>
      <section className="panel workspace-launch-retired-panel">
        <div className="panel-title"><div><h2>新建工作空间</h2><span>历史入口状态说明</span></div></div>
        <div className="source-notice" data-notice-kind="info" role="status">
          <span className="source-notice__icon" aria-hidden="true"><AlertCircle size={20} /></span>
          <h3>该购买入口已停用</h3>
          <p>请使用新版 Cloud 控制台购买工作空间。历史订单仍由原服务保留，可通过历史工作空间和运维页面查看与核对。</p>
          <div className="source-notice__action"><Button onClick={onBack} size="sm" variant="outline">返回工作空间列表</Button></div>
        </div>
      </section>
    </section>
  );
}
