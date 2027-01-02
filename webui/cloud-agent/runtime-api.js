export const SUPPORTED_WEBUI_TEMPLATES = Object.freeze([
  "medical-consult",
  "research-studio",
  "chat-copilot",
  "task-report",
  "headless-api"
]);

export const SUPPORTED_AUTH_MODES = Object.freeze([
  "public_demo",
  "invite_code",
  "email_password",
  "external_oidc"
]);

export const MAP_REVIEW_STATES = Object.freeze([
  Object.freeze({ id: "draft", labelZh: "草稿", labelEn: "Draft", tone: "neutral" }),
  Object.freeze({ id: "needs_review", labelZh: "待复核", labelEn: "Needs Review", tone: "warning" }),
  Object.freeze({ id: "accepted", labelZh: "已采纳", labelEn: "Accepted", tone: "ok" }),
  Object.freeze({ id: "rejected", labelZh: "已驳回", labelEn: "Rejected", tone: "danger" }),
  Object.freeze({ id: "unsafe", labelZh: "高风险", labelEn: "Unsafe", tone: "danger" }),
  Object.freeze({ id: "unknown", labelZh: "待确认", labelEn: "Unknown", tone: "warning" }),
  Object.freeze({ id: "superseded", labelZh: "已替代", labelEn: "Superseded", tone: "neutral" })
]);

export const TEMPLATE_LABELS = Object.freeze({
  "medical-consult": Object.freeze({ zh: "医疗科普复核", en: "Medical Consult" }),
  "research-studio": Object.freeze({ zh: "科研分析工作台", en: "Research Studio" }),
  "chat-copilot": Object.freeze({ zh: "通用多轮对话", en: "Chat Copilot" }),
  "task-report": Object.freeze({ zh: "任务与报告", en: "Task & Report" }),
  "headless-api": Object.freeze({ zh: "无头 API", en: "Headless API" })
});

export function readStackProfile(value) {
  if (!value || typeof value !== "object") return null;
  if (value.schema_version !== "opl.service_stack_profile.v1") return null;
  const template = SUPPORTED_WEBUI_TEMPLATES.includes(value.webui_template) ? value.webui_template : null;
  const authMode = SUPPORTED_AUTH_MODES.includes(value.auth?.mode) ? value.auth.mode : null;
  if (!template || !authMode) return null;
  const ownerAdminPath = typeof value.auth?.owner_admin_path === "string" && /^\/_[a-z0-9][a-z0-9_/-]*$/.test(value.auth.owner_admin_path)
    ? value.auth.owner_admin_path
    : "/_owner_admin";
  return {
    schemaVersion: value.schema_version,
    webuiTemplate: template,
    isolationTier: value.isolation_tier === "tier_b_code_exec" ? "tier_b_code_exec" : "tier_a_shared_process",
    codeExec: {
      adapter: typeof value.code_exec?.adapter === "string" ? value.code_exec.adapter : "none",
      networkEgress: typeof value.code_exec?.network_egress === "string" ? value.code_exec.network_egress : "none",
      maxExecSeconds: Number.isFinite(value.code_exec?.max_exec_seconds) ? value.code_exec.max_exec_seconds : 30,
      maxMemoryMb: Number.isFinite(value.code_exec?.max_memory_mb) ? value.code_exec.max_memory_mb : 512
    },
    auth: {
      mode: authMode,
      ownerAdminPath,
      quotas: value.auth?.quotas || {},
      oidc: {
        issuerUrl: typeof value.auth?.oidc?.issuer_url === "string" ? value.auth.oidc.issuer_url : "",
        clientId: typeof value.auth?.oidc?.client_id === "string" ? value.auth.oidc.client_id : ""
      }
    },
    medicalReviewGate: {
      enabled: value.medical_review_gate?.enabled === true,
      disclaimerRequired: value.medical_review_gate?.disclaimer_required === true,
      phiRedactionLevel: typeof value.medical_review_gate?.phi_redaction_level === "string" ? value.medical_review_gate.phi_redaction_level : "none",
      reviewStates: Array.isArray(value.medical_review_gate?.review_states) ? value.medical_review_gate.review_states : [],
      requireHumanSignoffBeforeRelease: value.medical_review_gate?.require_human_signoff_before_release === true
    },
    persistence: {
      rootPath: typeof value.persistence?.root_path === "string" ? value.persistence.root_path : "/var/lib/opl-serve",
      backupBeforeUpgrade: value.persistence?.backup_before_upgrade !== false
    },
    branding: {
      titleZh: typeof value.branding?.title_zh === "string" ? value.branding.title_zh.trim() : "",
      titleEn: typeof value.branding?.title_en === "string" ? value.branding.title_en.trim() : "",
      summaryZh: typeof value.branding?.summary_zh === "string" ? value.branding.summary_zh.trim() : "",
      summaryEn: typeof value.branding?.summary_en === "string" ? value.branding.summary_en.trim() : "",
      disclaimerTextZh: typeof value.branding?.disclaimer_text_zh === "string" ? value.branding.disclaimer_text_zh.trim() : "",
      disclaimerTextEn: typeof value.branding?.disclaimer_text_en === "string" ? value.branding.disclaimer_text_en.trim() : ""
    }
  };
}

export function isOwnerAdminLocation(pathname, ownerAdminPath = "/_owner_admin") {
  const cleanTarget = String(ownerAdminPath || "/_owner_admin").replace(/\/+$/, "").toLowerCase();
  const cleanCurrent = String(pathname || "/").toLowerCase();
  return cleanCurrent === cleanTarget || cleanCurrent.startsWith(`${cleanTarget}/`);
}

export function describeAuthGate(profile) {
  const mode = profile?.auth?.mode || "public_demo";
  switch (mode) {
    case "invite_code":
      return { mode, title: "邀请码访问", description: "请输入工作空间管理员签发的邀请码以创建独立会话。", endpoint: "/api/auth/invite" };
    case "email_password":
      return { mode, title: "邮箱账号登录", description: "使用邮箱和密码登录或注册，凭证仅存于当前服务独立 auth.db。", endpoint: "/api/auth/login" };
    case "external_oidc":
      return {
        mode,
        title: "外部 OIDC 单点登录",
        description: "通过授权的外部 OIDC 身份源（PKCE S256）完成登录，不共享平台身份 Cookie。",
        endpoint: "/api/auth/oidc/start",
        issuerUrl: profile?.auth?.oidc?.issuerUrl || "",
        clientId: profile?.auth?.oidc?.clientId || ""
      };
    default:
      return { mode: "public_demo", title: "公开演示体验", description: "一键创建受配额限制的临时体验会话。", endpoint: "/api/auth/demo" };
  }
}

export function readRuntimeAgents(value) {
  const state = value?.app_state?.app_state;
  const entries = state?.agent_packages?.directory?.entries;
  if (value?.app_state?.version !== "g2" || state?.schema_version !== "opl_app_state.v1" || !Array.isArray(entries)) {
    throw new Error("Runtime returned an unsupported Agent directory response.");
  }
  const choices = [];
  for (const entry of entries) {
    if (entry.package_role !== "standard_agent" || entry.readiness?.operational_ready !== true || entry.readiness?.launch_allowed !== true) continue;
    for (const shortcut of entry.home_shortcuts || []) {
      const route = shortcut.route;
      if (route?.route_kind !== "agent_package_shortcut" || route.executor !== "codex_cli") continue;
      if (!entry.package_id || !shortcut.shortcut_id || !route.codex_visible_entry || !Array.isArray(entry.capability_metadata?.required_skill_ids)) continue;
      choices.push({
        id: JSON.stringify([entry.package_id, shortcut.shortcut_id]),
        label: entry.display_name || entry.package_id,
        selection: {
          package_id: entry.package_id,
          shortcut_id: shortcut.shortcut_id,
          codex_visible_entry: route.codex_visible_entry,
          required_skill_ids: entry.capability_metadata.required_skill_ids
        }
      });
    }
  }
  return { choices, modelReady: state.core?.codex?.model_access_ready === true };
}

export function agentMessageRequest(choice, prompt, threadId) {
  return threadId ? { prompt, threadId } : { prompt, agentSelection: choice.selection };
}

export function readAgentReply(value, expectedThreadId) {
  const turn = value?.canonicalThread?.turns?.find((item) => item.id === value.turnId);
  if (value?.executor !== "codex_app_server" || !value.threadId || !value.turnId ||
      value.canonicalThread?.id !== value.threadId || (expectedThreadId && expectedThreadId !== value.threadId) || !turn) {
    throw new Error("Runtime did not confirm the Agent turn on its conversation.");
  }
  if (turn.status !== "completed") {
    throw new Error(turn.error?.message || `Agent turn ${turn.status || "is unconfirmed"}.`);
  }
  if (typeof value.finalMessage !== "string" || !value.finalMessage.trim()) {
    throw new Error("Runtime completed the turn without an Agent answer.");
  }
  return { threadId: value.threadId, answer: value.finalMessage };
}
