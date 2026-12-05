package httpapi

import (
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// registerAdminTenantRoutes serves the administrator's tenant reads.
//
// A suspended customer account is a Tenant, and the administrator can only act
// on a Tenant it can name. The Tenant owner owns the read; the BFF only
// carries the platform administrator's request over the typed client and
// publishes the owner's answer.
func (s *Server) registerAdminTenantRoutes(mux routeRegistrar) {
	s.publisherRoute(mux, "GET /api/v2/admin/tenants", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if s.tenant == nil {
			return nil, status.Error(codes.Unavailable, "tenant owner is not configured")
		}
		return s.tenant.ListTenants(r.Context(), &api.ListTenantsRpcRequest{Context: c, QueryCursor: optionalQuery(r, "cursor"), QueryLimit: optionalLimit(r)})
	})
	s.publisherRoute(mux, "GET /api/v2/admin/tenants/{tenantId}", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETADMINTENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "tenantId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if s.tenant == nil {
			return nil, status.Error(codes.Unavailable, "tenant owner is not configured")
		}
		return s.tenant.GetAdminTenant(r.Context(), &api.GetAdminTenantRpcRequest{Context: c, TenantId: r.PathValue("tenantId")})
	})
}
