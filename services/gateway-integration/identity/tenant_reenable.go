package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// The account's other half. A personal customer owns exactly one Tenant, so
// re-enabling that Tenant is what brings the account back: the owner's own
// fences refuse a suspended Tenant's session, its authorization and its Tenant
// read, and they start serving it again once the Tenant is active.
//
// The contract for this command is already published: the canonical API
// declares POST /api/v2/admin/tenants/{tenantId}/reenable for the platform
// administrator, with the reason as its only input, an accepted Operation as
// its answer, and tenant.tenants plus tenant.operations as the facts it
// writes. The authorization action and the operation kind are published too.

// reenableTenantReasonLimit is the canonical maximum length of the operator's
// reason. The published contract bounds it, so the owner refuses a longer one
// rather than storing a fact the contract cannot describe.
const reenableTenantReasonLimit = 1024

// ReenableTenant re-enables one suspended Tenant. The Tenant serves its
// members again the moment this commits: its status changes back, its
// permission version advances, and the owner's own fences serve it afterwards.
//
// The command is idempotent by key: a replay returns the original Operation
// instead of a second write, and the same key with a different command is a
// conflict rather than a silent second re-enable.
//
// The suspended Tenant's revoked sessions stay revoked: they are the history of
// why the account was disabled, and the customer signs in again to get a live
// session.
func (s *Service) ReenableTenant(ctx context.Context, r *api.ReenableTenantRpcRequest) (*api.Operation, error) {
	if e := s.authorizePlatformTenantAction(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REENABLETENANT, r.GetTenantId()); e != nil {
		return nil, e
	}
	c := r.GetContext()
	tenantID := strings.TrimSpace(r.GetTenantId())
	reason := strings.TrimSpace(r.GetBody().GetReason())
	if tenantID == "" || tenantID != strings.TrimSpace(r.GetTenantId()) {
		return nil, status.Error(codes.InvalidArgument, "a tenant id is required")
	}
	if reason == "" || utf8.RuneCountInString(reason) > reenableTenantReasonLimit {
		return nil, status.Error(codes.InvalidArgument, "a reason is required")
	}
	out := &api.Operation{}
	var origSuspendOpID string
	// The idempotency record covers the whole command, not only its reason: the
	// same key must never replay one Tenant's Operation for another Tenant.
	e := s.command(ctx, c, "platform", "ReenableTenant", &api.ReenableTenantRpcRequest{TenantId: tenantID, Body: r.GetBody()}, out, func(tx *sql.Tx) error {
		var current string
		if e := tx.QueryRowContext(ctx, `SELECT status,COALESCE(last_suspend_operation_id,'') FROM tenant.tenants WHERE id=$1 FOR UPDATE`, tenantID).Scan(&current, &origSuspendOpID); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				if e := s.recordAudit(ctx, tx, auditEvent{actorID: c.GetActorId(), action: "tenant.reenable", resourceType: "tenant", resourceID: tenantID, requestID: c.GetRequestId(), details: map[string]any{"reason": reason, "reasonCode": "not_found"}, outcome: "rejected"}); e != nil {
					return e
				}
				return rejected(status.Error(codes.NotFound, "tenant not found"))
			}
			return persistence(e)
		}
		if current != "suspended" {
			if e := s.recordAudit(ctx, tx, auditEvent{tenantID: tenantID, actorID: c.GetActorId(), action: "tenant.reenable", resourceType: "tenant", resourceID: tenantID, requestID: c.GetRequestId(), details: map[string]any{"reason": reason, "reasonCode": "tenant_not_suspended", "currentStatus": current}, outcome: "rejected"}); e != nil {
				return e
			}
			return rejected(owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the tenant is not suspended"), api.ErrorCodeEnum_ERROR_CODE_ENUM_TENANT_NOT_SUSPENDED))
		}
		if _, e := tx.ExecContext(ctx, `UPDATE tenant.tenants SET status='active', suspended_at=NULL, permission_version=permission_version+1, updated_at=now() WHERE id=$1`, tenantID); e != nil {
			return persistence(e)
		}
		operationID := "op_" + randomID()[:20]
		accepted, _ := json.Marshal(tenantLifecycleResult{TenantID: tenantID, Reason: reason, OriginalSuspendOperationID: origSuspendOpID})
		coordinateAsync := s.TenantWorkspaces != nil && origSuspendOpID != ""
		if !coordinateAsync {
			if _, e := tx.ExecContext(ctx, `INSERT INTO tenant.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,observation_result,request_id,accepted_input,result,completed_at) VALUES($1,$2,$3,'reenable_tenant',$4,'succeeded','succeeded','confirmed',$5,$6,$6,now())`, operationID, tenantID, c.GetActorId(), tenantID, c.GetRequestId(), accepted); e != nil {
				return persistence(e)
			}
		} else {
			if _, e := tx.ExecContext(ctx, `INSERT INTO tenant.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,observation_result,request_id,accepted_input,result) VALUES($1,$2,$3,'reenable_tenant',$4,'running','workspace_resumption','unknown',$5,$6,$6)`, operationID, tenantID, c.GetActorId(), tenantID, c.GetRequestId(), accepted); e != nil {
				return persistence(e)
			}
		}
		if e := s.recordAudit(ctx, tx, auditEvent{tenantID: tenantID, actorID: c.GetActorId(), action: "tenant.reenable", resourceType: "tenant", resourceID: tenantID, requestID: c.GetRequestId(), details: map[string]any{"reason": reason}, outcome: "succeeded"}); e != nil {
			return e
		}
		opStatus, opStage := api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED, api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED
		if coordinateAsync {
			opStatus, opStage = api.OperationStatusEnum_OPERATION_STATUS_ENUM_RUNNING, api.OperationStageEnum_OPERATION_STAGE_ENUM_WORKSPACE_RESUMPTION
		}
		proto.Merge(out, &api.Operation{OperationId: operationID, Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_TENANT, Kind: api.OperationKindEnum_OPERATION_KIND_ENUM_REENABLE_TENANT, ResourceId: tenantID, Status: opStatus, Stage: opStage, RequestId: c.GetRequestId(), CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now()})
		return nil
	})
	if e != nil {
		return nil, e
	}
	if s.TenantWorkspaces == nil {
		return out, nil
	}
	live, rec, readErr := s.readTenantOperation(ctx, out.GetOperationId())
	if readErr != nil {
		return out, nil
	}
	if !tenantOperationTerminal(live.GetStatus()) && live.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_NEEDS_ATTENTION && rec.OriginalSuspendOperationID != "" {
		s.coordinateTenantWorkspaces(ctx, c, tenantID, reason, out.GetOperationId(), rec.OriginalSuspendOperationID, true)
		if updated, _, err := s.readTenantOperation(ctx, out.GetOperationId()); err == nil {
			return updated, nil
		}
	}
	return live, nil
}
