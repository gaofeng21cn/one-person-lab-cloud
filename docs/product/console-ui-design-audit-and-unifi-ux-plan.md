# OPL Console UI Design Audit & UniFi-Inspired Redesign Blueprint

Owner: `OPL Console`
Purpose: `console_ui_design_audit_and_unifi_ux_plan`
State: `proposed_redesign_blueprint`

This document records the comprehensive visual, CSS architecture, typography,
accessibility, copy hygiene, and interaction-architecture audit of
`apps/console-ui/src` performed against the `gemini-frontend-design` criteria
and UniFi Network/Console operational patterns, together with a phased
implementation roadmap.

## 1. Quantitative Baseline Audit (`apps/console-ui/src`)

Static measurements on baseline `origin/main` (`86aff52f`) reveal structural
style debt and readability gaps across the current Console UI:

| Dimension | Measured Reality | Target Standard (`gemini-frontend-design` & WCAG AA) |
| --- | --- | --- |
| **Custom CSS Volume & Layering** | **11,999 lines** custom CSS across 5 stacked layers (`styles.css` 7,834L + `sub2api-style.css` 2,328L + page CSS 1,333L + `tokens/components` 506L + Tailwind/`@openai/apps-sdk-ui`), with **54 cross-file overrides** and **56 `>=3x` same-file selector redeclarations** | Single coherent token & surface architecture; eliminate layered override battles and dead `.ui-*` rules |
| **Typography Scale** | **40 distinct `font-size` values** (from `9.5px` up to `52px`); **176 declarations `< 13px`** (`9.5px`, `10px`, `10.5px`, `11px`, `11.5px`, `12px`, `12.5px`) including above-the-fold KPI labels, chart axes, table headers, and mobile nav | Strict **3-step body scale** (max 4th compact step for dense tables); zero `< 13px` text above the fold |
| **Font Loading & Families** | `tokens.css:101` puts `Inter` first in `--font-sans`, yet `index.html` and `package.json` load zero WebFonts; `var(--font-mono)` is used in **23 rules** including chart axes (`sub2api-style.css:308,329,388`) and decorative marketing pills (`public-pages.css:253,417,466,545`) | Explicitly load chosen font family (`<= 2` families); use `tabular-nums` on body sans instead of monospace for numeric charts, prices, and badges |
| **WCAG AA Color Contrast** | **7 core token pairings fall below `4.5:1`** at normal UI text sizes (`tokens.css:67-96, 133-144`): `#ffffff` on `--color-background-primary-solid` (`#0284c7`) = **`4.10:1`**; `#ffffff` on `--color-background-success-solid` (`#16a34a`) = **`3.30:1`**; `#ffffff` on `--color-background-warning-solid` (`#d97706`) = **`3.19:1`**; `--color-text-tertiary` (`#737373`) on `--ss-sidebar` (`#f8f8f8`) = **`4.46:1`**, on `--canvas` (`#f6f7f9`) = **`4.42:1`**, on `--ss-surface-raised` (`#f5f5f5`) = **`4.35:1`**, on `--color-surface-tertiary` (`#f0f0f0`) = **`4.16:1`**; `--gray-400` on `--gray-1000` (`components.css:254`) = **`3.98:1`** | All body, muted text, and solid button/badge foreground-background pairs `>= 4.5:1` |
| **Motion & Accessibility** | Zero `transition: all` (compliant), but `.trend-bar` uses `300ms ease` animating `height`, and `sub2api-style.css` (8 transitions) + `publisher.css` (1 transition) lack `@media (prefers-reduced-motion: reduce)` | `140ms-240ms` `ease-out` on GPU-composited properties only; universal `prefers-reduced-motion` support |
| **Visual Clutter & Nesting** | 6 `text-transform: uppercase` rules (`.table-wrap th`, `.operator-accounts-summary__label`, `.plan-name`, `.workspace-list-head`, `.login-ledger__head`, code lang); `sub2api-style.css:8-12` forces all `.ui-badge` into pills breaking `pill={false}`; multiple card-in-card cages | Sentence-case labels/headers; no eyebrow kickers; no decorative non-interactive pills or nested card boxes |
| **Broken / Conflicting Primitives** | `DesktopCapabilitiesPage.tsx:318` uses undefined `.button-link` and borrows admin classes (`.inspector-package-custom`, `.account-read-only`); `styles.css:5710-5713` hides middle `.topbar-actions` children on `<=820px` (killing Customer Refresh & Admin Account buttons); `WorkspacePlanChangeModal.tsx` builds a standalone `<dialog>` with `<h1>`; `ConsoleShell.tsx:263,288` renders two `X` close buttons | One canonical primitive set (`Button`, `Modal`, `Badge`, `Alert`, `SegmentedControl`, `SourceState`) with zero cross-page CSS leaks |

## 2. Public & Authentication Surfaces Audit & Target Direction

### Public Home (`PublicPages.tsx:36-114`, `public-pages.css:7-297`)
- **Current Issues**:
  - Uses the classic 50/50 split hero template (`access-hero-grid`), crowding `<h1>` ("OPL Cloud") beside the overview image while demoting the product's actual promise into a secondary `<p className="access-tagline">`.
  - Below the fold falls into a generic 3-column bordered card grid (`.access-features`), each card carrying decorative monospace rounded pills (`AI Gateway`, `Workspace`, `Billing`).
  - Uses `11px` monospace figcaptions and pill tags.
- **Target Redesign**:
  - **Borderless Sticky Header** seamlessly integrating into the top viewport (`y = 0`) with a single strong brand mark and one clean `"登录"` action.
  - **Architectural Centered Hero**: Promote the core promise (`"让 One Person Lab 在云端持续运行"`) into a bold display `<h1>` paired with 1 concise line of supporting copy and **one** primary CTA (`"登录 OPL Cloud"`), anchored directly above a wide (`85%-95%`) product stage showcase (`/opl-cloud-overview.jpg`) visible above the fold.
  - **Below-the-Fold Editorial Pacing**: Replace the 3-card pill grid with structured horizontal feature bands separated by crisp `1px` hairlines and quiet typographic hierarchy (no decorative pills, icons in bordered boxes, or spec footers).

### Login & Auth Status Pages (`PublicPages.tsx:116-336`, `public-pages.css:301-889`)
- **Current Issues**:
  - Left pane (`login-showcase`) repeats the 50/50 pattern and nests **3 layers of card boxes** containing decorative LED status dots (`.login-led`), uppercase kickers (`OPL GATEWAY`, `WORKSPACES`), `10.5px` monospace headers, and decorative `API` / `Workspace` / `Billing` pills.
  - `SessionRecovery`, `LogoutRecovery`, `ForbiddenPage`, and `NotFoundPage` render `11px` uppercase eyebrow codes (`AUTH · VERIFYING`, `403 · FORBIDDEN`, `404 · NOT FOUND`) above `<h1>`.
- **Target Redesign**:
  - Replace the noisy left showcase stack with a calm architectural brand column (clear headline, 3 typographic capability rows separated by hairlines, zero fake LEDs or pills), keeping focus on the sign-in form.
  - Strip eyebrow codes from all status cards; start cleanly with semantic icon + `<h1>` + plain explanation + primary recovery button.

## 3. Customer Console Audit (`/console/*`)

Key defects identified across customer routes (prioritized by severity):

1. **Navigation, Refresh & Scroll Continuity (`use-console-controller.ts`, `ConsoleShell.tsx`, `console-router.ts`)**:
   - Switching routes unconditionally sets `authStatus = "checking"` even when `session` is cached, unmounting `<ConsoleShell>` and flashing `<SessionRecovery />`.
   - Topbar global `"刷新当前页面"` returns early (`return;`) on `/console/agents`, `/console/agents/:id`, and `/console/publisher`, and fails to refresh self-managed state in `/console/api/keys`, `/console/connections`, and `/console/workspaces/:id`—causing 2–4 duplicate per-panel `"刷新"` buttons across screens.
   - `useConsoleRouter.navigate()` does not reset scroll (`window.scrollTo(0, 0)`).
   - Mobile (`<=820px`) CSS rule `.topbar-actions > :not(:first-child):not(:last-child)` hides the customer `"刷新"` button.
2. **Overview Page Overload (`CustomerPages.tsx:326-501`)**:
   - Renders 8 simultaneous sections for active tenants, including **two nearly identical 14-day trend bar charts** (one in Beijing time, one in UTC) and **two transaction/billing tables** (native tenant transactions plus a legacy CP archive banner saying `"这条历史不再由任何 Owner 提供"`).
   - *Fix*: Keep one unified native overview (balance + monthly API usage + active Workspaces + single 14-day trend + recent transactions + unread notices); tuck legacy billing archives solely behind a conditional tab inside `/console/billing` when records actually exist.
3. **Broken Chart Layout & Invalid HTML (`WorkspaceTransactionsPanel.tsx:175-193`, `WorkspaceDetailPage.tsx:117`)**:
   - `WorkspaceTransactionsPanel` renders `<small>{short}</small>` inline horizontally inside `.trend-col` alongside `width: 100%` `.trend-bar` while simultaneously rendering `.trend-x-axis` below—squashing bars and duplicating X-axis labels.
   - `WorkspaceDetailPage.tsx:117` wraps `<AgentDeliveryPanel />` (which returns `<dl className="data-list">`) inside another `<dl className="data-list">` (invalid nested `<dl><dl>`).
4. **Engineering & Microservice Jargon Leaks**:
   - `AgentDeliveryPanel.tsx:11-65` exposes `"Capability"`, `"Build"`, `"Workspace"`, `"Serve"`, raw `fact.state`, and `delivery_unavailable`.
   - `CustomerPages.tsx:444,465,570,695,721` exposes `"Owner"` and raw `purpose` / `receiptId`.
   - `DesktopCapabilitiesPage.tsx:244-368` exposes `"user"`, raw `svc.limits` JSON keys, `"occ"`, `SHA-256`, `/api/v2/agent/connections`, and `item.audience`.
   - `KeysPanel.tsx:697-721` hides 13 pure-English technical labels (`key ID`, `group ID`, `rate multiplier`, `5h limit / used`, etc.) inside every table row's `"技术详情"` (even burying the interactive group-change `<Select>` inside it).
   - `WorkspaceLaunchPage.tsx:70,124` exposes raw `operation.stage` and `quote.expectedInterruption` instead of reusing `resizeInterruptionText()`.
   - `PublisherPage.tsx:287,404,425-432` displays raw English `log.stage` (`queued`, `validating`) and jumps its submit button between columns inside the 2-column `<fieldset>` grid.
   - `SourceState.tsx:59` exposes `原因代码：${source.reasonCode}` by default to customers.

## 4. Admin Console: UniFi-Inspired Interaction Architecture (`/admin/*`)

UniFi Network/Console excels at managing large fleets of users, devices, and
policies without cognitive sprawl by applying five strict patterns:
**clean mode switching, segmented entity filtering, dense scannable tables,
persistent right slide-over inspector drawers with inline switches/tabs, and
instant SWR navigation**.

### Proposed Structural Evolution

1. **Workspace Mode Switcher (Instead Of 12-Item Mixed Sidebar)**:
   - Separate `个人工作台` (`/console/*`) and `平台管理` (`/admin/*`) via a clean top-of-sidebar mode segmented switcher so operators stay focused on the active context without scrolling past 5 customer + 7 admin links.
2. **Converge 7 Fragmented Admin Destinations Into 5 Cohesive Domains**:
   - **`运维总览` (`/admin/overview`)**: Single compact health + business KPI strip (`外部客户余额池`, `外部客户消费`, `活跃 Workspace`, `服务域健康 4/4`), **real actionable alerts only** (zero permanent `"reconciliation_owner_retired"` or `"owner_aggregate_not_available"` warnings), and direct drill-down links.
   - **`用户与权限` (`/admin/accounts`, absorbing `/admin/tenants`)**:
     - Top segmented group bar: `OPL Cloud 客户` (default) | `待分类` | `内部与测试` | `全部 Gateway 用户`.
     - Scannable single-line density table (avatar + email + segment tag, compact capability summary, balance + monthly spend, status dot) with batch classification action bar.
     - **UniFi Slide-Over Inspector Drawer** with 4 clean inner tabs:
       1. *概览与分类*: commercial segment selector (`对外商业客户` / `内部员工` / `测试账号`), billing group/notes, usage summary;
       2. *产品权限*: compact **Switch toggle rows** (replacing `Badge + Button` double controls per row) for `Workspace 新购`, `Link Relay`, `NetFleet`, `平台管理员`, and restricted software packages;
       3. *余额与账本*: inline `充值 / 扣减 / 业务退款` form + live operation status + recent wallet records (removing the need for separate `/admin/tenants` modal hopping);
       4. *生命周期与诊断*: personal Tenant suspend/reenable + collapsible technical IDs.
   - **`工作空间与资源` (`/admin/resources`)**:
     - Replace the bottom static `ResourceDetail` empty box with a **UniFi Slide-Over Inspector Drawer** opened on row click (keeping the table full-height); hide columns that are permanently unavailable on the current Fabric contract from the main summary table and keep provider details inside the drawer.
   - **`系统与运维` (`/admin/system`)**:
     - Tabbed container unifying:
       1. *服务健康* (the 4 genuine owners: `Gateway`, `Fabric`, `Workspace Runtime`, `Ledger`);
       2. *平台公告* (absorbing `/admin/announcements` or keeping direct link);
       3. *Agent 构建 Runtime 目录* (moved cleanly out of the health stack, labeled explicitly as build-time Runtime base images, sorted by default/status/date, defaulting to `已批准` with inline `设为默认` & `弃用/恢复` controls).
   - **`财务与回执` (`/admin/receipts`, replacing dead `/admin/billing`)**:
     - Retire the dead Control Plane `reconciliation` page (`/admin/billing`) and build on existing native BFF routes (`GET /api/v2/admin/receipts`, `GET /api/v2/admin/recharge-records`) for platform financial auditability.

### Instant Navigation & Perceived Performance

- Keep `<ConsoleShell>` mounted across all route changes once authenticated.
- Adopt **SWR (Stale-While-Revalidate)** everywhere: render cached state immediately on tab switch while revalidating silently in the background (never clear `value` to `null` on refresh).
- Prefetch primary navigation tabs on idle + `onMouseEnter`/`onFocus` in `ConsoleShell`, coupled with bounded BFF concurrency fan-out.

## 5. Phased Rollout Plan

- **Phase A — Debug & Performance Track (Immediate Execution)**:
  - Fix `/admin/accounts` 403 `ListServiceEntitlements` authorization context mismatch.
  - Retire dead `/admin/billing` reconciliation nav entry & 5th `controlPlane` health slot; add real concurrent `Ledger` & `Fabric` health/resource aggregation in `operator_native.go`.
  - Remove route-change shell unmount, add SWR + hover/focus route prefetch + scroll-to-top + unified topbar refresh; parallelize BFF `operator_workspaces` and `operator_native` loops.
  - Expose `PUT /api/v2/admin/catalog/runtime-versions/{versionId}/status` and upgrade `AdminRuntimeManager` sorting, filtering, default-policy, and status actions.
  - Fix the 4 high-impact UI bugs (`WorkspaceTransactionsPanel` bar chart, `<dl><dl>` nesting, mobile `.topbar-actions` hiding buttons, duplicate account drawer close `X`).
- **Phase B — User Commercial Segmentation & Tenant Convergence (Decisions Q1–Q4 Approved)**:
  - Add `tenant.account_classifications` migration, RPCs, `EnrollGatewayAccount`, BFF projections, commercial-only overview aggregation, standard commercial bundle default-admission template (`external_commercial`, preserving `allowlist_only` exceptions), fail-closed API-only isolation on non-commercial segments, and `/admin/accounts` + `/admin/tenants` convergence.
- **Phase C — Design System Consolidation & Full UI Overhaul**:
  - Consolidate `styles.css` + `sub2api-style.css` + `components.css` into one unified token/component layer fixing all 7 WCAG AA contrast pairs, locking the 3-step `>=13px` typography scale, loading `Inter` cleanly, enforcing `prefers-reduced-motion`, redesigning Public Home + Login + Customer Console, and rolling out the UniFi-style Admin Console.
