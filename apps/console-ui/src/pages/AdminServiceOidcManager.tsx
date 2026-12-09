import {
  BarChart3,
  CheckCircle2,
  Copy,
  Cpu,
  ExternalLink,
  Globe,
  KeyRound,
  Mail,
  MonitorSmartphone,
  Plus,
  Radar,
  Radio,
  RefreshCw,
  RotateCcw,
  Trash2,
  X
} from "lucide-react";
import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";

import {
  createOperatorOidcClient,
  createOperatorService,
  deleteOperatorOidcClient,
  deleteOperatorService,
  formatDynamicServiceLabel,
  formatUsageDurationCompact,
  getOperatorServicesUsageSummary,
  listOperatorOidcClients,
  listOperatorServiceUsageUsers,
  listOperatorServices,
  rotateOperatorOidcClientSecret,
  rotateOperatorServiceTelemetryToken,
  setOperatorServiceAccountAccess,
  upsertOperatorOidcClient,
  upsertOperatorService,
  type OperatorOidcClientEntryDTO,
  type OperatorServiceCatalogEntryDTO,
  type OperatorServiceUsageSummaryItemDTO,
  type OperatorServiceUsageUserItemDTO,
  type OperatorServiceUsageUsersPageDTO,
  type ServiceEntitlementSource,
  type ServiceUsageFilter,
  type ServiceUsageWindowDays
} from "../api/admin-services-api.ts";
import { segmentLabel, segmentTone } from "../app/operator-account-controller-model.ts";
import { useMobileViewport } from "../app/use-mobile-viewport.ts";
import {
  Alert,
  Badge,
  Button,
  Checkbox,
  Field,
  InfoPopover,
  Modal,
  SegmentedControl,
  Select,
  Switch,
  Tooltip,
  requestConfirm
} from "../components/ui/index.ts";
import { formatCount, formatDate } from "../console-model.ts";
import "./admin-directory-tables.css";

type ManagerView = "services" | "oidc_clients";
type ClientSourceFilter = "all" | "operator" | "dcr";

export interface AdminServiceOidcSummary {
  ready: boolean;
  totalServices: number;
  enabledServices: number;
  totalClients: number;
  activeClients: number;
  dcrClients: number;
  dcrServices: number;
}

interface ServiceFormState {
  editingExisting: boolean;
  serviceId: string;
  displayName: string;
  description: string;
  defaultOrigin: string;
  audience: string;
  admissionMode: string;
  grantCallerAccess: boolean;
  homepageUrl: string;
  iconKey: string;
  sortOrder: string;
  showInConsole: boolean;
  allowDcr: boolean;
  dcrHostsText: string;
  defaultLimitsJson: string;
  enabled: boolean;
  reason: string;
}

interface OidcClientFormState {
  editingExisting: boolean;
  clientId: string;
  displayName: string;
  serviceId: string;
  redirectUrisText: string;
  scopesText: string;
  publicClient: boolean;
  enabled: boolean;
  customSecret: string;
  reason: string;
}

const emptyServiceForm = (): ServiceFormState => ({
  editingExisting: false,
  serviceId: "",
  displayName: "",
  description: "",
  defaultOrigin: "",
  audience: "",
  admissionMode: "allowlist_only",
  grantCallerAccess: true,
  homepageUrl: "",
  iconKey: "globe",
  sortOrder: "100",
  showInConsole: true,
  allowDcr: false,
  dcrHostsText: "",
  defaultLimitsJson: "{}",
  enabled: true,
  reason: "operator_console"
});

const emptyOidcClientForm = (): OidcClientFormState => ({
  editingExisting: false,
  clientId: "",
  displayName: "",
  serviceId: "",
  redirectUrisText: "",
  scopesText: "openid profile email offline_access",
  publicClient: false,
  enabled: true,
  customSecret: "",
  reason: "operator_console"
});

function resolveServiceIcon(iconKey?: string) {
  switch ((iconKey || "").trim().toLowerCase()) {
    case "mail":
      return Mail;
    case "network":
    case "radar":
      return Radar;
    case "radio":
      return Radio;
    case "monitor":
      return MonitorSmartphone;
    case "cpu":
      return Cpu;
    default:
      return Globe;
  }
}

function presentAdmissionMode(mode: string): { label: string; color: "info" | "secondary" | "warning" } {
  switch (mode) {
    case "active_gateway_default_with_overrides":
    case "all_active_users":
      return { label: "活跃账号默认开放", color: "info" };
    case "commercial_customer_default_with_overrides":
      return { label: "商业客户默认开放", color: "secondary" };
    case "commercial_and_internal_default_with_overrides":
      return { label: "OPL Cloud 客户与内部用户默认开放", color: "info" };
    case "allowlist_only":
      return { label: "严格白名单", color: "warning" };
    default:
      return { label: mode, color: "secondary" };
  }
}

function presentConfigSource(source: string): { label: string; color: "info" | "secondary" | "warning" } {
  switch (source) {
    case "database":
      return { label: "数据库动态配置", color: "info" };
    case "env_seed":
      return { label: "环境变量种子", color: "secondary" };
    default:
      return { label: "核心默认", color: "secondary" };
  }
}

function presentEntitlementSource(source: ServiceEntitlementSource): {
  label: string;
  color: "info" | "secondary" | "success" | "warning" | "danger";
} {
  switch (source) {
    case "explicit_enabled":
      return { label: "显式白名单开启", color: "success" };
    case "default_enabled":
      return { label: "默认策略开放", color: "info" };
    case "explicit_disabled":
      return { label: "已手动禁用", color: "danger" };
    default:
      return { label: "未授权", color: "secondary" };
  }
}

function isHttpUrl(candidate?: string): boolean {
  if (!candidate) return false;
  return /^https?:\/\//i.test(candidate.trim());
}

function splitListText(raw: string): string[] {
  return Array.from(
    new Set(
      raw
        .split(/[\n,\s]+/)
        .map((item) => item.trim())
        .filter(Boolean)
    )
  );
}

export function AdminServiceOidcManager({
  csrfToken,
  refreshNonce,
  onCopyText,
  onSummaryChange,
  oidcProviderEnabled = true,
  oidcDcrEnabled = true,
  companionGrantsEnabled = true
}: {
  csrfToken: string;
  refreshNonce: number;
  onCopyText?: (text: string, label: string) => Promise<void> | void;
  onSummaryChange?: (summary: AdminServiceOidcSummary) => void;
  oidcProviderEnabled?: boolean;
  oidcDcrEnabled?: boolean;
  companionGrantsEnabled?: boolean;
}) {
  const isMobile = useMobileViewport();
  const [view, setView] = useState<ManagerView>("services");
  const [clientSourceFilter, setClientSourceFilter] = useState<ClientSourceFilter>("all");
  const [usageWindowDays, setUsageWindowDays] = useState<ServiceUsageWindowDays>(30);

  const [services, setServices] = useState<OperatorServiceCatalogEntryDTO[]>([]);
  const [usageSummaryItems, setUsageSummaryItems] = useState<OperatorServiceUsageSummaryItemDTO[]>([]);
  const [clients, setClients] = useState<OperatorOidcClientEntryDTO[]>([]);
  const [hasLoadedOnce, setHasLoadedOnce] = useState(false);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [readError, setReadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [actionSuccess, setActionSuccess] = useState("");

  const [serviceModalOpen, setServiceModalOpen] = useState(false);
  const [serviceForm, setServiceForm] = useState<ServiceFormState>(emptyServiceForm);
  const [serviceFormError, setServiceFormError] = useState("");

  const [clientModalOpen, setClientModalOpen] = useState(false);
  const [clientForm, setClientForm] = useState<OidcClientFormState>(emptyOidcClientForm);
  const [clientFormError, setClientFormError] = useState("");

  const [issuedSecretModal, setIssuedSecretModal] = useState<{
    id: string;
    displayName: string;
    secret: string;
    kind: "oidc" | "telemetry";
  } | null>(null);

  const [drawerServiceId, setDrawerServiceId] = useState("");
  const [usageFilter, setUsageFilter] = useState<ServiceUsageFilter>("all");
  const [usageSegment, setUsageSegment] = useState("all");
  const [usageHideTest, setUsageHideTest] = useState(false);
  const [usageSearchInput, setUsageSearchInput] = useState("");
  const [usageSearchCommitted, setUsageSearchCommitted] = useState("");
  const [usagePage, setUsagePage] = useState<OperatorServiceUsageUsersPageDTO | null>(null);
  const [usageLoading, setUsageLoading] = useState(false);
  const [usageError, setUsageError] = useState("");
  const [usageAccessBusyActorId, setUsageAccessBusyActorId] = useState("");

  const loadUsageSummaryOnly = useCallback(async (windowDays: ServiceUsageWindowDays, signal?: AbortSignal) => {
    if (!companionGrantsEnabled) {
      setUsageSummaryItems([]);
      return;
    }
    try {
      const res = await getOperatorServicesUsageSummary(windowDays, signal);
      if (!signal?.aborted) {
        setUsageSummaryItems(res.items);
      }
    } catch {
      if (!signal?.aborted) {
        setUsageSummaryItems([]);
      }
    }
  }, [companionGrantsEnabled]);

  const loadAll = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setReadError("");
    try {
      const [svcRes, cliRes, summaryRes] = await Promise.all([
        companionGrantsEnabled ? listOperatorServices(true, signal) : Promise.resolve({ items: [] }),
        oidcProviderEnabled ? listOperatorOidcClients({ includeDisabled: true }, signal) : Promise.resolve({ items: [] }),
        companionGrantsEnabled
          ? getOperatorServicesUsageSummary(usageWindowDays, signal).catch(() => ({ windowDays: usageWindowDays, items: [] }))
          : Promise.resolve({ windowDays: usageWindowDays, items: [] })
      ]);
      setServices(svcRes.items);
      setClients(cliRes.items);
      setUsageSummaryItems(summaryRes.items);
      setHasLoadedOnce(true);
    } catch (error) {
      if (signal?.aborted) return;
      setReadError(error instanceof Error ? error.message : "读取服务与 OIDC 配置失败");
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, [companionGrantsEnabled, oidcProviderEnabled, usageWindowDays]);

  useEffect(() => {
    const controller = new AbortController();
    void loadAll(controller.signal);
    return () => controller.abort();
  }, [loadAll, refreshNonce]);

  const loadDrawerUsers = useCallback(async (signal?: AbortSignal) => {
    if (!drawerServiceId) return;
    setUsageLoading(true);
    setUsageError("");
    try {
      const res = await listOperatorServiceUsageUsers(
        drawerServiceId,
        {
          windowDays: usageWindowDays,
          usageFilter,
          segment: usageSegment,
          hideTestAccounts: usageHideTest,
          search: usageSearchCommitted,
          page: 1,
          pageSize: 50
        },
        signal
      );
      if (!signal?.aborted) {
        setUsagePage(res);
      }
    } catch (error) {
      if (!signal?.aborted) {
        setUsageError(error instanceof Error ? error.message : "读取服务使用明细失败");
      }
    } finally {
      if (!signal?.aborted) {
        setUsageLoading(false);
      }
    }
  }, [drawerServiceId, usageFilter, usageHideTest, usageSearchCommitted, usageSegment, usageWindowDays]);

  useEffect(() => {
    if (!drawerServiceId) return;
    const controller = new AbortController();
    void loadDrawerUsers(controller.signal);
    return () => controller.abort();
  }, [drawerServiceId, loadDrawerUsers]);

  useEffect(() => {
    if (!drawerServiceId) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (document.querySelector("dialog[open]")) return;
      event.preventDefault();
      setDrawerServiceId("");
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [drawerServiceId]);

  const dcrActiveCount = useMemo(
    () => services.filter((svc) => svc.enabled && svc.allowDcr && svc.dcrAllowedRedirectHosts.length > 0).length,
    [services]
  );

  const dcrClientsCount = useMemo(
    () => clients.filter((cli) => cli.registrationSource === "dcr").length,
    [clients]
  );

  const servicesById = useMemo(
    () => new Map(services.map((svc) => [svc.serviceId, svc])),
    [services]
  );

  const usageSummaryById = useMemo(
    () => new Map(usageSummaryItems.map((item) => [item.serviceId, item])),
    [usageSummaryItems]
  );

  useEffect(() => {
    if (!onSummaryChange || !hasLoadedOnce) return;
    onSummaryChange({
      ready: true,
      totalServices: services.length,
      enabledServices: services.filter((svc) => svc.enabled).length,
      totalClients: clients.length,
      activeClients: clients.filter((cli) => cli.enabled).length,
      dcrClients: dcrClientsCount,
      dcrServices: dcrActiveCount
    });
  }, [clients, dcrActiveCount, dcrClientsCount, hasLoadedOnce, onSummaryChange, services]);

  const copySecret = async (value: string, label: string) => {
    if (onCopyText) {
      await onCopyText(value, label);
      return;
    }
    if (navigator.clipboard) {
      await navigator.clipboard.writeText(value);
      setActionSuccess(label);
    }
  };

  const updateServiceField = <K extends keyof ServiceFormState>(field: K, value: ServiceFormState[K]) => {
    setServiceForm((cur) => ({ ...cur, [field]: value }));
  };

  const updateClientField = <K extends keyof OidcClientFormState>(field: K, value: OidcClientFormState[K]) => {
    setClientForm((cur) => ({ ...cur, [field]: value }));
  };

  const openUsageDrawer = (entry: OperatorServiceCatalogEntryDTO) => {
    setDrawerServiceId(entry.serviceId);
    setUsageFilter("all");
    setUsageSegment("all");
    setUsageHideTest(false);
    setUsageSearchInput("");
    setUsageSearchCommitted("");
    setUsagePage(null);
    setUsageError("");
  };

  const handleToggleUsageUserAccess = async (user: OperatorServiceUsageUserItemDTO, nextEnabled: boolean) => {
    if (!drawerServiceId || usageAccessBusyActorId) return;
    setUsageAccessBusyActorId(user.actorId);
    setUsageError("");
    try {
      await setOperatorServiceAccountAccess(
        user.actorId,
        drawerServiceId,
        nextEnabled,
        nextEnabled ? "operator_service_usage_grant" : "operator_service_usage_revoke",
        csrfToken,
        `svc-usage-ent:${drawerServiceId}:${user.actorId}:${nextEnabled}:${crypto.randomUUID()}`
      );
      await Promise.all([
        loadDrawerUsers(),
        loadUsageSummaryOnly(usageWindowDays)
      ]);
    } catch (error) {
      setUsageError(error instanceof Error ? error.message : "更新用户服务权限失败");
    } finally {
      setUsageAccessBusyActorId("");
    }
  };

  const openNewServiceModal = () => {
    setServiceForm(emptyServiceForm());
    setServiceFormError("");
    setServiceModalOpen(true);
  };

  const openEditServiceModal = (entry: OperatorServiceCatalogEntryDTO) => {
    setServiceForm({
      editingExisting: true,
      serviceId: entry.serviceId,
      displayName: formatDynamicServiceLabel(entry.serviceId, entry.displayName),
      description: entry.description,
      defaultOrigin: entry.defaultOrigin,
      audience: entry.audience,
      admissionMode: entry.admissionMode,
      grantCallerAccess: false,
      homepageUrl: entry.homepageUrl,
      iconKey: entry.iconKey || "globe",
      sortOrder: String(entry.sortOrder || 100),
      showInConsole: entry.showInConsole,
      allowDcr: entry.allowDcr,
      dcrHostsText: (entry.dcrAllowedRedirectHosts || []).join("\n"),
      defaultLimitsJson: JSON.stringify(entry.defaultLimits || {}, null, 2),
      enabled: entry.enabled,
      reason: "operator_console_update"
    });
    setServiceFormError("");
    setServiceModalOpen(true);
  };

  const submitServiceForm = async (event: FormEvent) => {
    event.preventDefault();
    if (busy) return;
    const serviceId = serviceForm.serviceId.trim();
    if (!/^[a-z][a-z0-9_]{1,63}$/.test(serviceId)) {
      setServiceFormError("服务标识需匹配 ^[a-z][a-z0-9_]{1,63}$（小写字母开头，仅含小写字母、数字与下划线）。");
      return;
    }
    let parsedLimits: Record<string, unknown> = {};
    if (serviceForm.defaultLimitsJson.trim()) {
      try {
        const candidate = JSON.parse(serviceForm.defaultLimitsJson);
        if (!candidate || typeof candidate !== "object" || Array.isArray(candidate)) {
          setServiceFormError("默认配额 JSON 必须为对象（例如 {\"max_accounts\": 5}）。");
          return;
        }
        parsedLimits = candidate as Record<string, unknown>;
      } catch {
        setServiceFormError("默认配额 JSON 格式无效。");
        return;
      }
    }
    const hosts = splitListText(serviceForm.dcrHostsText);
    if (serviceForm.allowDcr && hosts.length === 0) {
      setServiceFormError("启用受控 DCR 时，至少需填写一个允许动态注册的回调域名。");
      return;
    }
    const sortOrderNum = Number.parseInt(serviceForm.sortOrder.trim() || "100", 10);
    setBusy(true);
    setServiceFormError("");
    setActionError("");
    setActionSuccess("");
    try {
      const shouldGrantCaller = !serviceForm.editingExisting
        && serviceForm.admissionMode === "allowlist_only"
        && serviceForm.grantCallerAccess;
      const payload = {
        serviceId,
        displayName: serviceForm.displayName.trim(),
        description: serviceForm.description.trim(),
        defaultOrigin: serviceForm.defaultOrigin.trim(),
        audience: serviceForm.audience.trim(),
        admissionMode: serviceForm.admissionMode,
        defaultLimits: parsedLimits,
        homepageUrl: serviceForm.homepageUrl.trim(),
        iconKey: serviceForm.iconKey.trim() || "globe",
        showInConsole: serviceForm.showInConsole,
        allowDcr: serviceForm.allowDcr,
        dcrAllowedRedirectHosts: hosts,
        enabled: serviceForm.enabled,
        sortOrder: Number.isFinite(sortOrderNum) ? sortOrderNum : 100,
        ...(shouldGrantCaller ? { grantCallerAccess: true } : {}),
        reason: serviceForm.reason.trim() || "operator_console"
      };
      const idem = `svc-upsert:${serviceId}:${crypto.randomUUID()}`;
      if (serviceForm.editingExisting) {
        await upsertOperatorService(serviceId, payload, csrfToken, idem);
      } else {
        await createOperatorService(payload, csrfToken, idem);
      }
      setServiceModalOpen(false);
      await loadAll();
      setActionSuccess(`服务「${formatDynamicServiceLabel(serviceId, payload.displayName)}」已即时生效（零重启）。`);
    } catch (error) {
      setServiceFormError(error instanceof Error ? error.message : "保存服务配置失败");
    } finally {
      setBusy(false);
    }
  };

  const handleQuickEnableService = async (entry: OperatorServiceCatalogEntryDTO) => {
    if (busy || entry.enabled) return;
    setBusy(true);
    setActionError("");
    setActionSuccess("");
    try {
      await upsertOperatorService(
        entry.serviceId,
        {
          serviceId: entry.serviceId,
          displayName: formatDynamicServiceLabel(entry.serviceId, entry.displayName),
          description: entry.description,
          defaultOrigin: entry.defaultOrigin,
          audience: entry.audience,
          admissionMode: entry.admissionMode,
          defaultLimits: entry.defaultLimits || {},
          homepageUrl: entry.homepageUrl,
          iconKey: entry.iconKey || "globe",
          showInConsole: entry.showInConsole,
          allowDcr: entry.allowDcr,
          dcrAllowedRedirectHosts: entry.dcrAllowedRedirectHosts || [],
          enabled: true,
          sortOrder: entry.sortOrder || 100,
          reason: "operator_console_reenable"
        },
        csrfToken,
        `svc-enable:${entry.serviceId}:${crypto.randomUUID()}`
      );
      await loadAll();
      setActionSuccess(`服务「${formatDynamicServiceLabel(entry.serviceId, entry.displayName)}」已恢复启用。`);
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "启用服务失败");
    } finally {
      setBusy(false);
    }
  };

  const serviceBeingEdited = serviceForm.editingExisting
    ? services.find((entry) => entry.serviceId === serviceForm.serviceId)
    : undefined;
  const telemetryActionLabel = serviceBeingEdited?.hasTelemetryToken ? "轮换遥测密钥" : "生成遥测密钥";

  const handleRotateTelemetryToken = async (entry: OperatorServiceCatalogEntryDTO) => {
    if (busy || !entry.enabled) return;
    const confirmed = await requestConfirm({
      title: `${telemetryActionLabel} · ${formatDynamicServiceLabel(entry.serviceId, entry.displayName)}`,
      description: entry.hasTelemetryToken ? "轮换后旧密钥立即失效。新密钥明文仅展示一次。" : "此密钥用于上报服务用量，明文仅展示一次。",
      confirmLabel: `确认${telemetryActionLabel}`,
      tone: entry.hasTelemetryToken ? "danger" : "primary"
    });
    if (!confirmed) return;

    setBusy(true);
    setServiceFormError("");
    setActionSuccess("");
    try {
      const result = await rotateOperatorServiceTelemetryToken(
        entry.serviceId,
        "operator_console_rotate",
        csrfToken,
        `svc-telemetry:${entry.serviceId}:${crypto.randomUUID()}`
      );
      setServices((current) => current.map((service) => service.serviceId === entry.serviceId ? result.entry : service));
      if (result.issuedTelemetryToken) {
        setIssuedSecretModal({
          id: entry.serviceId,
          kind: "telemetry",
          displayName: formatDynamicServiceLabel(result.entry.serviceId, result.entry.displayName),
          secret: result.issuedTelemetryToken
        });
      }
      setActionSuccess(`服务「${entry.serviceId}」遥测密钥已${entry.hasTelemetryToken ? "轮换" : "生成"}。`);
    } catch (error) {
      setServiceFormError(error instanceof Error ? error.message : "签发遥测密钥失败");
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteService = async (entry: OperatorServiceCatalogEntryDTO) => {
    if (busy) return;
    const isSeedOrCore = entry.configSource !== "database";
    const serviceLabel = formatDynamicServiceLabel(entry.serviceId, entry.displayName);
    const confirmed = await requestConfirm({
      title: isSeedOrCore ? `停用种子服务「${serviceLabel}」` : `删除或停用服务「${serviceLabel}」`,
      description: isSeedOrCore
        ? "该服务来自环境变量种子或核心默认，确认后将在数据库写入禁用墓碑（enabled=false）并立即阻断新令牌签发，无需重启。"
        : "确认移除该动态服务？若底层存在同名环境变量种子，将自动转为禁用墓碑以保持覆盖优先级。",
      confirmLabel: isSeedOrCore ? "确认写入禁用墓碑" : "确认移除",
      tone: "danger"
    });
    if (!confirmed) return;
    setBusy(true);
    setActionError("");
    setActionSuccess("");
    try {
      const res = await deleteOperatorService(
        entry.serviceId,
        "operator_console_delete",
        csrfToken,
        `svc-del:${entry.serviceId}:${crypto.randomUUID()}`
      );
      await loadAll();
      setActionSuccess(
        res.tombstoned
          ? `服务「${entry.serviceId}」已写入数据库禁用墓碑并覆盖种子配置。`
          : `动态服务「${entry.serviceId}」已删除。`
      );
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "移除服务失败");
    } finally {
      setBusy(false);
    }
  };

  const openNewClientModal = () => {
    setClientForm(emptyOidcClientForm());
    setClientFormError("");
    setClientModalOpen(true);
  };

  const openEditClientModal = (entry: OperatorOidcClientEntryDTO) => {
    setClientForm({
      editingExisting: true,
      clientId: entry.clientId,
      displayName: formatDynamicServiceLabel(entry.clientId, entry.displayName),
      serviceId: entry.serviceId || "",
      redirectUrisText: (entry.redirectUris || []).join("\n"),
      scopesText: (entry.scopes || []).join(" "),
      publicClient: entry.public,
      enabled: entry.enabled,
      customSecret: "",
      reason: "operator_console_update"
    });
    setClientFormError("");
    setClientModalOpen(true);
  };

  const submitClientForm = async (event: FormEvent) => {
    event.preventDefault();
    if (busy) return;
    const redirectUris = splitListText(clientForm.redirectUrisText);
    if (redirectUris.length === 0) {
      setClientFormError("至少需填写一个精确的 HTTPS（或本地回环）回调地址 redirect_uri。");
      return;
    }
    const scopes = splitListText(clientForm.scopesText);
    setBusy(true);
    setClientFormError("");
    setActionError("");
    setActionSuccess("");
    try {
      const clientId = clientForm.clientId.trim();
      const payload = {
        ...(clientId ? { clientId } : {}),
        displayName: clientForm.displayName.trim(),
        redirectUris,
        scopes: scopes.length > 0 ? scopes : ["openid", "profile", "email", "offline_access"],
        serviceId: clientForm.serviceId.trim(),
        public: clientForm.publicClient,
        enabled: clientForm.enabled,
        ...(clientForm.customSecret.trim() && !clientForm.publicClient
          ? { clientSecret: clientForm.customSecret.trim() }
          : {}),
        reason: clientForm.reason.trim() || "operator_console"
      };
      const idem = `oidc-upsert:${clientId || "new"}:${crypto.randomUUID()}`;
      const res = clientForm.editingExisting && clientId
        ? await upsertOperatorOidcClient(clientId, payload, csrfToken, idem)
        : await createOperatorOidcClient(payload, csrfToken, idem);
      setClientModalOpen(false);
      await loadAll();
      if (res.issuedClientSecret) {
        setIssuedSecretModal({
          id: res.client.clientId,
          kind: "oidc",
          displayName: formatDynamicServiceLabel(res.client.clientId, res.client.displayName),
          secret: res.issuedClientSecret
        });
      }
      setActionSuccess(`OIDC 客户端「${formatDynamicServiceLabel(res.client.clientId, res.client.displayName)}」已即时生效。`);
    } catch (error) {
      setClientFormError(error instanceof Error ? error.message : "保存 OIDC 客户端失败");
    } finally {
      setBusy(false);
    }
  };

  const handleQuickEnableClient = async (entry: OperatorOidcClientEntryDTO) => {
    if (busy || entry.enabled) return;
    setBusy(true);
    setActionError("");
    setActionSuccess("");
    try {
      await upsertOperatorOidcClient(
        entry.clientId,
        {
          clientId: entry.clientId,
          displayName: formatDynamicServiceLabel(entry.clientId, entry.displayName),
          redirectUris: entry.redirectUris || [],
          scopes: entry.scopes?.length ? entry.scopes : ["openid", "profile", "email", "offline_access"],
          serviceId: entry.serviceId || "",
          public: entry.public,
          enabled: true,
          reason: "operator_console_reenable"
        },
        csrfToken,
        `oidc-enable:${entry.clientId}:${crypto.randomUUID()}`
      );
      await loadAll();
      setActionSuccess(`OIDC 客户端「${formatDynamicServiceLabel(entry.clientId, entry.displayName)}」已恢复启用。`);
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "启用客户端失败");
    } finally {
      setBusy(false);
    }
  };

  const handleRotateSecret = async (entry: OperatorOidcClientEntryDTO) => {
    if (busy || entry.public) return;
    const clientLabel = formatDynamicServiceLabel(entry.clientId, entry.displayName);
    const confirmed = await requestConfirm({
      title: `轮换密钥 · ${clientLabel}`,
      description: "轮换后旧 client_secret 立即失效，新密钥明文仅展示一次（服务端仅存储 SHA-256 摘要）。确认立即轮换？",
      confirmLabel: "确认轮换密钥",
      tone: "danger"
    });
    if (!confirmed) return;
    setBusy(true);
    setActionError("");
    setActionSuccess("");
    try {
      const res = await rotateOperatorOidcClientSecret(
        entry.clientId,
        "operator_console_rotate",
        csrfToken,
        `oidc-rot:${entry.clientId}:${crypto.randomUUID()}`
      );
      await loadAll();
      if (res.issuedClientSecret) {
        setIssuedSecretModal({
          id: res.client.clientId,
          kind: "oidc",
          displayName: formatDynamicServiceLabel(res.client.clientId, res.client.displayName),
          secret: res.issuedClientSecret
        });
      }
      setActionSuccess(`客户端「${entry.clientId}」密钥已轮换。`);
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "轮换客户端密钥失败");
    } finally {
      setBusy(false);
    }
  };

  const handleDeleteClient = async (entry: OperatorOidcClientEntryDTO) => {
    if (busy) return;
    const clientLabel = formatDynamicServiceLabel(entry.clientId, entry.displayName);
    const isSeed = entry.configSource === "env_seed";
    const confirmed = await requestConfirm({
      title: `${isSeed ? "停用种子客户端" : "移除或停用客户端"} · ${clientLabel}`,
      description: "确认移除该 OAuth 2.1 / OIDC 客户端？若来自环境变量种子，将自动写入禁用墓碑防止重启回退。",
      confirmLabel: isSeed ? "确认停用" : "确认移除",
      tone: "danger"
    });
    if (!confirmed) return;
    setBusy(true);
    setActionError("");
    setActionSuccess("");
    try {
      const res = await deleteOperatorOidcClient(
        entry.clientId,
        "operator_console_delete",
        csrfToken,
        `oidc-del:${entry.clientId}:${crypto.randomUUID()}`
      );
      await loadAll();
      setActionSuccess(
        res.tombstoned
          ? `客户端「${entry.clientId}」已写入数据库禁用墓碑。`
          : `客户端「${entry.clientId}」已删除。`
      );
    } catch (error) {
      setActionError(error instanceof Error ? error.message : "移除客户端失败");
    } finally {
      setBusy(false);
    }
  };

  const renderUsageCell = (serviceId: string) => {
    const summary = usageSummaryById.get(serviceId);
    const activeCount = summary?.activeUserCount ?? 0;
    const entitledCount = summary?.entitledUserCount ?? 0;
    const totalAuth = summary?.totalAuthEvents ?? 0;
    const clientDur = summary?.hasDurationTelemetry
      ? formatUsageDurationCompact(summary.totalClientActiveSeconds)
      : "";
    const hostDur = summary?.hasDurationTelemetry
      ? formatUsageDurationCompact(summary.totalHostOnlineSeconds)
      : "";
    const secondaryParts = [`登录/授权 ${formatCount(totalAuth)} 次`];
    if (clientDur) secondaryParts.push(`客户端活跃 ${clientDur}`);
    if (hostDur) secondaryParts.push(`宿主在线 ${hostDur}`);
    return (
      <div className="admin-usage-stack">
        <strong>{`活跃 ${formatCount(activeCount)} / 授权 ${formatCount(entitledCount)} 人`}</strong>
        <span>{secondaryParts.join(" · ")}</span>
        <small>{summary?.lastUsedAt ? `最近活跃：${formatDate(summary.lastUsedAt, true)}` : "暂无使用记录"}</small>
      </div>
    );
  };

  const filteredClients = clients.filter((item) => {
    if (clientSourceFilter === "all") return true;
    return item.registrationSource === clientSourceFilter;
  });

  const operatorClientsCount = clients.length - dcrClientsCount;
  const drawerService = drawerServiceId ? servicesById.get(drawerServiceId) : undefined;
  const drawerSummary = drawerServiceId ? usageSummaryById.get(drawerServiceId) : undefined;
  const drawerServiceTitle = drawerService
    ? formatDynamicServiceLabel(drawerService.serviceId, drawerService.displayName)
    : drawerServiceId;

  const telemetrySecret = issuedSecretModal?.kind === "telemetry";
  const secretIdLabel = telemetrySecret ? "服务标识" : "Client ID";
  const secretValueLabel = telemetrySecret ? "遥测密钥" : "Client Secret";

  return (
    <section className="panel" aria-label="应用接入与单点登录">
      <div className="panel-title">
        <div className="panel-title__inline">
          <h2>应用接入与单点登录</h2>
          <InfoPopover label="应用接入与单点登录说明" title="应用接入与单点登录（OAuth 2.1 / OIDC）">
            <p>管理哪些生态应用（如 MailX、NetFleet、OPL Link）可以使用 OPL 账号一键登录，以及每项应用默认开放给哪些用户。所有变更即时写入数据库，无需重启服务。</p>
            <p>新接入应用默认采用「严格白名单」策略并自动授权当前操作管理员，配合按日聚合的授权人数、实际活跃人数与闲置白名单明细，实现精细化访问治理。</p>
          </InfoPopover>
        </div>
        <div className="admin-services-header-actions">
          <Button busy={loading} disabled={busy} onClick={() => void loadAll()} size="sm" variant="outline">
            <RefreshCw aria-hidden size={15} />刷新列表
          </Button>
          {view === "services" ? (
            <Button color="primary" disabled={busy} onClick={openNewServiceModal} size="sm">
              <Plus aria-hidden size={15} />接入新应用
            </Button>
          ) : (
            <Button color="primary" disabled={busy} onClick={openNewClientModal} size="sm">
              <Plus aria-hidden size={15} />新增登录客户端
            </Button>
          )}
        </div>
      </div>

      <div className="admin-services-toolbar">
        <SegmentedControl<ManagerView>
          ariaLabel="应用与登录客户端视图切换"
          onChange={setView}
          options={[
            { value: "services", label: `已接入应用 (${services.length})` },
            { value: "oidc_clients", label: `登录客户端 · SSO / MCP (${clients.length})` }
          ]}
          value={view}
        />
        <div className="admin-services-toolbar__meta">
          {view === "oidc_clients" ? (
            <SegmentedControl<ClientSourceFilter>
              ariaLabel="登录客户端来源筛选"
              onChange={setClientSourceFilter}
              options={[
                { value: "all", label: `全部 (${clients.length})` },
                { value: "operator", label: `管理员配置 (${operatorClientsCount})` },
                { value: "dcr", label: `AI 工具自助注册 (${dcrClientsCount})` }
              ]}
              value={clientSourceFilter}
            />
          ) : (
            <>
              <SegmentedControl
                ariaLabel="服务使用统计时间窗"
                onChange={(val) => setUsageWindowDays(Number(val) as ServiceUsageWindowDays)}
                options={[
                  { value: "7", label: "近 7 天" },
                  { value: "30", label: "近 30 天" },
                  { value: "90", label: "近 90 天" },
                  { value: "180", label: "近 180 天" }
                ]}
                value={String(usageWindowDays)}
              />
              <span className="admin-dcr-summary">
                <span aria-hidden="true" className={dcrActiveCount > 0 ? "ss-dot ss-dot--ok" : "ss-dot ss-dot--muted"} />
                {dcrActiveCount > 0 ? "外部 AI 自助接入已开启（" + dcrActiveCount + " 项应用）" : "外部 AI 自助接入未开启"}
              </span>
            </>
          )}
        </div>
      </div>

      {view === "services" && !companionGrantsEnabled ? (
        <Alert
          color="warning"
          description="当前实例已关闭「配套服务授权」模块，仅保留只读说明；可在「系统状态 → 能力开关与用量」启用。"
          title="配套服务授权模块未启用"
        />
      ) : null}
      {view === "oidc_clients" && !oidcProviderEnabled ? (
        <Alert
          color="warning"
          description="当前实例已关闭「OIDC 身份提供方」模块，OIDC 登录与客户端管理接口已停用；可在「系统状态 → 能力开关与用量」随时启用。"
          title="OIDC 身份提供方模块未启用"
        />
      ) : null}
      {view === "oidc_clients" && oidcProviderEnabled && !oidcDcrEnabled ? (
        <Alert
          color="info"
          description="「OIDC 动态客户端注册」当前处于关闭状态，仅支持管理员预先配置的固定客户端。"
          title="动态客户端注册已停用"
        />
      ) : null}
      {readError ? <Alert color="danger" description={readError} title="读取运行时配置失败" /> : null}
      {actionError ? <Alert color="danger" description={actionError} title="变更未生效" /> : null}
      {actionSuccess ? <div role="status"><Alert color="success" description={actionSuccess} title="配置已即时生效" /></div> : null}

      {loading && services.length === 0 && clients.length === 0 ? (
        <div className="source-loading" role="status"><span className="spinner" />正在读取已接入应用与登录客户端…</div>
      ) : view === "services" ? (
        services.length === 0 ? (
          <div className="empty-panel">当前暂无已接入应用，点击右上角「接入新应用」即可免重启新增。</div>
        ) : !isMobile ? (
          <div className="table-wrap admin-services-table" role="region" aria-label="已接入应用列表" tabIndex={0}>
            <table className="ops-table">
              <colgroup>
                <col className="admin-svc-col-identity" />
                <col className="admin-svc-col-status" />
                <col className="admin-svc-col-policy" />
                <col className="admin-svc-col-usage" />
                <col className="admin-svc-col-origin" />
                <col className="admin-svc-col-dcr" />
                <col className="admin-svc-col-actions" />
              </colgroup>
              <thead>
                <tr>
                  <th scope="col">应用名称</th>
                  <th scope="col">状态 / 来源</th>
                  <th scope="col">默认开放范围</th>
                  <th scope="col">{`近 ${usageWindowDays} 天使用`}</th>
                  <th scope="col">应用地址与令牌标识</th>
                  <th scope="col"><span className="admin-dcr-heading">外部 AI 自助接入</span></th>
                  <th scope="col">操作</th>
                </tr>
              </thead>
              <tbody>
                {services.map((entry) => {
                  const sourceMeta = presentConfigSource(entry.configSource);
                  const policyMeta = presentAdmissionMode(entry.admissionMode);
                  const ServiceIcon = resolveServiceIcon(entry.iconKey);
                  const serviceTitle = formatDynamicServiceLabel(entry.serviceId, entry.displayName);
                  const entryHref = isHttpUrl(entry.homepageUrl)
                    ? entry.homepageUrl.trim()
                    : isHttpUrl(entry.defaultOrigin)
                      ? entry.defaultOrigin.trim()
                      : "";
                  const originText = entry.defaultOrigin?.trim() || entry.homepageUrl?.trim() || "";
                  const showDeleteAction = entry.enabled || entry.configSource === "database";
                  return (
                    <tr key={entry.serviceId}>
                      <td>
                        <div className="admin-service-identity">
                          <span aria-hidden="true" className={`admin-service-icon ${entry.enabled ? "" : "is-disabled"}`}>
                            <ServiceIcon size={15} />
                          </span>
                          <div className="admin-service-copy">
                            <div className="admin-service-title-row">
                              <strong>{serviceTitle}</strong>
                            </div>
                            <div className="admin-service-meta-row">
                              <code>{entry.serviceId}</code>
                              {entry.showInConsole ? <span className="admin-inline-tag">控制台可见</span> : null}
                              <span className="admin-sort-tag" title="排序权重">#{entry.sortOrder}</span>
                            </div>
                            {entry.description ? <small className="admin-cell-desc">{entry.description}</small> : null}
                          </div>
                        </div>
                      </td>
                      <td>
                        <div className="admin-badge-stack">
                          <Badge color={entry.enabled ? "success" : "danger"}>
                            <span aria-hidden="true" className={`ss-dot ${entry.enabled ? "ss-dot--ok" : "ss-dot--bad"}`} />
                            {entry.enabled ? "已启用" : "已停用（墓碑）"}
                          </Badge>
                          <Badge color={sourceMeta.color}>{sourceMeta.label}</Badge>
                        </div>
                      </td>
                      <td>
                        <Badge className="admin-policy-badge" color={policyMeta.color}>{policyMeta.label}</Badge>
                      </td>
                      <td>{renderUsageCell(entry.serviceId)}</td>
                      <td>
                        <div className="admin-origin-stack">
                          {entryHref && originText ? (
                            <a className="admin-origin-link" href={entryHref} rel="noreferrer" target="_blank">
                              <code>{originText}</code>
                              <ExternalLink aria-hidden size={12} />
                            </a>
                          ) : originText ? (
                            <code>{originText}</code>
                          ) : (
                            <span className="admin-core-origin">（核心内置）</span>
                          )}
                          <span className="admin-aud-line">aud: <code>{entry.audience}</code></span>
                        </div>
                      </td>
                      <td>
                        {entry.allowDcr ? (
                          <div className="admin-dcr-stack">
                            <span className="admin-dcr-label">公开 PKCE DCR</span>
                            {entry.dcrAllowedRedirectHosts.length > 0 ? (
                              <div className="admin-host-list">
                                {entry.dcrAllowedRedirectHosts.map((host) => (
                                  <code className="admin-host-chip" key={host}>{host}</code>
                                ))}
                              </div>
                            ) : (
                              <span className="admin-muted-cell">未配置域名</span>
                            )}
                          </div>
                        ) : (
                          <span className="admin-muted-cell">关闭</span>
                        )}
                      </td>
                      <td>
                        <div className="runtime-row-actions">
                          <Button disabled={busy} onClick={() => openUsageDrawer(entry)} size="sm" variant="outline">
                            <BarChart3 aria-hidden size={14} />使用明细
                          </Button>
                          <Button disabled={busy} onClick={() => openEditServiceModal(entry)} size="sm" variant="outline">编辑</Button>
                          {!entry.enabled ? (
                            <Button color="primary" disabled={busy} onClick={() => void handleQuickEnableService(entry)} size="sm" variant="outline">
                              <CheckCircle2 aria-hidden size={14} />启用
                            </Button>
                          ) : null}
                          {showDeleteAction ? (
                            <Button color="danger" disabled={busy} onClick={() => void handleDeleteService(entry)} size="sm" variant="ghost">
                              <Trash2 aria-hidden size={14} />{entry.configSource === "database" ? "移除" : "停用"}
                            </Button>
                          ) : null}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="runtime-versions-mobile">
            {services.map((entry) => {
              const sourceMeta = presentConfigSource(entry.configSource);
              const policyMeta = presentAdmissionMode(entry.admissionMode);
              const ServiceIcon = resolveServiceIcon(entry.iconKey);
              const serviceTitle = formatDynamicServiceLabel(entry.serviceId, entry.displayName);
              const entryHref = isHttpUrl(entry.homepageUrl)
                ? entry.homepageUrl.trim()
                : isHttpUrl(entry.defaultOrigin)
                  ? entry.defaultOrigin.trim()
                  : "";
              const originText = entry.defaultOrigin?.trim() || entry.homepageUrl?.trim() || "";
              const showDeleteAction = entry.enabled || entry.configSource === "database";
              return (
                <article className="operator-object-card" key={entry.serviceId}>
                  <header className="operator-object-card__header">
                    <div className="admin-service-identity">
                      <span aria-hidden="true" className={`admin-service-icon ${entry.enabled ? "" : "is-disabled"}`}>
                        <ServiceIcon size={15} />
                      </span>
                      <div className="admin-service-copy">
                        <div className="admin-service-title-row"><strong>{serviceTitle}</strong></div>
                        <div className="admin-service-meta-row">
                          <code>{entry.serviceId}</code>
                          {entry.showInConsole ? <span className="admin-inline-tag">控制台可见</span> : null}
                        </div>
                      </div>
                    </div>
                    <Badge color={entry.enabled ? "success" : "danger"}>{entry.enabled ? "已启用" : "已停用"}</Badge>
                  </header>
                  {entry.description ? <small className="admin-cell-desc">{entry.description}</small> : null}
                  <dl className="operator-object-card__facts">
                    <div><dt>配置来源</dt><dd><Badge color={sourceMeta.color}>{sourceMeta.label}</Badge></dd></div>
                    <div><dt>准入策略</dt><dd><Badge color={policyMeta.color}>{policyMeta.label}</Badge></dd></div>
                    <div className="operator-object-card__wide">
                      <dt>{`近 ${usageWindowDays} 天使用`}</dt>
                      <dd>{renderUsageCell(entry.serviceId)}</dd>
                    </div>
                    <div className="operator-object-card__wide">
                      <dt>服务入口 / Audience</dt>
                      <dd>
                        {entryHref && originText ? (
                          <a className="admin-origin-link" href={entryHref} rel="noreferrer" target="_blank">
                            <code>{originText}</code>
                            <ExternalLink aria-hidden size={12} />
                          </a>
                        ) : (
                          <code>{originText || "（核心内置）"}</code>
                        )}
                        {" · "}
                        <span className="admin-aud-line">aud: <code>{entry.audience}</code></span>
                      </dd>
                    </div>
                    <div className="operator-object-card__wide">
                      <dt>受控 DCR</dt>
                      <dd>{entry.allowDcr ? `开启（${entry.dcrAllowedRedirectHosts.join(", ") || "—"}）` : "关闭"}</dd>
                    </div>
                  </dl>
                  <div className="operator-card-actions">
                    <Button disabled={busy} onClick={() => openUsageDrawer(entry)} size="sm" variant="outline">
                      <BarChart3 aria-hidden size={14} />使用明细
                    </Button>
                    <Button disabled={busy} onClick={() => openEditServiceModal(entry)} size="sm" variant="outline">编辑</Button>
                    {!entry.enabled ? (
                      <Button color="primary" disabled={busy} onClick={() => void handleQuickEnableService(entry)} size="sm" variant="outline">
                        <CheckCircle2 aria-hidden size={14} />启用
                      </Button>
                    ) : null}
                    {showDeleteAction ? (
                      <Button color="danger" disabled={busy} onClick={() => void handleDeleteService(entry)} size="sm" variant="ghost">
                        <Trash2 aria-hidden size={14} />{entry.configSource === "database" ? "移除" : "停用"}
                      </Button>
                    ) : null}
                  </div>
                </article>
              );
            })}
          </div>
        )
      ) : filteredClients.length === 0 ? (
        <div className="empty-panel">当前筛选条件下暂无 OIDC 客户端。</div>
      ) : !isMobile ? (
        <div className="table-wrap admin-oidc-clients-table" role="region" aria-label="登录客户端列表" tabIndex={0}>
          <table className="ops-table">
            <colgroup>
              <col className="admin-oidc-col-identity" />
              <col className="admin-oidc-col-type" />
              <col className="admin-oidc-col-service" />
              <col className="admin-oidc-col-uris" />
              <col className="admin-oidc-col-status" />
              <col className="admin-oidc-col-actions" />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">客户端名称 / Client ID</th>
                <th scope="col">认证方式 / 来源 / 权限范围</th>
                <th scope="col">关联应用</th>
                <th scope="col">允许回调地址</th>
                <th scope="col">状态 / 最近活跃</th>
                <th scope="col">操作</th>
              </tr>
            </thead>
            <tbody>
              {filteredClients.map((entry) => {
                const clientTitle = formatDynamicServiceLabel(entry.clientId, entry.displayName);
                const linkedService = entry.serviceId ? servicesById.get(entry.serviceId) : undefined;
                const linkedLabel = entry.serviceId
                  ? formatDynamicServiceLabel(entry.serviceId, linkedService?.displayName)
                  : "";
                const showDeleteAction = entry.enabled || entry.configSource !== "env_seed";
                return (
                  <tr key={entry.clientId}>
                    <td>
                      <div className="admin-service-identity">
                        <span aria-hidden="true" className={`admin-service-icon ${entry.enabled ? "" : "is-disabled"}`}>
                          <KeyRound size={15} />
                        </span>
                        <div className="admin-service-copy">
                          <div className="admin-service-title-row">
                            <strong>{clientTitle}</strong>
                          </div>
                          <div className="admin-client-id-row">
                            <code title={entry.clientId}>{entry.clientId}</code>
                            <Tooltip compact content={`复制 ${entry.clientId}`}>
                              <Button
                                aria-label={`复制 ${entry.clientId}`}
                                onClick={() => void copySecret(entry.clientId, "Client ID 已复制")}
                                size="sm"
                                variant="ghost"
                              >
                                <Copy aria-hidden size={13} />
                              </Button>
                            </Tooltip>
                          </div>
                        </div>
                      </div>
                    </td>
                    <td>
                      <div className="admin-badge-stack">
                        <Badge color={entry.public ? "info" : "secondary"}>{entry.public ? "公开 PKCE S256" : "机密客户端"}</Badge>
                        <Badge color={entry.registrationSource === "dcr" ? "warning" : "secondary"}>
                          {entry.registrationSource === "dcr" ? "RFC 7591 DCR" : entry.configSource === "env_seed" ? "环境变量种子" : "管理员创建"}
                        </Badge>
                      </div>
                      {entry.scopes?.length ? (
                        <div className="admin-scope-list">
                          {entry.scopes.map((scope) => (
                            <code className="admin-scope-chip" key={scope}>{scope}</code>
                          ))}
                        </div>
                      ) : null}
                    </td>
                    <td>
                      {entry.serviceId ? (
                        <div className="admin-linked-service">
                          <strong>{linkedLabel}</strong>
                          <code>{entry.serviceId}</code>
                        </div>
                      ) : (
                        <span className="admin-muted-cell">通用账号范围</span>
                      )}
                    </td>
                    <td>
                      <div className="admin-uri-list">
                        {(entry.redirectUris || []).map((uri) => (
                          <code key={uri}>{uri}</code>
                        ))}
                      </div>
                    </td>
                    <td>
                      <div className="admin-status-meta-stack">
                        <Badge color={entry.enabled ? "success" : "danger"}>
                          <span aria-hidden="true" className={`ss-dot ${entry.enabled ? "ss-dot--ok" : "ss-dot--bad"}`} />
                          {entry.enabled ? "有效" : "已停用（墓碑）"}
                        </Badge>
                        {entry.lastUsedAt ? <small className="admin-muted-cell">活跃：{formatDate(entry.lastUsedAt, true)}</small> : null}
                        {entry.expiresAt ? <small className="admin-muted-cell">回收：{formatDate(entry.expiresAt)}</small> : null}
                      </div>
                    </td>
                    <td>
                      <div className="runtime-row-actions">
                        <Button disabled={busy} onClick={() => openEditClientModal(entry)} size="sm" variant="outline">编辑</Button>
                        {!entry.public && entry.enabled ? (
                          <Button disabled={busy} onClick={() => void handleRotateSecret(entry)} size="sm" variant="outline">
                            <RotateCcw aria-hidden size={14} />轮换密钥
                          </Button>
                        ) : null}
                        {!entry.enabled ? (
                          <Button color="primary" disabled={busy} onClick={() => void handleQuickEnableClient(entry)} size="sm" variant="outline">
                            <CheckCircle2 aria-hidden size={14} />启用
                          </Button>
                        ) : null}
                        {showDeleteAction ? (
                          <Button color="danger" disabled={busy} onClick={() => void handleDeleteClient(entry)} size="sm" variant="ghost">
                            <Trash2 aria-hidden size={14} />{entry.configSource === "env_seed" ? "停用" : "移除"}
                          </Button>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="runtime-versions-mobile">
          {filteredClients.map((entry) => {
            const clientTitle = formatDynamicServiceLabel(entry.clientId, entry.displayName);
            const linkedService = entry.serviceId ? servicesById.get(entry.serviceId) : undefined;
            const linkedLabel = entry.serviceId
              ? formatDynamicServiceLabel(entry.serviceId, linkedService?.displayName)
              : "";
            const showDeleteAction = entry.enabled || entry.configSource !== "env_seed";
            return (
              <article className="operator-object-card" key={entry.clientId}>
                <header className="operator-object-card__header">
                  <div className="admin-service-copy">
                    <div className="admin-service-title-row"><strong>{clientTitle}</strong></div>
                    <div className="admin-client-id-row">
                      <code>{entry.clientId}</code>
                      <Button
                        aria-label={`复制 ${entry.clientId}`}
                        onClick={() => void copySecret(entry.clientId, "Client ID 已复制")}
                        size="sm"
                        variant="ghost"
                      >
                        <Copy aria-hidden size={13} />
                      </Button>
                    </div>
                  </div>
                  <Badge color={entry.enabled ? "success" : "danger"}>{entry.enabled ? "有效" : "已停用"}</Badge>
                </header>
                <dl className="operator-object-card__facts">
                  <div>
                    <dt>客户端类型</dt>
                    <dd>{entry.public ? "公开 PKCE S256" : "机密客户端"}</dd>
                  </div>
                  <div>
                    <dt>注册来源</dt>
                    <dd>{entry.registrationSource === "dcr" ? "RFC 7591 DCR" : entry.configSource === "env_seed" ? "环境变量种子" : "管理员创建"}</dd>
                  </div>
                  <div className="operator-object-card__wide">
                    <dt>关联配套服务</dt>
                    <dd>{entry.serviceId ? <><strong>{linkedLabel}</strong> <code>({entry.serviceId})</code></> : "通用账号范围"}</dd>
                  </div>
                  {entry.scopes?.length ? (
                    <div className="operator-object-card__wide">
                      <dt>允许 Scopes</dt>
                      <dd>
                        <div className="admin-scope-list">
                          {entry.scopes.map((scope) => (
                            <code className="admin-scope-chip" key={scope}>{scope}</code>
                          ))}
                        </div>
                      </dd>
                    </div>
                  ) : null}
                  <div className="operator-object-card__wide">
                    <dt>回调地址 (Redirect URIs)</dt>
                    <dd>
                      <div className="admin-uri-list">
                        {(entry.redirectUris || []).map((uri) => (
                          <code key={uri}>{uri}</code>
                        ))}
                      </div>
                    </dd>
                  </div>
                </dl>
                <div className="operator-card-actions">
                  <Button disabled={busy} onClick={() => openEditClientModal(entry)} size="sm" variant="outline">编辑</Button>
                  {!entry.public && entry.enabled ? (
                    <Button disabled={busy} onClick={() => void handleRotateSecret(entry)} size="sm" variant="outline">
                      <RotateCcw aria-hidden size={14} />轮换密钥
                    </Button>
                  ) : null}
                  {!entry.enabled ? (
                    <Button color="primary" disabled={busy} onClick={() => void handleQuickEnableClient(entry)} size="sm" variant="outline">
                      <CheckCircle2 aria-hidden size={14} />启用
                    </Button>
                  ) : null}
                  {showDeleteAction ? (
                    <Button color="danger" disabled={busy} onClick={() => void handleDeleteClient(entry)} size="sm" variant="ghost">
                      <Trash2 aria-hidden size={14} />{entry.configSource === "env_seed" ? "停用" : "移除"}
                    </Button>
                  ) : null}
                </div>
              </article>
            );
          })}
        </div>
      )}

      {drawerServiceId ? (
        <>
          <div aria-hidden="true" className="unifi-drawer-backdrop" onClick={() => setDrawerServiceId("")} />
          <aside
            aria-label={`使用明细 · ${drawerServiceTitle}`}
            className="unifi-drawer unifi-drawer--wide admin-usage-drawer"
            role="dialog"
          >
            <header className="unifi-drawer__header">
              <div className="admin-usage-drawer__title">
                <h3>{`使用明细 · ${drawerServiceTitle}`}</h3>
                <div className="admin-service-meta-row">
                  <code>{drawerServiceId}</code>
                  {drawerService ? (
                    <Badge color={presentAdmissionMode(drawerService.admissionMode).color}>
                      {presentAdmissionMode(drawerService.admissionMode).label}
                    </Badge>
                  ) : null}
                  <small>{`统计窗口：近 ${usageWindowDays} 天（Asia/Shanghai 自然日）`}</small>
                </div>
              </div>
              <Button
                aria-label="关闭使用明细"
                color="secondary"
                onClick={() => setDrawerServiceId("")}
                size="sm"
                uniform
                variant="ghost"
              >
                <X aria-hidden size={18} />
              </Button>
            </header>

            <div className="unifi-drawer__body">
              <div className="admin-usage-drawer__kpis">
                <div className="admin-usage-drawer__kpi">
                  <span>当前已授权</span>
                  <strong>{formatCount(drawerSummary?.entitledUserCount ?? usagePage?.unusedTotal ?? 0)}</strong>
                </div>
                <div className="admin-usage-drawer__kpi">
                  <span>{`近 ${usageWindowDays} 天实际使用`}</span>
                  <strong>{formatCount(usagePage?.activeTotal ?? drawerSummary?.activeUserCount ?? 0)}</strong>
                </div>
                <div className="admin-usage-drawer__kpi">
                  <span>仅授权未使用</span>
                  <strong>{formatCount(usagePage?.unusedTotal ?? drawerSummary?.entitledUnusedCount ?? 0)}</strong>
                </div>
                <div className="admin-usage-drawer__kpi">
                  <span>累计登录 / 授权</span>
                  <strong>{formatCount(drawerSummary?.totalAuthEvents ?? 0)}</strong>
                </div>
              </div>

              <div className="admin-usage-drawer__controls">
                <div className="admin-usage-drawer__row">
                  <SegmentedControl<ServiceUsageFilter>
                    ariaLabel="使用状态筛选"
                    onChange={setUsageFilter}
                    options={[
                      { value: "all", label: `全部 (${formatCount(usagePage?.allTotal ?? 0)})` },
                      { value: "active", label: `实际使用 (${formatCount(usagePage?.activeTotal ?? 0)})` },
                      { value: "unused", label: `仅授权未使用 (${formatCount(usagePage?.unusedTotal ?? 0)})` }
                    ]}
                    value={usageFilter}
                  />
                  <Checkbox
                    checked={usageHideTest}
                    label="隐藏测试/其他账号"
                    onChange={setUsageHideTest}
                  />
                </div>
                <div className="admin-usage-drawer__filters">
                  <Select
                    ariaLabel="商业分组过滤"
                    label="商业分组"
                    onChange={setUsageSegment}
                    options={[
                      { value: "all", label: "全部分组" },
                      { value: "external_commercial", label: "OPL Cloud 客户" },
                      { value: "internal_staff", label: "内部用户" },
                      { value: "other", label: "其他" }
                    ]}
                    value={usageSegment}
                  />
                  <form
                    className="operator-accounts-search"
                    onSubmit={(event) => {
                      event.preventDefault();
                      setUsageSearchCommitted(usageSearchInput.trim());
                    }}
                  >
                    <input
                      aria-label="搜索使用明细用户"
                      onChange={(event) => {
                        const val = event.currentTarget.value;
                        setUsageSearchInput(val);
                        if (!val && usageSearchCommitted) setUsageSearchCommitted("");
                      }}
                      placeholder="搜索邮箱、显示名或用户 ID"
                      type="search"
                      value={usageSearchInput}
                    />
                    <Button className="operator-accounts-search__submit" size="sm" type="submit" variant="outline">
                      搜索
                    </Button>
                  </form>
                  <Button
                    busy={usageLoading}
                    onClick={() => void loadDrawerUsers()}
                    size="sm"
                    type="button"
                    variant="outline"
                  >
                    <RefreshCw aria-hidden size={14} />刷新明细
                  </Button>
                </div>
              </div>

              {usageError ? <Alert color="danger" description={usageError} title="使用明细操作未成功" /> : null}

              {usageLoading && !usagePage ? (
                <div className="source-loading" role="status"><span className="spinner" />正在汇总用户授权与活跃明细…</div>
              ) : !usagePage || usagePage.items.length === 0 ? (
                <div className="empty-panel">当前筛选条件下暂无匹配的已授权或活跃用户。</div>
              ) : (
                <div className="table-wrap admin-usage-users-table" role="region" aria-label="服务使用明细列表" tabIndex={0}>
                  <table className="ops-table">
                    <thead>
                      <tr>
                        <th scope="col">用户 / 分组</th>
                        <th scope="col">授权状态</th>
                        <th scope="col">活跃天数 / 频次</th>
                        <th scope="col">活跃时长</th>
                        <th scope="col">最近使用</th>
                        <th scope="col">操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {usagePage.items.map((user) => {
                        const sourceBadge = presentEntitlementSource(user.entitlementSource);
                        const clientDur = formatUsageDurationCompact(user.clientActiveSeconds);
                        const hostDur = formatUsageDurationCompact(user.hostOnlineSeconds);
                        const durationParts: string[] = [];
                        if (clientDur) durationParts.push(`客户端 ${clientDur}`);
                        if (hostDur) durationParts.push(`宿主 ${hostDur}`);
                        const rowBusy = usageAccessBusyActorId === user.actorId;
                        return (
                          <tr key={user.actorId}>
                            <td>
                              <div className="admin-usage-user-cell">
                                <strong>{user.displayName || user.email || `#${user.actorId}`}</strong>
                                <small>{user.email ? `${user.email} · #${user.actorId}` : `#${user.actorId}`}</small>
                                <div className="admin-service-meta-row">
                                  <Badge color={segmentTone(user.segment as "external_commercial" | "internal_staff" | "other")}>
                                    {segmentLabel(user.segment as "external_commercial" | "internal_staff" | "other")}
                                  </Badge>
                                  {user.role === "admin" ? <span className="admin-inline-tag">role: admin</span> : null}
                                </div>
                              </div>
                            </td>
                            <td>
                              <Badge color={sourceBadge.color}>{sourceBadge.label}</Badge>
                            </td>
                            <td>
                              {user.authEvents > 0 || user.activeDays > 0 ? (
                                <div className="admin-usage-stack">
                                  <strong>{`${formatCount(user.authEvents)} 次（${formatCount(Math.max(user.activeDays, 1))} 天）`}</strong>
                                  <small>{`登录 ${formatCount(user.oidcLogins)} · 续期 ${formatCount(user.oidcRefreshes)} · 令牌 ${formatCount(user.grantIssues)}`}</small>
                                </div>
                              ) : (
                                <span className="admin-muted-cell">0 次</span>
                              )}
                            </td>
                            <td>
                              {durationParts.length > 0 ? (
                                <span>{durationParts.join(" · ")}</span>
                              ) : (
                                <span className="admin-muted-cell">—</span>
                              )}
                            </td>
                            <td>
                              {user.lastUsedAt ? (
                                <span>{formatDate(user.lastUsedAt, true)}</span>
                              ) : (
                                <span className="admin-muted-cell">无记录</span>
                              )}
                            </td>
                            <td>
                              {user.entitled ? (
                                <Button
                                  busy={rowBusy}
                                  color="danger"
                                  disabled={Boolean(usageAccessBusyActorId)}
                                  onClick={() => void handleToggleUsageUserAccess(user, false)}
                                  size="sm"
                                  variant="outline"
                                >
                                  撤销授权
                                </Button>
                              ) : (
                                <Button
                                  busy={rowBusy}
                                  color="primary"
                                  disabled={Boolean(usageAccessBusyActorId)}
                                  onClick={() => void handleToggleUsageUserAccess(user, true)}
                                  size="sm"
                                  variant="outline"
                                >
                                  授予权限
                                </Button>
                              )}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          </aside>
        </>
      ) : null}

      <Modal
        className="modal admin-service-modal"
        description="配置应用的基本信息、默认开放范围及外部 AI 工具自助接入白名单，保存后立即生效，无需重启。"
        footer={
          <>
            <Button disabled={busy} onClick={() => setServiceModalOpen(false)} type="button" variant="outline">取消</Button>
            <Button busy={busy} color="primary" form="admin-service-form" type="submit">保存并即时生效</Button>
          </>
        }
        onClose={() => { if (!busy) setServiceModalOpen(false); }}
        open={serviceModalOpen}
        title={serviceForm.editingExisting ? `编辑接入应用 · ${serviceForm.serviceId}` : "接入新应用"}
      >
        <form className="runtime-admit-modal" id="admin-service-form" onSubmit={(e) => void submitServiceForm(e)}>
          <fieldset disabled={busy}>
            <div className="admin-service-form-grid">
              <Field
                disabled={serviceForm.editingExisting}
                label="服务标识 (service_id)"
                maxLength={64}
                onChange={(e) => updateServiceField("serviceId", e.currentTarget.value)}
                placeholder="例如：mailx_mcp"
                required
                value={serviceForm.serviceId}
              />
              <Field
                label="显示名称"
                maxLength={120}
                onChange={(e) => updateServiceField("displayName", e.currentTarget.value)}
                placeholder="例如：MailX 邮件与远程 MCP"
                required
                value={serviceForm.displayName}
              />
            </div>
            <Field
              label="服务说明"
              maxLength={500}
              onChange={(e) => updateServiceField("description", e.currentTarget.value)}
              optional
              placeholder="展示在用户权限抽屉与能力列表的简短说明"
              value={serviceForm.description}
            />
            <div className="admin-service-form-grid">
              <Field
                label="默认服务入口 (default_origin)"
                maxLength={253}
                onChange={(e) => updateServiceField("defaultOrigin", e.currentTarget.value)}
                optional
                placeholder="https://mail.example.com"
                value={serviceForm.defaultOrigin}
              />
              <Field
                label="令牌受众标识 (audience)"
                maxLength={128}
                onChange={(e) => updateServiceField("audience", e.currentTarget.value)}
                placeholder="例如：mailx-mcp"
                required
                value={serviceForm.audience}
              />
            </div>
            <div className="admin-service-form-grid">
              <Select
                label="默认准入模式"
                onChange={(val) => updateServiceField("admissionMode", val)}
                options={[
                  { value: "allowlist_only", label: "严格白名单（仅显式授权开放）" },
                  { value: "commercial_customer_default_with_overrides", label: "商业客户默认开放（支持按人覆写）" },
                  { value: "commercial_and_internal_default_with_overrides", label: "OPL Cloud 客户与内部用户默认开放（支持按人覆写）" },
                  { value: "active_gateway_default_with_overrides", label: "活跃账号默认开放（支持按人覆写）" }
                ]}
                value={serviceForm.admissionMode}
              />
              <Field
                label="应用主页链接 (homepage_url)"
                maxLength={512}
                onChange={(e) => updateServiceField("homepageUrl", e.currentTarget.value)}
                optional
                placeholder="https://mail.example.com"
                value={serviceForm.homepageUrl}
              />
            </div>
            {!serviceForm.editingExisting && serviceForm.admissionMode === "allowlist_only" ? (
              <div className="admin-self-grant-callout">
                <Checkbox
                  checked={serviceForm.grantCallerAccess}
                  description="在创建白名单应用时原子写入当前管理员显式授权（role: admin），避免新建后无法立即登录联调。"
                  label="同时授权当前管理员用于开发测试"
                  onChange={(checked) => updateServiceField("grantCallerAccess", checked)}
                />
              </div>
            ) : null}
            <div className="admin-service-form-grid">
              <Select
                label="图标键 (icon_key)"
                onChange={(val) => updateServiceField("iconKey", val)}
                options={[
                  { value: "globe", label: "Globe（通用 Web / MCP）" },
                  { value: "mail", label: "Mail（邮件与通讯）" },
                  { value: "network", label: "Network（网络与算力）" },
                  { value: "cpu", label: "CPU（模型与网关）" },
                  { value: "monitor", label: "Monitor（远程桌面）" },
                  { value: "radio", label: "Radio（中继加速）" }
                ]}
                value={serviceForm.iconKey}
              />
              <Field
                label="排序权重 (sort_order)"
                onChange={(e) => updateServiceField("sortOrder", e.currentTarget.value)}
                type="number"
                value={serviceForm.sortOrder}
              />
            </div>

            <div className="admin-switch-group">
              {serviceBeingEdited?.enabled ? (
                <div className="admin-switch-group__row">
                  <div className="admin-switch-group__copy">
                    <strong>服务用量遥测密钥</strong>
                    <small>{serviceBeingEdited.hasTelemetryToken ? "已签发" : "未签发"}</small>
                  </div>
                  <Button onClick={() => void handleRotateTelemetryToken(serviceBeingEdited)} size="sm" type="button" variant="outline">
                    {telemetryActionLabel}
                  </Button>
                </div>
              ) : null}
              <div className="admin-switch-group__row">
                <div className="admin-switch-group__copy">
                  <strong>启用此服务目录项</strong>
                  <small>关闭后立即阻断该服务的新令牌签发与权限下发</small>
                </div>
                <Switch
                  ariaLabel="启用此服务目录项"
                  checked={serviceForm.enabled}
                  onChange={(next) => updateServiceField("enabled", next)}
                />
              </div>
              <div className="admin-switch-group__row">
                <div className="admin-switch-group__copy">
                  <strong>在客户控制台展示入口</strong>
                  <small>向具备权限的用户展示快捷跳转卡片与说明</small>
                </div>
                <Switch
                  ariaLabel="在客户控制台展示入口"
                  checked={serviceForm.showInConsole}
                  onChange={(next) => updateServiceField("showInConsole", next)}
                />
              </div>
              <div className="admin-switch-group__row">
                <div className="admin-switch-group__copy">
                  <strong>启用受控 RFC 7591 动态客户端注册 (allow_dcr)</strong>
                  <small>仅允许白名单回调域名自助注册公开 PKCE S256 客户端</small>
                </div>
                <Switch
                  ariaLabel="启用受控 RFC 7591 动态客户端注册"
                  checked={serviceForm.allowDcr}
                  onChange={(next) => updateServiceField("allowDcr", next)}
                />
              </div>
            </div>

            {serviceForm.allowDcr ? (
              <Field
                description="每行或空格分隔一个精确域名（禁止通配符 *），例如 claude.ai、chatgpt.com、oauth-redirect.googleusercontent.com、127.0.0.1"
                label="DCR 允许回调域名白名单 (dcr_allowed_redirect_hosts)"
                multiline
                onChange={(e) => updateServiceField("dcrHostsText", e.currentTarget.value)}
                placeholder={"oauth-redirect.googleusercontent.com\nclaude.ai\nchatgpt.com\n127.0.0.1"}
                rows={4}
                value={serviceForm.dcrHostsText}
              />
            ) : null}

            <details className="admin-form-details">
              <summary>高级配额与审计原因</summary>
              <div className="admin-form-details__body">
                <Field
                  label="默认配额 JSON (default_limits)"
                  multiline
                  onChange={(e) => updateServiceField("defaultLimitsJson", e.currentTarget.value)}
                  rows={3}
                  value={serviceForm.defaultLimitsJson}
                />
                <Field
                  label="变更原因"
                  maxLength={200}
                  onChange={(e) => updateServiceField("reason", e.currentTarget.value)}
                  required
                  value={serviceForm.reason}
                />
              </div>
            </details>
            {serviceFormError ? <Alert color="danger" description={serviceFormError} title="表单校验未通过" /> : null}
          </fieldset>
        </form>
      </Modal>

      <Modal
        className="modal admin-service-modal"
        description="用于为网页应用或外部 AI 工具配置单点登录（OAuth 2.1 / OIDC）回调地址与密钥；绑定应用后将自动继承其账号开放策略。"
        footer={
          <>
            <Button disabled={busy} onClick={() => setClientModalOpen(false)} type="button" variant="outline">取消</Button>
            <Button busy={busy} color="primary" form="admin-oidc-client-form" type="submit">保存客户端</Button>
          </>
        }
        onClose={() => { if (!busy) setClientModalOpen(false); }}
        open={clientModalOpen}
        title={clientForm.editingExisting ? `编辑登录客户端 · ${clientForm.clientId}` : "新增登录客户端（SSO / MCP）"}
      >
        <form className="runtime-admit-modal" id="admin-oidc-client-form" onSubmit={(e) => void submitClientForm(e)}>
          <fieldset disabled={busy}>
            <div className="admin-service-form-grid">
              <Field
                disabled={clientForm.editingExisting}
                label="Client ID（留空自动生成）"
                maxLength={128}
                onChange={(e) => updateClientField("clientId", e.currentTarget.value)}
                optional={!clientForm.editingExisting}
                placeholder="例如：mailx-web 或留空分配"
                value={clientForm.clientId}
              />
              <Field
                label="客户端显示名称"
                maxLength={120}
                onChange={(e) => updateClientField("displayName", e.currentTarget.value)}
                placeholder="例如：MailX Web SSO"
                required
                value={clientForm.displayName}
              />
            </div>
            <Select
              label="关联配套服务（受该服务准入权限约束）"
              onChange={(val) => updateClientField("serviceId", val)}
              options={[
                { value: "", label: "不绑定特定配套服务（仅验证活跃账号）" },
                ...services.map((svc) => ({
                  value: svc.serviceId,
                  label: `${formatDynamicServiceLabel(svc.serviceId, svc.displayName)} (${svc.serviceId})`
                }))
              ]}
              value={clientForm.serviceId}
            />
            <Field
              description="每行填写一个完整精确的 HTTPS 回调 URL（或本地 CLI http://127.0.0.1 / http://localhost），不支持通配符。"
              label="回调地址列表 (redirect_uris)"
              multiline
              onChange={(e) => updateClientField("redirectUrisText", e.currentTarget.value)}
              placeholder="https://mail.example.com/api/v1/auth/oidc/callback"
              required
              rows={3}
              value={clientForm.redirectUrisText}
            />
            <Field
              label="允许 Scopes（空格分隔）"
              onChange={(e) => updateClientField("scopesText", e.currentTarget.value)}
              required
              value={clientForm.scopesText}
            />
            <div className="admin-switch-group">
              <div className="admin-switch-group__row">
                <div className="admin-switch-group__copy">
                  <strong>公开客户端（无 client_secret，强制 PKCE S256）</strong>
                  <small>适用于桌面 CLI、移动端或浏览器直连 MCP 客户端</small>
                </div>
                <Switch
                  ariaLabel="公开客户端模式"
                  checked={clientForm.publicClient}
                  onChange={(next) => updateClientField("publicClient", next)}
                />
              </div>
              <div className="admin-switch-group__row">
                <div className="admin-switch-group__copy">
                  <strong>客户端启用状态</strong>
                  <small>停用后将拒绝该 Client ID 的授权码与刷新令牌请求</small>
                </div>
                <Switch
                  ariaLabel="客户端启用状态"
                  checked={clientForm.enabled}
                  onChange={(next) => updateClientField("enabled", next)}
                />
              </div>
            </div>
            {!clientForm.publicClient ? (
              <Field
                autoComplete="new-password"
                description={clientForm.editingExisting ? "留空则保留现有密钥摘要不变；如需自动生成新密钥可使用列表中的「轮换密钥」。" : "留空将由 CloudIdentity 自动生成高熵密钥并在保存后一次性展示。"}
                label="自定义 Client Secret"
                maxLength={256}
                onChange={(e) => updateClientField("customSecret", e.currentTarget.value)}
                optional
                placeholder="留空自动生成随机高熵密钥"
                type="password"
                value={clientForm.customSecret}
              />
            ) : null}
            <Field
              label="变更原因"
              maxLength={200}
              onChange={(e) => updateClientField("reason", e.currentTarget.value)}
              required
              value={clientForm.reason}
            />
            {clientFormError ? <Alert color="danger" description={clientFormError} title="表单校验未通过" /> : null}
          </fieldset>
        </form>
      </Modal>

      <Modal
        className="modal admin-service-modal"
        description={issuedSecretModal?.displayName ? `${telemetrySecret ? "服务" : "客户端"}：${issuedSecretModal.displayName}` : undefined}
        footer={
          issuedSecretModal ? (
            <>
              <Button onClick={() => setIssuedSecretModal(null)} type="button" variant="outline">我已妥善保存</Button>
              <Button
                color="primary"
                onClick={() => void copySecret(issuedSecretModal.secret, `${secretValueLabel}已复制到剪贴板`)}
                type="button"
              >
                <Copy aria-hidden size={15} />复制 {secretValueLabel}
              </Button>
            </>
          ) : undefined
        }
        onClose={() => setIssuedSecretModal(null)}
        open={Boolean(issuedSecretModal)}
        title={telemetrySecret ? "一次性展示遥测密钥" : "一次性展示客户端密钥 (Client Secret)"}
      >
        {issuedSecretModal ? (
          <div className="runtime-admit-modal">
            <Alert
              color="warning"
              description="服务端仅保存该密钥的 SHA-256 单向摘要，关闭此弹窗后无法再次查看明文，请立即复制并妥善保存。"
              title={`请立即保存 ${secretValueLabel}`}
            />
            <div className="admin-issued-secret-card">
              <div className="admin-issued-secret-card__row">
                <div className="admin-issued-secret-card__head">
                  <span>{secretIdLabel}</span>
                  <Button
                    aria-label={`复制 ${secretIdLabel}`}
                    onClick={() => void copySecret(issuedSecretModal.id, `${secretIdLabel}已复制到剪贴板`)}
                    size="sm"
                    type="button"
                    variant="ghost"
                  >
                    <Copy aria-hidden size={13} />复制
                  </Button>
                </div>
                <code className="admin-issued-secret-card__value">{issuedSecretModal.id}</code>
              </div>
              <div className="admin-issued-secret-card__row">
                <div className="admin-issued-secret-card__head">
                  <span>{secretValueLabel}（仅展示一次）</span>
                  <Button
                    aria-label={`复制 ${secretValueLabel}明文`}
                    onClick={() => void copySecret(issuedSecretModal.secret, `${secretValueLabel}已复制到剪贴板`)}
                    size="sm"
                    type="button"
                    variant="ghost"
                  >
                    <Copy aria-hidden size={13} />复制
                  </Button>
                </div>
                <code className="admin-issued-secret-card__value">{issuedSecretModal.secret}</code>
              </div>
            </div>
          </div>
        ) : null}
      </Modal>
    </section>
  );
}
