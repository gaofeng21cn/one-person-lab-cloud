package launch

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
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerstore"
)

const revivalKind = "revive_workspace"

var revivalContinuationActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESUMEACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE,
}

type revivableWorkspaceState struct {
	Standing      workspaceStanding
	ComputePlanID string
	StoragePlanID string
	// HotRetained marks a Workspace whose compute is stopped and whose volume
	// is retained. Its revival reattaches the same volume instead of
	// provisioning or resuming a new resource set.
	HotRetained bool
}

// revivalContinuationActionsFor is the continuation surface of an accepted
// revival.
//
// A revival of a hot-retained Workspace reattaches the same retained volume
// through the provider's start command, so it carries that write as well. The
// surface deliberately excludes the provisioning write: a revival may never
// create a new resource set under its own grant.
func revivalContinuationActionsFor(hotRetained bool) []api.AuthorizationActionEnum {
	actions := append([]api.AuthorizationActionEnum(nil), revivalContinuationActions...)
	if hotRetained {
		actions = append(actions, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTACCEPTEDRESOURCES)
	}
	return actions
}

// paidPrepaidBillingModes are the money modes a Workspace may be revived
// under.
//
// The contract declares the platform's billing modes, and every prepaid mode in
// it reserves the customer's money up front, so this owner reads the contract's
// own vocabulary instead of hardcoding one literal. A prepaid mode the platform
// adds later is therefore accepted by the contract rather than by a second list
// in this owner.
var paidPrepaidBillingModes = prepaidBillingModes()

func prepaidBillingModes() map[string]bool {
	modes := map[string]bool{}
	for _, name := range api.ComputePlanBillingModeEnum_name {
		if strings.HasPrefix(name, "COMPUTE_PLAN_BILLING_MODE_ENUM_PREPAID_") {
			modes[strings.TrimPrefix(name, "COMPUTE_PLAN_BILLING_MODE_ENUM_")] = true
		}
	}
	for _, name := range api.StoragePlanBillingModeEnum_name {
		if strings.HasPrefix(name, "STORAGE_PLAN_BILLING_MODE_ENUM_PREPAID_") {
			modes[strings.TrimPrefix(name, "STORAGE_PLAN_BILLING_MODE_ENUM_")] = true
		}
	}
	return modes
}

// ReviveWorkspace accepts a paid purpose=revive quote for an expired, suspended
// Workspace (never tenant-suspended or resource-absent), charges once, extends and
// resumes Fabric resources, re-enables the existing managed Gateway key, starts
// a fresh paid term [now, now+periodMonths], and returns the Workspace to active.
func (s *Service) ReviveWorkspace(ctx context.Context, r *api.ReviveWorkspaceRpcRequest) (*api.Operation, error) {
	c, b := r.GetContext(), r.GetBody()
	tid := c.GetScope().GetTenant().GetTenantId()
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	if tid == "" || b == nil || b.GetQuoteId() == "" || workspaceID == "" || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant, workspace, quote and idempotency key are required")
	}
	if err := s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVIVEWORKSPACE, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}
	normalized, err := proto.MarshalOptions{Deterministic: true}.Marshal(b)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid Workspace revival input")
	}
	idem := ownerstore.IdempotencyInput{
		ID:             id("idem_"),
		TenantScope:    tid,
		ActorScope:     c.GetActorId(),
		OperationName:  "reviveWorkspace",
		IdempotencyKey: c.GetIdempotencyKey(),
		RequestSHA256:  ownerstore.HashRequestBody(normalized),
		ResponseStatus: 202,
	}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tid+"/"+c.GetActorId()+"/reviveWorkspace/"+c.GetIdempotencyKey()); err != nil {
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
		return revivalOperation(op)
	}

	readCall := proto.Clone(c).(*api.CallContext)
	readCall.AuthorizationContextId = ""
	quote, err := s.Catalog.ReadQuoteResourcePlan(ctx, &api.QuoteResourcePlanRequest{Context: readCall, QuoteId: b.GetQuoteId()})
	if err != nil {
		return nil, err
	}
	q := quote.GetQuote()
	if q.GetId() != b.GetQuoteId() || q.GetPurpose() != api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_REVIVE || q.GetStatus() != api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED ||
		q.GetExpiresAt() == nil || !q.GetExpiresAt().AsTime().After(s.lifecycleNow()) || quote.GetResourcePlan() == nil {
		return nil, status.Error(codes.FailedPrecondition, "an unexpired revive quote with a frozen resource plan is required")
	}
	if q.GetWorkspaceId() != workspaceID {
		return nil, status.Error(codes.FailedPrecondition, "the revive quote is bound to another workspace")
	}
	if !paidPrepaidBillingModes[quote.GetResourcePlan().GetBillingMode()] {
		return nil, status.Error(codes.FailedPrecondition, "only a prepaid workspace can be revived")
	}

	rev, err := s.requireRevivableWorkspace(ctx, tid, workspaceID, q)
	if err != nil {
		return nil, err
	}
	var lockedSub string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM workspace.subscriptions WHERE id=$1 FOR UPDATE`, rev.Standing.SubscriptionID).Scan(&lockedSub); err != nil {
		return nil, dbError(err)
	}
	if err = s.refuseOpenPlanChange(ctx, tx, workspaceID); err != nil {
		return nil, err
	}

	decisionRequest := &api.AuthorizationRequest{
		Scope:         c.GetScope(),
		ActorId:       c.GetActorId(),
		SessionId:     c.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVIVEWORKSPACE,
		Resource:      workspaceResource(workspaceID),
		RequestId:     c.GetRequestId(),
	}
	decision, err := s.Identity.AuthorizeAction(ctx, decisionRequest)
	if err != nil {
		return nil, err
	}
	if err = owneridentity.ValidateDecision(decisionRequest, decision, time.Now()); err != nil || decision.GetAuthorizationContextId() == "" {
		return nil, status.Error(codes.PermissionDenied, "fresh Workspace revival authorization required")
	}

	oid := id("op_")
	material, _ := json.Marshal(struct {
		Request json.RawMessage `json:"request"`
		Quote   json.RawMessage `json:"quote"`
	}{wire(b), wire(quote)})
	accepted := acceptedOrder{
		Request:                wire(b),
		Quote:                  wire(quote),
		AuthorizationContextID: decision.GetAuthorizationContextId(),
		InputDigest:            "sha256:" + ownerstore.HashRequestBody(material),
		// The hot-retained fact is frozen with the accepted intent: it decides
		// whether this revival reattaches the retained volume or resumes the
		// suspended resources, and it must not be re-derived from a state that
		// may have moved.
		HotRetained: rev.HotRetained,
	}
	raw, _ := json.Marshal(accepted)
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
		ID:            oid,
		TenantID:      tid,
		ActorID:       c.GetActorId(),
		Kind:          revivalKind,
		ResourceID:    workspaceID,
		Stage:         "quote_binding",
		RequestID:     c.GetRequestId(),
		AcceptedInput: raw,
	})
	if err != nil {
		return nil, dbError(err)
	}
	if err = s.refuseConcurrentRevivalOrRenewal(ctx, tx, workspaceID, oid); err != nil {
		return nil, err
	}
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations SET created_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 RETURNING created_at,updated_at`, oid).Scan(&op.CreatedAt, &op.UpdatedAt); err != nil {
		return nil, dbError(err)
	}
	idem.ResourceID = workspaceID
	idem.OperationID = oid
	acceptedOperation, err := revivalOperation(op)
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
	_ = s.Resume(ctx, oid)
	op, err = s.Store.ReadOperation(ctx, oid)
	if err != nil {
		return nil, dbError(err)
	}
	return revivalOperation(op)
}

func (s *Service) requireRevivableWorkspace(ctx context.Context, tenant, workspaceID string, q *api.Quote) (revivableWorkspaceState, error) {
	var out revivableWorkspaceState
	st, err := s.readWorkspaceStanding(ctx, workspaceID)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return out, status.Error(codes.NotFound, "workspace not found")
		}
		return out, err
	}
	if st.TenantID != tenant {
		return out, status.Error(codes.PermissionDenied, "workspace belongs to another tenant")
	}
	if st.SubscriptionID == "" || !st.PeriodConfirmed {
		return out, status.Error(codes.FailedPrecondition, "only a workspace with a confirmed subscription can be revived")
	}
	if st.Status == "stopped_hot" {
		// A hot-retained Workspace keeps its volume for the bounded retention
		// window. A revival inside that window reattaches the same volume, so
		// it needs no expired paid term: the stop already settled the unused
		// whole days, and the revival buys a fresh paid term.
		if st.SuspendReason == lifecycleReasonTenantSuspended {
			return out, status.Error(codes.FailedPrecondition, "a tenant-suspended workspace cannot be revived until tenant is reenabled")
		}
		if !st.HotRetentionDeadlineAt.Valid {
			return out, status.Error(codes.FailedPrecondition, "the stopped workspace has no hot-retention window")
		}
		if !s.lifecycleNow().Before(st.HotRetentionDeadlineAt.Time) {
			return out, status.Error(codes.FailedPrecondition, "the hot-retention window of the stopped workspace has ended")
		}
		if st.ResourceSetID == "" {
			return out, status.Error(codes.FailedPrecondition, "the workspace has no confirmed resource set to revive")
		}
		out.HotRetained = true
	} else {
		if st.Status != "suspended" {
			return out, status.Error(codes.FailedPrecondition, "only a suspended or stopped workspace can be revived")
		}
		if st.SuspendReason == lifecycleReasonTenantSuspended {
			return out, status.Error(codes.FailedPrecondition, "a tenant-suspended workspace cannot be revived until tenant is reenabled")
		}
		if st.SuspendReason == lifecycleReasonResourceAbsent {
			return out, status.Error(codes.FailedPrecondition, "a workspace suspended due to missing resources cannot be revived")
		}
		if st.paidTerm(s.lifecycleNow()) {
			return out, status.Error(codes.FailedPrecondition, "workspace paid period has not expired")
		}
		if st.ResourceSetID == "" {
			return out, status.Error(codes.FailedPrecondition, "the workspace has no confirmed resource set to revive")
		}
	}
	if err = s.Store.DB().QueryRowContext(ctx, `SELECT compute_plan_id, storage_plan_id FROM workspace.workspaces WHERE id=$1`, workspaceID).Scan(&out.ComputePlanID, &out.StoragePlanID); err != nil {
		return out, dbError(err)
	}
	if q != nil && (q.GetComputePlanId() != out.ComputePlanID || q.GetStoragePlanId() != out.StoragePlanID) {
		return out, status.Error(codes.FailedPrecondition, "the revive quote plan differs from the workspace plans")
	}
	out.Standing = st
	return out, nil
}

func (s *Service) refuseOpenPlanChange(ctx context.Context, tx *sql.Tx, workspaceID string) error {
	var existing string
	err := tx.QueryRowContext(ctx, `SELECT id FROM workspace.plan_changes WHERE workspace_id=$1 AND status IN ('requested','scheduled','awaiting_payment','applying','needs_attention') LIMIT 1`, workspaceID).Scan(&existing)
	if err == nil {
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "an active PlanChange exists for this Workspace"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_EXISTS)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dbError(err)
	}
	return nil
}

func (s *Service) refuseConcurrentRevivalOrRenewal(ctx context.Context, tx *sql.Tx, workspaceID, operationID string) error {
	var existing string
	err := tx.QueryRowContext(ctx, `SELECT id FROM workspace.operations WHERE resource_id=$1 AND kind IN ('revive_workspace','renew_workspace','delete_workspace')
		AND status IN ('accepted','running','awaiting_confirmation') AND id<>$2
		ORDER BY created_at DESC,id DESC LIMIT 1`, workspaceID, operationID).Scan(&existing)
	if err == nil {
		return status.Error(codes.FailedPrecondition, "another lifecycle renewal or revival of this workspace is already running")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dbError(err)
	}
	return nil
}

func (s *Service) resumeRevival(ctx context.Context, operationID string) error {
	ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	op, err := s.Store.ReadOperation(ctx, operationID)
	if err != nil {
		return dbError(err)
	}
	if op.Terminal() {
		return nil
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
	a, result, err := decodeOrder(op)
	if err != nil {
		return err
	}
	offer := &api.QuoteAcceptance{}
	if protojson.Unmarshal(a.Quote, offer) != nil || offer.GetQuote().GetId() == "" || offer.GetResourcePlan() == nil {
		return status.Error(codes.DataLoss, "stored Workspace revival quote is invalid")
	}

	if result.GrantID == "" {
		e, err := revivalEvidence(op)
		if err != nil {
			return err
		}
		request := &api.AcceptedOperationGrantRequest{
			AuthorizationContextId: a.AuthorizationContextID,
			OwnerCommitEvidence:    e,
			AllowedActions:         revivalContinuationActionsFor(a.HotRetained),
		}
		if err = s.beginStep(ctx, op, token, "grant", 0, "identity", "identity_verification", request); err != nil {
			return err
		}
		grant, err := s.Identity.IssueAcceptedOperationGrant(ctx, request)
		if err != nil {
			return s.failedRevival(ctx, op, token, "grant", "identity_verification", result, err)
		}
		if grant.GetId() == "" || grant.GetAcceptedOperationId() != op.ID || grant.GetResourceId() != op.ResourceID ||
			grant.GetAcceptedOperationOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
			grant.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVIVEWORKSPACE ||
			grant.GetActorId() != op.ActorID || !proto.Equal(grant.GetScope(), e.Scope) {
			return s.failedRevival(ctx, op, token, "grant", "identity_verification", result, status.Error(codes.DataLoss, "accepted grant does not identify the Workspace revival"))
		}
		result.GrantID = grant.Id
		if err = s.checkpoint(ctx, op, token, "grant", "quote_binding", "running", "confirmed", grant.Id, "", result); err != nil {
			return err
		}
	}

	accepted := &api.QuoteAcceptance{}
	if len(result.Acceptance) == 0 {
		if _, err = s.requireRevivableWorkspace(ctx, op.TenantID, op.ResourceID, offer.GetQuote()); err != nil {
			return s.failedRevival(ctx, op, token, "revivable_workspace", "quote_binding", result, err)
		}
		request := &api.AcceptQuoteRequest{Context: continuation(op, result.GrantID, "accept_quote"), QuoteId: offer.Quote.Id, WorkspaceId: op.ResourceID, ObligationId: op.ID}
		if err = s.beginStep(ctx, op, token, "accept_quote", 1, "resource_catalog", "quote_binding", request); err != nil {
			return err
		}
		accepted, err = s.Catalog.AcceptQuote(ctx, request)
		if err != nil {
			return s.failedRevival(ctx, op, token, "accept_quote", "quote_binding", result, err)
		}
		if err = validateAcceptance(op, offer, accepted); err != nil {
			return s.failedRevival(ctx, op, token, "accept_quote", "quote_binding", result, err)
		}
		result.Acceptance = wire(accepted)
		if err = s.checkpoint(ctx, op, token, "accept_quote", "resource_preflight", "running", "confirmed", accepted.AcceptanceId, "", result); err != nil {
			return err
		}
	} else if protojson.Unmarshal(result.Acceptance, accepted) != nil {
		return status.Error(codes.DataLoss, "stored Workspace revival acceptance is invalid")
	}
	if err = validateAcceptance(op, offer, accepted); err != nil {
		return err
	}
	if result.RenewalRejectionReference != "" {
		return s.refundRejectedRenewal(ctx, op, token, accepted, &result)
	}

	if _, hasCharge, chargeErr := readWalletCharge(op, accepted, &result); chargeErr == nil && !hasCharge {
		rev, revErr := s.requireRevivableWorkspace(ctx, op.TenantID, op.ResourceID, accepted.GetQuote())
		if revErr != nil {
			return s.failedRevival(ctx, op, token, "revivable_workspace", "resource_preflight", result, revErr)
		}
		request := &api.ResourceReadbackRequest{Context: continuation(op, result.GrantID, "read_resources"), ResourceSetId: rev.Standing.ResourceSetID}
		if err = s.beginStep(ctx, op, token, "read_resources", 2, "fabric", "resource_preflight", request); err != nil {
			return err
		}
		readback, readErr := s.Fabric.ReadResources(ctx, request)
		if readErr != nil {
			return s.failedRevival(ctx, op, token, "read_resources", "resource_preflight", result, readErr)
		}
		if readback.GetResourceSetId() != rev.Standing.ResourceSetID || readback.GetWorkspaceId() != op.ResourceID {
			return s.failedRevival(ctx, op, token, "read_resources", "resource_preflight", result, status.Error(codes.DataLoss, "Fabric readback does not identify the revived resources"))
		}
		switch readback.GetOutcome() {
		case api.Observation_OBSERVATION_CONFIRMED:
			if readback.GetAbsenceConfirmed() {
				return s.failedRevival(ctx, op, token, "read_resources", "resource_preflight", result, status.Error(codes.FailedPrecondition, "the resources of this workspace are gone; revival is refused before any charge"))
			}
		case api.Observation_OBSERVATION_REJECTED:
			return s.failedRevival(ctx, op, token, "read_resources", "resource_preflight", result, status.Error(codes.FailedPrecondition, "the resources of this workspace are not confirmed; revival is refused before any charge"))
		default:
			return s.checkpoint(ctx, op, token, "read_resources", "resource_preflight", "awaiting_confirmation", "unknown", rev.Standing.ResourceSetID, "DEPENDENCY_UNAVAILABLE", result)
		}
		result.ResourceSetID = rev.Standing.ResourceSetID
	} else if chargeErr != nil {
		return chargeErr
	}

	receiptID, fundingRefused, err := s.fundingEvidence(ctx, op, token, accepted, &result)
	if err != nil {
		return err
	}
	if fundingRefused || receiptID == "" {
		return nil
	}

	st, err := s.readWorkspaceStanding(ctx, op.ResourceID)
	if err != nil {
		return err
	}
	resourceSetID := result.ResourceSetID
	if resourceSetID == "" {
		resourceSetID = st.ResourceSetID
	}

	if a.HotRetained {
		// A hot-retained Workspace keeps the same volume. Its revival
		// reattaches that volume through the provider's start command and
		// never provisions a new resource set, so the application, its models
		// and its data are the ones the stop retained.
		if !result.ResumeConfirmed {
			observed, obsErr := s.Fabric.ReadResources(ctx, &api.ResourceReadbackRequest{Context: continuation(op, result.GrantID, "read_resources_before_start"), ResourceSetId: resourceSetID})
			if obsErr != nil {
				return s.failedRevival(ctx, op, token, "read_resources_before_start", "resource_preflight", result, obsErr)
			}
			if observed.GetResourceSetId() != resourceSetID || observed.GetWorkspaceId() != op.ResourceID {
				return s.failedRevival(ctx, op, token, "read_resources_before_start", "resource_preflight", result, status.Error(codes.DataLoss, "Fabric readback does not identify the retained resources"))
			}
			startRequest := &api.StartResourcesCommand{
				Context:                  continuation(op, result.GrantID, "start_resources"),
				WorkspaceId:              op.ResourceID,
				ResourceSetId:            resourceSetID,
				ExpectedResourceVersion:  observed.GetResourceVersion(),
				ConfirmedChargeReceiptId: receiptID,
				ObligationId:             op.ID,
			}
			if err = s.beginStep(ctx, op, token, "start_resources", 4, "fabric", "provider_resume", startRequest); err != nil {
				return err
			}
			started, startErr := s.Fabric.StartResources(ctx, startRequest)
			if startErr != nil {
				switch code := status.Code(startErr); code {
				case codes.FailedPrecondition, codes.InvalidArgument, codes.NotFound, codes.AlreadyExists:
					return s.checkpointOutcome(ctx, op, token, "start_resources", "provider_resume", "needs_attention", "rejected", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", "OWNER_CAPABILITY_UNAVAILABLE", result, stepRetryDelay)
				default:
					return s.failedRevival(ctx, op, token, "start_resources", "provider_resume", result, startErr)
				}
			}
			if started.GetOperationId() == "" || started.GetOwner() != api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC ||
				(started.GetResourceId() != resourceSetID && started.GetResourceId() != op.ResourceID) {
				return s.failedRevival(ctx, op, token, "start_resources", "provider_resume", result, status.Error(codes.DataLoss, "Fabric returned a different start operation"))
			}
			result.FabricOperationID = started.GetOperationId()
			result.ResumeOperationID = started.GetOperationId()
			switch {
			case started.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED &&
				started.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED:
				result.ResumeConfirmed = true
				if err = s.checkpoint(ctx, op, token, "start_resources", "provider_resume", "running", "confirmed", started.GetOperationId(), "", result); err != nil {
					return err
				}
			case started.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED &&
				started.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED:
				return s.checkpointOutcome(ctx, op, token, "start_resources", "provider_resume", "needs_attention", "rejected", "rejected", started.GetOperationId(), "OWNER_CAPABILITY_UNAVAILABLE", "OWNER_CAPABILITY_UNAVAILABLE", result, stepRetryDelay)
			default:
				return s.checkpoint(ctx, op, token, "start_resources", "provider_resume", "awaiting_confirmation", "unknown", started.GetOperationId(), "DEPENDENCY_UNAVAILABLE", result)
			}
		}
	} else if result.FabricOperationID == "" {
		renewalRequest := &api.RenewResourcesCommand{
			Context:                  continuation(op, result.GrantID, "renew_resources"),
			WorkspaceId:              op.ResourceID,
			ResourceSetId:            resourceSetID,
			SubscriptionPeriodId:     derivedID("period-", op.ID),
			PrepaidMonths:            int32(accepted.GetQuote().GetPeriodMonths()),
			ConfirmedChargeReceiptId: receiptID,
			ObligationId:             op.ID,
		}
		if err = s.beginStep(ctx, op, token, "renew_resources", 4, "fabric", "provider_renewal", renewalRequest); err != nil {
			return err
		}
		renewal, renErr := s.Fabric.RenewResources(ctx, renewalRequest)
		if renErr != nil {
			switch code := status.Code(renErr); code {
			case codes.FailedPrecondition, codes.InvalidArgument, codes.NotFound, codes.AlreadyExists:
				result.RenewalRejectionReference = op.ID + ":fabric_rejected:" + code.String()
				return s.refundRejectedRenewal(ctx, op, token, accepted, &result)
			default:
				return s.failedRevival(ctx, op, token, "renew_resources", "provider_renewal", result, renErr)
			}
		}
		if renewal.GetOperationId() == "" || renewal.GetOwner() != api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC || renewal.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RENEW || renewal.GetResourceId() != resourceSetID {
			return s.failedRevival(ctx, op, token, "renew_resources", "provider_renewal", result, status.Error(codes.DataLoss, "Fabric returned a different renewal operation"))
		}
		if renewal.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED &&
			renewal.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED {
			result.RenewalRejectionReference = renewal.GetOperationId()
			return s.refundRejectedRenewal(ctx, op, token, accepted, &result)
		}
		if renewal.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED || renewal.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED {
			return s.checkpoint(ctx, op, token, "renew_resources", "provider_renewal", "awaiting_confirmation", "unknown", renewal.GetOperationId(), "DEPENDENCY_UNAVAILABLE", result)
		}
		result.FabricOperationID = renewal.GetOperationId()
		if err = s.checkpoint(ctx, op, token, "renew_resources", "provider_resume", "running", "confirmed", renewal.GetOperationId(), "", result); err != nil {
			return err
		}
	}

	if !result.ResumeConfirmed {
		resumeCmd := &api.MutateResourcesCommand{
			Context:       continuation(op, result.GrantID, "resume_resources"),
			WorkspaceId:   op.ResourceID,
			ResourceSetId: resourceSetID,
		}
		if err = s.beginStep(ctx, op, token, "resume_resources", 5, "fabric", "provider_resume", resumeCmd); err != nil {
			return err
		}
		resumedOp, resErr := s.Fabric.ResumeResources(ctx, resumeCmd)
		if resErr != nil {
			switch status.Code(resErr) {
			case codes.FailedPrecondition, codes.InvalidArgument, codes.NotFound:
				return s.checkpointOutcome(ctx, op, token, "resume_resources", "provider_resume", "needs_attention", "rejected", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", "OWNER_CAPABILITY_UNAVAILABLE", result, stepRetryDelay)
			default:
				return s.checkpoint(ctx, op, token, "resume_resources", "provider_resume", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
			}
		}
		if resumedOp.GetOperationId() != "" {
			result.ResumeOperationID = resumedOp.GetOperationId()
		}
		switch {
		case resumedOp.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED &&
			resumedOp.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED:
			result.ResumeConfirmed = true
			if err = s.checkpoint(ctx, op, token, "resume_resources", "access_enablement", "running", "confirmed", resumedOp.GetOperationId(), "", result); err != nil {
				return err
			}
		case resumedOp.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED &&
			resumedOp.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED:
			return s.checkpointOutcome(ctx, op, token, "resume_resources", "provider_resume", "needs_attention", "rejected", "rejected", resumedOp.GetOperationId(), "OWNER_CAPABILITY_UNAVAILABLE", "OWNER_CAPABILITY_UNAVAILABLE", result, stepRetryDelay)
		default:
			return s.checkpoint(ctx, op, token, "resume_resources", "provider_resume", "awaiting_confirmation", "unknown", resumedOp.GetOperationId(), "DEPENDENCY_UNAVAILABLE", result)
		}
	}

	if !result.ManagedKeyResumed {
		if ready, err := s.enableManagedKeyForRevival(ctx, op, token, &result); err != nil || !ready {
			return err
		}
	}

	return s.activateRevivedWorkspace(ctx, op, token, accepted, &result)
}

func (s *Service) enableManagedKeyForRevival(ctx context.Context, op ownerstore.Operation, token string, result *orderResult) (bool, error) {
	bindingID, unresolved, err := s.managedKeyBindingForCloseout(ctx, op.ResourceID)
	if err != nil {
		return false, s.checkpointOutcome(ctx, op, token, "enable_managed_key", "access_enablement", "needs_attention", "rejected", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", "KEY_BINDING_INVALID", *result, stepRetryDelay)
	}
	if unresolved {
		return false, s.checkpoint(ctx, op, token, "enable_managed_key", "access_enablement", "awaiting_confirmation", "unknown", "", "KEY_BINDING_UNRESOLVED", *result)
	}
	if bindingID == "" {
		result.ManagedKeyResumed = true
		return true, nil
	}
	if s.Gateway == nil {
		return false, s.checkpoint(ctx, op, token, "enable_managed_key", "access_enablement", "awaiting_confirmation", "unknown", bindingID, "DEPENDENCY_UNAVAILABLE", *result)
	}
	readCmd := &api.ManagedKeyLifecycleCommand{
		Context:      continuation(op, result.GrantID, "read_managed_key_lifecycle"),
		KeyBindingId: bindingID,
		WorkspaceId:  op.ResourceID,
	}
	if err = s.beginStep(ctx, op, token, "read_managed_key_lifecycle", 6, "gateway", "access_enablement", readCmd); err != nil {
		return false, err
	}
	observed, readErr := s.Gateway.ReadManagedKeyLifecycle(ctx, readCmd)
	if readErr != nil {
		outcome, code := managedKeyCloseoutFailure(readErr)
		state := "awaiting_confirmation"
		if outcome == lifecycleRejected {
			state = "needs_attention"
		}
		return false, s.checkpointOutcome(ctx, op, token, "read_managed_key_lifecycle", "access_enablement", state, outcome, outcome, bindingID, code, code, *result, stepRetryDelay)
	}
	if observed.GetKeyBindingId() != bindingID || observed.GetWorkspaceId() != op.ResourceID {
		return false, s.checkpoint(ctx, op, token, "read_managed_key_lifecycle", "access_enablement", "awaiting_confirmation", "unknown", bindingID, "KEY_LIFECYCLE_UNIDENTIFIED", *result)
	}
	if observed.GetState() == api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_REVOKED {
		return false, s.checkpointOutcome(ctx, op, token, "enable_managed_key", "access_enablement", "needs_attention", "rejected", "rejected", bindingID, "OWNER_CAPABILITY_UNAVAILABLE", "KEY_REVOKED", *result, stepRetryDelay)
	}
	if observed.GetState() != api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE {
		enableCmd := &api.ManagedKeyLifecycleCommand{
			Context:      continuation(op, result.GrantID, "enable_managed_key"),
			KeyBindingId: bindingID,
			WorkspaceId:  op.ResourceID,
		}
		if err = s.beginStep(ctx, op, token, "enable_managed_key", 7, "gateway", "access_enablement", enableCmd); err != nil {
			return false, err
		}
		rb, enableErr := s.Gateway.EnableManagedKey(ctx, enableCmd)
		if enableErr != nil {
			outcome, code := managedKeyCloseoutFailure(enableErr)
			state := "awaiting_confirmation"
			if outcome == lifecycleRejected {
				state = "needs_attention"
			}
			return false, s.checkpointOutcome(ctx, op, token, "enable_managed_key", "access_enablement", state, outcome, outcome, bindingID, code, code, *result, stepRetryDelay)
		}
		if rb.GetKeyBindingId() != bindingID || rb.GetWorkspaceId() != op.ResourceID ||
			rb.GetState() != api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE ||
			rb.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED {
			return false, s.checkpoint(ctx, op, token, "enable_managed_key", "access_enablement", "awaiting_confirmation", "unknown", bindingID, "KEY_LIFECYCLE_UNCONFIRMED", *result)
		}
	}
	readable, readKeyErr := s.Gateway.ReadManagedKey(ctx, &api.ManagedKeyReadCommand{
		Context:      continuation(op, result.GrantID, "verify_managed_key_readable"),
		KeyBindingId: bindingID,
		WorkspaceId:  op.ResourceID,
	})
	if readKeyErr != nil {
		outcome, code := managedKeyCloseoutFailure(readKeyErr)
		state := "awaiting_confirmation"
		if outcome == lifecycleRejected {
			state = "needs_attention"
		}
		return false, s.checkpointOutcome(ctx, op, token, "enable_managed_key", "access_enablement", state, outcome, outcome, bindingID, code, code, *result, stepRetryDelay)
	}
	if readable.GetKeyBindingId() != bindingID || readable.GetWorkspaceId() != op.ResourceID {
		return false, s.checkpoint(ctx, op, token, "enable_managed_key", "access_enablement", "awaiting_confirmation", "unknown", bindingID, "KEY_READBACK_UNIDENTIFIED", *result)
	}
	result.ManagedKeyResumed = true
	return true, s.checkpoint(ctx, op, token, "enable_managed_key", "activation", "running", "confirmed", bindingID, "", *result)
}

func (s *Service) activateRevivedWorkspace(ctx context.Context, op ownerstore.Operation, token string, accepted *api.QuoteAcceptance, result *orderResult) error {
	funding, err := result.paidFundingEvidence()
	if err != nil {
		return err
	}
	if err = validatePaidFundingEvidence(op, accepted, funding); err != nil {
		return err
	}
	quote, charge, receipt := accepted.GetQuote(), funding.GetWalletOperation(), funding.GetReceipt()
	if quote.GetPeriodMonths() <= 0 || quote.GetPricePolicyVersionId() == "" || quote.GetTotalUsdMicros() <= 0 {
		return status.Error(codes.DataLoss, "the accepted revive quote cannot define a confirmed paid period")
	}
	snapshot, err := protojson.Marshal(accepted)
	if err != nil {
		return status.Error(codes.Internal, "the accepted revive snapshot cannot be encoded")
	}
	periodID := derivedID("period-", op.ID)
	billingKey := "billing:" + op.ID
	raw, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "Workspace result cannot be encoded")
	}

	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()

	var subscriptionID, wsStatus, suspendReason string
	err = tx.QueryRowContext(ctx, `
		SELECT s.id, w.status, COALESCE(w.suspend_reason, '')
		FROM workspace.subscriptions s
		JOIN workspace.workspaces w ON w.id = s.workspace_id
		WHERE s.workspace_id = $1
		FOR UPDATE OF s, w`, op.ResourceID).Scan(&subscriptionID, &wsStatus, &suspendReason)
	if errors.Is(err, sql.ErrNoRows) {
		return status.Error(codes.FailedPrecondition, "the workspace this revival restores has no subscription")
	}
	if err != nil {
		return dbError(err)
	}
	// A revival restores the Workspace from the state its own accepted intent
	// named: a suspended Workspace resumes, and a hot-retained Workspace
	// reattaches its retained volume. Neither may restore a Workspace whose
	// Tenant suspended it.
	if wsStatus != "suspended" && wsStatus != "stopped_hot" {
		return status.Error(codes.FailedPrecondition, "workspace is no longer eligible to be activated from suspended state")
	}
	if suspendReason == lifecycleReasonTenantSuspended {
		return status.Error(codes.FailedPrecondition, "workspace is no longer eligible to be activated from suspended state")
	}

	periodStart := s.lifecycleNow().UTC()
	periodEnd := periodStart.AddDate(0, int(quote.GetPeriodMonths()), 0)
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.subscription_periods
		(id, subscription_id, quote_id, accepted_quote_snapshot, period_start, period_end,
		 billing_key, charge_wallet_operation_id, charge_receipt_id, provenance)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'quoted')
		ON CONFLICT DO NOTHING`,
		periodID, subscriptionID, quote.GetId(), snapshot, periodStart, periodEnd,
		billingKey, charge.GetId(), receipt.GetId()); err != nil {
		return dbError(err)
	}
	if err = validateStoredRenewedPeriod(ctx, tx, periodID, subscriptionID, billingKey, accepted, charge, receipt.GetId(), periodStart, periodEnd); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workspace.subscriptions SET
		current_period_start=$2, current_period_end=$3, last_charge_wallet_operation_id=$4,
		accepted_quote_id=$5, accepted_quote_snapshot=$6, current_price_policy_version_id=$7,
		current_monthly_usd_micros=$8, billing_anchor_day=$9, period_months=$10,
		version=version+1, updated_at=now()
		WHERE id=$1 AND workspace_id=$11`, subscriptionID, periodStart, periodEnd, charge.GetId(),
		quote.GetId(), snapshot, quote.GetPricePolicyVersionId(), quote.GetTotalUsdMicros(),
		int(periodStart.Day()), quote.GetPeriodMonths(), op.ResourceID); err != nil {
		return dbError(err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE workspace.workspaces
		SET status='active', suspend_reason='', suspended_by_tenant_operation_id='', stopped_at=NULL, hot_retention_deadline_at=NULL, version=version+1, updated_at=now()
		WHERE id=$1 AND status IN ('suspended','stopped_hot') AND suspend_reason <> $2`, op.ResourceID, lifecycleReasonTenantSuspended); err != nil {
		return dbError(err)
	}
	completed, err := tx.ExecContext(ctx, `UPDATE workspace.operations
		SET result=$3, status='succeeded', stage='succeeded', observation_result='confirmed', error_code=NULL, updated_at=now(), completed_at=now()
		WHERE id=$1 AND worker_lease_token=$2 AND worker_lease_until>now() AND status NOT IN ('succeeded','failed','cancelled')`,
		op.ID, token, raw)
	if err = fenced(completed, err); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(err)
	}
	return nil
}

func revivalEvidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	a, _, err := decodeOrder(op)
	if err != nil {
		return nil, err
	}
	return &api.OwnerCommitEvidence{
		Owner:                  api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId:            op.ID,
		ResourceId:             op.ResourceID,
		AcceptedInputDigest:    a.InputDigest,
		CommittedVersion:       1,
		AcceptedAt:             timestamppb.New(op.CreatedAt),
		AuthorizationContextId: a.AuthorizationContextID,
		ActorId:                op.ActorID,
		Scope:                  &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: op.TenantID}}},
		AcceptedAction:         api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVIVEWORKSPACE,
		AuthorizationResource:  workspaceResource(op.ResourceID),
		ContinuationResources:  []*api.AuthorizationResource{workspaceResource(op.ResourceID)},
	}, nil
}

func revivalOperation(o ownerstore.Operation) (*api.Operation, error) {
	stage, ok := api.OperationStageEnum_value["OPERATION_STAGE_ENUM_"+strings.ToUpper(o.Stage)]
	if !ok || stage == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace revival stage is invalid")
	}
	state, ok := api.OperationStatusEnum_value["OPERATION_STATUS_ENUM_"+strings.ToUpper(o.Status)]
	if !ok || state == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace revival status is invalid")
	}
	out := &api.Operation{
		OperationId: o.ID,
		Owner:       api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE,
		Kind:        api.OperationKindEnum_OPERATION_KIND_ENUM_REVIVE_WORKSPACE,
		ResourceId:  o.ResourceID,
		Status:      api.OperationStatusEnum(state),
		Stage:       api.OperationStageEnum(stage),
		RequestId:   o.RequestID,
		CreatedAt:   timestamppb.New(o.CreatedAt),
		UpdatedAt:   timestamppb.New(o.UpdatedAt),
	}
	if o.Observation != "" {
		observation, ok := api.OperationObservationResultEnum_value["OPERATION_OBSERVATION_RESULT_ENUM_"+strings.ToUpper(o.Observation)]
		if !ok || observation == 0 {
			return nil, status.Error(codes.Internal, "stored Workspace revival observation is invalid")
		}
		v := api.OperationObservationResultEnum(observation)
		out.ObservationResult = &v
	}
	if o.ErrorCode != "" {
		number, ok := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+strings.ToUpper(o.ErrorCode)]
		if !ok || number == 0 {
			return nil, status.Error(codes.Internal, "stored Workspace revival error is invalid")
		}
		code := api.ErrorCodeEnum(number)
		out.ErrorCode = &code
	}
	if !o.Terminal() {
		out.PollAfterSeconds = proto.Int32(5)
	}
	return out, nil
}

func (s *Service) failedRevival(ctx context.Context, op ownerstore.Operation, token, step, stage string, result orderResult, cause error) error {
	state, observation, code := revivalFailure(step, cause)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.checkpoint(writeCtx, op, token, step, stage, state, observation, "", code, result); err != nil {
		return err
	}
	return cause
}

func revivalFailure(step string, cause error) (state, observation, code string) {
	switch status.Code(cause) {
	case codes.FailedPrecondition:
		switch step {
		case "revivable_workspace", "read_resources":
			return "failed", "rejected", "WORKSPACE_NOT_READY"
		case "renew_resources":
			return "failed", "rejected", "OWNER_CAPABILITY_UNAVAILABLE"
		case "accept_quote":
			return "failed", "rejected", "QUOTE_MISMATCH"
		}
	case codes.AlreadyExists:
		return "failed", "rejected", "VERSION_CONFLICT"
	case codes.InvalidArgument, codes.NotFound:
		return "failed", "rejected", "QUOTE_MISMATCH"
	}
	return callFailure(step, cause)
}
