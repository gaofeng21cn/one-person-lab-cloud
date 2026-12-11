package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"math/big"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
)

// quoteValidity is the offer lifetime this owner grants every quote. The contract
// requires a definite expiry the customer can see, not a per-caller value, so the
// owner names one.
const quoteValidity = 30 * time.Minute

// priceResolution is the exact effective version set for one approved plan pair at
// one instant. A pair with no published price has no resolution and cannot be
// quoted; there is no fallback rate.
type priceResolution struct {
	Price     *api.PricePolicyVersion
	Refund    *api.RefundPolicyVersion
	Retention *api.RetentionPolicyVersion
}

// resolvePrice selects the single effective price, refund and retention version
// for one approved pair. The latest version whose valid_from is not after the
// instant wins; an expired version is never replaced by an older one, because
// silently falling back would reprice an offer.
func (s *Service) resolvePrice(ctx context.Context, tx *sql.Tx, computePlanID, storagePlanID string, at time.Time) (*priceResolution, error) {
	resolution := &priceResolution{}
	var err error
	if resolution.Price, err = s.effectivePricePolicy(ctx, tx, computePlanID, storagePlanID, at); err != nil {
		return nil, err
	}
	algorithm := deleteRefundAlgorithm
	if resolution.Price.DailyUsdMicros != nil {
		algorithm = stopRefundAlgorithm
	}
	if resolution.Refund, err = s.effectiveRefundPolicy(ctx, tx, at, algorithm); err != nil {
		return nil, err
	}
	if resolution.Retention, err = s.effectiveRetentionPolicy(ctx, tx, at, resolution.Refund.GetRetentionPolicyVersionId(), algorithm == stopRefundAlgorithm); err != nil {
		return nil, err
	}
	return resolution, nil
}

func (s *Service) effectivePricePolicy(ctx context.Context, tx *sql.Tx, computePlanID, storagePlanID string, at time.Time) (*api.PricePolicyVersion, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+pricePolicyCols+` FROM resource_catalog.price_policy_versions WHERE compute_plan_id=$1 AND storage_plan_id=$2 AND valid_from<=$3 ORDER BY valid_from DESC,id DESC LIMIT 1`, computePlanID, storagePlanID, at)
	version, err := s.scanPricePolicy(row)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "the exact compute and storage plan pair has no approved price")
	}
	if version.GetValidUntil() != nil && !at.Before(version.GetValidUntil().AsTime()) {
		return nil, status.Error(codes.FailedPrecondition, "the effective price version has expired; a new price version is required")
	}
	return version, nil
}

func (s *Service) effectiveRefundPolicy(ctx context.Context, tx *sql.Tx, at time.Time, algorithm string) (*api.RefundPolicyVersion, error) {
	v, err := scanRefundPolicy(tx.QueryRowContext(ctx, `SELECT id,version_label,algorithm,retention_policy_version_id,customer_terms,valid_from,valid_until,created_at FROM resource_catalog.refund_policy_versions WHERE valid_from<=$1 AND algorithm=$2 ORDER BY valid_from DESC,id DESC LIMIT 1`, at, algorithm))
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "no approved refund policy is effective")
	}
	if v.GetValidUntil() != nil && !at.Before(v.GetValidUntil().AsTime()) {
		return nil, status.Error(codes.FailedPrecondition, "the effective refund policy has expired; a new version is required")
	}
	return v, nil
}

func (s *Service) effectiveRetentionPolicy(ctx context.Context, tx *sql.Tx, at time.Time, linkedID string, linked bool) (*api.RetentionPolicyVersion, error) {
	return scanRetentionPolicy(tx.QueryRowContext(ctx, `SELECT id,version_label,workspace_data_disposition,package_history_disposition,build_history_disposition,tenant_restore_days,customer_terms,created_at,hot_retention_hours,cold_retention_days FROM resource_catalog.retention_policy_versions WHERE valid_from<=$1 AND (NOT $2 OR id=$3) ORDER BY valid_from DESC,id DESC LIMIT 1`, at, linked, linkedID))
}

// quoteSnapshot is the immutable basis a quote is bound to. It is stored so a
// later read explains exactly what was priced without consulting current tables.
type quoteSnapshot struct {
	ComputePlanID                 string                    `json:"computePlanId"`
	StoragePlanID                 string                    `json:"storagePlanId"`
	PricePolicyVersionID          string                    `json:"pricePolicyVersionId"`
	RefundPolicyVersionID         string                    `json:"refundPolicyVersionId"`
	RetentionPolicyVersionID      string                    `json:"retentionPolicyVersionId"`
	PeriodMonths                  int32                     `json:"periodMonths"`
	PricingBasisUnixMillis        int64                     `json:"pricingBasisUnixMillis"`
	ResourcePlan                  *api.ResourcePlanSnapshot `json:"resourcePlan,omitempty"`
	AcceptedWorkspaceID           string                    `json:"acceptedWorkspaceId,omitempty"`
	RuntimeReadbackRequired       *bool                     `json:"runtimeReadbackRequired,omitempty"`
	SourceFinancialSnapshotBytes  []byte                    `json:"sourceFinancialSnapshotBytes,omitempty"`
	SourceFinancialSnapshotDigest string                    `json:"sourceFinancialSnapshotDigest,omitempty"`
	ExecutionPlanID               string                    `json:"executionPlanId,omitempty"`
	ExecutionPlanDigest           string                    `json:"executionPlanDigest,omitempty"`
	TransitionID                  string                    `json:"transitionId,omitempty"`
}

// CreateQuote prices one offer exactly once and stores the immutable offer.
//
// The deploy variant prices a new Workspace; the resize variant prices a D17
// plan change; the renew variant prices one manual renewal of an existing Workspace.
func (s *Service) CreateQuote(ctx context.Context, r *api.CreateQuoteRpcRequest) (*api.Quote, error) {
	if err := s.auth(ctx, r.GetContext(), "CreateQuote", false); err != nil {
		return nil, err
	}
	request := r.GetBody()
	switch request.GetPurpose() {
	case api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_DEPLOY:
		return s.createDeployQuote(ctx, r, request)
	case api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RENEW:
		return s.createRenewQuote(ctx, r, request)
	case api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_REVIVE:
		return s.createReviveQuote(ctx, r, request)
	case api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_START:
		return s.createWorkspacePeriodQuote(ctx, r, request, "start", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_START, "start_from_stopped")
	case api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RESTORE:
		return s.createWorkspacePeriodQuote(ctx, r, request, "restore", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESTORE, "restore_from_archive")
	case api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RESIZE:
		return s.createResizeQuote(ctx, r, request)
	default:
		return nil, status.Error(codes.InvalidArgument, "purpose must be deploy, resize, renew, revive, start or restore")
	}
}

// createDeployQuote prices one deploy request exactly once and stores the
// immutable offer. This owner charges nothing, reserves no capacity and writes no
// subscription obligation: it fixes the price and the policy versions the
// customer will later accept.
func (s *Service) createDeployQuote(ctx context.Context, r *api.CreateQuoteRpcRequest, request *api.QuoteRequest) (*api.Quote, error) {
	selection, err := validateDeployQuoteRequest(request)
	if err != nil {
		return nil, err
	}
	out := &api.Quote{}
	err = s.command(ctx, r.GetContext(), "CreateQuote", request, out, func(tx *sql.Tx) error {
		// The original response wins before current catalog admission or pricing:
		// a retry must not lose its quote when a plan or policy later expires.
		now := time.Now().UTC()
		resolution, err := s.resolvePrice(ctx, tx, request.ComputePlanId, request.StoragePlanId, now)
		if err != nil {
			return err
		}
		if err := s.assertAvailablePlanPair(ctx, tx, request.ComputePlanId, request.StoragePlanId, now); err != nil {
			return err
		}
		plan, err := frozenResourcePlan(ctx, tx, request.ComputePlanId, request.StoragePlanId, request.PeriodMonths)
		if err != nil {
			return err
		}
		periodStart := now.UTC()
		periodEnd, lines, total, err := priceQuotePeriod(request, resolution, plan, out, periodStart)
		if err != nil {
			return err
		}
		tenantID := r.GetContext().GetScope().GetTenant().GetTenantId()
		snapshot, err := json.Marshal(quoteSnapshot{
			ComputePlanID:            request.ComputePlanId,
			StoragePlanID:            request.StoragePlanId,
			PricePolicyVersionID:     resolution.Price.Id,
			RefundPolicyVersionID:    resolution.Refund.Id,
			RetentionPolicyVersionID: resolution.Retention.Id,
			PeriodMonths:             request.PeriodMonths,
			PricingBasisUnixMillis:   now.UnixMilli(),
			ResourcePlan:             plan,
		})
		if err != nil {
			return status.Error(codes.Internal, "encode the quote admission snapshot")
		}
		models, err := json.Marshal(modelSelections(request.ModelSelections))
		if err != nil {
			return status.Error(codes.Internal, "encode the quote model selections")
		}
		out.Id = id("quote")
		out.Purpose = api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY
		out.ComputePlanId = request.ComputePlanId
		out.StoragePlanId = request.StoragePlanId
		out.ModelSelections = request.ModelSelections
		out.PeriodMonths = request.PeriodMonths
		out.PeriodStart = timestamppb.New(periodStart)
		out.PeriodEnd = timestamppb.New(periodEnd)
		out.PricePolicyVersionId = resolution.Price.Id
		out.RefundPolicyVersionId = resolution.Refund.Id
		out.RetentionPolicyVersionId = resolution.Retention.Id
		out.RefundTerms = resolution.Refund.CustomerTerms
		out.RetentionTerms = resolution.Retention.CustomerTerms
		out.ExpectedInterruption = "none_before_execution"
		out.RuntimeReadbackRequirement = api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED
		out.LineItems = lines
		out.TotalUsdMicros = total
		out.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED
		out.ExpiresAt = timestamppb.New(now.Add(quoteValidity))
		out.CreatedAt = timestamppb.Now()
		// The offer freezes exactly the selected source. A default OPL App names an
		// approved Runtime Release and never a CapabilityVersion or Package; a built
		// Agent names its CapabilityVersion. runtimeReadbackRequirement stays REQUIRED
		// for both: an absent CapabilityVersion never means not_applicable.
		applicationKind := "agent"
		if selection.GetKind() == api.WorkspaceApplicationSelectionKindEnum_WORKSPACE_APPLICATION_SELECTION_KIND_ENUM_OPL_APP {
			applicationKind = "opl_app"
			out.RuntimeVersionId = proto.String(selection.GetRuntimeVersionId())
		} else {
			out.CapabilityVersionId = proto.String(selection.GetCapabilityVersionId())
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO resource_catalog.quotes(id,tenant_id,actor_id,purpose,capability_version_id,runtime_version_id,application_kind,compute_plan_id,storage_plan_id,price_policy_version_id,refund_policy_version_id,retention_policy_version_id,total_usd_micros,period_start,period_end,status,input_digest,admission_snapshot,expires_at,created_at,model_selections,period_months,refund_terms,retention_terms,expected_interruption,period_days,daily_usd_micros,hot_retention_hours,cold_retention_days) VALUES($1,$2,$3,'deploy',$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,'offered',$15,$16,$17,now(),$18,$19,$20,$21,$22,$23,$24,$25,$26)`,
			out.Id, tenantID, r.GetContext().GetActorId(), nullable(out.GetCapabilityVersionId()), nullable(out.GetRuntimeVersionId()), applicationKind, out.ComputePlanId, out.StoragePlanId,
			out.PricePolicyVersionId, out.RefundPolicyVersionId, out.RetentionPolicyVersionId, out.TotalUsdMicros,
			periodStart, periodEnd, quoteInputDigest(request, selection, snapshot), snapshot, now.Add(quoteValidity),
			models, out.PeriodMonths, out.RefundTerms, out.RetentionTerms, out.ExpectedInterruption, out.PeriodDays, out.DailyUsdMicros, out.HotRetentionHours, out.ColdRetentionDays); err != nil {
			return dbError(err)
		}
		return insertQuoteItems(ctx, tx, out)
	})
	return out, err
}

// createRenewQuote prices one manual renewal of an existing Workspace.
//
// A renewal continues a subscription: it keeps the Workspace's plan and its
// application, and prices the same approved plan pair at the price version that
// is effective now. The offer states the price, the duration and the renewal
// terms the price policy publishes; where the renewed paid period is placed in
// time, and whether a stopped Workspace resumes, belongs to the Workspace owner
// that owns the subscription.
func (s *Service) createRenewQuote(ctx context.Context, r *api.CreateQuoteRpcRequest, request *api.QuoteRequest) (*api.Quote, error) {
	return s.createWorkspacePeriodQuote(ctx, r, request, "renew", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RENEW, "none_before_period_update")
}

// createReviveQuote prices restoring an expired, suspended Workspace onto a
// fresh paid period without changing its plan pair, application, or models.
func (s *Service) createReviveQuote(ctx context.Context, r *api.CreateQuoteRpcRequest, request *api.QuoteRequest) (*api.Quote, error) {
	return s.createWorkspacePeriodQuote(ctx, r, request, "revive", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_REVIVE, "resume_from_suspended")
}

func (s *Service) createWorkspacePeriodQuote(ctx context.Context, r *api.CreateQuoteRpcRequest, request *api.QuoteRequest, storedPurpose string, protoPurpose api.QuotePurposeEnum, expectedInterruption string) (*api.Quote, error) {
	if err := validateRenewOrReviveQuoteRequest(request, storedPurpose); err != nil {
		return nil, err
	}
	out := &api.Quote{}
	err := s.command(ctx, r.GetContext(), "CreateQuote", request, out, func(tx *sql.Tx) error {
		// The original response wins before current catalog admission or pricing:
		// a retry must not lose its offer when a plan or policy later changes.
		now := time.Now().UTC()
		resolution, err := s.resolvePrice(ctx, tx, request.ComputePlanId, request.StoragePlanId, now)
		if err != nil {
			return err
		}
		if err := assertRenewablePlanPair(ctx, tx, request.ComputePlanId, request.StoragePlanId); err != nil {
			return err
		}
		plan, err := frozenResourcePlan(ctx, tx, request.ComputePlanId, request.StoragePlanId, request.PeriodMonths)
		if err != nil {
			return err
		}
		periodStart := now.UTC()
		periodEnd, lines, total, err := priceQuotePeriod(request, resolution, plan, out, periodStart)
		if err != nil {
			return err
		}
		tenantID := r.GetContext().GetScope().GetTenant().GetTenantId()
		snapshot, err := json.Marshal(quoteSnapshot{
			ComputePlanID:            request.ComputePlanId,
			StoragePlanID:            request.StoragePlanId,
			PricePolicyVersionID:     resolution.Price.Id,
			RefundPolicyVersionID:    resolution.Refund.Id,
			RetentionPolicyVersionID: resolution.Retention.Id,
			PeriodMonths:             request.PeriodMonths,
			PricingBasisUnixMillis:   now.UnixMilli(),
			ResourcePlan:             plan,
		})
		if err != nil {
			return status.Error(codes.Internal, "encode the "+storedPurpose+" admission snapshot")
		}
		models, err := json.Marshal(modelSelections(nil))
		if err != nil {
			return status.Error(codes.Internal, "encode the quote model selections")
		}
		out.Id = id("quote")
		out.Purpose = protoPurpose
		out.WorkspaceId = request.WorkspaceId
		out.ComputePlanId = request.ComputePlanId
		out.StoragePlanId = request.StoragePlanId
		out.PeriodMonths = request.PeriodMonths
		out.PeriodStart = timestamppb.New(periodStart)
		out.PeriodEnd = timestamppb.New(periodEnd)
		out.PricePolicyVersionId = resolution.Price.Id
		out.RefundPolicyVersionId = resolution.Refund.Id
		out.RetentionPolicyVersionId = resolution.Retention.Id
		out.RefundTerms = resolution.Refund.CustomerTerms
		out.RetentionTerms = resolution.Retention.CustomerTerms
		out.ExpectedInterruption = expectedInterruption
		out.RuntimeReadbackRequirement = api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED
		out.LineItems = lines
		out.TotalUsdMicros = total
		out.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED
		out.ExpiresAt = timestamppb.New(now.Add(quoteValidity))
		out.CreatedAt = timestamppb.Now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO resource_catalog.quotes(id,tenant_id,actor_id,purpose,workspace_id,compute_plan_id,storage_plan_id,price_policy_version_id,refund_policy_version_id,retention_policy_version_id,total_usd_micros,period_start,period_end,status,input_digest,admission_snapshot,expires_at,created_at,model_selections,period_months,refund_terms,retention_terms,expected_interruption,period_days,daily_usd_micros,hot_retention_hours,cold_retention_days) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'offered',$14,$15,$16,now(),$17,$18,$19,$20,$21,$22,$23,$24,$25)`,
			out.Id, tenantID, r.GetContext().GetActorId(), storedPurpose, out.GetWorkspaceId(), out.ComputePlanId, out.StoragePlanId,
			out.PricePolicyVersionId, out.RefundPolicyVersionId, out.RetentionPolicyVersionId, out.TotalUsdMicros,
			periodStart, periodEnd, quoteInputDigest(request, nil, snapshot), snapshot, now.Add(quoteValidity),
			models, out.PeriodMonths, out.RefundTerms, out.RetentionTerms, out.ExpectedInterruption, out.PeriodDays, out.DailyUsdMicros, out.HotRetentionHours, out.ColdRetentionDays); err != nil {
			return dbError(err)
		}
		return insertQuoteItems(ctx, tx, out)
	})
	return out, err
}

// validateRenewOrReviveQuoteRequest admits renew and revive variants. Both are
// bound to one existing Workspace and keep its plan pair, application and models.
func validateRenewOrReviveQuoteRequest(request *api.QuoteRequest, storedPurpose string) error {
	if request == nil {
		return status.Error(codes.InvalidArgument, "a quote request is required")
	}
	if request.GetWorkspaceId() == "" {
		return status.Error(codes.InvalidArgument, "a "+storedPurpose+" quote is bound to an existing workspace")
	}
	if request.GetCapabilityVersionId() != "" || request.GetApplicationSelection() != nil ||
		((storedPurpose == "start" || storedPurpose == "restore") && request.CapabilityVersionId != nil) {
		return status.Error(codes.InvalidArgument, "a "+storedPurpose+" quote keeps the workspace's application selection")
	}
	if len(request.GetModelSelections()) > 0 {
		return status.Error(codes.InvalidArgument, "a "+storedPurpose+" quote keeps the workspace's model configuration")
	}
	if request.GetScheduledPlanChangeId() != "" || ((storedPurpose == "start" || storedPurpose == "restore") && request.ScheduledPlanChangeId != nil) {
		return status.Error(codes.InvalidArgument, "scheduledPlanChangeId is not valid for the "+storedPurpose+" variant")
	}
	if request.GetComputePlanId() == "" || request.GetStoragePlanId() == "" {
		return status.Error(codes.InvalidArgument, "computePlanId and storagePlanId are required")
	}
	if request.PeriodDays == nil && request.GetPeriodMonths() != renewalPolicy().GetMonths() {
		return status.Error(codes.InvalidArgument, "periodMonths must match the published renewal policy")
	}
	return nil
}

// validateDeployQuoteRequest admits the deploy variant this slice implements. The
// other variants are refused with the specific reason rather than answered with a
// deploy-shaped offer.
func validateDeployQuoteRequest(request *api.QuoteRequest) (*api.WorkspaceApplicationSelection, error) {
	if request == nil {
		return nil, status.Error(codes.InvalidArgument, "a quote request is required")
	}
	if request.GetPurpose() != api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_DEPLOY {
		return nil, status.Error(codes.InvalidArgument, "purpose must be deploy")
	}
	if request.GetWorkspaceId() != "" {
		return nil, status.Error(codes.InvalidArgument, "a deploy quote is not bound to an existing workspace")
	}
	// A deploy quote freezes exactly one application source. The default OPL App
	// names an approved Runtime Release; a built Agent names a CapabilityVersion.
	// The two are mutually exclusive and neither is implicit.
	selection, err := deployApplicationSelection(request)
	if err != nil {
		return nil, err
	}
	if request.GetComputePlanId() == "" || request.GetStoragePlanId() == "" {
		return nil, status.Error(codes.InvalidArgument, "computePlanId and storagePlanId are required")
	}
	if request.PeriodDays == nil && request.GetPeriodMonths() != 1 {
		return nil, status.Error(codes.InvalidArgument, "periodMonths must be 1")
	}
	if request.GetScheduledPlanChangeId() != "" {
		return nil, status.Error(codes.InvalidArgument, "scheduledPlanChangeId is not valid for the deploy variant")
	}
	return selection, nil
}

// deployApplicationSelection normalizes the deploy request's application source.
// The explicit applicationSelection is the contract field; the legacy
// capabilityVersionId remains accepted only as the agent branch of the same
// selection, so an existing agent caller and the new default-App caller both
// decode to one of the two mutually exclusive shapes. A caller that presents both
// forms, neither form, or a kind that disagrees with its id is rejected.
func deployApplicationSelection(request *api.QuoteRequest) (*api.WorkspaceApplicationSelection, error) {
	explicit := request.GetApplicationSelection()
	legacyCapability := request.GetCapabilityVersionId()
	if explicit == nil {
		if legacyCapability == "" {
			return nil, status.Error(codes.InvalidArgument, "a deploy quote requires an application selection")
		}
		return &api.WorkspaceApplicationSelection{
			Kind:                api.WorkspaceApplicationSelectionKindEnum_WORKSPACE_APPLICATION_SELECTION_KIND_ENUM_AGENT,
			CapabilityVersionId: proto.String(legacyCapability),
		}, nil
	}
	if legacyCapability != "" {
		return nil, status.Error(codes.InvalidArgument, "applicationSelection and capabilityVersionId are mutually exclusive")
	}
	if err := contracts.ValidateWorkspaceApplicationSelection(explicit); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return explicit, nil
}

// Quote admission uses the same availability as the customer plan list. Hold
// both plan rows until the offer commits so retirement cannot race admission.
func (s *Service) assertAvailablePlanPair(ctx context.Context, tx *sql.Tx, computePlanID, storagePlanID string, at time.Time) error {
	var computeStatus, storageStatus, computeProvider, computeBilling, storageProvider, storageBilling string
	var computeFrom, storageFrom time.Time
	var computeUntil, storageUntil sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT c.status,c.valid_from,c.valid_until,c.provider,c.billing_mode,s.status,s.valid_from,s.valid_until,s.provider,s.billing_mode FROM resource_catalog.compute_plans c JOIN resource_catalog.storage_plans s ON s.id=$2 WHERE c.id=$1 FOR SHARE OF c,s`, computePlanID, storagePlanID).
		Scan(&computeStatus, &computeFrom, &computeUntil, &computeProvider, &computeBilling, &storageStatus, &storageFrom, &storageUntil, &storageProvider, &storageBilling)
	if err != nil {
		return dbError(err)
	}
	compute, err := availability(computeStatus, computeFrom, nullOrZero(computeUntil), at)
	if err != nil {
		return err
	}
	storage, err := availability(storageStatus, storageFrom, nullOrZero(storageUntil), at)
	if err != nil {
		return err
	}
	if compute != "available" || storage != "available" {
		return status.Error(codes.FailedPrecondition, "both plans in a quote must be available at pricing time")
	}
	if computeProvider != s.Profile.Provider || computeBilling != s.Profile.BillingMode ||
		storageProvider != s.Profile.Provider || storageBilling != s.Profile.BillingMode {
		return status.Error(codes.FailedPrecondition, "both plans in a quote must match the active instance provider and billing mode")
	}
	return nil
}

// assertRenewablePlanPair admits the plan pair a renewal continues.
//
// A renewal is not a new sale: a plan the operator deprecated stops new sales
// but must not strand the customer who already paid for it, so a deprecated
// pair is still renewable. A revoked plan is refused, because the operator
// withdrew that plan from every tenant.
func assertRenewablePlanPair(ctx context.Context, tx *sql.Tx, computePlanID, storagePlanID string) error {
	var computeStatus, storageStatus string
	err := tx.QueryRowContext(ctx, `SELECT c.status,s.status FROM resource_catalog.compute_plans c JOIN resource_catalog.storage_plans s ON s.id=$2 WHERE c.id=$1 FOR SHARE OF c,s`, computePlanID, storagePlanID).
		Scan(&computeStatus, &storageStatus)
	if err != nil {
		return dbError(err)
	}
	for _, plan := range []struct {
		kind, status string
	}{
		{"compute", computeStatus},
		{"storage", storageStatus},
	} {
		switch plan.status {
		case "approved", "deprecated":
		case "revoked":
			return status.Errorf(codes.FailedPrecondition, "the %s plan of this renewal was revoked", plan.kind)
		default:
			return status.Errorf(codes.DataLoss, "unknown stored %s plan status %q", plan.kind, plan.status)
		}
	}
	return nil
}

// priceQuotePeriod binds a whole-day ceiling to both the quote and the provider snapshot.
func priceQuotePeriod(request *api.QuoteRequest, resolution *priceResolution, plan *api.ResourcePlanSnapshot, quote *api.Quote, start time.Time) (time.Time, []*api.QuoteLine, int64, error) {
	price := resolution.Price
	if (plan.BillingMode == "SERVERLESS_CEILING") != (price.DailyUsdMicros != nil) {
		return time.Time{}, nil, 0, status.Error(codes.FailedPrecondition, "price policy does not match the plan billing mode")
	}
	lines, referenceTotal, err := pricedLineItems(price)
	if err != nil {
		return time.Time{}, nil, 0, err
	}
	months := request.GetPeriodMonths()
	if price.DailyUsdMicros == nil {
		if request.PeriodDays != nil || months != 1 {
			return time.Time{}, nil, 0, status.Error(codes.InvalidArgument, "monthly quotes require periodMonths=1 and no periodDays")
		}
		return start.AddDate(0, 1, 0), lines, referenceTotal, nil
	}
	days := request.GetPeriodDays()
	if request.PeriodDays == nil && months == 1 {
		days = 30
	}
	if days < 1 || days > 31 || !slices.Contains(price.AllowedPeriodDays, days) ||
		(days == 30 && months != 1) || (days != 30 && months != 0 && months != 1) {
		return time.Time{}, nil, 0, status.Error(codes.InvalidArgument, "periodDays and periodMonths must match the published ceiling policy")
	}
	total, err := contracts.ServerlessCeilingTotalMicros(price.GetDailyUsdMicros(), days)
	reference, referenceErr := contracts.ServerlessCeilingTotalMicros(price.GetDailyUsdMicros(), 30)
	if err != nil || referenceErr != nil || reference <= 0 || reference != referenceTotal {
		return time.Time{}, nil, 0, status.Error(codes.DataLoss, "stored daily price and reference ceiling are inconsistent")
	}
	// Scale cumulative subtotals before taking differences. This assigns fractional
	// micros deterministically and makes the last subtotal equal the exact ceiling.
	var subtotal, previous int64
	for _, line := range lines {
		subtotal += line.AmountUsdMicros
		scaled := new(big.Int).Mul(big.NewInt(subtotal), big.NewInt(int64(days)))
		scaled.Quo(scaled, big.NewInt(30))
		line.AmountUsdMicros = scaled.Int64() - previous
		line.Description = quoteLineKind(line.Kind) + " ceiling period"
		previous = scaled.Int64()
	}
	quote.PeriodDays, plan.PeriodDays = proto.Int32(days), proto.Int32(days)
	quote.DailyUsdMicros, plan.DailyUsdMicros = price.DailyUsdMicros, price.DailyUsdMicros
	quote.HotRetentionHours, plan.HotRetentionHours = resolution.Retention.HotRetentionHours, resolution.Retention.HotRetentionHours
	quote.ColdRetentionDays, plan.ColdRetentionDays = resolution.Retention.ColdRetentionDays, resolution.Retention.ColdRetentionDays
	return start.Add(time.Duration(days) * 24 * time.Hour), lines, total, nil
}

// pricedLineItems builds the offer lines and the total under the contract money
// rule: total = sum(compute, storage, product) minus sum(adjustment_credit), every
// line non-negative, the additions checked so a pair of lines cannot wrap.
func pricedLineItems(price *api.PricePolicyVersion) ([]*api.QuoteLine, int64, error) {
	lines := make([]*api.QuoteLine, 0, 3)
	add := func(kind api.QuoteLineKindEnum, description string, amount int64) {
		if amount == 0 {
			return
		}
		lines = append(lines, &api.QuoteLine{Kind: kind, Description: description, Quantity: 1, AmountUsdMicros: amount})
	}
	add(api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_COMPUTE, "compute monthly", price.GetComputeMonthlyUsdMicros())
	add(api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_STORAGE, "storage monthly", price.GetStorageMonthlyUsdMicros())
	add(api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_PRODUCT, "product monthly", price.GetProductMonthlyUsdMicros())
	total, err := sumQuoteLines(lines)
	if err != nil {
		return nil, 0, err
	}
	return lines, total, nil
}

func sumQuoteLines(lines []*api.QuoteLine) (int64, error) {
	var positive, credit int64
	for _, line := range lines {
		amount := line.GetAmountUsdMicros()
		if amount < 0 {
			return 0, status.Error(codes.InvalidArgument, "a quote line amount must not be negative")
		}
		var err error
		if line.GetKind() == api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_ADJUSTMENT_CREDIT {
			credit, err = checkedQuoteAdd(credit, amount)
		} else {
			positive, err = checkedQuoteAdd(positive, amount)
		}
		if err != nil {
			return 0, err
		}
	}
	if credit > positive {
		return 0, status.Error(codes.InvalidArgument, "quote credits exceed the charges they offset")
	}
	return positive - credit, nil
}

func checkedQuoteAdd(left, right int64) (int64, error) {
	if right > 0 && left > math.MaxInt64-right {
		return 0, status.Error(codes.InvalidArgument, "the quote total exceeds the int64 micro-dollar range")
	}
	return left + right, nil
}

func modelSelections(selections []*api.ModelSelection) []map[string]string {
	out := make([]map[string]string, 0, len(selections))
	for _, selection := range selections {
		out = append(out, map[string]string{"slot": selection.GetSlot(), "modelId": selection.GetModelId()})
	}
	return out
}

// quoteInputDigest binds the offer to its exact input so an acceptance can prove
// it accepted this offer and not another with the same plan pair.
func quoteInputDigest(request *api.QuoteRequest, selection *api.WorkspaceApplicationSelection, snapshot []byte) string {
	material, _ := json.Marshal([]any{
		request.GetPurpose().String(), request.GetComputePlanId(), request.GetStoragePlanId(),
		selection.GetKind().String(), selection.GetRuntimeVersionId(), selection.GetCapabilityVersionId(),
		request.GetPeriodMonths(), modelSelections(request.GetModelSelections()),
		json.RawMessage(snapshot),
	})
	return digest(material)
}

func insertQuoteItems(ctx context.Context, tx *sql.Tx, quote *api.Quote) error {
	for index, line := range quote.LineItems {
		calculation, err := json.Marshal(map[string]any{"quantity": line.Quantity})
		if err != nil {
			return status.Error(codes.Internal, "encode a quote line")
		}
		var credit any
		if line.CreditSource != nil {
			raw, err := protojson.Marshal(line.CreditSource)
			if err != nil {
				return status.Error(codes.Internal, "encode a quote credit source")
			}
			credit = raw
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO resource_catalog.quote_items(id,quote_id,kind,description,amount_usd_micros,calculation,sort_order,created_at,quantity,credit_source) VALUES($1,$2,$3,$4,$5,$6,$7,now(),$8,$9)`,
			id("line"), quote.Id, quoteLineKind(line.GetKind()), line.GetDescription(), line.GetAmountUsdMicros(), calculation, index, line.GetQuantity(), credit); err != nil {
			return dbError(err)
		}
	}
	return nil
}

// quoteLineKind is the stored vocabulary, which the contract fixes as the public
// enum text rather than the protobuf name.
func quoteLineKind(kind api.QuoteLineKindEnum) string {
	switch kind {
	case api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_COMPUTE:
		return "compute"
	case api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_STORAGE:
		return "storage"
	case api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_PRODUCT:
		return "product"
	case api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_ADJUSTMENT_CREDIT:
		return "adjustment_credit"
	default:
		return ""
	}
}

// GetQuote reads one offer the caller's own tenant owns. Another tenant's offer is
// simply absent rather than resolved. An offer past its expiry is reported as
// expired; the stored status is not rewritten by a read.
func (s *Service) GetQuote(ctx context.Context, r *api.GetQuoteRpcRequest) (*api.Quote, error) {
	if err := s.auth(ctx, r.GetContext(), "GetQuote", false); err != nil {
		return nil, err
	}
	if r.GetQuoteId() == "" {
		return nil, status.Error(codes.InvalidArgument, "quoteId is required")
	}
	quote, err := s.readQuote(ctx, r.GetQuoteId(), r.GetContext().GetScope().GetTenant().GetTenantId())
	if err != nil {
		return nil, err
	}
	if quote.Status == api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED && !time.Now().UTC().Before(quote.ExpiresAt.AsTime()) {
		quote.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_EXPIRED
	}
	return quote, nil
}

func (s *Service) readQuote(ctx context.Context, quoteID, tenantID string) (*api.Quote, error) {
	var (
		quote                                              api.Quote
		purpose, storedState                               string
		workspaceID, capabilityVersionID, runtimeVersionID sql.NullString
		applicationKind, scheduledChange                   sql.NullString
		models, admission                                  []byte
		periodStart, periodEnd, expiresAt, createdAt       time.Time
		sourceSubscriptionVersion                          sql.NullInt64
		planChange                                         []byte
	)
	err := s.DB.QueryRowContext(ctx, `SELECT id,purpose,workspace_id,capability_version_id,runtime_version_id,application_kind,compute_plan_id,storage_plan_id,model_selections,period_months,period_start,period_end,price_policy_version_id,refund_policy_version_id,retention_policy_version_id,refund_terms,retention_terms,expected_interruption,total_usd_micros,status,admission_snapshot,expires_at,created_at,source_subscription_version,plan_change_calculation,scheduled_plan_change_id FROM resource_catalog.quotes WHERE id=$1 AND tenant_id=$2`, quoteID, tenantID).
		Scan(&quote.Id, &purpose, &workspaceID, &capabilityVersionID, &runtimeVersionID, &applicationKind, &quote.ComputePlanId, &quote.StoragePlanId, &models, &quote.PeriodMonths, &periodStart, &periodEnd, &quote.PricePolicyVersionId, &quote.RefundPolicyVersionId, &quote.RetentionPolicyVersionId, &quote.RefundTerms, &quote.RetentionTerms, &quote.ExpectedInterruption, &quote.TotalUsdMicros, &storedState, &admission, &expiresAt, &createdAt, &sourceSubscriptionVersion, &planChange, &scheduledChange)
	if err != nil {
		return nil, dbError(err)
	}
	quote.Purpose = api.QuotePurposeEnum(api.QuotePurposeEnum_value["QUOTE_PURPOSE_ENUM_"+upper(purpose)])
	quote.Status = api.QuoteStatusEnum(api.QuoteStatusEnum_value["QUOTE_STATUS_ENUM_"+upper(storedState)])
	quote.PeriodStart = timestamppb.New(periodStart.UTC())
	quote.PeriodEnd = timestamppb.New(periodEnd.UTC())
	quote.ExpiresAt = timestamppb.New(expiresAt.UTC())
	quote.CreatedAt = timestamppb.New(createdAt.UTC())
	if workspaceID.Valid {
		quote.WorkspaceId = proto.String(workspaceID.String)
	}
	if capabilityVersionID.Valid {
		quote.CapabilityVersionId = proto.String(capabilityVersionID.String)
	}
	if runtimeVersionID.Valid {
		quote.RuntimeVersionId = proto.String(runtimeVersionID.String)
	}
	if scheduledChange.Valid {
		quote.ScheduledPlanChangeId = proto.String(scheduledChange.String)
	}
	if sourceSubscriptionVersion.Valid {
		value := sourceSubscriptionVersion.Int64
		quote.SourceSubscriptionVersion = &value
	}
	if len(planChange) > 0 {
		quote.PlanChangeCalculation = &api.PlanChangeCalculation{}
		if err := protojson.Unmarshal(planChange, quote.PlanChangeCalculation); err != nil {
			return nil, status.Error(codes.DataLoss, "the stored plan change calculation is not readable")
		}
	}
	var selections []map[string]string
	if err := json.Unmarshal(models, &selections); err != nil {
		return nil, status.Error(codes.DataLoss, "the stored model selections are not readable")
	}
	for _, selection := range selections {
		quote.ModelSelections = append(quote.ModelSelections, &api.ModelSelection{Slot: selection["slot"], ModelId: selection["modelId"]})
	}
	var snapshot quoteSnapshot
	if err := json.Unmarshal(admission, &snapshot); err != nil {
		return nil, status.Error(codes.DataLoss, "the stored quote admission snapshot is not readable")
	}
	quote.RuntimeReadbackRequirement = runtimeReadbackRequirementFor(snapshot, applicationKind.String)
	if quote.LineItems, err = s.readQuoteLines(ctx, quoteID); err != nil {
		return nil, err
	}
	return &quote, nil
}

// runtimeReadbackRequirement is derived from the stored admission basis, not from
// the caller. Both application sources deliver an application and therefore require
// a runtime readback: the default OPL App is an approved Runtime Release with no
// CapabilityVersion, while a built Agent names a CapabilityVersion. Only a
// retained resource-only legacy quote (no application source at all) is
// not_applicable, so an absent CapabilityVersion never implies not_applicable.
func runtimeReadbackRequirementFor(snapshot quoteSnapshot, applicationKind string) api.QuoteRuntimeReadbackRequirementEnum {
	if snapshot.RuntimeReadbackRequired != nil {
		if *snapshot.RuntimeReadbackRequired {
			return api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED
		}
		return api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE
	}
	if applicationKind == "opl_app" || applicationKind == "agent" {
		return api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED
	}
	return api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE
}

func (s *Service) readQuoteLines(ctx context.Context, quoteID string) ([]*api.QuoteLine, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind,description,quantity,amount_usd_micros,credit_source FROM resource_catalog.quote_items WHERE quote_id=$1 ORDER BY sort_order`, quoteID)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	var lines []*api.QuoteLine
	for rows.Next() {
		var (
			line      api.QuoteLine
			kind      string
			creditRaw []byte
		)
		if err := rows.Scan(&kind, &line.Description, &line.Quantity, &line.AmountUsdMicros, &creditRaw); err != nil {
			return nil, dbError(err)
		}
		line.Kind = api.QuoteLineKindEnum(api.QuoteLineKindEnum_value["QUOTE_LINE_KIND_ENUM_"+upper(kind)])
		if len(creditRaw) > 0 {
			credit := &api.CreditSource{}
			if err := protojson.Unmarshal(creditRaw, credit); err != nil {
				return nil, status.Error(codes.DataLoss, "the stored quote credit source is not readable")
			}
			line.CreditSource = credit
		}
		lines = append(lines, &line)
	}
	return lines, dbError(rows.Err())
}
