package eventconsumer

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/ledger/internal/ledger"
)

func (s *Server) appendServerlessReceipt(ctx context.Context, r *api.AppendReceiptRequest) (*api.Receipt, error) {
	if err := ledger.ValidateServerlessReceiptInput(r); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid Workspace serverless receipt evidence")
	}
	commit := r.GetOwnerCommitEvidence()
	workspaceID, tenantID := commit.GetResourceId(), commit.GetScope().GetTenant().GetTenantId()
	authorize := func(ctx context.Context, call *api.CallContext) error {
		return s.authorizeReceipt(ctx, call, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT, workspaceID, tenantID, commit.GetActorId())
	}
	if err := authorize(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if s.Workspace == nil {
		return nil, status.Error(codes.Unavailable, "Workspace owner readback required")
	}
	if err := s.readWorkspaceCommit(ctx, r); err != nil {
		return nil, err
	}
	call := proto.Clone(r.GetContext()).(*api.CallContext)
	call.AuthorizationContextId = ""
	var archive *api.ResourceReadback
	switch r.GetReceipt().GetKind() {
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND:
		if s.Gateway == nil {
			return nil, status.Error(codes.Unavailable, "Gateway owner readback required")
		}
		wallet, err := s.Gateway.ReadWalletAction(ctx, &api.WalletReadbackRequest{
			Context: call, WalletOperationId: r.GetWalletOperation().GetId(), WorkspaceId: workspaceID,
		})
		if err != nil {
			return nil, err
		}
		if !proto.Equal(wallet, r.GetWalletOperation()) {
			return nil, status.Error(codes.FailedPrecondition, "Gateway stop refund differs from submitted evidence")
		}
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED:
		if s.Fabric == nil {
			return nil, status.Error(codes.Unavailable, "Fabric owner readback required")
		}
		// The existing owner reference carries the exact Fabric archive action.
		// Fabric resolves its resource set and fences the read by Workspace.
		var err error
		archive, err = s.Fabric.ReadResources(ctx, &api.ResourceReadbackRequest{
			Context: call, WorkspaceId: workspaceID, ResourceActionId: r.GetOwnerEvidenceReference(),
		})
		if err != nil {
			return nil, err
		}
		if err := ledger.ValidateArchiveReadback(archive, workspaceID); err != nil {
			return nil, status.Error(codes.FailedPrecondition, "Fabric archive confirmation is incomplete")
		}
	}
	receipt, err := s.store.RecordServerlessReceipt(ctx, r, archive, func(ctx context.Context) error { return authorize(ctx, call) })
	if err != nil {
		return nil, receiptError(err)
	}
	return receipt, nil
}

func (s *Server) readServerlessReceipt(ctx context.Context, r *api.GetReceiptByReferenceRequest, receiptType string, kind api.ReceiptKindEnum) (*api.Receipt, error) {
	stored, err := s.store.ReadServerlessReceipt(ctx, receiptType, r.GetOwnerEvidenceReference())
	if err != nil {
		return nil, receiptError(err)
	}
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || !peerMayReadKind(peer, kind) {
		return nil, status.Error(codes.Unauthenticated, "verified receipt reader peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if err := s.authorizeStoredReceipt(ctx, r, stored.WorkspaceID, stored.TenantID, stored.Commit); err != nil {
		return nil, err
	}
	return stored.Receipt, nil
}
