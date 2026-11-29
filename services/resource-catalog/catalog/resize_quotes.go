package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func (s *Service) createResizeQuote(ctx context.Context, r *api.CreateQuoteRpcRequest, request *api.QuoteRequest) (*api.Quote, error) {
	if err := validateResizeQuoteRequest(request); err != nil {
		return nil, err
	}
	if s.WorkspacePlanState == nil || s.FabricPlanTransition == nil {
		return nil, owneridentity.WithErrorCode(status.Error(codes.Unavailable, "workspace plan state or fabric transition reader is unavailable"), api.ErrorCodeEnum_ERROR_CODE_ENUM_OWNER_CAPABILITY_UNAVAILABLE)
	}

	out := &api.Quote{}
	err := s.command(ctx, r.GetContext(), "CreateQuote", request, out, func(tx *sql.Tx) error {
		cctx := proto.Clone(r.GetContext()).(*api.CallContext)
		state, err := s.WorkspacePlanState.ReadSubscriptionPlanState(ctx, &api.ReadSubscriptionPlanStateRequest{
			Context:     cctx,
			WorkspaceId: request.GetWorkspaceId(),
		})
		if err != nil {
			return err
		}
		if state.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || state.GetSubscriptionId() == "" || state.GetCurrentPeriodId() == "" || state.GetSubscriptionVersion() < 0 {
			return status.Error(codes.FailedPrecondition, "subscription plan state is not confirmed")
		}
		if state.GetUnfinishedPlanChangeId() != "" {
			return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "an unfinished plan change already exists"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_EXISTS)
		}
		if state.GetOtherFutureCommittedObligationId() != "" {
			return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "another future period obligation is already committed"), api.ErrorCodeEnum_ERROR_CODE_ENUM_FUTURE_PERIOD_COMMITTED)
		}

		srcSnap, err := decodeAndVerifyFinancialSnapshot(state)
		if err != nil {
			return err
		}

		quoteAt := time.Now().UTC()
		quoteAtMs := quoteAt.UnixMilli()
		periodStartMs := state.GetPeriodStartMilliseconds()
		periodEndMs := state.GetPeriodEndMilliseconds()
		if periodStartMs <= 0 || periodEndMs <= periodStartMs {
			return status.Error(codes.FailedPrecondition, "subscription period milliseconds window is invalid")
		}
		if quoteAtMs >= periodEndMs {
			return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "current paid period has elapsed"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_PERIOD_ELAPSED)
		}

		transition, err := s.FabricPlanTransition.ReadApprovedPlanTransition(ctx, &api.PlanTransitionRequest{
			Context:             cctx,
			WorkspaceId:         request.GetWorkspaceId(),
			SourceComputePlanId: state.GetComputePlanId(),
			SourceStoragePlanId: state.GetStoragePlanId(),
			TargetComputePlanId: request.GetComputePlanId(),
			TargetStoragePlanId: request.GetStoragePlanId(),
		})
		if err != nil {
			return err
		}
		if transition.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || transition.GetExecutionPlan().GetId() == "" || transition.GetExecutionPlan().GetDigest() == "" || transition.GetTarget() == nil {
			return status.Error(codes.FailedPrecondition, "plan transition approval is incomplete")
		}
		execPlan, err := s.FabricPlanTransition.ReadExecutionPlan(ctx, &api.ReadProviderExecutionPlanRequest{
			Context:     cctx,
			WorkspaceId: request.GetWorkspaceId(),
			Reference:   transition.GetExecutionPlan(),
		})
		if err != nil {
			return err
		}
		if execPlan.GetReference().GetId() != transition.GetExecutionPlan().GetId() ||
			execPlan.GetReference().GetDigest() != transition.GetExecutionPlan().GetDigest() ||
			execPlan.GetTarget().GetComputePlanId() != request.GetComputePlanId() ||
			execPlan.GetTarget().GetStoragePlanId() != request.GetStoragePlanId() {
			return status.Error(codes.FailedPrecondition, "execution plan does not match transition target")
		}

		resolution, err := s.resolvePrice(ctx, tx, request.GetComputePlanId(), request.GetStoragePlanId(), quoteAt)
		if err != nil {
			return err
		}
		if err := assertAvailablePlanPair(ctx, tx, request.GetComputePlanId(), request.GetStoragePlanId(), quoteAt); err != nil {
			return err
		}
		plan, err := frozenResourcePlan(ctx, tx, request.GetComputePlanId(), request.GetStoragePlanId(), request.GetPeriodMonths())
		if err != nil {
			return err
		}
		// The plan-change policy prices a monthly rate against a monthly rate.
		// A prepaid daily deposit is priced from the daily price of its own
		// version over its own whole-day period, so a resize into such a pair
		// is refused here instead of being priced by arithmetic that does not
		// describe it.
		if strings.EqualFold(strings.TrimSpace(plan.GetBillingMode()), prepaidDepositDailyBillingMode) {
			return status.Error(codes.FailedPrecondition, "a prepaid daily deposit plan pair is not priced by the monthly plan-change policy")
		}
		targetLines, targetMonthly, err := pricedLineItems(resolution.Price)
		if err != nil {
			return err
		}

		calc := &api.PlanChangeCalculation{
			PolicyVersion:                 api.PlanChangeCalculationPolicyVersionEnum_PLAN_CHANGE_CALCULATION_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
			TransitionId:                  transition.GetId(),
			SourceSubscriptionId:          srcSnap.GetSubscriptionId(),
			SourceSubscriptionVersion:     srcSnap.GetSubscriptionVersion(),
			SourcePeriodId:                srcSnap.GetPeriodId(),
			SourceComputePlanId:           srcSnap.GetComputePlanId(),
			SourceStoragePlanId:           srcSnap.GetStoragePlanId(),
			TargetComputePlanId:           request.GetComputePlanId(),
			TargetStoragePlanId:           request.GetStoragePlanId(),
			SourcePricePolicyVersionId:    srcSnap.GetAcceptedPricePolicyVersionId(),
			TargetPricePolicyVersionId:    resolution.Price.GetId(),
			SourceMonthlyUsdMicros:        srcSnap.GetAcceptedMonthlyUsdMicros(),
			TargetMonthlyUsdMicros:        targetMonthly,
			QuoteAt:                       timestamppb.New(quoteAt),
			PeriodStart:                   state.GetPeriodStart(),
			PeriodEnd:                     state.GetPeriodEnd(),
			ExecutionPlanId:               transition.GetExecutionPlan().GetId(),
			ExecutionPlanDigest:           transition.GetExecutionPlan().GetDigest(),
			QuoteAtMilliseconds:           quoteAtMs,
			PeriodStartMilliseconds:       periodStartMs,
			PeriodEndMilliseconds:         periodEndMs,
			SourceFinancialSnapshotDigest: state.GetSourceFinancialSnapshotDigest(),
		}

		var (
			quotePeriodStart time.Time
			quotePeriodEnd   time.Time
			quoteTotal       int64
			quoteLines       []*api.QuoteLine
		)
		switch transition.GetKind() {
		case api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UPGRADE_IMMEDIATE:
			periodMs := periodEndMs - periodStartMs
			effectiveStartMs := quoteAtMs
			if periodStartMs > effectiveStartMs {
				effectiveStartMs = periodStartMs
			}
			remainingMs := periodEndMs - effectiveStartMs
			chargeMicros, ok := upgradeChargeMicros(srcSnap.GetAcceptedMonthlyUsdMicros(), targetMonthly, periodMs, remainingMs)
			if !ok {
				return status.Error(codes.FailedPrecondition, "upgrade proration calculation is invalid for the subscription window")
			}
			delta := targetMonthly - srcSnap.GetAcceptedMonthlyUsdMicros()
			if delta < 0 {
				delta = 0
			}
			calc.Kind = api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_UPGRADE_IMMEDIATE
			calc.ChargeUsdMicros = chargeMicros
			calc.PlannedEffectiveAt = timestamppb.New(quoteAt)
			calc.UpgradeProration = &api.UpgradeProration{
				PeriodMilliseconds:    periodMs,
				RemainingMilliseconds: remainingMs,
				PriceDeltaUsdMicros:   delta,
				Rounding:              api.UpgradeProrationRoundingEnum_UPGRADE_PRORATION_ROUNDING_ENUM_CEIL_ONCE_USD_MICRO,
			}
			quotePeriodStart = state.GetPeriodStart().AsTime().UTC()
			quotePeriodEnd = state.GetPeriodEnd().AsTime().UTC()
			quoteTotal = chargeMicros
			quoteLines = []*api.QuoteLine{{
				Kind:            api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_PRODUCT,
				Description:     "upgrade prorated supplement",
				Quantity:        1,
				AmountUsdMicros: chargeMicros,
			}}
		case api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD:
			if !tsValid(state.GetNextPeriodStart()) || !tsValid(state.GetNextPeriodEnd()) || !state.GetNextPeriodEnd().AsTime().After(state.GetNextPeriodStart().AsTime()) {
				return status.Error(codes.FailedPrecondition, "next subscription period window is required for downgrade quote")
			}
			calc.Kind = api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_DOWNGRADE_NEXT_PERIOD
			calc.ChargeUsdMicros = 0
			calc.PlannedEffectiveAt = state.GetPeriodEnd()
			calc.NextPeriod = &api.NextPeriodPlanQuote{
				PeriodStart:          state.GetNextPeriodStart(),
				PeriodEnd:            state.GetNextPeriodEnd(),
				TotalUsdMicros:       targetMonthly,
				PricePolicyVersionId: resolution.Price.GetId(),
			}
			quotePeriodStart = state.GetNextPeriodStart().AsTime().UTC()
			quotePeriodEnd = state.GetNextPeriodEnd().AsTime().UTC()
			quoteTotal = targetMonthly
			quoteLines = targetLines
		default:
			return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "unsupported plan transition kind"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_NOT_SUPPORTED)
		}

		runtimeReq := state.GetRuntimeReadbackRequired()
		snapshotBytes, err := json.Marshal(quoteSnapshot{
			ComputePlanID:                 request.GetComputePlanId(),
			StoragePlanID:                 request.GetStoragePlanId(),
			PricePolicyVersionID:          resolution.Price.GetId(),
			RefundPolicyVersionID:         resolution.Refund.GetId(),
			RetentionPolicyVersionID:      resolution.Retention.GetId(),
			PeriodMonths:                  request.GetPeriodMonths(),
			PricingBasisUnixMillis:        quoteAtMs,
			ResourcePlan:                  plan,
			RuntimeReadbackRequired:       &runtimeReq,
			SourceFinancialSnapshotBytes:  state.GetSourceFinancialSnapshotBytes(),
			SourceFinancialSnapshotDigest: state.GetSourceFinancialSnapshotDigest(),
			ExecutionPlanID:               transition.GetExecutionPlan().GetId(),
			ExecutionPlanDigest:           transition.GetExecutionPlan().GetDigest(),
			TransitionID:                  transition.GetId(),
		})
		if err != nil {
			return status.Error(codes.Internal, "encode resize quote admission snapshot")
		}
		models, err := json.Marshal(modelSelections(nil))
		if err != nil {
			return status.Error(codes.Internal, "encode quote model selections")
		}
		calcBytes, err := protojson.Marshal(calc)
		if err != nil {
			return status.Error(codes.Internal, "encode plan change calculation")
		}

		tenantID := r.GetContext().GetScope().GetTenant().GetTenantId()
		srcVer := state.GetSubscriptionVersion()
		out.Id = id("quote")
		out.Purpose = api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESIZE
		out.WorkspaceId = proto.String(request.GetWorkspaceId())
		out.ComputePlanId = request.GetComputePlanId()
		out.StoragePlanId = request.GetStoragePlanId()
		out.PeriodMonths = request.GetPeriodMonths()
		out.PeriodStart = timestamppb.New(quotePeriodStart)
		out.PeriodEnd = timestamppb.New(quotePeriodEnd)
		out.PricePolicyVersionId = resolution.Price.GetId()
		out.RefundPolicyVersionId = resolution.Refund.GetId()
		out.RetentionPolicyVersionId = resolution.Retention.GetId()
		out.RefundTerms = resolution.Refund.GetCustomerTerms()
		out.RetentionTerms = resolution.Retention.GetCustomerTerms()
		out.ExpectedInterruption = firstNonEmptyCatalog(transition.GetExpectedInterruption(), "brief_runtime_restart")
		if runtimeReq {
			out.RuntimeReadbackRequirement = api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED
		} else {
			out.RuntimeReadbackRequirement = api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE
		}
		out.SourceSubscriptionVersion = &srcVer
		out.PlanChangeCalculation = calc
		out.LineItems = quoteLines
		out.TotalUsdMicros = quoteTotal
		out.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED
		out.ExpiresAt = timestamppb.New(quoteAt.Add(quoteValidity))
		out.CreatedAt = timestamppb.New(quoteAt)

		if _, err := tx.ExecContext(ctx, `INSERT INTO resource_catalog.quotes(id,tenant_id,actor_id,purpose,workspace_id,compute_plan_id,storage_plan_id,price_policy_version_id,refund_policy_version_id,retention_policy_version_id,total_usd_micros,period_start,period_end,status,input_digest,admission_snapshot,expires_at,created_at,model_selections,period_months,refund_terms,retention_terms,expected_interruption,plan_change_calculation,source_subscription_version) VALUES($1,$2,$3,'resize',$4,$5,$6,$7,$8,$9,$10,$11,$12,'offered',$13,$14,$15,now(),$16,$17,$18,$19,$20,$21,$22)`,
			out.Id, tenantID, r.GetContext().GetActorId(), out.GetWorkspaceId(), out.ComputePlanId, out.StoragePlanId,
			out.PricePolicyVersionId, out.RefundPolicyVersionId, out.RetentionPolicyVersionId, out.TotalUsdMicros,
			quotePeriodStart, quotePeriodEnd, quoteInputDigest(request, nil, snapshotBytes), snapshotBytes, quoteAt.Add(quoteValidity),
			models, out.PeriodMonths, out.RefundTerms, out.RetentionTerms, out.ExpectedInterruption, calcBytes, srcVer); err != nil {
			return dbError(err)
		}
		return insertQuoteItems(ctx, tx, out)
	})
	return out, err
}

func validateResizeQuoteRequest(request *api.QuoteRequest) error {
	if request == nil {
		return status.Error(codes.InvalidArgument, "a quote request is required")
	}
	if strings.TrimSpace(request.GetWorkspaceId()) == "" {
		return status.Error(codes.InvalidArgument, "a resize quote is bound to an existing workspace")
	}
	if request.GetCapabilityVersionId() != "" || request.GetApplicationSelection() != nil {
		return status.Error(codes.InvalidArgument, "a resize keeps the workspace's application selection")
	}
	if len(request.GetModelSelections()) > 0 {
		return status.Error(codes.InvalidArgument, "a resize keeps the workspace's model configuration")
	}
	if request.GetScheduledPlanChangeId() != "" {
		return status.Error(codes.InvalidArgument, "scheduledPlanChangeId is not valid for creating a resize quote")
	}
	if strings.TrimSpace(request.GetComputePlanId()) == "" || strings.TrimSpace(request.GetStoragePlanId()) == "" {
		return status.Error(codes.InvalidArgument, "computePlanId and storagePlanId are required")
	}
	if request.GetPeriodMonths() != 1 {
		return status.Error(codes.InvalidArgument, "periodMonths must be 1 for resize quotes")
	}
	return nil
}

func decodeAndVerifyFinancialSnapshot(state *api.SubscriptionPlanState) (*api.SourceFinancialSnapshot, error) {
	raw := state.GetSourceFinancialSnapshotBytes()
	wantDigest := state.GetSourceFinancialSnapshotDigest()
	if len(raw) == 0 || wantDigest == "" || digest(raw) != wantDigest {
		return nil, status.Error(codes.FailedPrecondition, "source financial snapshot bytes or digest verification failed")
	}
	snap := &api.SourceFinancialSnapshot{}
	if err := protojson.Unmarshal(raw, snap); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "source financial snapshot bytes cannot be decoded")
	}
	if snap.GetSubscriptionId() != state.GetSubscriptionId() ||
		snap.GetSubscriptionVersion() != state.GetSubscriptionVersion() ||
		snap.GetPeriodId() != state.GetCurrentPeriodId() ||
		snap.GetComputePlanId() != state.GetComputePlanId() ||
		snap.GetStoragePlanId() != state.GetStoragePlanId() ||
		snap.GetAcceptedPricePolicyVersionId() == "" ||
		snap.GetAcceptedPricePolicyVersionId() != state.GetAcceptedPricePolicyVersionId() ||
		snap.GetAcceptedMonthlyUsdMicros() != state.GetAcceptedMonthlyUsdMicros() ||
		snap.GetPeriodStartMilliseconds() != state.GetPeriodStartMilliseconds() ||
		snap.GetPeriodEndMilliseconds() != state.GetPeriodEndMilliseconds() {
		return nil, status.Error(codes.FailedPrecondition, "source financial snapshot disagrees with subscription plan state")
	}
	return snap, nil
}

func firstNonEmptyCatalog(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
