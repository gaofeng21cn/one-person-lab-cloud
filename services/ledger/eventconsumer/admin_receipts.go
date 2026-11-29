package eventconsumer

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/ledger/internal/ledger"
)

// ListReceipts returns paginated public Ledger receipt summaries for platform
// administrators without exposing private owner commit evidence or caller actors.
func (s *Server) ListReceipts(ctx context.Context, r *api.ListReceiptsRpcRequest) (*api.ReceiptPage, error) {
	if s.store == nil {
		return nil, status.Error(codes.Unavailable, "Ledger persistence is not configured")
	}
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || peer != owneridentity.ConsoleBFF {
		return nil, status.Error(codes.Unauthenticated, "verified Console BFF peer required")
	}
	call := r.GetContext()
	if call == nil || call.GetSessionId() == "" || call.GetAcceptedOperationGrantId() != "" {
		return nil, status.Error(codes.Unauthenticated, "live administrator session required")
	}
	if call.GetScope().GetPlatform() == nil {
		return nil, status.Error(codes.PermissionDenied, "platform administrator scope required")
	}
	if err := s.Authorizer.Authorize(ctx, call, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECEIPTS,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_RECEIPT},
		ownerservice.ResourceScope{}); err != nil {
		return nil, err
	}
	page, err := s.store.ListPublicReceipts(ctx, r.GetQueryCursor(), r.GetQueryLimit(), strings.TrimSpace(r.GetQueryArtifactDigest()))
	if err != nil {
		if errors.Is(err, ledger.ErrInvalidReceiptCursor) || errors.Is(err, ledger.ErrInvalidReceiptQuery) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, receiptError(err)
	}
	return page, nil
}

// GetReceipt returns one public Ledger receipt projection by receipt ID for platform administrators.
func (s *Server) GetReceipt(ctx context.Context, r *api.GetReceiptRpcRequest) (*api.Receipt, error) {
	if s.store == nil {
		return nil, status.Error(codes.Unavailable, "Ledger persistence is not configured")
	}
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || peer != owneridentity.ConsoleBFF {
		return nil, status.Error(codes.Unauthenticated, "verified Console BFF peer required")
	}
	call := r.GetContext()
	if call == nil || call.GetSessionId() == "" || call.GetAcceptedOperationGrantId() != "" {
		return nil, status.Error(codes.Unauthenticated, "live administrator session required")
	}
	if call.GetScope().GetPlatform() == nil {
		return nil, status.Error(codes.PermissionDenied, "platform administrator scope required")
	}
	receiptID := strings.TrimSpace(r.GetReceiptId())
	if receiptID == "" || receiptID != r.GetReceiptId() {
		return nil, status.Error(codes.InvalidArgument, "receipt id required")
	}
	if err := s.Authorizer.Authorize(ctx, call, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_RECEIPT, Id: proto.String(receiptID)},
		ownerservice.ResourceScope{}); err != nil {
		return nil, err
	}
	receipt, err := s.store.GetPublicReceipt(ctx, receiptID)
	if err != nil {
		if errors.Is(err, ledger.ErrInvalidReceiptQuery) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, receiptError(err)
	}
	return receipt, nil
}
