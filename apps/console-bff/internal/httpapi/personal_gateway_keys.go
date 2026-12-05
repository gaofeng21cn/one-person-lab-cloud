package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func personalGatewayQuery(r *http.Request, allowed ...string) (url.Values, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.ContentLength != 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid personal Gateway query")
	}
	for key, values := range query {
		accepted := false
		for _, field := range allowed {
			if key == field {
				accepted = true
				break
			}
		}
		if !accepted || len(values) != 1 {
			return nil, status.Error(codes.InvalidArgument, "unknown or repeated personal Gateway query parameter")
		}
	}
	return query, nil
}

func personalGatewayPagination(query url.Values) (int32, int32, error) {
	page, size := int32(1), int32(20)
	for _, field := range []string{"page", "pageSize"} {
		values, present := query[field]
		if !present {
			continue
		}
		n, err := strconv.ParseInt(values[0], 10, 32)
		max := int64(100)
		if field == "page" {
			max = 1_000_000
		}
		if err != nil || n < 1 || n > max || strconv.FormatInt(n, 10) != values[0] {
			return 0, 0, status.Error(codes.InvalidArgument, "invalid personal Gateway pagination")
		}
		if field == "page" {
			page = int32(n)
		} else {
			size = int32(n)
		}
	}
	return page, size, nil
}

func personalGatewayPeriod(query url.Values) (string, error) {
	period := query.Get("period")
	if liveGatewayPeriod(period) || period == "all" {
		return period, nil
	}
	month, err := time.Parse("2006-01", period)
	if err == nil && month.Format("2006-01") == period && month.Year() >= 2000 && month.Year() <= 2099 && period <= time.Now().In(featureUsageLocation).Format("2006-01") {
		return period, nil
	}
	return "", status.Error(codes.InvalidArgument, "period must be today, week, month, all or a valid usage month")
}

func liveGatewayPeriod(period string) bool {
	return period == "today" || period == "week" || period == "month"
}

func (s *Server) registerPersonalGatewayKeyRoutes(mux routeRegistrar, gateway api.GatewayProductServiceClient) {
	s.registerPersonalGatewayKeyModuleRoutes(mux, mux, gateway)
}

func (s *Server) registerPersonalGatewayKeyModuleRoutes(mux, archiveMux routeRegistrar, gateway api.GatewayProductServiceClient) {
	kind := api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT
	s.publisherRoute(archiveMux, "GET /api/v2/gateway/usage/months", owneridentity.Gateway,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYUSAGEMONTHS, kind, "", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if _, err := personalGatewayQuery(r); err != nil {
				return nil, err
			}
			return gateway.ListPersonalGatewayUsageMonths(r.Context(), &api.ListPersonalGatewayUsageMonthsRpcRequest{Context: call})
		})
	s.registerUsageExportRoute(archiveMux, "GET /api/v2/gateway/usage/export",
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXPORTPERSONALGATEWAYUSAGE, kind,
		func(ctx context.Context, call *api.CallContext, _ string, period string, keyID *string) (usageExportStream, error) {
			return gateway.ExportPersonalGatewayUsage(ctx, &api.ExportPersonalGatewayUsageRpcRequest{Context: call, Period: period, KeyId: keyID})
		})
	s.publisherRoute(mux, "GET /api/v2/gateway/keys", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYKEYS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		query, err := personalGatewayQuery(r, "page", "pageSize", "search", "status", "groupId", "sortBy", "sortOrder")
		if err != nil {
			return nil, err
		}
		page, size, err := personalGatewayPagination(query)
		if err != nil {
			return nil, err
		}
		input := &api.ListPersonalGatewayKeysRpcRequest{Context: c, Page: page, PageSize: size, Search: query.Get("search"), Status: query.Get("status"), SortBy: "createdAt", SortOrder: "desc"}
		if !utf8.ValidString(input.Search) || len(input.Search) > 100 {
			return nil, status.Error(codes.InvalidArgument, "search exceeds 100 UTF-8 bytes")
		}
		if values, present := query["status"]; present {
			switch values[0] {
			case "active", "disabled", "quota_exhausted", "expired":
			default:
				return nil, status.Error(codes.InvalidArgument, "invalid key status")
			}
		}
		if values, present := query["groupId"]; present {
			id, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || id < 0 || strconv.FormatInt(id, 10) != values[0] {
				return nil, status.Error(codes.InvalidArgument, "invalid group ID")
			}
			input.GroupId = proto.String(values[0])
		}
		if values, present := query["sortBy"]; present {
			switch values[0] {
			case "name", "id", "currentConcurrency", "expiresAt", "status", "lastUsedAt", "createdAt":
				input.SortBy = values[0]
			default:
				return nil, status.Error(codes.InvalidArgument, "invalid key sort")
			}
		}
		if values, present := query["sortOrder"]; present {
			switch values[0] {
			case "asc", "desc":
				input.SortOrder = values[0]
			default:
				return nil, status.Error(codes.InvalidArgument, "invalid key sort order")
			}
		}
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.ListPersonalGatewayKeys(r.Context(), input)
	})
	s.publisherRoute(mux, "GET /api/v2/gateway/keys/{keyId}", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYKEY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if _, err := personalGatewayQuery(r); err != nil {
			return nil, err
		}
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.GetPersonalGatewayKey(r.Context(), &api.GetPersonalGatewayKeyRpcRequest{Context: c, KeyId: r.PathValue("keyId")})
	})
	s.publisherRoute(mux, "GET /api/v2/gateway/groups", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYGROUPS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if _, err := personalGatewayQuery(r); err != nil {
			return nil, err
		}
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.ListPersonalGatewayGroups(r.Context(), &api.ListPersonalGatewayGroupsRpcRequest{Context: c})
	})
	s.publisherRoute(mux, "GET /api/v2/gateway/keys/{keyId}/usage", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYKEYUSAGE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		query, err := personalGatewayQuery(r, "page", "pageSize", "period")
		if err != nil {
			return nil, err
		}
		page, size, err := personalGatewayPagination(query)
		if err != nil {
			return nil, err
		}
		period, err := personalGatewayPeriod(query)
		if err != nil {
			return nil, err
		}
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.ListPersonalGatewayKeyUsage(r.Context(), &api.ListPersonalGatewayKeyUsageRpcRequest{Context: c, KeyId: r.PathValue("keyId"), Page: page, PageSize: size, Period: period})
	})
	s.publisherRoute(mux, "GET /api/v2/gateway/keys/{keyId}/usage-summary", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYKEYUSAGESUMMARY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		query, err := personalGatewayQuery(r, "period")
		if err != nil {
			return nil, err
		}
		period, err := personalGatewayPeriod(query)
		if err != nil {
			return nil, err
		}
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.GetPersonalGatewayKeyUsageSummary(r.Context(), &api.GetPersonalGatewayKeyUsageSummaryRpcRequest{Context: c, KeyId: r.PathValue("keyId"), Period: period})
	})
	s.publisherRoute(mux, "GET /api/v2/gateway/usage", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYUSAGE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		query, err := personalGatewayQuery(r, "page", "pageSize", "period", "keyId")
		if err != nil {
			return nil, err
		}
		page, size, err := personalGatewayPagination(query)
		if err != nil {
			return nil, err
		}
		period, err := personalGatewayPeriod(query)
		if err != nil {
			return nil, err
		}
		input := &api.ListPersonalGatewayUsageRpcRequest{Context: c, Page: page, PageSize: size, Period: period}
		if values, present := query["keyId"]; present {
			if values[0] == "" || len(values[0]) > 128 || !utf8.ValidString(values[0]) {
				return nil, status.Error(codes.InvalidArgument, "invalid keyId")
			}
			input.KeyId = proto.String(values[0])
		}
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		result, err := gateway.ListPersonalGatewayUsage(r.Context(), input)
		if err == nil && !liveGatewayPeriod(period) {
			s.recordFeatureUsage(c, "usage_archive_export")
		}
		return result, err
	})
	s.publisherRoute(mux, "GET /api/v2/gateway/usage-summary", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYUSAGESUMMARY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		query, err := personalGatewayQuery(r, "period", "keyId")
		if err != nil {
			return nil, err
		}
		period, err := personalGatewayPeriod(query)
		if err != nil {
			return nil, err
		}
		input := &api.GetPersonalGatewayUsageSummaryRpcRequest{Context: c, Period: period}
		if values, present := query["keyId"]; present {
			if values[0] == "" || len(values[0]) > 128 || !utf8.ValidString(values[0]) {
				return nil, status.Error(codes.InvalidArgument, "invalid keyId")
			}
			input.KeyId = proto.String(values[0])
		}
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		result, err := gateway.GetPersonalGatewayUsageSummary(r.Context(), input)
		if err == nil && !liveGatewayPeriod(period) {
			s.recordFeatureUsage(c, "usage_archive_export")
		}
		return result, err
	})
	// The personal Key writes travel the same owner path as the reads above. The
	// route carries the caller's instruction and projects the owner's answer; it
	// never recomputes a limit, re-derives a rate or keeps a second copy of the
	// Key. The caller's own idempotency key reaches the owner in the CallContext
	// the shared write guard already filled.
	s.publisherRoute(mux, "POST /api/v2/gateway/keys", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPERSONALGATEWAYKEY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", func() proto.Message { return &api.CreatePersonalGatewayKeyRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.CreatePersonalGatewayKey(r.Context(), &api.CreatePersonalGatewayKeyRpcRequest{Context: c, Body: body.(*api.CreatePersonalGatewayKeyRequest)})
	})
	s.publisherRoute(mux, "PATCH /api/v2/gateway/keys/{keyId}", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEPERSONALGATEWAYKEY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", func() proto.Message { return &api.UpdatePersonalGatewayKeyRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.UpdatePersonalGatewayKey(r.Context(), &api.UpdatePersonalGatewayKeyRpcRequest{Context: c, KeyId: r.PathValue("keyId"), Body: body.(*api.UpdatePersonalGatewayKeyRequest)})
	})
	s.publisherRoute(mux, "DELETE /api/v2/gateway/keys/{keyId}", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVOKEPERSONALGATEWAYKEY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.RevokePersonalGatewayKey(r.Context(), &api.RevokePersonalGatewayKeyRpcRequest{Context: c, KeyId: r.PathValue("keyId")})
	})
	s.publisherRoute(mux, "POST /api/v2/gateway/keys/{keyId}/reveal", owneridentity.Gateway, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALPERSONALGATEWAYKEY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
		if err := requireGateway(gateway); err != nil {
			return nil, err
		}
		return gateway.RevealPersonalGatewayKey(r.Context(), &api.RevealPersonalGatewayKeyRpcRequest{Context: c, KeyId: r.PathValue("keyId")})
	})
}
