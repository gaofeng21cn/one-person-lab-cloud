import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import test from "node:test";

import { customerSafeMessage } from "../../apps/console-ui/src/api/console-api.ts";
import {
  presentAgentStatus,
  presentWorkspaceApplicationAvailability,
  presentWorkspaceLifecycle,
  presentWorkspaceResourceReadiness
} from "../../apps/console-ui/src/app/workspace-experience-model.ts";

const CONSOLE_UI_SRC = path.resolve(import.meta.dirname, "../../apps/console-ui/src");

function listFiles(dir: string, exts: string[]): string[] {
  const results: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      results.push(...listFiles(full, exts));
    } else if (exts.some((ext) => entry.name.endsWith(ext))) {
      results.push(full);
    }
  }
  return results;
}

test("Design Token SSOT: only components/ui/tokens.css declares :root custom properties", () => {
  const cssFiles = listFiles(CONSOLE_UI_SRC, [".css"]);
  const allowed = path.join(CONSOLE_UI_SRC, "components/ui/tokens.css");
  const violations: string[] = [];

  for (const file of cssFiles) {
    if (file === allowed) continue;
    const content = readFileSync(file, "utf8");
    if (/^:root\b/m.test(content)) {
      violations.push(path.relative(CONSOLE_UI_SRC, file));
    }
  }

  assert.deepEqual(
    violations,
    [],
    `competing :root blocks found outside components/ui/tokens.css: ${violations.join(", ")}`
  );
});

test("UI Primitive SSOT: CSS does not use brittle hashed SDK _Badge_ class selectors", () => {
  const cssFiles = listFiles(CONSOLE_UI_SRC, [".css"]);
  const violations: string[] = [];

  for (const file of cssFiles) {
    const content = readFileSync(file, "utf8");
    if (/_Badge_/.test(content)) {
      violations.push(path.relative(CONSOLE_UI_SRC, file));
    }
  }

  assert.deepEqual(
    violations,
    [],
    `brittle hashed _Badge_ selectors must use .ui-badge instead: ${violations.join(", ")}`
  );
});

test("Customer copy SSOT: no internal manual jargon or fabricated ETA in customer UI sources", () => {
  const uiFiles = [
    "pages/PublicPages.tsx",
    "app/console-router.ts",
    "pages/AgentPages.tsx",
    "pages/PublisherPage.tsx",
    "pages/CustomerPages.tsx",
    "pages/DesktopCapabilitiesPage.tsx",
    "components/workspaces/WorkspaceListPage.tsx",
    "components/workspaces/WorkspaceDetailPage.tsx",
    "components/workspaces/WorkspaceModelsPage.tsx",
    "components/workspaces/WorkspaceLaunchPage.tsx",
    "components/workspaces/WorkspaceServerlessLifecyclePanel.tsx",
    "components/workspaces/WorkspaceSubscriptionPanel.tsx",
    "components/workspaces/WorkspaceApplicationCredentialsPanel.tsx",
    "app/use-console-controller.ts",
    "api/console-api.ts"
  ];
  const forbidden = [
    "Control Plane 读取",
    "Capability owner readback",
    "OCI 字节销毁",
    "预计 3-5 分钟",
    "没有 operator 权限",
    "defaultForNewBuilds",
    "按负责服务展示当前",
    "发布 Package",
    "上传并构建 / 继续上传",
    "租户余额",
    "原报价读回中",
    "证据确认中",
    "保存在当前页面内存",
    "槽位分配",
    "Gateway-only",
    "个人历史账单",
    "团队账单尚未开放",
    "Workspace 所有者",
    "Workspace ID",
    "Session 有效"
  ];
  const violations: string[] = [];

  for (const rel of uiFiles) {
    const content = readFileSync(path.join(CONSOLE_UI_SRC, rel), "utf8");
    for (const phrase of forbidden) {
      if (content.includes(phrase)) {
        violations.push(`${rel}: ${phrase}`);
      }
    }
  }

  assert.deepEqual(violations, [], `forbidden internal jargon found:\n${violations.join("\n")}`);
});

test("CSS Token SSOT: stylesheets never reference undefined --color-primary token", () => {
  const cssFiles = listFiles(CONSOLE_UI_SRC, [".css"]);
  const violations: string[] = [];

  for (const file of cssFiles) {
    const content = readFileSync(file, "utf8");
    if (/var\(--color-primary\)/.test(content)) {
      violations.push(path.relative(CONSOLE_UI_SRC, file));
    }
  }

  assert.deepEqual(
    violations,
    [],
    `undefined var(--color-primary) token found in: ${violations.join(", ")}`
  );
});

test("Shared status presenters translate readiness, availability and agent statuses to Chinese", () => {
  assert.equal(presentWorkspaceResourceReadiness("pending"), "处理中");
  assert.equal(presentWorkspaceResourceReadiness("ready"), "已就绪");
  assert.equal(presentWorkspaceResourceReadiness("unavailable"), "不可用");
  assert.equal(presentWorkspaceResourceReadiness(undefined), "暂不可用");
  assert.equal(presentWorkspaceResourceReadiness("future_state"), "待确认");

  assert.equal(presentWorkspaceApplicationAvailability("pending"), "处理中");
  assert.equal(presentWorkspaceApplicationAvailability("available"), "可用");
  assert.equal(presentWorkspaceApplicationAvailability("unavailable"), "不可用");
  assert.equal(presentWorkspaceApplicationAvailability(undefined), "暂不可用");
  assert.equal(presentWorkspaceApplicationAvailability("future_state"), "待确认");

  assert.equal(presentAgentStatus("active"), "已启用");
  assert.equal(presentAgentStatus("ready"), "可部署");
  assert.equal(presentAgentStatus("uploaded"), "已上传");
  assert.equal(presentAgentStatus("registering"), "登记中");
  assert.equal(presentAgentStatus("succeeded"), "已完成");
  assert.equal(presentAgentStatus("failed"), "失败");
  assert.equal(presentAgentStatus(undefined), "暂不可用");
});

test("customerSafeMessage omits Docker jargon and fabricated ETAs on runtime-not-ready errors", () => {
  const msg = customerSafeMessage({ error: "workspace_runtime_not_ready" });
  assert.equal(msg, "工作空间正在启动，请稍后刷新查看。");
  assert.doesNotMatch(msg, /Docker|URL|3-5/);
});

test("ConsoleShell registers the Bot icon referenced by customerMenu", () => {
  const shell = readFileSync(path.join(CONSOLE_UI_SRC, "layout/ConsoleShell.tsx"), "utf8");
  const model = readFileSync(path.join(CONSOLE_UI_SRC, "console-model.ts"), "utf8");
  assert.match(model, /icon:\s*"Bot"/);
  assert.match(shell, /\bBot\b/);
});

test("UI Primitive SSOT: zero native window.confirm or window.prompt calls in console-ui", () => {
  const tsFiles = listFiles(CONSOLE_UI_SRC, [".ts", ".tsx"]);
  const violations: string[] = [];

  for (const file of tsFiles) {
    const content = readFileSync(file, "utf8");
    if (/\bwindow\.(confirm|prompt)\s*\(/.test(content)) {
      violations.push(path.relative(CONSOLE_UI_SRC, file));
    }
  }

  assert.deepEqual(
    violations,
    [],
    `native window.confirm/prompt must be replaced by requestConfirm/requestPrompt Modal: ${violations.join(", ")}`
  );
});

test("Serverless Workspace UX copy omits internal infra terms and presents all lifecycle states in Chinese", () => {
  const workspacePages = [
    "components/workspaces/WorkspaceLaunchPage.tsx",
    "components/workspaces/WorkspaceDetailPage.tsx",
    "components/workspaces/WorkspaceListPage.tsx",
    "components/workspaces/WorkspaceServerlessLifecyclePanel.tsx",
    "components/workspaces/WorkspaceSubscriptionPanel.tsx",
    "app/workspace-experience-model.ts"
  ];
  const forbiddenInfraTerms = [
    /\bSuper Node\b/i,
    /\bCLOUD_BSSD\b/i,
    /\bNodePool\b/,
    /\bKubernetes\b/i,
    /\bPVC\b/,
    /\btencent-tke\b/i
  ];
  const leaks: string[] = [];
  for (const rel of workspacePages) {
    const content = readFileSync(path.join(CONSOLE_UI_SRC, rel), "utf8");
    for (const pattern of forbiddenInfraTerms) {
      if (pattern.test(content)) leaks.push(`${rel}: ${pattern}`);
    }
  }
  assert.deepEqual(leaks, [], `customer workspace UI leaked internal infra terms:\n${leaks.join("\n")}`);

  assert.deepEqual(presentWorkspaceLifecycle("stopped_hot"), { known: true, kind: "stopped_hot", label: "已关机・数据热保留" });
  assert.deepEqual(presentWorkspaceLifecycle("archiving"), { known: true, kind: "archiving", label: "数据归档中" });
  assert.deepEqual(presentWorkspaceLifecycle("archived_cold"), { known: true, kind: "archived_cold", label: "已归档・冷存保护" });
  assert.deepEqual(presentWorkspaceLifecycle("restoring"), { known: true, kind: "restoring", label: "正在恢复数据并开机" });
});

test("Typography SSOT: no sub-13px sizes, odd weights, font-synthesis:none, or global letter-spacing reset", () => {
  const cssFiles = listFiles(CONSOLE_UI_SRC, [".css"]);
  const violations: string[] = [];

  for (const file of cssFiles) {
    const rel = path.relative(CONSOLE_UI_SRC, file);
    const lines = readFileSync(file, "utf8").split(/\r?\n/);
    for (let i = 0; i < lines.length; i += 1) {
      const line = lines[i]!;
      const fsMatch = line.match(/font-size\s*:\s*([^;}{]+)/);
      if (fsMatch) {
        const value = fsMatch[1]!.trim();
        const px = value.match(/^([0-9.]+)px$/);
        const rem = value.match(/^([0-9.]+)rem$/);
        if ((px && Number(px[1]) < 13) || (rem && Number(rem[1]) * 16 < 13)) {
          violations.push(`${rel}:${i + 1} sub-13px font-size (${value})`);
        }
      }
      const fwMatch = line.match(/font-weight\s*:\s*([0-9]+)/);
      if (fwMatch && ![400, 500, 600, 700].includes(Number(fwMatch[1]))) {
        violations.push(`${rel}:${i + 1} non-standard font-weight (${fwMatch[1]})`);
      }
      if (/font-synthesis\s*:\s*none\b/.test(line)) {
        violations.push(`${rel}:${i + 1} font-synthesis: none breaks CJK weight contrast`);
      }
    }
    const content = readFileSync(file, "utf8");
    if (/\*\s*\{[^}]*letter-spacing\s*:\s*0\b/s.test(content)) {
      violations.push(`${rel}: global * { letter-spacing: 0 } strips inherited tracking`);
    }
  }

  assert.deepEqual(violations, [], `Typography SSOT violations:\n${violations.join("\n")}`);
});

test("CSS Import Order SSOT: global design stylesheets load before App page styles", () => {
  const mainTsx = readFileSync(path.join(CONSOLE_UI_SRC, "main.tsx"), "utf8");
  const appIndex = mainTsx.indexOf('import App from "./App.tsx"');
  assert.ok(appIndex >= 0, "main.tsx must import App");
  for (const sheet of [
    "./components/ui/tokens.css",
    "./components/ui/components.css",
    "./styles.css",
    "./components/ui/sub2api-style.css"
  ]) {
    const idx = mainTsx.indexOf(sheet);
    assert.ok(idx >= 0 && idx < appIndex, `${sheet} must be imported before App.tsx so page CSS wins over base rules`);
  }
});
