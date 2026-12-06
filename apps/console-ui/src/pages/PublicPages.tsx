import {
  AlertCircle,
  ArrowLeft,
  ArrowRight,
  Cloud,
  Eye,
  EyeOff,
  KeyRound,
  LockKeyhole,
  ReceiptText,
  RefreshCw
} from "lucide-react";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";

import { authenticateWithPasskey, getPasskeyCapabilities } from "../api/passkey-api.ts";

import type { ConsoleController } from "../app/use-console-controller.ts";
import { Button } from "../components/ui/index.ts";
import "./public-pages.css";

function PublicBrand({ controller, target = "/" }: { controller?: ConsoleController; target?: string }) {
  return (
    <a
      className="brand"
      href={target}
      onClick={(event) => {
        if (!controller) return;
        event.preventDefault();
        controller.navigate(target);
      }}
    >
      <img alt="OPL Cloud" src="/opl-app-icon.png" />
      <strong>OPL Cloud</strong>
    </a>
  );
}

export function PublicHome({ controller }: { controller: ConsoleController }) {
  const loginTarget = (() => {
    if (typeof window === "undefined") return "/login";
    const returnTo = new URLSearchParams(window.location.search).get("return_to");
    return returnTo ? `/login?return_to=${encodeURIComponent(returnTo)}` : "/login";
  })();

  return (
    <div className="access-page">
      <header className="public-nav-wrap">
        <nav aria-label="公共导航" className="public-nav">
          <PublicBrand controller={controller} />
          <div className="public-nav-actions">
            <Button onClick={() => controller.navigate(loginTarget)} size="sm" variant="outline">登录</Button>
          </div>
        </nav>
      </header>

      <main className="access-main">
        <section aria-labelledby="home-heading" className="access-hero">
          <h1 className="access-hero__title" id="home-heading">
            让 <span className="nowrap-brand">One Person Lab</span> 在云端持续运行
          </h1>
          <p className="access-lede">统一管理 AI API 密钥与实际用量、云端工作空间及账户余额明细。</p>
          <div className="access-actions">
            <Button color="primary" onClick={() => controller.navigate(loginTarget)} size="lg">
              登录 OPL Cloud<ArrowRight aria-hidden size={16} />
            </Button>
          </div>
        </section>

        <figure className="access-showcase">
          <img
            alt="OPL Cloud 把本地项目、在线工作空间、AI 接入与账单连接为一条工作链"
            decoding="async"
            height={853}
            src="/opl-cloud-overview.jpg"
            width={1280}
          />
          <figcaption className="access-showcase__caption">工作空间 · OPL Gateway · 账户余额与账单</figcaption>
        </figure>

        <section aria-labelledby="home-capabilities-heading" className="access-features-section">
          <h2 id="home-capabilities-heading">核心能力</h2>
          <ul aria-label="产品能力" className="access-features">
            <li className="access-feature-row">
              <div className="access-feature-row__title">
                <KeyRound aria-hidden size={18} />
                <strong>OPL Gateway 与 AI API</strong>
              </div>
              <p className="access-feature-row__desc">统一签发和管理 API 密钥，实时掌握本月实际消费、速率配额与调用明细。</p>
            </li>
            <li className="access-feature-row">
              <div className="access-feature-row__title">
                <Cloud aria-hidden size={18} />
                <strong>在线工作空间</strong>
              </div>
              <p className="access-feature-row__desc">按需创建、启停并访问云端工作空间，支持一键连接智能体运行环境与桌面端工具。</p>
            </li>
            <li className="access-feature-row">
              <div className="access-feature-row__title">
                <ReceiptText aria-hidden size={18} />
                <strong>统一余额与账单</strong>
              </div>
              <p className="access-feature-row__desc">查看可用余额、网关余额变动与 API 消费明细。已开通工作空间的账户还可查看订阅与续费。</p>
            </li>
          </ul>
        </section>
      </main>

      <footer className="public-footer">
        <div className="public-footer__inner">
          <span><strong>OPL Cloud</strong> · 云端工作空间与 AI API 统一控制台</span>
          <span>面向已开通账户开放使用，如需开通请联系平台管理员</span>
        </div>
      </footer>
    </div>
  );
}

export function LoginPage({ controller }: { controller: ConsoleController }) {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [rememberMe, setRememberMe] = useState(true);
  const [passkeySupported, setPasskeySupported] = useState(() => (
    typeof window !== "undefined" && Boolean(window.isSecureContext) && typeof PublicKeyCredential !== "undefined"
  ));
  const conditionalAbortRef = useRef<AbortController | null>(null);
  const rememberMeRef = useRef(rememberMe);
  const controllerRef = useRef(controller);
  rememberMeRef.current = rememberMe;
  controllerRef.current = controller;

  const armConditionalPasskey = useCallback(async (signalGuard: { cancelled: boolean }) => {
    const caps = await getPasskeyCapabilities();
    if (signalGuard.cancelled) return;
    setPasskeySupported(caps.supported);
    if (!caps.supported || !caps.conditionalGet) return;
    conditionalAbortRef.current?.abort();
    const ac = new AbortController();
    conditionalAbortRef.current = ac;
    try {
      const result = await authenticateWithPasskey({
        conditional: true,
        rememberMe: rememberMeRef.current,
        signal: ac.signal
      });
      if (!signalGuard.cancelled && result.status === "session") {
        controllerRef.current.completePasskeySession(result.session);
      }
    } catch {
      // Conditional autofill errors stay silent until user triggers explicit passkey login.
    }
  }, []);

  useEffect(() => {
    const guard = { cancelled: false };
    void armConditionalPasskey(guard);
    return () => {
      guard.cancelled = true;
      conditionalAbortRef.current?.abort();
      conditionalAbortRef.current = null;
    };
  }, [armConditionalPasskey]);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (email.trim() && password) {
      conditionalAbortRef.current?.abort();
      conditionalAbortRef.current = null;
      void controllerRef.current.submitLogin(email.trim(), password, rememberMe);
    }
  };

  const triggerPasskeyLogin = async () => {
    conditionalAbortRef.current?.abort();
    conditionalAbortRef.current = null;
    await controllerRef.current.submitPasskeyLogin(rememberMe);
  };

  return (
    <main className="login-page">
      <aside aria-label="OPL Cloud 平台概览" className="login-showcase">
        <div className="login-showcase__top">
          <PublicBrand controller={controller} />
          <button className="login-back-link" onClick={() => controller.navigate("/")} type="button">
            <ArrowLeft aria-hidden size={15} />返回
          </button>
        </div>

        <div className="login-showcase__main">
          <div className="login-showcase__copy">
            <h2>让 <span className="nowrap-brand">One Person Lab</span> 在云端持续运行</h2>
            <p>一个统一控制台，连接 OPL Gateway API 接入、在线工作空间管理与账单结算。</p>
          </div>

          <ul className="login-capabilities">
            <li>
              <strong>OPL Gateway 与 AI API</strong>
              <small>查看可用余额、管理 API 密钥与调用消费明细</small>
            </li>
            <li>
              <strong>在线工作空间</strong>
              <small>云端按需交付、模型配置与运行入口统一管理</small>
            </li>
            <li>
              <strong>余额与消费台账</strong>
              <small>查看余额变动、API 消费与已开通的工作空间订阅</small>
            </li>
          </ul>
        </div>

        <footer className="login-showcase__foot">OPL Cloud · 云端工作空间与 AI API 控制台</footer>
      </aside>

      <section aria-labelledby="login-heading" className="login-stage">
        <div className="login-mobile-bar">
          <button className="login-back-link" onClick={() => controller.navigate("/")} type="button">
            <ArrowLeft aria-hidden size={15} />返回
          </button>
          <PublicBrand controller={controller} />
        </div>

        <div className="login-card">
          <div className="login-card__head">
            <h1 id="login-heading">登录 OPL Cloud</h1>
            <p>使用你的 OPL Cloud 账户邮箱与密码登录，或使用已绑定的通行密钥免密登录。</p>
          </div>

          <form className="login-form" onSubmit={submit}>
            <div className="login-field">
              <label htmlFor="login-email">邮箱</label>
              <input
                aria-describedby="login-heading"
                autoCapitalize="none"
                autoComplete="username webauthn"
                autoCorrect="off"
                autoFocus
                className="login-input"
                enterKeyHint="next"
                id="login-email"
                inputMode="email"
                name="email"
                onChange={(event) => setEmail(event.currentTarget.value)}
                placeholder="name@example.com"
                required
                spellCheck={false}
                type="email"
                value={email}
              />
            </div>

            <div className="login-field">
              <label htmlFor="login-password">密码</label>
              <div className="login-password-wrap">
                <input
                  autoComplete="current-password"
                  className="login-input login-input--password"
                  enterKeyHint="done"
                  id="login-password"
                  name="password"
                  onChange={(event) => setPassword(event.currentTarget.value)}
                  placeholder="请输入密码"
                  required
                  type={showPassword ? "text" : "password"}
                  value={password}
                />
                <button
                  aria-label={showPassword ? "隐藏明文" : "显示明文"}
                  aria-pressed={showPassword}
                  className="login-password-toggle"
                  onClick={() => setShowPassword((visible) => !visible)}
                  title={showPassword ? "隐藏明文" : "显示明文"}
                  type="button"
                >
                  {showPassword ? <EyeOff aria-hidden size={16} /> : <Eye aria-hidden size={16} />}
                </button>
              </div>
            </div>

            <label className="login-remember">
              <input
                checked={rememberMe}
                onChange={(event) => setRememberMe(event.currentTarget.checked)}
                type="checkbox"
              />
              <span>保持登录（30 天）</span>
            </label>

            {controller.authError ? (
              <div className="login-error" role="alert">
                <AlertCircle aria-hidden size={16} />
                <span>{controller.authError}</span>
              </div>
            ) : null}

            <Button block busy={controller.authStatus === "checking"} color="primary" size="lg" type="submit">登录</Button>
          </form>

          {passkeySupported ? (
            <div className="login-passkey-section">
              <div className="login-divider" role="separator"><span>或</span></div>
              <Button
                block
                busy={controller.authStatus === "checking"}
                onClick={() => void triggerPasskeyLogin()}
                size="lg"
                type="button"
                variant="outline"
              >
                <KeyRound aria-hidden size={16} />使用通行密钥免密登录
              </Button>
            </div>
          ) : null}

          <p className="login-footnote">如需开通新账户、申请工作空间或重置密码，请联系平台管理员。</p>
        </div>
      </section>
    </main>
  );
}

export function SessionRecovery({ controller }: { controller: ConsoleController }) {
  const failed = controller.authStatus === "error";
  return (
    <main className="message-page">
      <section className="status-card">
        <span className={`status-card__icon ${failed ? "status-card__icon--danger" : ""}`} aria-hidden="true">
          {failed ? <AlertCircle size={22} /> : <span className="spinner" />}
        </span>
        <h1>{failed ? "无法恢复登录" : "正在恢复登录"}</h1>
        <p>{failed ? controller.authError || "身份服务暂不可用。" : "正在确认当前登录状态…"}</p>
        {failed ? <Button color="primary" onClick={() => controller.navigate("/login")}>重新登录</Button> : null}
      </section>
    </main>
  );
}

export function LogoutRecovery({ controller }: { controller: ConsoleController }) {
  const unconfirmed = controller.authStatus === "logout_unconfirmed";
  return (
    <main className="message-page" data-auth-state={controller.authStatus}>
      <section className="status-card">
        <span className={`status-card__icon ${unconfirmed ? "status-card__icon--warning" : ""}`} aria-hidden="true">
          {unconfirmed ? <AlertCircle size={22} /> : <span className="spinner" />}
        </span>
        <h1>{unconfirmed ? "退出未确认" : "正在安全退出"}</h1>
        <p>{unconfirmed ? controller.authError : "正在确认退出登录…"}</p>
        {unconfirmed ? <Button color="primary" onClick={() => void controller.signOut()}><RefreshCw aria-hidden size={16} />重试退出</Button> : null}
      </section>
    </main>
  );
}

export function ForbiddenPage({ controller }: { controller: ConsoleController }) {
  return (
    <main className="message-page">
      <section className="status-card">
        <span className="status-card__icon" aria-hidden="true"><LockKeyhole size={22} /></span>
        <h1>无权访问</h1>
        <p>当前账户没有管理权限。</p>
        <Button color="primary" onClick={() => controller.navigate("/console/overview")}>返回概览</Button>
      </section>
    </main>
  );
}

export function NotFoundPage({ controller }: { controller: ConsoleController }) {
  return (
    <main className="message-page">
      <section className="status-card">
        <span className="status-card__icon" aria-hidden="true"><Cloud size={22} /></span>
        <h1>页面不存在</h1>
        <p>你访问的页面不存在或暂未开放。</p>
        <Button color="primary" onClick={() => controller.navigate(controller.session ? "/console/overview" : "/")}>返回</Button>
      </section>
    </main>
  );
}
