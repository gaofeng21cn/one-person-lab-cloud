package identity_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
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
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/gateway-integration/migrations"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

func TestServiceEntitlementsAndEd25519GrantPostgres(t *testing.T) {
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
		"peer2@example.test":     202,
		"directory@example.test": 900,
	}
	gatewaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/login":
			var body struct {
				Email    string `json:"email"`
				Password string `json:"password"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Password != "password" {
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
			items := make([]map[string]any, 0, 3)
			for email, id := range actors {
				if email == "directory@example.test" {
					continue
				}
				items = append(items, map[string]any{
					"id": id, "email": email, "balance": 10, "status": "active",
					"created_at": time.Unix(1700000000, 0).UTC(), "updated_at": time.Unix(1700000000, 0).UTC(),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"items": items, "total": int64(len(items)), "page": 1, "page_size": 50, "pages": 1,
				},
			})
		case strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/"):
			id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), 10, 64)
			if err != nil {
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

	gwClient, err := identity.NewGatewayWithDirectory(gatewaySrv.URL, &identity.GatewayDirectory{Email: "directory@example.test", Password: "password"})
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

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := identity.ParseServiceCatalogJSON(`{
		"netfleet_cloud": {"default_origin":"https://netfleet.example.test","audience":"opl-netfleet-cloud","admission_mode":"active_gateway_default_with_overrides","default_limits":{"max_sites":10}},
		"link_relay": {"default_origin":"https://link.example.test","audience":"opl-link-relay","admission_mode":"allowlist_only"},
		"standard_service": {"default_origin":"https://standard.example.test","audience":"opl-standard","admission_mode":"commercial_customer_default_with_overrides"},
		"restricted_service": {"default_origin":"https://restricted.example.test","audience":"opl-restricted","admission_mode":"allowlist_only"}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := identity.NewGrantSigner(base64.RawURLEncoding.EncodeToString(priv.Seed()), "k-pg-1", "https://cloud.example.test", "", 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	svc.ConfigureServiceGrants(catalog, signer)

	const bffToken = "isolated-service-ent-bff-token-0001"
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

	// 1. active_gateway_default_with_overrides admits Gateway customer without DB row, while allowlist_only fails closed.
	grant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		Body: &api.ServiceGrantRequest{Email: "customer@example.test", Password: "password", Service: "netfleet_cloud"},
	})
	if err != nil || !grant.GetEnabled() || grant.GetActorId() != "201" || grant.GetOrigin() != "https://netfleet.example.test" {
		t.Fatalf("default active_gateway admission failed: resp=%+v err=%v", grant, err)
	}
	if !verifyGrantEd25519(t, grant.GetGrantToken(), pub, "opl-netfleet-cloud", "201", "device:enroll") {
		t.Fatal("minted JWT failed verification")
	}

	// Unclassified customer still receives a Layer-1 Remote control-plane grant for link_relay, with Layer-2 Relay/TURN disabled in limits.
	unentitledRelayGrant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "link_relay", Scope: proto.String("console:login")},
	})
	if err != nil || !unentitledRelayGrant.GetEnabled() || unentitledRelayGrant.GetOrigin() != "https://link.example.test" ||
		!verifyGrantEd25519(t, unentitledRelayGrant.GetGrantToken(), pub, "opl-link-relay", "201", "console:login") {
		t.Fatalf("expected Layer-1 Remote link_relay grant for active customer, got resp=%+v err=%v", unentitledRelayGrant, err)
	}
	if limits := unentitledRelayGrant.GetLimits().AsMap(); limits["relay_data_enabled"] != false || limits["turn_enabled"] != false {
		t.Fatalf("expected relay_data_enabled=false and turn_enabled=false in unentitled grant limits, got %+v", limits)
	}

	// Seed admin session row in DB for SetServiceEntitlement / ListServiceEntitlements calls.
	adminSession := seedSessionForTest(t, db, gwDB, "103", "admin@example.test")

	// 2. Disable netfleet_cloud for actor 201 -> immediately denied (403 service_not_entitled) with no origin/token.
	_, err = client.SetServiceEntitlement(ctx, &api.SetServiceEntitlementRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-disable-nf",
			IdempotencyKey: "idem-disable-nf",
		},
		TargetActorId: "201",
		ServiceId:     "netfleet_cloud",
		Body:          &api.SetServiceEntitlementRequest{ConfirmationAccountId: "201", Enabled: false, Reason: "suspended"},
	})
	if err != nil {
		t.Fatalf("SetServiceEntitlement disable failed: %v", err)
	}
	if deniedResp, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		Body: &api.ServiceGrantRequest{Email: "customer@example.test", Password: "password", Service: "netfleet_cloud"},
	}); status.Code(err) != codes.PermissionDenied || deniedResp != nil {
		t.Fatalf("expected denial after disable, got resp=%+v err=%v", deniedResp, err)
	}

	// 3. Re-enable with origin_override + custom limits, and verify ListServiceEntitlements projection + audit event.
	limitsPB, _ := structpb.NewStruct(map[string]any{"max_sites": 25})
	future := timestamppb.New(time.Now().Add(time.Hour))
	cmd, err := client.SetServiceEntitlement(ctx, &api.SetServiceEntitlementRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-enable-nf",
			IdempotencyKey: "idem-enable-nf",
		},
		TargetActorId: "201",
		ServiceId:     "netfleet_cloud",
		Body: &api.SetServiceEntitlementRequest{
			ConfirmationAccountId: "201",
			Enabled:               true,
			OriginOverride:        proto.String("https://dedicated.example.test"),
			Limits:                limitsPB,
			ExpiresAt:             future,
			Reason:                "vip_dedicated_origin",
		},
	})
	if err != nil || cmd.GetOrigin() != "https://dedicated.example.test" {
		t.Fatalf("SetServiceEntitlement enable override failed: cmd=%+v err=%v", cmd, err)
	}
	overrideGrant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "netfleet_cloud", Scope: proto.String("console:login")},
	})
	if err != nil || overrideGrant.GetOrigin() != "https://dedicated.example.test" || overrideGrant.GetLimits().AsMap()["max_sites"] != float64(25) {
		t.Fatalf("override grant failed: resp=%+v err=%v", overrideGrant, err)
	}
	authzClient := api.NewCloudIdentityAuthorizationClient(conn)
	listCall := &api.CallContext{
		ActorId: "103", SessionId: proto.String(adminSession),
		Scope:     &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
		RequestId: "req-list-se",
	}
	issueContext := func(action api.AuthorizationActionEnum, kind api.AuthorizationResourceKind) *string {
		t.Helper()
		decision, err := authzClient.AuthorizeAction(ctx, &api.AuthorizationRequest{
			ActorId: listCall.ActorId, SessionId: listCall.SessionId, Scope: listCall.Scope,
			AudienceOwner: api.OwnerEnum_OWNER_ENUM_TENANT, Action: action,
			Resource: &api.AuthorizationResource{Kind: kind}, RequestId: listCall.RequestId,
		})
		if err != nil || decision.GetResult() != api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED || decision.GetAuthorizationContextId() == "" {
			t.Fatalf("issue %s context: decision=%v err=%v", action, decision, err)
		}
		return decision.AuthorizationContextId
	}
	listCall.AuthorizationContextId = *issueContext(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM)
	listResp, err := client.ListServiceEntitlements(ctx, &api.ListServiceEntitlementsRpcRequest{Context: listCall, ActorIds: []string{"201"}})
	if err != nil || len(listResp.GetItems()) != 6 {
		t.Fatalf("ListServiceEntitlements failed: resp=%+v err=%v", listResp, err)
	}
	listCall.AuthorizationContextId = *issueContext(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTS,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT)
	if _, err := client.ListServiceEntitlements(ctx, &api.ListServiceEntitlementsRpcRequest{Context: listCall, ActorIds: []string{"201"}}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("LISTTENANTS context must be refused: %v", err)
	}
	var auditCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM tenant.audit_events WHERE resource_id='201' AND action LIKE 'account.service_entitlement.%'`).Scan(&auditCount); err != nil || auditCount != 2 {
		t.Fatalf("expected 2 audit rows, got %d err=%v", auditCount, err)
	}

	// 4. Caller self-read returns merged limits & origin without admin metadata.
	custCookie := strings.Repeat("b", 64)
	custSession := owneridentity.SessionReference(custCookie)
	if _, err := gwDB.ExecContext(ctx, `INSERT INTO gateway.identity_mappings(id,actor_id,sub2api_user_id,external_identity_ref,verified_at) VALUES($1,$2,$3,$4,now())`, "id-201-caller", "201", "201", "sub2api:user:201"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO tenant.sessions(id,session_hash,actor_id,gateway_session_ref,csrf_hash,expires_at,display_name) VALUES($1,$2,$3,$1,$4,now() + interval '1 hour',$5)`, custSession, custCookie, "201", custCookie, "customer@example.test"); err != nil {
		t.Fatal(err)
	}
	callerResp, err := client.ListCallerServiceEntitlements(ctx, &api.ListCallerServiceEntitlementsRpcRequest{
		Context: &api.CallContext{ActorId: "201", SessionId: proto.String(custSession), RequestId: "req-caller-se"},
	})
	if err != nil || len(callerResp.GetItems()) != 6 {
		t.Fatalf("ListCallerServiceEntitlements failed: resp=%+v err=%v", callerResp, err)
	}
	bySvc := map[string]*api.ServiceEntitlementReadback{}
	for _, item := range callerResp.GetItems() {
		bySvc[item.GetServiceId()] = item
		if item.Reason != nil || item.UpdatedBy != nil || item.UpdatedAt != nil || item.OriginOverride != nil {
			t.Fatalf("caller readback leaked admin metadata: %+v", item)
		}
	}
	if nf := bySvc["netfleet_cloud"]; nf == nil || !nf.GetEffectiveEnabled() || nf.GetOrigin() != "https://dedicated.example.test" || nf.GetLimits().AsMap()["max_sites"] != float64(25) {
		t.Fatalf("unexpected caller netfleet_cloud entitlement: %+v", nf)
	}
	if lr := bySvc["link_relay"]; lr == nil || lr.GetEnabled() || lr.GetEffectiveEnabled() {
		t.Fatalf("unexpected caller link_relay entitlement: %+v", lr)
	}
	if _, err := client.ListCallerServiceEntitlements(ctx, &api.ListCallerServiceEntitlementsRpcRequest{
		Context: &api.CallContext{ActorId: "103", SessionId: proto.String(custSession), RequestId: "req-spoof-caller"},
	}); status.Code(err) != codes.Unauthenticated && status.Code(err) != codes.PermissionDenied {
		t.Fatalf("spoofed actorId on caller session succeeded unexpectedly: %v", err)
	}

	// 5. Unified link_relay admission: platform admin default, SetLinkRelayEntitlement, Seed, and SetServiceEntitlement stay in sync.
	adminRelayGrant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-admin@example.test",
		Body:        &api.ServiceGrantRequest{Service: "link_relay", Scope: proto.String("device:enroll")},
	})
	if err != nil || !adminRelayGrant.GetEnabled() || adminRelayGrant.GetActorId() != "103" || !verifyGrantEd25519(t, adminRelayGrant.GetGrantToken(), pub, "opl-link-relay", "103", "device:enroll") {
		t.Fatalf("expected platform admin default link_relay grant, got resp=%+v err=%v", adminRelayGrant, err)
	}

	if _, err := client.SetLinkRelayEntitlement(ctx, &api.SetLinkRelayEntitlementRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-lr-grant-201",
			IdempotencyKey: "idem-lr-grant-201",
		},
		TargetActorId: "201",
		Body:          &api.SetLinkRelayEntitlementRequest{ConfirmationAccountId: "201", Enabled: true, Reason: "allow_relay_grant"},
	}); err != nil {
		t.Fatalf("SetLinkRelayEntitlement grant failed: %v", err)
	}
	relayGrant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "link_relay", Scope: proto.String("console:login")},
	})
	if err != nil || !relayGrant.GetEnabled() || relayGrant.GetOrigin() != "https://link.example.test" || !verifyGrantEd25519(t, relayGrant.GetGrantToken(), pub, "opl-link-relay", "201", "console:login") {
		t.Fatalf("expected link_relay grant after SetLinkRelayEntitlement, got resp=%+v err=%v", relayGrant, err)
	}
	if limits := relayGrant.GetLimits().AsMap(); limits["relay_data_enabled"] != true || limits["turn_enabled"] != true {
		t.Fatalf("expected relay_data_enabled=true and turn_enabled=true after grant, got %+v", limits)
	}
	listedAfterGrant, err := client.ListServiceEntitlements(ctx, &api.ListServiceEntitlementsRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:     &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId: "req-list-lr-1",
		},
		ActorIds: []string{"201"},
	})
	if err != nil {
		t.Fatalf("ListServiceEntitlements after SetLinkRelayEntitlement failed: %v", err)
	}
	var lrItem *api.ServiceEntitlementReadback
	for _, it := range listedAfterGrant.GetItems() {
		if it.GetServiceId() == "link_relay" {
			lrItem = it
		}
	}
	if lrItem == nil || !lrItem.GetEnabled() || !lrItem.GetEffectiveEnabled() || !lrItem.GetHasExplicitOverride() {
		t.Fatalf("expected unified link_relay readback enabled=true, got %+v", lrItem)
	}

	if _, err := client.SetLinkRelayEntitlement(ctx, &api.SetLinkRelayEntitlementRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-lr-revoke-201",
			IdempotencyKey: "idem-lr-revoke-201",
		},
		TargetActorId: "201",
		Body:          &api.SetLinkRelayEntitlementRequest{ConfirmationAccountId: "201", Enabled: false, Reason: "revoke_relay_grant"},
	}); err != nil {
		t.Fatalf("SetLinkRelayEntitlement revoke failed: %v", err)
	}
	revokedRelayGrant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "link_relay"},
	})
	if err != nil || !revokedRelayGrant.GetEnabled() {
		t.Fatalf("expected Layer-1 Remote grant still enabled after relay revoke, got resp=%+v err=%v", revokedRelayGrant, err)
	}
	if limits := revokedRelayGrant.GetLimits().AsMap(); limits["relay_data_enabled"] != false || limits["turn_enabled"] != false {
		t.Fatalf("expected relay_data_enabled=false and turn_enabled=false after link_relay revoke, got %+v", limits)
	}

	if _, err := client.SeedActiveGatewayLinkRelayEntitlements(ctx, &api.SeedActiveGatewayLinkRelayEntitlementsRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-lr-seed-all",
			IdempotencyKey: "idem-lr-seed-all",
		},
		Body: &api.SeedActiveGatewayLinkRelayEntitlementsRequest{Reason: "backfill_active_relay"},
	}); err != nil {
		t.Fatalf("SeedActiveGatewayLinkRelayEntitlements failed: %v", err)
	}
	preservedRevokeGrant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "link_relay"},
	})
	if err != nil || !preservedRevokeGrant.GetEnabled() {
		t.Fatalf("expected Layer-1 Remote grant still enabled after seed, got resp=%+v err=%v", preservedRevokeGrant, err)
	}
	if limits := preservedRevokeGrant.GetLimits().AsMap(); limits["relay_data_enabled"] != false || limits["turn_enabled"] != false {
		t.Fatalf("expected explicit revoke on 201 preserved in relay limits after seed, got %+v", limits)
	}
	peer2Grant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-peer2@example.test",
		Body:        &api.ServiceGrantRequest{Service: "link_relay"},
	})
	if err != nil || !peer2Grant.GetEnabled() || peer2Grant.GetActorId() != "202" || !verifyGrantEd25519(t, peer2Grant.GetGrantToken(), pub, "opl-link-relay", "202", "device:enroll") {
		t.Fatalf("expected seeded user 202 to mint link_relay grant, got resp=%+v err=%v", peer2Grant, err)
	}

	if _, err := client.SetServiceEntitlement(ctx, &api.SetServiceEntitlementRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-se-grant-lr-201",
			IdempotencyKey: "idem-se-grant-lr-201",
		},
		TargetActorId: "201",
		ServiceId:     "link_relay",
		Body:          &api.SetServiceEntitlementRequest{ConfirmationAccountId: "201", Enabled: true, Reason: "re_enable_via_service_ent"},
	}); err != nil {
		t.Fatalf("SetServiceEntitlement(link_relay, 201, true) failed: %v", err)
	}
	syncedRead, err := authzClient.ReadLinkRelayEntitlement(ctx, &api.ReadLinkRelayEntitlementRequest{ActorId: "201"})
	if err != nil || !syncedRead.GetLinkRelayEnabled() {
		t.Fatalf("expected ReadLinkRelayEntitlement(201) synced enabled=true, got resp=%+v err=%v", syncedRead, err)
	}
	reGranted, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body:        &api.ServiceGrantRequest{Service: "link_relay"},
	})
	if err != nil || !reGranted.GetEnabled() || !verifyGrantEd25519(t, reGranted.GetGrantToken(), pub, "opl-link-relay", "201", "device:enroll") {
		t.Fatalf("expected 201 to mint link_relay grant after SetServiceEntitlement, got resp=%+v err=%v", reGranted, err)
	}
	if _, err := client.SetServiceEntitlement(ctx, &api.SetServiceEntitlementRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-se-revoke-root-103",
			IdempotencyKey: "idem-se-revoke-root-103",
		},
		TargetActorId: "103",
		ServiceId:     "link_relay",
		Body:          &api.SetServiceEntitlementRequest{ConfirmationAccountId: "103", Enabled: false, Reason: "manual_disable_root"},
	}); err != nil {
		t.Fatalf("expected manual disable of link_relay via SetServiceEntitlement to succeed, got err=%v", err)
	}
	if _, err := client.SetServiceEntitlement(ctx, &api.SetServiceEntitlementRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId:      "req-se-restore-root-103",
			IdempotencyKey: "idem-se-restore-root-103",
		},
		TargetActorId: "103",
		ServiceId:     "link_relay",
		Body:          &api.SetServiceEntitlementRequest{ConfirmationAccountId: "103", Enabled: true, Reason: "manual_restore_root"},
	}); err != nil {
		t.Fatalf("expected manual restore of link_relay via SetServiceEntitlement to succeed, got err=%v", err)
	}
	// The operator list, customer list and grant issuance must all enforce the
	// same segment and override semantics for companion services.
	assertAdmission := func(serviceID string, want bool) {
		t.Helper()
		grant, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
			BearerToken: "gw-customer@example.test",
			Body:        &api.ServiceGrantRequest{Service: serviceID},
		})
		if (want && (err != nil || !grant.GetEnabled())) || (!want && status.Code(err) != codes.PermissionDenied) {
			t.Fatalf("%s grant enabled=%v err=%v want enabled=%v", serviceID, grant.GetEnabled(), err, want)
		}
		operatorCall := proto.Clone(listCall).(*api.CallContext)
		operatorCall.AuthorizationContextId = *issueContext(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS,
			api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM)
		operatorList, err := client.ListServiceEntitlements(ctx, &api.ListServiceEntitlementsRpcRequest{Context: operatorCall, ActorIds: []string{"201"}})
		if err != nil {
			t.Fatal(err)
		}
		customerList, err := client.ListCallerServiceEntitlements(ctx, &api.ListCallerServiceEntitlementsRpcRequest{
			Context: &api.CallContext{ActorId: "201", SessionId: proto.String(custSession), RequestId: "read-commercial-admission"},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, list := range []*api.ServiceEntitlementList{operatorList, customerList} {
			found := false
			for _, item := range list.GetItems() {
				if item.GetServiceId() == serviceID {
					found = true
					if item.GetEffectiveEnabled() != want {
						t.Fatalf("%s readback=%v want enabled=%v", serviceID, item, want)
					}
				}
			}
			if !found {
				t.Fatalf("%s missing from entitlement list", serviceID)
			}
		}
	}
	assertAdmission("standard_service", false)
	if _, err := client.SetAccountClassification(ctx, &api.SetAccountClassificationRpcRequest{
		Context: &api.CallContext{
			ActorId: "103", SessionId: proto.String(adminSession),
			Scope:     &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			RequestId: "req-classify-commercial", IdempotencyKey: "idem-classify-commercial",
		},
		TargetActorId: "201",
		Body:          &api.SetAccountClassificationRequest{ConfirmationAccountId: "201", Segment: "external_commercial", Reason: "test paid admission"},
	}); err != nil {
		t.Fatal(err)
	}
	assertAdmission("standard_service", true)
	assertAdmission("restricted_service", false)
	if _, err := client.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: "gw-admin@example.test",
		Body:        &api.ServiceGrantRequest{Service: "restricted_service"},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted bootstrap admin grant=%v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tenant.service_entitlements(actor_id,service_id,enabled,reason,updated_by)
		VALUES ('201','standard_service',false,'explicit review','103')`); err != nil {
		t.Fatal(err)
	}
	assertAdmission("standard_service", false)
	if _, err := db.ExecContext(ctx, `
		UPDATE tenant.service_entitlements SET enabled=true,expires_at=now()-interval '1 minute'
		WHERE actor_id='201' AND service_id='standard_service'`); err != nil {
		t.Fatal(err)
	}
	assertAdmission("standard_service", false)
	_ = bffToken
}

func verifyGrantEd25519(t *testing.T, token string, pub ed25519.PublicKey, wantAud, wantSub, wantScope string) bool {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims map[string]any
	if json.Unmarshal(raw, &claims) != nil {
		return false
	}
	return claims["aud"] == wantAud && claims["sub"] == wantSub && claims["scope"] == wantScope
}

const seededSessionCookie = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func seedSessionForTest(t *testing.T, db, gwDB *sql.DB, actorID, email string) string {
	t.Helper()
	_, err := gwDB.ExecContext(context.Background(), `INSERT INTO gateway.identity_mappings(id,actor_id,sub2api_user_id,external_identity_ref,verified_at) VALUES($1,$2,$3,$4,now())`, "id-"+actorID, actorID, actorID, "sub2api:user:"+actorID)
	if err != nil {
		t.Fatal(err)
	}
	rawCookie := seededSessionCookie
	ref := owneridentity.SessionReference(rawCookie)
	_, err = db.ExecContext(context.Background(), `INSERT INTO tenant.sessions(id,session_hash,actor_id,gateway_session_ref,csrf_hash,expires_at,display_name) VALUES($1,$2,$3,$1,$4,now() + interval '1 hour',$5)`, ref, rawCookie, actorID, rawCookie, email)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}
