import { useCallback, useEffect, useRef, useState } from "react";

import type { ApiError } from "../api/console-api.ts";
import type { AuthSession, OpenAPIPlanChange } from "../api/dtos.ts";
import { getWorkspaceOwnerOperation } from "../api/workspaces-api.ts";
import {
  cancelWorkspacePlanChange,
  createWorkspaceResizeQuote,
  getWorkspacePlanChange,
  listWorkspacePlanChanges,
  resizeWorkspace,
  type WorkspaceResizeQuote
} from "../api/workspace-plan-change-api.ts";
import {
  activePlanChangeOf,
  planChangeErrorCode,
  planChangeErrorText,
  planChangeOperationIsTerminal,
  planChangeQuoteIsCurrent,
  type PlanChangeOperationState
} from "./workspace-plan-change-model.ts";

export type PlanChangeListStatus = "loading" | "available" | "forbidden" | "unauthenticated" | "unavailable";

export type PlanChangeNotice = {
  tone: "info" | "warning" | "danger";
  text: string;
};

type ScopedPlanChangeList = {
  session: AuthSession;
  workspaceId: string;
  revision: number;
  status: Exclude<PlanChangeListStatus, "loading">;
  items: OpenAPIPlanChange[];
};

const maxOperationPolls = 120;

function sleep(milliseconds: number) {
  return new Promise<void>((resolve) => { window.setTimeout(resolve, milliseconds); });
}

export function useWorkspacePlanChange(options: {
  session: AuthSession | null;
  workspaceId: string;
  enabled: boolean;
  onChanged?: () => void;
}) {
  const { session, workspaceId, enabled, onChanged } = options;
  const [revision, setRevision] = useState(0);
  const [listState, setListState] = useState<ScopedPlanChangeList>();
  const [selected, setSelected] = useState<OpenAPIPlanChange | null>(null);
  const [selectedBusy, setSelectedBusy] = useState(false);
  const [selectedError, setSelectedError] = useState("");
  const [quote, setQuote] = useState<WorkspaceResizeQuote | null>(null);
  const [quoteBusy, setQuoteBusy] = useState(false);
  const [quoteError, setQuoteError] = useState("");
  const [submitBusy, setSubmitBusy] = useState(false);
  const [cancelBusy, setCancelBusy] = useState(false);
  const [notice, setNotice] = useState<PlanChangeNotice | null>(null);

  const generation = useRef(0);
  const scope = useRef({ userId: session?.user.id || "", csrfToken: session?.csrfToken || "", workspaceId });
  scope.current = { userId: session?.user.id || "", csrfToken: session?.csrfToken || "", workspaceId };

  const allowed = enabled && !!session?.user.accountId && session.user.status === "active"
    && (session.user.role === "owner" || session.user.role === "admin");

  const resetInteractionState = useCallback(() => {
    generation.current += 1;
    setSelected(null);
    setSelectedBusy(false);
    setSelectedError("");
    setQuote(null);
    setQuoteBusy(false);
    setQuoteError("");
    setSubmitBusy(false);
    setCancelBusy(false);
    setNotice(null);
  }, []);

  useEffect(() => {
    resetInteractionState();
    return resetInteractionState;
  }, [resetInteractionState, session?.csrfToken, session?.user.id, workspaceId]);

  useEffect(() => {
    if (!session || !workspaceId) {
      setListState(undefined);
      return;
    }
    if (!allowed) {
      return;
    }
    const abort = new AbortController();
    void listWorkspacePlanChanges(workspaceId, { limit: 25, signal: abort.signal }).then((page) => {
      if (!abort.signal.aborted) {
        setListState({ session, workspaceId, revision, status: "available", items: page.items });
      }
    }).catch((error: ApiError) => {
      if (abort.signal.aborted) return;
      const status = error.status === 403 ? "forbidden" : error.status === 401 ? "unauthenticated" : "unavailable";
      setListState({ session, workspaceId, revision, status, items: [] });
    });
    return () => abort.abort();
  }, [allowed, revision, session, workspaceId]);

  const isCurrentOwner = useCallback((attempt: number, userId: string, csrfToken: string, targetWorkspaceId: string) => (
    generation.current === attempt
    && scope.current.userId === userId
    && scope.current.csrfToken === csrfToken
    && scope.current.workspaceId === targetWorkspaceId
  ), []);

  const refresh = useCallback(() => {
    setRevision((value) => value + 1);
  }, []);

  const clearQuote = useCallback(() => {
    setQuote(null);
    setQuoteError("");
  }, []);

  const clearSelected = useCallback(() => {
    setSelected(null);
    setSelectedError("");
  }, []);

  const inspectPlanChange = useCallback(async (planChangeId: string) => {
    if (!session || !workspaceId || !planChangeId) return;
    const attempt = generation.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setSelectedBusy(true);
    setSelectedError("");
    try {
      const detail = await getWorkspacePlanChange(workspaceId, planChangeId);
      if (!isCurrentOwner(attempt, userId, csrfToken, workspaceId)) return;
      setSelected(detail);
    } catch (error) {
      if (!isCurrentOwner(attempt, userId, csrfToken, workspaceId)) return;
      setSelectedError(planChangeErrorText(error));
    } finally {
      if (isCurrentOwner(attempt, userId, csrfToken, workspaceId)) setSelectedBusy(false);
    }
  }, [isCurrentOwner, session, workspaceId]);

  const requestQuote = useCallback(async (computePlanId: string, storagePlanId: string): Promise<WorkspaceResizeQuote | null> => {
    if (!session || !workspaceId || quoteBusy || submitBusy) return null;
    const attempt = ++generation.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setQuoteBusy(true);
    setQuoteError("");
    setQuote(null);
    try {
      const offer = await createWorkspaceResizeQuote(
        { workspaceId, computePlanId, storagePlanId },
        csrfToken,
        `workspace-resize-quote:${workspaceId}:${crypto.randomUUID()}`
      );
      if (!isCurrentOwner(attempt, userId, csrfToken, workspaceId)) return null;
      if (!planChangeQuoteIsCurrent(offer, Date.now())) {
        setQuoteError("变更报价已过期，请重新获取报价。");
        return null;
      }
      setQuote(offer);
      return offer;
    } catch (error) {
      if (!isCurrentOwner(attempt, userId, csrfToken, workspaceId)) return null;
      setQuoteError(planChangeErrorText(error));
      return null;
    } finally {
      if (isCurrentOwner(attempt, userId, csrfToken, workspaceId)) setQuoteBusy(false);
    }
  }, [isCurrentOwner, quoteBusy, session, submitBusy, workspaceId]);

  const applyQuote = useCallback(async (): Promise<OpenAPIPlanChange | null> => {
    if (!session || !workspaceId || !quote || submitBusy || quoteBusy) return null;
    if (!planChangeQuoteIsCurrent(quote, Date.now())) {
      setQuoteError("变更报价已过期，请重新获取报价。");
      setQuote(null);
      return null;
    }
    const attempt = ++generation.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    const owns = () => isCurrentOwner(attempt, userId, csrfToken, workspaceId);
    setSubmitBusy(true);
    setQuoteError("");
    setNotice(null);

    try {
      const accepted = await resizeWorkspace(
        workspaceId,
        quote.id,
        csrfToken,
        `workspace-resize:${workspaceId}:${crypto.randomUUID()}`
      );
      if (!owns()) return null;

      let opState: PlanChangeOperationState = accepted;
      for (let poll = 0; poll < maxOperationPolls && !planChangeOperationIsTerminal(opState); poll += 1) {
        const waitSeconds = Math.min(Math.max(opState.pollAfterSeconds ?? 5, 1), 30);
        await sleep(waitSeconds * 1000);
        if (!owns()) return null;
        opState = await getWorkspaceOwnerOperation(accepted.operationId);
      }
      if (!owns()) return null;

      const planChange = await getWorkspacePlanChange(workspaceId, opState.resourceId).catch(() => null);
      if (!owns()) return null;

      if (planChange) {
        setSelected(planChange);
        if (planChange.status === "applied") {
          setNotice({ tone: "info", text: "套餐立即升级已完成，新方案已生效。" });
        } else if (planChange.status === "scheduled") {
          setNotice({ tone: "info", text: "已预约下个付费期生效降配，本周期继续保持原配置且本期未扣费。" });
        } else if (planChange.status === "failed") {
          setNotice({
            tone: "danger",
            text: planChange.errorCode ? planChangeErrorText(planChange.errorCode) : "套餐变更未成功，原订阅保持不变。"
          });
        } else {
          setNotice({ tone: "warning", text: "套餐变更结果待进一步确认，请刷新查看最新状态，切勿重复提交。" });
        }
      } else if (!planChangeOperationIsTerminal(opState)) {
        setNotice({ tone: "warning", text: "套餐变更仍在处理，请稍后刷新查看最新状态。" });
      } else if (opState.status === "succeeded") {
        setNotice({ tone: "info", text: "套餐变更已受理并完成。" });
      } else {
        setNotice({
          tone: "danger",
          text: opState.errorCode ? planChangeErrorText(opState.errorCode) : "套餐变更未成功，请刷新状态后查看。"
        });
      }

      setQuote(null);
      refresh();
      onChanged?.();
      return planChange;
    } catch (error) {
      if (!owns()) return null;
      const code = planChangeErrorCode(error);
      const message = planChangeErrorText(error);
      setQuoteError(message);
      if (code === "PLAN_CHANGE_QUOTE_STALE" || code === "QUOTE_EXPIRED" || code === "SUBSCRIPTION_VERSION_CONFLICT") {
        setQuote(null);
        refresh();
        onChanged?.();
      }
      return null;
    } finally {
      if (owns()) setSubmitBusy(false);
    }
  }, [isCurrentOwner, onChanged, quote, quoteBusy, refresh, session, submitBusy, workspaceId]);

  const cancelScheduled = useCallback(async (planChange: OpenAPIPlanChange, reason: string): Promise<boolean> => {
    if (!session || !workspaceId || cancelBusy || submitBusy) return false;
    const attempt = ++generation.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    const owns = () => isCurrentOwner(attempt, userId, csrfToken, workspaceId);
    setCancelBusy(true);
    setNotice(null);
    try {
      const op = await cancelWorkspacePlanChange(
        workspaceId,
        planChange.id,
        { expectedScheduleVersion: planChange.scheduleVersion, reason },
        csrfToken,
        `workspace-plan-change-cancel:${planChange.id}:${crypto.randomUUID()}`
      );
      if (!owns()) return false;
      let opState: PlanChangeOperationState = op;
      for (let poll = 0; poll < maxOperationPolls && !planChangeOperationIsTerminal(opState); poll += 1) {
        const waitSeconds = Math.min(Math.max(opState.pollAfterSeconds ?? 5, 1), 30);
        await sleep(waitSeconds * 1000);
        if (!owns()) return false;
        opState = await getWorkspaceOwnerOperation(op.operationId);
      }
      if (!owns()) return false;
      if (opState.status === "succeeded") {
        setNotice({ tone: "info", text: "已取消下期降配预约，订阅将继续保持原套餐。如有需要可重新发起变更。" });
        setSelected(null);
        refresh();
        onChanged?.();
        return true;
      }
      setNotice({
        tone: "danger",
        text: opState.errorCode ? planChangeErrorText(opState.errorCode) : "取消预约未完成，请刷新确认当前状态。"
      });
      refresh();
      return false;
    } catch (error) {
      if (!owns()) return false;
      const code = planChangeErrorCode(error);
      if (code === "VERSION_CONFLICT" || code === "PLAN_CHANGE_NOT_CANCELLABLE") {
        refresh();
      }
      setNotice({ tone: "danger", text: planChangeErrorText(error) });
      return false;
    } finally {
      if (owns()) setCancelBusy(false);
    }
  }, [cancelBusy, isCurrentOwner, onChanged, refresh, session, submitBusy, workspaceId]);

  const items: OpenAPIPlanChange[] = listState && listState.session === session && listState.workspaceId === workspaceId
    ? listState.items
    : [];
  const listStatus: PlanChangeListStatus = !session ? "unauthenticated"
    : !allowed ? "forbidden"
    : listState && listState.session === session && listState.workspaceId === workspaceId
      ? listState.status
      : "loading";

  return {
    listStatus,
    items,
    active: activePlanChangeOf(items),
    selected,
    selectedBusy,
    selectedError,
    quote,
    quoteBusy,
    quoteError,
    submitBusy,
    cancelBusy,
    notice,
    refresh,
    inspectPlanChange,
    clearSelected,
    clearQuote,
    requestQuote,
    applyQuote,
    cancelScheduled
  };
}
