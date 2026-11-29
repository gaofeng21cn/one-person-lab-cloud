package launch

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

type tenantWorkspaceRow struct {
	id                    string
	status                string
	suspendReason         string
	suspendedByTenantOpID string
}

// SuspendTenantWorkspaces fences every eligible Workspace of one suspended
// Tenant so neither members nor automated recovery can keep serving it.
func (s *Service) SuspendTenantWorkspaces(ctx context.Context, r *api.TenantWorkspaceLifecycleCommand) (*api.TenantWorkspaceLifecycleReadback, error) {
	targetTenantID := strings.TrimSpace(r.GetTargetTenantId())
	tenantOpID := strings.TrimSpace(r.GetTenantOperationId())
	if targetTenantID == "" || tenantOpID == "" {
		return nil, status.Error(codes.InvalidArgument, "target tenant id and tenant operation id are required")
	}
	if err := s.authorizeTenantCoordination(ctx, r.GetContext(), targetTenantID, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDTENANTWORKSPACES); err != nil {
		return nil, err
	}
	workspaces, err := s.listTenantWorkspaces(ctx, targetTenantID)
	if err != nil {
		return nil, err
	}
	out := &api.TenantWorkspaceLifecycleReadback{
		TargetTenantId: targetTenantID,
		Outcome:        api.Observation_OBSERVATION_CONFIRMED,
	}
	for _, ws := range workspaces {
		if existingOp, found, err := s.findTenantLifecycleOperation(ctx, ws.id, lifecycleSuspend, "tenantOperationId", tenantOpID); err != nil {
			return nil, err
		} else if found {
			if !existingOp.Terminal() {
				_ = s.applyWorkspaceLifecycle(ctx, existingOp.ID)
				if refreshed, readErr := s.Store.ReadOperation(ctx, existingOp.ID); readErr == nil {
					existingOp = refreshed
				}
			}
			out.WorkspaceActions = append(out.WorkspaceActions, tenantWorkspaceActionProto(ws.id, api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_SUSPEND, existingOp))
			continue
		}
		if reason, skip := classifySuspendSkip(ctx, s.Store.DB(), ws); skip {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: reason})
			continue
		}
		opID, opErr := s.openLifecycleOperationWithTenant(ctx, ws.id, lifecycleSuspend, lifecycleReasonTenantSuspended, lifecycleTriggerTenantLifecycle, tenantOpID, "")
		if opErr != nil {
			out.Outcome = api.Observation_OBSERVATION_REJECTED
			continue
		}
		if opID == "" {
			// Concurrent status change; re-check workspace status cleanly.
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS})
			continue
		}
		if execErr := s.applyWorkspaceLifecycle(ctx, opID); execErr != nil {
			out.Outcome = combineLifecycleOutcome(out.Outcome, api.Observation_OBSERVATION_UNKNOWN)
		}
		op, readErr := s.Store.ReadOperation(ctx, opID)
		if readErr != nil {
			return nil, dbError(readErr)
		}
		out.WorkspaceActions = append(out.WorkspaceActions, tenantWorkspaceActionProto(ws.id, api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_SUSPEND, op))
	}
	out.Outcome = summarizeTenantWorkspaceOutcome(out.WorkspaceActions, out.Outcome)
	return out, nil
}

// ResumeTenantWorkspaces selectively resumes only Workspaces previously
// suspended by the named Tenant suspension operation whose paid period and
// confirmed Fabric resources remain valid.
func (s *Service) ResumeTenantWorkspaces(ctx context.Context, r *api.ResumeTenantWorkspacesRequest) (*api.TenantWorkspaceLifecycleReadback, error) {
	targetTenantID := strings.TrimSpace(r.GetTargetTenantId())
	reenableOpID := strings.TrimSpace(r.GetReenableOperationId())
	origSuspendOpID := strings.TrimSpace(r.GetOriginalTenantSuspendOperationId())
	if targetTenantID == "" || reenableOpID == "" || origSuspendOpID == "" {
		return nil, status.Error(codes.InvalidArgument, "target tenant id, reenable operation id and original suspend operation id are required")
	}
	if err := s.authorizeTenantCoordination(ctx, r.GetContext(), targetTenantID, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESUMETENANTWORKSPACES); err != nil {
		return nil, err
	}
	workspaces, err := s.listTenantWorkspaces(ctx, targetTenantID)
	if err != nil {
		return nil, err
	}
	now := s.lifecycleNow()
	out := &api.TenantWorkspaceLifecycleReadback{
		TargetTenantId: targetTenantID,
		Outcome:        api.Observation_OBSERVATION_CONFIRMED,
	}
	for _, ws := range workspaces {
		if existingOp, found, err := s.findTenantLifecycleOperation(ctx, ws.id, lifecycleResume, "reenableOperationId", reenableOpID); err != nil {
			return nil, err
		} else if found {
			if !existingOp.Terminal() && existingOp.Status != "needs_attention" {
				_ = s.applyWorkspaceLifecycle(ctx, existingOp.ID)
				if refreshed, readErr := s.Store.ReadOperation(ctx, existingOp.ID); readErr == nil {
					existingOp = refreshed
				}
			}
			out.WorkspaceActions = append(out.WorkspaceActions, tenantWorkspaceActionProto(ws.id, api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_RESUME, existingOp))
			continue
		}
		if ws.status == "deleted" {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_ALREADY_DELETED})
			continue
		}
		if inProgress, err := hasOpenIncompatibleOperation(ctx, s.Store.DB(), ws.id, `'create_workspace','delete_workspace','suspend_workspace','renew_workspace','resize_workspace'`); err != nil {
			return nil, dbError(err)
		} else if inProgress || ws.status == "provisioning" || ws.status == "deleting" || ws.status == "updating" {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS})
			continue
		}
		if ws.status != "suspended" || ws.suspendReason != lifecycleReasonTenantSuspended || ws.suspendedByTenantOpID != origSuspendOpID {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_NOT_SUSPENDED_BY_TENANT})
			continue
		}
		st, err := s.readWorkspaceStanding(ctx, ws.id)
		if err != nil {
			return nil, err
		}
		if !st.paidTerm(now) {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_PAID_PERIOD_EXPIRED})
			continue
		}
		if st.ResourceSetID != "" && s.Fabric != nil {
			readCall := continuationOrPlatformReadCall(st, r.GetContext(), "observe_resources")
			readback, fabricErr := s.Fabric.ReadResources(ctx, &api.ResourceReadbackRequest{
				Context:       readCall,
				ResourceSetId: st.ResourceSetID,
				WorkspaceId:   ws.id,
			})
			if fabricErr != nil || readback.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED {
				out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_RESOURCES_UNKNOWN})
				continue
			}
			if readback.GetAbsenceConfirmed() {
				out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_RESOURCES_ABSENT})
				continue
			}
		}
		opID, opErr := s.openLifecycleOperationWithTenant(ctx, ws.id, lifecycleResume, lifecycleReasonTenantSuspended, lifecycleTriggerTenantLifecycle, origSuspendOpID, reenableOpID)
		if opErr != nil {
			out.Outcome = api.Observation_OBSERVATION_REJECTED
			continue
		}
		if opID == "" {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS})
			continue
		}
		if execErr := s.applyWorkspaceLifecycle(ctx, opID); execErr != nil {
			out.Outcome = combineLifecycleOutcome(out.Outcome, api.Observation_OBSERVATION_UNKNOWN)
		}
		op, readErr := s.Store.ReadOperation(ctx, opID)
		if readErr != nil {
			return nil, dbError(readErr)
		}
		out.WorkspaceActions = append(out.WorkspaceActions, tenantWorkspaceActionProto(ws.id, api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_RESUME, op))
	}
	out.Outcome = summarizeTenantWorkspaceOutcome(out.WorkspaceActions, out.Outcome)
	return out, nil
}

// DeleteTenantWorkspaces projects and coordinates recorded deletion state for a
// Tenant's Workspaces without bypassing accepted deletion confirmations.
func (s *Service) DeleteTenantWorkspaces(ctx context.Context, r *api.TenantWorkspaceLifecycleCommand) (*api.TenantWorkspaceLifecycleReadback, error) {
	targetTenantID := strings.TrimSpace(r.GetTargetTenantId())
	tenantOpID := strings.TrimSpace(r.GetTenantOperationId())
	if targetTenantID == "" || tenantOpID == "" {
		return nil, status.Error(codes.InvalidArgument, "target tenant id and tenant operation id are required")
	}
	if err := s.authorizeTenantCoordination(ctx, r.GetContext(), targetTenantID, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETETENANTWORKSPACES); err != nil {
		return nil, err
	}
	workspaces, err := s.listTenantWorkspaces(ctx, targetTenantID)
	if err != nil {
		return nil, err
	}
	out := &api.TenantWorkspaceLifecycleReadback{
		TargetTenantId: targetTenantID,
		Outcome:        api.Observation_OBSERVATION_CONFIRMED,
	}
	for _, ws := range workspaces {
		if ws.status == "deleted" {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_ALREADY_DELETED})
			continue
		}
		var deleteOpID string
		err := s.Store.DB().QueryRowContext(ctx, `SELECT id FROM workspace.operations WHERE resource_id=$1 AND kind='delete_workspace' ORDER BY created_at DESC,id DESC LIMIT 1`, ws.id).Scan(&deleteOpID)
		if err == nil {
			if op, readErr := s.Store.ReadOperation(ctx, deleteOpID); readErr == nil {
				if !op.Terminal() && op.Status != "needs_attention" {
					_ = s.resumeDeletion(ctx, op.ID)
					if refreshed, err := s.Store.ReadOperation(ctx, op.ID); err == nil {
						op = refreshed
					}
				}
				out.WorkspaceActions = append(out.WorkspaceActions, tenantWorkspaceActionProto(ws.id, api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_DELETE, op))
				continue
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, dbError(err)
		}
		if inProgress, err := hasOpenIncompatibleOperation(ctx, s.Store.DB(), ws.id, `'create_workspace','renew_workspace','resize_workspace','suspend_workspace','resume_workspace'`); err != nil {
			return nil, dbError(err)
		} else if inProgress || ws.status == "provisioning" || ws.status == "updating" {
			out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS})
			continue
		}
		// Never bypass destructive deletion confirmation invariants silently.
		out.Skipped = append(out.Skipped, &api.TenantWorkspaceSkip{WorkspaceId: ws.id, Reason: api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS})
		out.Outcome = api.Observation_OBSERVATION_REJECTED
	}
	out.Outcome = summarizeTenantWorkspaceOutcome(out.WorkspaceActions, out.Outcome)
	return out, nil
}

func (s *Service) authorizeTenantCoordination(ctx context.Context, c *api.CallContext, targetTenantID string, action api.AuthorizationActionEnum) error {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "verified Tenant service peer required")
	}
	if peer != owneridentity.Tenant.Service() {
		return status.Error(codes.PermissionDenied, "Tenant service peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, c); err != nil {
		return err
	}
	authCall := proto.Clone(c).(*api.CallContext)
	authCall.AuthorizationContextId = ""
	return s.Auth.Authorize(ctx, authCall, action, &api.AuthorizationResource{
		Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT,
		Id:   proto.String(targetTenantID),
	}, ownerservice.ResourceScope{})
}

func (s *Service) listTenantWorkspaces(ctx context.Context, tenantID string) ([]tenantWorkspaceRow, error) {
	rows, err := s.Store.DB().QueryContext(ctx, `SELECT id,status,COALESCE(suspend_reason,''),COALESCE(suspended_by_tenant_operation_id,'')
		FROM workspace.workspaces WHERE tenant_id=$1 ORDER BY created_at ASC,id ASC`, tenantID)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	var list []tenantWorkspaceRow
	for rows.Next() {
		var row tenantWorkspaceRow
		if err = rows.Scan(&row.id, &row.status, &row.suspendReason, &row.suspendedByTenantOpID); err != nil {
			return nil, dbError(err)
		}
		list = append(list, row)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(err)
	}
	return list, nil
}

func (s *Service) findTenantLifecycleOperation(ctx context.Context, workspaceID, kind, jsonField, value string) (ownerstore.Operation, bool, error) {
	var opID string
	query := `SELECT id FROM workspace.operations WHERE resource_id=$1 AND kind=$2 AND accepted_input->>$3=$4 ORDER BY created_at DESC,id DESC LIMIT 1`
	err := s.Store.DB().QueryRowContext(ctx, query, workspaceID, kind, jsonField, value).Scan(&opID)
	if errors.Is(err, sql.ErrNoRows) {
		return ownerstore.Operation{}, false, nil
	}
	if err != nil {
		return ownerstore.Operation{}, false, dbError(err)
	}
	op, err := s.Store.ReadOperation(ctx, opID)
	if err != nil {
		return ownerstore.Operation{}, false, dbError(err)
	}
	return op, true, nil
}

func classifySuspendSkip(ctx context.Context, db *sql.DB, ws tenantWorkspaceRow) (api.TenantWorkspaceSkipReasonEnum, bool) {
	switch ws.status {
	case "deleted":
		return api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_ALREADY_DELETED, true
	case "failed":
		return api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_RESOURCES_ABSENT, true
	case "provisioning", "updating", "deleting", "needs_attention":
		return api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS, true
	case "suspended":
		return api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_NOT_SUSPENDED_BY_TENANT, true
	case "active":
		inProgress, err := hasOpenIncompatibleOperation(ctx, db, ws.id, `'create_workspace','delete_workspace','renew_workspace','resize_workspace','resume_workspace'`)
		if err == nil && inProgress {
			return api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS, true
		}
		return api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_UNSPECIFIED, false
	default:
		return api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_OPERATION_IN_PROGRESS, true
	}
}

func hasOpenIncompatibleOperation(ctx context.Context, db *sql.DB, workspaceID, kindsSQL string) (bool, error) {
	var exists bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workspace.operations WHERE resource_id=$1 AND kind IN (`+kindsSQL+`) AND status IN ('accepted','running','awaiting_confirmation'))`, workspaceID).Scan(&exists)
	return exists, err
}

func continuationOrPlatformReadCall(st workspaceStanding, parent *api.CallContext, step string) *api.CallContext {
	if st.Launch.ID != "" && st.LaunchGrantID != "" {
		return lifecycleContinuation(st.Launch, st.Launch, st.LaunchGrantID, step)
	}
	return &api.CallContext{
		RequestId:      parent.GetRequestId() + ":" + step,
		IdempotencyKey: parent.GetIdempotencyKey() + ":" + step,
		ActorId:        parent.GetActorId(),
		SessionId:      parent.SessionId,
		Scope:          parent.GetScope(),
	}
}

func tenantWorkspaceActionProto(workspaceID string, action api.TenantWorkspaceActionActionEnum, op ownerstore.Operation) *api.TenantWorkspaceAction {
	mapped := api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_ACCEPTED
	switch op.Status {
	case "accepted":
		mapped = api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_ACCEPTED
	case "running":
		mapped = api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_RUNNING
	case "awaiting_confirmation":
		mapped = api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_AWAITING_CONFIRMATION
	case "succeeded":
		mapped = api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_SUCCEEDED
	case "failed":
		mapped = api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_FAILED
	case "needs_attention":
		mapped = api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_NEEDS_ATTENTION
	case "cancelled":
		mapped = api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_CANCELLED
	}
	return &api.TenantWorkspaceAction{
		WorkspaceId:    workspaceID,
		Action:         action,
		OperationId:    op.ID,
		OperationOwner: api.TenantWorkspaceActionOperationOwnerEnum_TENANT_WORKSPACE_ACTION_OPERATION_OWNER_ENUM_WORKSPACE,
		Status:         mapped,
	}
}

func combineLifecycleOutcome(a, b api.Observation) api.Observation {
	if a == api.Observation_OBSERVATION_REJECTED || b == api.Observation_OBSERVATION_REJECTED {
		return api.Observation_OBSERVATION_REJECTED
	}
	if a == api.Observation_OBSERVATION_UNKNOWN || b == api.Observation_OBSERVATION_UNKNOWN {
		return api.Observation_OBSERVATION_UNKNOWN
	}
	return api.Observation_OBSERVATION_CONFIRMED
}

func summarizeTenantWorkspaceOutcome(actions []*api.TenantWorkspaceAction, base api.Observation) api.Observation {
	out := base
	for _, a := range actions {
		switch a.GetStatus() {
		case api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_FAILED,
			api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_NEEDS_ATTENTION,
			api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_CANCELLED:
			out = combineLifecycleOutcome(out, api.Observation_OBSERVATION_REJECTED)
		case api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_ACCEPTED,
			api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_RUNNING,
			api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_AWAITING_CONFIRMATION:
			out = combineLifecycleOutcome(out, api.Observation_OBSERVATION_UNKNOWN)
		}
	}
	return out
}
