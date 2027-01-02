import { useEffect, useId, useRef, useState } from "react";
import { AlertCircle, CheckCircle2, ChevronDown, ChevronUp, ExternalLink, FileJson, ShieldCheck } from "lucide-react";

import type { ApiError } from "../../api/console-api.ts";
import {
  requestOwnerAdminSSOTicket,
  validateServeStackProfile,
  type OwnerAdminSSOResponse,
  type ValidateServeStackErrorPayload
} from "../../api/serve-stack-api.ts";
import {
  applyIsolationSelection,
  applyTemplateSelection,
  computeServeStackDigestPreview,
  createDefaultServeStackProfile,
  importOmaServeManifest,
  isMedicalLocked,
  resolveIsolationChoice,
  SERVE_AUTH_MODE_OPTIONS,
  SERVE_ISOLATION_OPTIONS,
  SERVE_TEMPLATE_OPTIONS,
  validateServeStackProfileLocal,
  type ServeAuthMode,
  type ServeIsolationChoice,
  type ServeStackFieldError,
  type ServeWebuiTemplate,
  type ServiceStackProfile
} from "../../app/serve-stack-wizard-model.ts";
import { Alert, Badge, Button, SegmentedControl } from "../ui/index.ts";
import "./serve-stack-wizard.css";

export interface ServeStackWizardPanelProps {
  workspaceId: string;
  accessUrl?: string | null;
  csrfToken: string;
}

type WizardStep = "manifest" | "template" | "auth" | "isolation";

const WIZARD_STEPS: Array<{ value: WizardStep; label: string }> = [
  { value: "manifest", label: "1. 导入清单" },
  { value: "template", label: "2. 模板与声明" },
  { value: "auth", label: "3. 访问与配额" },
  { value: "isolation", label: "4. 隔离与管理台" }
];

function fieldError(errors: ServeStackFieldError[], field: string): string | undefined {
  return errors.find((item) => item.field === field)?.message;
}

export function ServeStackWizardPanel({ workspaceId, accessUrl, csrfToken }: ServeStackWizardPanelProps) {
  const uid = useId();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [step, setStep] = useState<WizardStep>("manifest");
  const [manifestText, setManifestText] = useState("");
  const [importStatus, setImportStatus] = useState<{ kind: "ok" | "error"; message: string } | null>(null);
  const [profile, setProfile] = useState<ServiceStackProfile>(() => createDefaultServeStackProfile());
  const [localDigest, setLocalDigest] = useState<string>("");
  const [serverDigest, setServerDigest] = useState<string>("");
  const [errors, setErrors] = useState<ServeStackFieldError[]>([]);
  const [busy, setBusy] = useState(false);
  const [ssoBusy, setSsoBusy] = useState(false);
  const [ssoResult, setSsoResult] = useState<OwnerAdminSSOResponse | null>(null);
  const [ssoError, setSsoError] = useState("");

  const medicalLocked = isMedicalLocked(profile);
  const isolationChoice = resolveIsolationChoice(profile);

  useEffect(() => {
    let active = true;
    void computeServeStackDigestPreview(profile)
      .then((digest) => {
        if (active) setLocalDigest(digest);
      })
      .catch(() => {
        if (active) setLocalDigest("");
      });
    return () => {
      active = false;
    };
  }, [profile]);

  function handleImport() {
    const result = importOmaServeManifest(manifestText);
    if (!result.ok || !result.profile) {
      setImportStatus({ kind: "error", message: result.error || "导入失败。" });
      return;
    }
    setProfile(result.profile);
    setServerDigest("");
    setErrors(validateServeStackProfileLocal(result.profile));
    const sourceLabel = result.source === "oma_serve_manifest" ? "已提取 OMA 服务清单投影" : "已导入原始服务配置";
    setImportStatus({ kind: "ok", message: `${sourceLabel}（模板：${result.profile.webui_template}）。` });
  }

  async function handleFileChange(file: File | undefined) {
    if (!file) return;
    const text = await file.text();
    setManifestText(text);
    const result = importOmaServeManifest(text);
    if (!result.ok || !result.profile) {
      setImportStatus({ kind: "error", message: result.error || "文件解析失败。" });
      return;
    }
    setProfile(result.profile);
    setServerDigest("");
    setErrors(validateServeStackProfileLocal(result.profile));
    setImportStatus({ kind: "ok", message: `已从文件 ${file.name} 导入配置。` });
  }

  function handleTemplateChange(nextTemplate: ServeWebuiTemplate) {
    const next = applyTemplateSelection(profile, nextTemplate);
    setProfile(next);
    setServerDigest("");
    setErrors(validateServeStackProfileLocal(next));
  }

  function handleIsolationChange(choice: ServeIsolationChoice) {
    const next = applyIsolationSelection(profile, choice);
    setProfile(next);
    setServerDigest("");
    setErrors(validateServeStackProfileLocal(next));
  }

  async function handleValidateSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const localErrors = validateServeStackProfileLocal(profile);
    if (localErrors.length > 0) {
      setErrors(localErrors);
      return;
    }
    setBusy(true);
    setErrors([]);
    try {
      const response = await validateServeStackProfile(workspaceId, profile, csrfToken);
      setProfile(response.profile);
      setServerDigest(response.serviceStackProfileDigest);
    } catch (err) {
      const apiErr = err as ApiError;
      const payload = apiErr.payload as ValidateServeStackErrorPayload | undefined;
      if (payload?.errors && Array.isArray(payload.errors) && payload.errors.length > 0) {
        setErrors(payload.errors);
      } else {
        setErrors([{ field: "$", message: apiErr.message || "服务端校验失败，请稍后重试。" }]);
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleOpenOwnerAdmin() {
    setSsoBusy(true);
    setSsoError("");
    try {
      const result = await requestOwnerAdminSSOTicket(
        workspaceId,
        {
          targetPath: profile.auth.owner_admin_path || "/_owner_admin",
          accessUrl: accessUrl || undefined,
          ttlSeconds: 60
        },
        csrfToken
      );
      setSsoResult(result);
    } catch (err) {
      setSsoError(err instanceof Error ? err.message : "签发一次性管理台票据失败。");
    } finally {
      setSsoBusy(false);
    }
  }

  const currentIdx = WIZARD_STEPS.findIndex((item) => item.value === step);
  const titleZhError = fieldError(errors, "branding.title_zh");
  const titleEnError = fieldError(errors, "branding.title_en");
  const disclaimerError = fieldError(errors, "branding.disclaimer_text_zh");
  const oidcIssuerError = fieldError(errors, "auth.oidc.issuer_url");
  const oidcClientError = fieldError(errors, "auth.oidc.client_id");

  return (
    <section className="panel serve-stack-wizard-panel" data-serve-stack-wizard>
      <div className="serve-stack-wizard-header">
        <div>
          <h3>积木式服务装配向导</h3>
          <p>按清单配置模板、访问鉴权、每日配额与隔离档位，不改动当前计费与单槽部署。</p>
        </div>
        <Button
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
          size="sm"
          type="button"
          variant="outline"
        >
          {expanded ? <ChevronUp aria-hidden size={15} /> : <ChevronDown aria-hidden size={15} />}
          {expanded ? "收起向导" : "展开装配向导"}
        </Button>
      </div>

      {expanded ? (
        <form aria-label="积木式服务装配向导" className="serve-stack-wizard-form" noValidate onSubmit={handleValidateSubmit}>
          <div className="serve-stack-wizard-steps">
            <SegmentedControl<WizardStep>
              ariaLabel="装配步骤"
              onChange={setStep}
              options={WIZARD_STEPS}
              value={step}
            />
          </div>

          {step === "manifest" ? (
            <fieldset className="serve-stack-wizard-fieldset">
              <legend>步骤 1 · 导入 OMA 服务清单（serve_manifest.json）</legend>
              <div className="serve-stack-wizard-field">
                <label htmlFor={`${uid}-manifest`}>清单 JSON 内容</label>
                <textarea
                  className="serve-stack-wizard-textarea"
                  id={`${uid}-manifest`}
                  name="manifest_json"
                  onChange={(e) => setManifestText(e.target.value)}
                  placeholder='粘贴 opl.serve_manifest.v1 或 opl.service_stack_profile.v1 JSON'
                  spellCheck={false}
                  value={manifestText}
                />
              </div>
              <div className="serve-stack-wizard-nav">
                <Button onClick={handleImport} size="sm" type="button" variant="outline">
                  <FileJson aria-hidden size={15} />
                  解析并预填
                </Button>
                <input
                  accept=".json,application/json"
                  hidden
                  onChange={(e) => void handleFileChange(e.target.files?.[0])}
                  ref={fileInputRef}
                  type="file"
                />
                <Button onClick={() => fileInputRef.current?.click()} size="sm" type="button" variant="ghost">
                  选择本地 JSON 文件
                </Button>
              </div>
              {importStatus ? (
                <div aria-live="polite">
                  <Alert
                    color={importStatus.kind === "ok" ? "success" : "danger"}
                    description={importStatus.message}
                    indicator={importStatus.kind === "ok" ? <CheckCircle2 size={16} /> : <AlertCircle size={16} />}
                    title={importStatus.kind === "ok" ? "清单已导入" : "清单解析失败"}
                  />
                </div>
              ) : null}
              {profile.source_manifest_ref ? (
                <div className="serve-stack-wizard-locks">
                  <Badge color="info">来源包：{profile.source_manifest_ref.package_id}@{profile.source_manifest_ref.package_version}</Badge>
                  <Badge color={profile.source_manifest_ref.foundry_eval_passed ? "success" : "warning"}>
                    {profile.source_manifest_ref.foundry_eval_passed ? "评测已通过" : "评测未通过"}
                  </Badge>
                </div>
              ) : null}
            </fieldset>
          ) : null}

          {step === "template" ? (
            <fieldset className="serve-stack-wizard-fieldset">
              <legend>步骤 2 · 选择 4+1 界面模板与品牌声明</legend>
              <div className="serve-stack-wizard-radio-list">
                {SERVE_TEMPLATE_OPTIONS.map((opt) => (
                  <label className="serve-stack-wizard-radio-item" key={opt.value}>
                    <input
                      checked={profile.webui_template === opt.value}
                      name={`${uid}-template`}
                      onChange={() => handleTemplateChange(opt.value)}
                      type="radio"
                      value={opt.value}
                    />
                    <span className="serve-stack-wizard-radio-copy">
                      <strong>{opt.label}</strong>
                      <span>{opt.description}</span>
                    </span>
                  </label>
                ))}
              </div>
              {medicalLocked ? (
                <div aria-live="polite" className="serve-stack-wizard-locks" data-medical-lock-banner>
                  <Badge color="warning">已锁定：strict_phi 脱敏</Badge>
                  <Badge color="warning">已锁定：人工复核放行</Badge>
                  <Badge color="warning">已锁定：强制免责声明</Badge>
                  <Badge color="danger">已禁用：public_demo 免鉴权</Badge>
                </div>
              ) : null}
              <div className="serve-stack-wizard-grid">
                <div className="serve-stack-wizard-field">
                  <label htmlFor={`${uid}-title-zh`}>中文服务名称 *</label>
                  <input
                    aria-invalid={titleZhError ? true : undefined}
                    id={`${uid}-title-zh`}
                    onChange={(e) => setProfile({ ...profile, branding: { ...profile.branding, title_zh: e.target.value } })}
                    required
                    type="text"
                    value={profile.branding.title_zh}
                  />
                  {titleZhError ? <span className="serve-stack-wizard-field-error">{titleZhError}</span> : null}
                </div>
                <div className="serve-stack-wizard-field">
                  <label htmlFor={`${uid}-title-en`}>英文服务名称 *</label>
                  <input
                    aria-invalid={titleEnError ? true : undefined}
                    id={`${uid}-title-en`}
                    onChange={(e) => setProfile({ ...profile, branding: { ...profile.branding, title_en: e.target.value } })}
                    required
                    type="text"
                    value={profile.branding.title_en}
                  />
                  {titleEnError ? <span className="serve-stack-wizard-field-error">{titleEnError}</span> : null}
                </div>
              </div>
              <div className="serve-stack-wizard-field">
                <label htmlFor={`${uid}-disclaimer-zh`}>
                  免责声明（中文）{medicalLocked ? " *" : ""}
                </label>
                <textarea
                  aria-describedby={disclaimerError ? `${uid}-disclaimer-err` : undefined}
                  aria-invalid={disclaimerError ? true : undefined}
                  id={`${uid}-disclaimer-zh`}
                  onChange={(e) => setProfile({ ...profile, branding: { ...profile.branding, disclaimer_text_zh: e.target.value } })}
                  required={medicalLocked}
                  rows={2}
                  value={profile.branding.disclaimer_text_zh || ""}
                />
                {disclaimerError ? (
                  <span className="serve-stack-wizard-field-error" id={`${uid}-disclaimer-err`}>{disclaimerError}</span>
                ) : null}
              </div>
            </fieldset>
          ) : null}

          {step === "auth" ? (
            <fieldset className="serve-stack-wizard-fieldset">
              <legend>步骤 3 · 访问控制模式与每日配额</legend>
              <div className="serve-stack-wizard-radio-list">
                {SERVE_AUTH_MODE_OPTIONS.map((opt) => {
                  const disabled = medicalLocked && opt.value === "public_demo";
                  return (
                    <label className="serve-stack-wizard-radio-item" data-disabled={disabled ? "true" : undefined} key={opt.value}>
                      <input
                        checked={profile.auth.mode === opt.value}
                        disabled={disabled}
                        name={`${uid}-auth-mode`}
                        onChange={() => setProfile({ ...profile, auth: { ...profile.auth, mode: opt.value as ServeAuthMode } })}
                        type="radio"
                        value={opt.value}
                      />
                      <span className="serve-stack-wizard-radio-copy">
                        <strong>{opt.label}{disabled ? "（医疗模板已禁用）" : ""}</strong>
                        <span>{opt.description}</span>
                      </span>
                    </label>
                  );
                })}
              </div>
              {profile.auth.mode === "external_oidc" ? (
                <div className="serve-stack-wizard-grid">
                  <div className="serve-stack-wizard-field">
                    <label htmlFor={`${uid}-oidc-issuer`}>OIDC Issuer URL（HTTPS） *</label>
                    <input
                      aria-invalid={oidcIssuerError ? true : undefined}
                      autoCapitalize="none"
                      autoCorrect="off"
                      id={`${uid}-oidc-issuer`}
                      onChange={(e) => setProfile({ ...profile, auth: { ...profile.auth, oidc: { ...profile.auth.oidc, issuer_url: e.target.value || null } } })}
                      spellCheck={false}
                      type="url"
                      value={profile.auth.oidc.issuer_url || ""}
                    />
                    {oidcIssuerError ? <span className="serve-stack-wizard-field-error">{oidcIssuerError}</span> : null}
                  </div>
                  <div className="serve-stack-wizard-field">
                    <label htmlFor={`${uid}-oidc-client`}>Client ID *</label>
                    <input
                      aria-invalid={oidcClientError ? true : undefined}
                      autoCapitalize="none"
                      autoCorrect="off"
                      id={`${uid}-oidc-client`}
                      onChange={(e) => setProfile({ ...profile, auth: { ...profile.auth, oidc: { ...profile.auth.oidc, client_id: e.target.value || null } } })}
                      spellCheck={false}
                      type="text"
                      value={profile.auth.oidc.client_id || ""}
                    />
                    {oidcClientError ? <span className="serve-stack-wizard-field-error">{oidcClientError}</span> : null}
                  </div>
                  <div className="serve-stack-wizard-field">
                    <label htmlFor={`${uid}-oidc-secret-ref`}>Client Secret 引用名（禁填明文）</label>
                    <input
                      autoCapitalize="none"
                      autoCorrect="off"
                      id={`${uid}-oidc-secret-ref`}
                      onChange={(e) => setProfile({ ...profile, auth: { ...profile.auth, oidc: { ...profile.auth.oidc, client_secret_ref: e.target.value || null } } })}
                      placeholder="例如 oidc-client-secret"
                      spellCheck={false}
                      type="text"
                      value={profile.auth.oidc.client_secret_ref || ""}
                    />
                  </div>
                </div>
              ) : null}
              <div className="serve-stack-wizard-grid">
                <div className="serve-stack-wizard-field">
                  <label htmlFor={`${uid}-q-req`}>每日请求上限</label>
                  <input
                    id={`${uid}-q-req`}
                    min={0}
                    onChange={(e) => setProfile({ ...profile, auth: { ...profile.auth, quotas: { ...profile.auth.quotas, max_requests_per_day: Number(e.target.value) } } })}
                    type="number"
                    value={profile.auth.quotas.max_requests_per_day}
                  />
                </div>
                <div className="serve-stack-wizard-field">
                  <label htmlFor={`${uid}-q-tok`}>每日 Token 上限</label>
                  <input
                    id={`${uid}-q-tok`}
                    min={0}
                    onChange={(e) => setProfile({ ...profile, auth: { ...profile.auth, quotas: { ...profile.auth.quotas, max_tokens_per_day: Number(e.target.value) } } })}
                    type="number"
                    value={profile.auth.quotas.max_tokens_per_day}
                  />
                </div>
                <div className="serve-stack-wizard-field">
                  <label htmlFor={`${uid}-q-storage`}>单用户存储（MB）</label>
                  <input
                    id={`${uid}-q-storage`}
                    min={1}
                    onChange={(e) => setProfile({ ...profile, auth: { ...profile.auth, quotas: { ...profile.auth.quotas, max_storage_mb_per_user: Number(e.target.value) } } })}
                    type="number"
                    value={profile.auth.quotas.max_storage_mb_per_user}
                  />
                </div>
                <div className="serve-stack-wizard-field">
                  <label htmlFor={`${uid}-q-sess`}>并发会话上限</label>
                  <input
                    id={`${uid}-q-sess`}
                    min={1}
                    onChange={(e) => setProfile({ ...profile, auth: { ...profile.auth, quotas: { ...profile.auth.quotas, max_concurrent_sessions_per_user: Number(e.target.value) } } })}
                    type="number"
                    value={profile.auth.quotas.max_concurrent_sessions_per_user}
                  />
                </div>
              </div>
            </fieldset>
          ) : null}

          {step === "isolation" ? (
            <fieldset className="serve-stack-wizard-fieldset">
              <legend>步骤 4 · 隔离档位、摘要预览与服务管理台跳转</legend>
              <div className="serve-stack-wizard-radio-list">
                {SERVE_ISOLATION_OPTIONS.map((opt) => (
                  <label className="serve-stack-wizard-radio-item" key={opt.value}>
                    <input
                      checked={isolationChoice === opt.value}
                      name={`${uid}-isolation`}
                      onChange={() => handleIsolationChange(opt.value)}
                      type="radio"
                      value={opt.value}
                    />
                    <span className="serve-stack-wizard-radio-copy">
                      <strong>{opt.label}</strong>
                      <span>{opt.description}</span>
                    </span>
                  </label>
                ))}
              </div>
              <div className="serve-stack-wizard-digest" aria-live="polite">
                <div><strong>实时配置摘要（本地预览）</strong>：<code>{localDigest || "计算中…"}</code></div>
                {serverDigest ? (
                  <div data-authoritative-digest>
                    <strong>权威摘要（服务端已校验）</strong>：<code>{serverDigest}</code>
                  </div>
                ) : null}
              </div>
              <div className="serve-stack-wizard-nav">
                <Button busy={busy} color="primary" type="submit">
                  <ShieldCheck aria-hidden size={15} />
                  校验配置并生成权威摘要
                </Button>
                <Button
                  busy={ssoBusy}
                  onClick={() => void handleOpenOwnerAdmin()}
                  type="button"
                  variant="outline"
                >
                  <ExternalLink aria-hidden size={15} />
                  打开服务管理台（/_owner_admin SSO）
                </Button>
              </div>
              {ssoResult ? (
                <div aria-live="polite" data-owner-admin-sso-result>
                  <Alert
                    color="success"
                    description={`一次性票据已签发（有效期 ${ssoResult.ttlSeconds} 秒，与平台登录会话完全隔离）。跳转地址：${ssoResult.redirectUrl}`}
                    indicator={<CheckCircle2 size={16} />}
                    title="管理台 SSO 票据已就绪"
                  />
                </div>
              ) : null}
              {ssoError ? (
                <div aria-live="polite">
                  <Alert color="danger" description={ssoError} indicator={<AlertCircle size={16} />} title="SSO 票据签发失败" />
                </div>
              ) : null}
            </fieldset>
          ) : null}

          {errors.length > 0 ? (
            <div aria-live="polite">
              <Alert
                color="danger"
                description={errors.map((item) => `${item.field}: ${item.message}`).join("；")}
                indicator={<AlertCircle size={16} />}
                title={`发现 ${errors.length} 项配置问题`}
              />
            </div>
          ) : null}

          <div className="serve-stack-wizard-actions">
            <div className="serve-stack-wizard-nav">
              <Button
                disabled={currentIdx <= 0}
                onClick={() => setStep(WIZARD_STEPS[Math.max(0, currentIdx - 1)]!.value)}
                size="sm"
                type="button"
                variant="ghost"
              >
                上一步
              </Button>
              <Button
                disabled={currentIdx >= WIZARD_STEPS.length - 1}
                onClick={() => setStep(WIZARD_STEPS[Math.min(WIZARD_STEPS.length - 1, currentIdx + 1)]!.value)}
                size="sm"
                type="button"
                variant="outline"
              >
                下一步
              </Button>
            </div>
            <Badge color={medicalLocked ? "warning" : "info"}>
              当前模板：{profile.webui_template} · {profile.auth.mode}
            </Badge>
          </div>
        </form>
      ) : null}
    </section>
  );
}
