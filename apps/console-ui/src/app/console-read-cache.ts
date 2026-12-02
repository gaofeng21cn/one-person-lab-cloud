const MAX_CACHE_ENTRIES = 200;

interface CacheEntry<T = unknown> {
  value: T;
  updatedAt: number;
}

/**
 * Pure in-memory session-scoped view cache for non-secret Console reads.
 * Never persists to browser storage so auth tokens, credentials, and raw
 * secrets stay out of localStorage/sessionStorage.
 */
const consoleViewCache = new Map<string, CacheEntry>();

function composeCacheKey(sessionKey: string, entryKey: string): string {
  return `${sessionKey}\u0000${entryKey}`;
}

/** Derives a session isolation key that changes whenever user or CSRF token changes. */
export function consoleSessionCacheKey(
  session: { user: { id: string }; csrfToken: string } | null | undefined
): string {
  if (!session?.user?.id || !session.csrfToken) return "";
  return `${session.user.id}\u0000${session.csrfToken}`;
}

/** Reads a cached non-secret readback for the active session, or null on miss. */
export function readConsoleViewCache<T>(sessionKey: string, entryKey: string): T | null {
  if (!sessionKey || !entryKey) return null;
  const entry = consoleViewCache.get(composeCacheKey(sessionKey, entryKey));
  return entry ? (entry.value as T) : null;
}

/** Writes or updates a cached non-secret readback for the active session. */
export function writeConsoleViewCache<T>(sessionKey: string, entryKey: string, value: T): void {
  if (!sessionKey || !entryKey) return;
  const key = composeCacheKey(sessionKey, entryKey);
  if (consoleViewCache.has(key)) {
    consoleViewCache.delete(key);
  } else if (consoleViewCache.size >= MAX_CACHE_ENTRIES) {
    const oldest = consoleViewCache.keys().next().value;
    if (oldest !== undefined) consoleViewCache.delete(oldest);
  }
  consoleViewCache.set(key, { value, updatedAt: Date.now() });
}

/** Evicts a single cached entry when an authoritative read fails or becomes unavailable. */
export function deleteConsoleViewCache(sessionKey: string, entryKey: string): void {
  if (!sessionKey || !entryKey) return;
  consoleViewCache.delete(composeCacheKey(sessionKey, entryKey));
}

/** Clears every cached view entry across all sessions (logout, mutation, auth rejection). */
export function clearConsoleViewCache(): void {
  consoleViewCache.clear();
}
