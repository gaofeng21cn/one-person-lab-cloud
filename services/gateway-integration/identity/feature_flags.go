package identity

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/usagearchive"
)

const maxFeatureReasonRunes = 500

var featureKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

type featureSpec struct {
	Key            string
	DisplayName    string
	Description    string
	Category       string
	DefaultEnabled bool
	EnvVar         string
	Prerequisite   func(*Service) bool
}

type featureState struct {
	Enabled         bool
	ConfigSource    string
	PrerequisiteMet bool
	UpdatedBy       string
	UpdatedAt       time.Time
	Reason          string
}

type featureDBRow struct {
	Enabled   bool
	UpdatedBy string
	UpdatedAt time.Time
	Reason    string
}

type featureFlagStore struct {
	service *Service
	getenv  func(string) string

	mu         sync.Mutex
	cachedRows map[string]featureDBRow
	cachedAt   time.Time
	memRows    map[string]featureDBRow
}

var canonicalFeatureSpecs = []featureSpec{
	{
		Key: "usage_archive_export", DisplayName: "用量归档导出",
		Description: "读取历史用量归档并导出脱敏 CSV。", Category: "billing",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_USAGE_ARCHIVE_EXPORT",
		Prerequisite:   func(s *Service) bool { return s.UsageArchive != nil },
	},
	{
		Key: "oidc_provider", DisplayName: "OIDC 身份提供方",
		Description: "启用 OAuth 2.1 / OIDC 授权、令牌与用户信息端点。", Category: "auth",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_OIDC_PROVIDER",
		Prerequisite:   func(s *Service) bool { return s.oidcProvider != nil },
	},
	{
		Key: "oidc_dynamic_registration", DisplayName: "OIDC 动态客户端注册",
		Description: "允许受控 RFC 7591 公共客户端动态注册。", Category: "auth",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_OIDC_DYNAMIC_REGISTRATION",
		Prerequisite:   func(s *Service) bool { return s.oidcProvider != nil },
	},
	{
		Key: "companion_service_grants", DisplayName: "配套服务授权",
		Description: "为已批准的配套服务签发短期访问授权。", Category: "auth",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_COMPANION_SERVICE_GRANTS",
		Prerequisite:   func(s *Service) bool { return s.grantSigner != nil },
	},
	{
		Key: "agent_local_credentials", DisplayName: "Agent 本机连接凭证",
		Description: "允许用户签发、查看和撤销 Agent 连接凭证。", Category: "desktop",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_AGENT_LOCAL_CREDENTIALS",
		Prerequisite:   func(*Service) bool { return true },
	},
	{
		Key: "restricted_software_delivery", DisplayName: "受限软件交付",
		Description: "向已授权用户交付受限软件包。", Category: "desktop",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_RESTRICTED_SOFTWARE_DELIVERY",
		Prerequisite:   func(*Service) bool { return true },
	},
	{
		Key: "link_relay_entitlements", DisplayName: "Link Relay 权益",
		Description: "读取用户可用的 Link Relay 加速权益。", Category: "desktop",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_LINK_RELAY_ENTITLEMENTS",
		Prerequisite:   func(*Service) bool { return true },
	},
	{
		Key: "workspaces_and_agents", DisplayName: "工作区与 Agent",
		Description: "启用工作区、运行环境和 Agent 相关入口。", Category: "platform",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_WORKSPACES_AND_AGENTS",
		Prerequisite:   func(*Service) bool { return true },
	},
	{
		Key: "announcements", DisplayName: "平台公告",
		Description: "向已登录用户展示平台公告和已读状态。", Category: "platform",
		DefaultEnabled: true,
		EnvVar:         "OPL_FEATURE_ANNOUNCEMENTS",
		Prerequisite:   func(*Service) bool { return true },
	},
}

func featureSpecByKey(key string) (featureSpec, bool) {
	for _, spec := range canonicalFeatureSpecs {
		if spec.Key == key {
			return spec, true
		}
	}
	return featureSpec{}, false
}

// ConfigureFeatureFlags installs the optional-feature environment seed. DB
// overrides are read lazily and cached for the same short interval as other
// runtime configuration.
func (s *Service) ConfigureFeatureFlags(getenv func(string) string) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	s.featureFlags = &featureFlagStore{service: s, getenv: getenv, memRows: map[string]featureDBRow{}}
}

func (s *Service) ConfigureUsageArchive(store usagearchive.Store) {
	if store != nil {
		s.UsageArchive = usagearchive.NewCachedStore(store, 60*time.Second, 256)
	} else {
		s.UsageArchive = nil
	}
}

func (s *Service) featureFlagStore() *featureFlagStore {
	if s.featureFlags == nil {
		s.ConfigureFeatureFlags(nil)
	}
	return s.featureFlags
}

func (f *featureFlagStore) invalidate() {
	f.mu.Lock()
	f.cachedRows = nil
	f.cachedAt = time.Time{}
	f.mu.Unlock()
}

func (f *featureFlagStore) rows(ctx context.Context) (map[string]featureDBRow, error) {
	if f.service.DB == nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := make(map[string]featureDBRow, len(f.memRows))
		for key, row := range f.memRows {
			out[key] = row
		}
		return out, nil
	}
	f.mu.Lock()
	if f.cachedRows != nil && time.Since(f.cachedAt) < runtimeConfigCacheTTL {
		out := make(map[string]featureDBRow, len(f.cachedRows))
		for key, row := range f.cachedRows {
			out[key] = row
		}
		f.mu.Unlock()
		return out, nil
	}
	f.mu.Unlock()
	rows, err := f.service.DB.QueryContext(ctx, `SELECT feature_key,enabled,updated_by,updated_at,reason FROM tenant.feature_flags`)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	out := make(map[string]featureDBRow)
	for rows.Next() {
		var key string
		var row featureDBRow
		if err := rows.Scan(&key, &row.Enabled, &row.UpdatedBy, &row.UpdatedAt, &row.Reason); err != nil {
			return nil, persistence(err)
		}
		out[key] = row
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}
	f.mu.Lock()
	f.cachedRows = out
	f.cachedAt = time.Now()
	f.mu.Unlock()
	return out, nil
}

func (f *featureFlagStore) states(ctx context.Context) (map[string]featureState, error) {
	rows, err := f.rows(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]featureState, len(canonicalFeatureSpecs))
	for _, spec := range canonicalFeatureSpecs {
		state := featureState{PrerequisiteMet: spec.Prerequisite(f.service)}
		if !state.PrerequisiteMet {
			state.Enabled = false
			state.ConfigSource = "unconfigured"
		} else if row, ok := rows[spec.Key]; ok {
			state.Enabled = row.Enabled
			state.ConfigSource = "database"
			state.UpdatedBy, state.UpdatedAt, state.Reason = row.UpdatedBy, row.UpdatedAt, row.Reason
		} else if raw := strings.TrimSpace(lookupFeatureEnv(f.getenv, spec.EnvVar)); raw != "" {
			state.Enabled = parseFeatureBool(raw)
			state.ConfigSource = "env"
		} else {
			state.Enabled = spec.DefaultEnabled
			state.ConfigSource = "default"
		}
		out[spec.Key] = state
	}
	// Dynamic registration is subordinate to the OIDC provider. Its configured
	// value remains visible, but it is effective only when the provider is.
	if oidc := out["oidc_provider"]; !oidc.Enabled {
		state := out["oidc_dynamic_registration"]
		state.Enabled = false
		out["oidc_dynamic_registration"] = state
	}
	return out, nil
}

func lookupFeatureEnv(getenv func(string) string, envVar string) string {
	switch envVar {
	case "OPL_FEATURE_USAGE_ARCHIVE_EXPORT":
		return getenv("OPL_FEATURE_USAGE_ARCHIVE_EXPORT")
	case "OPL_FEATURE_OIDC_PROVIDER":
		return getenv("OPL_FEATURE_OIDC_PROVIDER")
	case "OPL_FEATURE_OIDC_DYNAMIC_REGISTRATION":
		return getenv("OPL_FEATURE_OIDC_DYNAMIC_REGISTRATION")
	case "OPL_FEATURE_COMPANION_SERVICE_GRANTS":
		return getenv("OPL_FEATURE_COMPANION_SERVICE_GRANTS")
	case "OPL_FEATURE_AGENT_LOCAL_CREDENTIALS":
		return getenv("OPL_FEATURE_AGENT_LOCAL_CREDENTIALS")
	case "OPL_FEATURE_RESTRICTED_SOFTWARE_DELIVERY":
		return getenv("OPL_FEATURE_RESTRICTED_SOFTWARE_DELIVERY")
	case "OPL_FEATURE_LINK_RELAY_ENTITLEMENTS":
		return getenv("OPL_FEATURE_LINK_RELAY_ENTITLEMENTS")
	case "OPL_FEATURE_WORKSPACES_AND_AGENTS":
		return getenv("OPL_FEATURE_WORKSPACES_AND_AGENTS")
	case "OPL_FEATURE_ANNOUNCEMENTS":
		return getenv("OPL_FEATURE_ANNOUNCEMENTS")
	default:
		return getenv(envVar)
	}
}

func parseFeatureBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on", "enabled":
		return true
	default:
		return false
	}
}

func (s *Service) featureEnabled(ctx context.Context, key string) (bool, error) {
	states, err := s.featureFlagStore().states(ctx)
	if err != nil {
		return false, err
	}
	state, ok := states[key]
	if !ok {
		return false, status.Error(codes.InvalidArgument, "unknown feature")
	}
	return state.Enabled, nil
}

func featureDisabled() error {
	return status.Error(codes.FailedPrecondition, "feature is disabled")
}

func (s *Service) requireFeature(ctx context.Context, key string) error {
	enabled, err := s.featureEnabled(ctx, key)
	if err != nil {
		return err
	}
	if !enabled {
		return featureDisabled()
	}
	return nil
}

func featureSpecProto(spec featureSpec, state featureState) *api.RuntimeFeature {
	return &api.RuntimeFeature{
		FeatureKey: spec.Key, DisplayName: spec.DisplayName, Description: spec.Description,
		Category: spec.Category, Enabled: state.Enabled, ConfigSource: state.ConfigSource,
		PrerequisiteMet: state.PrerequisiteMet,
	}
}

func (s *Service) GetRuntimeFeatures(ctx context.Context, r *api.GetRuntimeFeaturesRpcRequest) (*api.RuntimeFeaturesResponse, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if r.GetContext().GetSessionId() == "" {
		return nil, status.Error(codes.Unauthenticated, "active Cloud session required")
	}
	if _, _, _, err := s.session(ctx, r.GetContext().GetSessionId()); err != nil {
		return nil, err
	}
	states, err := s.featureFlagStore().states(ctx)
	if err != nil {
		return nil, err
	}
	out := &api.RuntimeFeaturesResponse{Features: make(map[string]bool, len(canonicalFeatureSpecs))}
	for _, spec := range canonicalFeatureSpecs {
		state := states[spec.Key]
		out.Features[spec.Key] = state.Enabled
		out.Entries = append(out.Entries, featureSpecProto(spec, state))
	}
	return out, nil
}

type featureUsageStats struct {
	Calls30   int64
	Actors30  int64
	Calls90   int64
	Actors90  int64
	Calls180  int64
	Actors180 int64
	LastUsed  *time.Time
}

func (s *Service) loadFeatureUsageStats(ctx context.Context, now time.Time) (map[string]featureUsageStats, error) {
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	today := now.In(location)
	end := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, location)
	start180 := end.AddDate(0, 0, -179)
	rows, err := s.DB.QueryContext(ctx, `
		SELECT feature_key,
			COALESCE(SUM(event_count) FILTER (WHERE bucket_date >= $1::date),0),
			COUNT(DISTINCT NULLIF(actor_id, '_anonymous')) FILTER (WHERE bucket_date >= $1::date),
			COALESCE(SUM(event_count) FILTER (WHERE bucket_date >= $2::date),0),
			COUNT(DISTINCT NULLIF(actor_id, '_anonymous')) FILTER (WHERE bucket_date >= $2::date),
			COALESCE(SUM(event_count),0),
			COUNT(DISTINCT NULLIF(actor_id, '_anonymous')),
			MAX(last_used_at)
		FROM tenant.feature_usage_daily
		WHERE bucket_date >= $3::date AND bucket_date <= $4::date
		GROUP BY feature_key`,
		end.AddDate(0, 0, -29).Format("2006-01-02"),
		end.AddDate(0, 0, -89).Format("2006-01-02"),
		start180.Format("2006-01-02"), end.Format("2006-01-02"))
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	out := make(map[string]featureUsageStats)
	for rows.Next() {
		var key string
		var stats featureUsageStats
		var last sql.NullTime
		if err := rows.Scan(&key, &stats.Calls30, &stats.Actors30, &stats.Calls90, &stats.Actors90, &stats.Calls180, &stats.Actors180, &last); err != nil {
			return nil, persistence(err)
		}
		if last.Valid {
			stats.LastUsed = &last.Time
		}
		out[key] = stats
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}
	return out, nil
}

func operatorFeatureProto(spec featureSpec, state featureState, stats featureUsageStats) *api.OperatorFeatureEntry {
	out := &api.OperatorFeatureEntry{
		FeatureKey: spec.Key, DisplayName: spec.DisplayName, Description: spec.Description,
		Category: spec.Category, Enabled: state.Enabled, ConfigSource: state.ConfigSource,
		PrerequisiteMet: state.PrerequisiteMet, DefaultEnabled: spec.DefaultEnabled,
		EnvVar: spec.EnvVar, Calls_30D: stats.Calls30, UniqueActors_30D: stats.Actors30,
		Calls_90D: stats.Calls90, UniqueActors_90D: stats.Actors90,
		Calls_180D: stats.Calls180, UniqueActors_180D: stats.Actors180,
	}
	if stats.LastUsed != nil {
		out.LastUsedAt = timestamppb.New(*stats.LastUsed)
	}
	if state.UpdatedBy != "" {
		out.UpdatedBy = &state.UpdatedBy
	}
	if !state.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(state.UpdatedAt)
	}
	if state.Reason != "" {
		out.Reason = &state.Reason
	}
	return out
}

func (s *Service) ListOperatorFeatures(ctx context.Context, r *api.ListOperatorFeaturesRpcRequest) (*api.OperatorFeatureListResponse, error) {
	if err := s.requirePlatformAdminCall(ctx, r.GetContext(), api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORFEATURES,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, ""); err != nil {
		return nil, err
	}
	states, err := s.featureFlagStore().states(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := s.loadFeatureUsageStats(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	out := &api.OperatorFeatureListResponse{Items: make([]*api.OperatorFeatureEntry, 0, len(canonicalFeatureSpecs))}
	for _, spec := range canonicalFeatureSpecs {
		out.Items = append(out.Items, operatorFeatureProto(spec, states[spec.Key], stats[spec.Key]))
	}
	return out, nil
}

func normalizeFeatureKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key != raw || !featureKeyPattern.MatchString(key) {
		return "", status.Error(codes.InvalidArgument, "a valid feature_key is required")
	}
	if _, ok := featureSpecByKey(key); !ok {
		return "", status.Error(codes.NotFound, "unknown feature")
	}
	return key, nil
}

func normalizeFeatureReason(raw string) (string, error) {
	reason := strings.TrimSpace(raw)
	if !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > maxFeatureReasonRunes {
		return "", status.Error(codes.InvalidArgument, "reason must be at most 500 characters")
	}
	return reason, nil
}

func (s *Service) UpsertOperatorFeature(ctx context.Context, r *api.UpsertOperatorFeatureRpcRequest) (*api.OperatorFeatureEntry, error) {
	c := r.GetContext()
	key, err := normalizeFeatureKey(r.GetFeatureKey())
	if err != nil {
		return nil, err
	}
	if err := s.requirePlatformAdminCall(ctx, c, api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORFEATURE,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, key); err != nil {
		return nil, err
	}
	if r.GetBody() == nil || r.GetBody().Enabled == nil {
		return nil, status.Error(codes.InvalidArgument, "feature override body is required")
	}
	reason, err := normalizeFeatureReason(r.GetBody().GetReason())
	if err != nil {
		return nil, err
	}
	canonical := &api.UpsertOperatorFeatureRpcRequest{FeatureKey: key, Body: &api.OperatorFeatureUpsertRequest{Enabled: proto.Bool(r.GetBody().GetEnabled()), Reason: reason}}
	if err := s.command(ctx, c, "platform", "UpsertOperatorFeature", canonical, &api.OperatorFeatureEntry{}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO tenant.feature_flags(feature_key,enabled,updated_by,updated_at,reason)
			VALUES($1,$2,$3,now(),$4)
			ON CONFLICT (feature_key) DO UPDATE SET
				enabled=EXCLUDED.enabled,updated_by=EXCLUDED.updated_by,
				updated_at=now(),reason=EXCLUDED.reason`,
			key, r.GetBody().GetEnabled(), c.GetActorId(), reason); err != nil {
			return persistence(err)
		}
		return s.recordAudit(ctx, tx, auditEvent{
			actorID: c.GetActorId(), action: "platform.feature.upsert",
			resourceType: "feature_flag", resourceID: key, requestID: c.GetRequestId(),
			details: map[string]any{"enabled": r.GetBody().GetEnabled(), "reason": reason},
			outcome: "succeeded",
		})
	}); err != nil {
		return nil, err
	}
	s.featureFlagStore().invalidate()
	states, err := s.featureFlagStore().states(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := s.loadFeatureUsageStats(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	spec, _ := featureSpecByKey(key)
	return operatorFeatureProto(spec, states[key], stats[key]), nil
}

func (s *Service) DeleteOperatorFeatureOverride(ctx context.Context, r *api.DeleteOperatorFeatureOverrideRpcRequest) (*api.OperatorFeatureEntry, error) {
	c := r.GetContext()
	key, err := normalizeFeatureKey(r.GetFeatureKey())
	if err != nil {
		return nil, err
	}
	if err := s.requirePlatformAdminCall(ctx, c, api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATORFEATUREOVERRIDE,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, key); err != nil {
		return nil, err
	}
	reason, err := normalizeFeatureReason(r.GetReason())
	if err != nil {
		return nil, err
	}
	canonical := &api.DeleteOperatorFeatureOverrideRpcRequest{FeatureKey: key, Reason: proto.String(reason)}
	if err := s.command(ctx, c, "platform", "DeleteOperatorFeatureOverride", canonical, &api.OperatorFeatureEntry{}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tenant.feature_flags WHERE feature_key=$1`, key); err != nil {
			return persistence(err)
		}
		return s.recordAudit(ctx, tx, auditEvent{
			actorID: c.GetActorId(), action: "platform.feature.delete_override",
			resourceType: "feature_flag", resourceID: key, requestID: c.GetRequestId(),
			details: map[string]any{"reason": reason}, outcome: "succeeded",
		})
	}); err != nil {
		return nil, err
	}
	s.featureFlagStore().invalidate()
	states, err := s.featureFlagStore().states(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := s.loadFeatureUsageStats(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	spec, _ := featureSpecByKey(key)
	return operatorFeatureProto(spec, states[key], stats[key]), nil
}

func (s *Service) RecordFeatureUsageBatch(ctx context.Context, r *api.RecordFeatureUsageBatchRpcRequest) (*emptypb.Empty, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	actorID := strings.TrimSpace(r.GetContext().GetActorId())
	if actorID == "" {
		return nil, denied()
	}
	bucket, err := time.ParseInLocation("2006-01-02", r.GetBucketDate(), time.FixedZone("Asia/Shanghai", 8*60*60))
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "bucket_date must be YYYY-MM-DD")
	}
	if len(r.GetEvents()) > len(canonicalFeatureSpecs)*8 {
		return nil, status.Error(codes.InvalidArgument, "too many feature usage events")
	}
	seen := map[string]bool{}
	type event struct {
		key    string
		count  int64
		lastAt time.Time
	}
	events := make([]event, 0, len(r.GetEvents()))
	for _, item := range r.GetEvents() {
		if item == nil || !featureKeyPattern.MatchString(item.GetFeatureKey()) {
			continue
		}
		if _, known := featureSpecByKey(item.GetFeatureKey()); !known || seen[item.GetFeatureKey()] {
			continue
		}
		if item.GetEventCount() <= 0 {
			continue
		}
		lastAt := bucket
		if item.GetLastUsedAt() != nil {
			lastAt = item.GetLastUsedAt().AsTime().UTC()
		}
		seen[item.GetFeatureKey()] = true
		events = append(events, event{key: item.GetFeatureKey(), count: item.GetEventCount(), lastAt: lastAt})
	}
	if len(events) == 0 {
		return &emptypb.Empty{}, nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistence(err)
	}
	defer tx.Rollback()
	for _, e := range events {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO tenant.feature_usage_daily(bucket_date,feature_key,actor_id,event_count,last_used_at)
			VALUES($1::date,$2,$3,$4,$5)
			ON CONFLICT (bucket_date, feature_key, actor_id) DO UPDATE SET
				event_count = tenant.feature_usage_daily.event_count + EXCLUDED.event_count,
				last_used_at = GREATEST(tenant.feature_usage_daily.last_used_at, EXCLUDED.last_used_at)`,
			r.GetBucketDate(), e.key, actorID, e.count, e.lastAt); err != nil {
			return nil, persistence(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, persistence(err)
	}
	return &emptypb.Empty{}, nil
}

func positiveFeatureID(raw string) (string, error) {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value <= 0 || strconv.FormatInt(value, 10) != strings.TrimSpace(raw) {
		return "", status.Error(codes.InvalidArgument, "a positive Gateway user id is required")
	}
	return strconv.FormatInt(value, 10), nil
}

func featureNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || errors.Is(err, usagearchive.ErrNotFound)
}
