import { Archive, Download, Play, Power, RefreshCw, ShieldCheck } from "lucide-react";

import type { AuthSession, WorkspaceDTO } from "../../api/dtos.ts";
import { useWorkspaceServerlessLifecycle } from "../../app/use-workspace-serverless-lifecycle.ts";
import {
  formatArchiveSizeBytes,
  formatDailyUsdPrice,
  presentServerlessCustodyBanner,
  presentWorkspaceOperationStatus
} from "../../app/workspace-experience-model.ts";
import { formatDate, formatUsdMicros } from "../../console-model.ts";
import { Alert, Badge, Button, Modal, SegmentedControl } from "../ui/index.ts";

const LIFECYCLE_CUSTODY_STATES = new Set(["stopped_hot", "archiving", "archived_cold", "restoring"]);

export function WorkspaceServerlessLifecyclePanel({
  session,
  workspace,
  onWorkspaceChanged,
  onRefresh
}: {
  session: AuthSession | null;
  workspace: WorkspaceDTO;
  onWorkspaceChanged: () => Promise<void> | void;
  onRefresh: () => Promise<void>;
}) {
  const shouldRender = workspace.billingMode === "serverless_ceiling" || LIFECYCLE_CUSTODY_STATES.has(workspace.state);
  const lifecycle = useWorkspaceServerlessLifecycle({ session, workspace, onWorkspaceChanged });
  const banner = presentServerlessCustodyBanner(workspace);

  if (!shouldRender || !banner) return null;

  const busy = lifecycle.actionBusy || lifecycle.downloadBusy;
  const opActive = lifecycle.operation && !["succeeded", "failed", "needs_attention", "cancelled"].includes(lifecycle.operation.status);
  const canOperate = lifecycle.canManage;

  return (
    <section aria-label="开关机与数据保留" className="panel workspace-serverless-panel">
      <div className="panel-title">
        <div className="workspace-serverless-panel__heading">
          <h2>开关机与数据托管</h2>
          <Badge color={banner.tone}>{banner.title}</Badge>
        </div>
        {workspace.dailyUSDMicros ? (
          <span className="workspace-serverless-panel__rate">
            {formatDailyUsdPrice(workspace.dailyUSDMicros)}
            {workspace.currentPeriodDays ? ` · ${workspace.currentPeriodDays} 天封顶` : ""}
          </span>
        ) : null}
      </div>

      <Alert color={banner.tone} description={banner.description} title={banner.title} />

      <dl className="workspace-primary-facts workspace-serverless-panel__facts">
        <div>
          <dt>计费方式</dt>
          <dd>按日封顶预付（运行 7×24 不休眠）</dd>
        </div>
        <div>
          <dt>热保留截止</dt>
          <dd>{workspace.hotRetentionUntil ? formatDate(workspace.hotRetentionUntil, true) : (workspace.state === "active" ? "手动关机后保留 24 小时" : "-")}</dd>
        </div>
        <div>
          <dt>冷归档截止</dt>
          <dd>{workspace.coldRetentionUntil ? formatDate(workspace.coldRetentionUntil) : "归档后免费保护 90 天"}</dd>
        </div>
        <div>
          <dt>归档大小</dt>
          <dd>{workspace.archiveSizeBytes ? formatArchiveSizeBytes(workspace.archiveSizeBytes) : "-"}</dd>
        </div>
      </dl>

      {lifecycle.notice ? (
        <Alert color={lifecycle.notice.tone} description={lifecycle.notice.description} title={lifecycle.notice.title} />
      ) : null}

      {opActive && lifecycle.operation ? (
        <div className="workspace-serverless-panel__progress" role="status">
          <span className="spinner" />
          <span>正在同步后台进度：{presentWorkspaceOperationStatus(lifecycle.operation.status)}（阶段：{lifecycle.operation.stage}）</span>
        </div>
      ) : null}

      <div className="workspace-actions">
        {(workspace.state === "active" || workspace.state === "running") && canOperate ? (
          <Button
            busy={lifecycle.actionBusy}
            disabled={busy || Boolean(opActive)}
            onClick={lifecycle.openStopModal}
            variant="outline"
          >
            <Power aria-hidden size={16} />
            关机省钱（保留数据）
          </Button>
        ) : null}

        {workspace.state === "stopped_hot" && canOperate ? (
          <>
            <Button
              busy={lifecycle.actionBusy}
              color="primary"
              disabled={busy || Boolean(opActive)}
              onClick={() => lifecycle.openPeriodModal("start")}
            >
              <Play aria-hidden size={16} />
              一键开机
            </Button>
            <Button
              busy={lifecycle.actionBusy}
              disabled={busy || Boolean(opActive)}
              onClick={() => void lifecycle.triggerArchive()}
              variant="outline"
            >
              <Archive aria-hidden size={16} />
              立即转入冷归档
            </Button>
          </>
        ) : null}

        {workspace.state === "archived_cold" && canOperate ? (
          <>
            <Button
              busy={lifecycle.actionBusy}
              color="primary"
              disabled={busy || Boolean(opActive)}
              onClick={() => lifecycle.openPeriodModal("restore")}
            >
              <ShieldCheck aria-hidden size={16} />
              恢复并开机
            </Button>
            <Button
              busy={lifecycle.downloadBusy}
              disabled={busy}
              onClick={() => void lifecycle.triggerArchiveDownload()}
              variant="outline"
            >
              <Download aria-hidden size={16} />
              下载归档备份
            </Button>
          </>
        ) : null}

        {workspace.state === "archiving" || workspace.state === "restoring" ? (
          <Button onClick={() => void onRefresh()} variant="outline">
            <RefreshCw aria-hidden size={16} />
            刷新进度
          </Button>
        ) : null}
      </div>

      <Modal
        description="按实际已使用整天（向上取整，至少 1 天）扣费，剩余整天费用将原路退回账户余额；停机期间热数据保留 24 小时，超时自动转入 90 天冷归档。"
        footer={(
          <>
            <Button disabled={lifecycle.actionBusy} onClick={lifecycle.closeModal} variant="outline">取消</Button>
            <Button busy={lifecycle.actionBusy} color="primary" onClick={() => void lifecycle.confirmStop()}>确认关机并退还剩余费用</Button>
          </>
        )}
        onClose={lifecycle.closeModal}
        open={lifecycle.modalKind === "stop"}
        title="确认关机省钱（保留数据）"
      >
        <div className="workspace-serverless-modal__breakdown">
          {lifecycle.stopRefundPreview ? (
            <dl className="data-list">
              <div><dt>当前封顶周期</dt><dd>{lifecycle.stopRefundPreview.periodDays} 天</dd></div>
              <div><dt>已计费天数（按整天向上取整）</dt><dd>第 {lifecycle.stopRefundPreview.usedDays} 天</dd></div>
              <div><dt>预计退回整天数</dt><dd>{lifecycle.stopRefundPreview.refundedDays} 天</dd></div>
              <div><dt>预计原路退回金额</dt><dd><strong>{formatUsdMicros(lifecycle.stopRefundPreview.refundUsdMicros)}</strong></dd></div>
            </dl>
          ) : (
            <Alert
              color="info"
              description="当前未能预读周期起点时间，实际退费将由后台结算引擎按「usedDays = ceil(已运行时间 / 24h)」精确核定并原路退回。"
              title="按整天精确退费"
            />
          )}
          <p className="workspace-launch-note">
            关机后访问入口将立即关闭以保证安全；24 小时内可随时一键秒级开机，逾期将自动打包校验并转入 90 天免费冷归档。
          </p>
          {lifecycle.modalError ? <Alert color="danger" description={lifecycle.modalError} title="无法执行关机" /> : null}
        </div>
      </Modal>

      <Modal
        description={lifecycle.modalKind === "restore"
          ? "将从 90 天冷归档完整还原您的文件与工作区环境，并重新预付新一期封顶费用；中途手动关机仍可按整天退费。"
          : "重新唤醒当前热保留工作区并预付新一期封顶费用；运行期间不自动休眠，中途关机按整天退费。"}
        footer={(
          <>
            <Button disabled={lifecycle.actionBusy} onClick={lifecycle.closeModal} variant="outline">取消</Button>
            <Button
              busy={lifecycle.actionBusy}
              color="primary"
              disabled={lifecycle.quoteBusy || !lifecycle.quote}
              onClick={() => void lifecycle.confirmStartOrRestore()}
            >
              {lifecycle.modalKind === "restore" ? "确认支付并恢复开机" : "确认支付并立即开机"}
            </Button>
          </>
        )}
        onClose={lifecycle.closeModal}
        open={lifecycle.modalKind === "start" || lifecycle.modalKind === "restore"}
        title={lifecycle.modalKind === "restore" ? "恢复归档并开机" : "一键开机"}
      >
        <div className="workspace-serverless-modal__breakdown">
          {lifecycle.allowedPeriodDays.length > 1 ? (
            <div className="workspace-period-selector">
              <span>选择新周期封顶天数</span>
              <SegmentedControl<string>
                ariaLabel="选择新周期封顶天数"
                onChange={(val) => lifecycle.changeModalPeriodDays(Number(val))}
                options={lifecycle.allowedPeriodDays.map((days) => ({ value: String(days), label: `${days} 天封顶` }))}
                value={String(lifecycle.selectedPeriodDays)}
              />
            </div>
          ) : null}

          {lifecycle.quoteBusy ? (
            <div className="source-loading" role="status"><span className="spinner" />正在计算精确报价…</div>
          ) : lifecycle.quote ? (
            <dl className="data-list">
              <div><dt>新付费周期</dt><dd>{lifecycle.quote.periodDays ? `${lifecycle.quote.periodDays} 天封顶` : "按报价周期"}（{formatDate(lifecycle.quote.periodStart)} 至 {formatDate(lifecycle.quote.periodEnd)}）</dd></div>
              {lifecycle.quote.dailyUSDMicros ? <div><dt>日封顶单价</dt><dd>{formatDailyUsdPrice(lifecycle.quote.dailyUSDMicros)}</dd></div> : null}
              <div><dt>本次封顶预付总额</dt><dd><strong>{formatUsdMicros(lifecycle.quote.totalUSDMicros)}</strong></dd></div>
              <div><dt>退款与保留条款</dt><dd>{lifecycle.quote.refundTerms}；{lifecycle.quote.retentionTerms}</dd></div>
            </dl>
          ) : null}

          {lifecycle.modalError ? <Alert color="danger" description={lifecycle.modalError} title="报价或提交失败" /> : null}
        </div>
      </Modal>
    </section>
  );
}
