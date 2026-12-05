import { RefreshCw, RotateCcw, SlidersHorizontal } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";

import {
  deleteOperatorFeatureOverride,
  listOperatorFeatures,
  normalizeFeatureStats,
  upsertOperatorFeature,
  type FeatureConfigSource,
  type FeatureStatsWindowDays,
  type OperatorFeatureEntryDTO,
  type RuntimeFeatureCategory
} from "../api/features-api.ts";
import { customerSafeMessage } from "../api/console-api.ts";
import { FEATURE_CATEGORY_ORDER } from "../app/feature-modules.ts";
import { formatCount, formatDate } from "../console-model.ts";
import { Alert, Badge, Button, InfoPopover, SegmentedControl, Switch } from "../components/ui/index.ts";

type FeatureCategoryFilter = "all" | RuntimeFeatureCategory;
type FeatureStatusFilter = "all" | "enabled" | "disabled" | "zero_usage";

function configSourceBadge(source: FeatureConfigSource): { label: string; color: "info" | "secondary" | "warning" } {
  switch (source) {
    case "database":
      return { label: "控制台覆写", color: "info" };
    case "env":
      return { label: "环境变量", color: "secondary" };
    case "unconfigured":
      return { label: "缺少前置依赖", color: "warning" };
    case "default":
    default:
      return { label: "默认策略", color: "secondary" };
  }
}

export interface AdminFeatureFlagsManagerProps {
  csrfToken: string;
  refreshNonce: number;
  onFlash: (text: string, tone?: "good" | "danger") => void;
  onFeaturesChanged: () => Promise<void>;
}

export function AdminFeatureFlagsManager({
  csrfToken,
  refreshNonce,
  onFlash,
  onFeaturesChanged
}: AdminFeatureFlagsManagerProps) {
  const [windowDays, setWindowDays] = useState<FeatureStatsWindowDays>(90);
  const [categoryFilter, setCategoryFilter] = useState<FeatureCategoryFilter>("all");
  const [statusFilter, setStatusFilter] = useState<FeatureStatusFilter>("all");
  const [items, setItems] = useState<OperatorFeatureEntryDTO[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [busyKey, setBusyKey] = useState("");

  const load = useCallback(async (selectedWindow: FeatureStatsWindowDays, signal?: AbortSignal) => {
    setLoading(true);
    setError("");
    try {
      const response = await listOperatorFeatures(selectedWindow, signal);
      if (signal?.aborted) return;
      setItems(response.items);
    } catch (err) {
      if (signal?.aborted) return;
      setError(err instanceof Error ? err.message : customerSafeMessage(err));
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(windowDays, controller.signal);
    return () => controller.abort();
  }, [load, windowDays, refreshNonce]);

  const byKey = useMemo(() => new Map(items.map((item) => [item.featureKey, item])), [items]);

  const summary = useMemo(() => {
    let enabledCount = 0;
    let overrideCount = 0;
    let zeroUsageCount = 0;
    for (const item of items) {
      if (item.enabled) enabledCount += 1;
      if (item.configSource === "database") overrideCount += 1;
      const stats = normalizeFeatureStats(item, windowDays);
      if (stats.calls === 0) zeroUsageCount += 1;
    }
    return { total: items.length, enabledCount, overrideCount, zeroUsageCount };
  }, [items, windowDays]);

  const filteredItems = useMemo(() => {
    return items.filter((item) => {
      if (categoryFilter !== "all" && item.category !== categoryFilter) return false;
      if (statusFilter === "enabled" && !item.enabled) return false;
      if (statusFilter === "disabled" && item.enabled) return false;
      if (statusFilter === "zero_usage" && normalizeFeatureStats(item, windowDays).calls > 0) return false;
      return true;
    });
  }, [items, categoryFilter, statusFilter, windowDays]);

  const grouped = useMemo(() => {
    const map = new Map<RuntimeFeatureCategory, OperatorFeatureEntryDTO[]>();
    for (const category of FEATURE_CATEGORY_ORDER) map.set(category.key, []);
    for (const item of filteredItems) {
      const bucket = map.get(item.category);
      if (bucket) bucket.push(item);
      else map.set(item.category, [item]);
    }
    return FEATURE_CATEGORY_ORDER
      .map((category) => ({ ...category, entries: map.get(category.key) ?? [] }))
      .filter((group) => group.entries.length > 0);
  }, [filteredItems]);

  const applyUpdatedItem = (updated: OperatorFeatureEntryDTO) => {
    setItems((current) => current.map((item) => (item.featureKey === updated.featureKey ? updated : item)));
  };

  const handleToggle = async (item: OperatorFeatureEntryDTO, nextEnabled: boolean) => {
    if (busyKey) return;
    setBusyKey(item.featureKey);
    try {
      const updated = await upsertOperatorFeature(
        item.featureKey,
        { enabled: nextEnabled, reason: nextEnabled ? "控制台启用功能" : "控制台停用功能" },
        csrfToken
      );
      applyUpdatedItem(updated);
      await onFeaturesChanged();
      onFlash(`${item.displayName} 已${updated.enabled ? "开启" : "关闭"}`);
    } catch (err) {
      onFlash(err instanceof Error ? err.message : "更新功能开关失败", "danger");
    } finally {
      setBusyKey("");
    }
  };

  const handleReset = async (item: OperatorFeatureEntryDTO) => {
    if (busyKey) return;
    setBusyKey(item.featureKey);
    try {
      const updated = await deleteOperatorFeatureOverride(
        item.featureKey,
        "控制台恢复默认策略",
        csrfToken
      );
      applyUpdatedItem(updated);
      await onFeaturesChanged();
      onFlash(`${item.displayName} 已恢复默认策略`);
    } catch (err) {
      onFlash(err instanceof Error ? err.message : "恢复默认策略失败", "danger");
    } finally {
      setBusyKey("");
    }
  };

  return (
    <section className="panel feature-flags-panel" aria-label="能力开关与用量统计">
      <div className="panel-title">
        <div className="panel-title__inline">
          <SlidersHorizontal aria-hidden size={18} />
          <h2>可选功能开关与近 {windowDays} 天使用频次</h2>
          <InfoPopover label="功能开关优先级说明" title="配置优先级与零使用评估">
            <p>生效顺序：控制台数据库覆写 &gt; 部署环境变量 &gt; 目录默认策略（每项能力默认值以卡片标记为准，支持父级模块关闭时自动级联停用子模块）。</p>
            <p>使用频次由 BFF 按模块请求自动聚合统计（失败不阻塞业务，&gt;=400 响应不计次）；匿名入口计入总调用次数但不计入已知用户数。</p>
          </InfoPopover>
        </div>
        <Button busy={loading} disabled={loading || Boolean(busyKey)} onClick={() => void load(windowDays)} size="sm" variant="outline">
          <RefreshCw aria-hidden size={15} />刷新
        </Button>
      </div>

      <div className="feature-flags-toolbar">
        <div className="metric-row">
          <article><span>已纳管能力<strong>{formatCount(summary.total)}</strong><small>全部可插拔功能模块</small></span></article>
          <article><span>当前开启<strong>{formatCount(summary.enabledCount)}</strong><small>生效状态为已启用</small></span></article>
          <article><span>控制台覆写<strong>{formatCount(summary.overrideCount)}</strong><small>优先于环境变量与默认值</small></span></article>
          <article><span>近 {windowDays} 天零使用<strong>{formatCount(summary.zeroUsageCount)}</strong><small>可结合需求评估下线</small></span></article>
        </div>
        <div className="feature-flags-controls">
          <div className="feature-flags-filter-chips" role="group" aria-label="能力分组筛选">
            <Button
              aria-pressed={categoryFilter === "all"}
              onClick={() => setCategoryFilter("all")}
              size="sm"
              variant={categoryFilter === "all" ? "outline" : "ghost"}
            >
              全部分组
            </Button>
            {FEATURE_CATEGORY_ORDER.map((category) => (
              <Button
                aria-pressed={categoryFilter === category.key}
                key={category.key}
                onClick={() => setCategoryFilter(category.key)}
                size="sm"
                variant={categoryFilter === category.key ? "outline" : "ghost"}
              >
                {category.label}
              </Button>
            ))}
          </div>
          <div className="feature-flags-right-controls">
            <div className="feature-flags-filter-chips" role="group" aria-label="状态筛选">
              {([
                { key: "all", label: "全部状态" },
                { key: "disabled", label: "已关闭" },
                { key: "zero_usage", label: "零使用" }
              ] as const).map((chip) => (
                <Button
                  aria-pressed={statusFilter === chip.key}
                  key={chip.key}
                  onClick={() => setStatusFilter(chip.key)}
                  size="sm"
                  variant={statusFilter === chip.key ? "outline" : "ghost"}
                >
                  {chip.label}
                </Button>
              ))}
            </div>
            <SegmentedControl
              ariaLabel="统计时间窗口"
              onChange={(value) => setWindowDays(Number(value) as FeatureStatsWindowDays)}
              options={[
                { value: "30", label: "近 30 天" },
                { value: "90", label: "近 90 天" },
                { value: "180", label: "近 180 天" }
              ]}
              value={String(windowDays)}
            />
          </div>
        </div>
      </div>

      {error ? (
        <Alert
          actions={<Button onClick={() => void load(windowDays)} size="sm" variant="outline">重试</Button>}
          color="danger"
          description={error}
          title="能力开关列表读取失败"
        />
      ) : null}

      {loading && items.length === 0 ? (
        <div className="source-loading" role="status"><span className="spinner" />正在读取功能开关与使用统计…</div>
      ) : null}

      <div className="feature-flags-category-list">
        {grouped.map((group) => (
          <div className="feature-flags-list" key={group.key}>
            <h3>{group.label}</h3>
            {group.entries.map((item) => {
              const sourceMeta = configSourceBadge(item.configSource);
              const stats = normalizeFeatureStats(item, windowDays);
              const rowBusy = busyKey === item.featureKey;
              const parentItem = item.parentFeatureKey ? byKey.get(item.parentFeatureKey) : undefined;
              const parentName = parentItem?.displayName || item.parentFeatureKey;
              const blockedByParent = Boolean(parentItem && !parentItem.enabled);
              return (
                <article className="feature-flag-card" data-feature-key={item.featureKey} key={item.featureKey}>
                  <div className="feature-flag-card__main">
                    <div className="feature-flag-card__head">
                      <strong>{item.displayName}</strong>
                      <code className="account-subject-chip">{item.featureKey}</code>
                      <Badge color={item.enabled ? "success" : "secondary"}>
                        {item.enabled ? "已开启" : "已关闭"}
                      </Badge>
                      <Badge color={sourceMeta.color}>{sourceMeta.label}</Badge>
                      <Badge color="secondary">{item.defaultEnabled ? "默认开启" : "默认关闭"}</Badge>
                      {parentName ? (
                        <Badge color={blockedByParent ? "warning" : "secondary"}>依赖：{parentName}</Badge>
                      ) : null}
                      {stats.calls === 0 ? (
                        <Badge color="warning">近 {windowDays} 天零使用</Badge>
                      ) : null}
                    </div>
                    <p className="feature-flag-card__desc">{item.description}</p>
                    <div className="feature-flag-card__meta">
                      <span>{formatCount(stats.calls)} 次调用 · {formatCount(stats.uniqueActors)} 位已知用户</span>
                      <span>
                        {item.lastUsedAt ? `最近调用：${formatDate(item.lastUsedAt, true)}` : "暂无调用记录"}
                      </span>
                      <span>环境变量：<code>{item.envVar}</code></span>
                      {blockedByParent ? <span>父级模块「{parentName}」当前已关闭，需先启用父级模块</span> : null}
                      {!item.prerequisiteMet ? <span>当前实例缺少前置配置，暂不可开启</span> : null}
                      {item.updatedAt ? <span>最近变更：{formatDate(item.updatedAt, true)}</span> : null}
                    </div>
                  </div>
                  <div className="feature-flag-card__controls">
                    <Switch
                      ariaLabel={`开关 ${item.displayName}`}
                      busy={rowBusy}
                      checked={item.enabled}
                      disabled={!item.prerequisiteMet || blockedByParent || Boolean(busyKey)}
                      onChange={(next) => void handleToggle(item, next)}
                    />
                    {item.configSource === "database" ? (
                      <Button
                        disabled={Boolean(busyKey)}
                        onClick={() => void handleReset(item)}
                        size="sm"
                        variant="ghost"
                      >
                        <RotateCcw aria-hidden size={14} />恢复默认
                      </Button>
                    ) : null}
                  </div>
                </article>
              );
            })}
          </div>
        ))}
      </div>
    </section>
  );
}
