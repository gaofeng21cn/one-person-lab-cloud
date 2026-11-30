import { useEffect, useRef, useState } from "react";

import type {
  AuthSession,
  ComputePlanDTO,
  WorkspaceDTO,
  WorkspaceOwnerOperationDTO,
  WorkspaceServerlessQuoteDTO
} from "../api/dtos.ts";
import { listAvailableComputePlans, getWorkspaceOwnerOperation } from "../api/workspaces-api.ts";
import { getWorkspaceSubscription, type WorkspaceSubscription } from "../api/workspace-subscription-api.ts";
import {
  archiveWorkspace,
  createServerlessLifecycleQuote,
  getWorkspaceArchiveDownloadLink,
  restoreWorkspace,
  startWorkspace,
  stopWorkspace,
  workspaceServerlessIdempotencyKey
} from "../api/workspace-serverless-api.ts";
import { requestConfirm } from "./confirm-dialog-store.ts";
import { previewWholeDayStopRefund, type WholeDayStopRefundPreview } from "./workspace-experience-model.ts";
import { operationPollDelayMs } from "./workspace-launch-controller-model.ts";

export type ServerlessModalKind = "stop" | "start" | "restore" | null;

export interface ServerlessLifecycleNotice {
  tone: "info" | "success" | "warning" | "danger";
  title: string;
  description?: string;
}

function isTerminalOperation(op: WorkspaceOwnerOperationDTO): boolean {
  return ["succeeded", "failed", "needs_attention", "cancelled"].includes(op.status);
}

function friendlyLifecycleError(error: unknown, fallback: string): string {
  const message = error instanceof Error ? error.message.trim() : "";
  if (!message) return fallback;
  if (/insufficient/i.test(message)) return "当前可用余额不足，请联系管理员充值后再试。";
  if (/capacity|no_available_zone|gpu/i.test(message)) return "目标可用区算力资源暂满，请稍后再试。";
  if (/forbidden|unauthorized/i.test(message)) return "仅租户管理员或所有者可执行此操作。";
  if (/request_failed/i.test(message)) return fallback;
  return message;
}

export function useWorkspaceServerlessLifecycle({
  session,
  workspace,
  onWorkspaceChanged
}: {
  session: AuthSession | null;
  workspace: WorkspaceDTO;
  onWorkspaceChanged: () => Promise<void> | void;
}) {
  const [modalKind, setModalKind] = useState<ServerlessModalKind>(null);
  const [subscription, setSubscription] = useState<WorkspaceSubscription | null>(null);
  const [computePlans, setComputePlans] = useState<ComputePlanDTO[]>([]);
  const [selectedPeriodDays, setSelectedPeriodDays] = useState<number>(workspace.currentPeriodDays || 30);
  const [quote, setQuote] = useState<WorkspaceServerlessQuoteDTO | null>(null);
  const [quoteBusy, setQuoteBusy] = useState(false);
  const [actionBusy, setActionBusy] = useState(false);
  const [downloadBusy, setDownloadBusy] = useState(false);
  const [operation, setOperation] = useState<WorkspaceOwnerOperationDTO | null>(null);
  const [notice, setNotice] = useState<ServerlessLifecycleNotice | null>(null);
  const [modalError, setModalError] = useState("");
  const generationRef = useRef(0);
  const scopeRef = useRef({ userId: session?.user.id || "", workspaceId: workspace.id });
  scopeRef.current = { userId: session?.user.id || "", workspaceId: workspace.id };

  useEffect(() => {
    generationRef.current += 1;
    setModalKind(null);
    setQuote(null);
    setModalError("");
    setActionBusy(false);
    setQuoteBusy(false);
    setDownloadBusy(false);
    setOperation(null);
    setNotice(null);
    setSelectedPeriodDays(workspace.currentPeriodDays || 30);
  }, [session?.user.id, workspace.id]);

  const canManage = Boolean(session?.user.accountId && (session.user.role === "owner" || session.user.role === "admin"));

  useEffect(() => {
    if (!session || !canManage || (workspace.billingMode !== "serverless_ceiling" && !["stopped_hot", "archiving", "archived_cold", "restoring"].includes(workspace.state))) {
      setSubscription(null);
      return;
    }
    const abort = new AbortController();
    void getWorkspaceSubscription(workspace.id, abort.signal)
      .then((sub) => { if (!abort.signal.aborted) setSubscription(sub); })
      .catch(() => { if (!abort.signal.aborted) setSubscription(null); });
    void listAvailableComputePlans()
      .then((plans) => { if (!abort.signal.aborted) setComputePlans(plans); })
      .catch(() => { if (!abort.signal.aborted) setComputePlans([]); });
    return () => abort.abort();
  }, [session, canManage, workspace.id, workspace.billingMode, workspace.state]);

  const activeOffer = computePlans
    .find((plan) => plan.id === workspace.computePlanId)
    ?.workspaceOffers?.find((offer) => offer.storagePlanId === workspace.storagePlanId);
  const allowedPeriodDays = activeOffer?.allowedPeriodDays?.length
    ? activeOffer.allowedPeriodDays
    : [workspace.currentPeriodDays || 30];

  const pollOperationUntilDone = async (initial: WorkspaceOwnerOperationDTO, attemptGen: number, successNotice: ServerlessLifecycleNotice) => {
    setOperation(initial);
    if (isTerminalOperation(initial)) {
      if (initial.status === "succeeded") {
        setNotice(successNotice);
        await onWorkspaceChanged();
      } else {
        setNotice({ tone: initial.status === "needs_attention" ? "warning" : "danger", title: "操作未完成", description: initial.errorCode || "请刷新页面查看最新状态。" });
      }
      return;
    }
    let currentOp = initial;
    for (let i = 0; i < 40; i += 1) {
      if (generationRef.current !== attemptGen) return;
      await new Promise<void>((resolve) => window.setTimeout(resolve, operationPollDelayMs(currentOp.pollAfterSeconds ?? 1)));
      if (generationRef.current !== attemptGen) return;
      try {
        currentOp = await getWorkspaceOwnerOperation(currentOp.operationId);
        if (generationRef.current !== attemptGen) return;
        setOperation(currentOp);
        if (isTerminalOperation(currentOp)) {
          if (currentOp.status === "succeeded") {
            setNotice(successNotice);
            await onWorkspaceChanged();
          } else {
            setNotice({
              tone: currentOp.status === "needs_attention" ? "warning" : "danger",
              title: currentOp.status === "needs_attention" ? "需要管理员处理" : "操作未能完成",
              description: currentOp.errorCode || "请稍后刷新工作空间详情。"
            });
          }
          return;
        }
      } catch {
        if (generationRef.current === attemptGen) {
          setNotice({ tone: "warning", title: "进度同步中", description: "暂未收到最新状态更新，可稍后刷新查看。" });
        }
        return;
      }
    }
    if (generationRef.current === attemptGen) {
      setNotice({ tone: "info", title: "后台处理中", description: "操作正在后台继续执行，请稍后点击刷新查看最新状态。" });
    }
  };

  const requestPeriodQuote = async (purpose: "start" | "restore", days: number) => {
    if (!session || !workspace.computePlanId || !workspace.storagePlanId) {
      setModalError("缺少当前套餐信息，暂无法计算开机报价，请刷新后重试。");
      return;
    }
    const gen = ++generationRef.current;
    setQuoteBusy(true);
    setModalError("");
    setQuote(null);
    try {
      const nextQuote = await createServerlessLifecycleQuote(
        {
          purpose,
          workspaceId: workspace.id,
          computePlanId: workspace.computePlanId,
          storagePlanId: workspace.storagePlanId,
          periodDays: days
        },
        session.csrfToken,
        workspaceServerlessIdempotencyKey("quote", workspace.id)
      );
      if (generationRef.current !== gen) return;
      setQuote(nextQuote);
    } catch (error) {
      if (generationRef.current === gen) {
        setModalError(friendlyLifecycleError(error, "获取开机报价失败，请稍后重试。"));
      }
    } finally {
      if (generationRef.current === gen) setQuoteBusy(false);
    }
  };

  const openStopModal = () => {
    setModalError("");
    setQuote(null);
    setModalKind("stop");
  };

  const openPeriodModal = (kind: "start" | "restore") => {
    const initialDays = allowedPeriodDays.includes(selectedPeriodDays)
      ? selectedPeriodDays
      : (allowedPeriodDays.includes(30) ? 30 : allowedPeriodDays[allowedPeriodDays.length - 1]);
    setSelectedPeriodDays(initialDays);
    setModalError("");
    setModalKind(kind);
    void requestPeriodQuote(kind, initialDays);
  };

  const changeModalPeriodDays = (days: number) => {
    setSelectedPeriodDays(days);
    if (modalKind === "start" || modalKind === "restore") {
      void requestPeriodQuote(modalKind, days);
    }
  };

  const closeModal = () => {
    if (actionBusy) return;
    setModalKind(null);
    setModalError("");
    setQuote(null);
  };

  const confirmStop = async () => {
    if (!session || actionBusy) return;
    const gen = ++generationRef.current;
    setActionBusy(true);
    setModalError("");
    try {
      const op = await stopWorkspace(
        workspace.id,
        {},
        session.csrfToken,
        workspaceServerlessIdempotencyKey("stop", workspace.id)
      );
      if (generationRef.current !== gen) return;
      setModalKind(null);
      setActionBusy(false);
      await pollOperationUntilDone(op, gen, {
        tone: "success",
        title: "已关机节省费用",
        description: "工作空间已安全停止，剩余整天费用已按规则原路退回账户余额，热数据将保留 24 小时。"
      });
    } catch (error) {
      if (generationRef.current === gen) {
        setActionBusy(false);
        setModalError(friendlyLifecycleError(error, "关机请求提交失败，请稍后重试。"));
      }
    }
  };

  const confirmStartOrRestore = async () => {
    if (!session || !quote || actionBusy || (modalKind !== "start" && modalKind !== "restore")) return;
    const kind = modalKind;
    const gen = ++generationRef.current;
    setActionBusy(true);
    setModalError("");
    try {
      const op = kind === "start"
        ? await startWorkspace(workspace.id, quote.id, session.csrfToken, workspaceServerlessIdempotencyKey("start", workspace.id))
        : await restoreWorkspace(workspace.id, quote.id, session.csrfToken, workspaceServerlessIdempotencyKey("restore", workspace.id));
      if (generationRef.current !== gen) return;
      setModalKind(null);
      setQuote(null);
      setActionBusy(false);
      await pollOperationUntilDone(op, gen, {
        tone: "success",
        title: kind === "start" ? "工作空间已开机" : "数据已恢复并开机",
        description: "环境已重新就绪，可以点击「打开工作空间」继续工作。"
      });
    } catch (error) {
      if (generationRef.current === gen) {
        setActionBusy(false);
        setModalError(friendlyLifecycleError(error, kind === "start" ? "开机请求失败，请刷新重试。" : "恢复并开机请求失败，请刷新重试。"));
      }
    }
  };

  const triggerArchive = async () => {
    if (!session || actionBusy) return;
    const confirmed = await requestConfirm({
      title: "立即转入冷归档",
      description: "将立即把当前热保留数据加密打包转入 90 天冷归档备份并释放热盘。归档校验成功前，原有数据不会被释放；确认转入冷归档？",
      confirmLabel: "确认归档",
      cancelLabel: "取消"
    });
    if (!confirmed) return;
    const gen = ++generationRef.current;
    setActionBusy(true);
    setNotice(null);
    try {
      const op = await archiveWorkspace(
        workspace.id,
        {},
        session.csrfToken,
        workspaceServerlessIdempotencyKey("archive", workspace.id)
      );
      if (generationRef.current !== gen) return;
      setActionBusy(false);
      await pollOperationUntilDone(op, gen, {
        tone: "success",
        title: "已转入冷归档保护",
        description: "数据归档包已校验完成并进入 90 天冷存保护，可随时下载备份或一键恢复开机。"
      });
    } catch (error) {
      if (generationRef.current === gen) {
        setActionBusy(false);
        setNotice({ tone: "danger", title: "发起归档失败", description: friendlyLifecycleError(error, "请稍后重试。") });
      }
    }
  };

  const triggerArchiveDownload = async () => {
    if (downloadBusy) return;
    setDownloadBusy(true);
    setNotice(null);
    try {
      const link = await getWorkspaceArchiveDownloadLink(workspace.id);
      window.open(link.downloadUrl, "_blank", "noopener,noreferrer");
      setNotice({
        tone: "info",
        title: "已生成归档备份下载链接",
        description: `归档校验已确认（${link.archiveSizeBytes} 字节），链接将在有效期内自动失效。`
      });
    } catch (error) {
      setNotice({ tone: "danger", title: "获取归档下载链接失败", description: friendlyLifecycleError(error, "请稍后重试。") });
    } finally {
      setDownloadBusy(false);
    }
  };

  const stopCeilingMicros = subscription?.currentMonthlyUSDMicros
    ?? (workspace.dailyUSDMicros && workspace.currentPeriodDays
      ? (BigInt(workspace.dailyUSDMicros) * BigInt(workspace.currentPeriodDays)).toString()
      : undefined);
  const stopPeriodDays = subscription?.periodDays ?? workspace.currentPeriodDays;
  const stopRefundPreview: WholeDayStopRefundPreview | null =
    stopCeilingMicros && stopPeriodDays && subscription?.currentPeriodStart
      ? previewWholeDayStopRefund({
          ceilingUsdMicros: stopCeilingMicros,
          periodDays: stopPeriodDays,
          periodStartIso: subscription.currentPeriodStart
        })
      : null;

  return {
    canManage,
    modalKind,
    modalError,
    quote,
    quoteBusy,
    actionBusy,
    downloadBusy,
    operation,
    notice,
    selectedPeriodDays,
    allowedPeriodDays,
    stopRefundPreview,
    subscription,
    openStopModal,
    openPeriodModal,
    changeModalPeriodDays,
    closeModal,
    confirmStop,
    confirmStartOrRestore,
    triggerArchive,
    triggerArchiveDownload
  };
}
