package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

type runtimeConfigTenantProbe struct {
	api.TenantProductServiceClient
	dcrEnabled       bool
	lastDCR          *api.RegisterOIDCClientRpcRequest
	lastSvcUp        *api.UpsertServiceCatalogEntryRpcRequest
	lastCliUp        *api.UpsertOIDCClientRpcRequest
	lastUsageSummary *api.GetOperatorServicesUsageSummaryRpcRequest
	lastUsageUsers   *api.ListOperatorServiceUsageUsersRpcRequest
}

func (p *runtimeConfigTenantProbe) GetOIDCMetadata(_ context.Context, _ *api.GetOIDCMetadataRpcRequest, _ ...grpc.CallOption) (*api.OIDCMetadataResponse, error) {
	resp := &api.OIDCMetadataResponse{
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
		TokenEndpointAuthMethodsSupported: []string{"none"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		ClaimsSupported:                   []string{"iss", "sub", "aud", "email"},
	}
	if p.dcrEnabled {
		resp.RegistrationEndpoint = proto.String("https://cloud.example.test/oauth2/register")
	}
	return resp, nil
}

func (p *runtimeConfigTenantProbe) RegisterOIDCClient(_ context.Context, req *api.RegisterOIDCClientRpcRequest, _ ...grpc.CallOption) (*api.RegisterOIDCClientResponse, error) {
	p.lastDCR = req
	if len(req.GetRedirectUris()) == 0 || strings.Contains(req.GetRedirectUris()[0], "unlisted.example.test") {
		return nil, status.Error(codes.InvalidArgument, "invalid_redirect_uri: redirect host is not allowlisted")
	}
	if req.GetTokenEndpointAuthMethod() != "" && req.GetTokenEndpointAuthMethod() != "none" {
		return nil, status.Error(codes.InvalidArgument, "invalid_client_metadata: token_endpoint_auth_method must be none")
	}
	return &api.RegisterOIDCClientResponse{
		ClientId:                "dcr_test_client_001",
		ClientName:              req.GetClientName(),
		RedirectUris:            req.GetRedirectUris(),
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
		Scope:                   "openid profile email offline_access",
		ServiceId:               "mailx_mcp",
		ClientIdIssuedAt:        1700000000,
		ClientSecretExpiresAt:   0,
	}, nil
}

func (p *runtimeConfigTenantProbe) ListServiceCatalog(_ context.Context, _ *api.ListServiceCatalogRpcRequest, _ ...grpc.CallOption) (*api.ServiceCatalogList, error) {
	return &api.ServiceCatalogList{
		Items: []*api.ServiceCatalogEntryReadback{
			{
				ServiceId:               "mailx_mcp",
				DisplayName:             "MailX MCP",
				Description:             "Remote MCP companion service",
				DefaultOrigin:           "https://mail.example.test",
				Audience:                "https://mail.example.test/mcp",
				AdmissionMode:           "all_active_users",
				HomepageUrl:             "https://mail.example.test",
				IconKey:                 "mail",
				ShowInConsole:           true,
				AllowDcr:                true,
				DcrAllowedRedirectHosts: []string{"mcp-app.example.test"},
				Enabled:                 true,
				SortOrder:               15,
				ConfigSource:            "database",
			},
		},
	}, nil
}

func (p *runtimeConfigTenantProbe) GetOperatorServicesUsageSummary(_ context.Context, req *api.GetOperatorServicesUsageSummaryRpcRequest, _ ...grpc.CallOption) (*api.OperatorServicesUsageSummaryResponse, error) {
	p.lastUsageSummary = req
	ts := timestamppb.New(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	return &api.OperatorServicesUsageSummaryResponse{
		WindowDays: req.GetWindowDays(),
		Items: []*api.OperatorServiceUsageSummaryItem{
			{
				ServiceId:                "mailx_mcp",
				EntitledUserCount:        5,
				ActiveUserCount:          2,
				EntitledUnusedCount:      3,
				TotalAuthEvents:          14,
				TotalSessions:            4,
				TotalClientActiveSeconds: 5400,
				TotalHostOnlineSeconds:   0,
				LastUsedAt:               ts,
				HasDurationTelemetry:     true,
			},
		},
	}, nil
}

func (p *runtimeConfigTenantProbe) ListOperatorServiceUsageUsers(_ context.Context, req *api.ListOperatorServiceUsageUsersRpcRequest, _ ...grpc.CallOption) (*api.OperatorServiceUsageUsersPage, error) {
	p.lastUsageUsers = req
	ts := timestamppb.New(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	return &api.OperatorServiceUsageUsersPage{
		ServiceId:   req.GetServiceId(),
		WindowDays:  req.GetWindowDays(),
		Total:       1,
		Page:        req.GetPage(),
		PageSize:    req.GetPageSize(),
		ActiveTotal: 1,
		UnusedTotal: 2,
		AllTotal:    3,
		Items: []*api.OperatorServiceUsageUserItem{
			{
				ActorId:             "101",
				Email:               "customer@example.test",
				DisplayName:         "Active Customer",
				Segment:             "external_commercial",
				AccountStatus:       "active",
				Entitled:            true,
				EntitlementSource:   "explicit_enabled",
				Role:                "user",
				ActiveDays:          4,
				AuthEvents:          12,
				GrantIssues:         2,
				OidcLogins:          6,
				OidcRefreshes:       4,
				SessionCount:        4,
				ClientActiveSeconds: 5400,
				HostOnlineSeconds:   0,
				FirstUsedAt:         ts,
				LastUsedAt:          ts,
			},
		},
	}, nil
}

func (p *runtimeConfigTenantProbe) UpsertServiceCatalogEntry(_ context.Context, req *api.UpsertServiceCatalogEntryRpcRequest, _ ...grpc.CallOption) (*api.ServiceCatalogEntryCommand, error) {
	p.lastSvcUp = req
	b := req.GetBody()
	return &api.ServiceCatalogEntryCommand{
		OperationId: "op-svc-1",
		Status:      "succeeded",
		Entry: &api.ServiceCatalogEntryReadback{
			ServiceId:               req.GetServiceId(),
			DisplayName:             b.GetDisplayName(),
			Description:             b.GetDescription(),
			DefaultOrigin:           b.GetDefaultOrigin(),
			Audience:                b.GetAudience(),
			AdmissionMode:           b.GetAdmissionMode(),
			HomepageUrl:             b.GetHomepageUrl(),
			IconKey:                 b.GetIconKey(),
			ShowInConsole:           b.GetShowInConsole(),
			AllowDcr:                b.GetAllowDcr(),
			DcrAllowedRedirectHosts: b.GetDcrAllowedRedirectHosts(),
			Enabled:                 b.GetEnabled(),
			SortOrder:               b.GetSortOrder(),
			ConfigSource:            "database",
		},
	}, nil
}

func (p *runtimeConfigTenantProbe) DeleteServiceCatalogEntry(_ context.Context, req *api.DeleteServiceCatalogEntryRpcRequest, _ ...grpc.CallOption) (*api.DeleteServiceCatalogEntryCommand, error) {
	return &api.DeleteServiceCatalogEntryCommand{
		OperationId: "op-svc-del-1",
		ServiceId:   req.GetServiceId(),
		Status:      "succeeded",
		Deleted:     true,
	}, nil
}

func (p *runtimeConfigTenantProbe) ListOIDCClients(_ context.Context, _ *api.ListOIDCClientsRpcRequest, _ ...grpc.CallOption) (*api.OIDCClientList, error) {
	return &api.OIDCClientList{
		Items: []*api.OIDCClientReadback{
			{
				ClientId:           "mailx-web",
				DisplayName:        "MailX Web",
				RedirectUris:       []string{"https://mail.example.test/api/v1/auth/oidc/callback"},
				Scopes:             []string{"openid", "profile", "email"},
				ServiceId:          proto.String("mailx_mcp"),
				Public:             false,
				RegistrationSource: "operator",
				Enabled:            true,
				ConfigSource:       "database",
				HasClientSecret:    true,
			},
		},
	}, nil
}

func (p *runtimeConfigTenantProbe) UpsertOIDCClient(_ context.Context, req *api.UpsertOIDCClientRpcRequest, _ ...grpc.CallOption) (*api.UpsertOIDCClientCommand, error) {
	p.lastCliUp = req
	b := req.GetBody()
	cid := req.GetClientId()
	if cid == "" {
		cid = "opl_client_generated"
	}
	return &api.UpsertOIDCClientCommand{
		OperationId: "op-cli-1",
		Status:      "succeeded",
		Client: &api.OIDCClientReadback{
			ClientId:           cid,
			DisplayName:        b.GetDisplayName(),
			RedirectUris:       b.GetRedirectUris(),
			Scopes:             b.GetScopes(),
			ServiceId:          b.ServiceId,
			Public:             b.GetPublic(),
			RegistrationSource: "operator",
			Enabled:            b.GetEnabled(),
			ConfigSource:       "database",
			HasClientSecret:    !b.GetPublic(),
		},
		IssuedClientSecret: proto.String("first-one-time-output"),
	}, nil
}

func (p *runtimeConfigTenantProbe) RotateOIDCClientSecret(_ context.Context, req *api.RotateOIDCClientSecretRpcRequest, _ ...grpc.CallOption) (*api.UpsertOIDCClientCommand, error) {
	return &api.UpsertOIDCClientCommand{
		OperationId: "op-cli-rot-1",
		Status:      "succeeded",
		Client: &api.OIDCClientReadback{
			ClientId:           req.GetClientId(),
			DisplayName:        "MailX Web",
			RedirectUris:       []string{"https://mail.example.test/api/v1/auth/oidc/callback"},
			Scopes:             []string{"openid", "profile", "email"},
			Public:             false,
			RegistrationSource: "operator",
			Enabled:            true,
			ConfigSource:       "database",
			HasClientSecret:    true,
		},
		IssuedClientSecret: proto.String("second-rotated-output"),
	}, nil
}

func (p *runtimeConfigTenantProbe) DeleteOIDCClient(_ context.Context, req *api.DeleteOIDCClientRpcRequest, _ ...grpc.CallOption) (*api.DeleteOIDCClientCommand, error) {
	return &api.DeleteOIDCClientCommand{
		OperationId: "op-cli-del-1",
		ClientId:    req.GetClientId(),
		Status:      "succeeded",
		Tombstoned:  true,
	}, nil
}

func TestConsoleBFFDCRAndOperatorRuntimeConfigRoutes(t *testing.T) {
	probe := &runtimeConfigTenantProbe{dcrEnabled: true}
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSERVICES:              activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSERVICES, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "", "op-s-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORSERVICE:             activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORSERVICE, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "mailx_mcp", "op-s-2"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATORSERVICESUSAGESUMMARY:   activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATORSERVICESUSAGESUMMARY, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "", "op-s-3"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSERVICEUSAGEUSERS:     activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSERVICEUSAGEUSERS, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "mailx_mcp", "op-s-4"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATOROIDCCLIENTS:           activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATOROIDCCLIENTS, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "", "op-c-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATOROIDCCLIENT:          activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATOROIDCCLIENT, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "mailx-web", "op-c-2"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROTATEOPERATOROIDCCLIENTSECRET:    activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROTATEOPERATOROIDCCLIENTSECRET, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "mailx-web", "op-c-3"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATOROIDCCLIENT:          activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATOROIDCCLIENT, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "mailx-web", "op-c-4"),
		},
	}
	handler := (&Server{identity: identity, tenant: probe}).Handler()

	discRec := httptest.NewRecorder()
	handler.ServeHTTP(discRec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
	if discRec.Code != http.StatusOK {
		t.Fatalf("discovery status = %d", discRec.Code)
	}
	var disc map[string]any
	_ = json.Unmarshal(discRec.Body.Bytes(), &disc)
	if disc["registration_endpoint"] != "https://cloud.example.test/oauth2/register" {
		t.Fatalf("registration_endpoint = %v, want https://cloud.example.test/oauth2/register", disc["registration_endpoint"])
	}

	optRec := httptest.NewRecorder()
	handler.ServeHTTP(optRec, httptest.NewRequest(http.MethodOptions, "/oauth2/register", nil))
	if optRec.Code != http.StatusNoContent || optRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("OPTIONS /oauth2/register = %d %v", optRec.Code, optRec.Header())
	}

	rejectedDCRReq := httptest.NewRequest(http.MethodPost, "/oauth2/register", strings.NewReader(`{"client_name":"Unlisted","redirect_uris":["https://unlisted.example.test/cb"]}`))
	rejectedDCRReq.Header.Set("Content-Type", "application/json")
	rejectedDCRRec := httptest.NewRecorder()
	handler.ServeHTTP(rejectedDCRRec, rejectedDCRReq)
	if rejectedDCRRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unlisted DCR redirect_uri, got %d: %s", rejectedDCRRec.Code, rejectedDCRRec.Body.String())
	}
	var rejectedDCRBody map[string]any
	_ = json.Unmarshal(rejectedDCRRec.Body.Bytes(), &rejectedDCRBody)
	if rejectedDCRBody["error"] != "invalid_redirect_uri" {
		t.Fatalf("expected RFC 7591 error=invalid_redirect_uri, got %+v", rejectedDCRBody)
	}

	okDCRReq := httptest.NewRequest(http.MethodPost, "/oauth2/register?service_id=mailx_mcp", strings.NewReader(`{"client_name":"Dynamic MCP","redirect_uris":["https://mcp-app.example.test/cb/1"]}`))
	okDCRReq.Header.Set("Content-Type", "application/json")
	okDCRRec := httptest.NewRecorder()
	handler.ServeHTTP(okDCRRec, okDCRReq)
	if okDCRRec.Code != http.StatusCreated || okDCRRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 201 Created from /oauth2/register, got %d: %s", okDCRRec.Code, okDCRRec.Body.String())
	}
	var okDCRBody map[string]any
	_ = json.Unmarshal(okDCRRec.Body.Bytes(), &okDCRBody)
	if okDCRBody["client_id"] != "dcr_test_client_001" || okDCRBody["token_endpoint_auth_method"] != "none" || probe.lastDCR.GetServiceId() != "mailx_mcp" {
		t.Fatalf("unexpected DCR 201 body: %+v", okDCRBody)
	}

	listSvcReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/services", nil)
	listSvcReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	listSvcRec := httptest.NewRecorder()
	handler.ServeHTTP(listSvcRec, listSvcReq)
	if listSvcRec.Code != http.StatusOK || !strings.Contains(listSvcRec.Body.String(), `"mailx_mcp"`) {
		t.Fatalf("GET /api/v2/operator/services = %d: %s", listSvcRec.Code, listSvcRec.Body.String())
	}

	usageSumReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/services/usage-summary?windowDays=90", nil)
	usageSumReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	usageSumRec := httptest.NewRecorder()
	handler.ServeHTTP(usageSumRec, usageSumReq)
	if usageSumRec.Code != http.StatusOK || probe.lastUsageSummary == nil || probe.lastUsageSummary.GetWindowDays() != 90 || !strings.Contains(usageSumRec.Body.String(), `"entitledUnusedCount":3`) {
		t.Fatalf("GET /api/v2/operator/services/usage-summary = %d: %s", usageSumRec.Code, usageSumRec.Body.String())
	}

	badWindowReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/services/usage-summary?windowDays=15", nil)
	badWindowReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	badWindowRec := httptest.NewRecorder()
	handler.ServeHTTP(badWindowRec, badWindowReq)
	if badWindowRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid windowDays=15, got %d: %s", badWindowRec.Code, badWindowRec.Body.String())
	}

	usageUsersReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/services/mailx_mcp/usage-users?windowDays=30&usageFilter=active&hideTestAccounts=true&segment=external_commercial&search=customer&page=1&pageSize=25", nil)
	usageUsersReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	usageUsersRec := httptest.NewRecorder()
	handler.ServeHTTP(usageUsersRec, usageUsersReq)
	if usageUsersRec.Code != http.StatusOK || probe.lastUsageUsers == nil ||
		!probe.lastUsageUsers.GetHideTestAccounts() ||
		probe.lastUsageUsers.GetUsageFilter() != "active" ||
		probe.lastUsageUsers.GetSegment() != "external_commercial" ||
		probe.lastUsageUsers.GetSearch() != "customer" ||
		!strings.Contains(usageUsersRec.Body.String(), `"clientActiveSeconds":5400`) {
		t.Fatalf("GET /api/v2/operator/services/mailx_mcp/usage-users = %d: %s", usageUsersRec.Code, usageUsersRec.Body.String())
	}

	postSvcReq := httptest.NewRequest(http.MethodPost, "/api/v2/operator/services", strings.NewReader(`{
		"serviceId": "mailx_mcp",
		"displayName": "MailX Cloud MCP",
		"defaultOrigin": "https://mail.example.test",
		"audience": "https://mail.example.test/mcp",
		"admissionMode": "allowlist_only",
		"grantCallerAccess": true,
		"enabled": true,
		"reason": "onboard fail-closed"
	}`))
	postSvcReq.Header.Set("Content-Type", "application/json")
	postSvcReq.Header.Set("X-CSRF-Token", "csrf-admin")
	postSvcReq.Header.Set("Idempotency-Key", "idem-post-svc-1")
	postSvcReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	postSvcRec := httptest.NewRecorder()
	handler.ServeHTTP(postSvcRec, postSvcReq)
	if postSvcRec.Code != http.StatusOK || probe.lastSvcUp == nil || !probe.lastSvcUp.GetBody().GetGrantCallerAccess() {
		t.Fatalf("POST /api/v2/operator/services (grantCallerAccess) = %d: %s", postSvcRec.Code, postSvcRec.Body.String())
	}

	putSvcReq := httptest.NewRequest(http.MethodPut, "/api/v2/operator/services/mailx_mcp", strings.NewReader(`{
		"displayName": "MailX Cloud MCP",
		"defaultOrigin": "https://mail.example.test",
		"audience": "https://mail.example.test/mcp",
		"admissionMode": "all_active_users",
		"allowDcr": true,
		"dcrAllowedRedirectHosts": ["mcp-app.example.test"],
		"enabled": true,
		"reason": "enable dcr"
	}`))
	putSvcReq.Header.Set("Content-Type", "application/json")
	putSvcReq.Header.Set("X-CSRF-Token", "csrf-admin")
	putSvcReq.Header.Set("Idempotency-Key", "idem-put-svc-1")
	putSvcReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	putSvcRec := httptest.NewRecorder()
	handler.ServeHTTP(putSvcRec, putSvcReq)
	if putSvcRec.Code != http.StatusOK || probe.lastSvcUp == nil || !probe.lastSvcUp.GetBody().GetAllowDcr() {
		t.Fatalf("PUT /api/v2/operator/services/mailx_mcp = %d: %s", putSvcRec.Code, putSvcRec.Body.String())
	}

	postCliReq := httptest.NewRequest(http.MethodPost, "/api/v2/operator/oidc-clients", strings.NewReader(`{
		"clientId": "mailx-web",
		"displayName": "MailX Web",
		"redirectUris": ["https://mail.example.test/api/v1/auth/oidc/callback"],
		"scopes": ["openid", "profile", "email"],
		"serviceId": "mailx_mcp",
		"public": false,
		"enabled": true,
		"reason": "create web client"
	}`))
	postCliReq.Header.Set("Content-Type", "application/json")
	postCliReq.Header.Set("X-CSRF-Token", "csrf-admin")
	postCliReq.Header.Set("Idempotency-Key", "idem-post-cli-1")
	postCliReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	postCliRec := httptest.NewRecorder()
	handler.ServeHTTP(postCliRec, postCliReq)
	if postCliRec.Code != http.StatusOK || !strings.Contains(postCliRec.Body.String(), `"first-one-time-output"`) {
		t.Fatalf("POST /api/v2/operator/oidc-clients = %d: %s", postCliRec.Code, postCliRec.Body.String())
	}

	rotCliReq := httptest.NewRequest(http.MethodPost, "/api/v2/operator/oidc-clients/mailx-web/rotate-secret", strings.NewReader(`{"reason":"rotate"}`))
	rotCliReq.Header.Set("Content-Type", "application/json")
	rotCliReq.Header.Set("X-CSRF-Token", "csrf-admin")
	rotCliReq.Header.Set("Idempotency-Key", "idem-rot-cli-1")
	rotCliReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	rotCliRec := httptest.NewRecorder()
	handler.ServeHTTP(rotCliRec, rotCliReq)
	if rotCliRec.Code != http.StatusOK || !strings.Contains(rotCliRec.Body.String(), `"second-rotated-output"`) {
		t.Fatalf("POST rotate-secret = %d: %s", rotCliRec.Code, rotCliRec.Body.String())
	}

	delCliReq := httptest.NewRequest(http.MethodDelete, "/api/v2/operator/oidc-clients/mailx-web", strings.NewReader(`{"reason":"cleanup"}`))
	delCliReq.Header.Set("Content-Type", "application/json")
	delCliReq.Header.Set("X-CSRF-Token", "csrf-admin")
	delCliReq.Header.Set("Idempotency-Key", "idem-del-cli-1")
	delCliReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	delCliRec := httptest.NewRecorder()
	handler.ServeHTTP(delCliRec, delCliReq)
	if delCliRec.Code != http.StatusOK || !strings.Contains(delCliRec.Body.String(), `"tombstoned":true`) {
		t.Fatalf("DELETE /api/v2/operator/oidc-clients/mailx-web = %d: %s", delCliRec.Code, delCliRec.Body.String())
	}

	// Verify 30d usage fields serialize cleanly on ServiceEntitlementReadback
	usedTS := timestamppb.New(time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC))
	serialized := serializeServiceEntitlementReadback(&api.ServiceEntitlementReadback{
		ServiceId:                    "mailx_mcp",
		DisplayName:                  "MailX MCP",
		AdmissionMode:                "allowlist_only",
		EffectiveEnabled:             true,
		Role:                         "admin",
		Usage_30DAuthEvents:          proto.Int64(18),
		Usage_30DActiveDays:          proto.Int64(7),
		Usage_30DClientActiveSeconds: proto.Int64(15120),
		Usage_30DHostOnlineSeconds:   proto.Int64(0),
		LastUsedAt:                   usedTS,
	})
	if serialized["usage30dAuthEvents"] != int64(18) ||
		serialized["usage30dActiveDays"] != int64(7) ||
		serialized["usage30dClientActiveSeconds"] != int64(15120) ||
		serialized["lastUsedAt"] != "2026-12-07T03:00:00Z" {
		t.Fatalf("unexpected serialized ServiceEntitlementReadback usage30d fields: %+v", serialized)
	}
}
