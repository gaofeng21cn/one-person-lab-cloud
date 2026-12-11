import { useEffect, useState } from "react";

import { getAgentDelivery, type AgentDeliveryDTO, type AgentDeliveryOwnerFact } from "../../api/delivery-api.ts";
import { presentAgentStatus } from "../../app/workspace-experience-model.ts";

interface AgentDeliveryState {
  value: AgentDeliveryDTO | null;
  loading: boolean;
  error: string;
}

function ownerLabel(owner: string): string {
  switch (owner) {
    case "capability": return "智能体能力";
    case "build": return "构建服务";
    case "workspace": return "工作空间";
    case "serve": return "运行接入";
    default: return owner;
  }
}

function presentDeliveryFactState(state: string): string {
  const normalized = state.trim().replace(/^[A-Z0-9_]+_STATUS_ENUM_/, "").toLowerCase();
  switch (normalized) {
    case "available":
      return "可用";
    case "unavailable":
      return "不可用";
    case "missing":
      return "缺失";
    case "unknown":
    case "unspecified":
      return "待确认";
    case "not_applicable":
      return "默认应用内置（无需独立配置）";
    case "active":
      return "运行中";
    case "creating":
      return "开通中";
    case "stopped":
    case "stopped_hot":
      return "已停止";
    case "archiving":
      return "归档中";
    case "archived_cold":
      return "已冷归档";
    case "restoring":
      return "恢复中";
    case "deleting":
      return "删除中";
    case "deleted":
      return "已删除";
    case "expired":
      return "已到期";
    default:
      return presentAgentStatus(normalized);
  }
}

function OwnerRow({ fact }: { fact: AgentDeliveryOwnerFact }) {
  const digest = typeof fact.details.artifactDigest === "string" ? fact.details.artifactDigest : "";
  const accessUrl = typeof fact.details.accessUrl === "string" ? fact.details.accessUrl : "";
  const runtimeVersionId = typeof fact.details.runtimeVersionId === "string" ? fact.details.runtimeVersionId : "";
  return <div>
    <dt>{ownerLabel(fact.owner)}</dt>
    <dd>
      <span>{presentDeliveryFactState(fact.state)}</span>
      {runtimeVersionId ? <small> 运行版本：{runtimeVersionId}</small> : null}
      {digest ? <small> 制品摘要：{digest}</small> : null}
      {accessUrl ? <small> 访问地址：{accessUrl}</small> : null}
    </dd>
  </div>;
}

// AgentDeliveryPanel renders the same owner facts the BFF read for the Agent
// delivery chain of one Workspace. A missing owner read is shown as an explicit
// failure rather than a blank or invented value.
export function AgentDeliveryPanel({ workspaceId }: { workspaceId: string }) {
  const [state, setState] = useState<AgentDeliveryState>({ value: null, loading: true, error: "" });

  useEffect(() => {
    const controller = new AbortController();
    setState({ value: null, loading: true, error: "" });
    getAgentDelivery(workspaceId, { signal: controller.signal })
      .then((value) => setState({ value, loading: false, error: "" }))
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        setState({ value: null, loading: false, error: error instanceof Error ? error.message : "delivery_read_failed" });
      });
    return () => controller.abort();
  }, [workspaceId]);

  if (state.loading) return <div className="source-loading" aria-live="polite"><span className="spinner" />正在读取交付链</div>;
  if (state.error || !state.value) {
    return <dl className="data-list"><div>
      <dt>交付链</dt>
      <dd><code>{state.error || "交付状态暂不可用"}</code></dd>
    </div></dl>;
  }
  const value = state.value;
  return <dl className="data-list">
    <OwnerRow fact={value.workspace} />
    <OwnerRow fact={value.capabilityVersion} />
    <OwnerRow fact={value.build} />
    <OwnerRow fact={value.serve} />
  </dl>;
}
