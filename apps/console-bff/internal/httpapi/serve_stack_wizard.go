package httpapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/stackprofile"
)

const (
	defaultOwnerAdminPath      = "/_owner_admin"
	maxOwnerAdminSSOTTLSeconds = 60
	minOwnerAdminSSOTTLSeconds = 10
	maxServeStackBodyBytes     = 256 << 10
)

var wizardOwnerAdminPathRe = regexp.MustCompile(`^/_[a-z0-9][a-z0-9_-]*(?:/[a-z0-9][a-z0-9_-]*)*$`)

// ServeStackFieldError describes a single validation issue reported to the Console wizard.
type ServeStackFieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ownerAdminSSOTicketClaims matches services/serve/internal/delivery.HMACOwnerAdminVerifier byte-for-byte.
type ownerAdminSSOTicketClaims struct {
	WorkspaceID string `json:"wid"`
	ActorID     string `json:"sub"`
	Nonce       string `json:"nonce"`
	IssuedAt    int64  `json:"iat"`
	ExpiresAt   int64  `json:"exp"`
}

type ownerAdminSSOReplayStore struct {
	mu      sync.Mutex
	secret  []byte
	pending map[string]int64 // nonce -> unix expiry
	clock   func() time.Time
}

func newOwnerAdminSSOReplayStore(secret []byte) *ownerAdminSSOReplayStore {
	key := append([]byte(nil), secret...)
	if len(key) == 0 {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
	}
	return &ownerAdminSSOReplayStore{
		secret:  key,
		pending: map[string]int64{},
		clock:   func() time.Time { return time.Now().UTC() },
	}
}

func (st *ownerAdminSSOReplayStore) sign(workspaceID, actorID string, ttlSeconds int) (string, time.Time, error) {
	if ttlSeconds <= 0 || ttlSeconds > maxOwnerAdminSSOTTLSeconds {
		ttlSeconds = maxOwnerAdminSSOTTLSeconds
	}
	if ttlSeconds < minOwnerAdminSSOTTLSeconds {
		ttlSeconds = minOwnerAdminSSOTTLSeconds
	}
	var nonceBytes [16]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return "", time.Time{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes[:])
	iat := st.clock().UTC().Truncate(time.Second)
	exp := iat.Add(time.Duration(ttlSeconds) * time.Second)
	claims := ownerAdminSSOTicketClaims{
		WorkspaceID: workspaceID,
		ActorID:     actorID,
		Nonce:       nonce,
		IssuedAt:    iat.Unix(),
		ExpiresAt:   exp.Unix(),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, st.secret)
	mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	ticket := encoded + "." + sig

	st.mu.Lock()
	nowUnix := iat.Unix()
	for k, e := range st.pending {
		if e <= nowUnix {
			delete(st.pending, k)
		}
	}
	st.pending[nonce] = exp.Unix()
	st.mu.Unlock()
	return ticket, exp, nil
}

// Consume validates signature, expiry, Workspace scope, and single-use replay protection.
func (st *ownerAdminSSOReplayStore) Consume(ticket, workspaceID string) (bool, error) {
	encoded, sig, ok := strings.Cut(strings.TrimSpace(ticket), ".")
	if !ok || encoded == "" || sig == "" {
		return false, errors.New("malformed sso ticket")
	}
	mac := hmac.New(sha256.New, st.secret)
	mac.Write([]byte(encoded))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return false, errors.New("invalid sso ticket signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return false, errors.New("invalid sso ticket encoding")
	}
	var claims ownerAdminSSOTicketClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return false, errors.New("invalid sso ticket payload")
	}
	nowUnix := st.clock().UTC().Unix()
	if claims.WorkspaceID != workspaceID || claims.ActorID == "" || claims.Nonce == "" {
		return false, errors.New("sso ticket scope mismatch")
	}
	if claims.ExpiresAt <= nowUnix {
		return false, errors.New("sso ticket expired")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	exp, exists := st.pending[claims.Nonce]
	if !exists || exp <= nowUnix {
		return false, errors.New("sso ticket already used or unknown")
	}
	delete(st.pending, claims.Nonce)
	return true, nil
}

var (
	defaultSSOStoreOnce sync.Once
	defaultSSOStore     *ownerAdminSSOReplayStore
)

func (s *Server) ownerAdminSSOStore() *ownerAdminSSOReplayStore {
	if s != nil && s.ownerAdminSSO != nil {
		return s.ownerAdminSSO
	}
	defaultSSOStoreOnce.Do(func() {
		var seed []byte
		if s != nil {
			if raw := strings.TrimSpace(s.env("OPL_SERVE_OWNER_ADMIN_SSO_SECRET")); raw != "" {
				if len(raw) >= 32 {
					seed = []byte(raw)
				} else {
					sum := sha256.Sum256([]byte(raw))
					seed = sum[:]
				}
			}
		}
		defaultSSOStore = newOwnerAdminSSOReplayStore(seed)
	})
	return defaultSSOStore
}

func extractProfileBytes(raw []byte) (profileBytes []byte, sourceKind string, err error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, "", fmt.Errorf("invalid JSON payload: %w", err)
	}
	if proj, ok := top["stack_profile_projection"]; ok && len(bytes.TrimSpace(proj)) > 0 {
		var schema string
		if rawSchema, hasSchema := top["schema_version"]; hasSchema {
			_ = json.Unmarshal(rawSchema, &schema)
		}
		if schema != "" && schema != stackprofile.ServeManifestSchemaV1 {
			return nil, "", fmt.Errorf("unsupported serve_manifest schema_version %q", schema)
		}
		return proj, "oma_serve_manifest", nil
	}
	if prof, ok := top["profile"]; ok && len(bytes.TrimSpace(prof)) > 0 {
		return prof, "raw_profile", nil
	}
	return raw, "raw_profile", nil
}

func inferStackProfileErrors(err error) []ServeStackFieldError {
	msg := err.Error()
	// Match specific cross-field rules before generic struct prefixes.
	if strings.Contains(msg, "public_demo") {
		return []ServeStackFieldError{{Field: "auth.mode", Message: msg}}
	}
	if strings.Contains(msg, "disclaimer_text") {
		return []ServeStackFieldError{{Field: "branding.disclaimer_text_zh", Message: msg}}
	}
	if strings.Contains(msg, "external_oidc") {
		return []ServeStackFieldError{{Field: "auth.oidc", Message: msg}}
	}
	for _, field := range []string{
		"schema_version",
		"webui_template",
		"isolation_tier",
		"code_exec.adapter",
		"code_exec.network_egress",
		"code_exec.max_exec_seconds",
		"code_exec.max_memory_mb",
		"auth.mode",
		"auth.owner_admin_path",
		"auth.quotas",
		"auth.oidc.client_secret_ref",
		"auth.oidc",
		"medical_review_gate.phi_redaction_level",
		"medical_review_gate.review_states",
		"medical_review_gate",
		"persistence.root_path",
		"persistence.tenant_isolation",
		"persistence.required_subdirs",
		"branding.title_zh",
		"branding.disclaimer_text_zh",
		"source_manifest_ref.foundry_eval_passed",
		"source_manifest_ref",
	} {
		if strings.Contains(msg, field) {
			return []ServeStackFieldError{{Field: field, Message: msg}}
		}
	}
	return []ServeStackFieldError{{Field: "$", Message: msg}}
}

func (s *Server) registerServeStackWizardRoutes(mux routeRegistrar) {
	mux.HandleFunc("POST /api/v2/workspaces/{workspaceId}/serve-stack/validate", s.handleServeStackValidate)
	mux.HandleFunc("POST /api/v2/workspaces/{workspaceId}/serve-stack/owner-admin-sso", s.handleServeStackOwnerAdminSSO)
}

func (s *Server) handleServeStackValidate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	workspaceID := strings.TrimSpace(r.PathValue("workspaceId"))
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id_required", "workspaceId is required")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		s.writeIdentityError(w, err)
		return
	}
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Workspace,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)},
		clients.CallContext(ctx).GetRequestId()); err != nil {
		s.writeIdentityError(w, err)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxServeStackBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "unable to read request body")
		return
	}
	profileRaw, sourceKind, extractErr := extractProfileBytes(raw)
	if extractErr != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":     false,
			"errors": []ServeStackFieldError{{Field: "stack_profile_projection", Message: extractErr.Error()}},
		})
		return
	}
	profile, err := stackprofile.ParseServiceStackProfile(profileRaw)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":     false,
			"errors": inferStackProfileErrors(err),
		})
		return
	}
	_, digest, err := stackprofile.CanonicalServiceStackProfileJSON(profile)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"ok":     false,
			"errors": inferStackProfileErrors(err),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                        true,
		"source":                    sourceKind,
		"profile":                   profile,
		"serviceStackProfileDigest": digest,
	})
}

type ownerAdminSSORequest struct {
	TargetPath string `json:"targetPath,omitempty"`
	AccessURL  string `json:"accessUrl,omitempty"`
	TTLSeconds int    `json:"ttlSeconds,omitempty"`
}

func (s *Server) handleServeStackOwnerAdminSSO(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	workspaceID := strings.TrimSpace(r.PathValue("workspaceId"))
	if workspaceID == "" {
		writeError(w, http.StatusBadRequest, "workspace_id_required", "workspaceId is required")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		s.writeIdentityError(w, err)
		return
	}
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	// Gate owner-admin SSO strictly behind Workspace admin authorization.
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Workspace,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALWORKSPACEAPPLICATIONCREDENTIALS,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)},
		clients.CallContext(ctx).GetRequestId()); err != nil {
		s.writeIdentityError(w, err)
		return
	}
	var req ownerAdminSSORequest
	if r.Body != nil {
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
		if readErr != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid SSO request body")
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid SSO JSON")
				return
			}
		}
	}
	targetPath := strings.TrimSpace(req.TargetPath)
	if targetPath == "" {
		targetPath = defaultOwnerAdminPath
	}
	if !wizardOwnerAdminPathRe.MatchString(targetPath) || strings.Contains(targetPath, "..") || path.Clean(targetPath) != targetPath {
		writeError(w, http.StatusBadRequest, "invalid_target_path", "targetPath must start with /_ and contain no traversal")
		return
	}
	ttl := req.TTLSeconds
	if ttl == 0 || ttl > maxOwnerAdminSSOTTLSeconds {
		ttl = maxOwnerAdminSSOTTLSeconds
	}
	if ttl < minOwnerAdminSSOTTLSeconds {
		ttl = minOwnerAdminSSOTTLSeconds
	}
	ticket, expiresAt, err := s.ownerAdminSSOStore().sign(workspaceID, caller.Session.GetActorId(), ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "sso_ticket_failed", "unable to issue SSO ticket")
		return
	}
	// Query param name matches services/serve/internal/delivery/access.go ownerAdminTicketParam.
	redirectURL := fmt.Sprintf("%s?owner_admin_ticket=%s", targetPath, url.QueryEscape(ticket))
	if accessURL := strings.TrimSpace(req.AccessURL); accessURL != "" {
		parsed, err := url.Parse(accessURL)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
			writeError(w, http.StatusBadRequest, "invalid_access_url", "accessUrl must be an absolute http(s) origin")
			return
		}
		base := strings.TrimRight(parsed.Scheme+"://"+parsed.Host, "/")
		redirectURL = fmt.Sprintf("%s%s?owner_admin_ticket=%s", base, targetPath, url.QueryEscape(ticket))
	}
	// Never emit platform CloudIdentity session cookies or actor headers onto the ticket response.
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"ticket":      ticket,
		"targetPath":  targetPath,
		"redirectUrl": redirectURL,
		"expiresAt":   expiresAt.Format(time.RFC3339),
		"ttlSeconds":  ttl,
		"singleUse":   true,
	})
}
