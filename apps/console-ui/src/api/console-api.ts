import { clearConsoleViewCache } from "../app/console-read-cache.ts";

export type JsonObject = Record<string, unknown>;

export type ApiError = Error & { payload?: unknown; status?: number };

// The Console addresses one surface: the Console BFF's /api/v2/ paths. The
// guard refuses anything else, including the retired /api/ surface, and
// refuses a path that escapes it.
export function consoleApiPath(path: string): string {
  const base = "https://opl-cloud.invalid";
  const resolved = new URL(path, base);
  if (!path.startsWith("/api/v2/") || resolved.origin !== base || !resolved.pathname.startsWith("/api/v2/")) {
    throw new Error("console_api_path_required");
  }
  return path;
}

function asObject(value: unknown): JsonObject {
  return value && typeof value === "object" ? value as JsonObject : {};
}

export function customerSafeMessage(payload: unknown = {}, fallback = "request_failed") {
  const object = asObject(payload);
  const raw = String(object.safeMessage || object.message || object.error || fallback);
  if (/workspace_url_failed|workspace_runtime_not_ready|workspace_url_not_ready/i.test(raw)) {
    return "工作空间正在启动，请稍后刷新查看。";
  }
  return raw;
}

async function responsePayload(response: Response, signal?: AbortSignal): Promise<unknown> {
  try {
    return await response.json();
  } catch {
    signal?.throwIfAborted();
    return null;
  }
}

function throwApiError(payload: unknown, status: number): never {
  if (status === 401 || status === 403) {
    clearConsoleReadPrefetches();
    clearConsoleViewCache();
  }
  const error: ApiError = new Error(customerSafeMessage(payload));
  error.payload = payload;
  error.status = status;
  throw error;
}

async function writeJson<T>(method: "POST" | "PUT" | "PATCH" | "DELETE", path: string, body: unknown, csrfToken: string, idempotencyKey: string, timeoutMs: number, signal?: AbortSignal): Promise<T> {
  clearConsoleReadPrefetches();
  clearConsoleViewCache();
  const headers: Record<string, string> = { "content-type": "application/json" };
  if (csrfToken) headers["X-CSRF-Token"] = csrfToken;
  if (idempotencyKey) headers["Idempotency-Key"] = idempotencyKey;
  const timeout = AbortSignal.timeout(timeoutMs);
  const requestSignal = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const response = await fetch(consoleApiPath(path), {
    method,
    headers,
    body: JSON.stringify(body),
    signal: requestSignal
  });
  const payload = await responsePayload(response);
  if (!response.ok || asObject(payload).ok === false) throwApiError(payload, response.status);
  return payload as T;
}

export function postJson<T>(path: string, body: unknown = {}, csrfToken = "", idempotencyKey = "", timeoutMs = 10_000, signal?: AbortSignal): Promise<T> {
  return writeJson<T>("POST", path, body, csrfToken, idempotencyKey, timeoutMs, signal);
}

export function patchJson<T>(path: string, body: unknown, csrfToken = "", idempotencyKey = ""): Promise<T> {
  return writeJson<T>("PATCH", path, body, csrfToken, idempotencyKey, 10_000);
}

export function putJson<T>(path: string, body: unknown, csrfToken = "", idempotencyKey = "", signal?: AbortSignal): Promise<T> {
  return writeJson<T>("PUT", path, body, csrfToken, idempotencyKey, 10_000, signal);
}

export function deleteJson<T>(path: string, csrfToken = "", idempotencyKey = "", body: unknown = {}): Promise<T> {
  return writeJson<T>("DELETE", path, body, csrfToken, idempotencyKey, 10_000);
}

export const consoleReadPrefetchTTL = 30_000;
const prefetchedReads = new Map<string, { expiresAt: number; result: Promise<unknown>; signal: AbortSignal }>();

export function clearConsoleReadPrefetches() {
  prefetchedReads.clear();
}

export async function prefetchConsoleRead(path: string, signal: AbortSignal) {
  const current = prefetchedReads.get(path);
  if (current && current.expiresAt > Date.now()) return;
  const result = fetchJson(path, signal, "low");
  const entry = { expiresAt: Date.now() + consoleReadPrefetchTTL, result, signal };
  prefetchedReads.set(path, entry);
  try {
    await result;
  } catch {
    if (prefetchedReads.get(path) === entry) prefetchedReads.delete(path);
  }
}

export async function getJson<T>(path: string, { signal }: { signal?: AbortSignal } = {}): Promise<T> {
  const prefetched = prefetchedReads.get(path);
  prefetchedReads.delete(path);
  if (!signal && prefetched && prefetched.expiresAt > Date.now()) {
    try {
      return await prefetched.result as T;
    } catch (error) {
      if (prefetched.signal.aborted) throw error;
      // An unsuccessful speculative read does not replace the foreground read.
    }
  }
  return fetchJson<T>(path, signal);
}

async function fetchJson<T>(path: string, signal?: AbortSignal, priority?: RequestPriority): Promise<T> {
  // The operator directory scans every page for its segment totals before enriching the selected accounts.
  const accountDirectory = path.split("?", 1)[0] === "/api/v2/operator/accounts";
  const timeout = AbortSignal.timeout(accountDirectory ? 20_000 : 10_000);
  const requestSignal = signal ? AbortSignal.any([signal, timeout]) : timeout;
  const response = await fetch(consoleApiPath(path), { signal: requestSignal, priority });
  const payload = await responsePayload(response, requestSignal);
  if (!response.ok || asObject(payload).ok === false) throwApiError(payload, response.status);
  return payload as T;
}
