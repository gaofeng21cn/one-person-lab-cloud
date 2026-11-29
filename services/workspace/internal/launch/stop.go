package launch

// This file owns the v1.0 compute and data-custody axis of one Workspace:
//
//   - a stop halts the compute, keeps the paid volume for a bounded hot-retention
//     window and settles the unused whole days through the wallet authority;
//   - a revive inside that window reattaches the same volume;
//   - a purge after that window releases the volume and records an immutable
//     Ledger credential that the data left the platform.
//
// The three compute states are layered on the entitlement axis, so the Workspace
// row keeps one status and the compute axis is that status plus the retention
// deadline the sweep and the customer read.
//
// The owners stay separate on purpose. Fabric owns the provider resources and
// is the only writer that may stop, restart or release them; the Gateway owns
// the spendable balance and is the only writer that may move the refund; the
// Ledger owns the append-only receipts and is the only writer that may record
// the purge credential. This owner coordinates: a stage advances only on that
// owner's own confirmed readback, and an unknown provider answer keeps the
// Workspace in its current state instead of being written as a fact.
//
// The money arithmetic is not re-implemented here. The platform settlement
// policy in the contract computes the consumed whole days and the refund of the
// unused whole days, and this owner only decides when that refund may be
// dispatched: after the provider confirmed that the compute is gone.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

const (
	// stopKind is this owner's operation kind for an accepted stop. The contract
	// declares the matching operation kind and the matching accepted-operation
	// action group.
	stopKind = "stop_workspace"
	// purgeKind is this owner's operation kind for the retention sweep that
	// releases a retained volume. It is an internal lifecycle event: no product
	// RPC accepts it from a caller, exactly like the suspension and recovery
	// events.
	purgeKind = "purge_workspace"
)

// stopWorkspaceAction is the accepted action of a stop obligation.
//
// The v1.0 contract declares the stop continuation actions
// (STOPACCEPTEDRESOURCES, STARTACCEPTEDRESOURCES, RELEASEACCEPTEDRESOURCES and
// REFUNDSTOPREFUND) and the canonical x-accepted-operation-actions group
// stop_workspace, but it publishes no separate customer-facing stop action of
// its own. This owner therefore accepts the stop under the contract's own stop
// action and keeps every continuation inside the contract-declared
// stop_workspace group, so the accepted surface is exactly the one the
// contract names.
const stopWorkspaceAction = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES

// purgeWorkspaceAction is the accepted action of the purge obligation. The
// purge discharges the one obligation the retention window creates: the release
// of the retained volume. It continues the stop obligation, so it carries the
// stop's own actor, scope and grant.
const purgeWorkspaceAction = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES

// stopContinuationActions is the continuation surface of an accepted stop
// obligation: the canonical x-accepted-operation-actions group for
// stop_workspace. It carries the provider stop, the provider restart a revive
// performs, the provider release the retention sweep performs, the observation
// of the frozen resource set, the settlement of the unused whole days and the
// append-only receipt of the purge credential.
//
// The group deliberately excludes the provisioning write, so a stop can never
// replay resource creation under its own grant.
var stopContinuationActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPREFUND,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
}

// stopOrder is the immutable accepted stop intent plus the frozen original
// execution and payment facts the stop acts on. Every cross-owner call is
// derived from these recorded facts, so a resume never re-derives a resource
// set, a period or a charge from current state that may have moved.
type stopOrder struct {
	Request                json.RawMessage `json:"request"`
	AuthorizationContextID string          `json:"authorizationContextId"`
	InputDigest            string          `json:"inputDigest"`
	WorkspaceName          string          `json:"workspaceName"`
	WorkspaceVersion       int64           `json:"workspaceVersion"`

	LaunchOperationID string `json:"launchOperationId"`
	ResourceSetID     string `json:"resourceSetId"`

	SubscriptionPeriodID            string `json:"subscriptionPeriodId"`
	PeriodStart                     string `json:"periodStart"`
	OriginalChargeWalletOperationID string `json:"originalChargeWalletOperationId"`
	OriginalChargeReceiptID         string `json:"originalChargeReceiptId"`
	OriginalChargeUSDMicros         int64  `json:"originalChargeUsdMicros"`
	StopPolicyVersionID             string `json:"stopPolicyVersionId"`

	// StopAt is the instant the stop was accepted. It is frozen with the
	// accepted intent, so the retention deadline and the settlement always
	// describe the same stop, and a replay never settles a different day
	// bucket.
	StopAt string `json:"stopAt"`
	// HotRetentionDeadlineAt is the instant the retained volume is released.
	HotRetentionDeadlineAt string `json:"hotRetentionDeadlineAt"`
	// LocalNoCharge marks an order the platform never charged, so its stop has
	// no refund entitlement.
	LocalNoCharge bool `json:"localNoCharge,omitempty"`
}

// stopResult records the exact identities this stop already obtained from their
// owners. A resume replays these identities instead of issuing a second stop
// or a second refund.
type stopResult struct {
	PendingStep     string `json:"pendingStep,omitempty"`
	PendingAttempts int    `json:"pendingAttempts,omitempty"`
	// GrantID is the accepted-operation grant of this stop. The stop is its own
	// accepted obligation with its own action set, so it is not bound to the
	// actor or the action surface of the original launch.
	GrantID          string          `json:"grantId,omitempty"`
	StopOperation    json.RawMessage `json:"stopOperation,omitempty"`
	ResourceReadback json.RawMessage `json:"resourceReadback,omitempty"`
	RefundCommand    json.RawMessage `json:"refundCommand,omitempty"`
	WalletRefund     json.RawMessage `json:"walletRefund,omitempty"`
	// RefundStatus is this operation's own settlement outcome: not_applicable,
	// requested, confirmed or rejected. It never stands in for the Gateway fact.
	RefundStatus          string `json:"refundStatus,omitempty"`
	RefundAmountUSDMicros int64  `json:"refundAmountUsdMicros,omitempty"`
	// UsedDays is the number of whole days the platform settlement charged.
	UsedDays int `json:"usedDays,omitempty"`
	// StopSettlementReference is the confirmation reference the settlement
	// refund carries instead of a deletion receipt.
	StopSettlementReference string `json:"stopSettlementReference,omitempty"`
}

func decodeStop(op ownerstore.Operation) (stopOrder, stopResult, error) {
	var order stopOrder
	var result stopResult
	if json.Unmarshal(op.AcceptedInput, &order) != nil || json.Unmarshal(op.Result, &result) != nil {
		return order, result, status.Error(codes.DataLoss, "stored Workspace stop is invalid")
	}
	return order, result, nil
}

// StopWorkspace accepts one stop intent for a Workspace that is still running.
//
// The stop is a compute and money event, not an entitlement event: the
// Workspace keeps its paid period, its application and its models, and only its
// compute is halted while its volume is retained for the bounded hot-retention
// window. The settlement of the unused whole days belongs to this owner, so the
// request carries no quote and no price.
//
// The accepted intent is durable before any provider or wallet effect, so a
// lost response leaves the original stop recoverable and never a second stop or
// a second refund.
func (s *Service) StopWorkspace(ctx context.Context, r *api.StopWorkspaceRpcRequest) (*api.Operation, error) {
	c := r.GetContext()
	tid := c.GetScope().GetTenant().GetTenantId()
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	if tid == "" || workspaceID == "" || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant, workspace and idempotency key are required")
	}
	if err := ownerservice.ValidateCallContext(ctx, c); err != nil {
		return nil, err
	}
	if err := s.authorize(ctx, c, stopWorkspaceAction, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}
	idem := ownerstore.IdempotencyInput{ID: id("idem_"), TenantScope: tid, ActorScope: c.ActorId, OperationName: "stopWorkspace", IdempotencyKey: c.GetIdempotencyKey(), RequestSHA256: ownerstore.HashRequestBody([]byte(workspaceID)), ResponseStatus: 202}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tid+"/"+c.ActorId+"/stopWorkspace/"+c.GetIdempotencyKey()); err != nil {
		return nil, dbError(err)
	}
	replay, found, err := s.Store.LookupIdempotency(ctx, tx, idem)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, status.Error(codes.AlreadyExists, "idempotency key has different input")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if found {
		tx.Rollback()
		op, err := s.Store.ReadOperation(ctx, replay.OperationID)
		if err != nil {
			return nil, dbError(err)
		}
		return stopOperation(op)
	}
	// The idempotency lock only serializes one actor and key. Lock the
	// Workspace row as well so two administrators cannot accept two stops.
	var currentName, currentState string
	var currentVersion int64
	err = tx.QueryRowContext(ctx, `SELECT name,status,version FROM workspace.workspaces WHERE id=$1 AND tenant_id=$2 FOR UPDATE`, workspaceID, tid).Scan(&currentName, &currentState, &currentVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "Workspace not found")
	}
	if err != nil {
		return nil, dbError(err)
	}
	// One Workspace has at most one stop. A repeated intent - even under a new
	// idempotency key - is the same stop and returns its original operation
	// instead of halting the compute twice or settling the unused days twice.
	var existingID, existingState string
	err = tx.QueryRowContext(ctx, `SELECT id,status FROM workspace.operations
		WHERE resource_id=$1 AND kind='stop_workspace'
		ORDER BY CASE WHEN status NOT IN ('succeeded','failed','cancelled') THEN 0 ELSE 1 END, created_at,id LIMIT 1`, workspaceID).Scan(&existingID, &existingState)
	if err == nil && existingState != "failed" && existingState != "cancelled" {
		tx.Rollback()
		op, err := s.Store.ReadOperation(ctx, existingID)
		if err != nil {
			return nil, dbError(err)
		}
		// A stop that needs a new decision is continued by this freshly
		// authorized request under the same accepted operation and the same
		// command identity, so a refusal is never a dead end and the compute is
		// never halted twice.
		if op.Status == "needs_attention" {
			_ = s.Resume(ctx, op.ID)
			if op, err = s.Store.ReadOperation(ctx, op.ID); err != nil {
				return nil, dbError(err)
			}
		}
		return stopOperation(op)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, dbError(err)
	}
	if err = s.requireStoppableWorkspace(ctx, workspaceID, currentState); err != nil {
		return nil, err
	}
	// Revalidate after the command lock. A request queued behind another
	// transaction must not commit using a pre-lock permission.
	decisionRequest := &api.AuthorizationRequest{Scope: c.Scope, ActorId: c.ActorId, SessionId: c.SessionId, AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, Action: stopWorkspaceAction, Resource: workspaceResource(workspaceID), RequestId: c.RequestId}
	decision, err := s.Identity.AuthorizeAction(ctx, decisionRequest)
	if err != nil {
		return nil, err
	}
	if err = owneridentity.ValidateDecision(decisionRequest, decision, time.Now()); err != nil || decision.GetAuthorizationContextId() == "" {
		return nil, status.Error(codes.PermissionDenied, "fresh Workspace stop authorization required")
	}
	order, err := s.freezeStop(ctx, tx, workspaceID, currentName, currentVersion, decision.GetAuthorizationContextId(), s.lifecycleNow())
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(order)
	if err != nil {
		return nil, status.Error(codes.Internal, "Workspace stop intent cannot be encoded")
	}
	oid := id("op_")
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: oid, TenantID: tid, ActorID: c.ActorId, Kind: stopKind, ResourceID: workspaceID, Stage: "compute", RequestID: c.RequestId, AcceptedInput: raw})
	if err != nil {
		return nil, dbError(err)
	}
	// PostgreSQL now() is transaction-start time, which precedes the fresh
	// post-lock decision. Record the actual acceptance instant for commit proof.
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations SET created_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 RETURNING created_at,updated_at`, oid).Scan(&op.CreatedAt, &op.UpdatedAt); err != nil {
		return nil, dbError(err)
	}
	idem.ResourceID, idem.OperationID = workspaceID, oid
	acceptedOperation, err := stopOperation(op)
	if err != nil {
		return nil, err
	}
	idem.ResponseBody = wire(acceptedOperation)
	if err = s.Store.RecordIdempotency(ctx, tx, idem); err != nil {
		return nil, dbError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	// The durable intent precedes every cross-owner side effect. A lost response
	// leaves the original stop recoverable, never a second stop.
	_ = s.Resume(ctx, oid)
	op, err = s.Store.ReadOperation(ctx, oid)
	if err != nil {
		return nil, dbError(err)
	}
	return stopOperation(op)
}

// requireStoppableWorkspace refuses a Workspace whose compute and custody
// state does not allow a stop. The refusals are the owner's own confirmed
// facts, so a stopped, purged, deleted, suspended or resource-absent Workspace
// never reaches the provider.
func (s *Service) requireStoppableWorkspace(ctx context.Context, workspaceID, state string) error {
	switch state {
	case "active":
	case "stopped_hot":
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace is already stopped"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	case "purged":
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace data has been purged"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	case "deleted":
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace is already deleted"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	case "deleting":
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace is being deleted"), api.ErrorCodeEnum_ERROR_CODE_ENUM_OPERATION_IN_PROGRESS)
	case "suspended":
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "a suspended workspace cannot be stopped"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	default:
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace is not in a stoppable state"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	}
	st, err := s.readWorkspaceStanding(ctx, workspaceID)
	if err != nil {
		return err
	}
	if st.SuspendReason == lifecycleReasonTenantSuspended {
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "a tenant-suspended workspace cannot be stopped until the tenant is reenabled"), api.ErrorCodeEnum_ERROR_CODE_ENUM_TENANT_INACTIVE)
	}
	if st.SuspendReason == lifecycleReasonResourceAbsent {
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "a workspace whose resources are absent cannot be stopped"), api.ErrorCodeEnum_ERROR_CODE_ENUM_RESOURCE_DELETE_UNCONFIRMED)
	}
	if st.ResourceSetID == "" {
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace has no confirmed resource set to stop"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	}
	return nil
}

// freezeStop binds the exact original execution and payment facts the stop
// acts on. The launch must have delivered a confirmed resource set, and a paid
// order must still carry its original confirmed charge; an order whose funding
// evidence is missing is refused instead of being stopped without a settleable
// original.
func (s *Service) freezeStop(ctx context.Context, tx *sql.Tx, workspaceID, name string, version int64, authorizationContextID string, stopAt time.Time) (stopOrder, error) {
	var launchID, launchStatus string
	var originalCount int
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT id,status,COALESCE(result,'{}'::jsonb),COUNT(*) OVER() FROM workspace.operations
		WHERE resource_id=$1 AND kind='create_workspace'`, workspaceID).Scan(&launchID, &launchStatus, &raw, &originalCount)
	if errors.Is(err, sql.ErrNoRows) {
		return stopOrder{}, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace has no delivered launch to stop"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	}
	if err != nil {
		return stopOrder{}, dbError(err)
	}
	if originalCount != 1 {
		return stopOrder{}, status.Error(codes.FailedPrecondition, "the original Workspace create is ambiguous")
	}
	if launchStatus != ownerstore.OperationSucceeded {
		return stopOrder{}, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace has no delivered runtime to stop"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	}
	var launched orderResult
	if json.Unmarshal(raw, &launched) != nil {
		return stopOrder{}, status.Error(codes.DataLoss, "stored Workspace launch result is invalid")
	}
	if strings.TrimSpace(launched.ResourceSetID) == "" {
		return stopOrder{}, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace has no confirmed resource set to stop"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	}
	var periodID string
	var periodStart time.Time
	var chargeOperation, chargeReceipt sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT p.id,p.period_start,p.charge_wallet_operation_id,p.charge_receipt_id,p.accepted_quote_snapshot
		FROM workspace.subscriptions s JOIN workspace.subscription_periods p ON p.subscription_id=s.id
		WHERE s.workspace_id=$1 AND p.period_start=s.current_period_start AND p.period_end=s.current_period_end
		AND p.charge_wallet_operation_id IS NOT DISTINCT FROM s.last_charge_wallet_operation_id
		ORDER BY p.id LIMIT 1`, workspaceID).Scan(&periodID, &periodStart, &chargeOperation, &chargeReceipt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return stopOrder{}, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the Workspace has no confirmed paid period to settle"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	}
	if err != nil {
		return stopOrder{}, dbError(err)
	}
	accepted := &api.QuoteAcceptance{}
	if protojson.Unmarshal(raw, accepted) != nil || accepted.GetQuote().GetId() == "" {
		return stopOrder{}, status.Error(codes.DataLoss, "stored subscription period evidence is invalid")
	}
	amount := accepted.GetQuote().GetTotalUsdMicros()
	if amount > 0 && (!chargeOperation.Valid || !chargeReceipt.Valid || strings.TrimSpace(chargeOperation.String) == "" || strings.TrimSpace(chargeReceipt.String) == "") {
		return stopOrder{}, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the original charge evidence is incomplete"), api.ErrorCodeEnum_ERROR_CODE_ENUM_WORKSPACE_NOT_READY)
	}
	stopAt = stopAt.UTC()
	order := stopOrder{
		AuthorizationContextID: authorizationContextID,
		WorkspaceName:          name, WorkspaceVersion: version,
		LaunchOperationID: launchID, ResourceSetID: launched.ResourceSetID,
		SubscriptionPeriodID: periodID, PeriodStart: periodStart.UTC().Format(time.RFC3339Nano),
		OriginalChargeWalletOperationID: chargeOperation.String, OriginalChargeReceiptID: chargeReceipt.String,
		OriginalChargeUSDMicros: amount, StopPolicyVersionID: contracts.WorkspaceStopSettlementPolicyVersion,
		StopAt:                 stopAt.Format(time.RFC3339Nano),
		HotRetentionDeadlineAt: contracts.WorkspaceHotRetentionDeadline(stopAt).UTC().Format(time.RFC3339Nano),
		LocalNoCharge:          amount <= 0,
	}
	material, err := json.Marshal(struct {
		Workspace string `json:"workspaceId"`
		StopAt    string `json:"stopAt"`
	}{workspaceID, order.StopAt})
	if err != nil {
		return stopOrder{}, status.Error(codes.Internal, "Workspace stop intent cannot be encoded")
	}
	order.InputDigest = "sha256:" + ownerstore.HashRequestBody(material)
	return order, nil
}

// stopEvidence is this stop's own owner commit: the accepted stop input and the
// stop action it accepted. The Ledger re-reads it before it records any
// evidence that continues this obligation.
func stopEvidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	order, _, err := decodeStop(op)
	if err != nil {
		return nil, err
	}
	return &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: op.ID, ResourceId: op.ResourceID, AcceptedInputDigest: order.InputDigest, CommittedVersion: 1, AcceptedAt: timestamppb.New(op.CreatedAt), AuthorizationContextId: order.AuthorizationContextID, ActorId: op.ActorID, Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: op.TenantID}}}, AcceptedAction: stopWorkspaceAction, AuthorizationResource: workspaceResource(op.ResourceID), ContinuationResources: []*api.AuthorizationResource{workspaceResource(op.ResourceID)}}, nil
}

// stopOperation projects one owner-local stop_workspace row as the typed
// Operation the caller polls.
func stopOperation(o ownerstore.Operation) (*api.Operation, error) {
	stage, ok := api.OperationStageEnum_value["OPERATION_STAGE_ENUM_"+strings.ToUpper(o.Stage)]
	if !ok || stage == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace stop stage is invalid")
	}
	state, ok := api.OperationStatusEnum_value["OPERATION_STATUS_ENUM_"+strings.ToUpper(o.Status)]
	if !ok || state == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace stop status is invalid")
	}
	out := &api.Operation{OperationId: o.ID, Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE, Kind: api.OperationKindEnum_OPERATION_KIND_ENUM_STOP_WORKSPACE, ResourceId: o.ResourceID, Status: api.OperationStatusEnum(state), Stage: api.OperationStageEnum(stage), RequestId: o.RequestID, CreatedAt: timestamppb.New(o.CreatedAt), UpdatedAt: timestamppb.New(o.UpdatedAt)}
	if o.Observation != "" {
		observation, ok := api.OperationObservationResultEnum_value["OPERATION_OBSERVATION_RESULT_ENUM_"+strings.ToUpper(o.Observation)]
		if !ok || observation == 0 {
			return nil, status.Error(codes.Internal, "stored Workspace stop observation is invalid")
		}
		v := api.OperationObservationResultEnum(observation)
		out.ObservationResult = &v
	}
	if o.ErrorCode != "" {
		number, ok := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+strings.ToUpper(o.ErrorCode)]
		if !ok || number == 0 {
			return nil, status.Error(codes.Internal, "stored Workspace stop error is invalid")
		}
		code := api.ErrorCodeEnum(number)
		out.ErrorCode = &code
	}
	if !o.Terminal() {
		out.PollAfterSeconds = proto.Int32(5)
	}
	return out, nil
}

// resumeStop continues one committed stop under its own worker lease. Each step
// runs against the frozen original identities and advances only on the owning
// provider's confirmed readback.
func (s *Service) resumeStop(ctx context.Context, operationID string) error {
	ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	op, err := s.Store.ReadOperation(ctx, operationID)
	if err != nil {
		return dbError(err)
	}
	if op.Terminal() {
		return nil
	}
	if op.Kind != stopKind {
		return status.Error(codes.FailedPrecondition, "operation is not a Workspace stop")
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
	order, result, err := decodeStop(op)
	if err != nil {
		return err
	}
	if err = s.ensureStopGrant(ctx, op, token, &result); err != nil {
		return err
	}
	stopped, err := s.stopWorkspaceCompute(ctx, op, token, order, &result)
	if err != nil || !stopped {
		return err
	}
	if err = s.recordStoppedWorkspace(ctx, op, token, order, &result); err != nil {
		return err
	}
	if err = s.settleStopRefund(ctx, op, token, order, &result); err != nil {
		return err
	}
	return s.completeStop(ctx, op, token, &result)
}

// ensureStopGrant issues the accepted-operation grant this stop owns. The
// stop's own owner commit names the stop action, so CloudIdentity binds the
// grant to the actor and scope that accepted this stop rather than to the
// original order's.
func (s *Service) ensureStopGrant(ctx context.Context, op ownerstore.Operation, token string, result *stopResult) error {
	if result.GrantID != "" {
		return nil
	}
	if s.Identity == nil {
		return s.failedStopCall(ctx, op, token, "grant", "identity_verification", *result, status.Error(codes.Unavailable, "Workspace stop requires the CloudIdentity authorization owner"))
	}
	commit, err := stopEvidence(op)
	if err != nil {
		return err
	}
	request := &api.AcceptedOperationGrantRequest{AuthorizationContextId: commit.GetAuthorizationContextId(), OwnerCommitEvidence: commit, AllowedActions: stopContinuationActions}
	if err = s.beginStep(ctx, op, token, "grant", 0, "tenant", "identity_verification", request); err != nil {
		return err
	}
	grant, err := s.Identity.IssueAcceptedOperationGrant(ctx, request)
	if err != nil {
		return s.failedStopCall(ctx, op, token, "grant", "identity_verification", *result, err)
	}
	if grant.GetId() == "" || grant.GetAcceptedOperationId() != op.ID || grant.GetResourceId() != op.ResourceID ||
		grant.GetAcceptedOperationOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
		grant.GetAcceptedAction() != stopWorkspaceAction ||
		grant.GetActorId() != op.ActorID || !proto.Equal(grant.GetScope(), commit.GetScope()) {
		return s.failedStopCall(ctx, op, token, "grant", "identity_verification", *result, status.Error(codes.DataLoss, "accepted grant does not identify the Workspace stop"))
	}
	result.GrantID = grant.GetId()
	return s.checkpointStop(ctx, op, token, "grant", "identity_verification", "running", "confirmed", grant.GetId(), "", result)
}

// stopWorkspaceCompute halts the compute of the frozen resource set and proves
// through the provider's own answer that the compute is gone.
//
// The request alone never advances the stop: only a confirmed provider answer
// does. An unknown or unanswered provider state keeps the Workspace in its
// current state, so no refund and no custody change is written on an
// unconfirmed stop.
func (s *Service) stopWorkspaceCompute(ctx context.Context, op ownerstore.Operation, token string, order stopOrder, result *stopResult) (bool, error) {
	if s.Fabric == nil {
		return false, s.checkpointStop(ctx, op, token, "stop_resources", "compute", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
	}
	if len(result.StopOperation) == 0 {
		// The resource set's identity is frozen when the stop is accepted; its
		// version is not. Fabric compares the version it is given with the one it
		// holds now, so the stop reads it immediately before halting rather than
		// sending a version observed when the order was launched.
		observed, err := s.Fabric.ReadResources(ctx, &api.ResourceReadbackRequest{Context: continuation(op, result.GrantID, "read_resources_before_stop"), ResourceSetId: order.ResourceSetID})
		if err != nil {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, err)
		}
		if observed.GetResourceSetId() != order.ResourceSetID || observed.GetWorkspaceId() != op.ResourceID {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, status.Error(codes.DataLoss, "Fabric readback does not identify the original resources"))
		}
		deadline, err := time.Parse(time.RFC3339Nano, order.HotRetentionDeadlineAt)
		if err != nil {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, status.Error(codes.DataLoss, "stored hot-retention deadline is invalid"))
		}
		request := &api.StopResourcesCommand{Context: continuation(op, result.GrantID, "stop_resources"), WorkspaceId: op.ResourceID, ResourceSetId: order.ResourceSetID, ExpectedResourceVersion: observed.GetResourceVersion(), HotRetentionDeadlineAt: timestamppb.New(deadline)}
		if err := s.beginStep(ctx, op, token, "stop_resources", 1, "fabric", "compute", request); err != nil {
			return false, err
		}
		stopped, err := s.Fabric.StopResources(ctx, request)
		if err != nil {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, err)
		}
		if err = validateResourceStop(op, order, stopped); err != nil {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, err)
		}
		result.StopOperation = wire(stopped)
	} else {
		// The provider may still be finishing the stop. The command is immutable,
		// so the same command is observed again under the same idempotency key
		// instead of a second stop: the provider answers with the state of the
		// operation it already accepted.
		original := &api.StopResourcesCommand{}
		var raw []byte
		if err := s.Store.DB().QueryRowContext(ctx, `SELECT input_snapshot FROM workspace.saga_steps WHERE operation_id=$1 AND step_key='stop_resources'`, op.ID).Scan(&raw); err != nil {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, dbError(err))
		}
		if protojson.Unmarshal(raw, original) != nil || original.GetWorkspaceId() != op.ResourceID || original.GetResourceSetId() != order.ResourceSetID {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, status.Error(codes.DataLoss, "stored Fabric stop command is invalid"))
		}
		observed, err := s.Fabric.StopResources(ctx, original)
		if err != nil {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, err)
		}
		if err = validateResourceStop(op, order, observed); err != nil {
			return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, err)
		}
		result.StopOperation = wire(observed)
	}
	stopped := &api.Operation{}
	if protojson.Unmarshal(result.StopOperation, stopped) != nil {
		return false, s.failedStopCall(ctx, op, token, "stop_resources", "compute", *result, status.Error(codes.DataLoss, "stored Fabric stop operation is invalid"))
	}
	switch {
	case stopped.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED &&
		stopped.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED:
		// The provider confirmed that the compute is gone. The retained volume
		// stays: a hot-retained resource set is not an absent one.
		return true, s.checkpointStop(ctx, op, token, "stop_resources", "compute", "running", "confirmed", stopped.GetOperationId(), "", result)
	case stopped.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED &&
		stopped.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED:
		return false, s.checkpointStop(ctx, op, token, "stop_resources", "compute", "needs_attention", "rejected", stopped.GetOperationId(), "OWNER_CAPABILITY_UNAVAILABLE", result)
	default:
		// An unanswered or still running provider stop is a wait. The Workspace
		// keeps its current state and the worker observes the same provider again
		// under the same command and key.
		return false, s.checkpointStop(ctx, op, token, "stop_resources", "compute", "awaiting_confirmation", "unknown", stopped.GetOperationId(), "DEPENDENCY_UNAVAILABLE", result)
	}
}

// validateResourceStop binds Fabric's stop operation to the original resource
// set. The operation is an intent; the provider's confirmed observation is the
// proof that the compute is gone.
func validateResourceStop(op ownerstore.Operation, order stopOrder, stopped *api.Operation) error {
	if stopped.GetOperationId() == "" || stopped.GetOwner() != api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC {
		return status.Error(codes.DataLoss, "Fabric did not accept the resource stop")
	}
	if stopped.GetResourceId() != order.ResourceSetID && stopped.GetResourceId() != op.ResourceID {
		return status.Error(codes.DataLoss, "Fabric stop names a different resource set")
	}
	if stopped.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED && stopped.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED {
		return status.Error(codes.FailedPrecondition, "Fabric refused the resource stop")
	}
	return nil
}

// recordStoppedWorkspace commits the hot-retained compute state and its
// retention deadline. The deadline and the stopped state are one fact: the
// sweep and the customer read the same row, so the release window can never be
// re-derived from a second source.
func (s *Service) recordStoppedWorkspace(ctx context.Context, op ownerstore.Operation, token string, order stopOrder, result *stopResult) error {
	stoppedAt, err := time.Parse(time.RFC3339Nano, order.StopAt)
	if err != nil {
		return status.Error(codes.DataLoss, "stored stop time is invalid")
	}
	deadline, err := time.Parse(time.RFC3339Nano, order.HotRetentionDeadlineAt)
	if err != nil {
		return status.Error(codes.DataLoss, "stored hot-retention deadline is invalid")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "Workspace stop result cannot be encoded")
	}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE workspace.operations SET result=$3,updated_at=now()
		WHERE id=$1 AND worker_lease_token=$2 AND worker_lease_until>now() AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token, raw)
	if err = fenced(res, err); err != nil {
		return err
	}
	// The Workspace only becomes stopped_hot once the provider confirmed that
	// the compute is gone, and it never leaves stopped_hot here: the retention
	// sweep owns the transition to purged.
	res, err = tx.ExecContext(ctx, `UPDATE workspace.workspaces
		SET status='stopped_hot', stopped_at=$2, hot_retention_deadline_at=$3, version=version+1, updated_at=now()
		WHERE id=$1 AND status='active'`, op.ResourceID, stoppedAt, deadline)
	if err = fenced(res, err); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(err)
	}
	return nil
}

// settleStopRefund settles the unused whole days of the stopped period
// through the wallet authority.
//
// The amount is the platform settlement policy computed from the frozen
// original charge and period, so it never exceeds the original charge, and it
// is issued against that same original charge, so it shares the original
// charge's cumulative refund cap. The refund is dispatched only after the
// provider confirmed that the compute is gone, and it is issued at most once:
// a recorded refund is read back by its own command instead of being reissued.
func (s *Service) settleStopRefund(ctx context.Context, op ownerstore.Operation, token string, order stopOrder, result *stopResult) error {
	if order.LocalNoCharge || order.OriginalChargeUSDMicros <= 0 {
		// A Local no-charge order has no original platform charge to settle, so
		// its stop has no refund entitlement.
		result.RefundStatus, result.RefundAmountUSDMicros = "not_applicable", 0
		return s.checkpointStop(ctx, op, token, "refund_stop_settlement", "refund", "running", "confirmed", "", "", result)
	}
	if s.Gateway == nil {
		// The wallet authority is not configured on this deployment, so the
		// original charge cannot be settled yet. The stop stays awaiting its
		// funding owner instead of reporting a refund that was never issued.
		return s.checkpointStop(ctx, op, token, "refund_stop_settlement", "refund", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
	}
	periodStart, err := time.Parse(time.RFC3339Nano, order.PeriodStart)
	if err != nil {
		return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, status.Error(codes.DataLoss, "stored paid period start is invalid"))
	}
	stopAt, err := time.Parse(time.RFC3339Nano, order.StopAt)
	if err != nil {
		return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, status.Error(codes.DataLoss, "stored stop time is invalid"))
	}
	usedDays, amount, err := contracts.PlatformWorkspaceStopSettlement(order.OriginalChargeUSDMicros, periodStart, stopAt, contracts.WorkspaceStopSettlementPeriodDays)
	if err != nil {
		return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, err)
	}
	if amount < 0 || amount > order.OriginalChargeUSDMicros {
		return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, status.Error(codes.DataLoss, "the stop settlement exceeds the original charge"))
	}
	result.UsedDays = usedDays
	if amount == 0 {
		result.RefundStatus, result.RefundAmountUSDMicros = "not_applicable", 0
		return s.checkpointStop(ctx, op, token, "refund_stop_settlement", "refund", "running", "confirmed", "", "", result)
	}
	reference := op.ID + ":stop_settlement"
	command := &api.WalletRefundCommand{Context: continuation(op, result.GrantID, "refund_stop_settlement"), WorkspaceId: op.ResourceID, OriginalWalletOperationId: order.OriginalChargeWalletOperationID, AmountUsdMicros: amount, RefundPolicyVersionId: order.StopPolicyVersionID, SubscriptionPeriodId: order.SubscriptionPeriodID, ConfirmedStopSettlementReference: reference}
	if len(result.RefundCommand) > 0 {
		original := &api.WalletRefundCommand{}
		if protojson.Unmarshal(result.RefundCommand, original) != nil || !proto.Equal(original, command) {
			return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, status.Error(codes.DataLoss, "stored stop refund command differs from its original execution"))
		}
	}
	var refunded *api.WalletOperation
	if len(result.WalletRefund) > 0 {
		stored := &api.WalletOperation{}
		if protojson.Unmarshal(result.WalletRefund, stored) != nil {
			return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, status.Error(codes.DataLoss, "stored Workspace refund is invalid"))
		}
		if err = validateWalletRefund(op, order.OriginalChargeWalletOperationID, amount, stored); err != nil {
			return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, err)
		}
		refunded = stored
	}
	if refunded == nil {
		result.RefundCommand = wire(command)
		if err = s.beginStep(ctx, op, token, "refund_stop_settlement", 2, "gateway", "refund", command); err != nil {
			return err
		}
		// Persist the refund command before contacting the wallet authority, so a
		// lost response retries the identical command instead of inventing a
		// second refund.
		if err = s.checkpointStop(ctx, op, token, "refund_stop_settlement", "refund", "running", "unknown", "", "", result); err != nil {
			return err
		}
		answer, refundErr := s.Gateway.Refund(ctx, command)
		if refundErr != nil {
			return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, refundErr)
		}
		refunded = answer
	}
	if err = validateWalletRefund(op, order.OriginalChargeWalletOperationID, amount, refunded); err != nil {
		return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, err)
	}
	result.WalletRefund = wire(refunded)
	result.StopSettlementReference = reference
	switch refunded.GetStatus() {
	case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED:
		result.RefundStatus = "confirmed"
		result.RefundAmountUSDMicros = refunded.GetAmountUsdMicros()
		return s.checkpointStop(ctx, op, token, "refund_stop_settlement", "refund", "running", "confirmed", refunded.GetId(), "", result)
	case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REJECTED:
		result.RefundStatus = "rejected"
		if !validErrorCode(refunded.GetErrorCode()) {
			return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, status.Error(codes.DataLoss, "rejected refund names no cause"))
		}
		return s.checkpointStop(ctx, op, token, "refund_stop_settlement", "refund", "needs_attention", "rejected", refunded.GetId(), errorCodeText(refunded.GetErrorCode()), result)
	case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REQUESTED:
		result.RefundStatus = "requested"
	case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_UNKNOWN:
		result.RefundStatus = "unknown"
	default:
		return s.failedStopCall(ctx, op, token, "refund_stop_settlement", "refund", *result, status.Error(codes.DataLoss, "wallet refund has no valid owner outcome"))
	}
	return s.checkpointStop(ctx, op, token, "refund_stop_settlement", "refund", "awaiting_confirmation", "unknown", refunded.GetId(), "DEPENDENCY_UNAVAILABLE", result)
}

// completeStop closes the tracking operation after its settlement settles. The
// hot-retained compute state was already committed independently.
func (s *Service) completeStop(ctx context.Context, op ownerstore.Operation, token string, result *stopResult) error {
	if result.RefundStatus != "confirmed" && result.RefundStatus != "not_applicable" {
		return nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "Workspace stop result cannot be encoded")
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
	if err = tx.Commit(); err != nil {
		return dbError(err)
	}
	return nil
}

// failedStopCall records one failed stop step. A refusal, an invalidated
// authorization, an ownership conflict or invalid evidence is not a wait: it
// needs a new decision, so the automatic recovery stops and the reason stays
// with the original operation. Every other failure is an unanswered owner.
func (s *Service) failedStopCall(ctx context.Context, op ownerstore.Operation, token, step, stage string, result stopResult, cause error) error {
	state, observation, code := stopStepFailure(step, cause)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.checkpointStop(writeCtx, op, token, step, stage, state, observation, "", code, &result); err != nil {
		return err
	}
	return cause
}

func stopStepFailure(step string, cause error) (state, observation, code string) {
	switch status.Code(cause) {
	case codes.PermissionDenied:
		return "needs_attention", "rejected", "FORBIDDEN"
	case codes.Unauthenticated:
		return "needs_attention", "rejected", "UNAUTHENTICATED"
	case codes.NotFound:
		return "needs_attention", "rejected", "NOT_FOUND"
	case codes.InvalidArgument, codes.FailedPrecondition, codes.AlreadyExists:
		return "needs_attention", "rejected", "VALIDATION_FAILED"
	case codes.DataLoss:
		return "needs_attention", "rejected", "VALIDATION_FAILED"
	}
	return "awaiting_confirmation", "unknown", "DEPENDENCY_UNAVAILABLE"
}

// checkpointStop persists one stop result under the same worker lease as every
// other step. An observation-only wait keeps the operation recoverable.
func (s *Service) checkpointStop(ctx context.Context, op ownerstore.Operation, token, step, stage, state, observation, ownerRef, code string, result *stopResult) error {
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
		return status.Error(codes.Internal, "Workspace stop result cannot be encoded")
	}
	return s.checkpointBytes(ctx, op, token, step, stage, state, observation, observation, ownerRef, code, code, raw, stepRetryDelay)
}
