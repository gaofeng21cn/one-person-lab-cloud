package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

type oidcTenantProbe struct {
	api.TenantProductServiceClient
	unconfigured          bool
	renewedSessionExpires string
	lastAuthorize         *api.AuthorizeOIDCRequestRpcRequest
	lastExchange          *api.ExchangeOIDCCodeRpcRequest
}

func (p *oidcTenantProbe) GetOIDCMetadata(_ context.Context, _ *api.GetOIDCMetadataRpcRequest, _ ...grpc.CallOption) (*api.OIDCMetadataResponse, error) {
	if p.unconfigured {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	return &api.OIDCMetadataResponse{
		Issuer:                            "https://cloud.example.test",
		AuthorizationEndpoint:             "https://cloud.example.test/oauth2/authorize",
		TokenEndpoint:                     "https://cloud.example.test/oauth2/token",
		UserinfoEndpoint:                  "https://cloud.example.test/oauth2/userinfo",
		JwksUri:                           "https://cloud.example.test/.well-known/jwks.json",
		ResponseTypesSupported:            []string{"code"},
		SubjectTypesSupported:             []string{"public"},
		IdTokenSigningAlgValuesSupported:  []string{"RS256"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		ScopesSupported:                   []string{"openid", "profile", "email", "offline_access"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_basic", "client_secret_post"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		ClaimsSupported:                   []string{"iss", "sub", "aud", "email"},
	}, nil
}

func (p *oidcTenantProbe) GetOIDCJWKS(_ context.Context, _ *api.GetOIDCJWKSRpcRequest, _ ...grpc.CallOption) (*api.OIDCJWKSResponse, error) {
	if p.unconfigured {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	return &api.OIDCJWKSResponse{
		Keys: []*api.OIDCJWK{
			{Kty: "RSA", Alg: "RS256", Use: "sig", Kid: "k1", N: "modulus", E: "AQAB"},
		},
	}, nil
}

func (p *oidcTenantProbe) AuthorizeOIDCRequest(_ context.Context, req *api.AuthorizeOIDCRequestRpcRequest, opts ...grpc.CallOption) (*api.AuthorizeOIDCResponse, error) {
	if p.unconfigured {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	p.lastAuthorize = req
	if req.GetClientId() != "mailx-web" || req.GetRedirectUri() != "https://mail.example.test/api/v1/auth/oidc/callback" {
		return &api.AuthorizeOIDCResponse{
			ClientValid:      false,
			ErrorCode:        "invalid_request",
			ErrorDescription: "invalid client_id or redirect_uri",
		}, nil
	}
	if req.GetSessionId() == "" {
		return &api.AuthorizeOIDCResponse{ClientValid: true, RequiresLogin: true}, nil
	}
	if p.renewedSessionExpires != "" {
		for _, opt := range opts {
			if hdr, ok := opt.(grpc.HeaderCallOption); ok && hdr.HeaderAddr != nil {
				*hdr.HeaderAddr = metadata.Pairs(owneridentity.SessionExpiresHeader, p.renewedSessionExpires)
			}
		}
	}
	if req.GetSessionId() == "denied-session" {
		return &api.AuthorizeOIDCResponse{
			ClientValid:      true,
			Allowed:          false,
			ErrorCode:        "access_denied",
			ErrorDescription: "account is not entitled to use this service",
		}, nil
	}
	return &api.AuthorizeOIDCResponse{
		ClientValid: true,
		Allowed:     true,
		Code:        "issued-auth-code-123",
	}, nil
}

func (p *oidcTenantProbe) ExchangeOIDCCode(_ context.Context, req *api.ExchangeOIDCCodeRpcRequest, _ ...grpc.CallOption) (*api.ExchangeOIDCCodeResponse, error) {
	if p.unconfigured {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	p.lastExchange = req
	if req.GetClientId() != "mailx-web" || req.GetClientSecret() != "secret-123" {
		return nil, status.Error(codes.Unauthenticated, "invalid_client")
	}
	if req.GetGrantType() == "refresh_token" {
		if req.GetRefreshToken() != "refresh-token-1" {
			return nil, status.Error(codes.PermissionDenied, "invalid_grant")
		}
		return &api.ExchangeOIDCCodeResponse{
			AccessToken:  "opaque-access-token-2",
			TokenType:    "Bearer",
			ExpiresIn:    3600,
			Scope:        req.GetScope(),
			RefreshToken: "refresh-token-2",
		}, nil
	}
	if req.GetCode() != "issued-auth-code-123" {
		return nil, status.Error(codes.PermissionDenied, "invalid_grant")
	}
	return &api.ExchangeOIDCCodeResponse{
		AccessToken:  "opaque-access-token-1",
		TokenType:    "Bearer",
		ExpiresIn:    3600,
		IdToken:      "header.payload.signature",
		Scope:        "openid profile email offline_access",
		RefreshToken: "refresh-token-1",
	}, nil
}

func (p *oidcTenantProbe) GetOIDCUserInfo(_ context.Context, req *api.GetOIDCUserInfoRpcRequest, _ ...grpc.CallOption) (*api.OIDCUserInfoResponse, error) {
	if req.GetAccessToken() != "opaque-access-token-1" && req.GetAccessToken() != "opaque-access-token-2" {
		return nil, status.Error(codes.Unauthenticated, "invalid_token")
	}
	st, _ := structpb.NewStruct(map[string]any{"max_accounts": 5})
	return &api.OIDCUserInfoResponse{
		Sub:               "1001",
		Email:             "alice@example.test",
		EmailVerified:     true,
		Name:              "Alice",
		PreferredUsername: "alice",
		OplRole:           "user",
		OplLimits:         st,
	}, nil
}

type oidcOwnerReader struct {
	OwnerReader
	tenant api.TenantProductServiceClient
}

func (r oidcOwnerReader) TenantClient() api.TenantProductServiceClient {
	return r.tenant
}

func TestConsoleBFFOIDCRoutesSecurityAndFlows(t *testing.T) {
	probe := &oidcTenantProbe{}
	srv := NewServer(oidcOwnerReader{tenant: probe}, nil)
	handler := srv.Handler()

	// 1. Discovery & JWKS
	discRec := httptest.NewRecorder()
	handler.ServeHTTP(discRec, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
	if discRec.Code != http.StatusOK {
		t.Fatalf("discovery expected 200, got %d: %s", discRec.Code, discRec.Body.String())
	}
	var disc map[string]any
	_ = json.Unmarshal(discRec.Body.Bytes(), &disc)
	if disc["issuer"] != "https://cloud.example.test" {
		t.Fatalf("unexpected discovery payload: %+v", disc)
	}
	rfc8414Rec := httptest.NewRecorder()
	rfc8414Req := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)
	handler.ServeHTTP(rfc8414Rec, rfc8414Req)
	if rfc8414Rec.Code != http.StatusOK ||
		rfc8414Rec.Header().Get("Access-Control-Allow-Origin") != "*" ||
		!strings.HasPrefix(rfc8414Rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("RFC 8414 discovery response = %d %v %s", rfc8414Rec.Code, rfc8414Rec.Header(), rfc8414Rec.Body.String())
	}
	var rfc8414 map[string]any
	if err := json.Unmarshal(rfc8414Rec.Body.Bytes(), &rfc8414); err != nil {
		t.Fatalf("decode RFC 8414 discovery: %v", err)
	}
	grantTypes, _ := rfc8414["grant_types_supported"].([]any)
	if len(grantTypes) != 2 || grantTypes[1] != "refresh_token" {
		t.Fatalf("RFC 8414 grant types = %+v", rfc8414["grant_types_supported"])
	}

	jwksRec := httptest.NewRecorder()
	handler.ServeHTTP(jwksRec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
	if jwksRec.Code != http.StatusOK ||
		jwksRec.Header().Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(jwksRec.Header().Get("Cache-Control"), "max-age=300") {
		t.Fatalf("jwks expected 200 with Cache-Control, got %d (%s)", jwksRec.Code, jwksRec.Header().Get("Cache-Control"))
	}
	unknownWellKnownRec := httptest.NewRecorder()
	handler.ServeHTTP(unknownWellKnownRec, httptest.NewRequest(http.MethodGet, "/.well-known/does-not-exist", nil))
	if unknownWellKnownRec.Code != http.StatusNotFound {
		t.Fatalf("unknown well-known path expected 404, got %d: %s", unknownWellKnownRec.Code, unknownWellKnownRec.Body.String())
	}

	// 2. Open Redirect defense: invalid redirect_uri MUST return 400 and NO Location header
	badAuthorizeURL := "/oauth2/authorize?" + url.Values{
		"client_id":             {"mailx-web"},
		"redirect_uri":          {"https://attacker.invalid/cb"},
		"response_type":         {"code"},
		"scope":                 {"openid profile"},
		"state":                 {"s1"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
	}.Encode()
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, badAuthorizeURL, nil))
	if badRec.Code != http.StatusBadRequest || badRec.Header().Get("Location") != "" {
		t.Fatalf("expected 400 without redirect on invalid redirect_uri, got status=%d location=%q", badRec.Code, badRec.Header().Get("Location"))
	}

	// 3. Unauthenticated valid authorize redirects to /?return_to=...
	validQuery := url.Values{
		"client_id":             {"mailx-web"},
		"redirect_uri":          {"https://mail.example.test/api/v1/auth/oidc/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid profile email"},
		"state":                 {"state-xyz"},
		"nonce":                 {"nonce-xyz"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
	}.Encode()
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/oauth2/authorize?"+validQuery, nil))
	if unauthRec.Code != http.StatusFound || !strings.HasPrefix(unauthRec.Header().Get("Location"), "/?return_to=") {
		t.Fatalf("expected 302 to /?return_to=..., got %d (%q)", unauthRec.Code, unauthRec.Header().Get("Location"))
	}
	pureOAuthQuery := url.Values{
		"client_id":             {"mailx-web"},
		"redirect_uri":          {"https://mail.example.test/api/v1/auth/oidc/callback"},
		"response_type":         {"code"},
		"resource":              {"https://mail.example.test/mcp"},
		"access_type":           {"offline"},
		"state":                 {strings.Repeat("s", 1500)},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
	}.Encode()
	pureOAuthRec := httptest.NewRecorder()
	handler.ServeHTTP(pureOAuthRec, httptest.NewRequest(http.MethodGet, "/oauth2/authorize?"+pureOAuthQuery, nil))
	if pureOAuthRec.Code != http.StatusFound {
		t.Fatalf("pure OAuth authorize expected login redirect, got %d: %s", pureOAuthRec.Code, pureOAuthRec.Body.String())
	}
	if probe.lastAuthorize == nil ||
		probe.lastAuthorize.GetAccessType() != "offline" ||
		probe.lastAuthorize.GetScope() != "" ||
		probe.lastAuthorize.GetState() != strings.Repeat("s", 1500) ||
		!strings.Contains(pureOAuthRec.Header().Get("Location"), "resource") {
		t.Fatalf("OAuth authorization request was not forwarded intact: %+v", probe.lastAuthorize)
	}

	// 4. Denied session redirects to redirect_uri with error=access_denied
	deniedReq := httptest.NewRequest(http.MethodGet, "/oauth2/authorize?"+validQuery, nil)
	deniedReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "denied-session"})
	deniedRec := httptest.NewRecorder()
	handler.ServeHTTP(deniedRec, deniedReq)
	if deniedRec.Code != http.StatusFound || !strings.Contains(deniedRec.Header().Get("Location"), "error=access_denied") {
		t.Fatalf("expected 302 with error=access_denied, got %d (%q)", deniedRec.Code, deniedRec.Header().Get("Location"))
	}

	// 5. Authorized session redirects with code & state
	okReq := httptest.NewRequest(http.MethodGet, "/oauth2/authorize?"+validQuery, nil)
	okReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "active-session"})
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusFound || !strings.Contains(okRec.Header().Get("Location"), "code=issued-auth-code-123") {
		t.Fatalf("expected 302 with authorization code, got %d (%q)", okRec.Code, okRec.Header().Get("Location"))
	}

	// 6. Token endpoint rejects cookies, accepts Basic auth
	tokenForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {"issued-auth-code-123"},
		"redirect_uri":  {"https://mail.example.test/api/v1/auth/oidc/callback"},
		"code_verifier": {"dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-extra"},
	}.Encode()
	cookieTokReq := httptest.NewRequest(http.MethodPost, "/oauth2/token", strings.NewReader(tokenForm))
	cookieTokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cookieTokReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "active-session"})
	cookieTokRec := httptest.NewRecorder()
	handler.ServeHTTP(cookieTokRec, cookieTokReq)
	if cookieTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when session cookie sent to /oauth2/token, got %d", cookieTokRec.Code)
	}

	tokReq := httptest.NewRequest(http.MethodPost, "/oauth2/token", strings.NewReader(tokenForm))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("mailx-web:secret-123")))
	tokRec := httptest.NewRecorder()
	handler.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK || tokRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200 with Cache-Control: no-store from /oauth2/token, got %d: %s", tokRec.Code, tokRec.Body.String())
	}
	var tokenPayload map[string]any
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokenPayload); err != nil {
		t.Fatalf("decode authorization-code token response: %v", err)
	}
	if tokenPayload["refresh_token"] != "refresh-token-1" || tokenPayload["id_token"] != "header.payload.signature" {
		t.Fatalf("authorization-code token response = %+v", tokenPayload)
	}
	if probe.lastExchange == nil || probe.lastExchange.GetRefreshToken() != "" || probe.lastExchange.GetScope() != "" {
		t.Fatalf("authorization-code form fields were not forwarded exactly: %+v", probe.lastExchange)
	}

	refreshForm := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {"refresh-token-1"},
		"scope":         {"profile email"},
	}.Encode()
	refreshReq := httptest.NewRequest(http.MethodPost, "/oauth2/token", strings.NewReader(refreshForm))
	refreshReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refreshReq.Header.Set("Authorization", "basic "+base64.StdEncoding.EncodeToString([]byte("mailx-web:secret-123")))
	refreshRec := httptest.NewRecorder()
	handler.ServeHTTP(refreshRec, refreshReq)
	if refreshRec.Code != http.StatusOK {
		t.Fatalf("refresh token exchange expected 200, got %d: %s", refreshRec.Code, refreshRec.Body.String())
	}
	var refreshPayload map[string]any
	if err := json.Unmarshal(refreshRec.Body.Bytes(), &refreshPayload); err != nil {
		t.Fatalf("decode refresh token response: %v", err)
	}
	if _, present := refreshPayload["id_token"]; present {
		t.Fatalf("empty id_token must be omitted: %+v", refreshPayload)
	}
	if _, present := refreshPayload["refresh_token"]; !present {
		t.Fatalf("refresh response missing refresh_token: %+v", refreshPayload)
	}
	if probe.lastExchange == nil ||
		probe.lastExchange.GetGrantType() != "refresh_token" ||
		probe.lastExchange.GetRefreshToken() != "refresh-token-1" ||
		probe.lastExchange.GetScope() != "profile email" {
		t.Fatalf("refresh token form fields were not forwarded exactly: %+v", probe.lastExchange)
	}

	// 7. UserInfo rejects query token and cookies, accepts Bearer token
	badUinfoRec := httptest.NewRecorder()
	handler.ServeHTTP(badUinfoRec, httptest.NewRequest(http.MethodGet, "/oauth2/userinfo?access_token=opaque-access-token-1", nil))
	if badUinfoRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when access_token in query, got %d", badUinfoRec.Code)
	}

	uinfoReq := httptest.NewRequest(http.MethodGet, "/oauth2/userinfo", nil)
	uinfoReq.Header.Set("Authorization", "Bearer opaque-access-token-1")
	uinfoRec := httptest.NewRecorder()
	handler.ServeHTTP(uinfoRec, uinfoReq)
	if uinfoRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /oauth2/userinfo, got %d: %s", uinfoRec.Code, uinfoRec.Body.String())
	}

	// 8. Fail-closed 503 oidc_unconfigured
	probe.unconfigured = true
	unconfRec := httptest.NewRecorder()
	handler.ServeHTTP(unconfRec, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
	if unconfRec.Code != http.StatusServiceUnavailable || !strings.Contains(unconfRec.Body.String(), "oidc_unconfigured") {
		t.Fatalf("expected 503 oidc_unconfigured, got %d: %s", unconfRec.Code, unconfRec.Body.String())
	}
}

func TestParseBasicClientCredentialsPreservesPlusAndCaseInsensitiveScheme(t *testing.T) {
	secretWithPlus := "sec+ret/123=="
	hdr := "basic " + base64.StdEncoding.EncodeToString([]byte("mailx-web:"+secretWithPlus))
	id, secret, ok := parseBasicClientCredentials(hdr)
	if !ok || id != "mailx-web" || secret != secretWithPlus {
		t.Fatalf("got ok=%v id=%q secret=%q, want secret=%q", ok, id, secret, secretWithPlus)
	}
}

func TestOIDCAuthorizeRefreshesSlidingSessionCookieOnRedirect(t *testing.T) {
	probe := &oidcTenantProbe{
		renewedSessionExpires: time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339),
	}
	srv := NewServer(oidcOwnerReader{tenant: probe}, nil)
	handler := srv.Handler()

	q := url.Values{
		"client_id":             {"mailx-web"},
		"redirect_uri":          {"https://mail.example.test/api/v1/auth/oidc/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid profile email"},
		"state":                 {"state-slide"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
	}.Encode()
	req := httptest.NewRequest(http.MethodGet, "/oauth2/authorize?"+q, nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "sliding-session-token"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d: %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	var found *http.Cookie
	for _, c := range cookies {
		if c.Name == SessionCookieName {
			found = c
			break
		}
	}
	if found == nil {
		t.Fatalf("expected refreshed %s cookie on 302 redirect, got cookies=%v", SessionCookieName, cookies)
	}
	if found.Value != "sliding-session-token" || !found.HttpOnly || !found.Secure || found.SameSite != http.SameSiteLaxMode || found.MaxAge < 29*24*3600 {
		t.Fatalf("unexpected refreshed cookie attributes: %+v", found)
	}
}
