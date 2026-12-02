import {
  BookOpen,
  ChevronLeft,
  ChevronRight,
  Copy,
  Eye,
  EyeOff,
  Pencil,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
  ShieldCheck,
  Trash2
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";

import type { GatewayAccountReadController } from "../../app/console-controller-types.ts";
import {
  consoleSessionCacheKey,
  deleteConsoleViewCache,
  readConsoleViewCache,
  writeConsoleViewCache
} from "../../app/console-read-cache.ts";
import { presentGatewayKeyStatus } from "../../app/customer-experience-model.ts";
import {
  createGatewayKey,
  deleteGatewayKey,
  gatewayKeyReadFailure,
  getGatewayGroups,
  getGatewayKey,
  getGatewayKeys,
  revealGatewayKey,
  updateGatewayKey
} from "../../api/console-read-api.ts";
import type {
  CreateGatewayKeyRequest,
  GatewayGroupDTO,
  GatewayGroupPageDTO,
  GatewayKeyListQuery,
  GatewayKeyPageDTO,
  GatewayKeySecretDTO,
  GatewayKeySummaryDTO,
  SourceEnvelope,
  UpdateGatewayKeyRequest
} from "../../api/dtos.ts";
import { formatWorkspaceBudgetUsdInput as formatUsdInput } from "../../app/workspace-experience-model.ts";
import { formatDate, formatUsdMicros, isoToLocalDateTimeInput, localDateTimeInputToIso, parseUsdMicros } from "../../console-model.ts";
import { GatewayKeyReauthentication } from "./GatewayKeyReauthentication.tsx";
import { SourceState } from "../source/SourceState.tsx";
import { Alert, Badge, Button, Field, Modal, Select, Tooltip } from "../ui/index.ts";

export interface KeysPanelProps {
  refreshNonce?: number;
  csrfToken: string;
  cacheScopeKey?: string;
  endpoint: GatewayAccountReadController["endpoint"];
  refreshEndpoint: () => Promise<void>;
}

type Dialog = "" | "key" | "delete" | "use";
type KeyQuery = Required<Omit<GatewayKeyListQuery, "groupId">> & { groupId: string };

interface KeyForm {
  name: string;
  groupId: string;
  quotaUsd: string;
  ipWhitelist: string;
  ipBlacklist: string;
  expiresInDays: string;
  expiresAt: string;
  rateLimit5hUsd: string;
  rateLimit1dUsd: string;
  rateLimit7dUsd: string;
}

const secretLifetimeMs = 60_000;
const initialQuery: KeyQuery = {
  page: 1,
  pageSize: 20,
  search: "",
  status: "",
  groupId: "",
  sortBy: "createdAt",
  sortOrder: "desc"
};
const emptyForm: KeyForm = {
  name: "",
  groupId: "",
  quotaUsd: "0",
  ipWhitelist: "",
  ipBlacklist: "",
  expiresInDays: "30",
  expiresAt: "",
  rateLimit5hUsd: "0",
  rateLimit1dUsd: "0",
  rateLimit7dUsd: "0"
};

// A failure that carries a machine code beside an English sentence was never
// written for the customer: the sentence is the owner's or the BFF's own
// wording. The customer console is Chinese, so a machine answer never reaches
// the page as prose.
function failureCode(value: unknown) {
  const failure = value as { payload?: unknown } | null;
  const payload = failure && typeof failure === "object" ? failure.payload : null;
  if (!payload || typeof payload !== "object") return "";
  const body = payload as { error?: unknown; code?: unknown };
  return String(body.error || body.code || "");
}

function friendlyError(value: unknown) {
  const message = value instanceof Error ? value.message : String(value || "");
  if (/upstream_unavailable|failed to fetch|networkerror|gateway_key_unavailable/i.test(message)) {
    return "服务暂不可用，请稍后重试";
  }
  if (/gateway_key_readback_unavailable/i.test(message)) return "无法确认权威回读，请刷新后再操作";
  if (/gateway_key_reserved/i.test(message)) return "工作空间系统 API 密钥不允许修改或删除";
  if (/金额格式无效|表单信息无效/.test(message)) return message;
  if (failureCode(value)) return "请求失败，请稍后重试";
  return message && !message.includes("_") ? message : "请求失败，请稍后重试";
}

// A missing personal Key is confirmed by the owner's own not-found answer.
// Both owners answer it with HTTP 404 and a JSON error envelope: the retained
// Control Plane names the Key, and the BFF relays the owner's not-found
// answer. An answer that is not a JSON envelope at all — an unrouted path
// answers in plain text — proves nothing, so it never settles a delete.
function personalKeyAbsent(value: unknown) {
  const failure = value as { payload?: unknown; status?: number } | null;
  if (!failure || failure.status !== 404) return false;
  const payload = failure.payload;
  if (!payload || typeof payload !== "object") return false;
  const body = payload as { error?: unknown; code?: unknown };
  return String(body.error || body.code || "").length > 0;
}

function parseLines(value: string) {
  return value.split(/\r?\n/).map((item) => item.trim()).filter(Boolean);
}

function usdMicros(value: string) {
  const amount = Number(value);
  const micros = Math.round(amount * 1_000_000);
  if (!Number.isFinite(amount) || amount < 0 || !Number.isSafeInteger(micros)) throw new Error("金额格式无效");
  return micros;
}

function idempotencyKey(prefix: string) {
  return `${prefix}:${crypto.randomUUID()}`;
}

function sameStrings(left: string[], right: string[]) {
  return left.length === right.length && left.every((value, index) => value === right[index]);
}

// The two owners publish the same amount in their own spelling: the Gateway
// owner publishes an exact decimal string, and the retained Control Plane
// answer publishes a JSON number. A readback comparison compares the amount,
// never its representation, so the same quota written by either owner is the
// same quota.
function sameMicros(left: string | number | undefined, right: number | undefined) {
  const amount = parseUsdMicros(left ?? 0);
  const expected = right ?? 0;
  if (amount === null || !Number.isSafeInteger(expected)) return false;
  return amount === BigInt(expected);
}

function isProtectedWorkspaceKey(key: GatewayKeySummaryDTO) {
  return key.kind === "workspace";
}

function canManage(key: GatewayKeySummaryDTO) {
  return key.manageable && !isProtectedWorkspaceKey(key);
}

function canDelete(key: GatewayKeySummaryDTO) {
  return key.deletable && !isProtectedWorkspaceKey(key);
}

function keyMatchesCreate(key: GatewayKeySummaryDTO, input: CreateGatewayKeyRequest) {
  return key.name === input.name
    && key.groupId === input.groupId
    && sameStrings(key.ipWhitelist, input.ipWhitelist || [])
    && sameStrings(key.ipBlacklist, input.ipBlacklist || [])
    && sameMicros(key.quotaUsdMicros, input.quotaUsdMicros)
    && sameMicros(key.rateLimit5hUsdMicros, input.rateLimit5hUsdMicros || 0)
    && sameMicros(key.rateLimit1dUsdMicros, input.rateLimit1dUsdMicros || 0)
    && sameMicros(key.rateLimit7dUsdMicros, input.rateLimit7dUsdMicros || 0);
}

function keyMatchesUpdate(key: GatewayKeySummaryDTO, input: UpdateGatewayKeyRequest) {
  if (input.name !== undefined && key.name !== input.name) return false;
  if (input.groupId !== undefined && key.groupId !== input.groupId) return false;
  if (input.ipWhitelist !== undefined && !sameStrings(key.ipWhitelist, input.ipWhitelist)) return false;
  if (input.ipBlacklist !== undefined && !sameStrings(key.ipBlacklist, input.ipBlacklist)) return false;
  if (input.quotaUsdMicros !== undefined && !sameMicros(key.quotaUsdMicros, input.quotaUsdMicros)) return false;
  if (input.rateLimit5hUsdMicros !== undefined && !sameMicros(key.rateLimit5hUsdMicros, input.rateLimit5hUsdMicros)) return false;
  if (input.rateLimit1dUsdMicros !== undefined && !sameMicros(key.rateLimit1dUsdMicros, input.rateLimit1dUsdMicros)) return false;
  if (input.rateLimit7dUsdMicros !== undefined && !sameMicros(key.rateLimit7dUsdMicros, input.rateLimit7dUsdMicros)) return false;
  if (input.expiresAt !== undefined && key.expiresAt !== (input.expiresAt ? new Date(input.expiresAt).toISOString() : null)) return false;
  if (input.enabled !== undefined && key.status !== (input.enabled ? "active" : "disabled")) return false;
  if (input.resetQuota && !sameMicros(key.quotaUsedUsdMicros, 0)) return false;
  if (input.resetRateLimitUsage && (!sameMicros(key.usage5hUsdMicros, 0) || !sameMicros(key.usage1dUsdMicros, 0) || !sameMicros(key.usage7dUsdMicros, 0))) return false;
  return true;
}

function keyQuotaProgress(key: GatewayKeySummaryDTO): number | null {
  const quota = parseUsdMicros(key.quotaUsdMicros);
  const used = parseUsdMicros(key.quotaUsedUsdMicros);
  if (quota === null || used === null || quota <= 0n) return null;
  const basisPoints = used * 10_000n / quota;
  return Number(basisPoints < 0n ? 0n : basisPoints > 10_000n ? 10_000n : basisPoints) / 100;
}

function statusColor(status: GatewayKeySummaryDTO["status"]): "success" | "secondary" | "warning" | "danger" {
  if (status === "active") return "success";
  if (status === "quota_exhausted") return "warning";
  if (status === "expired") return "danger";
  return "secondary";
}

function keysQueryCacheKey(query: KeyQuery) {
  return `keys:list:${JSON.stringify([
    query.page,
    query.pageSize,
    query.search,
    query.status,
    query.groupId,
    query.sortBy,
    query.sortOrder
  ])}`;
}

const KEYS_GROUPS_CACHE_KEY = "keys:groups";

function groupMetadataLabel(group: GatewayGroupDTO) {
  const status = group.status === "active" ? "可用" : group.status === "disabled" ? "停用" : group.status;
  return `${group.platform} · ${group.rateMultiplier}x · ${status}`;
}

export function KeysPanel({ cacheScopeKey, csrfToken, endpoint: endpointState, refreshEndpoint, refreshNonce = 0 }: KeysPanelProps) {
  const scopeKey = cacheScopeKey || consoleSessionCacheKey(csrfToken ? { user: { id: "csrf" }, csrfToken } : null);
  const [source, setSource] = useState<SourceEnvelope<GatewayKeyPageDTO> | null>(() =>
    readConsoleViewCache<SourceEnvelope<GatewayKeyPageDTO>>(scopeKey, keysQueryCacheKey(initialQuery))
  );
  const [groupsSource, setGroupsSource] = useState<SourceEnvelope<GatewayGroupPageDTO> | null>(() =>
    readConsoleViewCache<SourceEnvelope<GatewayGroupPageDTO>>(scopeKey, KEYS_GROUPS_CACHE_KEY)
  );
  const [query, setQuery] = useState<KeyQuery>(initialQuery);
  const [loading, setLoading] = useState(false);
  const [referenceLoading, setReferenceLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [referenceError, setReferenceError] = useState("");
  const [notice, setNotice] = useState("");
  // The notice carries its own tone. A finished action and a half-finished
  // one are different facts: a created Key whose plaintext was not retrieved
  // is neither a completed action nor an unconfirmed one.
  const [noticeTone, setNoticeTone] = useState<"success" | "warning">("success");
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [dialog, setDialog] = useState<Dialog>("");
  const [editingKey, setEditingKey] = useState<GatewayKeySummaryDTO | null>(null);
  const [pendingDelete, setPendingDelete] = useState<GatewayKeySummaryDTO | null>(null);
  const [useKey, setUseKey] = useState<GatewayKeySummaryDTO | null>(null);
  const [revealed, setRevealed] = useState<GatewayKeySecretDTO | null>(null);
  const [form, setForm] = useState<KeyForm>(emptyForm);
  const sessionGeneration = useRef(0);
  const panelRef = useRef<HTMLElement | null>(null);
  const listGeneration = useRef(0);
  const csrfRef = useRef(csrfToken);
  const scopeKeyRef = useRef(scopeKey);
  const activeQueryKeyRef = useRef(keysQueryCacheKey(initialQuery));
  const secretTimer = useRef<number | undefined>(undefined);
  const createIntent = useRef<{ signature: string; input: CreateGatewayKeyRequest; key: string } | null>(null);
  const updateIntents = useRef(new Map<string, { signature: string; key: string }>());
  const deleteIntents = useRef(new Map<string, string>());
  csrfRef.current = csrfToken;
  scopeKeyRef.current = scopeKey;

  useEffect(() => {
    const closeMoreMenus = (target?: EventTarget | null) => {
      const root = panelRef.current;
      if (!root) return;
      for (const details of root.querySelectorAll<HTMLDetailsElement>("details.key-more-actions[open]")) {
        if (!target || !(target instanceof Node) || !details.contains(target)) {
          details.open = false;
        }
      }
    };
    const onPointerDown = (event: PointerEvent) => closeMoreMenus(event.target);
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") closeMoreMenus();
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, []);

  const groups = useMemo(() => groupsSource?.available ? groupsSource.data.items : [], [groupsSource]);
  const endpointSource = endpointState.value;
  const endpoint = endpointSource?.available ? endpointSource.data.baseUrl : "";
  const pages = source?.available ? source.data.pages : 0;

  const clearSecret = useCallback(() => {
    setRevealed(null);
    if (secretTimer.current !== undefined) window.clearTimeout(secretTimer.current);
    secretTimer.current = undefined;
  }, []);

  const armSecretTimer = useCallback(() => {
    if (secretTimer.current !== undefined) window.clearTimeout(secretTimer.current);
    secretTimer.current = window.setTimeout(clearSecret, secretLifetimeMs);
  }, [clearSecret]);

  const requestIsCurrent = useCallback((generation: number, token: string) => {
    return generation === sessionGeneration.current && token === csrfRef.current;
  }, []);

  const loadKeys = useCallback(async (nextQuery: KeyQuery) => {
    const token = csrfRef.current;
    const activeScope = scopeKeyRef.current;
    const session = sessionGeneration.current;
    const request = ++listGeneration.current;
    const entryKey = keysQueryCacheKey(nextQuery);
    const sameQuery = entryKey === activeQueryKeyRef.current;
    const cached = readConsoleViewCache<SourceEnvelope<GatewayKeyPageDTO>>(activeScope, entryKey);
    activeQueryKeyRef.current = entryKey;
    setQuery(nextQuery);
    if (cached) {
      setSource(cached);
    } else if (!sameQuery) {
      setSource(null);
    }
    setLoading(true);
    setError("");
    clearSecret();
    try {
      const result = await getGatewayKeys(nextQuery);
      if (request !== listGeneration.current || !requestIsCurrent(session, token)) return;
      if (result.available && result.data.page !== nextQuery.page) throw new Error("gateway_key_page_mismatch");
      if (result.status === "unavailable") {
        deleteConsoleViewCache(activeScope, entryKey);
      } else {
        writeConsoleViewCache(activeScope, entryKey, result);
      }
      setSource(result);
    } catch (value) {
      if (request !== listGeneration.current || !requestIsCurrent(session, token)) return;
      deleteConsoleViewCache(activeScope, entryKey);
      setSource(gatewayKeyReadFailure(value));
      setError("");
    } finally {
      if (request === listGeneration.current && requestIsCurrent(session, token)) setLoading(false);
    }
  }, [clearSecret, requestIsCurrent]);

  const loadReferenceData = useCallback(async () => {
    const token = csrfRef.current;
    const activeScope = scopeKeyRef.current;
    const session = sessionGeneration.current;
    const cachedGroups = readConsoleViewCache<SourceEnvelope<GatewayGroupPageDTO>>(activeScope, KEYS_GROUPS_CACHE_KEY);
    if (cachedGroups) setGroupsSource(cachedGroups);
    setReferenceLoading(true);
    setReferenceError("");
    const [groupResult] = await Promise.allSettled([getGatewayGroups()]);
    if (!requestIsCurrent(session, token)) return;
    if (groupResult.status === "fulfilled") {
      if (groupResult.value.status === "unavailable") {
        deleteConsoleViewCache(activeScope, KEYS_GROUPS_CACHE_KEY);
      } else {
        writeConsoleViewCache(activeScope, KEYS_GROUPS_CACHE_KEY, groupResult.value);
      }
      setGroupsSource(groupResult.value);
    } else {
      deleteConsoleViewCache(activeScope, KEYS_GROUPS_CACHE_KEY);
      setGroupsSource(gatewayKeyReadFailure(groupResult.reason));
      setReferenceError("部分 API 配置暂不可用，可刷新后重试");
    }
    setReferenceLoading(false);
  }, [requestIsCurrent]);

  const lastRefresh = useRef(refreshNonce);
  useEffect(() => {
    if (lastRefresh.current === refreshNonce) return;
    lastRefresh.current = refreshNonce;
    if (csrfToken) {
      void loadReferenceData();
      void loadKeys(query);
    }
  }, [csrfToken, loadKeys, loadReferenceData, query, refreshNonce]);

  const refreshAll = useCallback(async () => {
    await Promise.all([loadReferenceData(), loadKeys(query), refreshEndpoint()]);
  }, [loadKeys, loadReferenceData, query, refreshEndpoint]);

  useEffect(() => {
    sessionGeneration.current += 1;
    listGeneration.current += 1;
    const initialKey = keysQueryCacheKey(initialQuery);
    activeQueryKeyRef.current = initialKey;
    setSource(readConsoleViewCache<SourceEnvelope<GatewayKeyPageDTO>>(scopeKey, initialKey));
    setGroupsSource(readConsoleViewCache<SourceEnvelope<GatewayGroupPageDTO>>(scopeKey, KEYS_GROUPS_CACHE_KEY));
    setQuery(initialQuery);
    setLoading(false);
    setReferenceLoading(false);
    setBusy(false);
    setError("");
    setReferenceError("");
    setNotice("");
    setNoticeTone("success");
    setFiltersOpen(false);
    setDialog("");
    setEditingKey(null);
    setPendingDelete(null);
    setUseKey(null);
    createIntent.current = null;
    updateIntents.current.clear();
    deleteIntents.current.clear();
    clearSecret();
    if (csrfToken) {
      void loadReferenceData();
      void loadKeys(initialQuery);
    }
    return () => {
      sessionGeneration.current += 1;
      listGeneration.current += 1;
      clearSecret();
    };
  }, [clearSecret, csrfToken, loadKeys, loadReferenceData, scopeKey]);

  const copyText = async (value: string, success: string) => {
    if (!value) return;
    try {
      await navigator.clipboard.writeText(value);
      setNoticeTone("success");
      setNotice(success);
    } catch {
      setError("复制失败，请手动选择内容");
    }
  };

  const updateForm = (field: keyof KeyForm, value: string) => setForm((current) => ({ ...current, [field]: value }));

  const openCreate = () => {
    setEditingKey(null);
    setForm({ ...emptyForm, groupId: groups[0]?.id || "" });
    setDialog("key");
  };

  const openEdit = (key: GatewayKeySummaryDTO) => {
    if (!canManage(key)) return;
    setEditingKey(key);
    setForm({
      name: key.name,
      groupId: key.groupId || "",
      quotaUsd: formatUsdInput(String(key.quotaUsdMicros)),
      ipWhitelist: key.ipWhitelist.join("\n"),
      ipBlacklist: key.ipBlacklist.join("\n"),
      expiresInDays: "30",
      expiresAt: isoToLocalDateTimeInput(key.expiresAt),
      rateLimit5hUsd: formatUsdInput(String(key.rateLimit5hUsdMicros)),
      rateLimit1dUsd: formatUsdInput(String(key.rateLimit1dUsdMicros)),
      rateLimit7dUsd: formatUsdInput(String(key.rateLimit7dUsdMicros))
    });
    setDialog("key");
  };

  const closeDialog = () => {
    if (busy) return;
    setDialog("");
    setEditingKey(null);
    setPendingDelete(null);
    setUseKey(null);
  };

  const createRequest = (): CreateGatewayKeyRequest => ({
    name: form.name.trim(),
    groupId: form.groupId,
    ipWhitelist: parseLines(form.ipWhitelist),
    ipBlacklist: parseLines(form.ipBlacklist),
    quotaUsdMicros: usdMicros(form.quotaUsd),
    expiresInDays: Number(form.expiresInDays) > 0 ? Number(form.expiresInDays) : undefined,
    rateLimit5hUsdMicros: usdMicros(form.rateLimit5hUsd),
    rateLimit1dUsdMicros: usdMicros(form.rateLimit1dUsd),
    rateLimit7dUsdMicros: usdMicros(form.rateLimit7dUsd)
  });

  const updateRequest = (): UpdateGatewayKeyRequest => ({
    name: form.name.trim(),
    groupId: form.groupId,
    ipWhitelist: parseLines(form.ipWhitelist),
    ipBlacklist: parseLines(form.ipBlacklist),
    quotaUsdMicros: usdMicros(form.quotaUsd),
    expiresAt: localDateTimeInputToIso(form.expiresAt),
    rateLimit5hUsdMicros: usdMicros(form.rateLimit5hUsd),
    rateLimit1dUsdMicros: usdMicros(form.rateLimit1dUsd),
    rateLimit7dUsdMicros: usdMicros(form.rateLimit7dUsd)
  });

  const reveal = async (key: GatewayKeySummaryDTO) => {
    const token = csrfRef.current;
    const session = sessionGeneration.current;
    if (!token || busy) return null;
    if (revealed?.id === key.id) {
      clearSecret();
      return null;
    }
    setBusy(true);
    setError("");
    clearSecret();
    try {
      const result = await revealGatewayKey(key.id, token);
      if (!requestIsCurrent(session, token)) return null;
      if (!result.available || result.data.id !== key.id || !result.data.value) throw new Error("gateway_key_unavailable");
      setRevealed(result.data);
      armSecretTimer();
      // A retry that finally returns the plaintext closes the half-finished
      // create the customer was told about. The notice must not keep saying
      // the plaintext was not retrieved once it was.
      if (noticeTone === "warning") {
        setNoticeTone("success");
        setNotice("已取回完整 API 密钥，请立即复制；完整密钥将在 60 秒后隐藏");
      }
      return result.data;
    } catch (value) {
      if (requestIsCurrent(session, token)) setError(friendlyError(value));
      return null;
    } finally {
      if (requestIsCurrent(session, token)) setBusy(false);
    }
  };

  const mutateKey = async (key: GatewayKeySummaryDTO, input: UpdateGatewayKeyRequest, message: string) => {
    const token = csrfRef.current;
    const session = sessionGeneration.current;
    if (!token || !canManage(key)) return false;
    const signature = JSON.stringify(input);
    let intent = updateIntents.current.get(key.id);
    if (!intent || intent.signature !== signature) {
      intent = { signature, key: idempotencyKey("key-update") };
      updateIntents.current.set(key.id, intent);
    }
    const updated = await updateGatewayKey(key.id, input, token, intent.key);
    if (!requestIsCurrent(session, token)) return false;
    if (!updated.available || updated.data.id !== key.id || !keyMatchesUpdate(updated.data, input)) throw new Error("gateway_key_unavailable");
    const readback = await getGatewayKey(key.id);
    if (!requestIsCurrent(session, token)) return false;
    if (!readback.available || readback.data.id !== key.id || !keyMatchesUpdate(readback.data, input)) throw new Error("gateway_key_readback_unavailable");
    updateIntents.current.delete(key.id);
    setNoticeTone("success");
    setNotice(message);
    setDialog("");
    await loadKeys(query);
    return true;
  };

  const runKeyMutation = async (key: GatewayKeySummaryDTO, input: UpdateGatewayKeyRequest, message: string) => {
    if (busy || !canManage(key)) return;
    setBusy(true);
    setError("");
    try {
      await mutateKey(key, input, message);
    } catch (value) {
      setError(friendlyError(value));
    } finally {
      setBusy(false);
    }
  };

  const submitKey = async (event: FormEvent) => {
    event.preventDefault();
    const token = csrfRef.current;
    const session = sessionGeneration.current;
    if (busy || !token || !form.name.trim() || !form.groupId) return;
    setBusy(true);
    setError("");
    try {
      if (editingKey) {
        await mutateKey(editingKey, updateRequest(), "API 密钥已更新");
        return;
      }
      const input = createRequest();
      if (!input.name || !input.groupId || !input.expiresInDays) throw new Error("表单信息无效");
      const signature = JSON.stringify(input);
      if (!createIntent.current || createIntent.current.signature !== signature) {
        createIntent.current = { signature, input, key: idempotencyKey("key-create") };
      }
      const created = await createGatewayKey(createIntent.current.input, token, createIntent.current.key);
      if (!requestIsCurrent(session, token)) return;
      if (!created.available) throw new Error("gateway_key_unavailable");
      const readback = await getGatewayKey(created.data.id);
      if (!requestIsCurrent(session, token)) return;
      if (!readback.available || readback.data.id !== created.data.id || !keyMatchesCreate(readback.data, input)) {
        throw new Error("gateway_key_readback_unavailable");
      }
      createIntent.current = null;
      setDialog("");
      await loadKeys({ ...query, page: 1 });
      if (!requestIsCurrent(session, token)) return;
      // The reveal is a second answer, not part of the create answer. The
      // Key above is already confirmed by the owner's readback, so a failed
      // reveal never means "nothing happened": only the plaintext is missing,
      // and the plaintext is the one fact the customer cannot infer from the
      // key list. The two facts are reported separately, so a failed reveal
      // never collapses into the generic "not confirmed" error.
      const secret = await revealGatewayKey(created.data.id, token).catch(() => null);
      if (!requestIsCurrent(session, token)) return;
      if (!secret || !secret.available || secret.data.id !== created.data.id || !secret.data.value) {
        setNoticeTone("warning");
        setNotice(`API 密钥「${created.data.name}」已创建，但完整密钥未取回。已创建的事实已经权威回读确认；请在列表中点击「显示 API 密钥」重新取回，若仍无法取回，请删除该密钥后重新创建。`);
        return;
      }
      setRevealed(secret.data);
      armSecretTimer();
      setNoticeTone("success");
      setNotice("API 密钥已创建，请立即复制；完整密钥将在 60 秒后隐藏");
    } catch (value) {
      if (requestIsCurrent(session, token)) setError(friendlyError(value));
    } finally {
      if (requestIsCurrent(session, token)) setBusy(false);
    }
  };

  const removeKey = async () => {
    const key = pendingDelete;
    const token = csrfRef.current;
    const session = sessionGeneration.current;
    if (!key || busy || !token || !canDelete(key)) return;
    setBusy(true);
    setError("");
    const intent = deleteIntents.current.get(key.id) || idempotencyKey("key-delete");
    deleteIntents.current.set(key.id, intent);
    try {
      let commandError: unknown = null;
      try {
        const result = await deleteGatewayKey(key.id, token, intent);
        if (!requestIsCurrent(session, token)) return;
        if (!result.available || result.data.status !== "deleted") commandError = new Error("gateway_key_delete_unavailable");
      } catch (value) {
        commandError = value;
      }

      let confirmedMissing = false;
      try {
        const readback = await getGatewayKey(key.id);
        if (!requestIsCurrent(session, token)) return;
        if (!readback.available) throw new Error("gateway_key_readback_unavailable");
      } catch (value) {
        if (!requestIsCurrent(session, token)) return;
        confirmedMissing = personalKeyAbsent(value);
        if (!confirmedMissing && !commandError) commandError = value;
      }
      if (!confirmedMissing) throw commandError || new Error("gateway_key_readback_unavailable");
      deleteIntents.current.delete(key.id);
      if (revealed?.id === key.id) clearSecret();
      setNoticeTone("success");
      setNotice("API 密钥已删除");
      setDialog("");
      setPendingDelete(null);
      await loadKeys(query);
    } catch (value) {
      if (requestIsCurrent(session, token)) setError(friendlyError(value));
    } finally {
      if (requestIsCurrent(session, token)) setBusy(false);
    }
  };

  const openUse = async (key: GatewayKeySummaryDTO) => {
    setUseKey(key);
    const secret = revealed?.id === key.id ? revealed : await reveal(key);
    if (secret?.id === key.id) setDialog("use");
  };

  const submitSearch = (event: FormEvent) => {
    event.preventDefault();
    void loadKeys({ ...query, page: 1 });
  };

  const changeFilter = <K extends keyof KeyQuery>(field: K, value: KeyQuery[K]) => {
    const next = { ...query, [field]: value, page: 1 };
    setQuery(next);
    if (field !== "search") void loadKeys(next);
  };

  const changePage = (page: number) => {
    if (page < 1 || page > pages || page === query.page) return;
    void loadKeys({ ...query, page });
  };

  const useGroup = groups.find((group) => group.id === useKey?.groupId) || null;
  const useConfiguration = useKey && revealed?.id === useKey.id && endpoint
    ? JSON.stringify({ baseURL: endpoint, apiKey: revealed.value }, null, 2)
    : "";

  const renderFilters = () => (
    <form className="keys-filters" onSubmit={submitSearch}>
      <Field label="搜索 API 密钥" maxLength={100} onChange={(event) => changeFilter("search", event.currentTarget.value)} placeholder="名称" value={query.search} />
      <Select label="状态筛选" onChange={(value) => changeFilter("status", value as KeyQuery["status"])} options={[{ value: "", label: "全部状态" }, { value: "active", label: "启用" }, { value: "disabled", label: "停用" }, { value: "quota_exhausted", label: "额度用尽" }, { value: "expired", label: "已过期" }]} value={query.status} />
      <Select label="排序" onChange={(value) => changeFilter("sortBy", value as KeyQuery["sortBy"])} options={[{ value: "createdAt", label: "创建时间" }, { value: "name", label: "名称" }, { value: "expiresAt", label: "过期时间" }, { value: "status", label: "状态" }, { value: "lastUsedAt", label: "最近使用" }]} value={query.sortBy} />
      <Select label="顺序" onChange={(value) => changeFilter("sortOrder", value as KeyQuery["sortOrder"])} options={[{ value: "desc", label: "降序" }, { value: "asc", label: "升序" }]} value={query.sortOrder} />
      <Select label="每页" onChange={(value) => changeFilter("pageSize", Number(value))} options={[10, 20, 50, 100].map((size) => ({ value: String(size), label: String(size) }))} value={String(query.pageSize)} />
      <details className="key-filter-technical-details"><summary>技术筛选</summary><Select label="服务分组" onChange={(value) => changeFilter("groupId", value)} options={[{ value: "", label: "全部服务分组" }, { value: "0", label: "未分组" }, ...groups.map((group) => ({ value: group.id, label: group.name, description: groupMetadataLabel(group) }))]} value={query.groupId} /></details>
      <Button className="keys-filter-submit" type="submit" variant="outline"><Search aria-hidden="true" size={16} />查询</Button>
    </form>
  );

  const renderKeyActions = (key: GatewayKeySummaryDTO, className = "keys-row-actions") => {
    const manageable = canManage(key);
    return (
      <div className={className}>
        <div className="keys-row-actions__primary" aria-label="常用操作">
          <Tooltip compact content={revealed?.id === key.id ? "隐藏 API 密钥" : "显示 API 密钥"}>
            <Button aria-label={revealed?.id === key.id ? "隐藏 API 密钥" : "显示 API 密钥"} disabled={busy} onClick={() => void reveal(key)} size="sm" uniform variant="ghost">
              {revealed?.id === key.id ? <EyeOff aria-hidden="true" size={16} /> : <Eye aria-hidden="true" size={16} />}
            </Button>
          </Tooltip>
          <Tooltip compact content="使用说明">
            <Button aria-label="使用说明" disabled={busy} onClick={() => void openUse(key)} size="sm" uniform variant="ghost"><BookOpen aria-hidden="true" size={16} /></Button>
          </Tooltip>
        </div>
        <details className="key-more-actions">
          <summary>更多操作</summary>
          <div className="key-more-actions__body">
            <div className="key-more-actions__group">
              <span>管理</span>
              <div className="key-more-actions__buttons">
                <Tooltip compact content={manageable ? "编辑" : "系统 API 密钥不可编辑"}>
                  <Button aria-label="编辑" disabled={busy || !manageable} onClick={(event) => { event.currentTarget.closest("details")?.removeAttribute("open"); openEdit(key); }} size="sm" variant="ghost"><Pencil aria-hidden="true" size={14} /><span>编辑</span></Button>
                </Tooltip>
                <Tooltip compact content={manageable ? (key.status === "active" ? "停用" : "启用") : "系统 API 密钥不可启停"}>
                  <Button aria-label={key.status === "active" ? "停用" : "启用"} disabled={busy || !manageable} onClick={(event) => { event.currentTarget.closest("details")?.removeAttribute("open"); void runKeyMutation(key, { enabled: key.status !== "active" }, key.status === "active" ? "API 密钥已停用" : "API 密钥已启用"); }} size="sm" variant="ghost"><Power aria-hidden="true" size={14} /><span>{key.status === "active" ? "停用" : "启用"}</span></Button>
                </Tooltip>
              </div>
            </div>
            <div className="key-more-actions__group">
              <span>维护</span>
              <div className="key-more-actions__buttons">
                <Tooltip compact content={manageable ? "重置配额用量" : "系统 API 密钥不可重置"}>
                  <Button aria-label="重置配额用量" disabled={busy || !manageable} onClick={(event) => { event.currentTarget.closest("details")?.removeAttribute("open"); void runKeyMutation(key, { resetQuota: true }, "配额用量已重置"); }} size="sm" variant="ghost"><RotateCcw aria-hidden="true" size={14} /><span>重置配额用量</span></Button>
                </Tooltip>
                <Tooltip compact content={manageable ? "重置消费限额用量" : "系统 API 密钥不可重置"}>
                  <Button aria-label="重置消费限额用量" disabled={busy || !manageable} onClick={(event) => { event.currentTarget.closest("details")?.removeAttribute("open"); void runKeyMutation(key, { resetRateLimitUsage: true }, "消费限额用量已重置"); }} size="sm" variant="ghost"><ShieldCheck aria-hidden="true" size={14} /><span>重置消费限额用量</span></Button>
                </Tooltip>
              </div>
            </div>
            <div className="key-more-actions__group key-more-actions__group--danger">
              <span>危险操作</span>
              <div className="key-more-actions__buttons">
                <Tooltip compact content={canDelete(key) ? "删除" : "系统 API 密钥不可删除"}>
                  <Button aria-label="删除" color="danger" disabled={busy || !canDelete(key)} onClick={(event) => { event.currentTarget.closest("details")?.removeAttribute("open"); setPendingDelete(key); setDialog("delete"); }} size="sm" variant="ghost"><Trash2 aria-hidden="true" size={14} /><span>删除</span></Button>
                </Tooltip>
              </div>
            </div>
          </div>
        </details>
      </div>
    );
  };

  const renderKeyTechnicalDetails = (key: GatewayKeySummaryDTO) => {
    const group = groups.find((item) => item.id === key.groupId);
    const manageable = canManage(key);
    return <details className="key-technical-details">
      <summary>技术详情</summary>
      <div className="key-technical-details__body">
        <dl className="data-list">
          <div><dt>密钥编号</dt><dd><code>{key.id}</code></dd></div>
          <div><dt>类型</dt><dd><code>{key.kind}</code></dd></div>
          <div><dt>状态</dt><dd><code>{key.status}</code></dd></div>
          <div><dt>分组编号</dt><dd><code>{key.groupId || "-"}</code></dd></div>
          <div><dt>所属分组</dt><dd>{group?.name || "未分组"}</dd></div>
          <div><dt>模型平台</dt><dd><code>{group?.platform || "-"}</code></dd></div>
          <div><dt>计费倍率</dt><dd><code>{group ? String(group.rateMultiplier) : "-"}</code></dd></div>
          <div><dt>当前并发</dt><dd><code>{key.currentConcurrency}</code></dd></div>
          <div><dt>5 小时限额 / 已用</dt><dd>{formatUsdMicros(key.rateLimit5hUsdMicros)} / {formatUsdMicros(key.usage5hUsdMicros)}</dd></div>
          <div><dt>1 天限额 / 已用</dt><dd>{formatUsdMicros(key.rateLimit1dUsdMicros)} / {formatUsdMicros(key.usage1dUsdMicros)}</dd></div>
          <div><dt>7 天限额 / 已用</dt><dd>{formatUsdMicros(key.rateLimit7dUsdMicros)} / {formatUsdMicros(key.usage7dUsdMicros)}</dd></div>
          <div><dt>最近使用 IP</dt><dd><code>{key.lastUsedIp || "-"}</code></dd></div>
          <div><dt>创建时间</dt><dd>{key.createdAt ? formatDate(key.createdAt, true) : "-"}</dd></div>
        </dl>
        {manageable ? <Select label="更改服务分组" disabled={busy || !groups.length} onChange={(groupId) => groupId !== key.groupId && void runKeyMutation(key, { groupId }, "服务分组已更新")} options={groups.map((item) => ({ value: item.id, label: item.name }))} value={key.groupId || ""} /> : null}
      </div>
    </details>;
  };

  const keyForm = (
    <form className="key-form" id="keys-form-submit" onSubmit={submitKey}>
      <div className="key-form-grid">
        <Field autoFocus label="名称" maxLength={100} onChange={(event) => updateForm("name", event.currentTarget.value)} required value={form.name} />
        <Select
          label="服务分组"
          onChange={(value) => updateForm("groupId", value)}
          options={groups.map((group) => ({ value: group.id, label: group.name, description: groupMetadataLabel(group) }))}
          placeholder="请选择服务分组"
          value={form.groupId}
        />
        <Field label="配额（USD，0 为不限）" min="0" onChange={(event) => updateForm("quotaUsd", event.currentTarget.value)} required step="0.000001" type="number" value={form.quotaUsd} />
        {editingKey ? (
          <Field label="过期时间" onChange={(event) => updateForm("expiresAt", event.currentTarget.value)} type="datetime-local" value={form.expiresAt} />
        ) : (
          <Field label="有效天数" max="3650" min="1" onChange={(event) => updateForm("expiresInDays", event.currentTarget.value)} required step="1" type="number" value={form.expiresInDays} />
        )}
      </div>
      <details className="key-advanced-settings key-form-technical-details">
        <summary>高级限制</summary>
        <div className="key-advanced-settings__body">
          <div className="key-form-grid key-form-grid--three">
            <Field label="5 小时消费限额（USD）" min="0" onChange={(event) => updateForm("rateLimit5hUsd", event.currentTarget.value)} step="0.000001" type="number" value={form.rateLimit5hUsd} />
            <Field label="1 天消费限额（USD）" min="0" onChange={(event) => updateForm("rateLimit1dUsd", event.currentTarget.value)} step="0.000001" type="number" value={form.rateLimit1dUsd} />
            <Field label="7 天消费限额（USD）" min="0" onChange={(event) => updateForm("rateLimit7dUsd", event.currentTarget.value)} step="0.000001" type="number" value={form.rateLimit7dUsd} />
          </div>
          <div className="key-form-grid">
            <Field label="IP 白名单" multiline onChange={(event) => updateForm("ipWhitelist", event.currentTarget.value)} placeholder="每行一个 IP 或 CIDR" rows={3} value={form.ipWhitelist} />
            <Field label="IP 黑名单" multiline onChange={(event) => updateForm("ipBlacklist", event.currentTarget.value)} placeholder="每行一个 IP 或 CIDR" rows={3} value={form.ipBlacklist} />
          </div>
        </div>
      </details>
    </form>
  );

  return (
    <section className="keys-panel panel" data-slide="C-API-03 C-API-04 C-API-05" ref={panelRef}>
      <header className="keys-panel__header panel-title">
        <h2>API 密钥</h2>
        <div className="keys-endpoint">
          <span>API 地址</span>
          {endpoint ? <code title={endpoint}>{endpoint}</code> : <span>暂不可用</span>}
          <Tooltip compact content="复制 API 地址">
            <Button aria-label="复制 API 地址" disabled={!endpoint} onClick={() => void copyText(endpoint, "API 地址已复制")} size="sm" uniform variant="ghost">
              <Copy aria-hidden="true" size={16} />
            </Button>
          </Tooltip>
        </div>
        <div className="keys-panel__header-actions">
          <Tooltip compact content="刷新 API 密钥">
            <Button aria-label="刷新 API 密钥" className={loading || referenceLoading ? "topbar-refresh-btn is-refreshing" : "topbar-refresh-btn"} disabled={loading || referenceLoading} onClick={() => void refreshAll()} size="sm" uniform variant="outline">
              <RefreshCw aria-hidden="true" size={16} />
            </Button>
          </Tooltip>
          <Button color="primary" disabled={!groups.length || !csrfToken} onClick={openCreate} size="sm">
            <Plus aria-hidden="true" size={16} />创建 API 密钥
          </Button>
        </div>
      </header>

      {[source, groupsSource].some((value) => value?.available === false && value.reasonCode === "REAUTHENTICATION_REQUIRED") ? <GatewayKeyReauthentication /> : null}
      {referenceError ? <Alert actions={<Button onClick={() => void loadReferenceData()} size="sm" variant="ghost">重试</Button>} color="warning" description={referenceError} title="参考配置部分不可用" /> : null}
      {groupsSource?.status === "unavailable" ? <Alert color="warning" description="暂时无法读取服务分组，已暂停创建和调整，可刷新后重试。" title="服务配置暂不可用" /> : null}
      {endpointSource?.status === "unavailable" ? <Alert color="warning" description="暂时无法读取 API 地址，请稍后重试。" title="API 地址暂不可用" /> : null}
      {source?.status === "unavailable" || groupsSource?.status === "unavailable" || endpointSource?.status === "unavailable" ? <details className="keys-source-technical-details"><summary>技术详情</summary><dl className="data-list"><div><dt>keys source reason</dt><dd><code>{source?.status === "unavailable" ? source.reasonCode : "-"}</code></dd></div><div><dt>groups source reason</dt><dd><code>{groupsSource?.status === "unavailable" ? groupsSource.reasonCode : "-"}</code></dd></div><div><dt>endpoint source reason</dt><dd><code>{endpointSource?.status === "unavailable" ? endpointSource.reasonCode : "-"}</code></dd></div></dl></details> : null}
      {notice ? <Alert actions={<Button aria-label="关闭提示" onClick={() => setNotice("")} size="sm" variant="ghost">知道了</Button>} color={noticeTone === "warning" ? "warning" : "success"} description={notice} title={noticeTone === "warning" ? "密钥已创建，明文未取回" : "操作完成"} /> : null}
      {error ? <Alert actions={<Button onClick={() => void refreshAll()} size="sm" variant="ghost">刷新确认</Button>} color="danger" description={error} title="操作未确认" /> : null}

      <section className={`keys-filter-disclosure${filtersOpen ? " is-open" : ""}`} aria-label="筛选与排序">
        <button
          aria-controls="gateway-key-filters"
          aria-expanded={filtersOpen}
          className="keys-filter-disclosure__toggle"
          onClick={() => setFiltersOpen((open) => !open)}
          type="button"
        >
          <span>筛选与排序</span>
          <span aria-hidden="true">{filtersOpen ? "收起" : "展开"}</span>
        </button>
        <div className="keys-filter-disclosure__content" id="gateway-key-filters">
          {renderFilters()}
        </div>
      </section>

      {revealed ? (
        <div className="keys-secret" role="status">
          <div>
            <span>{revealed.name} · 完整 API 密钥</span>
            <code>{revealed.value}</code>
            <small>仅保存在当前页面内存，60 秒后自动隐藏。</small>
          </div>
          <div className="keys-secret__actions">
            <Button onClick={() => void copyText(revealed.value, "API 密钥已复制")} size="sm" variant="outline"><Copy aria-hidden="true" size={16} />复制</Button>
            <Button aria-label="隐藏 API 密钥" onClick={clearSecret} size="sm" uniform variant="ghost"><EyeOff aria-hidden="true" size={16} /></Button>
          </div>
        </div>
      ) : null}

      <div className="keys-results">
        <SourceState
          empty={source?.status === "empty"}
          emptyDescription="创建 API 密钥后即可调用服务。"
          error={error && !source ? error : ""}
          errorDescription="暂时无法读取 API 密钥，请稍后重试。"
          loading={loading}
          onRetry={() => void refreshAll()}
          source={source}
          unavailableDescription="暂时无法读取 API 密钥，请稍后重试。"
          unavailableTitle="API 密钥暂不可用"
        >
          {(data) => (
            <>
            <div className="table-wrap keys-table-wrap">
              <table className="keys-table">
                <thead><tr><th>名称</th><th>状态</th><th>总额度 / 已用</th><th>有效期</th><th>最近使用</th><th>操作</th></tr></thead>
                <tbody>
                  {data.items.map((key) => {
                    const quotaProgress = keyQuotaProgress(key);
                    return (
                      <tr key={key.id}>
                        <td><strong>{key.name}</strong>{renderKeyTechnicalDetails(key)}</td>
                        <td><Badge color={statusColor(key.status)}>{presentGatewayKeyStatus(key.status).label}</Badge></td>
                        <td><strong>{parseUsdMicros(key.quotaUsdMicros) === 0n ? "不限" : formatUsdMicros(key.quotaUsdMicros)}</strong><small>已用 {formatUsdMicros(key.quotaUsedUsdMicros)}</small>{quotaProgress !== null ? <progress aria-label={`${key.name} 配额使用进度`} max="100" value={quotaProgress} /> : null}</td>
                        <td>{key.expiresAt ? formatDate(key.expiresAt, true) : "永不过期"}</td>
                        <td>{key.lastUsedAt ? formatDate(key.lastUsedAt, true) : "尚未使用"}</td>
                        <td>{renderKeyActions(key)}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            <div aria-label="API 密钥列表" className="mobile-key-list">
              {data.items.map((key) => {
                const quotaProgress = keyQuotaProgress(key);
                return (
                  <article className="mobile-key-card" key={key.id}>
                    <header className="mobile-key-card__header">
                      <div className="mobile-key-card__identity">
                        <strong>{key.name}</strong>
                      </div>
                      <div className="mobile-key-card__status">
                        <Badge color={statusColor(key.status)}>{presentGatewayKeyStatus(key.status).label}</Badge>
                      </div>
                    </header>
                    <dl className="mobile-key-card__facts">
                      <div>
                        <dt>总额度 / 已用</dt>
                        <dd><strong>{parseUsdMicros(key.quotaUsdMicros) === 0n ? "不限" : formatUsdMicros(key.quotaUsdMicros)}</strong><small>已用 {formatUsdMicros(key.quotaUsedUsdMicros)}</small>{quotaProgress !== null ? <progress aria-label={`${key.name} 配额使用进度`} max="100" value={quotaProgress} /> : null}</dd>
                      </div>
                      <div>
                        <dt>过期时间</dt>
                        <dd><strong>{key.expiresAt ? formatDate(key.expiresAt, true) : "永不过期"}</strong></dd>
                      </div>
                      <div>
                        <dt>最近使用</dt>
                        <dd><strong>{key.lastUsedAt ? formatDate(key.lastUsedAt, true) : "尚未使用"}</strong></dd>
                      </div>
                    </dl>
                    {renderKeyTechnicalDetails(key)}
                    {revealed?.id === key.id ? (
                      <div className="mobile-key-secret">
                        <code>{revealed.value}</code>
                        <Button aria-label="复制 API 密钥" onClick={() => void copyText(revealed.value, "API 密钥已复制")} size="sm" uniform variant="outline"><Copy aria-hidden="true" size={16} /></Button>
                      </div>
                    ) : null}
                    <footer className="mobile-key-card__footer">{renderKeyActions(key, "keys-row-actions mobile-key-actions")}</footer>
                  </article>
                );
              })}
            </div>
            <footer className="keys-pagination">
              <span>共 {data.total} 条</span>
              <Button aria-label="上一页" disabled={query.page <= 1 || loading} onClick={() => changePage(query.page - 1)} size="sm" uniform variant="outline"><ChevronLeft aria-hidden="true" size={16} /></Button>
              <strong>{query.page} / {data.pages || 1}</strong>
              <Button aria-label="下一页" disabled={query.page >= data.pages || loading} onClick={() => changePage(query.page + 1)} size="sm" uniform variant="outline"><ChevronRight aria-hidden="true" size={16} /></Button>
            </footer>
            </>
          )}
        </SourceState>
      </div>

      <Modal
        className="keys-modal"
        footer={dialog === "key" ? <><Button disabled={busy} onClick={closeDialog} variant="outline">取消</Button><Button busy={busy} color="primary" disabled={!form.name.trim() || !form.groupId} form="keys-form-submit" type="submit"><Save aria-hidden="true" size={16} />{editingKey ? "保存" : "创建"}</Button></> : undefined}
        onClose={closeDialog}
        open={dialog === "key"}
        title={editingKey ? "编辑 API 密钥" : "创建 API 密钥"}
      >
        {keyForm}
      </Modal>

      <Modal
        className="keys-modal keys-modal--confirm"
        footer={<><Button disabled={busy} onClick={closeDialog} variant="outline">取消</Button><Button busy={busy} color="danger" onClick={() => void removeKey()}><Trash2 aria-hidden="true" size={16} />删除</Button></>}
        onClose={closeDialog}
        open={dialog === "delete"}
        title="删除 API 密钥"
      >
        <Alert color="danger" description={<>确认删除 <strong>{pendingDelete?.name}</strong>？该操作不可恢复。</>} title="删除后无法恢复" />
      </Modal>

      <Modal
        className="keys-modal keys-modal--use"
        footer={<Button onClick={closeDialog} variant="outline">关闭</Button>}
        onClose={closeDialog}
        open={dialog === "use"}
        title="API 密钥使用说明"
      >
        <dl className="keys-use-facts">
          <div><dt>API 地址</dt><dd><code>{endpoint || "暂不可用"}</code></dd></div>
          <div><dt>当前 API 密钥</dt><dd><code>{revealed && useKey && revealed.id === useKey.id ? revealed.value : "已隐藏"}</code></dd></div>
        </dl>
        <div className="keys-code-block">
          <pre><code>{useConfiguration}</code></pre>
          <Button aria-label="复制配置" disabled={!useConfiguration} onClick={() => void copyText(useConfiguration, "配置已复制")} size="sm" uniform variant="ghost"><Copy aria-hidden="true" size={16} /></Button>
        </div>
        <details className="key-use-technical-details"><summary>技术详情</summary><dl className="data-list"><div><dt>group</dt><dd><code>{useGroup?.id || "-"}</code></dd></div><div><dt>platform</dt><dd><code>{useGroup?.platform || "-"}</code></dd></div></dl></details>
      </Modal>
    </section>
  );
}

export default KeysPanel;
