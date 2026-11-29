import { useCallback, useEffect, useRef, useState } from "react";

import {
  createAdminWalletAdjustment,
  getAdminWalletAdjustments
} from "../api/console-read-api.ts";
import type {
  AdminWalletAdjustmentOperationDTO,
  AdminWalletAdjustmentRequest,
  AdminWalletOperationDTO,
  AdminWalletOperationPageDTO,
  AuthSession,
  SourceEnvelope
} from "../api/dtos.ts";
import { requestConfirm } from "./confirm-dialog-store.ts";
import type { AdminWalletController, RemoteState } from "./console-controller-types.ts";
import {
  adminWalletAdjustmentCommandConfirmed,
  adminWalletAdjustmentOutcome,
  adminWalletRecordForOperation,
  resolveAdminWalletAdjustmentIntent,
  type AdminWalletAdjustmentIntent
} from "./admin-wallet-controller-model.ts";

interface AdminWalletDependencies {
  active: boolean;
  currentSession: () => AuthSession | null;
  flash: (text: string, tone?: "good" | "danger") => void;
  friendlyError: (error: unknown) => string;
  mutationError: (error: unknown) => string;
  unavailableSource: <T>(source: string) => SourceEnvelope<T>;
}

export interface AdminWalletCapability extends AdminWalletController {
  load: (tenantId: string) => Promise<void>;
  reset: () => void;
}

const emptyRemote = <T,>(): RemoteState<T> => ({ value: null, loading: false, error: "" });

const adjustmentLabels: Record<string, string> = {
  recharge: "充值",
  debit: "扣减",
  business_refund: "业务退款"
};

// The administrator's balance-change controller.
//
// The Gateway owner owns the money and the Tenant whose balance changes. The
// Console asks the owner, shows the owner's own Operation and reads the
// owner's own wallet operation rows back; it keeps no balance and no status of
// its own.
//
// A command the owner has not confirmed yet is never shown as a completed
// balance change. The console reports the owner's outcome and, for a command
// whose external outcome was never observed, keeps saying so.
export function useAdminWalletController({
  active,
  currentSession,
  flash,
  friendlyError,
  mutationError,
  unavailableSource
}: AdminWalletDependencies): AdminWalletCapability {
  const [tenantId, setTenantId] = useState("");
  const [records, setRecords] = useState<RemoteState<SourceEnvelope<AdminWalletOperationPageDTO>>>(emptyRemote);
  const [operation, setOperation] = useState<AdminWalletAdjustmentOperationDTO | null>(null);
  const [record, setRecord] = useState<AdminWalletOperationDTO | null>(null);
  const [busy, setBusy] = useState(false);
  const [busyTenantIds, setBusyTenantIds] = useState<string[]>([]);

  const activeRef = useRef(active);
  const scopeGeneration = useRef(0);
  const listGeneration = useRef(0);
  const commandGeneration = useRef(0);
  const intent = useRef<AdminWalletAdjustmentIntent | null>(null);
  const operationIdRef = useRef("");
  activeRef.current = active;

  // The session accessor is a fresh closure on every render, so the scope check
  // reads it through a ref and stays stable: a callback that changes on every
  // render would restart every read that depends on it.
  const currentSessionRef = useRef(currentSession);
  currentSessionRef.current = currentSession;

  const requestOwnsScope = useCallback((generation: number, userId: string, csrfToken: string) => {
    const session = currentSessionRef.current();
    return generation === scopeGeneration.current
      && activeRef.current
      && session?.user.id === userId
      && session.csrfToken === csrfToken;
  }, []);

  const reset = useCallback(() => {
    scopeGeneration.current += 1;
    listGeneration.current += 1;
    commandGeneration.current += 1;
    intent.current = null;
    operationIdRef.current = "";
    setTenantId("");
    setRecords(emptyRemote());
    setOperation(null);
    setRecord(null);
    setBusy(false);
    setBusyTenantIds([]);
  }, []);

  useEffect(() => {
    scopeGeneration.current += 1;
    listGeneration.current += 1;
    commandGeneration.current += 1;
  }, [active]);

  useEffect(() => reset, [reset]);

  // The owner's own records for one Tenant. The owner's rows carry no Tenant
  // column, so the Console only shows the rows it read for the Tenant it
  // addressed.
  const load = useCallback(async (targetTenantId: string) => {
    const session = currentSessionRef.current();
    const tenant = targetTenantId.trim();
    if (!session || !activeRef.current || !tenant) return;
    const generation = ++listGeneration.current;
    const scope = scopeGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setRecords((current) => ({ ...current, loading: true, error: "" }));
    try {
      const result = await getAdminWalletAdjustments(tenant, "", undefined);
      if (generation !== listGeneration.current || !requestOwnsScope(scope, userId, csrfToken)) return;
      if (!result.available) {
        setRecords({ value: result, loading: false, error: "" });
        setRecord(null);
        return;
      }
      setTenantId(tenant);
      setRecords({ value: result, loading: false, error: "" });
      setRecord(adminWalletRecordForOperation(result.data, operationIdRef.current));
    } catch (error) {
      if (generation !== listGeneration.current || !requestOwnsScope(scope, userId, csrfToken)) return;
      setRecords({
        value: unavailableSource("gateway"),
        loading: false,
        error: friendlyError(error)
      });
    }
  }, [friendlyError, requestOwnsScope, unavailableSource]);

  const refresh = useCallback(async () => {
    const current = tenantId.trim();
    if (!current) return;
    await load(current);
  }, [load, tenantId]);

  const submit = useCallback(async (targetTenantId: string, input: AdminWalletAdjustmentRequest) => {
    const session = currentSessionRef.current();
    const tenant = targetTenantId.trim();
    if (!session || !activeRef.current || busy || !tenant) return null;
    const label = adjustmentLabels[input.kind] || "余额操作";
    const confirmed = await requestConfirm({
      title: `确认${label}`,
      description: `确认对租户 ${tenant} 执行${label}？提交后由 Gateway 所有者记账并保留操作记录。`,
      confirmLabel: `确认${label}`,
      tone: input.kind === "debit" ? "danger" : "primary"
    });
    if (!confirmed) return null;
    const resolved = resolveAdminWalletAdjustmentIntent(
      intent.current,
      tenant,
      input,
      () => `wallet-adjustment:${tenant}:${crypto.randomUUID()}`
    );
    intent.current = resolved;
    const generation = ++commandGeneration.current;
    const scope = scopeGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setBusy(true);
    setBusyTenantIds((current) => current.includes(tenant) ? current : [...current, tenant]);
    try {
      const answer = await createAdminWalletAdjustment(tenant, resolved.input, csrfToken, resolved.idempotencyKey);
      if (generation !== commandGeneration.current || !requestOwnsScope(scope, userId, csrfToken)) return null;
      if (!answer.operationId.trim() || answer.resourceId !== tenant) {
        throw new Error("admin_wallet_adjustment_identity_mismatch");
      }
      setTenantId(tenant);
      operationIdRef.current = answer.operationId;
      setOperation(answer);
      const outcome = adminWalletAdjustmentOutcome(answer);
      if (outcome === "succeeded") {
        if (!adminWalletAdjustmentCommandConfirmed(answer, tenant)) {
          throw new Error("admin_wallet_adjustment_unconfirmed");
        }
        intent.current = null;
        flash("余额操作已完成");
      } else if (outcome === "failed") {
        intent.current = null;
        flash("余额操作被所有者拒绝", "danger");
      } else if (outcome === "needs_attention") {
        flash("余额结果待所有者核对，未确认前不会再次记账", "danger");
      } else {
        flash("余额操作已提交，等待所有者确认");
      }
      // The owner's own rows are read again, so the record the administrator
      // sees is the owner's readback rather than a local guess.
      await load(tenant);
      return answer;
    } catch (error) {
      if (generation === commandGeneration.current && requestOwnsScope(scope, userId, csrfToken)) {
        flash(mutationError(error), "danger");
      }
      return null;
    } finally {
      if (generation === commandGeneration.current) {
        setBusy(false);
        setBusyTenantIds((current) => current.filter((id) => id !== tenant));
      }
    }
  }, [busy, flash, load, mutationError, requestOwnsScope]);

  // The owner's convergence path for a command whose outcome was never
  // observed: the same command under the same idempotency key. The owner
  // answers from its own record and its own Gateway balance history, so the
  // money is never moved a second time.
  const reverify = useCallback(async () => {
    const session = currentSessionRef.current();
    const current = intent.current;
    const answer = operation;
    if (!session || !activeRef.current || busy || !current || !answer) return;
    const tenant = current.tenantId;
    const generation = ++commandGeneration.current;
    const scope = scopeGeneration.current;
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    setBusy(true);
    setBusyTenantIds((current) => current.includes(tenant) ? current : [...current, tenant]);
    try {
      const replay = await createAdminWalletAdjustment(tenant, current.input, csrfToken, current.idempotencyKey);
      if (generation !== commandGeneration.current || !requestOwnsScope(scope, userId, csrfToken)) return;
      if (replay.operationId !== answer.operationId) {
        throw new Error("admin_wallet_adjustment_identity_mismatch");
      }
      operationIdRef.current = replay.operationId;
      setOperation(replay);
      const outcome = adminWalletAdjustmentOutcome(replay);
      if (outcome === "succeeded") {
        intent.current = null;
        flash("余额操作已确认");
      } else {
        flash("余额结果仍未确认", "danger");
      }
      await load(tenant);
    } catch (error) {
      if (generation === commandGeneration.current && requestOwnsScope(scope, userId, csrfToken)) {
        flash(mutationError(error), "danger");
      }
    } finally {
      if (generation === commandGeneration.current) {
        setBusy(false);
        setBusyTenantIds((current) => current.filter((id) => id !== tenant));
      }
    }
  }, [busy, flash, load, mutationError, operation, requestOwnsScope]);

  return {
    tenantId,
    records,
    operation,
    record,
    busy,
    busyTenantIds,
    submit,
    refresh,
    reverify,
    load,
    reset
  };
}
