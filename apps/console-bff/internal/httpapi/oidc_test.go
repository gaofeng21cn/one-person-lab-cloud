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

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	api "opl-cloud/packages/contracts/go/api"
)

type oidcTenantProbe struct {
	api.TenantProductServiceClient
	unconfigured bool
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
		ScopesSupported:                   []string{"openid", "profile", "email"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_basic", "client_secret_post"},
		GrantTypesSupported:               []string{"authorization_code"},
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

func (p *oidcTenantProbe) AuthorizeOIDCRequest(_ context.Context, req *api.AuthorizeOIDCRequestRpcRequest, _ ...grpc.CallOption) (*api.AuthorizeOIDCResponse, error) {
	if p.unconfigured {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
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
	if req.GetClientId() != "mailx-web" || req.GetClientSecret() != "secret-123" {
		return nil, status.Error(codes.Unauthenticated, "invalid_client")
	}
	if req.GetCode() != "issued-auth-code-123" {
		return nil, status.Error(codes.PermissionDenied, "invalid_grant")
	}
	return &api.ExchangeOIDCCodeResponse{
		AccessToken: "opaque-access-token-1",
		TokenType:   "Bearer",
		ExpiresIn:   3600,
		IdToken:     "header.payload.signature",
		Scope:       "openid profile email",
	}, nil
}

func (p *oidcTenantProbe) GetOIDCUserInfo(_ context.Context, req *api.GetOIDCUserInfoRpcRequest, _ ...grpc.CallOption) (*api.OIDCUserInfoResponse, error) {
	if req.GetAccessToken() != "opaque-access-token-1" {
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

	jwksRec := httptest.NewRecorder()
	handler.ServeHTTP(jwksRec, httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
	if jwksRec.Code != http.StatusOK || !strings.Contains(jwksRec.Header().Get("Cache-Control"), "max-age=300") {
		t.Fatalf("jwks expected 200 with Cache-Control, got %d (%s)", jwksRec.Code, jwksRec.Header().Get("Cache-Control"))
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
