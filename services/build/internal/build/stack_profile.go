package build

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"

	api "opl-cloud/packages/contracts/go/api"
)

const (
	// ServiceStackProfileSchemaV1 is the canonical schema identifier shared with OMA.
	ServiceStackProfileSchemaV1 = "opl.service_stack_profile.v1"
	// ServeManifestSchemaV1 is the upstream OMA manifest schema identifier.
	ServeManifestSchemaV1 = "opl.serve_manifest.v1"
	// ServePersistenceRoot is the sole persistent volume mount point inside the container.
	ServePersistenceRoot = "/var/lib/opl-serve"
	// ServeStackProfileMountPath is where the immutable profile JSON is placed inside the OCI image.
	ServeStackProfileMountPath = "/etc/opl-serve/stack-profile.json"
)

var (
	validWebuiTemplates = map[string]bool{
		"medical-consult": true,
		"research-studio": true,
		"chat-copilot":    true,
		"task-report":     true,
		"headless-api":    true,
	}
	validIsolationTiers = map[string]bool{
		"tier_a_shared_process": true,
		"tier_b_code_exec":      true,
	}
	validCodeExecAdapters = map[string]bool{
		"none":               true,
		"constrained_local":  true,
		"opensandbox_fabric": true,
	}
	validNetworkEgress = map[string]bool{
		"none":         true,
		"gateway_only": true,
	}
	validAuthModes = map[string]bool{
		"public_demo":    true,
		"invite_code":    true,
		"email_password": true,
		"external_oidc":  true,
	}
	validPHIRedactionLevels = map[string]bool{
		"none":          true,
		"metadata_only": true,
		"strict_phi":    true,
	}
	validReviewStates = map[string]bool{
		"draft":        true,
		"needs_review": true,
		"accepted":     true,
		"rejected":     true,
		"unsafe":       true,
		"unknown":      true,
		"superseded":   true,
	}
	forbiddenProfileKeys = map[string]bool{
		"privileged":      true,
		"docker_sock":     true,
		"docker_socket":   true,
		"dind":            true,
		"host_network":    true,
		"host_pid":        true,
		"cap_add":         true,
		"api_key":         true,
		"apikey":          true,
		"client_secret":   true,
		"password":        true,
		"secret":          true,
		"access_token":    true,
		"refresh_token":   true,
		"bearer_token":    true,
		"private_key":     true,
		"kubeconfig":      true,
		"registry_secret": true,
	}
	ownerAdminPathPattern = regexp.MustCompile(`^/_[a-z0-9][a-z0-9_-]*(?:/[a-z0-9][a-z0-9_-]*)*$`)
	subdirPattern         = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	packageIDPattern      = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	secretRefPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	profileFilePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	forbiddenValuePattern = regexp.MustCompile(`(?i)(/var/run/docker\.sock|\bdocker-in-docker\b|\bdind\b|\bsys_admin\b|sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----)`)
)

// ServiceStackProfile is the declarative 4th immutable BuildKit input aligned with
// docs/spec/service-stack-profile.v1.schema.json.
type ServiceStackProfile struct {
	SchemaVersion     string                  `json:"schema_version"`
	WebuiTemplate     string                  `json:"webui_template"`
	IsolationTier     string                  `json:"isolation_tier"`
	CodeExec          StackCodeExecConfig     `json:"code_exec"`
	Auth              StackAuthConfig         `json:"auth"`
	MedicalReviewGate StackMedicalReviewGate  `json:"medical_review_gate"`
	Persistence       StackPersistenceConfig  `json:"persistence"`
	Branding          StackBrandingConfig     `json:"branding"`
	SourceManifestRef *StackSourceManifestRef `json:"source_manifest_ref,omitempty"`
}

type StackCodeExecConfig struct {
	Adapter        string `json:"adapter"`
	NetworkEgress  string `json:"network_egress"`
	MaxExecSeconds int    `json:"max_exec_seconds"`
	MaxMemoryMB    int    `json:"max_memory_mb"`
}

type StackAuthConfig struct {
	Mode           string           `json:"mode"`
	OwnerAdminPath string           `json:"owner_admin_path"`
	Quotas         StackAuthQuotas  `json:"quotas"`
	OIDC           StackOIDCConfig  `json:"oidc"`
}

type StackAuthQuotas struct {
	MaxRequestsPerDay            int `json:"max_requests_per_day"`
	MaxTokensPerDay              int `json:"max_tokens_per_day"`
	MaxStorageMBPerUser          int `json:"max_storage_mb_per_user"`
	MaxConcurrentSessionsPerUser int `json:"max_concurrent_sessions_per_user"`
	MaxUploadMB                  int `json:"max_upload_mb"`
	RetentionDays                int `json:"retention_days"`
}

type StackOIDCConfig struct {
	IssuerURL       *string `json:"issuer_url"`
	ClientID        *string `json:"client_id"`
	ClientSecretRef *string `json:"client_secret_ref"`
}

type StackMedicalReviewGate struct {
	Enabled                          bool     `json:"enabled"`
	DisclaimerRequired               bool     `json:"disclaimer_required"`
	PHIRedactionLevel                string   `json:"phi_redaction_level"`
	ReviewStates                     []string `json:"review_states"`
	RequireHumanSignoffBeforeRelease bool     `json:"require_human_signoff_before_release"`
}

type StackPersistenceConfig struct {
	RootPath            string   `json:"root_path"`
	TenantIsolation     string   `json:"tenant_isolation"`
	RequiredSubdirs     []string `json:"required_subdirs"`
	BackupBeforeUpgrade bool     `json:"backup_before_upgrade"`
}

type StackBrandingConfig struct {
	TitleZH          string `json:"title_zh"`
	TitleEN          string `json:"title_en"`
	SummaryZH        string `json:"summary_zh"`
	SummaryEN        string `json:"summary_en"`
	DisclaimerTextZH string `json:"disclaimer_text_zh,omitempty"`
	DisclaimerTextEN string `json:"disclaimer_text_en,omitempty"`
}

type StackSourceManifestRef struct {
	SchemaVersion     string `json:"schema_version"`
	PackageID         string `json:"package_id"`
	PackageVersion    string `json:"package_version"`
	PackageDigest     string `json:"package_digest"`
	FoundryEvalPassed bool   `json:"foundry_eval_passed"`
}

func scanRawProfileForbidden(v any, keyPath string) error {
	switch node := v.(type) {
	case map[string]any:
		for k, child := range node {
			if forbiddenProfileKeys[strings.ToLower(k)] {
				return fmt.Errorf("forbidden privileged or secret field %q in ServiceStackProfile", keyPath+"."+k)
			}
			if err := scanRawProfileForbidden(child, keyPath+"."+k); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range node {
			if err := scanRawProfileForbidden(child, fmt.Sprintf("%s[%d]", keyPath, i)); err != nil {
				return err
			}
		}
	case string:
		if forbiddenValuePattern.MatchString(node) {
			return fmt.Errorf("forbidden DinD, privilege, or secret literal at %s", keyPath)
		}
	}
	return nil
}

// ParseServiceStackProfile strictly parses and validates a ServiceStackProfile JSON payload.
// It rejects unknown fields, privileged/DinD directives, and plaintext secrets.
func ParseServiceStackProfile(raw []byte) (*ServiceStackProfile, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("ServiceStackProfile JSON is empty")
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, fmt.Errorf("invalid ServiceStackProfile JSON: %w", err)
	}
	if err := scanRawProfileForbidden(generic, "$"); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var profile ServiceStackProfile
	if err := dec.Decode(&profile); err != nil {
		return nil, fmt.Errorf("ServiceStackProfile schema decode failed: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("trailing data after ServiceStackProfile JSON")
	}
	if err := ValidateServiceStackProfile(&profile); err != nil {
		return nil, err
	}
	return &profile, nil
}

// ValidateServiceStackProfile enforces all cross-field safety invariants.
func ValidateServiceStackProfile(p *ServiceStackProfile) error {
	if p == nil {
		return errors.New("ServiceStackProfile is nil")
	}
	if p.SchemaVersion != ServiceStackProfileSchemaV1 {
		return fmt.Errorf("unsupported ServiceStackProfile schema_version %q", p.SchemaVersion)
	}
	if !validWebuiTemplates[p.WebuiTemplate] {
		return fmt.Errorf("unsupported webui_template %q", p.WebuiTemplate)
	}
	if !validIsolationTiers[p.IsolationTier] {
		return fmt.Errorf("unsupported isolation_tier %q", p.IsolationTier)
	}
	if !validCodeExecAdapters[p.CodeExec.Adapter] {
		return fmt.Errorf("unsupported code_exec.adapter %q", p.CodeExec.Adapter)
	}
	if p.IsolationTier == "tier_a_shared_process" && p.CodeExec.Adapter != "none" {
		return errors.New("tier_a_shared_process requires code_exec.adapter == none")
	}
	if p.IsolationTier == "tier_b_code_exec" && p.CodeExec.Adapter == "none" {
		return errors.New("tier_b_code_exec requires constrained_local or opensandbox_fabric adapter")
	}
	if !validNetworkEgress[p.CodeExec.NetworkEgress] {
		return fmt.Errorf("unsupported code_exec.network_egress %q", p.CodeExec.NetworkEgress)
	}
	if p.CodeExec.MaxExecSeconds < 1 || p.CodeExec.MaxExecSeconds > 600 {
		return errors.New("code_exec.max_exec_seconds must be within [1, 600]")
	}
	if p.CodeExec.MaxMemoryMB < 64 || p.CodeExec.MaxMemoryMB > 16384 {
		return errors.New("code_exec.max_memory_mb must be within [64, 16384]")
	}
	if !validAuthModes[p.Auth.Mode] {
		return fmt.Errorf("unsupported auth.mode %q", p.Auth.Mode)
	}
	if !ownerAdminPathPattern.MatchString(p.Auth.OwnerAdminPath) || strings.Contains(p.Auth.OwnerAdminPath, "..") || path.Clean(p.Auth.OwnerAdminPath) != p.Auth.OwnerAdminPath {
		return fmt.Errorf("invalid auth.owner_admin_path %q", p.Auth.OwnerAdminPath)
	}
	q := p.Auth.Quotas
	if q.MaxRequestsPerDay < 0 || q.MaxTokensPerDay < 0 || q.MaxStorageMBPerUser < 1 || q.MaxConcurrentSessionsPerUser < 1 || q.MaxUploadMB < 1 || q.RetentionDays < 1 {
		return errors.New("auth.quotas values violate bounds")
	}
	if p.Auth.Mode == "external_oidc" {
		if p.Auth.OIDC.IssuerURL == nil || *p.Auth.OIDC.IssuerURL == "" || p.Auth.OIDC.ClientID == nil || *p.Auth.OIDC.ClientID == "" {
			return errors.New("external_oidc requires issuer_url and client_id")
		}
		u, err := url.Parse(*p.Auth.OIDC.IssuerURL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("external_oidc issuer_url must be a valid https URL")
		}
	}
	if p.Auth.OIDC.ClientSecretRef != nil && *p.Auth.OIDC.ClientSecretRef != "" {
		secretRef := *p.Auth.OIDC.ClientSecretRef
		if !secretRefPattern.MatchString(secretRef) || strings.Contains(secretRef, "..") {
			return errors.New("auth.oidc.client_secret_ref must be a safe Secret reference name")
		}
	}
	if !validPHIRedactionLevels[p.MedicalReviewGate.PHIRedactionLevel] {
		return fmt.Errorf("unsupported medical_review_gate.phi_redaction_level %q", p.MedicalReviewGate.PHIRedactionLevel)
	}
	seenStates := map[string]bool{}
	for _, st := range p.MedicalReviewGate.ReviewStates {
		if !validReviewStates[st] {
			return fmt.Errorf("unsupported review state %q", st)
		}
		if seenStates[st] {
			return fmt.Errorf("duplicate review state %q", st)
		}
		seenStates[st] = true
	}
	if p.WebuiTemplate == "medical-consult" || p.MedicalReviewGate.Enabled {
		if !p.MedicalReviewGate.Enabled || !p.MedicalReviewGate.DisclaimerRequired || p.MedicalReviewGate.PHIRedactionLevel != "strict_phi" || !p.MedicalReviewGate.RequireHumanSignoffBeforeRelease {
			return errors.New("medical-consult / enabled medical_review_gate requires strict_phi, disclaimer_required, and human signoff")
		}
		for _, req := range []string{"draft", "needs_review", "accepted"} {
			if !seenStates[req] {
				return fmt.Errorf("medical_review_gate.review_states must include %q", req)
			}
		}
		if strings.TrimSpace(p.Branding.DisclaimerTextZH) == "" && strings.TrimSpace(p.Branding.DisclaimerTextEN) == "" {
			return errors.New("medical_review_gate requires disclaimer_text_zh or disclaimer_text_en")
		}
		if p.Auth.Mode == "public_demo" {
			return errors.New("medical_review_gate forbids public_demo auth mode")
		}
	}
	if p.Persistence.RootPath != ServePersistenceRoot {
		return fmt.Errorf("persistence.root_path must equal %s", ServePersistenceRoot)
	}
	if p.Persistence.TenantIsolation != "directory_and_sqlite_wal" {
		return errors.New("persistence.tenant_isolation must equal directory_and_sqlite_wal")
	}
	if len(p.Persistence.RequiredSubdirs) == 0 {
		return errors.New("persistence.required_subdirs must not be empty")
	}
	seenDirs := map[string]bool{}
	for _, d := range p.Persistence.RequiredSubdirs {
		if !subdirPattern.MatchString(d) || seenDirs[d] {
			return fmt.Errorf("invalid or duplicate persistence subdir %q", d)
		}
		seenDirs[d] = true
	}
	if strings.TrimSpace(p.Branding.TitleZH) == "" || strings.TrimSpace(p.Branding.TitleEN) == "" {
		return errors.New("branding.title_zh and branding.title_en are required")
	}
	if ref := p.SourceManifestRef; ref != nil {
		if ref.SchemaVersion != ServeManifestSchemaV1 {
			return fmt.Errorf("unsupported source_manifest_ref.schema_version %q", ref.SchemaVersion)
		}
		if !packageIDPattern.MatchString(ref.PackageID) || strings.TrimSpace(ref.PackageVersion) == "" || !digestPattern.MatchString(ref.PackageDigest) {
			return errors.New("invalid source_manifest_ref package identity or digest")
		}
		if !ref.FoundryEvalPassed {
			return errors.New("source_manifest_ref.foundry_eval_passed must be true for production BuildKit admission")
		}
	}
	return nil
}

// ServiceStackProfileDigest computes the canonical SHA-256 digest of a validated profile.
func ServiceStackProfileDigest(p *ServiceStackProfile) (string, error) {
	if err := ValidateServiceStackProfile(p); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	// Re-decode into map[string]any so Go's json.Marshal guarantees deterministic sorted keys.
	var canonical map[string]any
	if err := json.Unmarshal(encoded, &canonical); err != nil {
		return "", err
	}
	bytesOut, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	return digest(bytesOut), nil
}

// BuildInputDigestWithProfile binds an optional ServiceStackProfile into the immutable
// snapshot digest. When profile is nil, it preserves BuildInputDigestBytes byte-for-byte
// so legacy 3-input snapshots remain fully compatible.
func BuildInputDigestWithProfile(in *api.BuildInputSnapshot, profile *ServiceStackProfile) ([]byte, string, error) {
	base := BuildInputDigestBytes(in)
	if len(base) == 0 {
		return nil, "", errors.New("Build input snapshot is not encodable")
	}
	if profile == nil {
		return base, digest(base), nil
	}
	profDigest, err := ServiceStackProfileDigest(profile)
	if err != nil {
		return nil, "", err
	}
	h := sha256.New()
	h.Write(base)
	h.Write([]byte("\nservice_stack_profile_digest:"))
	h.Write([]byte(profDigest))
	sum := "sha256:" + hex.EncodeToString(h.Sum(nil))
	envelope := append(append([]byte{}, base...), []byte("\nservice_stack_profile_digest:"+profDigest)...)
	return envelope, sum, nil
}

// FixedDockerfileWithProfile renders the single parameterized BuildKit recipe without
// maintaining combinatorial per-template Dockerfiles. When profile is nil, it returns
// FixedDockerfile(in) byte-identically.
func FixedDockerfileWithProfile(in *api.BuildInputSnapshot, profile *ServiceStackProfile, profileFile string) ([]byte, error) {
	base := FixedDockerfile(in)
	if profile == nil {
		return base, nil
	}
	profDigest, err := ServiceStackProfileDigest(profile)
	if err != nil {
		return nil, err
	}
	cleanFile := path.Clean(profileFile)
	if cleanFile == "." || cleanFile == ".." || strings.HasPrefix(cleanFile, "/") || strings.HasPrefix(cleanFile, "../") || !profileFilePattern.MatchString(cleanFile) {
		return nil, fmt.Errorf("unsafe stack profile context path %q", profileFile)
	}
	extra := fmt.Sprintf("COPY --from=stack_profile --chown=0:0 --chmod=0444 %s %s\nLABEL org.opl.serve.stack-profile-digest=%q org.opl.serve.webui-template=%q org.opl.serve.isolation-tier=%q\n", cleanFile, ServeStackProfileMountPath, profDigest, profile.WebuiTemplate, profile.IsolationTier)
	marker := "ENTRYPOINT "
	idx := strings.LastIndex(string(base), marker)
	if idx < 0 {
		return append(base, []byte(extra)...), nil
	}
	var out bytes.Buffer
	out.Write(base[:idx])
	out.WriteString(extra)
	out.Write(base[idx:])
	return out.Bytes(), nil
}
