package identity

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

const (
	operatorAccountsMaxPageSize       = 50
	operatorAccountsMaxSearchRunes    = 100
	operatorAccountsEnrichConcurrency = 10
	operatorAccountsUsageReadTimeout  = 9 * time.Second
	operatorAccountsEnrichReadTimeout = 9500 * time.Millisecond
)

// ListOperatorAccounts reads all OPL Gateway users directly from the Sub2API
// administrative directory and overlays authoritative CloudIdentity account facts.
func (s *Service) ListOperatorAccounts(ctx context.Context, r *api.ListOperatorAccountsRpcRequest) (*api.OperatorGatewayAccountPage, error) {
	if err := s.requirePlatformAdminCall(
		ctx,
		r.GetContext(),
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		"",
	); err != nil {
		return nil, err
	}
	page := int(r.GetPage())
	pageSize := int(r.GetPageSize())
	search := strings.TrimSpace(r.GetSearch())
	if page < 1 || pageSize < 1 || pageSize > operatorAccountsMaxPageSize || utf8.RuneCountInString(search) > operatorAccountsMaxSearchRunes {
		return nil, status.Error(codes.InvalidArgument, "valid pagination and search bounds are required")
	}
	segment := strings.TrimSpace(r.GetSegment())
	switch segment {
	case "", "all", "internal_and_test", segmentExternalCommercial, segmentInternalStaff, segmentOther, segmentSandboxTest, segmentUnclassified:
	default:
		return nil, status.Error(codes.InvalidArgument, "invalid segment filter")
	}
	offset := int64(page-1) * int64(pageSize)
	directorySegment := segment
	directorySize := pageSize
	if search != "" {
		directorySegment = ""
		directorySize = 0 // Only the unfiltered summary is needed for a search.
	}
	summary, users, total, err := s.scanOperatorDirectory(ctx, "", directorySegment, offset, directorySize)
	if err != nil {
		return nil, err
	}
	if search != "" {
		if segment == "" || segment == "all" {
			directoryPage, readErr := s.Gateway.DirectoryUsers(ctx, page, pageSize, search)
			if readErr != nil {
				return nil, readErr
			}
			users, total = directoryPage.Items, directoryPage.Total
		} else {
			_, users, total, err = s.scanOperatorDirectory(ctx, search, segment, offset, pageSize)
			if err != nil {
				return nil, err
			}
		}
	}
	catalogItems, catErr := s.activeServiceCatalogProtoList(ctx)
	if catErr != nil {
		return nil, catErr
	}
	out := &api.OperatorGatewayAccountPage{
		Total:          total,
		Page:           int32(page),
		PageSize:       int32(pageSize),
		Summary:        summary,
		ServiceCatalog: catalogItems,
	}
	if len(users) == 0 {
		return out, nil
	}

	userIDs := make([]int64, 0, len(users))
	actorIDs := make([]string, 0, len(users))
	for _, user := range users {
		userIDs = append(userIDs, user.ID)
		actorIDs = append(actorIDs, strconv.FormatInt(user.ID, 10))
	}

	purchaseMap, err := s.queryPurchaseEligibilityMap(ctx, actorIDs)
	if err != nil {
		return nil, err
	}
	adminMap, err := s.platformAdminStates(ctx, actorIDs)
	if err != nil {
		return nil, err
	}
	relayMap, err := s.linkRelayEntitlementStates(ctx, actorIDs)
	if err != nil {
		return nil, err
	}
	packageMap, err := s.packageEntitlementStates(ctx, actorIDs)
	if err != nil {
		return nil, err
	}
	classifications, err := s.queryAccountClassificationMap(ctx, actorIDs)
	if err != nil {
		return nil, err
	}
	profiles, err := s.queryOperatorAccountProfiles(ctx, actorIDs)
	if err != nil {
		return nil, err
	}
	walletBindings := map[string]string{}
	if s.GatewayStore != nil {
		walletBindings, err = s.GatewayStore.ReadActiveWalletBindingsBySubjects(ctx, actorIDs)
		if err != nil {
			return nil, persistence(err)
		}
	}

	usageMap, keyCounts := s.enrichGatewayDirectoryUsers(ctx, userIDs)

	items := make([]*api.OperatorGatewayAccount, 0, len(users))
	for _, user := range users {
		actorID := strconv.FormatInt(user.ID, 10)
		isBootstrap := s.isBootstrapAdmin(actorID)
		isAdmin := isBootstrap || adminMap[actorID]
		purchaseEnabled, hasPurchaseRow := purchaseMap[actorID]
		classification := classifications[actorID]
		effectiveSegment, explicit := s.resolveEffectiveSegment(classification, isAdmin, user.Email)
		relayEnabled, hasRelayRow := relayMap[actorID]
		profile := profiles[actorID]
		boundTenantID := walletBindings[actorID]
		adoption := gatewayOnlyUnactivated
		if profile.hasCloudFact || (profile.tenantID != "" && profile.tenantID == boundTenantID) ||
			hasPurchaseRow || hasRelayRow || len(packageMap[actorID]) > 0 || isAdmin {
			adoption = cloudActivated
		}
		account := &api.OperatorGatewayAccount{
			ActorId:                   actorID,
			Email:                     user.Email,
			Status:                    user.Status,
			WorkspacePurchaseEnabled:  effectiveWorkspacePurchaseEntitlement(purchaseEnabled, hasPurchaseRow, isAdmin, effectiveSegment),
			WorkspacePurchaseExplicit: hasPurchaseRow,
			PlatformAdminEnabled:      isAdmin,
			IsBootstrapAdmin:          isBootstrap,
			LinkRelayEnabled:          effectiveLinkRelayEntitlement(relayEnabled, hasRelayRow, isAdmin, effectiveSegment),
			LinkRelayExplicit:         hasRelayRow,
			Segment:                   effectiveSegment,
			SegmentExplicit:           explicit,
			BillingGroup:              classification.billingGroup,
			ClassificationNotes:       classification.notes,
			CloudAdoption:             adoption,
			PackageEntitlements:       packageMap[actorID],
			WalletAvailable:           !user.BalanceUnavailable,
			WalletUsdMicros:           user.BalanceUSDMicros,
		}
		displayName := strings.TrimSpace(profile.displayName)
		if displayName == "" {
			displayName = strings.TrimSpace(profile.name)
		}
		if displayName == "" {
			displayName = strings.TrimSpace(user.Username)
		}
		if profile.tenantID != "" {
			account.TenantId = proto.String(profile.tenantID)
			tenantName := strings.TrimSpace(profile.name)
			if tenantName == "" {
				tenantName = displayName
			}
			account.TenantName = proto.String(tenantName)
			if profile.status == "active" || profile.status == "suspended" {
				account.TenantStatus = proto.String(profile.status)
			}
			account.WalletBindingActive = profile.tenantID == boundTenantID
		} else {
			if boundTenantID != "" {
				account.TenantId = proto.String(boundTenantID)
				account.WalletBindingActive = true
			}
			if displayName != "" {
				account.TenantName = proto.String(displayName)
			}
		}
		if !user.UpdatedAt.IsZero() {
			account.GatewayUpdatedAt = timestamppb.New(user.UpdatedAt)
		}
		if usage, ok := usageMap[user.ID]; ok {
			account.UsageAvailable = true
			account.TodayActualCostUsdMicros = usage.TodayActualCostUSDMicros
			account.TotalActualCostUsdMicros = usage.TotalActualCostUSDMicros
			for _, platform := range usage.ByPlatform {
				account.UsageByPlatform = append(account.UsageByPlatform, &api.OperatorGatewayPlatformUsage{
					Platform:                 platform.Platform,
					TodayActualCostUsdMicros: platform.TodayActualCostUSDMicros,
					TotalActualCostUsdMicros: platform.TotalActualCostUSDMicros,
				})
			}
		}
		if keyCount, ok := keyCounts[user.ID]; ok {
			account.KeyCountAvailable = true
			account.KeyCount = keyCount
		}
		items = append(items, account)
	}

	out.Items = items
	return out, nil
}

// Scan lightweight directory metadata to compute segment counts and choose the
// requested page. Search applies to the items and their total; the summary
// always describes the full Gateway directory.
func (s *Service) scanOperatorDirectory(ctx context.Context, search, filter string, offset int64, size int) (*api.OperatorAccountSegmentSummary, []GatewayDirectoryUser, int64, error) {
	summary := &api.OperatorAccountSegmentSummary{}
	items := make([]GatewayDirectoryUser, 0, size)
	var matched, scanned int64
	seen := map[int64]struct{}{}
	for page := 1; ; page++ {
		directory, err := s.Gateway.DirectoryUsers(ctx, page, operatorAccountsMaxPageSize, search)
		if err != nil {
			return nil, nil, 0, err
		}
		if page == 1 {
			summary.TotalGatewayUsers = directory.Total
		} else if summary.TotalGatewayUsers != directory.Total {
			return nil, nil, 0, status.Error(codes.Unavailable, "Gateway directory changed during pagination")
		}
		actorIDs := make([]string, 0, len(directory.Items))
		for _, user := range directory.Items {
			if _, duplicate := seen[user.ID]; duplicate {
				return nil, nil, 0, status.Error(codes.Unavailable, "Gateway directory changed during pagination")
			}
			seen[user.ID] = struct{}{}
			actorIDs = append(actorIDs, strconv.FormatInt(user.ID, 10))
		}
		classifications, err := s.queryAccountClassificationMap(ctx, actorIDs)
		if err != nil {
			return nil, nil, 0, err
		}
		admins, err := s.platformAdminStates(ctx, actorIDs)
		if err != nil {
			return nil, nil, 0, err
		}
		for i, user := range directory.Items {
			actorID := actorIDs[i]
			isAdmin := s.isBootstrapAdmin(actorID) || admins[actorID]
			segment, _ := s.resolveEffectiveSegment(classifications[actorID], isAdmin, user.Email)
			switch segment {
			case segmentExternalCommercial:
				summary.ExternalCommercialCount++
			case segmentInternalStaff:
				summary.InternalStaffCount++
			case segmentOther:
				summary.OtherCount++
			case segmentSandboxTest:
				summary.SandboxTestCount++
			case segmentUnclassified:
				summary.UnclassifiedCount++
				if !user.BalanceUnavailable && user.BalanceUSDMicros != 0 {
					summary.UnclassifiedWithBalanceCount++
				}
			}
			if filter == "" || filter == "all" || filter == segment ||
				(filter == segmentOther && (segment == segmentOther || segment == segmentSandboxTest || segment == segmentUnclassified)) ||
				(filter == "internal_and_test" && (segment == segmentInternalStaff || segment == segmentSandboxTest)) {
				if matched >= offset && len(items) < size {
					items = append(items, user)
				}
				matched++
			}
		}
		scanned += int64(len(directory.Items))
		if page >= directory.Pages {
			break
		}
	}
	if scanned != summary.TotalGatewayUsers {
		return nil, nil, 0, status.Error(codes.Unavailable, "Gateway directory read is incomplete")
	}
	return summary, items, matched, nil
}

type operatorAccountProfile struct {
	tenantID, name, status, displayName string
	hasCloudFact                        bool
}

func (s *Service) queryOperatorAccountProfiles(ctx context.Context, actorIDs []string) (map[string]operatorAccountProfile, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT actors.id, t.id, t.name, t.status, ca.display_name,
			EXISTS(SELECT 1 FROM tenant.customer_accounts WHERE actor_id=actors.id)
			OR EXISTS(SELECT 1 FROM tenant.service_entitlements WHERE actor_id=actors.id)
			OR EXISTS(SELECT 1 FROM tenant.platform_admins WHERE actor_id=actors.id)
		FROM unnest($1::text[]) AS actors(id)
		LEFT JOIN tenant.customer_accounts ca ON ca.actor_id=actors.id
		LEFT JOIN tenant.tenant_members m ON m.actor_id=actors.id AND m.role='owner' AND m.revoked_at IS NULL
		LEFT JOIN tenant.tenants t ON t.id=m.tenant_id`, actorIDs)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	out := make(map[string]operatorAccountProfile, len(actorIDs))
	for rows.Next() {
		var actorID string
		var id, name, tenantStatus, displayName sql.NullString
		var hasCloudFact bool
		if err := rows.Scan(&actorID, &id, &name, &tenantStatus, &displayName, &hasCloudFact); err != nil {
			return nil, persistence(err)
		}
		out[actorID] = operatorAccountProfile{id.String, name.String, tenantStatus.String, displayName.String, hasCloudFact}
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}
	return out, nil
}

func (s *Service) queryPurchaseEligibilityMap(ctx context.Context, actorIDs []string) (map[string]bool, error) {
	if len(actorIDs) == 0 {
		return map[string]bool{}, nil
	}
	args := make([]any, 0, len(actorIDs))
	placeholders := make([]string, 0, len(actorIDs))
	for _, id := range actorIDs {
		args = append(args, id)
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT actor_id,workspace_purchase_enabled FROM tenant.workspace_purchase_eligibility WHERE actor_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	out := make(map[string]bool, len(actorIDs))
	for rows.Next() {
		var actorID string
		var enabled bool
		if scanErr := rows.Scan(&actorID, &enabled); scanErr != nil {
			return nil, persistence(scanErr)
		}
		out[actorID] = enabled
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}
	return out, nil
}

func (s *Service) enrichGatewayDirectoryUsers(ctx context.Context, userIDs []int64) (map[int64]GatewayBatchUserUsage, map[int64]int32) {
	enrichCtx, cancel := context.WithTimeout(ctx, operatorAccountsEnrichReadTimeout)
	defer cancel()

	usageMap := make(map[int64]GatewayBatchUserUsage, len(userIDs))
	keyCounts := make(map[int64]int32, len(userIDs))
	var keyMu sync.Mutex
	var wg sync.WaitGroup

	if len(userIDs) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			usageCtx, usageCancel := context.WithTimeout(enrichCtx, operatorAccountsUsageReadTimeout)
			defer usageCancel()
			if stats, err := s.Gateway.DirectoryBatchUsersUsage(usageCtx, userIDs); err == nil {
				usageMap = stats
			}
		}()
	}

	gate := make(chan struct{}, operatorAccountsEnrichConcurrency)
	for _, userID := range userIDs {
		wg.Add(1)
		go func(uid int64) {
			defer wg.Done()
			select {
			case gate <- struct{}{}:
			case <-enrichCtx.Done():
				return
			}
			defer func() { <-gate }()
			if count, err := s.Gateway.DirectoryUserKeyCount(enrichCtx, uid); err == nil {
				keyMu.Lock()
				keyCounts[uid] = count
				keyMu.Unlock()
			}
		}(userID)
	}
	wg.Wait()
	return usageMap, keyCounts
}
