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
	"opl-cloud/services/internal/ownerstore"
)

type planChangeResult struct {
	GrantID                string          `json:"grantId,omitempty"`
	Acceptance             json.RawMessage `json:"acceptance,omitempty"`
	ExecutionPlan          json.RawMessage `json:"executionPlan,omitempty"`
	ResourceSetID          string          `json:"resourceSetId,omitempty"`
	ExpectedResourceVer    string          `json:"expectedResourceVersion,omitempty"`
	ExecutionEpoch         int64           `json:"executionEpoch,omitempty"`
	WalletChargeOp         json.RawMessage `json:"walletChargeOp,omitempty"`
	FundingReceipt         json.RawMessage `json:"fundingReceipt,omitempty"`
	FabricOperationID      string          `json:"fabricOperationId,omitempty"`
	FabricResourceActionID string          `json:"fabricResourceActionId,omitempty"`
	ServeReadback          json.RawMessage `json:"serveReadback,omitempty"`
	FailureReceiptID       string          `json:"failureReceiptId,omitempty"`
	FailureFenceReceiptID  string          `json:"failureFenceReceiptId,omitempty"`
	WalletRefundOp         json.RawMessage `json:"walletRefundOp,omitempty"`
	RefundReceiptID        string          `json:"refundReceiptId,omitempty"`
	AppliedReceiptID       string          `json:"appliedReceiptId,omitempty"`
}

func decodePlanChangeOrder(op ownerstore.Operation) (acceptedPlanChangeOrder, planChangeResult, error) {
	var order acceptedPlanChangeOrder
	var result planChangeResult
	if json.Unmarshal(op.AcceptedInput, &order) != nil {
		return acceptedPlanChangeOrder{}, planChangeResult{}, status.Error(codes.DataLoss, "stored Workspace PlanChange input is invalid")
	}
	if len(op.Result) > 0 && json.Unmarshal(op.Result, &result) != nil {
		return acceptedPlanChangeOrder{}, planChangeResult{}, status.Error(codes.DataLoss, "stored Workspace PlanChange result is invalid")
	}
	return order, result, nil
}

func (s *Service) acquirePlanChangeLease(ctx context.Context, operationID string) (ownerstore.Operation, string, func(), error) {
	op, err := s.Store.ReadOperation(ctx, operationID)
	if err != nil {
		return ownerstore.Operation{}, "", nil, dbError(err)
	}
	if op.Terminal() {
		return op, "", nil, nil
	}
	token := id("lease_")
	var leased string
	err = s.Store.DB().QueryRowContext(ctx, `UPDATE workspace.operations SET worker_lease_token=$2,worker_lease_until=now()+interval '60 seconds'
		WHERE id=$1 AND status NOT IN ('succeeded','failed','cancelled') AND (worker_lease_until IS NULL OR worker_lease_until<now()) RETURNING id`, operationID, token).Scan(&leased)
	if errors.Is(err, sql.ErrNoRows) {
		return op, "", nil, nil
	}
	if err != nil {
		return ownerstore.Operation{}, "", nil, dbError(err)
	}
	cleanup := func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer releaseCancel()
		_, _ = s.Store.DB().ExecContext(releaseCtx, `UPDATE workspace.operations SET worker_lease_token=NULL,worker_lease_until=NULL WHERE id=$1 AND worker_lease_token=$2`, operationID, token)
	}
	op, err = s.Store.ReadOperation(ctx, operationID)
	if err != nil {
		cleanup()
		return ownerstore.Operation{}, "", nil, dbError(err)
	}
	return op, token, cleanup, nil
}

func (s *Service) checkpointPlanChange(ctx context.Context, op ownerstore.Operation, token, step, stage, state, observation, ownerRef, code string, result planChangeResult) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "PlanChange result cannot be encoded")
	}
	return s.checkpointBytes(ctx, op, token, step, stage, state, observation, observation, ownerRef, code, code, raw, stepRetryDelay)
}

func (s *Service) updatePlanChangeRow(ctx context.Context, op ownerstore.Operation, token, planChangeID, pcStatus, observation, errCode string, chargeOpID, oblID, execOpID string, actual planChangeActualOutcome) error {
	actualBytes, err := json.Marshal(actual)
	if err != nil {
		return status.Error(codes.Internal, "PlanChange outcome cannot be encoded")
	}
	res, err := s.Store.DB().ExecContext(ctx, `
		UPDATE workspace.plan_changes
		SET status = $2,
		    observation_result = $3,
		    error_code = NULLIF($4, ''),
		    charge_operation_id = COALESCE(NULLIF($5, ''), charge_operation_id),
		    next_period_obligation_id = COALESCE(NULLIF($6, ''), next_period_obligation_id),
		    execution_operation_id = COALESCE(NULLIF($7, ''), execution_operation_id),
		    actual_outcome = $8,
		    updated_at = now()
		WHERE id = $1
		  AND status NOT IN ('applied','failed','cancelled')
		  AND EXISTS (
		      SELECT 1 FROM workspace.operations wop
		      WHERE wop.id = $9
		        AND wop.worker_lease_token = $10
		        AND wop.worker_lease_until > now()
		        AND wop.status NOT IN ('succeeded','failed','cancelled')
		  )`, planChangeID, pcStatus, observation, errCode, chargeOpID, oblID, execOpID, actualBytes, op.ID, token)
	return fenced(res, err)
}

func (s *Service) updateObligationFenced(ctx context.Context, op ownerstore.Operation, token, query string, args ...any) error {
	res, err := s.Store.DB().ExecContext(ctx, query+`
	  AND status <> 'confirmed'
	  AND EXISTS (
	      SELECT 1 FROM workspace.operations wop
	      WHERE wop.id = $`+fmt.Sprint(len(args)+1)+`
	        AND wop.worker_lease_token = $`+fmt.Sprint(len(args)+2)+`
	        AND wop.worker_lease_until > now()
	        AND wop.status NOT IN ('succeeded','failed','cancelled')
	  )`, append(args, op.ID, token)...)
	if err != nil {
		return dbError(err)
	}
	_, _ = res.RowsAffected()
	return nil
}

func (s *Service) resumePlanChange(ctx context.Context, operationID string) error {
	ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	op, token, cleanup, err := s.acquirePlanChangeLease(ctx, operationID)
	if err != nil || token == "" {
		return err
	}
	defer cleanup()

	order, result, err := decodePlanChangeOrder(op)
	if err != nil {
		return err
	}
	offer := &api.QuoteAcceptance{}
	if protojson.Unmarshal(order.Quote, offer) != nil || offer.GetQuote().GetId() == "" || offer.GetResourcePlan() == nil || offer.GetQuote().GetPlanChangeCalculation() == nil {
		return status.Error(codes.DataLoss, "stored Workspace resize quote is invalid")
	}
	planChangeID := op.ResourceID

	if result.GrantID == "" {
		ev, err := resizeEvidence(op)
		if err != nil {
			return err
		}
		req := &api.AcceptedOperationGrantRequest{
			AuthorizationContextId: order.AuthorizationContextID,
			OwnerCommitEvidence:    ev,
			AllowedActions:         resizeContinuationActions,
		}
		if err = s.beginStep(ctx, op, token, "grant", 0, "tenant", "quote_binding", req); err != nil {
			return err
		}
		grant, grantErr := s.Identity.IssueAcceptedOperationGrant(ctx, req)
		if grantErr != nil {
			_ = s.checkpointPlanChange(ctx, op, token, "grant", "quote_binding", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
			return grantErr
		}
		if grant.GetId() == "" || grant.GetAcceptedOperationId() != op.ID || grant.GetResourceId() != planChangeID ||
			grant.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE {
			return status.Error(codes.DataLoss, "accepted grant does not identify the Workspace PlanChange")
		}
		result.GrantID = grant.GetId()
		if err = s.checkpointPlanChange(ctx, op, token, "grant", "quote_binding", "running", "confirmed", grant.GetId(), "", result); err != nil {
			return err
		}
	}

	accepted := &api.QuoteAcceptance{}
	if len(result.Acceptance) == 0 {
		calc := offer.GetQuote().GetPlanChangeCalculation()
		srcVer := calc.GetSourceSubscriptionVersion()
		req := &api.AcceptQuoteRequest{
			Context:                   continuation(op, result.GrantID, "accept_quote"),
			QuoteId:                   offer.GetQuote().GetId(),
			WorkspaceId:               order.WorkspaceID,
			ObligationId:              op.ID,
			PlanChangeId:              proto.String(planChangeID),
			SourceSubscriptionVersion: &srcVer,
		}
		if err = s.beginStep(ctx, op, token, "accept_quote", 1, "resource_catalog", "quote_binding", req); err != nil {
			return err
		}
		accepted, err = s.Catalog.AcceptQuote(ctx, req)
		if err != nil {
			switch status.Code(err) {
			case codes.FailedPrecondition, codes.AlreadyExists, codes.InvalidArgument, codes.NotFound:
				errCode := "PLAN_CHANGE_QUOTE_STALE"
				if strings.Contains(strings.ToLower(err.Error()), "version") {
					errCode = "SUBSCRIPTION_VERSION_CONFLICT"
				}
				if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "failed", "rejected", errCode, "", "", "", planChangeActualOutcome{
					DeliveryOutcome: "failed",
					ResourceOutcome: "unchanged",
				}); fenceErr != nil {
					return fenceErr
				}
				return s.checkpointPlanChange(ctx, op, token, "accept_quote", "quote_binding", "failed", "rejected", "", errCode, result)
			default:
				_ = s.checkpointPlanChange(ctx, op, token, "accept_quote", "quote_binding", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
				return err
			}
		}
		if err = validateResizeAcceptance(op.ID, order.WorkspaceID, offer, accepted); err != nil {
			return s.checkpointPlanChange(ctx, op, token, "accept_quote", "quote_binding", "needs_attention", "rejected", "", "VALIDATION_FAILED", result)
		}
		result.Acceptance = wire(accepted)
		if err = s.checkpointPlanChange(ctx, op, token, "accept_quote", "quote_binding", "running", "confirmed", accepted.GetAcceptanceId(), "", result); err != nil {
			return err
		}
	} else if protojson.Unmarshal(result.Acceptance, accepted) != nil {
		return status.Error(codes.DataLoss, "stored Workspace resize acceptance is invalid")
	}

	calc := accepted.GetQuote().GetPlanChangeCalculation()
	if calc.GetKind() == api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_DOWNGRADE_NEXT_PERIOD {
		return s.commitScheduledDowngrade(ctx, op, token, order, accepted, result, planChangeID)
	}
	return s.executeAcceptedPlanChange(ctx, op, token, order, accepted, &result, planChangeID, false)
}

func validateResizeAcceptance(obligationID, workspaceID string, offer, accepted *api.QuoteAcceptance) error {
	expected := proto.Clone(offer.GetQuote()).(*api.Quote)
	expected.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED
	if accepted.GetAcceptanceId() == "" || accepted.GetSnapshotDigest() == "" ||
		accepted.GetObligationId() != obligationID || accepted.GetWorkspaceId() != workspaceID ||
		!proto.Equal(expected, accepted.GetQuote()) || !proto.Equal(offer.GetResourcePlan(), accepted.GetResourcePlan()) {
		return status.Error(codes.DataLoss, "Catalog resize acceptance differs from the committed PlanChange order")
	}
	return nil
}

func (s *Service) commitScheduledDowngrade(ctx context.Context, op ownerstore.Operation, token string, order acceptedPlanChangeOrder, accepted *api.QuoteAcceptance, result planChangeResult, planChangeID string) error {
	calc := accepted.GetQuote().GetPlanChangeCalculation()
	if s.FabricPlanTransition != nil && len(result.ExecutionPlan) == 0 {
		epReq := &api.ReadProviderExecutionPlanRequest{
			Context:     continuation(op, result.GrantID, "read_execution_plan"),
			WorkspaceId: order.WorkspaceID,
			Reference: &api.ProviderPlanChangeExecutionPlanReference{
				Id:     calc.GetExecutionPlanId(),
				Digest: calc.GetExecutionPlanDigest(),
			},
		}
		if err := s.beginStep(ctx, op, token, "read_execution_plan", 2, "fabric", "resource_preflight", epReq); err != nil {
			return err
		}
		ep, err := s.FabricPlanTransition.ReadExecutionPlan(ctx, epReq)
		if err != nil {
			return s.checkpointPlanChange(ctx, op, token, "read_execution_plan", "resource_preflight", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
		}
		result.ExecutionPlan = wire(ep)
		result.ResourceSetID = ep.GetSourceResourceSetId()
	}

	nextStart := accepted.GetQuote().GetPlanChangeCalculation().GetPeriodEnd().AsTime().UTC()
	nextEnd := accepted.GetQuote().GetPlanChangeCalculation().GetNextPeriod().GetPeriodEnd().AsTime().UTC()
	oblID := derivedID("obl-", planChangeID)
	billingKey := "billing-plan-change:" + planChangeID
	acceptedBytes := wire(accepted)
	rawRes, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "encode scheduled PlanChange result")
	}
	actualBytes, _ := json.Marshal(planChangeActualOutcome{
		ChargeStatus:       "not_required",
		DeliveryOutcome:    "pending",
		ResourceOutcome:    "unchanged",
		RuntimeReadbackReq: defaultRuntimeReqString(accepted.GetQuote().GetRuntimeReadbackRequirement()),
	})

	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()

	var currentOblID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO workspace.subscription_period_obligations (
			id, subscription_id, workspace_id, plan_change_id,
			period_start, period_end, target_compute_plan_id, target_storage_plan_id,
			target_price_policy_version_id, amount_usd_micros, accepted_pricing_snapshot,
			status, billing_key, quote_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'awaiting_payment',$12,$13)
		ON CONFLICT (subscription_id, period_start) DO UPDATE SET
			plan_change_id = EXCLUDED.plan_change_id,
			target_compute_plan_id = EXCLUDED.target_compute_plan_id,
			target_storage_plan_id = EXCLUDED.target_storage_plan_id,
			target_price_policy_version_id = EXCLUDED.target_price_policy_version_id,
			amount_usd_micros = EXCLUDED.amount_usd_micros,
			accepted_pricing_snapshot = EXCLUDED.accepted_pricing_snapshot,
			quote_id = EXCLUDED.quote_id,
			billing_key = EXCLUDED.billing_key,
			status = 'awaiting_payment',
			error_code = NULL,
			version = workspace.subscription_period_obligations.version + 1,
			updated_at = now()
		WHERE workspace.subscription_period_obligations.status IN ('awaiting_payment','failed')
		RETURNING id`,
		oblID, order.SubscriptionID, order.WorkspaceID, planChangeID,
		nextStart, nextEnd, calc.GetTargetComputePlanId(), calc.GetTargetStoragePlanId(),
		calc.GetTargetPricePolicyVersionId(), calc.GetNextPeriod().GetTotalUsdMicros(), acceptedBytes,
		billingKey, accepted.GetQuote().GetId()).Scan(&currentOblID)
	if errors.Is(err, sql.ErrNoRows) {
		return status.Error(codes.FailedPrecondition, "next-period obligation is already accepted or confirmed")
	}
	if err != nil {
		return dbError(err)
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE workspace.plan_changes
		SET status = 'scheduled',
		    next_period_obligation_id = $2,
		    observation_result = 'confirmed',
		    actual_outcome = $3,
		    error_code = NULL,
		    updated_at = now()
		WHERE id = $1 AND status IN ('requested','scheduled')`,
		planChangeID, currentOblID, actualBytes); err != nil {
		return dbError(err)
	}
	completed, err := tx.ExecContext(ctx, `
		UPDATE workspace.operations
		SET result = $3, status = 'succeeded', stage = 'plan_change_commit',
		    observation_result = 'confirmed', error_code = NULL,
		    updated_at = now(), completed_at = now()
		WHERE id = $1 AND worker_lease_token = $2 AND worker_lease_until > now()
		  AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token, rawRes)
	if err = fenced(completed, err); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(err)
	}
	return nil
}

func (s *Service) sweepScheduledPlanChanges(ctx context.Context) error {
	now := s.lifecycleNow().UTC()
	rows, err := s.Store.DB().QueryContext(ctx, `
		SELECT pc.id, pc.workspace_id, pc.tenant_id, pc.next_period_obligation_id,
		       op.actor_id, op.accepted_input
		FROM workspace.plan_changes pc
		JOIN workspace.workspaces w ON w.id = pc.workspace_id
		JOIN workspace.subscriptions s ON s.id = pc.source_subscription_id
		JOIN workspace.operations op ON op.id = pc.operation_id
		WHERE pc.kind = 'downgrade_next_period'
		  AND pc.status IN ('scheduled','awaiting_payment')
		  AND pc.planned_effective_at <= $1
		  AND pc.execution_operation_id IS NULL
		  AND w.status = 'active'
		  AND s.renewal_mode = 'automatic'
		  AND s.renewal_consent_id IS NOT NULL
		  AND trim(s.renewal_consent_id) <> ''
		ORDER BY pc.planned_effective_at ASC, pc.id ASC
		LIMIT 20`, now)
	if err != nil {
		return dbError(err)
	}
	type duePlanChange struct {
		id, workspaceID, tenantID, oblID, actorID string
		acceptedInput                             []byte
	}
	var due []duePlanChange
	for rows.Next() {
		var d duePlanChange
		var obl sql.NullString
		if scanErr := rows.Scan(&d.id, &d.workspaceID, &d.tenantID, &obl, &d.actorID, &d.acceptedInput); scanErr != nil {
			rows.Close()
			return dbError(scanErr)
		}
		d.oblID = obl.String
		due = append(due, d)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return dbError(err)
	}
	rows.Close()

	for _, item := range due {
		tx, err := s.Store.DB().BeginTx(ctx, nil)
		if err != nil {
			return dbError(err)
		}
		var curStatus sql.NullString
		var curExecOp sql.NullString
		err = tx.QueryRowContext(ctx, `
			SELECT pc.status, pc.execution_operation_id
			FROM workspace.plan_changes pc
			JOIN workspace.workspaces w ON w.id = pc.workspace_id
			JOIN workspace.subscriptions s ON s.id = pc.source_subscription_id
			WHERE pc.id = $1
			  AND w.status = 'active'
			  AND s.renewal_mode = 'automatic'
			  AND s.renewal_consent_id IS NOT NULL
			FOR UPDATE OF pc`, item.id).Scan(&curStatus, &curExecOp)
		if errors.Is(err, sql.ErrNoRows) || curExecOp.Valid || (curStatus.String != "scheduled" && curStatus.String != "awaiting_payment") {
			tx.Rollback()
			continue
		}
		if err != nil {
			tx.Rollback()
			return dbError(err)
		}
		execOpID := id("op_")
		if _, err = s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
			ID:            execOpID,
			TenantID:      item.tenantID,
			ActorID:       item.actorID,
			Kind:          applyScheduledPlanChangeKind,
			ResourceID:    item.id,
			Stage:         "target_period_payment",
			RequestID:     "sched-exec:" + item.id,
			AcceptedInput: item.acceptedInput,
		}); err != nil {
			tx.Rollback()
			return dbError(err)
		}
		if _, err = tx.ExecContext(ctx, `
			UPDATE workspace.plan_changes
			SET status = 'awaiting_payment', execution_operation_id = $2, updated_at = now()
			WHERE id = $1`, item.id, execOpID); err != nil {
			tx.Rollback()
			return dbError(err)
		}
		if item.oblID != "" {
			if _, err = tx.ExecContext(ctx, `
				UPDATE workspace.subscription_period_obligations
				SET operation_id = COALESCE(operation_id, $2), version = version + 1, updated_at = now()
				WHERE id = $1`, item.oblID, execOpID); err != nil {
				tx.Rollback()
				return dbError(err)
			}
		}
		if err = tx.Commit(); err != nil {
			return dbError(err)
		}
	}
	return nil
}

func (s *Service) resumeScheduledPlanChange(ctx context.Context, operationID string) error {
	ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	op, token, cleanup, err := s.acquirePlanChangeLease(ctx, operationID)
	if err != nil || token == "" {
		return err
	}
	defer cleanup()

	order, result, err := decodePlanChangeOrder(op)
	if err != nil {
		return err
	}
	planChangeID := op.ResourceID

	var (
		oblID, consentID, currentPeriodID sql.NullString
		oblSnapshotRaw                    []byte
	)
	err = s.Store.DB().QueryRowContext(ctx, `
		SELECT pc.next_period_obligation_id, o.accepted_pricing_snapshot,
		       s.renewal_consent_id, pc.source_period_id
		FROM workspace.plan_changes pc
		JOIN workspace.subscriptions s ON s.id = pc.source_subscription_id
		LEFT JOIN workspace.subscription_period_obligations o ON o.id = pc.next_period_obligation_id
		WHERE pc.id = $1`, planChangeID).Scan(&oblID, &oblSnapshotRaw, &consentID, &currentPeriodID)
	if err != nil {
		return dbError(err)
	}

	if result.GrantID == "" {
		ev, err := scheduledPlanChangeEvidence(op)
		if err != nil {
			return err
		}
		req := &api.AcceptedOperationGrantRequest{
			AuthorizationContextId: order.ScheduledAuthorizationContextID,
			OwnerCommitEvidence:    ev,
			AllowedActions:         scheduledPlanChangeContinuationActions,
		}
		if consentID.Valid && consentID.String != "" && currentPeriodID.Valid && currentPeriodID.String != "" {
			req.RenewalConsentId = proto.String(consentID.String)
			req.SubscriptionPeriodId = proto.String(currentPeriodID.String)
		}
		if err = s.beginStep(ctx, op, token, "grant", 0, "tenant", "target_period_payment", req); err != nil {
			return err
		}
		grant, grantErr := s.Identity.IssueAcceptedOperationGrant(ctx, req)
		if grantErr != nil {
			if status.Code(grantErr) == codes.PermissionDenied {
				if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "failed", "rejected", "OWNER_CAPABILITY_UNAVAILABLE", "", "", op.ID, planChangeActualOutcome{
					DeliveryOutcome: "failed",
					ResourceOutcome: "unchanged",
				}); fenceErr != nil {
					return fenceErr
				}
				if oblID.Valid && oblID.String != "" {
					_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET status='failed',error_code='OWNER_CAPABILITY_UNAVAILABLE',version=version+1,updated_at=now() WHERE id=$1 AND status='awaiting_payment'`, oblID.String)
				}
				return s.checkpointPlanChange(ctx, op, token, "grant", "target_period_payment", "failed", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", result)
			}
			_ = s.checkpointPlanChange(ctx, op, token, "grant", "target_period_payment", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", result)
			return grantErr
		}
		if grant.GetId() == "" || grant.GetAcceptedOperationId() != op.ID || grant.GetResourceId() != planChangeID ||
			grant.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE {
			return status.Error(codes.DataLoss, "accepted scheduled PlanChange grant does not identify the obligation")
		}
		result.GrantID = grant.GetId()
		if err = s.checkpointPlanChange(ctx, op, token, "grant", "target_period_payment", "running", "confirmed", grant.GetId(), "", result); err != nil {
			return err
		}
	}

	accepted := &api.QuoteAcceptance{}
	if len(result.Acceptance) > 0 {
		if protojson.Unmarshal(result.Acceptance, accepted) != nil {
			return status.Error(codes.DataLoss, "stored scheduled acceptance is invalid")
		}
	} else if len(oblSnapshotRaw) > 0 {
		if protojson.Unmarshal(oblSnapshotRaw, accepted) != nil {
			return status.Error(codes.DataLoss, "stored period obligation acceptance is invalid")
		}
		result.Acceptance = wire(accepted)
	} else {
		return status.Error(codes.FailedPrecondition, "scheduled PlanChange has no accepted target quote")
	}

	return s.executeAcceptedPlanChange(ctx, op, token, order, accepted, &result, planChangeID, true)
}

func (s *Service) executeAcceptedPlanChange(ctx context.Context, op ownerstore.Operation, token string, order acceptedPlanChangeOrder, accepted *api.QuoteAcceptance, result *planChangeResult, planChangeID string, isScheduled bool) error {
	calc := accepted.GetQuote().GetPlanChangeCalculation()
	if calc == nil {
		return status.Error(codes.DataLoss, "PlanChange calculation is missing")
	}
	reqRuntime := accepted.GetQuote().GetRuntimeReadbackRequirement() == api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED

	var (
		subVersion     int64
		renewalMode    string
		renewalConsent sql.NullString
		nextOblID      sql.NullString
		wsVersion      int64
	)
	err := s.Store.DB().QueryRowContext(ctx, `
		SELECT s.version, s.renewal_mode, s.renewal_consent_id, pc.next_period_obligation_id, w.version
		FROM workspace.plan_changes pc
		JOIN workspace.subscriptions s ON s.id = pc.source_subscription_id
		JOIN workspace.workspaces w ON w.id = pc.workspace_id
		WHERE pc.id = $1`, planChangeID).
		Scan(&subVersion, &renewalMode, &renewalConsent, &nextOblID, &wsVersion)
	if err != nil {
		return dbError(err)
	}
	if subVersion != calc.GetSourceSubscriptionVersion() {
		errCode := "SUBSCRIPTION_VERSION_CONFLICT"
		if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "failed", "rejected", errCode, "", "", "", planChangeActualOutcome{
			DeliveryOutcome: "failed",
			ResourceOutcome: "unchanged",
		}); fenceErr != nil {
			return fenceErr
		}
		return s.checkpointPlanChange(ctx, op, token, "precheck", "quote_binding", "failed", "rejected", "", errCode, *result)
	}

	// Step A: ExecutionPlan & current confirmed Fabric ResourceSet/version.
	execPlan := &api.ProviderPlanChangeExecutionPlan{}
	if len(result.ExecutionPlan) == 0 || result.ResourceSetID == "" || result.ExpectedResourceVer == "" || result.ExecutionEpoch == 0 {
		if s.FabricPlanTransition == nil {
			return s.checkpointPlanChange(ctx, op, token, "read_execution_plan", "resource_preflight", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
		}
		epReq := &api.ReadProviderExecutionPlanRequest{
			Context:     continuation(op, result.GrantID, "read_execution_plan"),
			WorkspaceId: order.WorkspaceID,
			Reference: &api.ProviderPlanChangeExecutionPlanReference{
				Id:     calc.GetExecutionPlanId(),
				Digest: calc.GetExecutionPlanDigest(),
			},
		}
		if err = s.beginStep(ctx, op, token, "read_execution_plan", 2, "fabric", "resource_preflight", epReq); err != nil {
			return err
		}
		execPlan, err = s.FabricPlanTransition.ReadExecutionPlan(ctx, epReq)
		if err != nil {
			if status.Code(err) == codes.FailedPrecondition || status.Code(err) == codes.NotFound {
				if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "failed", "rejected", "PLAN_CHANGE_QUOTE_STALE", "", "", "", planChangeActualOutcome{
					DeliveryOutcome: "failed",
					ResourceOutcome: "unchanged",
				}); fenceErr != nil {
					return fenceErr
				}
				return s.checkpointPlanChange(ctx, op, token, "read_execution_plan", "resource_preflight", "failed", "rejected", "", "PLAN_CHANGE_QUOTE_STALE", *result)
			}
			return s.checkpointPlanChange(ctx, op, token, "read_execution_plan", "resource_preflight", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
		}
		if execPlan.GetWorkspaceId() != order.WorkspaceID || !proto.Equal(execPlan.GetTarget(), accepted.GetResourcePlan()) {
			return status.Error(codes.DataLoss, "Fabric execution plan disagrees with accepted PlanChange")
		}
		rbReq := &api.ResourceReadbackRequest{
			Context:       continuation(op, result.GrantID, "read_resources"),
			ResourceSetId: execPlan.GetSourceResourceSetId(),
		}
		rb, rbErr := s.Fabric.ReadResources(ctx, rbReq)
		if rbErr != nil || rb.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || rb.GetAbsenceConfirmed() || rb.GetResourceVersion() == "" {
			return s.checkpointPlanChange(ctx, op, token, "read_resources", "resource_preflight", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
		}
		var maxRecordedEpoch int64
		if err = s.Store.DB().QueryRowContext(ctx, `
			SELECT COALESCE(MAX(NULLIF(actual_outcome->>'executionEpoch','')::bigint), 1)
			FROM workspace.plan_changes
			WHERE workspace_id = $1`, order.WorkspaceID).Scan(&maxRecordedEpoch); err != nil {
			return dbError(err)
		}
		result.ExecutionPlan = wire(execPlan)
		result.ResourceSetID = rb.GetResourceSetId()
		result.ExpectedResourceVer = rb.GetResourceVersion()
		result.ExecutionEpoch = maxRecordedEpoch + 1
		if err = s.checkpointPlanChange(ctx, op, token, "read_execution_plan", "resource_preflight", "running", "confirmed", execPlan.GetReference().GetId(), "", *result); err != nil {
			return err
		}
	} else if protojson.Unmarshal(result.ExecutionPlan, execPlan) != nil {
		return status.Error(codes.DataLoss, "stored execution plan is invalid")
	}

	// Step B: Funding Settlement & Ledger Receipt BEFORE dispatching Fabric resize.
	chargeAmount := calc.GetChargeUsdMicros()
	paymentStage := "supplement_payment"
	if isScheduled {
		chargeAmount = calc.GetNextPeriod().GetTotalUsdMicros()
		paymentStage = "target_period_payment"
	}
	var walletOp *api.WalletOperation
	if chargeAmount == 0 {
		if len(result.FundingReceipt) == 0 {
			if s.LedgerPlanChange == nil {
				return s.checkpointPlanChange(ctx, op, token, "funding_receipt", paymentStage, "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			evKind := api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_UPGRADE_IMMEDIATE
			if isScheduled {
				evKind = api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD
			}
			recReq := &api.AppendPlanChangeReceiptRequest{
				Context:             continuation(op, result.GrantID, "funding_receipt"),
				Kind:                api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE,
				Evidence:            buildPlanChangeEvidence(order.WorkspaceID, planChangeID, accepted.GetQuote().GetId(), calc, evKind, api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_SCHEDULED, api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_PENDING, api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNCHANGED, 0, "", result.ExecutionEpoch, reqRuntime, "", time.Now().UTC()),
				AcceptedCalculation: calc,
				OwnerEvidenceReference: planChangeID,
			}
			if err = s.beginStep(ctx, op, token, "funding_receipt", 3, "ledger", paymentStage, recReq); err != nil {
				return err
			}
			rec, recErr := s.LedgerPlanChange.AppendPlanChangeReceipt(ctx, recReq)
			if recErr != nil {
				return s.checkpointPlanChange(ctx, op, token, "funding_receipt", paymentStage, "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			result.FundingReceipt = wire(rec)
			if err = s.checkpointPlanChange(ctx, op, token, "funding_receipt", paymentStage, "running", "confirmed", rec.GetId(), "", *result); err != nil {
				return err
			}
		}
	} else {
		var needWallet bool
		if len(result.WalletChargeOp) > 0 {
			walletOp = &api.WalletOperation{}
			if protojson.Unmarshal(result.WalletChargeOp, walletOp) != nil {
				return status.Error(codes.DataLoss, "stored PlanChange wallet operation is invalid")
			}
			if walletOp.GetStatus() == api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REJECTED {
				return s.markPaymentFailed(ctx, op, token, planChangeID, nextOblID.String, *result, paymentStage)
			}
			if walletOp.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED {
				needWallet = true
			}
		} else {
			needWallet = true
		}
		if needWallet {
			if isScheduled && len(result.WalletChargeOp) == 0 && (renewalMode != "automatic" || !renewalConsent.Valid || strings.TrimSpace(renewalConsent.String) == "") {
				if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "failed", "rejected", "OWNER_CAPABILITY_UNAVAILABLE", "", nextOblID.String, op.ID, planChangeActualOutcome{
					NextPeriodChargeStatus: "rejected",
					DeliveryOutcome:        "failed",
					ResourceOutcome:        "unchanged",
				}); fenceErr != nil {
					return fenceErr
				}
				if nextOblID.Valid && nextOblID.String != "" {
					_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET status='failed',error_code='OWNER_CAPABILITY_UNAVAILABLE',version=version+1,updated_at=now() WHERE id=$1 AND status IN ('awaiting_payment','accepted')`, nextOblID.String)
				}
				return s.checkpointPlanChange(ctx, op, token, "debit_period", paymentStage, "failed", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", *result)
			}
			if s.GatewayPlanChange == nil {
				return s.checkpointPlanChange(ctx, op, token, "debit_plan_change", paymentStage, "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			var chargeResp *api.WalletOperation
			var chargeErr error
			if isScheduled {
				if nextOblID.Valid && nextOblID.String != "" {
					_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET status='accepted',payment_accepted_at=COALESCE(payment_accepted_at,now()),updated_at=now() WHERE id=$1 AND status='awaiting_payment'`, nextOblID.String)
				}
				cmd := &api.ScheduledPeriodChargeCommand{
					Context:                    continuation(op, result.GrantID, "debit_scheduled_period"),
					WorkspaceId:                order.WorkspaceID,
					PlanChangeId:               planChangeID,
					SubscriptionId:             order.SubscriptionID,
					PeriodObligationId:         nextOblID.String,
					PeriodStart:                calc.GetNextPeriod().GetPeriodStart(),
					PeriodEnd:                  calc.GetNextPeriod().GetPeriodEnd(),
					AcceptedTargetQuoteId:      accepted.GetQuote().GetId(),
					TargetPricePolicyVersionId: calc.GetTargetPricePolicyVersionId(),
					AmountUsdMicros:            chargeAmount,
					RenewalConsentId:           proto.String(renewalConsent.String),
				}
				if err = s.beginStep(ctx, op, token, "debit_scheduled_period", 3, "gateway", paymentStage, cmd); err != nil {
					return err
				}
				chargeResp, chargeErr = s.GatewayPlanChange.DebitScheduledPeriod(ctx, cmd)
			} else {
				cmd := &api.PlanChangeSupplementChargeCommand{
					Context:                       continuation(op, result.GrantID, "debit_supplement"),
					WorkspaceId:                   order.WorkspaceID,
					PlanChangeId:                  planChangeID,
					SubscriptionPeriodId:          calc.GetSourcePeriodId(),
					QuoteAcceptanceId:             accepted.GetAcceptanceId(),
					OriginalChargeIdentity:        "pc-supp:" + planChangeID,
					AmountUsdMicros:               chargeAmount,
					CoverageStart:                 calc.GetQuoteAt(),
					CoverageEnd:                   calc.GetPeriodEnd(),
					PolicyVersion:                 "workspace-plan-change-v1",
					SourceSubscriptionVersion:     calc.GetSourceSubscriptionVersion(),
					CoverageStartMilliseconds:     calc.GetQuoteAtMilliseconds(),
					CoverageEndMilliseconds:       calc.GetPeriodEndMilliseconds(),
					SourceFinancialSnapshotDigest: calc.GetSourceFinancialSnapshotDigest(),
				}
				if err = s.beginStep(ctx, op, token, "debit_supplement", 3, "gateway", paymentStage, cmd); err != nil {
					return err
				}
				chargeResp, chargeErr = s.GatewayPlanChange.DebitSupplement(ctx, cmd)
			}
			if chargeErr != nil {
				switch status.Code(chargeErr) {
				case codes.FailedPrecondition, codes.InvalidArgument, codes.NotFound:
					if len(result.WalletChargeOp) == 0 {
						return s.markPaymentFailed(ctx, op, token, planChangeID, nextOblID.String, *result, paymentStage)
					}
				}
				return s.checkpointPlanChange(ctx, op, token, "debit_plan_change", paymentStage, "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			result.WalletChargeOp = wire(chargeResp)
			walletOp = chargeResp
			switch chargeResp.GetStatus() {
			case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED:
				if !isScheduled {
					if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "awaiting_payment", "unknown", "", chargeResp.GetId(), "", "", planChangeActualOutcome{
						ChargeStatus:    "confirmed",
						DeliveryOutcome: "pending",
						ResourceOutcome: "unchanged",
					}); fenceErr != nil {
						return fenceErr
					}
				} else if nextOblID.Valid && nextOblID.String != "" {
					_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET wallet_operation_id=$2,status='accepted',payment_accepted_at=COALESCE(payment_accepted_at,now()),updated_at=now() WHERE id=$1`, nextOblID.String, chargeResp.GetId())
				}
				if err = s.checkpointPlanChange(ctx, op, token, "debit_plan_change", paymentStage, "running", "confirmed", chargeResp.GetId(), "", *result); err != nil {
					return err
				}
			case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REJECTED:
				return s.markPaymentFailed(ctx, op, token, planChangeID, nextOblID.String, *result, paymentStage)
			default:
				if isScheduled && nextOblID.Valid && nextOblID.String != "" {
					_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET wallet_operation_id=COALESCE($2,wallet_operation_id),status='needs_attention',updated_at=now() WHERE id=$1`, nextOblID.String, chargeResp.GetId())
				}
				return s.checkpointPlanChange(ctx, op, token, "debit_plan_change", paymentStage, "awaiting_confirmation", "unknown", chargeResp.GetId(), "DEPENDENCY_UNAVAILABLE", *result)
			}
		}

		if len(result.FundingReceipt) == 0 {
			if s.LedgerPlanChange == nil {
				return s.checkpointPlanChange(ctx, op, token, "funding_receipt", paymentStage, "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			recKind := api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE
			evKind := api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_UPGRADE_IMMEDIATE
			if isScheduled {
				recKind = api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT
				evKind = api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD
			}
			recReq := &api.AppendPlanChangeReceiptRequest{
				Context:             continuation(op, result.GrantID, "funding_receipt"),
				Kind:                recKind,
				Evidence:            buildPlanChangeEvidence(order.WorkspaceID, planChangeID, accepted.GetQuote().GetId(), calc, evKind, api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_SCHEDULED, api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_PENDING, api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNCHANGED, chargeAmount, walletOp.GetId(), result.ExecutionEpoch, reqRuntime, "", time.Now().UTC()),
				AcceptedCalculation: calc,
				OwnerEvidenceReference: planChangeID,
			}
			if err = s.beginStep(ctx, op, token, "funding_receipt", 4, "ledger", paymentStage, recReq); err != nil {
				return err
			}
			rec, recErr := s.LedgerPlanChange.AppendPlanChangeReceipt(ctx, recReq)
			if recErr != nil {
				return s.checkpointPlanChange(ctx, op, token, "funding_receipt", paymentStage, "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			result.FundingReceipt = wire(rec)
			if err = s.checkpointPlanChange(ctx, op, token, "funding_receipt", paymentStage, "running", "confirmed", rec.GetId(), "", *result); err != nil {
				return err
			}
		}
	}

	fundingRec := &api.Receipt{}
	if protojson.Unmarshal(result.FundingReceipt, fundingRec) != nil || fundingRec.GetId() == "" {
		return status.Error(codes.DataLoss, "stored PlanChange funding receipt is invalid")
	}
	var fundingEvidence *api.PlanChangeFundingEvidence
	if chargeAmount == 0 {
		fundingEvidence = &api.PlanChangeFundingEvidence{
			Funding: &api.PlanChangeFundingEvidence_ZeroAmount{
				ZeroAmount: &api.ZeroAmountPlanChangeEvidence{ZeroAmountReceiptId: fundingRec.GetId()},
			},
		}
	} else {
		fundingEvidence = &api.PlanChangeFundingEvidence{
			Funding: &api.PlanChangeFundingEvidence_ConfirmedCharge{
				ConfirmedCharge: &api.ConfirmedPlanChangeCharge{
					WalletOperationId: walletOp.GetId(),
					ChargeReceiptId:   fundingRec.GetId(),
					AmountUsdMicros:   chargeAmount,
				},
			},
		}
	}

	// Step C: Fabric Resource Resize.
	if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "applying", "unknown", "", walletOp.GetId(), nextOblID.String, op.ID, planChangeActualOutcome{
		ChargeStatus:       chargeStatusText(isScheduled, chargeAmount),
		DeliveryOutcome:    "pending",
		ResourceOutcome:    "unchanged",
		RuntimeReadbackReq: defaultRuntimeReqString(accepted.GetQuote().GetRuntimeReadbackRequirement()),
		ExecutionEpoch:     result.ExecutionEpoch,
	}); fenceErr != nil {
		return fenceErr
	}
	if isScheduled && nextOblID.Valid && nextOblID.String != "" {
		_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET resource_execution_started_at=COALESCE(resource_execution_started_at,now()),updated_at=now() WHERE id=$1`, nextOblID.String)
	}

	resizeCallCtx := continuation(op, result.GrantID, "resize_resources")
	resizeReq := &api.ResizeResourcesCommand{
		Context:                 resizeCallCtx,
		WorkspaceId:             order.WorkspaceID,
		ResourceSetId:           result.ResourceSetID,
		ExpectedResourceVersion: result.ExpectedResourceVer,
		Target:                  accepted.GetResourcePlan(),
		QuoteAcceptanceId:       accepted.GetAcceptanceId(),
		FundingEvidence:         fundingEvidence,
		PlanChangeId:            planChangeID,
		TransitionId:            calc.GetTransitionId(),
		ExecutionEpoch:          result.ExecutionEpoch,
		ExecutionPlan:           execPlan.GetReference(),
	}
	if err = s.beginStep(ctx, op, token, "resize_resources", 5, "fabric", "resource_preflight", resizeReq); err != nil {
		return err
	}
	fabricOp, resizeErr := s.Fabric.ResizeResources(ctx, resizeReq)
	if resizeErr != nil {
		switch status.Code(resizeErr) {
		case codes.FailedPrecondition, codes.InvalidArgument, codes.NotFound, codes.AlreadyExists:
			if result.FabricOperationID == "" {
				return s.compensateFailedPlanChange(ctx, op, token, order, accepted, result, planChangeID, nextOblID.String, isScheduled, walletOp, chargeAmount, reqRuntime, "OWNER_CAPABILITY_UNAVAILABLE", api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNCHANGED)
			}
		}
		return s.checkpointPlanChange(ctx, op, token, "resize_resources", "resource_preflight", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
	}
	if fabricOp.GetOperationId() == "" || fabricOp.GetOwner() != api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC ||
		fabricOp.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESIZE || fabricOp.GetResourceId() != result.ResourceSetID {
		return s.checkpointPlanChange(ctx, op, token, "resize_resources", "resource_preflight", "needs_attention", "rejected", "", "VALIDATION_FAILED", *result)
	}
	result.FabricOperationID = fabricOp.GetOperationId()

	switch fabricOp.GetStatus() {
	case api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED:
		if fabricOp.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED {
			return s.checkpointPlanChange(ctx, op, token, "resize_resources", "resource_preflight", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
		}
	case api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED:
		if fabricOp.GetObservationResult() == api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_REJECTED {
			return s.compensateFailedPlanChange(ctx, op, token, order, accepted, result, planChangeID, nextOblID.String, isScheduled, walletOp, chargeAmount, reqRuntime, "OWNER_CAPABILITY_UNAVAILABLE", api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNCHANGED)
		}
		return s.checkpointPlanChange(ctx, op, token, "resize_resources", "resource_preflight", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
	case api.OperationStatusEnum_OPERATION_STATUS_ENUM_NEEDS_ATTENTION:
		// Irreversible partial resource mutation (e.g. expanded disk): NEVER auto-refund.
		if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "needs_attention", "unknown", "OWNER_CAPABILITY_UNAVAILABLE", walletOp.GetId(), nextOblID.String, op.ID, planChangeActualOutcome{
			ChargeStatus:          chargeStatusText(isScheduled, chargeAmount),
			NextPeriodChargeOpID:  walletOp.GetId(),
			NextPeriodChargeStatus: nextChargeStatusText(isScheduled, chargeAmount),
			DeliveryOutcome:       "failed",
			ResourceOutcome:       "irreversible_residual",
			RuntimeReadbackReq:    defaultRuntimeReqString(accepted.GetQuote().GetRuntimeReadbackRequirement()),
			ExecutionEpoch:        result.ExecutionEpoch,
			ResourceObservationID: result.FabricOperationID,
			RetainedIrreversible:  true,
		}); fenceErr != nil {
			return fenceErr
		}
		return s.checkpointPlanChange(ctx, op, token, "resize_resources", "actual_resource_evidence", "needs_attention", "unknown", result.FabricOperationID, "OWNER_CAPABILITY_UNAVAILABLE", *result)
	default:
		return s.checkpointPlanChange(ctx, op, token, "resize_resources", "resource_preflight", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
	}

	// Step D: Serve Runtime Restore when runtime_readback_requirement == REQUIRED.
	var serveRb *api.PlanChangeRuntimeReadback
	if reqRuntime {
		if len(result.ServeReadback) > 0 {
			serveRb = &api.PlanChangeRuntimeReadback{}
			if protojson.Unmarshal(result.ServeReadback, serveRb) != nil || serveRb.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || !serveRb.GetTargetLimitsConfirmed() {
				serveRb = nil
			}
		}
		if serveRb == nil {
			if s.ServePlanChange == nil {
				return s.checkpointPlanChange(ctx, op, token, "restore_runtime", "runtime", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
			}
			depID, rtID, descDigest, err := s.workspaceLaunchRuntimeIdentity(ctx, order.WorkspaceID)
			if err != nil {
				return err
			}
			restoreCmd := &api.RestorePlanChangeRuntimeCommand{
				Context:                                continuation(op, result.GrantID, "restore_runtime"),
				WorkspaceId:                            order.WorkspaceID,
				PlanChangeId:                           planChangeID,
				DeploymentId:                           depID,
				RuntimeInstanceId:                      rtID,
				ConfirmedResourceActionId:              result.FabricOperationID,
				Target:                                 accepted.GetResourcePlan(),
				ExecutionEpoch:                         result.ExecutionEpoch,
				UnchangedApplicationDescriptorDigest:   descDigest,
				CurrentWorkspaceVersion:                wsVersion,
			}
			if err = s.beginStep(ctx, op, token, "restore_runtime", 6, "serve", "runtime", restoreCmd); err != nil {
				return err
			}
			serveRb, err = s.ServePlanChange.RestoreAfterResourceChange(ctx, restoreCmd)
			if err != nil {
				switch status.Code(err) {
				case codes.FailedPrecondition, codes.InvalidArgument, codes.NotFound, codes.Aborted:
					resOutcome := "target_confirmed"
					retained := false
					if execPlan.GetStorageAction() == api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND {
						resOutcome = "irreversible_residual"
						retained = true
					}
					if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "needs_attention", "unknown", "OWNER_CAPABILITY_UNAVAILABLE", walletOp.GetId(), nextOblID.String, op.ID, planChangeActualOutcome{
						ChargeStatus:          chargeStatusText(isScheduled, chargeAmount),
						NextPeriodChargeOpID:  walletOp.GetId(),
						NextPeriodChargeStatus: nextChargeStatusText(isScheduled, chargeAmount),
						DeliveryOutcome:       "failed",
						ResourceOutcome:       resOutcome,
						RuntimeReadbackReq:    "required",
						ExecutionEpoch:        result.ExecutionEpoch,
						ResourceObservationID: result.FabricOperationID,
						RetainedIrreversible:  retained,
					}); fenceErr != nil {
						return fenceErr
					}
					return s.checkpointPlanChange(ctx, op, token, "restore_runtime", "runtime", "needs_attention", "unknown", result.FabricOperationID, "OWNER_CAPABILITY_UNAVAILABLE", *result)
				default:
					return s.checkpointPlanChange(ctx, op, token, "restore_runtime", "runtime", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
				}
			}
			if serveRb.GetWorkspaceId() != order.WorkspaceID || serveRb.GetPlanChangeId() != planChangeID {
				return status.Error(codes.DataLoss, "Serve restore readback belongs to another Workspace or PlanChange")
			}
			switch serveRb.GetOutcome() {
			case api.Observation_OBSERVATION_CONFIRMED:
				if !serveRb.GetTargetLimitsConfirmed() || serveRb.GetReceiptId() == "" {
					return s.checkpointPlanChange(ctx, op, token, "restore_runtime", "runtime", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
				}
				result.ServeReadback = wire(serveRb)
			case api.Observation_OBSERVATION_REJECTED:
				resOutcome := "target_confirmed"
				retained := false
				if execPlan.GetStorageAction() == api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND {
					resOutcome = "irreversible_residual"
					retained = true
				}
				if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "needs_attention", "unknown", "OWNER_CAPABILITY_UNAVAILABLE", walletOp.GetId(), nextOblID.String, op.ID, planChangeActualOutcome{
					ChargeStatus:          chargeStatusText(isScheduled, chargeAmount),
					NextPeriodChargeOpID:  walletOp.GetId(),
					NextPeriodChargeStatus: nextChargeStatusText(isScheduled, chargeAmount),
					DeliveryOutcome:       "failed",
					ResourceOutcome:       resOutcome,
					RuntimeReadbackReq:    "required",
					ExecutionEpoch:        result.ExecutionEpoch,
					ResourceObservationID: result.FabricOperationID,
					RetainedIrreversible:  retained,
				}); fenceErr != nil {
					return fenceErr
				}
				return s.checkpointPlanChange(ctx, op, token, "restore_runtime", "runtime", "needs_attention", "unknown", result.FabricOperationID, "OWNER_CAPABILITY_UNAVAILABLE", *result)
			default:
				return s.checkpointPlanChange(ctx, op, token, "restore_runtime", "runtime", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
			}
		}
	}

	// Step E: Record final PlanChange audit receipt in Ledger, then commit DB state atomically.
	appliedAt := time.Now().UTC()
	if result.AppliedReceiptID == "" && s.LedgerPlanChange != nil {
		evKind := api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_UPGRADE_IMMEDIATE
		if isScheduled {
			evKind = api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD
		}
		appliedEv := buildPlanChangeEvidence(
			order.WorkspaceID, planChangeID, accepted.GetQuote().GetId(), calc, evKind,
			api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_APPLIED,
			api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_APPLIED,
			api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_TARGET_CONFIRMED,
			chargeAmount, walletOp.GetId(), result.ExecutionEpoch, reqRuntime, serveRb.GetReceiptId(), appliedAt,
		)
		appliedEv.ResourceObservationReceiptId = proto.String(result.FabricOperationID)
		if isScheduled && nextOblID.Valid && nextOblID.String != "" {
			appliedEv.NextPeriodObligationId = proto.String(nextOblID.String)
		}
		recReq := &api.AppendPlanChangeReceiptRequest{
			Context:                continuation(op, result.GrantID, "applied_receipt"),
			Kind:                   api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE,
			Evidence:               appliedEv,
			AcceptedCalculation:    calc,
			OwnerEvidenceReference: planChangeID + ":applied",
		}
		if err = s.beginStep(ctx, op, token, "applied_receipt", 7, "ledger", "plan_change_commit", recReq); err != nil {
			return err
		}
		rec, recErr := s.LedgerPlanChange.AppendPlanChangeReceipt(ctx, recReq)
		if recErr != nil {
			return s.checkpointPlanChange(ctx, op, token, "applied_receipt", "plan_change_commit", "awaiting_confirmation", "unknown", result.FabricOperationID, "DEPENDENCY_UNAVAILABLE", *result)
		}
		result.AppliedReceiptID = rec.GetId()
	}

	return s.commitAppliedPlanChange(ctx, op, token, order, accepted, result, planChangeID, nextOblID.String, isScheduled, walletOp, fundingRec.GetId(), chargeAmount, serveRb, appliedAt)
}

func (s *Service) commitAppliedPlanChange(ctx context.Context, op ownerstore.Operation, token string, order acceptedPlanChangeOrder, accepted *api.QuoteAcceptance, result *planChangeResult, planChangeID, nextOblID string, isScheduled bool, walletOp *api.WalletOperation, fundingReceiptID string, chargeAmount int64, serveRb *api.PlanChangeRuntimeReadback, appliedAt time.Time) error {
	calc := accepted.GetQuote().GetPlanChangeCalculation()
	rawRes, err := json.Marshal(result)
	if err != nil {
		return status.Error(codes.Internal, "encode PlanChange result")
	}
	actual := planChangeActualOutcome{
		ChargeStatus:           chargeStatusText(isScheduled, chargeAmount),
		DeliveryOutcome:        "applied",
		ResourceOutcome:        "target_confirmed",
		RuntimeReadbackReq:     defaultRuntimeReqString(accepted.GetQuote().GetRuntimeReadbackRequirement()),
		ExecutionEpoch:         result.ExecutionEpoch,
		ResourceObservationID:  result.FabricOperationID,
		RuntimeReadinessID:     serveRb.GetReceiptId(),
	}
	if isScheduled {
		actual.NextPeriodChargeOpID = walletOp.GetId()
		actual.NextPeriodChargeStatus = nextChargeStatusText(true, chargeAmount)
	}
	actualBytes, _ := json.Marshal(actual)
	snapBytes := wire(accepted)

	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()

	if isScheduled {
		nextStart := calc.GetPeriodEnd().AsTime().UTC()
		nextEnd := calc.GetNextPeriod().GetPeriodEnd().AsTime().UTC()
		periodID := derivedID("period-", op.ID)
		billingKey := "billing:" + op.ID
		var walletNull sql.NullString
		if walletOp != nil && walletOp.GetId() != "" {
			walletNull = sql.NullString{String: walletOp.GetId(), Valid: true}
		}
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO workspace.subscription_periods (
				id, subscription_id, quote_id, accepted_quote_snapshot, period_start, period_end,
				billing_key, charge_wallet_operation_id, charge_receipt_id, provenance
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'quoted')
			ON CONFLICT DO NOTHING`,
			periodID, order.SubscriptionID, accepted.GetQuote().GetId(), snapBytes,
			nextStart, nextEnd, billingKey, walletNull, fundingReceiptID); err != nil {
			return dbError(err)
		}
		var newVer int64
		err = tx.QueryRowContext(ctx, `
			UPDATE workspace.subscriptions
			SET current_period_start = $2,
			    current_period_end = $3,
			    last_charge_wallet_operation_id = COALESCE($4, last_charge_wallet_operation_id),
			    accepted_quote_id = $5,
			    accepted_quote_snapshot = $6,
			    current_price_policy_version_id = $7,
			    current_monthly_usd_micros = $8,
			    period_months = 1,
			    version = version + 1,
			    updated_at = now()
			WHERE id = $1 AND version = $9
			RETURNING version`,
			order.SubscriptionID, nextStart, nextEnd, walletNull, accepted.GetQuote().GetId(), snapBytes,
			calc.GetTargetPricePolicyVersionId(), calc.GetTargetMonthlyUsdMicros(), calc.GetSourceSubscriptionVersion()).
			Scan(&newVer)
		if errors.Is(err, sql.ErrNoRows) {
			return status.Error(codes.Aborted, "subscription version changed before scheduled PlanChange commit")
		}
		if err != nil {
			return dbError(err)
		}
		if nextOblID != "" {
			if _, err = tx.ExecContext(ctx, `
				UPDATE workspace.subscription_period_obligations
				SET status = 'confirmed',
				    wallet_operation_id = COALESCE($2, wallet_operation_id),
				    confirmed_at = COALESCE(confirmed_at, $3),
				    confirmed_subscription_version = $4,
				    version = version + 1,
				    updated_at = now()
				WHERE id = $1`, nextOblID, walletNull, appliedAt, newVer); err != nil {
				return dbError(err)
			}
		}
	} else {
		var walletNull sql.NullString
		if chargeAmount > 0 && walletOp != nil && walletOp.GetId() != "" {
			walletNull = sql.NullString{String: walletOp.GetId(), Valid: true}
		}
		covStart := time.UnixMilli(calc.GetQuoteAtMilliseconds()).UTC()
		covEnd := time.UnixMilli(calc.GetPeriodEndMilliseconds()).UTC()
		if _, err = tx.ExecContext(ctx, `
			INSERT INTO workspace.supplemental_charges (
				id, plan_change_id, subscription_period_id, workspace_id, quote_id, policy_version,
				coverage_start, coverage_end, confirmed_amount_usd_micros,
				original_wallet_operation_id, charge_receipt_id, confirmed_at,
				coverage_start_ms, coverage_end_ms, source_financial_snapshot_digest
			) VALUES ($1,$2,$3,$4,$5,'workspace-plan-change-v1',$6,$7,$8,$9,$10,$11,$12,$13,$14)
			ON CONFLICT (plan_change_id) DO NOTHING`,
			derivedID("supp-", planChangeID), planChangeID, calc.GetSourcePeriodId(), order.WorkspaceID,
			accepted.GetQuote().GetId(), covStart, covEnd, chargeAmount,
			walletNull, fundingReceiptID, appliedAt,
			calc.GetQuoteAtMilliseconds(), calc.GetPeriodEndMilliseconds(), calc.GetSourceFinancialSnapshotDigest()); err != nil {
			return dbError(err)
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE workspace.subscriptions
			SET accepted_quote_id = $2,
			    accepted_quote_snapshot = $3,
			    current_price_policy_version_id = $4,
			    current_monthly_usd_micros = $5,
			    version = version + 1,
			    updated_at = now()
			WHERE id = $1 AND version = $6`,
			order.SubscriptionID, accepted.GetQuote().GetId(), snapBytes,
			calc.GetTargetPricePolicyVersionId(), calc.GetTargetMonthlyUsdMicros(), calc.GetSourceSubscriptionVersion())
		if err != nil {
			return dbError(err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return dbError(err)
		} else if n != 1 {
			return status.Error(codes.Aborted, "subscription version changed before upgrade PlanChange commit")
		}
	}

	if _, err = tx.ExecContext(ctx, `
		UPDATE workspace.workspaces
		SET compute_plan_id = $2, storage_plan_id = $3, version = version + 1, updated_at = now()
		WHERE id = $1`, order.WorkspaceID, calc.GetTargetComputePlanId(), calc.GetTargetStoragePlanId()); err != nil {
		return dbError(err)
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE workspace.plan_changes
		SET status = 'applied', applied_at = $2, observation_result = 'confirmed',
		    charge_operation_id = COALESCE(NULLIF($3, ''), charge_operation_id),
		    actual_outcome = $4, error_code = NULL, updated_at = now()
		WHERE id = $1`, planChangeID, appliedAt, walletOp.GetId(), actualBytes); err != nil {
		return dbError(err)
	}
	completed, err := tx.ExecContext(ctx, `
		UPDATE workspace.operations
		SET result = $3, status = 'succeeded', stage = 'plan_change_commit',
		    observation_result = 'confirmed', error_code = NULL,
		    updated_at = now(), completed_at = now()
		WHERE id = $1 AND worker_lease_token = $2 AND worker_lease_until > now()
		  AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token, rawRes)
	if err = fenced(completed, err); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return dbError(err)
	}
	return nil
}

func (s *Service) markPaymentFailed(ctx context.Context, op ownerstore.Operation, token, planChangeID, oblID string, result planChangeResult, paymentStage string) error {
	actual := planChangeActualOutcome{
		ChargeStatus:    "rejected",
		DeliveryOutcome: "failed",
		ResourceOutcome: "unchanged",
	}
	if oblID != "" {
		actual.NextPeriodChargeStatus = "rejected"
		_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET status='failed',error_code='PLAN_CHANGE_PAYMENT_REQUIRED',version=version+1,updated_at=now() WHERE id=$1 AND status IN ('awaiting_payment','accepted','needs_attention')`, oblID)
	}
	if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "failed", "rejected", "PLAN_CHANGE_PAYMENT_REQUIRED", "", oblID, "", actual); fenceErr != nil {
		return fenceErr
	}
	return s.checkpointPlanChange(ctx, op, token, "debit_plan_change", paymentStage, "failed", "rejected", "", "PLAN_CHANGE_PAYMENT_REQUIRED", result)
}

func (s *Service) compensateFailedPlanChange(ctx context.Context, op ownerstore.Operation, token string, order acceptedPlanChangeOrder, accepted *api.QuoteAcceptance, result *planChangeResult, planChangeID, oblID string, isScheduled bool, walletOp *api.WalletOperation, chargeAmount int64, reqRuntime bool, errCode string, resOutcome api.PlanChangeEvidenceResourceOutcomeEnum) error {
	calc := accepted.GetQuote().GetPlanChangeCalculation()
	evKind := api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_UPGRADE_IMMEDIATE
	refundPurpose := api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_UPGRADE_FAILURE_FULL
	if isScheduled {
		evKind = api.PlanChangeEvidenceKindEnum_PLAN_CHANGE_EVIDENCE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD
		refundPurpose = api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_NEXT_PERIOD_PLAN_FAILURE_FULL
	}
	resOutcomeText := strings.ToLower(strings.TrimPrefix(resOutcome.String(), "PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_"))
	if resOutcome == api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNSPECIFIED || resOutcomeText == "" {
		resOutcomeText = "unchanged"
	}

	fenceID := result.FailureFenceReceiptID
	if fenceID == "" {
		fenceID = firstNonEmpty(result.FabricOperationID, fmt.Sprintf("%s:fence:epoch-%d", planChangeID, result.ExecutionEpoch))
		result.FailureFenceReceiptID = fenceID
	}

	failEv := buildPlanChangeEvidence(
		order.WorkspaceID, planChangeID, accepted.GetQuote().GetId(), calc, evKind,
		api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED,
		api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_FAILED,
		resOutcome, chargeAmount, walletOp.GetId(), result.ExecutionEpoch, reqRuntime, "", time.Now().UTC(),
	)

	if result.FailureReceiptID == "" {
		if s.LedgerPlanChange == nil {
			return s.checkpointPlanChange(ctx, op, token, "failure_receipt", "actual_resource_evidence", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
		}
		recReq := &api.AppendPlanChangeReceiptRequest{
			Context:                continuation(op, result.GrantID, "failure_receipt"),
			Kind:                   api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE,
			Evidence:               failEv,
			AcceptedCalculation:    calc,
			OwnerEvidenceReference: planChangeID + ":failure",
		}
		if err := s.beginStep(ctx, op, token, "failure_receipt", 6, "ledger", "actual_resource_evidence", recReq); err != nil {
			return err
		}
		failRec, recErr := s.LedgerPlanChange.AppendPlanChangeReceipt(ctx, recReq)
		if recErr != nil {
			return s.checkpointPlanChange(ctx, op, token, "failure_receipt", "actual_resource_evidence", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
		}
		result.FailureReceiptID = failRec.GetId()
	}
	failEv.FailureReceiptId = proto.String(result.FailureReceiptID)

	actual := planChangeActualOutcome{
		ChargeStatus:           chargeStatusText(isScheduled, chargeAmount),
		DeliveryOutcome:        "failed",
		ResourceOutcome:        resOutcomeText,
		RuntimeReadbackReq:     defaultRuntimeReqString(accepted.GetQuote().GetRuntimeReadbackRequirement()),
		ExecutionEpoch:         result.ExecutionEpoch,
		ResourceObservationID:  result.FabricOperationID,
		FailureReceiptID:       result.FailureReceiptID,
		FenceReceiptID:         fenceID,
		FailureEvidence:        wire(failEv),
	}
	if isScheduled {
		actual.NextPeriodChargeOpID = walletOp.GetId()
		actual.NextPeriodChargeStatus = nextChargeStatusText(true, chargeAmount)
	}
	if err := s.updatePlanChangeRow(ctx, op, token, planChangeID, "applying", "unknown", errCode, walletOp.GetId(), oblID, op.ID, actual); err != nil {
		return err
	}

	if chargeAmount > 0 && walletOp != nil && walletOp.GetId() != "" {
		var refundOp *api.WalletOperation
		needRefund := true
		if len(result.WalletRefundOp) > 0 {
			stored := &api.WalletOperation{}
			if protojson.Unmarshal(result.WalletRefundOp, stored) == nil {
				refundOp = stored
				if stored.GetStatus() == api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED {
					needRefund = false
				}
			}
		}
		covStart := calc.GetQuoteAt()
		covEnd := calc.GetPeriodEnd()
		covStartMs := calc.GetQuoteAtMilliseconds()
		covEndMs := calc.GetPeriodEndMilliseconds()
		if isScheduled && calc.GetNextPeriod() != nil {
			covStart = calc.GetNextPeriod().GetPeriodStart()
			covEnd = calc.GetNextPeriod().GetPeriodEnd()
			covStartMs = covStart.AsTime().UnixMilli()
			covEndMs = covEnd.AsTime().UnixMilli()
		}
		refundEv := &api.SupplementalRefundEvidence{
			SchemaVersion:                1,
			Purpose:                      refundPurpose,
			WorkspaceId:                  order.WorkspaceID,
			PlanChangeId:                 planChangeID,
			OriginalChargeOperationId:    walletOp.GetId(),
			OriginalChargeReceiptId:      walletOp.GetReceiptId(),
			OriginalConfirmedUsdMicros:   chargeAmount,
			RequestedRefundUsdMicros:     chargeAmount,
			PolicyVersion:                api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
			CoverageStart:                covStart,
			CoverageEnd:                  covEnd,
			FailureReceiptId:             proto.String(result.FailureReceiptID),
			FenceReceiptId:               proto.String(fenceID),
			CoverageStartMilliseconds:    covStartMs,
			CoverageEndMilliseconds:      covEndMs,
		}
		if needRefund {
			if s.GatewayPlanChange == nil {
				return s.checkpointPlanChange(ctx, op, token, "refund_failure", "refund_original_charge", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			cmd := &api.PlanChangeFailureRefundCommand{
				Context:                          continuation(op, result.GrantID, "refund_failure"),
				Evidence:                         refundEv,
				OriginalExternalPaymentReference: walletOp.GetExternalReference(),
				RefundIdentity:                   "pc-fail-refund:" + planChangeID,
			}
			if err := s.beginStep(ctx, op, token, "refund_failure", 7, "gateway", "refund_original_charge", cmd); err != nil {
				return err
			}
			resp, refundErr := s.GatewayPlanChange.RefundFailure(ctx, cmd)
			if refundErr != nil {
				if status.Code(refundErr) == codes.InvalidArgument || status.Code(refundErr) == codes.FailedPrecondition {
					if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "needs_attention", "rejected", "OWNER_CAPABILITY_UNAVAILABLE", walletOp.GetId(), oblID, op.ID, actual); fenceErr != nil {
						return fenceErr
					}
					return s.checkpointPlanChange(ctx, op, token, "refund_failure", "refund_original_charge", "needs_attention", "rejected", "", "OWNER_CAPABILITY_UNAVAILABLE", *result)
				}
				return s.checkpointPlanChange(ctx, op, token, "refund_failure", "refund_original_charge", "awaiting_confirmation", "unknown", "", "DEPENDENCY_UNAVAILABLE", *result)
			}
			refundOp = resp
			result.WalletRefundOp = wire(resp)
		}
		switch refundOp.GetStatus() {
		case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED:
			actual.RefundOperationIDs = []string{refundOp.GetId()}
		case api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REJECTED:
			if fenceErr := s.updatePlanChangeRow(ctx, op, token, planChangeID, "needs_attention", "rejected", "OWNER_CAPABILITY_UNAVAILABLE", walletOp.GetId(), oblID, op.ID, actual); fenceErr != nil {
				return fenceErr
			}
			return s.checkpointPlanChange(ctx, op, token, "refund_failure", "refund_original_charge", "needs_attention", "rejected", refundOp.GetId(), "OWNER_CAPABILITY_UNAVAILABLE", *result)
		default:
			return s.checkpointPlanChange(ctx, op, token, "refund_failure", "refund_original_charge", "awaiting_confirmation", "unknown", refundOp.GetId(), "DEPENDENCY_UNAVAILABLE", *result)
		}
		if result.RefundReceiptID == "" && s.LedgerPlanChange != nil {
			recReq := &api.AppendPlanChangeRefundReceiptRequest{
				Context:                continuation(op, result.GrantID, "refund_failure_receipt"),
				Kind:                   api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE_FAILURE_COMPENSATION,
				Evidence:               refundEv,
				WalletReadback:         refundOp,
				OwnerEvidenceReference: planChangeID + ":failure_refund",
			}
			if err := s.beginStep(ctx, op, token, "refund_failure_receipt", 8, "ledger", "refund_original_charge", recReq); err != nil {
				return err
			}
			rec, recErr := s.LedgerPlanChange.AppendPlanChangeRefundReceipt(ctx, recReq)
			if recErr != nil {
				return s.checkpointPlanChange(ctx, op, token, "refund_failure_receipt", "refund_original_charge", "awaiting_confirmation", "unknown", refundOp.GetId(), "DEPENDENCY_UNAVAILABLE", *result)
			}
			result.RefundReceiptID = rec.GetId()
		}
	}

	if oblID != "" {
		_ = s.updateObligationFenced(ctx, op, token, `UPDATE workspace.subscription_period_obligations SET status='failed',error_code=$2,version=version+1,updated_at=now() WHERE id=$1 AND status IN ('awaiting_payment','accepted','needs_attention')`, oblID, errCode)
	}
	if err := s.updatePlanChangeRow(ctx, op, token, planChangeID, "failed", "rejected", errCode, walletOp.GetId(), oblID, op.ID, actual); err != nil {
		return err
	}
	return s.checkpointPlanChange(ctx, op, token, "refund_failure", "actual_resource_evidence", "failed", "rejected", result.FailureReceiptID, errCode, *result)
}

func (s *Service) workspaceLaunchRuntimeIdentity(ctx context.Context, workspaceID string) (deploymentID, runtimeInstanceID, descriptorDigest string, err error) {
	var raw []byte
	err = s.Store.DB().QueryRowContext(ctx, `
		SELECT COALESCE(result, '{}'::jsonb)
		FROM workspace.operations
		WHERE resource_id = $1 AND kind = 'create_workspace' AND status = 'succeeded'
		ORDER BY created_at DESC, id DESC LIMIT 1`, workspaceID).Scan(&raw)
	if err != nil {
		return "", "", "", status.Error(codes.FailedPrecondition, "active Workspace has no launch runtime identity for Serve restore")
	}
	var launched orderResult
	if json.Unmarshal(raw, &launched) != nil || len(launched.RuntimeCommand) == 0 {
		return "", "", "", status.Error(codes.DataLoss, "stored Workspace launch runtime command is invalid")
	}
	cmd := &api.RuntimeDeployCommand{}
	if protojson.Unmarshal(launched.RuntimeCommand, cmd) != nil || cmd.GetDeploymentId() == "" || cmd.GetRuntimeInstanceId() == "" || cmd.GetDeploymentDescriptorDigest() == "" {
		return "", "", "", status.Error(codes.DataLoss, "stored Workspace runtime deploy command lacks deployment identity or digest")
	}
	return cmd.GetDeploymentId(), cmd.GetRuntimeInstanceId(), cmd.GetDeploymentDescriptorDigest(), nil
}

func buildPlanChangeEvidence(
	workspaceID, planChangeID, quoteID string,
	calc *api.PlanChangeCalculation,
	kind api.PlanChangeEvidenceKindEnum,
	outcome api.PlanChangeEvidenceOutcomeEnum,
	delivery api.PlanChangeEvidenceDeliveryOutcomeEnum,
	resOutcome api.PlanChangeEvidenceResourceOutcomeEnum,
	chargeMicros int64,
	chargeOpID string,
	epoch int64,
	reqRuntime bool,
	runtimeReceiptID string,
	appliedAt time.Time,
) *api.PlanChangeEvidence {
	reqEnum := api.PlanChangeEvidenceRuntimeReadbackRequirementEnum_PLAN_CHANGE_EVIDENCE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE
	if reqRuntime {
		reqEnum = api.PlanChangeEvidenceRuntimeReadbackRequirementEnum_PLAN_CHANGE_EVIDENCE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED
	}
	ev := &api.PlanChangeEvidence{
		SchemaVersion:                 1,
		PlanChangeId:                  planChangeID,
		WorkspaceId:                   workspaceID,
		Kind:                          kind,
		PolicyVersion:                 api.PlanChangeEvidencePolicyVersionEnum_PLAN_CHANGE_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		QuoteId:                       quoteID,
		SourceSubscriptionId:          calc.GetSourceSubscriptionId(),
		SourceSubscriptionVersion:     calc.GetSourceSubscriptionVersion(),
		SourcePeriodId:                calc.GetSourcePeriodId(),
		SourceComputePlanId:           calc.GetSourceComputePlanId(),
		SourceStoragePlanId:           calc.GetSourceStoragePlanId(),
		TargetComputePlanId:           calc.GetTargetComputePlanId(),
		TargetStoragePlanId:           calc.GetTargetStoragePlanId(),
		SourcePricePolicyVersionId:    calc.GetSourcePricePolicyVersionId(),
		TargetPricePolicyVersionId:    calc.GetTargetPricePolicyVersionId(),
		QuoteAt:                       calc.GetQuoteAt(),
		PeriodStart:                   calc.GetPeriodStart(),
		PeriodEnd:                     calc.GetPeriodEnd(),
		ChargeUsdMicros:               chargeMicros,
		AppliedAt:                     timestamppb.New(appliedAt.UTC()),
		Outcome:                       outcome,
		DeliveryOutcome:               delivery,
		ResourceOutcome:               resOutcome,
		RuntimeReadbackRequirement:    reqEnum,
		QuoteAtMilliseconds:           calc.GetQuoteAtMilliseconds(),
		PeriodStartMilliseconds:       calc.GetPeriodStartMilliseconds(),
		PeriodEndMilliseconds:         calc.GetPeriodEndMilliseconds(),
		SourceFinancialSnapshotDigest: calc.GetSourceFinancialSnapshotDigest(),
	}
	if chargeOpID != "" {
		ev.ChargeOperationId = proto.String(chargeOpID)
	}
	if epoch > 0 {
		ev.ExecutionEpoch = proto.Int64(epoch)
	}
	if reqRuntime && runtimeReceiptID != "" {
		ev.RuntimeReadinessReceiptId = proto.String(runtimeReceiptID)
	}
	return ev
}

func chargeStatusText(isScheduled bool, amount int64) string {
	if isScheduled || amount == 0 {
		return "not_required"
	}
	return "confirmed"
}

func nextChargeStatusText(isScheduled bool, amount int64) string {
	if !isScheduled {
		return ""
	}
	if amount == 0 {
		return "not_required"
	}
	return "confirmed"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
