package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

const workspacePlanChangePolicyV1 = "workspace-plan-change-v1"

// DebitSupplement charges a confirmed Workspace upgrade proration supplement at
// most once. Zero-amount upgrades never invoke Gateway and use owner evidence.
func (s *Service) DebitSupplement(ctx context.Context, r *api.PlanChangeSupplementChargeCommand) (*api.WalletOperation, error) {
	tenantID, err := s.planChangePreconditions(ctx, r.GetContext())
	if err != nil {
		return nil, err
	}
	if r == nil ||
		strings.TrimSpace(r.GetWorkspaceId()) == "" ||
		strings.TrimSpace(r.GetPlanChangeId()) == "" ||
		strings.TrimSpace(r.GetSubscriptionPeriodId()) == "" ||
		strings.TrimSpace(r.GetQuoteAcceptanceId()) == "" ||
		strings.TrimSpace(r.GetOriginalChargeIdentity()) == "" ||
		strings.TrimSpace(r.GetSourceFinancialSnapshotDigest()) == "" ||
		r.GetPolicyVersion() != workspacePlanChangePolicyV1 ||
		r.GetSourceSubscriptionVersion() < 0 {
		return nil, status.Error(codes.InvalidArgument, "workspace, plan change, subscription period, quote acceptance, charge identity, policy version, digest and source subscription version are required")
	}
	if r.GetAmountUsdMicros() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "supplement charge amount must be positive; zero-amount plan changes must not invoke Gateway")
	}
	covStartMs, err := resolveTimestampMillis(r.GetCoverageStart(), r.GetCoverageStartMilliseconds())
	if err != nil || covStartMs <= 0 {
		return nil, status.Error(codes.InvalidArgument, "valid coverage start timestamp is required")
	}
	covEndMs, err := resolveTimestampMillis(r.GetCoverageEnd(), r.GetCoverageEndMilliseconds())
	if err != nil || covEndMs <= covStartMs {
		return nil, status.Error(codes.InvalidArgument, "valid coverage end timestamp after coverage start is required")
	}
	if err := s.authorizePlanChangeGateway(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEPLANCHANGESUPPLEMENT, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if s.WorkspacePlanChange == nil {
		return nil, status.Error(codes.Unavailable, "Workspace plan-change readback is not configured")
	}
	pc, err := s.WorkspacePlanChange.ReadPlanChange(ctx, &api.ReadPlanChangeRequest{
		Context:      derivedManagedKeyCall(r.GetContext()),
		WorkspaceId:  r.GetWorkspaceId(),
		PlanChangeId: r.GetPlanChangeId(),
	})
	if err != nil {
		return nil, err
	}
	if err := verifyPlanChangeSupplementMatch(pc, r, covStartMs, covEndMs); err != nil {
		return nil, err
	}
	businessKey := walletBusinessKey(r.GetContext())
	if businessKey == "" {
		businessKey = strings.TrimSpace(r.GetOriginalChargeIdentity())
	}
	fingerprint := hashPlanChangeFingerprint(
		"upgrade_supplement",
		tenantID,
		r.GetWorkspaceId(),
		r.GetPlanChangeId(),
		r.GetSubscriptionPeriodId(),
		r.GetQuoteAcceptanceId(),
		r.GetOriginalChargeIdentity(),
		r.GetPolicyVersion(),
		r.GetSourceFinancialSnapshotDigest(),
		itoa(r.GetSourceSubscriptionVersion()),
		itoa(covStartMs),
		itoa(covEndMs),
		itoa(r.GetAmountUsdMicros()),
	)
	return s.executePlanChangeWalletOp(ctx, r.GetContext(), planChangeWalletParams{
		tenantID:     tenantID,
		workspaceID:  r.GetWorkspaceId(),
		kind:         "charge",
		purpose:      "upgrade_supplement",
		authAction:   api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEPLANCHANGESUPPLEMENT,
		planChangeID: r.GetPlanChangeId(),
		amount:       r.GetAmountUsdMicros(),
		businessKey:  businessKey,
		fingerprint:  fingerprint,
		covStart:     time.UnixMilli(covStartMs).UTC(),
		covEnd:       time.UnixMilli(covEndMs).UTC(),
	})
}

// DebitScheduledPeriod charges a confirmed next-period base rate for a scheduled
// plan change at most once. Zero-amount targets never invoke Gateway.
func (s *Service) DebitScheduledPeriod(ctx context.Context, r *api.ScheduledPeriodChargeCommand) (*api.WalletOperation, error) {
	tenantID, err := s.planChangePreconditions(ctx, r.GetContext())
	if err != nil {
		return nil, err
	}
	if r == nil ||
		strings.TrimSpace(r.GetWorkspaceId()) == "" ||
		strings.TrimSpace(r.GetPlanChangeId()) == "" ||
		strings.TrimSpace(r.GetSubscriptionId()) == "" ||
		strings.TrimSpace(r.GetPeriodObligationId()) == "" ||
		strings.TrimSpace(r.GetAcceptedTargetQuoteId()) == "" ||
		strings.TrimSpace(r.GetTargetPricePolicyVersionId()) == "" ||
		r.GetPeriodStart() == nil || r.GetPeriodStart().CheckValid() != nil ||
		r.GetPeriodEnd() == nil || r.GetPeriodEnd().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "workspace, plan change, subscription, period obligation, target quote, policy version and valid period window are required")
	}
	periodStart := r.GetPeriodStart().AsTime().UTC()
	periodEnd := r.GetPeriodEnd().AsTime().UTC()
	if !periodEnd.After(periodStart) {
		return nil, status.Error(codes.InvalidArgument, "period end must be after period start")
	}
	if r.GetAmountUsdMicros() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "scheduled period charge amount must be positive; zero-amount targets must not invoke Gateway")
	}
	if err := s.authorizePlanChangeGateway(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DEBITSCHEDULEDPERIOD, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if s.WorkspacePlanChange == nil {
		return nil, status.Error(codes.Unavailable, "Workspace plan-change readback is not configured")
	}
	obl, err := s.WorkspacePlanChange.ReadNextPeriodObligation(ctx, &api.ReadNextPeriodObligationRequest{
		Context:        derivedManagedKeyCall(r.GetContext()),
		SubscriptionId: r.GetSubscriptionId(),
		PeriodStart:    r.GetPeriodStart(),
		ObligationId:   proto.String(r.GetPeriodObligationId()),
	})
	if err != nil {
		return nil, err
	}
	if err := verifyNextPeriodObligationMatch(obl, r, periodStart, periodEnd); err != nil {
		return nil, err
	}
	businessKey := walletBusinessKey(r.GetContext())
	if businessKey == "" {
		businessKey = "scheduled-period:" + strings.TrimSpace(r.GetPeriodObligationId())
	}
	fingerprint := hashPlanChangeFingerprint(
		"base_period",
		tenantID,
		r.GetWorkspaceId(),
		r.GetPlanChangeId(),
		r.GetSubscriptionId(),
		r.GetPeriodObligationId(),
		r.GetAcceptedTargetQuoteId(),
		r.GetTargetPricePolicyVersionId(),
		r.GetRenewalConsentId(),
		itoa(periodStart.UnixMilli()),
		itoa(periodEnd.UnixMilli()),
		itoa(r.GetAmountUsdMicros()),
	)
	return s.executePlanChangeWalletOp(ctx, r.GetContext(), planChangeWalletParams{
		tenantID:     tenantID,
		workspaceID:  r.GetWorkspaceId(),
		kind:         "charge",
		purpose:      "base_period",
		authAction:   api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DEBITSCHEDULEDPERIOD,
		planChangeID: r.GetPlanChangeId(),
		amount:       r.GetAmountUsdMicros(),
		businessKey:  businessKey,
		fingerprint:  fingerprint,
		covStart:     periodStart,
		covEnd:       periodEnd,
	})
}

// RefundFailure issues a full remaining compensation refund of an upgrade
// supplement or scheduled next-period charge after Workspace confirms definite
// delivery failure and late-execution fencing (never for UNKNOWN outcome).
func (s *Service) RefundFailure(ctx context.Context, r *api.PlanChangeFailureRefundCommand) (*api.WalletOperation, error) {
	tenantID, err := s.planChangePreconditions(ctx, r.GetContext())
	if err != nil {
		return nil, err
	}
	ev := r.GetEvidence()
	if ev == nil ||
		ev.GetSchemaVersion() != 1 ||
		ev.GetPolicyVersion() != api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1 ||
		strings.TrimSpace(ev.GetWorkspaceId()) == "" ||
		strings.TrimSpace(ev.GetPlanChangeId()) == "" ||
		strings.TrimSpace(ev.GetOriginalChargeOperationId()) == "" ||
		strings.TrimSpace(ev.GetOriginalChargeReceiptId()) == "" ||
		strings.TrimSpace(ev.GetFailureReceiptId()) == "" ||
		strings.TrimSpace(ev.GetFenceReceiptId()) == "" ||
		strings.TrimSpace(r.GetOriginalExternalPaymentReference()) == "" ||
		strings.TrimSpace(r.GetRefundIdentity()) == "" ||
		ev.GetOriginalConfirmedUsdMicros() <= 0 ||
		ev.GetRequestedRefundUsdMicros() <= 0 ||
		ev.GetRequestedRefundUsdMicros() > ev.GetOriginalConfirmedUsdMicros() {
		return nil, status.Error(codes.InvalidArgument, "valid failure refund evidence, original charge/payment references and positive bounded refund amount are required")
	}
	var purpose, expectedOrigPurpose string
	switch ev.GetPurpose() {
	case api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_UPGRADE_FAILURE_FULL:
		purpose = "upgrade_failure_full"
		expectedOrigPurpose = "upgrade_supplement"
	case api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_NEXT_PERIOD_PLAN_FAILURE_FULL:
		purpose = "next_period_plan_failure_full"
		expectedOrigPurpose = "base_period"
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported failure refund purpose")
	}
	if err := s.authorizePlanChangeGateway(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION, ev.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if s.WorkspacePlanChange == nil {
		return nil, status.Error(codes.Unavailable, "Workspace plan-change readback is not configured")
	}
	failure, err := s.WorkspacePlanChange.ReadPlanChangeFailure(ctx, &api.ReadPlanChangeFailureRequest{
		Context:          derivedManagedKeyCall(r.GetContext()),
		WorkspaceId:      ev.GetWorkspaceId(),
		PlanChangeId:     ev.GetPlanChangeId(),
		FailureReceiptId: ev.GetFailureReceiptId(),
	})
	if err != nil {
		return nil, err
	}
	if err := verifyPlanChangeFailureMatch(failure, ev); err != nil {
		return nil, err
	}
	covStart, covEnd, err := optionalCoverageWindow(ev)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	snapshotJSON, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(ev)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid supplemental refund evidence")
	}
	businessKey := walletBusinessKey(r.GetContext())
	if businessKey == "" {
		businessKey = strings.TrimSpace(r.GetRefundIdentity())
	}
	fingerprint := hashPlanChangeFingerprint(
		purpose,
		tenantID,
		ev.GetWorkspaceId(),
		ev.GetPlanChangeId(),
		ev.GetOriginalChargeOperationId(),
		ev.GetOriginalChargeReceiptId(),
		ev.GetFailureReceiptId(),
		ev.GetFenceReceiptId(),
		r.GetOriginalExternalPaymentReference(),
		r.GetRefundIdentity(),
		itoa(ev.GetOriginalConfirmedUsdMicros()),
		itoa(ev.GetRequestedRefundUsdMicros()),
	)
	return s.executePlanChangeWalletOp(ctx, r.GetContext(), planChangeWalletParams{
		tenantID:                    tenantID,
		workspaceID:                 ev.GetWorkspaceId(),
		kind:                        "refund",
		purpose:                     purpose,
		authAction:                  api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION,
		planChangeID:                ev.GetPlanChangeId(),
		amount:                      ev.GetRequestedRefundUsdMicros(),
		businessKey:                 businessKey,
		fingerprint:                 fingerprint,
		originalOpID:                ev.GetOriginalChargeOperationId(),
		expectedOriginalPurpose:     expectedOrigPurpose,
		expectedOriginalAmount:      ev.GetOriginalConfirmedUsdMicros(),
		expectedOriginalReceiptID:   ev.GetOriginalChargeReceiptId(),
		expectedOriginalExternalRef: r.GetOriginalExternalPaymentReference(),
		entitlementRef:              ev.GetFailureReceiptId(),
		covStart:                    covStart,
		covEnd:                      covEnd,
		snapshotJSON:                snapshotJSON,
	})
}

// RefundSupplementOnDeletion refunds the unused proration slice of a confirmed
// upgrade supplement when a Workspace is deleted, strictly bounded by
// floor(amount * max(E - deleteAt, 0) / (E - T)).
func (s *Service) RefundSupplementOnDeletion(ctx context.Context, r *api.SupplementDeletionRefundCommand) (*api.WalletOperation, error) {
	tenantID, err := s.planChangePreconditions(ctx, r.GetContext())
	if err != nil {
		return nil, err
	}
	ev := r.GetEvidence()
	if ev == nil ||
		ev.GetSchemaVersion() != 1 ||
		ev.GetPurpose() != api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_SUPPLEMENT_DELETE_UNUSED ||
		ev.GetPolicyVersion() != api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1 ||
		strings.TrimSpace(ev.GetWorkspaceId()) == "" ||
		strings.TrimSpace(ev.GetPlanChangeId()) == "" ||
		strings.TrimSpace(ev.GetOriginalChargeOperationId()) == "" ||
		strings.TrimSpace(ev.GetOriginalChargeReceiptId()) == "" ||
		strings.TrimSpace(ev.GetDeletionReceiptId()) == "" ||
		strings.TrimSpace(r.GetOriginalExternalPaymentReference()) == "" ||
		strings.TrimSpace(r.GetRefundIdentity()) == "" ||
		ev.GetOriginalConfirmedUsdMicros() <= 0 ||
		ev.GetRequestedRefundUsdMicros() <= 0 ||
		ev.GetRequestedRefundUsdMicros() > ev.GetOriginalConfirmedUsdMicros() {
		return nil, status.Error(codes.InvalidArgument, "valid deletion supplement refund evidence, original charge/payment references and positive bounded refund amount are required")
	}
	covStartMs, err := resolveTimestampMillis(ev.GetCoverageStart(), ev.GetCoverageStartMilliseconds())
	if err != nil || covStartMs <= 0 {
		return nil, status.Error(codes.InvalidArgument, "valid coverage start timestamp is required")
	}
	covEndMs, err := resolveTimestampMillis(ev.GetCoverageEnd(), ev.GetCoverageEndMilliseconds())
	if err != nil || covEndMs <= covStartMs {
		return nil, status.Error(codes.InvalidArgument, "valid coverage end timestamp after coverage start is required")
	}
	deleteAtMs, err := resolveTimestampMillis(ev.GetDeleteConfirmedAt(), ev.GetDeleteConfirmedAtMilliseconds())
	if err != nil || deleteAtMs <= 0 {
		return nil, status.Error(codes.InvalidArgument, "valid deletion confirmation timestamp is required")
	}
	expectedRefund, err := computeD17DeletionRefundMicros(ev.GetOriginalConfirmedUsdMicros(), covStartMs, covEndMs, deleteAtMs)
	if err != nil || expectedRefund <= 0 || expectedRefund != ev.GetRequestedRefundUsdMicros() {
		return nil, status.Error(codes.FailedPrecondition, "requested deletion refund differs from the D17 floor formula")
	}
	if err := s.authorizePlanChangeGateway(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSUPPLEMENTONDELETION, ev.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if s.WorkspacePlanChange == nil {
		return nil, status.Error(codes.Unavailable, "Workspace plan-change readback is not configured")
	}
	pc, err := s.WorkspacePlanChange.ReadPlanChange(ctx, &api.ReadPlanChangeRequest{
		Context:      derivedManagedKeyCall(r.GetContext()),
		WorkspaceId:  ev.GetWorkspaceId(),
		PlanChangeId: ev.GetPlanChangeId(),
	})
	if err != nil {
		return nil, err
	}
	if pc.GetId() != ev.GetPlanChangeId() ||
		pc.GetWorkspaceId() != ev.GetWorkspaceId() ||
		pc.GetKind() != api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UPGRADE_IMMEDIATE ||
		pc.GetStatus() != api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_APPLIED ||
		pc.GetChargeOperationId() != ev.GetOriginalChargeOperationId() ||
		pc.GetChargeUsdMicros() != ev.GetOriginalConfirmedUsdMicros() ||
		pc.GetQuoteAtMilliseconds() != covStartMs ||
		pc.GetPeriodEndMilliseconds() != covEndMs {
		return nil, status.Error(codes.FailedPrecondition, "applied upgrade plan change readback does not match deletion refund evidence")
	}
	snapshotJSON, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(ev)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid supplemental refund evidence")
	}
	businessKey := walletBusinessKey(r.GetContext())
	if businessKey == "" {
		businessKey = strings.TrimSpace(r.GetRefundIdentity())
	}
	fingerprint := hashPlanChangeFingerprint(
		"supplement_delete_unused",
		tenantID,
		ev.GetWorkspaceId(),
		ev.GetPlanChangeId(),
		ev.GetOriginalChargeOperationId(),
		ev.GetOriginalChargeReceiptId(),
		ev.GetDeletionReceiptId(),
		r.GetOriginalExternalPaymentReference(),
		r.GetRefundIdentity(),
		itoa(covStartMs),
		itoa(covEndMs),
		itoa(deleteAtMs),
		itoa(ev.GetOriginalConfirmedUsdMicros()),
		itoa(ev.GetRequestedRefundUsdMicros()),
	)
	return s.executePlanChangeWalletOp(ctx, r.GetContext(), planChangeWalletParams{
		tenantID:                    tenantID,
		workspaceID:                 ev.GetWorkspaceId(),
		kind:                        "refund",
		purpose:                     "supplement_delete_unused",
		authAction:                  api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSUPPLEMENTONDELETION,
		planChangeID:                ev.GetPlanChangeId(),
		amount:                      ev.GetRequestedRefundUsdMicros(),
		businessKey:                 businessKey,
		fingerprint:                 fingerprint,
		originalOpID:                ev.GetOriginalChargeOperationId(),
		expectedOriginalPurpose:     "upgrade_supplement",
		expectedOriginalAmount:      ev.GetOriginalConfirmedUsdMicros(),
		expectedOriginalReceiptID:   ev.GetOriginalChargeReceiptId(),
		expectedOriginalExternalRef: r.GetOriginalExternalPaymentReference(),
		entitlementRef:              ev.GetDeletionReceiptId(),
		covStart:                    time.UnixMilli(covStartMs).UTC(),
		covEnd:                      time.UnixMilli(covEndMs).UTC(),
		snapshotJSON:                snapshotJSON,
	})
}

type planChangeWalletParams struct {
	tenantID                    string
	workspaceID                 string
	kind                        string
	purpose                     string
	authAction                  api.AuthorizationActionEnum
	planChangeID                string
	amount                      int64
	businessKey                 string
	fingerprint                 string
	originalOpID                string
	expectedOriginalPurpose     string
	expectedOriginalAmount      int64
	expectedOriginalReceiptID   string
	expectedOriginalExternalRef string
	entitlementRef              string
	covStart                    time.Time
	covEnd                      time.Time
	snapshotJSON                []byte
}

func (s *Service) executePlanChangeWalletOp(ctx context.Context, call *api.CallContext, params planChangeWalletParams) (*api.WalletOperation, error) {
	if params.businessKey == "" {
		return nil, status.Error(codes.InvalidArgument, "idempotency business key is required")
	}
	if params.kind == "charge" {
		guard, err := s.GatewayStore.guardWorkspaceKey(ctx, params.tenantID, params.workspaceID)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "Workspace charge guard unavailable")
		}
		defer guard.Rollback()
		if err := s.authorizePlanChangeGateway(ctx, call, params.authAction, params.workspaceID); err != nil {
			return nil, err
		}
		closing, err := s.GatewayStore.workspaceKeyClosing(ctx, params.tenantID, params.workspaceID)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "Workspace closeout readback unavailable")
		}
		if closing {
			return nil, status.Error(codes.FailedPrecondition, "Workspace charging is closed")
		}
	}

	var binding WalletBinding
	var err error
	if params.kind == "refund" {
		original, readErr := s.GatewayStore.ReadWalletOperation(ctx, params.originalOpID)
		if errors.Is(readErr, ErrGatewayWalletUnknown) {
			return nil, status.Error(codes.FailedPrecondition, "original confirmed charge operation not found")
		}
		if readErr != nil {
			return nil, status.Error(codes.Unavailable, "original charge readback unavailable")
		}
		if original.Kind != "charge" ||
			original.Status != "confirmed" ||
			original.TenantID != params.tenantID ||
			original.WorkspaceID != params.workspaceID ||
			original.PlanChangeID != params.planChangeID ||
			original.Purpose != params.expectedOriginalPurpose ||
			original.AmountUSDMicros != params.expectedOriginalAmount ||
			original.ReceiptID != params.expectedOriginalReceiptID ||
			original.ExternalReference != params.expectedOriginalExternalRef {
			return nil, status.Error(codes.FailedPrecondition, "original charge operation does not match confirmed plan change evidence")
		}
		binding, err = s.GatewayStore.ReadWalletBinding(ctx, original.WalletBindingID)
	} else {
		binding, err = s.GatewayStore.ReadActiveWalletBinding(ctx, params.tenantID)
	}
	if err == ErrWalletBindingAbsent {
		return nil, status.Error(codes.FailedPrecondition, "the tenant has no active wallet binding")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet binding unavailable")
	}

	record, existing, err := s.GatewayStore.ReserveWalletOperation(ctx, WalletRecord{
		ID:                        "wallet-op-" + shortDigest(params.businessKey),
		TenantID:                  params.tenantID,
		WorkspaceID:               params.workspaceID,
		WalletBindingID:           binding.ID,
		Kind:                      params.kind,
		AmountUSDMicros:           params.amount,
		OriginalOperationID:       params.originalOpID,
		BusinessKey:               params.businessKey,
		RequestFingerprint:        params.fingerprint,
		RefundEntitlementRef:      params.entitlementRef,
		Purpose:                   params.purpose,
		PlanChangeID:              params.planChangeID,
		CoverageStart:             params.covStart,
		CoverageEnd:               params.covEnd,
		RefundEntitlementSnapshot: params.snapshotJSON,
	})
	if errors.Is(err, ErrGatewayRefundAboveCharge) {
		// The cumulative refund cap of the original charge is a money fence, not
		// a replay conflict: the refund asked for more than the charge it names
		// can ever return.
		return nil, status.Error(codes.FailedPrecondition, "the refund exceeds the original charge and its reserved refunds")
	}
	if errors.Is(err, ErrGatewayWalletConflict) {
		return nil, status.Error(codes.FailedPrecondition, "wallet command differs from its original execution")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet reservation unavailable")
	}
	if binding.ID != record.WalletBindingID {
		binding, err = s.GatewayStore.ReadWalletBinding(ctx, record.WalletBindingID)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "original wallet binding unavailable")
		}
	}
	if record.Status == "confirmed" || record.Status == "rejected" {
		return WalletOperationMessage(record), nil
	}
	if existing {
		return s.reconcileWalletOperation(ctx, record, binding)
	}

	subject, err := parseGatewaySubject(binding.BillingSub2APIUserID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "the tenant wallet binding subject is invalid")
	}
	operation := "subtract"
	if params.kind == "refund" {
		operation = "add"
	}
	externalCode := gatewayAdjustmentCode(record.BusinessKey)
	if err := s.Gateway.AdjustBalance(ctx, subject, externalCode, params.amount, operation); err != nil {
		if isUnknownAdjustmentError(err) {
			if _, settleErr := s.GatewayStore.SettleWalletOperation(ctx, record.ID, "unknown", "", "", "EXTERNAL_OUTCOME_UNKNOWN"); settleErr != nil {
				return nil, status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
			}
			return s.gatewayStoreRead(ctx, record.ID)
		}
		if _, settleErr := s.GatewayStore.SettleWalletOperation(ctx, record.ID, "rejected", "", "", errorCodeForAdjustment(err)); settleErr != nil {
			return nil, status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
		}
		return s.gatewayStoreRead(ctx, record.ID)
	}
	return s.confirmWalletOperation(ctx, record, binding)
}

func (s *Service) planChangePreconditions(ctx context.Context, call *api.CallContext) (string, error) {
	if err := s.coordinationCaller(ctx, owneridentity.Workspace.Service()); err != nil {
		return "", err
	}
	if s.GatewayStore == nil {
		return "", status.Error(codes.Unavailable, "Gateway wallet persistence is not configured")
	}
	if err := ownerservice.ValidateCallContext(ctx, call); err != nil {
		return "", err
	}
	tenantID := strings.TrimSpace(call.GetScope().GetTenant().GetTenantId())
	if tenantID == "" {
		return "", status.Error(codes.PermissionDenied, "a tenant-scoped wallet operation is required")
	}
	return tenantID, nil
}

func (s *Service) authorizePlanChangeGateway(ctx context.Context, call *api.CallContext, action api.AuthorizationActionEnum, workspaceID string) error {
	return s.authorizeInternal(ctx, owneridentity.Gateway.Service(), &api.AuthorizationRequest{
		Scope:                    call.GetScope(),
		ActorId:                  call.GetActorId(),
		SessionId:                call.SessionId,
		AcceptedOperationGrantId: call.AcceptedOperationGrantId,
		AudienceOwner:            api.OwnerEnum_OWNER_ENUM_GATEWAY,
		Action:                   action,
		Resource:                 &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)},
		RequestId:                call.GetRequestId(),
	})
}

func verifyPlanChangeSupplementMatch(pc *api.PlanChange, r *api.PlanChangeSupplementChargeCommand, covStartMs, covEndMs int64) error {
	if pc == nil ||
		pc.GetId() != r.GetPlanChangeId() ||
		pc.GetWorkspaceId() != r.GetWorkspaceId() ||
		pc.GetKind() != api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UPGRADE_IMMEDIATE ||
		pc.GetChargeUsdMicros() != r.GetAmountUsdMicros() ||
		pc.GetSourcePeriodId() != r.GetSubscriptionPeriodId() ||
		pc.GetSourceSubscriptionVersion() != r.GetSourceSubscriptionVersion() ||
		pc.GetSourceFinancialSnapshotDigest() != r.GetSourceFinancialSnapshotDigest() ||
		pc.GetQuoteAtMilliseconds() != covStartMs ||
		pc.GetPeriodEndMilliseconds() != covEndMs ||
		pc.GetPeriodStartMilliseconds() <= 0 ||
		pc.GetPeriodEndMilliseconds() <= pc.GetPeriodStartMilliseconds() ||
		pc.GetQuoteAtMilliseconds() < pc.GetPeriodStartMilliseconds() ||
		pc.GetQuoteAtMilliseconds() >= pc.GetPeriodEndMilliseconds() {
		return status.Error(codes.FailedPrecondition, "plan change supplement command differs from Workspace plan change readback")
	}
	switch pc.GetStatus() {
	case api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_AWAITING_PAYMENT,
		api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_APPLYING,
		api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_APPLIED:
	default:
		return status.Error(codes.FailedPrecondition, "plan change status does not admit supplement settlement")
	}
	expected, err := computeD17SupplementMicros(
		pc.GetTargetMonthlyUsdMicros()-pc.GetSourceMonthlyUsdMicros(),
		pc.GetPeriodEndMilliseconds()-pc.GetQuoteAtMilliseconds(),
		pc.GetPeriodEndMilliseconds()-pc.GetPeriodStartMilliseconds(),
	)
	if err != nil || expected != r.GetAmountUsdMicros() {
		return status.Error(codes.FailedPrecondition, "supplement charge differs from D17 proration ceiling formula")
	}
	return nil
}

func verifyNextPeriodObligationMatch(obl *api.NextPeriodObligation, r *api.ScheduledPeriodChargeCommand, periodStart, periodEnd time.Time) error {
	if obl == nil ||
		obl.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED ||
		obl.GetId() != r.GetPeriodObligationId() ||
		obl.GetWorkspaceId() != r.GetWorkspaceId() ||
		obl.GetSubscriptionId() != r.GetSubscriptionId() ||
		obl.GetPlanChangeId() != r.GetPlanChangeId() ||
		obl.GetAcceptedQuoteId() != r.GetAcceptedTargetQuoteId() ||
		obl.GetAcceptedTargetPricePolicyVersionId() != r.GetTargetPricePolicyVersionId() ||
		obl.GetAmountUsdMicros() != r.GetAmountUsdMicros() ||
		obl.GetPeriodStart() == nil || obl.GetPeriodStart().AsTime().UnixMilli() != periodStart.UnixMilli() ||
		obl.GetPeriodEnd() == nil || obl.GetPeriodEnd().AsTime().UnixMilli() != periodEnd.UnixMilli() {
		return status.Error(codes.FailedPrecondition, "scheduled period command differs from Workspace next-period obligation readback")
	}
	if r.GetRenewalConsentId() != "" && obl.GetRenewalConsentId() != r.GetRenewalConsentId() {
		return status.Error(codes.FailedPrecondition, "scheduled period renewal consent differs from obligation readback")
	}
	switch obl.GetStatus() {
	case api.PeriodObligationStatus_PERIOD_OBLIGATION_STATUS_AWAITING_PAYMENT,
		api.PeriodObligationStatus_PERIOD_OBLIGATION_STATUS_ACCEPTED,
		api.PeriodObligationStatus_PERIOD_OBLIGATION_STATUS_CONFIRMED:
		return nil
	default:
		return status.Error(codes.FailedPrecondition, "next-period obligation status does not admit scheduled settlement")
	}
}

func verifyPlanChangeFailureMatch(failure *api.PlanChangeEvidence, ev *api.SupplementalRefundEvidence) error {
	if failure == nil ||
		failure.GetPlanChangeId() != ev.GetPlanChangeId() ||
		failure.GetWorkspaceId() != ev.GetWorkspaceId() ||
		failure.GetFailureReceiptId() != ev.GetFailureReceiptId() ||
		failure.GetOutcome() != api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED ||
		failure.GetDeliveryOutcome() != api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_FAILED ||
		failure.GetChargeOperationId() != ev.GetOriginalChargeOperationId() ||
		failure.GetChargeUsdMicros() != ev.GetOriginalConfirmedUsdMicros() {
		return status.Error(codes.FailedPrecondition, "failure readback does not confirm definite undelivered failure")
	}
	switch failure.GetResourceOutcome() {
	case api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNCHANGED,
		api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_RESTORED,
		api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_IRREVERSIBLE_RESIDUAL:
		return nil
	default:
		return status.Error(codes.FailedPrecondition, "resource outcome must be confirmed unchanged, restored or irreversible_residual before refund")
	}
}

func optionalCoverageWindow(ev *api.SupplementalRefundEvidence) (time.Time, time.Time, error) {
	startMs, err := resolveTimestampMillis(ev.GetCoverageStart(), ev.GetCoverageStartMilliseconds())
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	endMs, err := resolveTimestampMillis(ev.GetCoverageEnd(), ev.GetCoverageEndMilliseconds())
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if startMs == 0 && endMs == 0 {
		return time.Time{}, time.Time{}, nil
	}
	if startMs <= 0 || endMs <= startMs {
		return time.Time{}, time.Time{}, errors.New("invalid coverage window")
	}
	return time.UnixMilli(startMs).UTC(), time.UnixMilli(endMs).UTC(), nil
}

func resolveTimestampMillis(ts *timestamppb.Timestamp, ms int64) (int64, error) {
	var tsMs int64
	if ts != nil {
		if err := ts.CheckValid(); err != nil {
			return 0, err
		}
		tsMs = ts.AsTime().UnixMilli()
	}
	if ms != 0 && tsMs != 0 && ms != tsMs {
		return 0, errors.New("timestamp and millisecond fields disagree")
	}
	if ms != 0 {
		return ms, nil
	}
	return tsMs, nil
}

func computeD17SupplementMicros(deltaMicros, remainingMs, totalMs int64) (int64, error) {
	if totalMs <= 0 || remainingMs <= 0 || remainingMs > totalMs {
		return 0, errors.New("invalid proration period window")
	}
	if deltaMicros <= 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(deltaMicros), big.NewInt(remainingMs))
	den := big.NewInt(totalMs)
	num.Add(num, new(big.Int).Sub(den, big.NewInt(1)))
	num.Quo(num, den)
	if !num.IsInt64() {
		return 0, errors.New("supplement calculation overflow")
	}
	return num.Int64(), nil
}

func computeD17DeletionRefundMicros(confirmedMicros, coverageStartMs, coverageEndMs, deleteAtMs int64) (int64, error) {
	windowMs := coverageEndMs - coverageStartMs
	if confirmedMicros <= 0 || windowMs <= 0 {
		return 0, errors.New("invalid deletion refund coverage window")
	}
	remainingMs := coverageEndMs - deleteAtMs
	if remainingMs <= 0 {
		return 0, nil
	}
	if remainingMs > windowMs {
		remainingMs = windowMs
	}
	num := new(big.Int).Mul(big.NewInt(confirmedMicros), big.NewInt(remainingMs))
	num.Quo(num, big.NewInt(windowMs))
	if !num.IsInt64() {
		return 0, errors.New("deletion refund calculation overflow")
	}
	return num.Int64(), nil
}

func hashPlanChangeFingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}
