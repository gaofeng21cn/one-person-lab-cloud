package launch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

const (
	resizeKind                   = "resize_workspace"
	applyScheduledPlanChangeKind = "apply_scheduled_plan_change"
	cancelPlanChangeKind         = "cancel_plan_change"
)

var resizeContinuationActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEPLANCHANGESUPPLEMENT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE,
}

var scheduledPlanChangeContinuationActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DEBITSCHEDULEDPERIOD,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READNEXTPERIODOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READRENEWALCONSENT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE,
}

type acceptedPlanChangeOrder struct {
	WorkspaceID                     string          `json:"workspaceId"`
	SubscriptionID                  string          `json:"subscriptionId"`
	PlanChangeID                    string          `json:"planChangeId"`
	Request                         json.RawMessage `json:"request"`
	Quote                           json.RawMessage `json:"quote"`
	AuthorizationContextID          string          `json:"authorizationContextId"`
	ScheduledAuthorizationContextID string          `json:"scheduledAuthorizationContextId,omitempty"`
	ScheduledAcceptedAt             string          `json:"scheduledAcceptedAt,omitempty"`
	InputDigest                     string          `json:"inputDigest"`
}

func parseRenewalMode(mode string) api.SubscriptionRenewalModeEnum {
	if mode == "automatic" {
		return api.SubscriptionRenewalModeEnum_SUBSCRIPTION_RENEWAL_MODE_ENUM_AUTOMATIC
	}
	return api.SubscriptionRenewalModeEnum_SUBSCRIPTION_RENEWAL_MODE_ENUM_MANUAL
}

func (s *Service) ResizeWorkspace(ctx context.Context, r *api.ResizeWorkspaceRpcRequest) (*api.Operation, error) {
	c, b := r.GetContext(), r.GetBody()
	if err := ownerservice.ValidateCallContext(ctx, c); err != nil {
		return nil, err
	}
	tid := c.GetScope().GetTenant().GetTenantId()
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	if tid == "" || workspaceID == "" || b == nil || strings.TrimSpace(b.GetQuoteId()) == "" || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant, workspace, quoteId and idempotency key are required")
	}
	if err := s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}

	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(b)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid resize request")
	}
	idem := ownerstore.IdempotencyInput{
		ID:             id("idem_"),
		TenantScope:    tid,
		ActorScope:     c.GetActorId(),
		OperationName:  "resizeWorkspace:" + workspaceID,
		IdempotencyKey: c.GetIdempotencyKey(),
		RequestSHA256:  ownerstore.HashRequestBody(normalized),
		ResponseStatus: 202,
	}

	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tid+"/"+c.GetActorId()+"/resizeWorkspace/"+workspaceID+"/"+c.GetIdempotencyKey()); err != nil {
		return nil, dbError(err)
	}
	replay, found, err := s.Store.LookupIdempotency(ctx, tx, idem)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, owneridentity.WithErrorCode(status.Error(codes.AlreadyExists, "idempotency key has different resize input"), api.ErrorCodeEnum_ERROR_CODE_ENUM_IDEMPOTENCY_CONFLICT)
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
		return planChangeOperation(op)
	}

	readCall := proto.Clone(c).(*api.CallContext)
	readCall.AuthorizationContextId = ""
	quote, err := s.Catalog.ReadQuoteResourcePlan(ctx, &api.QuoteResourcePlanRequest{Context: readCall, QuoteId: b.GetQuoteId()})
	if err != nil {
		return nil, err
	}
	q := quote.GetQuote()
	calc := q.GetPlanChangeCalculation()
	if q.GetId() != b.GetQuoteId() ||
		q.GetPurpose() != api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESIZE ||
		q.GetStatus() != api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED ||
		q.GetExpiresAt() == nil || !q.GetExpiresAt().AsTime().After(s.lifecycleNow()) ||
		quote.GetResourcePlan() == nil || calc == nil {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "an unexpired resize quote with frozen resource plan and calculation is required"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_QUOTE_STALE)
	}
	if q.GetWorkspaceId() != workspaceID {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "resize quote is bound to another workspace"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_QUOTE_STALE)
	}
	snapBytes := quote.GetSourceFinancialSnapshotBytes()
	if len(snapBytes) == 0 || calc.GetSourceFinancialSnapshotDigest() == "" {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "resize quote lacks immutable source financial snapshot"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_QUOTE_STALE)
	}
	sum := sha256.Sum256(snapBytes)
	if "sha256:"+hex.EncodeToString(sum[:]) != calc.GetSourceFinancialSnapshotDigest() {
		return nil, status.Error(codes.DataLoss, "resize quote source financial snapshot digest mismatch")
	}
	nowMs := s.lifecycleNow().UTC().UnixMilli()
	if nowMs >= calc.GetPeriodEndMilliseconds() ||
		calc.GetQuoteAtMilliseconds() < calc.GetPeriodStartMilliseconds() ||
		calc.GetQuoteAtMilliseconds() >= calc.GetPeriodEndMilliseconds() {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "current subscription period has elapsed for this resize quote"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_PERIOD_ELAPSED)
	}

	var (
		wsStatus, srcCompute, srcStorage, subID, currentPeriodID string
		subVer                                                   int64
		periodStart, periodEnd                                   time.Time
	)
	err = tx.QueryRowContext(ctx, `
		SELECT w.status, w.compute_plan_id, w.storage_plan_id,
		       s.id, s.version, s.current_period_start, s.current_period_end,
		       p.id
		FROM workspace.workspaces w
		JOIN workspace.subscriptions s ON s.workspace_id = w.id
		JOIN workspace.subscription_periods p ON p.subscription_id = s.id AND p.period_start = s.current_period_start AND p.period_end = s.current_period_end
		WHERE w.id = $1 AND w.tenant_id = $2
		ORDER BY (p.charge_wallet_operation_id IS NOT DISTINCT FROM s.last_charge_wallet_operation_id) DESC, p.id ASC
		LIMIT 1
		FOR UPDATE OF w, s`, workspaceID, tid).
		Scan(&wsStatus, &srcCompute, &srcStorage, &subID, &subVer, &periodStart, &periodEnd, &currentPeriodID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.FailedPrecondition, "active Workspace subscription with confirmed period is required")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if wsStatus != "active" {
		return nil, status.Error(codes.FailedPrecondition, "only an active Workspace can accept a plan change")
	}
	if subID != calc.GetSourceSubscriptionId() || subVer != calc.GetSourceSubscriptionVersion() {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "subscription version changed since resize quote creation"), api.ErrorCodeEnum_ERROR_CODE_ENUM_SUBSCRIPTION_VERSION_CONFLICT)
	}
	if currentPeriodID != calc.GetSourcePeriodId() || srcCompute != calc.GetSourceComputePlanId() || srcStorage != calc.GetSourceStoragePlanId() ||
		periodStart.UTC().UnixMilli() != calc.GetPeriodStartMilliseconds() || periodEnd.UTC().UnixMilli() != calc.GetPeriodEndMilliseconds() {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "subscription state changed since resize quote creation"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_QUOTE_STALE)
	}

	var existingPC string
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM workspace.plan_changes
		WHERE workspace_id = $1 AND status IN ('requested','scheduled','awaiting_payment','applying','needs_attention')
		LIMIT 1`, workspaceID).Scan(&existingPC)
	if err == nil {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "an unfinished PlanChange already exists for this Workspace"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_EXISTS)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, dbError(err)
	}

	var committedObl string
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM workspace.subscription_period_obligations
		WHERE subscription_id = $1 AND period_start = $2 AND status IN ('accepted','confirmed')
		LIMIT 1`, subID, periodEnd.UTC()).Scan(&committedObl)
	if err == nil {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "a future period obligation is already committed"), api.ErrorCodeEnum_ERROR_CODE_ENUM_FUTURE_PERIOD_COMMITTED)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, dbError(err)
	}

	decisionReq := &api.AuthorizationRequest{
		Scope:         c.GetScope(),
		ActorId:       c.GetActorId(),
		SessionId:     c.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE,
		Resource:      workspaceResource(workspaceID),
		RequestId:     c.GetRequestId(),
	}
	decision, err := s.Identity.AuthorizeAction(ctx, decisionReq)
	if err != nil {
		return nil, err
	}
	if err = owneridentity.ValidateDecision(decisionReq, decision, time.Now()); err != nil || decision.GetAuthorizationContextId() == "" {
		return nil, status.Error(codes.PermissionDenied, "fresh Workspace resize authorization required")
	}

	var (
		pcKind, initStage string
		plannedAt         time.Time
		nextStart         sql.NullTime
		nextEnd           sql.NullTime
		nextCharge        sql.NullInt64
		schedAuthCtxID    string
	)
	quoteAt := time.UnixMilli(calc.GetQuoteAtMilliseconds()).UTC()
	switch calc.GetKind() {
	case api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_UPGRADE_IMMEDIATE:
		pcKind = "upgrade_immediate"
		initStage = "quote_binding"
		plannedAt = quoteAt
	case api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_DOWNGRADE_NEXT_PERIOD:
		pcKind = "downgrade_next_period"
		initStage = "quote_binding"
		plannedAt = periodEnd.UTC()
		np := calc.GetNextPeriod()
		if np == nil || np.GetPeriodStart() == nil || np.GetPeriodEnd() == nil || !np.GetPeriodEnd().AsTime().After(np.GetPeriodStart().AsTime()) {
			return nil, status.Error(codes.InvalidArgument, "downgrade quote missing valid nextPeriod window")
		}
		if !np.GetPeriodStart().AsTime().UTC().Equal(periodEnd.UTC()) || np.GetTotalUsdMicros() != calc.GetTargetMonthlyUsdMicros() {
			return nil, status.Error(codes.FailedPrecondition, "downgrade quote nextPeriod disagrees with subscription end")
		}
		nextStart = sql.NullTime{Time: periodEnd.UTC(), Valid: true}
		nextEnd = sql.NullTime{Time: np.GetPeriodEnd().AsTime().UTC(), Valid: true}
		nextCharge = sql.NullInt64{Int64: np.GetTotalUsdMicros(), Valid: true}

		schedReq := &api.AuthorizationRequest{
			Scope:                  c.GetScope(),
			ActorId:                c.GetActorId(),
			SessionId:              c.SessionId,
			AuthorizationContextId: proto.String(decision.GetAuthorizationContextId()),
			AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE,
			Resource:               workspaceResource(workspaceID),
			RequestId:              c.GetRequestId() + ":schedule",
		}
		schedDecision, schedErr := s.Identity.AuthorizeAction(ctx, schedReq)
		if schedErr != nil {
			return nil, schedErr
		}
		if err = owneridentity.ValidateDecision(schedReq, schedDecision, time.Now()); err != nil || schedDecision.GetAuthorizationContextId() == "" {
			return nil, status.Error(codes.PermissionDenied, "scheduled PlanChange authorization derivation failed")
		}
		schedAuthCtxID = schedDecision.GetAuthorizationContextId()
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported planChangeCalculation kind")
	}

	pcID := id("pc_")
	oid := id("op_")
	material, _ := json.Marshal(struct {
		Request json.RawMessage `json:"request"`
		Quote   json.RawMessage `json:"quote"`
	}{wire(b), wire(quote)})
	order := acceptedPlanChangeOrder{
		WorkspaceID:                     workspaceID,
		SubscriptionID:                  subID,
		PlanChangeID:                    pcID,
		Request:                         wire(b),
		Quote:                           wire(quote),
		AuthorizationContextID:          decision.GetAuthorizationContextId(),
		ScheduledAuthorizationContextID: schedAuthCtxID,
		InputDigest:                     "sha256:" + ownerstore.HashRequestBody(material),
	}
	rawOrder, err := json.Marshal(order)
	if err != nil {
		return nil, status.Error(codes.Internal, "encode accepted plan change order")
	}
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
		ID:            oid,
		TenantID:      tid,
		ActorID:       c.GetActorId(),
		Kind:          resizeKind,
		ResourceID:    pcID,
		Stage:         initStage,
		RequestID:     c.GetRequestId(),
		AcceptedInput: rawOrder,
	})
	if err != nil {
		return nil, dbError(err)
	}
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations SET created_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 RETURNING created_at,updated_at`, oid).Scan(&op.CreatedAt, &op.UpdatedAt); err != nil {
		return nil, dbError(err)
	}
	if schedAuthCtxID != "" {
		order.ScheduledAcceptedAt = op.CreatedAt.UTC().Format(time.RFC3339Nano)
		rawOrder, _ = json.Marshal(order)
		if _, err = tx.ExecContext(ctx, `UPDATE workspace.operations SET accepted_input=$2 WHERE id=$1`, oid, rawOrder); err != nil {
			return nil, dbError(err)
		}
	}

	calcRaw := wire(calc)
	initActual, _ := json.Marshal(planChangeActualOutcome{
		DeliveryOutcome:    "pending",
		ResourceOutcome:    "unchanged",
		RuntimeReadbackReq: defaultRuntimeReqString(q.GetRuntimeReadbackRequirement()),
	})
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO workspace.plan_changes (
			id, workspace_id, tenant_id, kind, status,
			source_compute_plan_id, source_storage_plan_id,
			target_compute_plan_id, target_storage_plan_id,
			source_price_policy_version_id, target_price_policy_version_id,
			source_subscription_id, source_subscription_version, source_period_id,
			quote_id, policy_version, quote_at, period_start, period_end,
			source_monthly_usd_micros, target_monthly_usd_micros, charge_usd_micros,
			planned_effective_at, operation_id,
			next_period_start, next_period_end, next_period_charge_usd_micros,
			schedule_version, observation_result, accepted_calculation, actual_outcome,
			execution_plan_id, execution_plan_digest,
			quote_at_ms, period_start_ms, period_end_ms,
			source_financial_snapshot_digest, source_financial_snapshot_bytes
		) VALUES (
			$1,$2,$3,$4,'requested',
			$5,$6,$7,$8,$9,$10,
			$11,$12,$13,
			$14,'workspace-plan-change-v1',$15,$16,$17,
			$18,$19,$20,
			$21,$22,
			$23,$24,$25,
			0,'unknown',$26,$27,
			$28,$29,$30,$31,$32,$33,$34
		)`,
		pcID, workspaceID, tid, pcKind,
		calc.GetSourceComputePlanId(), calc.GetSourceStoragePlanId(),
		calc.GetTargetComputePlanId(), calc.GetTargetStoragePlanId(),
		calc.GetSourcePricePolicyVersionId(), calc.GetTargetPricePolicyVersionId(),
		subID, calc.GetSourceSubscriptionVersion(), currentPeriodID,
		q.GetId(), quoteAt, periodStart.UTC(), periodEnd.UTC(),
		calc.GetSourceMonthlyUsdMicros(), calc.GetTargetMonthlyUsdMicros(), calc.GetChargeUsdMicros(),
		plannedAt, oid,
		nextStart, nextEnd, nextCharge,
		[]byte(calcRaw), initActual,
		calc.GetExecutionPlanId(), calc.GetExecutionPlanDigest(),
		calc.GetQuoteAtMilliseconds(), calc.GetPeriodStartMilliseconds(), calc.GetPeriodEndMilliseconds(),
		calc.GetSourceFinancialSnapshotDigest(), snapBytes,
	); err != nil {
		return nil, dbError(err)
	}

	acceptedOp, err := planChangeOperation(op)
	if err != nil {
		return nil, err
	}
	idem.ResourceID, idem.OperationID, idem.ResponseBody = pcID, oid, wire(acceptedOp)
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
	return planChangeOperation(op)
}

func (s *Service) ListPlanChanges(ctx context.Context, r *api.ListPlanChangesRpcRequest) (*api.PlanChangePage, error) {
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	if workspaceID == "" {
		return nil, status.Error(codes.InvalidArgument, "workspace id is required")
	}
	var tenantID string
	err := s.Store.DB().QueryRowContext(ctx, `SELECT tenant_id FROM workspace.workspaces WHERE id = $1`, workspaceID).Scan(&tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "Workspace not found")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if err = s.authorize(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPLANCHANGES, workspaceResource(workspaceID), tenantID); err != nil {
		return nil, err
	}
	limit := int32(25)
	if r.QueryLimit != nil {
		if *r.QueryLimit < 1 || *r.QueryLimit > 100 {
			return nil, status.Error(codes.InvalidArgument, "limit must be between 1 and 100")
		}
		limit = *r.QueryLimit
	}
	rows, err := s.Store.DB().QueryContext(ctx, `SELECT `+planChangeColumns+planChangeJoin+`
		WHERE pc.workspace_id = $1
		  AND ($2 = '' OR (pc.created_at, pc.id) < (SELECT created_at, id FROM workspace.plan_changes WHERE workspace_id = $1 AND id = $2))
		ORDER BY pc.created_at DESC, pc.id DESC
		LIMIT $3`, workspaceID, r.GetQueryCursor(), limit+1)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	page := &api.PlanChangePage{}
	for rows.Next() {
		item, _, err := scanPlanChange(rows)
		if err != nil {
			return nil, err
		}
		if len(page.Items) == int(limit) {
			page.NextCursor = proto.String(page.Items[len(page.Items)-1].GetId())
			break
		}
		page.Items = append(page.Items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError(err)
	}
	return page, nil
}

func (s *Service) GetPlanChange(ctx context.Context, r *api.GetPlanChangeRpcRequest) (*api.PlanChange, error) {
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	planChangeID := strings.TrimSpace(r.GetPlanChangeId())
	if workspaceID == "" || planChangeID == "" {
		return nil, status.Error(codes.InvalidArgument, "workspaceId and planChangeId are required")
	}
	pc, tenantID, err := s.readPlanChangeRow(ctx, workspaceID, planChangeID)
	if err != nil {
		return nil, err
	}
	if err = s.authorize(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE, workspaceResource(workspaceID), tenantID); err != nil {
		return nil, err
	}
	return pc, nil
}

func (s *Service) CancelPlanChange(ctx context.Context, r *api.CancelPlanChangeRpcRequest) (*api.Operation, error) {
	c, b := r.GetContext(), r.GetBody()
	if err := ownerservice.ValidateCallContext(ctx, c); err != nil {
		return nil, err
	}
	tid := c.GetScope().GetTenant().GetTenantId()
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	planChangeID := strings.TrimSpace(r.GetPlanChangeId())
	if tid == "" || workspaceID == "" || planChangeID == "" || b == nil || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant, workspaceId, planChangeId, body and idempotency key are required")
	}
	if b.GetExpectedScheduleVersion() < 0 {
		return nil, status.Error(codes.InvalidArgument, "expectedScheduleVersion must be non-negative")
	}
	if err := s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CANCELPLANCHANGE, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}

	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(b)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid cancel plan change request")
	}
	idem := ownerstore.IdempotencyInput{
		ID:             id("idem_"),
		TenantScope:    tid,
		ActorScope:     c.GetActorId(),
		OperationName:  "cancelPlanChange:" + workspaceID + ":" + planChangeID,
		IdempotencyKey: c.GetIdempotencyKey(),
		RequestSHA256:  ownerstore.HashRequestBody(normalized),
		ResponseStatus: 202,
	}

	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tid+"/"+c.GetActorId()+"/cancelPlanChange/"+planChangeID+"/"+c.GetIdempotencyKey()); err != nil {
		return nil, dbError(err)
	}
	replay, found, err := s.Store.LookupIdempotency(ctx, tx, idem)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, owneridentity.WithErrorCode(status.Error(codes.AlreadyExists, "idempotency key has different cancel input"), api.ErrorCodeEnum_ERROR_CODE_ENUM_IDEMPOTENCY_CONFLICT)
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
		return planChangeOperation(op)
	}

	if err = s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CANCELPLANCHANGE, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}
	var (
		pcKind, pcStatus    string
		schedVer            int64
		execOpID, nextOblID sql.NullString
		actualRaw           []byte
	)
	err = tx.QueryRowContext(ctx, `
		SELECT kind, status, schedule_version, execution_operation_id, next_period_obligation_id, COALESCE(actual_outcome, '{}'::jsonb)
		FROM workspace.plan_changes
		WHERE id = $1 AND workspace_id = $2 AND tenant_id = $3
		FOR UPDATE`, planChangeID, workspaceID, tid).
		Scan(&pcKind, &pcStatus, &schedVer, &execOpID, &nextOblID, &actualRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "PlanChange not found")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if pcKind != "downgrade_next_period" || pcStatus != "scheduled" || execOpID.Valid {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "plan change cannot be cancelled in its current state"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_NOT_CANCELLABLE)
	}
	if schedVer != b.GetExpectedScheduleVersion() {
		return nil, owneridentity.WithErrorCode(status.Error(codes.Aborted, "plan change schedule version conflict"), api.ErrorCodeEnum_ERROR_CODE_ENUM_VERSION_CONFLICT)
	}
	if nextOblID.Valid && nextOblID.String != "" {
		var oblStatus string
		if err = tx.QueryRowContext(ctx, `SELECT status FROM workspace.subscription_period_obligations WHERE id = $1 FOR UPDATE`, nextOblID.String).Scan(&oblStatus); err != nil {
			return nil, dbError(err)
		}
		if oblStatus == "accepted" || oblStatus == "confirmed" {
			return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "next-period payment already started; plan change cannot be cancelled"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_NOT_CANCELLABLE)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE workspace.subscription_period_obligations SET status='failed',error_code='PLAN_CHANGE_NOT_CANCELLABLE',version=version+1,updated_at=now() WHERE id=$1 AND status='awaiting_payment'`, nextOblID.String); err != nil {
			return nil, dbError(err)
		}
	}

	oid := id("op_")
	rawReq := wire(b)
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
		ID:            oid,
		TenantID:      tid,
		ActorID:       c.GetActorId(),
		Kind:          cancelPlanChangeKind,
		ResourceID:    planChangeID,
		Stage:         "schedule_cancel",
		RequestID:     c.GetRequestId(),
		AcceptedInput: rawReq,
	})
	if err != nil {
		return nil, dbError(err)
	}
	var actual planChangeActualOutcome
	if len(actualRaw) > 0 {
		_ = json.Unmarshal(actualRaw, &actual)
	}
	actual.DeliveryOutcome = "failed"
	actual.ResourceOutcome = "unchanged"
	actualBytes, _ := json.Marshal(actual)
	if _, err = tx.ExecContext(ctx, `
		UPDATE workspace.plan_changes
		SET status='cancelled', cancelled_at=now(), cancellation_operation_id=$2,
		    schedule_version=schedule_version+1, observation_result='confirmed',
		    actual_outcome=$3, updated_at=now()
		WHERE id=$1`, planChangeID, oid, actualBytes); err != nil {
		return nil, dbError(err)
	}
	var completedAt sql.NullTime
	if err = tx.QueryRowContext(ctx, `
		UPDATE workspace.operations
		SET status='succeeded', stage='schedule_cancel', observation_result='confirmed', completed_at=now(), updated_at=now()
		WHERE id=$1
		RETURNING status, stage, observation_result, updated_at, completed_at`, oid).
		Scan(&op.Status, &op.Stage, &op.Observation, &op.UpdatedAt, &completedAt); err != nil {
		return nil, dbError(err)
	}
	outOp, err := planChangeOperation(op)
	if err != nil {
		return nil, err
	}
	idem.ResourceID, idem.OperationID, idem.ResponseBody = planChangeID, oid, wire(outOp)
	if err = s.Store.RecordIdempotency(ctx, tx, idem); err != nil {
		return nil, dbError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	return outOp, nil
}

func planChangeOperation(o ownerstore.Operation) (*api.Operation, error) {
	kindKey := "OPERATION_KIND_ENUM_" + strings.ToUpper(o.Kind)
	kindVal, ok := api.OperationKindEnum_value[kindKey]
	if !ok || kindVal == 0 {
		return nil, status.Error(codes.Internal, "stored PlanChange operation kind is invalid")
	}
	stageVal, ok := api.OperationStageEnum_value["OPERATION_STAGE_ENUM_"+strings.ToUpper(o.Stage)]
	if !ok || stageVal == 0 {
		return nil, status.Error(codes.Internal, "stored PlanChange operation stage is invalid")
	}
	stateVal, ok := api.OperationStatusEnum_value["OPERATION_STATUS_ENUM_"+strings.ToUpper(o.Status)]
	if !ok || stateVal == 0 {
		return nil, status.Error(codes.Internal, "stored PlanChange operation status is invalid")
	}
	out := &api.Operation{
		OperationId: o.ID,
		Owner:       api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE,
		Kind:        api.OperationKindEnum(kindVal),
		ResourceId:  o.ResourceID,
		Status:      api.OperationStatusEnum(stateVal),
		Stage:       api.OperationStageEnum(stageVal),
		RequestId:   o.RequestID,
		CreatedAt:   timestamppb.New(o.CreatedAt),
		UpdatedAt:   timestamppb.New(o.UpdatedAt),
	}
	if o.Observation != "" {
		if obsVal, ok := api.OperationObservationResultEnum_value["OPERATION_OBSERVATION_RESULT_ENUM_"+strings.ToUpper(o.Observation)]; ok && obsVal != 0 {
			v := api.OperationObservationResultEnum(obsVal)
			out.ObservationResult = &v
		}
	}
	if o.ErrorCode != "" {
		if codeVal, ok := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+strings.ToUpper(o.ErrorCode)]; ok && codeVal != 0 {
			c := api.ErrorCodeEnum(codeVal)
			out.ErrorCode = &c
		}
	}
	if !o.Terminal() {
		out.PollAfterSeconds = proto.Int32(5)
	}
	return out, nil
}

func resizeEvidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	var a acceptedPlanChangeOrder
	if json.Unmarshal(op.AcceptedInput, &a) != nil || a.AuthorizationContextID == "" || a.WorkspaceID == "" || a.SubscriptionID == "" || a.InputDigest == "" {
		return nil, status.Error(codes.DataLoss, "stored Workspace resize order is invalid")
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
		AcceptedAction:         api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE,
		AuthorizationResource:  workspaceResource(a.WorkspaceID),
		ContinuationResources: []*api.AuthorizationResource{
			workspaceResource(a.WorkspaceID),
			{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_SUBSCRIPTION, Id: proto.String(a.SubscriptionID)},
		},
	}, nil
}

func scheduledPlanChangeEvidence(op ownerstore.Operation) (*api.OwnerCommitEvidence, error) {
	var a acceptedPlanChangeOrder
	if json.Unmarshal(op.AcceptedInput, &a) != nil || a.ScheduledAuthorizationContextID == "" || a.ScheduledAcceptedAt == "" || a.WorkspaceID == "" || a.SubscriptionID == "" || a.InputDigest == "" {
		return nil, status.Error(codes.DataLoss, "stored Workspace scheduled PlanChange order is invalid")
	}
	acceptedAt, err := time.Parse(time.RFC3339Nano, a.ScheduledAcceptedAt)
	if err != nil {
		return nil, status.Error(codes.DataLoss, "stored Workspace scheduled acceptance timestamp is invalid")
	}
	return &api.OwnerCommitEvidence{
		Owner:                  api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId:            op.ID,
		ResourceId:             op.ResourceID,
		AcceptedInputDigest:    a.InputDigest,
		CommittedVersion:       1,
		AcceptedAt:             timestamppb.New(acceptedAt.UTC()),
		AuthorizationContextId: a.ScheduledAuthorizationContextID,
		ActorId:                op.ActorID,
		Scope:                  &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: op.TenantID}}},
		AcceptedAction:         api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE,
		AuthorizationResource:  workspaceResource(a.WorkspaceID),
		ContinuationResources: []*api.AuthorizationResource{
			workspaceResource(a.WorkspaceID),
			{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_SUBSCRIPTION, Id: proto.String(a.SubscriptionID)},
		},
	}, nil
}

func defaultRuntimeReqString(r api.QuoteRuntimeReadbackRequirementEnum) string {
	if r == api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED {
		return "required"
	}
	return "not_applicable"
}
