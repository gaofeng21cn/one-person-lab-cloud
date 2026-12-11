package launch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

type pcCatalogStub struct {
	api.CatalogCoordinationClient
	quotes      map[string]*api.QuoteAcceptance
	acceptErr   error
	acceptCalls int
}

func (c *pcCatalogStub) ReadQuoteResourcePlan(_ context.Context, r *api.QuoteResourcePlanRequest, _ ...grpc.CallOption) (*api.QuoteAcceptance, error) {
	q, ok := c.quotes[r.GetQuoteId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "quote not found")
	}
	return proto.Clone(q).(*api.QuoteAcceptance), nil
}

func (c *pcCatalogStub) AcceptQuote(_ context.Context, r *api.AcceptQuoteRequest, _ ...grpc.CallOption) (*api.QuoteAcceptance, error) {
	c.acceptCalls++
	if c.acceptErr != nil {
		return nil, c.acceptErr
	}
	q, ok := c.quotes[r.GetQuoteId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "quote not found")
	}
	wantVer := q.GetQuote().GetPlanChangeCalculation().GetSourceSubscriptionVersion()
	if r.SourceSubscriptionVersion == nil || *r.SourceSubscriptionVersion != wantVer {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "subscription version conflict"), api.ErrorCodeEnum_ERROR_CODE_ENUM_SUBSCRIPTION_VERSION_CONFLICT)
	}
	acc := proto.Clone(q).(*api.QuoteAcceptance)
	acc.Quote.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED
	acc.WorkspaceId = r.GetWorkspaceId()
	acc.ObligationId = r.GetObligationId()
	acc.AcceptanceId = "accept_" + r.GetQuoteId()
	acc.SnapshotDigest = "sha256:" + strings.Repeat("d", 64)
	return acc, nil
}

type pcIdentityStub struct {
	api.CloudIdentityAuthorizationClient
	authorizeReqs []*api.AuthorizationRequest
	grantReqs     []*api.AcceptedOperationGrantRequest
	consentDenied bool
}

func (i *pcIdentityStub) AuthorizeAction(_ context.Context, r *api.AuthorizationRequest, _ ...grpc.CallOption) (*api.AuthorizationDecision, error) {
	i.authorizeReqs = append(i.authorizeReqs, proto.Clone(r).(*api.AuthorizationRequest))
	idStr := "auth_resize_ctx"
	if r.GetAction() == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE {
		idStr = "auth_sched_ctx"
	}
	return &api.AuthorizationDecision{
		Issuer:                 api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
		Result:                 api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED,
		ActorId:                r.GetActorId(),
		Scope:                  r.GetScope(),
		SessionId:              r.SessionId,
		AudienceOwner:          r.GetAudienceOwner(),
		Action:                 r.GetAction(),
		Resource:               r.GetResource(),
		AuthorizationContextId: proto.String(idStr),
		PermissionVersion:      1,
		IssuedAt:               timestamppb.New(time.Now().Add(-time.Second)),
		ExpiresAt:              timestamppb.New(time.Now().Add(time.Minute)),
	}, nil
}

func (i *pcIdentityStub) IssueAcceptedOperationGrant(_ context.Context, r *api.AcceptedOperationGrantRequest, _ ...grpc.CallOption) (*api.AcceptedOperationGrant, error) {
	i.grantReqs = append(i.grantReqs, proto.Clone(r).(*api.AcceptedOperationGrantRequest))
	if i.consentDenied && r.GetRenewalConsentId() != "" {
		return nil, status.Error(codes.PermissionDenied, "automatic renewal consent revoked")
	}
	e := r.GetOwnerCommitEvidence()
	return &api.AcceptedOperationGrant{
		Id:                     "grant_" + e.GetOperationId(),
		Scope:                  e.GetScope(),
		ActorId:                e.GetActorId(),
		AcceptedOperationOwner: e.GetOwner(),
		AcceptedOperationId:    e.GetOperationId(),
		AcceptedAction:         e.GetAcceptedAction(),
		ResourceId:             e.GetResourceId(),
		AllowedActions:         r.GetAllowedActions(),
		Mode:                   api.AcceptedGrantMode_ACCEPTED_GRANT_MODE_CONTINUE_ORIGINAL,
		IssuedAt:               timestamppb.Now(),
	}, nil
}

type pcFabricStub struct {
	api.FabricCoordinationClient
	readback       *api.ResourceReadback
	resizeOp       *api.Operation
	resizeErr      error
	resizeCmds     []*api.ResizeResourcesCommand
	deleteOp       *api.Operation
	retireAbsentOK bool
}

func (f *pcFabricStub) ReadResources(_ context.Context, r *api.ResourceReadbackRequest, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	if f.retireAbsentOK {
		return &api.ResourceReadback{
			ResourceSetId:    r.GetResourceSetId(),
			WorkspaceId:      f.readback.GetWorkspaceId(),
			Outcome:          api.Observation_OBSERVATION_CONFIRMED,
			AbsenceConfirmed: true,
		}, nil
	}
	return proto.Clone(f.readback).(*api.ResourceReadback), nil
}

func (f *pcFabricStub) ResizeResources(_ context.Context, r *api.ResizeResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	f.resizeCmds = append(f.resizeCmds, proto.Clone(r).(*api.ResizeResourcesCommand))
	if f.resizeErr != nil {
		return nil, f.resizeErr
	}
	if f.resizeOp != nil {
		return proto.Clone(f.resizeOp).(*api.Operation), nil
	}
	return &api.Operation{
		OperationId:       "fabric_resize_op_1",
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESIZE,
		ResourceId:        r.GetResourceSetId(),
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
	}, nil
}

func (f *pcFabricStub) DeleteResources(_ context.Context, r *api.MutateResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	f.retireAbsentOK = true
	if f.deleteOp != nil {
		return proto.Clone(f.deleteOp).(*api.Operation), nil
	}
	return &api.Operation{
		OperationId:       "fabric_delete_op_1",
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
		ResourceId:        r.GetResourceSetId(),
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_RETIREMENT,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
	}, nil
}

func (f *pcFabricStub) SuspendResources(_ context.Context, r *api.MutateResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	return &api.Operation{
		OperationId:       "fabric_suspend_op_1",
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_SUSPEND,
		ResourceId:        r.GetResourceSetId(),
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
	}, nil
}

func (f *pcFabricStub) ResumeResources(_ context.Context, r *api.MutateResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	return &api.Operation{
		OperationId:       "fabric_resume_op_1",
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESUME,
		ResourceId:        r.GetResourceSetId(),
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
	}, nil
}

type pcFabricPlanTransitionStub struct {
	api.FabricPlanTransitionReadbackClient
	execPlan *api.ProviderPlanChangeExecutionPlan
}

func (f *pcFabricPlanTransitionStub) ReadExecutionPlan(_ context.Context, _ *api.ReadProviderExecutionPlanRequest, _ ...grpc.CallOption) (*api.ProviderPlanChangeExecutionPlan, error) {
	return proto.Clone(f.execPlan).(*api.ProviderPlanChangeExecutionPlan), nil
}

type pcGatewayPlanChangeStub struct {
	api.GatewayPlanChangeSettlementClient
	service          *Service
	debitSuppCalls   int
	debitSchedCalls  int
	refundFailCalls  int
	refundDelCalls   int
	failRefundStatus api.WalletOperationStatusEnum
	suppErr          error
	lastFailCmd      *api.PlanChangeFailureRefundCommand
	lastDelCmd       *api.SupplementDeletionRefundCommand
	walletOps        map[string]*api.WalletOperation
}

func (g *pcGatewayPlanChangeStub) DebitSupplement(ctx context.Context, r *api.PlanChangeSupplementChargeCommand, _ ...grpc.CallOption) (*api.WalletOperation, error) {
	g.debitSuppCalls++
	if g.suppErr != nil {
		return nil, g.suppErr
	}
	// Verify Gateway can read PlanChange through real WorkspacePlanChangeReadback!
	if g.service != nil {
		gwCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Tenant.Service())
		if _, err := g.service.ReadPlanChange(gwCtx, &api.ReadPlanChangeRequest{
			Context: r.GetContext(), WorkspaceId: r.GetWorkspaceId(), PlanChangeId: r.GetPlanChangeId(),
		}); err != nil {
			return nil, err
		}
	}
	op := &api.WalletOperation{
		Id:                "wallet-supp-" + r.GetPlanChangeId(),
		WorkspaceId:       proto.String(r.GetWorkspaceId()),
		Kind:              api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE,
		Status:            api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED,
		AmountUsdMicros:   r.GetAmountUsdMicros(),
		ReceiptId:         proto.String("receipt-supp-" + r.GetPlanChangeId()),
		ExternalReference: proto.String("ext-supp-" + r.GetPlanChangeId()),
		PlanChangeId:      proto.String(r.GetPlanChangeId()),
		Purpose:           api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_UPGRADE_SUPPLEMENT.Enum(),
		CreatedAt:         timestamppb.Now(),
	}
	if g.walletOps == nil {
		g.walletOps = map[string]*api.WalletOperation{}
	}
	g.walletOps[op.Id] = op
	return op, nil
}

func (g *pcGatewayPlanChangeStub) DebitScheduledPeriod(ctx context.Context, r *api.ScheduledPeriodChargeCommand, _ ...grpc.CallOption) (*api.WalletOperation, error) {
	g.debitSchedCalls++
	if g.service != nil {
		gwCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Tenant.Service())
		if _, err := g.service.ReadNextPeriodObligation(gwCtx, &api.ReadNextPeriodObligationRequest{
			Context: r.GetContext(), SubscriptionId: r.GetSubscriptionId(), PeriodStart: r.GetPeriodStart(), ObligationId: proto.String(r.GetPeriodObligationId()),
		}); err != nil {
			return nil, err
		}
	}
	op := &api.WalletOperation{
		Id:                "wallet-sched-" + r.GetPlanChangeId(),
		WorkspaceId:       proto.String(r.GetWorkspaceId()),
		Kind:              api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE,
		Status:            api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED,
		AmountUsdMicros:   r.GetAmountUsdMicros(),
		ReceiptId:         proto.String("receipt-sched-" + r.GetPlanChangeId()),
		ExternalReference: proto.String("ext-sched-" + r.GetPlanChangeId()),
		PlanChangeId:      proto.String(r.GetPlanChangeId()),
		Purpose:           api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_BASE_PERIOD.Enum(),
		CreatedAt:         timestamppb.Now(),
	}
	if g.walletOps == nil {
		g.walletOps = map[string]*api.WalletOperation{}
	}
	g.walletOps[op.Id] = op
	return op, nil
}

func (g *pcGatewayPlanChangeStub) RefundFailure(ctx context.Context, r *api.PlanChangeFailureRefundCommand, _ ...grpc.CallOption) (*api.WalletOperation, error) {
	g.refundFailCalls++
	g.lastFailCmd = proto.Clone(r).(*api.PlanChangeFailureRefundCommand)
	if g.service != nil {
		gwCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Tenant.Service())
		if _, err := g.service.ReadPlanChangeFailure(gwCtx, &api.ReadPlanChangeFailureRequest{
			Context: r.GetContext(), WorkspaceId: r.GetEvidence().GetWorkspaceId(), PlanChangeId: r.GetEvidence().GetPlanChangeId(), FailureReceiptId: r.GetEvidence().GetFailureReceiptId(),
		}); err != nil {
			return nil, err
		}
	}
	st := api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED
	if g.failRefundStatus != 0 {
		st = g.failRefundStatus
	}
	return &api.WalletOperation{
		Id:                        "wallet-refund-fail-" + r.GetEvidence().GetPlanChangeId(),
		WorkspaceId:               proto.String(r.GetEvidence().GetWorkspaceId()),
		Kind:                      api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND,
		Status:                    st,
		AmountUsdMicros:           r.GetEvidence().GetRequestedRefundUsdMicros(),
		OriginalChargeOperationId: proto.String(r.GetEvidence().GetOriginalChargeOperationId()),
		ReceiptId:                 proto.String("receipt-refund-fail-" + r.GetEvidence().GetPlanChangeId()),
		PlanChangeId:              proto.String(r.GetEvidence().GetPlanChangeId()),
		CreatedAt:                 timestamppb.Now(),
	}, nil
}

func (g *pcGatewayPlanChangeStub) RefundSupplementOnDeletion(_ context.Context, r *api.SupplementDeletionRefundCommand, _ ...grpc.CallOption) (*api.WalletOperation, error) {
	g.refundDelCalls++
	g.lastDelCmd = proto.Clone(r).(*api.SupplementDeletionRefundCommand)
	return &api.WalletOperation{
		Id:                        "wallet-refund-del-" + r.GetEvidence().GetPlanChangeId(),
		WorkspaceId:               proto.String(r.GetEvidence().GetWorkspaceId()),
		Kind:                      api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND,
		Status:                    api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED,
		AmountUsdMicros:           r.GetEvidence().GetRequestedRefundUsdMicros(),
		OriginalChargeOperationId: proto.String(r.GetEvidence().GetOriginalChargeOperationId()),
		ReceiptId:                 proto.String("receipt-refund-del-" + r.GetEvidence().GetPlanChangeId()),
		PlanChangeId:              proto.String(r.GetEvidence().GetPlanChangeId()),
		CreatedAt:                 timestamppb.Now(),
	}, nil
}

type pcGatewayLegacyStub struct {
	api.GatewayCoordinationClient
	walletOps map[string]*api.WalletOperation
	baseOp    *api.WalletOperation
}

func (g *pcGatewayLegacyStub) ReadWalletAction(_ context.Context, r *api.WalletReadbackRequest, _ ...grpc.CallOption) (*api.WalletOperation, error) {
	if op, ok := g.walletOps[r.GetWalletOperationId()]; ok {
		return proto.Clone(op).(*api.WalletOperation), nil
	}
	if g.baseOp != nil {
		return proto.Clone(g.baseOp).(*api.WalletOperation), nil
	}
	return nil, status.Error(codes.NotFound, "wallet op not found")
}

func (g *pcGatewayLegacyStub) Refund(_ context.Context, r *api.WalletRefundCommand, _ ...grpc.CallOption) (*api.WalletOperation, error) {
	return &api.WalletOperation{
		Id:                        "wallet-base-refund-1",
		WorkspaceId:               proto.String(r.GetWorkspaceId()),
		Kind:                      api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND,
		Status:                    api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED,
		AmountUsdMicros:           r.GetAmountUsdMicros(),
		OriginalChargeOperationId: proto.String(r.GetOriginalWalletOperationId()),
		ReceiptId:                 proto.String("receipt-base-refund-1"),
		CreatedAt:                 timestamppb.Now(),
	}, nil
}

func (g *pcGatewayLegacyStub) DisableManagedKey(_ context.Context, _ *api.ManagedKeyLifecycleCommand, _ ...grpc.CallOption) (*api.ManagedKeyLifecycleReadback, error) {
	return &api.ManagedKeyLifecycleReadback{Outcome: api.Observation_OBSERVATION_CONFIRMED}, nil
}

type pcServeStub struct {
	api.ServePlanChangeControlClient
	calls   int
	lastCmd *api.RestorePlanChangeRuntimeCommand
}

func (s *pcServeStub) RestoreAfterResourceChange(_ context.Context, r *api.RestorePlanChangeRuntimeCommand, _ ...grpc.CallOption) (*api.PlanChangeRuntimeReadback, error) {
	s.calls++
	s.lastCmd = proto.Clone(r).(*api.RestorePlanChangeRuntimeCommand)
	return &api.PlanChangeRuntimeReadback{
		WorkspaceId:           r.GetWorkspaceId(),
		PlanChangeId:          r.GetPlanChangeId(),
		TargetLimitsConfirmed: true,
		ReceiptId:             "serve-restore-receipt-" + r.GetPlanChangeId(),
		Outcome:               api.Observation_OBSERVATION_CONFIRMED,
	}, nil
}

type pcServeLegacyStub struct {
	api.ServeAgentCoordinationClient
	retired bool
}

func (s *pcServeLegacyStub) Retire(_ context.Context, r *api.RuntimeStopCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	s.retired = true
	return &api.Operation{
		OperationId:       "serve-retire-op-1",
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_SERVE,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RUNTIME_RETIRE,
		ResourceId:        r.GetRuntimeInstanceId(),
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_RETIREMENT,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
	}, nil
}

func (s *pcServeLegacyStub) ReadRuntime(_ context.Context, r *api.RuntimeReadbackRequest, _ ...grpc.CallOption) (*api.RuntimeReadback, error) {
	return &api.RuntimeReadback{
		WorkspaceId:       r.GetWorkspaceId(),
		DeploymentId:      r.GetDeploymentId(),
		RuntimeInstanceId: r.GetRuntimeInstanceId(),
		State:             api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_TERMINATED,
		Outcome:           api.Observation_OBSERVATION_CONFIRMED,
		ObservedAt:        timestamppb.Now(),
	}, nil
}

type pcLedgerStub struct {
	api.LedgerPlanChangeEvidenceClient
	receipts       []*api.AppendPlanChangeReceiptRequest
	refundReceipts []*api.AppendPlanChangeRefundReceiptRequest
}

func (l *pcLedgerStub) AppendPlanChangeReceipt(_ context.Context, r *api.AppendPlanChangeReceiptRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	l.receipts = append(l.receipts, proto.Clone(r).(*api.AppendPlanChangeReceiptRequest))
	id := "receipt-" + r.GetOwnerEvidenceReference()
	if strings.TrimSpace(r.GetEvidence().GetChargeOperationId()) != "" && r.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE {
		id = "receipt-charge-" + r.GetEvidence().GetPlanChangeId()
	}
	return &api.Receipt{
		Id:          id,
		Kind:        r.GetKind(),
		Owner:       api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId: proto.String(r.GetEvidence().GetPlanChangeId()),
		Outcome:     api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
		CreatedAt:   timestamppb.Now(),
	}, nil
}

func (l *pcLedgerStub) AppendPlanChangeRefundReceipt(_ context.Context, r *api.AppendPlanChangeRefundReceiptRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	l.refundReceipts = append(l.refundReceipts, proto.Clone(r).(*api.AppendPlanChangeRefundReceiptRequest))
	return &api.Receipt{
		Id:          "receipt-refund-" + r.GetOwnerEvidenceReference(),
		Kind:        r.GetKind(),
		Owner:       api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId: proto.String(r.GetEvidence().GetPlanChangeId()),
		Outcome:     api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
		CreatedAt:   timestamppb.Now(),
	}, nil
}

type pcLedgerLegacyStub struct {
	api.LedgerCoordinationClient
	byRef map[string]*api.Receipt
}

func (l *pcLedgerLegacyStub) AppendReceipt(_ context.Context, r *api.AppendReceiptRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	if l.byRef == nil {
		l.byRef = map[string]*api.Receipt{}
	}
	rec := proto.Clone(r.GetReceipt()).(*api.Receipt)
	rec.Id = "receipt-del-" + r.GetOwnerEvidenceReference()
	rec.CreatedAt = timestamppb.Now()
	l.byRef[r.GetOwnerEvidenceReference()] = rec
	return proto.Clone(rec).(*api.Receipt), nil
}

func (l *pcLedgerLegacyStub) ReadReceiptByReference(_ context.Context, r *api.GetReceiptByReferenceRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	rec, ok := l.byRef[r.GetOwnerEvidenceReference()]
	if !ok {
		return nil, status.Error(codes.NotFound, "receipt not found")
	}
	return proto.Clone(rec).(*api.Receipt), nil
}

type pcFixture struct {
	db       *sql.DB
	service  *Service
	call     *api.CallContext
	ctx      context.Context
	catalog  *pcCatalogStub
	identity *pcIdentityStub
	fabric   *pcFabricStub
	gwPC     *pcGatewayPlanChangeStub
	gwLegacy *pcGatewayLegacyStub
	servePC  *pcServeStub
	ledgerPC *pcLedgerStub
	pStart   time.Time
	pEnd     time.Time
	now      time.Time
}

func setupPlanChangeWorkspace(t *testing.T, db *sql.DB, renewalMode string, consentID string) pcFixture {
	t.Helper()
	ctx := t.Context()
	store, err := ownerstore.New(db, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	pStart := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	pEnd := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	deployQuote := &api.Quote{
		Id:                   "quote-launch-1",
		Status:               api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED,
		Purpose:              api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY,
		CapabilityVersionId:  proto.String("cap-v1"),
		ComputePlanId:        "c-small",
		StoragePlanId:        "s-10",
		PeriodMonths:         1,
		TotalUsdMicros:       10_000_000,
		PeriodStart:          timestamppb.New(pStart),
		PeriodEnd:            timestamppb.New(pEnd),
		PricePolicyVersionId: "pp-v1",
		ExpiresAt:            timestamppb.New(now.Add(time.Hour)),
	}
	deploySnap := wire(&api.QuoteAcceptance{
		Quote:          deployQuote,
		ResourcePlan:   &api.ResourcePlanSnapshot{ComputePlanId: "c-small", StoragePlanId: "s-10", PrepaidMonths: 1, BillingMode: "PREPAID_MONTHLY"},
		WorkspaceId:    "ws-pc-1",
		ObligationId:   "op-launch-1",
		AcceptanceId:   "accept-launch-1",
		SnapshotDigest: "sha256:" + strings.Repeat("a", 64),
	})
	launchResult, _ := json.Marshal(orderResult{
		GrantID:       "grant-launch-1",
		ResourceSetID: "rs-pc-1",
		RuntimeCommand: wire(&api.RuntimeDeployCommand{
			WorkspaceId:                "ws-pc-1",
			DeploymentId:               "dep-pc-1",
			RuntimeInstanceId:          "rt-pc-1",
			DeploymentDescriptorDigest: "sha256:" + strings.Repeat("e", 64),
			ExecutionEpoch:             1,
		}),
	})

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.workspaces(id,tenant_id,name,status,compute_plan_id,storage_plan_id,created_by,version) VALUES('ws-pc-1','tenant-pc-1','PC Workspace','active','c-small','s-10','actor-1',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,request_id,accepted_input,result,observation_result,completed_at) VALUES('op-launch-1','tenant-pc-1','actor-1','create_workspace','ws-pc-1','succeeded','succeeded','req-launch-1','{}'::jsonb,$1,'confirmed',now())`, launchResult); err != nil {
		t.Fatal(err)
	}
	var consentNull sql.NullString
	var consentSnap []byte
	if renewalMode == "automatic" {
		consentNull = sql.NullString{String: consentID, Valid: true}
		consentSnap = []byte(`{"consentId":"` + consentID + `"}`)
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO workspace.subscriptions(
			id,workspace_id,accepted_quote_id,accepted_quote_snapshot,billing_subject_ref,
			current_period_start,current_period_end,last_charge_wallet_operation_id,
			period_months,provenance,renewal_mode,renewal_consent_id,renewal_consent_snapshot,
			renewal_settings_version,version,current_price_policy_version_id,
			current_monthly_usd_micros,billing_anchor_day
		) VALUES('sub-pc-1','ws-pc-1','quote-launch-1',$1,'tenant:tenant-pc-1',$2,$3,'wallet-launch-1',1,'quoted',$4,$5,$6,0,0,'pp-v1',10000000,1)`,
		[]byte(deploySnap), pStart, pEnd, renewalMode, consentNull, consentSnap); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO workspace.subscription_periods(
			id,subscription_id,quote_id,accepted_quote_snapshot,period_start,period_end,
			billing_key,charge_wallet_operation_id,charge_receipt_id,provenance
		) VALUES('period-launch-1','sub-pc-1','quote-launch-1',$1,$2,$3,'billing:op-launch-1','wallet-launch-1','receipt-launch-1','quoted')`,
		[]byte(deploySnap), pStart, pEnd); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}

	call, callCtx := deletionCallContext("tenant-pc-1")
	execPlan := &api.ProviderPlanChangeExecutionPlan{
		Reference: &api.ProviderPlanChangeExecutionPlanReference{
			Id:                "ep-1",
			Digest:            "sha256:" + strings.Repeat("b", 64),
			Strategy:          api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_IN_PLACE_RESIZE,
			ApprovalReceiptId: "prep-1",
		},
		WorkspaceId:         "ws-pc-1",
		SourceResourceSetId: "rs-pc-1",
		Target:              &api.ResourcePlanSnapshot{ComputePlanId: "c-large", StoragePlanId: "s-10", Vcpus: 4, MemoryMib: 8192, CapacityGib: 10, PrepaidMonths: 1, BillingMode: "PREPAID_MONTHLY"},
	}

	cat := &pcCatalogStub{quotes: map[string]*api.QuoteAcceptance{}}
	ident := &pcIdentityStub{}
	fab := &pcFabricStub{readback: &api.ResourceReadback{
		ResourceSetId: "rs-pc-1", WorkspaceId: "ws-pc-1", ResourceVersion: "rv-1", Outcome: api.Observation_OBSERVATION_CONFIRMED,
		ExecutionResources: &api.ResourceExecutionBinding{AccountId: "acc-1", ComputeAllocationId: "c-1", StorageVolumeId: "v-1", DataAttachmentId: "att-1", DataAttachmentOperationId: "attop-1"},
	}}
	gwPC := &pcGatewayPlanChangeStub{walletOps: map[string]*api.WalletOperation{}}
	gwLegacy := &pcGatewayLegacyStub{
		walletOps: gwPC.walletOps,
		baseOp: &api.WalletOperation{
			Id: "wallet-launch-1", WorkspaceId: proto.String("ws-pc-1"), Kind: api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE,
			Status: api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED, AmountUsdMicros: 10_000_000,
			ReceiptId: proto.String("receipt-launch-1"), ExternalReference: proto.String("ext-launch-1"),
		},
	}
	servePC := &pcServeStub{}
	ledgerPC := &pcLedgerStub{}

	svc := &Service{
		Store:                store,
		Auth:                 ownerservice.NewAuthorizer(owneridentity.Workspace, &modelReadIdentity{}),
		Catalog:              cat,
		Fabric:               fab,
		FabricPlanTransition: &pcFabricPlanTransitionStub{execPlan: execPlan},
		Identity:             ident,
		Ledger:               &pcLedgerLegacyStub{},
		LedgerPlanChange:     ledgerPC,
		Serve:                &pcServeLegacyStub{},
		ServePlanChange:      servePC,
		Gateway:              gwLegacy,
		GatewayPlanChange:    gwPC,
		accessNow:            func() time.Time { return now },
	}
	gwPC.service = svc

	return pcFixture{
		db: db, service: svc, call: call, ctx: callCtx,
		catalog: cat, identity: ident, fabric: fab, gwPC: gwPC, gwLegacy: gwLegacy,
		servePC: servePC, ledgerPC: ledgerPC, pStart: pStart, pEnd: pEnd, now: now,
	}
}

func buildUpgradeQuoteOffer(t *testing.T, state *api.SubscriptionPlanState, quoteID string, quoteAt time.Time, targetMonthly int64, runtimeReq api.QuoteRuntimeReadbackRequirementEnum) *api.QuoteAcceptance {
	t.Helper()
	pStartMs := state.GetPeriodStartMilliseconds()
	pEndMs := state.GetPeriodEndMilliseconds()
	qAtMs := quoteAt.UTC().UnixMilli()
	periodMs := pEndMs - pStartMs
	remMs := pEndMs - qAtMs
	var charge int64
	if targetMonthly > state.GetAcceptedMonthlyUsdMicros() {
		delta := targetMonthly - state.GetAcceptedMonthlyUsdMicros()
		num := new(big.Int).Mul(big.NewInt(delta), big.NewInt(remMs))
		den := big.NewInt(periodMs)
		num.Add(num, new(big.Int).Sub(den, big.NewInt(1))).Quo(num, den)
		charge = num.Int64()
	}
	targetPlan := &api.ResourcePlanSnapshot{
		ComputePlanId: "c-large", StoragePlanId: "s-10", Vcpus: 4, MemoryMib: 8192, CapacityGib: 10, PrepaidMonths: 1, BillingMode: "PREPAID_MONTHLY",
	}
	calc := &api.PlanChangeCalculation{
		PolicyVersion:                 api.PlanChangeCalculationPolicyVersionEnum_PLAN_CHANGE_CALCULATION_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		Kind:                          api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_UPGRADE_IMMEDIATE,
		TransitionId:                  "tr-" + quoteID,
		SourceSubscriptionId:          state.GetSubscriptionId(),
		SourceSubscriptionVersion:     state.GetSubscriptionVersion(),
		SourcePeriodId:                state.GetCurrentPeriodId(),
		SourceComputePlanId:           state.GetComputePlanId(),
		SourceStoragePlanId:           state.GetStoragePlanId(),
		TargetComputePlanId:           "c-large",
		TargetStoragePlanId:           "s-10",
		SourcePricePolicyVersionId:    state.GetAcceptedPricePolicyVersionId(),
		TargetPricePolicyVersionId:    "pp-large-v1",
		SourceMonthlyUsdMicros:        state.GetAcceptedMonthlyUsdMicros(),
		TargetMonthlyUsdMicros:        targetMonthly,
		QuoteAt:                       timestamppb.New(time.UnixMilli(qAtMs).UTC()),
		PeriodStart:                   state.GetPeriodStart(),
		PeriodEnd:                     state.GetPeriodEnd(),
		ChargeUsdMicros:               charge,
		PlannedEffectiveAt:            timestamppb.New(time.UnixMilli(qAtMs).UTC()),
		ExecutionPlanId:               "ep-1",
		ExecutionPlanDigest:           "sha256:" + strings.Repeat("b", 64),
		QuoteAtMilliseconds:           qAtMs,
		PeriodStartMilliseconds:       pStartMs,
		PeriodEndMilliseconds:         pEndMs,
		SourceFinancialSnapshotDigest: state.GetSourceFinancialSnapshotDigest(),
	}
	ver := state.GetSubscriptionVersion()
	return &api.QuoteAcceptance{
		Quote: &api.Quote{
			Id:                            quoteID,
			Purpose:                       api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESIZE,
			WorkspaceId:                   proto.String(state.GetWorkspaceId()),
			ComputePlanId:                 "c-large",
			StoragePlanId:                 "s-10",
			PeriodMonths:                  1,
			PeriodStart:                   state.GetPeriodStart(),
			PeriodEnd:                     state.GetPeriodEnd(),
			PricePolicyVersionId:          "pp-large-v1",
			RefundPolicyVersionId:         contracts.WorkspaceRefundPolicyVersion,
			RetentionPolicyVersionId:      "ret-v1",
			TotalUsdMicros:                charge,
			Status:                        api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED,
			ExpiresAt:                     timestamppb.New(quoteAt.Add(time.Hour)),
			SourceSubscriptionVersion:     &ver,
			PlanChangeCalculation:         calc,
			RuntimeReadbackRequirement:    runtimeReq,
		},
		ResourcePlan:                  targetPlan,
		SourceFinancialSnapshotBytes:  state.GetSourceFinancialSnapshotBytes(),
		SourceFinancialSnapshotDigest: proto.String(state.GetSourceFinancialSnapshotDigest()),
	}
}

func buildDowngradeQuoteOffer(t *testing.T, state *api.SubscriptionPlanState, quoteID string, quoteAt time.Time, targetMonthly int64) *api.QuoteAcceptance {
	t.Helper()
	pStartMs := state.GetPeriodStartMilliseconds()
	pEndMs := state.GetPeriodEndMilliseconds()
	qAtMs := quoteAt.UTC().UnixMilli()
	targetPlan := &api.ResourcePlanSnapshot{
		ComputePlanId: "c-large", StoragePlanId: "s-10", Vcpus: 4, MemoryMib: 8192, CapacityGib: 10, PrepaidMonths: 1, BillingMode: "PREPAID_MONTHLY",
	}
	calc := &api.PlanChangeCalculation{
		PolicyVersion:                 api.PlanChangeCalculationPolicyVersionEnum_PLAN_CHANGE_CALCULATION_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		Kind:                          api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_DOWNGRADE_NEXT_PERIOD,
		TransitionId:                  "tr-" + quoteID,
		SourceSubscriptionId:          state.GetSubscriptionId(),
		SourceSubscriptionVersion:     state.GetSubscriptionVersion(),
		SourcePeriodId:                state.GetCurrentPeriodId(),
		SourceComputePlanId:           state.GetComputePlanId(),
		SourceStoragePlanId:           state.GetStoragePlanId(),
		TargetComputePlanId:           "c-large",
		TargetStoragePlanId:           "s-10",
		SourcePricePolicyVersionId:    state.GetAcceptedPricePolicyVersionId(),
		TargetPricePolicyVersionId:    "pp-down-v1",
		SourceMonthlyUsdMicros:        state.GetAcceptedMonthlyUsdMicros(),
		TargetMonthlyUsdMicros:        targetMonthly,
		QuoteAt:                       timestamppb.New(time.UnixMilli(qAtMs).UTC()),
		PeriodStart:                   state.GetPeriodStart(),
		PeriodEnd:                     state.GetPeriodEnd(),
		ChargeUsdMicros:               0,
		PlannedEffectiveAt:            state.GetPeriodEnd(),
		ExecutionPlanId:               "ep-1",
		ExecutionPlanDigest:           "sha256:" + strings.Repeat("b", 64),
		QuoteAtMilliseconds:           qAtMs,
		PeriodStartMilliseconds:       pStartMs,
		PeriodEndMilliseconds:         pEndMs,
		SourceFinancialSnapshotDigest: state.GetSourceFinancialSnapshotDigest(),
		NextPeriod: &api.NextPeriodPlanQuote{
			PeriodStart:          state.GetNextPeriodStart(),
			PeriodEnd:            state.GetNextPeriodEnd(),
			TotalUsdMicros:       targetMonthly,
			PricePolicyVersionId: "pp-down-v1",
		},
	}
	ver := state.GetSubscriptionVersion()
	return &api.QuoteAcceptance{
		Quote: &api.Quote{
			Id:                         quoteID,
			Purpose:                    api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESIZE,
			WorkspaceId:                proto.String(state.GetWorkspaceId()),
			ComputePlanId:              "c-large",
			StoragePlanId:              "s-10",
			PeriodMonths:               1,
			PeriodStart:                state.GetNextPeriodStart(),
			PeriodEnd:                  state.GetNextPeriodEnd(),
			PricePolicyVersionId:       "pp-down-v1",
			RefundPolicyVersionId:      contracts.WorkspaceRefundPolicyVersion,
			RetentionPolicyVersionId:   "ret-v1",
			TotalUsdMicros:             targetMonthly,
			Status:                     api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED,
			ExpiresAt:                  timestamppb.New(quoteAt.Add(time.Hour)),
			SourceSubscriptionVersion:  &ver,
			PlanChangeCalculation:      calc,
			RuntimeReadbackRequirement: api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED,
		},
		ResourcePlan:                  targetPlan,
		SourceFinancialSnapshotBytes:  state.GetSourceFinancialSnapshotBytes(),
		SourceFinancialSnapshotDigest: proto.String(state.GetSourceFinancialSnapshotDigest()),
	}
}

func TestReadSubscriptionPlanStateSupportsVersionZeroAndDigestPostgres(t *testing.T) {
	db := runtimeDatabase(t)
	f := setupPlanChangeWorkspace(t, db, "manual", "")
	catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())

	// 1. version = 0 works with exact SHA-256 over immutable bytes.
	st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{
		Context: f.call, WorkspaceId: "ws-pc-1",
	})
	if err != nil {
		t.Fatalf("ReadSubscriptionPlanState(v0): %v", err)
	}
	if st0.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || st0.GetSubscriptionVersion() != 0 ||
		!st0.GetRuntimeReadbackRequired() || st0.GetCurrentApplicationDeploymentId() != "dep-pc-1" {
		t.Fatalf("unexpected v0 state: %+v", st0)
	}
	sum := sha256.Sum256(st0.GetSourceFinancialSnapshotBytes())
	if "sha256:"+hex.EncodeToString(sum[:]) != st0.GetSourceFinancialSnapshotDigest() {
		t.Fatalf("snapshot digest mismatch: %q", st0.GetSourceFinancialSnapshotDigest())
	}

	// 2. version >= 1 also succeeds.
	if _, err := db.ExecContext(f.ctx, `UPDATE workspace.subscriptions SET version = 2 WHERE id = 'sub-pc-1'`); err != nil {
		t.Fatal(err)
	}
	st2, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
	if err != nil || st2.GetSubscriptionVersion() != 2 {
		t.Fatalf("ReadSubscriptionPlanState(v2): st=%v err=%v", st2, err)
	}

	// 3. Legacy/imported subscription missing authoritative accepted price is refused rather than fabricated.
	if _, err := db.ExecContext(f.ctx, `UPDATE workspace.subscriptions SET provenance='legacy_import', accepted_quote_id=NULL, accepted_quote_snapshot=NULL, legacy_purchase_id='lp-1', legacy_obligation_snapshot='{}'::jsonb, current_price_policy_version_id=NULL, current_monthly_usd_micros=NULL WHERE id='sub-pc-1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition when authoritative price missing, got %v", err)
	}
}

func TestResizeWorkspaceImmediatePaidUpgradeAndReadbackPostgres(t *testing.T) {
	db := runtimeDatabase(t)
	f := setupPlanChangeWorkspace(t, db, "manual", "")
	catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())

	st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
	if err != nil {
		t.Fatal(err)
	}
	// Stale subscription version quote must be rejected cleanly with SUBSCRIPTION_VERSION_CONFLICT.
	staleQuote := buildUpgradeQuoteOffer(t, st0, "quote-stale-ver", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
	staleQuote.Quote.PlanChangeCalculation.SourceSubscriptionVersion = 99
	f.catalog.quotes["quote-stale-ver"] = staleQuote
	f.call.IdempotencyKey = "idem-stale"
	if _, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
		Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-stale-ver"},
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected stale version FailedPrecondition, got %v", err)
	}

	// Happy path paid upgrade at subscription version 0.
	offer := buildUpgradeQuoteOffer(t, st0, "quote-up-paid", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
	f.catalog.quotes["quote-up-paid"] = offer
	f.call.IdempotencyKey = "idem-up-paid-1"
	op, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
		Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-paid"},
	})
	if err != nil {
		t.Fatalf("ResizeWorkspace: %v", err)
	}
	if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		op.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_RESIZE_WORKSPACE ||
		!strings.HasPrefix(op.GetResourceId(), "pc_") {
		t.Fatalf("unexpected operation: %+v", op)
	}
	if f.gwPC.debitSuppCalls != 1 || f.servePC.calls != 1 || len(f.fabric.resizeCmds) != 1 || len(f.ledgerPC.receipts) != 2 {
		t.Fatalf("calls debit=%d serve=%d fabric=%d ledger=%d", f.gwPC.debitSuppCalls, f.servePC.calls, len(f.fabric.resizeCmds), len(f.ledgerPC.receipts))
	}

	// Readbacks via GetPlanChange & ListPlanChanges match applied state.
	gotPC, err := f.service.GetPlanChange(f.ctx, &api.GetPlanChangeRpcRequest{Context: f.call, WorkspaceId: "ws-pc-1", PlanChangeId: op.GetResourceId()})
	if err != nil {
		t.Fatalf("GetPlanChange: %v", err)
	}
	if gotPC.GetStatus() != api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_APPLIED ||
		gotPC.GetChargeStatus() != api.PlanChangeChargeStatusEnum_PLAN_CHANGE_CHARGE_STATUS_ENUM_CONFIRMED ||
		gotPC.GetTargetComputePlanId() != "c-large" || gotPC.GetSourceSubscriptionVersion() != 0 {
		t.Fatalf("unexpected GetPlanChange: %+v", gotPC)
	}
	page, err := f.service.ListPlanChanges(f.ctx, &api.ListPlanChangesRpcRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
	if err != nil || len(page.GetItems()) != 1 || page.GetItems()[0].GetId() != op.GetResourceId() {
		t.Fatalf("unexpected ListPlanChanges: page=%v err=%v", page, err)
	}

	// Supplemental charge persisted & subscription version incremented to 1.
	var suppAmt int64
	var newSubVer int64
	if err := db.QueryRowContext(f.ctx, `SELECT confirmed_amount_usd_micros FROM workspace.supplemental_charges WHERE plan_change_id=$1`, op.GetResourceId()).Scan(&suppAmt); err != nil || suppAmt != offer.GetQuote().GetTotalUsdMicros() {
		t.Fatalf("supplemental charge=%d want=%d err=%v", suppAmt, offer.GetQuote().GetTotalUsdMicros(), err)
	}
	if err := db.QueryRowContext(f.ctx, `SELECT version FROM workspace.subscriptions WHERE id='sub-pc-1'`).Scan(&newSubVer); err != nil || newSubVer != 1 {
		t.Fatalf("subscription version=%d want=1 err=%v", newSubVer, err)
	}
}

func TestResizeWorkspaceZeroAmountUpgradeNeverInvokesGatewayPostgres(t *testing.T) {
	db := runtimeDatabase(t)
	f := setupPlanChangeWorkspace(t, db, "manual", "")
	catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())

	st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
	if err != nil {
		t.Fatal(err)
	}
	// Equal price => $0 supplement; NOT_APPLICABLE runtime skips Serve restore cleanly.
	offer := buildUpgradeQuoteOffer(t, st0, "quote-up-zero", f.now, 10_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE)
	f.catalog.quotes["quote-up-zero"] = offer
	f.call.IdempotencyKey = "idem-up-zero"

	op, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
		Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-zero"},
	})
	if err != nil {
		t.Fatalf("ResizeWorkspace(zero): %v", err)
	}
	if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("expected SUCCEEDED, got %+v", op)
	}
	if f.gwPC.debitSuppCalls != 0 || f.servePC.calls != 0 || len(f.fabric.resizeCmds) != 1 || len(f.ledgerPC.receipts) != 2 {
		t.Fatalf("expected 0 Gateway/0 Serve calls, got debit=%d serve=%d fabric=%d ledger=%d", f.gwPC.debitSuppCalls, f.servePC.calls, len(f.fabric.resizeCmds), len(f.ledgerPC.receipts))
	}
	if f.fabric.resizeCmds[0].GetFundingEvidence().GetZeroAmount() == nil {
		t.Fatalf("expected zero-amount funding evidence passed to Fabric")
	}
}

func TestResizeWorkspaceFailureCompensationAndUnknownFencePostgres(t *testing.T) {
	t.Run("definite failure refunds once", func(t *testing.T) {
		db := runtimeDatabase(t)
		f := setupPlanChangeWorkspace(t, db, "manual", "")
		catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())
		st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
		if err != nil {
			t.Fatal(err)
		}
		offer := buildUpgradeQuoteOffer(t, st0, "quote-up-fail", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
		f.catalog.quotes["quote-up-fail"] = offer
		f.fabric.resizeOp = &api.Operation{
			OperationId:       "fabric_resize_rejected_1",
			Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
			Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESIZE,
			ResourceId:        "rs-pc-1",
			Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED,
			Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_ACTUAL_RESOURCE_EVIDENCE,
			ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED.Enum(),
		}
		f.call.IdempotencyKey = "idem-fail-1"
		op, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-fail"},
		})
		if err != nil {
			t.Fatalf("ResizeWorkspace(fail): %v", err)
		}
		if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED ||
			f.gwPC.refundFailCalls != 1 || len(f.ledgerPC.refundReceipts) != 1 {
			t.Fatalf("expected FAILED + 1 refund + 1 refund receipt, got op=%v refund=%d rec=%d", op.GetStatus(), f.gwPC.refundFailCalls, len(f.ledgerPC.refundReceipts))
		}
		var wsCompute string
		if err := db.QueryRowContext(f.ctx, `SELECT compute_plan_id FROM workspace.workspaces WHERE id='ws-pc-1'`).Scan(&wsCompute); err != nil || wsCompute != "c-small" {
			t.Fatalf("workspace should remain c-small, got %q err=%v", wsCompute, err)
		}
	})

	t.Run("irreversible needs_attention never refunds", func(t *testing.T) {
		db := runtimeDatabase(t)
		f := setupPlanChangeWorkspace(t, db, "manual", "")
		catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())
		st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
		if err != nil {
			t.Fatal(err)
		}
		offer := buildUpgradeQuoteOffer(t, st0, "quote-up-attn", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
		f.catalog.quotes["quote-up-attn"] = offer
		f.fabric.resizeOp = &api.Operation{
			OperationId:       "fabric_resize_attn_1",
			Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
			Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESIZE,
			ResourceId:        "rs-pc-1",
			Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_NEEDS_ATTENTION,
			Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_ACTUAL_RESOURCE_EVIDENCE,
			ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_UNKNOWN.Enum(),
		}
		f.call.IdempotencyKey = "idem-attn-1"
		op, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-attn"},
		})
		if err != nil {
			t.Fatalf("ResizeWorkspace(attn): %v", err)
		}
		if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_NEEDS_ATTENTION || f.gwPC.refundFailCalls != 0 {
			t.Fatalf("expected NEEDS_ATTENTION + 0 refunds, got status=%v refunds=%d", op.GetStatus(), f.gwPC.refundFailCalls)
		}
		gwCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.Tenant.Service())
		if _, err := f.service.ReadPlanChangeFailure(gwCtx, &api.ReadPlanChangeFailureRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", PlanChangeId: op.GetResourceId(), FailureReceiptId: "any",
		}); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("expected ReadPlanChangeFailure refused for needs_attention, got %v", err)
		}
	})

	t.Run("transient unknown keeps awaiting_confirmation and never refunds", func(t *testing.T) {
		db := runtimeDatabase(t)
		f := setupPlanChangeWorkspace(t, db, "manual", "")
		catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())
		st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
		if err != nil {
			t.Fatal(err)
		}
		offer := buildUpgradeQuoteOffer(t, st0, "quote-up-unk", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
		f.catalog.quotes["quote-up-unk"] = offer
		f.fabric.resizeErr = status.Error(codes.Unavailable, "transient timeout")
		f.call.IdempotencyKey = "idem-unk-1"
		op, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-unk"},
		})
		if err != nil {
			t.Fatalf("ResizeWorkspace(unknown): %v", err)
		}
		if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION || f.gwPC.refundFailCalls != 0 {
			t.Fatalf("expected AWAITING_CONFIRMATION + 0 refunds, got status=%v refunds=%d", op.GetStatus(), f.gwPC.refundFailCalls)
		}
	})
}

func TestScheduledDowngradeCancelRenewGuardAndAutoSweepPostgres(t *testing.T) {
	t.Run("manual renew guard, cancel CAS and expiry", func(t *testing.T) {
		db := runtimeDatabase(t)
		f := setupPlanChangeWorkspace(t, db, "manual", "")
		catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())

		st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
		if err != nil {
			t.Fatal(err)
		}
		down1 := buildDowngradeQuoteOffer(t, st0, "quote-down-1", f.now, 5_000_000)
		f.catalog.quotes["quote-down-1"] = down1
		f.call.IdempotencyKey = "idem-down-1"
		schedOp, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-down-1"},
		})
		if err != nil {
			t.Fatalf("ResizeWorkspace(downgrade): %v", err)
		}
		if schedOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
			t.Fatalf("expected SUCCEEDED schedule commit, got %+v", schedOp)
		}
		pcID1 := schedOp.GetResourceId()

		// RenewWorkspace with standard old-price renew quote must be rejected while scheduled downgrade exists!
		renewOffer := &api.QuoteAcceptance{
			Quote: &api.Quote{
				Id:                   "quote-renew-bypass",
				Purpose:              api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RENEW,
				WorkspaceId:          proto.String("ws-pc-1"),
				ComputePlanId:        "c-small",
				StoragePlanId:        "s-10",
				PeriodMonths:         1,
				TotalUsdMicros:       10_000_000,
				Status:               api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED,
				PricePolicyVersionId: "pp-v1",
				ExpiresAt:            timestamppb.New(f.now.Add(time.Hour)),
			},
			ResourcePlan: &api.ResourcePlanSnapshot{ComputePlanId: "c-small", StoragePlanId: "s-10", PrepaidMonths: 1, BillingMode: "PREPAID_MONTHLY"},
		}
		f.catalog.quotes["quote-renew-bypass"] = renewOffer
		f.call.IdempotencyKey = "idem-renew-bypass"
		if _, err := f.service.RenewWorkspace(f.ctx, &api.RenewWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-renew-bypass"},
		}); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("expected RenewWorkspace refused while scheduled downgrade exists, got %v", err)
		}

		// CancelPlanChange CAS: stale schedule_version fails with Aborted; matching succeeds.
		f.call.IdempotencyKey = "idem-cancel-stale"
		if _, err := f.service.CancelPlanChange(f.ctx, &api.CancelPlanChangeRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", PlanChangeId: pcID1,
			Body: &api.CancelPlanChangeRequest{ExpectedScheduleVersion: 99, Reason: "stale"},
		}); status.Code(err) != codes.Aborted {
			t.Fatalf("expected Aborted on stale schedule version, got %v", err)
		}
		f.call.IdempotencyKey = "idem-cancel-ok"
		cancelOp, err := f.service.CancelPlanChange(f.ctx, &api.CancelPlanChangeRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", PlanChangeId: pcID1,
			Body: &api.CancelPlanChangeRequest{ExpectedScheduleVersion: 0, Reason: "customer changed mind"},
		})
		if err != nil || cancelOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
			t.Fatalf("CancelPlanChange: op=%v err=%v", cancelOp, err)
		}

		// Schedule second downgrade, verify manual mode does NOT auto-debit at E and expires to suspended.
		down2 := buildDowngradeQuoteOffer(t, st0, "quote-down-2", f.now, 5_000_000)
		f.catalog.quotes["quote-down-2"] = down2
		f.call.IdempotencyKey = "idem-down-2"
		schedOp2, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-down-2"},
		})
		if err != nil {
			t.Fatalf("ResizeWorkspace(downgrade2): %v", err)
		}
		_ = schedOp2.GetResourceId()

		f.service.accessNow = func() time.Time { return f.pEnd.Add(time.Minute) }
		if err := f.service.RunOnce(f.ctx); err != nil {
			t.Fatalf("RunOnce(manual at E): %v", err)
		}
		if f.gwPC.debitSchedCalls != 0 {
			t.Fatalf("manual mode must not auto-debit at E, got %d", f.gwPC.debitSchedCalls)
		}
		var manualWsStatus string
		if err := db.QueryRowContext(f.ctx, `SELECT status FROM workspace.workspaces WHERE id='ws-pc-1'`).Scan(&manualWsStatus); err != nil || manualWsStatus != "suspended" {
			t.Fatalf("expected manual expired workspace suspended, got %q err=%v", manualWsStatus, err)
		}
	})

	t.Run("automatic sweep at period end", func(t *testing.T) {
		dbAuto := runtimeDatabase(t)
		fAuto := setupPlanChangeWorkspace(t, dbAuto, "automatic", "rconsent-1")
		catAuto := ownerservice.WithPeerOwner(fAuto.ctx, owneridentity.ResourceCatalog.Service())
		stAuto, err := fAuto.service.ReadSubscriptionPlanState(catAuto, &api.ReadSubscriptionPlanStateRequest{Context: fAuto.call, WorkspaceId: "ws-pc-1"})
		if err != nil {
			t.Fatal(err)
		}
		downAuto := buildDowngradeQuoteOffer(t, stAuto, "quote-down-auto", fAuto.now, 5_000_000)
		fAuto.catalog.quotes["quote-down-auto"] = downAuto
		fAuto.call.IdempotencyKey = "idem-down-auto"
		schedAuto, err := fAuto.service.ResizeWorkspace(fAuto.ctx, &api.ResizeWorkspaceRpcRequest{
			Context: fAuto.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-down-auto"},
		})
		if err != nil {
			t.Fatalf("ResizeWorkspace(downgrade-auto): %v", err)
		}
		pcID2 := schedAuto.GetResourceId()
		fAuto.service.accessNow = func() time.Time { return fAuto.pEnd.Add(time.Minute) }
		if err := fAuto.service.RunOnce(fAuto.ctx); err != nil {
			t.Fatalf("RunOnce(automatic at E): %v", err)
		}
		if fAuto.gwPC.debitSchedCalls != 1 || fAuto.servePC.calls != 1 {
			var pcKind, pcSt, pcErr, execOp, wSt, sMode, sCons sql.NullString
			var plannedAt time.Time
			_ = dbAuto.QueryRowContext(fAuto.ctx, `SELECT pc.kind, pc.status, pc.error_code, pc.execution_operation_id, pc.planned_effective_at, w.status, s.renewal_mode, s.renewal_consent_id FROM workspace.plan_changes pc JOIN workspace.workspaces w ON w.id=pc.workspace_id JOIN workspace.subscriptions s ON s.id=pc.source_subscription_id WHERE pc.id=$1`, pcID2).Scan(&pcKind, &pcSt, &pcErr, &execOp, &plannedAt, &wSt, &sMode, &sCons)
			var opSt, opStage, opErr, opObs sql.NullString
			_ = dbAuto.QueryRowContext(fAuto.ctx, `SELECT status, stage, error_code, observation_result FROM workspace.operations WHERE id=$1`, execOp.String).Scan(&opSt, &opStage, &opErr, &opObs)
			t.Fatalf("expected 1 scheduled debit & 1 Serve restore, got debit=%d serve=%d (schedAuto=%s kind=%q pcSt=%q pcErr=%q execOp=%q planned=%s now=%s wSt=%q sMode=%q sCons=%q opSt=%q opStage=%q opErr=%q opObs=%q grantReqs=%d)", fAuto.gwPC.debitSchedCalls, fAuto.servePC.calls, schedAuto.GetStatus(), pcKind.String, pcSt.String, pcErr.String, execOp.String, plannedAt.UTC(), fAuto.service.lifecycleNow().UTC(), wSt.String, sMode.String, sCons.String, opSt.String, opStage.String, opErr.String, opObs.String, len(fAuto.identity.grantReqs))
		}
		got2, err := fAuto.service.GetPlanChange(fAuto.ctx, &api.GetPlanChangeRpcRequest{Context: fAuto.call, WorkspaceId: "ws-pc-1", PlanChangeId: pcID2})
		if err != nil || got2.GetStatus() != api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_APPLIED {
			t.Fatalf("expected applied scheduled downgrade, got %+v err=%v", got2, err)
		}
		var periods, confVer int64
		if err := dbAuto.QueryRowContext(fAuto.ctx, `SELECT count(*) FROM workspace.subscription_periods WHERE subscription_id='sub-pc-1'`).Scan(&periods); err != nil || periods != 2 {
			t.Fatalf("periods=%d want=2 err=%v", periods, err)
		}
		if err := dbAuto.QueryRowContext(fAuto.ctx, `SELECT confirmed_subscription_version FROM workspace.subscription_period_obligations WHERE plan_change_id=$1`, pcID2).Scan(&confVer); err != nil || confVer != 1 {
			t.Fatalf("confirmed_subscription_version=%d want=1 err=%v", confVer, err)
		}
		var autoWsStatus string
		if err := dbAuto.QueryRowContext(fAuto.ctx, `SELECT status FROM workspace.workspaces WHERE id='ws-pc-1'`).Scan(&autoWsStatus); err != nil || autoWsStatus != "active" {
			t.Fatalf("expected automatic workspace remains active after downgrade, got %q err=%v", autoWsStatus, err)
		}
	})
}

func TestDeleteWorkspacePlanChangeGuardsAndSupplementRefundPostgres(t *testing.T) {
	// 0. Active upgrade_immediate applying blocks DeleteWorkspace with FailedPrecondition.
	t.Run("active upgrade blocks deletion", func(t *testing.T) {
		db := runtimeDatabase(t)
		f := setupPlanChangeWorkspace(t, db, "manual", "")
		catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())
		st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
		if err != nil {
			t.Fatal(err)
		}
		offer := buildUpgradeQuoteOffer(t, st0, "quote-up-block-del", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
		f.catalog.quotes["quote-up-block-del"] = offer
		f.fabric.resizeErr = status.Error(codes.Unavailable, "still resizing")
		f.call.IdempotencyKey = "idem-up-block"
		if _, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-block-del"},
		}); err != nil {
			t.Fatal(err)
		}
		f.call.IdempotencyKey = "idem-del-blocked"
		if _, err := f.service.DeleteWorkspace(f.ctx, &api.DeleteWorkspaceRpcRequest{
			Context: f.call, WorkspaceId: "ws-pc-1",
			Body: &api.DeleteWorkspaceRequest{ConfirmationName: "PC Workspace", AcknowledgeDataDestruction: true},
		}); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("expected FailedPrecondition when active upgrade applying, got %v", err)
		}
	})

	db := runtimeDatabase(t)
	f := setupPlanChangeWorkspace(t, db, "manual", "")
	catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())

	// 1. Apply a paid immediate upgrade first.
	st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
	if err != nil {
		t.Fatal(err)
	}
	offer := buildUpgradeQuoteOffer(t, st0, "quote-up-for-del", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
	f.catalog.quotes["quote-up-for-del"] = offer
	f.call.IdempotencyKey = "idem-up-del"
	upOp, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
		Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-for-del"},
	})
	if err != nil || upOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("upgrade failed: op=%v err=%v", upOp, err)
	}

	// 2. Schedule a downgrade too, then test DeleteWorkspace atomically cancels it & refunds both base + supplement unused portion.
	st1, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
	if err != nil {
		t.Fatal(err)
	}
	downOffer := buildDowngradeQuoteOffer(t, st1, "quote-down-for-del", f.now, 5_000_000)
	f.catalog.quotes["quote-down-for-del"] = downOffer
	f.call.IdempotencyKey = "idem-down-del"
	downOp, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
		Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-down-for-del"},
	})
	if err != nil {
		t.Fatal(err)
	}

	f.call.IdempotencyKey = "idem-delete-ws"
	delOp, err := f.service.DeleteWorkspace(f.ctx, &api.DeleteWorkspaceRpcRequest{
		Context: f.call, WorkspaceId: "ws-pc-1",
		Body: &api.DeleteWorkspaceRequest{ConfirmationName: "PC Workspace", AcknowledgeDataDestruction: true},
	})
	if err != nil {
		t.Fatalf("DeleteWorkspace: %v", err)
	}
	if delOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("expected SUCCEEDED deletion, got %+v", delOp)
	}
	var schedStatus string
	if err := db.QueryRowContext(f.ctx, `SELECT status FROM workspace.plan_changes WHERE id=$1`, downOp.GetResourceId()).Scan(&schedStatus); err != nil || schedStatus != "cancelled" {
		t.Fatalf("expected scheduled downgrade cancelled on deletion, got %q err=%v", schedStatus, err)
	}
	if f.gwPC.refundDelCalls != 1 || len(f.ledgerPC.refundReceipts) != 1 || f.gwPC.lastDelCmd.GetEvidence().GetPlanChangeId() != upOp.GetResourceId() {
		t.Fatalf("expected 1 supplement deletion refund & receipt, got refund=%d rec=%d cmd=%v", f.gwPC.refundDelCalls, len(f.ledgerPC.refundReceipts), f.gwPC.lastDelCmd)
	}
}

func TestUpdatePlanChangeRowRejectsStaleLeaseAndTerminalOverwritePostgres(t *testing.T) {
	db := runtimeDatabase(t)
	f := setupPlanChangeWorkspace(t, db, "manual", "")
	catCtx := ownerservice.WithPeerOwner(f.ctx, owneridentity.ResourceCatalog.Service())

	st0, err := f.service.ReadSubscriptionPlanState(catCtx, &api.ReadSubscriptionPlanStateRequest{Context: f.call, WorkspaceId: "ws-pc-1"})
	if err != nil {
		t.Fatal(err)
	}
	offer := buildUpgradeQuoteOffer(t, st0, "quote-up-fence", f.now, 40_000_000, api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED)
	f.catalog.quotes["quote-up-fence"] = offer
	f.call.IdempotencyKey = "idem-up-fence"
	upOp, err := f.service.ResizeWorkspace(f.ctx, &api.ResizeWorkspaceRpcRequest{
		Context: f.call, WorkspaceId: "ws-pc-1", Body: &api.ApplyQuoteRequest{QuoteId: "quote-up-fence"},
	})
	if err != nil || upOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("upgrade failed: op=%v err=%v", upOp, err)
	}

	storedOp, err := f.service.Store.ReadOperation(f.ctx, upOp.GetOperationId())
	if err != nil {
		t.Fatal(err)
	}
	err = f.service.updatePlanChangeRow(f.ctx, storedOp, "lease_stale_expired", upOp.GetResourceId(), "failed", "rejected", "PLAN_CHANGE_QUOTE_STALE", "", "", "", planChangeActualOutcome{
		DeliveryOutcome: "failed",
		ResourceOutcome: "unchanged",
	})
	if status.Code(err) != codes.Aborted {
		t.Fatalf("expected codes.Aborted on stale lease/terminal plan_change overwrite, got %v", err)
	}
	var pcStatus string
	if err := db.QueryRowContext(f.ctx, `SELECT status FROM workspace.plan_changes WHERE id=$1`, upOp.GetResourceId()).Scan(&pcStatus); err != nil || pcStatus != "applied" {
		t.Fatalf("plan_change status must remain applied, got %q err=%v", pcStatus, err)
	}
}
