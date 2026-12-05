import { Select as AppsSelect, type Option } from "@openai/apps-sdk-ui/components/Select";
import { ChevronDown } from "lucide-react";
import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";

export interface SelectOption extends Option {
  value: string;
}

export interface SelectProps {
  value: string;
  options: SelectOption[];
  onChange: (value: string) => void;
  ariaLabel?: string;
  block?: boolean;
  label?: ReactNode;
  description?: ReactNode;
  error?: ReactNode;
  disabled?: boolean;
  id?: string;
  name?: string;
  placeholder?: string;
  "aria-label"?: string;
}

export function Select({
  ariaLabel,
  block = true,
  label,
  description,
  error,
  id: suppliedId,
  onChange,
  options,
  value,
  disabled,
  name,
  placeholder,
  "aria-label": ariaLabelProp,
  ...props
}: SelectProps) {
  const effectiveAriaLabel = ariaLabelProp ?? ariaLabel;
  const generatedId = useId();
  const id = suppliedId || generatedId;
  const rootRef = useRef<HTMLDivElement | null>(null);
  const [inTopLayerDialog, setInTopLayerDialog] = useState(false);

  useLayoutEffect(() => {
    setInTopLayerDialog(Boolean(rootRef.current?.closest("dialog")));
  }, []);

  return (
    <div className="console-field" data-select-block={block ? "true" : "false"} ref={rootRef}>
      {label ? <label className="console-field__label" htmlFor={id}>{label}</label> : null}
      {inTopLayerDialog ? (
        <div
          aria-invalid={Boolean(error)}
          className="console-select console-select--native"
          data-block={block ? "true" : "false"}
          data-invalid={Boolean(error)}
        >
          <select
            aria-invalid={Boolean(error) || undefined}
            aria-label={effectiveAriaLabel}
            className="console-native-select console-native-select--custom"
            disabled={disabled}
            id={id}
            name={name}
            onChange={(event) => onChange(event.currentTarget.value)}
            value={value}
          >
            {placeholder && !options.some((opt) => opt.value === value) ? (
              <option disabled value="">
                {placeholder}
              </option>
            ) : null}
            {options.map((option) => (
              <option disabled={option.disabled} key={option.value} value={option.value}>
                {option.label}
              </option>
            ))}
          </select>
          <ChevronDown aria-hidden className="ui-select__icon" size={16} />
        </div>
      ) : (
        <div aria-invalid={Boolean(error)} className="console-select" data-block={block ? "true" : "false"} data-invalid={Boolean(error)}>
          <AppsSelect
            {...props}
            {...(effectiveAriaLabel ? { "aria-label": effectiveAriaLabel } : {})}
            block={block}
            disabled={disabled}
            id={id}
            name={name}
            onChange={(option) => onChange(option.value)}
            options={options}
            pill={false}
            placeholder={placeholder}
            value={value}
          />
        </div>
      )}
      {description ? <span className="console-field__description">{description}</span> : null}
      {error ? <span className="console-field__error">{error}</span> : null}
    </div>
  );
}
