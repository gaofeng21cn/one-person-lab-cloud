package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// adminTenantProbe is the Tenant owner's typed read surface as the BFF reaches
// it. It records what the route forwarded so a test can prove the route asked
// the owner for the Tenant the caller named.
type adminTenantProbe struct {
	api.TenantProductServiceClient
	listed *api.ListTenantsRpcRequest
	read   *api.GetAdminTenantRpcRequest
	page   *api.TenantPage
	tenant *api.Tenant
	err    error
}

func (p *adminTenantProbe) ListTenants(_ context.Context, r *api.ListTenantsRpcRequest, _ ...grpc.CallOption) (*api.TenantPage, error) {
	p.listed = r
	if p.err != nil {
		return nil, p.err
	}
	if p.page != nil {
		return p.page, nil
	}
	return &api.TenantPage{}, nil
}

func (p *adminTenantProbe) GetAdminTenant(_ context.Context, r *api.GetAdminTenantRpcRequest, _ ...grpc.CallOption) (*api.Tenant, error) {
	p.read = r
	if p.err != nil {
		return nil, p.err
	}
	if p.tenant != nil {
		return p.tenant, nil
	}
	return &api.Tenant{
		Id:                 r.GetTenantId(),
		Name:               "Alpha customer",
		Status:             api.TenantStatusEnum_TENANT_STATUS_ENUM_ACTIVE,
		AssetCustodyStatus: api.TenantAssetCustodyStatusEnum_TENANT_ASSET_CUSTODY_STATUS_ENUM_TENANT_OWNED,
		CreatedAt:          timestamppb.Now(),
		UpdatedAt:          timestamppb.Now(),
	}, nil
}

// adminTenantIdentity is a platform administrator session for one tenant read
// action. The decision is scoped to the platform and names the Tenant the
// action reads, because the route authorizes the exact resource it asks for.
func adminTenantIdentity(action api.AuthorizationActionEnum, tenantID string) *fakeIdentity {
	identity := platformIdentity(action)
	identity.decision.AudienceOwner = api.OwnerEnum_OWNER_ENUM_TENANT
	resource := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT}
	if tenantID != "" {
		resource.Id = proto.String(tenantID)
	}
	identity.decision.Resource = resource
	identity.decision.AuthorizationContextId = proto.String("fresh-admin-tenant-authority")
	return identity
}

func adminTenantRequest(path string) *http.Request {
	request := adminSessionRequest(http.MethodGet, path)
	request.Header.Set("x-opl-request-id", "req-admin-tenant-1")
	return request
}

// TestAdminTenantListRouteUsesTenantOwnerAndPlatformScope proves the published
// tenant list reaches the Tenant owner over the production client, with the
// operator's own platform scope and the page the caller asked for.
func TestAdminTenantListRouteUsesTenantOwnerAndPlatformScope(t *testing.T) {
	probe := &adminTenantProbe{page: &api.TenantPage{
		Items: []*api.Tenant{{
			Id:                 "tenant-alpha",
			Name:               "Alpha customer",
			Status:             api.TenantStatusEnum_TENANT_STATUS_ENUM_ACTIVE,
			AssetCustodyStatus: api.TenantAssetCustodyStatusEnum_TENANT_ASSET_CUSTODY_STATUS_ENUM_TENANT_OWNED,
			CreatedAt:          timestamppb.Now(),
			UpdatedAt:          timestamppb.Now(),
		}},
		NextCursor: proto.String("tenant-alpha"),
	}}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	handler := NewServer(reader, adminTenantIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTS, "")).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, adminTenantRequest("/api/v2/admin/tenants?cursor=tenant-0&limit=25"))
	if response.Code != http.StatusOK {
		t.Fatalf("tenant list status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"id":"tenant-alpha"`) {
		t.Fatalf("the tenant list omitted the owner's tenant: %s", response.Body.String())
	}
	if probe.listed == nil {
		t.Fatal("ListTenants owner was not called")
	}
	if probe.listed.GetQueryCursor() != "tenant-0" || probe.listed.GetQueryLimit() != 25 {
		t.Fatalf("the page the caller asked for was not forwarded: %v", probe.listed)
	}
	call := probe.listed.GetContext()
	if call.GetActorId() != "admin-1" || call.GetSessionId() != owneridentity.SessionReference("session-admin") {
		t.Fatalf("authenticated caller was not preserved: %v", call)
	}
	if call.GetScope().GetPlatform() == nil || call.GetScope().GetTenant() != nil {
		t.Fatalf("admin route did not send platform scope: %v", call.GetScope())
	}
	if call.GetRequestId() != "req-admin-tenant-1" {
		t.Fatalf("the request id was not preserved: %v", call)
	}
}

// TestAdminTenantReadRouteUsesTenantOwnerAndPlatformScope proves the published
// single tenant read reaches the Tenant owner with the Tenant the path names.
func TestAdminTenantReadRouteUsesTenantOwnerAndPlatformScope(t *testing.T) {
	probe := &adminTenantProbe{}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	handler := NewServer(reader, adminTenantIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETADMINTENANT, "tenant-alpha")).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, adminTenantRequest("/api/v2/admin/tenants/tenant-alpha"))
	if response.Code != http.StatusOK {
		t.Fatalf("tenant read status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"id":"tenant-alpha"`) {
		t.Fatalf("the tenant read omitted the owner's tenant: %s", response.Body.String())
	}
	if probe.read == nil {
		t.Fatal("GetAdminTenant owner was not called")
	}
	if probe.read.GetTenantId() != "tenant-alpha" {
		t.Fatalf("the owner received another tenant: %q", probe.read.GetTenantId())
	}
	call := probe.read.GetContext()
	if call.GetScope().GetPlatform() == nil || call.GetScope().GetTenant() != nil {
		t.Fatalf("admin route did not send platform scope: %v", call.GetScope())
	}
}

// TestAdminTenantRoutesRefuseAnUnauthorizedCaller proves a caller the identity
// owner did not allow never reaches the Tenant owner.
func TestAdminTenantRoutesRefuseAnUnauthorizedCaller(t *testing.T) {
	for name, route := range map[string]struct {
		path   string
		action api.AuthorizationActionEnum
	}{
		"list": {path: "/api/v2/admin/tenants", action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTS},
		"read": {path: "/api/v2/admin/tenants/tenant-alpha", action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETADMINTENANT},
	} {
		t.Run(name, func(t *testing.T) {
			probe := &adminTenantProbe{}
			reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
			identity := adminTenantIdentity(route.action, "")
			identity.decision.Result = api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED
			handler := NewServer(reader, identity).Handler()

			response := httptest.NewRecorder()
			handler.ServeHTTP(response, adminTenantRequest(route.path))
			if response.Code != http.StatusForbidden {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			if probe.listed != nil || probe.read != nil {
				t.Fatal("a denied caller reached the Tenant owner")
			}
		})
	}
}

// TestAdminTenantRoutesRefuseAMissingSession proves the routes serve no owner
// fact to a caller without a live session.
func TestAdminTenantRoutesRefuseAMissingSession(t *testing.T) {
	probe := &adminTenantProbe{}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	handler := NewServer(reader, adminTenantIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTS, "")).Handler()

	request := httptest.NewRequest(http.MethodGet, "/api/v2/admin/tenants", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if probe.listed != nil {
		t.Fatal("a sessionless caller reached the Tenant owner")
	}
}

// TestAdminTenantReadRoutePublishesTheOwnerRefusal proves the owner's own
// refusal keeps its canonical status and the contract's error envelope, rather
// than being masked as a bad gateway.
func TestAdminTenantReadRoutePublishesTheOwnerRefusal(t *testing.T) {
	probe := &adminTenantProbe{err: status.Error(codes.NotFound, "tenant not found")}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	handler := NewServer(reader, adminTenantIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETADMINTENANT, "tenant-absent")).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, adminTenantRequest("/api/v2/admin/tenants/tenant-absent"))
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"code":"NOT_FOUND"`) {
		t.Fatalf("the error envelope carries no canonical code: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"requestId":"req-admin-tenant-1"`) {
		t.Fatalf("the error envelope carries no request id: %s", response.Body.String())
	}
}
