package launch

// This file owns the retention sweep of the v1.0 compute and data-custody
// axis: the release of a retained volume after its hot-retention window ended,
// and the immutable credential that records that the data left the platform.
//
// The sweep is safe to run repeatedly. One Workspace has at most one open purge
// obligation, the provider release is issued under one command identity, and the
// Ledger credential is bound to one owner reference, so a second pass neither
// releases a second volume nor records a second credential.
//
// The release fence is real in both directions:
//
//   - nothing may release a volume unless the credential can be written, so the
//     owner resolves the exact retained volume identity and the credential
//     owner before it dispatches the release;
//   - the credential must not claim a release the provider has not confirmed, so
//     the credential is written only after the provider confirmed the release.
//
// A failed or unknown release keeps the volume and retries. A confirmed release
// whose credential cannot be written is not released again: only the credential
// is retried, because the data already left the platform and the platform owes
// the record of it.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/ownerstore"
)

// purgeOrder is the immutable accepted purge intent. It continues the stop
// obligation that created the retention window, so it carries the stop's own
// actor, scope, grant and resource set.
type purgeOrder struct {
	AuthorizationContextID string `json:"authorizationContextId"`
	InputDigest            string `json:"inputDigest"`
	StopOperationID        string `json:"stopOperationId"`
	GrantID                string `json:"grantId"`
	ActorID                string `json:"actorId"`
	ResourceSetID          string `json:"resourceSetId"`
	StopAt                 string `json:"stopAt"`
	// HotRetentionDeadlineAt is the instant the retained volume was released.
	HotRetentionDeadlineAt string `json:"hotRetentionDeadlineAt"`
}

// purgeResult records the exact identities this purge already obtained from
// their owners.
type purgeResult struct {
	PendingStep     string `json:"pendingStep,omitempty"`
	PendingAttempts int    `json:"pendingAttempts,omitempty"`
	// ReleaseOperation is the provider's own release operation. Its recorded
	// identity is the proof that the volume was released, so a retry never
	// releases it a second time.
	ReleaseOperation json.RawMessage `json:"releaseOperation,omitempty"`
	ResourceReadback json.RawMessage `json:"resourceReadback,omitempty"`
	// PurgeCredential is the immutable Ledger credential that records the
	// release.
	PurgeCredential   json.RawMessage `json:"purgeCredential,omitempty"`
	PurgeCredentialID string          `json:"purgeCredentialId,omitempty"`
	ReleasedAt        string          `json:"releasedAt,omitempty"`
	// ReleasedVolumeID is the exact retained volume this purge released. It is
	// resolved from the provider's own confirmed readback before the release is
	// dispatched, because a credential that cannot name the released volume may
	// not be written.
	ReleasedVolumeID string `json:"releasedVolumeId,omitempty"`
}

// purgeCredentialSummary is the structured evidence a purge credential carries:
// the Workspace, the retained volume that was released and the confirmed
// release outcome. The Ledger validates this document before it stores it, so
// a credential that names no volume or claims an unconfirmed release is
// refused.
type purgeCredentialSummary struct {
	WorkspaceID        string `json:"workspaceId"`
	ResourceSetID      string `json:"resourceSetId"`
	ReleasedVolumeID   string `json:"releasedVolumeId"`
	ReleaseOutcome     string `json:"releaseOutcome"`
	ReleaseOperationID string `json:"releaseOperationId"`
	RetentionDeadline  string `json:"retentionDeadlineAt"`
}

func decodePurge(op ownerstore.Operation) (purgeOrder, purgeResult, error) {
	var order purgeOrder
	var result purgeResult
	if json.Unmarshal(op.AcceptedInput, &order) != nil || json.Unmarshal(op.Result, &result) != nil {
		return order, result, status.Error(codes.DataLoss, "stored Workspace purge is invalid")
	}
	return order, result, nil
}

// purgeEvidence is this purge's own owner commit. It continues the stop
// obligation that created the retention window, so it carries that
// obligation's authorization context and actor, and its accepted action is the
// release of the retained volume.
func purgeEvidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	order, _, err := decodePurge(op)
	if err != nil {
		return nil, err
	}
	return &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: op.ID, ResourceId: op.ResourceID, AcceptedInputDigest: order.InputDigest, CommittedVersion: 1, AcceptedAt: timestamppb.New(op.CreatedAt), AuthorizationContextId: order.AuthorizationContextID, ActorId: op.ActorID, Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: op.TenantID}}}, AcceptedAction: purgeWorkspaceAction, AuthorizationResource: workspaceResource(op.ResourceID), ContinuationResources: []*api.AuthorizationResource{workspaceResource(op.ResourceID)}}, nil
}

// sweepHotRetention releases the retained volumes whose hot-retention window
// ended. A Workspace that is not yet past its deadline is never touched, and a
// Workspace whose release or credential is unresolved keeps its volume and is
// retried.
func (s *Service) sweepHotRetention(ctx context.Context, now time.Time) error {
	rows, err := s.Store.DB().QueryContext(ctx, `SELECT w.id FROM workspace.workspaces w
		WHERE w.status='stopped_hot' AND w.hot_retention_deadline_at <= $1
		AND NOT EXISTS (SELECT 1 FROM workspace.operations o WHERE o.resource_id=w.id AND o.kind='purge_workspace'
			AND o.status IN ('accepted','running','awaiting_confirmation','needs_attention'))
		ORDER BY w.hot_retention_deadline_at, w.id LIMIT $2::int`, now, lifecycleSweepLimit)
	if err != nil {
		return dbError(err)
	}
	ids, err := scanIDs(rows)
	if err != nil {
		return err
	}
	var failures []error
	for _, workspaceID := range ids {
		if _, err = s.purgeRetainedVolume(ctx, workspaceID, now); err != nil {
			failures = append(failures, err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.Join(failures...)
}

// purgeRetainedVolume opens the one purge obligation of a Workspace whose
// retention window ended and advances it.
func (s *Service) purgeRetainedVolume(ctx context.Context, workspaceID string, now time.Time) (string, error) {
	operationID, err := s.openPurgeOperation(ctx, workspaceID, now)
	if err != nil || operationID == "" {
		return operationID, err
	}
	return operationID, s.resumePurge(ctx, operationID)
}

// openPurgeOperation records the one purge obligation of a Workspace. The
// advisory lock serializes the sweep passes, so one Workspace has one release
// and one credential.
func (s *Service) openPurgeOperation(ctx context.Context, workspaceID string, now time.Time) (string, error) {
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return "", dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "workspace.purge:"+workspaceID); err != nil {
		return "", dbError(err)
	}
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT id FROM workspace.operations WHERE resource_id=$1 AND kind='purge_workspace'
		AND status IN ('accepted','running','awaiting_confirmation','needs_attention')
		ORDER BY created_at DESC, id DESC LIMIT 1`, workspaceID).Scan(&existing)
	if err == nil {
		// A pending observation is not due again yet, so the sweep does not
		// replay the same provider command on every pass.
		var due bool
		if err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM workspace.saga_steps st
			WHERE st.operation_id=$1 AND st.next_attempt_at>now())`, existing).Scan(&due); err != nil {
			return "", dbError(err)
		}
		if !due {
			return "", nil
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", dbError(err)
	}
	var state, tenant string
	var deadline, stoppedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT status,COALESCE(tenant_id,''),hot_retention_deadline_at,stopped_at
		FROM workspace.workspaces WHERE id=$1 FOR UPDATE`, workspaceID).Scan(&state, &tenant, &deadline, &stoppedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", dbError(err)
	}
	if state != "stopped_hot" || !deadline.Valid {
		return "", nil
	}
	if deadline.Time.After(now) {
		// The retention window is still open, so the retained volume stays.
		return "", nil
	}
	var stopID, stopActor, stopGrant, stopResourceSet, stopAuthorizationContext string
	var stopRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT o.id,o.actor_id,COALESCE(o.accepted_input->>'authorizationContextId',''),
		COALESCE(o.result->>'grantId',''),COALESCE(o.accepted_input->>'resourceSetId','')
		FROM workspace.operations o WHERE o.resource_id=$1 AND o.kind='stop_workspace'
		ORDER BY created_at DESC, id DESC LIMIT 1`, workspaceID).Scan(&stopID, &stopActor, &stopAuthorizationContext, &stopGrant, &stopResourceSet)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", dbError(err)
	}
	if stopResourceSet == "" || stopGrant == "" {
		// Without the stop's own resource set and grant there is no accepted
		// obligation to continue, so nothing is released.
		return "", nil
	}
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(result,'{}'::jsonb) FROM workspace.operations WHERE id=$1`, stopID).Scan(&stopRaw); err != nil {
		return "", dbError(err)
	}
	var stopOutcome stopResult
	if json.Unmarshal(stopRaw, &stopOutcome) != nil {
		return "", status.Error(codes.DataLoss, "stored Workspace stop result is invalid")
	}
	order := purgeOrder{
		AuthorizationContextID: stopAuthorizationContext,
		StopOperationID:        stopID,
		GrantID:                stopGrant,
		ActorID:                stopActor,
		ResourceSetID:          stopResourceSet,
		HotRetentionDeadlineAt: deadline.Time.UTC().Format(time.RFC3339Nano),
	}
	if stoppedAt.Valid {
		order.StopAt = stoppedAt.Time.UTC().Format(time.RFC3339Nano)
	}
	material, err := json.Marshal(struct {
		Workspace string `json:"workspaceId"`
		Stop      string `json:"stopOperationId"`
		Deadline  string `json:"hotRetentionDeadlineAt"`
	}{workspaceID, stopID, deadline.Time.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return "", status.Error(codes.Internal, "Workspace purge intent cannot be encoded")
	}
	order.InputDigest = "sha256:" + ownerstore.HashRequestBody(material)
	raw, err := json.Marshal(order)
	if err != nil {
		return "", status.Error(codes.Internal, "Workspace purge intent cannot be encoded")
	}
	oid := id("op_")
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: oid, TenantID: tenant, ActorID: stopActor, Kind: purgeKind, ResourceID: workspaceID, Stage: "asset_custody", RequestID: "purge:" + workspaceID, AcceptedInput: raw})
	if err != nil {
		return "", dbError(err)
	}
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations SET created_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 RETURNING created_at,updated_at`, oid).Scan(&op.CreatedAt, &op.UpdatedAt); err != nil {
		return "", dbError(err)
	}
	if err = tx.Commit(); err != nil {
		return "", dbError(err)
	}
	return oid, nil
}

// retainedVolumeIdentity resolves the exact retained volume of a hot-retained
// resource set from the provider's own confirmed readback, under the stop
// obligation's own grant. A volume that cannot be named is an empty identity,
// and an empty identity means the purge may not release anything: a credential
// that cannot name the released volume may not be written.
func (s *Service) retainedVolumeIdentity(ctx context.Context, op ownerstore.Operation, order purgeOrder, step string) (string, error) {
	if s.Fabric == nil {
		return "", nil
	}
	request := &api.ResourceReadbackRequest{Context: purgeContinuation(op, order.GrantID, step), ResourceSetId: order.ResourceSetID}
	readback, err := s.Fabric.ReadResources(ctx, request)
	if err != nil {
		return "", err
	}
	if readback.GetResourceSetId() != order.ResourceSetID || readback.GetWorkspaceId() != op.ResourceID {
		return "", status.Error(codes.DataLoss, "Fabric readback does not identify the retained resources")
	}
	binding := readback.GetExecutionResources()
	if binding.GetStorageVolumeId() != "" {
		return binding.GetStorageVolumeId(), nil
	}
	return binding.GetDataAttachmentId(), nil
}

// resumePurge continues one committed purge under its own worker lease.
func (s *Service) resumePurge(ctx context.Context, operationID string) error {
	ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	op, err := s.Store.ReadOperation(ctx, operationID)
	if err != nil {
		return dbError(err)
	}
	if op.Terminal() {
		return nil
	}
	if op.Kind != purgeKind {
		return status.Error(codes.FailedPrecondition, "operation is not a Workspace purge")
	}
	token := id("lease_")
	var leased string
	err = s.Store.DB().QueryRowContext(ctx, `UPDATE workspace.operations SET worker_lease_token=$2,worker_lease_until=now()+interval '60 seconds'
		WHERE id=$1 AND status NOT IN ('succeeded','failed','cancelled') AND (worker_lease_until IS NULL OR worker_lease_until<now()) RETURNING id`, operationID, token).Scan(&leased)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return dbError(err)
	}
	defer func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer releaseCancel()
		_, _ = s.Store.DB().ExecContext(releaseCtx, `UPDATE workspace.operations SET worker_lease_token=NULL,worker_lease_until=NULL WHERE id=$1 AND worker_lease_token=$2`, operationID, token)
	}()
	op, err = s.Store.ReadOperation(ctx, operationID)
	if err != nil {
		return dbError(err)
	}
	order, result, err := decodePurge(op)
	if err != nil {
		return err
	}
	released, err := s.releaseRetainedVolume(ctx, op, token, order, &result)
	if err != nil || !released {
		return err
	}
	if err = s.recordPurgeCredential(ctx, op, token, order, &result); err != nil {
		return err
	}
	return s.recordPurgedWorkspace(ctx, op, token, &result)
}

// releaseRetainedVolume releases the retained volume through the provider and
// proves through the provider's own answer that the release happened.
func (s *Service) releaseRetainedVolume(ctx context.Context, op ownerstore.Operation, token string, order purgeOrder, result *purgeResult) (bool, error) {
	if s.Fabric == nil {
		return false, s.checkpointPurge(ctx, op, token, "release_resources", "asset_custody", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
	}
	if result.ReleasedVolumeID == "" {
		// The release fence: the retained volume is named from the provider's
		// own confirmed readback before anything is released, because the
		// credential that records the release must name that volume.
		volume, err := s.retainedVolumeIdentity(ctx, op, order, "read_retained_volume")
		if err != nil {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, err)
		}
		if volume == "" {
			return false, s.checkpointPurge(ctx, op, token, "release_resources", "asset_custody", "needs_attention", "rejected", "", "VALIDATION_FAILED", result)
		}
		result.ReleasedVolumeID = volume
	}
	if len(result.ReleaseOperation) == 0 {
		observed, err := s.Fabric.ReadResources(ctx, &api.ResourceReadbackRequest{Context: purgeContinuation(op, order.GrantID, "read_resources_before_release"), ResourceSetId: order.ResourceSetID})
		if err != nil {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, err)
		}
		if observed.GetResourceSetId() != order.ResourceSetID || observed.GetWorkspaceId() != op.ResourceID {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, status.Error(codes.DataLoss, "Fabric readback does not identify the retained resources"))
		}
		request := &api.ReleaseResourcesCommand{Context: purgeContinuation(op, order.GrantID, "release_resources"), WorkspaceId: op.ResourceID, ResourceSetId: order.ResourceSetID, ExpectedResourceVersion: observed.GetResourceVersion(), ObligationId: op.ID}
		if err := s.beginStep(ctx, op, token, "release_resources", 0, "fabric", "asset_custody", request); err != nil {
			return false, err
		}
		released, err := s.Fabric.ReleaseResources(ctx, request)
		if err != nil {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, err)
		}
		if err = validateResourceRelease(op, order, released); err != nil {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, err)
		}
		result.ReleaseOperation = wire(released)
	} else {
		// The provider may still be finishing the release. The command is
		// immutable, so the same command is observed again under the same
		// idempotency key instead of a second release.
		original := &api.ReleaseResourcesCommand{}
		var raw []byte
		if err := s.Store.DB().QueryRowContext(ctx, `SELECT input_snapshot FROM workspace.saga_steps WHERE operation_id=$1 AND step_key='release_resources'`, op.ID).Scan(&raw); err != nil {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, dbError(err))
		}
		if protojson.Unmarshal(raw, original) != nil || original.GetWorkspaceId() != op.ResourceID || original.GetResourceSetId() != order.ResourceSetID {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, status.Error(codes.DataLoss, "stored Fabric release command is invalid"))
		}
		observed, err := s.Fabric.ReleaseResources(ctx, original)
		if err != nil {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, err)
		}
		if err = validateResourceRelease(op, order, observed); err != nil {
			return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, err)
		}
		result.ReleaseOperation = wire(observed)
	}
	released := &api.Operation{}
	if protojson.Unmarshal(result.ReleaseOperation, released) != nil {
		return false, s.failedPurgeCall(ctx, op, token, "release_resources", "asset_custody", *result, status.Error(codes.DataLoss, "stored Fabric release operation is invalid"))
	}
	switch {
	case released.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED &&
		released.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED:
		if result.ReleasedAt == "" {
			result.ReleasedAt = s.lifecycleNow().UTC().Format(time.RFC3339Nano)
		}
		return true, s.checkpointPurge(ctx, op, token, "release_resources", "asset_custody", "running", "confirmed", released.GetOperationId(), "", result)
	case released.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED &&
		released.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED:
		// A refused release keeps the volume. The customer's data stays until
		// the provider confirms the release, and the sweep observes the same
		// command again.
		return false, s.checkpointPurge(ctx, op, token, "release_resources", "asset_custody", "awaiting_confirmation", "unknown", released.GetOperationId(), "DEPENDENCY_UNAVAILABLE", result)
	default:
		// An unanswered release is a wait. The volume is kept and the same
		// command is observed again.
		return false, s.checkpointPurge(ctx, op, token, "release_resources", "asset_custody", "awaiting_confirmation", "unknown", released.GetOperationId(), "DEPENDENCY_UNAVAILABLE", result)
	}
}

// validateResourceRelease binds Fabric's release operation to the retained
// resource set of this purge.
func validateResourceRelease(op ownerstore.Operation, order purgeOrder, released *api.Operation) error {
	if released.GetOperationId() == "" || released.GetOwner() != api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC {
		return status.Error(codes.DataLoss, "Fabric did not accept the resource release")
	}
	if released.GetResourceId() != order.ResourceSetID && released.GetResourceId() != op.ResourceID {
		return status.Error(codes.DataLoss, "Fabric release names a different resource set")
	}
	if released.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED && released.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED {
		return status.Error(codes.FailedPrecondition, "Fabric refused the resource release")
	}
	return nil
}

// recordPurgeCredential writes the immutable Ledger credential that records
// that the retained volume was released. It is written only after the provider
// confirmed the release, and it is written at most once: a recorded credential
// is read back instead of being written again.
func (s *Service) recordPurgeCredential(ctx context.Context, op ownerstore.Operation, token string, order purgeOrder, result *purgeResult) error {
	if len(result.PurgeCredential) > 0 {
		stored := &api.Receipt{}
		if protojson.Unmarshal(result.PurgeCredential, stored) != nil {
			return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, status.Error(codes.DataLoss, "stored purge credential is invalid"))
		}
		if stored.GetId() == "" || stored.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED {
			return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, status.Error(codes.DataLoss, "stored purge credential is invalid"))
		}
		result.PurgeCredentialID = stored.GetId()
		return s.checkpointPurge(ctx, op, token, "purge_credential", "receipt", "running", "confirmed", stored.GetId(), "", result)
	}
	if s.Ledger == nil {
		// Without the credential owner the release cannot be recorded, so the
		// Workspace is not purged. The volume was already released, so the
		// credential is retried and the release is never repeated.
		return s.checkpointPurge(ctx, op, token, "purge_credential", "receipt", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
	}
	commit, err := purgeEvidence(op)
	if err != nil {
		return err
	}
	released := &api.Operation{}
	if protojson.Unmarshal(result.ReleaseOperation, released) != nil {
		return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, status.Error(codes.DataLoss, "stored Fabric release operation is invalid"))
	}
	summary, err := json.Marshal(purgeCredentialSummary{
		WorkspaceID:        op.ResourceID,
		ResourceSetID:      order.ResourceSetID,
		ReleasedVolumeID:   result.ReleasedVolumeID,
		ReleaseOutcome:     "confirmed",
		ReleaseOperationID: released.GetOperationId(),
		RetentionDeadline:  order.HotRetentionDeadlineAt,
	})
	if err != nil {
		return status.Error(codes.Internal, "Workspace purge credential cannot be encoded")
	}
	request := &api.AppendReceiptRequest{
		Context:                purgeContinuation(op, order.GrantID, "purge_credential"),
		Receipt:                &api.Receipt{Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PROVIDER_ACTION, Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String(op.ID), Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED, EvidenceSummary: string(summary)},
		EvidenceDigest:         order.InputDigest,
		OwnerEvidenceReference: op.ID,
		OwnerCommitEvidence:    commit,
	}
	if err = s.beginStep(ctx, op, token, "purge_credential", 1, "ledger", "receipt", request); err != nil {
		return err
	}
	appended, err := s.Ledger.AppendReceipt(ctx, request)
	if err != nil {
		return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, err)
	}
	if err = validatePurgeCredential(op, order, result.ReleasedVolumeID, appended); err != nil {
		return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, err)
	}
	readback, err := s.Ledger.ReadReceiptByReference(ctx, &api.GetReceiptByReferenceRequest{Context: purgeContinuation(op, order.GrantID, "read_purge_credential"), Owner: "workspace", OwnerEvidenceReference: op.ID})
	if err != nil {
		return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, err)
	}
	if err = validatePurgeCredential(op, order, result.ReleasedVolumeID, readback); err != nil {
		return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, err)
	}
	if !proto.Equal(appended, readback) {
		return s.failedPurgeCall(ctx, op, token, "purge_credential", "receipt", *result, status.Error(codes.DataLoss, "Ledger returned a different purge credential"))
	}
	result.PurgeCredential = wire(readback)
	result.PurgeCredentialID = readback.GetId()
	return s.checkpointPurge(ctx, op, token, "purge_credential", "receipt", "running", "confirmed", readback.GetId(), "", result)
}

// validatePurgeCredential binds the recorded credential to this purge and to
// the released volume it names.
func validatePurgeCredential(op ownerstore.Operation, order purgeOrder, releasedVolumeID string, receipt *api.Receipt) error {
	if receipt.GetId() == "" || receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PROVIDER_ACTION || receipt.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
		receipt.GetOperationId() != op.ID || receipt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED || receipt.GetCreatedAt() == nil || receipt.CreatedAt.CheckValid() != nil {
		return status.Error(codes.DataLoss, "Ledger purge credential does not identify this purge")
	}
	summary := purgeCredentialSummary{}
	if json.Unmarshal([]byte(receipt.GetEvidenceSummary()), &summary) != nil {
		return status.Error(codes.DataLoss, "Ledger purge credential does not name the released volume")
	}
	if summary.WorkspaceID != op.ResourceID || summary.ResourceSetID != order.ResourceSetID || summary.ReleasedVolumeID != releasedVolumeID || summary.ReleaseOutcome != "confirmed" {
		return status.Error(codes.DataLoss, "Ledger purge credential differs from this purge")
	}
	return nil
}

// recordPurgedWorkspace commits the purged state. The Workspace is purged only
// after its purge credential exists, so the platform never claims that data
// left the platform without an immutable record of it.
func (s *Service) recordPurgedWorkspace(ctx context.Context, op ownerstore.Operation, token string, result *purgeResult) error {
	if result.PurgeCredentialID == "" {
		return status.Error(codes.DataLoss, "the Workspace purge reached its commit without its Ledger credential")
	}
	releasedAt, err := time.Parse(time.RFC3339Nano, result.ReleasedAt)
	if err != nil {
		return status.Error(codes.DataLoss, "stored release time is invalid")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "Workspace purge result cannot be encoded")
	}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE workspace.operations SET result=$3,status='succeeded',stage='succeeded',observation_result='confirmed',error_code=NULL,updated_at=now(),completed_at=now()
		WHERE id=$1 AND worker_lease_token=$2 AND worker_lease_until>now() AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token, raw)
	if err = fenced(res, err); err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, `UPDATE workspace.workspaces
		SET status='purged', purged_at=$2, purge_credential_id=$3, version=version+1, updated_at=now()
		WHERE id=$1 AND status='stopped_hot'`, op.ResourceID, releasedAt, result.PurgeCredentialID)
	if err = fenced(res, err); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(err)
	}
	return nil
}

// failedPurgeCall records one failed purge step. A refusal is not a wait: it
// needs a new decision, so the automatic recovery stops and the reason stays
// with the original operation.
func (s *Service) failedPurgeCall(ctx context.Context, op ownerstore.Operation, token, step, stage string, result purgeResult, cause error) error {
	state, observation, code := stopStepFailure(step, cause)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.checkpointPurge(writeCtx, op, token, step, stage, state, observation, "", code, &result); err != nil {
		return err
	}
	return cause
}

// checkpointPurge persists one purge result under the same worker lease as every
// other step.
func (s *Service) checkpointPurge(ctx context.Context, op ownerstore.Operation, token, step, stage, state, observation, ownerRef, code string, result *purgeResult) error {
	if state == "awaiting_confirmation" {
		if result.PendingStep != step {
			result.PendingStep, result.PendingAttempts = step, 0
		}
		result.PendingAttempts++
	} else if observation == "confirmed" && result.PendingStep == step {
		result.PendingStep, result.PendingAttempts = "", 0
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "Workspace purge result cannot be encoded")
	}
	return s.checkpointBytes(ctx, op, token, step, stage, state, observation, observation, ownerRef, code, code, raw, stepRetryDelay)
}

// purgeContinuation builds the call context of one purge effect. It continues
// the stop obligation that created the retention window, so the authority, the
// actor and the tenant scope are the stop's own, and the idempotency key
// belongs to this purge, so one volume never receives two releases.
func purgeContinuation(op ownerstore.Operation, grant, step string) *api.CallContext {
	return &api.CallContext{
		RequestId: op.RequestID + ":" + step, IdempotencyKey: op.ID + ":" + step,
		ActorId: op.ActorID, AcceptedOperationGrantId: proto.String(grant),
		Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: op.TenantID}}},
	}
}
