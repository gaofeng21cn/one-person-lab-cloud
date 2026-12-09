package identity

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

func testOIDCServiceSetup(t *testing.T) (*Service, *MemoryOIDCBackend, *rsa.PrivateKey) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))

	extraPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	extraPubDER, err := x509.MarshalPKIXPublicKey(&extraPriv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	extraPubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: extraPubDER}))
	extraJSON, _ := json.Marshal([]map[string]string{
		{"kid": "rotated-prev-kid", "public_key": extraPubPEM},
	})

	clientsJSON := `[
		{
			"client_id": "mailx-web",
			"client_secret": "super-secret-mailx-client",
			"redirect_uris": ["https://mail.example.test/api/v1/auth/oidc/callback"],
			"scopes": ["openid", "profile", "email"],
			"service_id": "mailx_web",
			"public": false
		},
		{
			"client_id": "mcp-oauth",
			"client_secret": "mcp-oauth-secret",
			"redirect_uris": ["https://mcp.example.test/oauth/callback"],
			"scopes": ["openid", "profile", "email", "offline_access"],
			"service_id": "mailx_web",
			"public": false
		}
	]`
	clients, err := ParseOIDCClientsJSON(clientsJSON)
	if err != nil {
		t.Fatalf("ParseOIDCClientsJSON failed: %v", err)
	}

	backend := NewMemoryOIDCBackend(map[string]ServiceCatalogEntry{
		"mailx_web": {
			DefaultOrigin: "https://mail.example.test",
			Audience:      "mailx-web",
			AdmissionMode: AdmissionAllowlistOnly,
			DefaultLimits: map[string]any{"max_accounts": 5},
		},
	})
	provider, err := NewOIDCProvider(
		privPEM,
		"oidc-key-2026",
		"https://cloud.example.test",
		string(extraJSON),
		clients,
		backend,
	)
	if err != nil {
		t.Fatalf("NewOIDCProvider failed: %v", err)
	}
	svc := &Service{signing: []byte("0123456789abcdef0123456789abcdef")}
	svc.ConfigureOIDC(provider)
	return svc, backend, priv
}

func TestOIDCProviderDiscoveryJWKSCodePKCEAndEntitlements(t *testing.T) {
	// Verify ConfigureOIDCFromEnv fail-closed nil behavior when unconfigured.
	unconf, err := ConfigureOIDCFromEnv(func(string) string { return "" })
	if err != nil || unconf != nil {
		t.Fatalf("expected nil provider when unconfigured, got provider=%v err=%v", unconf, err)
	}

	svc, backend, priv := testOIDCServiceSetup(t)
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)

	// 1. Metadata & JWKS
	meta, err := svc.GetOIDCMetadata(ctx, &api.GetOIDCMetadataRpcRequest{})
	if err != nil {
		t.Fatalf("GetOIDCMetadata failed: %v", err)
	}
	if meta.GetIssuer() != "https://cloud.example.test" ||
		meta.GetAuthorizationEndpoint() != "https://cloud.example.test/oauth2/authorize" ||
		meta.GetTokenEndpoint() != "https://cloud.example.test/oauth2/token" ||
		meta.GetUserinfoEndpoint() != "https://cloud.example.test/oauth2/userinfo" ||
		meta.GetJwksUri() != "https://cloud.example.test/.well-known/jwks.json" ||
		!slices.Contains(meta.GetGrantTypesSupported(), "refresh_token") ||
		!slices.Contains(meta.GetScopesSupported(), "offline_access") {
		t.Fatalf("unexpected OIDC metadata: %+v", meta)
	}

	jwks, err := svc.GetOIDCJWKS(ctx, &api.GetOIDCJWKSRpcRequest{})
	if err != nil {
		t.Fatalf("GetOIDCJWKS failed: %v", err)
	}
	if len(jwks.GetKeys()) != 2 || jwks.Keys[0].GetKid() != "oidc-key-2026" || jwks.Keys[0].GetAlg() != "RS256" || jwks.Keys[1].GetKid() != "rotated-prev-kid" {
		t.Fatalf("unexpected OIDC JWKS: %+v", jwks.GetKeys())
	}
	nBytes, err := base64.RawURLEncoding.DecodeString(jwks.Keys[0].GetN())
	if err != nil || new(big.Int).SetBytes(nBytes).Cmp(priv.PublicKey.N) != 0 {
		t.Fatalf("JWKS modulus mismatch: err=%v", err)
	}

	// 2. Seed subjects: User A (1001 allowed), User C (1003 denied)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           1001,
			Email:             "alice@example.test",
			Name:              "Alice",
			PreferredUsername: "alice",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           1003,
			Email:             "charlie@example.test",
			Name:              "Charlie",
			PreferredUsername: "charlie",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(1001, "mailx_web", MemoryOIDCEntitlement{
		Enabled: true,
		Role:    "pro",
		Limits:  map[string]any{"max_accounts": 10},
	})
	backend.PutSession("cookie-user-a", 1001)
	backend.PutSession("cookie-user-c", 1003)

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-extra-entropy-12345"
	challenge := pkceS256Challenge(verifier)

	// 3. Reject mismatched redirect_uri without marking ClientValid
	badRedirectResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		ClientId:            "mailx-web",
		RedirectUri:         "https://evil.example.test/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		State:               "st-1",
		Nonce:               "nn-1",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || badRedirectResp.GetClientValid() {
		t.Fatalf("expected invalid redirect_uri rejection, got resp=%+v err=%v", badRedirectResp, err)
	}

	// 4. Unauthenticated session requires login
	noSessResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		State:               "st-1",
		Nonce:               "nn-1",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || !noSessResp.GetClientValid() || !noSessResp.GetRequiresLogin() {
		t.Fatalf("expected requires_login for missing session, got resp=%+v err=%v", noSessResp, err)
	}

	// 5. User C denied by service_entitlements
	cookieC := "cookie-user-c"
	deniedResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookieC,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		State:               "st-c",
		Nonce:               "nn-c",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || !deniedResp.GetClientValid() || deniedResp.GetAllowed() || deniedResp.GetErrorCode() != "access_denied" {
		t.Fatalf("expected access_denied for User C, got resp=%+v err=%v", deniedResp, err)
	}

	// 6. User A authorized -> exchange code with PKCE S256 -> verify RS256 id_token & UserInfo -> replay rejected
	cookieA := "cookie-user-a"
	authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookieA,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		State:               "st-a",
		Nonce:               "nonce-abc-123",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() || authResp.GetCode() == "" {
		t.Fatalf("AuthorizeOIDCRequest for User A failed: resp=%+v err=%v", authResp, err)
	}

	// Wrong client secret fails with Unauthenticated
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "wrong-secret",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated on wrong client_secret, got %v", err)
	}

	// Exchange succeeds with valid secret + PKCE verifier
	tokResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeOIDCCode failed: %v", err)
	}
	if tokResp.GetAccessToken() == "" || tokResp.GetTokenType() != "Bearer" || tokResp.GetIdToken() == "" {
		t.Fatalf("unexpected token response: %+v", tokResp)
	}

	// Single-use enforcement: second exchange with same code MUST fail!
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on code replay, got %v", err)
	}

	// Verify RS256 signature and claims on id_token
	parts := strings.Split(tokResp.GetIdToken(), ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&priv.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("RS256 id_token signature verification failed: %v", err)
	}
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadRaw, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["iss"] != "https://cloud.example.test" ||
		claims["sub"] != "1001" ||
		claims["aud"] != "mailx-web" ||
		claims["nonce"] != "nonce-abc-123" ||
		claims["email"] != "alice@example.test" ||
		claims["opl_role"] != "pro" {
		t.Fatalf("unexpected id_token claims: %+v", claims)
	}

	// UserInfo succeeds with valid Bearer token
	uinfo, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tokResp.GetAccessToken()})
	if err != nil {
		t.Fatalf("GetOIDCUserInfo failed: %v", err)
	}
	if uinfo.GetSub() != "1001" || uinfo.GetEmail() != "alice@example.test" || uinfo.GetOplRole() != "pro" || uinfo.GetOplLimits().AsMap()["max_accounts"] != float64(10) {
		t.Fatalf("unexpected UserInfo: %+v", uinfo)
	}

	// Revoking entitlement immediately invalidates UserInfo
	backend.SetEntitlement(1001, "mailx_web", MemoryOIDCEntitlement{
		Enabled:   false,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if _, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tokResp.GetAccessToken()}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after entitlement revocation, got %v", err)
	}
}

func TestResolveOIDCDisplayName(t *testing.T) {
	cases := []struct {
		name            string
		gatewayUsername string
		customerName    string
		email           string
		want            string
	}{
		{
			name:            "prefers gateway username",
			gatewayUsername: " 高峰 ",
			customerName:    "Alt Name",
			email:           "gf@fenggaolab.org",
			want:            "高峰",
		},
		{
			name:            "falls back to customer display name",
			gatewayUsername: "   ",
			customerName:    "Gao Feng",
			email:           "gf@fenggaolab.org",
			want:            "Gao Feng",
		},
		{
			name:            "falls back to email local part",
			gatewayUsername: "",
			customerName:    "",
			email:           "gf@fenggaolab.org",
			want:            "gf",
		},
		{
			name:            "keeps email without at sign",
			gatewayUsername: "",
			customerName:    "",
			email:           "localonly",
			want:            "localonly",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveOIDCDisplayName(tc.gatewayUsername, tc.customerName, tc.email); got != tc.want {
				t.Fatalf("resolveOIDCDisplayName(%q, %q, %q) = %q, want %q", tc.gatewayUsername, tc.customerName, tc.email, got, tc.want)
			}
		})
	}
}

func TestOIDCRefreshTokenRotationAndPureOAuthCompatibility(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           3003,
			Email:             "mcp@example.test",
			Name:              "MCP User",
			PreferredUsername: "mcp",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(3003, "mailx_web", MemoryOIDCEntitlement{
		Enabled: true,
		Role:    "pro",
		Limits:  map[string]any{"max_accounts": 4},
	})
	backend.PutSession("cookie-mcp", 3003)

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-refresh-test-12345"
	cookie := "cookie-mcp"
	cases := []struct {
		name       string
		scope      string
		accessType string
		state      string
		wantScope  string
	}{
		{name: "explicit offline access", scope: "profile email offline_access", wantScope: "profile email offline_access"},
		{name: "access type offline", scope: "profile email", accessType: "offline", wantScope: "profile email offline_access"},
		{name: "omitted scope", accessType: "offline", wantScope: "openid profile email offline_access"},
		{name: "long state", scope: "profile offline_access", state: strings.Repeat("s", 1500), wantScope: "profile offline_access"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
				SessionId:           &cookie,
				ClientId:            "mcp-oauth",
				RedirectUri:         "https://mcp.example.test/oauth/callback",
				ResponseType:        "code",
				Scope:               tc.scope,
				AccessType:          tc.accessType,
				State:               tc.state,
				CodeChallenge:       pkceS256Challenge(verifier),
				CodeChallengeMethod: "S256",
			})
			if err != nil || !authResp.GetAllowed() || authResp.GetCode() == "" {
				t.Fatalf("authorization failed: resp=%+v err=%v", authResp, err)
			}
			tokResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
				GrantType:    "authorization_code",
				Code:         authResp.GetCode(),
				ClientId:     "mcp-oauth",
				ClientSecret: "mcp-oauth-secret",
				RedirectUri:  "https://mcp.example.test/oauth/callback",
				CodeVerifier: verifier,
			})
			if err != nil {
				t.Fatalf("authorization code exchange failed: %v", err)
			}
			if tokResp.GetRefreshToken() == "" || tokResp.GetScope() != tc.wantScope {
				t.Fatalf("unexpected refresh token response: %+v", tokResp)
			}
			wantIDToken := slices.Contains(strings.Fields(tc.wantScope), "openid")
			if wantIDToken != (tokResp.GetIdToken() != "") {
				t.Fatalf("id_token presence does not follow openid scope: response=%+v", tokResp)
			}
		})
	}

	authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mcp-oauth",
		RedirectUri:         "https://mcp.example.test/oauth/callback",
		ResponseType:        "code",
		Scope:               "profile email offline_access",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() {
		t.Fatalf("initial authorization failed: resp=%+v err=%v", authResp, err)
	}
	first, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RedirectUri:  "https://mcp.example.test/oauth/callback",
		CodeVerifier: verifier,
	})
	if err != nil || first.GetRefreshToken() == "" || first.GetIdToken() != "" {
		t.Fatalf("initial exchange failed: resp=%+v err=%v", first, err)
	}
	rotated, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: first.GetRefreshToken(),
		Scope:        "profile",
	})
	if err != nil || rotated.GetAccessToken() == "" || rotated.GetRefreshToken() == "" || rotated.GetRefreshToken() == first.GetRefreshToken() || rotated.GetScope() != "profile" || rotated.GetIdToken() != "" {
		t.Fatalf("refresh rotation failed: resp=%+v err=%v", rotated, err)
	}
	uinfo, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: rotated.GetAccessToken()})
	if err != nil || uinfo.GetSub() != "3003" || uinfo.GetOplRole() != "pro" {
		t.Fatalf("rotated access token UserInfo failed: resp=%+v err=%v", uinfo, err)
	}
	secondRotation, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: rotated.GetRefreshToken(),
		Scope:        "profile",
	})
	if err != nil || secondRotation.GetRefreshToken() == "" || secondRotation.GetScope() != "profile" || secondRotation.GetIdToken() != "" {
		t.Fatalf("second refresh rotation failed: resp=%+v err=%v", secondRotation, err)
	}
	// Replaying an already-consumed refresh token must be denied and revoke the active family descendant.
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: first.GetRefreshToken(),
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("refresh token replay expected PermissionDenied, got %v", err)
	}
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: secondRotation.GetRefreshToken(),
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("family descendant after refresh replay expected PermissionDenied, got %v", err)
	}

	// Issue fresh offline tokens to verify scope escalation and entitlement revocation independently.
	for _, check := range []string{"scope_escalation", "entitlement_revocation"} {
		freshAuth, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
			SessionId:           &cookie,
			ClientId:            "mcp-oauth",
			RedirectUri:         "https://mcp.example.test/oauth/callback",
			ResponseType:        "code",
			Scope:               "profile offline_access",
			CodeChallenge:       pkceS256Challenge(verifier),
			CodeChallengeMethod: "S256",
		})
		if err != nil || !freshAuth.GetAllowed() {
			t.Fatalf("%s auth failed: resp=%+v err=%v", check, freshAuth, err)
		}
		freshTok, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
			GrantType:    "authorization_code",
			Code:         freshAuth.GetCode(),
			ClientId:     "mcp-oauth",
			ClientSecret: "mcp-oauth-secret",
			RedirectUri:  "https://mcp.example.test/oauth/callback",
			CodeVerifier: verifier,
		})
		if err != nil || freshTok.GetRefreshToken() == "" {
			t.Fatalf("%s initial exchange failed: resp=%+v err=%v", check, freshTok, err)
		}
		if check == "scope_escalation" {
			if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
				GrantType:    "refresh_token",
				ClientId:     "mcp-oauth",
				ClientSecret: "mcp-oauth-secret",
				RefreshToken: freshTok.GetRefreshToken(),
				Scope:        "email",
			}); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("refresh scope escalation expected InvalidArgument, got %v", err)
			}
		} else {
			backend.SetEntitlement(3003, "mailx_web", MemoryOIDCEntitlement{Enabled: false})
			if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
				GrantType:    "refresh_token",
				ClientId:     "mcp-oauth",
				ClientSecret: "mcp-oauth-secret",
				RefreshToken: freshTok.GetRefreshToken(),
			}); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("refresh after entitlement revocation expected PermissionDenied, got %v", err)
			}
			backend.SetEntitlement(3003, "mailx_web", MemoryOIDCEntitlement{
				Enabled: true,
				Role:    "pro",
			})
		}
	}

	mailxResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "offline_access",
		AccessType:          "offline",
		State:               strings.Repeat("m", 1500),
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || mailxResp.GetAllowed() {
		t.Fatalf("non-offline client must reject offline_access: resp=%+v err=%v", mailxResp, err)
	}
	mailxResp, err = svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "profile email",
		AccessType:          "offline",
		State:               strings.Repeat("m", 1500),
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !mailxResp.GetAllowed() {
		t.Fatalf("non-offline client authorization failed: resp=%+v err=%v", mailxResp, err)
	}
	mailxTokens, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         mailxResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	})
	if err != nil || mailxTokens.GetRefreshToken() != "" {
		t.Fatalf("mailx-web must not receive refresh_token: resp=%+v err=%v", mailxTokens, err)
	}
}

func TestOIDCUtf8DisplayNameInTokensAndUserInfo(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           2002,
			Email:             "gf@fenggaolab.org",
			Name:              resolveOIDCDisplayName("高峰", "", "gf@fenggaolab.org"),
			PreferredUsername: "gf@fenggaolab.org",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(2002, "mailx_web", MemoryOIDCEntitlement{
		Enabled: true,
		Role:    "user",
	})
	backend.PutSession("cookie-utf8", 2002)

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-extra-entropy-67890"
	cookie := "cookie-utf8"
	authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		State:               "st-utf8",
		Nonce:               "nn-utf8",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() || authResp.GetCode() == "" {
		t.Fatalf("AuthorizeOIDCRequest failed: resp=%+v err=%v", authResp, err)
	}
	tokResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeOIDCCode failed: %v", err)
	}
	parts := strings.Split(tokResp.GetIdToken(), ".")
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadRaw, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["name"] != "高峰" {
		t.Fatalf("id_token name = %v, want %q", claims["name"], "高峰")
	}
	uinfo, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tokResp.GetAccessToken()})
	if err != nil {
		t.Fatalf("GetOIDCUserInfo failed: %v", err)
	}
	if uinfo.GetName() != "高峰" {
		t.Fatalf("userinfo name = %q, want %q", uinfo.GetName(), "高峰")
	}
}

func TestOIDCScopeMinimizationRevokedSessionAndRefreshReplayFamilyRevocation(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	// Allow offline_access on mailx-web for family replay verification
	cfg := svc.oidcProvider.clients["mailx-web"]
	cfg.Scopes = append(cfg.Scopes, "offline_access")
	svc.oidcProvider.clients["mailx-web"] = cfg

	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           3003,
			Email:             "min@example.test",
			Name:              "Minimal Scope",
			PreferredUsername: "minuser",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(3003, "mailx_web", MemoryOIDCEntitlement{Enabled: true, Role: "user"})
	backend.PutSession("cookie-min", 3003)

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-min-scope-test"
	cookie := "cookie-min"
	authMin, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid offline_access",
		Nonce:               "nn-min",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authMin.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest(openid) failed: %+v %v", authMin, err)
	}
	tokMin, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authMin.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeOIDCCode(openid) failed: %v", err)
	}
	parts := strings.Split(tokMin.GetIdToken(), ".")
	payloadRaw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	_ = json.Unmarshal(payloadRaw, &claims)
	if _, hasEmail := claims["email"]; hasEmail {
		t.Fatalf("expected email omitted for scope=openid, got %+v", claims)
	}
	if _, hasName := claims["name"]; hasName {
		t.Fatalf("expected name omitted for scope=openid, got %+v", claims)
	}
	uinfo, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tokMin.GetAccessToken()})
	if err != nil {
		t.Fatalf("GetOIDCUserInfo(openid) failed: %v", err)
	}
	if uinfo.GetEmail() != "" || uinfo.GetName() != "" || uinfo.GetPreferredUsername() != "" {
		t.Fatalf("expected PII omitted in UserInfo for scope=openid, got %+v", uinfo)
	}

	// Rotate refresh token once -> rt1 consumed, rt2 issued
	rt1 := tokMin.GetRefreshToken()
	rotResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RefreshToken: rt1,
	})
	if err != nil {
		t.Fatalf("refresh rotation failed: %v", err)
	}
	rt2 := rotResp.GetRefreshToken()
	// Replay rt1 -> must fail AND revoke rt2 in the same family!
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RefreshToken: rt1,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on rt1 replay, got %v", err)
	}
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RefreshToken: rt2,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected rt2 revoked after family replay, got %v", err)
	}

	// Issue code, then revoke Console session before exchange -> must fail with PermissionDenied
	authRevoked, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authRevoked.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest failed: %v", err)
	}
	backend.DeleteSession(cookie)
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authRevoked.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied when session logged out before code exchange, got %v", err)
	}
}

func TestOIDCSlidingSessionAndServiceGrantExchange(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	// Register opl-link-web and netfleet-web OIDC clients plus grant catalog & Ed25519 signer.
	svc.oidcProvider.clients["opl-link-web"] = OIDCClientConfig{
		ClientID:           "opl-link-web",
		ClientSecretSHA256: hash("link-web-secret"),
		RedirectURIs:       []string{"https://remote.example.test/api/auth/oidc/callback"},
		Scopes:             []string{"openid", "profile", "email", "offline_access"},
		ServiceID:          LinkRemoteServiceID,
		Public:             false,
	}
	svc.oidcProvider.clients["netfleet-web"] = OIDCClientConfig{
		ClientID:           "netfleet-web",
		ClientSecretSHA256: hash("netfleet-web-secret"),
		RedirectURIs:       []string{"https://netfleet.example.test/api/v1/auth/oidc/callback"},
		Scopes:             []string{"openid", "profile", "email"},
		ServiceID:          "netfleet_cloud",
		Public:             false,
	}
	svc.invalidateRuntimeConfigCache()

	grantPub, grantPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewGrantSigner(
		base64.RawURLEncoding.EncodeToString(grantPriv.Seed()),
		"grant-k1",
		"https://cloud.example.test",
		"",
		120*time.Second,
	)
	if err != nil {
		t.Fatalf("NewGrantSigner failed: %v", err)
	}
	svc.ConfigureServiceGrants(map[string]ServiceCatalogEntry{
		LinkRemoteServiceID: {
			DefaultOrigin: "https://remote.example.test",
			Audience:      "opl-link-remote",
			AdmissionMode: AdmissionActiveGatewayDefault,
		},
		LinkRelayServiceID: {
			DefaultOrigin: "https://link.example.test",
			Audience:      "opl-link-relay",
			AdmissionMode: AdmissionAllowlistOnly,
		},
		"netfleet_cloud": {
			DefaultOrigin: "https://netfleet.example.test",
			Audience:      "opl-netfleet-cloud",
			AdmissionMode: AdmissionActiveGatewayDefault,
			DefaultLimits: map[string]any{"max_sites": 10},
		},
		"mailx_web": {
			DefaultOrigin: "https://mail.example.test",
			Audience:      "mailx-web",
			AdmissionMode: AdmissionAllowlistOnly,
		},
	}, signer)

	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           6,
			Email:             "gf@fenggaolab.org",
			Name:              "Gao Feng",
			PreferredUsername: "gf@fenggaolab.org",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(6, "mailx_web", MemoryOIDCEntitlement{Enabled: true, Role: "admin"})

	// 1. Fresh session (>= half window remaining) does NOT slide.
	freshCookie := "cookie-fresh"
	initialFreshExp := time.Now().Add(25 * 24 * time.Hour)
	backend.PutSessionWithWindow(freshCookie, 6, initialFreshExp, 30*24*time.Hour)
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-slide-and-grant"
	authFresh, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &freshCookie,
		ClientId:            "opl-link-web",
		RedirectUri:         "https://remote.example.test/api/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authFresh.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest fresh failed: %+v %v", authFresh, err)
	}
	if gotExp, _ := backend.SessionExpiresAt(freshCookie); !gotExp.Equal(initialFreshExp) {
		t.Fatalf("fresh session should not slide: got %v, want %v", gotExp, initialFreshExp)
	}

	// 2. Aging session (< half window remaining) DOES slide forward to ~30 days.
	agingCookie := "cookie-aging"
	agingExp := time.Now().Add(10 * 24 * time.Hour)
	backend.PutSessionWithWindow(agingCookie, 6, agingExp, 30*24*time.Hour)
	authAging, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &agingCookie,
		ClientId:            "opl-link-web",
		RedirectUri:         "https://remote.example.test/api/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authAging.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest aging failed: %+v %v", authAging, err)
	}
	if gotExp, _ := backend.SessionExpiresAt(agingCookie); time.Until(gotExp) < 29*24*time.Hour {
		t.Fatalf("expected aging session to slide to ~30d, got remaining %v", time.Until(gotExp))
	}

	// 3. Exchange opl-link-web authorization code -> use OIDC access_token on IssueServiceGrant(link_relay).
	linkTokens, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authAging.GetCode(),
		ClientId:     "opl-link-web",
		ClientSecret: "link-web-secret",
		RedirectUri:  "https://remote.example.test/api/auth/oidc/callback",
		CodeVerifier: verifier,
	})
	if err != nil || linkTokens.GetAccessToken() == "" || linkTokens.GetRefreshToken() == "" {
		t.Fatalf("ExchangeOIDCCode(opl-link-web) failed: %+v %v", linkTokens, err)
	}

	scope := "device:enroll"
	grantResp, err := svc.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: linkTokens.GetAccessToken(),
		Body: &api.ServiceGrantRequest{
			Service: LinkRelayServiceID,
			Scope:   &scope,
		},
	})
	if err != nil {
		t.Fatalf("IssueServiceGrant(link_relay) via OIDC access_token failed: %v", err)
	}
	if grantResp.GetActorId() != "6" || grantResp.GetOrigin() != "https://link.example.test" || grantResp.GetLimits().AsMap()["relay_data_enabled"] != false {
		t.Fatalf("unexpected grant response before relay entitlement: %+v", grantResp)
	}
	jwtParts := strings.Split(grantResp.GetGrantToken(), ".")
	if len(jwtParts) != 3 {
		t.Fatalf("expected 3 grant JWT parts, got %d", len(jwtParts))
	}
	sigBytes, _ := base64.RawURLEncoding.DecodeString(jwtParts[2])
	if !ed25519.Verify(grantPub, []byte(jwtParts[0]+"."+jwtParts[1]), sigBytes) {
		t.Fatal("Ed25519 grant signature verification failed")
	}

	// Enable link_relay entitlement -> relay_data_enabled & turn_enabled become true.
	backend.SetEntitlement(6, LinkRelayServiceID, MemoryOIDCEntitlement{Enabled: true, Role: "admin"})
	grantResp2, err := svc.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: linkTokens.GetAccessToken(),
		Body: &api.ServiceGrantRequest{
			Service: LinkRelayServiceID,
			Scope:   &scope,
		},
	})
	if err != nil || grantResp2.GetLimits().AsMap()["relay_data_enabled"] != true || grantResp2.GetLimits().AsMap()["turn_enabled"] != true {
		t.Fatalf("expected relay_data_enabled=true after entitlement grant, got %+v err=%v", grantResp2, err)
	}

	// 4. Cross-service fence: mailx-web OIDC access_token MUST NOT mint link_relay or netfleet_cloud grants.
	authMailx, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &agingCookie,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authMailx.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest(mailx-web) failed: %+v %v", authMailx, err)
	}
	mailxTok, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authMailx.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeOIDCCode(mailx-web) failed: %v", err)
	}
	if _, err := svc.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: mailxTok.GetAccessToken(),
		Body:        &api.ServiceGrantRequest{Service: LinkRelayServiceID, Scope: &scope},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied when mailx-web token requests link_relay grant, got %v", err)
	}
	if _, err := svc.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: mailxTok.GetAccessToken(),
		Body:        &api.ServiceGrantRequest{Service: "netfleet_cloud", Scope: &scope},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied when mailx-web token requests netfleet_cloud grant, got %v", err)
	}
}

func TestOIDCNativeCustomSchemeRedirectURIs(t *testing.T) {
	// Confidential client cannot register native custom-scheme redirect_uri.
	confidentialBad := `[{"client_id":"bad-conf","client_secret":"super-secret-1234","redirect_uris":["opllink://oauth/callback"],"public":false}]`
	if _, err := ParseOIDCClientsJSON(confidentialBad); err == nil {
		t.Fatal("expected error when confidential client uses native custom-scheme redirect_uri")
	}

	// Disallowed custom schemes, queries, fragments, or wrong paths are rejected even for public clients.
	for _, badURI := range []string{
		"evil://oauth/callback",
		"opllink://other/callback",
		"opllink://oauth/other",
		"opllink://oauth/callback?foo=bar",
		"opllink://oauth/callback#frag",
		"opllink://user@oauth/callback",
	} {
		raw := fmt.Sprintf(`[{"client_id":"bad-pub","redirect_uris":[%q],"public":true}]`, badURI)
		if _, err := ParseOIDCClientsJSON(raw); err == nil {
			t.Fatalf("expected invalid redirect_uri error for %q", badURI)
		}
	}

	// Valid public PKCE native client can authorize and exchange using canonical custom schemes.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
	clientsJSON := `[{
		"client_id": "opl-link-mobile",
		"redirect_uris": ["opllink://oauth/callback", "cn.onepersonlab.opl.link://oauth/callback"],
		"scopes": ["openid", "profile", "email", "offline_access"],
		"service_id": "link_remote",
		"public": true
	}]`
	clients, err := ParseOIDCClientsJSON(clientsJSON)
	if err != nil {
		t.Fatalf("ParseOIDCClientsJSON(native public) failed: %v", err)
	}
	backend := NewMemoryOIDCBackend(map[string]ServiceCatalogEntry{
		LinkRemoteServiceID: {
			DefaultOrigin: "https://link.example.test",
			Audience:      "opl-link-remote",
			AdmissionMode: AdmissionAllActiveUsers,
		},
	})
	provider, err := NewOIDCProvider(privPEM, "k-native", "https://cloud.example.test", "", clients, backend)
	if err != nil {
		t.Fatalf("NewOIDCProvider failed: %v", err)
	}
	svc := &Service{signing: []byte("0123456789abcdef0123456789abcdef")}
	svc.ConfigureOIDC(provider)

	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{ActorID: 77, Email: "native@example.test", Name: "Native User", PreferredUsername: "native"},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.PutSession("native-cookie", 77)
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	verifier := "native-pkce-verifier-with-enough-entropy-1234567890"

	for _, uri := range []string{"opllink://oauth/callback", "cn.onepersonlab.opl.link://oauth/callback"} {
		cookie := "native-cookie"
		authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
			SessionId:           &cookie,
			ClientId:            "opl-link-mobile",
			RedirectUri:         uri,
			ResponseType:        "code",
			Scope:               "openid profile email",
			State:               "st-native",
			Nonce:               "nn-native",
			CodeChallenge:       pkceS256Challenge(verifier),
			CodeChallengeMethod: "S256",
		})
		if err != nil || !authResp.GetAllowed() || authResp.GetCode() == "" {
			t.Fatalf("AuthorizeOIDCRequest(%s) failed: resp=%+v err=%v", uri, authResp, err)
		}
		tokResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
			GrantType:    "authorization_code",
			Code:         authResp.GetCode(),
			ClientId:     "opl-link-mobile",
			RedirectUri:  uri,
			CodeVerifier: verifier,
		})
		if err != nil || tokResp.GetAccessToken() == "" {
			t.Fatalf("ExchangeOIDCCode(%s) failed: resp=%+v err=%v", uri, tokResp, err)
		}
	}
}

func TestOIDCCommercialAndInternalAdmissionAndOverrides(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
	clientsJSON := `[{
		"client_id": "opl-desk-web",
		"client_secret": "desk-secret-1234",
		"redirect_uris": ["https://desk.example.test/api/auth/oidc/callback"],
		"scopes": ["openid", "profile", "email"],
		"service_id": "opl_desk"
	}]`
	clients, err := ParseOIDCClientsJSON(clientsJSON)
	if err != nil {
		t.Fatalf("ParseOIDCClientsJSON failed: %v", err)
	}
	backend := NewMemoryOIDCBackend(map[string]ServiceCatalogEntry{
		"opl_desk": {
			DefaultOrigin: "https://desk.example.test",
			Audience:      "opl-desk-web",
			AdmissionMode: AdmissionCommercialAndInternalDefaultWithOverrides,
		},
	})
	provider, err := NewOIDCProvider(privPEM, "k-desk", "https://cloud.example.test", "", clients, backend)
	if err != nil {
		t.Fatalf("NewOIDCProvider failed: %v", err)
	}
	svc := &Service{signing: []byte("0123456789abcdef0123456789abcdef")}
	svc.ConfigureOIDC(provider)

	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{ActorID: 11, Email: "cust@example.test", Name: "Customer", PreferredUsername: "cust"},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.PutSession("sess-cust", 11)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{ActorID: 12, Email: "staff@example.test", Name: "Staff", PreferredUsername: "staff"},
		Active:  true,
		Segment: segmentInternalStaff,
	})
	backend.PutSession("sess-staff", 12)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{ActorID: 13, Email: "other@example.test", Name: "Other", PreferredUsername: "other"},
		Active:  true,
		Segment: segmentOther,
	})
	backend.PutSession("sess-other", 13)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{ActorID: 14, Email: "unclass@example.test", Name: "Unclassified", PreferredUsername: "unclass"},
		Active:  true,
		Segment: segmentUnclassified,
	})
	backend.PutSession("sess-unclass", 14)

	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	verifier := "desk-pkce-verifier-with-enough-entropy-1234567890"
	checkAuth := func(sessionID string, wantAllowed bool) {
		t.Helper()
		resp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
			SessionId:           &sessionID,
			ClientId:            "opl-desk-web",
			RedirectUri:         "https://desk.example.test/api/auth/oidc/callback",
			ResponseType:        "code",
			Scope:               "openid profile email",
			State:               "st-" + sessionID,
			Nonce:               "nn-" + sessionID,
			CodeChallenge:       pkceS256Challenge(verifier),
			CodeChallengeMethod: "S256",
		})
		if err != nil || resp.GetAllowed() != wantAllowed {
			t.Fatalf("AuthorizeOIDCRequest(%s) allowed=%v want=%v err=%v resp=%+v", sessionID, resp.GetAllowed(), wantAllowed, err, resp)
		}
	}

	checkAuth("sess-cust", true)
	checkAuth("sess-staff", true)
	checkAuth("sess-other", false)
	checkAuth("sess-unclass", false)

	// Explicit overrides win over group defaults.
	backend.SetEntitlement(11, "opl_desk", MemoryOIDCEntitlement{Enabled: false, Role: "user"})
	backend.SetEntitlement(13, "opl_desk", MemoryOIDCEntitlement{Enabled: true, Role: "user"})
	checkAuth("sess-cust", false)
	checkAuth("sess-other", true)
}
