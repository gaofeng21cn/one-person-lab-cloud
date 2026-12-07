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
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/gateway-integration/migrations"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

func TestServiceUsageTelemetryAndGovernancePostgres(t *testing.T) {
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
		"unused@example.test":    202,
		"directory@example.test": 900,
	}
	dirItems := []identity.GatewayDirectoryUser{
		{ID: 103, Email: "admin@example.test", Username: "Operator", Status: "active"},
		{ID: 201, Email: "customer@example.test", Username: "Active Customer", Status: "active"},
		{ID: 202, Email: "unused@example.test", Username: "Unused Customer", Status: "active"},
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
		case r.URL.Path == "/api/v1/admin/users":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"items":     dirItems,
					"total":     len(dirItems),
					"page":      1,
					"page_size": 50,
					"pages":     1,
				},
			})
		case strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/"):
			id, parseErr := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), 10, 64)
			if parseErr != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			for _, u := range dirItems {
				if u.ID == id {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": identity.GatewayIdentity{ID: u.ID, Email: u.Email, Username: u.Username, Status: u.Status},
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
	grantSigner, err := identity.NewGrantSigner(base64.RawURLEncoding.EncodeToString(grantPriv.Seed()), "k-tel-1", "https://cloud.example.test", "", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	svc.ConfigureServiceGrants(nil, grantSigner)

	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(rsaPriv)
	if err != nil {
		t.Fatal(err)
	}
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	secretSum := sha256.Sum256([]byte("portal-oidc-secret"))
	seedClients, err := identity.ParseOIDCClientsJSON(`[{
		"client_id": "ops-portal-web",
		"client_secret_sha256": "` + hex.EncodeToString(secretSum[:]) + `",
		"redirect_uris": ["https://ops.example.test/callback"],
		"scopes": ["openid", "profile", "email", "offline_access"],
		"service_id": "ops_portal",
		"public": false
	}]`)
	if err != nil {
		t.Fatal(err)
	}
	oidcProv, err := identity.NewOIDCProvider(rsaPEM, "oidc-tel-1", "https://cloud.example.test", "", seedClients, nil)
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

	adminCookie := strings.Repeat("a", 64)
	adminSession := owneridentity.SessionReference(adminCookie)
	if _, err := gwDB.ExecContext(ctx, `INSERT INTO gateway.identity_mappings(id,actor_id,sub2api_user_id,external_identity_ref,verified_at) VALUES('id-103-tel','103','103','sub2api:user:103',now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO tenant.sessions(id,session_hash,actor_id,gateway_session_ref,csrf_hash,expires_at,display_name) VALUES($1,$2,'103',$1,$2,now()+interval '1 hour','admin@example.test')`, adminSession, adminCookie); err != nil {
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

	// 1. Create allowlist_only service with GrantCallerAccess=true -> atomically grants admin (103) role=admin
	if _, err := client.UpsertServiceCatalogEntry(ctx, &api.UpsertServiceCatalogEntryRpcRequest{
		Context:   adminCall("req-tel-svc", "idem-tel-svc"),
		ServiceId: "ops_portal",
		Body: &api.UpsertServiceCatalogEntryRequest{
			ServiceId:         "ops_portal",
			DisplayName:       "Operations Portal",
			DefaultOrigin:     "https://ops.example.test",
			Audience:          "ops-portal",
			AdmissionMode:     "allowlist_only",
			Enabled:           true,
			SortOrder:         40,
			GrantCallerAccess: true,
			Reason:            "onboard_ops_portal",
		},
	}); err != nil {
		t.Fatalf("UpsertServiceCatalogEntry failed: %v", err)
	}

	// Explicitly grant 202 (unused) access as well so 103 + 202 are entitled (201 is not entitled)
	if _, err := client.SetServiceEntitlement(ctx, &api.SetServiceEntitlementRpcRequest{
		Context:       adminCall("req-tel-ent-202", "idem-tel-ent-202"),
		TargetActorId: "202",
		ServiceId:     "ops_portal",
		Body: &api.SetServiceEntitlementRequest{
			ConfirmationAccountId: "202",
			Enabled:               true,
			Reason:                "grant_unused_user",
		},
	}); err != nil {
		t.Fatalf("SetServiceEntitlement(202) failed: %v", err)
	}

	// 2. Admin (103) performs OIDC login, OIDC refresh, and IssueServiceGrant on ops_portal
	verifier := strings.Repeat("pkce-pg-telemetry-verifier-", 3)
	vSum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(vSum[:])
	authResp, err := client.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           proto.String(adminCookie),
		ClientId:            "ops-portal-web",
		RedirectUri:         "https://ops.example.test/callback",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || !authResp.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest(103) failed after self-grant: resp=%+v err=%v", authResp, err)
	}
	tokResp, err := client.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         authResp.GetCode(),
		ClientId:     "ops-portal-web",
		ClientSecret: "portal-oidc-secret",
		RedirectUri:  "https://ops.example.test/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeOIDCCode(authorization_code) failed: %v", err)
	}
	if _, err := client.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "ops-portal-web",
		ClientSecret: "portal-oidc-secret",
		RefreshToken: tokResp.GetRefreshToken(),
	}); err != nil {
		t.Fatalf("ExchangeOIDCCode(refresh_token) failed: %v", err)
	}
	if _, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-admin@example.test",
		Body:        &api.ServiceGrantRequest{Service: "ops_portal"},
	}); err != nil {
		t.Fatalf("IssueServiceGrant(ops_portal) failed: %v", err)
	}

	// Historical activity still counts after the actor loses access.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tenant.service_usage_daily (bucket_date, service_id, actor_id, oidc_login_count)
		VALUES ((now() AT TIME ZONE 'Asia/Shanghai')::date - 1, 'ops_portal', '201', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SetAccountClassification(ctx, &api.SetAccountClassificationRpcRequest{
		Context:       adminCall("req-tel-segment", "idem-tel-segment"),
		TargetActorId: "202",
		Body:          &api.SetAccountClassificationRequest{ConfirmationAccountId: "202", Segment: "sandbox_test", Reason: "classify test account"},
	}); err != nil {
		t.Fatalf("SetAccountClassification(202) failed: %v", err)
	}

	// 3. Flush and query summary + usage-users + ListServiceEntitlements 30d projection
	svc.FlushServiceUsageTelemetry(ctx)

	sumResp, err := client.GetOperatorServicesUsageSummary(ctx, &api.GetOperatorServicesUsageSummaryRpcRequest{
		Context:    adminCall("req-tel-sum", "idem-tel-sum"),
		WindowDays: 30,
	})
	if err != nil {
		t.Fatalf("GetOperatorServicesUsageSummary failed: %v", err)
	}
	var opsItem *api.OperatorServiceUsageSummaryItem
	for _, it := range sumResp.GetItems() {
		if it.GetServiceId() == "ops_portal" {
			opsItem = it
		}
	}
	if opsItem == nil || opsItem.GetEntitledUserCount() != 2 || opsItem.GetActiveUserCount() != 2 || opsItem.GetEntitledUnusedCount() != 1 || opsItem.GetTotalAuthEvents() != 4 {
		t.Fatalf("unexpected ops_portal Postgres summary: %+v", opsItem)
	}

	unusedPage, err := client.ListOperatorServiceUsageUsers(ctx, &api.ListOperatorServiceUsageUsersRpcRequest{
		Context:     adminCall("req-tel-unused", "idem-tel-unused"),
		ServiceId:   "ops_portal",
		WindowDays:  30,
		UsageFilter: "unused",
	})
	if err != nil {
		t.Fatalf("ListOperatorServiceUsageUsers(unused) failed: %v", err)
	}
	if unusedPage.GetTotal() != 1 || unusedPage.GetItems()[0].GetActorId() != "202" {
		t.Fatalf("expected actor 202 in unused list, got %+v", unusedPage.GetItems())
	}

	filteredPage, err := client.ListOperatorServiceUsageUsers(ctx, &api.ListOperatorServiceUsageUsersRpcRequest{
		Context:          adminCall("req-tel-filtered", "idem-tel-filtered"),
		ServiceId:        "ops_portal",
		WindowDays:       30,
		UsageFilter:      "unused",
		HideTestAccounts: true,
	})
	if err != nil || filteredPage.GetTotal() != 0 {
		t.Fatalf("expected sandbox account to be hidden: result=%+v err=%v", filteredPage, err)
	}

	entList, err := client.ListServiceEntitlements(ctx, &api.ListServiceEntitlementsRpcRequest{
		Context:  adminCall("req-tel-entlist", "idem-tel-entlist"),
		ActorIds: []string{"103", "202"},
	})
	if err != nil {
		t.Fatalf("ListServiceEntitlements failed: %v", err)
	}
	var found103, found202 bool
	for _, item := range entList.GetItems() {
		if item.GetServiceId() != "ops_portal" {
			continue
		}
		if item.GetActorId() == "103" {
			found103 = true
			if item.GetRole() != "admin" || item.GetUsage_30DAuthEvents() != 3 || item.GetUsage_30DActiveDays() != 1 || item.GetLastUsedAt() == nil {
				t.Fatalf("unexpected 30d usage readback for 103: %+v", item)
			}
		}
		if item.GetActorId() == "202" {
			found202 = true
			if item.GetUsage_30DAuthEvents() != 0 || item.GetUsage_30DActiveDays() != 0 || item.GetLastUsedAt() != nil {
				t.Fatalf("unexpected 30d usage readback for unused 202: %+v", item)
			}
		}
	}
	if !found103 || !found202 {
		t.Fatalf("expected ops_portal entitlements for both 103 and 202: found103=%v found202=%v", found103, found202)
	}
}
