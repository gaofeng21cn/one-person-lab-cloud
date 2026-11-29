package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func (s *Server) registerAdminReceiptRoutes(mux *http.ServeMux) {
	s.publisherRoute(mux, "GET /api/v2/admin/receipts", owneridentity.Ledger,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECEIPTS,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_RECEIPT, "", nil,
		func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
			if s.ledger == nil {
				return nil, status.Error(codes.Unavailable, "Ledger owner is not configured")
			}
			req, err := parseAdminListReceiptsQuery(r, c)
			if err != nil {
				return nil, err
			}
			return s.ledger.ListReceipts(r.Context(), req)
		})
	s.publisherRoute(mux, "GET /api/v2/admin/receipts/{receiptId}", owneridentity.Ledger,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_RECEIPT, "receiptId", nil,
		func(r *http.Request, c *api.CallContext, _ proto.Message) (proto.Message, error) {
			if s.ledger == nil {
				return nil, status.Error(codes.Unavailable, "Ledger owner is not configured")
			}
			if r.URL.RawQuery != "" {
				return nil, status.Error(codes.InvalidArgument, "receipt read accepts no query")
			}
			receiptID := strings.TrimSpace(r.PathValue("receiptId"))
			if receiptID == "" || receiptID != r.PathValue("receiptId") {
				return nil, status.Error(codes.InvalidArgument, "receipt id required")
			}
			out, err := s.ledger.GetReceipt(r.Context(), &api.GetReceiptRpcRequest{Context: c, ReceiptId: receiptID})
			if err != nil {
				return nil, err
			}
			if out.GetId() != receiptID {
				return nil, status.Error(codes.Unavailable, "invalid Ledger receipt")
			}
			return out, nil
		})
}

func parseAdminListReceiptsQuery(r *http.Request, call *api.CallContext) (*api.ListReceiptsRpcRequest, error) {
	query := r.URL.Query()
	req := &api.ListReceiptsRpcRequest{Context: call}
	for key, values := range query {
		if len(values) != 1 {
			return nil, status.Error(codes.InvalidArgument, "duplicate query parameter")
		}
		switch key {
		case "cursor":
			cursor := strings.TrimSpace(values[0])
			if cursor == "" {
				return nil, status.Error(codes.InvalidArgument, "empty cursor")
			}
			req.QueryCursor = proto.String(cursor)
		case "limit":
			parsed, err := strconv.ParseInt(values[0], 10, 32)
			if err != nil || parsed < 1 || parsed > 100 {
				return nil, status.Error(codes.InvalidArgument, "limit must be between 1 and 100")
			}
			req.QueryLimit = proto.Int32(int32(parsed))
		case "artifactDigest":
			digest := strings.TrimSpace(values[0])
			if digest == "" {
				return nil, status.Error(codes.InvalidArgument, "empty artifactDigest")
			}
			req.QueryArtifactDigest = proto.String(digest)
		default:
			return nil, status.Error(codes.InvalidArgument, "unsupported query parameter")
		}
	}
	return req, nil
}
