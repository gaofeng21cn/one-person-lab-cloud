package eventconsumer

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/ledger/internal/ledger"
)

func samplePlanChangeCalcAndEvidence(workspaceID, planChangeID string, chargeMicros int64, chargeOpID string) (*api.PlanChangeCalculation, *api.PlanChangeEvidence) {
	quoteAt := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	periodStart := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	digest := "sha256:" + strings.Repeat("d", 64)
	calc := &api.PlanChangeCalculation{
		PolicyVersion:                 api.PlanChangeCalculationPolicyVersionEnum_PLAN_CHANGE_CALCULATION_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		Kind:                          api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_UPGRADE_IMMEDIATE,
		TransitionId:                  "tr-" + planChangeID,
		SourceSubscriptionId:          "sub-1",
		SourceSubscriptionVersion:     2,
		SourcePeriodId:                "period-1",
		SourceComputePlanId:           "compute-2c4g",
		SourceStoragePlanId:           "storage-40g",
		TargetComputePlanId:           "compute-4c8g",
		TargetStoragePlanId:           "storage-80g",
		SourcePricePolicyVersionId:    "ppv-1",
		TargetPricePolicyVersionId:    "ppv-2",
		SourceMonthlyUsdMicros:        20_000_000,
		TargetMonthlyUsdMicros:        40_000_000,
		QuoteAt:                       timestamppb.New(quoteAt),
		PeriodStart:                   timestamppb.New(periodStart),
		PeriodEnd:                     timestamppb.New(periodEnd),
		ChargeUsdMicros:               chargeMicros,
		ExecutionPlanId:               "exec-" + planChangeID,
		ExecutionPlanDigest:           "sha256:" + strings.Repeat("e", 64),
		QuoteAtMilliseconds:           quoteAt.UnixMilli(),
		PeriodStartMilliseconds:       periodStart.UnixMilli(),
		PeriodEndMilliseconds:         periodEnd.UnixMilli(),
		SourceFinancialSnapshotDigest: digest,
	}
	ev := &api.PlanChangeEvidence{
		SchemaVersion:                 1,
		PlanChangeId:                  planChangeID,
		WorkspaceId:                   workspaceID,
		Kind:                          api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_UPGRADE_IMMEDIATE,
		PolicyVersion:                 api.PlanChangeEvidencePolicyVersionEnum_PLAN_CHANGE_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		QuoteId:                       "quote-" + planChangeID,
		SourceSubscriptionId:          "sub-1",
		SourceSubscriptionVersion:     2,
		SourcePeriodId:                "period-1",
		SourceComputePlanId:           "compute-2c4g",
		SourceStoragePlanId:           "storage-40g",
		TargetComputePlanId:           "compute-4c8g",
		TargetStoragePlanId:           "storage-80g",
		SourcePricePolicyVersionId:    "ppv-1",
		TargetPricePolicyVersionId:    "ppv-2",
		QuoteAt:                       timestamppb.New(quoteAt),
		PeriodStart:                   timestamppb.New(periodStart),
		PeriodEnd:                     timestamppb.New(periodEnd),
		ChargeUsdMicros:               chargeMicros,
		AppliedAt:                     timestamppb.New(quoteAt.Add(time.Minute)),
		Outcome:                       api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_APPLIED,
		DeliveryOutcome:               api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_APPLIED,
		ResourceOutcome:               api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_TARGET_CONFIRMED,
		RuntimeReadbackRequirement:    api.PlanChangeEvidenceRuntimeReadbackRequirementEnum_PLAN_CHANGE_EVIDENCE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED,
		QuoteAtMilliseconds:           quoteAt.UnixMilli(),
		PeriodStartMilliseconds:       periodStart.UnixMilli(),
		PeriodEndMilliseconds:         periodEnd.UnixMilli(),
		SourceFinancialSnapshotDigest: digest,
	}
	if chargeOpID != "" {
		ev.ChargeOperationId = proto.String(chargeOpID)
	}
	return calc, ev
}

func TestLedgerPlanChangeReceiptAndFabricReadbackPostgres(t *testing.T) {
	db, s, owners, wsCoord, fabricCoord := coordinatedService(t)
	ctx := context.Background()
	scope := &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-local"}}}
	call := &api.CallContext{
		RequestId:                "req-pc-supp",
		IdempotencyKey:           "pc-supp-1",
		ActorId:                  "actor-local",
		Scope:                    scope,
		AcceptedOperationGrantId: proto.String("grant-pc"),
	}

	// Wire dedicated LedgerPlanChangeEvidence server alongside Coordination on another loopback listener
	// using the same Server instance.
	config := ownerservice.Config{
		Owner: owneridentity.Ledger,
		TLS:   owneridentity.TLSConfig{AllowInsecureLocal: true},
		Peers: map[owneridentity.Service]string{
			owneridentity.Workspace.Service(): coordinationToken,
			owneridentity.Fabric.Service():    coordinationToken,
		},
	}
	grpcSrv, err := s.NewGRPC(config)
	if err != nil {
		t.Fatal(err)
	}
	addr := startCoordinationWire(t, grpcSrv)

	dialPC := func(owner owneridentity.Owner) api.LedgerPlanChangeEvidenceClient {
		opts, err := (owneridentity.TLSConfig{AllowInsecureLocal: true}).DialOptions(owner.Service(), owneridentity.Ledger.Service(), coordinationToken)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := grpc.NewClient(addr, opts...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return api.NewLedgerPlanChangeEvidenceClient(conn)
	}
	wsPC := dialPC(owneridentity.Workspace)
	fabricPC := dialPC(owneridentity.Fabric)
	_ = fabricCoord
	_ = wsCoord

	// Connect ReadReceiptByReference client on same listener as well.
	dialCoord := func(owner owneridentity.Owner) api.LedgerCoordinationClient {
		return coordinationClient(t, addr, owner)
	}
	wsRead := dialCoord(owneridentity.Workspace)
	fabricRead := dialCoord(owneridentity.Fabric)

	calc, ev := samplePlanChangeCalcAndEvidence("workspace-local", "pc-supp-1", 12_500_000, "wallet-op-supp-1")
	suppReq := &api.AppendPlanChangeReceiptRequest{
		Context:                call,
		Kind:                   api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE,
		Evidence:               ev,
		AcceptedCalculation:    calc,
		OwnerEvidenceReference: "pc-supp-1",
	}

	// Non-Workspace peer cannot append PlanChange evidence.
	if _, err := fabricPC.AppendPlanChangeReceipt(ctx, suppReq); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("non-workspace append code = %v, want Unauthenticated", status.Code(err))
	}

	// Unwired Gateway fails closed.
	origGW := s.Gateway
	s.Gateway = nil
	if _, err := wsPC.AppendPlanChangeReceipt(ctx, suppReq); status.Code(err) != codes.Unavailable {
		t.Fatalf("unwired Gateway code = %v, want Unavailable", status.Code(err))
	}
	s.Gateway = origGW

	// Mismatched Gateway charge fails closed.
	now := time.Now().UTC()
	owners.mu.Lock()
	owners.wallet = &api.WalletOperation{
		Id:                        "wallet-op-supp-1",
		WorkspaceId:               proto.String("workspace-local"),
		Kind:                      api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE,
		AmountUsdMicros:           12_500_000,
		Status:                    api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_UNKNOWN,
		Purpose:                   api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_UPGRADE_SUPPLEMENT.Enum(),
		PlanChangeId:              proto.String("pc-supp-1"),
		ReceiptId:                 proto.String("charge-receipt-pc-supp-1"),
		CreatedAt:                 timestamppb.New(now),
		UpdatedAt:                 timestamppb.New(now),
		CoverageStart:             ev.GetQuoteAt(),
		CoverageEnd:               ev.GetPeriodEnd(),
		CoverageStartMilliseconds: proto.Int64(ev.GetQuoteAtMilliseconds()),
		CoverageEndMilliseconds:   proto.Int64(ev.GetPeriodEndMilliseconds()),
	}
	owners.mu.Unlock()
	if _, err := wsPC.AppendPlanChangeReceipt(ctx, suppReq); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unconfirmed Gateway charge code = %v, want FailedPrecondition", status.Code(err))
	}

	// Confirm Gateway wallet operation and append supplemental charge receipt.
	owners.mu.Lock()
	owners.wallet.Status = api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED
	owners.mu.Unlock()

	rcpt, err := wsPC.AppendPlanChangeReceipt(ctx, suppReq)
	if err != nil {
		t.Fatalf("AppendPlanChangeReceipt(SUPPLEMENTAL_CHARGE): %v", err)
	}
	if rcpt.GetId() != "charge-receipt-pc-supp-1" ||
		rcpt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE ||
		rcpt.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
		rcpt.GetOperationId() != "pc-supp-1" ||
		rcpt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED {
		t.Fatalf("unexpected supplemental charge receipt: %+v", rcpt)
	}

	// Idempotent replay returns exact same receipt; conflicting payload returns AlreadyExists.
	replayReq := proto.Clone(suppReq).(*api.AppendPlanChangeReceiptRequest)
	replayReq.Context.IdempotencyKey = "pc-supp-1-retry"
	replayed, err := wsPC.AppendPlanChangeReceipt(ctx, replayReq)
	if err != nil || !proto.Equal(rcpt, replayed) {
		t.Fatalf("replay mismatch: %v / %v", replayed, err)
	}
	conflictReq := proto.Clone(suppReq).(*api.AppendPlanChangeReceiptRequest)
	conflictReq.Evidence.QuoteId = "quote-tampered"
	if _, err := wsPC.AppendPlanChangeReceipt(ctx, conflictReq); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflicting payload code = %v, want AlreadyExists", status.Code(err))
	}

	// Both Workspace and Fabric peers can read the PlanChange receipt via ReadReceiptByReference.
	readReq := &api.GetReceiptByReferenceRequest{
		Context:                replayReq.GetContext(),
		Owner:                  "workspace",
		OwnerEvidenceReference: "pc-supp-1",
	}
	fromWS, err := wsRead.ReadReceiptByReference(ctx, readReq)
	if err != nil || !proto.Equal(fromWS, rcpt) {
		t.Fatalf("Workspace ReadReceiptByReference: rcpt=%v err=%v", fromWS, err)
	}
	fromFabric, err := fabricRead.ReadReceiptByReference(ctx, readReq)
	if err != nil || !proto.Equal(fromFabric, rcpt) {
		t.Fatalf("Fabric ReadReceiptByReference: rcpt=%v err=%v", fromFabric, err)
	}

	// Zero-amount PLAN_CHANGE receipt + NOT_APPLICABLE guard against fake readiness receipt.
	zeroCalc, zeroEv := samplePlanChangeCalcAndEvidence("workspace-local", "pc-zero-1", 0, "")
	zeroEv.RuntimeReadbackRequirement = api.PlanChangeEvidenceRuntimeReadbackRequirementEnum_PLAN_CHANGE_EVIDENCE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE
	zeroEv.RuntimeReadinessReceiptId = proto.String("fake-readiness")
	zeroReq := &api.AppendPlanChangeReceiptRequest{
		Context: &api.CallContext{
			RequestId: "req-pc-zero", IdempotencyKey: "pc-zero-1", ActorId: "actor-local", Scope: scope,
			AcceptedOperationGrantId: proto.String("grant-pc"),
		},
		Kind:                   api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE,
		Evidence:               zeroEv,
		AcceptedCalculation:    zeroCalc,
		OwnerEvidenceReference: "pc-zero-1",
	}
	if _, err := wsPC.AppendPlanChangeReceipt(ctx, zeroReq); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("NOT_APPLICABLE with fake readiness code = %v, want InvalidArgument", status.Code(err))
	}
	zeroEv.RuntimeReadinessReceiptId = nil
	zeroRcpt, err := wsPC.AppendPlanChangeReceipt(ctx, zeroReq)
	if err != nil {
		t.Fatalf("AppendPlanChangeReceipt(zero PLAN_CHANGE): %v", err)
	}
	if zeroRcpt.GetId() == "" || zeroRcpt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED {
		t.Fatalf("unexpected zero receipt: %+v", zeroRcpt)
	}

	// Outcomes: FAILED -> REJECTED, NEEDS_ATTENTION -> UNKNOWN.
	failCalc, failEv := samplePlanChangeCalcAndEvidence("workspace-local", "pc-fail-1", 0, "")
	failEv.Outcome = api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED
	failEv.DeliveryOutcome = api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_FAILED
	failEv.ResourceOutcome = api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_RESTORED
	failRcpt, err := wsPC.AppendPlanChangeReceipt(ctx, &api.AppendPlanChangeReceiptRequest{
		Context: &api.CallContext{
			RequestId: "req-pc-fail", IdempotencyKey: "pc-fail-1", ActorId: "actor-local", Scope: scope,
			AcceptedOperationGrantId: proto.String("grant-pc"),
		},
		Kind:                   api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE,
		Evidence:               failEv,
		AcceptedCalculation:    failCalc,
		OwnerEvidenceReference: "pc-fail-1",
	})
	if err != nil || failRcpt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_REJECTED {
		t.Fatalf("failed PLAN_CHANGE outcome: rcpt=%+v err=%v", failRcpt, err)
	}

	// AppendPlanChangeRefundReceipt verifies Gateway wallet refund equality & stores under refund receipt id.
	refundWallet := &api.WalletOperation{
		Id:                        "wallet-op-refund-1",
		WorkspaceId:               proto.String("workspace-local"),
		Kind:                      api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND,
		AmountUsdMicros:           8_000_000,
		Status:                    api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED,
		Purpose:                   api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SUPPLEMENT_DELETE_UNUSED.Enum(),
		PlanChangeId:              proto.String("pc-supp-1"),
		OriginalChargeOperationId: proto.String("wallet-op-supp-1"),
		ReceiptId:                 proto.String("refund-receipt-pc-supp-1"),
		CreatedAt:                 timestamppb.New(now),
		UpdatedAt:                 timestamppb.New(now),
	}
	owners.mu.Lock()
	owners.wallet = proto.Clone(refundWallet).(*api.WalletOperation)
	owners.mu.Unlock()
	refundReq := &api.AppendPlanChangeRefundReceiptRequest{
		Context: &api.CallContext{
			RequestId: "req-pc-ref", IdempotencyKey: "pc-ref-1", ActorId: "actor-local", Scope: scope,
			AcceptedOperationGrantId: proto.String("grant-pc"),
		},
		Kind:                   api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_DELETION_REFUND,
		OwnerEvidenceReference: "pc-supp-1-del-refund",
		WalletReadback:         refundWallet,
		Evidence: &api.SupplementalRefundEvidence{
			SchemaVersion:                1,
			Purpose:                      api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_SUPPLEMENT_DELETE_UNUSED,
			WorkspaceId:                  "workspace-local",
			PlanChangeId:                 "pc-supp-1",
			OriginalChargeOperationId:    "wallet-op-supp-1",
			OriginalChargeReceiptId:      "charge-receipt-pc-supp-1",
			OriginalConfirmedUsdMicros:   12_500_000,
			RequestedRefundUsdMicros:     8_000_000,
			PolicyVersion:                api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
			DeletionReceiptId:            proto.String("del-rcpt-1"),
			CoverageStartMilliseconds:    ev.GetQuoteAtMilliseconds(),
			CoverageEndMilliseconds:      ev.GetPeriodEndMilliseconds(),
			DeleteConfirmedAtMilliseconds: proto.Int64(ev.GetQuoteAtMilliseconds() + 5*24*3600*1000),
		},
	}
	tamperedRefund := proto.Clone(refundReq).(*api.AppendPlanChangeRefundReceiptRequest)
	tamperedRefund.WalletReadback.ExternalReference = proto.String("forged")
	if _, err := wsPC.AppendPlanChangeRefundReceipt(ctx, tamperedRefund); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("tampered refund wallet readback code = %v, want FailedPrecondition", status.Code(err))
	}

	refundRcpt, err := wsPC.AppendPlanChangeRefundReceipt(ctx, refundReq)
	if err != nil {
		t.Fatalf("AppendPlanChangeRefundReceipt: %v", err)
	}
	if refundRcpt.GetId() != "refund-receipt-pc-supp-1" || refundRcpt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_DELETION_REFUND {
		t.Fatalf("unexpected refund receipt: %+v", refundRcpt)
	}

	// ReadReceiptByReference resolves PlanChangeRefund receipts too.
	readRefund, err := wsRead.ReadReceiptByReference(ctx, &api.GetReceiptByReferenceRequest{
		Context:                refundReq.GetContext(),
		Owner:                  "workspace",
		OwnerEvidenceReference: "pc-supp-1-del-refund",
	})
	if err != nil || !proto.Equal(readRefund, refundRcpt) {
		t.Fatalf("ReadReceiptByReference(refund): rcpt=%v err=%v", readRefund, err)
	}

	// Generic HTTP RecordReceipt / ListReceipts cannot forge or list PlanChange receipts.
	pgStore := ledger.NewPostgresStore(db)
	if _, err := pgStore.RecordReceipt(ctx, ledger.ReceiptInput{
		Type: ledger.PlanChangeReceiptType, Status: "completed", Surface: "cloud",
		WorkspaceID: "workspace-local", IdempotencyKey: "forged-http-pc",
	}); err != ledger.ErrInvalidReceiptInput {
		t.Fatalf("generic RecordReceipt(PlanChangeReceiptType) err = %v, want ErrInvalidReceiptInput", err)
	}
	page, err := pgStore.ListReceipts(ctx, ledger.ReceiptQuery{WorkspaceID: "workspace-local", Limit: 50})
	if err != nil {
		t.Fatalf("ListReceipts: %v", err)
	}
	if len(page.Receipts) != 0 {
		t.Fatalf("generic ListReceipts leaked typed PlanChange receipts: %+v", page.Receipts)
	}
}
