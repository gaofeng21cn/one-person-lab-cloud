import { Alert as AppsAlert, type AlertProps as AppsAlertProps } from "@openai/apps-sdk-ui/components/Alert";

/**
 * Thin Alert wrapper adding the stable `.console-alert` hook for consistent panel spacing.
 */
export type AlertProps = AppsAlertProps;

export function Alert({ className, ...props }: AlertProps) {
  return <AppsAlert {...props} className={className ? `console-alert ${className}` : "console-alert"} />;
}
