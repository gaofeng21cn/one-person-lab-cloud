package identity

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

type telemetryRotationKey struct {
	actorID, idempotencyKey string
}

type telemetryRotation struct {
	serviceID, reason string
	response          *api.RotateServiceTelemetryTokenCommand
}

func (s *Service) RotateServiceTelemetryToken(ctx context.Context, r *api.RotateServiceTelemetryTokenRpcRequest) (*api.RotateServiceTelemetryTokenCommand, error) {
	c, serviceID := r.GetContext(), r.GetServiceId()
	if err := s.requirePlatformAdminCall(ctx, c, api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROTATEOPERATORSERVICETELEMETRYTOKEN,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, serviceID); err != nil {
		return nil, err
	}
	if !serviceIDPattern.MatchString(serviceID) || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "valid service_id and idempotency key are required")
	}
	reason := strings.TrimSpace(r.GetBody().GetReason())
	if reason == "" {
		reason = "operator rotated service telemetry token"
	}
	if utf8.RuneCountInString(reason) > maxOperatorMutationReasonRunes {
		return nil, status.Error(codes.InvalidArgument, "reason must be at most 200 characters")
	}

	newRotation := func(entry ServiceCatalogEntry) (ServiceCatalogEntry, string, error) {
		token, err := randomURLToken(32)
		if err != nil {
			return entry, "", status.Error(codes.Internal, "failed to generate service telemetry token")
		}
		token = "opl_stt_" + token
		entry.TelemetryTokenSHA256 = hash(token)
		entry.ConfigSource = "database"
		entry.UpdatedBy = c.GetActorId()
		return entry, token, nil
	}
	makeResponse := func(entry ServiceCatalogEntry) (*api.RotateServiceTelemetryTokenCommand, error) {
		pb, err := serviceCatalogEntryToProto(serviceID, entry)
		if err != nil {
			return nil, err
		}
		return &api.RotateServiceTelemetryTokenCommand{
			OperationId: "telemetry-rot-" + hash(c.GetActorId() + ":" + c.GetIdempotencyKey() + ":" + serviceID)[:18],
			Status:      "succeeded",
			Entry:       pb,
		}, nil
	}
	catalogEntry := func() (ServiceCatalogEntry, error) {
		all, _, _, err := s.mergedServiceCatalog(ctx)
		if err != nil {
			return ServiceCatalogEntry{}, err
		}
		entry, exists := all[serviceID]
		if !exists {
			return entry, status.Error(codes.NotFound, "service not found")
		}
		return entry, nil
	}
	disabled := status.Error(codes.FailedPrecondition, "service is disabled")

	if s.DB == nil {
		entry, err := catalogEntry()
		if err != nil {
			return nil, err
		}
		s.runtimeMu.Lock()
		defer s.runtimeMu.Unlock()
		key := telemetryRotationKey{c.GetActorId(), c.GetIdempotencyKey()}
		if previous, ok := s.memTelemetryRotations[key]; ok {
			if previous.serviceID != serviceID || previous.reason != reason {
				return nil, owneridentity.WithErrorCode(status.Error(codes.AlreadyExists, "idempotency key reused with a different request"), api.ErrorCodeEnum_ERROR_CODE_ENUM_IDEMPOTENCY_CONFLICT)
			}
			return proto.Clone(previous.response).(*api.RotateServiceTelemetryTokenCommand), nil
		}
		if current, exists := s.memCatalogRows[serviceID]; exists {
			entry = current
		}
		if !entryEnabled(entry) {
			return nil, disabled
		}
		entry, token, err := newRotation(entry)
		if err != nil {
			return nil, err
		}
		entry.UpdatedAt = time.Now().UTC()
		response, err := makeResponse(entry)
		if err != nil {
			return nil, err
		}
		if s.memCatalogRows == nil {
			s.memCatalogRows = make(map[string]ServiceCatalogEntry)
		}
		if s.memTelemetryRotations == nil {
			s.memTelemetryRotations = make(map[telemetryRotationKey]telemetryRotation)
		}
		s.memCatalogRows[serviceID] = entry
		s.memTelemetryRotations[key] = telemetryRotation{serviceID, reason, response}
		out := proto.Clone(response).(*api.RotateServiceTelemetryTokenCommand)
		out.IssuedTelemetryToken = proto.String(token)
		return out, nil
	}

	canonical := &api.RotateServiceTelemetryTokenRpcRequest{ServiceId: serviceID, Body: &api.RotateServiceTelemetryTokenRequest{Reason: reason}}
	out := &api.RotateServiceTelemetryTokenCommand{}
	var issued string
	existing, catalogErr := catalogEntry()
	err := s.command(ctx, c, "platform", "RotateServiceTelemetryToken", canonical, out, func(tx *sql.Tx) error {
		if catalogErr != nil {
			return catalogErr
		}
		entry := existing
		entry, token, err := newRotation(entry)
		if err != nil {
			return err
		}
		if entry.DefaultLimits == nil {
			entry.DefaultLimits = map[string]any{}
		}
		if entry.DCRAllowedRedirectHosts == nil {
			entry.DCRAllowedRedirectHosts = []string{}
		}
		limits, err := json.Marshal(entry.DefaultLimits)
		if err != nil {
			return persistence(err)
		}
		hosts, err := json.Marshal(entry.DCRAllowedRedirectHosts)
		if err != nil {
			return persistence(err)
		}

		// Allow initial materialization of an enabled seed. A concurrent catalog
		// edit may disable the database row and takes precedence over the seed.
		err = tx.QueryRowContext(ctx, `
			INSERT INTO tenant.service_catalog (
				service_id, display_name, description, default_origin, audience, admission_mode,
				default_limits_json, homepage_url, icon_key, show_in_console, allow_dcr,
				dcr_allowed_redirect_hosts_json, enabled, sort_order, telemetry_token_sha256, updated_by
			) SELECT $1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11,$12::jsonb,true,$13,$14,$15
			WHERE $16 OR EXISTS (SELECT 1 FROM tenant.service_catalog WHERE service_id = $1)
			ON CONFLICT (service_id) DO UPDATE SET
				telemetry_token_sha256 = EXCLUDED.telemetry_token_sha256,
				updated_by = EXCLUDED.updated_by, updated_at = now()
			WHERE tenant.service_catalog.enabled
			RETURNING updated_at`,
			serviceID, entry.DisplayName, entry.Description, entry.DefaultOrigin, entry.Audience, entry.AdmissionMode,
			string(limits), entry.HomepageURL, entry.IconKey, entry.ShowInConsole, entry.AllowDCR,
			string(hosts), entry.SortOrder, entry.TelemetryTokenSHA256, c.GetActorId(), existing.ConfigSource != "database" && entryEnabled(entry),
		).Scan(&entry.UpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return disabled
		}
		if err != nil {
			return persistence(err)
		}
		enabled := true
		entry.Enabled = &enabled
		response, err := makeResponse(entry)
		if err != nil {
			return err
		}
		if err := s.recordAudit(ctx, tx, auditEvent{
			actorID: c.GetActorId(), action: "platform.service_catalog.rotate_telemetry_token",
			resourceType: "service_catalog", resourceID: serviceID, requestID: c.GetRequestId(),
			details: map[string]any{"serviceId": serviceID, "reason": reason}, outcome: "succeeded",
		}); err != nil {
			return err
		}
		proto.Merge(out, response)
		issued = token
		return nil
	})
	if err != nil {
		return nil, err
	}
	if issued != "" {
		s.invalidateRuntimeConfigCache()
		out.IssuedTelemetryToken = proto.String(issued)
	}
	return out, nil
}

type companionUsageBatchKey struct {
	serviceID, reporterID  string
	windowStart, windowEnd time.Time
}

func (s *Service) IngestCompanionServiceUsageReport(ctx context.Context, r *api.IngestCompanionServiceUsageReportRpcRequest) (*api.CompanionServiceUsageReportResponse, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "companion_service_grants"); err != nil {
		return nil, err
	}
	serviceID := r.GetServiceId()
	if !serviceIDPattern.MatchString(serviceID) {
		return nil, status.Error(codes.InvalidArgument, "a valid service_id is required")
	}
	unauthenticated := status.Error(codes.Unauthenticated, "invalid service telemetry token")
	bearer := r.GetBearerToken()
	if bearer == "" {
		return nil, unauthenticated
	}
	digest := []byte(hash(bearer))
	authorized := func(entry ServiceCatalogEntry) bool {
		return entryEnabled(entry) && entry.TelemetryTokenSHA256 != "" &&
			subtle.ConstantTimeCompare(digest, []byte(entry.TelemetryTokenSHA256)) == 1
	}

	if s.DB == nil {
		_, active, _, err := s.mergedServiceCatalog(ctx)
		if err != nil {
			return nil, err
		}
		if !authorized(active[serviceID]) {
			return nil, unauthenticated
		}
		batch, rows, err := validateCompanionUsageBatch(r)
		if err != nil {
			return nil, err
		}
		s.runtimeMu.RLock()
		defer s.runtimeMu.RUnlock()
		if !authorized(s.memCatalogRows[serviceID]) {
			return nil, unauthenticated
		}
		rec := &s.serviceTelemetry
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if _, replay := rec.memReportBatches[batch]; replay {
			return &api.CompanionServiceUsageReportResponse{Accepted: true, Deduplicated: true}, nil
		}
		if rec.memReportBatches == nil {
			rec.memReportBatches = make(map[companionUsageBatchKey]struct{})
		}
		rec.memReportBatches[batch] = struct{}{}
		rec.mergeMemoryRows(rows)
		return &api.CompanionServiceUsageReportResponse{Accepted: true}, nil
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistence(err)
	}
	defer tx.Rollback()
	// The digest can only be issued into a database catalog row. Read that row
	// under a shared lock so refresh lag and concurrent rotations cannot admit
	// an invalid token or overlook a newly issued one.
	var entry ServiceCatalogEntry
	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT enabled, telemetry_token_sha256
		FROM tenant.service_catalog WHERE service_id = $1 FOR SHARE`, serviceID).Scan(&enabled, &entry.TelemetryTokenSHA256)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, unauthenticated
	}
	if err != nil {
		return nil, persistence(err)
	}
	entry.Enabled = &enabled
	if !authorized(entry) {
		return nil, unauthenticated
	}
	batch, rows, err := validateCompanionUsageBatch(r)
	if err != nil {
		return nil, err
	}

	result, err := tx.ExecContext(ctx, `
		INSERT INTO tenant.service_usage_report_batches (service_id, reporter_id, window_start, window_end, record_count, received_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT (service_id, reporter_id, window_start, window_end) DO NOTHING`,
		batch.serviceID, batch.reporterID, batch.windowStart, batch.windowEnd, len(r.GetRecords()))
	if err != nil {
		return nil, persistence(err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return nil, persistence(err)
	}
	if inserted == 1 {
		if err := upsertServiceUsageRows(ctx, tx, rows); err != nil {
			return nil, persistence(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, persistence(err)
	}
	return &api.CompanionServiceUsageReportResponse{Accepted: true, Deduplicated: inserted == 0}, nil
}

func validateCompanionUsageBatch(r *api.IngestCompanionServiceUsageReportRpcRequest) (companionUsageBatchKey, []serviceUsageBatchRow, error) {
	var batch companionUsageBatchKey
	validID := func(id string) bool {
		return id != "" && strings.TrimSpace(id) == id && !strings.ContainsRune(id, 0) && utf8.RuneCountInString(id) <= 128
	}
	if !validID(r.GetReporterId()) {
		return batch, nil, status.Error(codes.InvalidArgument, "invalid reporter_id")
	}
	start, end := r.GetWindowStart(), r.GetWindowEnd()
	if start.CheckValid() != nil || end.CheckValid() != nil {
		return batch, nil, status.Error(codes.InvalidArgument, "valid window timestamps are required")
	}
	startAt, endAt := start.AsTime(), end.AsTime()
	// PostgreSQL TIMESTAMPTZ stores microseconds. Use its precision for the
	// batch identity in both modes and reject windows that would collapse.
	startKey, endKey := startAt.Truncate(time.Microsecond), endAt.Truncate(time.Microsecond)
	if !endKey.After(startKey) || endAt.Sub(startAt) > 24*time.Hour {
		return batch, nil, status.Error(codes.InvalidArgument, "usage window must be ordered and span at most 24 hours")
	}
	batch = companionUsageBatchKey{r.GetServiceId(), r.GetReporterId(), startKey, endKey}
	if len(r.GetRecords()) > 1000 {
		return batch, nil, status.Error(codes.InvalidArgument, "too many usage records")
	}
	bucketDate := serviceUsageBucketDate(endAt)
	byActor := make(map[string]serviceUsageDelta)
	const maxSeconds = 86400 * 32
	for _, record := range r.GetRecords() {
		id, sessions := record.GetActorId(), record.GetSessionCount()
		client, host := record.GetClientActiveSeconds(), record.GetHostOnlineSeconds()
		if !validID(id) || sessions < 0 || sessions > 100000 || client < 0 || client > maxSeconds || host < 0 || host > maxSeconds {
			return batch, nil, status.Error(codes.InvalidArgument, "invalid usage record")
		}
		last := endAt
		if reported := record.GetLastUsedAt(); reported != nil {
			if reported.CheckValid() != nil {
				return batch, nil, status.Error(codes.InvalidArgument, "invalid last_used_at")
			}
			last = reported.AsTime()
		}
		delta := byActor[id]
		delta.merge(serviceUsageDelta{sessionCount: sessions, clientActiveSeconds: client, hostOnlineSeconds: host, firstUsedAt: last, lastUsedAt: last})
		byActor[id] = delta
	}
	rows := make([]serviceUsageBatchRow, 0, len(byActor))
	for id, delta := range byActor {
		if delta.hasActivity() {
			rows = append(rows, serviceUsageBatchRow{key: serviceUsageKey{bucketDate, batch.serviceID, id}, delta: delta})
		}
	}
	sortServiceUsageRows(rows)
	return batch, rows, nil
}
