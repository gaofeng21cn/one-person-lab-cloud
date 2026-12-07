import { Mail, RefreshCw, Trash2 } from "lucide-react";
import { useCallback, useEffect, useId, useState, type FormEvent } from "react";

import type { OpenAPINotificationEmailState } from "../../api/dtos.ts";
import {
  confirmNotificationEmailVerification,
  deleteNotificationEmail,
  formatNotificationEmailError,
  getNotificationEmail,
  startNotificationEmailVerification
} from "../../api/notification-email-api.ts";
import { formatDate } from "../../console-model.ts";
import { Badge, Button } from "../ui/index.ts";

export interface AccountNotificationEmailSectionProps {
  csrfToken: string;
  onFlash: (text: string, tone?: "good" | "danger") => void;
}

export function AccountNotificationEmailSection({
  csrfToken,
  onFlash
}: AccountNotificationEmailSectionProps) {
  const emailInputId = useId();
  const codeInputId = useId();

  const [state, setState] = useState<OpenAPINotificationEmailState | null>(null);
  const [loading, setLoading] = useState(true);
  const [sending, setSending] = useState(false);
  const [verifying, setVerifying] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [editing, setEditing] = useState(false);
  const [emailInput, setEmailInput] = useState("");
  const [codeInput, setCodeInput] = useState("");
  const [error, setError] = useState("");

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError("");
    try {
      const next = await getNotificationEmail(signal);
      if (signal?.aborted) return;
      setState(next);
      if (next.pendingEmail) {
        setEmailInput(next.pendingEmail);
      }
    } catch (err) {
      if (signal?.aborted) return;
      setError(formatNotificationEmailError(err));
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const ac = new AbortController();
    void load(ac.signal);
    return () => ac.abort();
  }, [load]);

  const busy = sending || verifying || removing;
  const mailerConfigured = Boolean(state?.mailerConfigured);
  const isVerified = Boolean(state?.verified && state.email);
  const pendingEmail = state?.pendingEmail?.trim() || "";
  const showEmailForm = !loading && (!isVerified || editing);

  const handleStart = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!csrfToken || busy) return;
    setSending(true);
    setError("");
    try {
      const next = await startNotificationEmailVerification(emailInput, csrfToken);
      setState(next);
      setCodeInput("");
      setEditing(false);
      onFlash(`已向 ${next.pendingEmail} 发送 6 位验证码`, "good");
    } catch (err) {
      setError(formatNotificationEmailError(err));
    } finally {
      setSending(false);
    }
  };

  const handleResend = async () => {
    const target = (pendingEmail || emailInput).trim();
    if (!target || !csrfToken || busy) return;
    setSending(true);
    setError("");
    try {
      const next = await startNotificationEmailVerification(target, csrfToken);
      setState(next);
      setCodeInput("");
      onFlash(`已重新发送验证码至 ${next.pendingEmail}`, "good");
    } catch (err) {
      setError(formatNotificationEmailError(err));
    } finally {
      setSending(false);
    }
  };

  const handleVerify = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!csrfToken || busy) return;
    setVerifying(true);
    setError("");
    try {
      const next = await confirmNotificationEmailVerification(codeInput, csrfToken);
      setState(next);
      setCodeInput("");
      setEditing(false);
      onFlash(`已验证并绑定通知邮箱 ${next.email}`, "good");
    } catch (err) {
      setError(formatNotificationEmailError(err));
    } finally {
      setVerifying(false);
    }
  };

  const handleDelete = async () => {
    if (!csrfToken || busy) return;
    setRemoving(true);
    setError("");
    try {
      await deleteNotificationEmail(csrfToken);
      setState((prev) => ({
        email: "",
        verified: false,
        pendingEmail: "",
        mailerConfigured: prev?.mailerConfigured ?? true
      }));
      setCodeInput("");
      setEmailInput("");
      setEditing(false);
      onFlash("已解绑通知邮箱", "good");
    } catch (err) {
      setError(formatNotificationEmailError(err));
    } finally {
      setRemoving(false);
    }
  };

  let badgeColor: "success" | "info" | "secondary" = "secondary";
  let badgeLabel = "未绑定";
  if (loading) {
    badgeLabel = "读取中";
  } else if (pendingEmail) {
    badgeColor = "info";
    badgeLabel = "待验证";
  } else if (isVerified) {
    badgeColor = "success";
    badgeLabel = "已验证";
  }

  return (
    <section aria-label="通知邮箱管理" className="account-notif-email">
      <div className="account-notif-email__head">
        <strong className="account-notif-email__heading"><Mail aria-hidden size={15} />通知邮箱（Alerts）</strong>
        <Badge color={badgeColor}>{badgeLabel}</Badge>
      </div>

      {!loading && !mailerConfigured ? (
        <p className="account-notif-email__hint">
          当前实例尚未配置邮件发信服务（SMTP），暂不可绑定新通知邮箱；配置完成前不会影响账号正常登录。
        </p>
      ) : (
        <p className="account-notif-email__hint">
          绑定并验证真实可收信的邮箱后，接入 OPL Cloud 登录的服务将自动带出该地址用于接收告警与系统通知。
        </p>
      )}

      {error ? <p className="account-notif-email__error" role="alert">{error}</p> : null}

      {isVerified && state ? (
        <div className="account-notif-email__item account-notif-email__bound">
          <div className="account-notif-email__meta">
            <div className="account-notif-email__title">
              <span>{state.email}</span>
              <Badge color="success">已验证</Badge>
            </div>
            <small>
              {state.verifiedAt ? `验证时间 ${formatDate(state.verifiedAt, true)}` : "已可用于 OIDC 下发"}
            </small>
          </div>
          <div className="account-notif-email__actions">
            {mailerConfigured ? (
              <Button
                disabled={busy || !csrfToken}
                onClick={() => {
                  setEditing((prev) => !prev);
                  setEmailInput(state.email);
                  setError("");
                }}
                size="sm"
                variant="outline"
              >
                {editing ? "取消更换" : "更换邮箱"}
              </Button>
            ) : null}
            <Button
              aria-label={`解绑通知邮箱 ${state.email}`}
              busy={removing}
              disabled={busy || !csrfToken}
              onClick={() => void handleDelete()}
              size="sm"
              variant="ghost"
            >
              <Trash2 aria-hidden size={14} />解绑
            </Button>
          </div>
        </div>
      ) : null}

      {pendingEmail ? (
        <form className="account-notif-email__verify" onSubmit={handleVerify}>
          <p className="account-notif-email__hint">
            已向 <strong>{pendingEmail}</strong> 发送 6 位验证码
            {state?.pendingExpiresAt ? `（有效期至 ${formatDate(state.pendingExpiresAt, true)}）` : ""}。
          </p>
          <div className="account-notif-email__field">
            <label className="account-notif-email__label" htmlFor={codeInputId}>6 位邮箱验证码</label>
            <div className="account-notif-email__form">
              <input
                aria-label="6 位邮箱验证码"
                autoComplete="one-time-code"
                className="console-input account-notif-email__input account-notif-email__code-input"
                id={codeInputId}
                inputMode="numeric"
                maxLength={6}
                onChange={(event) => setCodeInput(event.currentTarget.value.replace(/\D+/g, "").slice(0, 6))}
                pattern="[0-9]{6}"
                placeholder="输入 6 位数字验证码"
                required
                type="text"
                value={codeInput}
              />
              <Button busy={verifying} disabled={busy || codeInput.length !== 6 || !csrfToken} size="sm" type="submit">
                确认验证
              </Button>
              <Button
                busy={sending}
                disabled={busy || !mailerConfigured || !csrfToken}
                onClick={() => void handleResend()}
                size="sm"
                variant="outline"
              >
                <RefreshCw aria-hidden size={13} />重发
              </Button>
            </div>
          </div>
        </form>
      ) : null}

      {showEmailForm && mailerConfigured ? (
        <form className="account-notif-email__start" onSubmit={handleStart}>
          <label className="account-notif-email__label" htmlFor={emailInputId}>
            {isVerified ? "新通知邮箱地址" : "接收通知的邮箱地址"}
          </label>
          <div className="account-notif-email__form">
            <input
              autoCapitalize="none"
              autoComplete="email"
              autoCorrect="off"
              className="console-input account-notif-email__input"
              id={emailInputId}
              maxLength={254}
              onChange={(event) => setEmailInput(event.currentTarget.value)}
              placeholder="name@example.com"
              required
              spellCheck={false}
              type="email"
              value={emailInput}
            />
            <Button busy={sending} disabled={busy || !emailInput.trim() || !csrfToken} size="sm" type="submit" variant="outline">
              发送验证码
            </Button>
          </div>
        </form>
      ) : null}
    </section>
  );
}
