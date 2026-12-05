package identity

import (
	"bytes"
	"context"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/usagearchive"
)

const usageExportChunkSize = 64 << 10

type usageRecord struct {
	CreatedAt           time.Time
	APIKeyID            string
	APIKeyName          string
	Model               string
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	ActualCostUSDMicros int64
	InboundEndpoint     string
	FirstTokenMS        *int64
	DurationMS          *int64
	RequestID           string
	RequestType         string
}

func recordFromArchive(record usagearchive.Record) usageRecord {
	return usageRecord{
		CreatedAt: record.CreatedAt, APIKeyID: record.APIKeyID, APIKeyName: record.APIKeyName,
		Model: record.Model, InputTokens: record.InputTokens, OutputTokens: record.OutputTokens,
		CacheReadTokens: record.CacheReadTokens, CacheCreationTokens: record.CacheCreationTokens,
		ActualCostUSDMicros: record.ActualCostUSDMicros, InboundEndpoint: record.InboundEndpoint,
		FirstTokenMS: record.FirstTokenMS, DurationMS: record.DurationMS,
		RequestID: record.RequestID, RequestType: record.RequestType,
	}
}

func (r usageRecord) proto() (*api.PersonalGatewayKeyUsage, error) {
	created := timestamppb.New(r.CreatedAt)
	if r.CreatedAt.IsZero() || created.CheckValid() != nil || r.RequestID == "" || r.Model == "" || r.InputTokens < 0 || r.OutputTokens < 0 || r.CacheReadTokens < 0 || r.CacheCreationTokens < 0 || r.ActualCostUSDMicros < 0 || r.FirstTokenMS != nil && *r.FirstTokenMS < 0 || r.DurationMS != nil && *r.DurationMS < 0 {
		return nil, invalidPersonalResponse()
	}
	out := &api.PersonalGatewayKeyUsage{
		ApiKeyId: r.APIKeyID, RequestId: r.RequestID,
		CreatedAt: created, Model: r.Model, InboundEndpoint: r.InboundEndpoint,
		RequestType: r.RequestType, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
		CacheCreationTokens: r.CacheCreationTokens, CacheReadTokens: r.CacheReadTokens,
		ActualCostUsdMicros: r.ActualCostUSDMicros, DurationMs: r.DurationMS, FirstTokenMs: r.FirstTokenMS,
	}
	if r.APIKeyName != "" {
		out.ApiKeyName = proto.String(r.APIKeyName)
	}
	return out, nil
}

func (r usageRecord) export() usagearchive.ExportRow {
	return usagearchive.ExportRow{
		CreatedAt: r.CreatedAt, APIKeyID: r.APIKeyID, APIKeyName: r.APIKeyName,
		Model: r.Model, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
		CacheReadTokens: r.CacheReadTokens, CacheCreationTokens: r.CacheCreationTokens,
		ActualCostUSDMicros: r.ActualCostUSDMicros, InboundEndpoint: r.InboundEndpoint,
		FirstTokenMS: r.FirstTokenMS, DurationMS: r.DurationMS, RequestID: r.RequestID,
	}
}

func normalizeUsageRecords(records []usageRecord) []usageRecord {
	out := append([]usageRecord(nil), records...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].RequestID > out[j].RequestID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	seen := make(map[string]bool, len(out))
	deduped := out[:0]
	for _, record := range out {
		if record.RequestID != "" && seen[record.RequestID] {
			continue
		}
		if record.RequestID != "" {
			seen[record.RequestID] = true
		}
		deduped = append(deduped, record)
	}
	return deduped
}

func (s *Service) requireUsageArchive(ctx context.Context) error {
	if s.UsageArchive == nil {
		return status.Error(codes.FailedPrecondition, "usage archive is not configured")
	}
	return s.requireFeature(ctx, "usage_archive_export")
}

func (s *Service) readArchiveRecords(ctx context.Context, userID, month string) ([]usageRecord, error) {
	records, err := s.UsageArchive.ReadUserMonthRecords(ctx, userID, month)
	if err != nil {
		if featureNotFound(err) {
			return []usageRecord{}, nil
		}
		return nil, status.Error(codes.Unavailable, "usage archive read failed")
	}
	out := make([]usageRecord, 0, len(records))
	for _, record := range records {
		out = append(out, recordFromArchive(record))
	}
	return normalizeUsageRecords(out), nil
}

func (s *Service) streamArchiveMonth(ctx context.Context, userID, month string, emit func(usageRecord) error) error {
	if err := s.requireUsageArchive(ctx); err != nil {
		return err
	}
	if streamer, ok := s.UsageArchive.(usagearchive.RecordStreamer); ok {
		err := streamer.StreamUserMonthRecords(ctx, userID, month, func(rec usagearchive.Record) error {
			return emit(recordFromArchive(rec))
		})
		if err != nil {
			if featureNotFound(err) {
				return nil
			}
			return status.Error(codes.Unavailable, "usage archive read failed")
		}
		return nil
	}
	records, err := s.readArchiveRecords(ctx, userID, month)
	if err != nil {
		return err
	}
	for _, record := range records {
		if err := emit(record); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) archivedRecords(ctx context.Context, userID, period string) ([]usageRecord, error) {
	if err := s.requireUsageArchive(ctx); err != nil {
		return nil, err
	}
	if period != "all" {
		return s.readArchiveRecords(ctx, userID, period)
	}
	months, err := s.UsageArchive.ListUserMonths(ctx, userID)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "usage archive month discovery failed")
	}
	current := currentUsageMonth(time.Now())
	records := make([]usageRecord, 0)
	for _, month := range months {
		if !validUsageArchiveMonth(month) || month >= current {
			continue
		}
		monthRecords, err := s.readArchiveRecords(ctx, userID, month)
		if err != nil {
			return nil, err
		}
		records = append(records, monthRecords...)
	}
	return normalizeUsageRecords(records), nil
}

func (s *Service) archivedSummary(ctx context.Context, userID, month string) (*usagearchive.MonthSummary, error) {
	if err := s.requireUsageArchive(ctx); err != nil {
		return nil, err
	}
	summary, err := s.UsageArchive.ReadUserMonthSummary(ctx, userID, month)
	if err != nil {
		if featureNotFound(err) {
			return nil, status.Error(codes.NotFound, "usage archive month not found")
		}
		return nil, status.Error(codes.Unavailable, "usage archive summary read failed")
	}
	return summary, nil
}

func archiveKeyOwned(summary *usagearchive.MonthSummary, keyID string) bool {
	if summary == nil || keyID == "" {
		return false
	}
	_, ok := summary.ByKey[keyID]
	return ok
}

func (s *Service) archiveKeyOwnership(ctx context.Context, userID, keyID, period string) (bool, error) {
	if keyID == "" {
		return true, nil
	}
	if period != "all" {
		summary, err := s.archivedSummary(ctx, userID, period)
		if status.Code(err) == codes.NotFound {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return archiveKeyOwned(summary, keyID), nil
	}
	months, err := s.UsageArchive.ListUserMonths(ctx, userID)
	if err != nil {
		return false, status.Error(codes.Unavailable, "usage archive month discovery failed")
	}
	current := currentUsageMonth(time.Now())
	for _, month := range months {
		if !validUsageArchiveMonth(month) || month >= current {
			continue
		}
		summary, err := s.archivedSummary(ctx, userID, month)
		if status.Code(err) == codes.NotFound {
			continue
		}
		if err != nil {
			return false, err
		}
		if archiveKeyOwned(summary, keyID) {
			return true, nil
		}
	}
	return false, nil
}

func filterUsageRecords(records []usageRecord, keyID string) []usageRecord {
	if keyID == "" {
		return records
	}
	out := make([]usageRecord, 0, len(records))
	for _, record := range records {
		if record.APIKeyID == keyID {
			out = append(out, record)
		}
	}
	return out
}

func paginateUsageRecords(records []usageRecord, page, size int32) *api.PersonalGatewayKeyUsagePage {
	total := int64(len(records))
	pages := int32(1)
	if total > 0 {
		pages = int32((total-1)/int64(size) + 1)
	}
	start := int64(page-1) * int64(size)
	if start > total {
		start = total
	}
	end := start + int64(size)
	if end > total {
		end = total
	}
	out := &api.PersonalGatewayKeyUsagePage{
		Total: total, Page: page, PageSize: size, Pages: pages,
		Items: make([]*api.PersonalGatewayKeyUsage, 0, end-start),
	}
	for _, record := range records[start:end] {
		item, err := record.proto()
		if err != nil {
			continue
		}
		out.Items = append(out.Items, item)
	}
	return out
}

func sumUsageRecords(records []usageRecord) *api.UsageSummary {
	out := &api.UsageSummary{}
	for _, record := range records {
		out.TotalRequests++
		out.TotalInputTokens += record.InputTokens
		out.TotalOutputTokens += record.OutputTokens
		out.TotalTokens += record.InputTokens + record.OutputTokens + record.CacheReadTokens + record.CacheCreationTokens
		out.TotalActualCostUsdMicros += record.ActualCostUSDMicros
	}
	return out
}

func summaryFromArchive(summary *usagearchive.MonthSummary, keyID string) (*api.UsageSummary, error) {
	if summary == nil {
		return nil, invalidPersonalResponse()
	}
	if keyID != "" {
		key, ok := summary.ByKey[keyID]
		if !ok {
			return &api.UsageSummary{}, nil
		}
		return &api.UsageSummary{
			TotalRequests: key.TotalRequests, TotalInputTokens: key.TotalInputTokens,
			TotalOutputTokens: key.TotalOutputTokens, TotalTokens: key.TotalTokens,
			TotalActualCostUsdMicros: parseArchiveMicros(key.TotalActualCostUSDMicros),
		}, nil
	}
	return &api.UsageSummary{
		TotalRequests: summary.TotalRequests, TotalInputTokens: summary.TotalInputTokens,
		TotalOutputTokens: summary.TotalOutputTokens, TotalTokens: summary.TotalTokens,
		TotalActualCostUsdMicros: parseArchiveMicros(summary.TotalActualCostUSDMicros),
	}, nil
}

func parseArchiveMicros(raw string) int64 {
	value, _ := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if value < 0 {
		return 0
	}
	return value
}

func mergeUsageSummaries(left, right *api.UsageSummary) *api.UsageSummary {
	if left == nil {
		left = &api.UsageSummary{}
	}
	if right == nil {
		return left
	}
	left.TotalRequests += right.TotalRequests
	left.TotalInputTokens += right.TotalInputTokens
	left.TotalOutputTokens += right.TotalOutputTokens
	left.TotalTokens += right.TotalTokens
	left.TotalActualCostUsdMicros += right.TotalActualCostUsdMicros
	return left
}

func (s *Service) writeUsageCSV(filename string, records []usageRecord, stream interface {
	Context() context.Context
	Send(*api.GatewayUsageExportChunk) error
}) error {
	return s.writeUsageCSVStream(filename, stream, func(emit func(usageRecord) error) error {
		for _, record := range records {
			if err := emit(record); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) writeUsageCSVStream(filename string, stream interface {
	Context() context.Context
	Send(*api.GatewayUsageExportChunk) error
}, feed func(emit func(usageRecord) error) error) error {
	var buffer bytes.Buffer
	writer := usagearchive.NewCSVWriter(&buffer)
	if err := writer.WriteHeader(); err != nil {
		return status.Error(codes.Unavailable, "usage CSV export failed")
	}
	flushChunks := func(drain bool) error {
		for buffer.Len() >= usageExportChunkSize {
			if err := stream.Send(&api.GatewayUsageExportChunk{Filename: filename, Data: append([]byte(nil), buffer.Next(usageExportChunkSize)...)}); err != nil {
				return err
			}
		}
		if drain && buffer.Len() > 0 {
			if err := stream.Send(&api.GatewayUsageExportChunk{Filename: filename, Data: append([]byte(nil), buffer.Bytes()...)}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := feed(func(record usageRecord) error {
		if err := writer.WriteRow(record.export()); err != nil {
			return status.Error(codes.Unavailable, "usage CSV export failed")
		}
		if err := flushChunks(false); err != nil {
			return err
		}
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		default:
			return nil
		}
	}); err != nil {
		return err
	}
	if err := writer.Flush(); err != nil {
		return status.Error(codes.Unavailable, "usage CSV export failed")
	}
	return flushChunks(true)
}

func usageFilename(prefix, period string) string {
	safe := strings.NewReplacer("/", "-", "\\", "-", "\"", "").Replace(period)
	return prefix + "-usage-" + safe + ".csv"
}

func (s *Service) ListPersonalGatewayUsageMonths(ctx context.Context, r *api.ListPersonalGatewayUsageMonthsRpcRequest) (*api.PersonalGatewayUsageMonthsResponse, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireUsageArchive(ctx); err != nil {
		return nil, err
	}
	subject, err := s.gatewaySubjectForSession(ctx, r.GetContext())
	if err != nil {
		return nil, err
	}
	userID := strconv.FormatInt(subject, 10)
	months, err := s.UsageArchive.ListUserMonths(ctx, userID)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "usage archive month discovery failed")
	}
	current := currentUsageMonth(time.Now())
	out := &api.PersonalGatewayUsageMonthsResponse{CurrentMonth: current}
	for _, month := range months {
		if validUsageArchiveMonth(month) && month < current {
			out.ArchivedMonths = append(out.ArchivedMonths, month)
		}
	}
	return out, nil
}

func (s *Service) ListOperatorUserUsageMonths(ctx context.Context, r *api.ListOperatorUserUsageMonthsRpcRequest) (*api.PersonalGatewayUsageMonthsResponse, error) {
	userID, err := positiveFeatureID(r.GetSub2ApiUserId())
	if err != nil {
		return nil, err
	}
	if err := s.requirePlatformAdminCall(ctx, r.GetContext(), api.OwnerEnum_OWNER_ENUM_GATEWAY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORUSERUSAGEMONTHS,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, userID); err != nil {
		return nil, err
	}
	if err := s.requireUsageArchive(ctx); err != nil {
		return nil, err
	}
	months, err := s.UsageArchive.ListUserMonths(ctx, userID)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "usage archive month discovery failed")
	}
	current := currentUsageMonth(time.Now())
	out := &api.PersonalGatewayUsageMonthsResponse{CurrentMonth: current}
	for _, month := range months {
		if validUsageArchiveMonth(month) && month < current {
			out.ArchivedMonths = append(out.ArchivedMonths, month)
		}
	}
	return out, nil
}

func (s *Service) ExportPersonalGatewayUsage(r *api.ExportPersonalGatewayUsageRpcRequest, stream api.GatewayProductService_ExportPersonalGatewayUsageServer) error {
	if err := peer(stream.Context(), owneridentity.ConsoleBFF); err != nil {
		return err
	}
	kind, err := usagePeriodKind(r.GetPeriod(), time.Now())
	if err != nil {
		return err
	}
	if err := s.requireUsageArchive(stream.Context()); err != nil {
		return err
	}
	keyID := ""
	if r.KeyId != nil && r.GetKeyId() != "" {
		id, err := personalKeyID(r.GetKeyId())
		if err != nil {
			return err
		}
		keyID = id
	}
	if kind == "archive" {
		credential, err := s.personalCredential(stream.Context(), r.GetContext())
		if err != nil {
			return err
		}
		if _, err := s.historicalKeyAccess(stream.Context(), credential, keyID, r.GetPeriod()); err != nil {
			return err
		}
		return s.writeUsageCSVStream(usageFilename("gateway-personal", r.GetPeriod()), stream, func(emit func(usageRecord) error) error {
			return s.streamArchiveMonth(stream.Context(), credential.key.subject, r.GetPeriod(), func(rec usageRecord) error {
				if keyID != "" && rec.APIKeyID != keyID {
					return nil
				}
				return emit(rec)
			})
		})
	}
	var records []usageRecord
	if kind == "all" {
		records, err = s.historicalPersonalRecords(stream.Context(), r.GetContext(), keyID, r.GetPeriod(), kind)
	} else {
		records, err = s.liveUsageRecords(stream.Context(), r.GetContext(), keyID, kind)
	}
	if err != nil {
		return err
	}
	return s.writeUsageCSV(usageFilename("gateway-personal", r.GetPeriod()), records, stream)
}

func (s *Service) ExportOperatorUserUsage(r *api.ExportOperatorUserUsageRpcRequest, stream api.GatewayProductService_ExportOperatorUserUsageServer) error {
	userID, err := positiveFeatureID(r.GetSub2ApiUserId())
	if err != nil {
		return err
	}
	if err := s.requirePlatformAdminCall(stream.Context(), r.GetContext(), api.OwnerEnum_OWNER_ENUM_GATEWAY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXPORTOPERATORUSERUSAGE,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, userID); err != nil {
		return err
	}
	if err := s.requireUsageArchive(stream.Context()); err != nil {
		return err
	}
	kind, err := usagePeriodKind(r.GetPeriod(), time.Now())
	if err != nil {
		return err
	}
	keyID := ""
	if r.KeyId != nil && r.GetKeyId() != "" {
		id, err := personalKeyID(r.GetKeyId())
		if err != nil {
			return err
		}
		keyID = id
	}
	if kind == "archive" {
		return s.writeUsageCSVStream(usageFilename("gateway-account-"+userID, r.GetPeriod()), stream, func(emit func(usageRecord) error) error {
			return s.streamArchiveMonth(stream.Context(), userID, r.GetPeriod(), func(rec usageRecord) error {
				if keyID != "" && rec.APIKeyID != keyID {
					return nil
				}
				return emit(rec)
			})
		})
	}
	var records []usageRecord
	if kind == "all" {
		records, err = s.archivedRecords(stream.Context(), userID, r.GetPeriod())
		if err != nil {
			return err
		}
	}
	if kind == "today" || kind == "week" || kind == "month" || kind == "all" {
		livePeriod := kind
		if kind == "all" {
			livePeriod = "month"
		}
		live, err := s.liveAdminUsageRecords(stream.Context(), userID, keyID, livePeriod)
		if err != nil {
			return err
		}
		records = normalizeUsageRecords(append(records, live...))
	}
	records = filterUsageRecords(records, keyID)
	return s.writeUsageCSV(usageFilename("gateway-account-"+userID, r.GetPeriod()), records, stream)
}

func (s *Service) historicalKeyAccess(ctx context.Context, credential *delegatedCredential, keyID, period string) (bool, error) {
	if keyID == "" {
		return true, nil
	}
	// The live lookup projects only the ownership fields. Key configuration,
	// limits and group metadata are immaterial to archive authorization.
	var key struct {
		ID     int64 `json:"id"`
		UserID int64 `json:"user_id"`
	}
	err := s.personalRequest(ctx, credential, "/api/v1/keys/"+keyID, &key)
	if err == nil && strconv.FormatInt(key.ID, 10) == keyID && strconv.FormatInt(key.UserID, 10) == credential.key.subject {
		return true, nil
	}
	owned, archiveErr := s.archiveKeyOwnership(ctx, credential.key.subject, keyID, period)
	if archiveErr != nil {
		return false, archiveErr
	}
	if !owned {
		if err != nil && status.Code(err) != codes.NotFound {
			return false, err
		}
		return false, status.Error(codes.NotFound, "Gateway personal resource not found")
	}
	return false, nil
}

func (s *Service) historicalPersonalRecords(ctx context.Context, call *api.CallContext, keyID, period, kind string) ([]usageRecord, error) {
	if err := s.requireUsageArchive(ctx); err != nil {
		return nil, err
	}
	credential, err := s.personalCredential(ctx, call)
	if err != nil {
		return nil, err
	}
	liveKey, err := s.historicalKeyAccess(ctx, credential, keyID, period)
	if err != nil {
		return nil, err
	}
	records, err := s.archivedRecords(ctx, credential.key.subject, period)
	if err != nil {
		return nil, err
	}
	if kind == "all" {
		// Deleted keys can still have current-month usage. The user's delegated
		// endpoint and the row-level subject check scope this read to the caller.
		liveFilter := keyID
		if !liveKey {
			liveFilter = ""
		}
		live, err := collectUsageRecords(ctx, s.personalUsageReader(credential), "/api/v1/usage", credential.key.subject, liveFilter, "month", "/api/v1/keys")
		if err != nil {
			return nil, err
		}
		records = normalizeUsageRecords(append(live, records...))
	}
	return filterUsageRecords(records, keyID), nil
}

func (s *Service) listHistoricalPersonalUsage(ctx context.Context, call *api.CallContext, keyID string, page, size int32, period, kind string) (*api.PersonalGatewayKeyUsagePage, error) {
	records, err := s.historicalPersonalRecords(ctx, call, keyID, period, kind)
	if err != nil {
		return nil, err
	}
	return paginateUsageRecords(records, page, size), nil
}

func (s *Service) getHistoricalPersonalUsageSummary(ctx context.Context, call *api.CallContext, keyID, period, kind string) (*api.UsageSummary, error) {
	if err := s.requireUsageArchive(ctx); err != nil {
		return nil, err
	}
	credential, err := s.personalCredential(ctx, call)
	if err != nil {
		return nil, err
	}
	liveKey, err := s.historicalKeyAccess(ctx, credential, keyID, period)
	if err != nil {
		return nil, err
	}
	out := &api.UsageSummary{}
	months := []string{period}
	if kind == "all" {
		months, err = s.UsageArchive.ListUserMonths(ctx, credential.key.subject)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "usage archive month discovery failed")
		}
		if liveKey {
			out, err = s.livePersonalUsageSummary(ctx, credential, keyID, "month")
		} else {
			// The provider may reject a stats filter for a deleted key. Scope
			// the read to the caller and count its remaining rows for the key.
			out, err = s.livePersonalUsageSummary(ctx, credential, keyID, "month")
			if status.Code(err) == codes.NotFound || status.Code(err) == codes.FailedPrecondition {
				var live []usageRecord
				live, err = collectUsageRecords(ctx, s.personalUsageReader(credential), "/api/v1/usage", credential.key.subject, "", "month", "")
				out = sumUsageRecords(filterUsageRecords(live, keyID))
			}
		}
		if err != nil {
			return nil, err
		}
	}
	current := currentUsageMonth(time.Now())
	for _, month := range months {
		if !validUsageArchiveMonth(month) || month >= current {
			continue
		}
		summary, err := s.archivedSummary(ctx, credential.key.subject, month)
		if status.Code(err) == codes.NotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		projected, err := summaryFromArchive(summary, keyID)
		if err != nil {
			return nil, err
		}
		mergeUsageSummaries(out, projected)
	}
	return out, nil
}

func (s *Service) liveUsageRecords(ctx context.Context, call *api.CallContext, keyID, period string) ([]usageRecord, error) {
	credential, err := s.personalCredential(ctx, call)
	if err != nil {
		return nil, err
	}
	if keyID != "" {
		if _, err := s.readPersonalKey(ctx, credential, keyID); err != nil {
			return nil, err
		}
	}
	return collectUsageRecords(ctx, s.personalUsageReader(credential), "/api/v1/usage", credential.key.subject, keyID, period, "/api/v1/keys")
}

func (s *Service) liveAdminUsageRecords(ctx context.Context, userID, keyID, period string) ([]usageRecord, error) {
	if !s.Gateway.DirectoryConfigured() {
		return nil, status.Error(codes.FailedPrecondition, "the Gateway directory identity is not configured")
	}
	token, err := s.Gateway.directoryToken(ctx)
	if err != nil {
		return nil, err
	}
	read := func(ctx context.Context, path string, out any) error {
		err := s.Gateway.request(ctx, path, token, nil, out)
		if status.Code(err) == codes.Unauthenticated {
			s.Gateway.invalidateDirectoryToken()
		}
		return err
	}
	return collectUsageRecords(ctx, read, "/api/v1/admin/usage", userID, keyID, period, "/api/v1/admin/users/"+userID+"/api-keys")
}

func collectUsageRecords(ctx context.Context, read usageReader, path, userID, keyID, period, keysPath string) ([]usageRecord, error) {
	const maxPages = 1000
	values, err := personalUsageQuery(keyID, period)
	if err != nil {
		return nil, err
	}
	if path == "/api/v1/admin/usage" {
		values.Set("user_id", userID)
	}
	var records []usageRecord
	for page := int32(1); page <= maxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
		result, err := readUsagePage(ctx, read, path, userID, keyID, values, page, 100)
		if err != nil {
			return nil, err
		}
		records = append(records, result.records...)
		if page >= result.pages {
			fillUsageKeyNames(ctx, read, keysPath, userID, records)
			return normalizeUsageRecords(records), nil
		}
	}
	return nil, status.Error(codes.ResourceExhausted, "Gateway usage exceeds the export page limit")
}

func fillUsageKeyNames(ctx context.Context, read usageReader, path, userID string, records []usageRecord) {
	if path == "" {
		return
	}
	missing := make(map[string]bool)
	for _, record := range records {
		if record.APIKeyName == "" && record.APIKeyID != "0" {
			missing[record.APIKeyID] = true
		}
	}
	names := make(map[string]string, len(missing))
	for page := 1; len(missing) > 0 && page <= 100 && ctx.Err() == nil; page++ {
		var data struct {
			Items []struct {
				ID     int64  `json:"id"`
				UserID int64  `json:"user_id"`
				Name   string `json:"name"`
			} `json:"items"`
			Pages int `json:"pages"`
		}
		values := url.Values{"page": {strconv.Itoa(page)}, "page_size": {"100"}}
		if err := read(ctx, path+"?"+values.Encode(), &data); err != nil {
			break
		}
		for _, key := range data.Items {
			id := strconv.FormatInt(key.ID, 10)
			if missing[id] && (key.UserID == 0 || strconv.FormatInt(key.UserID, 10) == userID) {
				names[id] = key.Name
				delete(missing, id)
			}
		}
		if page >= data.Pages {
			break
		}
	}
	for i := range records {
		if records[i].APIKeyName == "" {
			records[i].APIKeyName = names[records[i].APIKeyID]
		}
	}
}
