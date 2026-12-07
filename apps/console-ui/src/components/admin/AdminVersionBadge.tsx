import {
  AlertCircle,
  ArrowUpCircle,
  Check,
  CheckCircle2,
  ChevronDown,
  Copy,
  ExternalLink,
  Power,
  RefreshCw,
  RotateCcw,
  X
} from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import {
  fetchAdminSystemUpdateStatus,
  triggerAdminSystemRestart,
  triggerAdminSystemRollback,
  triggerAdminSystemUpdate,
  type AdminSystemUpdateStatus
} from "../../api/admin-system-update-api.ts";
import {
  consoleSessionCacheKey,
  readConsoleViewCache,
  writeConsoleViewCache
} from "../../app/console-read-cache.ts";
import { Button, Tooltip } from "../ui/index.ts";
import "./admin-version-badge.css";

type PendingConfirmAction =
  | { kind: "update"; targetVersion: string }
  | { kind: "rollback"; version?: string; label: string }
  | null;

function modeLabel(mode: AdminSystemUpdateStatus["updateMode"] | undefined): string {
  switch (mode) {
    case "in_place":
      return "Docker 原地升级";
    case "github_workflow":
      return "TKE 流水线升级";
    default:
      return "只读模式";
  }
}

function shortSha(sha: string | undefined): string {
  const cleaned = String(sha || "").trim();
  return cleaned ? cleaned.slice(0, 8) : "源码运行";
}

function formatDate(raw: string | undefined): string {
  if (!raw) return "-";
  const date = new Date(raw);
  if (Number.isNaN(date.getTime())) return raw;
  return date.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit"
  });
}

function isPendingOperationStatus(status: string | undefined): boolean {
  return (
    status === "queued" ||
    status === "in_progress" ||
    status === "dispatched" ||
    status === "waiting" ||
    status === "pending" ||
    status === "requested"
  );
}

function activeOperationLabel(status: string): string {
  switch (status) {
    case "queued":
      return "排队等待中";
    case "waiting":
    case "pending":
    case "requested":
      return "等待执行";
    case "dispatched":
      return "已派发流水线";
    case "in_progress":
      return "升级执行中";
    case "applied":
      return "升级已就绪";
    case "completed":
      return "已完成";
    case "failed":
      return "执行失败";
    default:
      return status;
  }
}

const ADMIN_SYSTEM_UPDATE_CACHE_KEY = "admin:system-update-status";

export function AdminVersionBadge({ cacheScopeKey, csrfToken }: { cacheScopeKey?: string; csrfToken: string }) {
  const scopeKey = cacheScopeKey || consoleSessionCacheKey(csrfToken ? { user: { id: "csrf" }, csrfToken } : null);
  const wrapRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const initialVersionRef = useRef<string>("");
  const trackPendingRef = useRef<boolean>(false);
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState<AdminSystemUpdateStatus | null>(() => {
    const cached = readConsoleViewCache<AdminSystemUpdateStatus>(scopeKey, ADMIN_SYSTEM_UPDATE_CACHE_KEY);
    if (cached?.currentVersion && cached.currentVersion !== "版本") {
      initialVersionRef.current = cached.currentVersion;
    }
    return cached;
  });
  const [loading, setLoading] = useState(false);
  const [busyAction, setBusyAction] = useState<"" | "update" | "rollback" | "restart">("");
  const [restarting, setRestarting] = useState(false);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [pendingConfirm, setPendingConfirm] = useState<PendingConfirmAction>(null);
  const [feedback, setFeedback] = useState<{ tone: "success" | "error"; text: string; url?: string } | null>(null);
  const [copiedHint, setCopiedHint] = useState(false);
  const nextRequestIdRef = useRef(0);
  const activeRequestRef = useRef<{ id: number } | null>(null);

  const loadStatus = useCallback(async (force = false, signal?: AbortSignal) => {
    if (!force && activeRequestRef.current && !signal?.aborted) return;
    const requestId = nextRequestIdRef.current + 1;
    nextRequestIdRef.current = requestId;
    activeRequestRef.current = { id: requestId };
    const onAbort = () => {
      if (activeRequestRef.current?.id === requestId) {
        activeRequestRef.current = null;
      }
    };
    signal?.addEventListener("abort", onAbort, { once: true });
    setLoading(true);
    try {
      const next = await fetchAdminSystemUpdateStatus(force, signal);
      if (signal?.aborted || activeRequestRef.current?.id !== requestId) return;
      if (!initialVersionRef.current && next.currentVersion && next.currentVersion !== "版本") {
        initialVersionRef.current = next.currentVersion;
      }
      if (isPendingOperationStatus(next.activeOperation?.status)) {
        trackPendingRef.current = true;
      } else if (trackPendingRef.current) {
        trackPendingRef.current = false;
      }
      writeConsoleViewCache(scopeKey, ADMIN_SYSTEM_UPDATE_CACHE_KEY, next);
      setStatus(next);
    } catch {
      // Keep the trigger discreet when the endpoint is unavailable in fixture/dev shells.
    } finally {
      signal?.removeEventListener("abort", onAbort);
      if (activeRequestRef.current?.id === requestId) {
        activeRequestRef.current = null;
        setLoading(false);
      }
    }
  }, [scopeKey]);

  useEffect(() => {
    const cached = readConsoleViewCache<AdminSystemUpdateStatus>(scopeKey, ADMIN_SYSTEM_UPDATE_CACHE_KEY);
    if (!initialVersionRef.current && cached?.currentVersion && cached.currentVersion !== "版本") {
      initialVersionRef.current = cached.currentVersion;
    }
    setStatus(cached);
    const controller = new AbortController();
    void loadStatus(false, controller.signal);
    return () => controller.abort();
  }, [loadStatus, scopeKey]);

  const activeOpStatus = status?.activeOperation?.status;
  const hasPendingOp = isPendingOperationStatus(activeOpStatus);

  useEffect(() => {
    const intervalMs = open ? (hasPendingOp ? 10_000 : 0) : (hasPendingOp || trackPendingRef.current ? 15_000 : 0);
    if (!intervalMs) return;
    const timer = window.setInterval(() => {
      if ((typeof document === "undefined" || !document.hidden) && !activeRequestRef.current) {
        void loadStatus(true);
      }
    }, intervalMs);
    const onVisibilityChange = () => {
      if (typeof document !== "undefined" && !document.hidden && !activeRequestRef.current) {
        void loadStatus(true);
      }
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    return () => {
      window.clearInterval(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
    };
  }, [open, hasPendingOp, status?.currentVersion, loadStatus]);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(event.target as Node)) {
        setOpen(false);
        setPendingConfirm(null);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setOpen(false);
        setPendingConfirm(null);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const handleRefresh = async () => {
    setFeedback(null);
    await loadStatus(true);
  };

  const handleConfirmExecute = async () => {
    if (!pendingConfirm) return;
    const action = pendingConfirm;
    setPendingConfirm(null);
    setFeedback(null);
    setRestarting(false);
    setBusyAction(action.kind);
    try {
      const result = action.kind === "update"
        ? await triggerAdminSystemUpdate(csrfToken, action.targetVersion)
        : await triggerAdminSystemRollback(csrfToken, action.version);
      trackPendingRef.current = true;
      setFeedback({
        tone: "success",
        text: result.message || (action.kind === "update" ? "升级操作已执行" : "回滚操作已执行"),
        url: result.workflowUrl || undefined
      });
      await loadStatus(true);
    } catch (error) {
      setFeedback({
        tone: "error",
        text: error instanceof Error ? error.message : "系统版本操作失败"
      });
    } finally {
      setBusyAction("");
    }
  };

  const handleRestart = async () => {
    setFeedback(null);
    setBusyAction("restart");
    try {
      const result = await triggerAdminSystemRestart(csrfToken);
      setRestarting(true);
      setFeedback({
        tone: "success",
        text: result.message || "服务正在重启，请几秒后刷新确认新版本。"
      });
    } catch (error) {
      setFeedback({
        tone: "error",
        text: error instanceof Error ? error.message : "重启请求失败"
      });
    } finally {
      setBusyAction("");
    }
  };

  const handleCopyCommand = async () => {
    const command = status?.upgradeCommandHint;
    if (!command || !navigator.clipboard) return;
    try {
      await navigator.clipboard.writeText(command);
      setCopiedHint(true);
      window.setTimeout(() => setCopiedHint(false), 2000);
    } catch {
      // Fallback noop
    }
  };

  const currentVersion = status?.currentVersion || "版本";
  const hasUpdate = Boolean(status?.hasUpdate);
  const needRestart = Boolean(status?.needRestart);
  const versionAdvanced = Boolean(
    initialVersionRef.current &&
    status?.currentVersion &&
    status.currentVersion !== "版本" &&
    status.currentVersion !== initialVersionRef.current
  );
  const readonlyMode = !status || status.updateMode === "readonly";
  const hasRollbackTargets = Boolean(status?.backupAvailable || (status?.rollbackVersions?.length ?? 0) > 0);
  const targetUpdateVersion = status?.releaseInfo?.tagName || status?.latestVersion || "";
  const triggerTooltip = versionAdvanced
    ? "新版本已上线，点击刷新页面生效"
    : hasPendingOp
      ? "系统升级/回滚流水线执行中"
      : needRestart
        ? "新版本已就绪，等待重启生效"
        : hasUpdate
          ? `发现新版本 ${targetUpdateVersion}`
          : "系统版本与升级";
  const triggerStateClass = versionAdvanced
    ? "version-advanced"
    : hasPendingOp
      ? "is-updating"
      : needRestart
        ? "needs-restart"
        : hasUpdate
          ? "has-update"
          : "";

  return (
    <div className="admin-version-wrap" ref={wrapRef}>
      <Tooltip
        content={triggerTooltip}
        forceOpen={open ? false : undefined}
      >
        <button
          aria-expanded={open}
          aria-haspopup="dialog"
          aria-label={`系统版本 ${currentVersion}${hasPendingOp ? "（流水线执行中）" : hasUpdate ? "（有可用更新）" : ""}`}
          className={`admin-version-trigger ${triggerStateClass}`}
          onClick={() => {
            setOpen((prev) => !prev);
            setPendingConfirm(null);
          }}
          ref={triggerRef}
          type="button"
        >
          <span>{currentVersion}</span>
          {hasPendingOp ? (
            <span aria-hidden="true" className="admin-version-dot updating" />
          ) : needRestart ? (
            <span aria-hidden="true" className="admin-version-dot restart" />
          ) : hasUpdate || versionAdvanced ? (
            <span aria-hidden="true" className="admin-version-dot" />
          ) : null}
        </button>
      </Tooltip>

      {open ? (
        <div aria-label="系统版本与升级" className="admin-version-popover" role="dialog">
          <div className="admin-version-head">
            <div className="admin-version-head-meta">
              <div className="admin-version-head-row">
                <h3 className="admin-version-title">{currentVersion}</h3>
                <span className="admin-version-mode-pill">{modeLabel(status?.updateMode)}</span>
              </div>
              <div className="admin-version-sha">
                <span>提交</span>
                <code>{shortSha(status?.currentSha)}</code>
                <span>·</span>
                <span>{status?.buildType === "release" ? "正式构建" : "源码构建"}</span>
              </div>
            </div>
            <div className="admin-version-head-actions">
              <Button
                aria-label="检查更新"
                busy={loading}
                onClick={() => void handleRefresh()}
                size="sm"
                uniform
                variant="ghost"
              >
                <RefreshCw aria-hidden size={15} />
              </Button>
              <Button
                aria-label="关闭版本面板"
                onClick={() => {
                  setOpen(false);
                  setPendingConfirm(null);
                }}
                size="sm"
                uniform
                variant="ghost"
              >
                <X aria-hidden size={15} />
              </Button>
            </div>
          </div>

          {status?.warning ? (
            <div className="admin-version-banner warning" role="status">
              <AlertCircle aria-hidden size={16} style={{ flexShrink: 0, marginTop: 2 }} />
              <span>{status.warning}</span>
            </div>
          ) : null}

          {versionAdvanced && status?.currentVersion ? (
            <div className="admin-version-banner success admin-version-banner-row" role="status">
              <span>后端已切换至 {status.currentVersion}，点击刷新页面加载最新界面。</span>
              <Button onClick={() => window.location.reload()} size="sm" variant="outline">
                刷新页面
              </Button>
            </div>
          ) : null}

          {feedback ? (
            <div className={`admin-version-banner ${feedback.tone}`} role="status">
              <span>
                {feedback.text}
                {feedback.url ? (
                  <>
                    {" "}
                    <a
                      className="admin-version-link"
                      href={feedback.url}
                      rel="noreferrer"
                      target="_blank"
                    >
                      查看流水线 <ExternalLink aria-hidden size={13} />
                    </a>
                  </>
                ) : null}
              </span>
            </div>
          ) : null}

          {status?.activeOperation ? (
            <div className="admin-version-card">
              <div className="admin-version-card-head">
                <span className="admin-version-card-title">
                  {activeOperationLabel(status.activeOperation.status)}
                </span>
                <span className="admin-version-mode-pill">{status.activeOperation.targetVersion}</span>
              </div>
              <p className="admin-version-muted">{status.activeOperation.message}</p>
              {status.activeOperation.workflowUrl ? (
                <a
                  className="admin-version-link"
                  href={status.activeOperation.workflowUrl}
                  rel="noreferrer"
                  target="_blank"
                >
                  打开 GitHub Actions 运行记录 <ExternalLink aria-hidden size={13} />
                </a>
              ) : null}
            </div>
          ) : null}

          {needRestart && status?.updateMode === "in_place" ? (
            <div className="admin-version-card highlight">
              <div className="admin-version-card-head">
                <span className="admin-version-card-title">
                  <Power aria-hidden size={16} />
                  新版本已安装，等待重启
                </span>
              </div>
              <p className="admin-version-muted">
                {restarting
                  ? "重启信号已发出，容器将自动拉起新版进程，请稍后刷新页面。"
                  : "二进制文件已原子替换完成，点击立即重启将优雅退出并由 Docker 自动拉起新版本。"}
              </p>
              <Button
                busy={busyAction === "restart"}
                color="primary"
                disabled={restarting}
                onClick={() => void handleRestart()}
                size="sm"
                variant="solid"
              >
                <Power aria-hidden size={15} />
                {restarting ? "正在重启中…" : "立即重启生效"}
              </Button>
            </div>
          ) : hasUpdate && targetUpdateVersion ? (
            <div className="admin-version-card highlight">
              <div className="admin-version-card-head">
                <span className="admin-version-card-title">
                  <ArrowUpCircle aria-hidden size={16} />
                  发现新版本 {targetUpdateVersion}
                </span>
                {status?.releaseInfo?.publishedAt ? (
                  <span className="admin-version-muted">{formatDate(status.releaseInfo.publishedAt)}</span>
                ) : null}
              </div>

              {status?.releaseInfo?.body ? (
                <details className="admin-version-notes">
                  <summary>查看版本更新说明</summary>
                  <pre className="admin-version-notes-body">{status.releaseInfo.body}</pre>
                </details>
              ) : null}

              {!readonlyMode ? (
                pendingConfirm?.kind === "update" ? (
                  <div className="admin-version-confirm-bar">
                    <p className="admin-version-muted">
                      {status?.updateMode === "in_place"
                        ? `确认下载并原地升级到 ${pendingConfirm.targetVersion}？旧版本将自动保留为本地备份。`
                        : `确认触发部署流水线将线上环境升级至 ${pendingConfirm.targetVersion}？`}
                    </p>
                    <div className="admin-version-confirm-actions">
                      <Button onClick={() => setPendingConfirm(null)} size="sm" variant="outline">
                        取消
                      </Button>
                      <Button
                        busy={busyAction === "update"}
                        color="primary"
                        disabled={hasPendingOp}
                        onClick={() => void handleConfirmExecute()}
                        size="sm"
                        variant="solid"
                      >
                        确认升级
                      </Button>
                    </div>
                  </div>
                ) : (
                  <>
                    <Button
                      busy={busyAction === "update"}
                      color="primary"
                      disabled={Boolean(busyAction) || hasPendingOp}
                      onClick={() => {
                        if (!hasPendingOp) {
                          setPendingConfirm({ kind: "update", targetVersion: targetUpdateVersion });
                        }
                      }}
                      size="sm"
                      variant="solid"
                    >
                      <ArrowUpCircle aria-hidden size={15} />
                      一键升级到 {targetUpdateVersion}
                    </Button>
                    {hasPendingOp ? (
                      <p className="admin-version-muted">
                        当前已有升级或回滚流水线在执行，请等待本次任务完成后再操作。
                      </p>
                    ) : null}
                  </>
                )
              ) : null}
            </div>
          ) : (
            <div className="admin-version-card">
              <div className="admin-version-card-head">
                <span className="admin-version-card-title">
                  <CheckCircle2 aria-hidden size={16} />
                  {status ? "当前已是最新版本" : "版本检查暂不可用"}
                </span>
              </div>
              <p className="admin-version-muted">
                {status
                  ? "未检测到比当前运行版本更新的正式 Release。"
                  : "当前演示或未接线环境下暂未返回版本清单，可点击右上角刷新重试。"}
              </p>
            </div>
          )}

          {readonlyMode && status?.upgradeCommandHint ? (
            <div className="admin-version-cmd-box">
              <span className="admin-version-muted">当前为只读模式，可在授权终端执行以下命令升级：</span>
              <pre className="admin-version-cmd-pre">{status.upgradeCommandHint}</pre>
              <div>
                <Button onClick={() => void handleCopyCommand()} size="sm" variant="outline">
                  {copiedHint ? <Check aria-hidden size={14} /> : <Copy aria-hidden size={14} />}
                  {copiedHint ? "已复制命令" : "复制升级命令"}
                </Button>
              </div>
            </div>
          ) : null}

          {hasRollbackTargets ? (
            <div className="admin-version-rollback">
              <button
                aria-expanded={rollbackOpen}
                className="admin-version-rollback-toggle"
                onClick={() => setRollbackOpen((prev) => !prev)}
                type="button"
              >
                <span>历史版本与回滚</span>
                <ChevronDown
                  aria-hidden
                  size={15}
                  style={{
                    transform: rollbackOpen ? "rotate(180deg)" : undefined,
                    transition: "transform 120ms ease"
                  }}
                />
              </button>

              {rollbackOpen ? (
                <div className="admin-version-rollback-list">
                  {pendingConfirm?.kind === "rollback" ? (
                    <div className="admin-version-confirm-bar">
                      <p className="admin-version-muted">
                        确认将系统回滚至「{pendingConfirm.label}」？
                      </p>
                      <div className="admin-version-confirm-actions">
                        <Button onClick={() => setPendingConfirm(null)} size="sm" variant="outline">
                          取消
                        </Button>
                        <Button
                          busy={busyAction === "rollback"}
                          color="primary"
                          disabled={hasPendingOp}
                          onClick={() => void handleConfirmExecute()}
                          size="sm"
                          variant="solid"
                        >
                          确认回滚
                        </Button>
                      </div>
                    </div>
                  ) : null}

                  {status?.backupAvailable && status.updateMode === "in_place" ? (
                    <div className="admin-version-rollback-row">
                      <div className="admin-version-rollback-meta">
                        <strong>本地上一版本备份 (.backup)</strong>
                        <span>原地升级前自动保留的可执行备份</span>
                      </div>
                      <Button
                        busy={busyAction === "rollback"}
                        disabled={Boolean(busyAction) || hasPendingOp}
                        onClick={() => {
                          if (!hasPendingOp) {
                            setPendingConfirm({ kind: "rollback", label: "本地上一版本备份 (.backup)" });
                          }
                        }}
                        size="sm"
                        variant="outline"
                      >
                        <RotateCcw aria-hidden size={14} />
                        恢复备份
                      </Button>
                    </div>
                  ) : null}

                  {(status?.rollbackVersions || []).map((rel) => (
                    <div className="admin-version-rollback-row" key={rel.tagName}>
                      <div className="admin-version-rollback-meta">
                        <strong>{rel.tagName}</strong>
                        <span>{formatDate(rel.publishedAt)}</span>
                      </div>
                      {!readonlyMode ? (
                        <Button
                          busy={busyAction === "rollback"}
                          disabled={Boolean(busyAction) || hasPendingOp}
                          onClick={() => {
                            if (!hasPendingOp) {
                              setPendingConfirm({
                                kind: "rollback",
                                version: rel.tagName,
                                label: rel.tagName
                              });
                            }
                          }}
                          size="sm"
                          variant="outline"
                        >
                          <RotateCcw aria-hidden size={14} />
                          回滚到此版本
                        </Button>
                      ) : rel.htmlUrl ? (
                        <a
                          className="admin-version-link"
                          href={rel.htmlUrl}
                          rel="noreferrer"
                          target="_blank"
                        >
                          Release <ExternalLink aria-hidden size={13} />
                        </a>
                      ) : null}
                    </div>
                  ))}
                </div>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
