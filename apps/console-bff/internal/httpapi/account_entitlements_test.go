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
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
)

type accountEntitlementsTenantProbe struct {
	api.TenantProductServiceClient
	relayResp   *api.LinkRelayEntitlementReadback
	relayErr    error
	relayCall   *api.CallContext
	serviceResp *api.ServiceEntitlementList
	serviceErr  error
	serviceCall *api.CallContext
	pkgResp     *api.CallerPackageEntitlementsReadback
	pkgErr      error
	pkgCall     *api.CallContext
}

func (p *accountEntitlementsTenantProbe) ReadCallerLinkRelayEntitlement(ctx context.Context, r *api.ReadCallerLinkRelayEntitlementRpcRequest, _ ...grpc.CallOption) (*api.LinkRelayEntitlementReadback, error) {
	p.relayCall = r.GetContext()
	_ = ctx
	return p.relayResp, p.relayErr
}

func (p *accountEntitlementsTenantProbe) ListCallerServiceEntitlements(ctx context.Context, r *api.ListCallerServiceEntitlementsRpcRequest, _ ...grpc.CallOption) (*api.ServiceEntitlementList, error) {
	p.serviceCall = r.GetContext()
	_ = ctx
	return p.serviceResp, p.serviceErr
}

func (p *accountEntitlementsTenantProbe) ListCallerPackageEntitlements(ctx context.Context, r *api.ListCallerPackageEntitlementsRpcRequest, _ ...grpc.CallOption) (*api.CallerPackageEntitlementsReadback, error) {
	p.pkgCall = r.GetContext()
	_ = ctx
	return p.pkgResp, p.pkgErr
}

func TestCallerAccountEntitlementsGuardsAndParallelAggregation(t *testing.T) {
	now := timestamppb.New(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	limits, err := structpb.NewStruct(map[string]any{"max_sites": 10})
	if err != nil {
		t.Fatal(err)
	}
	probe := &accountEntitlementsTenantProbe{
		relayResp: &api.LinkRelayEntitlementReadback{
			ActorId:          "1042",
			LinkRelayEnabled: true,
			IsBootstrapAdmin: false,
			IsPlatformAdmin:  true,
			UpdatedAt:        now,
		},
		serviceResp: &api.ServiceEntitlementList{
			Items: []*api.ServiceEntitlementReadback{
				{
					ActorId:          "1042",
					ServiceId:        "netfleet_cloud",
					AdmissionMode:    "active_gateway_default_with_overrides",
					Enabled:          true,
					EffectiveEnabled: true,
					Role:             "vip",
					Origin:           "https://netfleet.example.test",
					Limits:           limits,
					ExpiresAt:        now,
				},
			},
		},
		pkgResp: &api.CallerPackageEntitlementsReadback{
			ActorId: "1042",
			Items: []*api.OperatorPackageEntitlement{
				{PackageId: "occ", Enabled: true, Reason: "paid_customer", UpdatedAt: now},
			},
		},
	}
	shaHex := strings.Repeat("a", 64)
	catalogJSON := `[{"packageId":"occ","displayName":"OPL Claude Code","summary":"Restricted CLI archive","version":"1.2.3","sha256":"` + shaHex + `","sizeBytes":2048,"filename":"occ-1.2.3.tar.gz","blobUrl":"https://ghcr.io/v2/gaofeng21cn/occ-pkg/blobs/sha256:` + shaHex + `"}]`
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "1042", TenantId: ptr("tenant-1042"), CsrfToken: "csrf-1042"},
	}
	handler := (&Server{
		identity: identity,
		tenant:   probe,
		getenv: mapEnv(map[string]string{
			softwarePackagesEnv:         catalogJSON,
			softwareRegistryUsernameEnv: "secret-bot",
			softwareRegistryTokenEnv:    "ghcr_secret_token",
		}),
	}).Handler()

	// 1. Unauthenticated / query / cross-site / nil-tenant guards.
	unauthRec := httptest.NewRecorder()
	handler.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/v2/account/entitlements", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d want 401", unauthRec.Code)
	}

	queryReq := httptest.NewRequest(http.MethodGet, "/api/v2/account/entitlements?actorId=other", nil)
	queryReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-caller"})
	queryRec := httptest.NewRecorder()
	handler.ServeHTTP(queryRec, queryReq)
	if queryRec.Code != http.StatusBadRequest {
		t.Fatalf("query status=%d want 400", queryRec.Code)
	}

	crossReq := httptest.NewRequest(http.MethodGet, "/api/v2/account/entitlements", nil)
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRec := httptest.NewRecorder()
	handler.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-site status=%d want 403", crossRec.Code)
	}

	nilTenantRec := httptest.NewRecorder()
	nilTenantReq := httptest.NewRequest(http.MethodGet, "/api/v2/account/entitlements", nil)
	nilTenantReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-caller"})
	(&Server{identity: identity}).Handler().ServeHTTP(nilTenantRec, nilTenantReq)
	if nilTenantRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil tenant status=%d want 503", nilTenantRec.Code)
	}

	// 2. Full success response + cloned CallContext per concurrent owner call + no secret leakage.
	req := httptest.NewRequest(http.MethodGet, "/api/v2/account/entitlements", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-caller"})
	req.Header.Set("X-Actor-ID", "forged-actor")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v2/account/entitlements status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unexpected Cache-Control: %v", rec.Header())
	}
	rawBody := rec.Body.String()
	for _, forbidden := range []string{"secret-bot", "ghcr_secret_token", "blobUrl", "forged-actor"} {
		if strings.Contains(rawBody, forbidden) {
			t.Fatalf("response leaked internal/forged token %q: %s", forbidden, rawBody)
		}
	}
	if probe.relayCall == nil || probe.serviceCall == nil || probe.pkgCall == nil {
		t.Fatalf("missing parallel RPC calls: relay=%v svc=%v pkg=%v", probe.relayCall, probe.serviceCall, probe.pkgCall)
	}
	if probe.relayCall == probe.serviceCall || probe.serviceCall == probe.pkgCall || probe.relayCall == probe.pkgCall {
		t.Fatal("parallel fan-out reused mutable CallContext pointer across goroutines")
	}
	if probe.relayCall.GetActorId() != "1042" || probe.serviceCall.GetActorId() != "1042" || probe.pkgCall.GetActorId() != "1042" {
		t.Fatalf("unexpected actorId across cloned CallContexts")
	}

	var payload struct {
		ActorID            string `json:"actorId"`
		HasWorkspaceTenant bool   `json:"hasWorkspaceTenant"`
		LinkRelay          struct {
			Available       bool `json:"available"`
			Enabled         bool `json:"enabled"`
			IsPlatformAdmin bool `json:"isPlatformAdmin"`
		} `json:"linkRelay"`
		Services struct {
			Available bool `json:"available"`
			Items     []struct {
				ServiceID        string         `json:"serviceId"`
				EffectiveEnabled bool           `json:"effectiveEnabled"`
				Origin           string         `json:"origin"`
				Role             string         `json:"role"`
				Limits           map[string]any `json:"limits"`
			} `json:"items"`
		} `json:"services"`
		SoftwarePackages struct {
			Available         bool `json:"available"`
			CatalogConfigured bool `json:"catalogConfigured"`
			Items             []struct {
				PackageID        string `json:"packageId"`
				Enabled          bool   `json:"enabled"`
				CatalogAvailable bool   `json:"catalogAvailable"`
				DisplayName      string `json:"displayName"`
				Sha256           string `json:"sha256"`
			} `json:"items"`
		} `json:"softwarePackages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ActorID != "1042" || !payload.HasWorkspaceTenant || !payload.LinkRelay.Available || !payload.LinkRelay.Enabled || !payload.LinkRelay.IsPlatformAdmin {
		t.Fatalf("unexpected linkRelay/identity projection: %+v", payload)
	}
	if !payload.Services.Available || len(payload.Services.Items) != 1 || payload.Services.Items[0].ServiceID != "netfleet_cloud" || !payload.Services.Items[0].EffectiveEnabled || payload.Services.Items[0].Limits["max_sites"] != float64(10) {
		t.Fatalf("unexpected services projection: %+v", payload.Services)
	}
	if !payload.SoftwarePackages.Available || !payload.SoftwarePackages.CatalogConfigured || len(payload.SoftwarePackages.Items) != 1 || payload.SoftwarePackages.Items[0].Sha256 != shaHex {
		t.Fatalf("unexpected softwarePackages projection: %+v", payload.SoftwarePackages)
	}

	// 3. Per-source failure isolation & gateway-only caller flag.
	probe.relayErr = status.Error(codes.Internal, "link relay down")
	probe.serviceErr = status.Error(codes.Unavailable, "services down")
	identity.session = &api.Session{ActorId: "1042", TenantId: nil, CsrfToken: "csrf-1042"}
	isoReq := httptest.NewRequest(http.MethodGet, "/api/v2/account/entitlements", nil)
	isoReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-caller"})
	isoRec := httptest.NewRecorder()
	handler.ServeHTTP(isoRec, isoReq)
	if isoRec.Code != http.StatusOK {
		t.Fatalf("isolated partial failure status=%d body=%s", isoRec.Code, isoRec.Body.String())
	}
	var isoPayload struct {
		HasWorkspaceTenant bool `json:"hasWorkspaceTenant"`
		LinkRelay          struct {
			Available  bool   `json:"available"`
			ReasonCode string `json:"reasonCode"`
		} `json:"linkRelay"`
		Services struct {
			Available  bool   `json:"available"`
			ReasonCode string `json:"reasonCode"`
			Items      []any  `json:"items"`
		} `json:"services"`
		SoftwarePackages struct {
			Available bool `json:"available"`
			Items     []struct {
				PackageID string `json:"packageId"`
			} `json:"items"`
		} `json:"softwarePackages"`
	}
	if err := json.Unmarshal(isoRec.Body.Bytes(), &isoPayload); err != nil {
		t.Fatal(err)
	}
	if isoPayload.HasWorkspaceTenant || isoPayload.LinkRelay.Available || isoPayload.LinkRelay.ReasonCode != "owner_unavailable" || isoPayload.Services.Available || isoPayload.Services.ReasonCode != "owner_unavailable" || len(isoPayload.Services.Items) != 0 || !isoPayload.SoftwarePackages.Available || len(isoPayload.SoftwarePackages.Items) != 1 {
		t.Fatalf("unexpected partial failure payload: %+v", isoPayload)
	}
	_ = clients.CallContext(context.Background())
}
