package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

type wizardTestIdentity struct {
	session   *api.Session
	allowAll  bool
	denyAct   map[api.AuthorizationActionEnum]bool
}

func (i *wizardTestIdentity) Session(_ context.Context, sessionID string) (*api.Session, error) {
	if i.session == nil || sessionID == "" {
		return nil, ErrSessionRequired
	}
	return i.session, nil
}

func (i *wizardTestIdentity) Authorize(_ context.Context, req *api.AuthorizationRequest) (*api.AuthorizationDecision, error) {
	result := api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED
	if i.allowAll && !i.denyAct[req.GetAction()] {
		result = api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED
	}
	now := time.Now().UTC()
	return &api.AuthorizationDecision{
		Result:                 result,
		AudienceOwner:          req.GetAudienceOwner(),
		Action:                 req.GetAction(),
		Scope:                  req.GetScope(),
		ActorId:                req.GetActorId(),
		Resource:               req.GetResource(),
		SessionId:              req.SessionId,
		AuthorizationContextId: proto.String("authctx-wizard-1"),
		PermissionVersion:      1,
		IssuedAt:               timestamppb.New(now),
		ExpiresAt:              timestamppb.New(now.Add(5 * time.Minute)),
		Issuer:                 api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
	}, nil
}

func sampleMedicalProfileMap() map[string]any {
	return map[string]any{
		"schema_version": "opl.service_stack_profile.v1",
		"webui_template": "medical-consult",
		"isolation_tier": "tier_a_shared_process",
		"code_exec": map[string]any{
			"adapter":          "none",
			"network_egress":   "none",
			"max_exec_seconds": 30,
			"max_memory_mb":    512,
		},
		"auth": map[string]any{
			"mode":             "invite_code",
			"owner_admin_path": "/_owner_admin",
			"quotas": map[string]any{
				"max_requests_per_day":            50,
				"max_tokens_per_day":              100000,
				"max_storage_mb_per_user":         100,
				"max_concurrent_sessions_per_user": 2,
				"max_upload_mb":                   20,
				"retention_days":                  90,
			},
			"oidc": map[string]any{
				"issuer_url":        nil,
				"client_id":         nil,
				"client_secret_ref": nil,
			},
		},
		"medical_review_gate": map[string]any{
			"enabled":                            true,
			"disclaimer_required":                true,
			"phi_redaction_level":                "strict_phi",
			"review_states":                      []string{"draft", "needs_review", "accepted", "rejected", "unsafe", "unknown", "superseded"},
			"require_human_signoff_before_release": true,
		},
		"persistence": map[string]any{
			"root_path":             "/var/lib/opl-serve",
			"tenant_isolation":      "directory_and_sqlite_wal",
			"required_subdirs":      []string{"tenants", "migrations", "audit", "cache"},
			"backup_before_upgrade": true,
		},
		"branding": map[string]any{
			"title_zh":           "慢病随访助手",
			"title_en":           "Chronic Care Assistant",
			"summary_zh":         "面向患者的循证科普与复核服务",
			"summary_en":         "Patient education and clinical review",
			"disclaimer_text_zh": "本服务仅供参考，不替代临床面诊。",
			"disclaimer_text_en": "Informational only; not medical advice.",
		},
	}
}

func TestServeStackValidateAcceptsManifestAndRejectsViolations(t *testing.T) {
	id := &wizardTestIdentity{
		session:  &api.Session{ActorId: "user-admin", TenantId: proto.String("acct-1"), CsrfToken: "csrf-1"},
		allowAll: true,
	}
	srv := &Server{
		identity:      id,
		ownerAdminSSO: newOwnerAdminSSOReplayStore([]byte("test-secret-key-for-sso-tickets!")),
	}
	mux := http.NewServeMux()
	srv.registerServeStackWizardRoutes(mux)

	manifest := map[string]any{
		"schema_version":           "opl.serve_manifest.v1",
		"stack_profile_projection": sampleMedicalProfileMap(),
	}
	body, _ := json.Marshal(manifest)
	req := httptest.NewRequest(http.MethodPost, "/api/v2/workspaces/ws-1/serve-stack/validate", bytes.NewReader(body))
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "raw-cloud-session-secret"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid manifest, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK                        bool   `json:"ok"`
		Source                    string `json:"source"`
		ServiceStackProfileDigest string `json:"serviceStackProfileDigest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Source != "oma_serve_manifest" || !strings.HasPrefix(resp.ServiceStackProfileDigest, "sha256:") {
		t.Fatalf("unexpected validate response: %+v", resp)
	}

	// Reject medical-consult with public_demo and missing disclaimer.
	bad := sampleMedicalProfileMap()
	bad["auth"].(map[string]any)["mode"] = "public_demo"
	bad["branding"].(map[string]any)["disclaimer_text_zh"] = ""
	bad["branding"].(map[string]any)["disclaimer_text_en"] = ""
	badBody, _ := json.Marshal(bad)
	badReq := httptest.NewRequest(http.MethodPost, "/api/v2/workspaces/ws-1/serve-stack/validate", bytes.NewReader(badBody))
	badReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "raw-cloud-session-secret"})
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for unsafe medical profile, got %d body=%s", badRec.Code, badRec.Body.String())
	}
	if !strings.Contains(badRec.Body.String(), "branding.disclaimer_text_zh") {
		t.Fatalf("expected field-level error from shared stackprofile validator, got %s", badRec.Body.String())
	}

	// Verify public_demo under medical-consult fails closed with field-level auth.mode error.
	badDemo := sampleMedicalProfileMap()
	badDemo["auth"].(map[string]any)["mode"] = "public_demo"
	badDemoBody, _ := json.Marshal(badDemo)
	badDemoReq := httptest.NewRequest(http.MethodPost, "/api/v2/workspaces/ws-1/serve-stack/validate", bytes.NewReader(badDemoBody))
	badDemoReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "raw-cloud-session-secret"})
	badDemoRec := httptest.NewRecorder()
	mux.ServeHTTP(badDemoRec, badDemoReq)
	if badDemoRec.Code != http.StatusUnprocessableEntity || !strings.Contains(badDemoRec.Body.String(), "auth.mode") {
		t.Fatalf("expected 422 auth.mode error for public_demo, got %d body=%s", badDemoRec.Code, badDemoRec.Body.String())
	}
}

func TestServeStackOwnerAdminSSOTicketSecurity(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	ssoStore := newOwnerAdminSSOReplayStore([]byte("test-secret-key-for-sso-tickets!"))
	ssoStore.clock = func() time.Time { return now }

	// Denied non-admin gets 403.
	deniedSrv := &Server{
		identity: &wizardTestIdentity{
			session:  &api.Session{ActorId: "user-viewer", TenantId: proto.String("acct-1")},
			allowAll: true,
			denyAct:  map[api.AuthorizationActionEnum]bool{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALWORKSPACEAPPLICATIONCREDENTIALS: true},
		},
		ownerAdminSSO: ssoStore,
	}
	deniedMux := http.NewServeMux()
	deniedSrv.registerServeStackWizardRoutes(deniedMux)
	deniedReq := httptest.NewRequest(http.MethodPost, "/api/v2/workspaces/ws-1/serve-stack/owner-admin-sso", bytes.NewReader([]byte(`{}`)))
	deniedReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "secret-cloud-session"})
	deniedRec := httptest.NewRecorder()
	deniedMux.ServeHTTP(deniedRec, deniedReq)
	if deniedRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin SSO request, got %d", deniedRec.Code)
	}

	// Admin gets single-use <=60s ticket with zero CloudIdentity cookie leakage.
	adminSrv := &Server{
		identity: &wizardTestIdentity{
			session:  &api.Session{ActorId: "user-admin", TenantId: proto.String("acct-1")},
			allowAll: true,
		},
		ownerAdminSSO: ssoStore,
	}
	adminMux := http.NewServeMux()
	adminSrv.registerServeStackWizardRoutes(adminMux)
	req := httptest.NewRequest(http.MethodPost, "/api/v2/workspaces/ws-1/serve-stack/owner-admin-sso", bytes.NewReader([]byte(`{"accessUrl":"https://svc.example.test","ttlSeconds":300}`)))
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "super-secret-cloud-identity-cookie"})
	rec := httptest.NewRecorder()
	adminMux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatalf("expected zero Set-Cookie leakage, got %+v", rec.Result().Cookies())
	}
	raw := rec.Body.String()
	if strings.Contains(raw, "super-secret-cloud-identity-cookie") || strings.Contains(raw, SessionCookieName) {
		t.Fatalf("response leaked CloudIdentity session material: %s", raw)
	}
	var out struct {
		Ticket      string `json:"ticket"`
		RedirectURL string `json:"redirectUrl"`
		TTLSeconds  int    `json:"ttlSeconds"`
		SingleUse   bool   `json:"singleUse"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.TTLSeconds != 60 || !out.SingleUse || !strings.HasPrefix(out.RedirectURL, "https://svc.example.test/_owner_admin?owner_admin_ticket=") {
		t.Fatalf("unexpected SSO response: %+v", out)
	}

	// Single-use consume succeeds once, fails on replay and cross-workspace use.
	if ok, err := ssoStore.Consume(out.Ticket, "ws-2"); ok || err == nil {
		t.Fatal("cross-workspace SSO ticket consume must fail")
	}
	if ok, err := ssoStore.Consume(out.Ticket, "ws-1"); !ok || err != nil {
		t.Fatalf("first consume failed: ok=%v err=%v", ok, err)
	}
	if ok, err := ssoStore.Consume(out.Ticket, "ws-1"); ok || err == nil {
		t.Fatal("replayed SSO ticket consume must fail")
	}
}
