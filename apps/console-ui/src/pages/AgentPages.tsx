import { ChevronLeft, LockKeyhole, Plus, Rocket } from "lucide-react";
import { useEffect, useRef, useState } from "react";

import { getJson } from "../api/console-api.ts";
import type { AuthSession, WorkspaceOwnerDTO } from "../api/dtos.ts";
import { listWorkspaceOwnerRows } from "../api/workspaces-api.ts";
import { hasCloudTenantAccess, isPermissionDeniedError } from "../app/authorization-error.ts";
import {
  consoleSessionCacheKey,
  deleteConsoleViewCache,
  readConsoleViewCache,
  writeConsoleViewCache
} from "../app/console-read-cache.ts";
import type { CustomerConsoleRoute } from "../app/console-router.ts";
import { presentAgentStatus } from "../app/workspace-experience-model.ts";
import { Alert, Badge, Button, Modal } from "../components/ui/index.ts";
import "./agents.css";

type Package = {
  id: string;
  name: string;
  description?: string;
  visibility?: string;
  status?: string;
  latestReadyVersionId?: string;
  createdAt?: string;
  updatedAt?: string;
};
type PackageVersion = {
  id: string;
  packageId: string;
  versionLabel?: string;
  status?: string;
  createdAt?: string;
};
type CapabilityVersion = {
  id: string;
  packageId?: string;
  packageVersionId?: string;
  buildJobId?: string;
  versionLabel?: string;
  status?: string;
  referenceCount?: number | string;
  provenance?: string;
  createdAt?: string;
};
type BuildJob = {
  id: string;
  packageVersionId?: string;
  status?: string;
  stage?: string;
  resultCapabilityVersionId?: string;
  retryAllowed?: boolean;
  errorCode?: string;
};
type Page<T> = { items: T[]; nextCursor?: string };
type AgentDetailRoute = Extract<CustomerConsoleRoute, { kind: "customer.agent-detail" }>;

const base = "/api/v2";

async function pages<T>(path: string, signal: AbortSignal): Promise<T[]> {
  const items: T[] = [];
  let cursor = "";
  do {
    const separator = path.includes("?") ? "&" : "?";
    const page = await getJson<Page<T>>(`${path}${separator}cursor=${encodeURIComponent(cursor)}`, { signal });
    items.push(...page.items);
    cursor = page.nextCursor || "";
  } while (cursor);
  return items;
}

function AgentStatus({ value }: { value?: string }) {
  const tone = value === "ready" || value === "active" || value === "succeeded" ? "success"
    : value === "failed" || value === "rejected" || value === "revoked" ? "danger"
    : value === "building" || value === "running" || value === "validating" || value === "pushing" || value === "registering" || value === "queued" ? "warning"
    : "secondary";
  return <Badge className="agent-status" color={tone}>{presentAgentStatus(value)}</Badge>;
}

type AgentController = { navigate: (path: string) => void; session?: AuthSession | null; refreshNonce?: number };

type AgentDetailSnapshot = {
  agent: Package;
  packageVersions: PackageVersion[];
  capabilityVersions: CapabilityVersion[];
  builds: Record<string, BuildJob>;
};

const AGENTS_LIST_CACHE_KEY = "agents:list";

function agentDetailCacheKey(packageId: string): string {
  return `agents:detail:${packageId}`;
}

function AgentDirectory({ controller }: { controller: AgentController }) {
  const sessionScope = consoleSessionCacheKey(controller.session);
  const initialPackages = readConsoleViewCache<Package[]>(sessionScope, AGENTS_LIST_CACHE_KEY);
  const [packages, setPackages] = useState<Package[]>(() => initialPackages ?? []);
  const [loading, setLoading] = useState(!initialPackages);
  const [error, setError] = useState("");
  const [restricted, setRestricted] = useState(false);
  const abortRef = useRef<AbortController | null>(null);
  const tenantAllowed = controller.session === undefined || hasCloudTenantAccess(controller.session);

  const load = () => {
    abortRef.current?.abort();
    if (!tenantAllowed) {
      deleteConsoleViewCache(sessionScope, AGENTS_LIST_CACHE_KEY);
      setPackages([]);
      setError("");
      setRestricted(true);
      setLoading(false);
      return;
    }
    const cached = readConsoleViewCache<Package[]>(sessionScope, AGENTS_LIST_CACHE_KEY);
    if (cached) setPackages(cached);
    const abort = new AbortController();
    abortRef.current = abort;
    setRestricted(false);
    setLoading(true);
    setError("");
    void pages<Package>(`${base}/packages`, abort.signal).then((items) => {
      writeConsoleViewCache(sessionScope, AGENTS_LIST_CACHE_KEY, items);
      setPackages(items);
      setLoading(false);
    }).catch((reason: unknown) => {
      if (!abort.signal.aborted) {
        deleteConsoleViewCache(sessionScope, AGENTS_LIST_CACHE_KEY);
        if (isPermissionDeniedError(reason)) {
          setRestricted(true);
          setError("");
        } else {
          setError(reason instanceof Error ? reason.message : "暂时无法读取智能体列表，请稍后重试。");
        }
        setLoading(false);
      }
    });
  };

  useEffect(() => {
    load();
    return () => abortRef.current?.abort();
  }, [tenantAllowed, controller.refreshNonce, sessionScope]);

  return <section className="panel agents-page">
    <div className="panel-title">
      <div><h2>我的智能体</h2></div>
      <div className="agent-page-actions">
        {restricted ? (
          <Button onClick={() => controller.navigate("/console/api")} size="sm" variant="ghost">前往 OPL Gateway</Button>
        ) : (
          <>
            <Button color="primary" onClick={() => controller.navigate("/console/publisher")}><Plus aria-hidden size={16} />上传智能体</Button>
            <Button onClick={load} variant="outline">刷新</Button>
          </>
        )}
      </div>
    </div>
    {loading && packages.length === 0 && <div className="source-loading" role="status"><span className="spinner" />正在加载智能体…</div>}
    {restricted && !loading && (
      <div className="source-notice" data-notice-kind="permission" role="status">
        <span className="source-notice__icon" aria-hidden="true"><LockKeyhole size={20} /></span>
        <h3>智能体功能尚未开通</h3>
        <p>当前账号尚未开通工作空间与智能体白名单，请联系管理员；OPL Gateway 与 API 余额仍可正常使用。</p>
        <div className="source-notice__action"><Button onClick={() => controller.navigate("/console/overview")} size="sm" variant="outline">返回概览</Button></div>
      </div>
    )}
    {error && !restricted && <Alert color="warning" description={error} title="读取失败" />}
    {!loading && !error && !restricted && packages.length === 0 && <div className="empty-panel" role="status">还没有上传智能体，点击右上角上传你的第一个智能体。</div>}
    {!restricted && packages.length > 0 && <div className="agents-grid">
      {packages.map((agent) => <article className="agent-card" key={agent.id}>
        <div><h3>{agent.name || "未命名智能体"}</h3><p>{agent.description || "暂无简介"}</p></div>
        <dl>
          <div><dt>状态</dt><dd><AgentStatus value={agent.status} /></dd></div>
          <div><dt>可用版本</dt><dd>{agent.latestReadyVersionId ? "已就绪" : "暂无"}</dd></div>
        </dl>
        <div className="agent-card__actions">
          <Button onClick={() => controller.navigate(`/console/agents/${encodeURIComponent(agent.id)}`)} variant="outline">查看详情</Button>
        </div>
      </article>)}
    </div>}
  </section>;
}

function AgentDetail({ route, controller }: { route: AgentDetailRoute; controller: AgentController }) {
  const sessionScope = consoleSessionCacheKey(controller.session);
  const detailKey = agentDetailCacheKey(route.packageId);
  const initialDetail = readConsoleViewCache<AgentDetailSnapshot>(sessionScope, detailKey);
  const [agent, setAgent] = useState<Package | null>(() => initialDetail?.agent ?? null);
  const [packageVersions, setPackageVersions] = useState<PackageVersion[]>(() => initialDetail?.packageVersions ?? []);
  const [capabilityVersions, setCapabilityVersions] = useState<CapabilityVersion[]>(() => initialDetail?.capabilityVersions ?? []);
  const [builds, setBuilds] = useState<Record<string, BuildJob>>(() => initialDetail?.builds ?? {});
  const [loading, setLoading] = useState(!initialDetail);
  const [error, setError] = useState("");
  const [restricted, setRestricted] = useState(false);
  const [deployModalTarget, setDeployModalTarget] = useState<{ capabilityVersionId: string; versionLabel: string } | null>(null);
  const [activeWorkspaces, setActiveWorkspaces] = useState<WorkspaceOwnerDTO[] | null>(null);
  const [selectedWorkspaceId, setSelectedWorkspaceId] = useState("");
  const [workspacesLoading, setWorkspacesLoading] = useState(false);
  const [workspacesError, setWorkspacesError] = useState("");
  const abortRef = useRef<AbortController | null>(null);
  const tenantAllowed = controller.session === undefined || hasCloudTenantAccess(controller.session);

  const openDeployToWorkspaceModal = (capabilityVersionId: string, versionLabel?: string) => {
    setDeployModalTarget({ capabilityVersionId, versionLabel: versionLabel || capabilityVersionId });
    setWorkspacesError("");
    if (activeWorkspaces !== null) return;
    setWorkspacesLoading(true);
    void listWorkspaceOwnerRows().then((rows) => {
      const running = rows.filter((row) => row.status === "active");
      setActiveWorkspaces(running);
      if (running.length > 0) {
        setSelectedWorkspaceId(running[0]!.id);
      }
    }).catch((reason: unknown) => {
      setWorkspacesError(reason instanceof Error ? reason.message : "暂时无法读取运行中的工作空间列表");
    }).finally(() => {
      setWorkspacesLoading(false);
    });
  };

  const load = () => {
    abortRef.current?.abort();
    if (!tenantAllowed) {
      deleteConsoleViewCache(sessionScope, detailKey);
      setAgent(null);
      setError("");
      setRestricted(true);
      setLoading(false);
      return;
    }
    const cached = readConsoleViewCache<AgentDetailSnapshot>(sessionScope, detailKey);
    if (cached) {
      setAgent(cached.agent);
      setPackageVersions(cached.packageVersions);
      setCapabilityVersions(cached.capabilityVersions);
      setBuilds(cached.builds);
    }
    const abort = new AbortController();
    abortRef.current = abort;
    setRestricted(false);
    setLoading(true);
    setError("");
    void (async () => {
      try {
        const packageId = encodeURIComponent(route.packageId);
        const [packageRead, packageVersionRead, capabilityRead] = await Promise.all([
          getJson<Package>(`${base}/packages/${packageId}`, { signal: abort.signal }),
          pages<PackageVersion>(`${base}/packages/${packageId}/versions`, abort.signal),
          pages<CapabilityVersion>(`${base}/capability-versions?packageId=${packageId}`, abort.signal)
        ]);
        const buildEntries = await Promise.all(capabilityRead.filter((version) => version.buildJobId).map(async (version) => {
          const build = await getJson<BuildJob>(`${base}/builds/${encodeURIComponent(version.buildJobId || "")}`, { signal: abort.signal });
          return [version.id, build] as const;
        }));
        if (abort.signal.aborted) return;
        const buildMap = Object.fromEntries(buildEntries);
        writeConsoleViewCache<AgentDetailSnapshot>(sessionScope, detailKey, {
          agent: packageRead,
          packageVersions: packageVersionRead,
          capabilityVersions: capabilityRead,
          builds: buildMap
        });
        setAgent(packageRead);
        setPackageVersions(packageVersionRead);
        setCapabilityVersions(capabilityRead);
        setBuilds(buildMap);
        setLoading(false);
      } catch (reason) {
        if (!abort.signal.aborted) {
          deleteConsoleViewCache(sessionScope, detailKey);
          if (isPermissionDeniedError(reason)) {
            setRestricted(true);
            setError("");
          } else {
            setError(reason instanceof Error ? reason.message : "暂时无法读取智能体详情，请稍后重试。");
          }
          setLoading(false);
        }
      }
    })();
  };

  useEffect(() => {
    load();
    return () => abortRef.current?.abort();
  }, [route.packageId, tenantAllowed, controller.refreshNonce, sessionScope]);

  return <section className="panel agents-page agent-detail-page">
    <div className="panel-title">
      <div>
        <Button onClick={() => controller.navigate("/console/agents")} size="sm" variant="ghost"><ChevronLeft aria-hidden size={16} />返回智能体</Button>
        <h2>{agent?.name || "智能体详情"}</h2>
      </div>
      <div className="agent-page-actions">
        {restricted ? null : (
          <>
            <Button color="primary" onClick={() => controller.navigate(`/console/publisher?packageId=${encodeURIComponent(route.packageId)}`)}><Plus aria-hidden size={16} />上传新版本</Button>
            <Button onClick={load} variant="outline">刷新</Button>
          </>
        )}
      </div>
    </div>
    {loading && !agent && <div className="source-loading" role="status"><span className="spinner" />正在加载智能体版本…</div>}
    {restricted && !loading && (
      <div className="source-notice" data-notice-kind="permission" role="status">
        <span className="source-notice__icon" aria-hidden="true"><LockKeyhole size={20} /></span>
        <h3>智能体功能尚未开通</h3>
        <p>当前账号尚未开通工作空间与智能体白名单，请联系管理员；OPL Gateway 与 API 余额仍可正常使用。</p>
        <div className="source-notice__action"><Button onClick={() => controller.navigate("/console/overview")} size="sm" variant="outline">返回概览</Button></div>
      </div>
    )}
    {error && !restricted && <Alert color="warning" description={error} title="读取失败" />}
    {!restricted && agent && <>
      <section className="agent-summary" aria-label="智能体信息">
        <h3>基本信息</h3>
        <dl>
          <div><dt>简介</dt><dd>{agent.description || "未填写"}</dd></div>
          <div><dt>状态</dt><dd><AgentStatus value={agent.status} /></dd></div>
          <div><dt>可用版本</dt><dd>{agent.latestReadyVersionId ? "已就绪" : "暂无"}</dd></div>
          <div><dt>智能体编号</dt><dd><code>{agent.id}</code></dd></div>
        </dl>
      </section>
      <section aria-label="智能体版本">
        <h3>版本记录</h3>
        <div className="agent-version-list">
          {packageVersions.length === 0 && <p>暂无上传版本，点击右上角「上传新版本」开始构建。</p>}
          {packageVersions.map((version) => {
            const capability = capabilityVersions.find((item) => item.packageVersionId === version.id);
            const build = capability ? builds[capability.id] : undefined;
            const deployable = capability?.status === "ready";
            return <article className="agent-version" key={version.id}>
              <div className="agent-version__head">
                <div>
                  <h4>{version.versionLabel || "未命名版本"}</h4>
                  <p>上传状态：<AgentStatus value={version.status} /></p>
                </div>
                <div className="agent-version__actions">
                  <Badge color={deployable ? "success" : "secondary"}>{deployable ? "版本已可部署" : "暂不可部署"}</Badge>
                  {deployable && capability ? (
                    <>
                      <Button
                        onClick={() => openDeployToWorkspaceModal(capability.id, version.versionLabel)}
                        size="sm"
                        variant="outline"
                      >
                        部署到已有工作空间
                      </Button>
                      <Button color="primary" onClick={() => controller.navigate(`/console/workspaces/new?capabilityVersionId=${encodeURIComponent(capability.id)}`)} size="sm">
                        <Rocket aria-hidden size={14} />创建工作空间
                      </Button>
                    </>
                  ) : null}
                </div>
              </div>
              <dl>
                <div><dt>来源</dt><dd>{capability ? `${({ build: "平台构建", legacy_application: "历史应用" } as Record<string, string>)[capability.provenance || ""] || capability.provenance || "平台构建"}${capability.buildJobId ? ` · 构建 ${capability.buildJobId}` : ""}` : "未构建"}</dd></div>
                <div><dt>使用中的工作空间</dt><dd>{capability ? String(capability.referenceCount ?? "-") : "-"}</dd></div>
                {build && <div><dt>构建进度</dt><dd>{presentAgentStatus(build.stage || build.status)}{build.errorCode ? ` · ${build.errorCode}` : ""}</dd></div>}
              </dl>
            </article>;
          })}
        </div>
      </section>
    </>}
    <Modal
      className="console-confirm-modal"
      footer={
        <>
          <Button onClick={() => setDeployModalTarget(null)} variant="outline">取消</Button>
          {activeWorkspaces && activeWorkspaces.length === 0 && deployModalTarget ? (
            <Button
              color="primary"
              onClick={() => {
                const capId = deployModalTarget.capabilityVersionId;
                setDeployModalTarget(null);
                controller.navigate(`/console/workspaces/new?capabilityVersionId=${encodeURIComponent(capId)}`);
              }}
            >
              新建工作空间并部署
            </Button>
          ) : (
            <Button
              color="primary"
              disabled={!selectedWorkspaceId || !deployModalTarget}
              onClick={() => {
                if (!selectedWorkspaceId || !deployModalTarget) return;
                const capId = deployModalTarget.capabilityVersionId;
                setDeployModalTarget(null);
                controller.navigate(`/console/workspaces/${encodeURIComponent(selectedWorkspaceId)}?deployCapabilityVersionId=${encodeURIComponent(capId)}`);
              }}
            >
              前往部署
            </Button>
          )}
        </>
      }
      onClose={() => setDeployModalTarget(null)}
      open={deployModalTarget !== null}
      title="部署到已有工作空间"
    >
      <div style={{ display: "grid", gap: 12 }}>
        <p className="console-confirm-description">
          选择要运行 <strong>{agent?.name || "智能体"} · {deployModalTarget?.versionLabel}</strong> 的工作空间。切换后原工作空间的独立域名、持久化数据与 OPL Gateway 计费绑定保持不变。
        </p>
        {workspacesLoading ? <div className="source-loading" role="status"><span className="spinner" />正在读取运行中的工作空间…</div> : null}
        {workspacesError ? <Alert color="warning" description={workspacesError} title="读取失败" /> : null}
        {!workspacesLoading && activeWorkspaces && activeWorkspaces.length > 0 ? (
          <label className="console-field">
            <span className="console-field__label">目标工作空间</span>
            <select
              aria-label="目标工作空间"
              className="console-native-select"
              onChange={(event) => setSelectedWorkspaceId(event.currentTarget.value)}
              value={selectedWorkspaceId}
            >
              {activeWorkspaces.map((ws) => (
                <option key={ws.id} value={ws.id}>
                  {ws.name || ws.id} ({ws.id})
                </option>
              ))}
            </select>
          </label>
        ) : null}
        {!workspacesLoading && activeWorkspaces && activeWorkspaces.length === 0 ? (
          <Alert
            color="info"
            description="当前没有处于运行中（active）的工作空间，可直接新建一个工作空间并部署该智能体版本。"
            title="暂无运行中的工作空间"
          />
        ) : null}
      </div>
    </Modal>
  </section>;
}

export function AgentPages({ controller, route }: { controller: AgentController; route: Extract<CustomerConsoleRoute, { kind: "customer.agents" | "customer.agent-detail" }> }) {
  return route.kind === "customer.agents" ? <AgentDirectory controller={controller} /> : <AgentDetail key={route.packageId} controller={controller} route={route} />;
}
