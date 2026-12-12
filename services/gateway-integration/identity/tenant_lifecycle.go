package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// The Tenant lifecycle is the customer's account lifecycle. A personal customer
// owns exactly one Tenant, so suspending that Tenant is what disables that
// account: the owner's own fences already refuse a suspended Tenant's session,
// its authorization and its Tenant read, so this write is what makes them
// refuse.
//
// The contract for this command is already published: the canonical API
// declares POST /api/v2/admin/tenants/{tenantId}/suspend for the platform
// administrator, with the reason as its only input, an accepted Operation as
// its answer, and tenant.tenants plus tenant.operations as the facts it
// writes.

// suspendTenantReasonLimit is the canonical maximum length of the operator's
// reason. The published contract bounds it, so the owner refuses a longer one
// rather than storing a fact the contract cannot describe.
const suspendTenantReasonLimit = 1024

type tenantLifecycleResult struct {
	TenantID                   string          `json:"tenantId"`
	Reason                     string          `json:"reason,omitempty"`
	OriginalSuspendOperationID string          `json:"originalSuspendOperationId,omitempty"`
	Coordination               json.RawMessage `json:"coordination,omitempty"`
}

func (s *Service) authorizePlatformTenantAction(ctx context.Context, c *api.CallContext, action api.AuthorizationActionEnum, tenantID string) error {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return e
	}
	if c == nil || c.GetScope().GetPlatform() == nil || strings.TrimSpace(c.GetActorId()) == "" || c.GetSessionId() == "" || strings.TrimSpace(c.GetRequestId()) == "" {
		return denied()
	}
	decision, e := s.AuthorizeAction(ctx, &api.AuthorizationRequest{
		Scope:         c.GetScope(),
		ActorId:       c.GetActorId(),
		SessionId:     c.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_TENANT,
		Action:        action,
		Resource:      &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, Id: proto.String(strings.TrimSpace(tenantID))},
		RequestId:     c.GetRequestId(),
	})
	if e != nil {
		return e
	}
	if decision.GetResult() != api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED {
		return status.Error(codes.PermissionDenied, "platform administrator authorization required")
	}
	return nil
}

// SuspendTenant suspends one Tenant. The Tenant stops serving its members the
// moment this commits: its status changes, its live sessions are revoked and
// its permission version advances, so the owner's own fences refuse the
// suspended Tenant afterwards. When Workspace coordination is configured, it
// also suspends eligible Workspaces under a tenant_suspended fence.
func (s *Service) SuspendTenant(ctx context.Context, r *api.SuspendTenantRpcRequest) (*api.Operation, error) {
	if e := s.authorizePlatformTenantAction(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDTENANT, r.GetTenantId()); e != nil {
		return nil, e
	}
	c := r.GetContext()
	tenantID := strings.TrimSpace(r.GetTenantId())
	reason := strings.TrimSpace(r.GetBody().GetReason())
	if tenantID == "" || tenantID != strings.TrimSpace(r.GetTenantId()) {
		return nil, status.Error(codes.InvalidArgument, "a tenant id is required")
	}
	if reason == "" || utf8.RuneCountInString(reason) > suspendTenantReasonLimit {
		return nil, status.Error(codes.InvalidArgument, "a reason is required")
	}
	out := &api.Operation{}
	e := s.command(ctx, c, "platform", "SuspendTenant", &api.SuspendTenantRpcRequest{TenantId: tenantID, Body: r.GetBody()}, out, func(tx *sql.Tx) error {
		var current string
		if e := tx.QueryRowContext(ctx, `SELECT status FROM tenant.tenants WHERE id=$1 FOR UPDATE`, tenantID).Scan(&current); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				if e := s.recordAudit(ctx, tx, auditEvent{actorID: c.GetActorId(), action: "tenant.suspend", resourceType: "tenant", resourceID: tenantID, requestID: c.GetRequestId(), details: map[string]any{"reason": reason, "reasonCode": "not_found"}, outcome: "rejected"}); e != nil {
					return e
				}
				return rejected(status.Error(codes.NotFound, "tenant not found"))
			}
			return persistence(e)
		}
		if current != "active" {
			if e := s.recordAudit(ctx, tx, auditEvent{tenantID: tenantID, actorID: c.GetActorId(), action: "tenant.suspend", resourceType: "tenant", resourceID: tenantID, requestID: c.GetRequestId(), details: map[string]any{"reason": reason, "reasonCode": "tenant_inactive", "currentStatus": current}, outcome: "rejected"}); e != nil {
				return e
			}
			return rejected(owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the tenant is not active"), api.ErrorCodeEnum_ERROR_CODE_ENUM_TENANT_INACTIVE))
		}
		operationID := "op_" + randomID()[:20]
		if _, e := tx.ExecContext(ctx, `UPDATE tenant.tenants SET status='suspended', suspended_at=now(), last_suspend_operation_id=$2, permission_version=permission_version+1, updated_at=now() WHERE id=$1`, tenantID, operationID); e != nil {
			return persistence(e)
		}
		if _, e := tx.ExecContext(ctx, `UPDATE tenant.sessions SET revoked_at=now(), updated_at=now() WHERE tenant_id=$1 AND revoked_at IS NULL`, tenantID); e != nil {
			return persistence(e)
		}
		if _, e := tx.ExecContext(ctx, `UPDATE tenant.oidc_auth_codes SET consumed_at=now() WHERE consumed_at IS NULL AND (session_id IN (SELECT id FROM tenant.sessions WHERE tenant_id=$1) OR actor_id::text IN (SELECT actor_id FROM tenant.tenant_members WHERE tenant_id=$1 AND revoked_at IS NULL))`, tenantID); e != nil {
			return persistence(e)
		}
		if _, e := tx.ExecContext(ctx, `UPDATE tenant.oidc_access_tokens SET revoked_at=now() WHERE revoked_at IS NULL AND actor_id::text IN (SELECT actor_id FROM tenant.tenant_members WHERE tenant_id=$1 AND revoked_at IS NULL)`, tenantID); e != nil {
			return persistence(e)
		}
		if _, e := tx.ExecContext(ctx, `UPDATE tenant.oidc_refresh_tokens SET revoked_at=now() WHERE revoked_at IS NULL AND actor_id::text IN (SELECT actor_id FROM tenant.tenant_members WHERE tenant_id=$1 AND revoked_at IS NULL)`, tenantID); e != nil {
			return persistence(e)
		}
		accepted, _ := json.Marshal(tenantLifecycleResult{TenantID: tenantID, Reason: reason})
		if s.TenantWorkspaces == nil {
			if _, e := tx.ExecContext(ctx, `INSERT INTO tenant.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,observation_result,request_id,accepted_input,result,completed_at) VALUES($1,$2,$3,'suspend_tenant',$4,'succeeded','succeeded','confirmed',$5,$6,$6,now())`, operationID, tenantID, c.GetActorId(), tenantID, c.GetRequestId(), accepted); e != nil {
				return persistence(e)
			}
		} else {
			if _, e := tx.ExecContext(ctx, `INSERT INTO tenant.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,observation_result,request_id,accepted_input,result) VALUES($1,$2,$3,'suspend_tenant',$4,'running','workspace_suspension','unknown',$5,$6,$6)`, operationID, tenantID, c.GetActorId(), tenantID, c.GetRequestId(), accepted); e != nil {
				return persistence(e)
			}
		}
		if e := s.recordAudit(ctx, tx, auditEvent{tenantID: tenantID, actorID: c.GetActorId(), action: "tenant.suspend", resourceType: "tenant", resourceID: tenantID, requestID: c.GetRequestId(), details: map[string]any{"reason": reason}, outcome: "succeeded"}); e != nil {
			return e
		}
		opStatus, opStage := api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED, api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED
		if s.TenantWorkspaces != nil {
			opStatus, opStage = api.OperationStatusEnum_OPERATION_STATUS_ENUM_RUNNING, api.OperationStageEnum_OPERATION_STAGE_ENUM_WORKSPACE_SUSPENSION
		}
		proto.Merge(out, &api.Operation{OperationId: operationID, Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_TENANT, Kind: api.OperationKindEnum_OPERATION_KIND_ENUM_SUSPEND_TENANT, ResourceId: tenantID, Status: opStatus, Stage: opStage, RequestId: c.GetRequestId(), CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now()})
		return nil
	})
	if e != nil {
		return nil, e
	}
	if s.TenantWorkspaces == nil {
		return out, nil
	}
	live, _, readErr := s.readTenantOperation(ctx, out.GetOperationId())
	if readErr != nil {
		return out, nil
	}
	if !tenantOperationTerminal(live.GetStatus()) && live.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_NEEDS_ATTENTION {
		s.coordinateTenantWorkspaces(ctx, c, tenantID, reason, out.GetOperationId(), "", false)
		if updated, _, err := s.readTenantOperation(ctx, out.GetOperationId()); err == nil {
			return updated, nil
		}
	}
	return live, nil
}

// GetTenantLifecycleOperation reads one Tenant lifecycle operation together
// with the live Tenant access status and coordinated Workspace action states.
func (s *Service) GetTenantLifecycleOperation(ctx context.Context, r *api.GetTenantLifecycleOperationRpcRequest) (*api.TenantLifecycleProgress, error) {
	if e := s.authorizePlatformTenantAction(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTLIFECYCLEOPERATION, r.GetTenantId()); e != nil {
		return nil, e
	}
	tenantID := strings.TrimSpace(r.GetTenantId())
	operationID := strings.TrimSpace(r.GetOperationId())
	if tenantID == "" || operationID == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant id and operation id are required")
	}
	var tenantStatus string
	if e := s.DB.QueryRowContext(ctx, `SELECT status FROM tenant.tenants WHERE id=$1`, tenantID).Scan(&tenantStatus); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return nil, status.Error(codes.NotFound, "tenant not found")
		}
		return nil, persistence(e)
	}
	op, rec, e := s.readTenantOperation(ctx, operationID)
	if e != nil {
		return nil, e
	}
	if op.GetResourceId() != tenantID {
		return nil, status.Error(codes.NotFound, "tenant operation not found")
	}
	accessStatus := api.TenantLifecycleProgressAccessStatusEnum_TENANT_LIFECYCLE_PROGRESS_ACCESS_STATUS_ENUM_REVOKED
	if tenantStatus == "active" {
		accessStatus = api.TenantLifecycleProgressAccessStatusEnum_TENANT_LIFECYCLE_PROGRESS_ACCESS_STATUS_ENUM_ENABLED
	}
	out := &api.TenantLifecycleProgress{
		TenantId:     tenantID,
		Operation:    op,
		AccessStatus: accessStatus,
	}
	if len(rec.Coordination) > 0 {
		rb := &api.TenantWorkspaceLifecycleReadback{}
		if protojson.Unmarshal(rec.Coordination, rb) == nil {
			out.WorkspaceActions = rb.GetWorkspaceActions()
			out.Skipped = rb.GetSkipped()
		}
	}
	return out, nil
}

func (s *Service) coordinateTenantWorkspaces(ctx context.Context, c *api.CallContext, tenantID, reason, operationID, origSuspendOpID string, resume bool) {
	inProgressStage := "workspace_suspension"
	stepSuffix := ":suspend_workspaces"
	if resume {
		inProgressStage = "workspace_resumption"
		stepSuffix = ":resume_workspaces"
	}
	call := &api.CallContext{
		ActorId:        c.GetActorId(),
		SessionId:      c.SessionId,
		Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
		RequestId:      c.GetRequestId() + stepSuffix,
		IdempotencyKey: operationID + stepSuffix,
	}
	var rb *api.TenantWorkspaceLifecycleReadback
	var rpcErr error
	if resume {
		rb, rpcErr = s.TenantWorkspaces.ResumeTenantWorkspaces(ctx, &api.ResumeTenantWorkspacesRequest{
			Context:                          call,
			TargetTenantId:                   tenantID,
			ReenableOperationId:              operationID,
			OriginalTenantSuspendOperationId: origSuspendOpID,
		})
	} else {
		rb, rpcErr = s.TenantWorkspaces.SuspendTenantWorkspaces(ctx, &api.TenantWorkspaceLifecycleCommand{
			Context:           call,
			TargetTenantId:    tenantID,
			TenantOperationId: operationID,
			Reason:            reason,
		})
	}
	rec := tenantLifecycleResult{
		TenantID:                   tenantID,
		Reason:                     reason,
		OriginalSuspendOperationID: origSuspendOpID,
	}
	opStatus, opStage, obs, errCode := "awaiting_confirmation", inProgressStage, "unknown", "DEPENDENCY_UNAVAILABLE"
	if rpcErr != nil {
		switch status.Code(rpcErr) {
		case codes.PermissionDenied, codes.Unauthenticated, codes.InvalidArgument:
			opStatus, obs, errCode = "needs_attention", "rejected", "OWNER_CAPABILITY_UNAVAILABLE"
		default:
			opStatus, obs, errCode = "awaiting_confirmation", "unknown", "DEPENDENCY_UNAVAILABLE"
		}
	} else {
		if raw, err := protojson.Marshal(rb); err == nil {
			rec.Coordination = raw
		}
		switch rb.GetOutcome() {
		case api.Observation_OBSERVATION_CONFIRMED:
			opStatus, opStage, obs, errCode = "succeeded", "succeeded", "confirmed", ""
		case api.Observation_OBSERVATION_REJECTED:
			opStatus, obs, errCode = "needs_attention", "rejected", "OWNER_CAPABILITY_UNAVAILABLE"
		default:
			opStatus, obs, errCode = "awaiting_confirmation", "unknown", "DEPENDENCY_UNAVAILABLE"
		}
	}
	resultJSON, _ := json.Marshal(rec)
	_, _ = s.DB.ExecContext(ctx, `UPDATE tenant.operations SET status=$2,stage=$3,observation_result=$4,error_code=NULLIF($5,''),result=$6,updated_at=now(),completed_at=CASE WHEN $2 IN ('succeeded','failed','cancelled') THEN now() ELSE NULL END WHERE id=$1 AND status NOT IN ('succeeded','failed','cancelled')`,
		operationID, opStatus, opStage, obs, errCode, resultJSON)
}

func (s *Service) readTenantOperation(ctx context.Context, operationID string) (*api.Operation, tenantLifecycleResult, error) {
	var id, kind, resourceID, opStatus, stage, reqID string
	var obs, errCode sql.NullString
	var resultBytes []byte
	var created, updated time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT id,kind,resource_id,status,stage,observation_result,error_code,request_id,COALESCE(result,'{}'::jsonb),created_at,updated_at FROM tenant.operations WHERE id=$1 AND kind IN ('suspend_tenant','delete_tenant','reenable_tenant','restore_tenant')`, operationID).
		Scan(&id, &kind, &resourceID, &opStatus, &stage, &obs, &errCode, &reqID, &resultBytes, &created, &updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, tenantLifecycleResult{}, status.Error(codes.NotFound, "tenant operation not found")
		}
		return nil, tenantLifecycleResult{}, persistence(err)
	}
	kindVal := api.OperationKindEnum_value["OPERATION_KIND_ENUM_"+strings.ToUpper(kind)]
	statusVal := api.OperationStatusEnum_value["OPERATION_STATUS_ENUM_"+strings.ToUpper(opStatus)]
	stageKey := strings.ToUpper(stage)
	if stage == "suspend_tenant" || stage == "reenable_tenant" {
		stageKey = "SUCCEEDED"
	}
	stageVal := api.OperationStageEnum_value["OPERATION_STAGE_ENUM_"+stageKey]
	if kindVal == 0 || statusVal == 0 || stageVal == 0 {
		return nil, tenantLifecycleResult{}, status.Error(codes.DataLoss, "stored tenant operation has invalid enum")
	}
	op := &api.Operation{
		OperationId: id,
		Owner:       api.OperationOwnerEnum_OPERATION_OWNER_ENUM_TENANT,
		Kind:        api.OperationKindEnum(kindVal),
		ResourceId:  resourceID,
		Status:      api.OperationStatusEnum(statusVal),
		Stage:       api.OperationStageEnum(stageVal),
		RequestId:   reqID,
		CreatedAt:   timestamppb.New(created.UTC()),
		UpdatedAt:   timestamppb.New(updated.UTC()),
	}
	if obs.Valid {
		if obsVal := api.OperationObservationResultEnum_value["OPERATION_OBSERVATION_RESULT_ENUM_"+strings.ToUpper(obs.String)]; obsVal != 0 {
			op.ObservationResult = api.OperationObservationResultEnum(obsVal).Enum()
		}
	}
	if errCode.Valid {
		if errVal := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+strings.ToUpper(errCode.String)]; errVal != 0 {
			op.ErrorCode = api.ErrorCodeEnum(errVal).Enum()
		}
	}
	if !tenantOperationTerminal(op.GetStatus()) {
		op.PollAfterSeconds = proto.Int32(5)
	}
	var rec tenantLifecycleResult
	_ = json.Unmarshal(resultBytes, &rec)
	return op, rec, nil
}

func tenantOperationTerminal(st api.OperationStatusEnum) bool {
	return st == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		st == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED ||
		st == api.OperationStatusEnum_OPERATION_STATUS_ENUM_CANCELLED
}

// SweepPendingTenantOperations reconciles in-flight suspend_tenant and
// reenable_tenant operations left in running or awaiting_confirmation after a
// transient Workspace RPC error or process restart.
func (s *Service) SweepPendingTenantOperations(ctx context.Context) (int, error) {
	if s == nil || s.DB == nil || s.TenantWorkspaces == nil {
		return 0, nil
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, kind, resource_id, actor_id, request_id, COALESCE(result, accepted_input, '{}'::jsonb)
		FROM tenant.operations
		WHERE kind IN ('suspend_tenant', 'reenable_tenant')
		  AND status IN ('running', 'awaiting_confirmation')
		  AND (worker_lease_until IS NULL OR worker_lease_until < now())
		ORDER BY updated_at ASC, id ASC
		LIMIT 20`)
	if err != nil {
		return 0, err
	}
	type pendingTenantOp struct {
		id, kind, resourceID, actorID, requestID string
		payload                                  []byte
	}
	var pending []pendingTenantOp
	for rows.Next() {
		var item pendingTenantOp
		if scanErr := rows.Scan(&item.id, &item.kind, &item.resourceID, &item.actorID, &item.requestID, &item.payload); scanErr != nil {
			rows.Close()
			return 0, scanErr
		}
		pending = append(pending, item)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	swept := 0
	for _, item := range pending {
		if ctx.Err() != nil {
			return swept, ctx.Err()
		}
		var sessionID string
		err := s.DB.QueryRowContext(ctx, `
			SELECT id FROM tenant.sessions
			WHERE actor_id = $1 AND revoked_at IS NULL AND expires_at > now()
			ORDER BY expires_at DESC, id DESC LIMIT 1`, item.actorID).Scan(&sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			continue
		}
		leaseToken := "lease_" + randomID()[:20]
		var leasedID string
		if leaseErr := s.DB.QueryRowContext(ctx, `
			UPDATE tenant.operations
			SET worker_lease_token = $2, worker_lease_until = now() + interval '30 seconds'
			WHERE id = $1 AND status IN ('running', 'awaiting_confirmation')
			  AND (worker_lease_until IS NULL OR worker_lease_until < now())
			RETURNING id`, item.id, leaseToken).Scan(&leasedID); leaseErr != nil {
			continue
		}
		var rec tenantLifecycleResult
		_ = json.Unmarshal(item.payload, &rec)
		resume := item.kind == "reenable_tenant"
		if resume && strings.TrimSpace(rec.OriginalSuspendOperationID) == "" {
			_, _ = s.DB.ExecContext(context.WithoutCancel(ctx), `
				UPDATE tenant.operations SET worker_lease_token = NULL, worker_lease_until = NULL
				WHERE id = $1 AND worker_lease_token = $2`, item.id, leaseToken)
			continue
		}
		callCtx := &api.CallContext{
			ActorId:   item.actorID,
			SessionId: proto.String(sessionID),
			RequestId: item.requestID + ":sweep",
			Scope:     &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
		}
		s.coordinateTenantWorkspaces(ctx, callCtx, item.resourceID, rec.Reason, item.id, rec.OriginalSuspendOperationID, resume)
		_, _ = s.DB.ExecContext(context.WithoutCancel(ctx), `
			UPDATE tenant.operations SET worker_lease_token = NULL, worker_lease_until = NULL
			WHERE id = $1 AND worker_lease_token = $2`, item.id, leaseToken)
		swept++
	}
	return swept, nil
}
