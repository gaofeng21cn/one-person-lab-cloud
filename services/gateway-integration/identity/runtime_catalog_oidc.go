package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const (
	runtimeConfigCacheTTL     = 2 * time.Second
	oidcDCRIdleTTL            = 90 * 24 * time.Hour
	maxDCRRedirectURIs        = 16
	maxDCRRedirectHosts       = 32
	maxDCRScopes              = 8
	maxRuntimeDisplayNameRune = 120
	maxRuntimeDescriptionRune = 500
	AdmissionAllActiveUsers   = "all_active_users"
)

var (
	dcrHostLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	oidcClientIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{2,128}$`)
	oidcScopeTokenRegex = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,64}$`)
)

func boolPtr(v bool) *bool {
	return &v
}

func entryEnabled(entry ServiceCatalogEntry) bool {
	return entry.Enabled == nil || *entry.Enabled
}

func clientEnabled(client OIDCClientConfig, now time.Time) bool {
	if client.Enabled != nil && !*client.Enabled {
		return false
	}
	if client.ExpiresAt != nil && !client.ExpiresAt.After(now) {
		return false
	}
	return true
}

func humanizeServiceID(serviceID string) string {
	switch serviceID {
	case LLMGatewayServiceID:
		return "LLM Gateway"
	case LinkRemoteServiceID:
		return "Remote Desktop"
	case LinkRelayServiceID:
		return "Relay Acceleration"
	}
	parts := strings.Split(strings.TrimSpace(serviceID), "_")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		switch strings.ToLower(part) {
		case "llm", "mcp", "oidc", "oauth", "api", "sso", "ui", "ai", "dns", "vpn", "pkce", "dcr", "turn", "p2p", "opl":
			if strings.EqualFold(part, "oauth") {
				out = append(out, "OAuth")
			} else {
				out = append(out, strings.ToUpper(part))
			}
		case "mailx":
			out = append(out, "MailX")
		case "netfleet":
			out = append(out, "NetFleet")
		default:
			runes := []rune(strings.ToLower(part))
			runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
			out = append(out, string(runes))
		}
	}
	if len(out) == 0 {
		return serviceID
	}
	return strings.Join(out, " ")
}

func defaultServiceIconKey(serviceID string) string {
	switch serviceID {
	case LLMGatewayServiceID:
		return "cpu"
	case LinkRemoteServiceID:
		return "monitor"
	case LinkRelayServiceID:
		return "radio"
	case "opl_desk":
		return "terminal"
	default:
		if strings.Contains(serviceID, "mail") {
			return "mail"
		}
		if strings.Contains(serviceID, "net") || strings.Contains(serviceID, "fleet") {
			return "network"
		}
		if strings.Contains(serviceID, "desk") {
			return "terminal"
		}
		return "globe"
	}
}

func defaultServiceDescription(serviceID string) string {
	switch serviceID {
	case LLMGatewayServiceID:
		return "统一多模型 LLM API 网关与用量结算服务。"
	case LinkRemoteServiceID:
		return "端到端加密的 P2P 远程桌面与屏幕协作服务。"
	case LinkRelayServiceID:
		return "直连受限时的托管云端中继与 TURN 加速服务。"
	case "opl_desk":
		return "个人与团队远程 SSH 终端及图形桌面入口服务。"
	default:
		return ""
	}
}

func enrichCatalogEntryDefaults(serviceID string, entry ServiceCatalogEntry, source string) ServiceCatalogEntry {
	out := entry
	out.DefaultOrigin = strings.TrimSpace(out.DefaultOrigin)
	out.Audience = strings.TrimSpace(out.Audience)
	out.AdmissionMode = strings.TrimSpace(out.AdmissionMode)
	out.DisplayName = strings.TrimSpace(out.DisplayName)
	if out.DisplayName == "" {
		out.DisplayName = humanizeServiceID(serviceID)
	}
	out.Description = strings.TrimSpace(out.Description)
	if out.Description == "" {
		out.Description = defaultServiceDescription(serviceID)
	}
	out.HomepageURL = strings.TrimSpace(out.HomepageURL)
	out.IconKey = strings.TrimSpace(out.IconKey)
	if out.IconKey == "" {
		out.IconKey = defaultServiceIconKey(serviceID)
	}
	if out.SortOrder == 0 {
		out.SortOrder = 100
	}
	if out.Enabled == nil {
		out.Enabled = boolPtr(true)
	}
	if out.ConfigSource == "" {
		out.ConfigSource = source
	}
	if len(out.DCRAllowedRedirectHosts) > 0 {
		hosts := make([]string, 0, len(out.DCRAllowedRedirectHosts))
		for _, h := range out.DCRAllowedRedirectHosts {
			if norm, ok := normalizeDCRRedirectHost(h); ok && !slices.Contains(hosts, norm) {
				hosts = append(hosts, norm)
			}
		}
		out.DCRAllowedRedirectHosts = hosts
	}
	out.DefaultLimits = cloneAndMergeLimits(out.DefaultLimits, nil)
	return out
}

func normalizeDCRRedirectHost(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || len(trimmed) > 253 || strings.ContainsAny(trimmed, "*:/?#@ \t\r\n[]") {
		return "", false
	}
	if trimmed == "127.0.0.1" || trimmed == "localhost" {
		return trimmed, true
	}
	if !dcrHostLabelPattern.MatchString(trimmed) {
		return "", false
	}
	return trimmed, true
}

func validOptionalHTTPSURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	if len(trimmed) > 512 {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	return true
}

func validAdmissionMode(mode string) bool {
	switch mode {
	case AdmissionAllowlistOnly, AdmissionActiveGatewayDefault, AdmissionCommercialCustomerDefaultWithOverrides, AdmissionCommercialAndInternalDefaultWithOverrides, AdmissionAllActiveUsers:
		return true
	default:
		return false
	}
}

func (s *Service) invalidateRuntimeConfigCache() {
	s.runtimeMu.Lock()
	s.cachedDBCatalog = nil
	s.cachedDBCatalogAt = time.Time{}
	s.cachedDBOIDCClients = nil
	s.cachedDBOIDCClientAt = time.Time{}
	s.runtimeMu.Unlock()
}

func (s *Service) loadDBServiceCatalogRows(ctx context.Context) (map[string]ServiceCatalogEntry, error) {
	if s.DB == nil {
		s.runtimeMu.RLock()
		defer s.runtimeMu.RUnlock()
		out := make(map[string]ServiceCatalogEntry, len(s.memCatalogRows))
		for k, v := range s.memCatalogRows {
			out[k] = enrichCatalogEntryDefaults(k, v, "database")
		}
		return out, nil
	}
	s.runtimeMu.RLock()
	if s.cachedDBCatalog != nil && time.Since(s.cachedDBCatalogAt) < runtimeConfigCacheTTL {
		copied := make(map[string]ServiceCatalogEntry, len(s.cachedDBCatalog))
		for k, v := range s.cachedDBCatalog {
			copied[k] = v
		}
		s.runtimeMu.RUnlock()
		return copied, nil
	}
	s.runtimeMu.RUnlock()

	rows, err := s.DB.QueryContext(ctx, `
		SELECT service_id, display_name, description, default_origin, audience, admission_mode,
		       default_limits_json, homepage_url, icon_key, show_in_console, allow_dcr,
		       dcr_allowed_redirect_hosts_json, enabled, sort_order, updated_by, updated_at, telemetry_token_sha256
		FROM tenant.service_catalog`)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()

	loaded := make(map[string]ServiceCatalogEntry)
	for rows.Next() {
		var serviceID, displayName, description, defaultOrigin, audience, admissionMode string
		var limitsRaw, hostsRaw []byte
		var homepageURL, iconKey, updatedBy, telemetryTokenSHA256 string
		var showInConsole, allowDCR, enabled bool
		var sortOrder int32
		var updatedAt time.Time
		if scanErr := rows.Scan(
			&serviceID, &displayName, &description, &defaultOrigin, &audience, &admissionMode,
			&limitsRaw, &homepageURL, &iconKey, &showInConsole, &allowDCR,
			&hostsRaw, &enabled, &sortOrder, &updatedBy, &updatedAt, &telemetryTokenSHA256,
		); scanErr != nil {
			return nil, persistence(scanErr)
		}
		limits, limitErr := limitsFromRawJSON(limitsRaw)
		if limitErr != nil {
			return nil, status.Error(codes.FailedPrecondition, "stored service_catalog default_limits_json is invalid")
		}
		var hosts []string
		if len(hostsRaw) > 0 && string(hostsRaw) != "null" {
			if err := json.Unmarshal(hostsRaw, &hosts); err != nil {
				return nil, status.Error(codes.FailedPrecondition, "stored service_catalog dcr_allowed_redirect_hosts_json is invalid")
			}
		}
		en := enabled
		loaded[serviceID] = enrichCatalogEntryDefaults(serviceID, ServiceCatalogEntry{
			DisplayName:             displayName,
			Description:             description,
			DefaultOrigin:           defaultOrigin,
			Audience:                audience,
			AdmissionMode:           admissionMode,
			DefaultLimits:           limits,
			HomepageURL:             homepageURL,
			IconKey:                 iconKey,
			ShowInConsole:           showInConsole,
			AllowDCR:                allowDCR,
			DCRAllowedRedirectHosts: hosts,
			Enabled:                 &en,
			SortOrder:               sortOrder,
			ConfigSource:            "database",
			UpdatedBy:               updatedBy,
			UpdatedAt:               updatedAt.UTC(),
			TelemetryTokenSHA256:    telemetryTokenSHA256,
		}, "database")
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}

	s.runtimeMu.Lock()
	s.cachedDBCatalog = make(map[string]ServiceCatalogEntry, len(loaded))
	for k, v := range loaded {
		s.cachedDBCatalog[k] = v
	}
	s.cachedDBCatalogAt = time.Now()
	s.runtimeMu.Unlock()
	return loaded, nil
}

// mergedServiceCatalog returns (allEntriesIncludingDisabled, activeOnlyEntries, orderedIDs).
func (s *Service) mergedServiceCatalog(ctx context.Context) (map[string]ServiceCatalogEntry, map[string]ServiceCatalogEntry, []string, error) {
	dbRows, err := s.loadDBServiceCatalogRows(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	all := make(map[string]ServiceCatalogEntry, len(builtinCoreServices)+len(s.serviceCatalog)+len(dbRows))
	for id, entry := range builtinCoreServices {
		all[id] = enrichCatalogEntryDefaults(id, entry, "core_fallback")
	}
	for id, entry := range s.serviceCatalog {
		all[id] = enrichCatalogEntryDefaults(id, entry, "env_seed")
	}
	for id, entry := range dbRows {
		all[id] = entry
	}
	active := make(map[string]ServiceCatalogEntry, len(all))
	for id, entry := range all {
		if entryEnabled(entry) {
			active[id] = entry
		}
	}
	ids := sortServiceCatalogIDs(all)
	return all, active, ids, nil
}

func sortServiceCatalogIDs(entries map[string]ServiceCatalogEntry) []string {
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := entries[ids[i]], entries[ids[j]]
		if a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		return ids[i] < ids[j]
	})
	return ids
}

func (s *Service) resolveGrantCatalogEntry(ctx context.Context, serviceID string) (ServiceCatalogEntry, bool, bool, error) {
	dbRows, err := s.loadDBServiceCatalogRows(ctx)
	if err != nil {
		return ServiceCatalogEntry{}, false, false, err
	}
	grantServices := make(map[string]ServiceCatalogEntry, len(s.serviceCatalog)+len(dbRows))
	for id, entry := range s.serviceCatalog {
		grantServices[id] = enrichCatalogEntryDefaults(id, entry, "env_seed")
	}
	for id, entry := range dbRows {
		// Builtin core entries without a default_origin only participate in grant issuance if explicitly configured with an HTTPS origin.
		grantServices[id] = entry
	}
	hasAnyConfigured := false
	for _, entry := range grantServices {
		if entryEnabled(entry) && validCanonicalHTTPSOrigin(entry.DefaultOrigin) {
			hasAnyConfigured = true
			break
		}
	}
	entry, ok := grantServices[serviceID]
	if !ok || !entryEnabled(entry) || !validCanonicalHTTPSOrigin(entry.DefaultOrigin) {
		return ServiceCatalogEntry{}, false, hasAnyConfigured, nil
	}
	return entry, true, hasAnyConfigured, nil
}

func populateServiceEntitlementPresentation(readback *api.ServiceEntitlementReadback, entry ServiceCatalogEntry) {
	if readback == nil {
		return
	}
	readback.DisplayName = entry.DisplayName
	readback.Description = entry.Description
	readback.HomepageUrl = entry.HomepageURL
	readback.IconKey = entry.IconKey
	readback.ShowInConsole = entry.ShowInConsole
	readback.AllowDcr = entry.AllowDCR
	readback.SortOrder = entry.SortOrder
}

func serviceCatalogEntryToProto(serviceID string, entry ServiceCatalogEntry) (*api.ServiceCatalogEntryReadback, error) {
	limitsPB, err := limitsToStruct(entry.DefaultLimits)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to encode service default_limits")
	}
	out := &api.ServiceCatalogEntryReadback{
		ServiceId:               serviceID,
		DisplayName:             entry.DisplayName,
		Description:             entry.Description,
		DefaultOrigin:           entry.DefaultOrigin,
		Audience:                entry.Audience,
		AdmissionMode:           entry.AdmissionMode,
		DefaultLimits:           limitsPB,
		HomepageUrl:             entry.HomepageURL,
		IconKey:                 entry.IconKey,
		ShowInConsole:           entry.ShowInConsole,
		AllowDcr:                entry.AllowDCR,
		DcrAllowedRedirectHosts: slices.Clone(entry.DCRAllowedRedirectHosts),
		Enabled:                 entryEnabled(entry),
		SortOrder:               entry.SortOrder,
		ConfigSource:            entry.ConfigSource,
		UpdatedBy:               entry.UpdatedBy,
		HasTelemetryToken:       entry.TelemetryTokenSHA256 != "",
	}
	if !entry.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(entry.UpdatedAt.UTC())
	}
	return out, nil
}

func (s *Service) activeServiceCatalogProtoList(ctx context.Context) ([]*api.ServiceCatalogEntryReadback, error) {
	_, active, _, err := s.mergedServiceCatalog(ctx)
	if err != nil {
		return nil, err
	}
	ids := sortServiceCatalogIDs(active)
	items := make([]*api.ServiceCatalogEntryReadback, 0, len(ids))
	for _, id := range ids {
		pb, convErr := serviceCatalogEntryToProto(id, active[id])
		if convErr != nil {
			return nil, convErr
		}
		items = append(items, pb)
	}
	return items, nil
}

func (s *Service) loadDBOIDCClientRows(ctx context.Context, now time.Time) (map[string]OIDCClientConfig, error) {
	if s.DB == nil {
		s.runtimeMu.RLock()
		defer s.runtimeMu.RUnlock()
		out := make(map[string]OIDCClientConfig, len(s.memOIDCClientRows))
		for k, v := range s.memOIDCClientRows {
			if v.RegistrationSource == "dcr" && v.ExpiresAt != nil && !v.ExpiresAt.After(now) {
				continue
			}
			cp := v
			cp.ConfigSource = "database"
			out[k] = cp
		}
		return out, nil
	}
	s.runtimeMu.RLock()
	if s.cachedDBOIDCClients != nil && time.Since(s.cachedDBOIDCClientAt) < runtimeConfigCacheTTL {
		copied := make(map[string]OIDCClientConfig, len(s.cachedDBOIDCClients))
		for k, v := range s.cachedDBOIDCClients {
			copied[k] = v
		}
		s.runtimeMu.RUnlock()
		return copied, nil
	}
	s.runtimeMu.RUnlock()

	//Opportunistically garbage-collect expired idle DCR clients.
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM tenant.oidc_clients WHERE registration_source = 'dcr' AND expires_at IS NOT NULL AND expires_at <= NOW()`)

	rows, err := s.DB.QueryContext(ctx, `
		SELECT client_id, display_name, client_secret_sha256, redirect_uris_json, scopes_json,
		       service_id, public, registration_source, owner_actor_id, enabled,
		       expires_at, last_used_at, updated_by, updated_at
		FROM tenant.oidc_clients`)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()

	loaded := make(map[string]OIDCClientConfig)
	for rows.Next() {
		var clientID, displayName, secretHash, regSource, updatedBy string
		var redirectsRaw, scopesRaw []byte
		var serviceID sql.NullString
		var ownerActorID sql.NullInt64
		var isPublic, enabled bool
		var expiresAt, lastUsedAt sql.NullTime
		var updatedAt time.Time
		if scanErr := rows.Scan(
			&clientID, &displayName, &secretHash, &redirectsRaw, &scopesRaw,
			&serviceID, &isPublic, &regSource, &ownerActorID, &enabled,
			&expiresAt, &lastUsedAt, &updatedBy, &updatedAt,
		); scanErr != nil {
			return nil, persistence(scanErr)
		}
		var redirects, scopes []string
		if len(redirectsRaw) > 0 && string(redirectsRaw) != "null" {
			if err := json.Unmarshal(redirectsRaw, &redirects); err != nil {
				return nil, status.Error(codes.FailedPrecondition, "stored oidc_clients redirect_uris_json is invalid")
			}
		}
		if len(scopesRaw) > 0 && string(scopesRaw) != "null" {
			if err := json.Unmarshal(scopesRaw, &scopes); err != nil {
				return nil, status.Error(codes.FailedPrecondition, "stored oidc_clients scopes_json is invalid")
			}
		}
		en := enabled
		cfg := OIDCClientConfig{
			ClientID:           clientID,
			DisplayName:        strings.TrimSpace(displayName),
			ClientSecretSHA256: strings.ToLower(strings.TrimSpace(secretHash)),
			RedirectURIs:       redirects,
			Scopes:             scopes,
			ServiceID:          strings.TrimSpace(serviceID.String),
			Public:             isPublic,
			RegistrationSource: regSource,
			Enabled:            &en,
			ConfigSource:       "database",
			UpdatedBy:          updatedBy,
			UpdatedAt:          updatedAt.UTC(),
		}
		if cfg.DisplayName == "" {
			cfg.DisplayName = clientID
		}
		if ownerActorID.Valid && ownerActorID.Int64 > 0 {
			cfg.OwnerActorID = strconv.FormatInt(ownerActorID.Int64, 10)
		}
		if expiresAt.Valid {
			exp := expiresAt.Time.UTC()
			cfg.ExpiresAt = &exp
		}
		if lastUsedAt.Valid {
			lu := lastUsedAt.Time.UTC()
			cfg.LastUsedAt = &lu
		}
		loaded[clientID] = cfg
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}

	s.runtimeMu.Lock()
	s.cachedDBOIDCClients = make(map[string]OIDCClientConfig, len(loaded))
	for k, v := range loaded {
		s.cachedDBOIDCClients[k] = v
	}
	s.cachedDBOIDCClientAt = time.Now()
	s.runtimeMu.Unlock()
	return loaded, nil
}

func (s *Service) mergedOIDCClients(ctx context.Context, now time.Time) (map[string]OIDCClientConfig, map[string]OIDCClientConfig, error) {
	dbRows, err := s.loadDBOIDCClientRows(ctx, now)
	if err != nil {
		return nil, nil, err
	}
	var seedClients map[string]OIDCClientConfig
	if s.oidcProvider != nil {
		seedClients = s.oidcProvider.clients
	}
	all := make(map[string]OIDCClientConfig, len(seedClients)+len(dbRows))
	for id, c := range seedClients {
		cp := c
		if strings.TrimSpace(cp.DisplayName) == "" {
			cp.DisplayName = id
		}
		if cp.RegistrationSource == "" {
			cp.RegistrationSource = "operator"
		}
		if cp.Enabled == nil {
			cp.Enabled = boolPtr(true)
		}
		cp.ConfigSource = "env_seed"
		all[id] = cp
	}
	for id, c := range dbRows {
		all[id] = c
	}
	active := make(map[string]OIDCClientConfig, len(all))
	for id, c := range all {
		if clientEnabled(c, now) {
			active[id] = c
		}
	}
	return all, active, nil
}

func (s *Service) lookupActiveOIDCClient(ctx context.Context, clientID string, now time.Time) (OIDCClientConfig, bool, error) {
	id := strings.TrimSpace(clientID)
	if id == "" {
		return OIDCClientConfig{}, false, nil
	}
	_, active, err := s.mergedOIDCClients(ctx, now)
	if err != nil {
		return OIDCClientConfig{}, false, err
	}
	client, ok := active[id]
	if !ok {
		return OIDCClientConfig{}, false, nil
	}
	// If bound to a catalog service, verify the service is not disabled/tombstoned.
	if client.ServiceID != "" {
		allServices, activeServices, _, svcErr := s.mergedServiceCatalog(ctx)
		if svcErr != nil {
			return OIDCClientConfig{}, false, svcErr
		}
		if _, existsInCatalog := allServices[client.ServiceID]; existsInCatalog {
			if _, isActive := activeServices[client.ServiceID]; !isActive {
				return OIDCClientConfig{}, false, nil
			}
		}
	}
	return client, true, nil
}

func (s *Service) touchOIDCClientUsage(ctx context.Context, client OIDCClientConfig, now time.Time) {
	if client.ConfigSource != "database" {
		return
	}
	if s.DB == nil {
		s.runtimeMu.Lock()
		if s.memOIDCClientRows != nil {
			if row, ok := s.memOIDCClientRows[client.ClientID]; ok {
				lu := now.UTC()
				row.LastUsedAt = &lu
				if row.RegistrationSource == "dcr" {
					exp := now.UTC().Add(oidcDCRIdleTTL)
					row.ExpiresAt = &exp
				}
				s.memOIDCClientRows[client.ClientID] = row
			}
		}
		s.runtimeMu.Unlock()
		return
	}
	if client.RegistrationSource == "dcr" {
		_, _ = s.DB.ExecContext(ctx, `
			UPDATE tenant.oidc_clients
			SET last_used_at = $2, expires_at = $3
			WHERE client_id = $1`,
			client.ClientID, now.UTC(), now.UTC().Add(oidcDCRIdleTTL))
	} else {
		_, _ = s.DB.ExecContext(ctx, `
			UPDATE tenant.oidc_clients
			SET last_used_at = $2
			WHERE client_id = $1`,
			client.ClientID, now.UTC())
	}
}

func (s *Service) hasDCREnabledService(ctx context.Context) (bool, error) {
	_, active, _, err := s.mergedServiceCatalog(ctx)
	if err != nil {
		return false, err
	}
	for _, entry := range active {
		if entry.AllowDCR && len(entry.DCRAllowedRedirectHosts) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func oidcClientToProto(c OIDCClientConfig) *api.OIDCClientReadback {
	out := &api.OIDCClientReadback{
		ClientId:           c.ClientID,
		DisplayName:        c.DisplayName,
		RedirectUris:       slices.Clone(c.RedirectURIs),
		Scopes:             slices.Clone(c.Scopes),
		Public:             c.Public,
		RegistrationSource: c.RegistrationSource,
		Enabled:            c.Enabled == nil || *c.Enabled,
		ConfigSource:       c.ConfigSource,
		HasClientSecret:    !c.Public && c.ClientSecretSHA256 != "",
		UpdatedBy:          c.UpdatedBy,
	}
	if c.ServiceID != "" {
		out.ServiceId = proto.String(c.ServiceID)
	}
	if c.OwnerActorID != "" {
		out.OwnerActorId = proto.String(c.OwnerActorID)
	}
	if c.ExpiresAt != nil {
		out.ExpiresAt = timestamppb.New(c.ExpiresAt.UTC())
	}
	if c.LastUsedAt != nil {
		out.LastUsedAt = timestamppb.New(c.LastUsedAt.UTC())
	}
	if !c.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(c.UpdatedAt.UTC())
	}
	return out
}

// ListServiceCatalog returns runtime and seed companion service catalog entries for platform administrators.
func (s *Service) ListServiceCatalog(ctx context.Context, r *api.ListServiceCatalogRpcRequest) (*api.ServiceCatalogList, error) {
	if err := s.requirePlatformAdminCall(
		ctx,
		r.GetContext(),
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSERVICES,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		"",
	); err != nil {
		return nil, err
	}
	all, active, _, err := s.mergedServiceCatalog(ctx)
	if err != nil {
		return nil, err
	}
	source := active
	if r.GetIncludeDisabled() {
		source = all
	}
	ids := sortServiceCatalogIDs(source)
	items := make([]*api.ServiceCatalogEntryReadback, 0, len(ids))
	for _, id := range ids {
		pb, convErr := serviceCatalogEntryToProto(id, source[id])
		if convErr != nil {
			return nil, convErr
		}
		items = append(items, pb)
	}
	return &api.ServiceCatalogList{Items: items}, nil
}

// UpsertServiceCatalogEntry creates or updates a companion service catalog row in tenant.service_catalog.
func (s *Service) UpsertServiceCatalogEntry(ctx context.Context, r *api.UpsertServiceCatalogEntryRpcRequest) (*api.ServiceCatalogEntryCommand, error) {
	c := r.GetContext()
	serviceID := strings.TrimSpace(r.GetServiceId())
	body := r.GetBody()
	if serviceID == "" && body != nil {
		serviceID = strings.TrimSpace(body.GetServiceId())
	}
	if !serviceIDPattern.MatchString(serviceID) {
		if peerErr := peer(ctx, owneridentity.ConsoleBFF); peerErr != nil {
			return nil, peerErr
		}
		return nil, status.Error(codes.InvalidArgument, "a valid service_id matching ^[a-z][a-z0-9_]{1,63}$ is required")
	}
	if body != nil && strings.TrimSpace(body.GetServiceId()) != "" && strings.TrimSpace(body.GetServiceId()) != serviceID {
		if peerErr := peer(ctx, owneridentity.ConsoleBFF); peerErr != nil {
			return nil, peerErr
		}
		return nil, status.Error(codes.InvalidArgument, "body service_id must match route service_id")
	}
	if err := s.requirePlatformAdminCall(
		ctx,
		c,
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORSERVICE,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		serviceID,
	); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, status.Error(codes.InvalidArgument, "service catalog body is required")
	}
	reason := strings.TrimSpace(body.GetReason())
	if reason == "" || utf8.RuneCountInString(reason) > maxOperatorMutationReasonRunes {
		return nil, status.Error(codes.InvalidArgument, "reason must be between 1 and 200 characters")
	}
	displayName := strings.TrimSpace(body.GetDisplayName())
	if utf8.RuneCountInString(displayName) > maxRuntimeDisplayNameRune {
		return nil, status.Error(codes.InvalidArgument, "displayName must be at most 120 characters")
	}
	description := strings.TrimSpace(body.GetDescription())
	if utf8.RuneCountInString(description) > maxRuntimeDescriptionRune {
		return nil, status.Error(codes.InvalidArgument, "description must be at most 500 characters")
	}
	defaultOrigin := strings.TrimSpace(body.GetDefaultOrigin())
	_, isBuiltinCore := builtinCoreServices[serviceID]
	if defaultOrigin == "" {
		if !isBuiltinCore && body.GetEnabled() {
			return nil, status.Error(codes.InvalidArgument, "defaultOrigin must be a canonical HTTPS origin")
		}
	} else if !validCanonicalHTTPSOrigin(defaultOrigin) {
		return nil, status.Error(codes.InvalidArgument, "defaultOrigin must be a canonical HTTPS origin without path or trailing slash")
	}
	audience := strings.TrimSpace(body.GetAudience())
	if audience == "" || len(audience) > 128 {
		return nil, status.Error(codes.InvalidArgument, "audience must be between 1 and 128 characters")
	}
	admissionMode := strings.TrimSpace(body.GetAdmissionMode())
	if !validAdmissionMode(admissionMode) {
		return nil, status.Error(codes.InvalidArgument, "unsupported admissionMode")
	}
	homepageURL := strings.TrimSpace(body.GetHomepageUrl())
	if !validOptionalHTTPSURL(homepageURL) {
		return nil, status.Error(codes.InvalidArgument, "homepageUrl must be a valid HTTPS URL")
	}
	iconKey := strings.TrimSpace(body.GetIconKey())
	if len(iconKey) > 64 {
		return nil, status.Error(codes.InvalidArgument, "iconKey must be at most 64 characters")
	}
	rawHosts := body.GetDcrAllowedRedirectHosts()
	if len(rawHosts) > maxDCRRedirectHosts {
		return nil, status.Error(codes.InvalidArgument, "too many dcrAllowedRedirectHosts")
	}
	hosts := make([]string, 0, len(rawHosts))
	for _, rawHost := range rawHosts {
		if strings.TrimSpace(rawHost) == "" {
			continue
		}
		norm, ok := normalizeDCRRedirectHost(rawHost)
		if !ok {
			return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid DCR redirect host %q (wildcards and schemes are forbidden)", rawHost))
		}
		if !slices.Contains(hosts, norm) {
			hosts = append(hosts, norm)
		}
	}
	if body.GetAllowDcr() && len(hosts) == 0 {
		return nil, status.Error(codes.InvalidArgument, "allowDcr requires at least one dcrAllowedRedirectHosts hostname")
	}
	sortOrder := body.GetSortOrder()
	if sortOrder == 0 {
		sortOrder = 100
	}
	var limitsMap map[string]any
	if body.GetDefaultLimits() != nil {
		limitsMap = body.GetDefaultLimits().AsMap()
	}
	if limitsMap == nil {
		limitsMap = map[string]any{}
	}
	limitsJSON, err := json.Marshal(limitsMap)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "defaultLimits must be a valid JSON object")
	}
	hostsJSON, err := json.Marshal(hosts)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to encode dcrAllowedRedirectHosts")
	}

	canonicalBody := proto.Clone(body).(*api.UpsertServiceCatalogEntryRequest)
	canonicalBody.ServiceId = serviceID
	canonicalBody.DisplayName = displayName
	canonicalBody.Description = description
	canonicalBody.DefaultOrigin = defaultOrigin
	canonicalBody.Audience = audience
	canonicalBody.AdmissionMode = admissionMode
	canonicalBody.HomepageUrl = homepageURL
	canonicalBody.IconKey = iconKey
	canonicalBody.DcrAllowedRedirectHosts = hosts
	canonicalBody.SortOrder = sortOrder
	canonicalBody.Reason = reason
	canonicalReq := &api.UpsertServiceCatalogEntryRpcRequest{
		ServiceId: serviceID,
		Body:      canonicalBody,
	}

	if s.DB == nil {
		now := time.Now().UTC()
		en := body.GetEnabled()
		saved := enrichCatalogEntryDefaults(serviceID, ServiceCatalogEntry{
			DisplayName:             displayName,
			Description:             description,
			DefaultOrigin:           defaultOrigin,
			Audience:                audience,
			AdmissionMode:           admissionMode,
			DefaultLimits:           limitsMap,
			HomepageURL:             homepageURL,
			IconKey:                 iconKey,
			ShowInConsole:           body.GetShowInConsole(),
			AllowDCR:                body.GetAllowDcr(),
			DCRAllowedRedirectHosts: hosts,
			Enabled:                 &en,
			SortOrder:               sortOrder,
			ConfigSource:            "database",
			UpdatedBy:               c.GetActorId(),
			UpdatedAt:               now,
		}, "database")
		s.runtimeMu.Lock()
		if s.memCatalogRows == nil {
			s.memCatalogRows = make(map[string]ServiceCatalogEntry)
		}
		saved.TelemetryTokenSHA256 = s.memCatalogRows[serviceID].TelemetryTokenSHA256
		s.memCatalogRows[serviceID] = saved
		if body.GetGrantCallerAccess() && strings.TrimSpace(c.GetActorId()) != "" {
			if s.memEntitlementRows == nil {
				s.memEntitlementRows = make(map[string]MemoryOIDCEntitlement)
			}
			s.memEntitlementRows[strings.TrimSpace(c.GetActorId())+":"+serviceID] = MemoryOIDCEntitlement{
				Enabled: true,
				Role:    "admin",
			}
		}
		s.runtimeMu.Unlock()
		if body.GetGrantCallerAccess() && s.oidcProvider != nil {
			if mb, ok := s.oidcProvider.backend.(*MemoryOIDCBackend); ok {
				if callerID, parseErr := strconv.ParseInt(strings.TrimSpace(c.GetActorId()), 10, 64); parseErr == nil && callerID > 0 {
					mb.SetEntitlement(callerID, serviceID, MemoryOIDCEntitlement{Enabled: true, Role: "admin"})
				}
			}
		}
		pb, convErr := serviceCatalogEntryToProto(serviceID, saved)
		if convErr != nil {
			return nil, convErr
		}
		return &api.ServiceCatalogEntryCommand{
			OperationId: "service-catalog-" + hash(c.GetIdempotencyKey() + ":" + serviceID)[:18],
			Status:      "succeeded",
			Entry:       pb,
		}, nil
	}

	out := &api.ServiceCatalogEntryCommand{}
	err = s.command(ctx, c, "platform", "UpsertServiceCatalogEntry", canonicalReq, out, func(tx *sql.Tx) error {
		var updatedAt time.Time
		en := body.GetEnabled()
		resolvedEntry := enrichCatalogEntryDefaults(serviceID, ServiceCatalogEntry{
			DisplayName:             displayName,
			Description:             description,
			DefaultOrigin:           defaultOrigin,
			Audience:                audience,
			AdmissionMode:           admissionMode,
			DefaultLimits:           limitsMap,
			HomepageURL:             homepageURL,
			IconKey:                 iconKey,
			ShowInConsole:           body.GetShowInConsole(),
			AllowDCR:                body.GetAllowDcr(),
			DCRAllowedRedirectHosts: hosts,
			Enabled:                 &en,
			SortOrder:               sortOrder,
			ConfigSource:            "database",
			UpdatedBy:               c.GetActorId(),
		}, "database")
		if scanErr := tx.QueryRowContext(ctx, `
			INSERT INTO tenant.service_catalog(
				service_id, display_name, description, default_origin, audience, admission_mode,
				default_limits_json, homepage_url, icon_key, show_in_console, allow_dcr,
				dcr_allowed_redirect_hosts_json, enabled, sort_order, updated_by, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11,$12::jsonb,$13,$14,$15,now())
			ON CONFLICT (service_id) DO UPDATE SET
				display_name = EXCLUDED.display_name,
				description = EXCLUDED.description,
				default_origin = EXCLUDED.default_origin,
				audience = EXCLUDED.audience,
				admission_mode = EXCLUDED.admission_mode,
				default_limits_json = EXCLUDED.default_limits_json,
				homepage_url = EXCLUDED.homepage_url,
				icon_key = EXCLUDED.icon_key,
				show_in_console = EXCLUDED.show_in_console,
				allow_dcr = EXCLUDED.allow_dcr,
				dcr_allowed_redirect_hosts_json = EXCLUDED.dcr_allowed_redirect_hosts_json,
				enabled = EXCLUDED.enabled,
				sort_order = EXCLUDED.sort_order,
				updated_by = EXCLUDED.updated_by,
				updated_at = now()
			RETURNING updated_at, telemetry_token_sha256`,
			serviceID, resolvedEntry.DisplayName, resolvedEntry.Description, resolvedEntry.DefaultOrigin,
			resolvedEntry.Audience, resolvedEntry.AdmissionMode, string(limitsJSON), resolvedEntry.HomepageURL,
			resolvedEntry.IconKey, resolvedEntry.ShowInConsole, resolvedEntry.AllowDCR,
			string(hostsJSON), en, resolvedEntry.SortOrder, c.GetActorId(),
		).Scan(&updatedAt, &resolvedEntry.TelemetryTokenSHA256); scanErr != nil {
			return persistence(scanErr)
		}
		resolvedEntry.UpdatedAt = updatedAt.UTC()
		callerActorID := strings.TrimSpace(c.GetActorId())
		if body.GetGrantCallerAccess() && callerActorID != "" {
			if _, grantErr := tx.ExecContext(ctx, `
				INSERT INTO tenant.service_entitlements(
					actor_id, service_id, enabled, role, limits_json, reason, updated_by, updated_at
				) VALUES ($1, $2, true, 'admin', '{}'::jsonb, 'initial_operator_dev_grant', $1, now())
				ON CONFLICT (actor_id, service_id) DO UPDATE SET
					enabled = true,
					role = 'admin',
					expires_at = NULL,
					reason = EXCLUDED.reason,
					updated_by = EXCLUDED.updated_by,
					updated_at = now()`,
				callerActorID, serviceID,
			); grantErr != nil {
				return persistence(grantErr)
			}
			if serviceID == LinkRelayServiceID {
				if _, lrErr := tx.ExecContext(ctx, `
					INSERT INTO tenant.link_relay_entitlements(actor_id, relay_enabled, reason, updated_by, updated_at)
					VALUES ($1, true, 'initial_operator_dev_grant', $1, now())
					ON CONFLICT (actor_id) DO UPDATE SET
						relay_enabled = true,
						reason = EXCLUDED.reason,
						updated_by = EXCLUDED.updated_by,
						updated_at = now()`,
					callerActorID,
				); lrErr != nil {
					return persistence(lrErr)
				}
			}
			if grantAuditErr := s.recordAudit(ctx, tx, auditEvent{
				actorID:      callerActorID,
				action:       "account.service_entitlement.grant",
				resourceType: "account",
				resourceID:   callerActorID,
				requestID:    c.GetRequestId(),
				details: map[string]any{
					"serviceId": serviceID,
					"enabled":   true,
					"role":      "admin",
					"reason":    "initial_operator_dev_grant",
				},
				outcome: "succeeded",
			}); grantAuditErr != nil {
				return grantAuditErr
			}
		}
		if auditErr := s.recordAudit(ctx, tx, auditEvent{
			actorID:      c.GetActorId(),
			action:       "platform.service_catalog.upsert",
			resourceType: "service_catalog",
			resourceID:   serviceID,
			requestID:    c.GetRequestId(),
			details: map[string]any{
				"serviceId":               serviceID,
				"defaultOrigin":           resolvedEntry.DefaultOrigin,
				"audience":                resolvedEntry.Audience,
				"admissionMode":           resolvedEntry.AdmissionMode,
				"allowDcr":                resolvedEntry.AllowDCR,
				"dcrAllowedRedirectHosts": resolvedEntry.DCRAllowedRedirectHosts,
				"enabled":                 en,
				"grantCallerAccess":       body.GetGrantCallerAccess(),
				"reason":                  reason,
			},
			outcome: "succeeded",
		}); auditErr != nil {
			return auditErr
		}
		pb, convErr := serviceCatalogEntryToProto(serviceID, resolvedEntry)
		if convErr != nil {
			return convErr
		}
		proto.Merge(out, &api.ServiceCatalogEntryCommand{
			OperationId: "service-catalog-" + hash(c.GetIdempotencyKey() + ":" + serviceID)[:18],
			Status:      "succeeded",
			Entry:       pb,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.invalidateRuntimeConfigCache()
	return out, nil
}

// DeleteServiceCatalogEntry deletes a pure runtime service catalog entry or writes an
// enabled=false tombstone when overriding an env-seeded or builtin core service.
func (s *Service) DeleteServiceCatalogEntry(ctx context.Context, r *api.DeleteServiceCatalogEntryRpcRequest) (*api.DeleteServiceCatalogEntryCommand, error) {
	c := r.GetContext()
	serviceID := strings.TrimSpace(r.GetServiceId())
	if !serviceIDPattern.MatchString(serviceID) {
		if peerErr := peer(ctx, owneridentity.ConsoleBFF); peerErr != nil {
			return nil, peerErr
		}
		return nil, status.Error(codes.InvalidArgument, "a valid service_id is required")
	}
	if err := s.requirePlatformAdminCall(
		ctx,
		c,
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATORSERVICE,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		serviceID,
	); err != nil {
		return nil, err
	}
	reason := "operator deleted service catalog entry"
	if r.GetBody() != nil && strings.TrimSpace(r.GetBody().GetReason()) != "" {
		reason = strings.TrimSpace(r.GetBody().GetReason())
	}
	if utf8.RuneCountInString(reason) > maxOperatorMutationReasonRunes {
		return nil, status.Error(codes.InvalidArgument, "reason must be at most 200 characters")
	}

	all, _, _, err := s.mergedServiceCatalog(ctx)
	if err != nil {
		return nil, err
	}
	existing, exists := all[serviceID]
	if !exists {
		return nil, status.Error(codes.NotFound, "companion service not found")
	}
	_, inEnvSeed := s.serviceCatalog[serviceID]
	_, inCore := builtinCoreServices[serviceID]
	needsTombstone := inEnvSeed || inCore

	canonicalReq := &api.DeleteServiceCatalogEntryRpcRequest{
		ServiceId: serviceID,
		Body:      &api.DeleteServiceCatalogEntryRequest{Reason: reason},
	}

	if s.DB == nil {
		s.runtimeMu.Lock()
		if s.memCatalogRows == nil {
			s.memCatalogRows = make(map[string]ServiceCatalogEntry)
		}
		if needsTombstone {
			tomb := existing
			tomb.Enabled = boolPtr(false)
			tomb.ConfigSource = "database"
			tomb.UpdatedBy = c.GetActorId()
			tomb.UpdatedAt = time.Now().UTC()
			s.memCatalogRows[serviceID] = tomb
		} else {
			delete(s.memCatalogRows, serviceID)
		}
		s.runtimeMu.Unlock()
		return &api.DeleteServiceCatalogEntryCommand{
			OperationId: "service-catalog-del-" + hash(c.GetIdempotencyKey() + ":" + serviceID)[:18],
			ServiceId:   serviceID,
			Status:      "succeeded",
			Deleted:     !needsTombstone,
			Tombstoned:  needsTombstone,
		}, nil
	}

	out := &api.DeleteServiceCatalogEntryCommand{}
	err = s.command(ctx, c, "platform", "DeleteServiceCatalogEntry", canonicalReq, out, func(tx *sql.Tx) error {
		if needsTombstone {
			limitsJSON, _ := json.Marshal(existing.DefaultLimits)
			if len(limitsJSON) == 0 || string(limitsJSON) == "null" {
				limitsJSON = []byte("{}")
			}
			hostsJSON, _ := json.Marshal(existing.DCRAllowedRedirectHosts)
			if len(hostsJSON) == 0 || string(hostsJSON) == "null" {
				hostsJSON = []byte("[]")
			}
			if _, execErr := tx.ExecContext(ctx, `
				INSERT INTO tenant.service_catalog(
					service_id, display_name, description, default_origin, audience, admission_mode,
					default_limits_json, homepage_url, icon_key, show_in_console, allow_dcr,
					dcr_allowed_redirect_hosts_json, enabled, sort_order, updated_by, updated_at
				) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11,$12::jsonb,false,$13,$14,now())
				ON CONFLICT (service_id) DO UPDATE SET
					enabled = false,
					updated_by = EXCLUDED.updated_by,
					updated_at = now()`,
				serviceID, existing.DisplayName, existing.Description, existing.DefaultOrigin,
				existing.Audience, existing.AdmissionMode, string(limitsJSON), existing.HomepageURL,
				existing.IconKey, existing.ShowInConsole, existing.AllowDCR, string(hostsJSON),
				existing.SortOrder, c.GetActorId(),
			); execErr != nil {
				return persistence(execErr)
			}
		} else {
			res, execErr := tx.ExecContext(ctx, `DELETE FROM tenant.service_catalog WHERE service_id = $1`, serviceID)
			if execErr != nil {
				return persistence(execErr)
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				return rejected(status.Error(codes.NotFound, "companion service not found"))
			}
		}
		if auditErr := s.recordAudit(ctx, tx, auditEvent{
			actorID:      c.GetActorId(),
			action:       "platform.service_catalog.delete",
			resourceType: "service_catalog",
			resourceID:   serviceID,
			requestID:    c.GetRequestId(),
			details: map[string]any{
				"serviceId":  serviceID,
				"deleted":    !needsTombstone,
				"tombstoned": needsTombstone,
				"reason":     reason,
			},
			outcome: "succeeded",
		}); auditErr != nil {
			return auditErr
		}
		proto.Merge(out, &api.DeleteServiceCatalogEntryCommand{
			OperationId: "service-catalog-del-" + hash(c.GetIdempotencyKey() + ":" + serviceID)[:18],
			ServiceId:   serviceID,
			Status:      "succeeded",
			Deleted:     !needsTombstone,
			Tombstoned:  needsTombstone,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.invalidateRuntimeConfigCache()
	return out, nil
}

// ListOIDCClients lists merged runtime and seed OIDC / OAuth 2.1 clients for platform administrators.
func (s *Service) ListOIDCClients(ctx context.Context, r *api.ListOIDCClientsRpcRequest) (*api.OIDCClientList, error) {
	if err := s.requirePlatformAdminCall(
		ctx,
		r.GetContext(),
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATOROIDCCLIENTS,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		"",
	); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	all, active, err := s.mergedOIDCClients(ctx, now)
	if err != nil {
		return nil, err
	}
	source := active
	if r.GetIncludeDisabled() {
		source = all
	}
	filterService := strings.TrimSpace(r.GetServiceId())
	filterSource := strings.TrimSpace(r.GetRegistrationSource())
	ids := make([]string, 0, len(source))
	for id, item := range source {
		if filterService != "" && item.ServiceID != filterService {
			continue
		}
		if filterSource != "" && item.RegistrationSource != filterSource {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := make([]*api.OIDCClientReadback, 0, len(ids))
	for _, id := range ids {
		items = append(items, oidcClientToProto(source[id]))
	}
	return &api.OIDCClientList{Items: items}, nil
}

// UpsertOIDCClient creates or updates an OIDC / OAuth 2.1 client in tenant.oidc_clients.
// When creating a confidential client without an explicit secret, a 32-byte random secret
// is minted, persisted only as SHA-256 hex, and returned once in issued_client_secret.
func (s *Service) UpsertOIDCClient(ctx context.Context, r *api.UpsertOIDCClientRpcRequest) (*api.UpsertOIDCClientCommand, error) {
	c := r.GetContext()
	body := r.GetBody()
	clientID := strings.TrimSpace(r.GetClientId())
	if clientID == "" && body != nil {
		clientID = strings.TrimSpace(body.GetClientId())
	}
	if clientID == "" {
		generatedTok, genErr := randomURLToken(16)
		if genErr != nil {
			return nil, status.Error(codes.Internal, "failed to generate client_id")
		}
		clientID = "opl_client_" + generatedTok
	}
	if !oidcClientIDPattern.MatchString(clientID) {
		if peerErr := peer(ctx, owneridentity.ConsoleBFF); peerErr != nil {
			return nil, peerErr
		}
		return nil, status.Error(codes.InvalidArgument, "client_id must be 2..128 URL-safe characters")
	}
	if body != nil && strings.TrimSpace(body.GetClientId()) != "" && strings.TrimSpace(body.GetClientId()) != clientID {
		if peerErr := peer(ctx, owneridentity.ConsoleBFF); peerErr != nil {
			return nil, peerErr
		}
		return nil, status.Error(codes.InvalidArgument, "body client_id must match route client_id")
	}
	if err := s.requirePlatformAdminCall(
		ctx,
		c,
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATOROIDCCLIENT,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		clientID,
	); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, status.Error(codes.InvalidArgument, "OIDC client body is required")
	}
	reason := strings.TrimSpace(body.GetReason())
	if reason == "" || utf8.RuneCountInString(reason) > maxOperatorMutationReasonRunes {
		return nil, status.Error(codes.InvalidArgument, "reason must be between 1 and 200 characters")
	}
	displayName := strings.TrimSpace(body.GetDisplayName())
	if displayName == "" {
		displayName = clientID
	}
	if utf8.RuneCountInString(displayName) > maxRuntimeDisplayNameRune {
		return nil, status.Error(codes.InvalidArgument, "displayName must be at most 120 characters")
	}
	if len(body.GetRedirectUris()) == 0 || len(body.GetRedirectUris()) > 32 {
		return nil, status.Error(codes.InvalidArgument, "between 1 and 32 redirectUris are required")
	}
	redirects := make([]string, 0, len(body.GetRedirectUris()))
	for _, rawURI := range body.GetRedirectUris() {
		trimmedURI := strings.TrimSpace(rawURI)
		if !validOIDCRedirectURIForClient(trimmedURI, body.GetPublic()) {
			return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid redirectUri %q", rawURI))
		}
		if !slices.Contains(redirects, trimmedURI) {
			redirects = append(redirects, trimmedURI)
		}
	}
	scopes := make([]string, 0, len(body.GetScopes()))
	for _, rawScope := range body.GetScopes() {
		sc := strings.TrimSpace(rawScope)
		if sc == "" {
			continue
		}
		if !oidcScopeTokenRegex.MatchString(sc) {
			return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid scope %q", sc))
		}
		if !slices.Contains(scopes, sc) {
			scopes = append(scopes, sc)
		}
	}
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email", "offline_access"}
	}
	serviceID := strings.TrimSpace(body.GetServiceId())
	if serviceID != "" {
		if !serviceIDPattern.MatchString(serviceID) {
			return nil, status.Error(codes.InvalidArgument, "invalid serviceId")
		}
		allCatalog, _, _, catErr := s.mergedServiceCatalog(ctx)
		if catErr != nil {
			return nil, catErr
		}
		if _, exists := allCatalog[serviceID]; !exists {
			return nil, status.Error(codes.NotFound, "referenced serviceId does not exist in service catalog")
		}
	}
	if body.GetClearExpiresAt() && body.GetExpiresAt() != nil {
		return nil, status.Error(codes.InvalidArgument, "cannot set and clear expiresAt simultaneously")
	}
	if body.GetExpiresAt() != nil && !body.GetExpiresAt().IsValid() {
		return nil, status.Error(codes.InvalidArgument, "invalid expiresAt timestamp")
	}

	now := time.Now().UTC()
	allClients, _, err := s.mergedOIDCClients(ctx, now)
	if err != nil {
		return nil, err
	}
	existing, hasExisting := allClients[clientID]

	isPublic := body.GetPublic()
	enabled := body.GetEnabled()
	var issuedSecret string
	secretHash := ""
	if !isPublic {
		if body.ClientSecret != nil && strings.TrimSpace(body.GetClientSecret()) != "" {
			rawSecret := strings.TrimSpace(body.GetClientSecret())
			if len(rawSecret) < 16 || len(rawSecret) > 256 {
				return nil, status.Error(codes.InvalidArgument, "clientSecret must be between 16 and 256 characters")
			}
			secretHash = hash(rawSecret)
			issuedSecret = rawSecret
		} else if hasExisting && existing.ClientSecretSHA256 != "" {
			secretHash = existing.ClientSecretSHA256
		} else {
			genSecret, genErr := randomURLToken(32)
			if genErr != nil {
				return nil, status.Error(codes.Internal, "failed to generate client secret")
			}
			issuedSecret = "opl_cs_" + genSecret
			secretHash = hash(issuedSecret)
		}
	}

	var nextExpires *time.Time
	if !body.GetClearExpiresAt() {
		if body.GetExpiresAt() != nil {
			exp := body.GetExpiresAt().AsTime().UTC()
			nextExpires = &exp
		} else if hasExisting && existing.ExpiresAt != nil {
			exp := existing.ExpiresAt.UTC()
			nextExpires = &exp
		}
	}
	regSource := "operator"
	if hasExisting && existing.RegistrationSource != "" {
		regSource = existing.RegistrationSource
	}

	redirectsJSON, _ := json.Marshal(redirects)
	scopesJSON, _ := json.Marshal(scopes)

	// Scrub plaintext client_secret from idempotency request record!
	redactedBody := proto.Clone(body).(*api.UpsertOIDCClientRequest)
	redactedBody.ClientId = clientID
	redactedBody.DisplayName = displayName
	redactedBody.RedirectUris = redirects
	redactedBody.Scopes = scopes
	redactedBody.ClientSecret = nil
	redactedBody.Reason = reason
	canonicalReq := &api.UpsertOIDCClientRpcRequest{
		ClientId: clientID,
		Body:     redactedBody,
	}

	if s.DB == nil {
		saved := OIDCClientConfig{
			ClientID:           clientID,
			DisplayName:        displayName,
			ClientSecretSHA256: secretHash,
			RedirectURIs:       redirects,
			Scopes:             scopes,
			ServiceID:          serviceID,
			Public:             isPublic,
			RegistrationSource: regSource,
			Enabled:            &enabled,
			ConfigSource:       "database",
			ExpiresAt:          nextExpires,
			UpdatedBy:          c.GetActorId(),
			UpdatedAt:          now,
		}
		if hasExisting {
			saved.LastUsedAt = existing.LastUsedAt
			saved.OwnerActorID = existing.OwnerActorID
		}
		s.runtimeMu.Lock()
		if s.memOIDCClientRows == nil {
			s.memOIDCClientRows = make(map[string]OIDCClientConfig)
		}
		s.memOIDCClientRows[clientID] = saved
		s.runtimeMu.Unlock()
		cmd := &api.UpsertOIDCClientCommand{
			OperationId: "oidc-client-" + hash(c.GetIdempotencyKey() + ":" + clientID)[:18],
			Status:      "succeeded",
			Client:      oidcClientToProto(saved),
		}
		if issuedSecret != "" {
			cmd.IssuedClientSecret = proto.String(issuedSecret)
		}
		return cmd, nil
	}

	// Note: Do not persist plaintext issued_client_secret inside idempotency_records JSON!
	persistedOut := &api.UpsertOIDCClientCommand{}
	err = s.command(ctx, c, "platform", "UpsertOIDCClient", canonicalReq, persistedOut, func(tx *sql.Tx) error {
		var svcNull sql.NullString
		if serviceID != "" {
			svcNull = sql.NullString{String: serviceID, Valid: true}
		}
		var expNull sql.NullTime
		if nextExpires != nil {
			expNull = sql.NullTime{Time: *nextExpires, Valid: true}
		}
		var updatedAt time.Time
		var lastUsedNull sql.NullTime
		var ownerActorNull sql.NullInt64
		if scanErr := tx.QueryRowContext(ctx, `
			INSERT INTO tenant.oidc_clients(
				client_id, display_name, client_secret_sha256, redirect_uris_json, scopes_json,
				service_id, public, registration_source, enabled, expires_at, updated_by, updated_at
			) VALUES ($1,$2,$3,$4::jsonb,$5::jsonb,$6,$7,$8,$9,$10,$11,now())
			ON CONFLICT (client_id) DO UPDATE SET
				display_name = EXCLUDED.display_name,
				client_secret_sha256 = EXCLUDED.client_secret_sha256,
				redirect_uris_json = EXCLUDED.redirect_uris_json,
				scopes_json = EXCLUDED.scopes_json,
				service_id = EXCLUDED.service_id,
				public = EXCLUDED.public,
				enabled = EXCLUDED.enabled,
				expires_at = EXCLUDED.expires_at,
				updated_by = EXCLUDED.updated_by,
				updated_at = now()
			RETURNING updated_at, last_used_at, owner_actor_id`,
			clientID, displayName, secretHash, string(redirectsJSON), string(scopesJSON),
			svcNull, isPublic, regSource, enabled, expNull, c.GetActorId(),
		).Scan(&updatedAt, &lastUsedNull, &ownerActorNull); scanErr != nil {
			return persistence(scanErr)
		}
		saved := OIDCClientConfig{
			ClientID:           clientID,
			DisplayName:        displayName,
			ClientSecretSHA256: secretHash,
			RedirectURIs:       redirects,
			Scopes:             scopes,
			ServiceID:          serviceID,
			Public:             isPublic,
			RegistrationSource: regSource,
			Enabled:            &enabled,
			ConfigSource:       "database",
			ExpiresAt:          nextExpires,
			UpdatedBy:          c.GetActorId(),
			UpdatedAt:          updatedAt.UTC(),
		}
		if lastUsedNull.Valid {
			lu := lastUsedNull.Time.UTC()
			saved.LastUsedAt = &lu
		}
		if ownerActorNull.Valid && ownerActorNull.Int64 > 0 {
			saved.OwnerActorID = strconv.FormatInt(ownerActorNull.Int64, 10)
		}
		if auditErr := s.recordAudit(ctx, tx, auditEvent{
			actorID:      c.GetActorId(),
			action:       "platform.oidc_client.upsert",
			resourceType: "oidc_client",
			resourceID:   clientID,
			requestID:    c.GetRequestId(),
			details: map[string]any{
				"clientId":     clientID,
				"serviceId":    serviceID,
				"public":       isPublic,
				"enabled":      enabled,
				"redirectUris": redirects,
				"scopes":       scopes,
				"secretIssued": issuedSecret != "",
				"reason":       reason,
			},
			outcome: "succeeded",
		}); auditErr != nil {
			return auditErr
		}
		proto.Merge(persistedOut, &api.UpsertOIDCClientCommand{
			OperationId: "oidc-client-" + hash(c.GetIdempotencyKey() + ":" + clientID)[:18],
			Status:      "succeeded",
			Client:      oidcClientToProto(saved),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.invalidateRuntimeConfigCache()
	out := proto.Clone(persistedOut).(*api.UpsertOIDCClientCommand)
	if issuedSecret != "" {
		out.IssuedClientSecret = proto.String(issuedSecret)
	}
	return out, nil
}

// RotateOIDCClientSecret generates a fresh 32-byte random secret for a confidential OIDC client,
// stores only its SHA-256 digest in tenant.oidc_clients, and returns the plaintext once.
func (s *Service) RotateOIDCClientSecret(ctx context.Context, r *api.RotateOIDCClientSecretRpcRequest) (*api.UpsertOIDCClientCommand, error) {
	c := r.GetContext()
	clientID := strings.TrimSpace(r.GetClientId())
	if !oidcClientIDPattern.MatchString(clientID) {
		if peerErr := peer(ctx, owneridentity.ConsoleBFF); peerErr != nil {
			return nil, peerErr
		}
		return nil, status.Error(codes.InvalidArgument, "a valid client_id is required")
	}
	if err := s.requirePlatformAdminCall(
		ctx,
		c,
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROTATEOPERATOROIDCCLIENTSECRET,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		clientID,
	); err != nil {
		return nil, err
	}
	reason := "operator rotated OIDC client secret"
	if r.GetBody() != nil && strings.TrimSpace(r.GetBody().GetReason()) != "" {
		reason = strings.TrimSpace(r.GetBody().GetReason())
	}
	if utf8.RuneCountInString(reason) > maxOperatorMutationReasonRunes {
		return nil, status.Error(codes.InvalidArgument, "reason must be at most 200 characters")
	}
	now := time.Now().UTC()
	allClients, _, err := s.mergedOIDCClients(ctx, now)
	if err != nil {
		return nil, err
	}
	existing, exists := allClients[clientID]
	if !exists {
		return nil, status.Error(codes.NotFound, "OIDC client not found")
	}
	if existing.Public {
		return nil, status.Error(codes.FailedPrecondition, "cannot rotate client secret for a public PKCE OIDC client")
	}
	genSecret, genErr := randomURLToken(32)
	if genErr != nil {
		return nil, status.Error(codes.Internal, "failed to generate client secret")
	}
	issuedSecret := "opl_cs_" + genSecret
	secretHash := hash(issuedSecret)

	canonicalReq := &api.RotateOIDCClientSecretRpcRequest{
		ClientId: clientID,
		Body:     &api.RotateOIDCClientSecretRequest{Reason: reason},
	}

	if s.DB == nil {
		updated := existing
		updated.ClientSecretSHA256 = secretHash
		updated.ConfigSource = "database"
		updated.UpdatedBy = c.GetActorId()
		updated.UpdatedAt = now
		s.runtimeMu.Lock()
		if s.memOIDCClientRows == nil {
			s.memOIDCClientRows = make(map[string]OIDCClientConfig)
		}
		s.memOIDCClientRows[clientID] = updated
		s.runtimeMu.Unlock()
		return &api.UpsertOIDCClientCommand{
			OperationId:        "oidc-secret-rot-" + hash(c.GetIdempotencyKey() + ":" + clientID)[:18],
			Status:             "succeeded",
			Client:             oidcClientToProto(updated),
			IssuedClientSecret: proto.String(issuedSecret),
		}, nil
	}

	persistedOut := &api.UpsertOIDCClientCommand{}
	rotatedFresh := false
	err = s.command(ctx, c, "platform", "RotateOIDCClientSecret", canonicalReq, persistedOut, func(tx *sql.Tx) error {
		rotatedFresh = true
		redirectsJSON, _ := json.Marshal(existing.RedirectURIs)
		scopesJSON, _ := json.Marshal(existing.Scopes)
		var svcNull sql.NullString
		if existing.ServiceID != "" {
			svcNull = sql.NullString{String: existing.ServiceID, Valid: true}
		}
		var expNull sql.NullTime
		if existing.ExpiresAt != nil {
			expNull = sql.NullTime{Time: existing.ExpiresAt.UTC(), Valid: true}
		}
		en := existing.Enabled == nil || *existing.Enabled
		var updatedAt time.Time
		if scanErr := tx.QueryRowContext(ctx, `
			INSERT INTO tenant.oidc_clients(
				client_id, display_name, client_secret_sha256, redirect_uris_json, scopes_json,
				service_id, public, registration_source, enabled, expires_at, updated_by, updated_at
			) VALUES ($1,$2,$3,$4::jsonb,$5::jsonb,$6,false,$7,$8,$9,$10,now())
			ON CONFLICT (client_id) DO UPDATE SET
				client_secret_sha256 = EXCLUDED.client_secret_sha256,
				updated_by = EXCLUDED.updated_by,
				updated_at = now()
			RETURNING updated_at`,
			clientID, existing.DisplayName, secretHash, string(redirectsJSON), string(scopesJSON),
			svcNull, existing.RegistrationSource, en, expNull, c.GetActorId(),
		).Scan(&updatedAt); scanErr != nil {
			return persistence(scanErr)
		}
		updated := existing
		updated.ClientSecretSHA256 = secretHash
		updated.ConfigSource = "database"
		updated.UpdatedBy = c.GetActorId()
		updated.UpdatedAt = updatedAt.UTC()
		if auditErr := s.recordAudit(ctx, tx, auditEvent{
			actorID:      c.GetActorId(),
			action:       "platform.oidc_client.rotate_secret",
			resourceType: "oidc_client",
			resourceID:   clientID,
			requestID:    c.GetRequestId(),
			details: map[string]any{
				"clientId": clientID,
				"reason":   reason,
			},
			outcome: "succeeded",
		}); auditErr != nil {
			return auditErr
		}
		proto.Merge(persistedOut, &api.UpsertOIDCClientCommand{
			OperationId: "oidc-secret-rot-" + hash(c.GetIdempotencyKey() + ":" + clientID)[:18],
			Status:      "succeeded",
			Client:      oidcClientToProto(updated),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.invalidateRuntimeConfigCache()
	out := proto.Clone(persistedOut).(*api.UpsertOIDCClientCommand)
	if rotatedFresh {
		out.IssuedClientSecret = proto.String(issuedSecret)
	}
	return out, nil
}

// DeleteOIDCClient deletes a runtime OIDC client or writes an enabled=false tombstone
// when overriding a startup OPL_OIDC_CLIENTS_JSON seed.
func (s *Service) DeleteOIDCClient(ctx context.Context, r *api.DeleteOIDCClientRpcRequest) (*api.DeleteOIDCClientCommand, error) {
	c := r.GetContext()
	clientID := strings.TrimSpace(r.GetClientId())
	if !oidcClientIDPattern.MatchString(clientID) {
		if peerErr := peer(ctx, owneridentity.ConsoleBFF); peerErr != nil {
			return nil, peerErr
		}
		return nil, status.Error(codes.InvalidArgument, "a valid client_id is required")
	}
	if err := s.requirePlatformAdminCall(
		ctx,
		c,
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATOROIDCCLIENT,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		clientID,
	); err != nil {
		return nil, err
	}
	reason := "operator deleted OIDC client"
	if r.GetBody() != nil && strings.TrimSpace(r.GetBody().GetReason()) != "" {
		reason = strings.TrimSpace(r.GetBody().GetReason())
	}
	if utf8.RuneCountInString(reason) > maxOperatorMutationReasonRunes {
		return nil, status.Error(codes.InvalidArgument, "reason must be at most 200 characters")
	}

	now := time.Now().UTC()
	allClients, _, err := s.mergedOIDCClients(ctx, now)
	if err != nil {
		return nil, err
	}
	existing, exists := allClients[clientID]
	if !exists {
		return nil, status.Error(codes.NotFound, "OIDC client not found")
	}
	needsTombstone := false
	if s.oidcProvider != nil {
		_, needsTombstone = s.oidcProvider.clients[clientID]
	}

	canonicalReq := &api.DeleteOIDCClientRpcRequest{
		ClientId: clientID,
		Body:     &api.DeleteOIDCClientRequest{Reason: reason},
	}

	if s.DB == nil {
		s.runtimeMu.Lock()
		if s.memOIDCClientRows == nil {
			s.memOIDCClientRows = make(map[string]OIDCClientConfig)
		}
		if needsTombstone {
			tomb := existing
			tomb.Enabled = boolPtr(false)
			tomb.ConfigSource = "database"
			tomb.UpdatedBy = c.GetActorId()
			tomb.UpdatedAt = now
			s.memOIDCClientRows[clientID] = tomb
		} else {
			delete(s.memOIDCClientRows, clientID)
		}
		s.runtimeMu.Unlock()
		return &api.DeleteOIDCClientCommand{
			OperationId: "oidc-client-del-" + hash(c.GetIdempotencyKey() + ":" + clientID)[:18],
			ClientId:    clientID,
			Status:      "succeeded",
			Deleted:     !needsTombstone,
			Tombstoned:  needsTombstone,
		}, nil
	}

	out := &api.DeleteOIDCClientCommand{}
	err = s.command(ctx, c, "platform", "DeleteOIDCClient", canonicalReq, out, func(tx *sql.Tx) error {
		if needsTombstone {
			redirectsJSON, _ := json.Marshal(existing.RedirectURIs)
			scopesJSON, _ := json.Marshal(existing.Scopes)
			var svcNull sql.NullString
			if existing.ServiceID != "" {
				svcNull = sql.NullString{String: existing.ServiceID, Valid: true}
			}
			if _, execErr := tx.ExecContext(ctx, `
				INSERT INTO tenant.oidc_clients(
					client_id, display_name, client_secret_sha256, redirect_uris_json, scopes_json,
					service_id, public, registration_source, enabled, updated_by, updated_at
				) VALUES ($1,$2,$3,$4::jsonb,$5::jsonb,$6,$7,$8,false,$9,now())
				ON CONFLICT (client_id) DO UPDATE SET
					enabled = false,
					updated_by = EXCLUDED.updated_by,
					updated_at = now()`,
				clientID, existing.DisplayName, existing.ClientSecretSHA256, string(redirectsJSON),
				string(scopesJSON), svcNull, existing.Public, existing.RegistrationSource, c.GetActorId(),
			); execErr != nil {
				return persistence(execErr)
			}
		} else {
			res, execErr := tx.ExecContext(ctx, `DELETE FROM tenant.oidc_clients WHERE client_id = $1`, clientID)
			if execErr != nil {
				return persistence(execErr)
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				return rejected(status.Error(codes.NotFound, "OIDC client not found"))
			}
		}
		if auditErr := s.recordAudit(ctx, tx, auditEvent{
			actorID:      c.GetActorId(),
			action:       "platform.oidc_client.delete",
			resourceType: "oidc_client",
			resourceID:   clientID,
			requestID:    c.GetRequestId(),
			details: map[string]any{
				"clientId":   clientID,
				"deleted":    !needsTombstone,
				"tombstoned": needsTombstone,
				"reason":     reason,
			},
			outcome: "succeeded",
		}); auditErr != nil {
			return auditErr
		}
		proto.Merge(out, &api.DeleteOIDCClientCommand{
			OperationId: "oidc-client-del-" + hash(c.GetIdempotencyKey() + ":" + clientID)[:18],
			ClientId:    clientID,
			Status:      "succeeded",
			Deleted:     !needsTombstone,
			Tombstoned:  needsTombstone,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.invalidateRuntimeConfigCache()
	return out, nil
}

func resolveDCRTargetService(
	r *api.RegisterOIDCClientRpcRequest,
	active map[string]ServiceCatalogEntry,
	redirectHosts []string,
) (string, ServiceCatalogEntry, error) {
	explicitID := strings.TrimSpace(r.GetServiceId())
	if explicitID != "" {
		if !serviceIDPattern.MatchString(explicitID) {
			return "", ServiceCatalogEntry{}, status.Error(codes.InvalidArgument, "invalid_client_metadata: invalid service_id")
		}
		entry, ok := active[explicitID]
		if !ok || !entry.AllowDCR || len(entry.DCRAllowedRedirectHosts) == 0 {
			return "", ServiceCatalogEntry{}, status.Error(codes.InvalidArgument, "invalid_client_metadata: dynamic client registration is not enabled for the requested service")
		}
		return explicitID, entry, nil
	}

	// Check RFC 8707 resource URL / audience binding if provided.
	if resource := strings.TrimSpace(r.GetResource()); resource != "" {
		trimmedRes := strings.TrimRight(resource, "/")
		var matchedIDs []string
		for id, entry := range active {
			if !entry.AllowDCR || len(entry.DCRAllowedRedirectHosts) == 0 {
				continue
			}
			if entry.Audience == resource || (entry.DefaultOrigin != "" && (trimmedRes == entry.DefaultOrigin || strings.HasPrefix(trimmedRes, entry.DefaultOrigin+"/"))) {
				matchedIDs = append(matchedIDs, id)
			}
		}
		if len(matchedIDs) == 1 {
			id := matchedIDs[0]
			return id, active[id], nil
		}
		return "", ServiceCatalogEntry{}, status.Error(codes.InvalidArgument, "invalid_client_metadata: resource does not match an enabled DCR service")
	}

	// Check scope tokens for service:<service_id> or <service_id>.
	for _, token := range strings.Fields(r.GetScope()) {
		candidate := strings.TrimPrefix(token, "service:")
		if entry, ok := active[candidate]; ok && entry.AllowDCR && len(entry.DCRAllowedRedirectHosts) > 0 {
			return candidate, entry, nil
		}
	}

	// Match unique DCR-enabled service whose dcr_allowed_redirect_hosts covers all requested redirect_uri hosts.
	var hostMatched []string
	for id, entry := range active {
		if !entry.AllowDCR || len(entry.DCRAllowedRedirectHosts) == 0 {
			continue
		}
		coversAll := true
		for _, h := range redirectHosts {
			if !slices.Contains(entry.DCRAllowedRedirectHosts, h) {
				coversAll = false
				break
			}
		}
		if coversAll {
			hostMatched = append(hostMatched, id)
		}
	}
	sort.Strings(hostMatched)
	if len(hostMatched) == 1 {
		id := hostMatched[0]
		return id, active[id], nil
	}
	if len(hostMatched) > 1 {
		return "", ServiceCatalogEntry{}, status.Error(codes.InvalidArgument, "invalid_client_metadata: multiple DCR services match redirect_uris; specify service_id or resource")
	}
	return "", ServiceCatalogEntry{}, status.Error(codes.InvalidArgument, "invalid_redirect_uri: redirect_uris host is not permitted for dynamic client registration")
}

// RegisterOIDCClient implements controlled RFC 7591 Dynamic Client Registration
// restricted to public PKCE S256 clients and per-service redirect host allowlists.
func (s *Service) RegisterOIDCClient(ctx context.Context, r *api.RegisterOIDCClientRpcRequest) (*api.RegisterOIDCClientResponse, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "oidc_provider"); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "oidc_dynamic_registration"); err != nil {
		return nil, err
	}
	if s.oidcProvider == nil {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	if r == nil || len(r.GetRedirectUris()) == 0 || len(r.GetRedirectUris()) > maxDCRRedirectURIs {
		return nil, status.Error(codes.InvalidArgument, "invalid_redirect_uri: between 1 and 16 redirect_uris are required")
	}
	redirects := make([]string, 0, len(r.GetRedirectUris()))
	redirectHosts := make([]string, 0, len(r.GetRedirectUris()))
	for _, rawURI := range r.GetRedirectUris() {
		if !validOIDCRedirectURI(rawURI) {
			return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid_redirect_uri: %q must be a canonical HTTPS URI or loopback HTTP URI without wildcards or fragments", rawURI))
		}
		parsed, err := url.Parse(rawURI)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, "invalid_redirect_uri: malformed redirect_uri")
		}
		host := strings.ToLower(parsed.Hostname())
		if !slices.Contains(redirects, rawURI) {
			redirects = append(redirects, rawURI)
		}
		if !slices.Contains(redirectHosts, host) {
			redirectHosts = append(redirectHosts, host)
		}
	}

	authMethod := strings.TrimSpace(r.GetTokenEndpointAuthMethod())
	if authMethod == "" {
		authMethod = "none"
	}
	if authMethod != "none" {
		return nil, status.Error(codes.InvalidArgument, "invalid_client_metadata: token_endpoint_auth_method must be none (public PKCE S256 only)")
	}

	grantTypes := make([]string, 0, 2)
	if len(r.GetGrantTypes()) == 0 {
		grantTypes = []string{"authorization_code", "refresh_token"}
	} else {
		for _, gt := range r.GetGrantTypes() {
			trimmed := strings.TrimSpace(gt)
			if trimmed != "authorization_code" && trimmed != "refresh_token" {
				return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid_client_metadata: unsupported grant_type %q", gt))
			}
			if !slices.Contains(grantTypes, trimmed) {
				grantTypes = append(grantTypes, trimmed)
			}
		}
		if !slices.Contains(grantTypes, "authorization_code") {
			return nil, status.Error(codes.InvalidArgument, "invalid_client_metadata: grant_types must include authorization_code")
		}
	}

	responseTypes := make([]string, 0, 1)
	if len(r.GetResponseTypes()) == 0 {
		responseTypes = []string{"code"}
	} else {
		for _, rt := range r.GetResponseTypes() {
			trimmed := strings.TrimSpace(rt)
			if trimmed != "code" {
				return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid_client_metadata: unsupported response_type %q", rt))
			}
			if !slices.Contains(responseTypes, trimmed) {
				responseTypes = append(responseTypes, trimmed)
			}
		}
	}

	clientName := strings.TrimSpace(r.GetClientName())
	if utf8.RuneCountInString(clientName) > maxRuntimeDisplayNameRune {
		return nil, status.Error(codes.InvalidArgument, "invalid_client_metadata: client_name exceeds 120 characters")
	}
	if clientURI := strings.TrimSpace(r.GetClientUri()); clientURI != "" && !validOptionalHTTPSURL(clientURI) {
		return nil, status.Error(codes.InvalidArgument, "invalid_client_metadata: client_uri must be a valid HTTPS URL")
	}

	_, activeCatalog, _, err := s.mergedServiceCatalog(ctx)
	if err != nil {
		return nil, err
	}
	serviceID, entry, err := resolveDCRTargetService(r, activeCatalog, redirectHosts)
	if err != nil {
		return nil, err
	}
	for _, host := range redirectHosts {
		if !slices.Contains(entry.DCRAllowedRedirectHosts, host) {
			return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid_redirect_uri: redirect host %q is not allowlisted for service %q", host, serviceID))
		}
	}

	allowedDCRScopes := []string{"openid", "profile", "email", "offline_access"}
	var scopes []string
	if strings.TrimSpace(r.GetScope()) == "" {
		if slices.Contains(grantTypes, "refresh_token") {
			scopes = []string{"openid", "profile", "email", "offline_access"}
		} else {
			scopes = []string{"openid", "profile", "email"}
		}
	} else {
		fields := strings.Fields(r.GetScope())
		if len(fields) > maxDCRScopes {
			return nil, status.Error(codes.InvalidArgument, "invalid_client_metadata: too many requested scopes")
		}
		for _, sc := range fields {
			if sc == serviceID || sc == "service:"+serviceID {
				continue
			}
			if !slices.Contains(allowedDCRScopes, sc) {
				return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("invalid_client_metadata: unsupported scope %q", sc))
			}
			if !slices.Contains(scopes, sc) {
				scopes = append(scopes, sc)
			}
		}
		if len(scopes) == 0 {
			scopes = []string{"openid", "profile", "email"}
		}
	}
	if slices.Contains(grantTypes, "refresh_token") && !slices.Contains(scopes, "offline_access") {
		scopes = append(scopes, "offline_access")
	}

	tok, err := randomURLToken(18)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate DCR client_id")
	}
	clientID := "dcr_" + tok
	if clientName == "" {
		clientName = "MCP Client (" + serviceID + ")"
	}
	now := time.Now().UTC()
	expiresAt := now.Add(oidcDCRIdleTTL)

	if s.DB == nil {
		s.runtimeMu.Lock()
		if s.memOIDCClientRows == nil {
			s.memOIDCClientRows = make(map[string]OIDCClientConfig)
		}
		s.memOIDCClientRows[clientID] = OIDCClientConfig{
			ClientID:           clientID,
			DisplayName:        clientName,
			RedirectURIs:       redirects,
			Scopes:             scopes,
			ServiceID:          serviceID,
			Public:             true,
			RegistrationSource: "dcr",
			Enabled:            boolPtr(true),
			ConfigSource:       "database",
			ExpiresAt:          &expiresAt,
			UpdatedBy:          "dcr",
			UpdatedAt:          now,
		}
		s.runtimeMu.Unlock()
	} else {
		redirectsJSON, _ := json.Marshal(redirects)
		scopesJSON, _ := json.Marshal(scopes)
		tx, txErr := s.DB.BeginTx(ctx, nil)
		if txErr != nil {
			return nil, persistence(txErr)
		}
		defer func() { _ = tx.Rollback() }()
		_, _ = tx.ExecContext(ctx, `DELETE FROM tenant.oidc_clients WHERE registration_source = 'dcr' AND expires_at IS NOT NULL AND expires_at <= NOW()`)
		if _, execErr := tx.ExecContext(ctx, `
			INSERT INTO tenant.oidc_clients(
				client_id, display_name, client_secret_sha256, redirect_uris_json, scopes_json,
				service_id, public, registration_source, enabled, expires_at, updated_by, updated_at
			) VALUES ($1,$2,'',$3::jsonb,$4::jsonb,$5,true,'dcr',true,$6,'dcr',now())`,
			clientID, clientName, string(redirectsJSON), string(scopesJSON), serviceID, expiresAt,
		); execErr != nil {
			return nil, persistence(execErr)
		}
		if auditErr := s.recordAudit(ctx, tx, auditEvent{
			actorID:      "anonymous_dcr",
			action:       "oidc.client.dcr_register",
			resourceType: "oidc_client",
			resourceID:   clientID,
			requestID:    "dcr-" + clientID,
			details: map[string]any{
				"clientId":        clientID,
				"clientName":      clientName,
				"serviceId":       serviceID,
				"redirectUris":    redirects,
				"scopes":          scopes,
				"softwareId":      strings.TrimSpace(r.GetSoftwareId()),
				"softwareVersion": strings.TrimSpace(r.GetSoftwareVersion()),
			},
			outcome: "succeeded",
		}); auditErr != nil {
			return nil, auditErr
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return nil, persistence(commitErr)
		}
		s.invalidateRuntimeConfigCache()
	}

	return &api.RegisterOIDCClientResponse{
		ClientId:                clientID,
		ClientName:              clientName,
		RedirectUris:            redirects,
		GrantTypes:              grantTypes,
		ResponseTypes:           responseTypes,
		TokenEndpointAuthMethod: "none",
		Scope:                   strings.Join(scopes, " "),
		ServiceId:               serviceID,
		ClientIdIssuedAt:        now.Unix(),
		ClientSecretExpiresAt:   0,
	}, nil
}
