package identity

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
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

var serviceUsageLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

const (
	serviceUsageFlushInterval = 15 * time.Second
	serviceUsageFlushTimeout  = 3 * time.Second
	serviceUsageMaxPageSize   = 50
	serviceUsageMaxSearchRune = 100
)

type serviceUsageKey struct {
	bucketDate string
	serviceID  string
	actorID    string
}

type serviceUsageDelta struct {
	grantIssueCount     int64
	oidcLoginCount      int64
	oidcRefreshCount    int64
	sessionCount        int64
	clientActiveSeconds int64
	hostOnlineSeconds   int64
	firstUsedAt         time.Time
	lastUsedAt          time.Time
}

func (d *serviceUsageDelta) merge(other serviceUsageDelta) {
	d.grantIssueCount += other.grantIssueCount
	d.oidcLoginCount += other.oidcLoginCount
	d.oidcRefreshCount += other.oidcRefreshCount
	d.sessionCount += other.sessionCount
	d.clientActiveSeconds += other.clientActiveSeconds
	d.hostOnlineSeconds += other.hostOnlineSeconds
	if !other.firstUsedAt.IsZero() && (d.firstUsedAt.IsZero() || other.firstUsedAt.Before(d.firstUsedAt)) {
		d.firstUsedAt = other.firstUsedAt
	}
	if !other.lastUsedAt.IsZero() && (d.lastUsedAt.IsZero() || other.lastUsedAt.After(d.lastUsedAt)) {
		d.lastUsedAt = other.lastUsedAt
	}
}

func (d serviceUsageDelta) authEvents() int64 {
	return d.grantIssueCount + d.oidcLoginCount + d.oidcRefreshCount
}

func (d serviceUsageDelta) hasActivity() bool {
	return d.authEvents() > 0 || d.sessionCount > 0 || d.clientActiveSeconds > 0 || d.hostOnlineSeconds > 0
}

type serviceUsageBatchRow struct {
	key   serviceUsageKey
	delta serviceUsageDelta
}

type serviceUsageTelemetryRecorder struct {
	mu               sync.Mutex
	pending          map[serviceUsageKey]serviceUsageDelta
	memReportBatches map[companionUsageBatchKey]struct{}
	memDaily         map[serviceUsageKey]serviceUsageDelta
	flushDBHook      func(ctx context.Context, rows []serviceUsageBatchRow) error
}

func serviceUsageBucketDate(at time.Time) string {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	return at.In(serviceUsageLocation).Format("2006-01-02")
}

func serviceUsageWindowBounds(now time.Time, windowDays int) (string, string) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	today := now.In(serviceUsageLocation)
	end := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, serviceUsageLocation)
	start := end.AddDate(0, 0, -(windowDays - 1))
	return start.Format("2006-01-02"), end.Format("2006-01-02")
}

func normalizeServiceUsageWindowDays(raw int32) (int, error) {
	switch raw {
	case 0, 30:
		return 30, nil
	case 7, 90, 180:
		return int(raw), nil
	default:
		return 0, status.Error(codes.InvalidArgument, "windowDays must be 7, 30, 90 or 180")
	}
}

func (s *Service) recordServiceUsageEvent(serviceID, actorID string, delta serviceUsageDelta, at time.Time) {
	if s == nil {
		return
	}
	svc := strings.TrimSpace(serviceID)
	actor := strings.TrimSpace(actorID)
	if !serviceIDPattern.MatchString(svc) || actor == "" || !delta.hasActivity() {
		return
	}
	if at.IsZero() {
		at = time.Now().UTC()
	} else {
		at = at.UTC()
	}
	if delta.firstUsedAt.IsZero() {
		delta.firstUsedAt = at
	}
	if delta.lastUsedAt.IsZero() {
		delta.lastUsedAt = at
	}
	key := serviceUsageKey{
		bucketDate: serviceUsageBucketDate(at),
		serviceID:  svc,
		actorID:    actor,
	}
	rec := &s.serviceTelemetry
	rec.mu.Lock()
	if rec.pending == nil {
		rec.pending = make(map[serviceUsageKey]serviceUsageDelta)
	}
	cur := rec.pending[key]
	cur.merge(delta)
	rec.pending[key] = cur
	rec.mu.Unlock()
}

func (s *Service) recordServiceGrantIssued(serviceID, actorID string, now time.Time) {
	s.recordServiceUsageEvent(serviceID, actorID, serviceUsageDelta{grantIssueCount: 1}, now)
}

func (s *Service) recordServiceOIDCLogin(serviceID, actorID string, now time.Time) {
	s.recordServiceUsageEvent(serviceID, actorID, serviceUsageDelta{oidcLoginCount: 1}, now)
}

func (s *Service) recordServiceOIDCRefresh(serviceID, actorID string, now time.Time) {
	s.recordServiceUsageEvent(serviceID, actorID, serviceUsageDelta{oidcRefreshCount: 1}, now)
}

// RunServiceUsageTelemetry periodically flushes buffered companion service usage
// aggregates and performs a final bounded drain when ctx ends.
func (s *Service) RunServiceUsageTelemetry(ctx context.Context) {
	ticker := time.NewTicker(serviceUsageFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			drainCtx, cancel := context.WithTimeout(context.Background(), serviceUsageFlushTimeout)
			s.FlushServiceUsageTelemetry(drainCtx)
			cancel()
			return
		case <-ticker.C:
			s.FlushServiceUsageTelemetry(ctx)
		}
	}
}

// FlushServiceUsageTelemetry drains buffered in-memory usage deltas into
// tenant.service_usage_daily (or the in-memory store when DB is nil). Any DB
// failure is logged and dropped so authentication and grant issuance stay fail-open.
func (s *Service) FlushServiceUsageTelemetry(ctx context.Context) {
	if s == nil {
		return
	}
	rec := &s.serviceTelemetry
	rec.mu.Lock()
	pending := rec.pending
	rec.pending = nil
	hook := rec.flushDBHook
	rec.mu.Unlock()

	if len(pending) == 0 {
		return
	}

	rows := make([]serviceUsageBatchRow, 0, len(pending))
	for k, v := range pending {
		rows = append(rows, serviceUsageBatchRow{key: k, delta: v})
	}
	sortServiceUsageRows(rows)

	if hook != nil {
		flushCtx, cancel := context.WithTimeout(ctx, serviceUsageFlushTimeout)
		defer cancel()
		if err := hook(flushCtx, rows); err != nil {
			slog.Warn("service usage telemetry flush failed (dropped)", "error", err)
		}
		return
	}

	if s.DB == nil {
		rec.mu.Lock()
		rec.mergeMemoryRows(rows)
		rec.mu.Unlock()
		return
	}

	flushCtx, cancel := context.WithTimeout(ctx, serviceUsageFlushTimeout)
	defer cancel()
	tx, err := s.DB.BeginTx(flushCtx, nil)
	if err != nil {
		slog.Warn("service usage telemetry begin tx failed (dropped)", "error", err)
		return
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertServiceUsageRows(flushCtx, tx, rows); err != nil {
		slog.Warn("service usage telemetry upsert failed (dropped)", "error", err)
		return
	}
	if commitErr := tx.Commit(); commitErr != nil {
		slog.Warn("service usage telemetry commit failed (dropped)", "error", commitErr)
	}
}

// mergeMemoryRows requires the recorder lock.
func (rec *serviceUsageTelemetryRecorder) mergeMemoryRows(rows []serviceUsageBatchRow) {
	if rec.memDaily == nil {
		rec.memDaily = make(map[serviceUsageKey]serviceUsageDelta, len(rows))
	}
	for _, item := range rows {
		cur := rec.memDaily[item.key]
		cur.merge(item.delta)
		rec.memDaily[item.key] = cur
	}
}

func sortServiceUsageRows(rows []serviceUsageBatchRow) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].key.bucketDate != rows[j].key.bucketDate {
			return rows[i].key.bucketDate < rows[j].key.bucketDate
		}
		if rows[i].key.serviceID != rows[j].key.serviceID {
			return rows[i].key.serviceID < rows[j].key.serviceID
		}
		return rows[i].key.actorID < rows[j].key.actorID
	})
}

func upsertServiceUsageRows(ctx context.Context, tx *sql.Tx, rows []serviceUsageBatchRow) error {
	for _, item := range rows {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO tenant.service_usage_daily (
				bucket_date, service_id, actor_id,
				grant_issue_count, oidc_login_count, oidc_refresh_count,
				session_count, client_active_seconds, host_online_seconds,
				first_used_at, last_used_at
			) VALUES ($1::date, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (bucket_date, service_id, actor_id) DO UPDATE SET
				grant_issue_count = tenant.service_usage_daily.grant_issue_count + EXCLUDED.grant_issue_count,
				oidc_login_count = tenant.service_usage_daily.oidc_login_count + EXCLUDED.oidc_login_count,
				oidc_refresh_count = tenant.service_usage_daily.oidc_refresh_count + EXCLUDED.oidc_refresh_count,
				session_count = tenant.service_usage_daily.session_count + EXCLUDED.session_count,
				client_active_seconds = tenant.service_usage_daily.client_active_seconds + EXCLUDED.client_active_seconds,
				host_online_seconds = tenant.service_usage_daily.host_online_seconds + EXCLUDED.host_online_seconds,
				first_used_at = LEAST(tenant.service_usage_daily.first_used_at, EXCLUDED.first_used_at),
				last_used_at = GREATEST(tenant.service_usage_daily.last_used_at, EXCLUDED.last_used_at)`,
			item.key.bucketDate,
			item.key.serviceID,
			item.key.actorID,
			item.delta.grantIssueCount,
			item.delta.oidcLoginCount,
			item.delta.oidcRefreshCount,
			item.delta.sessionCount,
			item.delta.clientActiveSeconds,
			item.delta.hostOnlineSeconds,
			item.delta.firstUsedAt.UTC(),
			item.delta.lastUsedAt.UTC(),
		); err != nil {
			return err
		}
	}
	return nil
}

type aggregatedActorServiceUsage struct {
	activeDays          int64
	grantIssues         int64
	oidcLogins          int64
	oidcRefreshes       int64
	sessionCount        int64
	clientActiveSeconds int64
	hostOnlineSeconds   int64
	firstUsedAt         time.Time
	lastUsedAt          time.Time
}

func (a aggregatedActorServiceUsage) authEvents() int64 {
	return a.grantIssues + a.oidcLogins + a.oidcRefreshes
}

func (a aggregatedActorServiceUsage) hasActivity() bool {
	return a.authEvents() > 0 || a.sessionCount > 0 || a.clientActiveSeconds > 0 || a.hostOnlineSeconds > 0
}

func (s *Service) queryAggregatedServiceUsageWindow(
	ctx context.Context,
	startDate, endDate string,
	filterServiceID string,
	filterActorIDs []string,
) (map[string]map[string]aggregatedActorServiceUsage, error) {
	s.FlushServiceUsageTelemetry(ctx)
	out := make(map[string]map[string]aggregatedActorServiceUsage)

	if s.DB == nil {
		actorAllow := make(map[string]bool, len(filterActorIDs))
		for _, id := range filterActorIDs {
			actorAllow[id] = true
		}
		rec := &s.serviceTelemetry
		rec.mu.Lock()
		snapshot := make([]serviceUsageBatchRow, 0, len(rec.memDaily))
		for k, v := range rec.memDaily {
			snapshot = append(snapshot, serviceUsageBatchRow{key: k, delta: v})
		}
		rec.mu.Unlock()

		activeBucketSeen := make(map[string]bool)
		for _, row := range snapshot {
			if row.key.bucketDate < startDate || row.key.bucketDate > endDate {
				continue
			}
			if filterServiceID != "" && row.key.serviceID != filterServiceID {
				continue
			}
			if len(actorAllow) > 0 && !actorAllow[row.key.actorID] {
				continue
			}
			if !row.delta.hasActivity() {
				continue
			}
			byActor := out[row.key.serviceID]
			if byActor == nil {
				byActor = make(map[string]aggregatedActorServiceUsage)
				out[row.key.serviceID] = byActor
			}
			agg := byActor[row.key.actorID]
			bucketKey := row.key.serviceID + ":" + row.key.actorID + ":" + row.key.bucketDate
			if !activeBucketSeen[bucketKey] {
				activeBucketSeen[bucketKey] = true
				agg.activeDays++
			}
			agg.grantIssues += row.delta.grantIssueCount
			agg.oidcLogins += row.delta.oidcLoginCount
			agg.oidcRefreshes += row.delta.oidcRefreshCount
			agg.sessionCount += row.delta.sessionCount
			agg.clientActiveSeconds += row.delta.clientActiveSeconds
			agg.hostOnlineSeconds += row.delta.hostOnlineSeconds
			if !row.delta.firstUsedAt.IsZero() && (agg.firstUsedAt.IsZero() || row.delta.firstUsedAt.Before(agg.firstUsedAt)) {
				agg.firstUsedAt = row.delta.firstUsedAt
			}
			if !row.delta.lastUsedAt.IsZero() && (agg.lastUsedAt.IsZero() || row.delta.lastUsedAt.After(agg.lastUsedAt)) {
				agg.lastUsedAt = row.delta.lastUsedAt
			}
			byActor[row.key.actorID] = agg
		}
		return out, nil
	}

	args := []any{startDate, endDate}
	clauses := []string{
		"bucket_date >= $1::date",
		"bucket_date <= $2::date",
		"(grant_issue_count + oidc_login_count + oidc_refresh_count + session_count + client_active_seconds + host_online_seconds) > 0",
	}
	if filterServiceID != "" {
		args = append(args, filterServiceID)
		clauses = append(clauses, fmt.Sprintf("service_id = $%d", len(args)))
	}
	if len(filterActorIDs) > 0 {
		placeholders := make([]string, 0, len(filterActorIDs))
		for _, id := range filterActorIDs {
			args = append(args, id)
			placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
		}
		clauses = append(clauses, "actor_id IN ("+strings.Join(placeholders, ",")+")")
	}

	rows, err := s.DB.QueryContext(ctx, `
		SELECT service_id, actor_id,
			COUNT(DISTINCT bucket_date),
			COALESCE(SUM(grant_issue_count), 0),
			COALESCE(SUM(oidc_login_count), 0),
			COALESCE(SUM(oidc_refresh_count), 0),
			COALESCE(SUM(session_count), 0),
			COALESCE(SUM(client_active_seconds), 0),
			COALESCE(SUM(host_online_seconds), 0),
			MIN(first_used_at),
			MAX(last_used_at)
		FROM tenant.service_usage_daily
		WHERE `+strings.Join(clauses, " AND ")+`
		GROUP BY service_id, actor_id`, args...)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()

	for rows.Next() {
		var svcID, actorID string
		var agg aggregatedActorServiceUsage
		var firstAt, lastAt sql.NullTime
		if scanErr := rows.Scan(
			&svcID, &actorID,
			&agg.activeDays,
			&agg.grantIssues,
			&agg.oidcLogins,
			&agg.oidcRefreshes,
			&agg.sessionCount,
			&agg.clientActiveSeconds,
			&agg.hostOnlineSeconds,
			&firstAt,
			&lastAt,
		); scanErr != nil {
			return nil, persistence(scanErr)
		}
		if firstAt.Valid {
			agg.firstUsedAt = firstAt.Time.UTC()
		}
		if lastAt.Valid {
			agg.lastUsedAt = lastAt.Time.UTC()
		}
		byActor := out[svcID]
		if byActor == nil {
			byActor = make(map[string]aggregatedActorServiceUsage)
			out[svcID] = byActor
		}
		byActor[actorID] = agg
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}
	return out, nil
}

type usageDirectoryAccount struct {
	actorID       string
	email         string
	displayName   string
	accountStatus string
	segment       string
	isAdmin       bool
}

type storedEntitlementEvalRow struct {
	enabled   bool
	role      string
	expiresAt sql.NullTime
}

func (s *Service) loadAllUsageDirectoryAccounts(ctx context.Context) ([]usageDirectoryAccount, map[string]map[string]storedEntitlementEvalRow, map[string]linkRelayEntitlementRow, error) {
	var rawUsers []GatewayDirectoryUser
	if s.Gateway != nil && s.Gateway.DirectoryConfigured() {
		seen := make(map[int64]bool)
		for page := 1; ; page++ {
			dirPage, err := s.Gateway.DirectoryUsers(ctx, page, operatorAccountsMaxPageSize, "")
			if err != nil {
				return nil, nil, nil, err
			}
			for _, u := range dirPage.Items {
				if seen[u.ID] {
					continue
				}
				seen[u.ID] = true
				rawUsers = append(rawUsers, u)
			}
			if page >= dirPage.Pages || len(dirPage.Items) == 0 {
				break
			}
		}
	} else if s.oidcProvider != nil {
		if mb, ok := s.oidcProvider.backend.(*MemoryOIDCBackend); ok {
			mb.mu.Lock()
			for _, subj := range mb.subjects {
				st := "disabled"
				if subj.Active {
					st = "active"
				}
				rawUsers = append(rawUsers, GatewayDirectoryUser{
					ID:       subj.Profile.ActorID,
					Email:    subj.Profile.Email,
					Username: subj.Profile.Name,
					Status:   st,
				})
			}
			mb.mu.Unlock()
		}
	}

	sort.Slice(rawUsers, func(i, j int) bool { return rawUsers[i].ID < rawUsers[j].ID })
	actorIDs := make([]string, 0, len(rawUsers))
	for _, u := range rawUsers {
		actorIDs = append(actorIDs, strconv.FormatInt(u.ID, 10))
	}

	if s.DB == nil {
		entByService := make(map[string]map[string]storedEntitlementEvalRow)
		relayRows := make(map[string]linkRelayEntitlementRow)
		memSegments := make(map[string]string)

		s.runtimeMu.RLock()
		for key, ent := range s.memEntitlementRows {
			parts := strings.SplitN(key, ":", 2)
			if len(parts) != 2 {
				continue
			}
			byActor := entByService[parts[1]]
			if byActor == nil {
				byActor = make(map[string]storedEntitlementEvalRow)
				entByService[parts[1]] = byActor
			}
			var exp sql.NullTime
			if !ent.ExpiresAt.IsZero() {
				exp = sql.NullTime{Time: ent.ExpiresAt, Valid: true}
			}
			byActor[parts[0]] = storedEntitlementEvalRow{enabled: ent.Enabled, role: ent.Role, expiresAt: exp}
			if parts[1] == LinkRelayServiceID {
				relayRows[parts[0]] = linkRelayEntitlementRow{enabled: ent.Enabled}
			}
		}
		s.runtimeMu.RUnlock()

		if s.oidcProvider != nil {
			if mb, ok := s.oidcProvider.backend.(*MemoryOIDCBackend); ok {
				mb.mu.Lock()
				for id, subj := range mb.subjects {
					memSegments[strconv.FormatInt(id, 10)] = subj.Segment
				}
				for key, ent := range mb.entitlements {
					parts := strings.SplitN(key, ":", 2)
					if len(parts) != 2 {
						continue
					}
					byActor := entByService[parts[1]]
					if byActor == nil {
						byActor = make(map[string]storedEntitlementEvalRow)
						entByService[parts[1]] = byActor
					}
					var exp sql.NullTime
					if !ent.ExpiresAt.IsZero() {
						exp = sql.NullTime{Time: ent.ExpiresAt, Valid: true}
					}
					byActor[parts[0]] = storedEntitlementEvalRow{enabled: ent.Enabled, role: ent.Role, expiresAt: exp}
					if parts[1] == LinkRelayServiceID {
						relayRows[parts[0]] = linkRelayEntitlementRow{enabled: ent.Enabled}
					}
				}
				mb.mu.Unlock()
			}
		}

		accounts := make([]usageDirectoryAccount, 0, len(rawUsers))
		for _, u := range rawUsers {
			actorID := strconv.FormatInt(u.ID, 10)
			isAdmin := s.isBootstrapAdmin(actorID)
			cls := accountClassification{segment: strings.TrimSpace(memSegments[actorID])}
			segment, _ := s.resolveEffectiveSegment(cls, isAdmin, u.Email)
			disp := strings.TrimSpace(u.Username)
			if disp == "" {
				disp = resolveOIDCDisplayName("", "", u.Email)
			}
			accounts = append(accounts, usageDirectoryAccount{
				actorID:       actorID,
				email:         strings.ToLower(strings.TrimSpace(u.Email)),
				displayName:   disp,
				accountStatus: strings.TrimSpace(u.Status),
				segment:       segment,
				isAdmin:       isAdmin,
			})
		}
		return accounts, entByService, relayRows, nil
	}

	classifications, err := s.queryAccountClassificationMap(ctx, actorIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	adminMap, err := s.platformAdminStates(ctx, actorIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	var profiles map[string]operatorAccountProfile
	if len(actorIDs) > 0 {
		profiles, err = s.queryOperatorAccountProfiles(ctx, actorIDs)
		if err != nil {
			return nil, nil, nil, err
		}
	}

	entRows, err := s.DB.QueryContext(ctx, `
		SELECT actor_id, service_id, enabled, role, expires_at
		FROM tenant.service_entitlements`)
	if err != nil {
		return nil, nil, nil, persistence(err)
	}
	defer entRows.Close()
	entByService := make(map[string]map[string]storedEntitlementEvalRow)
	for entRows.Next() {
		var actorID, svcID, role string
		var enabled bool
		var expiresAt sql.NullTime
		if scanErr := entRows.Scan(&actorID, &svcID, &enabled, &role, &expiresAt); scanErr != nil {
			return nil, nil, nil, persistence(scanErr)
		}
		byActor := entByService[svcID]
		if byActor == nil {
			byActor = make(map[string]storedEntitlementEvalRow)
			entByService[svcID] = byActor
		}
		byActor[actorID] = storedEntitlementEvalRow{enabled: enabled, role: role, expiresAt: expiresAt}
	}
	if err := entRows.Err(); err != nil {
		return nil, nil, nil, persistence(err)
	}

	lrRowsQuery, err := s.DB.QueryContext(ctx, `
		SELECT actor_id, relay_enabled, reason, updated_by, updated_at
		FROM tenant.link_relay_entitlements`)
	if err != nil {
		return nil, nil, nil, persistence(err)
	}
	defer lrRowsQuery.Close()
	relayRows := make(map[string]linkRelayEntitlementRow)
	for lrRowsQuery.Next() {
		var actorID string
		var row linkRelayEntitlementRow
		if scanErr := lrRowsQuery.Scan(&actorID, &row.enabled, &row.reason, &row.updatedBy, &row.updatedAt); scanErr != nil {
			return nil, nil, nil, persistence(scanErr)
		}
		relayRows[actorID] = row
	}
	if err := lrRowsQuery.Err(); err != nil {
		return nil, nil, nil, persistence(err)
	}

	accounts := make([]usageDirectoryAccount, 0, len(rawUsers))
	for _, u := range rawUsers {
		actorID := strconv.FormatInt(u.ID, 10)
		isAdmin := s.isBootstrapAdmin(actorID) || adminMap[actorID]
		segment, _ := s.resolveEffectiveSegment(classifications[actorID], isAdmin, u.Email)
		prof := profiles[actorID]
		disp := strings.TrimSpace(prof.displayName)
		if disp == "" {
			disp = strings.TrimSpace(prof.name)
		}
		if disp == "" {
			disp = strings.TrimSpace(u.Username)
		}
		if disp == "" {
			disp = resolveOIDCDisplayName("", "", u.Email)
		}
		accounts = append(accounts, usageDirectoryAccount{
			actorID:       actorID,
			email:         strings.ToLower(strings.TrimSpace(u.Email)),
			displayName:   disp,
			accountStatus: strings.TrimSpace(u.Status),
			segment:       segment,
			isAdmin:       isAdmin,
		})
	}
	return accounts, entByService, relayRows, nil
}

func evaluateUsageAccountEntitlement(
	serviceID string,
	entry ServiceCatalogEntry,
	acct usageDirectoryAccount,
	entByService map[string]map[string]storedEntitlementEvalRow,
	relayRows map[string]linkRelayEntitlementRow,
	now time.Time,
) (entitled bool, source string, role string) {
	role = "user"
	row, hasExplicit := entByService[serviceID][acct.actorID]
	if hasExplicit && strings.TrimSpace(row.role) != "" {
		role = strings.TrimSpace(row.role)
	}
	accountActive := acct.accountStatus == "active"
	serviceActive := entryEnabled(entry)

	if serviceID == LinkRelayServiceID {
		remoteAllowed := true
		if remoteRow, hasRemote := entByService[LinkRemoteServiceID][acct.actorID]; hasRemote {
			if !remoteRow.enabled || (remoteRow.expiresAt.Valid && !remoteRow.expiresAt.Time.After(now)) {
				remoteAllowed = false
			}
		}
		lrRow, hasLR := relayRows[acct.actorID]
		expired := hasExplicit && row.expiresAt.Valid && !row.expiresAt.Time.After(now)
		rowDisabled := hasExplicit && !row.enabled
		if hasLR || hasExplicit {
			baseEnabled := effectiveLinkRelayEntitlement(lrRow.enabled, hasLR, acct.isAdmin, acct.segment)
			if rowDisabled {
				baseEnabled = false
			}
			eff := accountActive && serviceActive && remoteAllowed && baseEnabled && !expired
			if eff {
				return true, "explicit_enabled", role
			}
			if !baseEnabled || expired || !remoteAllowed {
				return false, "explicit_disabled", role
			}
			return false, "not_entitled", role
		}
		defEnabled := effectiveLinkRelayEntitlement(false, false, acct.isAdmin, acct.segment)
		if accountActive && serviceActive && remoteAllowed && defEnabled {
			return true, "default_enabled", role
		}
		return false, "not_entitled", role
	}

	if hasExplicit {
		expired := row.expiresAt.Valid && !row.expiresAt.Time.After(now)
		if !row.enabled || expired {
			return false, "explicit_disabled", role
		}
		if accountActive && serviceActive {
			return true, "explicit_enabled", role
		}
		return false, "not_entitled", role
	}

	if defaultServiceAdmission(entry.AdmissionMode, acct.segment) && accountActive && serviceActive {
		return true, "default_enabled", role
	}
	return false, "not_entitled", role
}

// GetOperatorServicesUsageSummary returns per-service adoption, call frequency,
// and duration metrics across the configured catalog for the requested window.
func (s *Service) GetOperatorServicesUsageSummary(
	ctx context.Context,
	r *api.GetOperatorServicesUsageSummaryRpcRequest,
) (*api.OperatorServicesUsageSummaryResponse, error) {
	if err := s.requirePlatformAdminCall(
		ctx,
		r.GetContext(),
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATORSERVICESUSAGESUMMARY,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		"",
	); err != nil {
		return nil, err
	}
	windowDays, err := normalizeServiceUsageWindowDays(r.GetWindowDays())
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	startDate, endDate := serviceUsageWindowBounds(now, windowDays)

	allCatalog, _, orderedIDs, err := s.mergedServiceCatalog(ctx)
	if err != nil {
		return nil, err
	}
	accounts, entByService, relayRows, err := s.loadAllUsageDirectoryAccounts(ctx)
	if err != nil {
		return nil, err
	}
	usageByService, err := s.queryAggregatedServiceUsageWindow(ctx, startDate, endDate, "", nil)
	if err != nil {
		return nil, err
	}

	items := make([]*api.OperatorServiceUsageSummaryItem, 0, len(orderedIDs))
	for _, svcID := range orderedIDs {
		entry := allCatalog[svcID]
		byActor := usageByService[svcID]

		var entitledCount int64
		var entitledUnusedCount int64
		for _, acct := range accounts {
			entitled, _, _ := evaluateUsageAccountEntitlement(svcID, entry, acct, entByService, relayRows, now)
			if !entitled {
				continue
			}
			entitledCount++
			if agg, ok := byActor[acct.actorID]; !ok || !agg.hasActivity() {
				entitledUnusedCount++
			}
		}

		var activeCount, totalAuth, totalSessions, totalClientSec, totalHostSec int64
		var maxLastUsed time.Time
		for _, agg := range byActor {
			if !agg.hasActivity() {
				continue
			}
			activeCount++
			totalAuth += agg.authEvents()
			totalSessions += agg.sessionCount
			totalClientSec += agg.clientActiveSeconds
			totalHostSec += agg.hostOnlineSeconds
			if !agg.lastUsedAt.IsZero() && (maxLastUsed.IsZero() || agg.lastUsedAt.After(maxLastUsed)) {
				maxLastUsed = agg.lastUsedAt
			}
		}

		item := &api.OperatorServiceUsageSummaryItem{
			ServiceId:                svcID,
			EntitledUserCount:        entitledCount,
			ActiveUserCount:          activeCount,
			EntitledUnusedCount:      entitledUnusedCount,
			TotalAuthEvents:          totalAuth,
			TotalSessions:            totalSessions,
			TotalClientActiveSeconds: totalClientSec,
			TotalHostOnlineSeconds:   totalHostSec,
			HasDurationTelemetry:     totalClientSec > 0 || totalHostSec > 0,
		}
		if !maxLastUsed.IsZero() {
			item.LastUsedAt = timestamppb.New(maxLastUsed.UTC())
		}
		items = append(items, item)
	}

	return &api.OperatorServicesUsageSummaryResponse{
		WindowDays: int32(windowDays),
		Items:      items,
	}, nil
}

// ListOperatorServiceUsageUsers returns paginated per-user entitlement status
// and aggregated usage metrics for one companion service.
func (s *Service) ListOperatorServiceUsageUsers(
	ctx context.Context,
	r *api.ListOperatorServiceUsageUsersRpcRequest,
) (*api.OperatorServiceUsageUsersPage, error) {
	serviceID := strings.TrimSpace(r.GetServiceId())
	if !serviceIDPattern.MatchString(serviceID) || serviceID != r.GetServiceId() {
		return nil, status.Error(codes.InvalidArgument, "a valid service_id is required")
	}
	if err := s.requirePlatformAdminCall(
		ctx,
		r.GetContext(),
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSERVICEUSAGEUSERS,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		serviceID,
	); err != nil {
		return nil, err
	}
	windowDays, err := normalizeServiceUsageWindowDays(r.GetWindowDays())
	if err != nil {
		return nil, err
	}
	usageFilter := strings.TrimSpace(r.GetUsageFilter())
	if usageFilter == "" {
		usageFilter = "all"
	}
	switch usageFilter {
	case "all", "active", "unused":
	default:
		return nil, status.Error(codes.InvalidArgument, "usageFilter must be all, active or unused")
	}
	segmentFilter := strings.TrimSpace(r.GetSegment())
	switch segmentFilter {
	case "", "all", segmentExternalCommercial, segmentInternalStaff, segmentOther, segmentSandboxTest, segmentUnclassified:
	default:
		return nil, status.Error(codes.InvalidArgument, "invalid segment filter")
	}
	search := strings.TrimSpace(r.GetSearch())
	if utf8.RuneCountInString(search) > serviceUsageMaxSearchRune {
		return nil, status.Error(codes.InvalidArgument, "search must be at most 100 characters")
	}
	page := int(r.GetPage())
	if page == 0 {
		page = 1
	}
	pageSize := int(r.GetPageSize())
	if pageSize == 0 {
		pageSize = serviceUsageMaxPageSize
	}
	if page < 1 || pageSize < 1 || pageSize > serviceUsageMaxPageSize {
		return nil, status.Error(codes.InvalidArgument, "valid page and pageSize (1..50) are required")
	}

	allCatalog, _, _, err := s.mergedServiceCatalog(ctx)
	if err != nil {
		return nil, err
	}
	entry, exists := allCatalog[serviceID]
	if !exists {
		return nil, status.Error(codes.NotFound, "unknown companion service")
	}

	now := time.Now().UTC()
	startDate, endDate := serviceUsageWindowBounds(now, windowDays)
	accounts, entByService, relayRows, err := s.loadAllUsageDirectoryAccounts(ctx)
	if err != nil {
		return nil, err
	}
	usageByService, err := s.queryAggregatedServiceUsageWindow(ctx, startDate, endDate, serviceID, nil)
	if err != nil {
		return nil, err
	}
	byActor := usageByService[serviceID]

	knownActors := make(map[string]bool, len(accounts))
	for _, acct := range accounts {
		knownActors[acct.actorID] = true
	}
	for actorID := range byActor {
		if !knownActors[actorID] {
			accounts = append(accounts, usageDirectoryAccount{
				actorID:       actorID,
				email:         "",
				displayName:   "#" + actorID,
				accountStatus: "unknown",
				segment:       segmentUnclassified,
			})
		}
	}

	searchLower := strings.ToLower(search)
	hideTest := r.GetHideTestAccounts()

	type candidateRow struct {
		item        *api.OperatorServiceUsageUserItem
		hasActivity bool
	}
	var allCandidates []candidateRow
	var activeTotal, unusedTotal int64

	for _, acct := range accounts {
		if hideTest && (acct.segment == segmentOther || acct.segment == segmentSandboxTest) {
			continue
		}
		if segmentFilter != "" && segmentFilter != "all" {
			if segmentFilter == segmentOther {
				if acct.segment != segmentOther && acct.segment != segmentSandboxTest && acct.segment != segmentUnclassified {
					continue
				}
			} else if acct.segment != segmentFilter {
				continue
			}
		}
		if searchLower != "" {
			if !strings.Contains(strings.ToLower(acct.email), searchLower) &&
				!strings.Contains(strings.ToLower(acct.displayName), searchLower) &&
				!strings.Contains(strings.ToLower(acct.actorID), searchLower) {
				continue
			}
		}

		entitled, entSource, role := evaluateUsageAccountEntitlement(serviceID, entry, acct, entByService, relayRows, now)
		agg := byActor[acct.actorID]
		hasAct := agg.hasActivity()
		if hasAct {
			activeTotal++
		} else if entitled {
			unusedTotal++
		}

		pbItem := &api.OperatorServiceUsageUserItem{
			ActorId:             acct.actorID,
			Email:               acct.email,
			DisplayName:         acct.displayName,
			Segment:             acct.segment,
			AccountStatus:       acct.accountStatus,
			Entitled:            entitled,
			EntitlementSource:   entSource,
			Role:                role,
			ActiveDays:          agg.activeDays,
			AuthEvents:          agg.authEvents(),
			GrantIssues:         agg.grantIssues,
			OidcLogins:          agg.oidcLogins,
			OidcRefreshes:       agg.oidcRefreshes,
			SessionCount:        agg.sessionCount,
			ClientActiveSeconds: agg.clientActiveSeconds,
			HostOnlineSeconds:   agg.hostOnlineSeconds,
		}
		if !agg.firstUsedAt.IsZero() {
			pbItem.FirstUsedAt = timestamppb.New(agg.firstUsedAt.UTC())
		}
		if !agg.lastUsedAt.IsZero() {
			pbItem.LastUsedAt = timestamppb.New(agg.lastUsedAt.UTC())
		}
		allCandidates = append(allCandidates, candidateRow{item: pbItem, hasActivity: hasAct})
	}

	allTotal := int64(len(allCandidates))
	filtered := make([]candidateRow, 0, len(allCandidates))
	for _, cand := range allCandidates {
		switch usageFilter {
		case "active":
			if !cand.hasActivity {
				continue
			}
		case "unused":
			if !cand.item.GetEntitled() || cand.hasActivity {
				continue
			}
		}
		filtered = append(filtered, cand)
	}

	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if a.hasActivity != b.hasActivity {
			return a.hasActivity
		}
		if a.hasActivity && b.hasActivity {
			aLast := time.Time{}
			if a.item.GetLastUsedAt() != nil {
				aLast = a.item.GetLastUsedAt().AsTime()
			}
			bLast := time.Time{}
			if b.item.GetLastUsedAt() != nil {
				bLast = b.item.GetLastUsedAt().AsTime()
			}
			if !aLast.Equal(bLast) {
				return aLast.After(bLast)
			}
			if a.item.GetAuthEvents() != b.item.GetAuthEvents() {
				return a.item.GetAuthEvents() > b.item.GetAuthEvents()
			}
		}
		if a.item.GetEntitled() != b.item.GetEntitled() {
			return a.item.GetEntitled()
		}
		aID, aErr := strconv.ParseInt(a.item.GetActorId(), 10, 64)
		bID, bErr := strconv.ParseInt(b.item.GetActorId(), 10, 64)
		if aErr == nil && bErr == nil && aID != bID {
			return aID < bID
		}
		return a.item.GetActorId() < b.item.GetActorId()
	})

	total := int64(len(filtered))
	start := (page - 1) * pageSize
	var pageItems []*api.OperatorServiceUsageUserItem
	if start < len(filtered) {
		end := start + pageSize
		if end > len(filtered) {
			end = len(filtered)
		}
		pageItems = make([]*api.OperatorServiceUsageUserItem, 0, end-start)
		for _, cand := range filtered[start:end] {
			pageItems = append(pageItems, cand.item)
		}
	}

	return &api.OperatorServiceUsageUsersPage{
		ServiceId:   serviceID,
		WindowDays:  int32(windowDays),
		Total:       total,
		Page:        int32(page),
		PageSize:    int32(pageSize),
		ActiveTotal: activeTotal,
		UnusedTotal: unusedTotal,
		AllTotal:    allTotal,
		Items:       pageItems,
	}, nil
}

func (s *Service) populateEntitlementReadbackUsage30d(
	ctx context.Context,
	actorIDs []string,
	items []*api.ServiceEntitlementReadback,
) error {
	if len(actorIDs) == 0 || len(items) == 0 {
		return nil
	}
	startDate, endDate := serviceUsageWindowBounds(time.Now().UTC(), 30)
	usageByService, err := s.queryAggregatedServiceUsageWindow(ctx, startDate, endDate, "", actorIDs)
	if err != nil {
		return err
	}
	for _, item := range items {
		agg := usageByService[item.GetServiceId()][item.GetActorId()]
		item.Usage_30DAuthEvents = proto.Int64(agg.authEvents())
		item.Usage_30DActiveDays = proto.Int64(agg.activeDays)
		item.Usage_30DClientActiveSeconds = proto.Int64(agg.clientActiveSeconds)
		item.Usage_30DHostOnlineSeconds = proto.Int64(agg.hostOnlineSeconds)
		if !agg.lastUsedAt.IsZero() {
			item.LastUsedAt = timestamppb.New(agg.lastUsedAt.UTC())
		}
	}
	return nil
}
