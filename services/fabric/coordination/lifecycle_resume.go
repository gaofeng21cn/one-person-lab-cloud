package coordination

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
)

// resumeStop advances one recorded stop.
//
// The provider mutation of one epoch is sent at most once. When the epoch was
// already sent, the attempt reads the provider back instead: the confirmed
// absence of the compute and the retained volume are the facts that complete
// the stop, and an unknown outcome keeps the operation awaiting confirmation
// rather than reporting a compute that is gone.
func (s *Service) resumeStop(ctx context.Context, r *api.StopResourcesCommand, operationID string) (*api.Operation, error) {
	current, err := s.operation(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if current.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		current.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED ||
		s.Dispatcher == nil {
		return current, nil
	}
	if current.GetResourceId() != r.GetResourceSetId() {
		return nil, status.Error(codes.FailedPrecondition, "the stop operation belongs to another resource set")
	}
	deadline := r.GetHotRetentionDeadlineAt().AsTime().UTC()
	result, err := s.lifecycleResult(ctx, r.GetResourceSetId())
	if err != nil {
		return nil, err
	}
	fence, err := s.readLifecycleFence(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if fence.Observation == "confirmed" {
		return s.operation(ctx, operationID)
	}
	intent := ResourceStopIntent{
		TenantID: r.GetContext().GetScope().GetTenant().GetTenantId(), WorkspaceID: r.GetWorkspaceId(),
		OperationID: operationID, ResourceSetID: r.GetResourceSetId(),
		HotRetentionDeadlineAt: deadline, IdempotencyKey: operationID + ":stop", Current: result,
	}
	if fence.DispatchState == "sent" {
		// The epoch's mutation was already sent. Only the provider's own
		// readback may resolve it, so this attempt sends nothing.
		intent.Mutate = false
		fact, dispatchErr := s.Dispatcher.StopResources(ctx, intent)
		if dispatchErr != nil {
			return s.recordLifecycleUnknown(ctx, operationID, "provider_suspend")
		}
		if confirmedStop(fact, deadline) {
			return s.confirmStop(ctx, operationID, r.GetResourceSetId(), fact)
		}
		if fact.DispatchState != contracts.WorkspaceDeleteOutcomePendingRetry {
			return s.recordLifecycleUnknown(ctx, operationID, "provider_suspend")
		}
		// The provider's readback proves the mutation never applied, so a
		// fresh epoch may send it once.
	}
	epoch, err := s.claimLifecycleEpoch(ctx, r.GetResourceSetId(), operationID, r.GetWorkspaceId())
	if err != nil {
		return nil, err
	}
	intent.ExecutionEpoch, intent.Mutate = epoch, true
	fact, dispatchErr := s.Dispatcher.StopResources(ctx, intent)
	if dispatchErr != nil {
		return s.recordLifecycleUnknown(ctx, operationID, "provider_suspend")
	}
	if !confirmedStop(fact, deadline) {
		return s.recordLifecycleUnknown(ctx, operationID, "provider_suspend")
	}
	return s.confirmStop(ctx, operationID, r.GetResourceSetId(), fact)
}

// resumeStart advances one recorded start.
//
// The confirmed charge is re-read from the Ledger owner before any provider
// mutation: an unconfirmed charge never starts a compute.
func (s *Service) resumeStart(ctx context.Context, r *api.StartResourcesCommand, operationID string) (*api.Operation, error) {
	current, err := s.operation(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if current.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		current.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED ||
		s.Dispatcher == nil {
		return current, nil
	}
	if current.GetResourceId() != r.GetResourceSetId() {
		return nil, status.Error(codes.FailedPrecondition, "the start operation belongs to another resource set")
	}
	billingMode, err := s.lifecycleBillingMode(ctx, r.GetResourceSetId())
	if err != nil {
		return nil, err
	}
	funding, authorized := s.lifecycleFundingEvidence(ctx, r.GetContext(), r.GetObligationId(), r.GetConfirmedChargeReceiptId(), r.GetWorkspaceId(), billingMode)
	if !authorized {
		// The charge is not confirmed for this obligation yet. The operation
		// stays recorded and no provider mutation is dispatched.
		return current, nil
	}
	result, err := s.lifecycleResult(ctx, r.GetResourceSetId())
	if err != nil {
		return nil, err
	}
	fence, err := s.readLifecycleFence(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if fence.Observation == "confirmed" {
		return s.operation(ctx, operationID)
	}
	intent := ResourceStartIntent{
		TenantID: r.GetContext().GetScope().GetTenant().GetTenantId(), WorkspaceID: r.GetWorkspaceId(),
		OperationID: operationID, ResourceSetID: r.GetResourceSetId(),
		ObligationID: r.GetObligationId(), IdempotencyKey: operationID + ":start", Current: result,
	}
	if fence.DispatchState == "sent" {
		intent.Mutate = false
		fact, dispatchErr := s.Dispatcher.StartResources(ctx, intent)
		if dispatchErr != nil {
			return s.recordLifecycleUnknown(ctx, operationID, "provider_resume")
		}
		if confirmedStart(fact) {
			return s.confirmStart(ctx, operationID, r.GetResourceSetId(), fact, funding, r.GetConfirmedChargeReceiptId())
		}
		if fact.DispatchState != contracts.WorkspaceDeleteOutcomePendingRetry {
			return s.recordLifecycleUnknown(ctx, operationID, "provider_resume")
		}
	}
	epoch, err := s.claimLifecycleEpoch(ctx, r.GetResourceSetId(), operationID, r.GetWorkspaceId())
	if err != nil {
		return nil, err
	}
	intent.ExecutionEpoch, intent.Mutate = epoch, true
	fact, dispatchErr := s.Dispatcher.StartResources(ctx, intent)
	if dispatchErr != nil {
		return s.recordLifecycleUnknown(ctx, operationID, "provider_resume")
	}
	if !confirmedStart(fact) {
		return s.recordLifecycleUnknown(ctx, operationID, "provider_resume")
	}
	return s.confirmStart(ctx, operationID, r.GetResourceSetId(), fact, funding, r.GetConfirmedChargeReceiptId())
}

// resumeRelease advances one recorded release.
//
// The release destroys the Workspace's data, so it only completes on the
// provider's confirmed absence of the volume. An unknown outcome leaves the
// volume in place and keeps the operation in the readback path.
func (s *Service) resumeRelease(ctx context.Context, r *api.ReleaseResourcesCommand, operationID string) (*api.Operation, error) {
	current, err := s.operation(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if current.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		current.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED ||
		s.Dispatcher == nil {
		return current, nil
	}
	if current.GetResourceId() != r.GetResourceSetId() {
		return nil, status.Error(codes.FailedPrecondition, "the release operation belongs to another resource set")
	}
	result, err := s.lifecycleResult(ctx, r.GetResourceSetId())
	if err != nil {
		return nil, err
	}
	fence, err := s.readLifecycleFence(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if fence.Observation == "confirmed" {
		return s.operation(ctx, operationID)
	}
	intent := ResourceReleaseIntent{
		TenantID: r.GetContext().GetScope().GetTenant().GetTenantId(), WorkspaceID: r.GetWorkspaceId(),
		OperationID: operationID, ResourceSetID: r.GetResourceSetId(),
		ObligationID: r.GetObligationId(), IdempotencyKey: operationID + ":release", Current: result,
	}
	if fence.DispatchState == "sent" {
		intent.Mutate = false
		fact, dispatchErr := s.Dispatcher.ReleaseResources(ctx, intent)
		if dispatchErr != nil {
			return s.recordLifecycleUnknown(ctx, operationID, "storage_deletion")
		}
		if confirmedRelease(fact) {
			return s.confirmRelease(ctx, operationID, r.GetResourceSetId(), fact)
		}
		if fact.DispatchState != contracts.WorkspaceDeleteOutcomePendingRetry {
			return s.recordLifecycleUnknown(ctx, operationID, "storage_deletion")
		}
	}
	epoch, err := s.claimLifecycleEpoch(ctx, r.GetResourceSetId(), operationID, r.GetWorkspaceId())
	if err != nil {
		return nil, err
	}
	intent.ExecutionEpoch, intent.Mutate = epoch, true
	fact, dispatchErr := s.Dispatcher.ReleaseResources(ctx, intent)
	if dispatchErr != nil {
		return s.recordLifecycleUnknown(ctx, operationID, "storage_deletion")
	}
	if !confirmedRelease(fact) {
		return s.recordLifecycleUnknown(ctx, operationID, "storage_deletion")
	}
	return s.confirmRelease(ctx, operationID, r.GetResourceSetId(), fact)
}

// confirmedStop reports whether the provider confirmed both facts a stop
// needs: the compute no longer runs, and the volume is still there under its
// original identity. The retention window the provider honoured must be the
// window the owner granted.
func confirmedStop(fact ResourceStopFact, deadline time.Time) bool {
	return fact.ComputeStopped && fact.VolumeRetained && fact.HotRetentionDeadlineAt.Equal(deadline)
}

// confirmedStart reports whether the provider confirmed the restarted compute
// and the reattachment of the retained volume.
func confirmedStart(fact ResourceStartFact) bool {
	return fact.ComputeRunning && fact.VolumeReattached
}

// confirmedRelease reports whether the provider confirmed the volume's
// absence.
func confirmedRelease(fact ResourceReleaseFact) bool {
	return fact.VolumeAbsent
}

// lifecycleResult reads the confirmed resource result one lifecycle action
// acts on.
func (s *Service) lifecycleResult(ctx context.Context, setID string) (*ResourceResult, error) {
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()
	result, err := lifecycleIntentResult(ctx, tx, setID)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// lifecycleBillingMode reads the billing mode of the resource set's compute.
func (s *Service) lifecycleBillingMode(ctx context.Context, setID string) (string, error) {
	var billingMode string
	err := s.DB.QueryRowContext(ctx, `SELECT billing_mode FROM fabric.resources WHERE resource_set_id=$1 AND kind='compute'`, setID).Scan(&billingMode)
	if errors.Is(err, sql.ErrNoRows) {
		return "", status.Error(codes.FailedPrecondition, "the resource set has no compute resource")
	}
	if err != nil {
		return "", persistenceError(err)
	}
	return billingMode, nil
}

// recordLifecycleUnknown keeps one lifecycle action in the readback path.
//
// An unreadable or unfinished provider is never reported as a confirmed
// absence: the action stays unknown and the operation stays awaiting
// confirmation, so the next attempt reads the provider back.
func (s *Service) recordLifecycleUnknown(ctx context.Context, operationID, stage string) (*api.Operation, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result='unknown',error_code='DEPENDENCY_UNAVAILABLE',updated_at=now() WHERE command_id=$1`, operationID); err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET status='awaiting_confirmation',stage=$2,observation_result='unknown',error_code='DEPENDENCY_UNAVAILABLE',updated_at=now() WHERE id=$1`, operationID, stage); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}
	return s.operation(ctx, operationID)
}

// confirmStop stores the confirmed hot retention of one resource set.
func (s *Service) confirmStop(ctx context.Context, operationID, setID string, fact ResourceStopFact) (*api.Operation, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result='confirmed',evidence_ref=$2,provider_request_ref=$3,error_code=NULL,updated_at=now() WHERE command_id=$1`,
		operationID, nullString(fact.EvidenceRef), nullString(fact.VolumeProviderReference)); err != nil {
		return nil, persistenceError(err)
	}
	// The retention window is the owner's fact and the provider honoured it
	// unchanged, so the set records exactly that window.
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_sets SET hot_retained_at=now(),hot_retention_deadline_at=$2,updated_at=now() WHERE id=$1`, setID, fact.HotRetentionDeadlineAt); err != nil {
		return nil, persistenceError(err)
	}
	result, err := json.Marshal(fact)
	if err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET result=$2,status='succeeded',stage='succeeded',observation_result='confirmed',error_code=NULL,updated_at=now(),completed_at=now() WHERE id=$1`, operationID, result); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}
	return s.operation(ctx, operationID)
}

// confirmStart stores the confirmed restart of one hot-retained resource set.
func (s *Service) confirmStart(ctx context.Context, operationID, setID string, fact ResourceStartFact, funding json.RawMessage, receiptID string) (*api.Operation, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()
	patch, err := effectPatch(funding, funding)
	if err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result='confirmed',authorization_receipt_ref=$2,evidence_ref=$3,provider_request_ref=$4,error_code=NULL,approved_input=approved_input || $5::jsonb,updated_at=now() WHERE command_id=$1`,
		operationID, nullString(receiptID), nullString(fact.EvidenceRef), nullString(fact.VolumeProviderReference), patch); err != nil {
		return nil, persistenceError(err)
	}
	// The Workspace runs again: it is no longer hot-retained.
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_sets SET hot_retained_at=NULL,hot_retention_deadline_at=NULL,updated_at=now() WHERE id=$1`, setID); err != nil {
		return nil, persistenceError(err)
	}
	result, err := json.Marshal(fact)
	if err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET result=$2,status='succeeded',stage='succeeded',observation_result='confirmed',error_code=NULL,updated_at=now(),completed_at=now() WHERE id=$1`, operationID, result); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}
	return s.operation(ctx, operationID)
}

// confirmRelease stores the confirmed release of one retained volume.
func (s *Service) confirmRelease(ctx context.Context, operationID, setID string, fact ResourceReleaseFact) (*api.Operation, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result='confirmed',evidence_ref=$2,provider_request_ref=$3,error_code=NULL,updated_at=now() WHERE command_id=$1`,
		operationID, nullString(fact.EvidenceRef), nullString(fact.VolumeProviderReference)); err != nil {
		return nil, persistenceError(err)
	}
	// The volume's absence is the owning surface's readback, so the released
	// resource row carries that evidence.
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resources SET deleted_at=now(),deletion_evidence_ref=$2,observed_at=$3,updated_at=now() WHERE resource_set_id=$1 AND kind='storage' AND deleted_at IS NULL`,
		setID, nullString(fact.EvidenceRef), nullableTime(fact.ObservedAt)); err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_sets SET hot_retained_at=NULL,hot_retention_deadline_at=NULL,updated_at=now() WHERE id=$1`, setID); err != nil {
		return nil, persistenceError(err)
	}
	result, err := json.Marshal(fact)
	if err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET result=$2,status='succeeded',stage='succeeded',observation_result='confirmed',error_code=NULL,updated_at=now(),completed_at=now() WHERE id=$1`, operationID, result); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}
	return s.operation(ctx, operationID)
}
