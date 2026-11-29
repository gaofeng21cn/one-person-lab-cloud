import { useCallback, useEffect, useRef, useState } from "react";

import {
  createWalletAdjustment,
  getWalletAdjustment,
  recoverWalletAdjustment
} from "../api/console-read-api.ts";
import type {
  AuthSession,
  WalletAdjustmentOperationDTO,
  WalletAdjustmentRequest
} from "../api/dtos.ts";
import type { WalletAdjustmentController } from "./console-controller-types.ts";
import { requestConfirm, requestPrompt } from "./confirm-dialog-store.ts";
import {
  resolveWalletAdjustmentIntent,
  walletRecoveryIdempotencyKey,
  type WalletAdjustmentIntent,
  type WalletAdjustmentRecoveryIntent
} from "./wallet-adjustment-controller-model.ts";

interface WalletAdjustmentDependencies {
  session: AuthSession | null;
  currentMutationRequest: () => () => boolean;
  refreshAccounts: () => Promise<void>;
  flash: (text: string, tone?: "good" | "danger") => void;
  friendlyError: (error: unknown) => string;
  mutationError: (error: unknown) => string;
}

export function useWalletAdjustmentController({
  session,
  currentMutationRequest,
  refreshAccounts,
  flash,
  friendlyError,
  mutationError
}: WalletAdjustmentDependencies): WalletAdjustmentController {
  const [operation, setOperation] = useState<WalletAdjustmentOperationDTO | null>(null);
  const [busy, setBusy] = useState(false);
  const intent = useRef<WalletAdjustmentIntent | null>(null);
  const recoveryIntent = useRef<WalletAdjustmentRecoveryIntent | null>(null);
  const requestGeneration = useRef(0);
  const scope = useRef({ userId: session?.user.id || "", csrfToken: session?.csrfToken || "" });
  scope.current = { userId: session?.user.id || "", csrfToken: session?.csrfToken || "" };

  const reset = useCallback(() => {
    requestGeneration.current += 1;
    intent.current = null;
    recoveryIntent.current = null;
    setOperation(null);
    setBusy(false);
  }, []);

  useEffect(() => {
    reset();
  }, [reset, session?.csrfToken, session?.user.id]);

  const setOperationProjection = useCallback((next: WalletAdjustmentOperationDTO | null) => {
    if (next === null) requestGeneration.current += 1;
    setOperation(next);
  }, []);

  const requestIsCurrent = (
    generation: number,
    requestStillCurrent: () => boolean,
    userId: string,
    csrfToken: string
  ) => generation === requestGeneration.current
    && requestStillCurrent()
    && scope.current.userId === userId
    && scope.current.csrfToken === csrfToken;

  const submit = async (accountId: string, input: WalletAdjustmentRequest) => {
    if (!session || busy || !input.amountUsd || !input.reason.trim()) return null;
    // API 合同要求请求体携带 confirmationAccountId；由控制器自动填入，用户无需手抄。
    const authoritativeInput: WalletAdjustmentRequest = { ...input, confirmationAccountId: accountId };
    const actionLabel = ({ recharge: "充值", debit: "扣减", business_refund: "业务退款" } as Record<string, string>)[input.kind] || "余额操作";
    const confirmed = await requestConfirm({
      title: `确认${actionLabel}`,
      description: `确认对账户 ${accountId} 执行${actionLabel}？提交后会写入客户账户并保留操作记录。`,
      confirmLabel: `确认${actionLabel}`,
      tone: input.kind === "debit" ? "danger" : "primary"
    });
    if (!confirmed) return null;
    const requestStillCurrent = currentMutationRequest();
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    const generation = ++requestGeneration.current;
    const nextIntent = resolveWalletAdjustmentIntent(intent.current, accountId, authoritativeInput, () => `wallet-adjustment:${crypto.randomUUID()}`);
    intent.current = nextIntent;
    setBusy(true);
    try {
      const result = await createWalletAdjustment(accountId, nextIntent.input, csrfToken, nextIntent.idempotencyKey);
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) return null;
      setOperation(result);
      if (result.status === "manual_review") flash("结果待确认，已进入人工复核", "danger");
      else if (result.status === "failed") {
        intent.current = null;
        flash("余额操作未完成，请核对失败原因", "danger");
      } else {
        intent.current = null;
        flash(result.status === "succeeded" ? "余额操作已完成" : "余额操作已提交");
      }
      await refreshAccounts();
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) return null;
      return result;
    } catch (error) {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) flash(mutationError(error), "danger");
      return null;
    } finally {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) setBusy(false);
    }
  };

  const refresh = async () => {
    if (!session || !operation?.operationId || busy) return;
    const requestStillCurrent = currentMutationRequest();
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    const generation = ++requestGeneration.current;
    setBusy(true);
    try {
      const result = await getWalletAdjustment(operation.operationId, undefined, undefined, operation);
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) return;
      setOperation(result);
      if (result.status === "succeeded" || result.status === "failed") {
        intent.current = null;
        recoveryIntent.current = null;
      }
      await refreshAccounts();
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) return;
    } catch (error) {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) flash(friendlyError(error), "danger");
    } finally {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) setBusy(false);
    }
  };

  const recover = async () => {
    const currentOperation = operation;
    if (!session || !currentOperation || busy || currentOperation.status !== "manual_review" || !currentOperation.allowedActions?.includes("recover_wallet_adjustment")) return;
    const requestStillCurrent = currentMutationRequest();
    const userId = session.user.id;
    const csrfToken = session.csrfToken;
    if (!recoveryIntent.current || recoveryIntent.current.operationId !== currentOperation.operationId) {
      const evidenceRef = (await requestPrompt({
        title: "恢复余额操作",
        description: "请提供本次人工核对对应的工单或证据编号，提交后将尝试恢复原余额操作。",
        label: "证据引用",
        placeholder: "case-YYYYMMDD-xxx",
        confirmLabel: "确认恢复"
      }) || "").trim();
      if (!evidenceRef) return;
      recoveryIntent.current = {
        operationId: currentOperation.operationId,
        input: { accountId: currentOperation.accountId, evidenceRef },
        idempotencyKey: walletRecoveryIdempotencyKey(currentOperation.operationId)
      };
    }
    if (!recoveryIntent.current.idempotencyKey) return;
    const generation = ++requestGeneration.current;
    setBusy(true);
    try {
      const result = await recoverWalletAdjustment(currentOperation.operationId, recoveryIntent.current.input, csrfToken, recoveryIntent.current.idempotencyKey);
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) return;
      setOperation(result);
      if (result.status === "succeeded") {
        recoveryIntent.current = null;
        intent.current = null;
        flash("余额操作已确认");
      } else flash("恢复结果仍待人工确认", "danger");
      await refreshAccounts();
      if (!requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) return;
    } catch (error) {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) flash(mutationError(error), "danger");
    } finally {
      if (requestIsCurrent(generation, requestStillCurrent, userId, csrfToken)) setBusy(false);
    }
  };

  return { operation, busy, setOperation: setOperationProjection, submit, refresh, recover, reset };
}
