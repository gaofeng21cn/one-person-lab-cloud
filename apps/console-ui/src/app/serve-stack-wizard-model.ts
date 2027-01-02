export type ServeWebuiTemplate =
  | "medical-consult"
  | "research-studio"
  | "chat-copilot"
  | "task-report"
  | "headless-api";

export type ServeIsolationTier = "tier_a_shared_process" | "tier_b_code_exec";
export type ServeCodeExecAdapter = "none" | "constrained_local" | "opensandbox_fabric";
export type ServeNetworkEgress = "none" | "gateway_only";
export type ServeAuthMode = "public_demo" | "invite_code" | "email_password" | "external_oidc";
export type ServePHIRedactionLevel = "none" | "metadata_only" | "strict_phi";
export type ServeReviewState =
  | "draft"
  | "needs_review"
  | "accepted"
  | "rejected"
  | "unsafe"
  | "unknown"
  | "superseded";

export type ServeIsolationChoice = "tier_a" | "tier_b_local" | "tier_b_sandbox";

export interface ServiceStackProfile {
  schema_version: "opl.service_stack_profile.v1";
  webui_template: ServeWebuiTemplate;
  isolation_tier: ServeIsolationTier;
  code_exec: {
    adapter: ServeCodeExecAdapter;
    network_egress: ServeNetworkEgress;
    max_exec_seconds: number;
    max_memory_mb: number;
  };
  auth: {
    mode: ServeAuthMode;
    owner_admin_path: string;
    quotas: {
      max_requests_per_day: number;
      max_tokens_per_day: number;
      max_storage_mb_per_user: number;
      max_concurrent_sessions_per_user: number;
      max_upload_mb: number;
      retention_days: number;
    };
    oidc: {
      issuer_url: string | null;
      client_id: string | null;
      client_secret_ref: string | null;
    };
  };
  medical_review_gate: {
    enabled: boolean;
    disclaimer_required: boolean;
    phi_redaction_level: ServePHIRedactionLevel;
    review_states: ServeReviewState[];
    require_human_signoff_before_release: boolean;
  };
  persistence: {
    root_path: "/var/lib/opl-serve";
    tenant_isolation: "directory_and_sqlite_wal";
    required_subdirs: string[];
    backup_before_upgrade: boolean;
  };
  branding: {
    title_zh: string;
    title_en: string;
    summary_zh: string;
    summary_en: string;
    disclaimer_text_zh?: string;
    disclaimer_text_en?: string;
  };
  source_manifest_ref?: {
    schema_version: "opl.serve_manifest.v1";
    package_id: string;
    package_version: string;
    package_digest: string;
    foundry_eval_passed: boolean;
  };
}

export interface ServeStackFieldError {
  field: string;
  message: string;
}

export const ALL_MEDICAL_REVIEW_STATES: ServeReviewState[] = [
  "draft",
  "needs_review",
  "accepted",
  "rejected",
  "unsafe",
  "unknown",
  "superseded"
];

export const SERVE_TEMPLATE_OPTIONS: Array<{
  value: ServeWebuiTemplate;
  label: string;
  description: string;
}> = [
  { value: "chat-copilot", label: "对话顾问（chat-copilot）", description: "多轮会话、流式输出与知识问答" },
  { value: "medical-consult", label: "医疗咨询与复核（medical-consult）", description: "强制严格脱敏、人工复核与免责声明" },
  { value: "research-studio", label: "科研分析工作台（research-studio）", description: "多文件上传、图表产出与引用溯源" },
  { value: "task-report", label: "异步任务报告（task-report）", description: "表单提交、进度追踪与报告导出" },
  { value: "headless-api", label: "纯 API 嵌入（headless-api）", description: "无前台交互界面，仅暴露受鉴权接口" }
];

export const SERVE_AUTH_MODE_OPTIONS: Array<{
  value: ServeAuthMode;
  label: string;
  description: string;
}> = [
  { value: "public_demo", label: "公开体验（public_demo）", description: "匿名短会话，适合低成本演示" },
  { value: "invite_code", label: "邀请码内测（invite_code）", description: "管理台签发邀请码，支持随时撤销" },
  { value: "email_password", label: "邮箱密码（email_password）", description: "独立用户库哈希存储与登录限速" },
  { value: "external_oidc", label: "企业单点登录（external_oidc）", description: "仅填写密钥引用名，严禁明文凭据" }
];

export const SERVE_ISOLATION_OPTIONS: Array<{
  value: ServeIsolationChoice;
  label: string;
  description: string;
}> = [
  { value: "tier_a", label: "Tier A · 共享进程隔离", description: "按用户目录与独立数据库逻辑隔离，不启用代码执行" },
  { value: "tier_b_local", label: "Tier B · 受控本地沙箱", description: "容器内无外网受限子进程，适合轻量脚本与绘图" },
  { value: "tier_b_sandbox", label: "Tier B · 弹性沙箱隔离", description: "同命名空间独立微虚机沙箱，按执行秒数归口计费" }
];

export function createDefaultServeStackProfile(): ServiceStackProfile {
  return {
    schema_version: "opl.service_stack_profile.v1",
    webui_template: "chat-copilot",
    isolation_tier: "tier_a_shared_process",
    code_exec: {
      adapter: "none",
      network_egress: "none",
      max_exec_seconds: 30,
      max_memory_mb: 512
    },
    auth: {
      mode: "invite_code",
      owner_admin_path: "/_owner_admin",
      quotas: {
        max_requests_per_day: 50,
        max_tokens_per_day: 100000,
        max_storage_mb_per_user: 100,
        max_concurrent_sessions_per_user: 2,
        max_upload_mb: 20,
        retention_days: 90
      },
      oidc: {
        issuer_url: null,
        client_id: null,
        client_secret_ref: null
      }
    },
    medical_review_gate: {
      enabled: false,
      disclaimer_required: false,
      phi_redaction_level: "metadata_only",
      review_states: [...ALL_MEDICAL_REVIEW_STATES],
      require_human_signoff_before_release: false
    },
    persistence: {
      root_path: "/var/lib/opl-serve",
      tenant_isolation: "directory_and_sqlite_wal",
      required_subdirs: ["tenants", "migrations", "audit", "cache"],
      backup_before_upgrade: true
    },
    branding: {
      title_zh: "智能体服务",
      title_en: "Agent Service",
      summary_zh: "单槽不可变部署的对外服务",
      summary_en: "Single-slot immutable hosted service",
      disclaimer_text_zh: "",
      disclaimer_text_en: ""
    }
  };
}

export function isMedicalLocked(profile: ServiceStackProfile): boolean {
  return profile.webui_template === "medical-consult" || profile.medical_review_gate.enabled;
}

export function resolveIsolationChoice(profile: ServiceStackProfile): ServeIsolationChoice {
  if (profile.isolation_tier === "tier_a_shared_process") return "tier_a";
  return profile.code_exec.adapter === "opensandbox_fabric" ? "tier_b_sandbox" : "tier_b_local";
}

export function applyTemplateSelection(
  current: ServiceStackProfile,
  template: ServeWebuiTemplate
): ServiceStackProfile {
  const next: ServiceStackProfile = structuredClone(current);
  next.webui_template = template;
  if (template === "medical-consult") {
    next.medical_review_gate = {
      enabled: true,
      disclaimer_required: true,
      phi_redaction_level: "strict_phi",
      review_states: [...ALL_MEDICAL_REVIEW_STATES],
      require_human_signoff_before_release: true
    };
    if (next.auth.mode === "public_demo") {
      next.auth.mode = "invite_code";
    }
    if (!next.branding.disclaimer_text_zh?.trim() && !next.branding.disclaimer_text_en?.trim()) {
      next.branding.disclaimer_text_zh = "本服务内容仅供参考，不构成临床诊断或治疗建议。";
      next.branding.disclaimer_text_en = "Informational only; not a substitute for clinical care.";
    }
  }
  return next;
}

export function applyIsolationSelection(
  current: ServiceStackProfile,
  choice: ServeIsolationChoice
): ServiceStackProfile {
  const next: ServiceStackProfile = structuredClone(current);
  if (choice === "tier_a") {
    next.isolation_tier = "tier_a_shared_process";
    next.code_exec.adapter = "none";
    next.code_exec.network_egress = "none";
  } else if (choice === "tier_b_local") {
    next.isolation_tier = "tier_b_code_exec";
    next.code_exec.adapter = "constrained_local";
  } else {
    next.isolation_tier = "tier_b_code_exec";
    next.code_exec.adapter = "opensandbox_fabric";
  }
  return next;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

export interface ImportManifestResult {
  ok: boolean;
  source?: "oma_serve_manifest" | "raw_profile";
  profile?: ServiceStackProfile;
  error?: string;
}

export function importOmaServeManifest(rawJson: string): ImportManifestResult {
  if (!rawJson.trim()) {
    return { ok: false, error: "请粘贴或上传清单 JSON 内容。" };
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(rawJson);
  } catch {
    return { ok: false, error: "JSON 格式无法解析，请检查逗号与引号。" };
  }
  const top = asRecord(parsed);
  if (!top) {
    return { ok: false, error: "清单根节点必须是 JSON 对象。" };
  }

  let source: "oma_serve_manifest" | "raw_profile" = "raw_profile";
  let candidate = top;
  if ("stack_profile_projection" in top) {
    const manifestSchema = top.schema_version;
    if (manifestSchema && manifestSchema !== "opl.serve_manifest.v1") {
      return { ok: false, error: `不支持的清单版本：${String(manifestSchema)}` };
    }
    const proj = asRecord(top.stack_profile_projection);
    if (!proj) {
      return { ok: false, error: "stack_profile_projection 必须是对象。" };
    }
    candidate = proj;
    source = "oma_serve_manifest";
  }

  if (candidate.schema_version !== "opl.service_stack_profile.v1") {
    return { ok: false, error: "配置缺少 schema_version: opl.service_stack_profile.v1。" };
  }

  const base = createDefaultServeStackProfile();
  const codeExec = asRecord(candidate.code_exec);
  const auth = asRecord(candidate.auth);
  const quotas = asRecord(auth?.quotas);
  const oidc = asRecord(auth?.oidc);
  const med = asRecord(candidate.medical_review_gate);
  const persist = asRecord(candidate.persistence);
  const brand = asRecord(candidate.branding);
  const ref = asRecord(candidate.source_manifest_ref);

  const profile: ServiceStackProfile = {
    schema_version: "opl.service_stack_profile.v1",
    webui_template: (typeof candidate.webui_template === "string" ? candidate.webui_template : base.webui_template) as ServeWebuiTemplate,
    isolation_tier: (typeof candidate.isolation_tier === "string" ? candidate.isolation_tier : base.isolation_tier) as ServeIsolationTier,
    code_exec: {
      adapter: (typeof codeExec?.adapter === "string" ? codeExec.adapter : base.code_exec.adapter) as ServeCodeExecAdapter,
      network_egress: (typeof codeExec?.network_egress === "string" ? codeExec.network_egress : base.code_exec.network_egress) as ServeNetworkEgress,
      max_exec_seconds: Number(codeExec?.max_exec_seconds ?? base.code_exec.max_exec_seconds),
      max_memory_mb: Number(codeExec?.max_memory_mb ?? base.code_exec.max_memory_mb)
    },
    auth: {
      mode: (typeof auth?.mode === "string" ? auth.mode : base.auth.mode) as ServeAuthMode,
      owner_admin_path: typeof auth?.owner_admin_path === "string" ? auth.owner_admin_path : base.auth.owner_admin_path,
      quotas: {
        max_requests_per_day: Number(quotas?.max_requests_per_day ?? base.auth.quotas.max_requests_per_day),
        max_tokens_per_day: Number(quotas?.max_tokens_per_day ?? base.auth.quotas.max_tokens_per_day),
        max_storage_mb_per_user: Number(quotas?.max_storage_mb_per_user ?? base.auth.quotas.max_storage_mb_per_user),
        max_concurrent_sessions_per_user: Number(quotas?.max_concurrent_sessions_per_user ?? base.auth.quotas.max_concurrent_sessions_per_user),
        max_upload_mb: Number(quotas?.max_upload_mb ?? base.auth.quotas.max_upload_mb),
        retention_days: Number(quotas?.retention_days ?? base.auth.quotas.retention_days)
      },
      oidc: {
        issuer_url: typeof oidc?.issuer_url === "string" ? oidc.issuer_url : null,
        client_id: typeof oidc?.client_id === "string" ? oidc.client_id : null,
        client_secret_ref: typeof oidc?.client_secret_ref === "string" ? oidc.client_secret_ref : null
      }
    },
    medical_review_gate: {
      enabled: Boolean(med?.enabled ?? base.medical_review_gate.enabled),
      disclaimer_required: Boolean(med?.disclaimer_required ?? base.medical_review_gate.disclaimer_required),
      phi_redaction_level: (typeof med?.phi_redaction_level === "string" ? med.phi_redaction_level : base.medical_review_gate.phi_redaction_level) as ServePHIRedactionLevel,
      review_states: Array.isArray(med?.review_states) ? med.review_states.map(String) as ServeReviewState[] : [...base.medical_review_gate.review_states],
      require_human_signoff_before_release: Boolean(med?.require_human_signoff_before_release ?? base.medical_review_gate.require_human_signoff_before_release)
    },
    persistence: {
      root_path: "/var/lib/opl-serve",
      tenant_isolation: "directory_and_sqlite_wal",
      required_subdirs: Array.isArray(persist?.required_subdirs) ? persist.required_subdirs.map(String) : [...base.persistence.required_subdirs],
      backup_before_upgrade: Boolean(persist?.backup_before_upgrade ?? true)
    },
    branding: {
      title_zh: typeof brand?.title_zh === "string" ? brand.title_zh : base.branding.title_zh,
      title_en: typeof brand?.title_en === "string" ? brand.title_en : base.branding.title_en,
      summary_zh: typeof brand?.summary_zh === "string" ? brand.summary_zh : base.branding.summary_zh,
      summary_en: typeof brand?.summary_en === "string" ? brand.summary_en : base.branding.summary_en,
      disclaimer_text_zh: typeof brand?.disclaimer_text_zh === "string" ? brand.disclaimer_text_zh : "",
      disclaimer_text_en: typeof brand?.disclaimer_text_en === "string" ? brand.disclaimer_text_en : ""
    }
  };
  if (ref) {
    profile.source_manifest_ref = {
      schema_version: "opl.serve_manifest.v1",
      package_id: String(ref.package_id ?? ""),
      package_version: String(ref.package_version ?? ""),
      package_digest: String(ref.package_digest ?? ""),
      foundry_eval_passed: Boolean(ref.foundry_eval_passed)
    };
  }
  return { ok: true, source, profile: applyTemplateSelection(profile, profile.webui_template) };
}

export function validateServeStackProfileLocal(profile: ServiceStackProfile): ServeStackFieldError[] {
  const errors: ServeStackFieldError[] = [];
  if (!profile.branding.title_zh.trim()) {
    errors.push({ field: "branding.title_zh", message: "请填写中文服务名称。" });
  }
  if (!profile.branding.title_en.trim()) {
    errors.push({ field: "branding.title_en", message: "请填写英文服务名称。" });
  }
  if (profile.isolation_tier === "tier_a_shared_process" && profile.code_exec.adapter !== "none") {
    errors.push({ field: "code_exec.adapter", message: "Tier A 必须禁用代码执行适配器。" });
  }
  if (profile.isolation_tier === "tier_b_code_exec" && profile.code_exec.adapter === "none") {
    errors.push({ field: "code_exec.adapter", message: "Tier B 必须选择受控本地或弹性沙箱适配器。" });
  }
  if (profile.auth.mode === "external_oidc") {
    if (!profile.auth.oidc.issuer_url || !/^https:\/\/[^\s]+$/.test(profile.auth.oidc.issuer_url)) {
      errors.push({ field: "auth.oidc.issuer_url", message: "外部单点登录需要有效的 HTTPS Issuer URL。" });
    }
    if (!profile.auth.oidc.client_id?.trim()) {
      errors.push({ field: "auth.oidc.client_id", message: "外部单点登录需要填写 Client ID。" });
    }
  }
  if (isMedicalLocked(profile)) {
    if (profile.auth.mode === "public_demo") {
      errors.push({ field: "auth.mode", message: "医疗咨询模板禁止启用公开演示免鉴权模式。" });
    }
    if (!profile.medical_review_gate.disclaimer_required || profile.medical_review_gate.phi_redaction_level !== "strict_phi" || !profile.medical_review_gate.require_human_signoff_before_release) {
      errors.push({ field: "medical_review_gate", message: "医疗咨询模板强制启用严格脱敏、免责声明与人工复核。" });
    }
    if (!profile.branding.disclaimer_text_zh?.trim() && !profile.branding.disclaimer_text_en?.trim()) {
      errors.push({ field: "branding.disclaimer_text_zh", message: "请填写免责声明（中英文至少一项）。" });
    }
  }
  if (profile.code_exec.max_exec_seconds < 1 || profile.code_exec.max_exec_seconds > 600) {
    errors.push({ field: "code_exec.max_exec_seconds", message: "最长执行时间需在 1～600 秒之间。" });
  }
  if (profile.code_exec.max_memory_mb < 64 || profile.code_exec.max_memory_mb > 16384) {
    errors.push({ field: "code_exec.max_memory_mb", message: "内存上限需在 64～16384 MB 之间。" });
  }
  return errors;
}

function canonicalSort(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(canonicalSort);
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      const child = (value as Record<string, unknown>)[key];
      if (child !== undefined) {
        out[key] = canonicalSort(child);
      }
    }
    return out;
  }
  return value;
}

export function canonicalizeProfileJson(profile: ServiceStackProfile): string {
  return JSON.stringify(canonicalSort(profile));
}

export async function computeServeStackDigestPreview(profile: ServiceStackProfile): Promise<string> {
  const bytes = new TextEncoder().encode(canonicalizeProfileJson(profile));
  const digest = await globalThis.crypto.subtle.digest("SHA-256", bytes);
  return "sha256:" + Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, "0")).join("");
}
