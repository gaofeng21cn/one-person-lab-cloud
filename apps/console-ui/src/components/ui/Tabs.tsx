import { useRef, type KeyboardEvent, type ReactNode } from "react";

export interface TabItem<T extends string = string> {
  id: T;
  label: ReactNode;
  badge?: ReactNode;
  controls?: string;
}

export interface TabsProps<T extends string = string> {
  ariaLabel: string;
  items: ReadonlyArray<TabItem<T>>;
  value: T;
  onChange: (value: T) => void;
  className?: string;
}

export function Tabs<T extends string = string>({
  ariaLabel,
  className = "",
  items,
  onChange,
  value
}: TabsProps<T>) {
  const buttonRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const handleKeyDown = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    if (!items.length) return;
    let nextIndex = -1;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % items.length;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + items.length) % items.length;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = items.length - 1;
    if (nextIndex < 0) return;
    event.preventDefault();
    const targetItem = items[nextIndex];
    buttonRefs.current[nextIndex]?.focus();
    onChange(targetItem.id);
  };

  return (
    <div
      aria-label={ariaLabel}
      className={`console-tabs ${className}`.trim()}
      role="tablist"
    >
      {items.map((item, index) => {
        const selected = item.id === value;
        return (
          <button
            aria-controls={item.controls}
            aria-selected={selected}
            className={`console-tabs__tab ${selected ? "is-active" : ""}`.trim()}
            key={item.id}
            onClick={() => onChange(item.id)}
            onKeyDown={(event) => handleKeyDown(event, index)}
            ref={(element) => {
              buttonRefs.current[index] = element;
            }}
            role="tab"
            tabIndex={selected ? 0 : -1}
            type="button"
          >
            <span>{item.label}</span>
            {item.badge !== undefined ? <span className="console-tabs__badge">{item.badge}</span> : null}
          </button>
        );
      })}
    </div>
  );
}
