import { useCallback, useEffect, useRef, useState } from "react";

import type { AuthSession, WorkspaceDeletionDTO, WorkspaceDTO } from "../api/dtos.ts";
import {
  deleteWorkspace,
  getWorkspaceDeletion,
  readCustomerWorkspaceOwnerDetail,
  workspaceDeleteIdempotencyKey
} from "../api/workspaces-api.ts";
import { requestConfirm } from "./confirm-dialog-store.ts";
import {
  isWorkspaceDeleteNotFound,
  resolveWorkspaceDeleteIntent,
  shouldRetainWorkspaceDeleteIntent,
  workspaceDeleteReadbackConfirmed,
  type WorkspaceDeleteIntent,
  type WorkspaceDeleteIssue
} from "./workspace-delete-controller-model.ts";
import type { WorkspaceDeleteController } from "./console-controller-types.ts";

interface WorkspaceDeleteDependencies {
  session: AuthSession | null;
  workspace: WorkspaceDTO | null;
  activeWorkspaceId: string;
  currentMutationRequest: () => () => boolean;
  flash: (text: string, tone?: "good" | "danger") => void;
  friendlyError: (error: unknown) => string;
}

export interface WorkspaceDeleteCapability extends WorkspaceDeleteController {
  reset: () => void;
}

export function useWorkspaceDeleteController({
  session,
  workspace,
  activeWorkspaceId,
  currentMutationRequest,
  flash,
  friendlyError
}: WorkspaceDeleteDependencies): WorkspaceDeleteCapability {
  const [busy, setBusy] = useState(false);
  const [issue, setIssue] = useState<WorkspaceDeleteIssue>("");
  const [loading, setLoading] = useState(false);
  const [readback, setReadback] = useState<{ workspaceId: string; operation: WorkspaceDeletionDTO | null }>({ workspaceId: "", operation: null });
  const requestGeneration = useRef(0);
  const intents = useRef(new Map<string, WorkspaceDeleteIntent>());
  const scope = useRef({
    userId: session?.user.id || "",
    csrfToken: session?.csrfToken || "",
    workspaceId: activeWorkspaceId
  });
  scope.current = {
    userId: session?.user.id || "",
    csrfToken: session?.csrfToken || "",
    workspaceId: activeWorkspaceId
  };

  const reset = useCallback(() => {
    requestGeneration.current += 1;
    intents.current.clear();
    setBusy(false);
    setIssue("");
    setLoading(false);
    setReadback({ workspaceId: "", operation: null });
  }, []);

  useEffect(() => {
    reset();
    return reset;
  }, [reset, session?.csrfToken, session?.user.id]);

  useEffect(() => {
    requestGeneration.current += 1;
    setBusy(false);
    setIssue("");
    setReadback({ workspaceId: "", operation: null });
    if (session && activeWorkspaceId) void refresh();
  }, [activeWorkspaceId, session?.csrfToken, session?.user.id]);

  useEffect(() => {
    const operation = readback.operation;
    const awaitingReadback = operation?.status === "pending"
      || operation?.status === "deleted" && operation.pageState !== "completed" && operation.pageState !== "blocked";
    if (readback.workspaceId !== activeWorkspaceId || !awaitingReadback || loading || busy || issue) return;
    const rawSeconds = Number(operation.pollAfterSeconds);
    const pollMs = Math.max(1, Number.isFinite(rawSeconds) && rawSeconds > 0 ? rawSeconds : 3) * 1000;
    let timer: number | undefined;
    const schedule = () => {
      if (timer !== undefined) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        void refresh();
      }, pollMs);
    };
    const onVisibilityChange = () => {
      if (typeof document === "undefined" || document.hidden) return;
      if (timer !== undefined) {
        window.clearTimeout(timer);
        timer = undefined;
      }
      void refresh();
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    if (typeof document === "undefined" || !document.hidden) {
      schedule();
    }
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
    };
  }, [readback, activeWorkspaceId, loading, busy, issue]);

  const requestIsCurrent = (
    generation: number,
    requestStillCurrent: () => boolean,
    userId: string,
    csrfToken: string,
    workspaceId: string
  ) => generation === requestGeneration.current
    && requestStillCurrent()
    && scope.current.userId === userId
    && scope.current.csrfToken === csrfToken
    && scope.current.workspaceId === workspaceId;

  const confirmReadback = async (
    workspaceId: string,
    generation: number,
    requestStillCurrent: () => boolean,
    userId: string,
    csrfToken: string
  ): Promise<boolean> => {
    try {
      // The authoritative confirmation is the same owner that accepted the
      // deletion. A Workspace keeps its owner row at status `deleted`, so the
      // owner detail read is the confirmation.
      const readback = await readCustomerWorkspaceOwnerDetail(workspaceId);
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) return false;
      if (!workspaceDeleteReadbackConfirmed(readback)) {
        setIssue("unconfirmed");
        flash("删除结果尚未获得权威回读确认", "danger");
        return false;
      }
      intents.current.delete(workspaceId);
      setIssue("");
      // Keep the owner's deletion and independent refund readback visible.
      // Resource completion does not establish the original refund's result.
      return true;
    } catch {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) {
        setIssue("unconfirmed");
        flash("删除结果尚未获得权威回读确认", "danger");
      }
      return false;
    }
  };

  const readDeletion = async (
    workspaceId: string,
    generation: number,
    requestStillCurrent: () => boolean,
    userId: string,
    csrfToken: string,
    expectOperation = false
  ) => {
    setLoading(true);
    try {
      const operation = await getWorkspaceDeletion(workspaceId);
      if (expectOperation && operation === null) throw new Error("workspace_deletion_unconfirmed");
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) return;
      setReadback({ workspaceId, operation });
      setIssue("");
      if (operation?.status === "deleted" && operation.pageState === "completed") {
        await confirmReadback(workspaceId, generation, requestStillCurrent, userId, csrfToken);
      }
    } catch {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) {
        setReadback((current) => ({ workspaceId, operation: current.workspaceId === workspaceId ? current.operation : null }));
        setIssue("unconfirmed");
      }
    } finally {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) setLoading(false);
    }
  };

  const refresh = async () => {
    if (!session || !activeWorkspaceId || busy) return;
    await readDeletion(activeWorkspaceId, ++requestGeneration.current, currentMutationRequest(), session.user.id, session.csrfToken);
  };

  const deleteCurrentWorkspace = async () => {
    const canResumeAttention = readback.operation?.status === "manual_review";
    if (!session || !workspace || workspace.id !== activeWorkspaceId || busy || loading
      || readback.workspaceId !== activeWorkspaceId || readback.operation && !canResumeAttention || issue === "unconfirmed") return;
    const refundNotice = "资源删除与退款分别确认；符合原单退款政策时自动处理，退款结果以原单回读为准。";
    const confirmed = await requestConfirm({
      title: `删除工作空间“${workspace.name || workspace.id}”`,
      description: `请先自行下载需要的数据。删除后数据无法恢复，关闭页面后仍会继续处理。${refundNotice}`,
      confirmLabel: "确认删除",
      tone: "danger",
      requireText: workspace.name?.trim()
        ? { label: `请输入工作空间名称“${workspace.name.trim()}”以确认删除`, expected: workspace.name.trim(), placeholder: workspace.name.trim() }
        : undefined
    });
    if (!confirmed) return;

    const requestStillCurrent = currentMutationRequest();
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    const workspaceId = workspace.id;
    const generation = ++requestGeneration.current;
    const resolved = resolveWorkspaceDeleteIntent(
      intents.current.get(workspaceId) ?? null,
      workspaceId,
      () => workspaceDeleteIdempotencyKey(workspaceId)
    );
    intents.current.set(workspaceId, resolved);
    setBusy(true);
    setIssue("");

    try {
      const result = await deleteWorkspace(workspaceId, workspace.name ?? "", csrfToken, resolved.idempotencyKey);
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) return;
      if (!result.available) {
        if (intents.current.get(workspaceId) === resolved) intents.current.delete(workspaceId);
        setIssue("unavailable");
        flash("Workspace 删除暂不可用", "danger");
        return;
      }
      await readDeletion(workspaceId, generation, requestStillCurrent, userId, csrfToken, true);
    } catch (error) {
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) return;
      if (isWorkspaceDeleteNotFound(error)) {
        await readDeletion(workspaceId, generation, requestStillCurrent, userId, csrfToken);
        return;
      }
      if (!shouldRetainWorkspaceDeleteIntent(error) && intents.current.get(workspaceId) === resolved) {
        intents.current.delete(workspaceId);
      }
      setIssue("unconfirmed");
      flash(friendlyError(error), "danger");
    } finally {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken, workspaceId)) setBusy(false);
    }
  };

  return { busy, issue, loading: loading || Boolean(activeWorkspaceId && readback.workspaceId !== activeWorkspaceId), operation: readback.workspaceId === activeWorkspaceId ? readback.operation : null, refresh, deleteCurrentWorkspace, reset };
}
