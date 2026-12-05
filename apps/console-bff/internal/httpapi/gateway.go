package httpapi

import (
	"net/http"
	"net/url"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func parseTransactionPageParams(r *http.Request) (*string, *int32, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, nil, status.Error(codes.InvalidArgument, "invalid query parameters")
	}
	if len(query["cursor"]) > 1 || len(query["limit"]) > 1 {
		return nil, nil, status.Error(codes.InvalidArgument, "pagination parameters must not repeat")
	}
	var limit *int32
	if values, present := query["limit"]; present {
		value, err := strconv.ParseInt(values[0], 10, 32)
		if err != nil || value < 1 || value > 100 {
			return nil, nil, status.Error(codes.InvalidArgument, "limit must be between 1 and 100")
		}
		limit = proto.Int32(int32(value))
	}
	return optionalQuery(r, "cursor"), limit, nil
}

// registerGatewayRoutes exposes the Gateway Integration product reads the Console
// launch journey consumes. The BFF holds no wallet or model state of its own; the
// Gateway owner performs authorization and returns its own live readback.
func (s *Server) registerGatewayRoutes(mux routeRegistrar, gateway api.GatewayProductServiceClient) {
	s.registerPersonalGatewayKeyRoutes(mux, gateway)
	s.registerGatewayTransactionRoutes(mux, gateway)
	s.registerCoreGatewayWalletRoutes(mux, gateway)
	s.registerGatewayUsageSummaryRoute(mux, gateway)
}

func (s *Server) registerGatewayTransactionRoutes(mux routeRegistrar, gateway api.GatewayProductServiceClient) {
	s.publisherRoute(mux, "GET /api/v2/workspaces/{workspaceId}/transactions/trend", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACETRANSACTIONTREND, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, "workspaceId", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		return gateway.GetWorkspaceTransactionTrend(r.Context(), &api.GetWorkspaceTransactionTrendRpcRequest{Context: c, WorkspaceId: r.PathValue("workspaceId")})
	})
	s.publisherRoute(mux, "GET /api/v2/workspaces/{workspaceId}/transactions", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWORKSPACETRANSACTIONS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, "workspaceId", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		cursor, limit, err := parseTransactionPageParams(r)
		if err != nil {
			return nil, err
		}
		return gateway.ListWorkspaceTransactions(r.Context(), &api.ListWorkspaceTransactionsRpcRequest{
			Context: c, WorkspaceId: r.PathValue("workspaceId"), QueryCursor: cursor, QueryLimit: limit,
		})
	})
	s.publisherRoute(mux, "GET /api/v2/tenant/transactions/trend", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTTRANSACTIONTREND, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if gateway == nil {
			return nil, status.Error(codes.Unavailable, "gateway owner is not configured")
		}
		return gateway.GetTenantTransactionTrend(r.Context(), &api.GetTenantTransactionTrendRpcRequest{Context: c})
	})
	s.publisherRoute(mux, "GET /api/v2/tenant/transactions", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTTRANSACTIONS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if gateway == nil {
			return nil, status.Error(codes.Unavailable, "gateway owner is not configured")
		}
		cursor, limit, err := parseTransactionPageParams(r)
		if err != nil {
			return nil, err
		}
		return gateway.ListTenantTransactions(r.Context(), &api.ListTenantTransactionsRpcRequest{
			Context: c, QueryCursor: cursor, QueryLimit: limit,
		})
	})
}

func (s *Server) registerCoreGatewayWalletRoutes(mux routeRegistrar, gateway api.GatewayProductServiceClient) {
	mux.HandleFunc("GET /api/v2/auth/external-bindings", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if s.gatewayCoordination == nil {
			writePublisherError(w, r, 503, "owner_unconfigured", "gateway coordination owner is not configured")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		out, err := s.gatewayCoordination.GetSelfUserExternalBinding(ctx, &api.GetSelfUserExternalBindingRequest{Context: clients.CallContext(ctx)})
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		if out == nil || out.GetActorId() != caller.Session.GetActorId() {
			writePublisherError(w, r, 502, "invalid_owner_response", "gateway binding actor differs from the authenticated User")
			return
		}
		authJSON(w, r, out)
	})
	s.publisherRoute(mux, "GET /api/v2/wallet", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWALLET, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if gateway == nil {
			return nil, status.Error(codes.Unavailable, "gateway owner is not configured")
		}
		return gateway.GetWallet(r.Context(), &api.GetWalletRpcRequest{Context: c})
	})
	s.publisherRoute(mux, "GET /api/v2/tenant/wallet", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTWALLET, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		// The Tenant's paying account is a different fact from the caller's
		// personal wallet: a purchase gate must compare the price against the
		// balance that will actually be debited.
		if gateway == nil {
			return nil, status.Error(codes.Unavailable, "gateway owner is not configured")
		}
		return gateway.GetTenantWallet(r.Context(), &api.GetTenantWalletRpcRequest{Context: c})
	})
}

func (s *Server) registerGatewayUsageSummaryRoute(mux routeRegistrar, gateway api.GatewayProductServiceClient) {
	s.publisherRoute(mux, "GET /api/v2/usage/summary", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETUSAGESUMMARY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if gateway == nil {
			return nil, status.Error(codes.Unavailable, "gateway owner is not configured")
		}
		return gateway.GetUsageSummary(r.Context(), &api.GetUsageSummaryRpcRequest{
			Context: c,
			Period:  r.URL.Query().Get("period"),
		})
	})
}

// registerModelCatalogRoute serves the Gateway-owned model catalog. It is
// registered by the Resource Catalog route set in the running process and by the
// Gateway read composition an isolated cross-owner test drives.
func (s *Server) registerModelCatalogRoute(mux routeRegistrar, gateway api.GatewayProductServiceClient) {
	s.publisherRoute(mux, "GET /api/v2/catalog/models", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTMODELS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.ListModels(r.Context(), &api.ListModelsRpcRequest{Context: c, QueryCursor: optionalQuery(r, "cursor"), QueryLimit: optionalLimit(r)})
	})
}

// registerWalletBindingRoute exposes the one administrator wallet binding
// command the Console launch journey needs. The Tenant owner authorizes the
// action (bindTenantWallet is a Tenant-audience platform-admin action) and the
// Gateway owner performs it through its typed coordination surface; the BFF
// forwards the caller's own session context, the path tenant and the body only,
// and passes the authorization context CloudIdentity just issued for this exact
// action so the money-adjacent command cannot be replayed for another tenant.
func (s *Server) registerWalletBindingRoute(mux routeRegistrar) {
	s.publisherRoute(mux, "PUT /api/v2/admin/tenants/{tenantId}/wallet-binding", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDTENANTWALLET, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "tenantId", func() proto.Message { return &api.BindTenantWalletRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if s.gatewayCoordination == nil {
			return nil, status.Error(codes.Unavailable, "gateway coordination owner is not configured")
		}
		command := &api.WalletBindingCommand{
			Context:                c,
			TargetTenantId:         r.PathValue("tenantId"),
			BillingSub2ApiUserId:   body.(*api.BindTenantWalletRequest).GetBillingSub2ApiUserId(),
			ExpectedBindingVersion: body.(*api.BindTenantWalletRequest).GetExpectedBindingVersion(),
			AuthorizationReceiptId: c.GetAuthorizationContextId(),
		}
		return s.gatewayCoordination.BindWallet(r.Context(), command)
	})
}

// registerWalletAdjustmentRoutes exposes the administrator's balance-change
// commands and their readback.
//
// The Gateway owner owns the money: it authorizes the platform administrator,
// moves the balance and records the operation. The BFF carries the operator's
// command over the owner's typed client and publishes the owner's answer; it
// never derives a balance, a status or a receipt of its own.
func (s *Server) registerWalletAdjustmentRoutes(mux routeRegistrar, gateway api.GatewayProductServiceClient) {
	s.publisherRoute(mux, "POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ADJUSTTENANTWALLET, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "tenantId", func() proto.Message { return &api.WalletAdjustmentRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if gateway == nil {
			return nil, status.Error(codes.Unavailable, "gateway owner is not configured")
		}
		return gateway.AdjustTenantWallet(r.Context(), &api.AdjustTenantWalletRpcRequest{
			Context: c, TenantId: r.PathValue("tenantId"), Body: body.(*api.WalletAdjustmentRequest),
		})
	})
	s.publisherRoute(mux, "GET /api/v2/admin/recharge-records", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECHARGERECORDS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if gateway == nil {
			return nil, status.Error(codes.Unavailable, "gateway owner is not configured")
		}
		return gateway.ListRechargeRecords(r.Context(), &api.ListRechargeRecordsRpcRequest{
			Context: c, QueryCursor: optionalQuery(r, "cursor"), QueryLimit: optionalLimit(r), QueryTenantId: optionalQuery(r, "tenantId"),
		})
	})
}

// NewGatewayReadHandler exposes only the Gateway-owned product reads (wallet,
// usage summary and model catalog) over the BFF's authenticated boundary. It exists so a caller
// outside apps/console-bff, which cannot reach the internal package, can still
// drive the real route guard, authorization precondition and serialization.
func NewGatewayReadHandler(gateway api.GatewayProductServiceClient, coordination api.GatewayCoordinationClient, identity IdentityReader) http.Handler {
	s := &Server{identity: identity, gateway: gateway, gatewayCoordination: coordination}
	mux := http.NewServeMux()
	s.registerGatewayRoutes(mux, gateway)
	s.registerModelCatalogRoute(mux, gateway)
	return mux
}
