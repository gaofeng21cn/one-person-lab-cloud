import {
  MAP_REVIEW_STATES,
  TEMPLATE_LABELS,
  readRuntimeAgents,
  readStackProfile,
  isOwnerAdminLocation,
  describeAuthGate,
  agentMessageRequest,
  readAgentReply
} from "./runtime-api.js";

const $ = (id) => document.getElementById(id);
const shell = $("shell");
const agentSelect = $("agent");
const promptInput = $("prompt");
const sendButton = $("send");
const newChatButton = $("new-chat");
const exportChatButton = $("export-chat");
const themeToggleButton = $("theme-toggle");
const ownerAdminToggleButton = $("owner-admin-toggle");
const consoleLink = $("console-link");
const workspaceTitle = $("workspace-title");
const workspaceSummary = $("workspace-summary");
const templateBadge = $("template-badge");
const isolationBadge = $("isolation-badge");
const medicalDisclaimer = $("medical-disclaimer");
const authGate = $("auth-gate");
const templateSurface = $("template-surface");
const ownerAdminView = $("owner-admin-view");
const workspaceChat = $("workspace-chat");

(function initStoredTheme() {
  try {
    const saved = window.localStorage.getItem("opl-theme");
    if (saved === "dark" || saved === "light") {
      document.documentElement.setAttribute("data-theme", saved);
    }
  } catch {
    /* ignore storage errors */
  }
})();

themeToggleButton?.addEventListener("click", () => {
  const current = document.documentElement.getAttribute("data-theme")
    || (window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light");
  const next = current === "dark" ? "light" : "dark";
  document.documentElement.setAttribute("data-theme", next);
  try {
    window.localStorage.setItem("opl-theme", next);
  } catch {
    /* ignore storage errors */
  }
});

const status = $("runtime-status");
const hint = $("hint");
const guidance = $("guidance");
const messages = $("messages");
const diagnostics = $("diagnostics-body");

let csrfToken = null;
let choices = [];
let active = false;
let threadId = null;
let modelReady = false;
let consoleBaseUrl = "";
let workspaceId = "";
let history = [];
let loadGeneration = 0;
let stackProfile = null;
let ownerAdminOpen = false;

function resolveConsoleBase(identity) {
  const candidate = typeof identity?.consoleUrl === "string" ? identity.consoleUrl.trim() : "";
  if (candidate && /^https?:\/\//i.test(candidate)) return candidate.replace(/\/+$/, "");
  return "";
}

function consolePath(path) {
  return consoleBaseUrl ? `${consoleBaseUrl}${path}` : "";
}

function modelsConfigUrl() {
  if (!consoleBaseUrl) return "";
  return workspaceId
    ? consolePath(`/console/workspaces/${encodeURIComponent(workspaceId)}/models`)
    : consolePath("/console/workspaces");
}

function workspaceDetailUrl() {
  if (!consoleBaseUrl) return "";
  return workspaceId
    ? consolePath(`/console/workspaces/${encodeURIComponent(workspaceId)}`)
    : consolePath("/console/workspaces");
}

async function copyText(text, button, defaultLabel) {
  try {
    await navigator.clipboard?.writeText(text);
    button.textContent = "已复制";
    window.setTimeout(() => { button.textContent = defaultLabel; }, 2000);
  } catch {
    button.textContent = "复制失败";
    window.setTimeout(() => { button.textContent = defaultLabel; }, 2000);
  }
}

async function json(url, init = {}) {
  const headers = new Headers(init.headers || {});
  if (init.method && init.method !== "GET" && csrfToken) headers.set("x-csrf-token", csrfToken);
  const response = await fetch(url, { ...init, headers });
  const body = await response.json().catch(() => null);
  if (!response.ok || body?.error) {
    const message = typeof body?.error === "string"
      ? body.error
      : (body?.error?.message || body?.detail || `HTTP ${response.status}`);
    const error = new Error(message);
    error.httpStatus = response.status;
    throw error;
  }
  return body;
}

async function fetchOptionalStackProfile() {
  try {
    const response = await fetch("/api/stack-profile");
    if (response.status === 404 || !response.ok) return null;
    const raw = await response.json().catch(() => null);
    return readStackProfile(raw);
  } catch {
    return null;
  }
}

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function setStatus(text, kind = "") {
  status.textContent = text;
  status.className = kind ? `status ${kind}` : "status";
}

function hideGuidance() {
  guidance.hidden = true;
  guidance.className = "guidance";
  guidance.replaceChildren();
}

function showGuidance({ title, description, tone = "warning", actions = [] }) {
  guidance.hidden = false;
  guidance.className = tone === "danger" ? "guidance guidance--danger" : "guidance";
  const copy = el("div", "guidance-copy");
  copy.append(el("strong", "", title), el("p", "", description));

  const actionWrap = el("div", "guidance-actions");
  for (const action of actions) {
    if (action.href) {
      const link = el("a", action.primary ? "btn-primary" : "btn-link", action.label);
      link.href = action.href;
      link.target = "_blank";
      link.rel = "noopener noreferrer";
      actionWrap.append(link);
    } else if (!action.hrefOnly) {
      const button = el("button", action.primary ? "btn-primary" : "btn-secondary", action.label);
      button.type = "button";
      button.addEventListener("click", action.onClick);
      actionWrap.append(button);
    }
  }
  guidance.replaceChildren(copy, actionWrap);
}

function hideAuthGate() {
  authGate.hidden = true;
  authGate.replaceChildren();
}

function renderAuthGate(profile) {
  const gate = describeAuthGate(profile);
  authGate.hidden = false;
  authGate.dataset.authMode = gate.mode;
  const header = el("div", "stack-panel-head");
  header.append(el("h2", "", gate.title), el("p", "", gate.description));
  const feedback = el("p", "gate-feedback", "");
  feedback.hidden = true;

  const showFeedback = (msg, isError = false) => {
    feedback.hidden = false;
    feedback.className = isError ? "gate-feedback gate-feedback--error" : "gate-feedback";
    feedback.textContent = msg;
  };

  const form = el("form", "gate-form");
  if (gate.mode === "public_demo") {
    const btn = el("button", "btn-primary", "进入演示体验");
    btn.type = "submit";
    form.append(btn);
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      btn.disabled = true;
      try {
        await json(gate.endpoint, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({}) });
        hideAuthGate();
        void load();
      } catch (err) {
        showFeedback(err?.message || "创建演示会话失败", true);
      } finally {
        btn.disabled = false;
      }
    });
  } else if (gate.mode === "invite_code") {
    const label = el("label", "field-label", "邀请码");
    label.htmlFor = "auth-invite-code";
    const input = el("input", "text-input");
    input.id = "auth-invite-code";
    input.name = "invite_code";
    input.type = "text";
    input.required = true;
    input.placeholder = "输入管理员签发的邀请码";
    const btn = el("button", "btn-primary", "验证邀请码并进入");
    btn.type = "submit";
    form.append(label, input, btn);
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      btn.disabled = true;
      try {
        await json(gate.endpoint, {
          method: "POST",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({ invite_code: input.value.trim() })
        });
        hideAuthGate();
        void load();
      } catch (err) {
        showFeedback(err?.message || "邀请码无效或已用尽", true);
      } finally {
        btn.disabled = false;
      }
    });
  } else if (gate.mode === "email_password") {
    const emailLabel = el("label", "field-label", "邮箱");
    emailLabel.htmlFor = "auth-email";
    const emailInput = el("input", "text-input");
    emailInput.id = "auth-email";
    emailInput.type = "email";
    emailInput.required = true;
    emailInput.placeholder = "name@example.test";
    const passLabel = el("label", "field-label", "密码");
    passLabel.htmlFor = "auth-password";
    const passInput = el("input", "text-input");
    passInput.id = "auth-password";
    passInput.type = "password";
    passInput.required = true;
    passInput.minLength = 8;
    const actions = el("div", "inline-actions");
    const loginBtn = el("button", "btn-primary", "登录");
    loginBtn.type = "submit";
    const registerBtn = el("button", "btn-secondary", "注册新账号");
    registerBtn.type = "button";
    actions.append(loginBtn, registerBtn);
    form.append(emailLabel, emailInput, passLabel, passInput, actions);
    const submitAuth = async (endpoint) => {
      loginBtn.disabled = registerBtn.disabled = true;
      try {
        await json(endpoint, {
          method: "POST",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({ email: emailInput.value.trim(), password: passInput.value })
        });
        hideAuthGate();
        void load();
      } catch (err) {
        showFeedback(err?.message || "账号验证失败", true);
      } finally {
        loginBtn.disabled = registerBtn.disabled = false;
      }
    };
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      void submitAuth("/api/auth/login");
    });
    registerBtn.addEventListener("click", () => void submitAuth("/api/auth/register"));
  } else {
    const meta = el("div", "oidc-meta");
    meta.append(
      el("span", "meta-kv", `Issuer: ${gate.issuerUrl || "未配置"}`),
      el("span", "meta-kv", `Client ID: ${gate.clientId || "未配置"}`)
    );
    const ssoBtn = el("button", "btn-primary", "使用外部 OIDC 登录");
    ssoBtn.type = "submit";
    form.append(meta, ssoBtn);
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      window.location.assign(gate.endpoint);
    });
  }

  const quotas = profile.auth?.quotas || {};
  const quotaNote = el(
    "p",
    "meta-note",
    `隔离存储：${profile.persistence.rootPath} · 每日请求上限：${quotas.max_requests_per_day ?? "默认"} · 并发会话上限：${quotas.max_concurrent_sessions_per_user ?? "默认"}`
  );
  authGate.replaceChildren(header, form, feedback, quotaNote);
  workspaceChat.hidden = true;
  templateSurface.hidden = true;
}

function renderMedicalDisclaimer(profile) {
  if (profile && (profile.webuiTemplate === "medical-consult" || profile.medicalReviewGate.disclaimerRequired)) {
    const text = profile.branding.disclaimerTextZh
      || profile.branding.disclaimerTextEn
      || "本服务仅提供医学科普与资料整理辅助，不构成临床诊断、处方或紧急救治建议。";
    medicalDisclaimer.hidden = false;
    medicalDisclaimer.replaceChildren(el("strong", "", "医疗安全提示："), document.createTextNode(text));
    return;
  }
  medicalDisclaimer.hidden = true;
  medicalDisclaimer.replaceChildren();
}

function renderMedicalConsultSurface(profile) {
  const card = el("div", "stack-panel");
  const head = el("div", "stack-panel-head");
  head.append(
    el("h2", "", "MAP 人工复核状态机"),
    el("p", "", `PHI 脱敏级别：${profile.medicalReviewGate.phiRedactionLevel} · 必须人工签核后才可对外发布`)
  );
  const badgeRow = el("div", "map-state-badges");
  for (const state of MAP_REVIEW_STATES) {
    const badge = el("span", `map-badge map-badge--${state.tone}`, `${state.labelZh} (${state.id})`);
    badge.dataset.reviewState = state.id;
    badgeRow.append(badge);
  }
  const queueHint = el("p", "meta-note", "新生成的回复默认进入 draft / needs_review，经授权临床复核人确认后转为 accepted。");
  card.append(head, badgeRow, queueHint);
  templateSurface.replaceChildren(card);
  templateSurface.hidden = false;
}

function renderResearchStudioSurface(profile) {
  const card = el("div", "stack-panel");
  const head = el("div", "stack-panel-head");
  head.append(
    el("h2", "", "科研分析协作工作台"),
    el("p", "", `代码执行适配器：${profile.codeExec.adapter} · 网络出口：${profile.codeExec.networkEgress} · 时限：${profile.codeExec.maxExecSeconds}s · 内存上限：${profile.codeExec.maxMemoryMb} MiB`)
  );
  const grid = el("div", "surface-grid");
  const uploadCard = el("div", "surface-tile");
  const uploadLabel = el("label", "field-label", "多文件数据上传");
  uploadLabel.htmlFor = "research-files";
  const fileInput = el("input", "file-input");
  fileInput.id = "research-files";
  fileInput.type = "file";
  fileInput.multiple = true;
  const uploadStatus = el("span", "meta-note", "支持表格、脚本与文献切片，写入 tenants/<uid>/uploads/");
  fileInput.addEventListener("change", () => {
    const count = fileInput.files?.length || 0;
    uploadStatus.textContent = count > 0 ? `已选择 ${count} 个文件，待任务提交时随隔离会话上传。` : "未选择文件。";
  });
  uploadCard.append(uploadLabel, fileInput, uploadStatus);

  const progressCard = el("div", "surface-tile");
  progressCard.append(el("strong", "", "运行进度与隔离边界"), el("p", "meta-note", "禁用 DinD / docker.sock，所有计算在受限或独立沙箱内完成。"));

  const previewCard = el("div", "surface-tile");
  previewCard.append(el("strong", "", "图表与产物导出"), el("p", "meta-note", "执行产物落盘 tenants/<uid>/artifacts/，可按会话导出复现。"));

  grid.append(uploadCard, progressCard, previewCard);
  card.append(head, grid);
  templateSurface.replaceChildren(card);
  templateSurface.hidden = false;
}

function renderTaskReportSurface() {
  const card = el("div", "stack-panel");
  const head = el("div", "stack-panel-head");
  head.append(el("h2", "", "结构化任务与报告"), el("p", "", "填写任务主题与参数，提交后在此追踪执行状态与报告预览。"));

  const form = el("form", "task-form");
  const titleLabel = el("label", "field-label", "任务名称");
  titleLabel.htmlFor = "task-title";
  const titleInput = el("input", "text-input");
  titleInput.id = "task-title";
  titleInput.placeholder = "例如：本周文献摘要周报";
  const formatLabel = el("label", "field-label", "输出格式");
  formatLabel.htmlFor = "task-format";
  const formatSelect = el("select", "text-input");
  formatSelect.id = "task-format";
  for (const [val, text] of [["markdown", "Markdown 报告"], ["json", "结构化 JSON"], ["summary", "执行摘要"]]) {
    const opt = el("option", "", text);
    opt.value = val;
    formatSelect.append(opt);
  }
  const btn = el("button", "btn-primary", "填入对话任务");
  btn.type = "submit";
  const reportPreview = el("div", "surface-tile");
  reportPreview.append(el("strong", "", "报告预览与下载"), el("p", "meta-note", "提交对话后可使用右上角“导出会话”保存报告产物。"));
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    const title = titleInput.value.trim() || "结构化任务";
    const fmt = formatSelect.value;
    promptInput.value = `请执行任务「${title}」，按 ${fmt} 格式输出可审阅结果。`;
    promptInput.focus();
  });
  form.append(titleLabel, titleInput, formatLabel, formatSelect, btn);
  card.append(head, form, reportPreview);
  templateSurface.replaceChildren(card);
  templateSurface.hidden = false;
}

function renderHeadlessApiSurface(profile) {
  const card = el("div", "stack-panel");
  const head = el("div", "stack-panel-head");
  head.append(el("h2", "", "无头 API 服务概览"), el("p", "", `认证模式：${profile.auth.mode} · 所有调用均受独立配额与租户隔离保护。`));
  const table = el("table", "api-table");
  const tbody = el("tbody");
  for (const [method, path, desc] of [
    ["GET", "/healthz", "服务存活与就绪探针"],
    ["GET", "/api/stack-profile", "当前不可变 ServiceStackProfile 只读声明"],
    ["POST", "/api/send-message", "受鉴权保护的智能体调用接口"],
    ["GET", `${profile.auth.ownerAdminPath}/users`, "所有者隔离管理接口（需 Serve 一次性票据）"]
  ]) {
    const tr = el("tr");
    tr.append(el("td", "api-method", method), el("td", "api-path", path), el("td", "", desc));
    tbody.append(tr);
  }
  table.append(tbody);
  const probeBtn = el("button", "btn-secondary", "检测 /healthz");
  probeBtn.type = "button";
  const probeResult = el("span", "meta-note", "尚未探测");
  probeBtn.addEventListener("click", async () => {
    try {
      const resp = await fetch("/healthz");
      probeResult.textContent = resp.ok ? `健康 (${resp.status})` : `异常 (${resp.status})`;
    } catch {
      probeResult.textContent = "无法访问 /healthz";
    }
  });
  const actions = el("div", "inline-actions");
  actions.append(probeBtn, probeResult);
  card.append(head, table, actions);
  templateSurface.replaceChildren(card);
  templateSurface.hidden = false;
}

function renderTemplateSurface(profile) {
  if (!profile) {
    templateSurface.hidden = true;
    templateSurface.replaceChildren();
    workspaceChat.hidden = false;
    return;
  }
  const tpl = profile.webuiTemplate;
  if (tpl === "medical-consult") {
    renderMedicalConsultSurface(profile);
    workspaceChat.hidden = false;
  } else if (tpl === "research-studio") {
    renderResearchStudioSurface(profile);
    workspaceChat.hidden = false;
  } else if (tpl === "task-report") {
    renderTaskReportSurface();
    workspaceChat.hidden = false;
  } else if (tpl === "headless-api") {
    renderHeadlessApiSurface(profile);
    workspaceChat.hidden = false;
  } else {
    templateSurface.hidden = true;
    templateSurface.replaceChildren();
    workspaceChat.hidden = false;
  }
}

async function renderOwnerAdminView(profile) {
  const prefix = profile?.auth?.ownerAdminPath || "/_owner_admin";
  ownerAdminView.hidden = false;
  workspaceChat.hidden = true;
  templateSurface.hidden = true;
  authGate.hidden = true;

  const head = el("div", "stack-panel-head");
  const titleRow = el("div", "inline-actions inline-actions--spread");
  titleRow.append(el("h2", "", "所有者管理台"));
  const closeBtn = el("button", "btn-secondary", "返回工作台");
  closeBtn.type = "button";
  closeBtn.addEventListener("click", () => {
    ownerAdminOpen = false;
    ownerAdminView.hidden = true;
    renderTemplateSurface(stackProfile);
  });
  titleRow.append(closeBtn);
  head.append(
    titleRow,
    el("p", "", `路径边界：${prefix} · 仅接受 Serve 校验后的短时一次性票据（X-Opl-Owner-Admin-Verified: 1），与 C 端会话及平台 CloudIdentity Cookie 完全隔离。`)
  );

  const output = el("pre", "admin-output", "正在读取管理数据…");
  const inviteBtn = el("button", "btn-primary", "签发新邀请码");
  inviteBtn.type = "button";
  inviteBtn.addEventListener("click", async () => {
    inviteBtn.disabled = true;
    try {
      const created = await json(`${prefix}/invites`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ label: "owner-admin-ui", max_uses: 1 })
      });
      output.textContent = JSON.stringify(created, null, 2);
    } catch (err) {
      output.textContent = `签发失败：${err?.message || "未通过管理票据校验"}`;
    } finally {
      inviteBtn.disabled = false;
    }
  });
  const refreshBtn = el("button", "btn-secondary", "刷新用户与用量");
  refreshBtn.type = "button";
  const loadAdminData = async () => {
    try {
      const [users, usage] = await Promise.all([
        json(`${prefix}/users`),
        json(`${prefix}/usage`)
      ]);
      output.textContent = JSON.stringify({ usage, users }, null, 2);
    } catch (err) {
      output.textContent = `读取失败：${err?.message || "请通过控制台签发的一次性 /_owner_admin 票据进入"}`;
    }
  };
  refreshBtn.addEventListener("click", () => void loadAdminData());
  const actions = el("div", "inline-actions");
  actions.append(inviteBtn, refreshBtn);
  ownerAdminView.replaceChildren(head, actions, output);
  await loadAdminData();
}

function applyStackProfileChrome(profile) {
  if (!profile) {
    shell.dataset.webuiTemplate = "chat-copilot";
    delete shell.dataset.authMode;
    delete shell.dataset.isolationTier;
    workspaceSummary.hidden = true;
    templateBadge.hidden = true;
    isolationBadge.hidden = true;
    ownerAdminToggleButton.hidden = true;
    renderMedicalDisclaimer(null);
    return;
  }
  shell.dataset.webuiTemplate = profile.webuiTemplate;
  shell.dataset.authMode = profile.auth.mode;
  shell.dataset.isolationTier = profile.isolationTier;
  const label = TEMPLATE_LABELS[profile.webuiTemplate];
  templateBadge.textContent = label?.zh || profile.webuiTemplate;
  templateBadge.hidden = false;
  isolationBadge.textContent = profile.isolationTier === "tier_b_code_exec" ? "Tier B 沙箱执行" : "Tier A 共享进程";
  isolationBadge.hidden = false;
  ownerAdminToggleButton.hidden = false;
  if (profile.branding.titleZh && !workspaceTitle.dataset.locked) {
    workspaceTitle.textContent = profile.branding.titleZh;
    workspaceTitle.dataset.locked = "true";
  }
  if (profile.branding.summaryZh) {
    workspaceSummary.textContent = profile.branding.summaryZh;
    workspaceSummary.hidden = false;
  } else {
    workspaceSummary.hidden = true;
  }
  renderMedicalDisclaimer(profile);
}

function updateToolbarState() {
  const hasConversation = history.length > 0;
  newChatButton.disabled = active || !hasConversation;
  exportChatButton.disabled = active || !hasConversation;
}

function showEmptyState() {
  const empty = el("div", "empty");
  empty.append(el("strong", "", "开始对话"), el("span", "", "输入任务开始对话，按 Ctrl / ⌘ + Enter 发送。"));
  messages.replaceChildren(empty);
}

function appendInlineMarkdown(parent, text) {
  const tokenPattern = /(`[^`]+`|\*\*[^*]+\*\*|\[([^\]]+)\]\((https?:\/\/[^\s)]+)\))/g;
  let lastIndex = 0;
  let match;
  while ((match = tokenPattern.exec(text)) !== null) {
    if (match.index > lastIndex) {
      parent.append(document.createTextNode(text.slice(lastIndex, match.index)));
    }
    const token = match[0];
    if (token.startsWith("`")) {
      parent.append(el("code", "md-inline-code", token.slice(1, -1)));
    } else if (token.startsWith("**")) {
      parent.append(el("strong", "", token.slice(2, -2)));
    } else if (match[2] && match[3]) {
      const link = el("a", "md-link", match[2]);
      link.href = match[3];
      link.target = "_blank";
      link.rel = "noopener noreferrer";
      parent.append(link);
    }
    lastIndex = tokenPattern.lastIndex;
  }
  if (lastIndex < text.length) {
    parent.append(document.createTextNode(text.slice(lastIndex)));
  }
}

function renderSafeMarkdown(container, markdown) {
  container.replaceChildren();
  const lines = String(markdown).replace(/\r\n/g, "\n").split("\n");
  let index = 0;

  while (index < lines.length) {
    const line = lines[index];
    if (line.trim().startsWith("```")) {
      const lang = line.trim().slice(3).trim();
      const codeLines = [];
      index += 1;
      while (index < lines.length && !lines[index].trim().startsWith("```")) {
        codeLines.push(lines[index]);
        index += 1;
      }
      if (index < lines.length) index += 1;
      const codeText = codeLines.join("\n");
      const block = el("div", "md-code-block");
      const header = el("div", "md-code-header");
      const copyBtn = el("button", "md-code-copy", "复制代码");
      copyBtn.type = "button";
      copyBtn.addEventListener("click", () => void copyText(codeText, copyBtn, "复制代码"));
      header.append(el("span", "", lang || "代码"), copyBtn);
      const pre = document.createElement("pre");
      pre.append(el("code", "", codeText));
      block.append(header, pre);
      container.append(block);
      continue;
    }

    const headingMatch = /^(#{1,3})\s+(.+)$/.exec(line.trim());
    if (headingMatch) {
      const heading = el("h3", "md-h");
      appendInlineMarkdown(heading, headingMatch[2]);
      container.append(heading);
      index += 1;
      continue;
    }

    if (/^\s*[-*]\s+/.test(line)) {
      const ul = el("ul", "md-list");
      while (index < lines.length && /^\s*[-*]\s+/.test(lines[index])) {
        const li = document.createElement("li");
        appendInlineMarkdown(li, lines[index].replace(/^\s*[-*]\s+/, ""));
        ul.append(li);
        index += 1;
      }
      container.append(ul);
      continue;
    }

    if (/^\s*\d+\.\s+/.test(line)) {
      const ol = el("ol", "md-list");
      while (index < lines.length && /^\s*\d+\.\s+/.test(lines[index])) {
        const li = document.createElement("li");
        appendInlineMarkdown(li, lines[index].replace(/^\s*\d+\.\s+/, ""));
        ol.append(li);
        index += 1;
      }
      container.append(ol);
      continue;
    }

    if (!line.trim()) {
      index += 1;
      continue;
    }

    const paragraphLines = [];
    while (
      index < lines.length &&
      lines[index].trim() &&
      !lines[index].trim().startsWith("```") &&
      !/^(#{1,3})\s+/.test(lines[index].trim()) &&
      !/^\s*[-*]\s+/.test(lines[index]) &&
      !/^\s*\d+\.\s+/.test(lines[index])
    ) {
      paragraphLines.push(lines[index]);
      index += 1;
    }
    const p = el("p", "md-p");
    paragraphLines.forEach((pLine, lineIndex) => {
      if (lineIndex > 0) p.append(document.createElement("br"));
      appendInlineMarkdown(p, pLine);
    });
    container.append(p);
  }
}

function addMessage(role, text, options = {}) {
  messages.querySelector(".empty")?.remove();
  const row = el("div", `message-row message-row--${role}`);
  const item = el("div", `message ${role}${options.pending ? " pending" : ""}`);
  if (role === "assistant" && !options.pending) {
    renderSafeMarkdown(item, text);
  } else {
    item.textContent = text;
  }
  row.append(item);

  const meta = el("div", "message-meta");
  if (role === "assistant" && !options.pending) {
    const copyBtn = el("button", "btn-ghost", "复制回复");
    copyBtn.type = "button";
    copyBtn.addEventListener("click", () => void copyText(text, copyBtn, "复制回复"));
    meta.append(copyBtn);
  }
  if (role === "error" && options.onRetry) {
    const retryBtn = el("button", "btn-ghost", "重试发送");
    retryBtn.type = "button";
    retryBtn.addEventListener("click", () => {
      row.remove();
      options.onRetry();
    });
    meta.append(retryBtn);
  }
  if (meta.childElementCount > 0) row.append(meta);

  messages.append(row);
  messages.scrollTop = messages.scrollHeight;
  return { row, item };
}

function updateSelectedTitle() {
  const choice = choices.find((item) => item.id === agentSelect.value);
  if (choice?.label && !workspaceTitle.dataset.locked) {
    workspaceTitle.textContent = choice.label;
  }
}

function formatErrorForUser(error) {
  if (error?.httpStatus === 401 || error?.httpStatus === 403) {
    return "登录状态已失效，请刷新页面或返回控制台重新打开工作空间。";
  }
  return error?.message || "请求失败，请稍后重试。";
}

function renderAuthExpiredGuidance() {
  setStatus("登录已失效", "error");
  hint.textContent = "请刷新或返回控制台重试。";
  const actions = [{ label: "刷新页面", primary: true, onClick: () => window.location.reload() }];
  const backUrl = workspaceDetailUrl();
  if (backUrl) actions.push({ label: "返回控制台", href: backUrl });
  showGuidance({
    title: "登录状态已失效",
    description: "会话已过期，请刷新页面或返回控制台重新进入。",
    tone: "danger",
    actions
  });
}

async function load() {
  const generation = ++loadGeneration;
  hideGuidance();
  hideAuthGate();
  ownerAdminView.hidden = true;
  setStatus("正在连接…");
  hint.textContent = "正在检查运行状态…";

  stackProfile = await fetchOptionalStackProfile();
  if (generation !== loadGeneration) return;
  applyStackProfileChrome(stackProfile);

  if (stackProfile && (ownerAdminOpen || isOwnerAdminLocation(window.location.pathname, stackProfile.auth.ownerAdminPath))) {
    ownerAdminOpen = true;
    setStatus("管理台模式", "ready");
    await renderOwnerAdminView(stackProfile);
    diagnostics.textContent = JSON.stringify({ stackProfile, ownerAdmin: true }, null, 2);
    return;
  }

  try {
    const identity = await json("/api/auth/user");
    if (generation !== loadGeneration) return;
    csrfToken = typeof identity?.csrfToken === "string" ? identity.csrfToken : null;
    consoleBaseUrl = resolveConsoleBase(identity);
    workspaceId = typeof identity?.workspaceId === "string" ? identity.workspaceId.trim() : "";
    const detailUrl = workspaceDetailUrl();
    consoleLink.hidden = !detailUrl;
    if (detailUrl) consoleLink.href = detailUrl;
    else consoleLink.removeAttribute("href");
    if (identity?.workspaceName) {
      workspaceTitle.textContent = identity.workspaceName;
      workspaceTitle.dataset.locked = "true";
    }

    renderTemplateSurface(stackProfile);

    const runtime = readRuntimeAgents(await json("/api/opl/state?profile=fast"));
    if (generation !== loadGeneration) return;
    choices = runtime.choices;
    modelReady = runtime.modelReady;
    agentSelect.replaceChildren(...choices.map((choice) => {
      const option = document.createElement("option");
      option.value = choice.id;
      option.textContent = choice.label;
      return option;
    }));
    if (!choices.length) {
      throw new Error("当前工作空间暂无可用智能体，请稍后刷新或返回控制台检查状态。");
    }
    updateSelectedTitle();
    agentSelect.disabled = false;
    promptInput.disabled = !modelReady;
    sendButton.disabled = !modelReady;

    if (modelReady) {
      hideGuidance();
      hint.textContent = choices.length > 1 ? `${choices.length} 个智能体可用` : "Ctrl / ⌘ + Enter 发送";
      setStatus("运行就绪", "ready");
    } else {
      hint.textContent = "请先配置模型";
      setStatus("需配置模型", "warning");
      const configUrl = modelsConfigUrl();
      const actions = [];
      if (configUrl) actions.push({ label: "前往控制台配置模型", primary: true, href: configUrl });
      actions.push({ label: "刷新状态", primary: !configUrl, onClick: () => void load() });
      showGuidance({
        title: "尚未配置可用模型",
        description: "请先在控制台配置可用模型，完成后刷新本页即可开始对话。",
        tone: "warning",
        actions
      });
    }

    diagnostics.textContent = JSON.stringify({
      transport: { state: "/api/opl/state?profile=fast", message: "POST /api/send-message" },
      template: stackProfile?.webuiTemplate || "chat-copilot",
      agents: choices.map((choice) => choice.selection),
      modelReady
    }, null, 2);
  } catch (error) {
    if (generation !== loadGeneration) return;
    promptInput.disabled = true;
    sendButton.disabled = true;
    diagnostics.textContent = error?.stack || String(error);
    if (error?.httpStatus === 401 || error?.httpStatus === 403) {
      if (stackProfile) {
        setStatus("需要登录", "warning");
        hint.textContent = "请先完成认证。";
        renderAuthGate(stackProfile);
        return;
      }
      renderAuthExpiredGuidance();
      return;
    }
    setStatus("服务暂不可用", "error");
    hint.textContent = "暂时无法连接，请重试。";
    const actions = [{ label: "重新连接", primary: true, onClick: () => void load() }];
    const backUrl = workspaceDetailUrl();
    if (backUrl) actions.push({ label: "返回控制台", href: backUrl });
    showGuidance({
      title: "暂时无法连接工作空间",
      description: error?.message && !/^HTTP \d+$/.test(error.message)
        ? error.message
        : "暂时无法连接，请稍后重试或返回控制台查看状态。",
      tone: "danger",
      actions
    });
  }
}

function resetConversation() {
  if (active) return;
  threadId = null;
  history = [];
  showEmptyState();
  updateToolbarState();
}

function exportConversationMarkdown() {
  if (!history.length) return;
  const choice = choices.find((item) => item.id === agentSelect.value);
  const title = workspaceTitle.textContent || choice?.label || "智能体对话";
  const lines = [
    `# ${title}`,
    "",
    `- 导出时间：${new Date().toISOString()}`,
    choice?.label ? `- 智能体：${choice.label}` : "",
    "",
    ...history.flatMap((entry) => [
      `## ${entry.role === "user" ? "用户" : "智能体"}`,
      "",
      entry.text,
      ""
    ])
  ].filter((line, idx, arr) => !(line === "" && arr[idx - 1] === ""));
  const blob = new Blob([lines.join("\n")], { type: "text/markdown;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = `conversation-${new Date().toISOString().slice(0, 10)}.md`;
  document.body.append(anchor);
  anchor.click();
  anchor.remove();
  URL.revokeObjectURL(url);
}

async function submitPrompt(promptText, reuseUserMessage = false) {
  if (active || !modelReady) return;
  const prompt = promptText.trim();
  const choice = choices.find((item) => item.id === agentSelect.value);
  if (!prompt || !choice) return;

  if (!reuseUserMessage) {
    addMessage("user", prompt);
    history.push({ role: "user", text: prompt });
    promptInput.value = "";
  }
  const pending = addMessage("assistant", "智能体正在思考…", { pending: true });
  active = true;
  sendButton.disabled = agentSelect.disabled = promptInput.disabled = true;
  updateToolbarState();

  try {
    const reply = readAgentReply(await json("/api/send-message", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(agentMessageRequest(choice, prompt, threadId))
    }), threadId);
    threadId = reply.threadId;
    pending.item.className = "message assistant";
    renderSafeMarkdown(pending.item, reply.answer);
    const meta = el("div", "message-meta");
    const copyBtn = el("button", "btn-ghost", "复制回复");
    copyBtn.type = "button";
    copyBtn.addEventListener("click", () => void copyText(reply.answer, copyBtn, "复制回复"));
    meta.append(copyBtn);
    pending.row.append(meta);
    history.push({ role: "assistant", text: reply.answer });
    messages.scrollTop = messages.scrollHeight;
  } catch (error) {
    pending.row.remove();
    if (error?.httpStatus === 401 || error?.httpStatus === 403) {
      if (stackProfile) {
        renderAuthGate(stackProfile);
      } else {
        renderAuthExpiredGuidance();
      }
    }
    addMessage("error", formatErrorForUser(error), {
      onRetry: () => void submitPrompt(prompt, true)
    });
  } finally {
    active = false;
    agentSelect.disabled = false;
    promptInput.disabled = !modelReady;
    sendButton.disabled = !modelReady;
    updateToolbarState();
  }
}

agentSelect.addEventListener("change", () => {
  threadId = null;
  history = [];
  showEmptyState();
  updateSelectedTitle();
  updateToolbarState();
});

ownerAdminToggleButton?.addEventListener("click", () => {
  if (!stackProfile) return;
  ownerAdminOpen = !ownerAdminOpen;
  if (ownerAdminOpen) {
    void renderOwnerAdminView(stackProfile);
  } else {
    ownerAdminView.hidden = true;
    renderTemplateSurface(stackProfile);
  }
});

newChatButton.addEventListener("click", resetConversation);
exportChatButton.addEventListener("click", exportConversationMarkdown);

promptInput.addEventListener("keydown", (event) => {
  if (!event.isComposing && (event.metaKey || event.ctrlKey) && event.key === "Enter") {
    event.preventDefault();
    $("composer").requestSubmit();
  }
});

$("composer").addEventListener("submit", (event) => {
  event.preventDefault();
  if (active || sendButton.disabled) return;
  void submitPrompt(promptInput.value);
});

load();
