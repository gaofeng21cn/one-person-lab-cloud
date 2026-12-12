import { Plus, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";

import {
  createAdminComputePlan,
  createAdminPricePolicy,
  createAdminRefundPolicy,
  createAdminStoragePlan,
  fetchAdminCatalogSnapshot,
  formatAdminPolicyPrice,
  retireAdminComputePlan,
  retireAdminStoragePlan,
  setAdminDefaultBuildWebui,
  type AdminCatalogSnapshot,
  type AdminPricePolicy
} from "../api/admin-catalog-api.ts";
import { Alert, Badge, Button, Field, Modal, Select, requestConfirm } from "../components/ui/index.ts";
import { formatDate, formatUsdMicros } from "../console-model.ts";
import "./admin-directory-tables.css";

interface TierPackageDraft {
  name: string;
  tierCode: string;
  vcpus: string;
  memoryMiB: string;
  storageName: string;
  capacityGiB: string;
  fabricTargetId: string;
  providerProfileId: string;
  computeSkuId: string;
  storageSkuId: string;
  providerCapabilityVersion: string;
  dailyUSD: string;
  allowedPeriodDays: string;
  priceVersionLabel: string;
}

const AIR_PRESET: TierPackageDraft = {
  name: "air-2c4g-30g",
  tierCode: "air-2c4g-30g",
  vcpus: "2",
  memoryMiB: "4096",
  storageName: "air-cbs-30gi",
  capacityGiB: "30",
  fabricTargetId: "silicon-valley",
  providerProfileId: "tencent-tke-serverless",
  computeSkuId: "air-2c4g-30g",
  storageSkuId: "cloud-bssd",
  providerCapabilityVersion: "provider/v1",
  dailyUSD: "2",
  allowedPeriodDays: "7,30",
  priceVersionLabel: "air-2c4g-30g-v1"
};

const PRO_PRESET: TierPackageDraft = {
  name: "pro-8c16g-100g",
  tierCode: "pro-8c16g-100g",
  vcpus: "8",
  memoryMiB: "16384",
  storageName: "pro-cbs-100gi",
  capacityGiB: "100",
  fabricTargetId: "silicon-valley",
  providerProfileId: "tencent-tke-serverless",
  computeSkuId: "pro-8c16g-100g",
  storageSkuId: "cloud-bssd",
  providerCapabilityVersion: "provider/v1",
  dailyUSD: "6",
  allowedPeriodDays: "7,30",
  priceVersionLabel: "pro-8c16g-100g-v1"
};

interface RefundDraft {
  versionLabel: string;
  algorithm: "workspace-serverless-stop-refund-v1" | "workspace-delete-refund-v1";
  retentionPolicyVersionId: string;
  customerTerms: string;
  validFrom: string;
}

const DEFAULT_REFUND_TERMS = "按实际使用整天计费（向上取整，最低 1 天），停止或删除后退还剩余整天预付额度；热留存 24 小时，冷归档保留 90 天。";

function parseAllowedDays(raw: string): number[] {
  const days = raw
    .split(",")
    .map((part) => Number.parseInt(part.trim(), 10))
    .filter((n) => Number.isInteger(n) && n >= 1 && n <= 31);
  const unique = [...new Set(days)].sort((a, b) => a - b);
  if (unique.length === 0) throw new Error("可选购买天数至少需要一个 1~31 之间的整数。");
  return unique;
}

function billingLabel(mode: string): string {
  switch (mode) {
    case "serverless_ceiling":
      return "按天封顶 (Serverless)";
    case "prepaid_monthly":
      return "包月预付";
    case "local_no_charge":
      return "本地免费";
    default:
      return mode;
  }
}

export function AdminCatalogManager({ csrfToken, refreshNonce }: { csrfToken: string; refreshNonce: number }) {
  const [snapshot, setSnapshot] = useState<AdminCatalogSnapshot | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [readError, setReadError] = useState("");
  const [feedback, setFeedback] = useState<{ tone: "success" | "danger"; text: string } | null>(null);
  const [selectedWebuiId, setSelectedWebuiId] = useState("");
  const [retiredPlanIds, setRetiredPlanIds] = useState<Record<string, boolean>>({});

  const [tierOpen, setTierOpen] = useState(false);
  const [tierDraft, setTierDraft] = useState<TierPackageDraft>(AIR_PRESET);
  const [tierError, setTierError] = useState("");

  const [refundOpen, setRefundOpen] = useState(false);
  const [refundDraft, setRefundDraft] = useState<RefundDraft>({
    versionLabel: "serverless-stop-refund-v1",
    algorithm: "workspace-serverless-stop-refund-v1",
    retentionPolicyVersionId: "",
    customerTerms: DEFAULT_REFUND_TERMS,
    validFrom: "2026-01-01T00:00:00Z"
  });
  const [refundError, setRefundError] = useState("");

  const lifetime = useRef<AbortController | null>(null);

  const loadSnapshot = useCallback(async () => {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted) return;
    setLoading(true);
    setReadError("");
    try {
      const next = await fetchAdminCatalogSnapshot(signal);
      if (signal.aborted) return;
      setSnapshot(next);
      setSelectedWebuiId((current) => {
        if (next.buildPolicy?.defaultWebuiVersionId) return next.buildPolicy.defaultWebuiVersionId;
        if (current && next.webuiVersions.some((item) => item.id === current && item.status === "approved")) return current;
        return next.webuiVersions.find((item) => item.status === "approved")?.id ?? "";
      });
      setRefundDraft((current) => ({
        ...current,
        retentionPolicyVersionId: current.retentionPolicyVersionId || next.retentionPolicies[0]?.id || ""
      }));
    } catch (error) {
      if (!signal.aborted) {
        setReadError(error instanceof Error ? error.message : "读取套餐与构建配置失败。");
      }
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    void loadSnapshot();
    return () => controller.abort();
  }, [csrfToken, loadSnapshot, refreshNonce]);

  const approvedWebuis = snapshot?.webuiVersions.filter((item) => item.status === "approved") ?? [];
  const currentWebui = snapshot?.webuiVersions.find((item) => item.id === snapshot.buildPolicy?.defaultWebuiVersionId);

  const saveDefaultWebui = async () => {
    const signal = lifetime.current?.signal;
    if (!signal || !selectedWebuiId || !csrfToken) return;
    setBusy(true);
    setFeedback(null);
    try {
      const updated = await setAdminDefaultBuildWebui(selectedWebuiId, csrfToken, signal);
      await loadSnapshot();
      setFeedback({ tone: "success", text: `已保存默认构建交互界面（defaultWebuiVersionId: ${updated.defaultWebuiVersionId || selectedWebuiId}）。` });
    } catch (error) {
      setFeedback({ tone: "danger", text: error instanceof Error ? error.message : "保存默认交互界面失败。" });
    } finally {
      setBusy(false);
    }
  };

  const submitTierPackage = async (event: FormEvent) => {
    event.preventDefault();
    const signal = lifetime.current?.signal;
    if (!signal || !csrfToken) return;
    setTierError("");
    try {
      const vcpus = Number.parseInt(tierDraft.vcpus, 10);
      const memoryMiB = Number.parseInt(tierDraft.memoryMiB, 10);
      const capacityGiB = Number.parseInt(tierDraft.capacityGiB, 10);
      const dailyNum = Number(tierDraft.dailyUSD);
      if (!Number.isInteger(vcpus) || vcpus <= 0 || !Number.isInteger(memoryMiB) || memoryMiB <= 0 || !Number.isInteger(capacityGiB) || capacityGiB <= 0) {
        throw new Error("vCPU、内存与存储容量必须为正整数。");
      }
      if (!Number.isFinite(dailyNum) || dailyNum <= 0) {
        throw new Error("日封顶单价必须大于 0。");
      }
      const allowedPeriodDays = parseAllowedDays(tierDraft.allowedPeriodDays);
      const dailyUSDMicros = String(Math.round(dailyNum * 1_000_000));
      const computeMonthlyUSDMicros = (BigInt(dailyUSDMicros) * 30n).toString();
      const validFrom = "2026-01-01T00:00:00Z";

      setBusy(true);
      setFeedback(null);
      const compute = await createAdminComputePlan({
        name: tierDraft.name.trim(),
        tierCode: tierDraft.tierCode.trim() || undefined,
        vcpus,
        memoryMiB,
        fabricTargetId: tierDraft.fabricTargetId.trim() || undefined,
        providerProfileId: tierDraft.providerProfileId.trim(),
        providerSkuId: tierDraft.computeSkuId.trim(),
        providerCapabilityVersion: tierDraft.providerCapabilityVersion.trim(),
        validFrom
      }, csrfToken, signal);

      const storage = await createAdminStoragePlan({
        name: tierDraft.storageName.trim(),
        capacityGiB,
        shrinkSupported: false,
        fabricTargetId: tierDraft.fabricTargetId.trim() || undefined,
        providerProfileId: tierDraft.providerProfileId.trim(),
        providerSkuId: tierDraft.storageSkuId.trim(),
        validFrom
      }, csrfToken, signal);

      const price = await createAdminPricePolicy({
        versionLabel: tierDraft.priceVersionLabel.trim(),
        computePlanId: compute.id,
        storagePlanId: storage.id,
        computeMonthlyUSDMicros,
        storageMonthlyUSDMicros: "0",
        productMonthlyUSDMicros: "0",
        periodMonths: 0,
        dailyUSDMicros,
        allowedPeriodDays,
        validFrom
      }, csrfToken, signal);

      await loadSnapshot();
      setTierOpen(false);
      setFeedback({
        tone: "success",
        text: `已创建套餐 ${compute.name}（region: ${compute.region || "未返回"} / compute: ${compute.id} / storage: ${storage.id} / price: ${price.id}）。`
      });
    } catch (error) {
      setTierError(error instanceof Error ? error.message : "创建套餐或定价失败。");
    } finally {
      setBusy(false);
    }
  };

  const submitRefundPolicy = async (event: FormEvent) => {
    event.preventDefault();
    const signal = lifetime.current?.signal;
    if (!signal || !csrfToken) return;
    setRefundError("");
    if (!refundDraft.versionLabel.trim() || !refundDraft.retentionPolicyVersionId.trim() || !refundDraft.customerTerms.trim()) {
      setRefundError("请完整填写策略名称、关联保留策略与用户条款。");
      return;
    }
    setBusy(true);
    setFeedback(null);
    try {
      const created = await createAdminRefundPolicy({
        versionLabel: refundDraft.versionLabel.trim(),
        algorithm: refundDraft.algorithm,
        retentionPolicyVersionId: refundDraft.retentionPolicyVersionId.trim(),
        customerTerms: refundDraft.customerTerms.trim(),
        validFrom: refundDraft.validFrom.trim() || "2026-01-01T00:00:00Z"
      }, csrfToken, signal);
      await loadSnapshot();
      setRefundOpen(false);
      setFeedback({
        tone: "success",
        text: `已发布退款策略 ${created.versionLabel}（${created.id} / ${created.algorithm}）。`
      });
    } catch (error) {
      setRefundError(error instanceof Error ? error.message : "发布退款策略失败。");
    } finally {
      setBusy(false);
    }
  };

  const handleRetirePlan = async (kind: "compute" | "storage", planId: string) => {
    const signal = lifetime.current?.signal;
    if (!signal || !csrfToken) return;
    const confirmed = await requestConfirm({
      title: `停用${kind === "compute" ? "计算" : "存储"}套餐`,
      description: `确认将 ${planId} 标记为已停用（retired）？停用后新购买不可再选中该套餐。`,
      confirmLabel: "确认停用",
      tone: "danger"
    });
    if (!confirmed) return;
    setBusy(true);
    setFeedback(null);
    try {
      const reason = "superseded by tencent-tke-serverless ceiling plans";
      if (kind === "compute") await retireAdminComputePlan(planId, reason, csrfToken, signal);
      else await retireAdminStoragePlan(planId, reason, csrfToken, signal);
      setRetiredPlanIds((current) => ({ ...current, [planId]: true }));
      await loadSnapshot();
      setFeedback({ tone: "success", text: `已停用${kind === "compute" ? "计算" : "存储"}套餐 ${planId}。` });
    } catch (error) {
      setFeedback({ tone: "danger", text: error instanceof Error ? error.message : "停用套餐失败。" });
    } finally {
      setBusy(false);
    }
  };

  const renderPriceActions = (policy: AdminPricePolicy) => {
    const computeRetired = retiredPlanIds[policy.computePlanId];
    const storageRetired = retiredPlanIds[policy.storagePlanId];
    return (
      <div className="runtime-row-actions">
        <Button
          disabled={busy || computeRetired}
          onClick={() => void handleRetirePlan("compute", policy.computePlanId)}
          size="sm"
          variant="outline"
        >
          {computeRetired ? "计算已停用" : "停用计算套餐"}
        </Button>
        <Button
          disabled={busy || storageRetired}
          onClick={() => void handleRetirePlan("storage", policy.storagePlanId)}
          size="sm"
          variant="outline"
        >
          {storageRetired ? "存储已停用" : "停用存储套餐"}
        </Button>
      </div>
    );
  };

  return (
    <div className="admin-catalog-stack">
      {feedback ? (
        <div role="status">
          <Alert color={feedback.tone === "success" ? "success" : "danger"} description={feedback.text} title={feedback.tone === "success" ? "目录已更新" : "操作未完成"} />
        </div>
      ) : null}
      {readError ? <Alert color="danger" description={readError} title="套餐与构建目录读取失败" /> : null}

      <section className="panel" aria-label="默认构建交互界面">
        <div className="panel-title">
          <div>
            <h2>默认构建交互界面（WebUI）</h2>
            <p className="admin-catalog-sub">为 OMA 智能体构建指定默认交互界面镜像版本，解除“默认交互界面尚未就绪”拦截。</p>
          </div>
          {currentWebui ? (
            <Badge color="success">已配置 · {currentWebui.versionLabel}</Badge>
          ) : (
            <Badge color="warning">未配置默认界面</Badge>
          )}
        </div>
        {snapshot?.buildPolicy ? (
          <div className="admin-catalog-policy-row">
            <Select
              aria-label="选择默认 WebUI 版本"
              disabled={busy || approvedWebuis.length === 0}
              label="默认 WebUI 版本"
              onChange={setSelectedWebuiId}
              options={approvedWebuis.map((item) => ({
                value: item.id,
                label: `${item.name} / ${item.versionLabel} (${item.id})`
              }))}
              placeholder="请选择已批准的 WebUI 版本"
              value={selectedWebuiId}
            />
            <Button
              busy={busy}
              color="primary"
              disabled={busy || !selectedWebuiId}
              onClick={() => void saveDefaultWebui()}
            >
              保存默认交互界面
            </Button>
          </div>
        ) : loading ? (
          <div className="source-loading" role="status"><span className="spinner" />正在读取构建策略…</div>
        ) : (
          <Alert color="warning" description="尚未设置默认构建策略，请先在「应用运行基座」中设置默认基座版本。" title="暂无构建策略" />
        )}
      </section>

      <section className="panel" aria-label="工作空间套餐与定价">
        <div className="panel-title">
          <div>
            <h2>工作空间套餐与定价</h2>
            <p className="admin-catalog-sub">管理当前实例可见套餐组合与全量历史定价策略，并可一键录入 Air / Pro 按天封顶套餐或停用旧版套餐。</p>
          </div>
          <div className="table-actions">
            <Button busy={loading} disabled={busy} onClick={() => void loadSnapshot()} size="sm" variant="outline">
              <RefreshCw aria-hidden size={15} />刷新目录
            </Button>
            <Button color="primary" disabled={busy} onClick={() => { setTierError(""); setTierDraft(AIR_PRESET); setTierOpen(true); }} size="sm">
              <Plus aria-hidden size={15} />新增套餐组合
            </Button>
          </div>
        </div>

        <h3 className="admin-catalog-section-heading">当前可售套餐 ({snapshot?.computePlans.length ?? 0})</h3>
        {snapshot?.computePlans.length ? (
          <div className="table-wrap" role="region" aria-label="当前可售套餐列表" tabIndex={0}>
            <table className="ops-table">
              <thead>
                <tr>
                  <th>套餐名称 / 档位</th>
                  <th>规格与计费</th>
                  <th>区域 / 目标</th>
                  <th>已发布报价</th>
                  <th>状态</th>
                </tr>
              </thead>
              <tbody>
                {snapshot.computePlans.map((plan) => (
                  <tr key={plan.id}>
                    <td>
                      <strong>{plan.name}</strong>
                      <small className="mono-wrap">{plan.id}</small>
                    </td>
                    <td>
                      <strong>{plan.vcpus} vCPU · {Math.round(plan.memoryMiB / 1024)} GiB</strong>
                      <small>{billingLabel(plan.billingMode)}</small>
                    </td>
                    <td>
                      <strong>{plan.region || "—"}</strong>
                      <small>{plan.fabricTargetId || "默认目标"}</small>
                    </td>
                    <td>
                      {plan.workspaceOffers?.length ? plan.workspaceOffers.map((offer) => (
                        <div className="admin-catalog-offer-line" key={offer.pricePolicyVersionId}>
                          <span>{offer.storageName} ({offer.storageCapacityGiB} GiB)</span>
                          <small>
                            {offer.dailyUSDMicros ? `${formatUsdMicros(offer.dailyUSDMicros)}/天 · ` : ""}
                            月封顶 {formatUsdMicros(offer.monthlyUSDMicros)}
                            {offer.allowedPeriodDays?.length ? ` · [${offer.allowedPeriodDays.join(", ")}] 天` : ""}
                          </small>
                        </div>
                      )) : "暂无可售报价"}
                    </td>
                    <td>
                      <Badge color={plan.availability === "available" ? "success" : "warning"}>{plan.availability}</Badge>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty-panel">当前实例架构下暂无匹配的可售套餐，请点击右上角「新增套餐组合」。</div>
        )}

        <h3 className="admin-catalog-section-heading">定价策略版本 ({snapshot?.pricePolicies.length ?? 0})</h3>
        {snapshot?.pricePolicies.length ? (
          <div className="table-wrap" role="region" aria-label="定价策略列表" tabIndex={0}>
            <table className="ops-table">
              <thead>
                <tr>
                  <th>策略标签</th>
                  <th>计算 / 存储计划</th>
                  <th>费率</th>
                  <th>周期配置</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {snapshot.pricePolicies.map((policy) => (
                  <tr key={policy.id}>
                    <td>
                      <strong>{policy.versionLabel}</strong>
                      <small className="mono-wrap">{policy.id}</small>
                    </td>
                    <td>
                      <div className="mono-wrap">compute: {policy.computePlanId}</div>
                      <div className="mono-wrap">storage: {policy.storagePlanId}</div>
                    </td>
                    <td><strong>{formatAdminPolicyPrice(policy)}</strong></td>
                    <td>
                      {policy.allowedPeriodDays?.length
                        ? `可选 ${policy.allowedPeriodDays.join(", ")} 天`
                        : `${policy.periodMonths} 个月`}
                    </td>
                    <td>{renderPriceActions(policy)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty-panel">暂无定价策略记录。</div>
        )}
      </section>

      <section className="panel" aria-label="退款与保留策略">
        <div className="panel-title">
          <div>
            <h2>退款与保留策略</h2>
            <p className="admin-catalog-sub">Serverless 按天封顶套餐依赖 <code>workspace-serverless-stop-refund-v1</code> 退款策略。</p>
          </div>
          <Button disabled={busy} onClick={() => { setRefundError(""); setRefundOpen(true); }} size="sm" variant="outline">
            <Plus aria-hidden size={15} />新增退款策略
          </Button>
        </div>
        {snapshot?.refundPolicies.length ? (
          <div className="table-wrap" role="region" aria-label="退款策略列表" tabIndex={0}>
            <table className="ops-table">
              <thead>
                <tr>
                  <th>策略标签</th>
                  <th>算法</th>
                  <th>关联保留策略</th>
                  <th>生效时间</th>
                </tr>
              </thead>
              <tbody>
                {snapshot.refundPolicies.map((item) => (
                  <tr key={item.id}>
                    <td><strong>{item.versionLabel}</strong><small className="mono-wrap">{item.id}</small></td>
                    <td><code>{item.algorithm}</code></td>
                    <td className="mono-wrap">{item.retentionPolicyVersionId}</td>
                    <td>{formatDate(item.validFrom, true)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty-panel">暂无退款策略。</div>
        )}
      </section>

      <Modal onClose={() => { if (!busy) setTierOpen(false); }} open={tierOpen} title="新增套餐组合与定价">
        <div className="runtime-admit-modal">
          <p>一次完成计算套餐、存储套餐与定价策略发布；可直接应用下方生产 Serverless 预设。</p>
          <div className="admin-catalog-preset-bar">
            <Button onClick={() => setTierDraft(AIR_PRESET)} size="sm" type="button" variant="outline">
              Air 预设 (2C/4G/30GiB · $2/天)
            </Button>
            <Button onClick={() => setTierDraft(PRO_PRESET)} size="sm" type="button" variant="outline">
              Pro 预设 (8C/16G/100GiB · $6/天)
            </Button>
          </div>
          <form onSubmit={(event) => void submitTierPackage(event)}>
            <fieldset className="admin-catalog-form-grid" disabled={busy}>
              <Field label="计算套餐名称" value={tierDraft.name} onChange={(e) => setTierDraft((c) => ({ ...c, name: e.target.value }))} required />
              <Field label="档位代码 (TierCode)" value={tierDraft.tierCode} onChange={(e) => setTierDraft((c) => ({ ...c, tierCode: e.target.value }))} required />
              <Field label="vCPU" value={tierDraft.vcpus} onChange={(e) => setTierDraft((c) => ({ ...c, vcpus: e.target.value }))} required />
              <Field label="内存 (MiB)" value={tierDraft.memoryMiB} onChange={(e) => setTierDraft((c) => ({ ...c, memoryMiB: e.target.value }))} required />
              <Field label="存储套餐名称" value={tierDraft.storageName} onChange={(e) => setTierDraft((c) => ({ ...c, storageName: e.target.value }))} required />
              <Field label="存储容量 (GiB)" value={tierDraft.capacityGiB} onChange={(e) => setTierDraft((c) => ({ ...c, capacityGiB: e.target.value }))} required />
              <Field label="Fabric Target ID" value={tierDraft.fabricTargetId} onChange={(e) => setTierDraft((c) => ({ ...c, fabricTargetId: e.target.value }))} required />
              <Field label="Provider Profile ID" value={tierDraft.providerProfileId} onChange={(e) => setTierDraft((c) => ({ ...c, providerProfileId: e.target.value }))} required />
              <Field label="Compute SKU" value={tierDraft.computeSkuId} onChange={(e) => setTierDraft((c) => ({ ...c, computeSkuId: e.target.value }))} required />
              <Field label="Storage SKU" value={tierDraft.storageSkuId} onChange={(e) => setTierDraft((c) => ({ ...c, storageSkuId: e.target.value }))} required />
              <Field label="Provider Capability Version" value={tierDraft.providerCapabilityVersion} onChange={(e) => setTierDraft((c) => ({ ...c, providerCapabilityVersion: e.target.value }))} required />
              <Field label="日封顶单价 (USD)" value={tierDraft.dailyUSD} onChange={(e) => setTierDraft((c) => ({ ...c, dailyUSD: e.target.value }))} required />
              <Field label="可选购买天数" value={tierDraft.allowedPeriodDays} onChange={(e) => setTierDraft((c) => ({ ...c, allowedPeriodDays: e.target.value }))} required />
              <Field label="定价版本标签" value={tierDraft.priceVersionLabel} onChange={(e) => setTierDraft((c) => ({ ...c, priceVersionLabel: e.target.value }))} required />
              <div className="runtime-admit-modal__actions admin-catalog-form-span">
                <Button disabled={busy} onClick={() => setTierOpen(false)} type="button" variant="outline">取消</Button>
                <Button busy={busy} color="primary" type="submit">创建套餐并发布定价</Button>
              </div>
            </fieldset>
          </form>
          {tierError ? <Alert color="danger" description={tierError} title="提交未完成" /> : null}
        </div>
      </Modal>

      <Modal onClose={() => { if (!busy) setRefundOpen(false); }} open={refundOpen} title="新增退款策略">
        <div className="runtime-admit-modal">
          <form onSubmit={(event) => void submitRefundPolicy(event)}>
            <fieldset disabled={busy}>
              <Field label="策略名称" value={refundDraft.versionLabel} onChange={(e) => setRefundDraft((c) => ({ ...c, versionLabel: e.target.value }))} required />
              <Select
                label="退款算法"
                onChange={(val) => setRefundDraft((c) => ({ ...c, algorithm: val as RefundDraft["algorithm"] }))}
                options={[
                  { value: "workspace-serverless-stop-refund-v1", label: "workspace-serverless-stop-refund-v1 (Serverless 按天)" },
                  { value: "workspace-delete-refund-v1", label: "workspace-delete-refund-v1 (包月删除)" }
                ]}
                value={refundDraft.algorithm}
              />
              <Select
                label="关联数据保留策略"
                onChange={(val) => setRefundDraft((c) => ({ ...c, retentionPolicyVersionId: val }))}
                options={(snapshot?.retentionPolicies ?? []).map((r) => ({
                  value: r.id,
                  label: `${r.versionLabel} (${r.id})`
                }))}
                placeholder="选择保留策略"
                value={refundDraft.retentionPolicyVersionId}
              />
              <Field label="用户条款" multiline rows={3} value={refundDraft.customerTerms} onChange={(e) => setRefundDraft((c) => ({ ...c, customerTerms: e.target.value }))} required />
              <div className="runtime-admit-modal__actions">
                <Button disabled={busy} onClick={() => setRefundOpen(false)} type="button" variant="outline">取消</Button>
                <Button busy={busy} color="primary" type="submit">发布退款策略</Button>
              </div>
            </fieldset>
          </form>
          {refundError ? <Alert color="danger" description={refundError} title="提交未完成" /> : null}
        </div>
      </Modal>
    </div>
  );
}
