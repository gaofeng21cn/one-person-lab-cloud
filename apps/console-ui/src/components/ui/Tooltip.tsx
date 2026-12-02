import { Tooltip as AppsTooltip, type TooltipProps } from "@openai/apps-sdk-ui/components/Tooltip";

export type { TooltipProps };

export function Tooltip({
  contentClassName,
  interactive = true,
  sideOffset = 8,
  ...props
}: TooltipProps) {
  return (
    <AppsTooltip
      {...props}
      contentClassName={contentClassName ? `console-tooltip ${contentClassName}` : "console-tooltip"}
      interactive={interactive}
      sideOffset={sideOffset}
    />
  );
}
