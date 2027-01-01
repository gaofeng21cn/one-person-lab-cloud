package identity

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func (s *Service) authorizeTransactionRead(
	ctx context.Context,
	call *api.CallContext,
	kind api.AuthorizationResourceKind,
	resourceID string,
	action api.AuthorizationActionEnum,
) (string, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return "", err
	}
	if call == nil || call.GetSessionId() == "" || call.GetAcceptedOperationGrantId() != "" {
		return "", denied()
	}
	session, _, _, err := s.session(ctx, call.GetSessionId())
	if err != nil {
		return "", err
	}
	// Bind the database predicate to the live session's Tenant, never browser input.
	tenantID := session.GetTenantId()
	if tenantID == "" || session.GetActorId() != call.GetActorId() || !scopeMatchesSession(session, call.GetScope()) {
		return "", denied()
	}
	if kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE {
		if strings.TrimSpace(resourceID) == "" || resourceID != strings.TrimSpace(resourceID) {
			return "", status.Error(codes.InvalidArgument, "workspace id required")
		}
	} else {
		resourceID = tenantID
	}
	request := &api.AuthorizationRequest{
		Scope: call.GetScope(), ActorId: call.GetActorId(), SessionId: call.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_GATEWAY,
		Action:        action,
		Resource:      &api.AuthorizationResource{Kind: kind, Id: proto.String(resourceID)},
		RequestId:     call.GetRequestId(),
	}
	if call.GetAuthorizationContextId() != "" {
		request.AuthorizationContextId = proto.String(call.GetAuthorizationContextId())
	}
	if err = s.authorizeInternal(ctx, owneridentity.Gateway.Service(), request); err != nil {
		return "", err
	}
	return tenantID, nil
}

func (s *Service) listTransactionsByScope(
	ctx context.Context,
	tenantID, workspaceID string,
	queryCursor string,
	queryLimit *int32,
) (*api.WalletOperationPage, error) {
	after, afterID, ok := parseCursor(queryCursor)
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "invalid cursor")
	}
	limit := 25
	if queryLimit != nil {
		if *queryLimit < 1 || *queryLimit > 100 {
			return nil, status.Error(codes.InvalidArgument, "limit must be between 1 and 100")
		}
		limit = int(*queryLimit)
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway persistence unavailable")
	}
	var rows *sql.Rows
	var err error
	if workspaceID != "" {
		rows, err = s.GatewayStore.db.QueryContext(ctx, walletSelect+`
			WHERE tenant_id=$1 AND workspace_id=$2
			AND ($3::timestamptz IS NULL OR (created_at,id)<($3,$4))
			ORDER BY created_at DESC,id DESC LIMIT $5`,
			tenantID, workspaceID, sql.NullTime{Time: after, Valid: afterID != ""}, afterID, limit+1)
	} else {
		rows, err = s.GatewayStore.db.QueryContext(ctx, walletSelect+`
			WHERE tenant_id=$1
			AND ($2::timestamptz IS NULL OR (created_at,id)<($2,$3))
			ORDER BY created_at DESC,id DESC LIMIT $4`,
			tenantID, sql.NullTime{Time: after, Valid: afterID != ""}, afterID, limit+1)
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway persistence unavailable")
	}
	defer rows.Close()
	page := &api.WalletOperationPage{}
	for rows.Next() {
		record, err := s.GatewayStore.scanWallet(ctx, rows)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "Gateway persistence unavailable")
		}
		page.Items = append(page.Items, WalletOperationMessage(record))
	}
	if err = rows.Err(); err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway persistence unavailable")
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = proto.String(cursorOf(last.CreatedAt.AsTime(), last.GetId()))
	}
	return page, nil
}

type aggregatedTransactionTrend struct {
	periodStart              time.Time
	periodEnd                time.Time
	days                     []*api.WorkspaceTransactionTrendDay
	unknownChargeUSDMicros   int64
	unknownRefundUSDMicros   int64
	requestedChargeUSDMicros int64
	requestedRefundUSDMicros int64
}

func (s *Service) computeTransactionTrend(ctx context.Context, tenantID, workspaceID string) (*aggregatedTransactionTrend, error) {
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway persistence unavailable")
	}
	end := time.Now().UTC()
	start := end.Truncate(24*time.Hour).AddDate(0, 0, -13)
	out := &aggregatedTransactionTrend{
		periodStart: start,
		periodEnd:   end,
		days:        make([]*api.WorkspaceTransactionTrendDay, 0, 14),
	}
	days := make(map[string]*api.WorkspaceTransactionTrendDay, 14)
	for i := 0; i < 14; i++ {
		day := &api.WorkspaceTransactionTrendDay{Date: start.AddDate(0, 0, i).Format("2006-01-02")}
		days[day.Date] = day
		out.days = append(out.days, day)
	}
	refundWorkspacePredicate := ""
	originalWorkspacePredicate := ""
	mainWorkspacePredicate := ""
	mainKinds := "('charge','refund','stop_refund','business_refund')"
	args := []any{tenantID, start, end}
	if workspaceID != "" {
		refundWorkspacePredicate = " AND original.workspace_id=$4 AND (r.kind='business_refund' OR r.workspace_id=original.workspace_id)"
		originalWorkspacePredicate = " AND original.workspace_id=w.workspace_id"
		mainWorkspacePredicate = " AND w.workspace_id=$4"
		mainKinds = "('charge','refund','stop_refund')"
		args = append(args, workspaceID)
	}
	query := `
		WITH refund_totals AS (
			SELECT r.original_wallet_operation_id, sum(r.amount_usd_micros)::bigint AS total_refund_usd_micros
			FROM gateway.wallet_operations r
			JOIN gateway.wallet_operations original ON original.id=r.original_wallet_operation_id
			WHERE r.tenant_id=$1` + refundWorkspacePredicate + ` AND r.kind IN ('refund','business_refund','stop_refund') AND r.status IN ('requested','unknown','confirmed')
				AND r.tenant_id=original.tenant_id
			GROUP BY r.original_wallet_operation_id
		), normalized AS (
			SELECT w.*,
				CASE
					WHEN w.status='confirmed' AND w.kind IN ('refund','business_refund','stop_refund')
						AND original.kind='charge' AND original.status='confirmed'
						AND original.tenant_id=w.tenant_id` + originalWorkspacePredicate + `
						AND COALESCE(refund_totals.total_refund_usd_micros, 0) <= original.amount_usd_micros
					THEN 'confirmed'
					WHEN w.status='confirmed' AND w.kind IN ('refund','business_refund','stop_refund') THEN 'unknown'
					ELSE w.status
				END AS effective_status,
				CASE
					WHEN w.status='confirmed' AND w.kind='charge' THEN w.confirmed_at
					WHEN w.status='confirmed' AND w.kind IN ('refund','business_refund','stop_refund')
						AND original.kind='charge' AND original.status='confirmed'
						AND original.tenant_id=w.tenant_id` + originalWorkspacePredicate + `
						AND COALESCE(refund_totals.total_refund_usd_micros, 0) <= original.amount_usd_micros
					THEN w.confirmed_at
					ELSE w.created_at
				END AS effective_at
			FROM gateway.wallet_operations w
			LEFT JOIN gateway.wallet_operations original ON original.id=w.original_wallet_operation_id
			LEFT JOIN refund_totals ON refund_totals.original_wallet_operation_id=w.original_wallet_operation_id
			WHERE w.tenant_id=$1` + mainWorkspacePredicate + ` AND w.kind IN ` + mainKinds + `
			AND w.status IN ('confirmed','unknown','requested')
		)
		SELECT (effective_at AT TIME ZONE 'UTC')::date::text, effective_status, kind, sum(amount_usd_micros)::bigint
		FROM normalized
		WHERE effective_at>=$2 AND effective_at<$3
		GROUP BY 1,2,3`

	rows, err := s.GatewayStore.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, transactionTrendError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var date, state, kind string
		var amount int64
		if err := rows.Scan(&date, &state, &kind, &amount); err != nil {
			return nil, transactionTrendError(err)
		}
		day := days[date]
		if day == nil || amount < 0 {
			return nil, status.Error(codes.Unavailable, "invalid Gateway transaction aggregate")
		}
		isRefund := kind == "refund" || kind == "stop_refund" || kind == "business_refund"
		var total *int64
		switch {
		case state == "confirmed" && kind == "charge":
			total = &day.ConfirmedChargeUsdMicros
		case state == "confirmed" && isRefund:
			total = &day.ConfirmedRefundUsdMicros
		case state == "unknown" && kind == "charge":
			total = &out.unknownChargeUSDMicros
		case state == "unknown" && isRefund:
			total = &out.unknownRefundUSDMicros
		case state == "requested" && kind == "charge":
			total = &out.requestedChargeUSDMicros
		case state == "requested" && isRefund:
			total = &out.requestedRefundUSDMicros
		default:
			return nil, status.Error(codes.Unavailable, "invalid Gateway transaction aggregate")
		}
		if amount > math.MaxInt64-*total {
			return nil, status.Error(codes.FailedPrecondition, "transaction aggregate exceeds int64 range")
		}
		*total += amount
	}
	if err := rows.Err(); err != nil {
		return nil, transactionTrendError(err)
	}
	return out, nil
}

// ListWorkspaceTransactions reads the Gateway's recorded operations. It never
// reconciles unknown outcomes or requires an active Workspace/wallet binding:
// retiring either must not hide the Workspace's historical charges and refunds.
func (s *Service) ListWorkspaceTransactions(ctx context.Context, r *api.ListWorkspaceTransactionsRpcRequest) (*api.WalletOperationPage, error) {
	workspaceID := r.GetWorkspaceId()
	tenantID, err := s.authorizeTransactionRead(
		ctx,
		r.GetContext(),
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE,
		workspaceID,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWORKSPACETRANSACTIONS,
	)
	if err != nil {
		return nil, err
	}
	return s.listTransactionsByScope(ctx, tenantID, workspaceID, r.GetQueryCursor(), r.QueryLimit)
}

// ListTenantTransactions reads all recorded Gateway wallet operations for the
// caller's Tenant (including deleted Workspaces and tenant-level adjustments).
func (s *Service) ListTenantTransactions(ctx context.Context, r *api.ListTenantTransactionsRpcRequest) (*api.WalletOperationPage, error) {
	tenantID, err := s.authorizeTransactionRead(
		ctx,
		r.GetContext(),
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT,
		"",
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTTRANSACTIONS,
	)
	if err != nil {
		return nil, err
	}
	return s.listTransactionsByScope(ctx, tenantID, "", r.GetQueryCursor(), r.QueryLimit)
}

// GetWorkspaceTransactionTrend aggregates the owner's original financial facts,
// independently of list pagination. Confirmation time determines settled days;
// requested/unknown records are separately reported by their creation window.
func (s *Service) GetWorkspaceTransactionTrend(ctx context.Context, r *api.GetWorkspaceTransactionTrendRpcRequest) (*api.WorkspaceTransactionTrend, error) {
	tenantID, err := s.authorizeTransactionRead(
		ctx,
		r.GetContext(),
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE,
		r.GetWorkspaceId(),
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACETRANSACTIONTREND,
	)
	if err != nil {
		return nil, err
	}
	trend, err := s.computeTransactionTrend(ctx, tenantID, r.GetWorkspaceId())
	if err != nil {
		return nil, err
	}
	return &api.WorkspaceTransactionTrend{
		WorkspaceId:              r.GetWorkspaceId(),
		PeriodStart:              timestamppb.New(trend.periodStart),
		PeriodEnd:                timestamppb.New(trend.periodEnd),
		Days:                     trend.days,
		UnknownChargeUsdMicros:   trend.unknownChargeUSDMicros,
		UnknownRefundUsdMicros:   trend.unknownRefundUSDMicros,
		RequestedChargeUsdMicros: trend.requestedChargeUSDMicros,
		RequestedRefundUsdMicros: trend.requestedRefundUSDMicros,
	}, nil
}

// GetTenantTransactionTrend aggregates the 14-day UTC transaction trend across
// all Workspaces (including deleted ones) belonging to the caller's Tenant.
func (s *Service) GetTenantTransactionTrend(ctx context.Context, r *api.GetTenantTransactionTrendRpcRequest) (*api.TenantTransactionTrend, error) {
	tenantID, err := s.authorizeTransactionRead(
		ctx,
		r.GetContext(),
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT,
		"",
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTTRANSACTIONTREND,
	)
	if err != nil {
		return nil, err
	}
	trend, err := s.computeTransactionTrend(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	return &api.TenantTransactionTrend{
		TenantId:                 tenantID,
		PeriodStart:              timestamppb.New(trend.periodStart),
		PeriodEnd:                timestamppb.New(trend.periodEnd),
		Days:                     trend.days,
		UnknownChargeUsdMicros:   trend.unknownChargeUSDMicros,
		UnknownRefundUsdMicros:   trend.unknownRefundUSDMicros,
		RequestedChargeUsdMicros: trend.requestedChargeUSDMicros,
		RequestedRefundUsdMicros: trend.requestedRefundUSDMicros,
	}, nil
}

func transactionTrendError(err error) error {
	var databaseError *pgconn.PgError
	if errors.As(err, &databaseError) && databaseError.Code == "22003" {
		return status.Error(codes.FailedPrecondition, "transaction aggregate exceeds int64 range")
	}
	return status.Error(codes.Unavailable, "Gateway transaction aggregate unavailable")
}
