import {
  CheckCircle2,
  ChevronLeft,
  Copy,
  Download,
  ExternalLink,
  KeyRound,
  MonitorSmartphone,
  Package,
  RefreshCw,
  Server,
  Trash2,
  X
} from "lucide-react";
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";

import {
  issueAgentCredential,
  listAgentCredentials,
  revokeAgentCredential,
  type AgentCredentialMetadataDTO,
  type IssuedAgentCredentialDTO
} from "../api/account-entitlements-api.ts";
import { formatDynamicServiceLabel } from "../api/admin-services-api.ts";
import {
  consoleSessionCacheKey,
  deleteConsoleViewCache,
  readConsoleViewCache,
  writeConsoleViewCache
} from "../app/console-read-cache.ts";
import { isControllerFeatureEnabled } from "../app/feature-modules.ts";
import { useMobileViewport } from "../app/use-mobile-viewport.ts";
import type { ConsoleController } from "../app/use-console-controller.ts";
import { buildOplProductUrl } from "../components/brand/OplBrandChrome.tsx";
import { Alert, Badge, Button, Field, InfoPopover, requestConfirm } from "../components/ui/index.ts";
import { formatDate } from "../console-model.ts";

function formatBytes(sizeBytes?: number): string {
  if (typeof sizeBytes !== "number" || !Number.isFinite(sizeBytes) || sizeBytes <= 0) return "未知";
  if (sizeBytes < 1024) return `${sizeBytes} B`;
  if (sizeBytes < 1024 * 1024) return `${(sizeBytes / 1024).toFixed(1)} KiB`;
  return `${(sizeBytes / (1024 * 1024)).toFixed(2)} MiB`;
}

function presentServiceRole(role?: string): string {
  switch ((role || "").toLowerCase()) {
    case "user":
    case "":
      return "普通用户";
    case "admin":
    case "operator":
      return "管理员";
    default:
      return role || "普通用户";
  }
}

function presentServiceLimits(limits?: Record<string, unknown>): string {
  if (!limits || Object.keys(limits).length === 0) return "";
  const labelMap: Record<string, string> = {
    maxDevices: "设备上限",
    max_devices: "设备上限",
    maxPeers: "节点上限",
    max_peers: "节点上限",
    concurrency: "并发上限",
    quota: "配额"
  };
  return Object.entries(limits)
    .map(([k, v]) => `${labelMap[k] || k}：${String(v)}`)
    .join("，");
}

function presentAudience(audience?: string): string {
  if (!audience) return "只读本地接入凭据";
  if (audience.includes("read")) return "只读本地接入凭据";
  return audience;
}

type CapabilityField<T> = { label: string; render: (item: T) => ReactNode };

function CapabilityRecords<T>({ label, items, rowKey, identity, fields }: {
  label: string;
  items: T[];
  rowKey: (item: T) => string;
  identity: CapabilityField<T>;
  fields: CapabilityField<T>[];
}) {
  const mobile = useMobileViewport();
  if (mobile) {
    return (
      <ul aria-label={label} className="capability-records">
        {items.map((item) => (
          <li key={rowKey(item)}>
            <div className="capability-record-title">{identity.render(item)}</div>
            <dl>
              {fields.map((field) => <div key={field.label}><dt>{field.label}</dt><dd>{field.render(item)}</dd></div>)}
            </dl>
          </li>
        ))}
      </ul>
    );
  }
  return (
    <div aria-label={label} className="table-wrap" role="region" tabIndex={0}>
      <table aria-label={label}>
        <thead><tr><th scope="col">{identity.label}</th>{fields.map((field) => <th key={field.label} scope="col">{field.label}</th>)}</tr></thead>
        <tbody>
          {items.map((item) => (
            <tr key={rowKey(item)}>
              <th scope="row">{identity.render(item)}</th>
              {fields.map((field) => <td key={field.label}>{field.render(item)}</td>)}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const AGENT_CREDENTIALS_CACHE_KEY = "desktop:agent-credentials";

export function DesktopCapabilitiesPage({ controller }: { controller: ConsoleController }) {
  const entState = controller.accountEntitlements;
  const entitlements = entState.value;
  const sessionScope = consoleSessionCacheKey(controller.session);
  const initialCredentials = readConsoleViewCache<AgentCredentialMetadataDTO[]>(sessionScope, AGENT_CREDENTIALS_CACHE_KEY);

  // Only non-secret credential metadata is cached; issued plaintext secrets remain ephemeral.
  const [credentials, setCredentials] = useState<{ items: AgentCredentialMetadataDTO[]; loading: boolean; error: string }>(() => ({
    items: initialCredentials ?? [],
    loading: false,
    error: ""
  }));
  const [label, setLabel] = useState("");
  const [busyIssue, setBusyIssue] = useState(false);
  const [revokingId, setRevokingId] = useState("");
  const [issuedSecret, setIssuedSecret] = useState<IssuedAgentCredentialDTO | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      setIssuedSecret(null);
    };
  }, []);

  const userId = controller.session?.user.id || "";
  const csrfToken = controller.session?.csrfToken || "";

  useEffect(() => {
    setIssuedSecret(null);
  }, [userId]);

  useEffect(() => {
    if (!userId) {
      setCredentials({ items: [], loading: false, error: "" });
      return;
    }
    const abort = new AbortController();
    const cached = readConsoleViewCache<AgentCredentialMetadataDTO[]>(sessionScope, AGENT_CREDENTIALS_CACHE_KEY);
    setCredentials((current) => ({
      items: cached ?? current.items,
      loading: true,
      error: ""
    }));
    void listAgentCredentials(abort.signal)
      .then((page) => {
        if (!abort.signal.aborted) {
          writeConsoleViewCache(sessionScope, AGENT_CREDENTIALS_CACHE_KEY, page.items);
          setCredentials({ items: page.items, loading: false, error: "" });
        }
      })
      .catch(() => {
        if (!abort.signal.aborted) {
          deleteConsoleViewCache(sessionScope, AGENT_CREDENTIALS_CACHE_KEY);
          setCredentials((current) => ({ ...current, loading: false, error: "本地连接凭据暂不可用，请稍后重试。" }));
        }
      });
    return () => abort.abort();
  }, [userId, reloadTick, controller.refreshNonce, sessionScope]);

  const handleRefresh = async () => {
    await controller.refreshCurrentPage();
  };

  const handleIssue = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = label.trim();
    if (!trimmed || !csrfToken || busyIssue) return;
    if (Array.from(trimmed).length > 128) {
      controller.flash("连接名称最多 128 个字符", "danger");
      return;
    }
    setBusyIssue(true);
    try {
      const issued = await issueAgentCredential(trimmed, csrfToken, crypto.randomUUID());
      if (!mounted.current) return;
      setIssuedSecret(issued);
      setLabel("");
      setReloadTick((value) => value + 1);
      controller.flash("已签发本地连接凭据，请立即保存或下载");
    } catch {
      if (mounted.current) controller.flash("签发本地连接凭据失败，请稍后重试", "danger");
    } finally {
      if (mounted.current) setBusyIssue(false);
    }
  };

  const handleDownloadSecret = () => {
    if (!issuedSecret) return;
    const payload = JSON.stringify({
      id: issuedSecret.id,
      label: issuedSecret.label,
      audience: issuedSecret.audience,
      issuedAt: issuedSecret.issuedAt,
      expiresAt: issuedSecret.expiresAt,
      credential: issuedSecret.credential
    }, null, 2);
    const blob = new Blob([payload], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = "opl-cloud-credential.json";
    anchor.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const handleRevoke = async (entry: AgentCredentialMetadataDTO) => {
    if (!csrfToken || revokingId) return;
    const confirmed = await requestConfirm({
      title: "撤销本地连接凭据",
      description: `确认撤销「${entry.label}」？撤销后本地 OPL App 或 Codex MCP 将无法继续使用该凭据。`,
      confirmLabel: "确认撤销",
      tone: "danger"
    });
    if (!confirmed || !mounted.current) return;
    setRevokingId(entry.id);
    try {
      await revokeAgentCredential(entry.id, csrfToken, crypto.randomUUID());
      if (!mounted.current) return;
      if (issuedSecret?.id === entry.id) setIssuedSecret(null);
      setReloadTick((value) => value + 1);
      controller.flash("连接凭据已撤销");
    } catch {
      if (mounted.current) controller.flash("撤销失败，请刷新连接状态后重试", "danger");
    } finally {
      if (mounted.current) setRevokingId("");
    }
  };

  const linkRelayEnabled = isControllerFeatureEnabled(controller, "link_relay_entitlements");
  const companionServicesEnabled = isControllerFeatureEnabled(controller, "companion_service_grants");
  const softwareDeliveryEnabled = isControllerFeatureEnabled(controller, "restricted_software_delivery");
  const agentCredentialsEnabled = isControllerFeatureEnabled(controller, "agent_local_credentials");
  const anyCapabilityEnabled = linkRelayEnabled || companionServicesEnabled || softwareDeliveryEnabled || agentCredentialsEnabled;
  const linkWebHref = buildOplProductUrl("link");
  const linkRemoteService = entitlements?.services?.available
    ? entitlements.services.items.find((svc) => svc.serviceId === "link_remote")
    : undefined;

  return (
    <section className="overview-page" data-slide="C-CON-01">
      <header className="desktop-page-header">
        <div className="desktop-page-header-copy">
          <Button onClick={() => controller.navigate("/console/overview")} size="sm" variant="ghost">
            <ChevronLeft aria-hidden size={16} />返回概览
          </Button>
          <div className="inspector-capability-row__title">
            <h2>桌面与本地能力</h2>
            <InfoPopover label="桌面与本地能力说明" title="能力与凭据">
              <p>汇总当前账号已授权的 OPL Link 中继、配套云服务、受限软件包与本地 OPL App / Codex MCP 连接凭据。</p>
            </InfoPopover>
          </div>
        </div>
        <Button disabled={entState.loading || credentials.loading} onClick={() => void handleRefresh()} size="sm" variant="outline">
          <RefreshCw aria-hidden size={15} />刷新状态
        </Button>
      </header>

      {entState.error ? (
        <Alert
          actions={<Button onClick={() => void handleRefresh()} size="sm" variant="outline">重试</Button>}
          color="warning"
          description={entState.error}
          title="能力权益暂不可用"
        />
      ) : null}

      <div className="desktop-capabilities-stack">
        {!anyCapabilityEnabled ? (
          <section className="panel" aria-label="桌面与本地能力">
            <Alert
              color="info"
              description="当前实例暂未启用跨设备连接中继、配套云服务、受限软件分发或本地连接凭据能力。"
              title="暂未开放桌面与本地能力"
            />
          </section>
        ) : null}
        {linkRelayEnabled ? (
        <section className="panel" aria-label="OPL Link 跨设备工作台">
          <div className="panel-title">
            <div>
              <h2><MonitorSmartphone aria-hidden size={18} /> OPL Link 跨设备工作台与连接中继</h2>
              <span>使用同一 OPL Cloud / OPL Gateway 账号免配置连接云端工作空间与 Mac / Windows / Linux / Android 平板设备</span>
            </div>
            <div className="panel-actions">
              {entitlements?.linkRelay.available ? (
                <Badge color={entitlements.linkRelay.enabled ? "success" : "secondary"}>
                  <span aria-hidden="true" className={`ss-dot ${entitlements.linkRelay.enabled ? "ss-dot--ok" : "ss-dot--muted"}`} />
                  {entitlements.linkRelay.enabled ? "已开通" : "未开通"}
                </Badge>
              ) : null}
              <a className="console-link-button" href={linkWebHref} rel="noopener noreferrer" target="_blank">
                打开 OPL Link 网页版<ExternalLink aria-hidden size={14} />
              </a>
            </div>
          </div>
          <p className="workspace-launch-note">
            在手机、平板或网页端（link.medopl.com）直接使用当前 OPL Cloud / OPL Gateway 账号登录，即可访问已关联设备与云端工作空间，无需额外签发本地连接凭据；同一账号额度与模型分组实时通用。
          </p>
          {!entitlements && entState.loading ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取权限状态…</div>
          ) : !entitlements ? (
            <p className="workspace-launch-note">暂无法获取跨设备连接中继状态。</p>
          ) : !entitlements.linkRelay.available ? (
            <Alert color="warning" description="暂时无法查询 OPL Link 云端安全中转准入状态，不影响其它能力使用。" title="OPL Link 云端安全中转状态暂不可用" />
          ) : entitlements.linkRelay.enabled ? (
            <dl className="data-list">
              <div><dt>云端安全中转</dt><dd>已允许使用 OPL Link 云端安全中转（含网页端与 NAT 穿透转发）</dd></div>
              {linkRemoteService ? (
                <div><dt>直连与设备发现</dt><dd>{linkRemoteService.effectiveEnabled ? "已生效（同账号自动发现设备）" : "未开通"}</dd></div>
              ) : null}
              {entitlements.linkRelay.updatedAt ? <div><dt>授权更新时间</dt><dd>{formatDate(entitlements.linkRelay.updatedAt, true)}</dd></div> : null}
              <div><dt>账户身份</dt><dd>{entitlements.linkRelay.isBootstrapAdmin || entitlements.linkRelay.isPlatformAdmin ? "平台管理员" : "已授权用户"}</dd></div>
            </dl>
          ) : (
            <Alert color="info" description="当前账号尚未加入 OPL Link 云端安全中转白名单；局域网直连可通过移动端应用发起，如需启用网页端或跨网转发请联系平台管理员。" title="尚未开通 OPL Link 云端安全中转" />
          )}
        </section>
        ) : null}

        {companionServicesEnabled ? (
        <section className="panel" aria-label="配套云服务能力">
          <div className="panel-title">
            <div>
              <h2><Server aria-hidden size={18} /> 配套云服务能力</h2>
              <span>关联扩展云服务准入与配额</span>
            </div>
          </div>
          {!entitlements && entState.loading ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取配套云服务…</div>
          ) : !entitlements ? (
            <p className="workspace-launch-note">暂无法获取配套云服务列表。</p>
          ) : !entitlements.services.available ? (
            <Alert color="warning" description="暂时无法读取配套云服务权限，请稍后刷新重试。" title="配套服务状态暂不可用" />
          ) : entitlements.services.items.length === 0 ? (
            <p className="workspace-launch-note">当前实例暂未配置额外配套云服务。</p>
          ) : (
            <CapabilityRecords
              label="配套服务权限明细"
              items={entitlements.services.items}
              rowKey={(svc) => svc.serviceId}
              identity={{
                label: "服务",
                render: (svc) => (
                  <>
                    <strong>{formatDynamicServiceLabel(svc.serviceId, svc.displayName)}</strong>
                    {svc.description ? <div><small>{svc.description}</small></div> : null}
                  </>
                )
              }}
              fields={[
                { label: "状态", render: (svc) => (
                  <Badge color={svc.effectiveEnabled ? "success" : svc.enabled ? "warning" : "secondary"}>
                    {svc.effectiveEnabled ? "已生效" : svc.enabled ? "待激活（需网关启用）" : "未开通"}
                  </Badge>
                ) },
                { label: "角色", render: (svc) => presentServiceRole(svc.role) },
                { label: "服务入口", render: (svc) => {
                  const targetUrl = (svc.homepageUrl || svc.origin || "").trim();
                  if (/^https:\/\//i.test(targetUrl)) {
                    return (
                      <a className="capability-entry-link" href={targetUrl} rel="noopener noreferrer" target="_blank">
                        <code>{svc.origin || targetUrl}</code><ExternalLink aria-hidden size={13} />
                      </a>
                    );
                  }
                  return svc.origin ? <code>{svc.origin}</code> : "—";
                } },
                { label: "有效期 / 配额", render: (svc) => [
                  svc.expiresAt ? `至 ${formatDate(svc.expiresAt)}` : "长期有效",
                  presentServiceLimits(svc.limits)
                ].filter(Boolean).join(" · ") }
              ]}
            />
          )}
        </section>
        ) : null}

        {softwareDeliveryEnabled ? (
        <section className="panel" aria-label="受限软件分发中心">
          <div className="panel-title">
            <div>
              <h2><Package aria-hidden size={18} /> 受限软件中心</h2>
              <span>面向 OPL App 与授权终端的校验签名归档</span>
            </div>
          </div>
          {!entitlements && entState.loading ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取软件授权…</div>
          ) : !entitlements ? (
            <p className="workspace-launch-note">暂无法获取软件白名单信息。</p>
          ) : !entitlements.softwarePackages.available ? (
            <Alert color="warning" description="暂时无法读取软件白名单，请稍后刷新重试。" title="软件白名单暂不可用" />
          ) : entitlements.softwarePackages.items.length === 0 ? (
            <p className="workspace-launch-note">当前账号暂无已授权的受限软件包；如需使用相关受限工具包，请联系管理员授予白名单。</p>
          ) : (
            <>
              <CapabilityRecords
                label="软件包明细"
                items={entitlements.softwarePackages.items}
                rowKey={(pkg) => pkg.packageId}
                identity={{ label: "软件包", render: (pkg) => <>
                  <strong>{pkg.displayName || pkg.packageId}</strong>
                  {pkg.summary ? <div><small>{pkg.summary}</small></div> : null}
                </> }}
                fields={[
                  { label: "状态", render: (pkg) => <Badge color={pkg.enabled ? "success" : "secondary"}>{pkg.enabled ? "已授权" : "未授权"}</Badge> },
                  { label: "版本 / 大小", render: (pkg) => <>
                    {pkg.catalogAvailable ? `${pkg.version || "—"} · ${formatBytes(pkg.sizeBytes)}` : "目录待配置"}
                    {pkg.expiresAt ? <div><small>至 {formatDate(pkg.expiresAt)}</small></div> : null}
                  </> },
                  { label: "SHA-256 校验", render: (pkg) => pkg.sha256 ? (
                    <div className="capability-sha-inline">
                      <code>{pkg.sha256.slice(0, 12)}…</code>
                      <Button aria-label={`复制 ${pkg.packageId} 校验值`} onClick={() => void controller.copyText(pkg.sha256, "校验摘要已复制")} size="sm" variant="ghost">
                        <Copy aria-hidden size={14} />
                      </Button>
                    </div>
                  ) : "—" }
                ]}
              />
              <p className="workspace-launch-note">已授权软件可在 OPL App 客户端同步下载，或在终端使用个人 API 密钥拉取并验证 SHA-256。</p>
            </>
          )}
        </section>
        ) : null}

        {agentCredentialsEnabled ? (
        <section className="panel" aria-label="本地连接与凭据">
          <div className="panel-title">
            <div>
              <h2><KeyRound aria-hidden size={18} /> 本地连接与凭据（OPL App / Codex MCP）</h2>
              <span>签发限时只读凭据，让本地 OPL App 或 Codex MCP 查看方案、工作空间、报价与进度</span>
            </div>
            <a className="console-link-button" href="/api/v2/agent/connections" rel="noopener noreferrer" target="_blank">
              独立连接页 <ExternalLink aria-hidden size={14} />
            </a>
          </div>

          <form className="desktop-credential-form" onSubmit={handleIssue}>
            <Field
              label="连接名称"
              maxLength={128}
              onChange={(event) => setLabel(event.currentTarget.value)}
              placeholder="例如：MacBook OPL App 或我的 Codex"
              required
              value={label}
            />
            <Button busy={busyIssue} color="primary" disabled={busyIssue || !label.trim() || !csrfToken} type="submit">
              <CheckCircle2 aria-hidden size={15} />签发连接凭据
            </Button>
          </form>

          {issuedSecret ? (
            <div className="keys-secret" role="status">
              <div>
                <span><strong>连接凭据已就绪</strong> · {issuedSecret.label}</span>
                <code>{issuedSecret.credential}</code>
                <small>有效期至 {formatDate(issuedSecret.expiresAt, true)} · 明文仅显示一次，请立即下载或复制</small>
              </div>
              <div className="keys-secret__actions">
                <Button onClick={handleDownloadSecret} size="sm" variant="outline"><Download aria-hidden size={14} />下载 JSON</Button>
                <Button onClick={() => void controller.copyText(issuedSecret.credential, "连接凭据已复制")} size="sm" variant="outline"><Copy aria-hidden size={14} />复制凭据</Button>
                <Button aria-label="关闭凭据展示" onClick={() => setIssuedSecret(null)} size="sm" variant="ghost"><X aria-hidden size={14} />关闭</Button>
              </div>
            </div>
          ) : null}

          {credentials.error ? (
            <Alert color="warning" description={credentials.error} title="连接列表读取失败" />
          ) : credentials.loading && credentials.items.length === 0 ? (
            <div className="source-loading" role="status"><span className="spinner" />正在读取已授权连接…</div>
          ) : credentials.items.length === 0 ? (
            <p className="workspace-launch-note">暂无本地连接凭据，可在上方填写名称直接签发。</p>
          ) : (
            <CapabilityRecords
              label="本地连接凭据列表"
              items={credentials.items.map((item) => ({
                ...item,
                active: !item.revokedAt && Date.parse(item.expiresAt) > Date.now()
              }))}
              rowKey={(item) => item.id}
              identity={{ label: "连接名称", render: (item) => <>
                <strong>{item.label}</strong><div><small>{presentAudience(item.audience)}</small></div>
              </> }}
              fields={[
                { label: "状态", render: (item) => <Badge color={item.active ? "success" : "secondary"}>
                  {item.revokedAt ? "已撤销" : item.active ? "有效" : "已过期"}
                </Badge> },
                { label: "签发 / 过期时间", render: (item) => <>
                  <div><small>签发：{formatDate(item.issuedAt, true)}</small></div>
                  <div><small>过期：{formatDate(item.expiresAt, true)}</small></div>
                </> },
                { label: "操作", render: (item) => item.active ? (
                  <Button busy={revokingId === item.id} color="danger" disabled={Boolean(revokingId)} onClick={() => void handleRevoke(item)} size="sm" variant="outline">
                    <Trash2 aria-hidden size={14} />撤销
                  </Button>
                ) : "—" }
              ]}
            />
          )}
        </section>
        ) : null}
      </div>
    </section>
  );
}
