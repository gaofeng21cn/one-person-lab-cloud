package identity_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/usagearchive"
)

type archiveFixture struct {
	month string
	now   time.Time
}

func (a archiveFixture) ListUserMonths(_ context.Context, user string) ([]string, error) {
	if user != "101" {
		return nil, nil
	}
	return []string{a.month, "2000-01", a.now.Format("2006-01")}, nil
}

func (a archiveFixture) ReadUserMonthSummary(_ context.Context, user, month string) (*usagearchive.MonthSummary, error) {
	if user != "101" || month != a.month {
		return nil, usagearchive.ErrNotFound
	}
	return &usagearchive.MonthSummary{TotalRequests: 5, TotalTokens: 50, ByKey: map[string]usagearchive.KeySummary{
		"71": {TotalRequests: 2, TotalTokens: 20, TotalActualCostUSDMicros: "42"},
	}}, nil
}

func (a archiveFixture) ReadUserMonthRecords(_ context.Context, user, month string) ([]usagearchive.Record, error) {
	if user != "101" || month != a.month {
		return nil, usagearchive.ErrNotFound
	}
	return []usagearchive.Record{
		{CreatedAt: a.now, APIKeyID: "71", Model: "archive-duplicate", RequestID: "duplicate"},
		{CreatedAt: a.now.AddDate(0, -1, -1), APIKeyID: "71", APIKeyName: "old key", Model: "archived", RequestID: "older"},
	}, nil
}

func TestUsageArchiveAndOperatorExport(t *testing.T) {
	now := time.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60)).Truncate(time.Second)
	month := now.AddDate(0, 0, 1-now.Day()).AddDate(0, -1, 0).Format("2006-01")
	year, m, _ := now.Date()
	firstOfMonth := time.Date(year, m, 1, 0, 0, 0, 0, now.Location())
	client, tenant, svc := gatewayProductSystemWithUpstream(t, func(w http.ResponseWriter, r *http.Request) bool {
		var data any
		query := r.URL.Query()
		switch r.URL.Path {
		case "/api/v1/keys/71", "/api/v1/keys/99":
			http.NotFound(w, r)
			return true
		case "/api/v1/usage/stats":
			if query.Get("api_key_id") != "71" {
				t.Error("stats key filter missing")
			}
			data = map[string]any{"total_requests": 1, "total_input_tokens": 1, "total_output_tokens": 2, "total_tokens": 10, "total_actual_cost": 0.000001}
		case "/api/v1/keys", "/api/v1/admin/users/101/api-keys":
			data = map[string]any{"items": []any{map[string]any{"id": 71, "user_id": 101, "name": "current key", "key": "raw-secret"}}, "pages": 1}
		case "/api/v1/usage", "/api/v1/admin/usage":
			admin := r.URL.Path == "/api/v1/admin/usage"
			bearer, total, pages, page := "Bearer user-token", 1, 1, 1
			rows := []any{}
			if admin {
				bearer, total, pages = "Bearer directory-token", 101, 2
				if query.Get("page") == "2" {
					page = 2
				}
				if query.Get("user_id") != "101" || query.Get("api_key_id") != "71" {
					t.Error("operator usage lost filter or subject")
				}
			}
			if r.Header.Get("Authorization") != bearer || query.Get("timezone") != "Asia/Shanghai" || query.Get("page_size") != "100" || query.Get("start_date") != firstOfMonth.Format("2006-01-02") || query.Get("sort_order") != "desc" || query.Get("sort_by") != "created_at" {
				t.Error("invalid usage request")
			}
			for i := (page - 1) * 100; i < min(total, page*100); i++ {
				id, model := "duplicate", "live"
				if admin {
					id, model = fmt.Sprintf("request-%03d", i), strings.Repeat("m", 1000)
				}
				rows = append(rows, map[string]any{"user_id": 101, "api_key_id": 71, "request_id": id, "created_at": now.Format(time.RFC3339), "model": model,
					"request_type": "chat", "input_tokens": 1, "output_tokens": 2, "cache_read_tokens": 3, "cache_creation_tokens": 4, "actual_cost": 0.000001,
					"account_id": "private-upstream", "account": map[string]any{"name": "private-account"}, "group": map[string]any{"name": "private-group"}, "rate_multiplier": 99,
				})
			}
			data = map[string]any{"items": rows, "total": total, "pages": pages, "page": page, "page_size": 100}
		default:
			return false
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
		return true
	})
	svc.ConfigureUsageArchive(archiveFixture{month: month, now: now})
	raw, _ := login(t, tenant)
	call := &api.CallContext{SessionId: proto.String(owneridentity.SessionReference(raw)), ActorId: "101", RequestId: "usage-stage2a"}
	key := proto.String("71")
	req := &api.ListPersonalGatewayUsageRpcRequest{Context: call, Period: month, KeyId: key, Page: 1, PageSize: 1}
	page, err := client.ListPersonalGatewayUsage(t.Context(), req)
	if err != nil || page.GetTotal() != 2 || page.GetPages() != 2 || page.GetItems()[0].ApiKeyName != nil {
		t.Fatalf("archive page=%v err=%v", page, err)
	}
	req.Period = "all"
	page, err = client.ListPersonalGatewayUsage(t.Context(), req)
	if err != nil || page.GetTotal() != 2 || page.GetItems()[0].GetModel() != "live" || page.GetItems()[0].GetApiKeyName() != "current key" {
		t.Fatalf("merged page=%v err=%v", page, err)
	}
	req.Page = 2
	page, err = client.ListPersonalGatewayUsage(t.Context(), req)
	if err != nil || page.GetItems()[0].GetRequestId() != "older" {
		t.Fatalf("page two=%v err=%v", page, err)
	}
	req.KeyId = proto.String("99")
	if _, err = client.ListPersonalGatewayUsage(t.Context(), req); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign key received %v", err)
	}
	summary, err := client.GetPersonalGatewayUsageSummary(t.Context(), &api.GetPersonalGatewayUsageSummaryRpcRequest{Context: call, Period: "all", KeyId: key})
	if err != nil || summary.GetTotalRequests() != 3 || summary.GetTotalTokens() != 30 || summary.GetTotalActualCostUsdMicros() != 43 {
		t.Fatalf("merged summary=%v err=%v", summary, err)
	}
	summary, err = client.GetPersonalGatewayUsageSummary(t.Context(), &api.GetPersonalGatewayUsageSummaryRpcRequest{Context: call, Period: "2000-01"})
	if err != nil || summary.GetTotalRequests() != 0 {
		t.Fatalf("missing month=%v err=%v", summary, err)
	}

	operator := proto.Clone(call).(*api.CallContext)
	operator.Scope = &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}}
	monthsReq := &api.ListOperatorUserUsageMonthsRpcRequest{Context: operator, Sub2ApiUserId: "101"}
	if _, err = client.ListOperatorUserUsageMonths(t.Context(), monthsReq); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("customer invoked operator months: %v", err)
	}
	exportReq := &api.ExportOperatorUserUsageRpcRequest{Context: operator, Sub2ApiUserId: "101", Period: "month", KeyId: key}
	stream, err := client.ExportOperatorUserUsage(t.Context(), exportReq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = stream.Recv(); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("customer invoked operator export: %v", err)
	}
	if _, err = svc.DB.ExecContext(t.Context(), `INSERT INTO tenant.platform_admins(actor_id,enabled,reason,updated_by) VALUES ('101',true,'test','system')`); err != nil {
		t.Fatal(err)
	}
	months, err := client.ListOperatorUserUsageMonths(t.Context(), monthsReq)
	if err != nil || len(months.GetArchivedMonths()) != 2 {
		t.Fatalf("operator months=%v err=%v", months, err)
	}
	stream, err = client.ExportOperatorUserUsage(t.Context(), exportReq)
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	chunks := 0
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(chunk.GetData()) > 64<<10 || chunk.GetFilename() != "gateway-account-101-usage-month.csv" {
			t.Fatalf("invalid chunk %s %d", chunk.GetFilename(), len(chunk.GetData()))
		}
		chunks++
		data.Write(chunk.GetData())
	}
	rows, err := csv.NewReader(bytes.NewReader(data.Bytes())).ReadAll()
	if err != nil || chunks < 2 || len(rows) != 102 || len(rows[0]) != 12 || rows[1][1] != "current key" || bytes.Contains(data.Bytes(), []byte("private-")) || bytes.Contains(data.Bytes(), []byte("raw-secret")) {
		t.Fatalf("operator CSV rows=%d chunks=%d err=%v", len(rows), chunks, err)
	}
	svc.ConfigureFeatureFlags(func(string) string { return "false" })
	disabled, err := client.ExportPersonalGatewayUsage(t.Context(), &api.ExportPersonalGatewayUsageRpcRequest{Context: call, Period: "today"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = disabled.Recv(); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("today export bypassed disabled flag: %v", err)
	}
}

func TestSingleMonthArchiveExportStreamsCSV(t *testing.T) {
	now := time.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60)).Truncate(time.Second)
	month := now.AddDate(0, 0, 1-now.Day()).AddDate(0, -1, 0).Format("2006-01")
	root := t.TempDir()
	// Write a 2-row CSV archive directly through FSStore (implements usagearchive.RecordStreamer)
	csvBody := "created_at,api_key_id,api_key_name,model,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,actual_cost_usd_micros,inbound_endpoint,first_token_ms,duration_ms,request_id,request_type\n" +
		"2026-11-02T03:04:05Z,71,Work,gpt-test,10,5,2,1,67734,/v1/responses,123,456,req-1,chat\n" +
		"2026-11-01T03:04:05Z,88,Other,gpt-test,1,1,0,0,1000,/v1/responses,,,req-2,chat\n"
	dir := fmt.Sprintf("%s/v1/users/101", root)
	if err := osMkdirAllWriteGzip(dir, month, csvBody); err != nil {
		t.Fatal(err)
	}
	fsStore, err := usagearchive.NewFSStore(root, "")
	if err != nil {
		t.Fatal(err)
	}
	client, tenant, svc := gatewayProductSystemWithUpstream(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v1/keys/71" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": 71, "user_id": 101}})
			return true
		}
		return false
	})
	svc.ConfigureUsageArchive(fsStore)
	raw, _ := login(t, tenant)
	call := &api.CallContext{SessionId: proto.String(owneridentity.SessionReference(raw)), ActorId: "101", RequestId: "stream-export"}
	stream, err := client.ExportPersonalGatewayUsage(t.Context(), &api.ExportPersonalGatewayUsageRpcRequest{Context: call, Period: month, KeyId: proto.String("71")})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		out.Write(chunk.GetData())
	}
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(out.Bytes(), []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil || len(rows) != 2 || len(rows[0]) != 12 || rows[1][1] != "Work" || rows[1][11] != "req-1" {
		t.Fatalf("unexpected streamed personal CSV: rows=%v err=%v", rows, err)
	}
}

func osMkdirAllWriteGzip(dir, month, body string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write([]byte(body)); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, month+".csv.gz"), buf.Bytes(), 0o644)
}

func TestFeatureUsageCountsAnonymousCallsWithoutAddingActors(t *testing.T) {
	_, tenant, svc := gatewayProductSystem(t)
	now := time.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60))
	for actor, count := range map[string]int64{"_anonymous": 4, "101": 2} {
		_, err := tenant.RecordFeatureUsageBatch(t.Context(), &api.RecordFeatureUsageBatchRpcRequest{
			Context: &api.CallContext{ActorId: actor}, BucketDate: now.Format("2006-01-02"), Events: []*api.FeatureUsageEvent{{FeatureKey: "oidc_provider", EventCount: count, LastUsedAt: timestamppb.New(now)}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := login(t, tenant)
	call := &api.CallContext{ActorId: "101", SessionId: proto.String(owneridentity.SessionReference(raw)), RequestId: "feature-stats", Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}}}
	req := &api.ListOperatorFeaturesRpcRequest{Context: call}
	if _, err := tenant.ListOperatorFeatures(t.Context(), req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("customer got adoption: %v", err)
	}
	if _, err := svc.DB.ExecContext(t.Context(), `INSERT INTO tenant.platform_admins(actor_id,enabled,reason,updated_by) VALUES ('101',true,'test','system')`); err != nil {
		t.Fatal(err)
	}
	result, err := tenant.ListOperatorFeatures(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	for _, feature := range result.GetItems() {
		if feature.GetFeatureKey() != "oidc_provider" {
			continue
		}
		if feature.GetCalls_30D() != 6 || feature.GetCalls_90D() != 6 || feature.GetCalls_180D() != 6 || feature.GetUniqueActors_30D() != 1 || feature.GetUniqueActors_90D() != 1 || feature.GetUniqueActors_180D() != 1 {
			t.Fatalf("incorrect adoption: %v", feature)
		}
		return
	}
	t.Fatal("OIDC feature missing")
}

func TestFeatureUsageBatchUpsertsDistinctFeatures(t *testing.T) {
	_, tenant, svc := gatewayProductSystem(t)
	latest := time.Date(2026, 5, 6, 11, 0, 0, 0, time.UTC)
	req := &api.RecordFeatureUsageBatchRpcRequest{
		Context:    &api.CallContext{ActorId: "batch-actor"},
		BucketDate: "2026-05-06",
		Events: []*api.FeatureUsageEvent{
			{FeatureKey: "oidc_provider", EventCount: 2, LastUsedAt: timestamppb.New(latest)},
			{FeatureKey: "oidc_provider", EventCount: 99},
			{FeatureKey: "announcements", EventCount: 3},
			{FeatureKey: "unknown_feature", EventCount: 10},
		},
	}
	if _, err := tenant.RecordFeatureUsageBatch(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	req.Events = []*api.FeatureUsageEvent{{FeatureKey: "oidc_provider", EventCount: 4, LastUsedAt: timestamppb.New(latest.Add(-time.Hour))}}
	if _, err := tenant.RecordFeatureUsageBatch(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.DB.QueryContext(t.Context(), `SELECT feature_key,event_count,last_used_at
		FROM tenant.feature_usage_daily WHERE actor_id='batch-actor' ORDER BY feature_key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, expected := range []struct {
		key   string
		count int64
		last  time.Time
	}{
		{"announcements", 3, time.Date(2026, 5, 5, 16, 0, 0, 0, time.UTC)},
		{"oidc_provider", 6, latest},
	} {
		if !rows.Next() {
			t.Fatalf("missing %s: %v", expected.key, rows.Err())
		}
		var key string
		var count int64
		var last time.Time
		if err := rows.Scan(&key, &count, &last); err != nil || key != expected.key || count != expected.count || !last.Equal(expected.last) {
			t.Fatalf("read %s count=%d last=%s err=%v, expected %+v", key, count, last, err, expected)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("unexpected extra feature rows, err=%v", rows.Err())
	}
}
