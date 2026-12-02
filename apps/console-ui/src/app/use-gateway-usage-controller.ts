import { useCallback, useEffect, useRef, useState } from "react";

import {
  gatewayKeyReadFailure,
  getGatewayKey,
  getGatewayKeys,
  getGatewayKeyUsage,
  getGatewayKeyUsageSummary
} from "../api/console-read-api.ts";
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
  currentSession: () => AuthSession | null;
  friendlyError: (error: unknown) => string;
}

export interface GatewayUsageCapability extends GatewayUsageController {
  load: () => Promise<void>;
  reset: () => void;
}

const emptyRemote = <T,>(): RemoteState<T> => ({ value: null, loading: false, error: "" });
const USAGE_PERIODS: readonly GatewayUsagePeriod[] = ["today", "week", "month"];

type KeySelectionStatus = GatewayUsageController["selection"]["status"];

interface LoadOptions {
  allowCache?: boolean;
  preserveExisting?: boolean;
}

function keysCacheKey(page: number, search: string): string {
  return `gateway-usage:keys:${page}:${search}`;
}

function summaryCacheKey(keyId: string, period: GatewayUsagePeriod): string {
  return `gateway-usage:summary:${keyId}:${period}`;
}

function usageCacheKey(keyId: string, period: GatewayUsagePeriod, page: number): string {
  return `gateway-usage:page:${keyId}:${period}:${page}`;
}

function evictKeyUsageCaches(sessionKey: string, keyId: string, pagesUpTo: number): void {
  if (!sessionKey || !keyId) return;
  for (const p of USAGE_PERIODS) {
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

export function useGatewayUsageController({
  active,
  currentSession,
  friendlyError
}: GatewayUsageDependencies): GatewayUsageCapability {
  const [keys, setKeys] = useState<RemoteState<SourceEnvelope<GatewayKeyPageDTO>>>(emptyRemote);
  const [usage, setUsage] = useState<RemoteState<SourceEnvelope<GatewayKeyUsagePageDTO>>>(emptyRemote);
  const [summary, setSummary] = useState<RemoteState<SourceEnvelope<GatewayUsageSummaryDTO>>>(emptyRemote);
  const [selection, setSelection] = useState<GatewayUsageController["selection"]>({ key: null, status: "idle" });
  const [keySearch, setKeySearch] = useState("");
  const [period, setPeriod] = useState<GatewayUsagePeriod>("month");
  const [page, setPage] = useState(1);

  const activeRef = useRef(active);
  const keysGeneration = useRef(0);
  const selectionGeneration = useRef(0);
  const usageGeneration = useRef(0);
  const summaryGeneration = useRef(0);
  const selectedKeyRef = useRef<GatewayKeySummaryDTO | null>(null);
  const periodRef = useRef<GatewayUsagePeriod>("month");
  const keyQueryRef = useRef({ page: 1, search: "" });
  const usageTargetPageRef = useRef(1);
  const summaryValueRef = useRef(summary.value);
  const usageValueRef = useRef(usage.value);
  activeRef.current = active;
  summaryValueRef.current = summary.value;
  usageValueRef.current = usage.value;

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

  const clearSelection = useCallback((status: KeySelectionStatus = "idle") => {
    selectedKeyRef.current = null;
    setSelection({ key: null, status });
    clearResults();
  }, [clearResults]);

  const reset = useCallback(() => {
    keysGeneration.current += 1;
    selectionGeneration.current += 1;
    setKeys(emptyRemote());
    setKeySearch("");
    keyQueryRef.current = { page: 1, search: "" };
    clearSelection();
    periodRef.current = "month";
    setPeriod("month");
  }, [clearSelection]);

  useEffect(() => {
    keysGeneration.current += 1;
    selectionGeneration.current += 1;
    usageGeneration.current += 1;
    summaryGeneration.current += 1;
  }, [active]);

  useEffect(() => reset, [reset]);

  const usageRequestOwnsScope = useCallback((
    userId: string,
    csrfToken: string,
    keyId: string,
    requestedPeriod: GatewayUsagePeriod
  ) => requestOwnsScope(userId, csrfToken)
    && selectedKeyRef.current?.id === keyId
    && periodRef.current === requestedPeriod, [requestOwnsScope]);

  const loadSummary = useCallback(async (
    session: AuthSession,
    keyId: string,
    requestedPeriod: GatewayUsagePeriod,
    options: LoadOptions = {}
  ) => {
    if (!activeRef.current || !keyId) return;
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
      const result = await getGatewayKeyUsageSummary(keyId, requestedPeriod);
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
    if (!activeRef.current || !keyId) return;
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
      const result = await getGatewayKeyUsage(keyId, requestedPage, 20, requestedPeriod);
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
    const sessionKey = consoleSessionCacheKey(session);
    const selectedKey = selectedKeyRef.current;
    if (!selectedKey) {
      const userId = session.user.id;
      const csrfToken = session.csrfToken;
      const keysGenBefore = keysGeneration.current;
      let hydratedFromCache = false;
      const cachedKeys = readConsoleViewCache<SourceEnvelope<GatewayKeyPageDTO>>(sessionKey, keysCacheKey(1, ""));
      if (cachedKeys?.available && cachedKeys.data.items.length > 0) {
        const cachedFirstKey = cachedKeys.data.items[0];
        const cachedSummary = readConsoleViewCache<SourceEnvelope<GatewayUsageSummaryDTO>>(
          sessionKey,
          summaryCacheKey(cachedFirstKey.id, periodRef.current)
        );
        const cachedUsage = readConsoleViewCache<SourceEnvelope<GatewayKeyUsagePageDTO>>(
          sessionKey,
          usageCacheKey(cachedFirstKey.id, periodRef.current, 1)
        );
        if (cachedSummary) setSummary({ value: cachedSummary, loading: true, error: "" });
        if (cachedUsage) setUsage({ value: cachedUsage, loading: true, error: "" });
        if (cachedSummary || cachedUsage) {
          hydratedFromCache = true;
          selectedKeyRef.current = cachedFirstKey;
          setSelection({ key: cachedFirstKey, status: "ready" });
        }
      }
      const result = await loadKeys({ page: 1, search: "" });
      if (!result) {
        if (hydratedFromCache
          && keysGeneration.current === keysGenBefore + 1
          && requestOwnsScope(userId, csrfToken)) {
          clearSelection();
        }
        return;
      }
      if (!result.available || result.data.items.length === 0) {
        clearSelection();
        return;
      }
      const firstKey = result.data.items[0];
      const sameKey = selectedKeyRef.current?.id === firstKey.id;
      selectedKeyRef.current = firstKey;
      setSelection({ key: firstKey, status: "ready" });
      await loadScope(session, firstKey.id, periodRef.current, { preserveExisting: sameKey });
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
      setSelection({ key: selectedKey, status: "ready" });
      if (cachedSummary) setSummary({ value: cachedSummary, loading: true, error: "" });
      if (cachedUsage) setUsage({ value: cachedUsage, loading: true, error: "" });
    } else {
      clearResults();
      setSelection({ key: selectedKey, status: "confirming" });
    }
    try {
      const result = await getGatewayKey(selectedKey.id);
      if (generation !== selectionGeneration.current
        || selectedKeyRef.current?.id !== selectedKey.id
        || !requestOwnsScope(userId, csrfToken)) return;
      if (!result.available || result.data.id !== selectedKey.id) {
        evictKeyUsageCaches(sessionKey, selectedKey.id, targetPage);
        clearResults();
        setSelection({ key: selectedKey, status: "unavailable" });
        return;
      }
      selectedKeyRef.current = result.data;
      setSelection({ key: result.data, status: "ready" });
      await loadScope(session, result.data.id, periodRef.current, {
        page: targetPage,
        preserveExisting: hasWarmData
      });
    } catch (error) {
      if (generation !== selectionGeneration.current
        || selectedKeyRef.current?.id !== selectedKey.id
        || !requestOwnsScope(userId, csrfToken)) return;
      evictKeyUsageCaches(sessionKey, selectedKey.id, targetPage);
      if (apiErrorCode(error) === "gateway_key_not_found" || apiErrorCode(error) === "NOT_FOUND") {
        clearSelection("missing");
        return;
      }
      clearResults();
      setSelection({ key: selectedKey, status: gatewayKeyReadFailure(error).reasonCode === "REAUTHENTICATION_REQUIRED" ? "reauthentication_required" : "unavailable" });
    }
  }, [clearResults, clearSelection, currentSession, loadKeys, loadScope, requestOwnsScope]);

  const selectKey = useCallback(async (keyId: string) => {
    const session = currentSession();
    const selectedKey = keys.value?.available
      ? keys.value.data.items.find((key) => key.id === keyId)
      : null;
    if (!activeRef.current || !session || !selectedKey) return;
    selectionGeneration.current += 1;
    selectedKeyRef.current = selectedKey;
    setSelection({ key: selectedKey, status: "ready" });
    await loadScope(session, keyId, periodRef.current);
  }, [currentSession, keys.value, loadScope]);

  const selectPeriod = useCallback(async (nextPeriod: GatewayUsagePeriod) => {
    const session = currentSession();
    const keyId = selectedKeyRef.current?.id;
    if (!activeRef.current || !session || !keyId || nextPeriod === periodRef.current) return;
    periodRef.current = nextPeriod;
    setPeriod(nextPeriod);
    await loadScope(session, keyId, nextPeriod);
  }, [currentSession, loadScope]);

  const changePage = useCallback(async (nextPage: number) => {
    const session = currentSession();
    const keyId = selectedKeyRef.current?.id;
    if (!activeRef.current || !session || !keyId || nextPage < 1) return;
    await loadUsage(session, keyId, nextPage, periodRef.current);
  }, [currentSession, loadUsage]);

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
    const keyId = selectedKeyRef.current?.id;
    if (!activeRef.current || !session || !keyId) return;
    await loadSummary(session, keyId, periodRef.current, { allowCache: false, preserveExisting: false });
  }, [currentSession, loadSummary]);

  const retryUsage = useCallback(async () => {
    const session = currentSession();
    const keyId = selectedKeyRef.current?.id;
    if (!activeRef.current || !session || !keyId) return;
    await loadUsage(session, keyId, usageTargetPageRef.current, periodRef.current, {
      allowCache: false,
      preserveExisting: false
    });
  }, [currentSession, loadUsage]);

  return {
    keys,
    usage,
    summary,
    selection,
    keySearch,
    selectedKeyId: selection.key?.id || "",
    period,
    page,
    load,
    refresh: load,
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
