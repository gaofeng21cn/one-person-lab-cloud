import type { AuthSession, LoginRequest, OpenAPILoginContext, OpenAPILoginRequest, OpenAPISession } from "./dtos.ts";
import { getJson, postJson } from "./console-api.ts";

type CloudSession = OpenAPISession;
export function toAuthSession(value: CloudSession): AuthSession {
  if (!value.actorId || !value.csrfToken) throw new Error("session_check_failed");
  const name = value.tenantName?.trim() || undefined;
  return { user: { id: value.actorId, accountId: value.tenantId || "", email: value.displayName, ...(name ? { name } : {}), role: value.role || "", status: "active" }, isOperator: value.permissions.includes("createPublisherNamespace"), csrfToken: value.csrfToken, expiresAt: value.expiresAt };
}

export async function currentSession(): Promise<AuthSession | null> {
  const response = await fetch("/api/v2/auth/session", { signal: AbortSignal.timeout(10_000) });
  if (response.status === 401) return null;
  if (!response.ok) throw new Error("session_check_failed");
  return toAuthSession(await response.json() as CloudSession);
}

export async function login(credentials: LoginRequest, signal?: AbortSignal): Promise<AuthSession> {
  const context = await getJson<OpenAPILoginContext>("/api/v2/auth/context", { signal });
  const body: OpenAPILoginRequest = {
    username: credentials.email,
    password: credentials.password,
    ...(typeof credentials.rememberMe === "boolean" ? { rememberMe: credentials.rememberMe } : {})
  };
  return toAuthSession(await postJson<CloudSession>("/api/v2/auth/login", body, context.csrfToken, crypto.randomUUID(), 10_000, signal));
}

export function logout(csrfToken: string): Promise<unknown> {
  return postJson("/api/v2/auth/logout", {}, csrfToken, crypto.randomUUID());
}

export type LogoutConfirmation =
  | { state: "confirmed"; via: "logout" | "session_readback" }
  | { state: "unconfirmed"; reason: "session_still_active"; session: AuthSession }
  | { state: "unconfirmed"; reason: "readback_unavailable"; session: null };

export async function logoutAndConfirm(csrfToken: string): Promise<LogoutConfirmation> {
  try {
    await logout(csrfToken);
    return { state: "confirmed", via: "logout" };
  } catch {
    try {
      const session = await currentSession();
      return session
        ? { state: "unconfirmed", reason: "session_still_active", session }
        : { state: "confirmed", via: "session_readback" };
    } catch {
      return { state: "unconfirmed", reason: "readback_unavailable", session: null };
    }
  }
}
