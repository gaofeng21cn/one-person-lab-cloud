import {
  AlertCircle,
  ArrowLeft,
  ArrowRight,
  Check,
  Cloud,
  Eye,
  EyeOff,
  FileCheck2,
  KeyRound,
  Laptop,
  LockKeyhole,
  ReceiptText,
  RefreshCw,
  ShieldCheck,
  Sparkles
} from "lucide-react";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";

import { authenticateWithPasskey, getPasskeyCapabilities } from "../api/passkey-api.ts";

import type { ConsoleController } from "../app/use-console-controller.ts";
import { OplAppSwitcher, OplBrandLockup, OplThemeToggle } from "../components/brand/OplBrandChrome.tsx";
import { Button } from "../components/ui/index.ts";
import { HomeArchitectureShowcase } from "./HomeArchitectureShowcase.tsx";
import "./public-pages.css";

function PublicBrand({ controller, target = "/" }: { controller?: ConsoleController; target?: string }) {
  return (
    <div className="opl-brand-anchor">
      <OplAppSwitcher current="cloud" />
      <OplBrandLockup controller={controller} target={target} />
    </div>
  );
}

export function PublicHome({ controller }: { controller: ConsoleController }) {
  const loginTarget = (() => {
    if (typeof window === "undefined") return "/login";
    const returnTo = new URLSearchParams(window.location.search).get("return_to");
    return returnTo ? `/login?return_to=${encodeURIComponent(returnTo)}` : "/login";
  })();

  const scrollToCapabilities = () => {
    if (typeof document === "undefined") return;
    document.getElementById("home-capabilities-heading")?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  return (
    <div className="access-page">
      <header className="public-nav-wrap">
        <nav aria-label="公共导航" className="public-nav">
          <PublicBrand controller={controller} />
          <div className="public-nav-actions">
            <a className="public-nav-link" href="#home-capabilities-heading">核心能力</a>
            <a className="public-nav-link" href="#home-trust-heading">安全与隔离</a>
            <OplThemeToggle />
            <Button onClick={() => controller.navigate(loginTarget)} size="sm" variant="outline">登录</Button>
          </div>
        </nav>
      </header>

      <main className="access-main">
        <section aria-labelledby="home-heading" className="access-hero">
          <p className="access-eyebrow">
            <span aria-hidden="true" className="access-eyebrow__dot" />
            <span>OPL Cloud · 云端工作空间与 AI API 统一控制台</span>
          </p>
          <h1 className="access-hero__title" id="home-heading">
            让 <span className="nowrap-brand">One Person Lab</span> 在云端持续运行
          </h1>
          <p className="access-lede">
            在一个精密控制台内按需交付隔离工作空间、统一签发多模型 API 密钥，并实时核对每一笔算力与调用消费。
          </p>
          <div className="access-actions">
            <Button color="primary" onClick={() => controller.navigate(loginTarget)} size="lg">
              登录 OPL Cloud<ArrowRight aria-hidden size={16} />
            </Button>
            <Button onClick={scrollToCapabilities} size="lg" type="button" variant="outline">
              了解核心能力
            </Button>
          </div>
          <p className="access-meta">
            支持邮箱密码与通行密钥（Passkey）免密登录 · 面向已开通账户开放
          </p>
        </section>

        <HomeArchitectureShowcase />

        <section aria-labelledby="home-capabilities-heading" className="access-features-section">
          <div className="access-section-head">
            <h2 id="home-capabilities-heading">核心能力</h2>
            <p>围绕科研与工程智能体日常运行打造的三项基础设施服务</p>
          </div>

          <ul aria-label="产品能力" className="access-features-grid">
            <li className="access-feature-card">
              <div className="access-feature-card__icon" aria-hidden="true">
                <KeyRound size={18} />
              </div>
              <div className="access-feature-card__body">
                <strong>OPL Gateway 与 AI API</strong>
                <p>统一签发和管理 API 密钥，按密钥独立配置速率与额度，实时掌握逐笔模型调用明细。</p>
              </div>
              <ul aria-label="OPL Gateway 特性" className="access-feature-points">
                <li><Check aria-hidden size={14} /><span>多密钥独立预算与一键吊销</span></li>
                <li><Check aria-hidden size={14} /><span>输入 / 输出 Token 与实际消费实时统计</span></li>
                <li><Check aria-hidden size={14} /><span>桌面端、CLI 与智能体环境即插即用</span></li>
              </ul>
            </li>

            <li className="access-feature-card">
              <div className="access-feature-card__icon" aria-hidden="true">
                <Cloud size={18} />
              </div>
              <div className="access-feature-card__body">
                <strong>在线工作空间</strong>
                <p>按需创建、启停并访问云端独立运行环境，支持官方 OPL 应用与自定义智能体在线热切换。</p>
              </div>
              <ul aria-label="在线工作空间特性" className="access-feature-points">
                <li><Check aria-hidden size={14} /><span>闲置关机热保留数据，降低常驻计算成本</span></li>
                <li><Check aria-hidden size={14} /><span>官方应用与自定义智能体包平滑升级与回退</span></li>
                <li><Check aria-hidden size={14} /><span>无缝衔接跨设备连接中继与本地设备授权</span></li>
              </ul>
            </li>

            <li className="access-feature-card">
              <div className="access-feature-card__icon" aria-hidden="true">
                <ReceiptText size={18} />
              </div>
              <div className="access-feature-card__body">
                <strong>统一余额与消费台账</strong>
                <p>将 API 调用支出与工作空间订阅整合在同一账户账本下，每一笔资金变动均提供可核验回执。</p>
              </div>
              <ul aria-label="统一余额与消费台账特性" className="access-feature-points">
                <li><Check aria-hidden size={14} /><span>可用余额、本月累计支出同屏直观对账</span></li>
                <li><Check aria-hidden size={14} /><span>已开通工作空间可随时管理订阅周期与续费</span></li>
                <li><Check aria-hidden size={14} /><span>完整的网关流水与费用记录随时备查</span></li>
              </ul>
            </li>
          </ul>
        </section>

        <section aria-labelledby="home-trust-heading" className="access-trust-section">
          <h2 className="sr-only" id="home-trust-heading">安全与治理保障</h2>
          <div className="access-trust-strip">
            <div className="access-trust-item">
              <ShieldCheck aria-hidden size={17} />
              <div>
                <strong>通行密钥免密鉴权</strong>
                <small>原生支持 WebAuthn Passkey 硬件级安全验证</small>
              </div>
            </div>
            <div className="access-trust-item">
              <Sparkles aria-hidden size={17} />
              <div>
                <strong>计算与存储边界隔离</strong>
                <small>工作空间运行环境、网络边界与持久化数据独立隔离</small>
              </div>
            </div>
            <div className="access-trust-item">
              <Laptop aria-hidden size={17} />
              <div>
                <strong>设备凭据精细管控</strong>
                <small>本地端连接凭据按设备独立签发，随时可在线撤销</small>
              </div>
            </div>
            <div className="access-trust-item">
              <FileCheck2 aria-hidden size={17} />
              <div>
                <strong>透明计量与对账回执</strong>
                <small>按实际调用与确认订单扣减，账目清晰可追溯</small>
              </div>
            </div>
          </div>
        </section>
      </main>

      <footer className="public-footer">
        <div className="public-footer__inner">
          <span><strong>OPL Cloud</strong> · 云端工作空间与 AI API 统一控制台</span>
          <span>面向已开通账户开放使用，如需开通账户或申请工作空间请联系平台管理员</span>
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
          <div className="login-top-actions">
            <OplThemeToggle />
            <button className="login-back-link" onClick={() => controller.navigate("/")} type="button">
              <ArrowLeft aria-hidden size={15} />返回
            </button>
          </div>
        </div>

        <div className="login-showcase__main">
          <div className="login-showcase__copy">
            <span className="login-showcase__eyebrow">
              <span aria-hidden="true" className="access-eyebrow__dot" />
              统一云端控制台
            </span>
            <h2>让 <span className="nowrap-brand">One Person Lab</span> 在云端持续运行</h2>
            <p>一个精密控制台，连接 OPL Gateway API 接入、在线工作空间按需交付与统一消费台账。</p>
          </div>

          <ul className="login-capabilities">
            <li>
              <strong>OPL Gateway 与 AI API</strong>
              <small>统一管理 API 密钥、独立预算配额与逐笔调用消费明细</small>
            </li>
            <li>
              <strong>在线工作空间</strong>
              <small>按需启停、热保留数据，支持官方应用与智能体平滑切换</small>
            </li>
            <li>
              <strong>余额与消费台账</strong>
              <small>同账本实时查看可用余额、网关流水与已开通的工作空间订阅</small>
            </li>
          </ul>
        </div>

        <footer className="login-showcase__foot">OPL Cloud · 云端工作空间与 AI API 控制台</footer>
      </aside>

      <section aria-labelledby="login-heading" className="login-stage">
        <div className="login-mobile-bar">
          <PublicBrand controller={controller} />
          <div className="login-top-actions">
            <OplThemeToggle />
            <button className="login-back-link" onClick={() => controller.navigate("/")} type="button">
              <ArrowLeft aria-hidden size={15} />返回
            </button>
          </div>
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
