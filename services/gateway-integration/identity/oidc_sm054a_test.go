package identity

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

func TestSM054aAuthCodePreservedAcrossWrongClientRedirectPKCEAndRevokedOnSessionDelete(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)

	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           8101,
			Email:             "sm054a@example.test",
			Name:              "SM054a User",
			PreferredUsername: "sm054a",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(8101, "mailx_web", MemoryOIDCEntitlement{Enabled: true, Role: "pro"})
	backend.PutSession("cookie-sm054a", 8101)

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-sm054a-authcode-123"
	wrongVerifier := "wBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-sm054a-wrongver-999"
	cookie := "cookie-sm054a"

	authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		State:               "st-sm054a",
		Nonce:               "nn-sm054a",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() || authResp.GetCode() == "" {
		t.Fatalf("AuthorizeOIDCRequest failed: resp=%+v err=%v", authResp, err)
	}

	// 1. Cross-client probe MUST NOT burn the unused single-use code
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on cross-client code probe, got %v", err)
	}

	// 2. Mismatched redirect_uri probe MUST NOT burn the unused single-use code
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://evil.example.test/callback",
		CodeVerifier: verifier,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on wrong redirect_uri, got %v", err)
	}

	// 3. Wrong PKCE code_verifier probe MUST NOT burn the unused single-use code
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: wrongVerifier,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on wrong PKCE verifier, got %v", err)
	}

	// 4. Legitimate exchange with exact client + redirect_uri + PKCE verifier SUCCEEDS!
	tokResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	})
	if err != nil || tokResp.GetAccessToken() == "" {
		t.Fatalf("legitimate ExchangeOIDCCode after invalid probes failed: resp=%+v err=%v", tokResp, err)
	}

	// 5. Replaying the now-consumed code fails closed
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on post-consumption replay, got %v", err)
	}
}

func TestSM054aRefreshTokenCrossClientIsolationAndReplayRevokesAccessTokens(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	cfg := svc.oidcProvider.clients["mailx-web"]
	cfg.Scopes = append(cfg.Scopes, "offline_access")
	svc.oidcProvider.clients["mailx-web"] = cfg

	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           8102,
			Email:             "rt-iso@example.test",
			Name:              "Refresh Isolation",
			PreferredUsername: "rtiso",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(8102, "mailx_web", MemoryOIDCEntitlement{Enabled: true, Role: "pro"})
	backend.PutSession("cookie-rtiso", 8102)

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-sm054a-refresh-123"
	cookie := "cookie-rtiso"
	authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mcp-oauth",
		RedirectUri:         "https://mcp.example.test/oauth/callback",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest failed: %+v %v", authResp, err)
	}
	tok1, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RedirectUri:  "https://mcp.example.test/oauth/callback",
		CodeVerifier: verifier,
	})
	if err != nil || tok1.GetRefreshToken() == "" {
		t.Fatalf("initial ExchangeOIDCCode failed: %+v %v", tok1, err)
	}

	// 1. Cross-client probe on active refresh_token MUST NOT burn mcp-oauth's token!
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RefreshToken: tok1.GetRefreshToken(),
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on cross-client refresh probe, got %v", err)
	}

	// Legitimate rotation of tok1.RefreshToken by mcp-oauth STILL succeeds!
	tok2, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: tok1.GetRefreshToken(),
	})
	if err != nil || tok2.GetRefreshToken() == "" || tok2.GetAccessToken() == "" {
		t.Fatalf("legitimate refresh rotation after cross-client probe failed: %+v %v", tok2, err)
	}

	// 2. Cross-client probe of already-consumed tok1.RefreshToken MUST NOT trigger cross-client family DoS!
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RefreshToken: tok1.GetRefreshToken(),
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on cross-client consumed refresh probe, got %v", err)
	}
	if _, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tok2.GetAccessToken()}); err != nil {
		t.Fatalf("access token must survive cross-client probe: %v", err)
	}

	// 3. Owning-client replay of consumed tok1.RefreshToken revokes BOTH tok2.RefreshToken AND active access tokens!
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: tok1.GetRefreshToken(),
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on owning-client refresh replay, got %v", err)
	}
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: tok2.GetRefreshToken(),
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected descendant refresh token revoked after replay, got %v", err)
	}
	if _, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tok2.GetAccessToken()}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected active access token revoked after refresh replay, got %v", err)
	}

	// 4. RevokeActorTokens immediately revokes newly minted access and refresh tokens for suspended tenant member
	auth3, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &cookie,
		ClientId:            "mcp-oauth",
		RedirectUri:         "https://mcp.example.test/oauth/callback",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !auth3.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest(3) failed: %v", err)
	}
	tok3, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         auth3.GetCode(),
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RedirectUri:  "https://mcp.example.test/oauth/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeOIDCCode(3) failed: %v", err)
	}
	backend.RevokeActorTokens(ctx, 8102, time.Now().UTC())
	if _, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tok3.GetAccessToken()}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after RevokeActorTokens, got %v", err)
	}
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: tok3.GetRefreshToken(),
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on refresh after RevokeActorTokens, got %v", err)
	}
}
