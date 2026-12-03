import { useCallback, useEffect, useRef, useState } from "react";

import { getAdminTenants, reenableAdminTenant, suspendAdminTenant } from "../api/console-read-api.ts";
import type {
  AdminTenantPageDTO,
  AuthSession,
  SourceEnvelope,
  TenantLifecycleOperationDTO
} from "../api/dtos.ts";
import { authorizationFailureState } from "./authorization-error.ts";
import { requestPrompt } from "./confirm-dialog-store.ts";
import type { RemoteState, TenantLifecycleController } from "./console-controller-types.ts";
import {
  resolveTenantLifecycleIntent,
  tenantLifecycleAction,
  tenantLifecycleCommandConfirmed,
  tenantLifecycleReasonValid,
  type TenantLifecycleAction,
  type TenantLifecycleIntent
} from "./tenant-lifecycle-controller-model.ts";

interface TenantLifecycleDependencies {
  active: boolean;
  currentSession: () => AuthSession | null;
  flash: (text: string, tone?: "good" | "danger") => void;
  friendlyError: (error: unknown) => string;
  mutationError: (error: unknown) => string;
  unavailableSource: <T>(source: string) => SourceEnvelope<T>;
}

export interface TenantLifecycleCapability extends TenantLifecycleController {
  load: () => Promise<void>;
  reset: () => void;
}

const emptyRemote = <T,>(): RemoteState<T> => ({ value: null, loading: false, error: "" });

// The administrator's tenant lifecycle controller.
//
// The Tenant owner owns the Tenant's status, so the Console reads that status
// and offers only the command the owner accepts for it. After a command the
// list is read again from the owner: the Console keeps no status of its own.
export function useTenantLifecycleController({
  active,
  currentSession,
  flash,
  friendlyError,
  mutationError,
  unavailableSource
}: TenantLifecycleDependencies): TenantLifecycleCapability {
  const [tenants, setTenants] = useState<RemoteState<SourceEnvelope<AdminTenantPageDTO>>>(emptyRemote);
  const [busy, setBusy] = useState(false);
  const [busyTenantIds, setBusyTenantIds] = useState<string[]>([]);

  const activeRef = useRef(active);
  const scopeGeneration = useRef(0);
  const listGeneration = useRef(0);
  const commandGeneration = useRef(0);
  const intent = useRef<TenantLifecycleIntent | null>(null);
  activeRef.current = active;

  const requestOwnsScope = useCallback((generation: number, userId: string, csrfToken: string) => {
    const session = currentSession();
    return generation === scopeGeneration.current
      && activeRef.current
      && session?.user.id === userId
      && session.csrfToken === csrfToken;
  }, [currentSession]);

  const reset = useCallback(() => {
    scopeGeneration.current += 1;
    listGeneration.current += 1;
    commandGeneration.current += 1;
    intent.current = null;
    setTenants(emptyRemote());
    setBusy(false);
    setBusyTenantIds([]);
  }, []);

  useEffect(() => {
    scopeGeneration.current += 1;
    listGeneration.current += 1;
    commandGeneration.current += 1;
  }, [active]);

  useEffect(() => reset, [reset]);

  const loadPage = useCallback(async (cursor: string, append: boolean) => {
    const session = currentSession();
    if (!session || !activeRef.current) return;
    const generation = ++listGeneration.current;
    const scope = scopeGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setTenants((current) => ({ ...current, loading: true, error: "" }));
    try {
      const result = await getAdminTenants(cursor);
      if (generation !== listGeneration.current || !requestOwnsScope(scope, userId, csrfToken)) return;
      if (!result.available) {
        setTenants({ value: result, loading: false, error: "" });
        return;
      }
      // The pages are the owner's own pages, in the owner's own order. A later
      // page only adds the rows the owner has not published yet.
      const previous = append && tenants.value?.available ? tenants.value.data.items : [];
      const data = {
        items: [...previous, ...result.data.items],
        ...(result.data.nextCursor ? { nextCursor: result.data.nextCursor } : {})
      };
      setTenants({ value: { ...result, data }, loading: false, error: "" });
    } catch (error) {
      if (generation !== listGeneration.current || !requestOwnsScope(scope, userId, csrfToken)) return;
      const authorization = authorizationFailureState(error);
      if (authorization) {
        setTenants(authorization);
        return;
      }
      setTenants({
        value: unavailableSource("tenant"),
        loading: false,
        error: friendlyError(error)
      });
    }
  }, [currentSession, friendlyError, requestOwnsScope, tenants.value, unavailableSource]);

  const load = useCallback(async () => {
    await loadPage("", false);
  }, [loadPage]);

  const loadMore = useCallback(async () => {
    const next = tenants.value?.available ? tenants.value.data.nextCursor : undefined;
    if (!next) return;
    await loadPage(next, true);
  }, [loadPage, tenants.value]);

  const command = useCallback(async (tenantId: string, action: TenantLifecycleAction) => {
    const session = currentSession();
    if (!session || !activeRef.current || busy) return;
    const tenant = tenants.value?.available
      ? tenants.value.data.items.find((item) => item.id === tenantId) ?? null
      : null;
    // The owner owns the Tenant's status. The Console offers a command only for
    // the status the owner just published, never for one it guessed.
    if (!tenant || tenantLifecycleAction(tenant.status) !== action) return;
    const reason = (await requestPrompt({
      title: action === "suspend" ? "停用租户" : "恢复租户",
      description: action === "suspend"
        ? "停用后该租户的成员将立即失去访问权限。可填写备注原因，或留空直接确认。"
        : "恢复后该租户的成员可以重新登录并恢复访问。可填写备注原因，或留空直接确认。",
      label: "原因",
      placeholder: "可选：例如客户申请暂停服务",
      confirmLabel: action === "suspend" ? "确认停用" : "确认恢复",
      optional: true,
      defaultValue: "operator_console"
    }))?.trim() || "";
    if (!reason) return;
    if (!tenantLifecycleReasonValid(reason)) {
      flash("原因需为 1 至 200 个字符", "danger");
      return;
    }
    const resolved = resolveTenantLifecycleIntent(
      intent.current,
      tenantId,
      action,
      reason,
      () => `tenant-${action}:${crypto.randomUUID()}`
    );
    intent.current = resolved;
    const generation = ++commandGeneration.current;
    const scope = scopeGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setBusy(true);
    setBusyTenantIds((current) => current.includes(tenantId) ? current : [...current, tenantId]);
    try {
      const operation: TenantLifecycleOperationDTO = action === "suspend"
        ? await suspendAdminTenant(tenantId, resolved.reason, csrfToken, resolved.idempotencyKey)
        : await reenableAdminTenant(tenantId, resolved.reason, csrfToken, resolved.idempotencyKey);
      if (generation !== commandGeneration.current || !requestOwnsScope(scope, userId, csrfToken)) return;
      if (!tenantLifecycleCommandConfirmed(operation, tenantId)) {
        throw new Error("tenant_lifecycle_command_unconfirmed");
      }
      if (intent.current === resolved) intent.current = null;
      flash(action === "suspend" ? "租户已停用" : "租户已恢复");
      // The list is read again from the owner, so the row the administrator
      // sees is the owner's own status rather than a local guess.
      await load();
    } catch (error) {
      if (generation === commandGeneration.current && requestOwnsScope(scope, userId, csrfToken)) {
        flash(mutationError(error), "danger");
      }
    } finally {
      if (generation === commandGeneration.current) {
        setBusy(false);
        setBusyTenantIds((current) => current.filter((id) => id !== tenantId));
      }
    }
  }, [busy, currentSession, flash, load, mutationError, requestOwnsScope, tenants.value]);

  return {
    tenants,
    busy,
    busyTenantIds,
    refresh: load,
    loadMore,
    suspend: (tenantId: string) => command(tenantId, "suspend"),
    reenable: (tenantId: string) => command(tenantId, "reenable"),
    load,
    reset
  };
}
