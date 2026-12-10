import { Plus } from "lucide-react";
import { useEffect, useState, type FormEvent } from "react";
import { parseRuntimeAdmission, type AdminRuntimeVersion, type RuntimeAdmissionDraft, type RuntimeStatusChange } from "../api/admin-runtime-api.ts";
import { useMobileViewport } from "../app/use-mobile-viewport.ts";
import "./admin-directory-tables.css";
import { useAdminRuntimeController } from "../app/use-admin-runtime-controller.ts";
import { Alert, Badge, Button, Field, InfoPopover, Modal, SegmentedControl, requestConfirm } from "../components/ui/index.ts";
import { formatDate } from "../console-model.ts";

type RuntimeFilter = "approved" | "all";
const runtimeFilters: { value: RuntimeFilter; label: string }[] = [
  { value: "approved", label: "已批准" },
  { value: "all", label: "全部（含已弃用/撤销）" }
];

export function AdminRuntimeManager({ csrfToken, refreshNonce }: { csrfToken: string; refreshNonce: number }) {
  const isMobile = useMobileViewport();
  const controller = useAdminRuntimeController(csrfToken, refreshNonce);
  const [filter, setFilter] = useState<RuntimeFilter>("approved");
  const versions = controller.versions?.filter((version) => filter === "all" || version.status === "approved");
  const manage = async (version: AdminRuntimeVersion, action: "default" | RuntimeStatusChange, label: string) => {
    const identity = `${version.name} / ${version.versionLabel}`;
    const description = action === "default"
      ? `将 ${identity} 用于后续新建构建，保留当前默认 WebUI。`
      : action === "deprecated" && version.defaultForNewBuilds
        ? `${identity} 是当前默认构建版本。弃用后，新建构建需先选定另一个已批准的默认版本。`
        : `${label} ${identity}，变更将在目录读回后确认。`;
    if (await requestConfirm({ title: label, description, confirmLabel: label, tone: action === "deprecated" ? "danger" : "primary" })) {
      await controller.manage(version, action, `Console 管理员：${label}`);
    }
  };
  const actions = (version: AdminRuntimeVersion) => {
    const disabled = controller.busy || controller.pending;
    if (version.status !== "approved") return null;
    return <>
      {!version.defaultForNewBuilds ? <Button disabled={disabled} onClick={() => void manage(version, "default", "设为默认构建")} size="sm" variant="outline">设为默认构建</Button> : null}
      <Button disabled={disabled} onClick={() => void manage(version, "deprecated", "弃用")} size="sm" variant="ghost">弃用</Button>
    </>;
  };
  const [draft, setDraft] = useState<RuntimeAdmissionDraft>({ name: "", versionLabel: "", publisherNamespaceId: "", admissionReceiptId: "", publisherContractJson: "" });
  const [formError, setFormError] = useState("");
  const [admitOpen, setAdmitOpen] = useState(false);
  const confirmedId = controller.confirmed?.id || "";
  useEffect(() => {
    if (!confirmedId) return;
    setAdmitOpen(false);
    setDraft({ name: "", versionLabel: "", publisherNamespaceId: "", admissionReceiptId: "", publisherContractJson: "" });
    setFormError("");
  }, [confirmedId]);
  const update = (key: keyof RuntimeAdmissionDraft, value: string) => setDraft(current => ({ ...current, [key]: value }));
  const submit = (event: FormEvent) => {
    event.preventDefault();
    try {
      const input = parseRuntimeAdmission(draft);
      setFormError("");
      void controller.admit(input);
    } catch (error) { setFormError(error instanceof Error ? error.message : "请核对准入字段。"); }
  };

  return <section className="panel" aria-label="应用运行基座">
    <div className="panel-title">
      <div className="inspector-capability-row__title">
        <h2>应用运行基座</h2>
        <InfoPopover label="应用运行基座说明" title="应用运行基座（容器基础镜像）">
          <p>管理 OMA 自建应用打包所使用的官方容器基础镜像与默认基座版本；已运行实例版本由各服务独立上报。</p>
        </InfoPopover>
      </div>
      <div className="table-actions">
        <Button busy={controller.loading} disabled={controller.busy} onClick={() => void controller.refresh()} size="sm" variant="outline">刷新基座目录</Button>
        <Button busy={controller.busy} disabled={controller.busy} onClick={() => void controller.syncOfficial()} size="sm" variant="outline">同步官方版本</Button>
        <Button color="primary" disabled={controller.busy} onClick={() => setAdmitOpen(true)} size="sm"><Plus aria-hidden size={15} />新增基座版本</Button>
      </div>
    </div>
    {controller.readError ? <Alert color="danger" description={`目录读取失败：${controller.readError}`} title="应用运行基座暂不可用" /> : null}
    <div className="admin-directory-toolbar">
      <SegmentedControl<RuntimeFilter> ariaLabel="基座版本筛选" options={runtimeFilters} value={filter} onChange={setFilter} />
    </div>
    {controller.managementResult.error ? <Alert color="danger" title="目录操作未确认" description={controller.managementResult.error} /> : null}
    {controller.managementResult.success ? <div role="status"><Alert color="success" title="目录已更新" description={controller.managementResult.success} /></div> : null}
    {controller.confirmed ? <div role="status"><Alert color="success" description={`已从 Runtime Control 目录确认新版本：${controller.confirmed.name} / ${controller.confirmed.versionLabel}（${controller.confirmed.id}）。`} title="新版本已准入" /></div> : null}
    {controller.loading && !controller.versions ? <div className="source-loading" role="status"><span className="spinner" />正在读取应用运行基座…</div> : null}
    {versions ? versions.length ? !isMobile ? (
      <div className="table-wrap runtime-versions-desktop" role="region" aria-label="应用运行基座列表" tabIndex={0}><table className="ops-table">
        <thead><tr><th>基座名称 / 版本</th><th>准入状态</th><th>默认基座</th><th>技术详情</th><th>操作</th></tr></thead>
        <tbody>{versions.map(version => <tr key={version.id}>
          <td><strong>{version.name}</strong><small>{version.versionLabel}</small></td>
          <td><Badge color={version.status === "approved" ? "success" : version.status === "revoked" ? "danger" : "warning"}>{({ approved: "已批准", deprecated: "已弃用", revoked: "已撤销" })[version.status]}</Badge></td>
          <td>{version.defaultForNewBuilds ? "当前默认" : "—"}</td>
          <td><details><summary>查看技术详情</summary><dl className="data-list">
            <div><dt>版本 ID</dt><dd className="mono-wrap">{version.id}</dd></div>
            <div><dt>镜像 digest</dt><dd className="mono-wrap">{version.artifactDigest}</dd></div>
            <div><dt>Runtime ABI</dt><dd>{version.runtimeAbiVersion}</dd></div>
            <div><dt>发布者</dt><dd className="mono-wrap">{version.publisherNamespaceId}</dd></div>
            <div><dt>准入回执</dt><dd className="mono-wrap">{version.admissionReceiptId}</dd></div>
            <div><dt>契约 digest</dt><dd className="mono-wrap">{version.publisherContractDigest}</dd></div>
            <div><dt>创建时间</dt><dd>{formatDate(version.createdAt, true)}</dd></div>
          </dl></details></td>
          <td><div className="runtime-row-actions">{actions(version)}</div></td>
        </tr>)}</tbody>
      </table></div>
    ) : (
      <div className="runtime-versions-mobile">
        {versions.map((version) => (
          <article className="operator-object-card" key={version.id}>
            <header className="operator-object-card__header">
              <span><strong>{version.name}</strong><small>{version.versionLabel}</small></span>
              <Badge color={version.status === "approved" ? "success" : version.status === "revoked" ? "danger" : "warning"}>{({ approved: "已批准", deprecated: "已弃用", revoked: "已撤销" })[version.status]}</Badge>
            </header>
            <dl className="operator-object-card__facts">
              <div><dt>默认状态</dt><dd>{version.defaultForNewBuilds ? <Badge color="info">默认基座</Badge> : "—"}</dd></div>
              <div><dt>创建时间</dt><dd>{formatDate(version.createdAt, true)}</dd></div>
            </dl>
            <details>
              <summary>展开技术详情</summary>
              <dl className="data-list">
                <div><dt>版本 ID</dt><dd className="mono-wrap">{version.id}</dd></div>
                <div><dt>镜像 digest</dt><dd className="mono-wrap">{version.artifactDigest}</dd></div>
                <div><dt>Runtime ABI</dt><dd>{version.runtimeAbiVersion}</dd></div>
                <div><dt>发布者</dt><dd className="mono-wrap">{version.publisherNamespaceId}</dd></div>
                <div><dt>准入回执</dt><dd className="mono-wrap">{version.admissionReceiptId}</dd></div>
                <div><dt>契约 digest</dt><dd className="mono-wrap">{version.publisherContractDigest}</dd></div>
              </dl>
            </details>
            <div className="operator-card-actions">{actions(version)}</div>
          </article>
        ))}
      </div>
    ) : <div className="empty-panel">{filter === "approved" && controller.versions?.length ? "暂无已批准基座版本，可切换至全部查看。" : "应用运行基座目录暂无版本，可点击右上角新增基座版本。"}</div> : null}
    <Modal onClose={() => { if (!controller.busy) setAdmitOpen(false); }} open={admitOpen} title="新增应用运行基座版本">
      <div className="runtime-admit-modal">
        <p>填写新版本身份及已有准入材料；完整契约由 Runtime Control 校验。</p>
        <form onSubmit={submit}>
          <fieldset disabled={controller.busy || controller.pending}>
            <Field label="Runtime 名称" value={draft.name} onChange={event => update("name", event.target.value)} required />
            <Field label="版本标签" value={draft.versionLabel} onChange={event => update("versionLabel", event.target.value)} required />
            <details><summary>工程准入参数</summary>
              <Field label="发布者命名空间 ID" value={draft.publisherNamespaceId} onChange={event => update("publisherNamespaceId", event.target.value)} />
              <Field label="准入回执 ID" value={draft.admissionReceiptId} onChange={event => update("admissionReceiptId", event.target.value)} />
              <Field label="Runtime 发布契约 JSON" description="粘贴完整 RuntimePublisherContract，保留发布者提供的 image、ABI、访问和数据契约。" multiline rows={12} value={draft.publisherContractJson} onChange={event => update("publisherContractJson", event.target.value)} />
            </details>
            <div className="runtime-admit-modal__actions">
              <Button disabled={controller.busy} onClick={() => setAdmitOpen(false)} type="button" variant="outline">取消</Button>
              <Button type="submit" color="primary" busy={controller.busy}>提交新版本准入</Button>
            </div>
          </fieldset>
        </form>
        {formError ? <Alert color="danger" description={formError} title="表单校验未通过" /> : null}
        {controller.commandError ? <Alert color="danger" description={controller.commandError} title="准入请求未确认" /> : null}
        {controller.pending && !controller.busy ? <Alert actions={<Button onClick={() => void controller.retry()} size="sm" variant="outline">重试本次准入与读回</Button>} color="warning" description="准入结果尚未确认。保留本次材料重试，避免重复准入。" title="准入结果待确认" /> : null}
      </div>
    </Modal>
  </section>;
}
