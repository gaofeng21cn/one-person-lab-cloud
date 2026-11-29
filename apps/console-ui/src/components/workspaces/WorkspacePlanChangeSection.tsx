import { useId } from "react";

import type { ComputePlanDTO, OpenAPIPlanChange, StoragePlanDTO } from "../../api/dtos.ts";
import type { PlanChangeListStatus, PlanChangeNotice } from "../../app/use-workspace-plan-change.ts";
import type { WorkspaceSubscriptionPlans } from "../../app/use-workspace-subscription-plans.ts";
import { requestConfirm } from "../../app/confirm-dialog-store.ts";
import { formatWorkspaceTransactionAmount } from "../../app/workspace-experience-model.ts";
import {
  planChangeErrorText,
  presentPlanChangeChargeStatus,
  presentPlanChangeDeliveryOutcome,
  presentPlanChangeKind,
  presentPlanChangeResourceOutcome,
  presentPlanChangeStatus
} from "../../app/workspace-plan-change-model.ts";
import { formatDate } from "../../console-model.ts";
import { Alert, Badge, Button } from "../ui/index.ts";

type Props = {
  listStatus: PlanChangeListStatus;
  items: ReadonlyArray<OpenAPIPlanChange>;
  active: OpenAPIPlanChange | null;
  selected: OpenAPIPlanChange | null;
  selectedBusy: boolean;
  selectedError: string;
  cancelBusy: boolean;
  notice: PlanChangeNotice | null;
  catalog: WorkspaceSubscriptionPlans;
  onRefresh: () => void;
  onInspect: (planChangeId: string) => Promise<void>;
  onClearSelected: () => void;
  onCancelScheduled: (planChange: OpenAPIPlanChange, reason: string) => Promise<boolean>;
};

function findPlanName<T extends { id: string; name: string }>(
  source: { status: string; items?: ReadonlyArray<T> },
  id: string
): string {
  if (source.status !== "available" || !source.items) return id;
  const match = source.items.find((item) => item.id === id);
  return match?.name || id;
}

function formatTargetSummary(item: OpenAPIPlanChange, catalog: WorkspaceSubscriptionPlans): string {
  const compute = findPlanName<ComputePlanDTO>(catalog.compute, item.targetComputePlanId);
  const storage = findPlanName<StoragePlanDTO>(catalog.storage, item.targetStoragePlanId);
  return `${compute} / ${storage}`;
}

function formatChargeSummary(item: OpenAPIPlanChange): string {
  if (item.kind === "downgrade_next_period") {
    const nextPrice = item.nextPeriodChargeUSDMicros !== undefined
      ? `；下期 ${formatWorkspaceTransactionAmount(item.nextPeriodChargeUSDMicros)}`
      : "";
    return `本期 $0.00${nextPrice}`;
  }
  return `补差 ${formatWorkspaceTransactionAmount(item.chargeUSDMicros)}`;
}

export function WorkspacePlanChangeSection({
  listStatus,
  items,
  active,
  selected,
  selectedBusy,
  selectedError,
  cancelBusy,
  notice,
  catalog,
  onRefresh,
  onInspect,
  onClearSelected,
  onCancelScheduled
}: Props) {
  const historyHeadingId = useId();
  const captionId = useId();

  const handleCancelClick = async (item: OpenAPIPlanChange) => {
    const confirmed = await requestConfirm({
      title: "取消下期降配预约",
      description: `确认取消将于 ${formatDate(item.plannedEffectiveAt)} 生效的降配预约？取消后下个付费期将继续保持当前套餐，不影响本期已付权益。`,
      confirmLabel: "确认取消预约",
      cancelLabel: "保留预约"
    });
    if (!confirmed) return;
    await onCancelScheduled(item, "customer_requested");
  };

  if (listStatus === "loading") {
    return (
      <div className="workspace-plan-change-section" role="status">
        <span className="spinner" />正在读取套餐变更记录…
      </div>
    );
  }

  if (listStatus === "unavailable") {
    return (
      <div className="workspace-plan-change-section">
        {notice ? <div role="status"><Alert color={notice.tone} title={notice.text} /></div> : null}
        <Alert
          actions={<Button onClick={onRefresh} size="sm" type="button" variant="outline">重试</Button>}
          color="warning"
          description="暂时无法读取套餐变更记录，不影响当前订阅查看。"
          title="套餐变更记录暂不可用"
        />
      </div>
    );
  }

  if (listStatus === "forbidden" || listStatus === "unauthenticated") {
    return null;
  }

  if (!notice && !active && items.length === 0 && !selected && !selectedError) {
    return null;
  }

  return (
    <div className="workspace-plan-change-section">
      {notice ? <div role="status"><Alert color={notice.tone} title={notice.text} /></div> : null}

      {active ? (
        <section aria-label="当前套餐变更" className="plan-change-active-card">
          <div className="plan-change-active-card__header">
            <div>
              <h3>{presentPlanChangeKind(active.kind)}</h3>
              <p>目标配置：{formatTargetSummary(active, catalog)}</p>
            </div>
            <Badge color={presentPlanChangeStatus(active.status).tone}>
              {presentPlanChangeStatus(active.status).label}
            </Badge>
          </div>
          <dl className="data-list">
            <div>
              <dt>计划生效时间</dt>
              <dd>{formatDate(active.plannedEffectiveAt)}</dd>
            </div>
            <div>
              <dt>费用说明</dt>
              <dd>{formatChargeSummary(active)}（{presentPlanChangeChargeStatus(active.chargeStatus)}）</dd>
            </div>
            <div>
              <dt>资源状态</dt>
              <dd>{presentPlanChangeResourceOutcome(active.resourceOutcome)}</dd>
            </div>
            {active.errorCode || active.riskCode ? (
              <div>
                <dt>状态说明</dt>
                <dd>{planChangeErrorText(active.errorCode || active.riskCode)}</dd>
              </div>
            ) : null}
          </dl>
          <div className="workspace-actions">
            <Button
              busy={selectedBusy}
              onClick={() => void onInspect(active.id)}
              size="sm"
              type="button"
              variant="outline"
            >
              刷新状态
            </Button>
            {active.cancellable ? (
              <Button
                busy={cancelBusy}
                color="danger"
                onClick={() => void handleCancelClick(active)}
                size="sm"
                type="button"
                variant="outline"
              >
                取消预约降配
              </Button>
            ) : null}
          </div>
        </section>
      ) : null}

      {items.length > 0 ? (
        <div className="plan-change-history">
          <h3 id={historyHeadingId}>套餐变更记录</h3>
          <div
            aria-labelledby={historyHeadingId}
            className="plan-change-table-wrapper"
            role="region"
            tabIndex={0}
          >
            <table className="plan-change-table">
              <caption className="plan-change-table__caption" id={captionId}>套餐变更历史记录</caption>
              <thead>
                <tr>
                  <th scope="col">变更类型</th>
                  <th scope="col">目标方案</th>
                  <th scope="col">费用说明</th>
                  <th scope="col">状态</th>
                  <th scope="col">生效时间</th>
                  <th scope="col">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => {
                  const statusInfo = presentPlanChangeStatus(item.status);
                  return (
                    <tr key={item.id}>
                      <th scope="row">{presentPlanChangeKind(item.kind)}</th>
                      <td>{formatTargetSummary(item, catalog)}</td>
                      <td>{formatChargeSummary(item)}</td>
                      <td><Badge color={statusInfo.tone}>{statusInfo.label}</Badge></td>
                      <td>{formatDate(item.appliedAt || item.plannedEffectiveAt)}</td>
                      <td>
                        <div className="plan-change-table__actions">
                          <Button
                            busy={selectedBusy && selected?.id === item.id}
                            onClick={() => void onInspect(item.id)}
                            size="sm"
                            type="button"
                            variant="outline"
                          >
                            查看详情
                          </Button>
                          {item.cancellable ? (
                            <Button
                              busy={cancelBusy}
                              color="danger"
                              onClick={() => void handleCancelClick(item)}
                              size="sm"
                              type="button"
                              variant="outline"
                            >
                              取消预约
                            </Button>
                          ) : null}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      ) : null}

      {selectedError ? (
        <div role="status"><Alert color="danger" title={selectedError} /></div>
      ) : null}

      {selected ? (
        <section aria-label="套餐变更详情" className="plan-change-detail-card">
          <div className="plan-change-detail-card__header">
            <h4>变更单详情 · <code>{selected.id}</code></h4>
            <Button onClick={onClearSelected} size="sm" type="button" variant="ghost">收起详情</Button>
          </div>
          <dl className="data-list">
            <div><dt>变更类型</dt><dd>{presentPlanChangeKind(selected.kind)}</dd></div>
            <div><dt>当前状态</dt><dd>{presentPlanChangeStatus(selected.status).label}</dd></div>
            <div><dt>计费状态</dt><dd>{presentPlanChangeChargeStatus(selected.chargeStatus)}</dd></div>
            <div><dt>资源执行结果</dt><dd>{presentPlanChangeResourceOutcome(selected.resourceOutcome)}</dd></div>
            <div><dt>应用交付结果</dt><dd>{presentPlanChangeDeliveryOutcome(selected.deliveryOutcome)}</dd></div>
            {selected.errorCode ? (
              <div><dt>错误说明</dt><dd>{planChangeErrorText(selected.errorCode)}（<code>{selected.errorCode}</code>）</dd></div>
            ) : null}
            <div><dt>政策版本</dt><dd><code>{selected.policyVersion}</code></dd></div>
          </dl>
        </section>
      ) : null}
    </div>
  );
}
