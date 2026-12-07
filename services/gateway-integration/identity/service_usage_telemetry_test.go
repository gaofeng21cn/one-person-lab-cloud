package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

func TestServiceUsageBucketDateAsiaShanghai(t *testing.T) {
	// 2026-12-06 15:59:59 UTC == 2026-12-06 23:59:59 Asia/Shanghai
	beforeMidnightCST := time.Date(2026, 12, 6, 15, 59, 59, 0, time.UTC)
	if got := serviceUsageBucketDate(beforeMidnightCST); got != "2026-12-06" {
		t.Fatalf("serviceUsageBucketDate(%v) = %q, want 2026-12-06", beforeMidnightCST, got)
	}
	// 2026-12-06 16:00:01 UTC == 2026-12-07 00:00:01 Asia/Shanghai
	afterMidnightCST := time.Date(2026, 12, 6, 16, 0, 1, 0, time.UTC)
	if got := serviceUsageBucketDate(afterMidnightCST); got != "2026-12-07" {
		t.Fatalf("serviceUsageBucketDate(%v) = %q, want 2026-12-07", afterMidnightCST, got)
	}
}

func TestServiceUsageTelemetryHooksFailOpen(t *testing.T) {
	svc, backend, _ := testPlatformAdminRuntimeSetup(t)

	_, grantPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewGrantSigner(
		base64.RawURLEncoding.EncodeToString(grantPriv.Seed()),
		"grant-telemetry-k1",
		"https://cloud.example.test",
		"",
		2*time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	svc.ConfigureServiceGrants(svc.serviceCatalog, signer)

	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	for _, id := range []int64{1001, 1004} {
		backend.PutSubject(MemoryOIDCSubject{
			Profile: OIDCSubjectProfile{ActorID: id, Email: fmt.Sprintf("actor-%d@example.test", id)},
			Active:  true,
		})
		backend.SetEntitlement(id, "mailx_web", MemoryOIDCEntitlement{Enabled: true, Role: "user"})
	}
	backend.PutSession("sess-1001", 1001)
	backend.PutSession("sess-1004", 1004)

	// Configure mcp-oauth (bound to mailx_web) for 1001 login + refresh, and 1004 login + grant issue
	verifier := strings.Repeat("pkce-telemetry-verifier-", 3)
	challenge := pkceS256Challenge(verifier)
	sess1001 := "sess-1001"
	auth1001, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &sess1001,
		ClientId:            "mcp-oauth",
		RedirectUri:         "https://mcp.example.test/oauth/callback",
		ResponseType:        "code",
		Scope:               "openid profile email offline_access",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || !auth1001.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest 1001 failed: %+v %v", auth1001, err)
	}
	tok1001, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         auth1001.GetCode(),
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RedirectUri:  "https://mcp.example.test/oauth/callback",
		CodeVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeOIDCCode(authorization_code) 1001 failed: %v", err)
	}
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "refresh_token",
		ClientId:     "mcp-oauth",
		ClientSecret: "mcp-oauth-secret",
		RefreshToken: tok1001.GetRefreshToken(),
	}); err != nil {
		t.Fatalf("ExchangeOIDCCode(refresh_token) 1001 failed: %v", err)
	}
	// IssueServiceGrant for 1001 on mailx_web using OIDC access token
	if _, err := svc.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: tok1001.GetAccessToken(),
		Body:        &api.ServiceGrantRequest{Service: "mailx_web"},
	}); err != nil {
		t.Fatalf("IssueServiceGrant 1001 failed: %v", err)
	}

	// Actor 1004 logs in once, then gets entitlement revoked
	sess1004 := "sess-1004"
	auth1004, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
		SessionId:           &sess1004,
		ClientId:            "mailx-web",
		RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
		ResponseType:        "code",
		Scope:               "openid profile email",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	if err != nil || !auth1004.GetAllowed() {
		t.Fatalf("AuthorizeOIDCRequest 1004 failed: %+v %v", auth1004, err)
	}
	if _, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    "authorization_code",
		Code:         auth1004.GetCode(),
		ClientId:     "mailx-web",
		ClientSecret: "super-secret-mailx-client",
		RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
		CodeVerifier: verifier,
	}); err != nil {
		t.Fatalf("ExchangeOIDCCode 1004 failed: %v", err)
	}
	svc.FlushServiceUsageTelemetry(ctx)

	// Revoke 1004 so 1004 is active-in-window but NOT currently entitled!
	backend.SetEntitlement(1004, "mailx_web", MemoryOIDCEntitlement{Enabled: false})

	// 3. Verify Fail-Open when flush fails: IssueServiceGrant still succeeds!
	svc.serviceTelemetry.mu.Lock()
	svc.serviceTelemetry.flushDBHook = func(_ context.Context, _ []serviceUsageBatchRow) error {
		return errors.New("simulated database outage")
	}
	svc.serviceTelemetry.mu.Unlock()
	if _, err := svc.IssueServiceGrant(ctx, &api.IssueServiceGrantRpcRequest{
		BearerToken: tok1001.GetAccessToken(),
		Body:        &api.ServiceGrantRequest{Service: "mailx_web"},
	}); err != nil {
		t.Fatalf("IssueServiceGrant must remain fail-open on telemetry error: %v", err)
	}
	svc.FlushServiceUsageTelemetry(ctx) // drops the failed batch without panic/error
	svc.serviceTelemetry.mu.Lock()
	svc.serviceTelemetry.flushDBHook = nil
	svc.serviceTelemetry.mu.Unlock()

	startDate, endDate := serviceUsageWindowBounds(time.Now().UTC(), 30)
	usage, err := svc.queryAggregatedServiceUsageWindow(ctx, startDate, endDate, "mailx_web", nil)
	if err != nil {
		t.Fatal(err)
	}
	byActor := usage["mailx_web"]
	if len(byActor) != 2 || byActor["1001"].authEvents() != 3 || byActor["1004"].authEvents() != 1 {
		t.Fatalf("unexpected recorded usage after failed flush: %+v", byActor)
	}
}
