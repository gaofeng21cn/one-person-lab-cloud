import { X } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type FormEvent } from "react";

import type { ComputePlanDTO, OpenAPIPlanChange, StoragePlanDTO } from "../../api/dtos.ts";
import type { WorkspaceResizeQuote } from "../../api/workspace-plan-change-api.ts";
import type { WorkspaceSubscriptionPlans } from "../../app/use-workspace-subscription-plans.ts";
import { formatWorkspaceTransactionAmount } from "../../app/workspace-experience-model.ts";
import {
  presentPlanChangeKind,
  resizeInterruptionText,
  resizeSubmitButtonLabel
} from "../../app/workspace-plan-change-model.ts";
import { formatDate } from "../../console-model.ts";
import { Alert, Badge, Button } from "../ui/index.ts";

type Props = {
  open: boolean;
  currentComputePlanId: string;
  currentStoragePlanId: string;
  catalog: WorkspaceSubscriptionPlans;
  quote: WorkspaceResizeQuote | null;
  quoteBusy: boolean;
  quoteError: string;
  submitBusy: boolean;
  onRequestQuote: (computePlanId: string, storagePlanId: string) => Promise<WorkspaceResizeQuote | null>;
  onApplyQuote: () => Promise<OpenAPIPlanChange | null>;
  onClearQuote: () => void;
  onClose: () => void;
};

function mergeSelectablePlans<T extends { id: string; availability: string }>(
  source: WorkspaceSubscriptionPlans["compute"] | WorkspaceSubscriptionPlans["storage"],
  currentId: string
): T[] {
  if (source.status !== "available") return [];
  const items = source.items as unknown as T[];
  const current = items.find((item) => item.id === currentId);
  const available = items.filter((item) => item.availability === "available" && item.id !== currentId);
  return current ? [current, ...available] : available;
}

function formatComputeOptionLabel(plan: ComputePlanDTO, currentId: string): string {
  const base = `${plan.name}（${plan.vcpus} 核 / ${plan.memoryMiB / 1024} GiB 内存）`;
  return plan.id === currentId ? `${base} · 当前方案` : base;
}

function formatStorageOptionLabel(plan: StoragePlanDTO, currentId: string): string {
  const base = `${plan.name}（${plan.capacityGiB} GiB）`;
  return plan.id === currentId ? `${base} · 当前方案` : base;
}

export function WorkspacePlanChangeModal({
  open,
  currentComputePlanId,
  currentStoragePlanId,
  catalog,
  quote,
  quoteBusy,
  quoteError,
  submitBusy,
  onRequestQuote,
  onApplyQuote,
  onClearQuote,
  onClose
}: Props) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const closeHintRef = useRef<HTMLButtonElement>(null);
  const errorRef = useRef<HTMLDivElement>(null);
  const busyRef = useRef(false);
  const onCloseRef = useRef(onClose);

  const titleId = useId();
  const descriptionId = useId();
  const computeGroupId = useId();
  const storageGroupId = useId();
  const validationId = useId();
  const busyHintId = useId();

  const busy = quoteBusy || submitBusy;
  busyRef.current = busy;
  onCloseRef.current = onClose;

  const computeOptions = useMemo(
    () => mergeSelectablePlans<ComputePlanDTO>(catalog.compute, currentComputePlanId),
    [catalog.compute, currentComputePlanId]
  );
  const storageOptions = useMemo(
    () => mergeSelectablePlans<StoragePlanDTO>(catalog.storage, currentStoragePlanId),
    [catalog.storage, currentStoragePlanId]
  );

  const [targetComputeId, setTargetComputeId] = useState(currentComputePlanId);
  const [targetStorageId, setTargetStorageId] = useState(currentStoragePlanId);
  const [validationError, setValidationError] = useState("");
  const [closeBlockedMessage, setCloseBlockedMessage] = useState("");

  useEffect(() => {
    if (!open) return;
    setTargetComputeId(currentComputePlanId);
    setTargetStorageId(currentStoragePlanId);
    setValidationError("");
    setCloseBlockedMessage("");
  }, [open, currentComputePlanId, currentStoragePlanId]);

  useLayoutEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open) {
      if (!dialog.open) dialog.showModal();
    } else if (dialog.open) {
      dialog.returnValue = "";
      dialog.close();
    }
  }, [open]);

  // Fallback for browsers without native HTMLDialogElement closedby support.
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!open || !dialog || "closedBy" in HTMLDialogElement.prototype) return;
    let pressedOutside = false;
    const isOutside = (event: PointerEvent) => {
      const rect = dialog.getBoundingClientRect();
      return event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom;
    };
    const onPointerDown = (event: PointerEvent) => {
      pressedOutside = !busyRef.current && isOutside(event);
    };
    const onPointerUp = (event: PointerEvent) => {
      if (pressedOutside && !busyRef.current && isOutside(event)) {
        dialog.close();
      }
      pressedOutside = false;
    };
    dialog.addEventListener("pointerdown", onPointerDown);
    dialog.addEventListener("pointerup", onPointerUp);
    return () => {
      dialog.removeEventListener("pointerdown", onPointerDown);
      dialog.removeEventListener("pointerup", onPointerUp);
    };
  }, [open]);

  const selectCompute = (nextId: string) => {
    setTargetComputeId(nextId);
    setValidationError("");
    onClearQuote();
  };

  const selectStorage = (nextId: string) => {
    setTargetStorageId(nextId);
    setValidationError("");
    onClearQuote();
  };

  const handleQuoteSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (busy) return;
    if (!targetComputeId || !targetStorageId) {
      setValidationError("请先加载并选择目标计算与存储方案。");
      errorRef.current?.focus();
      return;
    }
    if (targetComputeId === currentComputePlanId && targetStorageId === currentStoragePlanId) {
      setValidationError("请选择与当前不同的计算或存储方案后再获取报价。");
      errorRef.current?.focus();
      return;
    }
    setValidationError("");
    await onRequestQuote(targetComputeId, targetStorageId);
  };

  const handleConfirmApply = async () => {
    if (busy || !quote) return;
    const result = await onApplyQuote();
    if (result) {
      onClose();
    }
  };

  const computeName = (id: string) => {
    const match = computeOptions.find((item) => item.id === id);
    return match ? `${match.name}（${match.vcpus} 核 / ${match.memoryMiB / 1024} GiB）` : id;
  };
  const storageName = (id: string) => {
    const match = storageOptions.find((item) => item.id === id);
    return match ? `${match.name}（${match.capacityGiB} GiB）` : id;
  };

  const activeError = validationError || quoteError;
  const calc = quote?.planChangeCalculation;

  return (
    <dialog
      aria-describedby={descriptionId}
      aria-labelledby={titleId}
      className="plan-change-dialog"
      onCancel={(event) => {
        if (busy) {
          event.preventDefault();
          setCloseBlockedMessage("正在提交或读取报价，请等待当前操作完成后关闭。");
          closeHintRef.current?.focus();
        }
      }}
      onClose={() => {
        const dialog = dialogRef.current;
        if (dialog) dialog.returnValue = "";
        setCloseBlockedMessage("");
        onCloseRef.current();
      }}
      ref={dialogRef}
      {...({ closedby: busy ? "none" : "any" } as Record<string, string>)}
    >
      <div className="plan-change-dialog__surface">
        <header className="plan-change-dialog__header">
          <div>
            <h1 id={titleId}>变更套餐</h1>
            <p id={descriptionId}>
              升级立即生效并按当前周期剩余比例补差，降配将在下个付费期生效且本期不扣费。
            </p>
          </div>
          <Button
            aria-describedby={closeBlockedMessage ? busyHintId : undefined}
            aria-label="关闭"
            autoFocus
            color="secondary"
            disabled={busy}
            onClick={() => !busy && onClose()}
            ref={closeHintRef}
            size="sm"
            type="button"
            uniform
            variant="ghost"
          >
            <X aria-hidden="true" size={18} />
          </Button>
        </header>

        <div className="plan-change-dialog__body">
          <div
            aria-live="polite"
            className="plan-change-dialog__busy-hint"
            id={busyHintId}
            role="status"
            style={{ visibility: closeBlockedMessage ? "visible" : "hidden" }}
          >
            {closeBlockedMessage || "\u00A0"}
          </div>

          <form aria-labelledby={titleId} className="plan-change-form" noValidate onSubmit={(event) => void handleQuoteSubmit(event)}>
            <fieldset className="plan-change-fieldset">
              <legend>目标计算方案</legend>
              {catalog.compute.status === "loading" ? (
                <p role="status">正在读取可选计算方案…</p>
              ) : catalog.compute.status !== "available" || computeOptions.length === 0 ? (
                <p role="status">计算方案目录暂不可用。</p>
              ) : computeOptions.length >= 6 ? (
                <div className="console-field">
                  <label className="console-field__label" htmlFor={computeGroupId}>计算方案</label>
                  <select
                    className="plan-change-select"
                    disabled={busy}
                    id={computeGroupId}
                    name="targetComputePlanId"
                    onChange={(event) => selectCompute(event.currentTarget.value)}
                    value={targetComputeId}
                  >
                    {computeOptions.map((plan) => (
                      <option key={plan.id} value={plan.id}>{formatComputeOptionLabel(plan, currentComputePlanId)}</option>
                    ))}
                  </select>
                </div>
              ) : (
                <div className="plan-change-option-grid">
                  {computeOptions.map((plan) => {
                    const inputId = `${computeGroupId}-${plan.id}`;
                    return (
                      <div className={`plan-change-option${targetComputeId === plan.id ? " is-selected" : ""}`} key={plan.id}>
                        <input
                          checked={targetComputeId === plan.id}
                          disabled={busy}
                          id={inputId}
                          name="targetComputePlanId"
                          onChange={() => selectCompute(plan.id)}
                          type="radio"
                          value={plan.id}
                        />
                        <label htmlFor={inputId}>
                          <strong>{plan.name}</strong>
                          <span>{plan.vcpus} 核 / {plan.memoryMiB / 1024} GiB 内存</span>
                          {plan.id === currentComputePlanId ? <Badge color="secondary">当前方案</Badge> : null}
                        </label>
                      </div>
                    );
                  })}
                </div>
              )}
            </fieldset>

            <fieldset className="plan-change-fieldset">
              <legend>目标存储方案</legend>
              {catalog.storage.status === "loading" ? (
                <p role="status">正在读取可选存储方案…</p>
              ) : catalog.storage.status !== "available" || storageOptions.length === 0 ? (
                <p role="status">存储方案目录暂不可用。</p>
              ) : storageOptions.length >= 6 ? (
                <div className="console-field">
                  <label className="console-field__label" htmlFor={storageGroupId}>存储方案</label>
                  <select
                    className="plan-change-select"
                    disabled={busy}
                    id={storageGroupId}
                    name="targetStoragePlanId"
                    onChange={(event) => selectStorage(event.currentTarget.value)}
                    value={targetStorageId}
                  >
                    {storageOptions.map((plan) => (
                      <option key={plan.id} value={plan.id}>{formatStorageOptionLabel(plan, currentStoragePlanId)}</option>
                    ))}
                  </select>
                </div>
              ) : (
                <div className="plan-change-option-grid">
                  {storageOptions.map((plan) => {
                    const inputId = `${storageGroupId}-${plan.id}`;
                    return (
                      <div className={`plan-change-option${targetStorageId === plan.id ? " is-selected" : ""}`} key={plan.id}>
                        <input
                          checked={targetStorageId === plan.id}
                          disabled={busy}
                          id={inputId}
                          name="targetStoragePlanId"
                          onChange={() => selectStorage(plan.id)}
                          type="radio"
                          value={plan.id}
                        />
                        <label htmlFor={inputId}>
                          <strong>{plan.name}</strong>
                          <span>{plan.capacityGiB} GiB</span>
                          {plan.id === currentStoragePlanId ? <Badge color="secondary">当前方案</Badge> : null}
                        </label>
                      </div>
                    );
                  })}
                </div>
              )}
            </fieldset>

            {activeError ? (
              <div aria-live="polite" id={validationId} ref={errorRef} role="status" tabIndex={-1}>
                <Alert color="danger" description={activeError} title="无法继续变更" />
              </div>
            ) : null}

            <div className="plan-change-dialog__quote-action">
              <Button busy={quoteBusy} color="primary" disabled={submitBusy} type="submit" variant={quote ? "outline" : "solid"}>
                获取变更报价
              </Button>
            </div>
          </form>

          {quote && calc ? (
            <section aria-label="套餐变更报价详情" className="plan-change-quote-preview">
              <div className="plan-change-quote-preview__header">
                <h3>报价确认</h3>
                <Badge color={calc.kind === "upgrade_immediate" ? "info" : "warning"}>
                  {presentPlanChangeKind(calc.kind)}
                </Badge>
              </div>
              <dl className="data-list">
                <div>
                  <dt>原方案</dt>
                  <dd>{computeName(calc.sourceComputePlanId)} + {storageName(calc.sourceStoragePlanId)}</dd>
                </div>
                <div>
                  <dt>目标方案</dt>
                  <dd>{computeName(calc.targetComputePlanId)} + {storageName(calc.targetStoragePlanId)}</dd>
                </div>
                <div>
                  <dt>目标方案月度标价</dt>
                  <dd>{formatWorkspaceTransactionAmount(calc.targetMonthlyUSDMicros)} / 月</dd>
                </div>
                {calc.kind === "upgrade_immediate" ? (
                  <>
                    <div>
                      <dt>本期立即补差金额</dt>
                      <dd><strong>{formatWorkspaceTransactionAmount(calc.chargeUSDMicros)}</strong></dd>
                    </div>
                    <div>
                      <dt>生效方式</dt>
                      <dd>立即变更，当前付费周期结束时间保持不变（至 {formatDate(calc.periodEnd)}）</dd>
                    </div>
                  </>
                ) : (
                  <>
                    <div>
                      <dt>本期扣款</dt>
                      <dd><strong>$0.00</strong></dd>
                    </div>
                    {calc.nextPeriod ? (
                      <div>
                        <dt>下期续费金额</dt>
                        <dd>{formatWorkspaceTransactionAmount(calc.nextPeriod.totalUSDMicros)}</dd>
                      </div>
                    ) : null}
                    <div>
                      <dt>计划生效时间</dt>
                      <dd>{formatDate(calc.plannedEffectiveAt)}</dd>
                    </div>
                  </>
                )}
                <div>
                  <dt>运行影响</dt>
                  <dd>{resizeInterruptionText(quote.expectedInterruption)}</dd>
                </div>
                <div>
                  <dt>退款与取消说明</dt>
                  <dd>{quote.refundTerms}</dd>
                </div>
                <div>
                  <dt>报价有效期至</dt>
                  <dd>{formatDate(quote.expiresAt, true)}</dd>
                </div>
              </dl>
            </section>
          ) : null}
        </div>

        <footer className="plan-change-dialog__footer">
          <Button disabled={submitBusy} onClick={() => !busy && onClose()} type="button" variant="outline">
            取消
          </Button>
          {quote ? (
            <Button
              busy={submitBusy}
              color="primary"
              disabled={quoteBusy}
              onClick={() => void handleConfirmApply()}
              type="button"
            >
              {resizeSubmitButtonLabel(quote)}
            </Button>
          ) : null}
        </footer>
      </div>
    </dialog>
  );
}
