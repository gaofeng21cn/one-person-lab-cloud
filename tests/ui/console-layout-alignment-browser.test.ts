import assert from "node:assert/strict";
import test from "node:test";

import type { Page, Route } from "playwright";

import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { viteClientWithoutHmrTransport } from "../../tools/console-browser-qa.ts";
import {
  cloudOperatorHealth,
  cloudOperatorSession,
  cloudBrowserSession,
  fulfillJson,
  routeCloudConsole,
  type CloudRouteOverride
} from "./cloud-browser-session.ts";

/*
 * 页面网格对齐回归：每个页面都不允许出现「内容跑出容器盒」的情况，
 * 包括面板内表格容器向右溢出、表头/单元格文字压到相邻列、窄屏下卡片被挤出面板，
 * 以及同一列内面板标题左边界不一致。
 */
const ROUTES: Array<{ path: string; admin?: boolean }> = [
  { path: "/console/overview" },
  { path: "/console/workspaces" },
  { path: "/console/workspaces/new" },
  { path: "/console/workspaces/ws-1" },
  { path: "/console/workspaces/ws-1/models" },
  { path: "/console/agents" },
  { path: "/console/publisher" },
  { path: "/console/api" },
  { path: "/console/api/usage" },
  { path: "/console/api/keys" },
  { path: "/console/billing" },
  { path: "/console/announcements" },
  { path: "/console/connections" },
  { path: "/admin/overview", admin: true },
  { path: "/admin/accounts", admin: true },
  { path: "/admin/tenants", admin: true },
  { path: "/admin/billing", admin: true },
  { path: "/admin/resources", admin: true },
  { path: "/admin/receipts", admin: true },
  { path: "/admin/system", admin: true },
  { path: "/admin/system?tab=catalog", admin: true },
  { path: "/admin/system?tab=runtime", admin: true },
  { path: "/admin/services", admin: true },
  { path: "/admin/announcements", admin: true }
];

const VIEWPORTS = [
  { name: "desktop", width: 1440, height: 950 },
  { name: "laptop", width: 1280, height: 900 },
  { name: "tablet", width: 1024, height: 900 },
  { name: "mobile", width: 390, height: 844 }
];

interface Finding { where: string; detail: string }

interface MeasurementReport {
  overflow: { clientWidth: number; scrollWidth: number };
  boxes: Array<{ el: string; excessX: number; textOverflow: number; children: Array<{ el: string; overRight: number; overLeft: number }> }>;
  tables: Array<{ table: string; rows: Array<{ cell: string; header: string; overflow: number }> }>;
  panelTitleSpread?: Array<{ left: number; xs: Array<{ x: number; count: number }> }>;
}

/** 把页面测量结果转换成对齐缺陷列表。 */
function toFindings(report: MeasurementReport): Finding[] {
  const findings: Finding[] = [];
  if (report.overflow.scrollWidth > report.overflow.clientWidth + 1) {
    findings.push({ where: "document", detail: `页面横向溢出 ${report.overflow.scrollWidth} > ${report.overflow.clientWidth}` });
  }
  for (const box of report.boxes) {
    const detail = box.children.length
      ? `子元素 ${box.children.map((child) => `${child.el}+${child.overRight}/-${child.overLeft}`).join(", ")}`
      : `文本 +${box.textOverflow}`;
    findings.push({ where: box.el, detail: `内容超出盒子 scroll+${box.excessX}px ${detail}` });
  }
  for (const table of report.tables) {
    for (const row of table.rows) {
      findings.push({ where: table.table, detail: `${row.cell}「${row.header}」超出单元格 ${row.overflow}px` });
    }
  }
  for (const spread of report.panelTitleSpread || []) {
    findings.push({ where: "panel-title", detail: `panelLeft=${spread.left} 标题左边界 ${spread.xs.map((item) => `${item.x}(${item.count})`).join(" ")}` });
  }
  return findings;
}


const MEASURE = `(() => {
  // 2px：吸收不同操作系统字体回退带来的亚像素差异，真实缺陷均远大于此
  const TOLERANCE = 2;
  const round = (value) => Math.round(value * 100) / 100;
  const describe = (el) => {
    const cls = typeof el.className === "string" ? el.className.split(/\\s+/).filter(Boolean).slice(0, 3).join(".") : "";
    return el.tagName.toLowerCase() + (cls ? "." + cls : "");
  };
  const visible = (el) => {
    const style = getComputedStyle(el);
    if (style.display === "none" || style.visibility === "hidden") return false;
    const rect = el.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0;
  };
  // SDK Button 的图标包装 span 比 svg 窄 4px（对称溢出），是组件库内部尺寸，不是布局缺陷
  const skip = (el) => el.closest("[aria-hidden='true']") || el.classList.contains("sr-only") || el.tagName === "SVG" || el.tagName === "TR" || el.tagName === "TBODY" || el.tagName === "THEAD" || String(el.className).includes("_ButtonInner_");
  const report = { overflow: null, boxes: [], tables: [], panels: [] };
  const doc = document.documentElement;
  report.overflow = { clientWidth: doc.clientWidth, scrollWidth: doc.scrollWidth };

  for (const el of document.querySelectorAll("body *")) {
    if (!visible(el) || skip(el)) continue;
    const style = getComputedStyle(el);
    const excess = el.scrollWidth - el.clientWidth;
    const verticalExcess = el.scrollHeight - el.clientHeight;
    const scrollable = style.overflowX === "auto" || style.overflowX === "scroll" || style.overflowY === "auto" || style.overflowY === "scroll";
    if (excess <= 1 && verticalExcess <= 1) continue;
    if (scrollable) continue;
    const rect = el.getBoundingClientRect();
    const contentRight = rect.right - parseFloat(style.borderRightWidth) - parseFloat(style.paddingRight);
    const contentLeft = rect.left + parseFloat(style.borderLeftWidth) + parseFloat(style.paddingLeft);
    const children = Array.from(el.children).filter((child) => visible(child)).map((child) => {
      const childRect = child.getBoundingClientRect();
      const childStyle = getComputedStyle(child);
      const clips = childStyle.overflowX === "hidden" || childStyle.overflowX === "clip";
      return {
        el: describe(child),
        overRight: clips ? 0 : round(childRect.right - contentRight),
        overLeft: clips ? 0 : round(contentLeft - childRect.left),
        width: round(childRect.width)
      };
    }).filter((item) => item.overRight > TOLERANCE || item.overLeft > TOLERANCE);
    const range = document.createRange();
    range.selectNodeContents(el);
    const rects = Array.from(range.getClientRects());
    const textOverflow = rects.length ? round(Math.max(...rects.map((item) => item.right)) - contentRight) : 0;
    if (children.length === 0 && textOverflow <= TOLERANCE && excess <= 2 && verticalExcess <= 2) continue;
    // 单行省略号是既有的、可见的截断设计，不属于“内容跑出盒子”的对齐缺陷
    const ownText = Array.from(el.childNodes).some((node) => node.nodeType === 3 && (node.textContent || "").trim().length > 0);
    if (ownText && style.textOverflow === "ellipsis" && (style.overflowX === "hidden" || style.overflowX === "clip")) continue;
    report.boxes.push({ el: describe(el), excessX: excess, excessY: verticalExcess, textOverflow, width: round(rect.width), overflowX: style.overflowX, overflowY: style.overflowY, text: (el.textContent || "").trim().slice(0, 30), children: children.slice(0, 4) });
  }

  for (const table of document.querySelectorAll("table")) {
    if (!visible(table)) continue;
    const cells = Array.from(table.querySelectorAll("thead tr:last-child > th, tbody > tr:first-child > td"));
    const rows = [];
    for (const cell of cells) {
      if (!visible(cell)) continue;
      const style = getComputedStyle(cell);
      const rect = cell.getBoundingClientRect();
      const contentWidth = rect.width - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight) - parseFloat(style.borderLeftWidth) - parseFloat(style.borderRightWidth);
      const range = document.createRange();
      range.selectNodeContents(cell);
      const rects = Array.from(range.getClientRects());
      const textWidth = rects.length ? Math.max(...rects.map((item) => item.right)) - Math.min(...rects.map((item) => item.left)) : 0;
      let childOverflow = 0;
      for (const child of Array.from(cell.children)) {
        if (!visible(child)) continue;
        const childStyle = getComputedStyle(child);
        if (childStyle.overflowX === "hidden" || childStyle.overflowX === "clip") continue;
        const childRect = child.getBoundingClientRect();
        childOverflow = Math.max(childOverflow, childRect.right - (rect.right - parseFloat(style.paddingRight)));
      }
      // 单元格内被 overflow:hidden 裁切的文本（省略号）不算溢出
      const clippedText = Array.from(cell.querySelectorAll("*")).some((child) => {
        const childStyle = getComputedStyle(child);
        return (childStyle.overflowX === "hidden" || childStyle.overflowX === "clip") && String(child.textContent || "").trim().length > 0;
      });
      const overflow = Math.max(clippedText ? 0 : textWidth - contentWidth, childOverflow);
      if (overflow <= TOLERANCE) continue;
      rows.push({ cell: cell.tagName + ":" + (cell.cellIndex + 1), header: (cell.textContent || "").trim().slice(0, 20), overflow: round(overflow), contentWidth: round(contentWidth), textWidth: round(textWidth), childOverflow: round(childOverflow) });
    }
    if (rows.length) report.tables.push({ table: describe(table), wrapWidth: round((table.closest(".table-wrap") || table).getBoundingClientRect().width), rows });
  }

  // 只有左边界相同的面板才要求标题对齐（并排面板本就处于不同列）
  const byLeft = new Map();
  for (const panel of document.querySelectorAll(".panel")) {
    if (!visible(panel)) continue;
    const title = panel.querySelector(".panel-title h2, .panel-title strong, .workspace-heading h2");
    if (!title || !visible(title)) continue;
    const left = round(panel.getBoundingClientRect().left);
    const x = round(title.getBoundingClientRect().left);
    const entry = byLeft.get(left) || { xs: new Map(), cls: [] };
    entry.xs.set(x, (entry.xs.get(x) || 0) + 1);
    entry.cls.push(describe(panel));
    byLeft.set(left, entry);
    report.panels.push({ cls: describe(panel), titleX: x, panelLeft: left });
  }
  const spreads = [];
  for (const [left, entry] of byLeft) {
    if (entry.xs.size <= 1) continue;
    spreads.push({ left, xs: Array.from(entry.xs.entries()).map(([x, count]) => ({ x, count })) });
  }
  if (spreads.length) report.panelTitleSpread = spreads;
  return report;
})()`;

async function login(page: Page, origin: string, admin: boolean, overrides?: CloudRouteOverride[]) {
  // The Console has one track: the session and every read live on the BFF, so
  // the layout lane answers that surface instead of a retired one.
  await routeCloudConsole(page, { session: admin ? cloudOperatorSession : cloudBrowserSession, overrides });
  const credentials = admin ? CONSOLE_DEMO_CREDENTIALS.admin : CONSOLE_DEMO_CREDENTIALS.customer;
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.getByLabel("邮箱").fill(credentials.email);
  await page.getByLabel("密码").fill(credentials.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await page.waitForURL(/\/console\/overview$/);
}

test("Console pages keep table, card and panel content inside their boxes", { timeout: 240_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const failures: Finding[] = [];
  try {
    for (const viewport of VIEWPORTS) {
      const context = await browser.newContext({ viewport: { width: viewport.width, height: viewport.height } });
      await context.route("**/@vite/client", (route) => route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport }));
      try {
        for (const admin of [false, true]) {
          const page = await context.newPage();
          await login(page, demo.origin, admin);
          for (const route of ROUTES) {
            if (Boolean(route.admin) !== admin) continue;
            await page.goto(`${demo.origin}${route.path}`, { waitUntil: "networkidle" });
            if (route.path === "/admin/resources") {
              const detailButton = page.getByRole("button", { name: "查看资源", exact: true }).first();
              if (await detailButton.count()) {
                await detailButton.click();
                await page.waitForTimeout(400);
              }
            }
            await page.waitForTimeout(150);
            const report = await page.evaluate(MEASURE) as MeasurementReport;
            for (const finding of toFindings(report)) {
              failures.push({ where: `${viewport.name}(${viewport.width}) ${route.path} ${finding.where}`, detail: finding.detail });
            }
          }
          await page.close();
        }
      } finally {
        await context.close();
      }
    }
  } finally {
    await browser.close();
    await demo.close();
  }
  assert.deepEqual(failures, []);
});

test("Account and purchase labels keep their full text where the container has room", { timeout: 90_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 950 } });
    await login(page, demo.origin, true);
    await page.goto(`${demo.origin}/admin/accounts`, { waitUntil: "networkidle" });
    await page.getByRole("heading", { level: 2, name: "用户与权限", exact: true }).waitFor({ state: "visible" });
    const labels = await page.evaluate(() => {
      const truncated = (el: Element) => (el as HTMLElement).scrollWidth > (el as HTMLElement).clientWidth + 1;
      const emails = Array.from(document.querySelectorAll(".operator-account-identity__text strong"))
        .filter((el) => el.getBoundingClientRect().width > 0);
      const badges = Array.from(document.querySelectorAll(".account-status-stack [class*='_Badge_']"))
        .filter((el) => el.getBoundingClientRect().width > 0);
      return {
        emails: emails.map((el) => ({ text: (el.textContent || "").trim(), truncated: truncated(el) })),
        badges: badges.map((el) => ({ text: (el.textContent || "").trim(), truncated: truncated(el) }))
      };
    });
    assert.ok(labels.emails.length > 0, "account identity emails should be rendered");
    for (const email of labels.emails) {
      assert.equal(email.truncated, false, `${email.text} should not be truncated at 1440`);
    }
    for (const badge of labels.badges) {
      assert.equal(badge.truncated, false, `${badge.text} badge should not be truncated at 1440`);
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Admin account controls keep a stable narrow-screen rhythm", { timeout: 90_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const page = await browser.newPage({ viewport: { width: 390, height: 844 } });
    await login(page, demo.origin, true);
    for (const width of [390, 572]) {
      await page.setViewportSize({ width, height: 844 });
      await page.goto(`${demo.origin}/admin/accounts`, { waitUntil: "networkidle" });
      const layout = await page.evaluate(() => {
        const actions = document.querySelector<HTMLElement>(".operator-accounts-panel-actions");
        const segmentBar = document.querySelector<HTMLElement>(".operator-accounts-segments");
        const filterBar = document.querySelector<HTMLElement>(".ss-filter-bar");
        const buttons = Array.from(document.querySelectorAll<HTMLElement>(".operator-accounts-panel-actions > .ui-button"));
        return {
          documentWidth: document.documentElement.scrollWidth,
          viewportWidth: window.innerWidth,
          actionDisplay: actions ? getComputedStyle(actions).display : "",
          segmentWrap: segmentBar ? getComputedStyle(segmentBar).flexWrap : "",
          filterWrap: filterBar ? getComputedStyle(filterBar).flexWrap : "",
          buttons: buttons.map((button) => ({ width: button.getBoundingClientRect().width, height: button.getBoundingClientRect().height }))
        };
      });
      assert.equal(layout.documentWidth, layout.viewportWidth, `${width}px account page should not overflow horizontally`);
      assert.equal(layout.actionDisplay, "grid", `${width}px account actions should use the narrow-screen grid`);
      assert.equal(layout.segmentWrap, "nowrap", `${width}px account segments should remain one row`);
      assert.equal(layout.filterWrap, "nowrap", `${width}px account filters should remain one row`);
      assert.ok(layout.buttons.length === 3, "account actions should render all three controls");
      assert.ok(layout.buttons.every(({ height }) => height >= 44), `${width}px account actions should keep touch-sized controls`);
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Typography, header alignment and container inset stay within design-system bounds", { timeout: 240_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const issues: string[] = [];
  const EXTRA_ROUTES: Array<{ path: string; surface: "public" | "customer" | "admin" }> = [
    { path: "/", surface: "public" },
    { path: "/login", surface: "public" },
    { path: "/console/workspaces/ws-1?tab=billing", surface: "customer" },
    { path: "/console/workspaces/ws-1?tab=security", surface: "customer" },
    ...ROUTES.map((route) => ({ path: route.path, surface: route.admin ? "admin" as const : "customer" as const }))
  ];
  try {
    for (const viewport of [
      { name: "desktop", width: 1440, height: 950 },
      { name: "mobile", width: 390, height: 844 }
    ]) {
      const context = await browser.newContext({ viewport: { width: viewport.width, height: viewport.height } });
      await context.route("**/@vite/client", (route) => route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport }));
      try {
        for (const surface of ["public", "customer", "admin"] as const) {
          const page = await context.newPage();
          if (surface !== "public") await login(page, demo.origin, surface === "admin");
          for (const route of EXTRA_ROUTES) {
            if (route.surface !== surface) continue;
            await page.goto(`${demo.origin}${route.path}`, { waitUntil: "networkidle" });
            await page.waitForTimeout(150);
            const check = await page.evaluate((vpName) => {
              const problems: string[] = [];
              const visible = (el: Element) => {
                const style = getComputedStyle(el);
                if (style.display === "none" || style.visibility === "hidden" || parseFloat(style.opacity) === 0) return false;
                const rect = el.getBoundingClientRect();
                return rect.width > 0.5 && rect.height > 0.5;
              };
              const desc = (el: Element) => {
                const cls = typeof el.className === "string" ? el.className.split(/\s+/).filter(Boolean).slice(0, 2).join(".") : "";
                return el.tagName.toLowerCase() + (cls ? `.${cls}` : "");
              };

              // 1. Readable font-size (>=13px) and standard weights (400/500/600/700)
              const seen = new Set<Element>();
              const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
              let textNode: Node | null;
              while ((textNode = walker.nextNode())) {
                if (!textNode.textContent?.trim()) continue;
                const el = textNode.parentElement;
                if (!el || seen.has(el) || !visible(el) || el.closest("[aria-hidden='true']") || el.classList.contains("sr-only")) continue;
                seen.add(el);
                const style = getComputedStyle(el);
                const fs = parseFloat(style.fontSize);
                const fw = parseInt(style.fontWeight, 10);
                if (fs < 12.9) problems.push(`font-size=${fs}px on ${desc(el)} ("${textNode.textContent.trim().slice(0, 20)}")`);
                if (![400, 500, 600, 700].includes(fw)) problems.push(`odd font-weight=${fw} on ${desc(el)}`);
              }

              // 2. Desktop topbar and main page content share identical left edge
              if (vpName === "desktop") {
                const h1 = document.querySelector(".topbar h1");
                const crumb = document.querySelector(".topbar-surface-crumb");
                const pc = document.querySelector(".page-content");
                const firstBlock = pc ? Array.from(pc.children).find(visible) : null;
                const tbLeft = crumb && visible(crumb) ? crumb : h1;
                if (tbLeft && firstBlock && visible(tbLeft)) {
                  const delta = Math.abs(tbLeft.getBoundingClientRect().left - firstBlock.getBoundingClientRect().left);
                  if (delta > 2) problems.push(`topbar-content left misalignment delta=${delta.toFixed(1)}px`);
                }
              }

              // 3. No text or interactive button hugging bordered panel edges (< 12px)
              for (const box of document.querySelectorAll(".panel, .overview-summary")) {
                if (!visible(box)) continue;
                const bs = getComputedStyle(box);
                if (bs.borderTopWidth === "0px" && bs.borderLeftWidth === "0px") continue;
                const br = box.getBoundingClientRect();
                if (br.width < 120 || br.height < 40) continue;

                const boxWalker = document.createTreeWalker(box, NodeFilter.SHOW_TEXT);
                let tn: Node | null;
                while ((tn = boxWalker.nextNode())) {
                  if (!tn.textContent?.trim()) continue;
                  const parent = tn.parentElement;
                  if (!parent || !visible(parent) || parent.closest("[aria-hidden='true']") || parent.classList.contains("sr-only")) continue;
                  const scrollHost = parent.closest(".table-wrap, .ss-filter-bar, .operator-accounts-segments, [role='radiogroup']");
                  if (scrollHost && scrollHost.scrollWidth > scrollHost.clientWidth + 2) continue;
                  const range = document.createRange();
                  range.selectNodeContents(tn);
                  const rect = range.getBoundingClientRect();
                  if (rect.width <= 0.5 || rect.height <= 0.5) continue;
                  const dL = rect.left - br.left;
                  const dR = br.right - rect.right;
                  if ((dL >= -1 && dL < 11.5) || (dR >= -1 && dR < 11.5)) {
                    problems.push(`tight text inside ${desc(box)} (dL=${dL.toFixed(1)}, dR=${dR.toFixed(1)}): "${tn.textContent.trim().slice(0, 20)}"`);
                  }
                }
                for (const btn of box.querySelectorAll(":scope > button, :scope > .panel-body > .panel-actions > button, :scope > .workspace-actions > button")) {
                  if (!visible(btn)) continue;
                  const rect = btn.getBoundingClientRect();
                  const dL = rect.left - br.left;
                  const dR = br.right - rect.right;
                  if ((dL >= -1 && dL < 11.5) || (dR >= -1 && dR < 11.5)) {
                    problems.push(`tight button inside ${desc(box)} (dL=${dL.toFixed(1)}, dR=${dR.toFixed(1)}): "${(btn.textContent || "").trim().slice(0, 20)}"`);
                  }
                }
              }

              return problems;
            }, viewport.name);

            for (const item of check) {
              issues.push(`${viewport.name} ${route.path}: ${item}`);
            }
          }
          await page.close();
        }
      } finally {
        await context.close();
      }
    }
  } finally {
    await browser.close();
    await demo.close();
  }
  assert.deepEqual(issues, []);
});

test("Dual-viewport (965x900 & 1440x900) layout fixes and feature-disabled panel gating", { timeout: 120_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    for (const vp of [
      { name: "split-965", width: 965, height: 900 },
      { name: "desktop-1440", width: 1440, height: 900 }
    ]) {
      const context = await browser.newContext({ viewport: { width: vp.width, height: vp.height } });
      await context.route("**/@vite/client", (route) => route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport }));
      try {
        const page = await context.newPage();
        const errors: string[] = [];
        page.on("pageerror", (err) => errors.push(`pageerror: ${err.message}`));
        page.on("console", (msg) => {
          if (msg.type() === "error") errors.push(`console.error: ${msg.text()}`);
        });

        const usageTableOverride: CloudRouteOverride = async (route, path, method) => {
          if (path === "/api/v2/gateway/usage" && method === "GET") {
            await fulfillJson(route, {
              items: [
                {
                  apiKeyId: "key-fixture",
                  apiKeyName: "Default Key",
                  requestId: "req-layout-1",
                  createdAt: "2026-08-26T00:00:00Z",
                  model: "gpt-5.4",
                  inboundEndpoint: "/v1/responses",
                  requestType: "sync",
                  inputTokens: "100",
                  outputTokens: "20",
                  cacheCreationTokens: "0",
                  cacheReadTokens: "0",
                  actualCostUSDMicros: "15000",
                  durationMs: "100",
                  firstTokenMs: "20"
                }
              ],
              total: "1",
              page: 1,
              pageSize: 20,
              pages: 1
            });
            return true;
          }
          return false;
        };
        await login(page, demo.origin, true, [usageTableOverride]);

        await page.goto(`${demo.origin}/console/api/usage`, { waitUntil: "networkidle" });
        await page.locator(".gateway-usage-current-key").waitFor({ state: "visible" });
        await page.locator(".gateway-usage-table").waitFor({ state: "visible" });
        const usageMetrics = await page.evaluate(() => {
          const keyBox = document.querySelector(".gateway-usage-current-key")?.getBoundingClientRect();
          const thead = document.querySelector(".gateway-usage-table thead")?.getBoundingClientRect();
          return {
            keyBoxWidth: keyBox?.width ?? 0,
            theadHeight: thead?.height ?? 0,
            overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth
          };
        });
        assert.ok(usageMetrics.keyBoxWidth >= 200, `${vp.name} gateway-usage-current-key width >= 200 (got ${usageMetrics.keyBoxWidth})`);
        assert.ok(usageMetrics.theadHeight > 0 && usageMetrics.theadHeight < 60, `${vp.name} usage table thead height < 60 (got ${usageMetrics.theadHeight})`);
        assert.ok(usageMetrics.overflowX <= 1, `${vp.name} /console/api/usage overflowX=${usageMetrics.overflowX}`);

        await page.goto(`${demo.origin}/admin/services`, { waitUntil: "networkidle" });
        await page.locator(".admin-services-table").waitFor({ state: "visible" });
        const servicesMetrics = await page.evaluate(() => {
          const theads = Array.from(document.querySelectorAll(".admin-services-table thead, .admin-oidc-clients-table thead"))
            .filter((el) => el.getBoundingClientRect().height > 0)
            .map((el) => el.getBoundingClientRect().height);
          const badges = Array.from(document.querySelectorAll(".ui-badge"))
            .filter((el) => el.getBoundingClientRect().height > 0)
            .map((el) => el.getBoundingClientRect().height);
          const clippedButtons = Array.from(document.querySelectorAll(".admin-services-table .runtime-row-actions button"))
            .filter((btn) => {
              const r = btn.getBoundingClientRect();
              const table = btn.closest(".ops-table")?.getBoundingClientRect();
              return r.width > 0 && table ? r.right > table.right + 1 : false;
            }).length;
          return {
            maxTheadHeight: Math.max(0, ...theads),
            maxBadgeHeight: Math.max(0, ...badges),
            clippedButtons,
            overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth
          };
        });
        assert.ok(servicesMetrics.maxTheadHeight > 0 && servicesMetrics.maxTheadHeight < 60, `${vp.name} services thead height < 60 (got ${servicesMetrics.maxTheadHeight})`);
        assert.ok(servicesMetrics.maxBadgeHeight <= 34, `${vp.name} badge stays single-line (got ${servicesMetrics.maxBadgeHeight})`);
        assert.equal(servicesMetrics.clippedButtons, 0, `${vp.name} .admin-services-table action buttons fit inside table`);
        assert.ok(servicesMetrics.overflowX <= 1, `${vp.name} /admin/services overflowX=${servicesMetrics.overflowX}`);

        await page.getByRole("radio", { name: /登录客户端/ }).click();
        await page.locator(".admin-oidc-clients-table").waitFor({ state: "visible" });
        if (vp.width >= 1200) {
          await page.setViewportSize({ width: 1202, height: 900 });
          const oidc1202 = await page.evaluate(() => {
            const wrap = document.querySelector(".admin-oidc-clients-table");
            const table = wrap?.querySelector(".ops-table");
            const wr = wrap?.getBoundingClientRect();
            const tr = table?.getBoundingClientRect();
            const clippedButtons = Array.from(document.querySelectorAll(".admin-oidc-clients-table .runtime-row-actions button"))
              .filter((btn) => {
                const r = btn.getBoundingClientRect();
                return r.width > 0 && wr ? r.right > wr.right + 1 : false;
              }).length;
            return {
              wrapClientW: wrap?.clientWidth ?? 0,
              wrapScrollW: wrap?.scrollWidth ?? 0,
              tableRightOverflow: wr && tr ? Math.round((tr.right - wr.right) * 100) / 100 : 999,
              clippedButtons
            };
          });
          assert.ok(oidc1202.wrapScrollW <= oidc1202.wrapClientW + 1, `1202px .admin-oidc-clients-table fits without horizontal scroll (${oidc1202.wrapScrollW} <= ${oidc1202.wrapClientW})`);
          assert.ok(oidc1202.tableRightOverflow <= 1, `1202px .admin-oidc-clients-table right edge fits wrap (${oidc1202.tableRightOverflow})`);
          assert.equal(oidc1202.clippedButtons, 0, "1202px .admin-oidc-clients-table action buttons fit inside container");
          await page.setViewportSize({ width: vp.width, height: vp.height });
        }

        await page.goto(`${demo.origin}/admin/system?tab=features`, { waitUntil: "networkidle" });
        await page.locator(".feature-flags-toolbar > .metric-row").waitFor({ state: "visible" });
        await page.locator(".feature-flag-card").first().waitFor({ state: "visible" });
        await page.getByRole("button", { name: "全部分组" }).waitFor({ state: "visible" });
        await page.getByRole("button", { name: "零使用" }).waitFor({ state: "visible" });
        const featureMetrics = await page.evaluate(() => {
          const panel = document.querySelector(".feature-flags-panel");
          const toolbar = document.querySelector(".feature-flags-toolbar");
          const metricRow = document.querySelector(".feature-flags-toolbar > .metric-row");
          const inlineTitle = document.querySelector(".feature-flags-panel .panel-title__inline");
          const svg = inlineTitle?.querySelector("svg")?.getBoundingClientRect();
          const h2 = inlineTitle?.querySelector("h2")?.getBoundingClientRect();
          const cards = metricRow ? Array.from(metricRow.children).map((el) => el.getBoundingClientRect()) : [];
          const flagCards = Array.from(document.querySelectorAll(".feature-flag-card"));
          const headBadges = Array.from(document.querySelectorAll(".feature-flag-card__head .ui-badge"));
          const envCodes = Array.from(document.querySelectorAll(".feature-flag-card__meta code"));
          const panelRect = panel?.getBoundingClientRect();
          const toolbarRect = toolbar?.getBoundingClientRect();
          const panelStyle = panel ? getComputedStyle(panel) : null;
          const panelInnerWidth = panel && panelStyle && panelRect
            ? panelRect.width - parseFloat(panelStyle.paddingLeft) - parseFloat(panelStyle.paddingRight) - parseFloat(panelStyle.borderLeftWidth) - parseFloat(panelStyle.borderRightWidth)
            : 0;
          const toolbarWidth = toolbarRect?.width ?? 0;
          const metricWidth = metricRow?.getBoundingClientRect().width ?? 0;
          const rowTops = new Set(cards.map((r) => Math.round(r.top)));
          const firstMetricRect = cards[0];
          const lastMetricRect = cards[cards.length - 1];
          const cardInsets = panelRect
            ? flagCards.map((el) => {
                const r = el.getBoundingClientRect();
                return { left: r.left - panelRect.left, right: panelRect.right - r.right, bottom: panelRect.bottom - r.bottom };
              })
            : [];
          return {
            titleCenterDelta: svg && h2 ? Math.abs((svg.top + svg.height / 2) - (h2.top + h2.height / 2)) : 999,
            metricRatio: panelInnerWidth > 0 ? metricWidth / panelInnerWidth : 0,
            toolbarRatio: panelInnerWidth > 0 ? toolbarWidth / panelInnerWidth : 0,
            cardCount: cards.length,
            flagCardCount: flagCards.length,
            rowTopCount: rowTops.size,
            metricLeftInset: panelRect && firstMetricRect ? firstMetricRect.left - panelRect.left : 0,
            metricRightInset: panelRect && lastMetricRect ? panelRect.right - lastMetricRect.right : 0,
            minCardLeftInset: cardInsets.length ? Math.min(...cardInsets.map((c) => c.left)) : 0,
            minCardRightInset: cardInsets.length ? Math.min(...cardInsets.map((c) => c.right)) : 0,
            lastCardBottomInset: cardInsets.length ? cardInsets[cardInsets.length - 1].bottom : 0,
            minBadgeHeight: headBadges.length ? Math.min(...headBadges.map((el) => el.getBoundingClientRect().height)) : 0,
            minEnvCodeHeight: envCodes.length ? Math.min(...envCodes.map((el) => el.getBoundingClientRect().height)) : 0,
            overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth
          };
        });
        assert.ok(featureMetrics.titleCenterDelta < 10, `${vp.name} panel-title icon/h2 horizontal delta=${featureMetrics.titleCenterDelta}`);
        assert.ok(featureMetrics.metricRatio >= 0.8, `${vp.name} metric-row fills panel (${featureMetrics.metricRatio.toFixed(2)})`);
        assert.ok(featureMetrics.toolbarRatio >= 0.8, `${vp.name} toolbar fills panel (${featureMetrics.toolbarRatio.toFixed(2)})`);
        assert.equal(featureMetrics.cardCount, 4, `${vp.name} metric-row has 4 cards`);
        assert.ok(featureMetrics.flagCardCount > 0, `${vp.name} feature flag cards render`);
        const expectedRows = vp.width >= 1100 ? 1 : 2;
        assert.equal(featureMetrics.rowTopCount, expectedRows, `${vp.name} 4 metric cards lay out in ${expectedRows} row(s)`);
        assert.ok(featureMetrics.metricLeftInset >= 14 && featureMetrics.metricRightInset >= 14, `${vp.name} metric cards inset inside panel (left=${featureMetrics.metricLeftInset}, right=${featureMetrics.metricRightInset})`);
        assert.ok(featureMetrics.minCardLeftInset >= 14 && featureMetrics.minCardRightInset >= 14, `${vp.name} flag cards inset inside panel (left=${featureMetrics.minCardLeftInset}, right=${featureMetrics.minCardRightInset})`);
        assert.ok(featureMetrics.lastCardBottomInset >= 14, `${vp.name} last flag card has bottom clearance inside panel (${featureMetrics.lastCardBottomInset})`);
        assert.ok(featureMetrics.minBadgeHeight >= 22, `${vp.name} flag badge height >= 22 (got ${featureMetrics.minBadgeHeight})`);
        assert.ok(featureMetrics.minEnvCodeHeight >= 22, `${vp.name} flag env code height >= 22 (got ${featureMetrics.minEnvCodeHeight})`);
        assert.ok(featureMetrics.overflowX <= 1, `${vp.name} /admin/system?tab=features overflowX=${featureMetrics.overflowX}`);

        await page.goto(`${demo.origin}/admin/system`, { waitUntil: "networkidle" });
        await page.locator(".health-card").first().waitFor({ state: "visible" });
        const healthMetrics = await page.evaluate(() => {
          const cards = Array.from(document.querySelectorAll(".health-card"));
          const overflowCards = cards.filter((c) => {
            const p = c.closest(".panel");
            return p ? c.getBoundingClientRect().right > p.getBoundingClientRect().right + 1 : false;
          });
          return {
            count: cards.length,
            overflowCards: overflowCards.length,
            overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth
          };
        });
        assert.ok(healthMetrics.count > 0, `${vp.name} /admin/system renders health cards`);
        assert.equal(healthMetrics.overflowCards, 0, `${vp.name} health-cards fit inside panel`);
        assert.ok(healthMetrics.overflowX <= 1, `${vp.name} /admin/system overflowX=${healthMetrics.overflowX}`);

        assert.deepEqual(errors, [], `${vp.name} produced errors: ${errors.join("; ")}`);
        await page.close();
      } finally {
        await context.close();
      }
    }

    // Disabled-feature nav filtering & FeatureDisabledPanel gating
    const gatingCtx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    await gatingCtx.route("**/@vite/client", (route) => route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport }));
    try {
      const disabledFeatures = {
        gateway_api_keys: true,
        usage_archive_export: false,
        billing_and_receipts: true,
        workspaces_and_agents: false,
        agent_publishing: false,
        runtime_catalog_management: false,
        oidc_provider: true,
        oidc_dynamic_registration: true,
        companion_service_grants: true,
        agent_local_credentials: false,
        restricted_software_delivery: true,
        link_relay_entitlements: true,
        announcements: false,
        tenant_governance: true,
        system_self_update: true
      };
      const featureOverride: CloudRouteOverride = async (route: Route, path: string, method: string) => {
        if (path === "/api/v2/runtime/features" && method === "GET") {
          await fulfillJson(route, { features: disabledFeatures, entries: [] });
          return true;
        }
        return false;
      };

      const customerPage = await gatingCtx.newPage();
      const customerErrors: string[] = [];
      customerPage.on("pageerror", (err) => customerErrors.push(err.message));
      customerPage.on("console", (msg) => {
        if (msg.type() === "error") customerErrors.push(msg.text());
      });
      await routeCloudConsole(customerPage, { session: cloudBrowserSession, overrides: [featureOverride] });
      await customerPage.goto(`${demo.origin}/login`, { waitUntil: "domcontentloaded" });
      await customerPage.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.customer.email);
      await customerPage.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.customer.password);
      const customerFeaturesRead = customerPage.waitForResponse((res) => new URL(res.url()).pathname === "/api/v2/runtime/features");
      await customerPage.getByRole("button", { name: "登录", exact: true }).click();
      await customerPage.waitForURL(/\/console\/overview$/);
      await customerFeaturesRead;
      await customerPage.getByRole("link", { name: "工作空间", exact: true }).waitFor({ state: "detached" });

      assert.equal(await customerPage.getByRole("link", { name: "工作空间", exact: true }).count(), 0);
      await customerPage.goto(`${demo.origin}/console/workspaces`, { waitUntil: "networkidle" });
      await customerPage.locator('[data-disabled-feature="workspaces_and_agents"]').waitFor({ state: "visible" });
      assert.deepEqual(customerErrors, [], `customer gating errors: ${customerErrors.join("; ")}`);
      await customerPage.close();

      const adminPage = await gatingCtx.newPage();
      const adminErrors: string[] = [];
      adminPage.on("pageerror", (err) => adminErrors.push(err.message));
      adminPage.on("console", (msg) => {
        if (msg.type() === "error") adminErrors.push(msg.text());
      });
      await routeCloudConsole(adminPage, { session: cloudOperatorSession, overrides: [featureOverride] });
      await adminPage.goto(`${demo.origin}/login`, { waitUntil: "domcontentloaded" });
      await adminPage.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.admin.email);
      await adminPage.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.admin.password);
      await adminPage.getByRole("button", { name: "登录", exact: true }).click();
      await adminPage.waitForURL(/\/console\/overview$/);

      await adminPage.goto(`${demo.origin}/admin/announcements`, { waitUntil: "networkidle" });
      await adminPage.locator('[data-disabled-feature="announcements"]').waitFor({ state: "visible" });
      await adminPage.getByRole("button", { name: "前往能力开关管理" }).waitFor({ state: "visible" });
      assert.deepEqual(adminErrors, [], `admin gating errors: ${adminErrors.join("; ")}`);
      await adminPage.close();
    } finally {
      await gatingCtx.close();
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Admin system tabs preserve query routing and show loading state before health settles", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    await context.route("**/@vite/client", (route) => route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport }));
    try {
      const page = await context.newPage();
      const errors: string[] = [];
      page.on("pageerror", (err) => errors.push(`pageerror: ${err.message}`));
      page.on("console", (msg) => {
        if (msg.type() === "error") errors.push(`console.error: ${msg.text()}`);
      });

      let holdHealth = true;
      let healthGateResolve!: () => void;
      const healthGate = new Promise<void>((resolve) => { healthGateResolve = resolve; });
      const deferredHealthOverride: CloudRouteOverride = async (route, path, method) => {
        if (path === "/api/v2/operator/health" && method === "GET") {
          if (holdHealth) await healthGate;
          await fulfillJson(route, cloudOperatorHealth());
          return true;
        }
        return false;
      };

      await login(page, demo.origin, true, [deferredHealthOverride]);
      await page.goto(`${demo.origin}/admin/system?tab=features`, { waitUntil: "domcontentloaded" });
      await page.locator(".feature-flags-panel").waitFor({ state: "visible" });
      const bandMetricsTextWhileLoading = await page.locator(".band-metrics").innerText();
      assert.match(bandMetricsTextWhileLoading, /读取中/);
      assert.doesNotMatch(bandMetricsTextWhileLoading, /暂不可用/);

      holdHealth = false;
      healthGateResolve();
      await page.locator(".band-metrics").getByText("正常", { exact: true }).waitFor({ state: "visible" });

      // Cross-page tab routing into /admin/system?tab=features from Services & Announcements
      await page.goto(`${demo.origin}/admin/services`, { waitUntil: "networkidle" });
      await page.getByRole("tab", { name: "能力开关与用量", exact: true }).click();
      await page.waitForURL((url) => url.pathname === "/admin/system" && url.search === "?tab=features");
      await page.locator(".feature-flags-panel").waitFor({ state: "visible" });

      await page.goto(`${demo.origin}/admin/announcements`, { waitUntil: "networkidle" });
      await page.getByRole("tab", { name: "能力开关与用量", exact: true }).click();
      await page.waitForURL((url) => url.pathname === "/admin/system" && url.search === "?tab=features");
      await page.locator(".feature-flags-panel").waitFor({ state: "visible" });

      // In-page tab switching syncs URL query without leaving stale ?tab=features
      await page.getByRole("tab", { name: "服务健康", exact: true }).click();
      await page.waitForURL((url) => url.pathname === "/admin/system" && url.search === "");
      await page.locator(".health-card").first().waitFor({ state: "visible" });

      await page.getByRole("tab", { name: "能力开关与用量", exact: true }).click();
      await page.waitForURL((url) => url.pathname === "/admin/system" && url.search === "?tab=features");
      await page.locator(".feature-flags-panel").waitFor({ state: "visible" });

      assert.deepEqual(errors, [], `unexpected browser errors: ${errors.join("; ")}`);
    } finally {
      await context.close();
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});

test("Inner cards, form fieldsets, modals and mobile object cards keep proper frame insets", { timeout: 120_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const richOverride: CloudRouteOverride = async (route, path, method) => {
      if (path === "/api/v2/workspaces/ws-1/models" && method === "GET") {
        await fulfillJson(route, {
          workspaceId: "ws-1",
          version: "2",
          appliedVersion: "2",
          status: "applied",
          selections: [{ slot: "primary", modelId: "gpt-5.4" }],
          updatedAt: "2026-08-27T00:00:00Z"
        });
        return true;
      }
      if (path === "/api/v2/catalog/models" && method === "GET") {
        await fulfillJson(route, {
          items: [{ id: "gpt-5.4", name: "GPT-5.4", provider: "openai", available: true }]
        });
        return true;
      }
      if (path === "/api/v2/namespaces" && method === "GET") {
        await fulfillJson(route, { items: [{ id: "ns-1", name: "lab", status: "active" }] });
        return true;
      }
      if (path === "/api/v2/packages" && method === "GET") {
        await fulfillJson(route, {
          items: [{ id: "pkg-1", name: "Steward Agent", description: "Fixture agent", status: "ready", latestReadyVersionId: "cap-1", createdAt: "2026-08-15T00:00:00Z", updatedAt: "2026-08-27T00:00:00Z" }]
        });
        return true;
      }
      if (path === "/api/v2/admin/tenants" && method === "GET") {
        await fulfillJson(route, {
          items: [{ id: "tenant-fixture", name: "Research Lab", status: "active", assetCustodyStatus: "tenant_owned", createdAt: "2026-07-01T00:00:00Z", updatedAt: "2026-08-27T00:00:00Z" }],
          nextCursor: "cursor-2"
        });
        return true;
      }
      return false;
    };

    for (const width of [375, 1440]) {
      const minInset = width <= 820 ? 14 : 18;
      const context = await browser.newContext({ viewport: { width, height: 900 } });
      await context.route("**/@vite/client", (route) => route.fulfill({ contentType: "application/javascript", body: viteClientWithoutHmrTransport }));
      try {
        const customer = await context.newPage();
        await login(customer, demo.origin, false, [richOverride]);

        await customer.goto(`${demo.origin}/console/workspaces/ws-1`, { waitUntil: "networkidle" });
        const serverlessInset = await customer.evaluate(() => {
          const panel = document.querySelector(".workspace-serverless-panel")?.getBoundingClientRect();
          const facts = document.querySelector(".workspace-serverless-panel__facts")?.getBoundingClientRect();
          return panel && facts ? { dL: facts.left - panel.left, dR: panel.right - facts.right } : null;
        });
        if (serverlessInset) {
          assert.ok(serverlessInset.dL >= minInset && serverlessInset.dR >= minInset, `${width}px serverless facts inset dL=${serverlessInset.dL}, dR=${serverlessInset.dR}`);
        }

        await customer.goto(`${demo.origin}/console/workspaces/ws-1/models`, { waitUntil: "networkidle" });
        const modelsInset = await customer.evaluate(() => {
          const panel = document.querySelector(".workspace-models-panel")?.getBoundingClientRect();
          const slots = document.querySelector(".workspace-models-slots")?.getBoundingClientRect();
          const h2 = document.querySelector(".workspace-models-panel h2")?.getBoundingClientRect();
          return panel && slots && h2 ? { h2Left: h2.left - panel.left, slotsLeft: slots.left - panel.left, slotsBottom: panel.bottom - slots.bottom } : null;
        });
        assert.ok(modelsInset, `${width}px workspace models elements should render`);
        assert.ok(modelsInset.h2Left >= minInset && modelsInset.h2Left <= 40, `${width}px models h2 left-aligned inset=${modelsInset.h2Left}`);
        assert.ok(modelsInset.slotsLeft >= minInset && modelsInset.slotsBottom >= 16, `${width}px models slots inset left=${modelsInset.slotsLeft}, bottom=${modelsInset.slotsBottom}`);

        await customer.goto(`${demo.origin}/console/publisher`, { waitUntil: "networkidle" });
        const publisherInset = await customer.evaluate(() => {
          const panel = document.querySelector(".publisher-page")?.getBoundingClientRect();
          const fieldset = document.querySelector(".publisher-page fieldset")?.getBoundingClientRect();
          return panel && fieldset ? { dL: fieldset.left - panel.left, dR: panel.right - fieldset.right } : null;
        });
        assert.ok(publisherInset, `${width}px publisher fieldset should render`);
        assert.ok(publisherInset.dL >= minInset && publisherInset.dR >= minInset, `${width}px publisher fieldset inset dL=${publisherInset.dL}, dR=${publisherInset.dR}`);

        await customer.goto(`${demo.origin}/console/connections`, { waitUntil: "networkidle" });
        const connAlign = await customer.evaluate(() => {
          const header = document.querySelector(".desktop-page-header")?.getBoundingClientRect();
          const panel = document.querySelector(".desktop-capabilities-stack .panel")?.getBoundingClientRect();
          return header && panel ? Math.abs(header.left - panel.left) : 0;
        });
        assert.ok(connAlign <= 2, `${width}px /console/connections header aligns flush with panels (delta=${connAlign})`);
        await customer.close();

        const admin = await context.newPage();
        await login(admin, demo.origin, true, [richOverride]);
        await admin.goto(`${demo.origin}/admin/tenants`, { waitUntil: "networkidle" });
        await admin.getByRole("button", { name: "余额操作", exact: true }).first().click();
        const modalCheck = await admin.evaluate(() => {
          const dialog = document.querySelector("dialog.console-modal.modal");
          const footer = dialog?.querySelector(".console-modal__footer");
          const innerPanel = dialog?.querySelector(".panel");
          if (!dialog || !footer || !innerPanel) return null;
          const dr = dialog.getBoundingClientRect();
          const fr = footer.getBoundingClientRect();
          const pr = innerPanel.getBoundingClientRect();
          const btns = Array.from(footer.children).map((c) => c.getBoundingClientRect());
          return {
            innerLeft: pr.left - dr.left,
            innerRight: dr.right - pr.right,
            footerFits: btns.every((b) => b.left >= fr.left - 1 && b.right <= fr.right + 1)
          };
        });
        assert.ok(modalCheck, `${width}px wallet modal should open`);
        assert.ok(modalCheck.innerLeft >= 14 && modalCheck.innerRight >= 14, `${width}px wallet modal inner panel inset left=${modalCheck.innerLeft}, right=${modalCheck.innerRight}`);
        assert.equal(modalCheck.footerFits, true, `${width}px wallet modal footer buttons fit inside footer`);

        if (width <= 820) {
          await admin.goto(`${demo.origin}/admin/accounts`, { waitUntil: "networkidle" });
          const mobileCardCheck = await admin.evaluate(() => {
            const panel = document.querySelector(".accounts-master-detail > .panel")?.getBoundingClientRect();
            const card = document.querySelector(".operator-account-mobile-card");
            if (!panel || !card) return null;
            const cr = card.getBoundingClientRect();
            const st = getComputedStyle(card);
            return {
              dL: cr.left - panel.left,
              dR: panel.right - cr.right,
              dB: panel.bottom - cr.bottom,
              borders: [st.borderTopWidth, st.borderRightWidth, st.borderBottomWidth, st.borderLeftWidth].map((v) => parseFloat(v))
            };
          });
          assert.ok(mobileCardCheck, "375px mobile account card should render");
          assert.ok(mobileCardCheck.dL >= 14 && mobileCardCheck.dR >= 14 && mobileCardCheck.dB >= 14, `375px mobile card inset dL=${mobileCardCheck.dL}, dR=${mobileCardCheck.dR}, dB=${mobileCardCheck.dB}`);
          assert.ok(mobileCardCheck.borders.every((b) => b >= 1), `375px mobile card has complete 4-sided border: ${mobileCardCheck.borders.join(",")}`);
        }
        await admin.close();
      } finally {
        await context.close();
      }
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});
