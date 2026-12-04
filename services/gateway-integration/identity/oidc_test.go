package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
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
		meta.GetJwksUri() != "https://cloud.example.test/.well-known/jwks.json" {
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
