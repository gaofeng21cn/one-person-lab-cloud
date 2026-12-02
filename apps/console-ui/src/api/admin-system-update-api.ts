import { getJson, postJson } from "./console-api.ts";
import type { components } from "./openapi.generated.ts";

export type AdminSystemUpdateStatus = components["schemas"]["AdminSystemUpdateStatus"];
export type AdminSystemRelease = components["schemas"]["AdminSystemRelease"];
export type AdminSystemOperation = components["schemas"]["AdminSystemOperation"];
export type AdminSystemUpdateResult = components["schemas"]["AdminSystemUpdateResult"];
export type AdminSystemRestartResult = components["schemas"]["AdminSystemRestartResult"];

export function fetchAdminSystemUpdateStatus(
  force = false,
  signal?: AbortSignal
): Promise<AdminSystemUpdateStatus> {
  const path = force
    ? "/api/v2/admin/system/update-status?force=true"
    : "/api/v2/admin/system/update-status";
  return getJson<AdminSystemUpdateStatus>(path, { signal });
}

export function triggerAdminSystemUpdate(
  csrfToken: string,
  targetVersion?: string
): Promise<AdminSystemUpdateResult> {
  const body = targetVersion ? { targetVersion } : {};
  return postJson<AdminSystemUpdateResult>(
    "/api/v2/admin/system/update",
    body,
    csrfToken,
    crypto.randomUUID(),
    120_000
  );
}

export function triggerAdminSystemRollback(
  csrfToken: string,
  version?: string
): Promise<AdminSystemUpdateResult> {
  const body = version ? { version } : {};
  return postJson<AdminSystemUpdateResult>(
    "/api/v2/admin/system/rollback",
    body,
    csrfToken,
    crypto.randomUUID(),
    120_000
  );
}

export function triggerAdminSystemRestart(
  csrfToken: string
): Promise<AdminSystemRestartResult> {
  return postJson<AdminSystemRestartResult>(
    "/api/v2/admin/system/restart",
    {},
    csrfToken,
    crypto.randomUUID(),
    15_000
  );
}
