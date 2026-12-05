package usagearchive

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/csv"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testSummary(month, userID string) MonthSummary {
	return MonthSummary{
		SchemaVersion: 1, Month: month, Timezone: "Asia/Shanghai", UserID: userID,
		TotalRequests: 2, TotalInputTokens: 12, TotalOutputTokens: 8,
		TotalCacheReadTokens: 3, TotalCacheCreationTokens: 4, TotalTokens: 27,
		TotalActualCostUSDMicros: "67734", MinCreatedAt: "2026-11-01T00:00:00Z",
		MaxCreatedAt: "2026-11-02T00:00:00Z",
		ByKey: map[string]KeySummary{
			"71": {APIKeyID: "71", APIKeyName: "Work", TotalRequests: 2},
		},
	}
}

func testCSV(t *testing.T) []byte {
	t.Helper()
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	csvWriter := csv.NewWriter(gz)
	rows := [][]string{
		{"created_at", "api_key_id", "api_key_name", "model", "input_tokens", "output_tokens", "cache_read_tokens", "cache_creation_tokens", "actual_cost_usd_micros", "inbound_endpoint", "first_token_ms", "duration_ms", "request_id", "request_type"},
		{"2026-11-02T03:04:05Z", "71", "Work", "gpt-test", "10", "5", "2", "1", "67734", "/v1/responses", "123", "456", "req-new", "chat"},
		{"2026-11-01T03:04:05Z", "71", "Work", "gpt-test", "10", "5", "2", "1", "201000", "/v1/responses", "", "", "req-old", "chat"},
		{"2026-11-01T03:04:05Z", "71", "Work", "gpt-test", "10", "5", "2", "1", "201000", "/v1/responses", "", "", "req-new", "chat"},
	}
	for _, row := range rows {
		if err := csvWriter.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	csvWriter.Flush()
	if err := csvWriter.Error(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func writeFSFixture(t *testing.T, root, userID, month string) {
	t.Helper()
	dir := filepath.Join(root, "v1", "users", userID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	summary, _ := json.Marshal(testSummary(month, userID))
	if err := os.WriteFile(filepath.Join(dir, "summary-"+month+".json"), summary, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, month+".csv.gz"), testCSV(t), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFSStoreReadsAndSorts(t *testing.T) {
	root := t.TempDir()
	writeFSFixture(t, root, "6", "2026-10")
	writeFSFixture(t, root, "6", "2026-11")
	store, err := NewFSStore(root, "")
	if err != nil {
		t.Fatal(err)
	}
	months, err := store.ListUserMonths(context.Background(), "6")
	if err != nil || strings.Join(months, ",") != "2026-11,2026-10" {
		t.Fatalf("months=%v err=%v", months, err)
	}
	summary, err := store.ReadUserMonthSummary(context.Background(), "6", "2026-11")
	if err != nil || summary.TotalRequests != 2 || summary.ByKey["71"].APIKeyName != "Work" {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	records, err := store.ReadUserMonthRecords(context.Background(), "6", "2026-11")
	if err != nil || len(records) != 2 || records[0].RequestID != "req-new" || records[1].RequestID != "req-old" {
		t.Fatalf("records=%+v err=%v", records, err)
	}
	if records[1].FirstTokenMS != nil || records[1].DurationMS != nil {
		t.Fatalf("optional latency was not decoded as nil: %+v", records[1])
	}
	if _, err := store.ReadUserMonthSummary(context.Background(), "../6", "2026-11"); err == nil {
		t.Fatal("path traversal user id accepted")
	}
	if _, err := store.ReadUserMonthRecords(context.Background(), "6", "2026-13"); err == nil {
		t.Fatal("invalid month accepted")
	}
	if _, err := store.ReadUserMonthSummary(context.Background(), "6", "2025-01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing object err=%v", err)
	}
}

func TestCachedStoreTTLAndDedup(t *testing.T) {
	base := &countingStore{months: []string{"2026-10", "2026-11", "2026-11"}, records: []Record{
		{CreatedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), RequestID: "old"},
		{CreatedAt: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), RequestID: "new"},
		{CreatedAt: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), RequestID: "new"},
	}}
	cached := NewCachedStore(base, time.Minute, 8)
	ctx := context.Background()
	first, err := cached.ReadUserMonthRecords(ctx, "6", "2026-11")
	if err != nil || len(first) != 2 || first[0].RequestID != "new" {
		t.Fatalf("records=%+v err=%v", first, err)
	}
	first[0].RequestID = "mutated"
	second, err := cached.ReadUserMonthRecords(ctx, "6", "2026-11")
	if err != nil || second[0].RequestID != "new" {
		t.Fatalf("cache leaked caller mutation: %+v err=%v", second, err)
	}
	if base.recordCalls.Load() != 1 {
		t.Fatalf("record calls=%d", base.recordCalls.Load())
	}
	months, err := cached.ListUserMonths(ctx, "6")
	if err != nil || strings.Join(months, ",") != "2026-11,2026-10" {
		t.Fatalf("months=%v err=%v", months, err)
	}
	if base.monthCalls.Load() != 1 {
		t.Fatalf("month calls=%d", base.monthCalls.Load())
	}
}

type countingStore struct {
	months      []string
	records     []Record
	monthCalls  atomic.Int32
	recordCalls atomic.Int32
}

func (s *countingStore) ListUserMonths(context.Context, string) ([]string, error) {
	s.monthCalls.Add(1)
	return s.months, nil
}
func (s *countingStore) ReadUserMonthSummary(context.Context, string, string) (*MonthSummary, error) {
	return &MonthSummary{}, nil
}
func (s *countingStore) ReadUserMonthRecords(context.Context, string, string) ([]Record, error) {
	s.recordCalls.Add(1)
	return s.records, nil
}

func TestGCSStoreTokenPaginationAndMissing(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	saJSON, _ := json.Marshal(map[string]string{
		"client_email": "archive@example.test",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})),
	})
	var tokenCalls atomic.Int32
	var listCalls atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			tokenCalls.Add(1)
			if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("token content type=%q", r.Header.Get("Content-Type"))
			}
			if err := r.ParseForm(); err != nil || r.Form.Get("assertion") == "" {
				t.Errorf("missing assertion")
			}
			_, _ = io.WriteString(w, `{"access_token":"token-1","expires_in":3600}`)
		case r.URL.Path == "/storage/v1/b/bucket/o" && r.Method == http.MethodGet:
			listCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer token-1" {
				t.Errorf("authorization=%q", r.Header.Get("Authorization"))
			}
			if r.URL.Query().Get("prefix") != "v1/users/6/summary-" || r.URL.Query().Get("fields") != "items(name),nextPageToken" {
				t.Errorf("query=%q", r.URL.RawQuery)
			}
			if r.URL.Query().Get("pageToken") == "" {
				_, _ = io.WriteString(w, `{"items":[{"name":"v1/users/6/summary-2026-11.json"}],"nextPageToken":"next"}`)
			} else {
				_, _ = io.WriteString(w, `{"items":[{"name":"v1/users/6/summary-2026-10.json"}]}`)
			}
		case strings.HasPrefix(r.URL.Path, "/storage/v1/b/bucket/o/") && r.URL.Query().Get("alt") == "media":
			object, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/storage/v1/b/bucket/o/"))
			switch object {
			case "v1/users/6/summary-2026-11.json":
				_ = json.NewEncoder(w).Encode(testSummary("2026-11", "6"))
			case "v1/users/6/2026-11.csv.gz":
				_, _ = w.Write(testCSV(t))
			default:
				http.NotFound(w, r)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	store, err := NewGCSStore(GCSConfig{
		Bucket: "bucket", Prefix: "v1", CredentialsJSON: string(saJSON),
		APIBase: server.URL, TokenURI: server.URL + "/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	months, err := store.ListUserMonths(ctx, "6")
	if err != nil || strings.Join(months, ",") != "2026-11,2026-10" {
		t.Fatalf("months=%v err=%v", months, err)
	}
	if tokenCalls.Load() != 1 || listCalls.Load() != 2 {
		t.Fatalf("token calls=%d list calls=%d", tokenCalls.Load(), listCalls.Load())
	}
	summary, err := store.ReadUserMonthSummary(ctx, "6", "2026-11")
	if err != nil || summary.UserID != "6" {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	records, err := store.ReadUserMonthRecords(ctx, "6", "2026-11")
	if err != nil || len(records) != 2 {
		t.Fatalf("records=%+v err=%v", records, err)
	}
	if _, err := store.ReadUserMonthSummary(ctx, "6", "2025-01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing err=%v", err)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("token was not cached: %d", tokenCalls.Load())
	}
}

func TestCSVExportExactHeaderAndSanitization(t *testing.T) {
	first := int64(123)
	var raw bytes.Buffer
	writer := NewCSVWriter(&raw)
	err := writer.WriteRow(ExportRow{
		CreatedAt: time.Date(2026, 11, 2, 3, 4, 5, 0, time.UTC),
		APIKeyID:  "71", Model: "gpt-test", InputTokens: 10, OutputTokens: 5,
		CacheReadTokens: 2, CacheCreationTokens: 1, ActualCostUSDMicros: 67734,
		FirstTokenMS: &first, RequestID: "req-1",
	})
	if err == nil {
		err = writer.Flush()
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw.Bytes(), []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("missing UTF-8 BOM")
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw.Bytes(), []byte{0xEF, 0xBB, 0xBF})))
	rows, err := reader.ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if len(rows[0]) != 12 || strings.Join(rows[0], ",") != csvHeader {
		t.Fatalf("header=%q", strings.Join(rows[0], ","))
	}
	if rows[1][0] != "2026-11-02 11:04:05" || rows[1][1] != "#71" || rows[1][7] != "0.067734" || rows[1][8] != "-" || rows[1][9] != "123" || rows[1][10] != "-" {
		t.Fatalf("row=%v", rows[1])
	}
	text := strings.ToLower(raw.String())
	for _, forbidden := range []string{"account_id", "upstream_", "group_id", "rate_multiplier", "total_cost", "ip_address", "user_agent", "request_type"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("forbidden token %q reached CSV: %q", forbidden, raw.String())
		}
	}
}

func TestNewStoreFromEnv(t *testing.T) {
	if store, err := NewStoreFromEnv(func(string) string { return "" }); err != nil || store != nil {
		t.Fatalf("unconfigured store=%v err=%v", store, err)
	}
	env := map[string]string{"OPL_GATEWAY_USAGE_ARCHIVE_DIR": t.TempDir()}
	if store, err := NewStoreFromEnv(func(key string) string { return env[key] }); err != nil || store == nil {
		t.Fatalf("fs store=%v err=%v", store, err)
	}
	env = map[string]string{"OPL_GATEWAY_USAGE_ARCHIVE_GCS_BUCKET": "bucket"}
	if _, err := NewStoreFromEnv(func(key string) string { return env[key] }); err == nil {
		t.Fatal("partial GCS configuration accepted")
	}
}

func TestCachedStoreSkipsLargeRecordSlicesAndStreams(t *testing.T) {
	large := make([]Record, maxCachedRecordSliceLen+1)
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for i := range large {
		large[i] = Record{CreatedAt: now.Add(time.Duration(i) * time.Second), RequestID: "req-" + strconv.Itoa(i)}
	}
	base := &countingStore{months: []string{"2026-11"}, records: large}
	cached := NewCachedStore(base, time.Minute, 8)
	ctx := context.Background()

	got1, err := cached.ReadUserMonthRecords(ctx, "6", "2026-11")
	if err != nil || len(got1) != len(large) {
		t.Fatalf("read1 len=%d err=%v", len(got1), err)
	}
	got2, err := cached.ReadUserMonthRecords(ctx, "6", "2026-11")
	if err != nil || len(got2) != len(large) {
		t.Fatalf("read2 len=%d err=%v", len(got2), err)
	}
	if base.recordCalls.Load() != 2 {
		t.Fatalf("expected large slice to bypass cache, got %d backing calls", base.recordCalls.Load())
	}

	root := t.TempDir()
	writeFSFixture(t, root, "6", "2026-11")
	fs, err := NewFSStore(root, "")
	if err != nil {
		t.Fatal(err)
	}
	fsCached := NewCachedStore(fs, time.Minute, 8)
	var streamed int
	if err := fsCached.StreamUserMonthRecords(ctx, "6", "2026-11", func(Record) error {
		streamed++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if streamed != 3 {
		t.Fatalf("expected 3 raw CSV rows from direct FS stream, got %d", streamed)
	}
}
