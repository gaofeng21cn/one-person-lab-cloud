import { useEffect, useRef, useState } from "react";
import { Alert, Button, Modal, SegmentedControl } from "../ui/index.ts";
import {
  listDeployableAgentCandidates,
  readNativeAppUpgradeContext,
  rollbackWorkspaceApplication,
  updateNativeDefaultApp,
  updateWorkspaceCustomAgent,
  type CustomAgentUpgradeIntent,
  type DeployableAgentOption,
  type NativeAppUpgradeContext,
  type NativeAppUpgradeIntent,
  type ServeDeploymentSummary,
  type WorkspaceRollbackIntent
} from "../../api/workspace-app-upgrade-api.ts";
import type { WorkspaceOwnerOperationDTO } from "../../api/dtos.ts";
import { formatRuntimeVersionOptionLabel } from "../../api/runtime-version-sort.ts";

export interface NativeDefaultAppUpgradeProps {
  workspaceId: string;
  actorId: string;
  csrfToken: string;
  initialCapabilityVersionId?: string;
  onUpgraded?: () => void | Promise<void>;
}

type ReplacementMode = "opl_app" | "agent" | "rollback";

type ActiveReplacementCommand =
  | { mode: "opl_app"; intent: NativeAppUpgradeIntent }
  | { mode: "agent"; intent: CustomAgentUpgradeIntent }
  | { mode: "rollback"; intent: WorkspaceRollbackIntent };

// Mount only in the native customer's Workspace detail. The scope key discards
// a previous account/Workspace's pending UI state and aborts its requests.
export function NativeDefaultAppUpgrade(props: NativeDefaultAppUpgradeProps) {
  return <UpgradePanel key={JSON.stringify([props.actorId, props.workspaceId, props.csrfToken, props.initialCapabilityVersionId || ""])} {...props} />;
}

function formatRollbackTargetLabel(target: ServeDeploymentSummary): string {
  const kindLabel = target.runtimeVersionId
    ? `官方 OPL App (${target.runtimeVersionId})`
    : target.capabilityVersionId
      ? `我的智能体 (${target.capabilityVersionId})`
      : "历史部署版本";
  const shortId = target.id.length > 16 ? `${target.id.slice(0, 14)}…` : target.id;
  return `${kindLabel} · ${shortId}`;
}

function UpgradePanel({ workspaceId, csrfToken, initialCapabilityVersionId, onUpgraded }: NativeDefaultAppUpgradeProps) {
  const [context, setContext] = useState<NativeAppUpgradeContext | null>(null);
  const [mode, setMode] = useState<ReplacementMode>(initialCapabilityVersionId ? "agent" : "opl_app");
  const [target, setTarget] = useState("");
  const [agentOptions, setAgentOptions] = useState<DeployableAgentOption[] | null>(null);
  const [agentTarget, setAgentTarget] = useState(initialCapabilityVersionId || "");
  const [rollbackTarget, setRollbackTarget] = useState("");
  const [operation, setOperation] = useState<WorkspaceOwnerOperationDTO | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);

  const activeCommand = useRef<ActiveReplacementCommand | null>(null);
  const lifecycle = useRef<AbortController | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const completed = useRef(false);
  const inFlight = useRef(false);
  const operationId = useRef("");
  const completion = useRef(onUpgraded);
  completion.current = onUpgraded;

  async function loadAgentsIfNeeded(signal: AbortSignal, preferredCapabilityId?: string) {
    if (agentOptions !== null) return;
    const candidates = await listDeployableAgentCandidates(signal);
    if (signal.aborted) return;
    setAgentOptions(candidates);
    if (preferredCapabilityId && candidates.some((item) => item.id === preferredCapabilityId)) {
      setAgentTarget(preferredCapabilityId);
    } else if (!agentTarget && candidates.length === 1) {
      setAgentTarget(candidates[0]!.id);
    }
  }

  const hiddenResumePending = useRef(false);
  const advanceRef = useRef<() => Promise<void>>(async () => {});

  useEffect(() => {
    const controller = new AbortController();
    lifecycle.current = controller;
    const onVisibilityChange = () => {
      if (typeof document !== "undefined" && !document.hidden && hiddenResumePending.current) {
        hiddenResumePending.current = false;
        void advanceRef.current();
      }
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    if (initialCapabilityVersionId) {
      setBusy(true);
      setError("");
      void Promise.all([
        readNativeAppUpgradeContext(workspaceId, controller.signal),
        listDeployableAgentCandidates(controller.signal)
      ]).then(([upgradeCtx, candidates]) => {
        if (controller.signal.aborted) return;
        setContext(upgradeCtx);
        setAgentOptions(candidates);
        if (upgradeCtx.rollbackTargets.length > 0) {
          setRollbackTarget(upgradeCtx.rollbackTargets[0]!.id);
        }
        if (candidates.some((item) => item.id === initialCapabilityVersionId)) {
          setAgentTarget(initialCapabilityVersionId);
        }
      }).catch((reason: unknown) => {
        if (!controller.signal.aborted) {
          setError(reason instanceof Error ? reason.message : "读取应用部署选项失败");
        }
      }).finally(() => {
        if (!controller.signal.aborted) setBusy(false);
      });
    }
    return () => {
      controller.abort();
      hiddenResumePending.current = false;
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
      if (timer.current) clearTimeout(timer.current);
    };
  }, [workspaceId, initialCapabilityVersionId]);

  async function chooseVersion() {
    const signal = lifecycle.current?.signal;
    if (!signal || signal.aborted || busy || context) return;
    setBusy(true);
    setError("");
    try {
      const value = await readNativeAppUpgradeContext(workspaceId, signal);
      if (signal.aborted) return;
      setContext(value);
      if (value.rollbackTargets.length > 0) {
        setRollbackTarget(value.rollbackTargets[0]!.id);
      }
      if (value.currentDeployment.capabilityVersionId && !value.currentDeployment.runtimeVersionId) {
        setMode("agent");
        await loadAgentsIfNeeded(signal);
      }
    } catch (reason: unknown) {
      if (!signal.aborted) setError(reason instanceof Error ? reason.message : "读取应用版本失败");
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }

  async function selectMode(nextMode: ReplacementMode) {
    if (busy || activeCommand.current !== null) return;
    setMode(nextMode);
    setError("");
    if (nextMode === "agent" && agentOptions === null) {
      const signal = lifecycle.current?.signal;
      if (!signal || signal.aborted) return;
      setBusy(true);
      try {
        await loadAgentsIfNeeded(signal, initialCapabilityVersionId);
      } catch (reason: unknown) {
        if (!signal.aborted) setError(reason instanceof Error ? reason.message : "读取已构建智能体版本失败");
      } finally {
        if (!signal.aborted) setBusy(false);
      }
    }
  }

  async function advance() {
    const signal = lifecycle.current?.signal;
    const command = activeCommand.current;
    if (!command || !signal || signal.aborted || inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError("");
    try {
      const value = command.mode === "opl_app"
        ? await updateNativeDefaultApp(command.intent, csrfToken, signal)
        : command.mode === "agent"
          ? await updateWorkspaceCustomAgent(command.intent, csrfToken, signal)
          : await rollbackWorkspaceApplication(command.intent, csrfToken, signal);
      if (signal.aborted) return;
      if (operationId.current && operationId.current !== value.operationId) {
        throw new Error("升级操作身份与原命令不一致");
      }
      operationId.current = value.operationId;
      setOperation(value);
      if (value.status === "succeeded") {
        if (!completed.current) {
          completed.current = true;
          await completion.current?.();
        }
      } else if (["accepted", "running", "awaiting_confirmation"].includes(value.status)) {
        // Same command, same key: Serve resumes its frozen replacement and reads
        // actual readiness while Serve's background driver also progresses it.
        const rawSeconds = Number(value.pollAfterSeconds);
        const pollMs = Math.max(1, Number.isFinite(rawSeconds) && rawSeconds > 0 ? rawSeconds : 3) * 1000;
        if (typeof document !== "undefined" && document.hidden) {
          hiddenResumePending.current = true;
        } else {
          hiddenResumePending.current = false;
          if (timer.current) clearTimeout(timer.current);
          timer.current = setTimeout(() => void advance(), pollMs);
        }
      }
    } catch (reason: unknown) {
      if (!signal.aborted) setError(reason instanceof Error ? reason.message : "升级结果待确认，请继续同一次升级");
    } finally {
      inFlight.current = false;
      if (!signal.aborted) setBusy(false);
    }
  }
  advanceRef.current = advance;

  const runningCustomAgent = Boolean(context?.currentDeployment.capabilityVersionId && !context?.currentDeployment.runtimeVersionId);
  const activeTargetId = mode === "opl_app" ? target : mode === "agent" ? agentTarget : rollbackTarget;

  function submit() {
    if (!context || !activeTargetId || busy || completed.current) return;
    if (!activeCommand.current) {
      if (mode === "opl_app") {
        activeCommand.current = {
          mode: "opl_app",
          intent: {
            workspaceId,
            expectedCurrentDeploymentId: context.currentDeploymentId,
            runtimeVersionId: target,
            idempotencyKey: `workspace-app-upgrade:${crypto.randomUUID()}`
          }
        };
      } else if (mode === "agent") {
        activeCommand.current = {
          mode: "agent",
          intent: {
            workspaceId,
            expectedCurrentDeploymentId: context.currentDeploymentId,
            capabilityVersionId: agentTarget,
            idempotencyKey: `workspace-agent-deploy:${crypto.randomUUID()}`
          }
        };
      } else {
        activeCommand.current = {
          mode: "rollback",
          intent: {
            workspaceId,
            expectedCurrentDeploymentId: context.currentDeploymentId,
            targetDeploymentId: rollbackTarget,
            idempotencyKey: `workspace-app-rollback:${crypto.randomUUID()}`
          }
        };
      }
    }
    void advance();
  }

  const selectedRelease = context?.releases.find((item) => item.id === target);
  const selectedAgent = agentOptions?.find((item) => item.id === agentTarget);
  const selectedRollback = context?.rollbackTargets.find((item) => item.id === rollbackTarget);
  const pending = operation && ["accepted", "running", "awaiting_confirmation"].includes(operation.status);
  const terminal = operation && ["succeeded", "failed", "needs_attention", "cancelled"].includes(operation.status);

  const primaryActionLabel = activeCommand.current
    ? mode === "agent"
      ? "继续同一次部署"
      : mode === "rollback"
        ? "继续同一次回滚"
        : "继续同一次升级"
    : mode === "agent"
      ? "部署智能体"
      : mode === "rollback"
        ? "回滚到此版本"
        : "升级应用";

  const confirmDialogTitle = mode === "agent"
    ? "确认部署智能体"
    : mode === "rollback"
      ? "确认回滚应用版本"
      : "确认升级应用";

  const confirmButtonLabel = mode === "agent"
    ? "确认部署"
    : mode === "rollback"
      ? "确认回滚"
      : "确认升级";

  const statusText = operation
    ? operation.status === "succeeded"
      ? mode === "agent"
        ? "智能体部署已完成"
        : mode === "rollback"
          ? "应用版本回滚已完成"
          : "应用升级已完成"
      : operation.status === "failed"
        ? mode === "rollback"
          ? "版本回滚失败，原运行应用已自动恢复"
          : "应用切换失败，原运行应用已自动恢复"
        : operation.status === "needs_attention"
          ? "升级需要管理员核对原操作"
          : operation.status === "cancelled"
            ? "应用升级已取消"
            : mode === "agent"
              ? "正在部署智能体，等待新实例就绪"
              : mode === "rollback"
                ? "正在回滚版本，等待历史实例就绪"
                : "正在升级，等待新应用就绪"
    : "";

  const modeDisabled = busy || activeCommand.current !== null;
  const modeOptions: Array<{ value: ReplacementMode; label: string; disabled?: boolean }> = [
    { value: "opl_app", label: "官方 OPL App", disabled: modeDisabled },
    { value: "agent", label: "我的智能体", disabled: modeDisabled },
    ...(context && context.rollbackTargets.length > 0 ? [{ value: "rollback" as const, label: "回滚历史版本", disabled: modeDisabled }] : [])
  ];

  return (
    <section className="panel workspace-settings-panel" aria-label="默认 App 版本升级">
      <div className="panel-title">
        <div>
          <h3>切换或升级运行应用</h3>
        </div>
      </div>
      <div className="panel-body">
        <p>可升级官方 OPL App、部署已构建的私人智能体，或回滚到上一个可用版本。提交后即使关闭页面，云端也会在后台自动完成切换，原工作空间、持久化数据与网关密钥保持不变。</p>
        {!context ? (
          <div className="panel-actions">
            <Button busy={busy} onClick={() => void chooseVersion()} variant="outline">选择升级版本</Button>
          </div>
        ) : null}
        {context ? (
          <div style={{ marginBottom: 12 }}>
            <SegmentedControl<ReplacementMode>
              ariaLabel="应用部署模式"
              onChange={(next) => void selectMode(next)}
              options={modeOptions}
              value={mode}
            />
          </div>
        ) : null}

        {context && mode === "opl_app" ? (
          runningCustomAgent ? (
            <Alert
              color="info"
              description={context.rollbackTargets.length > 0
                ? "当前工作空间正在运行私人智能体。如需切回原先的官方 OPL App，请切到「回滚历史版本」恢复原部署；如需升级智能体基座，请在「我的智能体」中基于新基座重新构建后部署。"
                : "当前工作空间正在运行私人智能体。如需升级运行基座，请在「我的智能体」中基于新基座重新构建后在此部署。"}
              title="当前正在运行私人智能体"
            />
          ) : (
            <>
              <label className="console-field">
                <span className="console-field__label">目标版本</span>
                <select
                  aria-label="目标 App 版本"
                  className="console-native-select"
                  disabled={busy || activeCommand.current !== null}
                  onChange={(event) => setTarget(event.currentTarget.value)}
                  value={target}
                >
                  <option value="">请选择版本</option>
                  {context.releases.map((release) => (
                    <option key={release.id} value={release.id}>
                      {formatRuntimeVersionOptionLabel(release, true)}
                    </option>
                  ))}
                </select>
              </label>
              {!context.releases.length ? (
                <div role="status">
                  <Alert color="info" title="当前没有获批的默认 App 版本。" />
                </div>
              ) : null}
            </>
          )
        ) : null}

        {context && mode === "agent" ? (
          <>
            <label className="console-field">
              <span className="console-field__label">目标智能体版本</span>
              <select
                aria-label="目标智能体版本"
                className="console-native-select"
                disabled={busy || activeCommand.current !== null || agentOptions === null}
                onChange={(event) => setAgentTarget(event.currentTarget.value)}
                value={agentTarget}
              >
                <option value="">请选择已就绪的智能体版本</option>
                {(agentOptions || []).map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.packageName} · {item.versionLabel}
                  </option>
                ))}
              </select>
            </label>
            {agentOptions && agentOptions.length === 0 ? (
              <div role="status">
                <Alert
                  color="info"
                  description="请先前往左侧「我的智能体」上传智能体包并完成构建，生成可部署版本后再来切换。"
                  title="当前暂无可部署的私人智能体版本"
                />
              </div>
            ) : null}
          </>
        ) : null}

        {context && mode === "rollback" ? (
          <label className="console-field">
            <span className="console-field__label">历史部署版本</span>
            <select
              aria-label="回滚目标部署"
              className="console-native-select"
              disabled={busy || activeCommand.current !== null}
              onChange={(event) => setRollbackTarget(event.currentTarget.value)}
              value={rollbackTarget}
            >
              <option value="">请选择要恢复的历史部署</option>
              {context.rollbackTargets.map((item) => (
                <option key={item.id} value={item.id}>
                  {formatRollbackTargetLabel(item)}
                </option>
              ))}
            </select>
          </label>
        ) : null}

        {error ? <Alert color="danger" description={error} title="升级未能确认" /> : null}
        {operation ? <p role="status">{statusText}</p> : null}
        {context && !terminal && !(mode === "opl_app" && runningCustomAgent) ? (
          <div className="panel-actions">
            <Button
              busy={busy}
              disabled={!activeTargetId || !csrfToken || Boolean(pending && !error)}
              onClick={() => (activeCommand.current ? submit() : setConfirmOpen(true))}
            >
              {primaryActionLabel}
            </Button>
          </div>
        ) : null}
      </div>

      <Modal
        className="console-confirm-modal"
        footer={
          <>
            <Button autoFocus onClick={() => setConfirmOpen(false)} variant="outline">取消</Button>
            <Button color="primary" onClick={() => { setConfirmOpen(false); submit(); }}>{confirmButtonLabel}</Button>
          </>
        }
        onClose={() => setConfirmOpen(false)}
        open={confirmOpen}
        title={confirmDialogTitle}
      >
        <p className="console-confirm-description">
          {mode === "agent" ? (
            <>
              确认将当前工作空间的运行应用切换为私人智能体 <strong>{selectedAgent ? `${selectedAgent.packageName} · ${selectedAgent.versionLabel}` : agentTarget}</strong>？切换期间应用会短暂重启，原工作空间域名、持久化数据和网关密钥保持不变。
            </>
          ) : mode === "rollback" ? (
            <>
              确认将当前工作空间回滚至 <strong>{selectedRollback ? formatRollbackTargetLabel(selectedRollback) : rollbackTarget}</strong>？回滚期间应用会短暂重启，原工作空间域名、持久化数据和网关密钥保持不变。
            </>
          ) : (
            <>
              确认将默认 App 升级至 <strong>{selectedRelease ? `${selectedRelease.name} · ${selectedRelease.versionLabel}` : target}</strong>？升级期间应用会短暂中断并重启，原工作空间、数据和密钥保持不变。
            </>
          )}
        </p>
      </Modal>
    </section>
  );
}
