import { useCallback, useEffect, useRef, useState } from "react";

import {
  gatewayKeyReadFailure,
  getGatewayKey,
  getGatewayKeys,
  getGatewayKeyUsage,
  getGatewayKeyUsageSummary,
  getGatewayUsage,
  getGatewayUsageSummary
} from "../api/console-read-api.ts";
import { exportPersonalGatewayUsageCsv, getPersonalGatewayUsageMonths } from "../api/features-api.ts";
import type {
  AuthSession,
  GatewayKeyPageDTO,
  GatewayKeySummaryDTO,
  GatewayKeyUsagePageDTO,
  GatewayUsagePeriod,
  GatewayUsageSummaryDTO,
  SourceEnvelope
} from "../api/dtos.ts";
import type { GatewayUsageController, RemoteState } from "./console-controller-types.ts";
import {
  consoleSessionCacheKey,
  deleteConsoleViewCache,
  readConsoleViewCache,
  writeConsoleViewCache
} from "./console-read-cache.ts";

interface GatewayUsageDependencies {
  active: boolean;
  requestedKeyId?: string;
  usageArchiveEnabled?: boolean;
  onFlash?: (text: string, tone?: "good" | "danger") => void;
  currentSession: () => AuthSession | null;
  friendlyError: (error: unknown) => string;
}

export interface GatewayUsageCapability extends GatewayUsageController {
  load: () => Promise<void>;
  reset: () => void;
}

const ALL_KEYS_SCOPE = "__all__";
const emptyRemote = <T,>(): RemoteState<T> => ({ value: null, loading: false, error: "" });
const USAGE_PERIODS: readonly GatewayUsagePeriod[] = ["today", "week", "month"];

type KeySelectionStatus = GatewayUsageController["selection"]["status"];
type KeySelectionMode = GatewayUsageController["selection"]["mode"];

interface LoadOptions {
  allowCache?: boolean;
  preserveExisting?: boolean;
}

function keysCacheKey(page: number, search: string): string {
  return `gateway-usage:keys:${page}:${search}`;
}

function scopeCacheToken(keyId: string): string {
  return keyId ? keyId : ALL_KEYS_SCOPE;
}

function summaryCacheKey(keyId: string, period: GatewayUsagePeriod): string {
  return `gateway-usage:summary:${scopeCacheToken(keyId)}:${period}`;
}

function usageCacheKey(keyId: string, period: GatewayUsagePeriod, page: number): string {
  return `gateway-usage:page:${scopeCacheToken(keyId)}:${period}:${page}`;
}

function evictKeyUsageCaches(
  sessionKey: string,
  keyId: string,
  pagesUpTo: number,
  extraPeriods: readonly GatewayUsagePeriod[] = []
): void {
  if (!sessionKey) return;
  const periods = new Set<GatewayUsagePeriod>([...USAGE_PERIODS, "all", ...extraPeriods]);
  for (const p of periods) {
    deleteConsoleViewCache(sessionKey, summaryCacheKey(keyId, p));
    for (let page = 1; page <= Math.max(1, pagesUpTo); page += 1) {
      deleteConsoleViewCache(sessionKey, usageCacheKey(keyId, p, page));
    }
  }
}

function isCacheableEnvelope<T>(source: SourceEnvelope<T> | null | undefined): source is SourceEnvelope<T> {
  return Boolean(source && (source.available || source.status === "empty"));
}

function apiErrorCode(error: unknown) {
  const payload = error && typeof error === "object" && "payload" in error
    ? (error as { payload?: unknown }).payload
    : null;
  return payload && typeof payload === "object" ? String((payload as { code?: unknown; error?: unknown }).code || (payload as { error?: unknown }).error || "") : "";
}

function placeholderSelectedKey(id: string): GatewayKeySummaryDTO {
  return {
    id,
    name: `密钥 #${id}`,
    groupId: null,
    status: "active",
    kind: "general",
    manageable: false,
    deletable: false,
    ipWhitelist: [],
    ipBlacklist: [],
    quotaUsdMicros: "0",
    quotaUsedUsdMicros: "0",
    rateLimit5hUsdMicros: "0",
    rateLimit1dUsdMicros: "0",
    rateLimit7dUsdMicros: "0",
    usage5hUsdMicros: "0",
    usage1dUsdMicros: "0",
    usage7dUsdMicros: "0",
    currentConcurrency: 0,
    lastUsedAt: null,
    lastUsedIp: null,
    expiresAt: null,
    createdAt: null,
    updatedAt: null
  };
}

function syncUsageQueryParam(keyId: string) {
  if (typeof window === "undefined") return;
  if (!window.location.pathname.endsWith("/usage")) return;
  const params = new URLSearchParams(window.location.search);
  const current = params.get("keyId")?.trim() || "";
  if (current === keyId) return;
  if (keyId) {
    params.set("keyId", keyId);
  } else {
    params.delete("keyId");
  }
  const suffix = params.toString();
  window.history.replaceState(window.history.state, "", `${window.location.pathname}${suffix ? `?${suffix}` : ""}`);
}

export function useGatewayUsageController({
  active,
  requestedKeyId = "",
  usageArchiveEnabled = false,
  onFlash,
  currentSession,
  friendlyError
}: GatewayUsageDependencies): GatewayUsageCapability {
  const [keys, setKeys] = useState<RemoteState<SourceEnvelope<GatewayKeyPageDTO>>>(emptyRemote);
  const [usage, setUsage] = useState<RemoteState<SourceEnvelope<GatewayKeyUsagePageDTO>>>(emptyRemote);
  const [summary, setSummary] = useState<RemoteState<SourceEnvelope<GatewayUsageSummaryDTO>>>(emptyRemote);
  const [selection, setSelection] = useState<GatewayUsageController["selection"]>({
    mode: "all",
    key: null,
    status: "idle"
  });
  const [keySearch, setKeySearch] = useState("");
  const [period, setPeriod] = useState<GatewayUsagePeriod>("month");
  const [page, setPage] = useState(1);
  const [archivedMonths, setArchivedMonths] = useState<string[]>([]);
  const [exporting, setExporting] = useState(false);

  const activeRef = useRef(active);
  const requestedKeyIdRef = useRef(requestedKeyId);
  const usageArchiveEnabledRef = useRef(usageArchiveEnabled);
  const onFlashRef = useRef(onFlash);
  const currentSessionRef = useRef(currentSession);
  const appliedRequestedKeyIdRef = useRef("");
  const keysGeneration = useRef(0);
  const selectionGeneration = useRef(0);
  const usageGeneration = useRef(0);
  const summaryGeneration = useRef(0);
  const monthsGeneration = useRef(0);
  const modeRef = useRef<KeySelectionMode>("all");
  const selectionStatusRef = useRef<KeySelectionStatus>("idle");
  const selectedKeyRef = useRef<GatewayKeySummaryDTO | null>(null);
  const periodRef = useRef<GatewayUsagePeriod>("month");
  const archivedMonthsRef = useRef<string[]>([]);
  const exportingRef = useRef(false);
  const keyQueryRef = useRef({ page: 1, search: "" });
  const usageTargetPageRef = useRef(1);
  const summaryValueRef = useRef(summary.value);
  const usageValueRef = useRef(usage.value);
  activeRef.current = active;
  requestedKeyIdRef.current = requestedKeyId;
  usageArchiveEnabledRef.current = usageArchiveEnabled;
  onFlashRef.current = onFlash;
  currentSessionRef.current = currentSession;
  summaryValueRef.current = summary.value;
  usageValueRef.current = usage.value;

  const updateSelection = useCallback((next: GatewayUsageController["selection"]) => {
    modeRef.current = next.mode;
    selectionStatusRef.current = next.status;
    selectedKeyRef.current = next.key;
    setSelection(next);
  }, []);

  const requestOwnsScope = useCallback((userId: string, csrfToken: string) => {
    const session = currentSession();
    return activeRef.current
      && session?.user.id === userId
      && session.csrfToken === csrfToken;
  }, [currentSession]);

  const clearResults = useCallback(() => {
    usageGeneration.current += 1;
    summaryGeneration.current += 1;
    setPage(1);
    usageTargetPageRef.current = 1;
    setUsage(emptyRemote());
    setSummary(emptyRemote());
  }, []);

  const clearSelection = useCallback((status: KeySelectionStatus = "idle", mode: KeySelectionMode = "all") => {
    updateSelection({ mode, key: null, status });
    clearResults();
  }, [clearResults, updateSelection]);

  const reset = useCallback(() => {
    keysGeneration.current += 1;
    selectionGeneration.current += 1;
    monthsGeneration.current += 1;
    appliedRequestedKeyIdRef.current = "";
    setKeys(emptyRemote());
    setKeySearch("");
    keyQueryRef.current = { page: 1, search: "" };
    clearSelection("idle", "all");
    archivedMonthsRef.current = [];
    setArchivedMonths([]);
    exportingRef.current = false;
    setExporting(false);
    periodRef.current = "month";
    setPeriod("month");
  }, [clearSelection]);

  const loadArchivedMonths = useCallback(async (session: AuthSession) => {
    if (!activeRef.current || !usageArchiveEnabledRef.current) return;
    const generation = ++monthsGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    try {
      const response = await getPersonalGatewayUsageMonths();
      if (generation !== monthsGeneration.current || !requestOwnsScope(userId, csrfToken) || !usageArchiveEnabledRef.current) {
        return;
      }
      const normalized = Array.from(
        new Set(response.archivedMonths.map((item) => item.trim()).filter(Boolean))
      ).sort((a, b) => b.localeCompare(a));
      archivedMonthsRef.current = normalized;
      setArchivedMonths(normalized);
    } catch {
      if (generation !== monthsGeneration.current || !requestOwnsScope(userId, csrfToken)) return;
      archivedMonthsRef.current = [];
      setArchivedMonths([]);
    }
  }, [requestOwnsScope]);

  const loadArchivedMonthsRef = useRef(loadArchivedMonths);
  loadArchivedMonthsRef.current = loadArchivedMonths;

  useEffect(() => {
    if (!active) return;
    if (!usageArchiveEnabled) {
      monthsGeneration.current += 1;
      archivedMonthsRef.current = [];
      setArchivedMonths([]);
      if (periodRef.current !== "today" && periodRef.current !== "week" && periodRef.current !== "month") {
        periodRef.current = "month";
        setPeriod("month");
      }
      return;
    }
    const session = currentSessionRef.current();
    if (session) {
      void loadArchivedMonthsRef.current(session);
    }
  }, [active, usageArchiveEnabled]);

  useEffect(() => {
    keysGeneration.current += 1;
    selectionGeneration.current += 1;
    usageGeneration.current += 1;
    summaryGeneration.current += 1;
    if (!active) {
      appliedRequestedKeyIdRef.current = "";
    }
  }, [active]);

  useEffect(() => reset, [reset]);

  const currentScopeKeyId = useCallback((): string | null => {
    if (modeRef.current === "all") {
      return selectionStatusRef.current === "ready" ? "" : null;
    }
    return selectedKeyRef.current?.id || null;
  }, []);

  const usageRequestOwnsScope = useCallback((
    userId: string,
    csrfToken: string,
    keyId: string,
    requestedPeriod: GatewayUsagePeriod
  ) => {
    if (!requestOwnsScope(userId, csrfToken) || periodRef.current !== requestedPeriod) return false;
    if (keyId === "") {
      return modeRef.current === "all" && selectionStatusRef.current === "ready";
    }
    return modeRef.current === "key" && selectedKeyRef.current?.id === keyId;
  }, [requestOwnsScope]);

  const loadSummary = useCallback(async (
    session: AuthSession,
    keyId: string,
    requestedPeriod: GatewayUsagePeriod,
    options: LoadOptions = {}
  ) => {
    if (!activeRef.current) return;
    const { allowCache = true, preserveExisting = false } = options;
    const sessionKey = consoleSessionCacheKey(session);
    const cacheKey = summaryCacheKey(keyId, requestedPeriod);
    const cached = allowCache
      ? readConsoleViewCache<SourceEnvelope<GatewayUsageSummaryDTO>>(sessionKey, cacheKey)
      : null;
    const generation = ++summaryGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setSummary((current) => ({
      value: preserveExisting ? (current.value ?? cached) : cached,
      loading: true,
      error: ""
    }));
    try {
      const result = keyId
        ? await getGatewayKeyUsageSummary(keyId, requestedPeriod)
        : await getGatewayUsageSummary(requestedPeriod);
      if (generation !== summaryGeneration.current
        || !usageRequestOwnsScope(userId, csrfToken, keyId, requestedPeriod)) return;
      if (isCacheableEnvelope(result)) {
        writeConsoleViewCache(sessionKey, cacheKey, result);
      } else {
        deleteConsoleViewCache(sessionKey, cacheKey);
      }
      setSummary({ value: result, loading: false, error: "" });
    } catch (error) {
      if (generation !== summaryGeneration.current
        || !usageRequestOwnsScope(userId, csrfToken, keyId, requestedPeriod)) return;
      deleteConsoleViewCache(sessionKey, cacheKey);
      setSummary({
        value: gatewayKeyReadFailure(error),
        loading: false,
        error: friendlyError(error)
      });
    }
  }, [friendlyError, usageRequestOwnsScope]);

  const loadUsage = useCallback(async (
    session: AuthSession,
    keyId: string,
    requestedPage: number,
    requestedPeriod: GatewayUsagePeriod,
    options: LoadOptions = {}
  ) => {
    if (!activeRef.current) return;
    const { allowCache = true, preserveExisting = false } = options;
    const sessionKey = consoleSessionCacheKey(session);
    const cacheKey = usageCacheKey(keyId, requestedPeriod, requestedPage);
    const cached = allowCache
      ? readConsoleViewCache<SourceEnvelope<GatewayKeyUsagePageDTO>>(sessionKey, cacheKey)
      : null;
    const generation = ++usageGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    usageTargetPageRef.current = requestedPage;
    if (cached?.available) setPage(requestedPage);
    setUsage((current) => ({
      value: preserveExisting ? (current.value ?? cached) : cached,
      loading: true,
      error: ""
    }));
    try {
      const result = keyId
        ? await getGatewayKeyUsage(keyId, requestedPage, 20, requestedPeriod)
        : await getGatewayUsage(requestedPage, 20, requestedPeriod);
      if (generation !== usageGeneration.current
        || !usageRequestOwnsScope(userId, csrfToken, keyId, requestedPeriod)) return;
      if (result.available && (result.data.page !== requestedPage || result.data.pageSize !== 20)) {
        throw new Error("gateway_usage_page_mismatch");
      }
      if (isCacheableEnvelope(result)) {
        writeConsoleViewCache(sessionKey, cacheKey, result);
      } else {
        deleteConsoleViewCache(sessionKey, cacheKey);
      }
      setUsage({ value: result, loading: false, error: "" });
      if (result.available) setPage(requestedPage);
    } catch (error) {
      if (generation !== usageGeneration.current
        || !usageRequestOwnsScope(userId, csrfToken, keyId, requestedPeriod)) return;
      deleteConsoleViewCache(sessionKey, cacheKey);
      setUsage({
        value: gatewayKeyReadFailure(error),
        loading: false,
        error: friendlyError(error)
      });
    }
  }, [friendlyError, usageRequestOwnsScope]);

  const loadScope = useCallback(async (
    session: AuthSession,
    keyId: string,
    requestedPeriod: GatewayUsagePeriod,
    options: { page?: number; preserveExisting?: boolean } = {}
  ) => {
    const targetPage = options.page && options.page >= 1 ? options.page : 1;
    setPage(targetPage);
    usageTargetPageRef.current = targetPage;
    const loadOptions: LoadOptions = {
      allowCache: true,
      preserveExisting: Boolean(options.preserveExisting)
    };
    await Promise.all([
      loadSummary(session, keyId, requestedPeriod, loadOptions),
      loadUsage(session, keyId, targetPage, requestedPeriod, loadOptions)
    ]);
  }, [loadSummary, loadUsage]);

  const loadKeys = useCallback(async (nextQuery: { page: number; search: string }) => {
    const session = currentSession();
    if (!activeRef.current || !session) return null;
    const query = { page: nextQuery.page, search: nextQuery.search.trim() };
    const sessionKey = consoleSessionCacheKey(session);
    const cacheKey = keysCacheKey(query.page, query.search);
    const cached = readConsoleViewCache<SourceEnvelope<GatewayKeyPageDTO>>(sessionKey, cacheKey);
    const generation = ++keysGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    keyQueryRef.current = query;
    setKeySearch(query.search);
    setKeys({ value: cached, loading: true, error: "" });
    try {
      const result = await getGatewayKeys({ page: query.page, pageSize: 20, search: query.search });
      if (generation !== keysGeneration.current || !requestOwnsScope(userId, csrfToken)) return null;
      if (result.available && result.data.page !== query.page) throw new Error("gateway_key_page_mismatch");
      if (isCacheableEnvelope(result)) {
        writeConsoleViewCache(sessionKey, cacheKey, result);
      } else {
        deleteConsoleViewCache(sessionKey, cacheKey);
      }
      setKeys({ value: result, loading: false, error: "" });
      return result;
    } catch (error) {
      if (generation !== keysGeneration.current || !requestOwnsScope(userId, csrfToken)) return null;
      deleteConsoleViewCache(sessionKey, cacheKey);
      setKeys({
        value: gatewayKeyReadFailure(error),
        loading: false,
        error: friendlyError(error)
      });
      return null;
    }
  }, [currentSession, friendlyError, requestOwnsScope]);

  const load = useCallback(async () => {
    const session = currentSession();
    if (!activeRef.current || !session) return;
    if (usageArchiveEnabledRef.current) {
      void loadArchivedMonths(session);
    }
    const sessionKey = consoleSessionCacheKey(session);
    const urlKeyId = (typeof window !== "undefined"
      ? new URLSearchParams(window.location.search).get("keyId")
      : requestedKeyIdRef.current)?.trim() || "";
    if (urlKeyId && appliedRequestedKeyIdRef.current !== urlKeyId) {
      appliedRequestedKeyIdRef.current = urlKeyId;
      const matchedInLoaded = keys.value?.available
        ? keys.value.data.items.find((item) => item.id === urlKeyId) ?? null
        : null;
      updateSelection({
        mode: "key",
        key: matchedInLoaded ?? placeholderSelectedKey(urlKeyId),
        status: "confirming"
      });
      void loadKeys({ page: 1, search: "" });
    }

    const selectedKey = modeRef.current === "key" ? selectedKeyRef.current : null;
    if (!selectedKey) {
      const userId = session.user.id;
      const csrfToken = session.csrfToken;
      const keysGenBefore = keysGeneration.current;
      const targetPage = Math.max(1, usageTargetPageRef.current);
      let hydratedFromCache = false;
      const cachedKeys = readConsoleViewCache<SourceEnvelope<GatewayKeyPageDTO>>(sessionKey, keysCacheKey(1, ""));
      if (cachedKeys?.available && cachedKeys.data.items.length > 0) {
        const cachedSummary = summaryValueRef.current
          ?? readConsoleViewCache<SourceEnvelope<GatewayUsageSummaryDTO>>(
            sessionKey,
            summaryCacheKey("", periodRef.current)
          );
        const cachedUsage = usageValueRef.current
          ?? readConsoleViewCache<SourceEnvelope<GatewayKeyUsagePageDTO>>(
            sessionKey,
            usageCacheKey("", periodRef.current, targetPage)
          );
        if (cachedSummary) setSummary({ value: cachedSummary, loading: true, error: "" });
        if (cachedUsage) setUsage({ value: cachedUsage, loading: true, error: "" });
        if (cachedSummary || cachedUsage) {
          hydratedFromCache = true;
          updateSelection({ mode: "all", key: null, status: "ready" });
        }
      }
      const result = await loadKeys({ page: 1, search: "" });
      if (!result) {
        if (hydratedFromCache
          && keysGeneration.current === keysGenBefore + 1
          && requestOwnsScope(userId, csrfToken)) {
          clearSelection("idle", "all");
        }
        return;
      }
      if (!result.available || result.data.items.length === 0) {
        clearSelection("idle", "all");
        return;
      }
      const wasAllReady = modeRef.current === "all" && selectionStatusRef.current === "ready";
      updateSelection({ mode: "all", key: null, status: "ready" });
      await loadScope(session, "", periodRef.current, {
        page: targetPage,
        preserveExisting: wasAllReady || hydratedFromCache
      });
      return;
    }

    const generation = ++selectionGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    const targetPage = Math.max(1, usageTargetPageRef.current);
    const cachedSummary = summaryValueRef.current
      ?? readConsoleViewCache<SourceEnvelope<GatewayUsageSummaryDTO>>(sessionKey, summaryCacheKey(selectedKey.id, periodRef.current));
    const cachedUsage = usageValueRef.current
      ?? readConsoleViewCache<SourceEnvelope<GatewayKeyUsagePageDTO>>(sessionKey, usageCacheKey(selectedKey.id, periodRef.current, targetPage));
    const hasWarmData = Boolean(isCacheableEnvelope(cachedSummary) || isCacheableEnvelope(cachedUsage));
    if (hasWarmData) {
      updateSelection({ mode: "key", key: selectedKey, status: "ready" });
      if (cachedSummary) setSummary({ value: cachedSummary, loading: true, error: "" });
      if (cachedUsage) setUsage({ value: cachedUsage, loading: true, error: "" });
    } else {
      clearResults();
      updateSelection({ mode: "key", key: selectedKey, status: "confirming" });
    }
    try {
      const result = await getGatewayKey(selectedKey.id);
      if (generation !== selectionGeneration.current
        || modeRef.current !== "key"
        || selectedKeyRef.current?.id !== selectedKey.id
        || !requestOwnsScope(userId, csrfToken)) return;
      if (!result.available || result.data.id !== selectedKey.id) {
        evictKeyUsageCaches(sessionKey, selectedKey.id, targetPage, archivedMonthsRef.current);
        clearResults();
        updateSelection({ mode: "key", key: selectedKey, status: "unavailable" });
        return;
      }
      updateSelection({ mode: "key", key: result.data, status: "ready" });
      await loadScope(session, result.data.id, periodRef.current, {
        page: targetPage,
        preserveExisting: hasWarmData
      });
    } catch (error) {
      if (generation !== selectionGeneration.current
        || modeRef.current !== "key"
        || selectedKeyRef.current?.id !== selectedKey.id
        || !requestOwnsScope(userId, csrfToken)) return;
      evictKeyUsageCaches(sessionKey, selectedKey.id, targetPage, archivedMonthsRef.current);
      if (apiErrorCode(error) === "gateway_key_not_found" || apiErrorCode(error) === "NOT_FOUND") {
        clearSelection("missing", "key");
        return;
      }
      clearResults();
      updateSelection({
        mode: "key",
        key: selectedKey,
        status: gatewayKeyReadFailure(error).reasonCode === "REAUTHENTICATION_REQUIRED" ? "reauthentication_required" : "unavailable"
      });
    }
  }, [clearResults, clearSelection, currentSession, keys.value, loadKeys, loadScope, requestOwnsScope, updateSelection]);

  const selectKey = useCallback(async (keyId: string) => {
    const session = currentSession();
    if (!activeRef.current || !session) return;
    const normalized = keyId.trim();
    if (!normalized) {
      selectionGeneration.current += 1;
      appliedRequestedKeyIdRef.current = "";
      syncUsageQueryParam("");
      if (!keys.value?.available || keys.value.data.total === 0) {
        await load();
        return;
      }
      updateSelection({ mode: "all", key: null, status: "ready" });
      await loadScope(session, "", periodRef.current);
      return;
    }
    const selectedKey = keys.value?.available
      ? keys.value.data.items.find((key) => key.id === normalized)
      : null;
    if (!selectedKey) return;
    selectionGeneration.current += 1;
    appliedRequestedKeyIdRef.current = normalized;
    syncUsageQueryParam(normalized);
    updateSelection({ mode: "key", key: selectedKey, status: "ready" });
    await loadScope(session, normalized, periodRef.current);
  }, [currentSession, keys.value, load, loadScope, updateSelection]);

  const selectPeriod = useCallback(async (nextPeriod: GatewayUsagePeriod) => {
    const session = currentSession();
    const scopeKeyId = currentScopeKeyId();
    if (!activeRef.current || !session || scopeKeyId === null || nextPeriod === periodRef.current) return;
    periodRef.current = nextPeriod;
    setPeriod(nextPeriod);
    await loadScope(session, scopeKeyId, nextPeriod);
  }, [currentScopeKeyId, currentSession, loadScope]);

  const changePage = useCallback(async (nextPage: number) => {
    const session = currentSession();
    const scopeKeyId = currentScopeKeyId();
    if (!activeRef.current || !session || scopeKeyId === null || nextPage < 1) return;
    await loadUsage(session, scopeKeyId, nextPage, periodRef.current);
  }, [currentScopeKeyId, currentSession, loadUsage]);

  const searchKeys = useCallback(async (search: string) => {
    await loadKeys({ page: 1, search });
  }, [loadKeys]);

  const changeKeyPage = useCallback(async (nextPage: number) => {
    const pages = keys.value?.available ? keys.value.data.pages : 0;
    const currentPage = keys.value?.available ? keys.value.data.page : 0;
    if (nextPage < 1 || nextPage > pages || nextPage === currentPage) return;
    await loadKeys({ page: nextPage, search: keyQueryRef.current.search });
  }, [keys.value, loadKeys]);

  const retryKeys = useCallback(async () => {
    await loadKeys(keyQueryRef.current);
  }, [loadKeys]);

  const cancelKeyQuery = useCallback(() => {
    keysGeneration.current += 1;
    setKeys((current) => ({ ...current, loading: false }));
  }, []);

  const retrySummary = useCallback(async () => {
    const session = currentSession();
    const scopeKeyId = currentScopeKeyId();
    if (!activeRef.current || !session || scopeKeyId === null) return;
    await loadSummary(session, scopeKeyId, periodRef.current, { allowCache: false, preserveExisting: false });
  }, [currentScopeKeyId, currentSession, loadSummary]);

  const retryUsage = useCallback(async () => {
    const session = currentSession();
    const scopeKeyId = currentScopeKeyId();
    if (!activeRef.current || !session || scopeKeyId === null) return;
    await loadUsage(session, scopeKeyId, usageTargetPageRef.current, periodRef.current, {
      allowCache: false,
      preserveExisting: false
    });
  }, [currentScopeKeyId, currentSession, loadUsage]);

  const exportUsage = useCallback(async () => {
    const session = currentSession();
    const scopeKeyId = currentScopeKeyId();
    if (!activeRef.current || !session || scopeKeyId === null || !usageArchiveEnabledRef.current || exportingRef.current) {
      return;
    }
    exportingRef.current = true;
    setExporting(true);
    try {
      const filename = await exportPersonalGatewayUsageCsv(periodRef.current, scopeKeyId || undefined);
      onFlashRef.current?.(`已导出脱敏账单：${filename}`);
    } catch (error) {
      onFlashRef.current?.(friendlyError(error), "danger");
    } finally {
      exportingRef.current = false;
      setExporting(false);
    }
  }, [currentScopeKeyId, currentSession, friendlyError]);

  return {
    keys,
    usage,
    summary,
    selection,
    keySearch,
    selectedKeyId: selection.mode === "key" ? (selection.key?.id || "") : "",
    period,
    page,
    usageArchiveEnabled: Boolean(usageArchiveEnabled),
    archivedMonths,
    exporting,
    load,
    refresh: load,
    exportUsage,
    selectKey,
    selectPeriod,
    changePage,
    searchKeys,
    changeKeyPage,
    retryKeys,
    cancelKeyQuery,
    retrySummary,
    retryUsage,
    reset
  };
}
