package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

type fakePasskeyIdentity struct {
	fakeLoginIdentity
	options          *api.PasskeyOptionsResponse
	challenge        string
	list             *api.PasskeyListResponse
	cred             *api.PasskeyCredential
	passkeyErr       error
	loginChallenge   string
	loginBody        *api.FinishPasskeyLoginRequest
	registerChallenge string
	registerBody     *api.FinishPasskeyRegistrationRequest
	deletedID        string
}

func (f *fakePasskeyIdentity) BeginPasskeyLogin(context.Context) (*api.PasskeyOptionsResponse, string, error) {
	return f.options, f.challenge, f.passkeyErr
}

func (f *fakePasskeyIdentity) FinishPasskeyLogin(_ context.Context, challenge string, body *api.FinishPasskeyLoginRequest) (*api.Session, string, error) {
	f.loginChallenge = challenge
	f.loginBody = body
	if f.passkeyErr != nil {
		return nil, "", f.passkeyErr
	}
	return f.session, f.cookie, nil
}

func (f *fakePasskeyIdentity) ListPasskeys(context.Context) (*api.PasskeyListResponse, error) {
	return f.list, f.passkeyErr
}

func (f *fakePasskeyIdentity) BeginPasskeyRegistration(context.Context, *api.BeginPasskeyRegistrationRequest) (*api.PasskeyOptionsResponse, string, error) {
	return f.options, f.challenge, f.passkeyErr
}

func (f *fakePasskeyIdentity) FinishPasskeyRegistration(_ context.Context, challenge string, body *api.FinishPasskeyRegistrationRequest) (*api.PasskeyCredential, error) {
	f.registerChallenge = challenge
	f.registerBody = body
	if f.passkeyErr != nil {
		return nil, f.passkeyErr
	}
	return f.cred, nil
}

func (f *fakePasskeyIdentity) DeletePasskey(_ context.Context, passkeyID string) error {
	f.deletedID = passkeyID
	return f.passkeyErr
}

func persistentSession() *api.Session {
	return &api.Session{
		ActorId:     "actor-101",
		DisplayName: "user@example.test",
		Permissions: []api.AuthorizationActionEnum{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWALLET},
		CsrfToken:   "csrf-101",
		ExpiresAt:   timestamppb.New(time.Now().Add(30 * 24 * time.Hour)),
	}
}

func TestPasskeyLoginFlowAnd404UnknownCredential(t *testing.T) {
	id := &fakePasskeyIdentity{
		fakeLoginIdentity: fakeLoginIdentity{session: persistentSession(), cookie: "session-passkey-1"},
		options:           &api.PasskeyOptionsResponse{OptionsJson: `{"challenge":"abc","rpId":"cloud.medopl.com","allowCredentials":[]}`, RpId: "cloud.medopl.com"},
		challenge:         "pk-login-chal-1",
	}
	handler := NewServer(nil, id).Handler()

	// Cross-origin options request is refused.
	cross := httptest.NewRequest(http.MethodPost, "/api/v2/auth/passkeys/login/options", nil)
	cross.Header.Set("Origin", "https://evil.example")
	crossRes := httptest.NewRecorder()
	handler.ServeHTTP(crossRes, cross)
	if crossRes.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", crossRes.Code)
	}

	// Same-origin options sets HttpOnly challenge cookie and returns publicKey JSON.
	optsReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/passkeys/login/options", nil)
	optsReq.Header.Set("Origin", "http://"+optsReq.Host)
	optsRes := httptest.NewRecorder()
	handler.ServeHTTP(optsRes, optsReq)
	if optsRes.Code != http.StatusOK {
		t.Fatalf("options status = %d, body = %s", optsRes.Code, optsRes.Body.String())
	}
	chalCookie := sessionCookie(optsRes, passkeyLoginChallengeCookie)
	if chalCookie == nil || chalCookie.Value != "pk-login-chal-1" || !chalCookie.HttpOnly || !chalCookie.Secure || chalCookie.Path != "/api/v2/auth/passkeys/login" {
		t.Fatalf("unexpected challenge cookie: %+v", chalCookie)
	}
	var optsBody struct {
		RPID      string          `json:"rpId"`
		PublicKey json.RawMessage `json:"publicKey"`
	}
	if err := json.Unmarshal(optsRes.Body.Bytes(), &optsBody); err != nil {
		t.Fatalf("decode options: %v", err)
	}
	if optsBody.RPID != "cloud.medopl.com" || !strings.Contains(string(optsBody.PublicKey), `"challenge":"abc"`) {
		t.Fatalf("unexpected options body: %+v", optsBody)
	}

	// Verify succeeds, sets 30-day session cookie, and expires challenge cookie.
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/passkeys/login/verify", strings.NewReader(`{"credential":{"id":"cred-1","rawId":"cred-1","type":"public-key"},"rememberMe":true}`))
	verifyReq.Header.Set("Origin", "http://"+verifyReq.Host)
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.AddCookie(chalCookie)
	verifyRes := httptest.NewRecorder()
	handler.ServeHTTP(verifyRes, verifyReq)
	if verifyRes.Code != http.StatusOK {
		t.Fatalf("verify status = %d, body = %s", verifyRes.Code, verifyRes.Body.String())
	}
	if id.loginChallenge != "pk-login-chal-1" || id.loginBody == nil || !id.loginBody.GetRememberMe() {
		t.Fatalf("unexpected verify call args: chal=%q body=%+v", id.loginChallenge, id.loginBody)
	}
	sessCookie := sessionCookie(verifyRes, SessionCookieName)
	if sessCookie == nil || sessCookie.Value != "session-passkey-1" || sessCookie.MaxAge < 29*24*3600 {
		t.Fatalf("expected ~30d persistent session cookie, got %+v", sessCookie)
	}
	cleared := sessionCookie(verifyRes, passkeyLoginChallengeCookie)
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("expected challenge cookie cleared, got %+v", cleared)
	}

	// Unknown credential returns HTTP 404 for WebAuthn Signal API cleanup.
	id.passkeyErr = status.Error(codes.NotFound, "passkey credential not found")
	unknownReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/passkeys/login/verify", strings.NewReader(`{"credentialJson":"{\"id\":\"missing\"}"}`))
	unknownReq.Header.Set("Origin", "http://"+unknownReq.Host)
	unknownReq.Header.Set("Content-Type", "application/json")
	unknownReq.AddCookie(chalCookie)
	unknownRes := httptest.NewRecorder()
	handler.ServeHTTP(unknownRes, unknownReq)
	if unknownRes.Code != http.StatusNotFound {
		t.Fatalf("unknown credential status = %d, want 404; body = %s", unknownRes.Code, unknownRes.Body.String())
	}
}

func TestPasskeyManagementAndSlidingSessionRefresh(t *testing.T) {
	sess := persistentSession()
	id := &fakePasskeyIdentity{
		fakeLoginIdentity: fakeLoginIdentity{session: sess, cookie: "session-pk"},
		options:           &api.PasskeyOptionsResponse{OptionsJson: `{"challenge":"reg","rp":{"id":"cloud.medopl.com"}}`, RpId: "cloud.medopl.com"},
		challenge:         "pk-reg-chal-1",
		list: &api.PasskeyListResponse{
			Enabled:    true,
			RpId:       "cloud.medopl.com",
			UserHandle: "b3BsLWFjdG9yOmFjdG9yLTEwMQ",
			Items: []*api.PasskeyCredential{{
				Id:           "pk-1",
				CredentialId: "cred-1",
				Label:        "MacBook Touch ID",
				DeviceType:   "multiDevice",
				BackedUp:     true,
				Transports:   []string{"internal", "hybrid"},
				CreatedAt:    timestamppb.Now(),
			}},
		},
		cred: &api.PasskeyCredential{
			Id:           "pk-2",
			CredentialId: "cred-2",
			Label:        "Workstation",
			DeviceType:   "singleDevice",
			CreatedAt:    timestamppb.Now(),
		},
	}
	handler := NewServer(nil, id).Handler()

	// GET /api/v2/auth/session refreshes opl_console_session MaxAge to track sliding expiry.
	sessReq := httptest.NewRequest(http.MethodGet, "/api/v2/auth/session", nil)
	sessReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-pk"})
	sessRes := httptest.NewRecorder()
	handler.ServeHTTP(sessRes, sessReq)
	if sessRes.Code != http.StatusOK {
		t.Fatalf("session status = %d, body = %s", sessRes.Code, sessRes.Body.String())
	}
	refreshed := sessionCookie(sessRes, SessionCookieName)
	if refreshed == nil || refreshed.Value != "session-pk" || refreshed.MaxAge < 29*24*3600 {
		t.Fatalf("expected refreshed persistent session cookie, got %+v", refreshed)
	}

	// Register options requires CSRF token.
	noCSRF := httptest.NewRequest(http.MethodPost, "/api/v2/auth/passkeys/register/options", strings.NewReader(`{"label":"Laptop"}`))
	noCSRF.Header.Set("Origin", "http://"+noCSRF.Host)
	noCSRF.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-pk"})
	noCSRFRes := httptest.NewRecorder()
	handler.ServeHTTP(noCSRFRes, noCSRF)
	if noCSRFRes.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", noCSRFRes.Code)
	}

	// Authenticated list & registration flow.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v2/auth/passkeys", nil)
	listReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-pk"})
	listRes := httptest.NewRecorder()
	handler.ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), "MacBook Touch ID") {
		t.Fatalf("list status = %d, body = %s", listRes.Code, listRes.Body.String())
	}

	regOpts := httptest.NewRequest(http.MethodPost, "/api/v2/auth/passkeys/register/options", strings.NewReader(`{"label":"Workstation"}`))
	regOpts.Header.Set("Origin", "http://"+regOpts.Host)
	regOpts.Header.Set("X-CSRF-Token", sess.CsrfToken)
	regOpts.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-pk"})
	regOptsRes := httptest.NewRecorder()
	handler.ServeHTTP(regOptsRes, regOpts)
	if regOptsRes.Code != http.StatusOK {
		t.Fatalf("register options status = %d, body = %s", regOptsRes.Code, regOptsRes.Body.String())
	}
	regChal := sessionCookie(regOptsRes, passkeyRegisterChallengeCookie)
	if regChal == nil || regChal.Value != "pk-reg-chal-1" {
		t.Fatalf("unexpected reg challenge cookie: %+v", regChal)
	}

	regVerify := httptest.NewRequest(http.MethodPost, "/api/v2/auth/passkeys/register/verify", strings.NewReader(`{"credential":{"id":"cred-2"},"label":"Workstation"}`))
	regVerify.Header.Set("Origin", "http://"+regVerify.Host)
	regVerify.Header.Set("Content-Type", "application/json")
	regVerify.Header.Set("X-CSRF-Token", sess.CsrfToken)
	regVerify.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-pk"})
	regVerify.AddCookie(regChal)
	regVerifyRes := httptest.NewRecorder()
	handler.ServeHTTP(regVerifyRes, regVerify)
	if regVerifyRes.Code != http.StatusOK || !strings.Contains(regVerifyRes.Body.String(), "Workstation") {
		t.Fatalf("register verify status = %d, body = %s", regVerifyRes.Code, regVerifyRes.Body.String())
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v2/auth/passkeys/pk-2", nil)
	delReq.Header.Set("Origin", "http://"+delReq.Host)
	delReq.Header.Set("X-CSRF-Token", sess.CsrfToken)
	delReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-pk"})
	delRes := httptest.NewRecorder()
	handler.ServeHTTP(delRes, delReq)
	if delRes.Code != http.StatusNoContent || id.deletedID != "pk-2" {
		t.Fatalf("delete status = %d, deletedID = %q", delRes.Code, id.deletedID)
	}
}
