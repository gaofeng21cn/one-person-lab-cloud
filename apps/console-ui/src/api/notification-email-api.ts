import { deleteJson, getJson, postJson, type ApiError } from "./console-api.ts";
import type { OpenAPINotificationEmailState } from "./dtos.ts";

export function formatNotificationEmailError(error: unknown): string {
  const err = error as ApiError | undefined;
  const payload = (err?.payload && typeof err.payload === "object")
    ? err.payload as { error?: string; message?: string; safeMessage?: string }
    : {};
  const code = String(payload.error || "").trim();
  const message = String(payload.safeMessage || payload.message || (error instanceof Error ? error.message : "") || "").trim();

  if (code === "notification_email_mailer_unconfigured" || message.includes("notification_email_mailer_unconfigured")) {
    return "当前实例尚未配置验证邮件发信服务（SMTP），请联系管理员配置后重试。";
  }
  if (code === "verification_code_expired" || message.toLowerCase().includes("expired")) {
    return "验证码已过期，请重新发送验证码。";
  }
  if (message.includes("attempt limit exceeded")) {
    return "验证码错误次数过多，请重新获取新的验证码。";
  }
  if (message.includes("invalid verification code")) {
    return "验证码不正确，请核对邮件中的 6 位数字后重试。";
  }
  if (err?.status === 429 || code === "rate_limited") {
    return "发送或尝试过于频繁，请稍候 30 秒再试。";
  }
  if (err?.status === 400 || message.includes("valid email address")) {
    return message.includes("6-digit") ? "请输入完整的 6 位数字验证码。" : "请输入有效的邮箱地址。";
  }
  return message || "通知邮箱操作失败，请稍后重试。";
}

export async function getNotificationEmail(signal?: AbortSignal): Promise<OpenAPINotificationEmailState> {
  return getJson<OpenAPINotificationEmailState>("/api/v2/auth/notification-email", { signal });
}

export async function startNotificationEmailVerification(
  email: string,
  csrfToken: string
): Promise<OpenAPINotificationEmailState> {
  return postJson<OpenAPINotificationEmailState>(
    "/api/v2/auth/notification-email/start",
    { email: email.trim() },
    csrfToken
  );
}

export async function confirmNotificationEmailVerification(
  code: string,
  csrfToken: string
): Promise<OpenAPINotificationEmailState> {
  return postJson<OpenAPINotificationEmailState>(
    "/api/v2/auth/notification-email/verify",
    { code: code.trim() },
    csrfToken
  );
}

export async function deleteNotificationEmail(csrfToken: string): Promise<void> {
  await deleteJson<void>("/api/v2/auth/notification-email", csrfToken);
}
