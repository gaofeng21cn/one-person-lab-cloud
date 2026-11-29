package coordination

import (
	"context"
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

// SuspendResources records one durable suspension over a confirmed Fabric
// resource set for its owning Workspace without deleting prepaid allocations.
func (s *Service) SuspendResources(ctx context.Context, r *api.MutateResourcesCommand) (*api.Operation, error) {
	return s.mutateResourceSuspension(ctx, r, true)
}

// ResumeResources clears the durable suspension on one confirmed Fabric resource
// set so the Workspace can continue serving under its paid period.
func (s *Service) ResumeResources(ctx context.Context, r *api.MutateResourcesCommand) (*api.Operation, error) {
	return s.mutateResourceSuspension(ctx, r, false)
}

func (s *Service) mutateResourceSuspension(ctx context.Context, r *api.MutateResourcesCommand, suspend bool) (*api.Operation, error) {
	if err := peer(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(r.GetWorkspaceId()) == "" || strings.TrimSpace(r.GetResourceSetId()) == "" || strings.TrimSpace(r.GetContext().GetIdempotencyKey()) == "" {
		return nil, status.Error(codes.InvalidArgument, "workspace, resource set and idempotency key are required")
	}
	action := api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESUMEACCEPTEDRESOURCES
	opName, opKind, opStage, actionKind := "ResumeResources", "resource_resume", "provider_resume", "resume"
	if suspend {
		action = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDACCEPTEDRESOURCES
		opName, opKind, opStage, actionKind = "SuspendResources", "resource_suspend", "provider_suspend", "suspend"
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	var storedTenant, storedWorkspace, observation string
	var storedVersion time.Time
	if err := s.DB.QueryRowContext(ctx, `SELECT tenant_id,workspace_id,observation_result,updated_at FROM fabric.resource_sets WHERE id=$1`, r.GetResourceSetId()).
		Scan(&storedTenant, &storedWorkspace, &observation, &storedVersion); err != nil {
		return nil, persistenceError(err)
	}
	if storedWorkspace != r.GetWorkspaceId() || tenant == "" || storedTenant != tenant {
		return nil, status.Error(codes.PermissionDenied, "resource set belongs to another workspace or tenant")
	}
	if err := s.authorizeWorkspace(ctx, r.GetContext(), storedWorkspace, storedTenant, action); err != nil {
		return nil, err
	}
	command := proto.Clone(r).(*api.MutateResourcesCommand)
	command.Context = nil
	command.InstanceAuthorizationReference = ""
	body, err := protojson.Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "resource command cannot be encoded")
	}
	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "resource command cannot be encoded")
	}
	input := ownerstore.IdempotencyInput{
		ID:             "idem_" + uuid.NewString(),
		TenantScope:    tenant,
		ActorScope:     r.GetContext().GetActorId(),
		OperationName:  opName,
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
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:idem:"+tenant+":"+input.ActorScope+":"+input.IdempotencyKey); err != nil {
		return nil, persistenceError(err)
	}
	// Waiting behind a concurrent mutation must not keep a revoked or expired grant alive.
	if err = s.authorizeWorkspace(ctx, r.GetContext(), storedWorkspace, storedTenant, action); err != nil {
		return nil, err
	}
	record, found, err := s.Store.LookupIdempotency(ctx, tx, input)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, status.Error(codes.AlreadyExists, "idempotency key has a different resource command")
	}
	if err != nil {
		return nil, persistenceError(err)
	}
	if found {
		if record.ResourceID != r.GetResourceSetId() {
			return nil, status.Error(codes.AlreadyExists, "idempotency key belongs to another resource set")
		}
		if err = tx.Commit(); err != nil {
			return nil, persistenceError(err)
		}
		return s.operation(ctx, record.OperationID)
	}
	if err = refuseDeletedProvision(ctx, tx, r.GetWorkspaceId(), storedTenant); err != nil {
		return nil, err
	}
	var deletedResources bool
	if err = tx.QueryRowContext(ctx, `SELECT tenant_id,workspace_id,observation_result,updated_at FROM fabric.resource_sets WHERE id=$1 FOR UPDATE`, r.GetResourceSetId()).
		Scan(&storedTenant, &storedWorkspace, &observation, &storedVersion); err != nil {
		return nil, persistenceError(err)
	}
	if storedWorkspace != r.GetWorkspaceId() || storedTenant != tenant {
		return nil, status.Error(codes.PermissionDenied, "resource set belongs to another workspace or tenant")
	}
	if expected := strings.TrimSpace(r.GetExpectedResourceVersion()); expected != "" && expected != strconv.FormatInt(storedVersion.UnixNano(), 10) {
		return nil, status.Error(codes.FailedPrecondition, "resource set changed since it was read")
	}
	if observation != "confirmed" {
		return nil, status.Error(codes.FailedPrecondition, "only a confirmed resource set can transition suspension state")
	}
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fabric.resources WHERE resource_set_id=$1 AND deleted_at IS NOT NULL)`, r.GetResourceSetId()).Scan(&deletedResources); err != nil {
		return nil, persistenceError(err)
	}
	if deletedResources {
		return nil, status.Error(codes.FailedPrecondition, "deleted resource set cannot transition suspension state")
	}
	operationID := "op_" + uuid.NewString()
	if _, err = s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
		ID:            operationID,
		TenantID:      tenant,
		ActorID:       r.GetContext().GetActorId(),
		Kind:          opKind,
		ResourceID:    r.GetResourceSetId(),
		Stage:         opStage,
		RequestID:     r.GetContext().GetRequestId(),
		AcceptedInput: body,
	}); err != nil {
		return nil, persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO fabric.resource_actions (id,resource_set_id,command_id,action,provider_idempotency_key,approved_input,observation_result,evidence_ref) VALUES ($1,$2,$3,$4,$5,$6,'confirmed',$7)`,
		"raction_"+uuid.NewString(), r.GetResourceSetId(), operationID, actionKind, actionKind+":"+r.GetResourceSetId()+":"+operationID, body, operationID); err != nil {
		return nil, persistenceError(err)
	}
	if suspend {
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_sets SET suspended_at=COALESCE(suspended_at,now()),suspend_operation_id=CASE WHEN suspend_operation_id='' THEN $2 ELSE suspend_operation_id END,updated_at=now() WHERE id=$1`, r.GetResourceSetId(), operationID); err != nil {
			return nil, persistenceError(err)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.resources SET suspended_at=COALESCE(suspended_at,now()),updated_at=now() WHERE resource_set_id=$1 AND deleted_at IS NULL`, r.GetResourceSetId()); err != nil {
			return nil, persistenceError(err)
		}
	} else {
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.resource_sets SET suspended_at=NULL,suspend_operation_id='',updated_at=now() WHERE id=$1`, r.GetResourceSetId()); err != nil {
			return nil, persistenceError(err)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE fabric.resources SET suspended_at=NULL,updated_at=now() WHERE resource_set_id=$1 AND deleted_at IS NULL`, r.GetResourceSetId()); err != nil {
			return nil, persistenceError(err)
		}
	}
	resultBytes, _ := json.Marshal(map[string]string{
		"action":        actionKind,
		"resourceSetId": r.GetResourceSetId(),
		"workspaceId":   r.GetWorkspaceId(),
	})
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET status='succeeded',stage='succeeded',observation_result='confirmed',error_code=NULL,result=$2,updated_at=now(),completed_at=now() WHERE id=$1`, operationID, resultBytes); err != nil {
		return nil, persistenceError(err)
	}
	input.ResourceID, input.OperationID, input.ResponseBody = r.GetResourceSetId(), operationID, []byte(`{}`)
	if err = s.Store.RecordIdempotency(ctx, tx, input); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}
	return s.operation(ctx, operationID)
}
