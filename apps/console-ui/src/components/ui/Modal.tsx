import { X } from "lucide-react";
import { useEffect, useId, useLayoutEffect, useRef, type ReactNode } from "react";

import { Button } from "./Button.tsx";

export interface ModalProps {
  open: boolean;
  title: string;
  description?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  onClose: () => void;
  className?: string;
}

const focusableSelector = "button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex='-1'])";

export function Modal({ children, className = "", description, footer, onClose, open, title }: ModalProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const pressedBackdropRef = useRef(false);
  const programmaticCloseRef = useRef(false);
  const onCloseRef = useRef(onClose);
  const titleId = useId();
  const descriptionId = useId();
  onCloseRef.current = onClose;

  useLayoutEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;

    if (open) {
      returnFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      if (!dialog.open) dialog.showModal();
      if (!dialog.contains(document.activeElement)) {
        dialog.querySelector<HTMLElement>(focusableSelector)?.focus();
      }
      return () => {
        if (dialog.open) {
          programmaticCloseRef.current = true;
          dialog.returnValue = "";
          dialog.close();
        }
        const target = returnFocusRef.current;
        returnFocusRef.current = null;
        if (target?.isConnected && document.activeElement === document.body) {
          target.focus();
        }
      };
    }

    if (dialog.open) {
      programmaticCloseRef.current = true;
      dialog.returnValue = "";
      dialog.close();
    }
    return undefined;
  }, [open]);

  // Fallback for browsers without native HTMLDialogElement closedby="any" support.
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!open || !dialog || "closedBy" in HTMLDialogElement.prototype) return;

    const isOutside = (event: PointerEvent) => {
      const rect = dialog.getBoundingClientRect();
      return event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom;
    };

    const onPointerDown = (event: PointerEvent) => {
      pressedBackdropRef.current = isOutside(event);
    };

    const onPointerUp = (event: PointerEvent) => {
      const shouldClose = pressedBackdropRef.current && isOutside(event);
      pressedBackdropRef.current = false;
      if (shouldClose) onCloseRef.current();
    };

    dialog.addEventListener("pointerdown", onPointerDown);
    dialog.addEventListener("pointerup", onPointerUp);
    return () => {
      dialog.removeEventListener("pointerdown", onPointerDown);
      dialog.removeEventListener("pointerup", onPointerUp);
    };
  }, [open]);

  const closeFromDialog = () => {
    const dialog = dialogRef.current;
    if (dialog) dialog.returnValue = "";
    onCloseRef.current();
  };

  return (
    <dialog
      aria-describedby={description ? descriptionId : undefined}
      aria-labelledby={titleId}
      className={`console-modal ${className}`.trim()}
      onCancel={(event) => {
        event.preventDefault();
        closeFromDialog();
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape" && !event.nativeEvent.isComposing && open) {
          event.preventDefault();
          event.stopPropagation();
          closeFromDialog();
        }
      }}
      onClose={() => {
        if (programmaticCloseRef.current) {
          programmaticCloseRef.current = false;
          return;
        }
        if (dialogRef.current?.open) return;
        if (open) closeFromDialog();
      }}
      ref={dialogRef}
      {...({ closedby: "any" } as Record<string, string>)}
    >
      {open ? (
        <div className="console-modal__surface">
          <header className="console-modal__header">
            <div>
              <h2 id={titleId}>{title}</h2>
              {description ? <p id={descriptionId}>{description}</p> : null}
            </div>
            <Button aria-label="关闭" color="secondary" onClick={onClose} size="sm" uniform variant="ghost">
              <X aria-hidden="true" size={18} />
            </Button>
          </header>
          <div className="console-modal__body">{children}</div>
          {footer ? <footer className="console-modal__footer">{footer}</footer> : null}
        </div>
      ) : null}
    </dialog>
  );
}
