import { Moon, Sun } from "lucide-react";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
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
  | "link"
  | "remote"
  | "mailx"
  | "desk"
  | "netfleet"
  | "status";

export type OplExplicitTheme = "light" | "dark";
type OplCookieTheme = OplExplicitTheme | "system";

const OPL_THEME_STORAGE_KEY = "opl-theme";
const OPL_THEME_COOKIE_KEY = "opl_theme";
const OPL_THEME_SYNC_EVENT = "opl-theme-change";

const SUITE_SUBDOMAINS = new Set([
  "www",
  "cloud",
  "workspace",
  "gateway",
  "link",
  "remote",
  "mailx",
  "desk",
  "netfleet",
  "status"
]);

interface OplSuiteProduct {
  id: "cloud" | "gateway" | "link" | "mailx" | "desk" | "netfleet";
  name: string;
  desc: string;
  subdomain: string;
  svgPaths: ReadonlyArray<string>;
}

const OPL_SUITE_PRODUCTS: ReadonlyArray<OplSuiteProduct> = [
  {
    id: "cloud",
    name: "Cloud",
    desc: "云端空间",
    subdomain: "cloud",
    svgPaths: ["M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9Z"]
  },
  {
    id: "gateway",
    name: "Gateway",
    desc: "模型网关",
    subdomain: "gateway",
    svgPaths: [
      "m15.5 7.5 2.3 2.3a1 1 0 0 0 1.4 0l2.1-2.1a1 1 0 0 0 0-1.4L19 4",
      "m21 2-9.6 9.6",
      "CIRCLE:7.5,15.5,5.5"
    ]
  },
  {
    id: "link",
    name: "Link",
    desc: "跨设备工作台",
    subdomain: "link",
    svgPaths: [
      "RECT:5,2,14,8,2",
      "RECT:2,14,20,8,2",
      "M6 18h2",
      "M12 18h6"
    ]
  },
  {
    id: "mailx",
    name: "MailX",
    desc: "智能邮箱",
    subdomain: "mailx",
    svgPaths: [
      "RECT:2,4,20,16,2",
      "m22 7-8.97 5.7a1.94 1.94 0 0 1-2.06 0L2 7"
    ]
  },
  {
    id: "desk",
    name: "Desk",
    desc: "远程桌面",
    subdomain: "desk",
    svgPaths: [
      "RECT:2,3,20,14,2",
      "M8 21h8",
      "M12 17v4"
    ]
  },
  {
    id: "netfleet",
    name: "NetFleet",
    desc: "智能网络",
    subdomain: "netfleet",
    svgPaths: [
      "CIRCLE:12,12,10",
      "M2 12h20",
      "M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"
    ]
  }
];

function renderSuiteGlyph(paths: ReadonlyArray<string>) {
  return (
    <svg
      aria-hidden="true"
      fill="none"
      height="16"
      stroke="currentColor"
      strokeLinecap="round"
      strokeLinejoin="round"
      strokeWidth="1.85"
      viewBox="0 0 24 24"
      width="16"
    >
      {paths.map((spec, idx) => {
        if (spec.startsWith("RECT:")) {
          const [x, y, w, h, rx] = spec.slice(5).split(",");
          return <rect height={h} key={idx} rx={rx} width={w} x={x} y={y} />;
        }
        if (spec.startsWith("CIRCLE:")) {
          const [cx, cy, r] = spec.slice(7).split(",");
          return <circle cx={cx} cy={cy} key={idx} r={r} />;
        }
        return <path d={spec} key={idx} />;
      })}
    </svg>
  );
}

export function isWorkspaceSubdomainHost(): boolean {
  if (typeof window === "undefined") return false;
  return (window.location.hostname || "").trim().toLowerCase().startsWith("workspace.");
}

export function resolveOplRootDomain(): string {
  const defaultRoot = ["medopl", "com"].join(".");
  if (typeof window === "undefined") return defaultRoot;
  const host = window.location.hostname.trim().toLowerCase();
  if (!host || host === "localhost" || host === "127.0.0.1" || host.endsWith(".localhost")) {
    return defaultRoot;
  }
  const parts = host.split(".");
  if (parts.length >= 3 && SUITE_SUBDOMAINS.has(parts[0]!)) {
    return parts.slice(1).join(".");
  }
  if (parts.length >= 2) {
    return parts.slice(-2).join(".");
  }
  return defaultRoot;
}

function resolveOplCookieDomain(): string {
  if (typeof window === "undefined") return "";
  const host = (window.location.hostname || "").trim().toLowerCase();
  if (
    !host ||
    host === "localhost" ||
    host.endsWith(".localhost") ||
    host.endsWith(".github.io") ||
    host.endsWith(".run.app") ||
    host.endsWith(".workers.dev") ||
    /^[0-9.]+$/.test(host) ||
    host.includes(":")
  ) {
    return "";
  }
  const parts = host.split(".");
  if (parts.length >= 3 && SUITE_SUBDOMAINS.has(parts[0]!)) {
    return `.${parts.slice(1).join(".")}`;
  }
  if (parts.length === 2) {
    return `.${host}`;
  }
  return "";
}

function readOplThemeCookie(): OplCookieTheme | null {
  if (typeof document === "undefined" || typeof document.cookie !== "string") return null;
  const match = document.cookie.match(/(?:^|;\s*)opl_theme=(light|dark|system)(?:;|$)/);
  return match ? (match[1] as OplCookieTheme) : null;
}

function writeOplThemeCookie(value: OplCookieTheme): void {
  if (typeof document === "undefined") return;
  try {
    const cookieDomain = resolveOplCookieDomain();
    const isHttps = typeof window !== "undefined" && window.location?.protocol === "https:";
    const domainPart = cookieDomain ? `; Domain=${cookieDomain}` : "";
    const securePart = cookieDomain || isHttps ? "; Secure" : "";
    document.cookie = `${OPL_THEME_COOKIE_KEY}=${value}${domainPart}; Path=/; Max-Age=31536000; SameSite=Lax${securePart}`;
  } catch {
    // Ignore cookie restrictions.
  }
}

export function buildOplProductUrl(subdomain: string): string {
  return `https://${subdomain}.${resolveOplRootDomain()}`;
}

function readStoredOplTheme(): OplExplicitTheme | null {
  if (typeof window === "undefined") return null;
  const cookieTheme = readOplThemeCookie();
  if (cookieTheme === "light" || cookieTheme === "dark") {
    try {
      localStorage.setItem(OPL_THEME_STORAGE_KEY, cookieTheme);
    } catch {
      // Ignore storage restrictions.
    }
    return cookieTheme;
  }
  if (cookieTheme === "system") {
    try {
      localStorage.removeItem(OPL_THEME_STORAGE_KEY);
      localStorage.removeItem("color-scheme");
    } catch {
      // Ignore storage restrictions.
    }
    return null;
  }
  try {
    const direct = localStorage.getItem(OPL_THEME_STORAGE_KEY);
    if (direct === "light" || direct === "dark") {
      writeOplThemeCookie(direct);
      return direct;
    }
    const legacy = localStorage.getItem("color-scheme");
    if (legacy === "light" || legacy === "dark") {
      localStorage.setItem(OPL_THEME_STORAGE_KEY, legacy);
      writeOplThemeCookie(legacy);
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
  product,
  ariaLabel
}: {
  controller?: Pick<ConsoleController, "navigate">;
  target?: string;
  product?: string;
  ariaLabel?: string;
}) {
  const isWorkspaceHost = isWorkspaceSubdomainHost();
  const resolvedProduct = product ?? (isWorkspaceHost ? "Workspace" : "Cloud");
  const resolvedAriaLabel = ariaLabel ?? (isWorkspaceHost ? "OPL Workspace" : "OPL Cloud");

  useEffect(() => {
    if (isWorkspaceHost && typeof document !== "undefined" && document.title === "Cloud · One Person Lab") {
      document.title = "Workspace · One Person Lab";
    }
  }, [isWorkspaceHost]);

  return (
    <a
      aria-label={resolvedAriaLabel}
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
        <span className="opl-brand-product">{resolvedProduct}</span>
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
  const normalizedCurrent = current === "remote" ? "link" : current;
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
          const isCurrent = item.id === normalizedCurrent;
          const href = `https://${item.subdomain}.${rootDomain}`;
          return (
            <a
              aria-current={isCurrent ? "page" : undefined}
              className={`opl-switcher__item${isCurrent ? " is-current" : ""}`}
              href={href}
              key={item.id}
              onClick={() => setOpen(false)}
            >
              <span aria-hidden="true" className="opl-switcher__glyph">
                {renderSuiteGlyph(item.svgPaths)}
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
    <div className={classes} data-current={normalizedCurrent} data-opl-switcher="" ref={containerRef}>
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

export function toggleOplTheme(current?: OplExplicitTheme): OplExplicitTheme {
  const effective = current ?? resolveEffectiveOplTheme(readStoredOplTheme());
  const next: OplExplicitTheme = effective === "dark" ? "light" : "dark";
  const systemPrefers: OplExplicitTheme = window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  try {
    if (next === systemPrefers) {
      localStorage.removeItem(OPL_THEME_STORAGE_KEY);
      localStorage.removeItem("color-scheme");
      writeOplThemeCookie("system");
      applyDocumentOplTheme(null);
    } else {
      localStorage.setItem(OPL_THEME_STORAGE_KEY, next);
      localStorage.removeItem("color-scheme");
      writeOplThemeCookie(next);
      applyDocumentOplTheme(next);
    }
  } catch {
    writeOplThemeCookie(next);
    applyDocumentOplTheme(next);
  }
  window.dispatchEvent(new Event(OPL_THEME_SYNC_EVENT));
  return next;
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

  const label = effectiveTheme === "dark" ? "当前深色外观，点击切换为浅色" : "当前浅色外观，点击切换为深色";

  return (
    <button
      aria-label={label}
      className={`opl-theme-btn${variant === "ghost" ? " opl-theme-btn--ghost" : ""}`}
      onClick={() => setEffectiveTheme(toggleOplTheme(effectiveTheme))}
      title={label}
      type="button"
    >
      <Sun aria-hidden className="opl-theme-icon-sun" size={16} />
      <Moon aria-hidden className="opl-theme-icon-moon" size={16} />
    </button>
  );
}
