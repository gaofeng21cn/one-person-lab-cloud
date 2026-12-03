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

type platformAdminTenantProbe struct {
	api.TenantProductServiceClient
	listReq        *api.ListOperatorAccountsRpcRequest
	entitlementReq *api.ListServiceEntitlementsRpcRequest
	listResp       *api.OperatorGatewayAccountPage
	listErr        error
	setReq         *api.SetPlatformAdminRpcRequest
	setResp        *api.PlatformAdminCommand
	setErr         error
}

func (p *platformAdminTenantProbe) ListOperatorAccounts(_ context.Context, r *api.ListOperatorAccountsRpcRequest, _ ...grpc.CallOption) (*api.OperatorGatewayAccountPage, error) {
	p.listReq = r
	if p.listErr != nil {
		return nil, p.listErr
	}
	return p.listResp, nil
}

func (p *platformAdminTenantProbe) ListServiceEntitlements(_ context.Context, r *api.ListServiceEntitlementsRpcRequest, _ ...grpc.CallOption) (*api.ServiceEntitlementList, error) {
	p.entitlementReq = r
	return &api.ServiceEntitlementList{Items: []*api.ServiceEntitlementReadback{{ActorId: "45", ServiceId: "link_relay", Enabled: true}}}, nil
}

func (p *platformAdminTenantProbe) SetPlatformAdmin(_ context.Context, r *api.SetPlatformAdminRpcRequest, _ ...grpc.CallOption) (*api.PlatformAdminCommand, error) {
	p.setReq = r
	if p.setErr != nil {
		return nil, p.setErr
	}
	if p.setResp != nil {
		return p.setResp, nil
	}
	return &api.PlatformAdminCommand{
		OperationId:          "platform-admin-op-1",
		AccountId:            r.GetTargetActorId(),
		Status:               "succeeded",
		PlatformAdminEnabled: r.GetBody().GetEnabled(),
		IsBootstrapAdmin:     false,
	}, nil
}

func TestOperatorAccountsGatewayDirectReadAndSearch(t *testing.T) {
	now := timestamppb.New(time.Date(2026, 11, 28, 2, 0, 0, 0, time.UTC))
	tenant := &platformAdminTenantProbe{
		listResp: &api.OperatorGatewayAccountPage{
			Total:    1,
			Page:     2,
			PageSize: 5,
			Summary:  &api.OperatorAccountSegmentSummary{TotalGatewayUsers: 4, UnclassifiedCount: 2, UnclassifiedWithBalanceCount: 1, InternalStaffCount: 1, OtherCount: 1},
			Items: []*api.OperatorGatewayAccount{
				{
					ActorId:                  "45",
					Segment:                  "unclassified",
					CloudAdoption:            "cloud_activated",
					Email:                    "gatewayonly@example.test",
					Status:                   "active",
					WorkspacePurchaseEnabled: false,
					PlatformAdminEnabled:     false,
					IsBootstrapAdmin:         false,
					WalletAvailable:          true,
					WalletUsdMicros:          1234000,
					UsageAvailable:           false,
					KeyCountAvailable:        true,
					KeyCount:                 3,
					GatewayUpdatedAt:         now,
				},
			},
		},
	}
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			operatorPrivilegeAction: activationPlatformDecision(operatorPrivilegeAction, api.OwnerEnum_OWNER_ENUM_CAPABILITY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", "op-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS: activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "", "list-op-1"),
		},
	}
	handler := (&Server{identity: identity, tenant: tenant}).Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/v2/operator/accounts?page=2&pageSize=5&search=gatewayonly&segment=unclassified", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if tenant.listReq == nil || tenant.listReq.GetPage() != 2 || tenant.listReq.GetPageSize() != 5 || tenant.listReq.GetSearch() != "gatewayonly" || tenant.listReq.GetSegment() != "unclassified" {
		t.Fatalf("unexpected owner request: %+v", tenant.listReq)
	}
	if call := tenant.entitlementReq.GetContext(); !proto.Equal(call, tenant.listReq.GetContext()) ||
		call.GetAuthorizationContextId() != "list-op-1" || call.GetScope().GetPlatform() == nil ||
		len(tenant.entitlementReq.GetActorIds()) != 1 || tenant.entitlementReq.GetActorIds()[0] != "45" {
		t.Fatalf("list and entitlement authorizations must match: list=%v entitlement=%v", tenant.listReq, tenant.entitlementReq)
	}
	var env struct {
		Source string `json:"source"`
		Status string `json:"status"`
		Data   struct {
			Total    int64 `json:"total"`
			Page     int   `json:"page"`
			PageSize int   `json:"pageSize"`
			Summary  struct {
				TotalGatewayUsers            int64 `json:"totalGatewayUsers"`
				UnclassifiedWithBalanceCount int64 `json:"unclassifiedWithBalanceCount"`
				OtherCount                   int64 `json:"otherCount"`
			} `json:"summary"`
			Items []struct {
				Segment              string `json:"segment"`
				CloudAdoption        string `json:"cloudAdoption"`
				AccountID            string `json:"accountId"`
				ConsoleUserID        string `json:"consoleUserId"`
				Role                 string `json:"role"`
				Sub2APIUserID        string `json:"sub2apiUserId"`
				PlatformAdminEnabled bool   `json:"platformAdminEnabled"`
				IsBootstrapAdmin     bool   `json:"isBootstrapAdmin"`
				ServiceEntitlements  []struct {
					ServiceID string `json:"serviceId"`
					Enabled   bool   `json:"enabled"`
				} `json:"serviceEntitlements"`
				Wallet struct {
					Available bool `json:"available"`
					Data      struct {
						UsdMicros string `json:"usdMicros"`
					} `json:"data"`
				} `json:"wallet"`
				Usage struct {
					Available bool `json:"available"`
				} `json:"usage"`
				KeyCount struct {
					Available bool `json:"available"`
					Data      int  `json:"data"`
				} `json:"keyCount"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Source != "tenant+sub2api" || len(env.Data.Items) != 1 {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	got := env.Data.Items[0]
	if got.Segment != "unclassified" || got.CloudAdoption != "cloud_activated" ||
		env.Data.Summary.TotalGatewayUsers != 4 || env.Data.Summary.UnclassifiedWithBalanceCount != 1 || env.Data.Summary.OtherCount != 1 {
		t.Fatalf("classification projection or summary missing: %+v", env)
	}
	if got.AccountID != "45" || got.Sub2APIUserID != "45" || got.ConsoleUserID != "" || got.Role != "user" || !got.Wallet.Available || got.Wallet.Data.UsdMicros != "1234000" || got.Usage.Available || !got.KeyCount.Available || got.KeyCount.Data != 3 {
		t.Fatalf("unexpected gateway-only item projection: %+v", got)
	}

	if len(got.ServiceEntitlements) != 1 || got.ServiceEntitlements[0].ServiceID != "link_relay" || !got.ServiceEntitlements[0].Enabled {
		t.Fatalf("missing service entitlement projection: %+v", got.ServiceEntitlements)
	}

	// Nil tenant owner fails closed even without legacy control-plane operator configured.
	unconfigured := (&Server{identity: identity}).Handler()
	unconfRec := httptest.NewRecorder()
	unconfigured.ServeHTTP(unconfRec, req)
	if unconfRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when tenant is nil, got %d body=%s", unconfRec.Code, unconfRec.Body.String())
	}
}

func TestOperatorPlatformAdminWriteRoute(t *testing.T) {
	tenant := &platformAdminTenantProbe{}
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", TenantId: proto.String("tenant-1"), CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETPLATFORMADMIN: activationPlatformDecision(
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETPLATFORMADMIN,
				api.OwnerEnum_OWNER_ENUM_TENANT,
				api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
				"45",
				"admin-auth-1",
			),
		},
	}
	handler := (&Server{identity: identity, tenant: tenant}).Handler()

	req := httptest.NewRequest(http.MethodPost, "/api/v2/operator/accounts/45/platform-admin",
		strings.NewReader(`{"confirmationAccountId":"45","enabled":true,"reason":"operator_requested"}`))
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", "csrf-admin")
	req.Header.Set("Idempotency-Key", "admin-key-1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OperationID          string `json:"operationId"`
		AccountID            string `json:"accountId"`
		Status               string `json:"status"`
		PlatformAdminEnabled bool   `json:"platformAdminEnabled"`
		IsBootstrapAdmin     bool   `json:"isBootstrapAdmin"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OperationID != "platform-admin-op-1" || resp.AccountID != "45" || !resp.PlatformAdminEnabled || resp.IsBootstrapAdmin {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if tenant.setReq == nil || tenant.setReq.GetTargetActorId() != "45" || tenant.setReq.GetContext().GetScope().GetPlatform() == nil {
		t.Fatalf("unexpected owner request: %+v", tenant.setReq)
	}

	// FailedPrecondition from owner (e.g. self-revocation / last-admin) maps to 422.
	tenant.setErr = status.Error(codes.FailedPrecondition, "cannot revoke the last platform administrator")
	preReq := httptest.NewRequest(http.MethodPost, "/api/v2/operator/accounts/45/platform-admin",
		strings.NewReader(`{"confirmationAccountId":"45","enabled":false,"reason":"operator_requested"}`))
	preReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	preReq.Header.Set("Content-Type", "application/json")
	preReq.Header.Set("X-CSRF-Token", "csrf-admin")
	preReq.Header.Set("Idempotency-Key", "admin-key-2")
	preRec := httptest.NewRecorder()
	handler.ServeHTTP(preRec, preReq)
	if preRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on FailedPrecondition, got %d body=%s", preRec.Code, preRec.Body.String())
	}
}

func TestOperatorAccountsWalletBindingProjection(t *testing.T) {
	now := timestamppb.New(time.Date(2026, 11, 28, 2, 0, 0, 0, time.UTC))
	tenant := &platformAdminTenantProbe{
		listResp: &api.OperatorGatewayAccountPage{
			Total:    2,
			Page:     1,
			PageSize: 20,
			Items: []*api.OperatorGatewayAccount{
				{
					ActorId:             "45",
					Email:               "bound@example.test",
					Status:              "active",
					TenantId:            proto.String("tenant-45"),
					WalletBindingActive: true,
					GatewayUpdatedAt:    now,
				},
				{
					ActorId:             "46",
					Email:               "unbound@example.test",
					Status:              "active",
					WalletBindingActive: false,
					GatewayUpdatedAt:    now,
				},
			},
		},
	}
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			operatorPrivilegeAction: activationPlatformDecision(operatorPrivilegeAction, api.OwnerEnum_OWNER_ENUM_CAPABILITY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", "op-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS: activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "", "list-op-1"),
		},
	}
	handler := (&Server{identity: identity, tenant: tenant}).Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/v2/operator/accounts", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Items) != 2 {
		t.Fatalf("unexpected items: %+v", env.Data.Items)
	}
	if env.Data.Items[0]["tenantId"] != "tenant-45" || env.Data.Items[0]["walletBindingActive"] != true {
		t.Fatalf("expected active binding on item 0, got %+v", env.Data.Items[0])
	}
	if _, hasTenantID := env.Data.Items[1]["tenantId"]; hasTenantID || env.Data.Items[1]["walletBindingActive"] != false {
		t.Fatalf("expected omitted tenantId and false walletBindingActive on item 1, got %+v", env.Data.Items[1])
	}
}
