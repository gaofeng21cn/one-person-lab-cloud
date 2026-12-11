package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"opl-cloud/apps/console-bff/internal/sysupdate"
	api "opl-cloud/packages/contracts/go/api"
)

func systemUpdateIdentity(allowed bool) *fakeIdentity {
	decision := activationPlatformDecision(
		operatorPrivilegeAction,
		api.OwnerEnum_OWNER_ENUM_CAPABILITY,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG,
		"", "system-update-authz")
	if !allowed {
		decision.Result = api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED
	}
	return &fakeIdentity{
		session:   &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{operatorPrivilegeAction: decision},
		decision:  decision,
	}
}

func systemUpdateServer(updater *sysupdate.Manager, identity IdentityReader) *Server {
	return &Server{
		identity:      identity,
		systemUpdater: updater,
		getenv:        func(string) string { return "" },
	}
}

func systemUpdateHTTPReq(method, path, body string) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	request.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	request.Header.Set("Origin", "http://"+request.Host)
	request.Header.Set("X-CSRF-Token", "csrf-admin")
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	return request
}

func readonlySystemUpdater() *sysupdate.Manager {
	return sysupdate.New(sysupdate.Config{
		Env:            func(string) string { return sysupdate.ModeReadonly },
		ActiveBinPath:  filepath.Join("/tmp", "opl-cloud-test-binary"),
		RunningVersion: "v0.1.0",
	})
}

func TestAdminSystemUpdateRoutesRequireAuthenticatedOperator(t *testing.T) {
	routes := []struct {
		name   string
		method string
		path   string
	}{
		{name: "status", method: http.MethodGet, path: "/api/v2/admin/system/update-status"},
		{name: "update", method: http.MethodPost, path: "/api/v2/admin/system/update"},
		{name: "rollback", method: http.MethodPost, path: "/api/v2/admin/system/rollback"},
		{name: "restart", method: http.MethodPost, path: "/api/v2/admin/system/restart"},
	}
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			unauthenticated := httptest.NewRecorder()
			request := httptest.NewRequest(route.method, route.path, nil)
			systemUpdateServer(readonlySystemUpdater(), nil).Handler().ServeHTTP(unauthenticated, request)
			if unauthenticated.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated status=%d body=%s", unauthenticated.Code, unauthenticated.Body.String())
			}

			denied := httptest.NewRecorder()
			systemUpdateServer(readonlySystemUpdater(), systemUpdateIdentity(false)).Handler().ServeHTTP(denied, systemUpdateHTTPReq(route.method, route.path, ""))
			if denied.Code != http.StatusForbidden {
				t.Fatalf("non-operator status=%d body=%s", denied.Code, denied.Body.String())
			}
		})
	}
}

func TestAdminSystemUpdateRoutesEnforceCSRFAndSameOrigin(t *testing.T) {
	routes := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "update", method: http.MethodPost, path: "/api/v2/admin/system/update", body: `{"targetVersion":"v0.2.0"}`},
		{name: "rollback", method: http.MethodPost, path: "/api/v2/admin/system/rollback", body: `{"version":"v0.1.0"}`},
		{name: "restart", method: http.MethodPost, path: "/api/v2/admin/system/restart"},
	}
	for _, route := range routes {
		for _, variant := range []struct {
			name   string
			mutate func(*http.Request)
		}{
			{name: "missing csrf", mutate: func(request *http.Request) { request.Header.Del("X-CSRF-Token") }},
			{name: "bad csrf", mutate: func(request *http.Request) { request.Header.Set("X-CSRF-Token", "wrong") }},
			{name: "cross site", mutate: func(request *http.Request) { request.Header.Set("Sec-Fetch-Site", "cross-site") }},
		} {
			t.Run(route.name+"/"+variant.name, func(t *testing.T) {
				request := systemUpdateHTTPReq(route.method, route.path, route.body)
				variant.mutate(request)
				response := httptest.NewRecorder()
				systemUpdateServer(readonlySystemUpdater(), systemUpdateIdentity(true)).Handler().ServeHTTP(response, request)
				if response.Code != http.StatusForbidden {
					t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
				}
			})
		}
	}
}

func TestAdminSystemUpdateRoutesRejectInvalidQueriesAndBodies(t *testing.T) {
	server := systemUpdateServer(readonlySystemUpdater(), systemUpdateIdentity(true)).Handler()
	tests := []struct {
		name        string
		method      string
		path        string
		body        string
		contentType string
		wantStatus  int
	}{
		{name: "unexpected status query", method: http.MethodGet, path: "/api/v2/admin/system/update-status?foo=bar", wantStatus: http.StatusBadRequest},
		{name: "version on update", method: http.MethodPost, path: "/api/v2/admin/system/update", body: `{"version":"v0.2.0"}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{name: "non json update", method: http.MethodPost, path: "/api/v2/admin/system/update", body: `{"targetVersion":"v0.2.0"}`, contentType: "text/plain", wantStatus: http.StatusUnsupportedMediaType},
		{name: "multiple json objects", method: http.MethodPost, path: "/api/v2/admin/system/update", body: `{"targetVersion":"v0.2.0"}{}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			request := systemUpdateHTTPReq(tc.method, tc.path, tc.body)
			if tc.contentType != "" {
				request.Header.Set("Content-Type", tc.contentType)
			}
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			if response.Code != tc.wantStatus {
				t.Fatalf("status=%d body=%s, want %d", response.Code, response.Body.String(), tc.wantStatus)
			}
		})
	}
}

func TestAdminSystemUpdateRoutesHappyPaths(t *testing.T) {
	var mu sync.Mutex
	dispatches := make([]map[string]any, 0, 2)
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/cloud/releases/latest" {
			writeAdminSystemReleaseJSON(w, map[string]any{"tag_name": "v0.2.0", "name": "Cloud v0.2.0", "body": "notes", "published_at": "2026-12-01T00:00:00Z", "html_url": "https://github.com/cloud/releases/v0.2.0"})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/repos/cloud/releases" {
			writeAdminSystemReleaseJSON(w, []map[string]any{
				{"tag_name": "v0.2.0", "name": "Cloud v0.2.0", "published_at": "2026-12-01T00:00:00Z", "html_url": "https://github.com/cloud/releases/v0.2.0"},
				{"tag_name": "v0.1.0", "name": "Cloud v0.1.0", "published_at": "2026-11-01T00:00:00Z", "html_url": "https://github.com/cloud/releases/v0.1.0"},
			})
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dispatches") {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			mu.Lock()
			dispatches = append(dispatches, payload)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs") {
			writeAdminSystemReleaseJSON(w, map[string]any{"workflow_runs": []any{}})
			return
		}
		http.NotFound(w, r)
	}))
	defer apiServer.Close()

	values := map[string]string{
		"OPL_SYSTEM_UPDATE_MODE":        sysupdate.ModeGitHub,
		"OPL_INSTANCE_UPGRADE_REPO":     "org/instance",
		"OPL_INSTANCE_UPGRADE_TOKEN":    "token",
		"OPL_INSTANCE_UPGRADE_WORKFLOW": "install-upgrade.yml",
	}
	currentNow := time.Now()
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return currentNow
	}
	updater := sysupdate.New(sysupdate.Config{Env: func(key string) string { return values[key] }, BaseURL: apiServer.URL, ReleaseRepo: "cloud", RunningVersion: "v0.1.0", Now: nowFn})
	server := systemUpdateServer(updater, systemUpdateIdentity(true)).Handler()

	statusResponse := httptest.NewRecorder()
	server.ServeHTTP(statusResponse, systemUpdateHTTPReq(http.MethodGet, "/api/v2/admin/system/update-status", ""))
	assertPrivateNoStore(t, statusResponse)
	if statusResponse.Code != http.StatusOK {
		t.Fatalf("status endpoint=%d body=%s", statusResponse.Code, statusResponse.Body.String())
	}
	var statusBody map[string]any
	if err := json.Unmarshal(statusResponse.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("status json: %v", err)
	}
	if statusBody["updateMode"] != sysupdate.ModeGitHub || statusBody["latestVersion"] != "v0.2.0" {
		t.Fatalf("status body=%v", statusBody)
	}

	updateResponse := httptest.NewRecorder()
	server.ServeHTTP(updateResponse, systemUpdateHTTPReq(http.MethodPost, "/api/v2/admin/system/update", `{"targetVersion":"v0.2.0"}`))
	assertPrivateNoStore(t, updateResponse)
	if updateResponse.Code != http.StatusOK || !strings.Contains(updateResponse.Body.String(), `"status":"dispatched"`) {
		t.Fatalf("update response=%d body=%s", updateResponse.Code, updateResponse.Body.String())
	}

	mu.Lock()
	currentNow = currentNow.Add(time.Minute)
	mu.Unlock()
	rollbackResponse := httptest.NewRecorder()
	server.ServeHTTP(rollbackResponse, systemUpdateHTTPReq(http.MethodPost, "/api/v2/admin/system/rollback", `{"version":"v0.1.0"}`))
	assertPrivateNoStore(t, rollbackResponse)
	if rollbackResponse.Code != http.StatusOK || !strings.Contains(rollbackResponse.Body.String(), `"targetVersion":"v0.1.0"`) {
		t.Fatalf("rollback response=%d body=%s", rollbackResponse.Code, rollbackResponse.Body.String())
	}
	mu.Lock()
	if len(dispatches) != 2 {
		t.Fatalf("dispatches=%v", dispatches)
	}
	mu.Unlock()

	exited := make(chan int, 1)
	inPlaceValues := map[string]string{"OPL_SYSTEM_UPDATE_MODE": sysupdate.ModeInPlace}
	restartServer := systemUpdateServer(sysupdate.New(sysupdate.Config{
		Env:            func(key string) string { return inPlaceValues[key] },
		ActiveBinPath:  filepath.Join(t.TempDir(), "opl-cloud"),
		RunningVersion: "v0.1.0",
		Now:            time.Now,
		Exit:           func(code int) { exited <- code },
	}), systemUpdateIdentity(true)).Handler()
	restartResponse := httptest.NewRecorder()
	restartServer.ServeHTTP(restartResponse, systemUpdateHTTPReq(http.MethodPost, "/api/v2/admin/system/restart", ""))
	assertPrivateNoStore(t, restartResponse)
	if restartResponse.Code != http.StatusOK || !strings.Contains(restartResponse.Body.String(), `"status":"restarting"`) {
		t.Fatalf("restart response=%d body=%s", restartResponse.Code, restartResponse.Body.String())
	}
	select {
	case code := <-exited:
		if code != 0 {
			t.Fatalf("exit code=%d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("restart did not call injected exit")
	}
}

func assertPrivateNoStore(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if got := response.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control=%q, want private, no-store", got)
	}
}

func writeAdminSystemReleaseJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
