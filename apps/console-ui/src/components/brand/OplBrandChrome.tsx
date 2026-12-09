import {
  Cloud,
  Globe,
  KeyRound,
  Mail,
  Monitor,
  Moon,
  Server,
  Sun
} from "lucide-react";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentType,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent
} from "react";
import { createPortal } from "react-dom";

import type { ConsoleController } from "../../app/use-console-controller.ts";
import "./opl-brand-chrome.css";

export type OplAppId =
  | "portal"
  | "cloud"
  | "gateway"
  | "remote"
  | "mailx"
  | "desk"
  | "netfleet"
  | "status";

export type OplExplicitTheme = "light" | "dark";

const OPL_THEME_STORAGE_KEY = "opl-theme";
const OPL_THEME_SYNC_EVENT = "opl-theme-change";

interface OplSuiteProduct {
  id: Exclude<OplAppId, "portal" | "status">;
  name: string;
  desc: string;
  subdomain: string;
  Icon: ComponentType<{ size?: number; "aria-hidden"?: boolean }>;
}

const OPL_SUITE_PRODUCTS: ReadonlyArray<OplSuiteProduct> = [
  { id: "cloud", name: "Cloud", desc: "云端空间", subdomain: "cloud", Icon: Cloud },
  { id: "gateway", name: "Gateway", desc: "模型网关", subdomain: "gateway", Icon: KeyRound },
  { id: "remote", name: "Link", desc: "跨设备工作台", subdomain: "link", Icon: Server },
  { id: "mailx", name: "MailX", desc: "智能邮箱", subdomain: "mailx", Icon: Mail },
  { id: "desk", name: "Desk", desc: "远程桌面", subdomain: "desk", Icon: Monitor },
  { id: "netfleet", name: "NetFleet", desc: "智能网络", subdomain: "netfleet", Icon: Globe }
];

export function resolveOplRootDomain(): string {
  if (typeof window === "undefined") return "medopl.com";
  const host = window.location.hostname.trim().toLowerCase();
  if (!host || host === "localhost" || host === "127.0.0.1" || host.endsWith(".localhost")) {
    return "medopl.com";
  }
  const parts = host.split(".");
  if (parts.length >= 3 && parts[0] === "cloud") {
    return parts.slice(1).join(".");
  }
  if (parts.length >= 2) {
    return parts.slice(-2).join(".");
  }
  return "medopl.com";
}

export function buildOplProductUrl(subdomain: string): string {
  return `https://${subdomain}.${resolveOplRootDomain()}`;
}

function readStoredOplTheme(): OplExplicitTheme | null {
  if (typeof window === "undefined") return null;
  try {
    const direct = localStorage.getItem(OPL_THEME_STORAGE_KEY);
    if (direct === "light" || direct === "dark") return direct;
    const legacy = localStorage.getItem("color-scheme");
    if (legacy === "light" || legacy === "dark") {
      localStorage.setItem(OPL_THEME_STORAGE_KEY, legacy);
      return legacy;
    }
  } catch {
    // Ignore storage restrictions.
  }
  return null;
}

function resolveEffectiveOplTheme(stored: OplExplicitTheme | null): OplExplicitTheme {
  if (stored === "light" || stored === "dark") return stored;
  if (typeof window !== "undefined" && window.matchMedia?.("(prefers-color-scheme: dark)").matches) {
    return "dark";
  }
  return "light";
}

function applyDocumentOplTheme(stored: OplExplicitTheme | null): OplExplicitTheme {
  const effective = resolveEffectiveOplTheme(stored);
  if (typeof document !== "undefined") {
    document.documentElement.dataset.theme = effective;
    const meta = document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]');
    if (meta) {
      meta.content = stored ?? "light dark";
    }
  }
  return effective;
}

export function OplBrandLockup({
  controller,
  target = "/",
  product = "Cloud",
  ariaLabel = "OPL Cloud"
}: {
  controller?: Pick<ConsoleController, "navigate">;
  target?: string;
  product?: string;
  ariaLabel?: string;
}) {
  return (
    <a
      aria-label={ariaLabel}
      className="brand opl-brand-lockup"
      href={target}
      onClick={(event) => {
        if (!controller) return;
        event.preventDefault();
        controller.navigate(target);
      }}
    >
      <img
        alt=""
        aria-hidden="true"
        className="opl-brand-icon opl-brand-icon--light"
        decoding="async"
        height={26}
        src="/opl-app-icon.webp"
        width={26}
      />
      <img
        alt=""
        aria-hidden="true"
        className="opl-brand-icon opl-brand-icon--dark"
        decoding="async"
        height={26}
        src="/opl-app-icon-dark.webp"
        width={26}
      />
      <span aria-hidden="true" className="opl-brand-wordmark">
        <span className="opl-brand-parent">One Person Lab</span>
        <span className="opl-brand-sep">/</span>
        <span className="opl-brand-product">{product}</span>
      </span>
    </a>
  );
}

export function OplAppSwitcher({
  current = "cloud",
  className = "",
  placement = "bottom-start"
}: {
  current?: OplAppId;
  className?: string;
  placement?: "bottom-start" | "bottom-end";
}) {
  const [open, setOpen] = useState(false);
  const [panelStyle, setPanelStyle] = useState<CSSProperties>({});
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const rootDomain = resolveOplRootDomain();

  const updatePosition = useCallback(() => {
    const btn = buttonRef.current;
    if (!btn || typeof window === "undefined") return;
    const rect = btn.getBoundingClientRect();
    const vw = window.innerWidth;
    const panelWidth = Math.min(320, vw - 24);
    const desiredLeft = placement === "bottom-end" ? rect.right - panelWidth : rect.left;
    const clampedLeft = Math.max(12, Math.min(desiredLeft, vw - panelWidth - 12));
    setPanelStyle({
      position: "fixed",
      top: `${Math.round(rect.bottom + 8)}px`,
      left: `${Math.round(clampedLeft)}px`,
      width: `${Math.round(panelWidth)}px`
    });
  }, [placement]);

  const closePanel = useCallback((restoreFocus = false) => {
    setOpen(false);
    if (restoreFocus) {
      buttonRef.current?.focus();
    }
  }, []);

  const openPanel = useCallback((focusFirst = false) => {
    updatePosition();
    setOpen(true);
    if (focusFirst) {
      requestAnimationFrame(() => {
        panelRef.current?.querySelector<HTMLAnchorElement>("a[href]")?.focus();
      });
    }
  }, [updatePosition]);

  useLayoutEffect(() => {
    if (!open) return;
    updatePosition();
    const onViewportChange = () => updatePosition();
    window.addEventListener("resize", onViewportChange);
    window.addEventListener("scroll", onViewportChange, true);
    return () => {
      window.removeEventListener("resize", onViewportChange);
      window.removeEventListener("scroll", onViewportChange, true);
    };
  }, [open, updatePosition]);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: PointerEvent) => {
      if (
        event.target instanceof Node &&
        !containerRef.current?.contains(event.target) &&
        !panelRef.current?.contains(event.target)
      ) {
        setOpen(false);
      }
    };
    const onDocKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        closePanel(true);
      }
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onDocKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onDocKeyDown);
    };
  }, [open, closePanel]);

  const onButtonKeyDown = (event: ReactKeyboardEvent<HTMLButtonElement>) => {
    if (event.key === "ArrowDown" || event.key === "Enter" || event.key === " ") {
      if (!open) {
        event.preventDefault();
        openPanel(true);
      }
    } else if (event.key === "Escape" && open) {
      event.preventDefault();
      closePanel(true);
    }
  };

  const onPanelKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      closePanel(true);
      return;
    }
    const links = Array.from(panelRef.current?.querySelectorAll<HTMLAnchorElement>("a[href]") || []);
    const idx = links.indexOf(document.activeElement as HTMLAnchorElement);
    if (idx === -1) return;
    let nextIdx = -1;
    if (event.key === "ArrowRight") nextIdx = (idx + 1) % links.length;
    else if (event.key === "ArrowLeft") nextIdx = (idx - 1 + links.length) % links.length;
    else if (event.key === "ArrowDown") nextIdx = Math.min(links.length - 1, idx + 2);
    else if (event.key === "ArrowUp") nextIdx = Math.max(0, idx - 2);
    if (nextIdx >= 0 && nextIdx !== idx) {
      event.preventDefault();
      links[nextIdx]?.focus();
    }
  };

  const apexHref = `https://${rootDomain}`;
  const statusHref = `https://status.${rootDomain}`;
  const classes = [
    "opl-switcher",
    placement === "bottom-end" ? "opl-switcher--end" : "",
    className
  ].filter(Boolean).join(" ");

  const panelNode = open ? (
    <div
      aria-label="One Person Lab 产品矩阵"
      className="opl-switcher__panel"
      onKeyDown={onPanelKeyDown}
      ref={panelRef}
      role="dialog"
      style={panelStyle}
    >
      <div className="opl-switcher__caption">One Person Lab 产品矩阵</div>
      <div className="opl-switcher__grid">
        {OPL_SUITE_PRODUCTS.map((item) => {
          const isCurrent = item.id === current;
          const href = `https://${item.subdomain}.${rootDomain}`;
          const Glyph = item.Icon;
          return (
            <a
              aria-current={isCurrent ? "page" : undefined}
              className={`opl-switcher__item${isCurrent ? " is-current" : ""}`}
              href={href}
              key={item.id}
              onClick={() => setOpen(false)}
            >
              <span aria-hidden="true" className="opl-switcher__glyph">
                <Glyph aria-hidden size={16} />
              </span>
              <span className="opl-switcher__copy">
                <span className="opl-switcher__name">{item.name}</span>
                <span className="opl-switcher__desc">{item.desc}</span>
              </span>
            </a>
          );
        })}
      </div>
      <div className="opl-switcher__foot">
        <a className="opl-switcher__foot-link" href={apexHref} onClick={() => setOpen(false)}>
          <span>← 总站首页</span>
        </a>
        <a className="opl-switcher__foot-link" href={statusHref} onClick={() => setOpen(false)}>
          <span aria-hidden="true" className="opl-switcher__status-dot" />
          <span>服务状态</span>
        </a>
      </div>
    </div>
  ) : null;

  return (
    <div className={classes} data-current={current} data-opl-switcher="" ref={containerRef}>
      <button
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-label="切换 One Person Lab 产品"
        className="opl-switcher__btn"
        onClick={() => (open ? closePanel(false) : openPanel(false))}
        onKeyDown={onButtonKeyDown}
        ref={buttonRef}
        title="切换 One Person Lab 产品"
        type="button"
      >
        <svg aria-hidden="true" fill="currentColor" height="16" viewBox="0 0 16 16" width="16">
          <circle cx="3.25" cy="3.25" r="1.35" />
          <circle cx="8" cy="3.25" r="1.35" />
          <circle cx="12.75" cy="3.25" r="1.35" />
          <circle cx="3.25" cy="8" r="1.35" />
          <circle cx="8" cy="8" r="1.35" />
          <circle cx="12.75" cy="8" r="1.35" />
          <circle cx="3.25" cy="12.75" r="1.35" />
          <circle cx="8" cy="12.75" r="1.35" />
          <circle cx="12.75" cy="12.75" r="1.35" />
        </svg>
      </button>
      {panelNode && typeof document !== "undefined" ? createPortal(panelNode, document.body) : null}
    </div>
  );
}

export function OplThemeToggle({ variant = "outlined" }: { variant?: "outlined" | "ghost" }) {
  const [effectiveTheme, setEffectiveTheme] = useState<OplExplicitTheme>(() =>
    resolveEffectiveOplTheme(readStoredOplTheme())
  );

  useEffect(() => {
    const sync = () => {
      setEffectiveTheme(applyDocumentOplTheme(readStoredOplTheme()));
    };
    sync();

    const media = window.matchMedia?.("(prefers-color-scheme: dark)");
    const onMediaChange = () => {
      if (!readStoredOplTheme()) sync();
    };
    const onStorage = (event: StorageEvent) => {
      if (event.key === OPL_THEME_STORAGE_KEY || event.key === "color-scheme") {
        sync();
      }
    };

    media?.addEventListener?.("change", onMediaChange);
    window.addEventListener("storage", onStorage);
    window.addEventListener(OPL_THEME_SYNC_EVENT, sync);
    return () => {
      media?.removeEventListener?.("change", onMediaChange);
      window.removeEventListener("storage", onStorage);
      window.removeEventListener(OPL_THEME_SYNC_EVENT, sync);
    };
  }, []);

  const toggleTheme = () => {
    const next: OplExplicitTheme = effectiveTheme === "dark" ? "light" : "dark";
    const systemPrefers: OplExplicitTheme = window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    try {
      if (next === systemPrefers) {
        localStorage.removeItem(OPL_THEME_STORAGE_KEY);
        localStorage.removeItem("color-scheme");
        setEffectiveTheme(applyDocumentOplTheme(null));
      } else {
        localStorage.setItem(OPL_THEME_STORAGE_KEY, next);
        localStorage.removeItem("color-scheme");
        setEffectiveTheme(applyDocumentOplTheme(next));
      }
    } catch {
      setEffectiveTheme(applyDocumentOplTheme(next));
    }
    window.dispatchEvent(new Event(OPL_THEME_SYNC_EVENT));
  };

  const label = effectiveTheme === "dark" ? "当前深色外观，点击切换为浅色" : "当前浅色外观，点击切换为深色";

  return (
    <button
      aria-label={label}
      className={`opl-theme-btn${variant === "ghost" ? " opl-theme-btn--ghost" : ""}`}
      onClick={toggleTheme}
      title={label}
      type="button"
    >
      <Sun aria-hidden className="opl-theme-icon-sun" size={16} />
      <Moon aria-hidden className="opl-theme-icon-moon" size={16} />
    </button>
  );
}
