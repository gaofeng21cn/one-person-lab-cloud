package delivery

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func (s *Service) DrainDelivery(ctx context.Context, cmd *api.DrainDeliveryCommand) (*api.DeliveryDrainReadback, error) {
	wid, op := cmd.GetWorkspaceId(), cmd.GetOperationId()
	if err := s.authorizeDeliveryLifecycle(ctx, cmd.GetContext(), wid, op, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY); err != nil {
		return nil, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if err = lockWorkspace(ctx, tx, wid); err != nil {
		return nil, dbError(err)
	}
	if err = refuseClosedWorkspace(ctx, tx, wid); err != nil {
		return nil, err
	}
	if err = refusePendingReplacement(ctx, tx, wid, ""); err != nil {
		return nil, err
	}
	if err = lockRouteBinding(ctx, tx, wid); err != nil {
		return nil, err
	}
	if _, err = ensureRouteBinding(ctx, tx, wid); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE serve.access_bindings
		SET delivery_drain_operation_id=$2,updated_at=now() WHERE workspace_id=$1`, wid, op); err != nil {
		return nil, dbError(err)
	}
	// The access fence must survive an unknown or failed provider response.
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}

	tx, err = s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if err = lockWorkspace(ctx, tx, wid); err != nil {
		return nil, dbError(err)
	}
	draining, err := deliveryDrainID(ctx, tx, wid)
	if err != nil {
		return nil, err
	}
	if draining != op {
		return nil, status.Error(codes.Aborted, "delivery drain was superseded")
	}
	runtime, err := deliveryLifecycleRuntime(ctx, tx, wid)
	if err != nil {
		return nil, err
	}
	if runtime != nil {
		if s.Runtime == nil {
			return nil, status.Error(codes.Unavailable, "runtime execution adapter is not configured")
		}
		command := runtime.command
		command.Context = deliveryLifecycleCall(cmd.GetContext(), stableID("drain_", op, command.GetRuntimeInstanceId()))
		target, err := s.confirmedRuntimeTargetAt(ctx, tx, command)
		if err != nil {
			return nil, err
		}
		if err = s.Runtime.Lifecycle(ctx, command, target, "suspended"); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE serve.agent_runtime_instances SET status='stopped',
			updated_at=now() WHERE id=$1 AND status<>'terminated'`, command.GetRuntimeInstanceId()); err != nil {
			return nil, dbError(err)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	return &api.DeliveryDrainReadback{WorkspaceId: wid, Outcome: api.Observation_OBSERVATION_CONFIRMED, RouteFenced: true, RuntimeStopped: true, ObservedAt: timestamppb.Now()}, nil
}

func (s *Service) RestoreDelivery(ctx context.Context, cmd *api.RestoreDeliveryCommand) (*api.DeliveryRestoreReadback, error) {
	wid, op := cmd.GetWorkspaceId(), cmd.GetOperationId()
	if err := s.authorizeDeliveryLifecycle(ctx, cmd.GetContext(), wid, op, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORESERVEDELIVERY); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cmd.GetResourceSetId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "resource set is required")
	}
	if s.Runtime == nil {
		return nil, status.Error(codes.Unavailable, "runtime execution adapter is not configured")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if err = lockWorkspace(ctx, tx, wid); err != nil {
		return nil, dbError(err)
	}
	if err = refuseClosedWorkspace(ctx, tx, wid); err != nil {
		return nil, err
	}
	runtime, err := deliveryLifecycleRuntime(ctx, tx, wid)
	if err != nil {
		return nil, err
	}
	if runtime == nil || runtime.command.GetResourceSetId() != cmd.GetResourceSetId() {
		return nil, status.Error(codes.FailedPrecondition, "the Workspace has no delivery for the confirmed resource set")
	}
	command := runtime.command
	command.Context = deliveryLifecycleCall(cmd.GetContext(), stableID("restore_", op, command.GetRuntimeInstanceId()))
	target, err := s.confirmedRuntimeTargetAt(ctx, tx, command)
	if err != nil {
		return nil, err
	}
	if _, err = s.Runtime.Start(ctx, command, target); err != nil && !isExecutionPending(err) {
		return nil, err
	}
	observed, err := s.Runtime.Observe(ctx, command, target)
	if err != nil {
		return nil, err
	}
	out := &api.DeliveryRestoreReadback{WorkspaceId: wid, Outcome: api.Observation_OBSERVATION_UNKNOWN}
	if observed.State != api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_READY {
		return out, nil
	}
	if strings.TrimSpace(observed.ReadinessEvidenceRef) == "" || strings.TrimSpace(observed.AccessURL) == "" {
		return nil, status.Error(codes.FailedPrecondition, "ready runtime lacks route evidence")
	}
	if _, err = recordDeploymentObservation(ctx, tx, command, observed); err != nil {
		return nil, err
	}
	if err = s.finishFirstDelivery(ctx, tx, command, observed, true, ""); err != nil {
		return nil, err
	}
	updated, err := tx.ExecContext(ctx, `UPDATE serve.access_bindings SET delivery_drain_operation_id=NULL,
		updated_at=now() WHERE workspace_id=$1 AND target_deployment_id=$2 AND target_runtime_instance_id=$3`,
		wid, command.GetDeploymentId(), command.GetRuntimeInstanceId())
	if err != nil {
		return nil, dbError(err)
	}
	if count, err := updated.RowsAffected(); err != nil || count != 1 {
		return nil, status.Error(codes.FailedPrecondition, "the restored delivery is not the current route target")
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	out.Outcome, out.RuntimeReady, out.RouteActive = api.Observation_OBSERVATION_CONFIRMED, true, true
	out.AccessUrl, out.ObservedAt = observed.AccessURL, timestamppb.New(observed.ObservedAt)
	return out, nil
}

func (s *Service) authorizeDeliveryLifecycle(ctx context.Context, call *api.CallContext, wid, op string, action api.AuthorizationActionEnum) error {
	if err := requirePeer(ctx, owneridentity.Workspace); err != nil {
		return err
	}
	if strings.TrimSpace(op) == "" || strings.TrimSpace(wid) == "" {
		return status.Error(codes.InvalidArgument, "Workspace and operation identities are required")
	}
	return s.authorize(ctx, call, action, wid)
}

func deliveryDrainID(ctx context.Context, q rowQueryer, wid string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(delivery_drain_operation_id,'') FROM serve.access_bindings WHERE workspace_id=$1`, wid).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", dbError(err)
	}
	return id, nil
}

func deliveryLifecycleRuntime(ctx context.Context, tx *sql.Tx, wid string) (*persistedRuntime, error) {
	var runtimeID, deploymentID string
	err := tx.QueryRowContext(ctx, `SELECT r.id,d.id FROM serve.agent_deployments d
		JOIN serve.agent_runtime_instances r ON r.id=d.runtime_instance_id
		JOIN serve.agent_runtime_actions a ON a.runtime_instance_id=r.id AND a.action='start'
		WHERE d.workspace_id=$1 AND r.status NOT IN ('terminated','terminating')
		AND d.status IN ('active','deploying','verifying','rolled_back','failed')
		ORDER BY (d.status IN ('active','rolled_back')) DESC,d.execution_epoch DESC LIMIT 1`, wid).Scan(&runtimeID, &deploymentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError(err)
	}
	return persistedRuntimeCommandAt(ctx, tx, runtimeID, deploymentID)
}

func deliveryLifecycleCall(parent *api.CallContext, key string) *api.CallContext {
	call := proto.Clone(parent).(*api.CallContext)
	call.IdempotencyKey = key
	return call
}
