package eventconsumer

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/ledger/internal/ledger"
)

// AppendPlanChangeReceipt records an immutable PlanChange or scheduled/supplemental
// settlement receipt after verifying CloudIdentity APPENDPLANCHANGEEVIDENCE
// authorization and re-reading confirmed Gateway charges for paid kinds.
func (s *Server) AppendPlanChangeReceipt(ctx context.Context, r *api.AppendPlanChangeReceiptRequest) (*api.Receipt, error) {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || peer != owneridentity.Workspace.Service() {
		return nil, status.Error(codes.Unauthenticated, "verified Workspace peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if err := ledger.ValidatePlanChangeReceiptInput(r); err != nil {
		return nil, receiptError(err)
	}
	call := r.GetContext()
	ev := r.GetEvidence()
	tenantID := call.GetScope().GetTenant().GetTenantId()
	workspaceID := ev.GetWorkspaceId()
	actorID := call.GetActorId()
	if err := s.authorizeReceipt(ctx, call, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE, workspaceID, tenantID, actorID); err != nil {
		return nil, err
	}

	var verifiedReceiptID string
	if r.GetKind() == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE ||
		r.GetKind() == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT {
		if s.Gateway == nil {
			return nil, status.Error(codes.Unavailable, "Gateway owner readback required")
		}
		readCall := proto.Clone(call).(*api.CallContext)
		readCall.AuthorizationContextId = ""
		wallet, err := s.Gateway.ReadWalletAction(ctx, &api.WalletReadbackRequest{
			Context:           readCall,
			WalletOperationId: ev.GetChargeOperationId(),
		})
		if err != nil {
			return nil, err
		}
		expectedPurpose := api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_UPGRADE_SUPPLEMENT
		if r.GetKind() == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT {
			expectedPurpose = api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_BASE_PERIOD
		}
		if wallet.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
			wallet.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE ||
			wallet.GetWorkspaceId() != workspaceID ||
			wallet.GetAmountUsdMicros() != ev.GetChargeUsdMicros() ||
			wallet.GetPlanChangeId() != ev.GetPlanChangeId() ||
			wallet.GetPurpose() != expectedPurpose ||
			strings.TrimSpace(wallet.GetReceiptId()) == "" {
			return nil, status.Error(codes.FailedPrecondition, "Gateway wallet charge differs from submitted PlanChange evidence")
		}
		verifiedReceiptID = wallet.GetReceiptId()
	}

	stored, err := s.store.RecordPlanChangeReceipt(ctx, r, verifiedReceiptID, func(ctx context.Context) error {
		freshCall := proto.Clone(call).(*api.CallContext)
		freshCall.AuthorizationContextId = ""
		return s.authorizeReceipt(ctx, freshCall, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE, workspaceID, tenantID, actorID)
	})
	if err != nil {
		return nil, receiptError(err)
	}
	return stored.Receipt, nil
}

// AppendPlanChangeRefundReceipt records an immutable PlanChange compensation or
// deletion supplement refund receipt after verifying CloudIdentity authorization
// and re-reading the exact confirmed refund from Gateway Integration.
func (s *Server) AppendPlanChangeRefundReceipt(ctx context.Context, r *api.AppendPlanChangeRefundReceiptRequest) (*api.Receipt, error) {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || peer != owneridentity.Workspace.Service() {
		return nil, status.Error(codes.Unauthenticated, "verified Workspace peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if err := ledger.ValidatePlanChangeRefundReceiptInput(r); err != nil {
		return nil, receiptError(err)
	}
	call := r.GetContext()
	ev := r.GetEvidence()
	tenantID := call.GetScope().GetTenant().GetTenantId()
	workspaceID := ev.GetWorkspaceId()
	actorID := call.GetActorId()
	if err := s.authorizeReceipt(ctx, call, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE, workspaceID, tenantID, actorID); err != nil {
		return nil, err
	}
	if s.Gateway == nil {
		return nil, status.Error(codes.Unavailable, "Gateway owner readback required")
	}
	readCall := proto.Clone(call).(*api.CallContext)
	readCall.AuthorizationContextId = ""
	actual, err := s.Gateway.ReadWalletAction(ctx, &api.WalletReadbackRequest{
		Context:           readCall,
		WalletOperationId: r.GetWalletReadback().GetId(),
	})
	if err != nil {
		return nil, err
	}
	if !proto.Equal(actual, r.GetWalletReadback()) {
		return nil, status.Error(codes.FailedPrecondition, "Gateway wallet refund differs from submitted PlanChange refund evidence")
	}

	stored, err := s.store.RecordPlanChangeRefundReceipt(ctx, r, func(ctx context.Context) error {
		freshCall := proto.Clone(call).(*api.CallContext)
		freshCall.AuthorizationContextId = ""
		return s.authorizeReceipt(ctx, freshCall, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE, workspaceID, tenantID, actorID)
	})
	if err != nil {
		return nil, receiptError(err)
	}
	return stored.Receipt, nil
}
