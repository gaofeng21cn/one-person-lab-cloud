package coordination

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

// ResizeResources executes an approved, funded resource resize operation against
// the process's single provider adapter. Funding evidence is re-read from Ledger
// before dispatching any provider mutation, execution_epoch fences late/stale
// retries, and irreversible storage expansion after a partial failure moves the
// operation to needs_attention instead of fabricating a shrink or rollback.
func (s *Service) ResizeResources(ctx context.Context, r *api.ResizeResourcesCommand) (*api.Operation, error) {
	if err := peer(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if r.GetTarget().GetProvider() == providerTencentTKEServerless || r.GetTarget().GetBillingMode() == billingServerlessCeiling {
		return nil, status.Error(codes.FailedPrecondition, "serverless resource sets do not support prepaid resize")
	}
	if err := validateResizeResourcesCommand(r); err != nil {
		return nil, err
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err := s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES); err != nil {
		return nil, err
	}

	command := proto.Clone(r).(*api.ResizeResourcesCommand)
	command.Context = nil
	body, err := protojson.Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "resize command cannot be encoded")
	}
	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "resize command cannot be encoded")
	}
	input := ownerstore.IdempotencyInput{
		ID:             "idem_" + uuid.NewString(),
		TenantScope:    tenant,
		ActorScope:     r.GetContext().GetActorId(),
		OperationName:  "ResizeResources",
		IdempotencyKey: r.GetContext().GetIdempotencyKey(),
		RequestSHA256:  ownerstore.HashRequestBody(normalized),
		ResponseStatus: 202,
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:workspace:"+r.GetWorkspaceId()); err != nil {
		return nil, persistenceError(err)
	}
	if err = refuseLifecycleInFlight(ctx, tx, r.GetResourceSetId(), ""); err != nil {
		return nil, err
	}
	if err = refuseDeletedProvision(ctx, tx, r.GetWorkspaceId(), tenant); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:idem:"+tenant+":"+input.ActorScope+":"+input.IdempotencyKey); err != nil {
		return nil, persistenceError(err)
	}
	if err = s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES); err != nil {
		return nil, err
	}

	record, found, err := s.Store.LookupIdempotency(ctx, tx, input)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, status.Error(codes.AlreadyExists, "idempotency key has a different resize command")
	}
	if err != nil {
		return nil, persistenceError(err)
	}
	if found {
		if err = tx.Commit(); err != nil {
			return nil, persistenceError(err)
		}
		return s.resumeResize(ctx, r, record.OperationID)
	}

	var storedTenant, workspaceID, observation string
	var updatedAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT tenant_id,workspace_id,observation_result,updated_at FROM fabric.resource_sets WHERE id=$1 FOR UPDATE`, r.GetResourceSetId()).
		Scan(&storedTenant, &workspaceID, &observation, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "resource set was not found")
	}
	if err != nil {
		return nil, persistenceError(err)
	}
	if storedTenant != tenant || workspaceID != r.GetWorkspaceId() {
		return nil, status.Error(codes.PermissionDenied, "resource set belongs to another tenant or workspace")
	}
	if observation != "confirmed" {
		return nil, status.Error(codes.FailedPrecondition, "only confirmed resource sets can be resized")
	}
	currentVersion := strconv.FormatInt(updatedAt.UTC().UnixNano(), 10)
	if currentVersion != r.GetExpectedResourceVersion() {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "resource version changed"), api.ErrorCodeEnum_ERROR_CODE_ENUM_VERSION_CONFLICT)
	}

	plan, planDigest, planBytes, err := loadVerifiedPreparedPlanTx(ctx, tx, r.GetResourceSetId(), r.GetWorkspaceId(), r.GetExecutionPlan(), r.GetTarget())
	if err != nil {
		return nil, err
	}
	if plan.GetExpectedSourceResourceVersion() != "" && plan.GetExpectedSourceResourceVersion() != currentVersion {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "prepared execution plan resource version is stale"), api.ErrorCodeEnum_ERROR_CODE_ENUM_VERSION_CONFLICT)
	}

	var maxEpoch int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(execution_epoch), 0) FROM fabric.resource_actions WHERE resource_set_id=$1 AND action='resize'`, r.GetResourceSetId()).Scan(&maxEpoch); err != nil {
		return nil, persistenceError(err)
	}
	if r.GetExecutionEpoch() <= maxEpoch {
		return nil, status.Error(codes.FailedPrecondition, "stale resize execution epoch")
	}

	claim := resizeProviderClaim(r.GetResourceSetId(), r.GetPlanChangeId())
	var claimed bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fabric.resource_actions WHERE provider_idempotency_key=$1)`, claim).Scan(&claimed); err != nil {
		return nil, persistenceError(err)
	}
	if claimed {
		return nil, status.Error(codes.AlreadyExists, "plan change resize has already been recorded for this resource set")
	}

	operationID := "op_" + uuid.NewString()
	if _, err = s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
		ID:            operationID,
		TenantID:      tenant,
		ActorID:       r.GetContext().GetActorId(),
		Kind:          "resource_resize",
		ResourceID:    r.GetResourceSetId(),
		Stage:         "payment_authorization",
		RequestID:     r.GetContext().GetRequestId(),
		AcceptedInput: body,
	}); err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET status='awaiting_confirmation',observation_result='unknown',error_code='DEPENDENCY_UNAVAILABLE' WHERE id=$1`, operationID); err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO fabric.resource_actions (id,resource_set_id,command_id,action,provider_idempotency_key,approved_input,observation_result,error_code,execution_epoch,execution_plan_digest,execution_plan_bytes) VALUES ($1,$2,$3,'resize',$4,$5,'unknown','DEPENDENCY_UNAVAILABLE',$6,$7,$8)`,
		"raction_"+uuid.NewString(), r.GetResourceSetId(), operationID, claim, body, r.GetExecutionEpoch(), planDigest, planBytes); err != nil {
		return nil, persistenceError(err)
	}
	input.ResourceID, input.OperationID, input.ResponseBody = r.GetResourceSetId(), operationID, []byte(`{}`)
	if err = s.Store.RecordIdempotency(ctx, tx, input); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}
	return s.resumeResize(ctx, r, operationID)
}

func (s *Service) resumeResize(ctx context.Context, r *api.ResizeResourcesCommand, operationID string) (*api.Operation, error) {
	currentOp, err := s.operation(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if currentOp.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		currentOp.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED ||
		currentOp.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_NEEDS_ATTENTION ||
		s.Dispatcher == nil {
		return currentOp, nil
	}
	if currentOp.GetResourceId() != r.GetResourceSetId() {
		return nil, status.Error(codes.FailedPrecondition, "the resize operation belongs to another resource set")
	}

	fundingJSON, receiptRef, authorized := s.resizeFundingEvidence(ctx, r)
	if !authorized {
		return currentOp, nil
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:workspace:"+r.GetWorkspaceId()); err != nil {
		return nil, persistenceError(err)
	}
	if err = refuseDeletedProvision(ctx, tx, r.GetWorkspaceId(), r.GetContext().GetScope().GetTenant().GetTenantId()); err != nil {
		return nil, err
	}

	var existingStatus string
	var storedPlanDigest string
	var storedPlanBytes []byte
	var storedEpoch int64
	if err = tx.QueryRowContext(ctx, `SELECT o.status,COALESCE(ra.execution_plan_digest,''),ra.execution_plan_bytes,COALESCE(ra.execution_epoch,0) FROM fabric.operations o JOIN fabric.resource_actions ra ON ra.command_id=o.id WHERE o.id=$1 FOR UPDATE`, operationID).
		Scan(&existingStatus, &storedPlanDigest, &storedPlanBytes, &storedEpoch); err != nil {
		return nil, persistenceError(err)
	}
	if existingStatus == "succeeded" || existingStatus == "failed" || existingStatus == "needs_attention" {
		if err = tx.Commit(); err != nil {
			return nil, persistenceError(err)
		}
		return s.operation(ctx, operationID)
	}

	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err = s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES); err != nil {
		return nil, err
	}
	var maxEpoch int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(execution_epoch), 0) FROM fabric.resource_actions WHERE resource_set_id=$1 AND action='resize'`, r.GetResourceSetId()).Scan(&maxEpoch); err != nil {
		return nil, persistenceError(err)
	}
	if storedEpoch < maxEpoch {
		return nil, status.Error(codes.FailedPrecondition, "stale resize execution epoch")
	}

	if storedPlanDigest != sha256Digest(storedPlanBytes) {
		return nil, status.Error(codes.DataLoss, "stored execution plan digest mismatch")
	}
	execPlan := &api.ProviderPlanChangeExecutionPlan{}
	if err = proto.Unmarshal(storedPlanBytes, execPlan); err != nil {
		return nil, status.Error(codes.DataLoss, "stored execution plan cannot be decoded")
	}
	currentResult, err := readResourceResult(ctx, tx, r.GetResourceSetId())
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "active confirmed resource result is required before resizing")
	}

	res, dispatchErr := s.Dispatcher.ResizeResources(ctx, ResourceResizeIntent{
		TenantID:      tenant,
		WorkspaceID:   r.GetWorkspaceId(),
		OperationID:   operationID,
		ResourceSetID: r.GetResourceSetId(),
		PlanChangeID:  r.GetPlanChangeId(),
		Source:        execPlan.GetSource(),
		Target:        execPlan.GetTarget(),
		Current:       currentResult,
		ExecutionPlan: execPlan,
	})
	if dispatchErr != nil {
		switch {
		case errors.Is(dispatchErr, ErrIrreversibleStorageExpanded):
			if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET status='needs_attention',stage='storage',observation_result='unknown',error_code='DEPENDENCY_UNAVAILABLE',updated_at=now() WHERE id=$1`, operationID); err != nil {
				return nil, persistenceError(err)
			}
		case errors.Is(dispatchErr, ErrResizeRejected):
			if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result='rejected',error_code='OWNER_CAPABILITY_UNAVAILABLE',updated_at=now() WHERE command_id=$1`, operationID); err != nil {
				return nil, persistenceError(err)
			}
			if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET status='failed',stage='compute',error_code='OWNER_CAPABILITY_UNAVAILABLE',observation_result='rejected',updated_at=now(),completed_at=now() WHERE id=$1`, operationID); err != nil {
				return nil, persistenceError(err)
			}
		default:
			if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET status='awaiting_confirmation',stage='compute',error_code='DEPENDENCY_UNAVAILABLE',observation_result='unknown',updated_at=now() WHERE id=$1`, operationID); err != nil {
				return nil, persistenceError(err)
			}
		}
		if err = tx.Commit(); err != nil {
			return nil, persistenceError(err)
		}
		return s.operation(ctx, operationID)
	}
	if res.Result == nil || res.Result.Binding == nil {
		return nil, status.Error(codes.Internal, "provider resize did not return confirmed resources")
	}

	if err = persistConfirmedResizeTx(ctx, tx, r.GetResourceSetId(), operationID, execPlan.GetTarget(), res.Result); err != nil {
		return nil, err
	}
	var netEffect effectResource
	if res.Result.Network != nil {
		netEffect = effectResource{ProviderReference: res.Result.Network.ProviderReference}
	}
	effect, err := json.Marshal(resourceEffectIdentity{
		SchemaVersion: 1,
		Provider:      s.Dispatcher.Provider(),
		OperationID:   operationID,
		ResourceSetID: r.GetResourceSetId(),
		AccountID:     res.Result.Binding.AccountId,
		Compute:       effectResource{ResourceID: res.Result.Compute.ID, ProviderReference: res.Result.Compute.ProviderResourceID, ProviderRequestID: res.Result.Compute.ProviderRequestID},
		Storage:       effectResource{ResourceID: res.Result.Storage.ID, ProviderReference: res.Result.Storage.ProviderResourceID, ProviderRequestID: res.Result.Storage.ProviderRequestID},
		Attachment:    effectResource{ResourceID: res.Result.Attachment.ID, ProviderReference: res.Result.Attachment.ProviderAttachmentID, ProviderRequestID: res.Result.Attachment.ProviderRequestID},
		Network:       netEffect,
		ObservedAt:    res.Result.ObservedAt.Format(time.RFC3339Nano),
	})
	if err != nil {
		return nil, persistenceError(err)
	}
	patch, err := effectPatch(fundingJSON, effect)
	if err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result='confirmed',authorization_receipt_ref=$2,provider_request_ref=$3,evidence_ref=$4,error_code=NULL,approved_input=approved_input || $5::jsonb,updated_at=now() WHERE command_id=$1`,
		operationID, receiptRef, res.Result.Compute.ProviderRequestID, operationID, patch); err != nil {
		return nil, persistenceError(err)
	}
	resultBytes, err := json.Marshal(res.Result)
	if err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET result=$2,status='succeeded',stage='succeeded',observation_result='confirmed',error_code=NULL,updated_at=now(),completed_at=now() WHERE id=$1`, operationID, resultBytes); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}
	return s.operation(ctx, operationID)
}

func persistConfirmedResizeTx(ctx context.Context, tx *sql.Tx, setID, operationID string, target *api.ResourcePlanSnapshot, result *ResourceResult) error {
	targetPlanJSON, err := protojson.Marshal(target)
	if err != nil {
		return status.Error(codes.InvalidArgument, "target plan cannot be encoded")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_sets SET compute_plan_id=$2,storage_plan_id=$3,approved_specification=$4,observed_at=$5,updated_at=now() WHERE id=$1`,
		setID, target.GetComputePlanId(), target.GetStoragePlanId(), targetPlanJSON, result.ObservedAt); err != nil {
		return persistenceError(err)
	}
	observedStorage, err := json.Marshal(result.Storage)
	if err != nil {
		return persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resources SET requested_specification=$2,observed_specification=$3,provider_resource_ref=$4,observed_at=$5,updated_at=now() WHERE id=$1 AND resource_set_id=$6 AND kind='storage'`,
		result.Storage.ID, targetPlanJSON, observedStorage, result.Storage.ProviderResourceID, result.ObservedAt, setID); err != nil {
		return persistenceError(err)
	}

	observedCompute, err := json.Marshal(result.Compute)
	if err != nil {
		return persistenceError(err)
	}
	var currentComputeID string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM fabric.resources WHERE resource_set_id=$1 AND kind='compute' AND deleted_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 1`, setID).Scan(&currentComputeID); err != nil {
		return persistenceError(err)
	}
	if currentComputeID == result.Compute.ID {
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.resources SET requested_specification=$2,observed_specification=$3,provider_resource_ref=$4,observed_at=$5,updated_at=now() WHERE id=$1`,
			result.Compute.ID, targetPlanJSON, observedCompute, result.Compute.ProviderResourceID, result.ObservedAt); err != nil {
			return persistenceError(err)
		}
	} else {
		var oldExpires sql.NullTime
		var oldBillingMode string
		if err = tx.QueryRowContext(ctx, `SELECT billing_mode,provider_expires_at FROM fabric.resources WHERE id=$1`, currentComputeID).Scan(&oldBillingMode, &oldExpires); err != nil {
			return persistenceError(err)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.resources SET deleted_at=now(),deletion_evidence_ref=$2,updated_at=now() WHERE id=$1`, currentComputeID, operationID); err != nil {
			return persistenceError(err)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO fabric.resources (id,resource_set_id,kind,provider_resource_ref,provider_purchase_key,billing_mode,requested_specification,observed_specification,observation_result,provider_expires_at,observed_at) VALUES ($1,$2,'compute',$3,$4,$5,$6,$7,'confirmed',$8,$9) ON CONFLICT (id) DO UPDATE SET provider_resource_ref=EXCLUDED.provider_resource_ref,requested_specification=EXCLUDED.requested_specification,observed_specification=EXCLUDED.observed_specification,observed_at=EXCLUDED.observed_at,updated_at=now()`,
			result.Compute.ID, setID, result.Compute.ProviderResourceID, "purchase:"+result.Compute.ID, oldBillingMode, targetPlanJSON, observedCompute, oldExpires, result.ObservedAt); err != nil {
			return persistenceError(err)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.attachments SET detached_at=now(),updated_at=now() WHERE resource_set_id=$1 AND detached_at IS NULL`, setID); err != nil {
			return persistenceError(err)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO fabric.attachments (id,resource_set_id,storage_resource_id,execution_resource_id,mount_path,access_mode,observation_result,evidence_ref) VALUES ($1,$2,$3,$4,'/var/lib/opl/data','ReadWriteOnce','confirmed',$5) ON CONFLICT (id) DO UPDATE SET execution_resource_id=EXCLUDED.execution_resource_id,evidence_ref=EXCLUDED.evidence_ref,detached_at=NULL,updated_at=now()`,
			result.Attachment.ID, setID, result.Storage.ID, result.Compute.ID, result.Attachment.ProviderRequestID); err != nil {
			return persistenceError(err)
		}
	}
	return nil
}

func loadVerifiedPreparedPlanTx(ctx context.Context, tx *sql.Tx, setID, workspaceID string, ref *api.ProviderPlanChangeExecutionPlanReference, target *api.ResourcePlanSnapshot) (*api.ProviderPlanChangeExecutionPlan, string, []byte, error) {
	var (
		storedSetID, obs, storedDigest string
		planBytes                      []byte
	)
	err := tx.QueryRowContext(ctx, `SELECT resource_set_id,observation_result,COALESCE(execution_plan_digest,''),execution_plan_bytes FROM fabric.resource_actions WHERE id=$1 AND action='prepare_resize'`, ref.GetId()).
		Scan(&storedSetID, &obs, &storedDigest, &planBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil, status.Error(codes.FailedPrecondition, "prepared resize execution plan does not exist")
	}
	if err != nil {
		return nil, "", nil, persistenceError(err)
	}
	if storedSetID != setID || obs != "confirmed" || storedDigest != ref.GetDigest() || sha256Digest(planBytes) != storedDigest {
		return nil, "", nil, status.Error(codes.FailedPrecondition, "prepared resize execution plan digest mismatch")
	}
	plan := &api.ProviderPlanChangeExecutionPlan{}
	if err = proto.Unmarshal(planBytes, plan); err != nil {
		return nil, "", nil, status.Error(codes.DataLoss, "prepared resize execution plan cannot be decoded")
	}
	if plan.GetWorkspaceId() != workspaceID ||
		plan.GetSourceResourceSetId() != setID ||
		plan.GetReference().GetStrategy() != ref.GetStrategy() ||
		plan.GetReference().GetApprovalReceiptId() != ref.GetApprovalReceiptId() ||
		!proto.Equal(plan.GetTarget(), target) {
		return nil, "", nil, status.Error(codes.FailedPrecondition, "resize command differs from approved execution plan")
	}
	return plan, storedDigest, planBytes, nil
}

func (s *Service) resizeFundingEvidence(ctx context.Context, r *api.ResizeResourcesCommand) (json.RawMessage, string, bool) {
	if s.Ledger == nil || r.GetFundingEvidence() == nil {
		return nil, "", false
	}
	call := proto.Clone(r.GetContext()).(*api.CallContext)
	call.AuthorizationContextId = ""
	receipt, err := s.Ledger.ReadReceiptByReference(ctx, &api.GetReceiptByReferenceRequest{
		Context:                call,
		Owner:                  "workspace",
		OwnerEvidenceReference: r.GetPlanChangeId(),
	})
	if err != nil || receipt.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
		receipt.GetOperationId() != r.GetPlanChangeId() ||
		receipt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED {
		return nil, "", false
	}
	switch funding := r.GetFundingEvidence().GetFunding().(type) {
	case *api.PlanChangeFundingEvidence_ConfirmedCharge:
		cc := funding.ConfirmedCharge
		if cc == nil || cc.GetAmountUsdMicros() <= 0 || receipt.GetId() != cc.GetChargeReceiptId() {
			return nil, "", false
		}
		if receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE &&
			receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT &&
			receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION {
			return nil, "", false
		}
		ev, ok := confirmedChargeEvidence(receipt)
		return ev, receipt.GetId(), ok
	case *api.PlanChangeFundingEvidence_ZeroAmount:
		za := funding.ZeroAmount
		if za == nil || receipt.GetId() != za.GetZeroAmountReceiptId() {
			return nil, "", false
		}
		if receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE &&
			receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_LOCAL_NO_CHARGE {
			return nil, "", false
		}
		ev, ok := confirmedChargeEvidence(receipt)
		return ev, receipt.GetId(), ok
	default:
		return nil, "", false
	}
}

func resizeProviderClaim(setID, planChangeID string) string {
	return "resize:" + setID + ":" + planChangeID
}

func validateResizeResourcesCommand(r *api.ResizeResourcesCommand) error {
	if r == nil ||
		strings.TrimSpace(r.GetWorkspaceId()) == "" ||
		strings.TrimSpace(r.GetResourceSetId()) == "" ||
		strings.TrimSpace(r.GetExpectedResourceVersion()) == "" ||
		strings.TrimSpace(r.GetQuoteAcceptanceId()) == "" ||
		strings.TrimSpace(r.GetPlanChangeId()) == "" ||
		strings.TrimSpace(r.GetTransitionId()) == "" ||
		strings.TrimSpace(r.GetContext().GetIdempotencyKey()) == "" ||
		r.GetExecutionEpoch() <= 0 ||
		r.GetTarget() == nil {
		return status.Error(codes.InvalidArgument, "workspace, resource set, expected version, target plan, acceptance, plan change, transition, execution epoch and idempotency key are required")
	}
	ep := r.GetExecutionPlan()
	if ep == nil || strings.TrimSpace(ep.GetId()) == "" || strings.TrimSpace(ep.GetDigest()) == "" || ep.GetStrategy() == 0 || strings.TrimSpace(ep.GetApprovalReceiptId()) == "" {
		return status.Error(codes.InvalidArgument, "execution plan reference id, digest, strategy and approval receipt are required")
	}
	switch f := r.GetFundingEvidence().GetFunding().(type) {
	case *api.PlanChangeFundingEvidence_ConfirmedCharge:
		if f.ConfirmedCharge == nil || strings.TrimSpace(f.ConfirmedCharge.GetWalletOperationId()) == "" || strings.TrimSpace(f.ConfirmedCharge.GetChargeReceiptId()) == "" || f.ConfirmedCharge.GetAmountUsdMicros() <= 0 {
			return status.Error(codes.InvalidArgument, "confirmed charge funding evidence requires wallet operation, receipt and positive amount")
		}
	case *api.PlanChangeFundingEvidence_ZeroAmount:
		if f.ZeroAmount == nil || strings.TrimSpace(f.ZeroAmount.GetZeroAmountReceiptId()) == "" {
			return status.Error(codes.InvalidArgument, "zero amount funding evidence requires zeroAmountReceiptId")
		}
	default:
		return status.Error(codes.InvalidArgument, "funding evidence is required")
	}
	return nil
}
