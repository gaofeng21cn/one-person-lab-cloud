package identity

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

func testPlatformAdminRuntimeSetup(t *testing.T) (*Service, *MemoryOIDCBackend, context.Context) {
	t.Helper()
	svc, backend, _ := testOIDCServiceSetup(t)
	svc.admins = map[string]bool{"9001": true}
	svc.serviceCatalog = map[string]ServiceCatalogEntry{
		"mailx_web": {
			DisplayName:   "MailX Web Seed",
			DefaultOrigin: "https://mail.example.test",
			Audience:      "mailx-web",
			AdmissionMode: AdmissionAllowlistOnly,
			DefaultLimits: map[string]any{"max_accounts": 5},
		},
	}
	svc.invalidateRuntimeConfigCache()
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	return svc, backend, ctx
}

func TestRuntimeCatalogOverlayTombstoneAndDCREndToEnd(t *testing.T) {
	svc, backend, ctx := testPlatformAdminRuntimeSetup(t)

	metaBefore, err := svc.GetOIDCMetadata(ctx, &api.GetOIDCMetadataRpcRequest{})
	if err != nil {
		t.Fatalf("GetOIDCMetadata before DCR failed: %v", err)
	}
	if metaBefore.GetRegistrationEndpoint() != "" {
		t.Fatalf("expected empty registration_endpoint when allow_dcr=false, got %q", metaBefore.GetRegistrationEndpoint())
	}

	if _, err := svc.RegisterOIDCClient(ctx, &api.RegisterOIDCClientRpcRequest{
		ClientName:   "Dynamic MCP Client",
		RedirectUris: []string{"https://mcp-app.example.test/callback/1"},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument when DCR disabled, got %v", err)
	}

	svc.runtimeMu.Lock()
	svc.memCatalogRows = map[string]ServiceCatalogEntry{
		"mailx_mcp": {
			DisplayName:             "MailX Remote MCP",
			Description:             "Provider-neutral OAuth 2.1 MCP server",
			DefaultOrigin:           "https://mail.example.test",
			Audience:                "https://mail.example.test/mcp",
			AdmissionMode:           AdmissionAllActiveUsers,
			HomepageURL:             "https://mail.example.test",
			IconKey:                 "mail",
			ShowInConsole:           true,
			AllowDCR:                true,
			DCRAllowedRedirectHosts: []string{"mcp-app.example.test", "assistant.example.test", "localhost"},
			Enabled:                 boolPtr(true),
			SortOrder:               15,
			ConfigSource:            "database",
		},
	}
	svc.runtimeMu.Unlock()
	svc.invalidateRuntimeConfigCache()

	metaAfter, err := svc.GetOIDCMetadata(ctx, &api.GetOIDCMetadataRpcRequest{})
	if err != nil {
		t.Fatalf("GetOIDCMetadata after DCR enable failed: %v", err)
	}
	if metaAfter.GetRegistrationEndpoint() != "https://cloud.example.test/oauth2/register" {
		t.Fatalf("registration_endpoint = %q, want https://cloud.example.test/oauth2/register", metaAfter.GetRegistrationEndpoint())
	}

	for _, invalidReq := range []*api.RegisterOIDCClientRpcRequest{
		{
			ClientName:   "Other Host",
			RedirectUris: []string{"https://other.example.test/callback"},
		},
		{
			ClientName:   "Pattern Host",
			RedirectUris: []string{"https://" + "*" + ".mcp-app.example.test/callback"},
		},
		{
			ClientName:   "Hash URI",
			RedirectUris: []string{"https://assistant.example.test/callback#frag"},
		},
		{
			ClientName:              "Unsupported Auth Method",
			RedirectUris:            []string{"https://assistant.example.test/callback"},
			TokenEndpointAuthMethod: "private_key_jwt",
		},
	} {
		if _, err := svc.RegisterOIDCClient(ctx, invalidReq); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("expected InvalidArgument for %+v, got %v", invalidReq, err)
		}
	}

	loopbackCB := (&url.URL{Scheme: "http", Host: "localhost:54123", Path: "/cb"}).String()
	dcrResp, err := svc.RegisterOIDCClient(ctx, &api.RegisterOIDCClientRpcRequest{
		ClientName:              "Dynamic MCP Client",
		RedirectUris:            []string{"https://mcp-app.example.test/callback/conn-98", loopbackCB},
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
		Scope:                   "openid profile email offline_access",
	})
	if err != nil {
		t.Fatalf("RegisterOIDCClient failed: %v", err)
	}
	if !strings.HasPrefix(dcrResp.GetClientId(), "dcr_") ||
		dcrResp.GetServiceId() != "mailx_mcp" ||
		dcrResp.GetTokenEndpointAuthMethod() != "none" ||
		dcrResp.GetClientSecretExpiresAt() != 0 {
		t.Fatalf("unexpected DCR response: %+v", dcrResp)
	}

	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:           4040,
			Email:             "user@example.test",
			Name:              "Self-Service User",
			PreferredUsername: "user@example.test",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.PutSession("sess-4040", 4040)

	verifier := strings.Repeat("pkce-verifier-segment-", 3)
	sess := "sess-4040"
	authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &sess,
		ClientId:            dcrResp.GetClientId(),
		RedirectUri:         "https://mcp-app.example.test/callback/conn-98",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		State:               "mcp-state-1",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() || authResp.GetCode() == "" {
		t.Fatalf("DCR AuthorizeOIDCRequest failed: resp=%+v err=%v", authResp, err)
	}

	tokResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     dcrResp.GetClientId(),
		RedirectUri:  "https://mcp-app.example.test/callback/conn-98",
		CodeVerifier: verifier,
	})
	if err != nil || tokResp.GetAccessToken() == "" || tokResp.GetRefreshToken() == "" {
		t.Fatalf("DCR ExchangeOIDCCode failed: resp=%+v err=%v", tokResp, err)
	}

	uinfo, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tokResp.GetAccessToken()})
	if err != nil || uinfo.GetSub() != "4040" || uinfo.GetEmail() != "user@example.test" {
		t.Fatalf("DCR GetOIDCUserInfo failed: resp=%+v err=%v", uinfo, err)
	}

	svc.runtimeMu.RLock()
	storedDCR := svc.memOIDCClientRows[dcrResp.GetClientId()]
	svc.runtimeMu.RUnlock()
	if storedDCR.LastUsedAt == nil {
		t.Fatalf("expected LastUsedAt to be updated on DCR token exchange")
	}

	past := time.Now().UTC().Add(-time.Minute)
	svc.runtimeMu.Lock()
	expiredCopy := svc.memOIDCClientRows[dcrResp.GetClientId()]
	expiredCopy.ExpiresAt = &past
	svc.memOIDCClientRows[dcrResp.GetClientId()] = expiredCopy
	svc.memOIDCClientRows["mailx-web"] = OIDCClientConfig{
		ClientID:           "mailx-web",
		RedirectURIs:       []string{"https://mail.example.test/api/v1/auth/oidc/callback"},
		Scopes:             []string{"openid", "profile", "email"},
		ServiceID:          "mailx_web",
		Public:             false,
		RegistrationSource: "operator",
		Enabled:            boolPtr(false),
		ConfigSource:       "database",
	}
	svc.runtimeMu.Unlock()
	svc.invalidateRuntimeConfigCache()

	if _, err := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tokResp.GetAccessToken()}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for expired DCR client token, got %v", err)
	}
	tombResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &sess,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		CodeChallenge:       pkceS256Challenge(verifier),
		CodeChallengeMethod: "S256",
	})
	if err != nil || tombResp.GetClientValid() {
		t.Fatalf("expected tombstoned env-seed client mailx-web to be rejected, got resp=%+v err=%v", tombResp, err)
	}

	svc.runtimeMu.Lock()
	disabledSvc := svc.memCatalogRows["mailx_mcp"]
	disabledSvc.Enabled = boolPtr(false)
	svc.memCatalogRows["mailx_mcp"] = disabledSvc
	svc.runtimeMu.Unlock()
	svc.invalidateRuntimeConfigCache()

	metaDisabled, err := svc.GetOIDCMetadata(ctx, &api.GetOIDCMetadataRpcRequest{})
	if err != nil {
		t.Fatalf("GetOIDCMetadata after service disable failed: %v", err)
	}
	if metaDisabled.GetRegistrationEndpoint() != "" {
		t.Fatalf("expected registration_endpoint hidden after disabling DCR service, got %q", metaDisabled.GetRegistrationEndpoint())
	}

	if !validAdmissionMode(AdmissionCommercialAndInternalDefaultWithOverrides) {
		t.Fatal("expected validAdmissionMode to accept commercial_and_internal_default_with_overrides")
	}
}
