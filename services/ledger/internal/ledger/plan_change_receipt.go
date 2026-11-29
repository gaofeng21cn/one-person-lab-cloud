package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

// PlanChangeReceiptType and PlanChangeRefundReceiptType isolate D17 plan-change
// and refund evidence from legacy receipts and generic HTTP writes.
const (
	PlanChangeReceiptType       = "workspace.plan_change.v1"
	PlanChangeRefundReceiptType = "workspace.plan_change_refund.v1"
)

const (
	planChangeReceiptService       = "ledger.plan_change"
	planChangeRefundReceiptService = "ledger.plan_change_refund"
)

type PlanChangeRecord struct {
	Receipt           *api.Receipt
	Evidence          *api.PlanChangeEvidence
	Calculation       *api.PlanChangeCalculation
	TenantID          string
	WorkspaceID       string
	CommittingActorID string
	Reference         string
}

type PlanChangeRefundRecord struct {
	Receipt           *api.Receipt
	Evidence          *api.SupplementalRefundEvidence
	WalletOperation   *api.WalletOperation
	TenantID          string
	WorkspaceID       string
	CommittingActorID string
	Reference         string
}

type storedPlanChangeEnvelope struct {
	Reference           string          `json:"reference"`
	CommittingActorID   string          `json:"committingActorId"`
	Receipt             json.RawMessage `json:"receipt"`
	Evidence            json.RawMessage `json:"evidence"`
	AcceptedCalculation json.RawMessage `json:"acceptedCalculation"`
}

type storedPlanChangeRefundEnvelope struct {
	Reference         string          `json:"reference"`
	CommittingActorID string          `json:"committingActorId"`
	Receipt           json.RawMessage `json:"receipt"`
	Evidence          json.RawMessage `json:"evidence"`
	WalletOperation   json.RawMessage `json:"walletOperation"`
}

// ValidatePlanChangeReceiptInput verifies the shape and cross-field alignment of
// a Workspace PlanChange evidence append request. Paid settlement kinds must also
// be cross-checked against live Gateway readback by the coordination handler.
func ValidatePlanChangeReceiptInput(r *api.AppendPlanChangeReceiptRequest) error {
	if r == nil {
		return ErrInvalidReceiptInput
	}
	call := r.GetContext()
	ev := r.GetEvidence()
	calc := r.GetAcceptedCalculation()
	if call == nil || ev == nil || calc == nil ||
		call.GetIdempotencyKey() == "" || len(call.GetIdempotencyKey()) > 512 ||
		strings.TrimSpace(call.GetScope().GetTenant().GetTenantId()) == "" ||
		strings.TrimSpace(call.GetActorId()) == "" ||
		!isOpaqueReference(r.GetOwnerEvidenceReference()) {
		return ErrInvalidReceiptInput
	}
	switch r.GetKind() {
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE,
		api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE,
		api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT:
	default:
		return ErrInvalidReceiptInput
	}
	if ev.GetSchemaVersion() != 1 ||
		ev.GetPolicyVersion() != api.PlanChangeEvidencePolicyVersionEnum_PLAN_CHANGE_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1 ||
		strings.TrimSpace(ev.GetPlanChangeId()) == "" ||
		strings.TrimSpace(ev.GetWorkspaceId()) == "" ||
		strings.TrimSpace(ev.GetQuoteId()) == "" ||
		strings.TrimSpace(ev.GetSourceSubscriptionId()) == "" ||
		ev.GetSourceSubscriptionVersion() < 0 ||
		strings.TrimSpace(ev.GetSourcePeriodId()) == "" ||
		strings.TrimSpace(ev.GetSourceComputePlanId()) == "" ||
		strings.TrimSpace(ev.GetSourceStoragePlanId()) == "" ||
		strings.TrimSpace(ev.GetTargetComputePlanId()) == "" ||
		strings.TrimSpace(ev.GetTargetStoragePlanId()) == "" ||
		strings.TrimSpace(ev.GetSourcePricePolicyVersionId()) == "" ||
		strings.TrimSpace(ev.GetTargetPricePolicyVersionId()) == "" ||
		ev.GetKind() == api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_UNSPECIFIED ||
		ev.GetOutcome() == api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_UNSPECIFIED ||
		ev.GetDeliveryOutcome() == api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_UNSPECIFIED ||
		ev.GetResourceOutcome() == api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNSPECIFIED ||
		ev.GetRuntimeReadbackRequirement() == api.PlanChangeEvidenceRuntimeReadbackRequirementEnum_PLAN_CHANGE_EVIDENCE_RUNTIME_READBACK_REQUIREMENT_ENUM_UNSPECIFIED ||
		ev.GetChargeUsdMicros() < 0 ||
		strings.TrimSpace(ev.GetSourceFinancialSnapshotDigest()) == "" ||
		ev.GetQuoteAtMilliseconds() <= 0 ||
		ev.GetPeriodStartMilliseconds() <= 0 ||
		ev.GetPeriodEndMilliseconds() <= ev.GetPeriodStartMilliseconds() {
		return ErrInvalidReceiptInput
	}
	if calc.GetSourceComputePlanId() != ev.GetSourceComputePlanId() ||
		calc.GetSourceStoragePlanId() != ev.GetSourceStoragePlanId() ||
		calc.GetTargetComputePlanId() != ev.GetTargetComputePlanId() ||
		calc.GetTargetStoragePlanId() != ev.GetTargetStoragePlanId() ||
		calc.GetSourcePricePolicyVersionId() != ev.GetSourcePricePolicyVersionId() ||
		calc.GetTargetPricePolicyVersionId() != ev.GetTargetPricePolicyVersionId() ||
		calc.GetQuoteAtMilliseconds() != ev.GetQuoteAtMilliseconds() ||
		calc.GetPeriodStartMilliseconds() != ev.GetPeriodStartMilliseconds() ||
		calc.GetPeriodEndMilliseconds() != ev.GetPeriodEndMilliseconds() ||
		calc.GetSourceFinancialSnapshotDigest() != ev.GetSourceFinancialSnapshotDigest() {
		return ErrInvalidReceiptInput
	}
	if ev.GetKind() == api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_UPGRADE_IMMEDIATE &&
		calc.GetChargeUsdMicros() != ev.GetChargeUsdMicros() {
		return ErrInvalidReceiptInput
	}
	if r.GetKind() == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE ||
		r.GetKind() == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT {
		if ev.GetChargeUsdMicros() <= 0 || strings.TrimSpace(ev.GetChargeOperationId()) == "" {
			return ErrInvalidReceiptInput
		}
	}
	if ev.GetRuntimeReadbackRequirement() == api.PlanChangeEvidenceRuntimeReadbackRequirementEnum_PLAN_CHANGE_EVIDENCE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE &&
		strings.TrimSpace(ev.GetRuntimeReadinessReceiptId()) != "" {
		return ErrInvalidReceiptInput
	}
	return nil
}

// ValidatePlanChangeRefundReceiptInput verifies the shape and cross-field alignment
// of a Workspace PlanChange compensation or deletion supplement refund receipt request.
func ValidatePlanChangeRefundReceiptInput(r *api.AppendPlanChangeRefundReceiptRequest) error {
	if r == nil {
		return ErrInvalidReceiptInput
	}
	call := r.GetContext()
	ev := r.GetEvidence()
	wallet := r.GetWalletReadback()
	if call == nil || ev == nil || wallet == nil ||
		call.GetIdempotencyKey() == "" || len(call.GetIdempotencyKey()) > 512 ||
		strings.TrimSpace(call.GetScope().GetTenant().GetTenantId()) == "" ||
		strings.TrimSpace(call.GetActorId()) == "" ||
		!isOpaqueReference(r.GetOwnerEvidenceReference()) {
		return ErrInvalidReceiptInput
	}
	switch r.GetKind() {
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE_FAILURE_COMPENSATION:
		if (ev.GetPurpose() != api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_UPGRADE_FAILURE_FULL &&
			ev.GetPurpose() != api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_NEXT_PERIOD_PLAN_FAILURE_FULL) ||
			strings.TrimSpace(ev.GetFailureReceiptId()) == "" ||
			strings.TrimSpace(ev.GetFenceReceiptId()) == "" {
			return ErrInvalidReceiptInput
		}
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_DELETION_REFUND:
		if ev.GetPurpose() != api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_SUPPLEMENT_DELETE_UNUSED ||
			strings.TrimSpace(ev.GetDeletionReceiptId()) == "" {
			return ErrInvalidReceiptInput
		}
	default:
		return ErrInvalidReceiptInput
	}
	if ev.GetSchemaVersion() != 1 ||
		ev.GetPolicyVersion() != api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1 ||
		strings.TrimSpace(ev.GetWorkspaceId()) == "" ||
		strings.TrimSpace(ev.GetPlanChangeId()) == "" ||
		strings.TrimSpace(ev.GetOriginalChargeOperationId()) == "" ||
		strings.TrimSpace(ev.GetOriginalChargeReceiptId()) == "" ||
		ev.GetOriginalConfirmedUsdMicros() <= 0 ||
		ev.GetRequestedRefundUsdMicros() <= 0 ||
		ev.GetRequestedRefundUsdMicros() > ev.GetOriginalConfirmedUsdMicros() {
		return ErrInvalidReceiptInput
	}
	if strings.TrimSpace(wallet.GetId()) == "" ||
		strings.TrimSpace(wallet.GetReceiptId()) == "" ||
		wallet.GetWorkspaceId() != ev.GetWorkspaceId() ||
		wallet.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND ||
		wallet.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
		wallet.GetAmountUsdMicros() != ev.GetRequestedRefundUsdMicros() ||
		wallet.GetOriginalChargeOperationId() != ev.GetOriginalChargeOperationId() ||
		wallet.GetPlanChangeId() != ev.GetPlanChangeId() ||
		wallet.GetCreatedAt() == nil || wallet.GetCreatedAt().CheckValid() != nil {
		return ErrInvalidReceiptInput
	}
	return nil
}

func planChangeReceiptReferenceKey(reference string) string {
	digest, _ := hashJSON([]string{planChangeReceiptService, "workspace", reference})
	return planChangeReceiptService + ":reference:" + digest
}

func planChangeRefundReceiptReferenceKey(reference string) string {
	digest, _ := hashJSON([]string{planChangeRefundReceiptService, "workspace", reference})
	return planChangeRefundReceiptService + ":reference:" + digest
}

func planChangeReceiptOutcome(kind api.ReceiptKindEnum, outcome api.PlanChangeEvidenceOutcomeEnum) api.ReceiptOutcomeEnum {
	if kind == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE ||
		kind == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT {
		return api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED
	}
	switch outcome {
	case api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED:
		return api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_REJECTED
	case api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_NEEDS_ATTENTION:
		return api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_UNKNOWN
	default:
		return api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED
	}
}

func normalizeProtoJSONForHash(m proto.Message) (any, []byte, error) {
	raw, err := protojson.Marshal(m)
	if err != nil {
		return nil, nil, ErrInvalidReceiptInput
	}
	var normalized any
	if json.Unmarshal(raw, &normalized) != nil || containsForbiddenReceiptKey(normalized) {
		return nil, nil, ErrInvalidReceiptInput
	}
	return normalized, raw, nil
}

// RecordPlanChangeReceipt persists an immutable PlanChange receipt under dual
// advisory locks on (ownerEvidenceReference, callerIdempotencyKey).
func (s *PostgresStore) RecordPlanChangeReceipt(ctx context.Context, r *api.AppendPlanChangeReceiptRequest, verifiedReceiptID string, authorizeInsert func(context.Context) error) (*PlanChangeRecord, error) {
	if err := ValidatePlanChangeReceiptInput(r); err != nil {
		return nil, err
	}
	if authorizeInsert == nil {
		return nil, ErrInvalidReceiptInput
	}
	normEv, encodedEv, err := normalizeProtoJSONForHash(r.GetEvidence())
	if err != nil {
		return nil, err
	}
	normCalc, encodedCalc, err := normalizeProtoJSONForHash(r.GetAcceptedCalculation())
	if err != nil {
		return nil, err
	}
	requestHash, err := hashJSON(map[string]any{
		"kind":               r.GetKind().String(),
		"reference":          r.GetOwnerEvidenceReference(),
		"verifiedReceiptId":  verifiedReceiptID,
		"evidence":           normEv,
		"acceptedCalculation": normCalc,
	})
	if err != nil {
		return nil, err
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	actor := r.GetContext().GetActorId()
	referenceKey := planChangeReceiptReferenceKey(r.GetOwnerEvidenceReference())
	callHash, _ := hashJSON([]string{tenant, actor, r.GetContext().GetIdempotencyKey()})
	callKey := planChangeReceiptService + ":request:" + callHash

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locks := []string{referenceKey, callKey}
	sort.Strings(locks)
	for _, key := range locks {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
			return nil, err
		}
	}
	var previousHash, previousRef string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,response_ref FROM idempotency_keys WHERE id=$1 AND service=$2`, callKey, planChangeReceiptService).Scan(&previousHash, &previousRef)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && (previousHash != requestHash || previousRef != referenceKey) {
		return nil, ErrIdempotencyConflict
	}

	var storedHash, storedPayload string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, referenceKey, PlanChangeReceiptType).Scan(&storedHash, &storedPayload)
	if err == nil {
		if storedHash != requestHash {
			return nil, ErrIdempotencyConflict
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		if err := authorizeInsert(ctx); err != nil {
			return nil, err
		}
		now := s.now()
		receiptID := strings.TrimSpace(verifiedReceiptID)
		if receiptID == "" {
			receiptID = evidenceID("pc", referenceKey)
		}
		receipt := &api.Receipt{
			Id:          receiptID,
			Kind:        r.GetKind(),
			Owner:       api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			OperationId: proto.String(r.GetEvidence().GetPlanChangeId()),
			Outcome:     planChangeReceiptOutcome(r.GetKind(), r.GetEvidence().GetOutcome()),
			CreatedAt:   timestamppb.New(now),
		}
		encodedReceipt, marshalErr := protojson.Marshal(receipt)
		if marshalErr != nil {
			return nil, marshalErr
		}
		envelope, marshalErr := json.Marshal(storedPlanChangeEnvelope{
			Reference:           r.GetOwnerEvidenceReference(),
			CommittingActorID:   actor,
			Receipt:             encodedReceipt,
			Evidence:            encodedEv,
			AcceptedCalculation: encodedCalc,
		})
		if marshalErr != nil {
			return nil, marshalErr
		}
		input := ReceiptInput{
			Type:           PlanChangeReceiptType,
			Status:         "completed",
			Surface:        "cloud",
			OrganizationID: tenant,
			WorkspaceID:    r.GetEvidence().GetWorkspaceId(),
			RequestID:      r.GetContext().GetRequestId(),
			Actor:          map[string]any{"id": actor},
			Owner:          map[string]any{"name": "workspace", "evidenceReference": r.GetOwnerEvidenceReference()},
			InputRefs:      map[string]any{"planChange": json.RawMessage(envelope)},
		}
		payload, marshalErr := json.Marshal(receiptPayload{ReceiptInput: input})
		if marshalErr != nil {
			return nil, marshalErr
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO evidence_receipts (id,receipt_type,status,organization_id,workspace_id,payload_json,idempotency_key,request_hash,created_at)
			VALUES ($1,$2,'completed',$3,$4,$5,$6,$7,$8)`, receiptID, PlanChangeReceiptType, tenant, input.WorkspaceID, string(payload), referenceKey, requestHash, now)
		if err != nil {
			return nil, err
		}
		storedPayload = string(payload)
	} else {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO idempotency_keys (id,service,idempotency_key,request_hash,response_ref) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING`, callKey, planChangeReceiptService, callHash, requestHash, referenceKey); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return decodePlanChangeReceipt(storedPayload)
}

func (s *PostgresStore) ReadPlanChangeReceipt(ctx context.Context, reference string) (*PlanChangeRecord, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, planChangeReceiptReferenceKey(reference), PlanChangeReceiptType).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodePlanChangeReceipt(payload)
}

func decodePlanChangeReceipt(payload string) (*PlanChangeRecord, error) {
	var stored receiptPayload
	if err := json.Unmarshal([]byte(payload), &stored); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(stored.InputRefs["planChange"])
	if err != nil {
		return nil, err
	}
	var env storedPlanChangeEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	receipt := &api.Receipt{}
	if err := protojson.Unmarshal(env.Receipt, receipt); err != nil {
		return nil, err
	}
	ev := &api.PlanChangeEvidence{}
	if err := protojson.Unmarshal(env.Evidence, ev); err != nil {
		return nil, err
	}
	calc := &api.PlanChangeCalculation{}
	if err := protojson.Unmarshal(env.AcceptedCalculation, calc); err != nil {
		return nil, err
	}
	return &PlanChangeRecord{
		Receipt:           receipt,
		Evidence:          ev,
		Calculation:       calc,
		TenantID:          stored.OrganizationID,
		WorkspaceID:       stored.WorkspaceID,
		CommittingActorID: env.CommittingActorID,
		Reference:         env.Reference,
	}, nil
}

// RecordPlanChangeRefundReceipt persists an immutable PlanChange failure compensation
// or deletion supplement refund receipt honored under the Gateway wallet receipt id.
func (s *PostgresStore) RecordPlanChangeRefundReceipt(ctx context.Context, r *api.AppendPlanChangeRefundReceiptRequest, authorizeInsert func(context.Context) error) (*PlanChangeRefundRecord, error) {
	if err := ValidatePlanChangeRefundReceiptInput(r); err != nil {
		return nil, err
	}
	if authorizeInsert == nil {
		return nil, ErrInvalidReceiptInput
	}
	normEv, encodedEv, err := normalizeProtoJSONForHash(r.GetEvidence())
	if err != nil {
		return nil, err
	}
	normWallet, encodedWallet, err := normalizeProtoJSONForHash(r.GetWalletReadback())
	if err != nil {
		return nil, err
	}
	requestHash, err := hashJSON(map[string]any{
		"kind":      r.GetKind().String(),
		"reference": r.GetOwnerEvidenceReference(),
		"evidence":  normEv,
		"wallet":    normWallet,
	})
	if err != nil {
		return nil, err
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	actor := r.GetContext().GetActorId()
	referenceKey := planChangeRefundReceiptReferenceKey(r.GetOwnerEvidenceReference())
	callHash, _ := hashJSON([]string{tenant, actor, r.GetContext().GetIdempotencyKey()})
	callKey := planChangeRefundReceiptService + ":request:" + callHash

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locks := []string{referenceKey, callKey}
	sort.Strings(locks)
	for _, key := range locks {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
			return nil, err
		}
	}
	var previousHash, previousRef string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,response_ref FROM idempotency_keys WHERE id=$1 AND service=$2`, callKey, planChangeRefundReceiptService).Scan(&previousHash, &previousRef)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && (previousHash != requestHash || previousRef != referenceKey) {
		return nil, ErrIdempotencyConflict
	}

	var storedHash, storedPayload string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, referenceKey, PlanChangeRefundReceiptType).Scan(&storedHash, &storedPayload)
	if err == nil {
		if storedHash != requestHash {
			return nil, ErrIdempotencyConflict
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		if err := authorizeInsert(ctx); err != nil {
			return nil, err
		}
		now := s.now()
		receiptID := r.GetWalletReadback().GetReceiptId()
		receipt := &api.Receipt{
			Id:          receiptID,
			Kind:        r.GetKind(),
			Owner:       api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			OperationId: proto.String(r.GetEvidence().GetPlanChangeId()),
			Outcome:     api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
			CreatedAt:   timestamppb.New(now),
		}
		encodedReceipt, marshalErr := protojson.Marshal(receipt)
		if marshalErr != nil {
			return nil, marshalErr
		}
		envelope, marshalErr := json.Marshal(storedPlanChangeRefundEnvelope{
			Reference:         r.GetOwnerEvidenceReference(),
			CommittingActorID: actor,
			Receipt:           encodedReceipt,
			Evidence:          encodedEv,
			WalletOperation:   encodedWallet,
		})
		if marshalErr != nil {
			return nil, marshalErr
		}
		input := ReceiptInput{
			Type:           PlanChangeRefundReceiptType,
			Status:         "completed",
			Surface:        "cloud",
			OrganizationID: tenant,
			WorkspaceID:    r.GetEvidence().GetWorkspaceId(),
			RequestID:      r.GetContext().GetRequestId(),
			Actor:          map[string]any{"id": actor},
			Owner:          map[string]any{"name": "workspace", "evidenceReference": r.GetOwnerEvidenceReference()},
			InputRefs:      map[string]any{"planChangeRefund": json.RawMessage(envelope)},
			Cost:           map[string]any{"amountUsdMicros": r.GetWalletReadback().GetAmountUsdMicros(), "currency": "USD", "walletOperationId": r.GetWalletReadback().GetId()},
		}
		payload, marshalErr := json.Marshal(receiptPayload{ReceiptInput: input})
		if marshalErr != nil {
			return nil, marshalErr
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO evidence_receipts (id,receipt_type,status,organization_id,workspace_id,payload_json,idempotency_key,request_hash,created_at)
			VALUES ($1,$2,'completed',$3,$4,$5,$6,$7,$8)`, receiptID, PlanChangeRefundReceiptType, tenant, input.WorkspaceID, string(payload), referenceKey, requestHash, now)
		if err != nil {
			return nil, err
		}
		storedPayload = string(payload)
	} else {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO idempotency_keys (id,service,idempotency_key,request_hash,response_ref) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING`, callKey, planChangeRefundReceiptService, callHash, requestHash, referenceKey); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return decodePlanChangeRefundReceipt(storedPayload)
}

func (s *PostgresStore) ReadPlanChangeRefundReceipt(ctx context.Context, reference string) (*PlanChangeRefundRecord, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, planChangeRefundReceiptReferenceKey(reference), PlanChangeRefundReceiptType).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodePlanChangeRefundReceipt(payload)
}

func decodePlanChangeRefundReceipt(payload string) (*PlanChangeRefundRecord, error) {
	var stored receiptPayload
	if err := json.Unmarshal([]byte(payload), &stored); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(stored.InputRefs["planChangeRefund"])
	if err != nil {
		return nil, err
	}
	var env storedPlanChangeRefundEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	receipt := &api.Receipt{}
	if err := protojson.Unmarshal(env.Receipt, receipt); err != nil {
		return nil, err
	}
	ev := &api.SupplementalRefundEvidence{}
	if err := protojson.Unmarshal(env.Evidence, ev); err != nil {
		return nil, err
	}
	wallet := &api.WalletOperation{}
	if err := protojson.Unmarshal(env.WalletOperation, wallet); err != nil {
		return nil, err
	}
	return &PlanChangeRefundRecord{
		Receipt:           receipt,
		Evidence:          ev,
		WalletOperation:   wallet,
		TenantID:          stored.OrganizationID,
		WorkspaceID:       stored.WorkspaceID,
		CommittingActorID: env.CommittingActorID,
		Reference:         env.Reference,
	}, nil
}
