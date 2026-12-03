import { useId, type ReactNode } from "react";

export interface SwitchProps {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: ReactNode;
  description?: ReactNode;
  disabled?: boolean;
  busy?: boolean;
  id?: string;
  name?: string;
  ariaLabel?: string;
  title?: string;
}

export function Switch({
  ariaLabel,
  busy = false,
  checked,
  description,
  disabled = false,
  id: suppliedId,
  label,
  name,
  onChange,
  title
}: SwitchProps) {
  const generatedId = useId();
  const id = suppliedId || generatedId;
  const descriptionId = description ? `${id}-description` : undefined;
  const switchAttribute = { switch: "" } as Record<string, string>;

  return (
    <div className="console-switch" data-busy={busy} data-disabled={disabled}>
      <label className="console-switch__row" htmlFor={id} title={title}>
        {label || description ? (
          <span className="console-switch__copy">
            {label ? <span className="console-switch__label">{label}</span> : null}
            {description ? (
              <span className="console-switch__description" id={descriptionId}>
                {description}
              </span>
            ) : null}
          </span>
        ) : null}
        <input
          {...switchAttribute}
          aria-busy={busy || undefined}
          aria-describedby={descriptionId}
          aria-label={ariaLabel}
          checked={checked}
          className="console-switch__input"
          disabled={disabled || busy}
          id={id}
          name={name}
          onChange={(event) => {
            const nextChecked = event.currentTarget.checked;
            onChange(nextChecked);
          }}
          role="switch"
          type="checkbox"
        />
      </label>
    </div>
  );
}
