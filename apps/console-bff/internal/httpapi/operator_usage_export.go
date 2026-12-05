package httpapi

import (
	"context"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func (s *Server) registerOperatorUsageRoutes(mux *http.ServeMux) {
	platform := api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM
	s.publisherRoute(mux, "GET /api/v2/operator/accounts/{sub2apiUserId}/usage/months", owneridentity.Gateway,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORUSERUSAGEMONTHS, platform, "sub2apiUserId", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if _, err := personalGatewayQuery(r); err != nil {
				return nil, err
			}
			userID, err := usageExportID(r.PathValue("sub2apiUserId"))
			if err != nil {
				return nil, err
			}
			result, err := s.gateway.ListOperatorUserUsageMonths(r.Context(), &api.ListOperatorUserUsageMonthsRpcRequest{Context: call, Sub2ApiUserId: userID})
			if err == nil {
				s.recordFeatureUsage(call, "usage_archive_export")
			}
			return result, err
		})
	s.registerUsageExportRoute(mux, "GET /api/v2/operator/accounts/{sub2apiUserId}/usage/export",
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXPORTOPERATORUSERUSAGE, platform,
		func(ctx context.Context, call *api.CallContext, userID, period string, keyID *string) (usageExportStream, error) {
			return s.gateway.ExportOperatorUserUsage(ctx, &api.ExportOperatorUserUsageRpcRequest{Context: call, Sub2ApiUserId: userID, Period: period, KeyId: keyID})
		})
}

type usageExportStream interface {
	Recv() (*api.GatewayUsageExportChunk, error)
}

type startUsageExport func(context.Context, *api.CallContext, string, string, *string) (usageExportStream, error)

func usageExportID(value string) (string, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != value {
		return "", status.Error(codes.InvalidArgument, "a positive Gateway ID is required")
	}
	return value, nil
}

func (s *Server) registerUsageExportRoute(mux *http.ServeMux, pattern string, action api.AuthorizationActionEnum, kind api.AuthorizationResourceKind, start startUsageExport) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "private, no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		query, err := personalGatewayQuery(r, "period", "keyId")
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		period, err := personalGatewayPeriod(query)
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		var keyID *string
		if query.Has("keyId") {
			id, err := usageExportID(query.Get("keyId"))
			if err != nil {
				writeOwnerCallFailure(w, r, err)
				return
			}
			keyID = &id
		}
		resource := &api.AuthorizationResource{Kind: kind}
		var userID string
		if kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM {
			caller = platformCaller(caller)
			userID, err = usageExportID(r.PathValue("sub2apiUserId"))
			if err != nil {
				writeOwnerCallFailure(w, r, err)
				return
			}
			resource.Id = &userID
		} else if caller.Session.GetTenantId() != "" {
			resource.Id = proto.String(caller.Session.GetTenantId())
		}
		ctx, cancel := context.WithCancel(WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader)))
		defer cancel()
		call := clients.CallContext(ctx)
		if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Gateway, action, resource, call.GetRequestId()); err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if err := requireGateway(s.gateway); err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		stream, err := start(ctx, call, userID, period, keyID)
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		first, err := stream.Recv()
		if err == io.EOF {
			err = status.Error(codes.Unavailable, "Gateway usage export was empty")
		}
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		s.recordFeatureUsage(call, "usage_archive_export")
		streamUsageCSV(w, stream, first)
	})
}

var usageCSVFilename = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,100}\.csv$`)

func streamUsageCSV(w http.ResponseWriter, stream usageExportStream, chunk *api.GatewayUsageExportChunk) {
	filename := chunk.GetFilename()
	if !usageCSVFilename.MatchString(filename) {
		filename = "gateway-usage.csv"
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	controller := http.NewResponseController(w)
	for {
		if _, err := w.Write(chunk.GetData()); err != nil {
			return
		}
		_ = controller.Flush()
		var err error
		chunk, err = stream.Recv()
		if err == io.EOF {
			return
		}
		if err != nil {
			log.Printf("Gateway usage export interrupted: %s", status.Code(err))
			panic(http.ErrAbortHandler)
		}
	}
}
