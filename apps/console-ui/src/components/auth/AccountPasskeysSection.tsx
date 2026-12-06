import { KeyRound, Plus, Trash2 } from "lucide-react";
import { useCallback, useEffect, useState, type FormEvent } from "react";

import type { OpenAPIPasskeyCredential } from "../../api/dtos.ts";
import {
  deletePasskey,
  getPasskeyCapabilities,
  listPasskeys,
  registerPasskey,
  type PasskeyCapabilities
} from "../../api/passkey-api.ts";
import { customerSafeMessage } from "../../api/console-api.ts";
import { formatDate } from "../../console-model.ts";
import { Badge, Button } from "../ui/index.ts";

export interface AccountPasskeysSectionProps {
  csrfToken: string;
  onFlash: (text: string, tone?: "good" | "danger") => void;
}

export function AccountPasskeysSection({ csrfToken, onFlash }: AccountPasskeysSectionProps) {
  const [capabilities, setCapabilities] = useState<PasskeyCapabilities | null>(null);
  const [enabled, setEnabled] = useState(true);
  const [rpId, setRpId] = useState("");
  const [userHandle, setUserHandle] = useState("");
  const [items, setItems] = useState<OpenAPIPasskeyCredential[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [deletingId, setDeletingId] = useState("");
  const [labelInput, setLabelInput] = useState("");
  const [error, setError] = useState("");

  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError("");
    try {
      const [caps, res] = await Promise.all([
        getPasskeyCapabilities(),
        listPasskeys(signal)
      ]);
      if (signal?.aborted) return;
      setCapabilities(caps);
      setEnabled(Boolean(res.enabled));
      setRpId(res.rpId || "");
      setUserHandle(res.userHandle || "");
      setItems(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      if (signal?.aborted) return;
      setError(err instanceof Error ? err.message : customerSafeMessage(err));
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const ac = new AbortController();
    void load(ac.signal);
    return () => ac.abort();
  }, [load]);

  const handleRegister = async (event: FormEvent) => {
    event.preventDefault();
    if (busy || !csrfToken) return;
    setBusy(true);
    setError("");
    try {
      const created = await registerPasskey(csrfToken, labelInput);
      if (!created) return;
      setItems((prev) => [created, ...prev.filter((entry) => entry.id !== created.id)]);
      setLabelInput("");
      onFlash("已绑定通行密钥，下次登录可直接免密验证。");
    } catch (err) {
      const message = err instanceof Error ? err.message : "添加通行密钥失败";
      setError(message);
      onFlash(message, "danger");
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (item: OpenAPIPasskeyCredential) => {
    if (deletingId || busy || !csrfToken) return;
    setDeletingId(item.id);
    setError("");
    try {
      const remainingCredentialIds = items
        .filter((entry) => entry.id !== item.id)
        .map((entry) => entry.credentialId);
      await deletePasskey(item.id, csrfToken, {
        rpId,
        userHandle,
        remainingCredentialIds
      });
      setItems((prev) => prev.filter((entry) => entry.id !== item.id));
      onFlash(`已移除通行密钥「${item.label || "通行密钥"}」`);
    } catch (err) {
      const message = err instanceof Error ? err.message : "移除通行密钥失败";
      setError(message);
      onFlash(message, "danger");
    } finally {
      setDeletingId("");
    }
  };

  const canRegister = Boolean(capabilities?.supported && enabled && csrfToken);

  return (
    <section aria-label="通行密钥管理" className="account-passkeys">
      <div className="account-passkeys__head">
        <strong><KeyRound aria-hidden size={15} />通行密钥（Passkey）</strong>
        <Badge color={items.length > 0 ? "success" : "secondary"}>
          {loading ? "读取中" : `${items.length} 个已绑定`}
        </Badge>
      </div>

      {!loading && capabilities && !capabilities.secureContext ? (
        <p className="account-passkeys__hint">需通过 HTTPS 访问才可注册或使用通行密钥免密登录。</p>
      ) : null}
      {!loading && capabilities?.secureContext && (!capabilities.supported || !enabled) ? (
        <p className="account-passkeys__hint">
          {!enabled ? "当前实例尚未启用服务端通行密钥功能。" : "当前浏览器或环境不支持 WebAuthn 通行密钥注册。"}
        </p>
      ) : null}
      {error ? <p className="account-passkeys__error" role="alert">{error}</p> : null}

      {items.length > 0 ? (
        <ul className="account-passkeys__list">
          {items.map((item) => (
            <li className="account-passkeys__item" key={item.id}>
              <div className="account-passkeys__meta">
                <div className="account-passkeys__title">
                  <span>{item.label || "通行密钥"}</span>
                  <Badge color="secondary">{item.deviceType === "multiDevice" ? "可同步" : "本机设备"}</Badge>
                  {item.backedUp ? <Badge color="info">已备份</Badge> : null}
                </div>
                <small>
                  创建于 {formatDate(item.createdAt, true)}
                  {item.lastUsedAt ? ` · 最近使用 ${formatDate(item.lastUsedAt, true)}` : " · 尚未使用"}
                </small>
              </div>
              <Button
                aria-label={`移除通行密钥 ${item.label || item.id}`}
                busy={deletingId === item.id}
                disabled={Boolean(deletingId || busy)}
                onClick={() => void handleDelete(item)}
                size="sm"
                variant="ghost"
              >
                <Trash2 aria-hidden size={14} />移除
              </Button>
            </li>
          ))}
        </ul>
      ) : !loading && canRegister ? (
        <p className="account-passkeys__hint">绑定设备指纹、Face ID 或跨设备通行密钥后，下次可直接免密登录（桌面端支持通过扫码确认）。</p>
      ) : null}

      {canRegister ? (
        <form className="account-passkeys__form" onSubmit={handleRegister}>
          <input
            aria-label="新通行密钥名称"
            className="console-input account-passkeys__input"
            maxLength={80}
            onChange={(event) => setLabelInput(event.currentTarget.value)}
            placeholder="设备备注（如 MacBook Touch ID）"
            type="text"
            value={labelInput}
          />
          <Button busy={busy} disabled={busy || Boolean(deletingId)} size="sm" type="submit" variant="outline">
            <Plus aria-hidden size={14} />添加通行密钥
          </Button>
        </form>
      ) : null}
    </section>
  );
}
