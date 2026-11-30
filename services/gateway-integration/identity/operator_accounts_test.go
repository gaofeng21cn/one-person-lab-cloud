package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestOperatorAccountsEnrichUsageBatchAndMerge(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var batchSizes []int
	var seenIDs []int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"access_token": "dir-token",
					"expires_in":   3600,
					"user":         map[string]any{"id": 1, "email": "dir@example.test", "status": "active"},
				},
			})
		case r.URL.Path == "/api/v1/admin/dashboard/users-usage":
			var body struct {
				UserIDs []int64 `json:"user_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			batchSizes = append(batchSizes, len(body.UserIDs))
			seenIDs = append(seenIDs, body.UserIDs...)
			mu.Unlock()
			stats := map[string]any{}
			for _, id := range body.UserIDs {
				if id == 101 {
					// Sub2API includes an explicit zero row without by_platform for an idle account.
					stats["101"] = map[string]any{"user_id": id, "today_actual_cost": 0, "total_actual_cost": 0}
					continue
				}
				stats[strconv.FormatInt(id, 10)] = map[string]any{
					"user_id": id, "today_actual_cost": id, "total_actual_cost": id * 10,
					"by_platform": []map[string]any{{
						"platform": "openai", "today_actual_cost": id, "total_actual_cost": id * 10,
					}},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"stats": stats}})
		case strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/") && strings.HasSuffix(r.URL.Path, "/api-keys"):
			trimmed := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/")
			idStr := strings.TrimSuffix(trimmed, "/api-keys")
			id, err := strconv.ParseInt(idStr, 10, 64)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			data := map[string]any{}
			if id != 102 {
				data["total"] = id % 4
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gw, err := NewGatewayWithDirectory(srv.URL, &GatewayDirectory{Email: "dir@example.test", Password: "secret"})
	if err != nil {
		t.Fatalf("NewGatewayWithDirectory: %v", err)
	}
	svc := &Service{Gateway: gw}

	userIDs := []int64{101, 102, 103, 104, 105, 106, 107, 108, 109, 110, 111, 112}
	usageMap, keyCounts := svc.enrichGatewayDirectoryUsers(context.Background(), userIDs)

	slices.Sort(batchSizes)
	if !slices.Equal(batchSizes, []int{len(userIDs)}) {
		t.Fatalf("expected one usage query for all users, got %v", batchSizes)
	}
	slices.Sort(seenIDs)
	if !slices.Equal(seenIDs, userIDs) {
		t.Fatalf("expected all user IDs queried once, got %v", seenIDs)
	}
	for _, id := range userIDs {
		entry, ok := usageMap[id]
		if !ok {
			t.Fatalf("missing merged usage for user %d", id)
		}
		if id == 101 {
			if entry.TodayActualCostUSDMicros != 0 || entry.TotalActualCostUSDMicros != 0 || len(entry.ByPlatform) != 0 {
				t.Fatalf("unexpected idle account usage: %+v", entry)
			}
		} else if entry.TodayActualCostUSDMicros != id*1_000_000 || entry.TotalActualCostUSDMicros != id*10_000_000 {
			t.Fatalf("unexpected usage for user %d: %+v", id, entry)
		}
		if id == 102 {
			if _, ok := keyCounts[id]; ok {
				t.Fatal("missing key count must stay unavailable")
			}
			continue
		}
		if got, ok := keyCounts[id]; !ok || got != int32(id%4) {
			t.Fatalf("unexpected keyCount for user %d: %d (ok=%v)", id, got, ok)
		}
	}
}

func TestOperatorAccountsEnrichUsageFailureKeepsIndependentKeyCounts(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"access_token": "dir-token",
					"expires_in":   3600,
					"user":         map[string]any{"id": 1, "email": "dir@example.test", "status": "active"},
				},
			})
		case r.URL.Path == "/api/v1/admin/dashboard/users-usage":
			var body struct {
				UserIDs []int64 `json:"user_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(body.UserIDs) != 12 {
				t.Errorf("expected one user-usage request for the page, got %d IDs", len(body.UserIDs))
			}
			w.WriteHeader(http.StatusBadGateway)
			return
			stats := map[string]any{}
			for _, id := range body.UserIDs {
				stats[strconv.FormatInt(id, 10)] = map[string]any{
					"user_id":           id,
					"today_actual_cost": "1.250000",
					"total_actual_cost": "9.500000",
					"by_platform":       []any{},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"stats": stats}})
		case strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/") && strings.HasSuffix(r.URL.Path, "/api-keys"):
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 2}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gw, err := NewGatewayWithDirectory(srv.URL, &GatewayDirectory{Email: "dir@example.test", Password: "secret"})
	if err != nil {
		t.Fatalf("NewGatewayWithDirectory: %v", err)
	}
	svc := &Service{Gateway: gw}

	userIDs := []int64{201, 202, 203, 204, 205, 206, 207, 208, 209, 210, 211, 212}
	usageMap, keyCounts := svc.enrichGatewayDirectoryUsers(context.Background(), userIDs)
	if len(usageMap) != 0 {
		t.Fatalf("failed usage snapshot must stay unavailable, got %v", usageMap)
	}
	for _, id := range userIDs {
		if keyCounts[id] != 2 {
			t.Fatalf("expected keyCount 2 for user %d, got %d", id, keyCounts[id])
		}
	}
}
