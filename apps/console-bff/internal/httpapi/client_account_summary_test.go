package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

type accountSummaryTenantProbe struct {
	api.TenantProductServiceClient
	userResp  *api.OIDCUserInfoResponse
	userErr   error
	grantResp *api.ServiceGrantResponse
	grantErr  error
}

func (p *accountSummaryTenantProbe) GetOIDCUserInfo(_ context.Context, _ *api.GetOIDCUserInfoRpcRequest, _ ...grpc.CallOption) (*api.OIDCUserInfoResponse, error) {
	if p.userErr != nil {
		return nil, p.userErr
	}
	if p.userResp != nil {
		return p.userResp, nil
	}
	limits, _ := structpb.NewStruct(map[string]any{"max_devices": 8})
	return &api.OIDCUserInfoResponse{
		Sub:               "1042",
		Email:             "alice@example.test",
		EmailVerified:     true,
		Name:              "Alice",
		PreferredUsername: "alice",
		OplRole:           "user",
		OplLimits:         limits,
	}, nil
}

func (p *accountSummaryTenantProbe) IssueServiceGrant(_ context.Context, r *api.IssueServiceGrantRpcRequest, _ ...grpc.CallOption) (*api.ServiceGrantResponse, error) {
	if p.grantErr != nil {
		return nil, p.grantErr
	}
	if p.grantResp != nil {
		return p.grantResp, nil
	}
	limits, _ := structpb.NewStruct(map[string]any{"relay_data_enabled": true, "turn_enabled": true})
	return &api.ServiceGrantResponse{
		ActorId:    "1042",
		Email:      "alice@example.test",
		Service:    r.GetBody().GetService(),
		Enabled:    true,
		Origin:     "https://link.medopl.com",
		GrantToken: "hdr.payload.sig",
		ExpiresAt:  timestamppb.New(time.Unix(1795834920, 0).UTC()),
		Role:       "user",
		Limits:     limits,
	}, nil
}

func TestClientAccountSummaryRoute(t *testing.T) {
	probe := &accountSummaryTenantProbe{}
	handler := (&Server{
		identity: &fakeIdentity{},
		tenant:   probe,
		getenv: func(key string) string {
			if key == "OPL_PUBLIC_URL" {
				return "https://cloud.medopl.com"
			}
			return ""
		},
	}).Handler()

	// 1. Browser session cookie is rejected on OIDC Bearer summary route.
	cookieReq := httptest.NewRequest(http.MethodGet, "/api/v2/client/account-summary", nil)
	cookieReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "browser-sess"})
	cookieReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	cookieRec := httptest.NewRecorder()
	handler.ServeHTTP(cookieRec, cookieReq)
	if cookieRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when browser cookie is present, got %d", cookieRec.Code)
	}

	// 2. Missing bearer or query parameter is rejected.
	noAuthReq := httptest.NewRequest(http.MethodGet, "/api/v2/client/account-summary", nil)
	noAuthRec := httptest.NewRecorder()
	handler.ServeHTTP(noAuthRec, noAuthReq)
	if noAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer, got %d", noAuthRec.Code)
	}

	queryReq := httptest.NewRequest(http.MethodGet, "/api/v2/client/account-summary?foo=1", nil)
	queryReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	queryRec := httptest.NewRecorder()
	handler.ServeHTTP(queryRec, queryReq)
	if queryRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on query params, got %d", queryRec.Code)
	}

	// 3. Valid OIDC Bearer returns identity, origins, and entitlements.
	okReq := httptest.NewRequest(http.MethodGet, "/api/v2/client/account-summary", nil)
	okReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || okRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200 no-store, got status=%d cc=%q body=%s", okRec.Code, okRec.Header().Get("Cache-Control"), okRec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(okRec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	account := payload["account"].(map[string]any)
	origins := payload["origins"].(map[string]any)
	entitlements := payload["entitlements"].(map[string]any)
	linkRelay := entitlements["linkRelay"].(map[string]any)
	if account["actorId"] != "1042" || account["email"] != "alice@example.test" ||
		origins["link"] != "https://link.medopl.com" || origins["cloud"] != "https://cloud.medopl.com" ||
		linkRelay["available"] != true || linkRelay["enabled"] != true {
		t.Fatalf("unexpected account summary payload: %+v", payload)
	}

	// 4. Denied service grant degrades cleanly to enabled=false without failing summary.
	probe.grantErr = status.Error(codes.PermissionDenied, "service_not_entitled")
	deniedReq := httptest.NewRequest(http.MethodGet, "/api/v2/client/account-summary", nil)
	deniedReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	deniedRec := httptest.NewRecorder()
	handler.ServeHTTP(deniedRec, deniedReq)
	if deniedRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PermissionDenied service grant, got %d", deniedRec.Code)
	}
	var deniedPayload map[string]any
	_ = json.Unmarshal(deniedRec.Body.Bytes(), &deniedPayload)
	deniedRelay := deniedPayload["entitlements"].(map[string]any)["linkRelay"].(map[string]any)
	if deniedRelay["available"] != true || deniedRelay["enabled"] != false {
		t.Fatalf("expected enabled=false linkRelay, got %+v", deniedRelay)
	}

	// 5. Unavailable grant issuer fails open (available=false) rather than breaking summary.
	probe.grantErr = status.Error(codes.FailedPrecondition, "service grant issuer is not configured")
	unavailReq := httptest.NewRequest(http.MethodGet, "/api/v2/client/account-summary", nil)
	unavailReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	unavailRec := httptest.NewRecorder()
	handler.ServeHTTP(unavailRec, unavailReq)
	if unavailRec.Code != http.StatusOK {
		t.Fatalf("expected 200 fail-open when grant issuer unavailable, got %d", unavailRec.Code)
	}
}
