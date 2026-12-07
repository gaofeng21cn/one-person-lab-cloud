package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
)

type usageReportTenantProbe struct {
	api.TenantProductServiceClient
	request  *api.IngestCompanionServiceUsageReportRpcRequest
	rotation *api.RotateServiceTelemetryTokenRpcRequest
	replay   bool
}

func (p *usageReportTenantProbe) IngestCompanionServiceUsageReport(_ context.Context, r *api.IngestCompanionServiceUsageReportRpcRequest, _ ...grpc.CallOption) (*api.CompanionServiceUsageReportResponse, error) {
	p.request = r
	if r.GetBearerToken() != "fixture-token" {
		return nil, status.Error(codes.Unauthenticated, "invalid token")
	}
	if !r.GetWindowEnd().AsTime().After(r.GetWindowStart().AsTime()) {
		return nil, status.Error(codes.InvalidArgument, "invalid window")
	}
	return &api.CompanionServiceUsageReportResponse{Accepted: true, Deduplicated: p.replay}, nil
}

func (p *usageReportTenantProbe) RotateServiceTelemetryToken(_ context.Context, r *api.RotateServiceTelemetryTokenRpcRequest, _ ...grpc.CallOption) (*api.RotateServiceTelemetryTokenCommand, error) {
	p.rotation = r
	result := &api.RotateServiceTelemetryTokenCommand{OperationId: "fixture-operation", Status: "succeeded",
		Entry: &api.ServiceCatalogEntryReadback{ServiceId: r.GetServiceId(), HasTelemetryToken: true},
	}
	if !p.replay {
		result.IssuedTelemetryToken = proto.String("fixture-issued-token")
	}
	return result, nil
}

func TestCompanionUsageReportHTTP(t *testing.T) {
	const body = `{"service_id":"demo_service","reporter_id":"node-01","window_start":"2026-12-07T15:55:00Z","window_end":"2026-12-07T16:05:00Z","records":[{"actor_id":"1","session_count":2,"client_active_seconds":45,"host_online_seconds":300}]}`
	probe := &usageReportTenantProbe{}
	handler := (&Server{tenant: probe}).Handler()
	send := func(path, input, contentType string, cookie bool, authorization ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(input))
		req.Header.Set("Content-Type", contentType)
		for _, value := range authorization {
			req.Header.Add("Authorization", value)
		}
		if cookie {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Error("missing no-store")
		}
		return rec
	}
	for _, tc := range []struct {
		name, path, input, contentType string
		cookie                         bool
		auth                           []string
		code                           int
	}{
		{"query", companionUsageReportPath + "?x=1", body, "application/json", false, []string{"Bearer fixture-token"}, 400},
		{"cookie", companionUsageReportPath, body, "application/json", true, []string{"Bearer fixture-token"}, 401},
		{"missing header", companionUsageReportPath, body, "application/json", false, nil, 401},
		{"duplicate header", companionUsageReportPath, body, "application/json", false, []string{"Bearer fixture-token", "Bearer fixture-token"}, 401},
		{"malformed bearer", companionUsageReportPath, body, "application/json", false, []string{"Bearer fixture-token,other"}, 401},
		{"media type", companionUsageReportPath, body, "text/plain", false, []string{"Bearer fixture-token"}, 400},
		{"unknown field", companionUsageReportPath, strings.Replace(body, `"actor_id"`, `"actorId"`, 1), "application/json", false, []string{"Bearer fixture-token"}, 400},
		{"oversize", companionUsageReportPath, body + strings.Repeat(" ", companionUsageMaxBody), "application/json", false, []string{"Bearer fixture-token"}, 400},
		{"trailing JSON", companionUsageReportPath, body + " {}", "application/json", false, []string{"Bearer fixture-token"}, 400},
		{"wrong token", companionUsageReportPath, body, "application/json", false, []string{"Bearer wrong-token"}, 401},
		{"invalid window", companionUsageReportPath, strings.Replace(body, "16:05:00", "15:50:00", 1), "application/json", false, []string{"Bearer fixture-token"}, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := send(tc.path, tc.input, tc.contentType, tc.cookie, tc.auth...); got.Code != tc.code {
				t.Fatalf("status = %d want %d: %s", got.Code, tc.code, got.Body)
			}
		})
	}
	for _, replay := range []bool{false, true} {
		probe.replay = replay
		got := send(companionUsageReportPath, body, "application/json; charset=utf-8", false, "Bearer fixture-token")
		expected := `{"accepted":true,"deduplicated":false}`
		if replay {
			expected = `{"accepted":true,"deduplicated":true}`
		}
		if got.Code != 200 || strings.TrimSpace(got.Body.String()) != expected {
			t.Fatalf("status = %d, body = %s", got.Code, got.Body)
		}
		record := probe.request.GetRecords()[0]
		if record.GetClientActiveSeconds() != 45 || record.GetHostOnlineSeconds() != 300 || record.GetLastUsedAt() != nil {
			t.Fatal("owner did not receive independent duration fields and omitted timestamp")
		}
	}
	for _, limit := range []struct {
		name   string
		calls  int
		sameIP bool
	}{
		{"IP", companionUsageMaxPerIP, true}, {"service", companionUsageMaxPerSvc, false},
	} {
		t.Run(limit.name, func(t *testing.T) {
			handler := (&Server{tenant: probe}).Handler()
			for i := 0; i <= limit.calls; i++ {
				req := httptest.NewRequest(http.MethodPost, companionUsageReportPath, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer fixture-token")
				if !limit.sameIP {
					req.RemoteAddr = fmt.Sprintf("192.0.2.%d:4321", i+1)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if i < limit.calls && rec.Code != 200 || i == limit.calls && (rec.Code != 429 || rec.Header().Get("Retry-After") == "") {
					t.Fatalf("request %d: %d %s", i, rec.Code, rec.Body)
				}
			}
		})
	}
}

func TestRotateServiceTelemetryTokenHTTP(t *testing.T) {
	action := api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROTATEOPERATORSERVICETELEMETRYTOKEN
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			action: activationPlatformDecision(action, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "demo_service", "fixture-operation"),
		},
	}
	probe := &usageReportTenantProbe{}
	handler := (&Server{tenant: probe, identity: identity}).Handler()
	send := func(session, csrf, key bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/operator/services/demo_service/rotate-telemetry-token", strings.NewReader(`{"reason":"fixture rotation"}`))
		req.Header.Set("Content-Type", "application/json")
		if session {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
		}
		if csrf {
			req.Header.Set("X-CSRF-Token", "csrf-admin")
		}
		if key {
			req.Header.Set("Idempotency-Key", "fixture-idempotency-key")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	for _, guards := range []struct{ session, csrf, key bool }{
		{false, true, true}, {true, false, true}, {true, true, false},
	} {
		if rec := send(guards.session, guards.csrf, guards.key); rec.Code < 400 || probe.rotation != nil {
			t.Fatalf("write guards did not stop rotation: %d", rec.Code)
		}
	}
	for _, replay := range []bool{false, true} {
		probe.replay = replay
		rec := send(true, true, true)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"hasTelemetryToken":true`) ||
			strings.Contains(rec.Body.String(), "issuedTelemetryToken") == replay || rec.Header().Get("Cache-Control") != "private, no-store" ||
			probe.rotation.GetBody().GetReason() != "fixture rotation" {
			t.Fatalf("rotation response for replay=%t did not match the contract: %d", replay, rec.Code)
		}
	}
}
