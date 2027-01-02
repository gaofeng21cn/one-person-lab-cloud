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

// renewalKind is this owner's operation kind for one accepted manual renewal.
// A renewal is its own accepted obligation: it continues the subscription a
// Workspace already owns, and it is authorized, charged and recorded under its
// own identity instead of under the launch that created the Workspace.
const renewalKind = "renew_workspace"

// renewalContinuationActions is the continuation surface of an accepted
// renew_workspace obligation: reading and accepting the renewal offer, charging
// it once, recording its receipt, observing the resources it renews and extending
// their prepaid period.
//
// It is exactly the group the identity owner grants for a renewal, so the two
// owners admit the same actions. It carries no provisioning write and no
// release: a renewal can neither create resources nor give up the ones it
// renews.
var renewalContinuationActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE,
}

var autoRenewalContinuationActions = append(append([]api.AuthorizationActionEnum(nil), renewalContinuationActions...), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEQUOTE)

const autoRenewalLeadWindow = 24 * time.Hour

// RenewWorkspace accepts one manual renewal of a paid Workspace.
//
// A renewal continues the subscription the Workspace already owns: it accepts
// the renewal offer the Catalog priced, charges the customer once, extends the
// prepaid period of the resources the Workspace already runs, and records the
// confirmed period the Workspace is now paid for.
//
// A renewal whose paid term has already ended is refused before any charge. The
// provider extends its prepaid deadline from its own expiry date, so a renewal
// bought after the term ended would charge the customer for a month the
// provider does not cover.
func (s *Service) RenewWorkspace(ctx context.Context, r *api.RenewWorkspaceRpcRequest) (*api.Operation, error) {
	c, b := r.GetContext(), r.GetBody()
	tid := c.GetScope().GetTenant().GetTenantId()
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	if tid == "" || b == nil || b.GetQuoteId() == "" || workspaceID == "" || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant, workspace, quote and idempotency key are required")
	}
	if err := s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}
	normalized, err := proto.MarshalOptions{Deterministic: true}.Marshal(b)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid Workspace renewal input")
	}
	idem := ownerstore.IdempotencyInput{ID: id("idem_"), TenantScope: tid, ActorScope: c.ActorId, OperationName: "renewWorkspace", IdempotencyKey: c.GetIdempotencyKey(), RequestSHA256: ownerstore.HashRequestBody(normalized), ResponseStatus: 202}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tid+"/"+c.ActorId+"/renewWorkspace/"+c.IdempotencyKey); err != nil {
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
		return renewalOperation(op)
	}
	readCall := proto.Clone(c).(*api.CallContext)
	readCall.AuthorizationContextId = ""
	quote, err := s.Catalog.ReadQuoteResourcePlan(ctx, &api.QuoteResourcePlanRequest{Context: readCall, QuoteId: b.GetQuoteId()})
	if err != nil {
		return nil, err
	}
	q := quote.GetQuote()
	if q.GetId() != b.GetQuoteId() || q.GetPurpose() != api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RENEW || q.GetStatus() != api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED ||
		q.GetExpiresAt() == nil || !q.GetExpiresAt().AsTime().After(s.lifecycleNow()) || quote.GetResourcePlan() == nil {
		return nil, status.Error(codes.FailedPrecondition, "an unexpired renewal quote with a frozen resource plan is required")
	}
	// The offer is priced for one Workspace. Renewing another one would buy a
	// month the price was never quoted for.
	if q.GetWorkspaceId() != workspaceID {
		return nil, status.Error(codes.FailedPrecondition, "the renewal quote is bound to another workspace")
	}
	mode := quote.GetResourcePlan().GetBillingMode()
	if mode != "PREPAID_MONTHLY" && mode != serverlessCeiling {
		return nil, status.Error(codes.FailedPrecondition, "only a paid Workspace can be renewed")
	}
	if mode == serverlessCeiling {
		if _, _, _, err = serverlessTerms(quote); err != nil {
			return nil, err
		}
	}
	// The owner's own confirmed facts decide whether a renewal may be charged at
	// all, before the offer is consumed and before any money moves.
	st, err := s.requireRenewableTerm(ctx, tid, workspaceID)
	if err != nil {
		return nil, err
	}
	var lockedEnd time.Time
	var lockedMode, lockedState string
	var snapshot []byte
	if err = tx.QueryRowContext(ctx, `SELECT s.current_period_end,COALESCE(s.billing_mode,'PREPAID_MONTHLY'),w.status,
		COALESCE(s.accepted_quote_snapshot,'{}'::jsonb) FROM workspace.workspaces w
		JOIN workspace.subscriptions s ON s.workspace_id=w.id WHERE w.id=$1 AND s.id=$2 FOR UPDATE OF w,s`,
		workspaceID, st.SubscriptionID).Scan(&lockedEnd, &lockedMode, &lockedState, &snapshot); err != nil {
		return nil, dbError(err)
	}
	if lockedMode != mode || lockedState != "active" || !lockedEnd.After(s.lifecycleNow()) {
		return nil, status.Error(codes.FailedPrecondition, "Workspace renewal no longer matches its confirmed paid term")
	}
	if mode == serverlessCeiling {
		current := &api.QuoteAcceptance{}
		if protojson.Unmarshal(snapshot, current) != nil || !sameServerlessPlacement(current.GetResourcePlan(), quote.GetResourcePlan()) {
			return nil, status.Error(codes.FailedPrecondition, "serverless renewal must continue the current placement")
		}
		if err = refuseServerlessConflict(ctx, tx, workspaceID, true); err != nil {
			return nil, err
		}
	}
	if err = s.validateRenewalPlanChangeState(ctx, tx, workspaceID, st.SubscriptionID, lockedEnd, q); err != nil {
		return nil, err
	}
	// Revalidate after the command lock and the quote read. A request queued
	// behind another transaction must not commit using a pre-lock permission.
	decisionRequest := &api.AuthorizationRequest{Scope: c.Scope, ActorId: c.ActorId, SessionId: c.SessionId, AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, Action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE, Resource: workspaceResource(workspaceID), RequestId: c.RequestId}
	decision, err := s.Identity.AuthorizeAction(ctx, decisionRequest)
	if err != nil {
		return nil, err
	}
	if err = owneridentity.ValidateDecision(decisionRequest, decision, time.Now()); err != nil || decision.GetAuthorizationContextId() == "" {
		return nil, status.Error(codes.PermissionDenied, "fresh Workspace authorization required")
	}
	oid := id("op_")
	material, _ := json.Marshal(struct {
		Request json.RawMessage `json:"request"`
		Quote   json.RawMessage `json:"quote"`
	}{wire(b), wire(quote)})
	accepted := acceptedOrder{Request: wire(b), Quote: wire(quote), AuthorizationContextID: decision.GetAuthorizationContextId(), InputDigest: "sha256:" + ownerstore.HashRequestBody(material)}
	raw, _ := json.Marshal(accepted)
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: oid, TenantID: tid, ActorID: c.ActorId, Kind: renewalKind, ResourceID: workspaceID, Stage: "quote_binding", RequestID: c.RequestId, AcceptedInput: raw})
	if err != nil {
		return nil, dbError(err)
	}
	// Two live renewals of one Workspace would charge the customer twice for one
	// month, and the second month would not be delivered. The renewal that is
	// already running is the one that owns this Workspace's subscription.
	if err = s.refuseConcurrentRenewal(ctx, tx, workspaceID, oid); err != nil {
		return nil, err
	}
	// PostgreSQL now() is transaction-start time, which precedes the fresh
	// post-lock decision. Record the actual acceptance instant for grant proof.
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations SET created_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 RETURNING created_at,updated_at`, oid).Scan(&op.CreatedAt, &op.UpdatedAt); err != nil {
		return nil, dbError(err)
	}
	idem.ResourceID = workspaceID
	idem.OperationID = oid
	acceptedOperation, err := renewalOperation(op)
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
	s.notifyOperationEnqueued(ctx, oid)
	// The durable order precedes every cross-owner side effect. A lost response
	// leaves the original renewal recoverable, never a second charge.
	_ = s.Resume(ctx, oid)
	op, err = s.Store.ReadOperation(ctx, oid)
	if err != nil {
		return nil, dbError(err)
	}
	return renewalOperation(op)
}

// refuseConcurrentRenewal refuses a renewal while another renewal of the same
// Workspace is still open. Two live renewals would charge the customer twice
// for one month, and only one of them could advance the subscription.
func (s *Service) refuseConcurrentRenewal(ctx context.Context, tx *sql.Tx, workspaceID, operationID string) error {
	var existing string
	err := tx.QueryRowContext(ctx, `SELECT id FROM workspace.operations WHERE resource_id=$1 AND kind='renew_workspace'
		AND status IN ('accepted','running','awaiting_confirmation') AND id<>$2
		ORDER BY created_at DESC,id DESC LIMIT 1`, workspaceID, operationID).Scan(&existing)
	if err == nil {
		return status.Error(codes.FailedPrecondition, "another renewal of this workspace is already running")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dbError(err)
	}
	return nil
}

// requireRenewableTerm refuses a renewal this owner cannot deliver. It reads the
// owner's own confirmed facts: a Workspace that has no confirmed paid term, whose
// term has already ended, that is not active, or whose resources are gone is not
// renewable.
//
// A renewal whose paid term has ended is refused here, before any charge: the
// provider extends its prepaid deadline from its own expiry date, so a renewal
// bought after the term ended would charge the customer for a month the
// provider does not cover.
func (s *Service) requireRenewableTerm(ctx context.Context, tenant, workspaceID string) (workspaceStanding, error) {
	st, err := s.readWorkspaceStanding(ctx, workspaceID)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return st, status.Error(codes.NotFound, "workspace not found")
		}
		return st, err
	}
	if st.TenantID != tenant {
		return st, status.Error(codes.PermissionDenied, "workspace belongs to another tenant")
	}
	if st.SubscriptionID == "" || !st.PeriodConfirmed {
		return st, status.Error(codes.FailedPrecondition, "only a workspace with a confirmed paid term can be renewed")
	}
	if st.expiredTerm(s.lifecycleNow()) {
		return st, status.Error(codes.FailedPrecondition, "the paid term of this workspace has ended; the renewal is refused before any charge")
	}
	if st.Status != "active" {
		return st, status.Error(codes.FailedPrecondition, "only an active workspace can be renewed")
	}
	if st.ResourceSetID == "" {
		return st, status.Error(codes.FailedPrecondition, "the workspace has no confirmed resource set to renew")
	}
	return st, nil
}

// resumeRenewal continues one committed renewal under its own worker lease.
//
// The order of the steps is the order of the money and of the delivery: the
// offer is accepted, the resources that would be renewed are observed, the
// customer is charged once, the provider extends the prepaid deadline, and only
// then is the new paid period recorded. A renewal that cannot deliver is
// refused before the charge, never after it.
func (s *Service) resumeRenewal(ctx context.Context, operationID string) error {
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
	if !a.AutoRenewal {
		if protojson.Unmarshal(a.Quote, offer) != nil || offer.GetQuote().GetId() == "" || offer.GetResourcePlan() == nil {
			return status.Error(codes.DataLoss, "stored Workspace renewal quote is invalid")
		}
	}
	// The renewal is its own accepted obligation, so it asks the identity owner
	// for its own grant instead of reusing the launch's grant.
	if result.GrantID == "" {
		e, err := renewalEvidence(op)
		if err != nil {
			return err
		}
		allowedActions := renewalContinuationActions
		request := &api.AcceptedOperationGrantRequest{AuthorizationContextId: a.AuthorizationContextID, OwnerCommitEvidence: e, AllowedActions: allowedActions}
		if offer.GetResourcePlan().GetBillingMode() == serverlessCeiling {
			request.AllowedActions = append(append([]api.AuthorizationActionEnum(nil), renewalContinuationActions...),
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY)
		}
		if a.AutoRenewal {
			allowedActions = autoRenewalContinuationActions
			request.AllowedActions = allowedActions
			request.RenewalConsentId = proto.String(a.RenewalConsentID)
			request.SubscriptionPeriodId = proto.String(a.SubscriptionPeriodID)
		}
		if err = s.beginStep(ctx, op, token, "grant", 0, "identity", "identity_verification", request); err != nil {
			return err
		}
		grant, err := s.Identity.IssueAcceptedOperationGrant(ctx, request)
		if err != nil {
			if a.AutoRenewal && status.Code(err) == codes.PermissionDenied {
				return s.checkpoint(ctx, op, token, "grant", "identity_verification", "failed", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", result)
			}
			return s.failedRenewal(ctx, op, token, "grant", "identity_verification", result, err)
		}
		if grant.GetId() == "" || grant.GetAcceptedOperationId() != op.ID || grant.GetResourceId() != op.ResourceID || grant.GetAcceptedOperationOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE || grant.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE || grant.GetActorId() != op.ActorID || !proto.Equal(grant.GetScope(), e.Scope) {
			return s.failedRenewal(ctx, op, token, "grant", "identity_verification", result, status.Error(codes.DataLoss, "accepted grant does not identify the Workspace renewal"))
		}
		result.GrantID = grant.Id
		if err = s.checkpoint(ctx, op, token, "grant", "quote_binding", "running", "confirmed", grant.Id, "", result); err != nil {
			return err
		}
	}
	if a.AutoRenewal {
		if len(result.AutoQuote) == 0 && len(result.Acceptance) == 0 {
			if _, err = s.requireRenewableTerm(ctx, op.TenantID, op.ResourceID); err != nil {
				return s.failedRenewal(ctx, op, token, "renewable_term", "quote_binding", result, err)
			}
			var liveMode, liveConsent sql.NullString
			var lockedEnd time.Time
			if err = s.Store.DB().QueryRowContext(ctx, `SELECT renewal_mode, renewal_consent_id, current_period_end FROM workspace.subscriptions WHERE id=$1 AND workspace_id=$2`, a.SubscriptionID, op.ResourceID).Scan(&liveMode, &liveConsent, &lockedEnd); err != nil {
				return dbError(err)
			}
			if liveMode.String != "automatic" || liveConsent.String != a.RenewalConsentID {
				return s.checkpoint(ctx, op, token, "create_quote", "quote_binding", "failed", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", result)
			}
			if s.CatalogProduct == nil {
				return s.checkpoint(ctx, op, token, "create_quote", "quote_binding", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
			}
			quoteReq := &api.CreateQuoteRpcRequest{
				Context: continuation(op, result.GrantID, "create_quote"),
				Body: &api.QuoteRequest{
					Purpose:       api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RENEW,
					WorkspaceId:   proto.String(op.ResourceID),
					ComputePlanId: a.ComputePlanID,
					StoragePlanId: a.StoragePlanID,
					PeriodMonths:  a.PeriodMonths,
				},
			}
			if err = s.validateRenewalPlanChangeState(ctx, s.Store.DB(), op.ResourceID, a.SubscriptionID, lockedEnd, &api.Quote{}); err != nil {
				return s.failedRenewal(ctx, op, token, "renewable_term", "quote_binding", result, err)
			}
			if err = s.beginStep(ctx, op, token, "create_quote", 1, "resource_catalog", "quote_binding", quoteReq); err != nil {
				return err
			}
			created, quoteErr := s.CatalogProduct.CreateQuote(ctx, quoteReq)
			if quoteErr != nil {
				return s.failedRenewal(ctx, op, token, "create_quote", "quote_binding", result, quoteErr)
			}
			readPlanCall := continuation(op, result.GrantID, "read_quote_plan")
			planResp, planErr := s.Catalog.ReadQuoteResourcePlan(ctx, &api.QuoteResourcePlanRequest{Context: readPlanCall, QuoteId: created.GetId()})
			if planErr != nil {
				return s.failedRenewal(ctx, op, token, "create_quote", "quote_binding", result, planErr)
			}
			if planResp.GetQuote().GetId() != created.GetId() || planResp.GetQuote().GetPurpose() != api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RENEW ||
				planResp.GetQuote().GetWorkspaceId() != op.ResourceID || planResp.GetResourcePlan().GetBillingMode() != "PREPAID_MONTHLY" {
				return s.failedRenewal(ctx, op, token, "create_quote", "quote_binding", result, status.Error(codes.DataLoss, "Catalog automatic renewal quote mismatch"))
			}
			result.AutoQuote = wire(planResp)
			if err = s.checkpoint(ctx, op, token, "create_quote", "quote_binding", "running", "confirmed", created.GetId(), "", result); err != nil {
				return err
			}
		}
		if protojson.Unmarshal(result.AutoQuote, offer) != nil || offer.GetQuote().GetId() == "" || offer.GetResourcePlan() == nil {
			return status.Error(codes.DataLoss, "stored automatic renewal quote is invalid")
		}
	}
	accepted := &api.QuoteAcceptance{}
	if len(result.Acceptance) == 0 {
		// The owner's own facts are re-read at the write boundary: a term that
		// ended while the renewal waited is refused before the offer is consumed.
		if _, err = s.requireRenewableTerm(ctx, op.TenantID, op.ResourceID); err != nil {
			return s.failedRenewal(ctx, op, token, "renewable_term", "quote_binding", result, err)
		}
		request := &api.AcceptQuoteRequest{Context: continuation(op, result.GrantID, "accept_quote"), QuoteId: offer.Quote.Id, WorkspaceId: op.ResourceID, ObligationId: op.ID}
		if err = s.beginStep(ctx, op, token, "accept_quote", 1, "resource_catalog", "quote_binding", request); err != nil {
			return err
		}
		accepted, err = s.Catalog.AcceptQuote(ctx, request)
		if err != nil {
			return s.failedRenewal(ctx, op, token, "accept_quote", "quote_binding", result, err)
		}
		if err = validateAcceptance(op, offer, accepted); err != nil {
			return s.failedRenewal(ctx, op, token, "accept_quote", "quote_binding", result, err)
		}
		result.Acceptance = wire(accepted)
		if err = s.checkpoint(ctx, op, token, "accept_quote", "resource_preflight", "running", "confirmed", accepted.AcceptanceId, "", result); err != nil {
			return err
		}
	} else if protojson.Unmarshal(result.Acceptance, accepted) != nil {
		return status.Error(codes.DataLoss, "stored Workspace renewal acceptance is invalid")
	}
	if err = validateAcceptance(op, offer, accepted); err != nil {
		return err
	}
	// If provider renewal was already terminally rejected on an earlier attempt,
	// finish only the bounded refund and never re-call Fabric or funding.
	if result.RenewalRejectionReference != "" {
		return s.refundRejectedRenewal(ctx, op, token, accepted, &result)
	}
	serverless := accepted.GetResourcePlan().GetBillingMode() == serverlessCeiling
	st, err := s.requireRenewableTerm(ctx, op.TenantID, op.ResourceID)
	if serverless && len(result.WalletDebitCommand) != 0 && len(result.Acceptance) != 0 && err != nil && st.expiredTerm(s.lifecycleNow()) &&
		st.TenantID == op.TenantID && st.Status == "active" && st.ResourceSetID != "" {
		// A dispatched debit is a durable obligation. The expiry sweep leaves
		// this operation's resource set in place while its payment is reconciled.
		err = nil
	}
	if err != nil {
		return s.failedRenewal(ctx, op, token, "renewable_term", "resource_preflight", result, err)
	}
	// The renewed period continues the confirmed paid-through: the customer keeps
	// the days it already paid for and receives a full month on top of them.
	anchor := st.PeriodEnd.Time.UTC()
	if !anchor.After(s.lifecycleNow()) && (!serverless || len(result.WalletDebitCommand) == 0) {
		return s.failedRenewal(ctx, op, token, "renewable_term", "resource_preflight", result, status.Error(codes.FailedPrecondition, "the paid term of this workspace has ended; the renewal is refused before any charge"))
	}
	// A second renewal of the same paid month would charge the customer twice
	// for one month, so a period this subscription already confirmed is refused
	// before any charge.
	if err = s.refuseRepeatedPeriod(ctx, st.SubscriptionID, anchor); err != nil {
		return s.failedRenewal(ctx, op, token, "renewable_term", "resource_preflight", result, err)
	}
	if err = s.validateRenewalPlanChangeState(ctx, s.Store.DB(), op.ResourceID, st.SubscriptionID, anchor, accepted.GetQuote()); err != nil {
		return s.failedRenewal(ctx, op, token, "renewable_term", "resource_preflight", result, err)
	}
	request := &api.ResourceReadbackRequest{Context: continuation(op, result.GrantID, "read_resources"), ResourceSetId: st.ResourceSetID, WorkspaceId: op.ResourceID}
	if err = s.beginStep(ctx, op, token, "read_resources", 2, "fabric", "resource_preflight", request); err != nil {
		return err
	}
	readback, err := s.Fabric.ReadResources(ctx, request)
	if err != nil {
		return s.failedRenewal(ctx, op, token, "read_resources", "resource_preflight", result, err)
	}
	if readback.GetResourceSetId() != st.ResourceSetID || readback.GetWorkspaceId() != op.ResourceID {
		return s.failedRenewal(ctx, op, token, "read_resources", "resource_preflight", result, status.Error(codes.DataLoss, "Fabric readback does not identify the renewed resources"))
	}
	switch readback.GetOutcome() {
	case api.Observation_OBSERVATION_CONFIRMED:
		if readback.GetAbsenceConfirmed() {
			return s.failedRenewal(ctx, op, token, "read_resources", "resource_preflight", result, status.Error(codes.FailedPrecondition, "the resources of this workspace are gone; the renewal is refused before any charge"))
		}
	case api.Observation_OBSERVATION_REJECTED:
		return s.failedRenewal(ctx, op, token, "read_resources", "resource_preflight", result, status.Error(codes.FailedPrecondition, "the resources of this workspace are not confirmed; the renewal is refused before any charge"))
	default:
		// An unanswered provider read proves nothing about the resources. The
		// renewal waits for the answer instead of charging for a renewal it
		// cannot confirm.
		return s.checkpoint(ctx, op, token, "read_resources", "resource_preflight", "awaiting_confirmation", "unknown", st.ResourceSetID, "DEPENDENCY_UNAVAILABLE", result)
	}
	result.ResourceSetID = st.ResourceSetID
	if serverless {
		if err = s.serverlessPreflight(ctx, op, token, accepted, st.ResourceSetID, "renew", &result); err != nil {
			return err
		}
	}
	// The charge is the customer's money, so it happens exactly once for this
	// obligation and only after the renewal is known to be deliverable.
	receiptID, fundingRefused, err := s.fundingEvidence(ctx, op, token, accepted, &result)
	if err != nil {
		return err
	}
	if fundingRefused {
		// The funding owner explicitly refused this renewal, so no resource may
		// be renewed for it. The recorded refusal is the operation's outcome.
		return nil
	}
	if receiptID == "" {
		return nil
	}
	if serverless {
		// The on-demand resource set has no prepaid provider end date. Its
		// confirmed placement continues while Workspace extends entitlement.
		return s.activateRenewedPeriod(ctx, op, token, accepted, &result, anchor)
	}
	renewalRequest := &api.RenewResourcesCommand{
		Context:                  continuation(op, result.GrantID, "renew_resources"),
		WorkspaceId:              op.ResourceID,
		ResourceSetId:            st.ResourceSetID,
		SubscriptionPeriodId:     derivedID("period-", op.ID),
		PrepaidMonths:            int32(accepted.GetQuote().GetPeriodMonths()),
		ConfirmedChargeReceiptId: receiptID,
		ObligationId:             op.ID,
	}
	if err = s.beginStep(ctx, op, token, "renew_resources", 4, "fabric", "provider_renewal", renewalRequest); err != nil {
		return err
	}
	renewal, err := s.Fabric.RenewResources(ctx, renewalRequest)
	if err != nil {
		switch code := status.Code(err); code {
		case codes.FailedPrecondition, codes.InvalidArgument, codes.NotFound, codes.AlreadyExists:
			result.RenewalRejectionReference = op.ID + ":fabric_rejected:" + code.String()
			return s.refundRejectedRenewal(ctx, op, token, accepted, &result)
		default:
			// Transient or unknown Fabric error: never refund, wait and retry the same renewal.
			return s.failedRenewal(ctx, op, token, "renew_resources", "provider_renewal", result, err)
		}
	}
	if renewal.GetOperationId() == "" || renewal.GetOwner() != api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC || renewal.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RENEW || renewal.GetResourceId() != st.ResourceSetID {
		return s.failedRenewal(ctx, op, token, "renew_resources", "provider_renewal", result, status.Error(codes.DataLoss, "Fabric returned a different renewal operation"))
	}
	result.FabricOperationID = renewal.GetOperationId()
	if renewal.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED &&
		renewal.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED {
		result.RenewalRejectionReference = renewal.GetOperationId()
		return s.refundRejectedRenewal(ctx, op, token, accepted, &result)
	}
	if renewal.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED || renewal.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED {
		// The provider has not confirmed the extension yet. The renewal waits and
		// is retried against the same resources and the same keys, so a pending
		// provider never buys a second month and never triggers a premature refund.
		return s.checkpoint(ctx, op, token, "renew_resources", "provider_renewal", "awaiting_confirmation", "unknown", renewal.GetOperationId(), "DEPENDENCY_UNAVAILABLE", result)
	}
	return s.activateRenewedPeriod(ctx, op, token, accepted, &result, anchor)
}

// refundRejectedRenewal issues at most one bounded wallet refund for a paid
// renewal whose provider mutation was terminally rejected by Fabric. Unknown or
// pending Fabric states never reach this path.
func (s *Service) refundRejectedRenewal(ctx context.Context, op ownerstore.Operation, token string, accepted *api.QuoteAcceptance, result *orderResult) error {
	if localNoCharge(accepted) {
		return s.checkpointOutcome(ctx, op, token, "renew_resources", "provider_renewal", "failed", "rejected", "rejected", result.RenewalRejectionReference, "OWNER_CAPABILITY_UNAVAILABLE", "OWNER_CAPABILITY_UNAVAILABLE", *result, stepRetryDelay)
	}
	charge, hasCharge, err := readWalletCharge(op, accepted, result)
	if err != nil {
		return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, err)
	}
	if !hasCharge || charge.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED {
		return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, status.Error(codes.DataLoss, "rejected renewal has no confirmed original charge to refund"))
	}
	if strings.TrimSpace(accepted.GetQuote().GetRefundPolicyVersionId()) == "" {
		return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, status.Error(codes.DataLoss, "renewal quote has no refund policy version"))
	}
	if s.Gateway == nil {
		return s.checkpoint(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "awaiting_confirmation", "unknown", result.RenewalRejectionReference, "DEPENDENCY_UNAVAILABLE", *result)
	}
	command := &api.WalletRefundCommand{
		Context:                            continuation(op, result.GrantID, "refund_renewal_failure"),
		WorkspaceId:                        op.ResourceID,
		OriginalWalletOperationId:          charge.GetId(),
		AmountUsdMicros:                    charge.GetAmountUsdMicros(),
		RefundPolicyVersionId:              accepted.GetQuote().GetRefundPolicyVersionId(),
		ConfirmedRenewalRejectionReference: result.RenewalRejectionReference,
		SubscriptionPeriodId:               derivedID("period-", op.ID),
	}
	var refunded *api.WalletOperation
	if len(result.WalletRefund) > 0 {
		stored := &api.WalletOperation{}
		if protojson.Unmarshal(result.WalletRefund, stored) != nil || validateWalletRefund(op, charge.GetId(), charge.GetAmountUsdMicros(), stored) != nil {
			return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, status.Error(codes.DataLoss, "stored renewal failure refund is invalid"))
		}
		if len(result.RefundCommand) > 0 {
			original := &api.WalletRefundCommand{}
			if protojson.Unmarshal(result.RefundCommand, original) != nil || !proto.Equal(original, command) {
				return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, status.Error(codes.DataLoss, "stored renewal refund command differs from its original execution"))
			}
		}
		refunded = stored
		if !walletRefundSettled(stored.GetStatus()) {
			if err = s.beginStep(ctx, op, token, "refund_renewal_failure", 5, "gateway", "refund_original_charge", command); err != nil {
				return err
			}
			observed, readErr := s.Gateway.ReadWalletAction(ctx, &api.WalletReadbackRequest{Context: continuation(op, result.GrantID, "read_refund_renewal_failure"), OriginalIdempotencyKey: command.GetContext().GetIdempotencyKey()})
			if readErr != nil {
				return s.checkpoint(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			if err = validateWalletRefund(op, charge.GetId(), charge.GetAmountUsdMicros(), observed); err != nil {
				return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, err)
			}
			refunded = observed
			result.WalletRefund = wire(observed)
		}
	} else {
		previouslyDispatched := len(result.RefundCommand) > 0
		if previouslyDispatched {
			original := &api.WalletRefundCommand{}
			if protojson.Unmarshal(result.RefundCommand, original) != nil || !proto.Equal(original, command) {
				return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, status.Error(codes.DataLoss, "stored renewal refund command differs from its original execution"))
			}
		}
		result.RefundCommand = wire(command)
		if err = s.beginStep(ctx, op, token, "refund_renewal_failure", 5, "gateway", "refund_original_charge", command); err != nil {
			return err
		}
		// Persist RenewalRejectionReference and RefundCommand before contacting Gateway
		// so a lost response retries via ReadWalletAction and never re-calls Fabric.
		if err = s.checkpoint(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "running", "unknown", "", "", *result); err != nil {
			return err
		}
		if previouslyDispatched {
			observed, readErr := s.Gateway.ReadWalletAction(ctx, &api.WalletReadbackRequest{Context: continuation(op, result.GrantID, "read_refund_renewal_failure"), OriginalIdempotencyKey: command.GetContext().GetIdempotencyKey()})
			if readErr == nil {
				refunded = observed
			} else if status.Code(readErr) != codes.NotFound {
				return s.checkpoint(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
		}
		if refunded == nil {
			ans, refundErr := s.Gateway.Refund(ctx, command)
			if refundErr != nil {
				if !walletReadCanRecover(refundErr) {
					return s.checkpointOutcome(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "needs_attention", "rejected", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", "OWNER_CAPABILITY_UNAVAILABLE", *result, stepRetryDelay)
				}
				observed, readErr := s.Gateway.ReadWalletAction(ctx, &api.WalletReadbackRequest{Context: continuation(op, result.GrantID, "read_refund_renewal_failure"), OriginalIdempotencyKey: command.GetContext().GetIdempotencyKey()})
				if readErr != nil {
					return s.checkpoint(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
				}
				ans = observed
			}
			refunded = ans
		}
		if err = validateWalletRefund(op, charge.GetId(), charge.GetAmountUsdMicros(), refunded); err != nil {
			return s.failedRenewal(ctx, op, token, "refund_renewal_failure", "refund_original_charge", *result, err)
		}
		result.WalletRefund = wire(refunded)
	}
	switch refunded.GetStatus() {
	case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED:
		result.RefundReceiptID = refunded.GetReceiptId()
		return s.checkpointOutcome(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "failed", "rejected", "confirmed", refunded.GetId(), "OWNER_CAPABILITY_UNAVAILABLE", "", *result, stepRetryDelay)
	case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REJECTED:
		code := "OWNER_CAPABILITY_UNAVAILABLE"
		if validErrorCode(refunded.GetErrorCode()) {
			code = errorCodeText(refunded.GetErrorCode())
		}
		return s.checkpointOutcome(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "needs_attention", "rejected", "rejected", refunded.GetId(), code, code, *result, stepRetryDelay)
	default:
		return s.checkpoint(ctx, op, token, "refund_renewal_failure", "refund_original_charge", "awaiting_confirmation", "unknown", refunded.GetId(), "DEPENDENCY_UNAVAILABLE", *result)
	}
}

// refuseRepeatedPeriod refuses a renewal of a paid period this subscription has
// already confirmed. Two renewals of one month would charge the customer twice
// for one month, so the second one is refused before the charge.
func (s *Service) refuseRepeatedPeriod(ctx context.Context, subscriptionID string, periodStart time.Time) error {
	if subscriptionID == "" || periodStart.IsZero() {
		return status.Error(codes.FailedPrecondition, "the renewed paid period cannot be identified")
	}
	var existing string
	err := s.Store.DB().QueryRowContext(ctx, `SELECT id FROM workspace.subscription_periods WHERE subscription_id=$1 AND period_start=$2 LIMIT 1`, subscriptionID, periodStart).Scan(&existing)
	if err == nil {
		return status.Error(codes.AlreadyExists, "this workspace was already renewed for this paid period")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dbError(err)
	}
	return nil
}

// activateRenewedPeriod records the renewed paid period: the confirmed period
// of this renewal, the subscription that now carries it, and the terminal
// confirmed state of the renewal operation.
//
// The renewed period is anchored on the confirmed paid-through, not on the
// moment of the renewal: the customer keeps the days it already paid for and
// receives a full month on top of them. The Catalog prices the offer as a
// month of the Workspace's own plan pair and leaves the placement of that
// month to the owner of the subscription.
//
// Every write is one owner transaction, so a reader never observes a renewed
// period without the confirmed charge that paid for it, and a replay of the same
// renewal never inserts a second entitlement.
func (s *Service) activateRenewedPeriod(ctx context.Context, op ownerstore.Operation, token string, accepted *api.QuoteAcceptance, result *orderResult, anchor time.Time) error {
	funding, err := result.paidFundingEvidence()
	if err != nil {
		return err
	}
	if err = validatePaidFundingEvidence(op, accepted, funding); err != nil {
		return err
	}
	quote, charge, receipt := accepted.GetQuote(), funding.GetWalletOperation(), funding.GetReceipt()
	mode := accepted.GetResourcePlan().GetBillingMode()
	monthly := quote.GetTotalUsdMicros()
	var days, daily any
	if mode == serverlessCeiling {
		d, rate, reference, err := serverlessTerms(accepted)
		if err != nil {
			return err
		}
		days, daily, monthly = d, rate, reference
	}
	if (quote.GetPeriodMonths() <= 0 && mode != serverlessCeiling) || quote.GetPricePolicyVersionId() == "" || quote.GetTotalUsdMicros() <= 0 {
		return status.Error(codes.DataLoss, "the accepted renewal quote cannot define a confirmed paid period")
	}
	snapshot, err := protojson.Marshal(accepted)
	if err != nil {
		return status.Error(codes.Internal, "the accepted renewal snapshot cannot be encoded")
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
	// The subscription this renewal continues is locked, so two renewals cannot
	// advance the same paid period at once.
	var subscriptionID string
	var currentStart, currentEnd time.Time
	err = tx.QueryRowContext(ctx, `SELECT id,current_period_start,current_period_end FROM workspace.subscriptions WHERE workspace_id=$1 FOR UPDATE`, op.ResourceID).Scan(&subscriptionID, &currentStart, &currentEnd)
	if errors.Is(err, sql.ErrNoRows) {
		return status.Error(codes.FailedPrecondition, "the workspace this renewal continues has no subscription")
	}
	if err != nil {
		return dbError(err)
	}
	// The anchor is the confirmed paid-through. It is re-read under the lock, so
	// a renewal that another renewal already advanced is refused instead of
	// buying a second month.
	if !currentEnd.UTC().Equal(anchor) {
		return status.Error(codes.FailedPrecondition, "another renewal already advanced this subscription")
	}
	periodStart, periodEnd := anchor, periodEndForQuote(anchor, quote, mode == serverlessCeiling)
	// The confirmed period is append-only history. A replay with the same
	// original identities inserts nothing, and the readback below still has to
	// equal this renewal's exact charge receipt.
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
	// The subscription now carries the renewed period and the price it was
	// bought at. The Workspace itself keeps running: a renewal changes what the
	// customer is paid for, not whether the Workspace is served.
	updated, err := tx.ExecContext(ctx, `UPDATE workspace.subscriptions SET
		current_period_start=$2, current_period_end=$3, last_charge_wallet_operation_id=$4,
		accepted_quote_id=$5, accepted_quote_snapshot=$6, current_price_policy_version_id=$7,
		current_monthly_usd_micros=$8, billing_anchor_day=$9, period_months=$10,
		period_days=$12,daily_usd_micros=$13,billing_mode=NULLIF($14,''),version=version+1, updated_at=now()
		WHERE id=$1 AND workspace_id=$11`, subscriptionID, periodStart, periodEnd, charge.GetId(),
		quote.GetId(), snapshot, quote.GetPricePolicyVersionId(), monthly,
		int(periodStart.Day()), quote.GetPeriodMonths(), op.ResourceID, days, daily, mode)
	if err != nil {
		return dbError(err)
	}
	if changed, err := updated.RowsAffected(); err != nil {
		return dbError(err)
	} else if changed != 1 {
		return status.Error(codes.Aborted, "the subscription this renewal advances is not the one it continues")
	}
	if mode == serverlessCeiling {
		if err = updateServerlessWorkspaceTerms(ctx, tx, op.ResourceID, accepted, result.FabricTargetID); err != nil {
			return err
		}
	}
	completed, err := tx.ExecContext(ctx, `UPDATE workspace.operations SET result=$3,status='succeeded',stage='succeeded',observation_result='confirmed',error_code=NULL,updated_at=now(),completed_at=now()
		WHERE id=$1 AND worker_lease_token=$2 AND worker_lease_until>now() AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token, raw)
	if err = fenced(completed, err); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(err)
	}
	return nil
}

// validateStoredRenewedPeriod reads the confirmed period of one renewal and
// refuses a row that does not name the exact original charge receipt, the exact
// accepted offer and the exact renewed window. The period row is append-only,
// so a mismatch is a defect to surface, not a value to repair.
func validateStoredRenewedPeriod(ctx context.Context, tx *sql.Tx, periodID, subscriptionID, billingKey string, accepted *api.QuoteAcceptance, charge *api.WalletOperation, receiptID string, periodStart, periodEnd time.Time) error {
	var storedID, storedSubscription, quoteID, storedBillingKey, chargeOpID, storedReceipt, provenance string
	var snapshot []byte
	var storedStart, storedEnd time.Time
	err := tx.QueryRowContext(ctx, `SELECT id, subscription_id, quote_id, accepted_quote_snapshot, period_start, period_end,
		billing_key, charge_wallet_operation_id, charge_receipt_id, provenance
		FROM workspace.subscription_periods WHERE id=$1`, periodID).
		Scan(&storedID, &storedSubscription, &quoteID, &snapshot, &storedStart, &storedEnd, &storedBillingKey, &chargeOpID, &storedReceipt, &provenance)
	if err != nil {
		return dbError(err)
	}
	readback := &api.QuoteAcceptance{}
	if protojson.Unmarshal(snapshot, readback) != nil || !proto.Equal(readback, accepted) {
		return status.Error(codes.DataLoss, "the stored renewed period is not this renewal's accepted quote")
	}
	if storedID != periodID || storedSubscription != subscriptionID || quoteID != accepted.GetQuote().GetId() || storedBillingKey != billingKey ||
		chargeOpID != charge.GetId() || storedReceipt != receiptID || provenance != "quoted" ||
		!storedStart.UTC().Equal(periodStart.UTC()) || !storedEnd.UTC().Equal(periodEnd.UTC()) {
		return status.Error(codes.DataLoss, "the stored renewed period differs from this renewal's confirmed charge receipt")
	}
	return nil
}

// renewalEvidence is the commit evidence of one accepted renewal. A renewal is
// its own accepted obligation: it continues one Workspace's subscription and it
// names the renewal action, so the grant it asks for carries exactly the
// renewal surface. Scheduled automatic renewals freeze ConsentAcceptedAt (from
// clock_timestamp() at consent commit) so ReadOwnerCommit matches weeks later.
func renewalEvidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	a, _, err := decodeOrder(op)
	if err != nil {
		return nil, err
	}
	acceptedAt := op.CreatedAt.UTC()
	if a.ConsentAcceptedAt != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, a.ConsentAcceptedAt)
		if parseErr != nil {
			return nil, status.Error(codes.DataLoss, "stored automatic renewal consent timestamp is invalid")
		}
		acceptedAt = parsed.UTC()
	}
	cont := []*api.AuthorizationResource{workspaceResource(op.ResourceID)}
	if a.SubscriptionID != "" {
		cont = append(cont, &api.AuthorizationResource{
			Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_SUBSCRIPTION,
			Id:   proto.String(a.SubscriptionID),
		})
	}
	return &api.OwnerCommitEvidence{
		Owner:                  api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId:            op.ID,
		ResourceId:             op.ResourceID,
		AcceptedInputDigest:    a.InputDigest,
		CommittedVersion:       1,
		AcceptedAt:             timestamppb.New(acceptedAt),
		AuthorizationContextId: a.AuthorizationContextID,
		ActorId:                op.ActorID,
		Scope:                  &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: op.TenantID}}},
		AcceptedAction:         api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE,
		AuthorizationResource:  workspaceResource(op.ResourceID),
		ContinuationResources:  cont,
	}, nil
}

// sweepAutoRenewals discovers active prepaid Workspaces within the renewal lead
// window that hold durable automatic-renewal consent and no competing PlanChange
// or committed period obligation, creating at most one renew_workspace operation
// per target billing period.
func (s *Service) sweepAutoRenewals(ctx context.Context) error {
	now := s.lifecycleNow().UTC()
	cutoff := now.Add(autoRenewalLeadWindow)
	rows, err := s.Store.DB().QueryContext(ctx, `
		SELECT w.id, w.tenant_id, w.compute_plan_id, w.storage_plan_id,
		       s.id, s.period_months, s.current_period_end,
		       s.renewal_consent_id, s.renewal_authorization_context_id,
		       s.renewal_consent_committed_at, s.renewal_consent_actor_id
		FROM workspace.workspaces w
		JOIN workspace.subscriptions s ON s.workspace_id = w.id
		WHERE w.status = 'active'
		  AND s.renewal_mode = 'automatic'
		  AND s.renewal_consent_id IS NOT NULL AND trim(s.renewal_consent_id) <> ''
		  AND s.renewal_authorization_context_id IS NOT NULL AND trim(s.renewal_authorization_context_id) <> ''
		  AND s.renewal_consent_committed_at IS NOT NULL
		  AND s.renewal_consent_actor_id IS NOT NULL AND trim(s.renewal_consent_actor_id) <> ''
		  AND s.accepted_quote_snapshot->'resourcePlan'->>'billingMode' = 'PREPAID_MONTHLY'
		  AND s.current_period_end > $1
		  AND s.current_period_end <= $2
		  AND EXISTS (
		    SELECT 1 FROM workspace.subscription_periods p
		    WHERE p.subscription_id = s.id
		      AND p.period_start = s.current_period_start
		      AND p.period_end = s.current_period_end
		      AND p.charge_wallet_operation_id = s.last_charge_wallet_operation_id
		      AND COALESCE(p.charge_receipt_id, '') <> ''
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM workspace.plan_changes pc
		    WHERE pc.workspace_id = w.id
		      AND pc.status IN ('requested','scheduled','awaiting_payment','applying','needs_attention')
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM workspace.subscription_periods p2
		    WHERE p2.subscription_id = s.id AND p2.period_start = s.current_period_end
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM workspace.subscription_period_obligations o
		    WHERE o.subscription_id = s.id AND o.period_start = s.current_period_end
		      AND o.status IN ('accepted','confirmed')
		  )
		ORDER BY s.current_period_end ASC, w.id ASC
		LIMIT 20`, now, cutoff)
	if err != nil {
		return dbError(err)
	}
	type dueAutoRenewal struct {
		workspaceID, tenantID, computePlanID, storagePlanID string
		subscriptionID, consentID, authContextID, actorID   string
		periodMonths                                        int32
		periodEnd, consentCommittedAt                       time.Time
	}
	var due []dueAutoRenewal
	for rows.Next() {
		var d dueAutoRenewal
		if scanErr := rows.Scan(
			&d.workspaceID, &d.tenantID, &d.computePlanID, &d.storagePlanID,
			&d.subscriptionID, &d.periodMonths, &d.periodEnd,
			&d.consentID, &d.authContextID, &d.consentCommittedAt, &d.actorID,
		); scanErr != nil {
			rows.Close()
			return dbError(scanErr)
		}
		due = append(due, d)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return dbError(err)
	}
	rows.Close()

	for _, item := range due {
		periodEndKey := item.periodEnd.UTC().Format(time.RFC3339Nano)
		reqID := "auto-renew:" + item.subscriptionID + ":" + periodEndKey

		tx, err := s.Store.DB().BeginTx(ctx, nil)
		if err != nil {
			return dbError(err)
		}
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "workspace.auto_renewal:"+item.workspaceID); err != nil {
			tx.Rollback()
			return dbError(err)
		}
		var subID, mode string
		var consentID, authCtx, actorID sql.NullString
		var committedAt sql.NullTime
		var lockedEnd time.Time
		err = tx.QueryRowContext(ctx, `
			SELECT s.id, s.renewal_mode, s.renewal_consent_id, s.renewal_authorization_context_id,
			       s.renewal_consent_committed_at, s.renewal_consent_actor_id, s.current_period_end
			FROM workspace.subscriptions s
			JOIN workspace.workspaces w ON w.id = s.workspace_id
			WHERE s.id = $1 AND w.status = 'active'
			FOR UPDATE OF s`, item.subscriptionID).Scan(&subID, &mode, &consentID, &authCtx, &committedAt, &actorID, &lockedEnd)
		if errors.Is(err, sql.ErrNoRows) || mode != "automatic" || consentID.String != item.consentID ||
			strings.TrimSpace(authCtx.String) == "" || !committedAt.Valid || strings.TrimSpace(actorID.String) == "" ||
			!lockedEnd.UTC().Equal(item.periodEnd.UTC()) {
			tx.Rollback()
			continue
		}
		if err != nil {
			tx.Rollback()
			return dbError(err)
		}
		var blocking string
		err = tx.QueryRowContext(ctx, `
			SELECT id FROM workspace.operations
			WHERE resource_id = $1 AND kind = 'renew_workspace'
			  AND (status IN ('accepted','running','awaiting_confirmation','needs_attention') OR request_id = $2)
			LIMIT 1`, item.workspaceID, reqID).Scan(&blocking)
		if err == nil {
			tx.Rollback()
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			tx.Rollback()
			return dbError(err)
		}
		var pcOrObl string
		err = tx.QueryRowContext(ctx, `
			SELECT id FROM workspace.plan_changes
			WHERE workspace_id = $1 AND status IN ('requested','scheduled','awaiting_payment','applying','needs_attention')
			LIMIT 1`, item.workspaceID).Scan(&pcOrObl)
		if err == nil {
			tx.Rollback()
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			tx.Rollback()
			return dbError(err)
		}
		err = tx.QueryRowContext(ctx, `
			SELECT id FROM workspace.subscription_period_obligations
			WHERE subscription_id = $1 AND period_start = $2 AND status IN ('accepted','confirmed')
			LIMIT 1`, item.subscriptionID, lockedEnd.UTC()).Scan(&pcOrObl)
		if err == nil {
			tx.Rollback()
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			tx.Rollback()
			return dbError(err)
		}

		oid := id("op_")
		subPeriodID := derivedID("period-", oid)
		material, _ := json.Marshal(struct {
			WorkspaceID    string `json:"workspaceId"`
			SubscriptionID string `json:"subscriptionId"`
			ConsentID      string `json:"consentId"`
			PeriodStart    string `json:"periodStart"`
			ComputePlanID  string `json:"computePlanId"`
			StoragePlanID  string `json:"storagePlanId"`
			PeriodMonths   int32  `json:"periodMonths"`
		}{item.workspaceID, item.subscriptionID, consentID.String, periodEndKey, item.computePlanID, item.storagePlanID, item.periodMonths})
		accepted := acceptedOrder{
			AutoRenewal:            true,
			ConsentAcceptedAt:      committedAt.Time.UTC().Format(time.RFC3339Nano),
			RenewalConsentID:       consentID.String,
			SubscriptionID:         item.subscriptionID,
			SubscriptionPeriodID:   subPeriodID,
			ComputePlanID:          item.computePlanID,
			StoragePlanID:          item.storagePlanID,
			PeriodMonths:           item.periodMonths,
			TargetPeriodStart:      periodEndKey,
			AuthorizationContextID: authCtx.String,
			InputDigest:            "sha256:" + ownerstore.HashRequestBody(material),
		}
		raw, _ := json.Marshal(accepted)
		if _, err = s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
			ID:            oid,
			TenantID:      item.tenantID,
			ActorID:       actorID.String,
			Kind:          renewalKind,
			ResourceID:    item.workspaceID,
			Stage:         "identity_verification",
			RequestID:     reqID,
			AcceptedInput: raw,
		}); err != nil {
			tx.Rollback()
			return dbError(err)
		}
		if err = tx.Commit(); err != nil {
			return dbError(err)
		}
	}
	return nil
}

// renewalOperation projects one owner-local renew_workspace row as the typed
// Operation the caller polls.
func renewalOperation(o ownerstore.Operation) (*api.Operation, error) {
	stage, ok := api.OperationStageEnum_value["OPERATION_STAGE_ENUM_"+strings.ToUpper(o.Stage)]
	if !ok || stage == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace renewal stage is invalid")
	}
	state, ok := api.OperationStatusEnum_value["OPERATION_STATUS_ENUM_"+strings.ToUpper(o.Status)]
	if !ok || state == 0 {
		return nil, status.Error(codes.Internal, "stored Workspace renewal status is invalid")
	}
	out := &api.Operation{OperationId: o.ID, Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE, Kind: api.OperationKindEnum_OPERATION_KIND_ENUM_RENEW_WORKSPACE, ResourceId: o.ResourceID, Status: api.OperationStatusEnum(state), Stage: api.OperationStageEnum(stage), RequestId: o.RequestID, CreatedAt: timestamppb.New(o.CreatedAt), UpdatedAt: timestamppb.New(o.UpdatedAt)}
	if o.Observation != "" {
		observation, ok := api.OperationObservationResultEnum_value["OPERATION_OBSERVATION_RESULT_ENUM_"+strings.ToUpper(o.Observation)]
		if !ok || observation == 0 {
			return nil, status.Error(codes.Internal, "stored Workspace renewal observation is invalid")
		}
		v := api.OperationObservationResultEnum(observation)
		out.ObservationResult = &v
	}
	if o.ErrorCode != "" {
		number, ok := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+strings.ToUpper(o.ErrorCode)]
		if !ok || number == 0 {
			return nil, status.Error(codes.Internal, "stored Workspace renewal error is invalid")
		}
		code := api.ErrorCodeEnum(number)
		out.ErrorCode = &code
	}
	if !o.Terminal() {
		out.PollAfterSeconds = proto.Int32(5)
	}
	return out, nil
}

// failedRenewal records why one renewal stopped. A refusal by the owner's own
// facts, or by an owner that answered, is a rejected renewal. A transport loss
// is not: it leaves the renewal pending, because a lost answer never proves that
// the customer was not charged.
func (s *Service) failedRenewal(ctx context.Context, op ownerstore.Operation, token, step, stage string, result orderResult, cause error) error {
	state, observation, code := renewalFailure(step, cause)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.checkpoint(writeCtx, op, token, step, stage, state, observation, "", code, result); err != nil {
		return err
	}
	return cause
}

// renewalFailure is the outcome vocabulary of one renewal step. Each refusal
// has its own code, so a rejected renewal is never read as a lost dependency and
// never as an ended paid term.
func renewalFailure(step string, cause error) (state, observation, code string) {
	switch status.Code(cause) {
	case codes.FailedPrecondition:
		switch step {
		case "read_resources":
			return "failed", "rejected", "WORKSPACE_NOT_READY"
		case "renew_resources":
			return "failed", "rejected", "OWNER_CAPABILITY_UNAVAILABLE"
		case "accept_quote":
			return "failed", "rejected", "QUOTE_MISMATCH"
		}
		return "failed", "rejected", "RENEWAL_PERIOD_ELAPSED"
	case codes.AlreadyExists:
		return "failed", "rejected", "VERSION_CONFLICT"
	case codes.InvalidArgument, codes.NotFound:
		return "failed", "rejected", "QUOTE_MISMATCH"
	}
	return callFailure(step, cause)
}

type planChangeQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Service) validateRenewalPlanChangeState(ctx context.Context, db planChangeQueryer, workspaceID, subscriptionID string, periodEnd time.Time, quote *api.Quote) error {
	var pcID, kind, pcStatus string
	err := db.QueryRowContext(ctx, `
		SELECT id, kind, status
		FROM workspace.plan_changes
		WHERE workspace_id = $1 AND status IN ('requested','scheduled','awaiting_payment','applying','needs_attention')
		ORDER BY created_at DESC, id DESC LIMIT 1`, workspaceID).Scan(&pcID, &kind, &pcStatus)
	if err == nil {
		if kind != "downgrade_next_period" || pcStatus == "applying" || pcStatus == "needs_attention" || pcStatus == "requested" {
			return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "an active PlanChange must finish before renewing"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_EXISTS)
		}
		if quote.GetScheduledPlanChangeId() != pcID {
			return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "a scheduled downgrade exists for this Workspace; cancel it before renewing at the old price"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_EXISTS)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return dbError(err)
	} else if quote.GetScheduledPlanChangeId() != "" {
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "scheduledPlanChangeId does not match any active scheduled PlanChange"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_QUOTE_STALE)
	}

	var committedObl string
	err = db.QueryRowContext(ctx, `
		SELECT id FROM workspace.subscription_period_obligations
		WHERE subscription_id = $1 AND period_start = $2 AND status IN ('accepted','confirmed')
		LIMIT 1`, subscriptionID, periodEnd.UTC()).Scan(&committedObl)
	if err == nil {
		return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "a future period obligation is already committed"), api.ErrorCodeEnum_ERROR_CODE_ENUM_FUTURE_PERIOD_COMMITTED)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return dbError(err)
	}
	return nil
}
