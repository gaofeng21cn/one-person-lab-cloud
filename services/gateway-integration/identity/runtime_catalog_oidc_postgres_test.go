package identity_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/gateway-integration/migrations"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

func TestRuntimeServiceCatalogOIDCClientsAndDCRPostgres(t *testing.T) {
	ctx := t.Context()
	dsn := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	h, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
		AdminDSN: dsn, Owner: "tenant", Database: "opl_tenant",
		SchemaOwnerRole: "opl_tenant_owner", WriterRole: "opl_tenant_writer", RuntimeRole: "opl_tenant_runtime",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	source, err := migrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Install(ctx, h.OwnerDSN, h.DatabaseName(), source); err != nil {
		t.Fatal(err)
	}
	db, err := h.Open(ctx, h.RuntimeDSN, h.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	gwH, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
		AdminDSN: dsn, Owner: "gateway", Database: "opl_gateway",
		SchemaOwnerRole: "opl_gateway_owner", WriterRole: "opl_gateway_writer", RuntimeRole: "opl_gateway_runtime",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gwH.Close(context.Background()) })
	gwSource, err := gatewaymigrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err = gwH.Install(ctx, gwH.OwnerDSN, gwH.DatabaseName(), gwSource); err != nil {
		t.Fatal(err)
	}
	gwDB, err := gwH.Open(ctx, gwH.RuntimeDSN, gwH.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gwDB.Close() })

	actors := map[string]int64{
		"admin@example.test":     103,
		"customer@example.test":  201,
		"directory@example.test": 900,
	}
	gatewaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/login":
			var body struct {
				Email string `json:"email"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			actor, ok := actors[strings.ToLower(strings.TrimSpace(body.Email))]
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"access_token": "gw-" + body.Email,
					"user":         identity.GatewayIdentity{ID: actor, Email: body.Email, Status: "active"},
				},
			})
		case r.URL.Path == "/api/v1/auth/me":
			auth := r.Header.Get("Authorization")
			email := strings.TrimPrefix(auth, "Bearer gw-")
			actor, ok := actors[email]
			if !strings.HasPrefix(auth, "Bearer gw-") || !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": identity.GatewayIdentity{ID: actor, Email: email, Status: "active"},
			})
		case strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/"):
			id, parseErr := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), 10, 64)
			if parseErr != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			for email, candidate := range actors {
				if candidate == id && email != "directory@example.test" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": identity.GatewayIdentity{ID: id, Email: email, Status: "active"},
					})
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(gatewaySrv.Close)

	gwClient, err := identity.NewGatewayWithDirectory(gatewaySrv.URL, &identity.GatewayDirectory{Email: "directory@example.test", Password: "dir"})
	if err != nil {
		t.Fatal(err)
	}
	signingKey := make([]byte, 32)
	_, _ = rand.Read(signingKey)
	svc, err := identity.New(db, gwClient, signingKey, []string{"103"}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	gwStore, err := identity.NewGatewayStore(gwDB)
	if err != nil {
		t.Fatal(err)
	}
	svc.GatewayStore = gwStore

	_, grantPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	seedCatalog, err := identity.ParseServiceCatalogJSON(`{
		"seeded_app": {"default_origin":"https://seeded.example.test","audience":"opl-seeded","admission_mode":"active_gateway_default_with_overrides"}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	grantSigner, err := identity.NewGrantSigner(base64.RawURLEncoding.EncodeToString(grantPriv.Seed()), "k-rt-1", "https://cloud.example.test", "", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	svc.ConfigureServiceGrants(seedCatalog, grantSigner)

	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(rsaPriv)
	if err != nil {
		t.Fatal(err)
	}
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	seedSum := sha256.Sum256([]byte("seeded-oidc-material"))
	seedClients, err := identity.ParseOIDCClientsJSON(`[{
		"client_id": "seeded-oidc",
		"client_secret_sha256": "` + hex.EncodeToString(seedSum[:]) + `",
		"redirect_uris": ["https://seeded.example.test/callback"],
		"scopes": ["openid", "profile", "email"],
		"service_id": "seeded_app",
		"public": false
	}]`)
	if err != nil {
		t.Fatal(err)
	}
	oidcProv, err := identity.NewOIDCProvider(rsaPEM, "oidc-rt-1", "https://cloud.example.test", "", seedClients, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.ConfigureOIDC(oidcProv)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	grpcSrv := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx = ownerservice.WithPeerOwner(ctx, owneridentity.ConsoleBFF)
		return handler(ctx, req)
	}))
	api.RegisterTenantProductServiceServer(grpcSrv, svc)
	api.RegisterCloudIdentityAuthorizationServer(grpcSrv, svc)
	go func() { _ = grpcSrv.Serve(ln) }()
	t.Cleanup(grpcSrv.Stop)

	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := api.NewTenantProductServiceClient(conn)

	adminSession := seedSessionForTest(t, db, gwDB, "103", "admin@example.test")
	custCookie := strings.Repeat("c", 64)
	custSession := owneridentity.SessionReference(custCookie)
	if _, err := gwDB.ExecContext(ctx, `INSERT INTO gateway.identity_mappings(id,actor_id,sub2api_user_id,external_identity_ref,verified_at) VALUES('id-201-rt','201','201','sub2api:user:201',now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO tenant.sessions(id,session_hash,actor_id,gateway_session_ref,csrf_hash,expires_at,display_name) VALUES($1,$2,'201',$1,$2,now()+interval '1 hour','customer@example.test')`, custSession, custCookie); err != nil {
		t.Fatal(err)
	}

	adminCall := func(reqID, idem string) *api.CallContext {
		return &api.CallContext{
			ActorId:        "103",
			SessionId:      proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      reqID,
			IdempotencyKey: idem,
		}
	}

	upsertSvcResp, err := client.UpsertServiceCatalogEntry(ctx, &api.UpsertServiceCatalogEntryRpcRequest{
		Context:   adminCall("req-svc-1", "idem-svc-1"),
		ServiceId: "mailx_mcp",
		Body: &api.UpsertServiceCatalogEntryRequest{
			ServiceId:               "mailx_mcp",
			DisplayName:             "MailX Cloud MCP",
			Description:             "Self-service OAuth 2.1 MCP integration",
			DefaultOrigin:           "https://mailx.example.test",
			Audience:                "https://mailx.example.test/mcp",
			AdmissionMode:           "all_active_users",
			HomepageUrl:             "https://mailx.example.test",
			IconKey:                 "mail",
			ShowInConsole:           true,
			AllowDcr:                true,
			DcrAllowedRedirectHosts: []string{"oauth-cb.mcp-client.example.test", "127.0.0.1"},
			Enabled:                 true,
			SortOrder:               15,
			Reason:                  "onboard mailx mcp",
		},
	})
	if err != nil || upsertSvcResp.GetEntry().GetDisplayName() != "MailX Cloud MCP" {
		t.Fatalf("UpsertServiceCatalogEntry failed: resp=%+v err=%v", upsertSvcResp, err)
	}

	grantResp, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "mailx_mcp"},
	})
	if err != nil || !grantResp.GetEnabled() || grantResp.GetOrigin() != "https://mailx.example.test" {
		t.Fatalf("IssueServiceGrant for runtime service failed: resp=%+v err=%v", grantResp, err)
	}

	dcrResp, err := client.RegisterOIDCClient(ctx, &api.RegisterOIDCClientRpcRequest{
		ClientName:              "Dynamic MCP Connector",
		RedirectUris:            []string{"https://oauth-cb.mcp-client.example.test/r/user_bound_mcp_42"},
		TokenEndpointAuthMethod: "none",
	})
	if err != nil || dcrResp.GetServiceId() != "mailx_mcp" {
		t.Fatalf("RegisterOIDCClient failed: resp=%+v err=%v", dcrResp, err)
	}

	verifier := strings.Repeat("pkce-verifier-pg-test-", 3)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authResp, err := client.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           proto.String(custCookie),
		ClientId:            dcrResp.GetClientId(),
		RedirectUri:         "https://oauth-cb.mcp-client.example.test/r/user_bound_mcp_42",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() || authResp.GetCode() == "" {
		t.Fatalf("AuthorizeOIDCRequest for DCR client failed: resp=%+v err=%v", authResp, err)
	}
	tokResp, err := client.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     dcrResp.GetClientId(),
		RedirectUri:  "https://oauth-cb.mcp-client.example.test/r/user_bound_mcp_42",
		CodeVerifier: verifier,
	})
	if err != nil || tokResp.GetAccessToken() == "" || tokResp.GetRefreshToken() == "" {
		t.Fatalf("ExchangeOIDCCode for DCR client failed: resp=%+v err=%v", tokResp, err)
	}

	createdClient, err := client.UpsertOIDCClient(ctx, &api.UpsertOIDCClientRpcRequest{
		Context:  adminCall("req-oidc-create", "idem-oidc-create"),
		ClientId: "mailx-web-prod",
		Body: &api.UpsertOIDCClientRequest{
			ClientId:     "mailx-web-prod",
			DisplayName:  "MailX Web Production",
			RedirectUris: []string{"https://mailx.example.test/api/v1/auth/oidc/callback"},
			Scopes:       []string{"openid", "profile", "email"},
			ServiceId:    proto.String("mailx_mcp"),
			Public:       false,
			Enabled:      true,
			Reason:       "register web sso client",
		},
	})
	if err != nil || createdClient.GetIssuedClientSecret() == "" || !createdClient.GetClient().GetHasClientSecret() {
		t.Fatalf("UpsertOIDCClient confidential failed: resp=%+v err=%v", createdClient, err)
	}
	firstIssued := createdClient.GetIssuedClientSecret()

	rotatedClient, err := client.RotateOIDCClientSecret(ctx, &api.RotateOIDCClientSecretRpcRequest{
		Context:  adminCall("req-oidc-rot", "idem-oidc-rot"),
		ClientId: "mailx-web-prod",
		Body:     &api.RotateOIDCClientSecretRequest{Reason: "scheduled rotation"},
	})
	if err != nil || rotatedClient.GetIssuedClientSecret() == "" || rotatedClient.GetIssuedClientSecret() == firstIssued {
		t.Fatalf("RotateOIDCClientSecret failed: resp=%+v err=%v", rotatedClient, err)
	}

	delSeededClient, err := client.DeleteOIDCClient(ctx, &api.DeleteOIDCClientRpcRequest{
		Context:  adminCall("req-oidc-del-seed", "idem-oidc-del-seed"),
		ClientId: "seeded-oidc",
		Body:     &api.DeleteOIDCClientRequest{Reason: "retire seeded client"},
	})
	if err != nil || !delSeededClient.GetTombstoned() || delSeededClient.GetDeleted() {
		t.Fatalf("expected seeded-oidc tombstone, got resp=%+v err=%v", delSeededClient, err)
	}
	delRuntimeClient, err := client.DeleteOIDCClient(ctx, &api.DeleteOIDCClientRpcRequest{
		Context:  adminCall("req-oidc-del-rt", "idem-oidc-del-rt"),
		ClientId: "mailx-web-prod",
		Body:     &api.DeleteOIDCClientRequest{Reason: "remove test client"},
	})
	if err != nil || !delRuntimeClient.GetDeleted() || delRuntimeClient.GetTombstoned() {
		t.Fatalf("expected mailx-web-prod deletion, got resp=%+v err=%v", delRuntimeClient, err)
	}

	delSeededSvc, err := client.DeleteServiceCatalogEntry(ctx, &api.DeleteServiceCatalogEntryRpcRequest{
		Context:   adminCall("req-svc-del-seed", "idem-svc-del-seed"),
		ServiceId: "seeded_app",
		Body:      &api.DeleteServiceCatalogEntryRequest{Reason: "disable seeded app"},
	})
	if err != nil || !delSeededSvc.GetTombstoned() {
		t.Fatalf("expected seeded_app tombstone, got resp=%+v err=%v", delSeededSvc, err)
	}
	if _, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "seeded_app"},
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound on tombstoned seeded_app, got %v", err)
	}
}
