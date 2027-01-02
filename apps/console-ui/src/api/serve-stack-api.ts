import { postJson } from "./console-api.ts";
import type { ServiceStackProfile, ServeStackFieldError } from "../app/serve-stack-wizard-model.ts";

export interface ValidateServeStackResponse {
  ok: true;
  source: "oma_serve_manifest" | "raw_profile";
  profile: ServiceStackProfile;
  serviceStackProfileDigest: string;
}

export interface ValidateServeStackErrorPayload {
  ok: false;
  errors?: ServeStackFieldError[];
  error?: string;
  safeMessage?: string;
}

export interface OwnerAdminSSOResponse {
  ok: true;
  ticket: string;
  targetPath: string;
  redirectUrl: string;
  expiresAt: string;
  ttlSeconds: number;
  singleUse: true;
}

export function validateServeStackProfile(
  workspaceId: string,
  payload: unknown,
  csrfToken = "",
  signal?: AbortSignal
): Promise<ValidateServeStackResponse> {
  return postJson<ValidateServeStackResponse>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/serve-stack/validate`,
    payload,
    csrfToken,
    "",
    10_000,
    signal
  );
}

export function requestOwnerAdminSSOTicket(
  workspaceId: string,
  options: { targetPath?: string; accessUrl?: string; ttlSeconds?: number },
  csrfToken = "",
  signal?: AbortSignal
): Promise<OwnerAdminSSOResponse> {
  return postJson<OwnerAdminSSOResponse>(
    `/api/v2/workspaces/${encodeURIComponent(workspaceId)}/serve-stack/owner-admin-sso`,
    options,
    csrfToken,
    "",
    10_000,
    signal
  );
}
