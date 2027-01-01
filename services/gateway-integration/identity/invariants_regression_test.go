package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestAdjustBalanceHTTP408IsUnknownNotRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/login":
			_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"admin-token","expires_in":3600,"user":{"id":1,"email":"admin@example.test","role":"admin","status":"active"}}}`))
		case "/api/v1/admin/settings":
			_, _ = w.Write([]byte(`{"code":0,"data":{"affiliate_enabled":false,"affiliate_admin_recharge_enabled":false}}`))
		case "/api/v1/admin/users/7/balance":
			w.WriteHeader(http.StatusRequestTimeout)
			_, _ = w.Write([]byte(`{"code":408,"message":"timeout"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gw, err := NewGatewayWithDirectory(srv.URL, &GatewayDirectory{
		Email:    "admin@example.test",
		Password: "secret-password",
	})
	if err != nil {
		t.Fatal(err)
	}
	err = gw.AdjustBalance(context.Background(), 7, "code-408", 1_000_000, "add")
	if !errors.Is(err, ErrGatewayChargeUnknown) {
		t.Fatalf("HTTP 408 AdjustBalance err=%v, want ErrGatewayChargeUnknown", err)
	}
}

func TestAuthenticatePushDeviceBearerEnforcesOIDCClientAndAdmission(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	ctx := context.Background()
	now := time.Now().UTC()

	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{ActorID: 55, Email: "alice@example.test"},
		Active:  true,
	})
	backend.SetEntitlement(55, "link_relay", MemoryOIDCEntitlement{Enabled: true, Role: "user"})
	rawToken := "oidc-push-test-token-value-123456"
	if err := backend.SaveAccessToken(ctx, OIDCAccessTokenRecord{
		TokenHash: hash(rawToken),
		ClientID:  "opl-link-client",
		ActorID:   55,
		Scope:     "openid email",
		SessionID: "sess-55",
		ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	svc.oidcProvider.clients["opl-link-client"] = OIDCClientConfig{
		ClientID:  "opl-link-client",
		ServiceID: "link_relay",
		Scopes:    []string{"openid", "email"},
	}

	actorID, sessID, err := svc.authenticatePushDeviceBearer(ctx, rawToken, now)
	if err != nil || actorID != "55" || sessID != "sess-55" {
		t.Fatalf("expected active client+admission to pass, got actor=%q sess=%q err=%v", actorID, sessID, err)
	}

	// Revoking service admission must fail closed on push device write auth too.
	backend.SetEntitlement(55, "link_relay", MemoryOIDCEntitlement{Enabled: false})
	if _, _, err := svc.authenticatePushDeviceBearer(ctx, rawToken, now); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("denied service admission err=%v, want Unauthenticated", err)
	}

	// Deactivating OIDC client must also fail closed.
	backend.SetEntitlement(55, "link_relay", MemoryOIDCEntitlement{Enabled: true, Role: "user"})
	delete(svc.oidcProvider.clients, "opl-link-client")
	if _, _, err := svc.authenticatePushDeviceBearer(ctx, rawToken, now); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("inactive OIDC client err=%v, want Unauthenticated", err)
	}
}

func TestOIDCSessionRevocationCascadesToAccessAndRefreshTokens(t *testing.T) {
	_, backend, _ := testOIDCServiceSetup(t)
	ctx := context.Background()
	now := time.Now().UTC()
	p := &OIDCProvider{backend: backend}
	client := OIDCClientConfig{ClientID: "c1", Scopes: []string{"openid", "offline_access"}}

	accessRaw, err := p.issueOIDCAccessToken(ctx, now, client, 77, "openid offline_access", "sess-77")
	if err != nil {
		t.Fatal(err)
	}
	refreshRaw, err := p.issueOIDCRefreshToken(ctx, now, client, 77, "openid offline_access", "", "sess-77")
	if err != nil {
		t.Fatal(err)
	}
	otherAccess, err := p.issueOIDCAccessToken(ctx, now, client, 77, "openid", "sess-other")
	if err != nil {
		t.Fatal(err)
	}

	backend.RevokeSessionAuthCodes(ctx, "sess-77", now)

	if _, found, err := backend.LookupAccessToken(ctx, hash(accessRaw), now); err != nil || found {
		t.Fatalf("session access token should be revoked: found=%v err=%v", found, err)
	}
	if _, found, err := backend.ConsumeRefreshToken(ctx, hash(refreshRaw), now); err != nil || found {
		t.Fatalf("session refresh token should be revoked: found=%v err=%v", found, err)
	}
	if rec, found, err := backend.LookupAccessToken(ctx, hash(otherAccess), now); err != nil || !found || !strings.EqualFold(rec.SessionID, "sess-other") {
		t.Fatalf("unrelated session access token must stay active: rec=%+v found=%v err=%v", rec, found, err)
	}
}
