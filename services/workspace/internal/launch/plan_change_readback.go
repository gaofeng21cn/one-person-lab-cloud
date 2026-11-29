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
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

type planChangeActualOutcome struct {
	ChargeStatus           string          `json:"chargeStatus,omitempty"`
	DeliveryOutcome        string          `json:"deliveryOutcome,omitempty"`
	ResourceOutcome        string          `json:"resourceOutcome,omitempty"`
	RuntimeReadbackReq     string          `json:"runtimeReadbackRequirement,omitempty"`
	RequirementValidation  string          `json:"currentRequirementValidation,omitempty"`
	RiskCode               string          `json:"riskCode,omitempty"`
	LastValidatedAt        string          `json:"lastValidatedAt,omitempty"`
	NextPeriodChargeOpID   string          `json:"nextPeriodChargeOperationId,omitempty"`
	NextPeriodChargeStatus string          `json:"nextPeriodChargeStatus,omitempty"`
	RefundOperationIDs     []string        `json:"refundOperationIds,omitempty"`
	ExecutionEpoch         int64           `json:"executionEpoch,omitempty"`
	ResourceObservationID  string          `json:"resourceObservationReceiptId,omitempty"`
	RuntimeReadinessID     string          `json:"runtimeReadinessReceiptId,omitempty"`
	FailureReceiptID       string          `json:"failureReceiptId,omitempty"`
	FenceReceiptID         string          `json:"fenceReceiptId,omitempty"`
	RetainedIrreversible   bool            `json:"retainedIrreversibleResources,omitempty"`
	FailureEvidence        json.RawMessage `json:"failureEvidence,omitempty"`
}

func addBillingMonthsUTC(start time.Time, anchorDay int, months int) time.Time {
	if months <= 0 {
		months = 1
	}
	s := start.UTC()
	if anchorDay <= 0 {
		anchorDay = s.Day()
	}
	totalMonths := (s.Year() * 12) + int(s.Month()-1) + months
	year := totalMonths / 12
	month := time.Month(totalMonths%12 + 1)
	lastDay := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := anchorDay
	if day > lastDay {
		day = lastDay
	}
	return time.Date(year, month, day, s.Hour(), s.Minute(), s.Second(), s.Nanosecond(), time.UTC)
}

func (s *Service) ReadSubscriptionPlanState(ctx context.Context, r *api.ReadSubscriptionPlanStateRequest) (*api.SubscriptionPlanState, error) {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || (peer != owneridentity.ResourceCatalog.Service() && peer != owneridentity.Tenant.Service() && peer != owneridentity.Fabric.Service()) {
		return nil, status.Error(codes.Unauthenticated, "authorized Cloud peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	if workspaceID == "" {
		return nil, status.Error(codes.InvalidArgument, "workspace id is required")
	}

	var (
		tenantID, wsStatus, computePlanID, storagePlanID       string
		subID, pricePolicy, renewalMode, consentID, lastCharge sql.NullString
		subVersion, monthlyMicros, anchorDay, periodMonths     sql.NullInt64
		periodStart, periodEnd                                 sql.NullTime
	)
	err := s.Store.DB().QueryRowContext(ctx, `
		SELECT w.tenant_id, w.status, w.compute_plan_id, w.storage_plan_id,
		       s.id, s.version, s.current_period_start, s.current_period_end,
		       s.current_price_policy_version_id, s.current_monthly_usd_micros,
		       s.billing_anchor_day, s.period_months, s.renewal_mode,
		       s.renewal_consent_id, s.last_charge_wallet_operation_id
		FROM workspace.workspaces w
		LEFT JOIN workspace.subscriptions s ON s.workspace_id = w.id
		WHERE w.id = $1`, workspaceID).
		Scan(&tenantID, &wsStatus, &computePlanID, &storagePlanID,
			&subID, &subVersion, &periodStart, &periodEnd,
			&pricePolicy, &monthlyMicros,
			&anchorDay, &periodMonths, &renewalMode,
			&consentID, &lastCharge)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "Workspace not found")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if err = s.authorize(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE, workspaceResource(workspaceID), tenantID); err != nil {
		return nil, err
	}
	if wsStatus != "active" || !subID.Valid || !periodStart.Valid || !periodEnd.Valid {
		return &api.SubscriptionPlanState{
			WorkspaceId: workspaceID,
			Outcome:     api.Observation_OBSERVATION_REJECTED,
		}, nil
	}
	if !pricePolicy.Valid || strings.TrimSpace(pricePolicy.String) == "" || !monthlyMicros.Valid || monthlyMicros.Int64 < 0 {
		return nil, status.Error(codes.FailedPrecondition, "subscription lacks authoritative accepted price snapshot")
	}

	var periodID string
	var chargeReceiptID sql.NullString
	err = s.Store.DB().QueryRowContext(ctx, `
		SELECT id, charge_receipt_id
		FROM workspace.subscription_periods
		WHERE subscription_id = $1 AND period_start = $2 AND period_end = $3
		ORDER BY (charge_wallet_operation_id IS NOT DISTINCT FROM $4) DESC, id ASC
		LIMIT 1`, subID.String, periodStart.Time.UTC(), periodEnd.Time.UTC(), lastCharge.String).
		Scan(&periodID, &chargeReceiptID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.FailedPrecondition, "current subscription period row is missing")
	}
	if err != nil {
		return nil, dbError(err)
	}

	var unfinishedPC sql.NullString
	err = s.Store.DB().QueryRowContext(ctx, `
		SELECT id FROM workspace.plan_changes
		WHERE workspace_id = $1 AND status IN ('requested','scheduled','awaiting_payment','applying','needs_attention')
		ORDER BY created_at DESC, id DESC LIMIT 1`, workspaceID).Scan(&unfinishedPC)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, dbError(err)
	}

	var oblID, oblPC, oblStatus sql.NullString
	err = s.Store.DB().QueryRowContext(ctx, `
		SELECT id, plan_change_id, status
		FROM workspace.subscription_period_obligations
		WHERE subscription_id = $1 AND period_start = $2
		LIMIT 1`, subID.String, periodEnd.Time.UTC()).Scan(&oblID, &oblPC, &oblStatus)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, dbError(err)
	}

	var runtimeReq bool
	var currentDeploymentID sql.NullString
	var launchResultRaw []byte
	err = s.Store.DB().QueryRowContext(ctx, `
		SELECT COALESCE(result, '{}'::jsonb)
		FROM workspace.operations
		WHERE resource_id = $1 AND kind = 'create_workspace' AND status = 'succeeded'
		ORDER BY created_at DESC, id DESC LIMIT 1`, workspaceID).Scan(&launchResultRaw)
	if err == nil && len(launchResultRaw) > 0 {
		var launched orderResult
		if json.Unmarshal(launchResultRaw, &launched) == nil && len(launched.RuntimeCommand) > 0 {
			cmd := &api.RuntimeDeployCommand{}
			if protojson.Unmarshal(launched.RuntimeCommand, cmd) == nil && strings.TrimSpace(cmd.GetDeploymentId()) != "" {
				runtimeReq = true
				currentDeploymentID = sql.NullString{String: cmd.GetDeploymentId(), Valid: true}
			}
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, dbError(err)
	}

	pStart := periodStart.Time.UTC()
	pEnd := periodEnd.Time.UTC()
	pStartMs := pStart.UnixMilli()
	pEndMs := pEnd.UnixMilli()
	months := int(periodMonths.Int64)
	if months <= 0 {
		months = 1
	}
	aDay := int(anchorDay.Int64)
	if aDay <= 0 {
		aDay = pStart.Day()
	}
	nextStart := pEnd
	nextEnd := addBillingMonthsUTC(pEnd, aDay, months)

	srcOwnerRef := strings.TrimSpace(chargeReceiptID.String)
	if srcOwnerRef == "" {
		srcOwnerRef = periodID
	}
	snap := &api.SourceFinancialSnapshot{
		SchemaVersion:                1,
		SubscriptionId:               subID.String,
		SubscriptionVersion:          subVersion.Int64,
		PeriodId:                     periodID,
		ComputePlanId:                computePlanID,
		StoragePlanId:                storagePlanID,
		AcceptedPricePolicyVersionId: pricePolicy.String,
		AcceptedMonthlyUsdMicros:     monthlyMicros.Int64,
		OriginalPeriodStart:          pStart.Format(time.RFC3339Nano),
		OriginalPeriodEnd:            pEnd.Format(time.RFC3339Nano),
		PeriodStartMilliseconds:      pStartMs,
		PeriodEndMilliseconds:        pEndMs,
		BillingAnchorDay:             int32(aDay),
		SourceOwnerEvidenceReference: srcOwnerRef,
	}
	snapBytes, err := protojson.Marshal(snap)
	if err != nil {
		return nil, status.Error(codes.Internal, "encode source financial snapshot")
	}
	sum := sha256.Sum256(snapBytes)
	snapDigest := "sha256:" + hex.EncodeToString(sum[:])

	out := &api.SubscriptionPlanState{
		SubscriptionId:                 subID.String,
		WorkspaceId:                    workspaceID,
		SubscriptionVersion:            subVersion.Int64,
		CurrentPeriodId:                periodID,
		PeriodStart:                    timestamppb.New(pStart),
		PeriodEnd:                      timestamppb.New(pEnd),
		BillingAnchorDay:               int32(aDay),
		ComputePlanId:                  computePlanID,
		StoragePlanId:                  storagePlanID,
		AcceptedPricePolicyVersionId:   proto.String(pricePolicy.String),
		AcceptedMonthlyUsdMicros:       proto.Int64(monthlyMicros.Int64),
		NextPeriodStart:                timestamppb.New(nextStart),
		NextPeriodEnd:                  timestamppb.New(nextEnd),
		RenewalMode:                    parseRenewalMode(renewalMode.String),
		Outcome:                        api.Observation_OBSERVATION_CONFIRMED,
		RuntimeReadbackRequired:        runtimeReq,
		PeriodStartMilliseconds:        pStartMs,
		PeriodEndMilliseconds:          pEndMs,
		SourceFinancialSnapshotBytes:   snapBytes,
		SourceFinancialSnapshotDigest:  snapDigest,
		SourceFinancialSnapshot:        snap,
	}
	if unfinishedPC.Valid {
		out.UnfinishedPlanChangeId = proto.String(unfinishedPC.String)
	}
	if oblID.Valid {
		out.NextPeriodObligationId = proto.String(oblID.String)
		if (oblStatus.String == "accepted" || oblStatus.String == "confirmed") &&
			(!oblPC.Valid || (unfinishedPC.Valid && oblPC.String != unfinishedPC.String) || !unfinishedPC.Valid) {
			out.OtherFutureCommittedObligationId = proto.String(oblID.String)
		}
	}
	if consentID.Valid && strings.TrimSpace(consentID.String) != "" {
		out.RenewalConsentId = proto.String(consentID.String)
	}
	if currentDeploymentID.Valid {
		out.CurrentApplicationDeploymentId = proto.String(currentDeploymentID.String)
	}
	return out, nil
}

func (s *Service) ReadPlanChange(ctx context.Context, r *api.ReadPlanChangeRequest) (*api.PlanChange, error) {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || (peer != owneridentity.Tenant.Service() && peer != owneridentity.ResourceCatalog.Service()) {
		return nil, status.Error(codes.Unauthenticated, "Gateway Integration or Catalog peer required")
	}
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

func (s *Service) ReadNextPeriodObligation(ctx context.Context, r *api.ReadNextPeriodObligationRequest) (*api.NextPeriodObligation, error) {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || peer != owneridentity.Tenant.Service() {
		return nil, status.Error(codes.Unauthenticated, "Gateway Integration peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	subID := strings.TrimSpace(r.GetSubscriptionId())
	if subID == "" || r.GetPeriodStart() == nil || r.GetPeriodStart().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "subscriptionId and valid periodStart are required")
	}

	var (
		oblID, wsID, tenantID, targetCompute, targetStorage, targetPrice, quoteID, oblStatus string
		planChangeID, opID, walletOpID, consentID                                            sql.NullString
		srcVer, confVer                                                                      sql.NullInt64
		periodStart, periodEnd                                                               time.Time
		amountMicros, version                                                                int64
	)
	query := `
		SELECT o.id, o.workspace_id, w.tenant_id, o.period_start, o.period_end,
		       o.plan_change_id, o.target_compute_plan_id, o.target_storage_plan_id,
		       o.target_price_policy_version_id, o.amount_usd_micros, o.quote_id,
		       o.status, o.operation_id, o.wallet_operation_id,
		       COALESCE(pc.source_subscription_version, s.version),
		       o.confirmed_subscription_version, s.renewal_consent_id, o.version
		FROM workspace.subscription_period_obligations o
		JOIN workspace.subscriptions s ON s.id = o.subscription_id
		JOIN workspace.workspaces w ON w.id = o.workspace_id
		LEFT JOIN workspace.plan_changes pc ON pc.id = o.plan_change_id
		WHERE o.subscription_id = $1 AND o.period_start = $2`
	args := []any{subID, r.GetPeriodStart().AsTime().UTC()}
	if strings.TrimSpace(r.GetObligationId()) != "" {
		query += ` AND o.id = $3`
		args = append(args, r.GetObligationId())
	}
	err := s.Store.DB().QueryRowContext(ctx, query, args...).Scan(
		&oblID, &wsID, &tenantID, &periodStart, &periodEnd,
		&planChangeID, &targetCompute, &targetStorage,
		&targetPrice, &amountMicros, &quoteID,
		&oblStatus, &opID, &walletOpID,
		&srcVer, &confVer, &consentID, &version,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "next-period obligation not found")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if err = s.authorize(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READNEXTPERIODOBLIGATION, workspaceResource(wsID), tenantID); err != nil {
		return nil, err
	}

	statusVal, ok := api.PeriodObligationStatus_value["PERIOD_OBLIGATION_STATUS_"+strings.ToUpper(oblStatus)]
	if !ok || statusVal == 0 {
		return nil, status.Error(codes.DataLoss, "stored next-period obligation status is invalid")
	}
	out := &api.NextPeriodObligation{
		Id:                                oblID,
		WorkspaceId:                       wsID,
		SubscriptionId:                    subID,
		PeriodStart:                       timestamppb.New(periodStart.UTC()),
		PeriodEnd:                         timestamppb.New(periodEnd.UTC()),
		TargetComputePlanId:               targetCompute,
		TargetStoragePlanId:               targetStorage,
		AcceptedTargetPricePolicyVersionId: targetPrice,
		AmountUsdMicros:                   amountMicros,
		AcceptedQuoteId:                   quoteID,
		OperationId:                       opID.String,
		Status:                            api.PeriodObligationStatus(statusVal),
		SourceSubscriptionVersion:         srcVer.Int64,
		Outcome:                           api.Observation_OBSERVATION_CONFIRMED,
		Version:                           version,
	}
	if planChangeID.Valid {
		out.PlanChangeId = proto.String(planChangeID.String)
	}
	if walletOpID.Valid {
		out.WalletOperationId = proto.String(walletOpID.String)
	}
	if confVer.Valid {
		v := confVer.Int64
		out.ConfirmedSubscriptionVersion = &v
	}
	if consentID.Valid && strings.TrimSpace(consentID.String) != "" {
		out.RenewalConsentId = proto.String(consentID.String)
	}
	return out, nil
}

func (s *Service) ReadPlanChangeFailure(ctx context.Context, r *api.ReadPlanChangeFailureRequest) (*api.PlanChangeEvidence, error) {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok || peer != owneridentity.Tenant.Service() {
		return nil, status.Error(codes.Unauthenticated, "Gateway Integration peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	planChangeID := strings.TrimSpace(r.GetPlanChangeId())
	failureReceiptID := strings.TrimSpace(r.GetFailureReceiptId())
	if workspaceID == "" || planChangeID == "" || failureReceiptID == "" {
		return nil, status.Error(codes.InvalidArgument, "workspaceId, planChangeId and failureReceiptId are required")
	}

	var tenantID, storedStatus, observation string
	var actualRaw []byte
	err := s.Store.DB().QueryRowContext(ctx, `
		SELECT tenant_id, status, observation_result, COALESCE(actual_outcome, '{}'::jsonb)
		FROM workspace.plan_changes
		WHERE id = $1 AND workspace_id = $2`, planChangeID, workspaceID).
		Scan(&tenantID, &storedStatus, &observation, &actualRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "PlanChange not found")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if err = s.authorize(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE, workspaceResource(workspaceID), tenantID); err != nil {
		return nil, err
	}

	var actual planChangeActualOutcome
	if json.Unmarshal(actualRaw, &actual) != nil || len(actual.FailureEvidence) == 0 {
		return nil, status.Error(codes.FailedPrecondition, "PlanChange failure evidence has not been recorded")
	}
	ev := &api.PlanChangeEvidence{}
	if protojson.Unmarshal(actual.FailureEvidence, ev) != nil {
		return nil, status.Error(codes.DataLoss, "stored PlanChange failure evidence is invalid")
	}
	if ev.GetPlanChangeId() != planChangeID || ev.GetWorkspaceId() != workspaceID || ev.GetFailureReceiptId() != failureReceiptID {
		return nil, status.Error(codes.FailedPrecondition, "failure readback does not match requested failureReceiptId")
	}
	if (storedStatus != "failed" && storedStatus != "applying") ||
		ev.GetOutcome() != api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED ||
		ev.GetDeliveryOutcome() != api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_FAILED {
		return nil, status.Error(codes.FailedPrecondition, "PlanChange failure readback is not confirmed as definite undelivered failure")
	}
	switch ev.GetResourceOutcome() {
	case api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNCHANGED,
		api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_RESTORED,
		api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_IRREVERSIBLE_RESIDUAL:
		return ev, nil
	default:
		return nil, status.Error(codes.FailedPrecondition, "PlanChange resource outcome is not terminal")
	}
}

const planChangeColumns = `
	pc.id, pc.workspace_id, pc.tenant_id, pc.kind, pc.status,
	pc.source_compute_plan_id, pc.source_storage_plan_id,
	pc.target_compute_plan_id, pc.target_storage_plan_id,
	pc.source_price_policy_version_id, pc.target_price_policy_version_id,
	pc.source_subscription_id, pc.source_subscription_version, pc.source_period_id,
	pc.source_monthly_usd_micros, pc.target_monthly_usd_micros,
	pc.quote_id, pc.policy_version, pc.quote_at, pc.period_start, pc.period_end,
	pc.charge_usd_micros, pc.planned_effective_at, pc.applied_at,
	pc.operation_id, pc.execution_operation_id, pc.cancellation_operation_id,
	pc.charge_operation_id, pc.next_period_obligation_id,
	pc.next_period_start, pc.next_period_end, pc.next_period_charge_usd_micros,
	pc.schedule_version, pc.observation_result, pc.actual_outcome, pc.error_code,
	pc.created_at, pc.updated_at,
	pc.execution_plan_id, pc.execution_plan_digest,
	pc.quote_at_ms, pc.period_start_ms, pc.period_end_ms, pc.source_financial_snapshot_digest,
	o.wallet_operation_id, o.status, op.accepted_input`

const planChangeJoin = `
	FROM workspace.plan_changes pc
	LEFT JOIN workspace.subscription_period_obligations o ON o.id = pc.next_period_obligation_id
	LEFT JOIN workspace.operations op ON op.id = pc.operation_id`

func (s *Service) readPlanChangeRow(ctx context.Context, workspaceID, planChangeID string) (*api.PlanChange, string, error) {
	row := s.Store.DB().QueryRowContext(ctx, `SELECT `+planChangeColumns+planChangeJoin+` WHERE pc.id = $1 AND pc.workspace_id = $2`, planChangeID, workspaceID)
	pc, tenantID, err := scanPlanChange(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", status.Error(codes.NotFound, "PlanChange not found")
	}
	return pc, tenantID, err
}

func scanPlanChange(row rowScanner) (*api.PlanChange, string, error) {
	var (
		pcID, wsID, tenantID, kind, storedStatus, srcComp, srcStor, dstComp, dstStor, srcPrice, dstPrice string
		subID, srcPeriodID, quoteID, policyVer, opID, obs, execPlanID, execPlanDigest, snapDigest     string
		srcVer, srcMonthly, dstMonthly, chargeMicros, schedVer, quoteAtMs, pStartMs, pEndMs             int64
		quoteAt, pStart, pEnd, plannedAt, createdAt, updatedAt                                          time.Time
		appliedAt, nextStart, nextEnd                                                                   sql.NullTime
		execOpID, cancelOpID, chargeOpID, nextOblID, errCode, oblWalletOp, oblStatus                    sql.NullString
		nextChargeMicros                                                                                sql.NullInt64
		actualRaw, opInputRaw                                                                           []byte
	)
	if err := row.Scan(
		&pcID, &wsID, &tenantID, &kind, &storedStatus,
		&srcComp, &srcStor, &dstComp, &dstStor,
		&srcPrice, &dstPrice,
		&subID, &srcVer, &srcPeriodID,
		&srcMonthly, &dstMonthly,
		&quoteID, &policyVer, &quoteAt, &pStart, &pEnd,
		&chargeMicros, &plannedAt, &appliedAt,
		&opID, &execOpID, &cancelOpID,
		&chargeOpID, &nextOblID,
		&nextStart, &nextEnd, &nextChargeMicros,
		&schedVer, &obs, &actualRaw, &errCode,
		&createdAt, &updatedAt,
		&execPlanID, &execPlanDigest,
		&quoteAtMs, &pStartMs, &pEndMs, &snapDigest,
		&oblWalletOp, &oblStatus, &opInputRaw,
	); err != nil {
		return nil, "", dbError(err)
	}

	out := &api.PlanChange{
		Id:                             pcID,
		WorkspaceId:                    wsID,
		Kind:                           enumPlanChangeKind(kind),
		Status:                         enumPlanChangeStatus(storedStatus),
		SourceComputePlanId:            srcComp,
		SourceStoragePlanId:            srcStor,
		TargetComputePlanId:            dstComp,
		TargetStoragePlanId:            dstStor,
		SourcePricePolicyVersionId:     srcPrice,
		TargetPricePolicyVersionId:     dstPrice,
		SourceSubscriptionId:           subID,
		SourceSubscriptionVersion:      srcVer,
		SourcePeriodId:                 srcPeriodID,
		SourceMonthlyUsdMicros:         srcMonthly,
		TargetMonthlyUsdMicros:         dstMonthly,
		QuoteId:                        quoteID,
		PolicyVersion:                  api.PlanChangePolicyVersionEnum_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		QuoteAt:                        timestamppb.New(quoteAt.UTC()),
		PeriodStart:                    timestamppb.New(pStart.UTC()),
		PeriodEnd:                      timestamppb.New(pEnd.UTC()),
		ChargeUsdMicros:                chargeMicros,
		PlannedEffectiveAt:             timestamppb.New(plannedAt.UTC()),
		OperationId:                    opID,
		ScheduleVersion:                schedVer,
		ObservationResult:              enumPlanChangeObservation(obs),
		Cancellable:                    kind == "downgrade_next_period" && storedStatus == "scheduled" && !execOpID.Valid,
		CreatedAt:                      timestamppb.New(createdAt.UTC()),
		UpdatedAt:                      timestamppb.New(updatedAt.UTC()),
		DeliveryOutcome:                defaultDeliveryOutcome(storedStatus),
		ResourceOutcome:                defaultResourceOutcome(storedStatus),
		RuntimeReadbackRequirement:     defaultRuntimeRequirement(opInputRaw),
		CurrentRequirementValidation:   api.PlanChangeCurrentRequirementValidationEnum_PLAN_CHANGE_CURRENT_REQUIREMENT_VALIDATION_ENUM_NOT_CHECKED,
		ExecutionPlanId:                execPlanID,
		ExecutionPlanDigest:            execPlanDigest,
		QuoteAtMilliseconds:            quoteAtMs,
		PeriodStartMilliseconds:        pStartMs,
		PeriodEndMilliseconds:          pEndMs,
		SourceFinancialSnapshotDigest:  snapDigest,
	}
	if appliedAt.Valid {
		out.AppliedAt = timestamppb.New(appliedAt.Time.UTC())
	}
	if execOpID.Valid {
		out.ExecutionOperationId = proto.String(execOpID.String)
	}
	if cancelOpID.Valid {
		out.CancellationOperationId = proto.String(cancelOpID.String)
	}
	if chargeOpID.Valid {
		out.ChargeOperationId = proto.String(chargeOpID.String)
	}
	if nextOblID.Valid {
		out.NextPeriodObligationId = proto.String(nextOblID.String)
	}
	if nextStart.Valid {
		out.NextPeriodStart = timestamppb.New(nextStart.Time.UTC())
	}
	if nextEnd.Valid {
		out.NextPeriodEnd = timestamppb.New(nextEnd.Time.UTC())
	}
	if nextChargeMicros.Valid {
		v := nextChargeMicros.Int64
		out.NextPeriodChargeUsdMicros = &v
	}
	if errCode.Valid && errCode.String != "" {
		if n, ok := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+strings.ToUpper(errCode.String)]; ok && n != 0 {
			c := api.ErrorCodeEnum(n)
			out.ErrorCode = &c
		}
	}

	var actual planChangeActualOutcome
	if len(actualRaw) > 0 {
		_ = json.Unmarshal(actualRaw, &actual)
	}
	out.ChargeStatus = resolveChargeStatus(kind, storedStatus, chargeMicros, chargeOpID.String, actual.ChargeStatus)
	if kind == "downgrade_next_period" {
		out.NextPeriodChargeStatus = protoPlanChangeNextPeriodChargeStatus(actual.NextPeriodChargeStatus, oblStatus.String, oblWalletOp.String, storedStatus, nextChargeMicros)
		if actual.NextPeriodChargeOpID != "" {
			out.NextPeriodChargeOperationId = proto.String(actual.NextPeriodChargeOpID)
		} else if oblWalletOp.Valid && oblWalletOp.String != "" {
			out.NextPeriodChargeOperationId = proto.String(oblWalletOp.String)
		}
	}
	if len(actual.RefundOperationIDs) > 0 {
		out.RefundOperationIds = append([]string(nil), actual.RefundOperationIDs...)
	}
	if actual.DeliveryOutcome != "" {
		if n, ok := api.PlanChangeDeliveryOutcomeEnum_value["PLAN_CHANGE_DELIVERY_OUTCOME_ENUM_"+strings.ToUpper(actual.DeliveryOutcome)]; ok && n != 0 {
			out.DeliveryOutcome = api.PlanChangeDeliveryOutcomeEnum(n)
		}
	}
	if actual.ResourceOutcome != "" {
		if n, ok := api.PlanChangeResourceOutcomeEnum_value["PLAN_CHANGE_RESOURCE_OUTCOME_ENUM_"+strings.ToUpper(actual.ResourceOutcome)]; ok && n != 0 {
			out.ResourceOutcome = api.PlanChangeResourceOutcomeEnum(n)
		}
	}
	if actual.RuntimeReadbackReq != "" {
		if n, ok := api.PlanChangeRuntimeReadbackRequirementEnum_value["PLAN_CHANGE_RUNTIME_READBACK_REQUIREMENT_ENUM_"+strings.ToUpper(actual.RuntimeReadbackReq)]; ok && n != 0 {
			out.RuntimeReadbackRequirement = api.PlanChangeRuntimeReadbackRequirementEnum(n)
		}
	}
	if actual.RequirementValidation != "" {
		if n, ok := api.PlanChangeCurrentRequirementValidationEnum_value["PLAN_CHANGE_CURRENT_REQUIREMENT_VALIDATION_ENUM_"+strings.ToUpper(actual.RequirementValidation)]; ok && n != 0 {
			out.CurrentRequirementValidation = api.PlanChangeCurrentRequirementValidationEnum(n)
		}
	}
	if actual.RiskCode != "" {
		if n, ok := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+strings.ToUpper(actual.RiskCode)]; ok && n != 0 {
			c := api.ErrorCodeEnum(n)
			out.RiskCode = &c
		}
	}
	if actual.LastValidatedAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, actual.LastValidatedAt); err == nil {
			out.LastValidatedAt = timestamppb.New(t.UTC())
		}
	}
	return out, tenantID, nil
}

func enumPlanChangeKind(k string) api.PlanChangeKindEnum {
	if n, ok := api.PlanChangeKindEnum_value["PLAN_CHANGE_KIND_ENUM_"+strings.ToUpper(k)]; ok && n != 0 {
		return api.PlanChangeKindEnum(n)
	}
	return api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UNSPECIFIED
}

func enumPlanChangeStatus(st string) api.PlanChangeStatusEnum {
	if n, ok := api.PlanChangeStatusEnum_value["PLAN_CHANGE_STATUS_ENUM_"+strings.ToUpper(st)]; ok && n != 0 {
		return api.PlanChangeStatusEnum(n)
	}
	return api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_UNSPECIFIED
}

func enumPlanChangeObservation(obs string) api.PlanChangeObservationResultEnum {
	if n, ok := api.PlanChangeObservationResultEnum_value["PLAN_CHANGE_OBSERVATION_RESULT_ENUM_"+strings.ToUpper(obs)]; ok && n != 0 {
		return api.PlanChangeObservationResultEnum(n)
	}
	return api.PlanChangeObservationResultEnum_PLAN_CHANGE_OBSERVATION_RESULT_ENUM_UNKNOWN
}

func defaultDeliveryOutcome(st string) api.PlanChangeDeliveryOutcomeEnum {
	switch st {
	case "applied":
		return api.PlanChangeDeliveryOutcomeEnum_PLAN_CHANGE_DELIVERY_OUTCOME_ENUM_APPLIED
	case "failed", "cancelled":
		return api.PlanChangeDeliveryOutcomeEnum_PLAN_CHANGE_DELIVERY_OUTCOME_ENUM_FAILED
	case "needs_attention":
		return api.PlanChangeDeliveryOutcomeEnum_PLAN_CHANGE_DELIVERY_OUTCOME_ENUM_UNKNOWN
	default:
		return api.PlanChangeDeliveryOutcomeEnum_PLAN_CHANGE_DELIVERY_OUTCOME_ENUM_PENDING
	}
}

func defaultResourceOutcome(st string) api.PlanChangeResourceOutcomeEnum {
	switch st {
	case "applied":
		return api.PlanChangeResourceOutcomeEnum_PLAN_CHANGE_RESOURCE_OUTCOME_ENUM_TARGET_CONFIRMED
	case "needs_attention":
		return api.PlanChangeResourceOutcomeEnum_PLAN_CHANGE_RESOURCE_OUTCOME_ENUM_UNKNOWN
	default:
		return api.PlanChangeResourceOutcomeEnum_PLAN_CHANGE_RESOURCE_OUTCOME_ENUM_UNCHANGED
	}
}

func defaultRuntimeRequirement(opInputRaw []byte) api.PlanChangeRuntimeReadbackRequirementEnum {
	if len(opInputRaw) > 0 {
		var order acceptedOrder
		if json.Unmarshal(opInputRaw, &order) == nil && len(order.Quote) > 0 {
			offer := &api.QuoteAcceptance{}
			if protojson.Unmarshal(order.Quote, offer) == nil {
				switch offer.GetQuote().GetRuntimeReadbackRequirement() {
				case api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE:
					return api.PlanChangeRuntimeReadbackRequirementEnum_PLAN_CHANGE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE
				case api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED:
					return api.PlanChangeRuntimeReadbackRequirementEnum_PLAN_CHANGE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED
				}
			}
		}
	}
	return api.PlanChangeRuntimeReadbackRequirementEnum_PLAN_CHANGE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE
}

func resolveChargeStatus(kind, storedStatus string, chargeMicros int64, chargeOpID, override string) api.PlanChangeChargeStatusEnum {
	if override != "" {
		if n, ok := api.PlanChangeChargeStatusEnum_value["PLAN_CHANGE_CHARGE_STATUS_ENUM_"+strings.ToUpper(override)]; ok && n != 0 {
			return api.PlanChangeChargeStatusEnum(n)
		}
	}
	if kind == "downgrade_next_period" || chargeMicros == 0 {
		return api.PlanChangeChargeStatusEnum_PLAN_CHANGE_CHARGE_STATUS_ENUM_NOT_REQUIRED
	}
	if chargeOpID != "" {
		return api.PlanChangeChargeStatusEnum_PLAN_CHANGE_CHARGE_STATUS_ENUM_CONFIRMED
	}
	switch storedStatus {
	case "awaiting_payment":
		return api.PlanChangeChargeStatusEnum_PLAN_CHANGE_CHARGE_STATUS_ENUM_REQUESTED
	case "failed":
		return api.PlanChangeChargeStatusEnum_PLAN_CHANGE_CHARGE_STATUS_ENUM_REJECTED
	default:
		return api.PlanChangeChargeStatusEnum_PLAN_CHANGE_CHARGE_STATUS_ENUM_NOT_REQUESTED
	}
}

func protoPlanChangeNextPeriodChargeStatus(override, oblStatus, walletOpID, pcStatus string, amount sql.NullInt64) *api.PlanChangeNextPeriodChargeStatusEnum {
	var val api.PlanChangeNextPeriodChargeStatusEnum
	if override != "" {
		if n, ok := api.PlanChangeNextPeriodChargeStatusEnum_value["PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_"+strings.ToUpper(override)]; ok && n != 0 {
			val = api.PlanChangeNextPeriodChargeStatusEnum(n)
			return &val
		}
	}
	if amount.Valid && amount.Int64 == 0 {
		val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_NOT_REQUIRED
		return &val
	}
	switch oblStatus {
	case "confirmed":
		val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_CONFIRMED
	case "accepted":
		val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_REQUESTED
	case "failed":
		val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_REJECTED
	case "needs_attention":
		val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_UNKNOWN
	default:
		if walletOpID != "" {
			val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_REQUESTED
		} else if pcStatus == "cancelled" {
			val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_NOT_REQUESTED
		} else {
			val = api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_NOT_REQUESTED
		}
	}
	return &val
}
