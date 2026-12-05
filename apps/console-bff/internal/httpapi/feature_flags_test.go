package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	api "opl-cloud/packages/contracts/go/api"
)

type featureOwnerProbe struct {
	api.TenantProductServiceClient
	runtime  *api.GetRuntimeFeaturesRpcRequest
	list     *api.ListOperatorFeaturesRpcRequest
	upsert   *api.UpsertOperatorFeatureRpcRequest
	delete   *api.DeleteOperatorFeatureOverrideRpcRequest
	batches  []*api.RecordFeatureUsageBatchRpcRequest
	flushErr error
}

func (*featureOwnerProbe) entry() *api.OperatorFeatureEntry {
	return &api.OperatorFeatureEntry{FeatureKey: "announcements", DisplayName: "Announcement", Category: "platform", ConfigSource: "default", DefaultEnabled: true}
}

func (p *featureOwnerProbe) GetRuntimeFeatures(_ context.Context, r *api.GetRuntimeFeaturesRpcRequest, _ ...grpc.CallOption) (*api.RuntimeFeaturesResponse, error) {
	p.runtime = r
	return &api.RuntimeFeaturesResponse{Features: map[string]bool{"announcements": false}, Entries: []*api.RuntimeFeature{
		{FeatureKey: "announcements", Category: "platform", ConfigSource: "database", PrerequisiteMet: true},
	}}, nil
}
func (p *featureOwnerProbe) ListOperatorFeatures(_ context.Context, r *api.ListOperatorFeaturesRpcRequest, _ ...grpc.CallOption) (*api.OperatorFeatureListResponse, error) {
	p.list = r
	return &api.OperatorFeatureListResponse{Items: []*api.OperatorFeatureEntry{p.entry()}}, nil
}
func (p *featureOwnerProbe) UpsertOperatorFeature(_ context.Context, r *api.UpsertOperatorFeatureRpcRequest, _ ...grpc.CallOption) (*api.OperatorFeatureEntry, error) {
	p.upsert = r
	return p.entry(), nil
}
func (p *featureOwnerProbe) DeleteOperatorFeatureOverride(_ context.Context, r *api.DeleteOperatorFeatureOverrideRpcRequest, _ ...grpc.CallOption) (*api.OperatorFeatureEntry, error) {
	p.delete = r
	return p.entry(), nil
}
func (p *featureOwnerProbe) RecordFeatureUsageBatch(ctx context.Context, r *api.RecordFeatureUsageBatchRpcRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 3*time.Second {
		return nil, status.Error(codes.InvalidArgument, "invalid telemetry deadline")
	}
	p.batches = append(p.batches, r)
	return &emptypb.Empty{}, p.flushErr
}

func TestRuntimeFeaturesRequiresSessionAndProjectsDisabledState(t *testing.T) {
	owner := &featureOwnerProbe{}
	handler := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: owner}, allowedIdentity()).Handler()
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v2/runtime/features", nil))
	if rr.Code != 401 || owner.runtime != nil {
		t.Fatalf("anonymous runtime status=%d", rr.Code)
	}

	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, sessionRequest(http.MethodGet, "/api/v2/runtime/features"))
	var out struct {
		Features map[string]bool
		Entries  []struct {
			FeatureKey   string
			Enabled      bool
			ConfigSource string
		}
	}
	err := json.Unmarshal(rr.Body.Bytes(), &out)
	enabled, exists := out.Features["announcements"]
	if err != nil || rr.Code != 200 || owner.runtime.GetContext().GetActorId() != "actor-1" || !exists || enabled ||
		len(out.Entries) != 1 || out.Entries[0].Enabled || out.Entries[0].ConfigSource != "database" {
		t.Fatalf("runtime features status=%d body=%s err=%v", rr.Code, rr.Body, err)
	}
}

func TestOperatorFeatureRoutesRequirePlatformAuthorizationAndWriteGuards(t *testing.T) {
	owner := &featureOwnerProbe{}
	const list = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORFEATURES
	const put = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORFEATURE
	const del = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATORFEATUREOVERRIDE
	id := allowedIdentity()
	for _, action := range []api.AuthorizationActionEnum{list, put, del} {
		d := proto.Clone(id.decision).(*api.AuthorizationDecision)
		d.Scope = &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}}
		d.AudienceOwner = api.OwnerEnum_OWNER_ENUM_TENANT
		d.Action = action
		d.Resource = &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM}
		if action != list {
			d.Resource.Id = proto.String("announcements")
		}
		id.decisions[action] = d
	}
	handler := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: owner}, id).Handler()
	execute := func(method, path, body string, set func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-1"})
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", "csrf-1")
		r.Header.Set("Idempotency-Key", "feature-test")
		r.Header.Set("Origin", "http://example.com")
		if set != nil {
			set(r)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		return rr
	}
	rr := execute(http.MethodGet, "/api/v2/operator/features?windowDays=180", "", nil)
	if rr.Code != 200 || owner.list.GetContext().GetScope().GetPlatform() == nil || !strings.Contains(rr.Body.String(), `"calls30d":0`) {
		t.Fatalf("operator list status=%d body=%s", rr.Code, rr.Body)
	}
	featurePath := "/api/v2/operator/features/announcements"
	for _, tc := range []struct {
		name, method, body string
		change             func(*http.Request)
		want               int
	}{
		{"PUT requires enabled", http.MethodPut, `{}`, nil, 400},
		{"PUT requires CSRF", http.MethodPut, `{"enabled":false}`, func(r *http.Request) { r.Header.Del("X-CSRF-Token") }, 403},
		{"DELETE requires idempotency", http.MethodDelete, "", func(r *http.Request) { r.Header.Del("Idempotency-Key") }, 400},
		{"DELETE rejects cross-origin", http.MethodDelete, "", func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.test") }, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := execute(tc.method, featurePath, tc.body, tc.change)
			if rr.Code != tc.want || owner.upsert != nil || owner.delete != nil {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
			}
		})
	}
	rr = execute(http.MethodPut, featurePath, `{"enabled":false,"reason":"maintenance"}`, nil)
	if rr.Code != 200 || owner.upsert.GetBody().Enabled == nil || owner.upsert.GetBody().GetEnabled() || owner.upsert.GetContext().GetIdempotencyKey() != "feature-test" {
		t.Fatalf("PUT status=%d body=%s forward=%v", rr.Code, rr.Body, owner.upsert)
	}
	rr = execute(http.MethodDelete, featurePath, "", nil)
	if rr.Code != 200 || owner.delete.GetFeatureKey() != "announcements" {
		t.Fatalf("DELETE status=%d body=%s", rr.Code, rr.Body)
	}
	delete(id.decisions, del)
	owner.delete = nil
	rr = execute(http.MethodDelete, featurePath, "", nil)
	if rr.Code != 403 || owner.delete != nil {
		t.Fatalf("denied DELETE status=%d body=%s", rr.Code, rr.Body)
	}
}

func TestFeatureTelemetryBatchesByShanghaiDayAndActorAndFailsOpen(t *testing.T) {
	owner := &featureOwnerProbe{flushErr: status.Error(codes.Unavailable, "telemetry offline")}
	s := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: owner}, allowedIdentity())
	call := &api.CallContext{ActorId: "actor-1", SessionId: proto.String("credential")}
	s.recordFeatureUsage(call, "announcements")
	s.recordFeatureUsage(call, "announcements")
	s.recordFeatureUsage(call, "usage_archive_export")
	s.recordFeatureActor("", "oidc_provider")
	if len(owner.batches) != 0 {
		t.Fatal("telemetry called its owner synchronously")
	}
	s.FlushTelemetry(t.Context())
	if len(owner.batches) != 2 {
		t.Fatalf("batches=%v", owner.batches)
	}
	counts := map[string]int64{}
	for _, batch := range owner.batches {
		if batch.GetContext().GetSessionId() != "" {
			t.Fatal("session leaked into telemetry")
		}
		for _, event := range batch.GetEvents() {
			if batch.GetBucketDate() != event.GetLastUsedAt().AsTime().In(featureUsageLocation).Format("2006-01-02") {
				t.Fatalf("invalid Shanghai bucket: %v", batch)
			}
			counts[batch.GetContext().GetActorId()+"/"+event.GetFeatureKey()] = event.GetEventCount()
		}
	}
	if counts["actor-1/announcements"] != 2 || counts["actor-1/usage_archive_export"] != 1 || counts["_anonymous/oidc_provider"] != 1 {
		t.Fatalf("counts=%v", counts)
	}
	s.FlushTelemetry(t.Context())
	if len(owner.batches) != 2 {
		t.Fatal("failed telemetry was retried")
	}
	s.recordFeatureUsage(call, "announcements")
	s.FlushTelemetry(t.Context())
	if len(owner.batches) != 3 || owner.batches[2].GetEvents()[0].GetEventCount() != 1 {
		t.Fatal("new counters did not flush")
	}
}
