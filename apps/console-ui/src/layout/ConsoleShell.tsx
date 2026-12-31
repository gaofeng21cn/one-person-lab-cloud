import {
  Activity,
  Bot,
  Building2,
  ChevronDown,
  CircleDollarSign,
  Database,
  HardDrive,
  LayoutDashboard,
  LogOut,
  Megaphone,
  Menu,
  ReceiptText,
  RefreshCw,
  Search,
  Server,
  ShieldCheck,
  UserRound,
  UsersRound,
  X
} from "lucide-react";
import { useEffect, useRef, useState, type ComponentType, type ReactNode } from "react";

import { AccountNotificationEmailSection } from "../components/auth/AccountNotificationEmailSection.tsx";
import { AccountPasskeysSection } from "../components/auth/AccountPasskeysSection.tsx";
import { ConsoleCommandPalette } from "../components/command/ConsoleCommandPalette.tsx";

import { presentAccountStatus } from "../app/customer-experience-model.ts";
import { hasCloudTenantAccess } from "../app/authorization-error.ts";
import { consoleSessionCacheKey } from "../app/console-read-cache.ts";
import { isControllerFeatureEnabled, isDesktopCapabilitiesEnabled, NAV_REQUIRED_FEATURE } from "../app/feature-modules.ts";
import type { ConsoleNavigationId, ConsoleRoute } from "../app/console-router.ts";
import type { ConsoleController } from "../app/use-console-controller.ts";
import { adminMenu, customerMenu } from "../console-model.ts";
import { AdminVersionBadge } from "../components/admin/AdminVersionBadge.tsx";
import { OplAppSwitcher, OplBrandLockup, OplThemeToggle } from "../components/brand/OplBrandChrome.tsx";
import { Button, Tooltip } from "../components/ui/index.ts";

const icons: Record<string, ComponentType<{ size?: number; "aria-hidden"?: boolean }>> = {
  Activity,
  Bot,
  Building2,
  CircleDollarSign,
  Database,
  HardDrive,
  LayoutDashboard,
  Megaphone,
  ReceiptText,
  Server,
  ShieldCheck,
  UsersRound
};

function isNavigationActive(route: ConsoleRoute | null, navigationId: ConsoleNavigationId) {
  return route?.navigationId === navigationId;
}

function mobileNavigationLabel(item: (typeof customerMenu)[number] | (typeof adminMenu)[number]) {
  return "mobileLabel" in item && typeof item.mobileLabel === "string" ? item.mobileLabel : item.label;
}

function prefetchConsoleRoute(controller: Pick<ConsoleController, "navigate"> & Partial<Pick<ConsoleController, "prefetchRoute">>, path: string) {
  if (typeof controller.prefetchRoute === "function") void controller.prefetchRoute(path);
}

function NavigationLink({ controller, item, muted = false }: { controller: ConsoleController; item: (typeof customerMenu)[number] | (typeof adminMenu)[number]; muted?: boolean }) {
  const Icon = icons[item.icon] || LayoutDashboard;
  const active = isNavigationActive(controller.route, item.id);
  return (
    <a
      aria-current={active ? "page" : undefined}
      className={active ? "active" : ""}
      data-nav-muted={muted ? "true" : undefined}
      href={item.path}
      onFocus={() => prefetchConsoleRoute(controller, item.path)}
      onMouseEnter={() => prefetchConsoleRoute(controller, item.path)}
      onClick={(event) => {
        event.preventDefault();
        controller.navigate(item.path);
      }}
      style={muted && !active ? { opacity: 0.72 } : undefined}
    >
      <Icon aria-hidden size={18} />
      <span>{item.label}</span>
    </a>
  );
}

export function ConsoleShell({ children, controller }: { children: ReactNode; controller: ConsoleController }) {
  const sidebarRef = useRef<HTMLElement>(null);
  const mobileMenuRef = useRef<HTMLButtonElement>(null);
  const accountRef = useRef<HTMLDivElement>(null);
  const accountHeadingRef = useRef<HTMLHeadingElement>(null);
  const accountReturnFocusRef = useRef<HTMLElement | null>(null);
  const { sidebarOpen, globalSlide, setSidebarOpen, setGlobalSlide } = controller;
  const adminSurface = controller.route?.surface === "admin";
  const deEmphasizeWorkspaces = Boolean(controller.session) && !hasCloudTenantAccess(controller.session);
  const accountStatus = presentAccountStatus(controller.session?.user.status);
  const announcementsEnabled = isControllerFeatureEnabled(controller, "announcements");
  const systemUpdateEnabled = isControllerFeatureEnabled(controller, "system_self_update");
  const anyDesktopCapabilityEnabled = isDesktopCapabilitiesEnabled(controller.isFeatureEnabled);
  const visibleCustomerMenu = customerMenu.filter((item) => {
    const required = NAV_REQUIRED_FEATURE[item.id];
    return !required || isControllerFeatureEnabled(controller, required);
  });
  const visibleAdminMenu = adminMenu.filter((item) => {
    const required = NAV_REQUIRED_FEATURE[item.id];
    return !required || isControllerFeatureEnabled(controller, required);
  });
  const unreadAnnouncementCount = !adminSurface && announcementsEnabled && controller.customerAnnouncements.announcements.value?.available
    ? controller.customerAnnouncements.announcements.value.data.items.filter((item) => !item.read).length
    : 0;
  const mobileItems = adminSurface ? visibleAdminMenu : visibleCustomerMenu;
  const openAccount = () => {
    const focused = document.activeElement;
    accountReturnFocusRef.current = focused instanceof HTMLElement && !(sidebarOpen && sidebarRef.current?.contains(focused))
      ? focused
      : mobileMenuRef.current;
    setSidebarOpen(false);
    setGlobalSlide("account");
  };
  const openNavigation = () => {
    setGlobalSlide("");
    setSidebarOpen(true);
  };
  const [commandOpen, setCommandOpen] = useState(false);

  useEffect(() => {
    const onGlobalKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        if (document.querySelector("dialog.console-modal[open]")) return;
        event.preventDefault();
        setCommandOpen((prev) => !prev);
      }
    };
    window.addEventListener("keydown", onGlobalKeyDown);
    return () => window.removeEventListener("keydown", onGlobalKeyDown);
  }, []);

  const toggleAccount = () => {
    if (controller.globalSlide) {
      controller.setGlobalSlide("");
      return;
    }
    openAccount();
  };

  useEffect(() => {
    if (!sidebarOpen) return;
    sidebarRef.current?.querySelector<HTMLButtonElement>(".sidebar-close")?.focus();
    return () => { mobileMenuRef.current?.focus(); };
  }, [sidebarOpen]);

  useEffect(() => {
    if (!globalSlide) return;
    accountHeadingRef.current?.focus();
    return () => {
      const target = accountReturnFocusRef.current;
      if (target?.isConnected && target.getClientRects().length) target.focus();
    };
  }, [globalSlide]);

  useEffect(() => {
    if (!sidebarOpen && !globalSlide) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        setSidebarOpen(false);
        setGlobalSlide("");
        return;
      }
      if (event.key !== "Tab") return;
      const mobileSidebar = sidebarOpen && window.matchMedia("(max-width: 820px)").matches;
      const trapContainer = mobileSidebar ? sidebarRef.current : (globalSlide ? accountRef.current : null);
      if (!trapContainer) return;
      const controls = Array.from(trapContainer.querySelectorAll<HTMLElement>('a[href], button:not(:disabled), summary, [tabindex]:not([tabindex="-1"])'))
        .filter((element) => element.getClientRects().length > 0);
      const first = controls[0];
      const last = controls[controls.length - 1];
      if (!first || !last) return;
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [sidebarOpen, globalSlide, setSidebarOpen, setGlobalSlide]);

  return (
    <div className="app-shell">
      {controller.sidebarOpen ? <button aria-label="关闭导航" className="sidebar-scrim" onClick={() => controller.setSidebarOpen(false)} /> : null}
      <aside className={`sidebar ${controller.sidebarOpen ? "open" : ""}`} aria-label="产品导航" id="console-navigation" ref={sidebarRef}>
        <div className="sidebar-head">
          <div className="opl-brand-anchor">
            <OplAppSwitcher className="opl-switcher--desktop-only" current="cloud" />
            <OplBrandLockup controller={controller} target="/console/overview" />
          </div>
          <Tooltip content="关闭导航">
            <button aria-label="关闭导航" className="sidebar-close" onClick={() => controller.setSidebarOpen(false)}><X aria-hidden size={18} /></button>
          </Tooltip>
        </div>

        {controller.session?.isOperator ? (
          <nav aria-label="工作模式切换" className="surface-mode-switcher">
            <a
              aria-current={!adminSurface ? "true" : undefined}
              className={!adminSurface ? "active" : ""}
              href="/console/overview"
              onClick={(event) => { event.preventDefault(); controller.navigate("/console/overview"); }}
              onFocus={() => prefetchConsoleRoute(controller, "/console/overview")}
              onMouseEnter={() => prefetchConsoleRoute(controller, "/console/overview")}
            >
              个人工作台
            </a>
            <a
              aria-current={adminSurface ? "true" : undefined}
              className={adminSurface ? "active" : ""}
              href="/admin/overview"
              onClick={(event) => { event.preventDefault(); controller.navigate("/admin/overview"); }}
              onFocus={() => prefetchConsoleRoute(controller, "/admin/overview")}
              onMouseEnter={() => prefetchConsoleRoute(controller, "/admin/overview")}
            >
              平台管理
            </a>
          </nav>
        ) : null}

        <nav className="side-nav">
          {adminSurface && controller.session?.isOperator
            ? visibleAdminMenu.map((item) => <NavigationLink controller={controller} item={item} key={item.path} />)
            : visibleCustomerMenu.map((item) => (
                <NavigationLink
                  controller={controller}
                  item={item}
                  key={item.path}
                  muted={deEmphasizeWorkspaces && (item.id === "customer.workspaces" || item.id === "customer.agents")}
                />
              ))}
        </nav>

        <div className="sidebar-account">
          {(() => {
            const email = controller.session?.user.email || "";
            const explicitName = controller.session?.user.name?.trim() || "";
            const displayName = (explicitName && explicitName.toLowerCase() !== email.toLowerCase())
              ? explicitName
              : (email.includes("@") ? email.split("@")[0] || email : (email || "-"));
            const roleLabel = controller.session?.isOperator ? "管理员" : "客户";
            const subline = email ? `${roleLabel} · ${email}` : roleLabel;
            return <>
              <span className="sidebar-account__avatar" aria-hidden="true">
                {(displayName[0] || email[0] || "?").toUpperCase()}
              </span>
              <span>
                <strong title={email ? `${displayName} (${email})` : displayName}>{displayName}</strong>
                <small title={subline}>{subline}</small>
              </span>
            </>;
          })()}
          <Tooltip content="账号信息">
            <button aria-controls="console-account" aria-expanded={Boolean(globalSlide)} aria-label="账号信息" onClick={toggleAccount}>
              <ChevronDown aria-hidden size={17} />
            </button>
          </Tooltip>
        </div>
      </aside>

      <div className="main-column">
        <header className={`topbar ${controller.route?.kind === "customer.overview" ? "topbar-overview" : ""}`}>
          <div className="topbar-title">
            <button aria-controls="console-navigation" aria-expanded={sidebarOpen} aria-label="打开导航" className="mobile-menu" onClick={openNavigation} ref={mobileMenuRef}><Menu aria-hidden size={19} /></button>
            <div>
              <div className="topbar-heading-row">
                <span className="topbar-surface-crumb">{adminSurface ? "平台管理" : "控制台"}</span>
                <span aria-hidden="true" className="topbar-surface-sep">/</span>
                <h1>{controller.pageTitle}</h1>
              </div>
            </div>
          </div>
          <div className="topbar-actions">
            <OplAppSwitcher className="opl-switcher--mobile-only" current="cloud" placement="bottom-end" />
            <Tooltip content="快速跳转（⌘K / Ctrl+K）">
              <Button
                aria-label="快速跳转"
                className="opl-cmdk-trigger"
                onClick={() => setCommandOpen(true)}
                size="sm"
                uniform
                variant="ghost"
              >
                <Search aria-hidden size={17} />
              </Button>
            </Tooltip>
            <OplThemeToggle variant="ghost" />
            {adminSurface && controller.session?.isOperator && systemUpdateEnabled ? (
              <AdminVersionBadge
                cacheScopeKey={consoleSessionCacheKey(controller.session)}
                csrfToken={controller.session.csrfToken}
              />
            ) : null}
            {!adminSurface && announcementsEnabled ? (
              <Tooltip content={unreadAnnouncementCount > 0 ? `消息（${unreadAnnouncementCount} 条未读）` : "消息"}>
                <Button
                  aria-label="消息"
                  onClick={() => controller.navigate("/console/announcements")}
                  onFocus={() => prefetchConsoleRoute(controller, "/console/announcements")}
                  onMouseEnter={() => prefetchConsoleRoute(controller, "/console/announcements")}
                  size="sm"
                  uniform
                  variant="ghost"
                >
                  <Megaphone aria-hidden size={17} />
                  {unreadAnnouncementCount > 0 ? <span aria-hidden="true" className="topbar-unread-dot" /> : null}
                </Button>
              </Tooltip>
            ) : null}
            <Tooltip content="刷新当前页面">
              <Button
                aria-label="刷新"
                className={controller.isRefreshing ? "topbar-refresh-btn is-refreshing" : "topbar-refresh-btn"}
                onClick={() => void controller.refreshCurrentPage()}
                size="sm"
                uniform
                variant="ghost"
              >
                <RefreshCw aria-hidden size={17} />
              </Button>
            </Tooltip>
            <Tooltip content="账号信息">
              <Button aria-controls="console-account" aria-expanded={Boolean(globalSlide)} aria-label="账号信息" onClick={() => (globalSlide ? setGlobalSlide("") : openAccount())} size="sm" uniform variant="ghost">
                <UserRound aria-hidden size={17} />
              </Button>
            </Tooltip>
            {adminSurface ? (
              <Tooltip content="退出登录">
                <Button aria-label="退出登录" onClick={() => void controller.signOut()} size="sm" uniform variant="ghost"><LogOut aria-hidden size={17} /></Button>
              </Tooltip>
            ) : null}
          </div>
        </header>
        <main className="page-content">{children}</main>
      </div>

      <nav aria-label="移动端导航" className={`mobile-bottom-nav ${adminSurface ? "admin-mobile-nav" : ""}`}>
        {mobileItems.map((item) => {
          const Icon = icons[item.icon] || LayoutDashboard;
          const active = isNavigationActive(controller.route, item.id);
          return (
            <a aria-current={active ? "page" : undefined} className={active ? "active" : ""} href={item.path} key={item.path} onClick={(event) => { event.preventDefault(); controller.navigate(item.path); }}>
              <Icon aria-hidden size={18} />
              <span>{mobileNavigationLabel(item)}</span>
            </a>
          );
        })}
      </nav>

      {controller.globalSlide ? (
        <div className="account-band global-slide" role="complementary" aria-label="账号信息" id="console-account" ref={accountRef}>
          <div className="account-band-copy">
            <div className="account-band-head">
              <h2 ref={accountHeadingRef} tabIndex={-1}>账号信息</h2>
              <Button aria-label="关闭账号信息" onClick={() => setGlobalSlide("")} size="sm" uniform variant="ghost"><X aria-hidden size={16} /></Button>
            </div>
            <dl className="data-list">
              <div><dt>显示名称</dt><dd>{controller.session?.user.name?.trim() || (controller.session?.user.email?.includes("@") ? controller.session.user.email.split("@")[0] : controller.session?.user.email) || "-"}</dd></div>
              <div><dt>邮箱</dt><dd>{controller.session?.user.email || "-"}</dd></div>
              <div><dt>身份</dt><dd>{controller.session?.isOperator ? "管理员" : "客户"}</dd></div>
              <div><dt>账户状态</dt><dd>{accountStatus.label}</dd></div>
            </dl>
            <AccountNotificationEmailSection
              csrfToken={controller.session?.csrfToken || ""}
              onFlash={controller.flash}
            />
            <AccountPasskeysSection
              csrfToken={controller.session?.csrfToken || ""}
              onFlash={controller.flash}
            />
            {adminSurface ? (
              <details className="account-technical-details">
                <summary>技术详情</summary>
                <dl className="data-list">
                  <div><dt>Account ID</dt><dd><code>{controller.session?.user.accountId || "暂不可用"}</code></dd></div>
                  <div><dt>Console User ID</dt><dd><code>{controller.session?.user.consoleUserId || controller.session?.user.id || "暂不可用"}</code></dd></div>
                  <div><dt>Sub2API User ID</dt><dd><code>{controller.session?.user.sub2apiUserId || "暂不可用"}</code></dd></div>
                  <div><dt>Session ID</dt><dd><code>暂不可用</code></dd></div>
                  <div><dt>Session 到期</dt><dd><code>{controller.session?.expiresAt || "暂不可用"}</code></dd></div>
                </dl>
              </details>
            ) : null}
          </div>
          <div className="account-band-action">
            {!adminSurface && anyDesktopCapabilityEnabled ? (
              <Button onClick={() => { setGlobalSlide(""); controller.navigate("/console/connections"); }} size="sm" variant="outline">桌面与本地能力</Button>
            ) : null}
            <Button onClick={() => void controller.signOut()} variant="outline"><LogOut aria-hidden size={16} />退出登录</Button>
          </div>
        </div>
      ) : null}

      {controller.toast.text ? <div className={`toast ${controller.toast.tone}`} role="status">{controller.toast.text}</div> : null}

      <ConsoleCommandPalette
        adminItems={visibleAdminMenu}
        controller={controller}
        customerItems={visibleCustomerMenu}
        isOperator={Boolean(controller.session?.isOperator)}
        onClose={() => setCommandOpen(false)}
        onOpenAccount={openAccount}
        open={commandOpen}
      />
    </div>
  );
}
