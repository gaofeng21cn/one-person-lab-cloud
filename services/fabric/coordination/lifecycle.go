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

// The converged hot-retention lifecycle has exactly three provider actions.
// Each one is a provider mutation with a provider readback, and each one
// persists an atomic epoch / one-send fence before it dispatches.
const (
	lifecycleActionStop    = "stop"
	lifecycleActionStart   = "start"
	lifecycleActionRelease = "release"
)

// The operation kinds of the three lifecycle actions. The contract declares
// no resource-level kind for them, so the owner reports the Workspace-level
// verb it serves: a stop, a revive of a hot-retained Workspace, and the
// destruction of the Workspace's last retained resource.
const (
	lifecycleKindStop    = "stop_workspace"
	lifecycleKindStart   = "revive_workspace"
	lifecycleKindRelease = "delete_workspace"
)

// StopResources stops the compute of one accepted resource set and retains its
// pay-as-you-go volume.
//
// A stop is neither a refund nor a deletion. The volume stays, the Workspace
// keeps its data for the owner's retention window, and the provider's own
// readback is the only fact that may later let the owner refund or release
// the disk. The retention window the command carries belongs to the owner:
// the adapter records it as it is given and may neither shorten nor extend it.
func (s *Service) StopResources(ctx context.Context, r *api.StopResourcesCommand) (*api.Operation, error) {
	if err := peer(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if err := validateStopResourcesCommand(r); err != nil {
		return nil, err
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err := s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES); err != nil {
		return nil, err
	}
	command := proto.Clone(r).(*api.StopResourcesCommand)
	command.Context = nil
	// The Instance authorization reference is later evidence about this
	// intent, not its identity: exactly like the purchase and the renewal, it
	// never changes which resource set is stopped and cannot by itself prove
	// that a provider mutation was authorized.
	command.InstanceAuthorizationReference = ""
	body, err := protojson.Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "stop command cannot be encoded")
	}
	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "stop command cannot be encoded")
	}
	operationID, err := s.beginLifecycle(ctx, r.GetContext(), lifecycleCommand{
		Action: lifecycleActionStop, OperationName: "StopResources", OperationKind: lifecycleKindStop, Stage: "provider_suspend",
		WorkspaceID: r.GetWorkspaceId(), ResourceSetID: r.GetResourceSetId(), IdempotencyKey: r.GetContext().GetIdempotencyKey(),
		ExpectedResourceVersion: r.GetExpectedResourceVersion(),
		Authorization:           api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES,
		Guard: func(ctx context.Context, tx *sql.Tx, set lifecycleResourceSet) error {
			if set.HotRetainedAt.Valid {
				return status.Error(codes.FailedPrecondition, "the resource set is already hot-retained")
			}
			return nil
		},
	}, body, normalized)
	if err != nil {
		return nil, err
	}
	return s.resumeStop(ctx, r, operationID)
}

// StartResources restarts one hot-retained resource set on the very same
// retained volume.
//
// A start is a new charge, so it follows the purchase and the renewal fences:
// the confirmed charge for this exact obligation is re-read from the Ledger
// owner before any provider mutation is dispatched. A reference string alone
// proves nothing, and an unconfirmed charge never starts a compute.
func (s *Service) StartResources(ctx context.Context, r *api.StartResourcesCommand) (*api.Operation, error) {
	if err := peer(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if err := validateStartResourcesCommand(r); err != nil {
		return nil, err
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err := s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTACCEPTEDRESOURCES); err != nil {
		return nil, err
	}
	command := proto.Clone(r).(*api.StartResourcesCommand)
	command.Context = nil
	command.InstanceAuthorizationReference = ""
	command.ConfirmedChargeReceiptId = ""
	body, err := protojson.Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "start command cannot be encoded")
	}
	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "start command cannot be encoded")
	}
	operationID, err := s.beginLifecycle(ctx, r.GetContext(), lifecycleCommand{
		Action: lifecycleActionStart, OperationName: "StartResources", OperationKind: lifecycleKindStart, Stage: "provider_resume",
		WorkspaceID: r.GetWorkspaceId(), ResourceSetID: r.GetResourceSetId(), IdempotencyKey: r.GetContext().GetIdempotencyKey(),
		ExpectedResourceVersion: r.GetExpectedResourceVersion(),
		Authorization:           api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTACCEPTEDRESOURCES,
		Guard: func(ctx context.Context, tx *sql.Tx, set lifecycleResourceSet) error {
			if !set.HotRetainedAt.Valid {
				return status.Error(codes.FailedPrecondition, "the resource set is not hot-retained")
			}
			return nil
		},
	}, body, normalized)
	if err != nil {
		return nil, err
	}
	return s.resumeStart(ctx, r, operationID)
}

// ReleaseResources releases the retained volume of one hot-retained resource
// set.
//
// This is the only operation in the product that destroys customer data, so
// it runs only against a resource set whose compute absence the provider
// already confirmed, it names the purge obligation that authorizes it, and it
// persists the same atomic epoch / one-send fence the other mutations use. An
// unknown or failed outcome leaves the volume in place and stays in the
// readback path: absence is never reported optimistically.
func (s *Service) ReleaseResources(ctx context.Context, r *api.ReleaseResourcesCommand) (*api.Operation, error) {
	if err := peer(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if err := validateReleaseResourcesCommand(r); err != nil {
		return nil, err
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err := s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES); err != nil {
		return nil, err
	}
	command := proto.Clone(r).(*api.ReleaseResourcesCommand)
	command.Context = nil
	command.InstanceAuthorizationReference = ""
	body, err := protojson.Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "release command cannot be encoded")
	}
	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(command)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "release command cannot be encoded")
	}
	operationID, err := s.beginLifecycle(ctx, r.GetContext(), lifecycleCommand{
		Action: lifecycleActionRelease, OperationName: "ReleaseResources", OperationKind: lifecycleKindRelease, Stage: "storage_deletion",
		WorkspaceID: r.GetWorkspaceId(), ResourceSetID: r.GetResourceSetId(), IdempotencyKey: r.GetContext().GetIdempotencyKey(),
		ExpectedResourceVersion: r.GetExpectedResourceVersion(),
		Authorization:           api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES,
		Guard: func(ctx context.Context, tx *sql.Tx, set lifecycleResourceSet) error {
			if !set.HotRetainedAt.Valid {
				return status.Error(codes.FailedPrecondition, "only a hot-retained resource set can release its volume")
			}
			// The compute absence must be the provider's own confirmed
			// readback. A resource set that was never stopped has no such
			// fact, and its data may not be destroyed.
			var confirmedAbsence bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fabric.resource_actions WHERE resource_set_id=$1 AND action=$2 AND observation_result='confirmed')`, set.ID, lifecycleActionStop).Scan(&confirmedAbsence); err != nil {
				return persistenceError(err)
			}
			if !confirmedAbsence {
				return status.Error(codes.FailedPrecondition, "the resource set has no confirmed compute absence")
			}
			return nil
		},
	}, body, normalized)
	if err != nil {
		return nil, err
	}
	return s.resumeRelease(ctx, r, operationID)
}

// lifecycleCommand is the provider-neutral shape of the three converged
// lifecycle commands. The typed commands differ only in their retention and
// funding facts, so the owner runs one command path for all of them.
type lifecycleCommand struct {
	Action         string
	OperationName  string
	OperationKind  string
	Stage          string
	WorkspaceID    string
	ResourceSetID  string
	IdempotencyKey string
	// ExpectedResourceVersion is the caller's compare-and-swap on the
	// resource set.
	ExpectedResourceVersion string
	Authorization           api.AuthorizationActionEnum
	// Guard refuses the command before it creates anything.
	Guard func(context.Context, *sql.Tx, lifecycleResourceSet) error
}

// lifecycleResourceSet is the persisted state one lifecycle command acts on.
type lifecycleResourceSet struct {
	ID                     string
	TenantID               string
	WorkspaceID            string
	Provider               string
	Observation            string
	UpdatedAt              time.Time
	HotRetainedAt          sql.NullTime
	HotRetentionDeadlineAt sql.NullTime
	BillingMode            string
}

// beginLifecycle commits one lifecycle intent and its original operation.
//
// It binds the resource set to the Workspace and the tenant before anything
// else, so a set belonging to another Workspace is refused instead of being
// resolved to another resource. One unfinished action per resource set and
// provider action exists: a repeated command resumes that operation instead
// of dispatching a second provider mutation.
func (s *Service) beginLifecycle(ctx context.Context, call *api.CallContext, command lifecycleCommand, body, normalized []byte) (string, error) {
	tenant := call.GetScope().GetTenant().GetTenantId()
	input := ownerstore.IdempotencyInput{
		ID: "idem_" + uuid.NewString(), TenantScope: tenant, ActorScope: call.GetActorId(),
		OperationName: command.OperationName, IdempotencyKey: command.IdempotencyKey,
		RequestSHA256: ownerstore.HashRequestBody(normalized), ResponseStatus: 202,
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", persistenceError(err)
	}
	defer tx.Rollback()
	// Every writer locks the original workspace before reading its resource
	// set: a concurrent command cannot dispatch a second provider mutation.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:workspace:"+command.WorkspaceID); err != nil {
		return "", persistenceError(err)
	}
	if err = refuseDeletedProvision(ctx, tx, command.WorkspaceID, tenant); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:idem:"+tenant+":"+input.ActorScope+":"+input.IdempotencyKey); err != nil {
		return "", persistenceError(err)
	}
	// Waiting behind a competing command must not preserve an authorization
	// that was revoked or expired while queued. Re-check at the write boundary.
	if err = s.authorizeWorkspace(ctx, call, command.WorkspaceID, tenant, command.Authorization); err != nil {
		return "", err
	}
	record, found, err := s.Store.LookupIdempotency(ctx, tx, input)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return "", status.Error(codes.AlreadyExists, "idempotency key has a different resource command")
	}
	if err != nil {
		return "", persistenceError(err)
	}
	if found {
		if record.ResourceID != command.ResourceSetID {
			return "", status.Error(codes.AlreadyExists, "idempotency key belongs to another resource set")
		}
		if err = tx.Commit(); err != nil {
			return "", persistenceError(err)
		}
		return record.OperationID, nil
	}
	set, err := readLifecycleResourceSet(ctx, tx, command.ResourceSetID, command.WorkspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", status.Error(codes.NotFound, "resource set was not found")
	}
	if err != nil {
		return "", err
	}
	if set.TenantID != tenant {
		return "", status.Error(codes.PermissionDenied, "resource set belongs to another tenant")
	}
	if set.Observation != "confirmed" {
		return "", status.Error(codes.FailedPrecondition, "only a confirmed resource set can enter the hot-retention lifecycle")
	}
	if s.Dispatcher == nil || set.Provider != s.Dispatcher.Provider() {
		return "", status.Error(codes.FailedPrecondition, "this deployment's provider adapter does not own the resource set")
	}
	if expected := strings.TrimSpace(command.ExpectedResourceVersion); expected != "" && expected != lifecycleResourceVersion(set) {
		return "", status.Error(codes.FailedPrecondition, "resource set changed since it was read")
	}
	if command.Guard != nil {
		if err = command.Guard(ctx, tx, set); err != nil {
			return "", err
		}
	}
	operationID, err := s.lifecycleOperation(ctx, tx, command, call, set, body)
	if err != nil {
		return "", err
	}
	input.ResourceID, input.OperationID, input.ResponseBody = command.ResourceSetID, operationID, []byte(`{}`)
	if err = s.Store.RecordIdempotency(ctx, tx, input); err != nil {
		return "", persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return "", persistenceError(err)
	}
	return operationID, nil
}

// lifecycleOperation returns the one operation that owns this resource set's
// action. An unfinished action is resumed; a finished one is a new round of
// the lifecycle and gets its own operation.
func (s *Service) lifecycleOperation(ctx context.Context, tx *sql.Tx, command lifecycleCommand, call *api.CallContext, set lifecycleResourceSet, body []byte) (string, error) {
	var existing string
	err := tx.QueryRowContext(ctx, `SELECT command_id FROM fabric.resource_actions WHERE resource_set_id=$1 AND action=$2 AND observation_result='unknown' ORDER BY created_at DESC, id DESC LIMIT 1`, set.ID, command.Action).Scan(&existing)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", persistenceError(err)
	}
	operationID := "op_" + uuid.NewString()
	if _, err = s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
		ID: operationID, TenantID: set.TenantID, ActorID: call.GetActorId(), Kind: command.OperationKind,
		ResourceID: set.ID, Stage: command.Stage, RequestID: call.GetRequestId(), AcceptedInput: body,
	}); err != nil {
		return "", persistenceError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fabric.operations SET status='awaiting_confirmation',observation_result='unknown',error_code='DEPENDENCY_UNAVAILABLE' WHERE id=$1`, operationID); err != nil {
		return "", persistenceError(err)
	}
	// The action row is the durable one-send claim. It exists before any
	// provider mutation is dispatched, and its provider idempotency key is
	// the provider's own key for this exact action.
	if _, err = tx.ExecContext(ctx, `INSERT INTO fabric.resource_actions (id,resource_set_id,command_id,action,provider_idempotency_key,approved_input,observation_result,error_code,dispatch_state) VALUES ($1,$2,$3,$4,$5,$6,'unknown','DEPENDENCY_UNAVAILABLE','not_sent')`,
		lifecycleActionID(command.Action, set.ID, operationID), set.ID, operationID, command.Action,
		lifecycleProviderClaim(command.Action, set.ID, operationID), body); err != nil {
		return "", persistenceError(err)
	}
	return operationID, nil
}

// readLifecycleResourceSet reads the resource set one lifecycle command names,
// together with the billing mode of its compute resource.
func readLifecycleResourceSet(ctx context.Context, tx *sql.Tx, setID, workspaceID string) (lifecycleResourceSet, error) {
	set := lifecycleResourceSet{}
	err := tx.QueryRowContext(ctx, `SELECT rs.id,rs.tenant_id,rs.workspace_id,rs.provider,rs.observation_result,rs.updated_at,rs.hot_retained_at,rs.hot_retention_deadline_at,
		COALESCE((SELECT r.billing_mode FROM fabric.resources r WHERE r.resource_set_id=rs.id AND r.kind='compute'),'')
		FROM fabric.resource_sets rs WHERE rs.id=$1 AND rs.workspace_id=$2`, setID, workspaceID).
		Scan(&set.ID, &set.TenantID, &set.WorkspaceID, &set.Provider, &set.Observation, &set.UpdatedAt, &set.HotRetainedAt, &set.HotRetentionDeadlineAt, &set.BillingMode)
	if err != nil {
		return lifecycleResourceSet{}, err
	}
	return set, nil
}

// lifecycleActionID is the durable identity of one action row.
func lifecycleActionID(action, setID, operationID string) string {
	return "raction_" + shortDigest(action, setID, operationID)
}

// lifecycleProviderClaim is the provider idempotency key of one action. It is
// stable for the whole operation, so a retry of the same action never mints a
// second provider claim.
func lifecycleProviderClaim(action, setID, operationID string) string {
	return action + ":" + setID + ":" + operationID
}

// lifecycleFence is the persisted dispatch fence of one action.
type lifecycleFence struct {
	Action        string
	Observation   string
	DispatchState string
	Epoch         sql.NullInt64
	EvidenceRef   string
}

// readLifecycleFence reads the fence of the action that owns one operation
// without changing it.
func (s *Service) readLifecycleFence(ctx context.Context, operationID string) (lifecycleFence, error) {
	fence := lifecycleFence{}
	var epoch sql.NullInt64
	var evidence sql.NullString
	var action string
	err := s.DB.QueryRowContext(ctx, `SELECT action,observation_result,COALESCE(dispatch_state,'not_sent'),execution_epoch,evidence_ref FROM fabric.resource_actions WHERE command_id=$1`, operationID).
		Scan(&action, &fence.Observation, &fence.DispatchState, &epoch, &evidence)
	if err != nil {
		return lifecycleFence{}, persistenceError(err)
	}
	fence.Action, fence.Epoch, fence.EvidenceRef = action, epoch, evidence.String
	return fence, nil
}

// claimLifecycleEpoch allocates the next dispatch epoch of one resource set
// and records that this epoch's mutation was sent.
//
// The epoch and the one-send marker are committed before the provider call,
// so a lost response never becomes a second send for the same epoch: the next
// attempt reads the provider back instead.
func (s *Service) claimLifecycleEpoch(ctx context.Context, setID, operationID, workspaceID string) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, persistenceError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:workspace:"+workspaceID); err != nil {
		return 0, persistenceError(err)
	}
	var maxEpoch int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(execution_epoch),0) FROM fabric.resource_actions WHERE resource_set_id=$1`, setID).Scan(&maxEpoch); err != nil {
		return 0, persistenceError(err)
	}
	epoch := maxEpoch + 1
	updated, err := tx.ExecContext(ctx, `UPDATE fabric.resource_actions SET execution_epoch=$3,dispatch_state='sent',updated_at=now() WHERE command_id=$1 AND resource_set_id=$2 AND observation_result='unknown'`, operationID, setID, epoch)
	if err != nil {
		return 0, persistenceError(err)
	}
	if affected, err := updated.RowsAffected(); err != nil || affected != 1 {
		return 0, status.Error(codes.FailedPrecondition, "the lifecycle action is no longer dispatchable")
	}
	if err = tx.Commit(); err != nil {
		return 0, persistenceError(err)
	}
	return epoch, nil
}

// validateStopResourcesCommand admits the stop command this owner serves.
func validateStopResourcesCommand(r *api.StopResourcesCommand) error {
	if r == nil || strings.TrimSpace(r.GetWorkspaceId()) == "" || strings.TrimSpace(r.GetResourceSetId()) == "" ||
		strings.TrimSpace(r.GetContext().GetIdempotencyKey()) == "" {
		return status.Error(codes.InvalidArgument, "workspace, resource set and idempotency key are required")
	}
	deadline := r.GetHotRetentionDeadlineAt()
	if deadline == nil || !deadline.IsValid() {
		return status.Error(codes.InvalidArgument, "a hot retention deadline is required")
	}
	return nil
}

// validateStartResourcesCommand admits the start command this owner serves.
func validateStartResourcesCommand(r *api.StartResourcesCommand) error {
	if r == nil || strings.TrimSpace(r.GetWorkspaceId()) == "" || strings.TrimSpace(r.GetResourceSetId()) == "" ||
		strings.TrimSpace(r.GetObligationId()) == "" || strings.TrimSpace(r.GetConfirmedChargeReceiptId()) == "" ||
		strings.TrimSpace(r.GetContext().GetIdempotencyKey()) == "" {
		return status.Error(codes.InvalidArgument, "workspace, resource set, obligation, charge receipt and idempotency key are required")
	}
	return nil
}

// validateReleaseResourcesCommand admits the release command this owner serves.
func validateReleaseResourcesCommand(r *api.ReleaseResourcesCommand) error {
	if r == nil || strings.TrimSpace(r.GetWorkspaceId()) == "" || strings.TrimSpace(r.GetResourceSetId()) == "" ||
		strings.TrimSpace(r.GetObligationId()) == "" || strings.TrimSpace(r.GetContext().GetIdempotencyKey()) == "" {
		return status.Error(codes.InvalidArgument, "workspace, resource set, purge obligation and idempotency key are required")
	}
	return nil
}

// lifecycleResourceVersion renders the resource set's version for the caller's
// compare-and-swap check.
func lifecycleResourceVersion(set lifecycleResourceSet) string {
	return strconv.FormatInt(set.UpdatedAt.UTC().UnixNano(), 10)
}

// lifecycleIntentResult reads the confirmed resource result the lifecycle
// actions act on.
func lifecycleIntentResult(ctx context.Context, tx *sql.Tx, setID string) (*ResourceResult, error) {
	result, err := readResourceResult(ctx, tx, setID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.FailedPrecondition, "the resource set has no confirmed provider execution evidence")
	}
	if err != nil {
		return nil, persistenceError(err)
	}
	return result, nil
}

// lifecycleFundingEvidence re-reads the owner-authoritative funding proof for
// one start. The reference string alone proves nothing: the confirmed charge
// is re-read from the Ledger owner for this exact obligation, exactly like
// the purchase and the renewal path.
func (s *Service) lifecycleFundingEvidence(ctx context.Context, call *api.CallContext, obligationID, receiptID, workspaceID, billingMode string) (json.RawMessage, bool) {
	if s.Ledger == nil {
		return nil, false
	}
	if billingMode == billingLocalNoCharge {
		return s.readConfirmedLocalNoCharge(ctx, call, obligationID, receiptID, workspaceID)
	}
	receipt, ok := s.readConfirmedCharge(ctx, call, obligationID, receiptID)
	if !ok {
		return nil, false
	}
	return confirmedChargeEvidence(receipt)
}

// readConfirmedLocalNoCharge re-reads the owner's confirmed zero-charge
// receipt for one exact obligation. The start command carries no accepted
// quote, so the receipt's own owner, kind, outcome, obligation and owner
// commit are the facts that prove the charge.
func (s *Service) readConfirmedLocalNoCharge(ctx context.Context, call *api.CallContext, obligationID, receiptID, workspaceID string) (json.RawMessage, bool) {
	read := proto.Clone(call).(*api.CallContext)
	read.AuthorizationContextId = ""
	evidence, err := s.Ledger.ReadLocalNoChargeReceipt(ctx, &api.GetReceiptByReferenceRequest{Context: read, Owner: "workspace", OwnerEvidenceReference: obligationID})
	if err != nil {
		return nil, false
	}
	receipt, commit := evidence.GetReceipt(), evidence.GetOwnerCommitEvidence()
	if receipt.GetId() != receiptID || receipt.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
		receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_LOCAL_NO_CHARGE ||
		receipt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED ||
		receipt.GetOperationId() != obligationID ||
		commit.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE || commit.GetOperationId() != obligationID ||
		commit.GetResourceId() != workspaceID || commit.GetActorId() != call.GetActorId() ||
		!proto.Equal(commit.GetScope(), call.GetScope()) || commit.GetCommittedVersion() <= 0 ||
		evidence.GetQuoteAcceptance() == nil || strings.TrimSpace(evidence.GetEvidenceDigest()) == "" {
		return nil, false
	}
	raw, err := protojson.Marshal(evidence)
	if err != nil {
		return nil, false
	}
	payload, err := json.Marshal(struct {
		SchemaVersion int             `json:"schemaVersion"`
		Source        string          `json:"source"`
		Evidence      json.RawMessage `json:"evidence"`
	}{SchemaVersion: 1, Source: "ledger_confirmed_local_no_charge", Evidence: raw})
	if err != nil {
		return nil, false
	}
	return payload, true
}
