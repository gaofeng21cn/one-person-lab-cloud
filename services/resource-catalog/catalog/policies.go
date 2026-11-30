package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	contracts "opl-cloud/packages/contracts/go"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/publicjson"
)

// Price policy versions bind exact compute/storage plan pairs to approved
// one-month amounts. A combination exists only once an administrator publishes
// it: there is no fallback rate and no default.
const pricePolicyCols = `id,version_label,compute_plan_id,storage_plan_id,compute_monthly_usd_micros,storage_monthly_usd_micros,product_monthly_usd_micros,currency,renewal_rules,valid_from,valid_until,created_at,period_months,plan_change_policy_version,daily_usd_micros,to_json(allowed_period_days)`

func (s *Service) ListPricePolicyVersions(ctx context.Context, r *api.ListPricePolicyVersionsRpcRequest) (*api.PricePolicyVersionPage, error) {
	if err := s.auth(ctx, r.GetContext(), "ListPricePolicyVersions", true); err != nil {
		return nil, err
	}
	n := limit(r.GetQueryLimit())
	rows, err := s.DB.QueryContext(ctx, `SELECT `+pricePolicyCols+` FROM resource_catalog.price_policy_versions WHERE id>$1 ORDER BY id LIMIT $2`, r.GetQueryCursor(), n+1)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	out := &api.PricePolicyVersionPage{}
	for rows.Next() {
		v, err := s.scanPricePolicy(rows)
		if err != nil {
			return nil, dbError(err)
		}
		out.Items = append(out.Items, v)
	}
	if len(out.Items) > n {
		out.Items = out.Items[:n]
		out.NextCursor = proto.String(out.Items[n-1].Id)
	}
	return out, dbError(rows.Err())
}

func (s *Service) scanPricePolicy(row rowScanner) (*api.PricePolicyVersion, error) {
	var (
		v                    api.PricePolicyVersion
		currency, policyName string
		rules, allowedDays   []byte
		validFrom, createdAt time.Time
		validUntil           sql.NullTime
	)
	if err := row.Scan(&v.Id, &v.VersionLabel, &v.ComputePlanId, &v.StoragePlanId, &v.ComputeMonthlyUsdMicros, &v.StorageMonthlyUsdMicros, &v.ProductMonthlyUsdMicros, &currency, &rules, &validFrom, &validUntil, &createdAt, &v.PeriodMonths, &policyName, &v.DailyUsdMicros, &allowedDays); err != nil {
		return nil, err
	}
	if len(allowedDays) != 0 && json.Unmarshal(allowedDays, &v.AllowedPeriodDays) != nil {
		return nil, status.Error(codes.DataLoss, "stored allowed period days are not readable")
	}
	v.Currency = api.PricePolicyVersionCurrencyEnum(api.PricePolicyVersionCurrencyEnum_value["PRICE_POLICY_VERSION_CURRENCY_ENUM_"+upper(currency)])
	v.RenewalPolicy = &api.RenewalPolicy{}
	if err := publicjson.Unmarshal(rules, v.RenewalPolicy); err != nil {
		return nil, status.Error(codes.DataLoss, "stored renewal policy is not readable")
	}
	v.PlanChangePolicyVersion = planChangePolicyVersionEnum(policyName)
	// The typed D17 policy is fixed by version, not stored per row: the frozen
	// policy travels with the version so a reader never re-derives rules.
	v.PlanChangePolicy = s.Policy.proto()
	v.ValidFrom = timestamppb.New(validFrom.UTC())
	if validUntil.Valid {
		v.ValidUntil = timestamppb.New(validUntil.Time.UTC())
	}
	v.CreatedAt = timestamppb.New(createdAt.UTC())
	return &v, nil
}

func (s *Service) CreatePricePolicyVersion(ctx context.Context, r *api.CreatePricePolicyVersionRpcRequest) (*api.PricePolicyVersion, error) {
	if err := s.auth(ctx, r.GetContext(), "CreatePricePolicyVersion", true); err != nil {
		return nil, err
	}
	b := r.GetBody()
	if !nameRE.MatchString(b.GetVersionLabel()) || b.GetComputePlanId() == "" || b.GetStoragePlanId() == "" ||
		b.GetComputeMonthlyUsdMicros() < 0 || b.GetStorageMonthlyUsdMicros() < 0 || b.GetProductMonthlyUsdMicros() < 0 || !tsValid(b.GetValidFrom()) {
		return nil, status.Error(codes.InvalidArgument, "price policy requires a label, a compute/storage plan pair, nonnegative amounts and validFrom")
	}
	if b.GetValidUntil() != nil && (b.GetValidUntil().CheckValid() != nil || !b.GetValidUntil().AsTime().After(b.GetValidFrom().AsTime())) {
		return nil, status.Error(codes.InvalidArgument, "validUntil must be after validFrom")
	}
	if b.GetPlanChangePolicyVersion() != api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1 {
		return nil, status.Error(codes.InvalidArgument, "the only approved plan-change policy is workspace-plan-change-v1")
	}
	out := &api.PricePolicyVersion{}
	err := s.command(ctx, r.GetContext(), "CreatePricePolicyVersion", b, out, func(tx *sql.Tx) error {
		// Only an approved, compatible compute/storage pair can be priced.
		billingMode, err := approvedPlanPairBilling(ctx, tx, b.ComputePlanId, b.StoragePlanId)
		if err != nil {
			return err
		}
		if err := validatePricePolicy(b, billingMode); err != nil {
			return err
		}
		out.Id = id("price")
		out.VersionLabel = b.VersionLabel
		out.ComputePlanId = b.ComputePlanId
		out.StoragePlanId = b.StoragePlanId
		out.ComputeMonthlyUsdMicros = b.ComputeMonthlyUsdMicros
		out.StorageMonthlyUsdMicros = b.StorageMonthlyUsdMicros
		out.ProductMonthlyUsdMicros = b.ProductMonthlyUsdMicros
		out.Currency = api.PricePolicyVersionCurrencyEnum_PRICE_POLICY_VERSION_CURRENCY_ENUM_USD
		out.PeriodMonths = b.PeriodMonths
		// Keep the accepted-snapshot renewal rules in the DDL's public vocabulary.
		out.RenewalPolicy = renewalPolicy()
		out.RenewalPolicy.Version = b.GetRenewalPolicy().GetVersion()
		out.RenewalPolicy.Months = b.GetPeriodMonths()
		out.DailyUsdMicros = b.DailyUsdMicros
		out.AllowedPeriodDays = slices.Clone(b.AllowedPeriodDays)
		renewalRulesJSON, err := publicjson.Marshal(out.RenewalPolicy)
		if err != nil {
			return status.Error(codes.Internal, "encode renewal policy")
		}
		out.PlanChangePolicyVersion = api.PricePolicyVersionPlanChangePolicyVersionEnum_PRICE_POLICY_VERSION_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1
		out.PlanChangePolicy = s.Policy.proto()
		out.ValidFrom = timestamppb.New(b.ValidFrom.AsTime().UTC())
		if b.ValidUntil != nil {
			out.ValidUntil = timestamppb.New(b.ValidUntil.AsTime().UTC())
		}
		out.CreatedAt = timestamppb.Now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO resource_catalog.price_policy_versions(id,version_label,compute_plan_id,storage_plan_id,compute_monthly_usd_micros,storage_monthly_usd_micros,product_monthly_usd_micros,currency,renewal_rules,valid_from,valid_until,published_by,created_at,period_months,plan_change_policy_version,daily_usd_micros,allowed_period_days) VALUES($1,$2,$3,$4,$5,$6,$7,'USD',$8,$9,$10,$11,now(),$12,$13,$14,$15)`,
			out.Id, out.VersionLabel, out.ComputePlanId, out.StoragePlanId, out.ComputeMonthlyUsdMicros, out.StorageMonthlyUsdMicros, out.ProductMonthlyUsdMicros, renewalRulesJSON, b.ValidFrom.AsTime().UTC(), tsOrNil(b.ValidUntil), r.GetContext().GetActorId(), out.PeriodMonths, "workspace-plan-change-v1", out.DailyUsdMicros, out.AllowedPeriodDays); err != nil {
			return dbError(err)
		}
		// A new price version is a catalog policy change the contract publishes to
		// Workspace and Ledger; the event is written in the same transaction.
		return s.emitPolicyChanged(ctx, tx, r.GetContext(), out)
	})
	return out, err
}

func validRenewalPolicy(p *api.RenewalPolicy, months int32) bool {
	return p != nil &&
		p.GetVersion() == api.RenewalPolicyVersionEnum_RENEWAL_POLICY_VERSION_ENUM_RENEWAL_POLICY_V1 &&
		p.GetTrigger() == api.RenewalPolicyTriggerEnum_RENEWAL_POLICY_TRIGGER_ENUM_MANUAL_OR_EXPLICITLY_CONSENTED_AUTOMATIC &&
		p.GetEffectiveStart() == api.RenewalPolicyEffectiveStartEnum_RENEWAL_POLICY_EFFECTIVE_START_ENUM_PREVIOUS_PAID_THROUGH &&
		p.GetMonths() == months &&
		p.GetUsesAcceptedPriceSnapshot()
}

func validatePricePolicy(b *api.CreatePricePolicyRequest, billingMode string) error {
	if billingMode != "SERVERLESS_CEILING" {
		if b.DailyUsdMicros != nil || len(b.AllowedPeriodDays) != 0 || b.GetPeriodMonths() != 1 || !validRenewalPolicy(b.GetRenewalPolicy(), 1) {
			return status.Error(codes.InvalidArgument, "monthly pricing requires the one-month accepted-snapshot policy")
		}
		return nil
	}
	if b.GetRenewalPolicy().GetVersion() != api.RenewalPolicyVersionEnum_RENEWAL_POLICY_VERSION_ENUM_SERVERLESS_CEILING_POLICY_V1 ||
		b.GetPeriodMonths() < 0 || b.GetDailyUsdMicros() <= 0 || len(b.AllowedPeriodDays) == 0 {
		return status.Error(codes.InvalidArgument, "serverless pricing requires a ceiling policy, positive daily price and allowed periods")
	}
	var previous int32
	for _, days := range b.AllowedPeriodDays {
		if days <= previous || days > 31 {
			return status.Error(codes.InvalidArgument, "allowedPeriodDays must be strictly increasing within [1,31]")
		}
		previous = days
	}
	total, err := contracts.ServerlessCeilingTotalMicros(b.GetDailyUsdMicros(), 30)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	if _, err := contracts.ServerlessCeilingTotalMicros(b.GetDailyUsdMicros(), previous); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	parts := []int64{b.GetComputeMonthlyUsdMicros(), b.GetStorageMonthlyUsdMicros(), b.GetProductMonthlyUsdMicros()}
	for _, part := range parts {
		if part < 0 || part > total {
			return status.Error(codes.InvalidArgument, "price components must sum to the 30-day ceiling")
		}
		total -= part
	}
	if total != 0 {
		return status.Error(codes.InvalidArgument, "price components must sum to the 30-day ceiling")
	}
	return nil
}

func approvedPlanPairBilling(ctx context.Context, tx *sql.Tx, computePlanID, storagePlanID string) (string, error) {
	var computeStatus, storageStatus, billing string
	var compatible bool
	if err := tx.QueryRowContext(ctx, `SELECT p.status,s.status,p.billing_mode,(`+compatiblePlanPairSQL+`) FROM resource_catalog.compute_plans p JOIN resource_catalog.storage_plans s ON s.id=$2 WHERE p.id=$1 FOR SHARE OF p,s`, computePlanID, storagePlanID).Scan(&computeStatus, &storageStatus, &billing, &compatible); err != nil {
		return "", dbError(err)
	}
	if computeStatus != "approved" || storageStatus != "approved" {
		return "", status.Error(codes.FailedPrecondition, "both plans in a price pair must be approved")
	}
	if !compatible {
		return "", status.Error(codes.FailedPrecondition, "compute and storage must share the approved provider profile")
	}
	return billing, nil
}

func (s *Service) ListRefundPolicyVersions(ctx context.Context, r *api.ListRefundPolicyVersionsRpcRequest) (*api.RefundPolicyVersionPage, error) {
	if err := s.auth(ctx, r.GetContext(), "ListRefundPolicyVersions", true); err != nil {
		return nil, err
	}
	n := limit(r.GetQueryLimit())
	rows, err := s.DB.QueryContext(ctx, `SELECT id,version_label,algorithm,retention_policy_version_id,customer_terms,valid_from,valid_until,created_at FROM resource_catalog.refund_policy_versions WHERE id>$1 ORDER BY id LIMIT $2`, r.GetQueryCursor(), n+1)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	out := &api.RefundPolicyVersionPage{}
	for rows.Next() {
		v, err := scanRefundPolicy(rows)
		if err != nil {
			return nil, dbError(err)
		}
		out.Items = append(out.Items, v)
	}
	if len(out.Items) > n {
		out.Items = out.Items[:n]
		out.NextCursor = proto.String(out.Items[n-1].Id)
	}
	return out, dbError(rows.Err())
}

func (s *Service) CreateRefundPolicyVersion(ctx context.Context, r *api.CreateRefundPolicyVersionRpcRequest) (*api.RefundPolicyVersion, error) {
	if err := s.auth(ctx, r.GetContext(), "CreateRefundPolicyVersion", true); err != nil {
		return nil, err
	}
	b := r.GetBody()
	if !nameRE.MatchString(b.GetVersionLabel()) || b.GetRetentionPolicyVersionId() == "" || b.GetCustomerTerms() == "" || !tsValid(b.GetValidFrom()) {
		return nil, status.Error(codes.InvalidArgument, "refund policy requires a label, retention policy, customer terms and validFrom")
	}
	if b.GetValidUntil() != nil && (b.GetValidUntil().CheckValid() != nil || !b.GetValidUntil().AsTime().After(b.GetValidFrom().AsTime())) {
		return nil, status.Error(codes.InvalidArgument, "validUntil must be after validFrom")
	}
	algorithm := deleteRefundAlgorithm
	rules := deleteRefundRules()
	switch b.GetAlgorithm() {
	case api.CreateRefundPolicyRequestAlgorithmEnum_CREATE_REFUND_POLICY_REQUEST_ALGORITHM_ENUM_WORKSPACE_DELETE_REFUND_V1:
	case api.CreateRefundPolicyRequestAlgorithmEnum_CREATE_REFUND_POLICY_REQUEST_ALGORITHM_ENUM_WORKSPACE_SERVERLESS_STOP_REFUND_V1:
		algorithm = stopRefundAlgorithm
		rules = map[string]any{"version": algorithm, "usedDaysRounding": "ceil", "minUsedDays": 1, "refundRounding": "floor", "unit": "usd_micros"}
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported refund algorithm")
	}
	out := &api.RefundPolicyVersion{}
	err := s.command(ctx, r.GetContext(), "CreateRefundPolicyVersion", b, out, func(tx *sql.Tx) error {
		if err := assertRetentionVersion(ctx, tx, b.RetentionPolicyVersionId); err != nil {
			return err
		}
		out.Id = id("refund")
		out.VersionLabel = b.VersionLabel
		out.Algorithm = refundAlgorithmEnum(algorithm)
		out.RetentionPolicyVersionId = b.RetentionPolicyVersionId
		out.CustomerTerms = b.CustomerTerms
		out.ValidFrom = timestamppb.New(b.ValidFrom.AsTime().UTC())
		if b.ValidUntil != nil {
			out.ValidUntil = timestamppb.New(b.ValidUntil.AsTime().UTC())
		}
		out.CreatedAt = timestamppb.Now()
		// The refund rules are the frozen workspace-delete-refund-v1 algorithm,
		// recorded as a typed document so a reader never reinvents a ratio.
		rulesJSON, err := json.Marshal(rules)
		if err != nil {
			return status.Error(codes.Internal, "encode refund rules")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO resource_catalog.refund_policy_versions(id,version_label,rules,customer_terms,valid_from,valid_until,published_by,created_at,algorithm,retention_policy_version_id) VALUES($1,$2,$3,$4,$5,$6,$7,now(),$8,$9)`,
			out.Id, out.VersionLabel, rulesJSON, out.CustomerTerms, b.ValidFrom.AsTime().UTC(), tsOrNil(b.ValidUntil), r.GetContext().GetActorId(), algorithm, out.RetentionPolicyVersionId)
		return dbError(err)
	})
	return out, err
}

const (
	deleteRefundAlgorithm = "workspace-delete-refund-v1"
	stopRefundAlgorithm   = "workspace-serverless-stop-refund-v1"
)

// deleteRefundRules documents the fixed workspace-delete-refund-v1 algorithm:
// usedHours=ceil((deletedAt-resourceFulfilledAt)/1h) and
// refund=floor(originalPlatformChargeUSDMicros*max(720-usedHours,0)/720), using
// integer/rational arithmetic only. It is recorded, not re-derived per quote.
func deleteRefundRules() map[string]any {
	return map[string]any{
		"version":           deleteRefundAlgorithm,
		"unit":              "usd_micros",
		"usedHoursRounding": "ceil",
		"refundRounding":    "floor",
		"freeHours":         720,
	}
}

func assertRetentionVersion(ctx context.Context, tx *sql.Tx, retentionPolicyVersionID string) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT true FROM resource_catalog.retention_policy_versions WHERE id=$1`, retentionPolicyVersionID).Scan(&exists); err != nil {
		return dbError(err)
	}
	return nil
}

func (s *Service) ListRetentionPolicyVersions(ctx context.Context, r *api.ListRetentionPolicyVersionsRpcRequest) (*api.RetentionPolicyVersionPage, error) {
	if err := s.auth(ctx, r.GetContext(), "ListRetentionPolicyVersions", true); err != nil {
		return nil, err
	}
	n := limit(r.GetQueryLimit())
	rows, err := s.DB.QueryContext(ctx, `SELECT id,version_label,workspace_data_disposition,package_history_disposition,build_history_disposition,tenant_restore_days,customer_terms,created_at,hot_retention_hours,cold_retention_days FROM resource_catalog.retention_policy_versions WHERE id>$1 ORDER BY id LIMIT $2`, r.GetQueryCursor(), n+1)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	out := &api.RetentionPolicyVersionPage{}
	for rows.Next() {
		v, err := scanRetentionPolicy(rows)
		if err != nil {
			return nil, dbError(err)
		}
		out.Items = append(out.Items, v)
	}
	if len(out.Items) > n {
		out.Items = out.Items[:n]
		out.NextCursor = proto.String(out.Items[n-1].Id)
	}
	return out, dbError(rows.Err())
}

func (s *Service) CreateRetentionPolicyVersion(ctx context.Context, r *api.CreateRetentionPolicyVersionRpcRequest) (*api.RetentionPolicyVersion, error) {
	if err := s.auth(ctx, r.GetContext(), "CreateRetentionPolicyVersion", true); err != nil {
		return nil, err
	}
	b := r.GetBody()
	if !nameRE.MatchString(b.GetVersionLabel()) || b.GetCustomerTerms() == "" {
		return nil, status.Error(codes.InvalidArgument, "retention policy requires a label and customer terms")
	}
	hotHours, coldDays := int32(24), int32(90)
	if b.HotRetentionHours != nil {
		hotHours = b.GetHotRetentionHours()
	}
	if b.ColdRetentionDays != nil {
		coldDays = b.GetColdRetentionDays()
	}
	if hotHours <= 0 || coldDays <= 0 {
		return nil, status.Error(codes.InvalidArgument, "retention durations must be positive")
	}
	out := &api.RetentionPolicyVersion{}
	err := s.command(ctx, r.GetContext(), "CreateRetentionPolicyVersion", b, out, func(tx *sql.Tx) error {
		out.Id = id("retention")
		out.VersionLabel = b.VersionLabel
		out.WorkspaceDataDisposition = api.RetentionPolicyVersionWorkspaceDataDispositionEnum_RETENTION_POLICY_VERSION_WORKSPACE_DATA_DISPOSITION_ENUM_DESTROY_AFTER_CONFIRMED_DELETION
		out.PackageHistoryDisposition = api.RetentionPolicyVersionPackageHistoryDispositionEnum_RETENTION_POLICY_VERSION_PACKAGE_HISTORY_DISPOSITION_ENUM_RETAIN
		out.BuildHistoryDisposition = api.RetentionPolicyVersionBuildHistoryDispositionEnum_RETENTION_POLICY_VERSION_BUILD_HISTORY_DISPOSITION_ENUM_RETAIN
		out.TenantRestoreDays = 15
		out.HotRetentionHours, out.ColdRetentionDays = proto.Int32(hotHours), proto.Int32(coldDays)
		out.CustomerTerms = b.CustomerTerms
		out.CreatedAt = timestamppb.Now()
		// Retention has no per-row valid_from in the request; the contract fixes a
		// single effective version created now, recorded with an effective timestamp.
		rules, err := json.Marshal(map[string]any{
			"version":                   "retention-policy/v1",
			"workspaceDataDisposition":  "destroy_after_confirmed_deletion",
			"packageHistoryDisposition": "retain",
			"buildHistoryDisposition":   "retain",
			"tenantRestoreDays":         15,
		})
		if err != nil {
			return status.Error(codes.Internal, "encode retention rules")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO resource_catalog.retention_policy_versions(id,version_label,rules,customer_terms,valid_from,valid_until,published_by,created_at,workspace_data_disposition,package_history_disposition,build_history_disposition,tenant_restore_days,hot_retention_hours,cold_retention_days) VALUES($1,$2,$3,$4,now(),NULL,$5,now(),'destroy_after_confirmed_deletion','retain','retain',15,$6,$7)`,
			out.Id, out.VersionLabel, rules, out.CustomerTerms, r.GetContext().GetActorId(), hotHours, coldDays)
		return dbError(err)
	})
	return out, err
}

// scanRefundPolicy reads one refund policy version row in the shape both the list
// and the quote resolution need.
func scanRefundPolicy(row rowScanner) (*api.RefundPolicyVersion, error) {
	var (
		v                    api.RefundPolicyVersion
		algorithm            string
		validFrom, createdAt time.Time
		validUntil           sql.NullTime
	)
	if err := row.Scan(&v.Id, &v.VersionLabel, &algorithm, &v.RetentionPolicyVersionId, &v.CustomerTerms, &validFrom, &validUntil, &createdAt); err != nil {
		return nil, err
	}
	v.Algorithm = refundAlgorithmEnum(algorithm)
	v.ValidFrom = timestamppb.New(validFrom.UTC())
	if validUntil.Valid {
		v.ValidUntil = timestamppb.New(validUntil.Time.UTC())
	}
	v.CreatedAt = timestamppb.New(createdAt.UTC())
	return &v, nil
}

func refundAlgorithmEnum(algorithm string) api.RefundPolicyVersionAlgorithmEnum {
	name := "REFUND_POLICY_VERSION_ALGORITHM_ENUM_" + strings.ToUpper(strings.ReplaceAll(algorithm, "-", "_"))
	return api.RefundPolicyVersionAlgorithmEnum(api.RefundPolicyVersionAlgorithmEnum_value[name])
}

// scanRetentionPolicy reads one retention policy version row.
func scanRetentionPolicy(row rowScanner) (*api.RetentionPolicyVersion, error) {
	var (
		v              api.RetentionPolicyVersion
		ws, pkg, build string
		createdAt      time.Time
	)
	if err := row.Scan(&v.Id, &v.VersionLabel, &ws, &pkg, &build, &v.TenantRestoreDays, &v.CustomerTerms, &createdAt, &v.HotRetentionHours, &v.ColdRetentionDays); err != nil {
		return nil, err
	}
	v.WorkspaceDataDisposition = api.RetentionPolicyVersionWorkspaceDataDispositionEnum(api.RetentionPolicyVersionWorkspaceDataDispositionEnum_value["RETENTION_POLICY_VERSION_WORKSPACE_DATA_DISPOSITION_ENUM_"+upper(ws)])
	v.PackageHistoryDisposition = api.RetentionPolicyVersionPackageHistoryDispositionEnum(api.RetentionPolicyVersionPackageHistoryDispositionEnum_value["RETENTION_POLICY_VERSION_PACKAGE_HISTORY_DISPOSITION_ENUM_"+upper(pkg)])
	v.BuildHistoryDisposition = api.RetentionPolicyVersionBuildHistoryDispositionEnum(api.RetentionPolicyVersionBuildHistoryDispositionEnum_value["RETENTION_POLICY_VERSION_BUILD_HISTORY_DISPOSITION_ENUM_"+upper(build)])
	v.CreatedAt = timestamppb.New(createdAt.UTC())
	return &v, nil
}

// planChangePolicyVersionEnum maps the stored policy version, which the contract
// spells with hyphens, onto the wire enum, whose members are spelled with
// underscores. Reading the stored value with the wrong separator would silently
// yield the unspecified member and make every price version unpublishable.
func planChangePolicyVersionEnum(stored string) api.PricePolicyVersionPlanChangePolicyVersionEnum {
	name := "PRICE_POLICY_VERSION_PLAN_CHANGE_POLICY_VERSION_ENUM_" + strings.ToUpper(strings.ReplaceAll(stored, "-", "_"))
	value, ok := api.PricePolicyVersionPlanChangePolicyVersionEnum_value[name]
	if !ok {
		return api.PricePolicyVersionPlanChangePolicyVersionEnum_PRICE_POLICY_VERSION_PLAN_CHANGE_POLICY_VERSION_ENUM_UNSPECIFIED
	}
	return api.PricePolicyVersionPlanChangePolicyVersionEnum(value)
}
