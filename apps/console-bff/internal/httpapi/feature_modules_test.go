package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/featurecatalog"
)

type configurableFeatureProbe struct {
	featureOwnerProbe
	mu           sync.Mutex
	features     map[string]bool
	runtimeCalls int
}

func (p *configurableFeatureProbe) GetRuntimeFeatures(_ context.Context, r *api.GetRuntimeFeaturesRpcRequest, _ ...grpc.CallOption) (*api.RuntimeFeaturesResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runtime = r
	p.runtimeCalls++
	out := make(map[string]bool, len(p.features))
	for k, v := range p.features {
		out[k] = v
	}
	return &api.RuntimeFeaturesResponse{Features: out}, nil
}

func (p *configurableFeatureProbe) UpsertOperatorFeature(_ context.Context, r *api.UpsertOperatorFeatureRpcRequest, _ ...grpc.CallOption) (*api.OperatorFeatureEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upsert = r
	if p.features == nil {
		p.features = make(map[string]bool)
	}
	enabled := r.GetBody().GetEnabled()
	p.features[r.GetFeatureKey()] = enabled
	return &api.OperatorFeatureEntry{
		FeatureKey:     r.GetFeatureKey(),
		DisplayName:    r.GetFeatureKey(),
		Category:       "platform",
		ConfigSource:   "database",
		DefaultEnabled: true,
		Enabled:        enabled,
	}, nil
}

func TestModuleMuxAutomaticTelemetryAndErrorFiltering(t *testing.T) {
	owner := &featureOwnerProbe{}
	s := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: owner}, allowedIdentity())
	mux := http.NewServeMux()
	mod := s.module(mux, featurecatalog.CompanionServiceGrants, false)
	mod.HandleFunc("GET /ok", func(w http.ResponseWriter, r *http.Request) {
		recordResolvedActor(r.Context(), "actor-ok")
		w.WriteHeader(http.StatusOK)
	})
	mod.HandleFunc("GET /fail", func(w http.ResponseWriter, r *http.Request) {
		recordResolvedActor(r.Context(), "actor-fail")
		w.WriteHeader(http.StatusUnprocessableEntity)
	})

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /ok status=%d", rr.Code)
	}
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/fail", nil))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("GET /fail status=%d", rr.Code)
	}

	s.FlushTelemetry(t.Context())
	if len(owner.batches) != 1 {
		t.Fatalf("expected 1 telemetry batch (422 filtered out), got %d: %v", len(owner.batches), owner.batches)
	}
	got := owner.batches[0]
	if got.GetContext().GetActorId() != "actor-ok" || len(got.GetEvents()) != 1 || got.GetEvents()[0].GetFeatureKey() != featurecatalog.CompanionServiceGrants {
		t.Fatalf("unexpected telemetry batch: %v", got)
	}
}

func TestStatusRecorderPreservesFlusher(t *testing.T) {
	rr := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: rr}
	if _, err := rec.Write([]byte("header,row\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if err := http.NewResponseController(rec).Flush(); err != nil {
		t.Fatalf("Flush through statusRecorder failed: %v", err)
	}
	if !rr.Flushed || rec.status != http.StatusOK {
		t.Fatalf("flushed=%v status=%d", rr.Flushed, rec.status)
	}
}

func TestBFFModuleEnforcementUnauthenticated401AndCacheInvalidation(t *testing.T) {
	id := systemUpdateIdentity(true)
	id.decisions[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORFEATURE] = activationPlatformDecision(
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORFEATURE,
		api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
		featurecatalog.SystemSelfUpdate,
		"feature-upsert-authz",
	)
	probe := &configurableFeatureProbe{
		features: map[string]bool{
			featurecatalog.SystemSelfUpdate: false,
		},
	}
	handler := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}, id).Handler()

	// 1. Authenticated admin gets 422 while system_self_update is disabled.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, systemUpdateHTTPReq(http.MethodGet, "/api/v2/admin/system/update-status", ""))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when system_self_update disabled, got %d body=%s", rr.Code, rr.Body.String())
	}

	// 2. Unauthenticated caller still gets 401 even when disabled state is cached.
	anonReq := httptest.NewRequest(http.MethodGet, "/api/v2/admin/system/update-status", nil)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, anonReq)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous caller while disabled cached, got %d body=%s", rr.Code, rr.Body.String())
	}

	// 3. Operator re-enables system_self_update; cache is invalidated immediately.
	enableReq := systemUpdateHTTPReq(http.MethodPut, "/api/v2/operator/features/system_self_update", `{"enabled":true,"reason":"re-enable"}`)
	enableReq.Header.Set("Idempotency-Key", "enable-sys-update")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, enableReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT operator feature status=%d body=%s", rr.Code, rr.Body.String())
	}

	// 4. Subsequent request bypasses 422 gate and re-fetches updated feature map.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, systemUpdateHTTPReq(http.MethodGet, "/api/v2/admin/system/update-status", ""))
	if rr.Code == http.StatusUnprocessableEntity {
		t.Fatalf("expected gate to open after cache invalidation, got 422 body=%s", rr.Body.String())
	}
	probe.mu.Lock()
	calls := probe.runtimeCalls
	probe.mu.Unlock()
	if calls < 2 {
		t.Fatalf("expected cache invalidation to trigger fresh GetRuntimeFeatures, calls=%d", calls)
	}
}

func TestWorkspacesDisabledDoesNotBlockCoreOperatorOverviewOrSystemUpdateStatus(t *testing.T) {
	probe := &configurableFeatureProbe{
		features: map[string]bool{
			featurecatalog.WorkspacesAndAgents: false,
			featurecatalog.SystemSelfUpdate:    true,
		},
	}
	handler := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}, systemUpdateIdentity(true)).Handler()

	for _, path := range []string{"/api/v2/operator/overview", "/api/v2/admin/system/update-status"} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, systemUpdateHTTPReq(http.MethodGet, path, ""))
		if rr.Code == http.StatusUnprocessableEntity || strings.Contains(rr.Body.String(), "feature_disabled") {
			t.Fatalf("%s unexpectedly blocked when workspaces_and_agents disabled: status=%d body=%s", path, rr.Code, rr.Body.String())
		}
	}
}
