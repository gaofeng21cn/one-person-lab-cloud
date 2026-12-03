import { Info } from "lucide-react";
import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode
} from "react";
import { createPortal } from "react-dom";

export interface InfoPopoverProps {
  label: string;
  title?: ReactNode;
  children: ReactNode;
  className?: string;
}

export function InfoPopover({
  children,
  className = "",
  label,
  title
}: InfoPopoverProps) {
  const [open, setOpen] = useState(false);
  const [coords, setCoords] = useState<{ top: number; left: number; placement: "bottom" | "top" }>({
    top: 0,
    left: 0,
    placement: "bottom"
  });
  const triggerRef = useRef<HTMLButtonElement>(null);
  const popoverRef = useRef<HTMLDivElement>(null);
  const popoverId = useId();

  const updatePosition = () => {
    const trigger = triggerRef.current;
    if (!trigger || typeof window === "undefined") return;
    const rect = trigger.getBoundingClientRect();
    const maxWidth = Math.min(288, window.innerWidth - 24);
    const estimatedHeight = popoverRef.current?.offsetHeight || 112;
    const preferTop = rect.bottom + estimatedHeight + 14 > window.innerHeight && rect.top > estimatedHeight + 14;
    const rawLeft = rect.left + rect.width / 2 - maxWidth / 2;
    const clampedLeft = Math.max(12, Math.min(rawLeft, window.innerWidth - maxWidth - 12));
    const top = preferTop
      ? Math.max(12, rect.top - estimatedHeight - 8)
      : Math.min(window.innerHeight - estimatedHeight - 12, rect.bottom + 8);
    setCoords({ top, left: clampedLeft, placement: preferTop ? "top" : "bottom" });
  };

  useLayoutEffect(() => {
    if (!open) return;
    updatePosition();
    const raf = window.requestAnimationFrame(updatePosition);
    return () => window.cancelAnimationFrame(raf);
  }, [open]);

  useEffect(() => {
    if (!open) return undefined;

    const handlePointerDown = (event: PointerEvent) => {
      const target = event.target as Node | null;
      if (!target) return;
      if (triggerRef.current?.contains(target) || popoverRef.current?.contains(target)) return;
      setOpen(false);
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        setOpen(false);
        triggerRef.current?.focus();
      }
    };

    const handleReposition = () => updatePosition();

    document.addEventListener("pointerdown", handlePointerDown, true);
    document.addEventListener("keydown", handleKeyDown, true);
    window.addEventListener("resize", handleReposition);
    window.addEventListener("scroll", handleReposition, true);
    return () => {
      document.removeEventListener("pointerdown", handlePointerDown, true);
      document.removeEventListener("keydown", handleKeyDown, true);
      window.removeEventListener("resize", handleReposition);
      window.removeEventListener("scroll", handleReposition, true);
    };
  }, [open]);

  const portalRoot = typeof document !== "undefined"
    ? (triggerRef.current?.closest("dialog[open]") ?? document.body)
    : null;

  return (
    <span className={`ui-info-popover-anchor ${className}`.trim()}>
      <button
        aria-controls={open ? popoverId : undefined}
        aria-expanded={open}
        aria-label={label}
        className="ui-info-popover-trigger"
        onClick={(event) => {
          event.preventDefault();
          event.stopPropagation();
          setOpen((prev) => !prev);
        }}
        ref={triggerRef}
        type="button"
      >
        <Info aria-hidden="true" size={14} />
      </button>
      {open && portalRoot
        ? createPortal(
            <div
              aria-label={label}
              className="ui-info-popover-card"
              data-placement={coords.placement}
              id={popoverId}
              onClick={(event) => event.stopPropagation()}
              ref={popoverRef}
              role="dialog"
              style={{ top: `${coords.top}px`, left: `${coords.left}px` }}
            >
              {title ? <strong className="ui-info-popover-card__title">{title}</strong> : null}
              <div className="ui-info-popover-card__body">{children}</div>
            </div>,
            portalRoot
          )
        : null}
    </span>
  );
}
