package launch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

const (
	stopWorkspaceKind    = "stop_workspace"
	startWorkspaceKind   = "start_workspace"
	archiveWorkspaceKind = "archive_workspace"
	restoreWorkspaceKind = "restore_workspace"
)

type serverlessOperationSpec struct {
	action  api.AuthorizationActionEnum
	purpose api.QuotePurposeEnum
	actions []api.AuthorizationActionEnum
}

var serverlessOperations = map[string]serverlessOperationSpec{
	stopWorkspaceKind: {
		action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE,
		actions: []api.AuthorizationActionEnum{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPPEDWORKSPACE,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		},
	},
	archiveWorkspaceKind: {
		action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE,
		actions: []api.AuthorizationActionEnum{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		},
	},
	startWorkspaceKind: {
		action:  api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTWORKSPACE,
		purpose: api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_START,
		actions: serverlessRestartActions(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTFABRICRESOURCES),
	},
	restoreWorkspaceKind: {
		action:  api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREWORKSPACE,
		purpose: api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESTORE,
		actions: serverlessRestartActions(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREFABRICRESOURCES),
	},
}

func serverlessRestartActions(resourceAction api.AuthorizationActionEnum) []api.AuthorizationActionEnum {
	return []api.AuthorizationActionEnum{
		resourceAction,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORESERVEDELIVERY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE,
	}
}

type serverlessOrder struct {
	ResourceSetID     string    `json:"resourceSetId"`
	SubscriptionID    string    `json:"subscriptionId"`
	State             string    `json:"state"`
	ArchiveKey        string    `json:"archiveKey,omitempty"`
	ArchiveSHA        string    `json:"archiveSha,omitempty"`
	InstanceReference string    `json:"instanceReference,omitempty"`
	HotHours          int32     `json:"hotHours"`
	ColdDays          int32     `json:"coldDays"`
	PeriodID          string    `json:"periodId"`
	PeriodStart       time.Time `json:"periodStart"`
	PeriodDays        int32     `json:"periodDays"`
	Ceiling           int64     `json:"ceiling"`
	ChargeID          string    `json:"chargeId"`
	RefundPolicy      string    `json:"refundPolicy"`
}

func (s *Service) StopWorkspace(ctx context.Context, r *api.StopWorkspaceRpcRequest) (*api.Operation, error) {
	return s.acceptServerless(ctx, r.GetContext(), r.GetWorkspaceId(), stopWorkspaceKind, "", r.GetBody())
}

func (s *Service) StartWorkspace(ctx context.Context, r *api.StartWorkspaceRpcRequest) (*api.Operation, error) {
	return s.acceptServerless(ctx, r.GetContext(), r.GetWorkspaceId(), startWorkspaceKind, r.GetBody().GetQuoteId(), r.GetBody())
}

func (s *Service) ArchiveWorkspace(ctx context.Context, r *api.ArchiveWorkspaceRpcRequest) (*api.Operation, error) {
	return s.acceptServerless(ctx, r.GetContext(), r.GetWorkspaceId(), archiveWorkspaceKind, "", r.GetBody())
}

func (s *Service) RestoreWorkspace(ctx context.Context, r *api.RestoreWorkspaceRpcRequest) (*api.Operation, error) {
	return s.acceptServerless(ctx, r.GetContext(), r.GetWorkspaceId(), restoreWorkspaceKind, r.GetBody().GetQuoteId(), r.GetBody())
}

func (s *Service) acceptServerless(ctx context.Context, c *api.CallContext, wid, kind, quoteID string, body proto.Message) (*api.Operation, error) {
	spec := serverlessOperations[kind]
	tenant := c.GetScope().GetTenant().GetTenantId()
	if strings.TrimSpace(wid) == "" || tenant == "" || c.GetIdempotencyKey() == "" || (spec.purpose != 0 && quoteID == "") {
		return nil, status.Error(codes.InvalidArgument, "Workspace, tenant, idempotency key and required quote must be present")
	}
	if err := s.authorize(ctx, c, spec.action, workspaceResource(wid), tenant); err != nil {
		return nil, err
	}
	input, err := (proto.MarshalOptions{Deterministic: true}).Marshal(body)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid Workspace lifecycle input")
	}
	idem := ownerstore.IdempotencyInput{ID: id("idem_"), TenantScope: tenant, ActorScope: c.GetActorId(),
		OperationName: kind + "/" + wid, IdempotencyKey: c.GetIdempotencyKey(),
		RequestSHA256: ownerstore.HashRequestBody(input), ResponseStatus: 202}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tenant+"/"+c.GetActorId()+"/"+idem.OperationName+"/"+idem.IdempotencyKey); err != nil {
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
		existing, err := s.Store.ReadOperation(ctx, replay.OperationID)
		if err != nil {
			return nil, dbError(err)
		}
		return operation(existing)
	}

	frozen, current, err := s.lockServerlessOrder(ctx, tx, tenant, wid, kind)
	if err != nil {
		return nil, err
	}
	if frozen.InstanceReference == "" {
		return nil, status.Error(codes.FailedPrecondition, "serverless Instance authorization reference is unavailable")
	}
	order := acceptedOrder{Request: wire(body), Serverless: frozen}
	if quoteID != "" {
		readCall := proto.Clone(c).(*api.CallContext)
		readCall.AuthorizationContextId = ""
		offer, err := s.Catalog.ReadQuoteResourcePlan(ctx, &api.QuoteResourcePlanRequest{Context: readCall, QuoteId: quoteID})
		if err != nil {
			return nil, err
		}
		q, p := offer.GetQuote(), offer.GetResourcePlan()
		if q.GetId() != quoteID || q.GetWorkspaceId() != wid || q.GetPurpose() != spec.purpose ||
			q.GetStatus() != api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED || !q.GetExpiresAt().IsValid() ||
			!q.GetExpiresAt().AsTime().After(s.lifecycleNow()) || p.GetBillingMode() != serverlessCeiling ||
			!sameServerlessPlacement(current.GetResourcePlan(), p) {
			return nil, status.Error(codes.FailedPrecondition, "an unexpired serverless quote for this Workspace and resource plan is required")
		}
		if _, _, _, err := serverlessTerms(offer); err != nil {
			return nil, err
		}
		order.Quote = wire(offer)
	}

	request := &api.AuthorizationRequest{Scope: c.GetScope(), ActorId: c.GetActorId(), SessionId: c.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, Action: spec.action, Resource: workspaceResource(wid), RequestId: c.GetRequestId()}
	decision, err := s.Identity.AuthorizeAction(ctx, request)
	if err != nil {
		return nil, err
	}
	if err = owneridentity.ValidateDecision(request, decision, time.Now()); err != nil || decision.GetAuthorizationContextId() == "" {
		return nil, status.Error(codes.PermissionDenied, "fresh Workspace authorization required")
	}
	order.AuthorizationContextID = decision.GetAuthorizationContextId()
	if kind == stopWorkspaceKind || kind == startWorkspaceKind || kind == restoreWorkspaceKind {
		order.RetentionArchiveAuthorizationContextID, order.RetentionArchiveAcceptedAt, err = s.deriveRetentionArchive(ctx, c, decision, wid)
		if err != nil {
			return nil, err
		}
	}
	op, err := s.createServerlessOperation(ctx, tx, tenant, c.GetActorId(), c.GetRequestId(), wid, kind, order)
	if err != nil {
		return nil, err
	}
	out, err := operation(op)
	if err != nil {
		return nil, err
	}
	idem.ResourceID, idem.OperationID, idem.ResponseBody = wid, op.ID, wire(out)
	if err = s.Store.RecordIdempotency(ctx, tx, idem); err != nil {
		return nil, dbError(err)
	}
	if kind == archiveWorkspaceKind || kind == startWorkspaceKind {
		if _, err = tx.ExecContext(ctx, `UPDATE workspace.operations SET status='cancelled',stage='cancellation_guard',
			completed_at=clock_timestamp(),updated_at=clock_timestamp()
			WHERE resource_id=$1 AND kind='archive_workspace' AND id<>$2
			AND (COALESCE(accepted_input->>'authorizationContextId','')='' OR COALESCE(accepted_input->>'retentionSweep','false')='true')
			AND status IN ('accepted','needs_attention')`, wid, op.ID); err != nil {
			return nil, dbError(err)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	_ = s.Resume(ctx, op.ID)
	op, err = s.Store.ReadOperation(ctx, op.ID)
	if err != nil {
		return nil, dbError(err)
	}
	return operation(op)
}

func (s *Service) createServerlessOperation(ctx context.Context, tx *sql.Tx, tenant, actor, request, wid, kind string, order acceptedOrder) (ownerstore.Operation, error) {
	material, err := json.Marshal(order)
	if err != nil {
		return ownerstore.Operation{}, err
	}
	order.InputDigest = "sha256:" + ownerstore.HashRequestBody(material)
	raw, err := json.Marshal(order)
	if err != nil {
		return ownerstore.Operation{}, err
	}
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: id("op_"), TenantID: tenant, ActorID: actor,
		ResourceID: wid, Kind: kind, Stage: "identity_verification", RequestID: request, AcceptedInput: raw})
	if err != nil {
		return op, dbError(err)
	}
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations SET created_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1
		RETURNING created_at,updated_at`, op.ID).Scan(&op.CreatedAt, &op.UpdatedAt); err != nil {
		return op, dbError(err)
	}
	next := ""
	switch kind {
	case stopWorkspaceKind:
		// Close entitlement while the route and Pod are being drained.
		next = "updating"
	case archiveWorkspaceKind:
		next = "archiving"
	case restoreWorkspaceKind:
		next = "restoring"
	}
	if next != "" && order.AuthorizationContextID != "" && !order.RetentionSweep {
		_, err = tx.ExecContext(ctx, `UPDATE workspace.workspaces SET status=$2,version=version+1,updated_at=now() WHERE id=$1`, wid, next)
	}
	return op, dbErrorIfPresent(err)
}

func (s *Service) lockServerlessOrder(ctx context.Context, tx *sql.Tx, tenant, wid, kind string) (*serverlessOrder, *api.QuoteAcceptance, error) {
	o := &serverlessOrder{}
	var state, mode, suspension string
	var periodEnd time.Time
	var coldUntil sql.NullTime
	var snapshot []byte
	err := tx.QueryRowContext(ctx, `SELECT w.status,COALESCE(w.billing_mode,''),w.suspend_reason,COALESCE(w.archive_object_key,''),
		COALESCE(w.archive_sha256,''),w.cold_retention_until,s.id,s.current_period_start,s.current_period_end,
		s.accepted_quote_snapshot,p.id,p.charge_wallet_operation_id
		FROM workspace.workspaces w JOIN workspace.subscriptions s ON s.workspace_id=w.id
		JOIN workspace.subscription_periods p ON p.subscription_id=s.id AND p.period_start=s.current_period_start
		  AND p.period_end=s.current_period_end AND p.charge_wallet_operation_id=s.last_charge_wallet_operation_id
		  AND COALESCE(p.charge_receipt_id,'')<>''
		WHERE w.id=$1 AND w.tenant_id=$2 FOR UPDATE OF w,s`, wid, tenant).
		Scan(&state, &mode, &suspension, &o.ArchiveKey, &o.ArchiveSHA, &coldUntil, &o.SubscriptionID, &o.PeriodStart, &periodEnd, &snapshot, &o.PeriodID, &o.ChargeID)
	if err != nil {
		return nil, nil, dbError(err)
	}
	now := s.lifecycleNow()
	allowed := state == "active" && kind == stopWorkspaceKind && !now.Before(o.PeriodStart) ||
		state == "stopped_hot" && (kind == startWorkspaceKind || kind == archiveWorkspaceKind) ||
		state == "active" && kind == archiveWorkspaceKind && !now.Before(periodEnd) ||
		state == "archived_cold" && kind == restoreWorkspaceKind && o.ArchiveKey != "" && o.ArchiveSHA != "" &&
			coldUntil.Valid && now.Before(coldUntil.Time)
	if mode != serverlessCeiling || !allowed || suspension == lifecycleReasonTenantSuspended {
		return nil, nil, status.Error(codes.FailedPrecondition, "Workspace does not allow this serverless lifecycle transition")
	}
	if err = s.refuseOpenPlanChange(ctx, tx, wid); err != nil {
		return nil, nil, err
	}
	if err = refuseServerlessConflict(ctx, tx, wid, true); err != nil {
		return nil, nil, err
	}
	st, err := readWorkspaceStandingFrom(ctx, tx, wid)
	if err != nil {
		return nil, nil, err
	}
	if st.ResourceSetID == "" {
		return nil, nil, status.Error(codes.FailedPrecondition, "Workspace has no confirmed resource set")
	}
	accepted := &api.QuoteAcceptance{}
	if protojson.Unmarshal(snapshot, accepted) != nil {
		return nil, nil, status.Error(codes.DataLoss, "stored Workspace quote is invalid")
	}
	if o.PeriodDays, _, _, err = serverlessTerms(accepted); err != nil {
		return nil, nil, err
	}
	o.State, o.ResourceSetID, o.Ceiling, o.RefundPolicy = state, st.ResourceSetID, accepted.GetQuote().GetTotalUsdMicros(), accepted.GetQuote().GetRefundPolicyVersionId()
	o.HotHours, o.ColdDays = accepted.GetResourcePlan().GetHotRetentionHours(), accepted.GetResourcePlan().GetColdRetentionDays()
	o.InstanceReference = s.ServerlessInstanceAuthorizationReference
	return o, accepted, nil
}

func refuseServerlessConflict(ctx context.Context, tx *sql.Tx, wid string, includeRenewal bool) error {
	var conflict bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspace.operations WHERE resource_id=$1
		AND (kind IN ('stop_workspace','start_workspace','archive_workspace','restore_workspace')
			OR ($2 AND kind IN ('renew_workspace','delete_workspace','suspend_workspace','resume_workspace')))
		AND status IN ('accepted','running','awaiting_confirmation','needs_attention')
		AND COALESCE(accepted_input->>'authorizationContextId','')<>''
		AND NOT (COALESCE(accepted_input->>'retentionSweep','false')='true' AND status IN ('accepted','needs_attention')))`, wid, includeRenewal).Scan(&conflict)
	if err != nil {
		return dbError(err)
	}
	if conflict {
		return status.Error(codes.Aborted, "another Workspace lifecycle operation is open")
	}
	return nil
}

func sameServerlessPlacement(current, target *api.ResourcePlanSnapshot) bool {
	return current.GetComputePlanId() == target.GetComputePlanId() && current.GetStoragePlanId() == target.GetStoragePlanId() &&
		current.GetRegion() == target.GetRegion() && current.GetFabricTargetId() == target.GetFabricTargetId() &&
		current.GetProvider() == target.GetProvider() && current.GetTierCode() == target.GetTierCode()
}

func (s *Service) deriveRetentionArchive(ctx context.Context, c *api.CallContext, decision *api.AuthorizationDecision, wid string) (string, string, error) {
	req := &api.AuthorizationRequest{
		Scope:                  c.GetScope(),
		ActorId:                c.GetActorId(),
		SessionId:              c.SessionId,
		AuthorizationContextId: proto.String(decision.GetAuthorizationContextId()),
		AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE,
		Resource:               workspaceResource(wid),
		RequestId:              c.GetRequestId() + ":retention-archive",
	}
	derived, err := s.Identity.AuthorizeAction(ctx, req)
	if err != nil {
		return "", "", err
	}
	if err = owneridentity.ValidateDecision(req, derived, time.Now()); err != nil ||
		derived.GetAuthorizationContextId() == "" || !derived.GetIssuedAt().IsValid() {
		return "", "", status.Error(codes.PermissionDenied, "retention archive authorization derivation failed")
	}
	return derived.GetAuthorizationContextId(), derived.GetIssuedAt().AsTime().UTC().Format(time.RFC3339Nano), nil
}

func serverlessEvidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	a, _, err := decodeOrder(op)
	if err != nil {
		return nil, err
	}
	if a.Serverless == nil || a.AuthorizationContextID == "" {
		return nil, status.Error(codes.FailedPrecondition, "Workspace lifecycle commit lacks an admitted authorization")
	}
	acceptedAt := op.CreatedAt
	if a.RetentionArchiveAcceptedAt != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, a.RetentionArchiveAcceptedAt)
		if parseErr != nil {
			return nil, status.Error(codes.DataLoss, "stored retention archive acceptance timestamp is invalid")
		}
		acceptedAt = parsed.UTC()
	}
	scope := continuation(op, "", "commit").GetScope()
	return &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: op.ID, ResourceId: op.ResourceID,
		AcceptedInputDigest: a.InputDigest, CommittedVersion: 1, AcceptedAt: timestamppb.New(acceptedAt),
		AuthorizationContextId: a.AuthorizationContextID, ActorId: op.ActorID, Scope: scope,
		AcceptedAction: serverlessOperations[op.Kind].action, AuthorizationResource: workspaceResource(op.ResourceID),
		ContinuationResources: []*api.AuthorizationResource{workspaceResource(op.ResourceID)}}, nil
}

func (s *Service) GetArchiveDownloadLink(ctx context.Context, r *api.GetArchiveDownloadLinkRpcRequest) (*api.WorkspaceArchiveDownloadLink, error) {
	c, wid := r.GetContext(), r.GetWorkspaceId()
	if strings.TrimSpace(wid) == "" {
		return nil, status.Error(codes.InvalidArgument, "Workspace id is required")
	}
	var tenant, state, key, sha string
	var size int64
	var deadline sql.NullTime
	err := s.Store.DB().QueryRowContext(ctx, `SELECT tenant_id,status,COALESCE(archive_object_key,''),COALESCE(archive_sha256,''),
		COALESCE(archive_size_bytes,0),cold_retention_until FROM workspace.workspaces WHERE id=$1`, wid).
		Scan(&tenant, &state, &key, &sha, &size, &deadline)
	if err != nil {
		return nil, dbError(err)
	}
	if err = ownerservice.ValidateCallContext(ctx, c); err != nil {
		return nil, err
	}
	if c.GetScope().GetTenant().GetTenantId() != tenant {
		return nil, status.Error(codes.PermissionDenied, "resource belongs to another tenant")
	}
	if s.Identity == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity authorization is not configured")
	}
	authReq := &api.AuthorizationRequest{
		Scope:         c.GetScope(),
		ActorId:       c.GetActorId(),
		SessionId:     c.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETARCHIVEDOWNLOADLINK,
		Resource:      workspaceResource(wid),
		RequestId:     c.GetRequestId(),
	}
	if c.GetAuthorizationContextId() != "" {
		authReq.AuthorizationContextId = proto.String(c.GetAuthorizationContextId())
	}
	decision, err := s.Identity.AuthorizeAction(ctx, authReq)
	if err != nil {
		return nil, err
	}
	if err = owneridentity.ValidateDecision(authReq, decision, time.Now()); err != nil || decision.GetAuthorizationContextId() == "" {
		return nil, status.Error(codes.PermissionDenied, "fresh Workspace authorization required")
	}
	if state != "archived_cold" || key == "" || sha == "" || !deadline.Valid || !deadline.Time.After(s.lifecycleNow()) {
		return nil, status.Error(codes.FailedPrecondition, "Workspace has no retained cold archive")
	}
	st, err := s.readWorkspaceStanding(ctx, wid)
	if err != nil {
		return nil, err
	}
	call := proto.Clone(c).(*api.CallContext)
	call.AuthorizationContextId = decision.GetAuthorizationContextId()
	out, err := s.Fabric.GetArchiveDownloadUrl(ctx, &api.GetArchiveDownloadUrlRequest{Context: call, WorkspaceId: wid,
		ResourceSetId: st.ResourceSetID, ExpectedArchiveObjectKey: key})
	if err != nil {
		return nil, err
	}
	if out.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || out.GetArchiveObjectKey() != key || out.GetArchiveSha256() != sha ||
		out.GetArchiveSizeBytes() != size || out.GetDownloadUrl() == "" || !out.GetExpiresAt().IsValid() || !out.GetExpiresAt().AsTime().After(s.lifecycleNow()) {
		return nil, status.Error(codes.FailedPrecondition, "Fabric did not confirm a download link for this archive")
	}
	return &api.WorkspaceArchiveDownloadLink{WorkspaceId: wid, DownloadUrl: out.GetDownloadUrl(), ExpiresAt: out.GetExpiresAt(),
		ArchiveSha256: sha, ArchiveSizeBytes: size}, nil
}

func (s *Service) resumeServerless(ctx context.Context, op ownerstore.Operation) error {
	token := id("lease_")
	var leased string
	err := s.Store.DB().QueryRowContext(ctx, `UPDATE workspace.operations SET worker_lease_token=$2,worker_lease_until=now()+interval '60 seconds'
		WHERE id=$1 AND status NOT IN ('succeeded','failed','cancelled') AND (worker_lease_until IS NULL OR worker_lease_until<now()) RETURNING id`, op.ID, token).Scan(&leased)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return dbError(err)
	}
	defer func() {
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = s.Store.DB().ExecContext(release, `UPDATE workspace.operations SET worker_lease_token=NULL,worker_lease_until=NULL WHERE id=$1 AND worker_lease_token=$2`, op.ID, token)
	}()
	op, err = s.Store.ReadOperation(ctx, op.ID)
	if err != nil {
		return dbError(err)
	}
	order, result, err := decodeOrder(op)
	if err != nil {
		return err
	}
	if order.Serverless == nil {
		return status.Error(codes.DataLoss, "stored serverless Workspace intent is invalid")
	}
	if order.AuthorizationContextID == "" {
		return s.checkpoint(ctx, op, token, "grant", "identity_verification", "needs_attention", "unknown", "", "OWNER_CAPABILITY_UNAVAILABLE", result)
	}
	spec := serverlessOperations[op.Kind]
	if result.GrantID == "" {
		commit, err := serverlessEvidence(op)
		if err != nil {
			return err
		}
		req := &api.AcceptedOperationGrantRequest{AuthorizationContextId: order.AuthorizationContextID, OwnerCommitEvidence: commit, AllowedActions: spec.actions}
		if err = s.beginStep(ctx, op, token, "grant", 0, "identity", "identity_verification", req); err != nil {
			return err
		}
		grant, err := s.Identity.IssueAcceptedOperationGrant(ctx, req)
		if err != nil {
			return s.failedCall(ctx, op, token, "grant", "identity_verification", result, err)
		}
		if grant.GetId() == "" || grant.GetAcceptedOperationId() != op.ID || grant.GetResourceId() != op.ResourceID ||
			grant.GetAcceptedOperationOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE || grant.GetAcceptedAction() != spec.action ||
			grant.GetActorId() != op.ActorID || !proto.Equal(grant.GetScope(), commit.GetScope()) {
			return s.failedCall(ctx, op, token, "grant", "identity_verification", result, status.Error(codes.DataLoss, "grant does not identify the Workspace operation"))
		}
		result.GrantID = grant.GetId()
		if err = s.checkpoint(ctx, op, token, "grant", "identity_verification", "running", "confirmed", result.GrantID, "", result); err != nil {
			return err
		}
	}
	switch op.Kind {
	case archiveWorkspaceKind:
		if order.RetentionSweep {
			proceed, err := s.beginRetentionArchive(ctx, op, token, &result)
			if err != nil || !proceed {
				return err
			}
		}
		return s.closeServerless(ctx, op, token, order.Serverless, &result)
	case stopWorkspaceKind:
		return s.closeServerless(ctx, op, token, order.Serverless, &result)
	case startWorkspaceKind, restoreWorkspaceKind:
		return s.restartServerless(ctx, op, token, order, &result)
	default:
		return status.Error(codes.Internal, fmt.Sprintf("unexpected Workspace lifecycle kind %q", op.Kind))
	}
}

func (s *Service) beginRetentionArchive(ctx context.Context, op ownerstore.Operation, token string, result *orderResult) (bool, error) {
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return false, dbError(err)
	}
	defer tx.Rollback()
	var wsStatus, suspendReason string
	if err = tx.QueryRowContext(ctx, `SELECT status,COALESCE(suspend_reason,'') FROM workspace.workspaces WHERE id=$1 FOR UPDATE`, op.ResourceID).Scan(&wsStatus, &suspendReason); err != nil {
		return false, dbError(err)
	}
	var conflict bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspace.operations WHERE resource_id=$1 AND id<>$2
		AND kind IN ('stop_workspace','start_workspace','archive_workspace','restore_workspace','renew_workspace','delete_workspace','suspend_workspace','resume_workspace')
		AND status IN ('accepted','running','awaiting_confirmation','needs_attention')
		AND COALESCE(accepted_input->>'authorizationContextId','')<>''
		AND NOT (COALESCE(accepted_input->>'retentionSweep','false')='true' AND status IN ('accepted','needs_attention')))`, op.ResourceID, op.ID).Scan(&conflict); err != nil {
		return false, dbError(err)
	}
	cancel := func() (bool, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE workspace.operations SET status='cancelled',stage='cancellation_guard',
			completed_at=clock_timestamp(),updated_at=clock_timestamp()
			WHERE id=$1 AND worker_lease_token=$2 AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token); err != nil {
			return false, dbError(err)
		}
		return false, dbErrorIfPresent(tx.Commit())
	}
	if suspendReason != "" || conflict {
		return cancel()
	}
	switch wsStatus {
	case "stopped_hot", "active":
		if err = updateServerlessState(ctx, tx, `UPDATE workspace.workspaces SET status='archiving',version=version+1,updated_at=now() WHERE id=$1 AND status=$2 AND suspend_reason=''`, op.ResourceID, wsStatus); err != nil {
			return false, err
		}
		result.RetentionArchiving = true
		raw, err := json.Marshal(result)
		if err != nil {
			return false, err
		}
		updated, err := tx.ExecContext(ctx, `UPDATE workspace.operations SET result=$3,updated_at=clock_timestamp()
			WHERE id=$1 AND worker_lease_token=$2 AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token, raw)
		if err = fenced(updated, err); err != nil {
			return false, err
		}
		return true, dbErrorIfPresent(tx.Commit())
	case "archiving":
		if !result.RetentionArchiving {
			return cancel()
		}
		return true, dbErrorIfPresent(tx.Commit())
	default:
		return cancel()
	}
}
