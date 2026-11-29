package delivery

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

// RestoreAfterResourceChange re-binds and observes the Workspace's existing
// runtime deployment onto the post-resize Fabric resources without changing the
// application descriptor, artifact digest, data attachment or managed-key secret
// binding identity.
func (s *Service) RestoreAfterResourceChange(ctx context.Context, r *api.RestorePlanChangeRuntimeCommand) (*api.PlanChangeRuntimeReadback, error) {
	if err := requirePeer(ctx, owneridentity.Workspace); err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if s.Runtime == nil || s.Resources == nil {
		return nil, status.Error(codes.Unavailable, "runtime adapter and Fabric readback are required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if r == nil ||
		strings.TrimSpace(r.GetWorkspaceId()) == "" ||
		strings.TrimSpace(r.GetPlanChangeId()) == "" ||
		strings.TrimSpace(r.GetDeploymentId()) == "" ||
		strings.TrimSpace(r.GetRuntimeInstanceId()) == "" ||
		strings.TrimSpace(r.GetConfirmedResourceActionId()) == "" ||
		strings.TrimSpace(r.GetUnchangedApplicationDescriptorDigest()) == "" ||
		r.GetExecutionEpoch() <= 0 ||
		r.GetTarget() == nil ||
		r.GetTarget().GetVcpus() <= 0 ||
		r.GetTarget().GetMemoryMib() <= 0 ||
		r.GetTarget().GetCapacityGib() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "workspace, plan change, deployment, runtime instance, confirmed resource action, unchanged descriptor digest, positive execution epoch and positive target limits are required")
	}

	actionCmdID := stableID("restore_pc_", r.GetPlanChangeId(), r.GetDeploymentId(), strconv.FormatInt(r.GetExecutionEpoch(), 10))
	origCmd, credVersion, alreadyConfirmed, savedReceiptID, err := s.preparePlanChangeRestore(ctx, r, actionCmdID)
	if err != nil {
		return nil, err
	}

	resources, err := s.Resources.ReadResources(ctx, &api.ResourceReadbackRequest{
		Context:          nextOwnerCall(r.GetContext()),
		ResourceSetId:    origCmd.GetResourceSetId(),
		WorkspaceId:      r.GetWorkspaceId(),
		ResourceActionId: r.GetConfirmedResourceActionId(),
	})
	if err != nil {
		return nil, dbError(err)
	}
	binding, err := confirmedBinding(origCmd, resources)
	if err != nil {
		return nil, err
	}
	if alreadyConfirmed {
		rt, err := s.runtimeReadback(ctx, r.GetRuntimeInstanceId(), r.GetDeploymentId())
		if err != nil {
			return nil, err
		}
		return &api.PlanChangeRuntimeReadback{
			WorkspaceId:           r.GetWorkspaceId(),
			PlanChangeId:          r.GetPlanChangeId(),
			Runtime:               rt,
			Resources:             resources,
			TargetLimitsConfirmed: true,
			ReceiptId:             savedReceiptID,
			Outcome:               api.Observation_OBSERVATION_CONFIRMED,
		}, nil
	}

	restoreCmd := proto.Clone(origCmd).(*api.RuntimeDeployCommand)
	restoreCmd.Context = r.GetContext()
	restoreCmd.ExecutionEpoch = r.GetExecutionEpoch()
	target := ExecutionTarget{
		Binding:           binding,
		Placement:         resources.GetApplicationPlacement(),
		CredentialVersion: credVersion,
	}

	return s.executePlanChangeRestore(ctx, r, actionCmdID, restoreCmd, resources, target)
}

func (s *Service) preparePlanChangeRestore(ctx context.Context, r *api.RestorePlanChangeRuntimeCommand, actionCmdID string) (*api.RuntimeDeployCommand, string, bool, string, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", false, "", dbError(err)
	}
	defer tx.Rollback()
	if err = lockWorkspace(ctx, tx, r.GetWorkspaceId()); err != nil {
		return nil, "", false, "", dbError(err)
	}
	if err = refuseClosedWorkspace(ctx, tx, r.GetWorkspaceId()); err != nil {
		return nil, "", false, "", err
	}
	if err = refuseRetiredRuntime(ctx, tx, r.GetRuntimeInstanceId()); err != nil {
		return nil, "", false, "", err
	}

	var storedDigest string
	var depEpoch, rtEpoch, maxEpoch int64
	if err = tx.QueryRowContext(ctx, `SELECT execution_epoch FROM serve.agent_deployments WHERE id=$1 AND workspace_id=$2 FOR UPDATE`, r.GetDeploymentId(), r.GetWorkspaceId()).Scan(&depEpoch); err != nil {
		return nil, "", false, "", dbError(err)
	}
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(execution_epoch), 0) FROM serve.agent_deployments WHERE workspace_id=$1`, r.GetWorkspaceId()).Scan(&maxEpoch); err != nil {
		return nil, "", false, "", dbError(err)
	}
	if err = tx.QueryRowContext(ctx, `SELECT deployment_descriptor_digest, execution_epoch FROM serve.agent_runtime_instances WHERE id=$1 AND deployment_id=$2 AND workspace_id=$3 FOR UPDATE`, r.GetRuntimeInstanceId(), r.GetDeploymentId(), r.GetWorkspaceId()).Scan(&storedDigest, &rtEpoch); err != nil {
		return nil, "", false, "", dbError(err)
	}
	if storedDigest != r.GetUnchangedApplicationDescriptorDigest() {
		return nil, "", false, "", status.Error(codes.FailedPrecondition, "application descriptor digest must remain unchanged across resource resize")
	}
	if r.GetExecutionEpoch() < depEpoch || r.GetExecutionEpoch() < rtEpoch || r.GetExecutionEpoch() < maxEpoch {
		return nil, "", false, "", status.Errorf(codes.Aborted, "%s: execution epoch %d is superseded", ReasonStaleEpoch, r.GetExecutionEpoch())
	}

	var startSnapshot []byte
	if err = tx.QueryRowContext(ctx, `SELECT input_snapshot FROM serve.agent_runtime_actions WHERE command_id=$1`, stableID("start_", r.GetDeploymentId())).Scan(&startSnapshot); err != nil {
		return nil, "", false, "", dbError(err)
	}
	origCmd, credVersion, err := decodeRuntimeStartSnapshot(startSnapshot)
	if err != nil || origCmd.GetWorkspaceId() != r.GetWorkspaceId() || origCmd.GetDeploymentId() != r.GetDeploymentId() || origCmd.GetRuntimeInstanceId() != r.GetRuntimeInstanceId() {
		return nil, "", false, "", status.Error(codes.DataLoss, "persisted original runtime start command is invalid")
	}

	var existingResult, existingFabricAction string
	var existingEvidence sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT observation_result, COALESCE(fabric_action_id,''), evidence_ref FROM serve.agent_runtime_actions WHERE command_id=$1`, actionCmdID).Scan(&existingResult, &existingFabricAction, &existingEvidence)
	switch {
	case err == nil:
		if existingFabricAction != r.GetConfirmedResourceActionId() {
			return nil, "", false, "", status.Error(codes.AlreadyExists, "restore command conflicts with previously recorded resource action")
		}
		if existingResult == "confirmed" {
			return origCmd, credVersion, true, existingEvidence.String, nil
		}
	case errors.Is(err, sql.ErrNoRows):
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO serve.agent_runtime_actions
			(id, runtime_instance_id, command_id, action, expected_deployment_id, fabric_action_id, input_snapshot, observation_result)
			VALUES($1,$2,$1,'reload',$3,$4,$5,'unknown')`,
			actionCmdID, r.GetRuntimeInstanceId(), r.GetDeploymentId(), r.GetConfirmedResourceActionId(), wire(origCmd)); err != nil {
			return nil, "", false, "", dbError(err)
		}
	default:
		return nil, "", false, "", dbError(err)
	}

	if r.GetExecutionEpoch() > depEpoch {
		if _, err = tx.ExecContext(ctx, `UPDATE serve.agent_deployments SET execution_epoch=$2, updated_at=now() WHERE id=$1`, r.GetDeploymentId(), r.GetExecutionEpoch()); err != nil {
			return nil, "", false, "", dbError(err)
		}
	}
	if r.GetExecutionEpoch() > rtEpoch {
		if _, err = tx.ExecContext(ctx, `UPDATE serve.agent_runtime_instances SET execution_epoch=$2, updated_at=now() WHERE id=$1`, r.GetRuntimeInstanceId(), r.GetExecutionEpoch()); err != nil {
			return nil, "", false, "", dbError(err)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, "", false, "", dbError(err)
	}
	return origCmd, credVersion, false, "", nil
}

func (s *Service) executePlanChangeRestore(ctx context.Context, r *api.RestorePlanChangeRuntimeCommand, actionCmdID string, restoreCmd *api.RuntimeDeployCommand, resources *api.ResourceReadback, target ExecutionTarget) (*api.PlanChangeRuntimeReadback, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if err = lockWorkspace(ctx, tx, r.GetWorkspaceId()); err != nil {
		return nil, dbError(err)
	}
	if err = refuseClosedWorkspace(ctx, tx, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if err = refuseRetiredRuntime(ctx, tx, r.GetRuntimeInstanceId()); err != nil {
		return nil, err
	}
	if err = validateReserved(ctx, tx, restoreCmd); err != nil {
		return nil, status.Errorf(codes.Aborted, "%s: %v", ReasonStaleEpoch, err)
	}
	if _, err = s.Runtime.Start(ctx, restoreCmd, target); err != nil && !isExecutionPending(err) {
		_ = tx.Rollback()
		s.recordRestoreActionError(ctx, actionCmdID, err)
		return nil, err
	}
	obs, err := s.Runtime.Observe(ctx, restoreCmd, target)
	if err != nil {
		_ = tx.Rollback()
		s.recordRestoreActionError(ctx, actionCmdID, err)
		return nil, err
	}
	if _, err = recordDeploymentObservation(ctx, tx, restoreCmd, obs); err != nil {
		return nil, err
	}

	var actionResult, receiptID string
	var outcome api.Observation
	var targetLimitsConfirmed bool
	switch obs.State {
	case api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_READY:
		actionResult = "confirmed"
		outcome = api.Observation_OBSERVATION_CONFIRMED
		targetLimitsConfirmed = true
		receiptID = strings.TrimSpace(obs.ReadinessEvidenceRef)
		if receiptID == "" {
			receiptID = stableID("serve_pc_restore_", r.GetPlanChangeId(), r.GetRuntimeInstanceId(), strconv.FormatInt(r.GetExecutionEpoch(), 10))
		}
	case api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_FAILED,
		api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_STOPPED,
		api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_TERMINATING,
		api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_TERMINATED:
		actionResult = "rejected"
		outcome = api.Observation_OBSERVATION_REJECTED
	default:
		actionResult = "unknown"
		outcome = api.Observation_OBSERVATION_UNKNOWN
	}

	if _, err = tx.ExecContext(ctx, `
		UPDATE serve.agent_runtime_actions
		SET observation_result=$2, evidence_ref=NULLIF($3,''), error_code=CASE WHEN $2='confirmed' THEN NULL ELSE error_code END, updated_at=now()
		WHERE command_id=$1`, actionCmdID, actionResult, receiptID); err != nil {
		return nil, dbError(err)
	}
	if obs.State == api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_READY {
		if _, err = tx.ExecContext(ctx, `
			UPDATE serve.agent_deployments
			SET verification_evidence_ref=COALESCE(NULLIF($2,''), verification_evidence_ref), updated_at=now()
			WHERE id=$1`, r.GetDeploymentId(), receiptID); err != nil {
			return nil, dbError(err)
		}
		if err = commitDeliveryRoute(ctx, tx, restoreCmd, receiptID); err != nil {
			return nil, err
		}
	}
	if err = appendReadinessEvent(ctx, tx, s.Store, restoreCmd, obs); err != nil {
		return nil, dbError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}

	rtReadback, err := s.runtimeReadback(ctx, r.GetRuntimeInstanceId(), r.GetDeploymentId())
	if err != nil {
		return nil, err
	}
	return &api.PlanChangeRuntimeReadback{
		WorkspaceId:           r.GetWorkspaceId(),
		PlanChangeId:          r.GetPlanChangeId(),
		Runtime:               rtReadback,
		Resources:             resources,
		TargetLimitsConfirmed: targetLimitsConfirmed,
		ReceiptId:             receiptID,
		Outcome:               outcome,
	}, nil
}

func (s *Service) recordRestoreActionError(ctx context.Context, actionCmdID string, err error) {
	code := stableDeliveryErrorCode(err)
	if code == "" || s.DB == nil {
		return
	}
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = s.DB.ExecContext(bounded, `UPDATE serve.agent_runtime_actions SET observation_result='rejected', error_code=$2, updated_at=now() WHERE command_id=$1 AND observation_result<>'confirmed'`, actionCmdID, code)
}
