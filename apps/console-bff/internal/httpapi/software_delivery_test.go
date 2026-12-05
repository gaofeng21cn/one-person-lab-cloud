package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

type softwareTenantProbe struct {
	api.TenantProductServiceClient
	listResp    *api.OperatorGatewayAccountPage
	setReq      *api.SetPackageEntitlementRpcRequest
	callerReq   *api.ListCallerPackageEntitlementsRpcRequest
	callerItems []*api.OperatorPackageEntitlement
}

func (p *softwareTenantProbe) ListOperatorAccounts(_ context.Context, _ *api.ListOperatorAccountsRpcRequest, _ ...grpc.CallOption) (*api.OperatorGatewayAccountPage, error) {
	return p.listResp, nil
}

func (p *softwareTenantProbe) ListServiceEntitlements(_ context.Context, _ *api.ListServiceEntitlementsRpcRequest, _ ...grpc.CallOption) (*api.ServiceEntitlementList, error) {
	return &api.ServiceEntitlementList{}, nil
}

func (p *softwareTenantProbe) SetPackageEntitlement(_ context.Context, r *api.SetPackageEntitlementRpcRequest, _ ...grpc.CallOption) (*api.PackageEntitlementCommand, error) {
	p.setReq = r
	return &api.PackageEntitlementCommand{
		OperationId: "pkg-entitlement-op-1",
		AccountId:   r.GetTargetActorId(),
		PackageId:   r.GetBody().GetPackageId(),
		Status:      "succeeded",
		Enabled:     r.GetBody().GetEnabled(),
		ExpiresAt:   r.GetBody().GetExpiresAt(),
	}, nil
}

func (p *softwareTenantProbe) ListCallerPackageEntitlements(_ context.Context, r *api.ListCallerPackageEntitlementsRpcRequest, _ ...grpc.CallOption) (*api.CallerPackageEntitlementsReadback, error) {
	p.callerReq = r
	return &api.CallerPackageEntitlementsReadback{
		ActorId: "1042",
		Email:   "caller@example.test",
		Items:   p.callerItems,
	}, nil
}

func (p *softwareTenantProbe) GetRuntimeFeatures(_ context.Context, _ *api.GetRuntimeFeaturesRpcRequest, _ ...grpc.CallOption) (*api.RuntimeFeaturesResponse, error) {
	return &api.RuntimeFeaturesResponse{}, nil
}

func mapEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func TestOperatorPackageEntitlementWriteProjectionAndCatalog(t *testing.T) {
	now := timestamppb.New(time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC))
	tenant := &softwareTenantProbe{
		listResp: &api.OperatorGatewayAccountPage{
			Total:    1,
			Page:     1,
			PageSize: 20,
			Items: []*api.OperatorGatewayAccount{
				{
					ActorId:          "45",
					Email:            "software-user@example.test",
					Status:           "active",
					GatewayUpdatedAt: now,
					PackageEntitlements: []*api.OperatorPackageEntitlement{
						{
							PackageId: "occ",
							Enabled:   true,
							Reason:    "operator_requested",
							UpdatedAt: now,
						},
					},
				},
			},
		},
	}
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", TenantId: ptr("ignored"), CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			operatorPrivilegeAction: activationPlatformDecision(operatorPrivilegeAction, api.OwnerEnum_OWNER_ENUM_CAPABILITY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", "op-priv-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS:         activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "", "op-list-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETPACKAGEENTITLEMENT:        activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETPACKAGEENTITLEMENT, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "45", "op-pkg-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSOFTWAREPACKAGES: activationPlatformDecision(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSOFTWAREPACKAGES, api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, "", "op-cat-1"),
		},
	}
	catalogJSON := `[{"packageId":"occ","displayName":"OPL Claude Code","summary":"Restricted CLI archive","version":"1.2.0","sha256":"` + strings.Repeat("a", 64) + `","sizeBytes":123,"repository":"gaofeng21cn/occ-pkg"}]`
	srv := &Server{
		identity: identity,
		tenant:   tenant,
		getenv: mapEnv(map[string]string{
			softwarePackagesEnv:         catalogJSON,
			softwareRegistryUsernameEnv: "secret-bot",
			softwareRegistryTokenEnv:    "ghp_supersecret_token_never_leak",
		}),
	}
	handler := srv.Handler()

	// 1. Accounts projection includes packageEntitlements.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/accounts", nil)
	getReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, getReq)
	if getRes.Code != http.StatusOK {
		t.Fatalf("GET accounts status=%d body=%s", getRes.Code, getRes.Body.String())
	}
	var listPayload struct {
		Data struct {
			Items []struct {
				PackageEntitlements []struct {
					PackageID string `json:"packageId"`
					Enabled   bool   `json:"enabled"`
				} `json:"packageEntitlements"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(getRes.Body.Bytes(), &listPayload); err != nil {
		t.Fatal(err)
	}
	if len(listPayload.Data.Items) != 1 || len(listPayload.Data.Items[0].PackageEntitlements) != 1 || listPayload.Data.Items[0].PackageEntitlements[0].PackageID != "occ" || !listPayload.Data.Items[0].PackageEntitlements[0].Enabled {
		t.Fatalf("unexpected packageEntitlements projection: %+v", listPayload.Data.Items)
	}

	// 2. Catalog read returns public metadata without secrets or repository internals.
	catReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/software-packages", nil)
	catReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	catRes := httptest.NewRecorder()
	handler.ServeHTTP(catRes, catReq)
	if catRes.Code != http.StatusOK {
		t.Fatalf("GET catalog status=%d body=%s", catRes.Code, catRes.Body.String())
	}
	if strings.Contains(catRes.Body.String(), "ghp_supersecret") || strings.Contains(catRes.Body.String(), "secret-bot") || strings.Contains(catRes.Body.String(), "repository") {
		t.Fatalf("catalog response leaked registry internals: %s", catRes.Body.String())
	}

	// 3. Operator package entitlement write validates strict JSON & forwards to Tenant owner.
	writeReq := httptest.NewRequest(http.MethodPost, "/api/v2/operator/accounts/45/package-entitlements",
		strings.NewReader(`{"confirmationAccountId":"45","packageId":"occ","enabled":true,"reason":"grant_occ"}`))
	writeReq.Header.Set("Content-Type", "application/json")
	writeReq.Header.Set("X-CSRF-Token", "csrf-admin")
	writeReq.Header.Set("Idempotency-Key", "pkg-idem-1")
	writeReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	writeRes := httptest.NewRecorder()
	handler.ServeHTTP(writeRes, writeReq)
	if writeRes.Code != http.StatusOK {
		t.Fatalf("POST package-entitlements status=%d body=%s", writeRes.Code, writeRes.Body.String())
	}
	if tenant.setReq == nil || tenant.setReq.GetTargetActorId() != "45" || tenant.setReq.GetBody().GetPackageId() != "occ" || !tenant.setReq.GetBody().GetEnabled() {
		t.Fatalf("unexpected SetPackageEntitlement request: %+v", tenant.setReq)
	}

	// 4. Unconfigured catalog returns configured=false cleanly.
	srvUnconfigured := (&Server{identity: identity, tenant: tenant, getenv: mapEnv(nil)}).Handler()
	catEmptyReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/software-packages", nil)
	catEmptyReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	catEmptyRes := httptest.NewRecorder()
	srvUnconfigured.ServeHTTP(catEmptyRes, catEmptyReq)
	if catEmptyRes.Code != http.StatusOK || !strings.Contains(catEmptyRes.Body.String(), `"configured":false`) {
		t.Fatalf("expected configured=false catalog response, got %d %s", catEmptyRes.Code, catEmptyRes.Body.String())
	}
}

func TestStage1SoftwareDeliveryGHCRChallengeCacheAndSecurity(t *testing.T) {
	payloadBytes := []byte("OPL-RESTRICTED-PACKAGE-ARCHIVE-V1.2.3\n")
	payloadSum := sha256.Sum256(payloadBytes)
	payloadSHA := hex.EncodeToString(payloadSum[:])

	var tokenCalls atomic.Int32
	var blobCalls atomic.Int32
	var serveCorrupted atomic.Bool

	var registryMux = http.NewServeMux()
	var upstream *httptest.Server
	registryMux.HandleFunc("GET /token", func(w http.ResponseWriter, r *http.Request) {
		user, pass, hasBasic := r.BasicAuth()
		if !hasBasic || user != "ghcr-reader" || pass != "ghcr-secret" {
			http.Error(w, "invalid basic auth", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("service") != "ghcr.io" || !strings.Contains(r.URL.Query().Get("scope"), "repository:gaofeng21cn/occ-pkg:pull") {
			http.Error(w, "unexpected token scope/service", http.StatusBadRequest)
			return
		}
		tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"oci-short-lived-token"}`))
	})
	registryMux.HandleFunc("GET /v2/gaofeng21cn/occ-pkg/blobs/{digest}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer oci-short-lived-token" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="ghcr.io",scope="repository:gaofeng21cn/occ-pkg:pull"`, upstream.URL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		blobCalls.Add(1)
		if serveCorrupted.Load() {
			_, _ = w.Write([]byte("CORRUPTED-TAMPERED-ARCHIVE"))
			return
		}
		_, _ = w.Write(payloadBytes)
	})
	upstream = httptest.NewServer(registryMux)
	defer upstream.Close()

	cacheRoot := t.TempDir()
	catalogJSON := fmt.Sprintf(
		`[{"packageId":"occ","displayName":"OPL Claude Code","summary":"Restricted CLI archive","version":"1.2.3","sha256":"%s","sizeBytes":%d,"filename":"occ-1.2.3.tar.gz","blobUrl":"%s/v2/gaofeng21cn/occ-pkg/blobs/sha256:%s"}]`,
		payloadSHA, len(payloadBytes), upstream.URL, payloadSHA,
	)
	tenant := &softwareTenantProbe{
		callerItems: []*api.OperatorPackageEntitlement{
			{PackageId: "occ", Enabled: true, Reason: "paid_customer"},
		},
	}
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "1042", CsrfToken: "csrf-caller"},
	}
	srv := &Server{
		identity:           identity,
		tenant:             tenant,
		softwareHTTPClient: upstream.Client(),
		getenv: mapEnv(map[string]string{
			softwarePackagesEnv:         catalogJSON,
			softwareRegistryUsernameEnv: "ghcr-reader",
			softwareRegistryTokenEnv:    "ghcr-secret",
			softwareCacheRootEnv:        cacheRoot,
		}),
	}
	handler := srv.Handler()

	// 1. Cross-site request to entitlements is rejected before auth.
	crossReq := httptest.NewRequest(http.MethodGet, "/api/v2/software/entitlements", nil)
	crossReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossRes := httptest.NewRecorder()
	handler.ServeHTTP(crossRes, crossReq)
	if crossRes.Code != http.StatusForbidden {
		t.Fatalf("cross-site entitlements status=%d want 403", crossRes.Code)
	}

	// 2. Bearer entitlements read merges catalog metadata cleanly.
	entReq := httptest.NewRequest(http.MethodGet, "/api/v2/software/entitlements", nil)
	entReq.Header.Set("Authorization", "Bearer gw-token-1")
	entRes := httptest.NewRecorder()
	handler.ServeHTTP(entRes, entReq)
	if entRes.Code != http.StatusOK || !strings.Contains(entRes.Body.String(), `"catalogAvailable":true`) || !strings.Contains(entRes.Body.String(), payloadSHA) {
		t.Fatalf("GET software/entitlements failed: status=%d body=%s", entRes.Code, entRes.Body.String())
	}

	// 3. First Bearer download triggers OCI Bearer challenge, verifies sha256, caches on PVC, and streams archive.
	dlReq1 := httptest.NewRequest(http.MethodPost, "/api/v2/software/packages/occ/download", nil)
	dlReq1.Header.Set("Authorization", "Bearer gw-token-1")
	dlRes1 := httptest.NewRecorder()
	handler.ServeHTTP(dlRes1, dlReq1)
	if dlRes1.Code != http.StatusOK || dlRes1.Body.String() != string(payloadBytes) {
		t.Fatalf("first download failed: status=%d body=%q", dlRes1.Code, dlRes1.Body.String())
	}
	if dlRes1.Header().Get("X-Content-Sha256") != payloadSHA || dlRes1.Header().Get("Content-Disposition") != `attachment; filename="occ-1.2.3.tar.gz"` {
		t.Fatalf("unexpected download headers: %v", dlRes1.Header())
	}
	if tokenCalls.Load() != 1 || blobCalls.Load() != 1 {
		t.Fatalf("expected 1 token & 1 blob call on cache miss, got token=%d blob=%d", tokenCalls.Load(), blobCalls.Load())
	}

	// 4. Second download hits PVC cache without calling upstream registry again.
	dlReq2 := httptest.NewRequest(http.MethodPost, "/api/v2/software/packages/occ/download", nil)
	dlReq2.Header.Set("Authorization", "Bearer gw-token-1")
	dlRes2 := httptest.NewRecorder()
	handler.ServeHTTP(dlRes2, dlReq2)
	if dlRes2.Code != http.StatusOK || dlRes2.Body.String() != string(payloadBytes) {
		t.Fatalf("cached download failed: status=%d body=%q", dlRes2.Code, dlRes2.Body.String())
	}
	if blobCalls.Load() != 1 {
		t.Fatalf("expected cached hit without upstream blob fetch, got blobCalls=%d", blobCalls.Load())
	}

	// 5. Session download requires CSRF header.
	csrfFailReq := httptest.NewRequest(http.MethodPost, "/api/v2/software/packages/occ/download", nil)
	csrfFailReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-caller"})
	csrfFailRes := httptest.NewRecorder()
	handler.ServeHTTP(csrfFailRes, csrfFailReq)
	if csrfFailRes.Code != http.StatusForbidden {
		t.Fatalf("session download without CSRF status=%d want 403", csrfFailRes.Code)
	}

	// 6. Unentitled package download fails closed with 403 without fetching upstream.
	deniedReq := httptest.NewRequest(http.MethodPost, "/api/v2/software/packages/glkvm-native/download", nil)
	deniedReq.Header.Set("Authorization", "Bearer gw-token-1")
	deniedRes := httptest.NewRecorder()
	handler.ServeHTTP(deniedRes, deniedReq)
	if deniedRes.Code != http.StatusForbidden {
		t.Fatalf("unentitled package status=%d want 403", deniedRes.Code)
	}

	// 7. Digest corruption fails closed with 502 and leaves zero cached file.
	serveCorrupted.Store(true)
	if err := os.Remove(filepath.Join(cacheRoot, "blobs", "sha256", payloadSHA)); err != nil {
		t.Fatal(err)
	}
	corruptReq := httptest.NewRequest(http.MethodPost, "/api/v2/software/packages/occ/download", nil)
	corruptReq.Header.Set("Authorization", "Bearer gw-token-1")
	corruptRes := httptest.NewRecorder()
	handler.ServeHTTP(corruptRes, corruptReq)
	if corruptRes.Code != http.StatusBadGateway {
		t.Fatalf("corrupted digest status=%d want 502 body=%s", corruptRes.Code, corruptRes.Body.String())
	}
	entries, err := os.ReadDir(filepath.Join(cacheRoot, "blobs", "sha256"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected corrupted temp file cleanup leaving 0 files, got entries=%v err=%v", entries, err)
	}

	// 8. Missing OPL_SOFTWARE_CACHE_ROOT fails closed with 503.
	noCacheSrv := &Server{
		identity:           identity,
		tenant:             tenant,
		softwareHTTPClient: upstream.Client(),
		getenv:             mapEnv(map[string]string{softwarePackagesEnv: catalogJSON}),
	}
	noCacheReq := httptest.NewRequest(http.MethodPost, "/api/v2/software/packages/occ/download", nil)
	noCacheReq.Header.Set("Authorization", "Bearer gw-token-1")
	noCacheRes := httptest.NewRecorder()
	noCacheSrv.Handler().ServeHTTP(noCacheRes, noCacheReq)
	if noCacheRes.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured cache status=%d want 503", noCacheRes.Code)
	}
}

func TestRemoteSoftwareCatalogAutoDiscoveryVerificationCacheAndDownload(t *testing.T) {
	glkvmArchive := []byte("OPL-GLKVM-NATIVE-V0.1.9-ARCHIVE\n")
	glkvmSum := sha256.Sum256(glkvmArchive)
	glkvmSHA := hex.EncodeToString(glkvmSum[:])

	occArchive := []byte("OPL-OCC-V0.2.7-ARCHIVE\n")
	occSum := sha256.Sum256(occArchive)
	occSHA := hex.EncodeToString(occSum[:])

	iphoneArchive := []byte("OPL-IPHONE-STEWARD-V0.2.11-ARCHIVE\n")
	iphoneSum := sha256.Sum256(iphoneArchive)
	iphoneSHA := hex.EncodeToString(iphoneSum[:])

	makePayload := func(id, version, archiveHex string) ([]byte, string) {
		raw, err := json.Marshal(map[string]any{
			"package_format":  "v2",
			"package_id":      id,
			"package_version": version,
			"archive_sha256":  "sha256:" + archiveHex,
		})
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		return raw, "sha256:" + hex.EncodeToString(sum[:])
	}

	occPayload, occPayloadSHA := makePayload("occ", "0.2.7", occSHA)
	glkvmPayload, glkvmPayloadSHA := makePayload("glkvm-native", "0.1.9", glkvmSHA)
	iphonePayload, iphonePayloadSHA := makePayload("iphone-steward", "0.2.11", iphoneSHA)

	var catalogHits atomic.Int32
	var catalogFail atomic.Bool
	var tamperPayload atomic.Bool
	var registryBlobHits atomic.Int32

	var upstream *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /catalog/catalog-index.json", func(w http.ResponseWriter, r *http.Request) {
		catalogHits.Add(1)
		if catalogFail.Load() {
			http.Error(w, "upstream catalog down", http.StatusBadGateway)
			return
		}
		index := map[string]any{
			"schema_version": "opl_software_catalog_index.v1",
			"catalog_id":     "public-registry:opl",
			"packages": []any{
				map[string]any{
					"package_id": "mas",
					"visibility": "public",
					"manifest": map[string]any{
						"display_name": "Med AutoScience",
						"v2_release": map[string]any{
							"version":              "0.3.7",
							"payload_manifest_ref": "payloads/mas-0.3.7.json",
							"payload_sha256":       "sha256:" + strings.Repeat("b", 64),
						},
					},
				},
				map[string]any{
					"package_id": "occ",
					"visibility": "authorized_only",
					"manifest": map[string]any{
						"display_name": "OPL Capital Compass",
						"codex_surface": map[string]any{
							"configured_codex_plugin_carrier": map[string]any{
								"publication_ref": "ghcr.io/gaofeng21cn/one-person-lab-private-packages/occ:latest-stable",
							},
						},
						"presentation": map[string]any{
							"display_name_i18n": map[string]any{"zh-CN": "OPL Capital Compass"},
							"description_i18n":  map[string]any{"zh-CN": "个人投资组合诊断与执行"},
						},
						"v2_release": map[string]any{
							"version":              "0.2.7",
							"payload_manifest_ref": "payloads/occ-0.2.7.json",
							"payload_sha256":       occPayloadSHA,
						},
					},
				},
				map[string]any{
					"package_id": "glkvm-native",
					"visibility": "authorized_only",
					"manifest": map[string]any{
						"display_name": "MAP Desk",
						"codex_surface": map[string]any{
							"configured_codex_plugin_carrier": map[string]any{
								"publication_ref": upstream.URL + "/gaofeng21cn/one-person-lab-private-packages/glkvm-native:latest-stable",
							},
						},
						"presentation": map[string]any{
							"display_name_i18n": map[string]any{"zh-CN": "MAP Desk"},
							"description_i18n":  map[string]any{"zh-CN": "GLKVM 硬件控制面板"},
						},
						"v2_release": map[string]any{
							"version":              "0.1.9",
							"payload_manifest_ref": "payloads/glkvm-native-0.1.9.json",
							"payload_sha256":       glkvmPayloadSHA,
						},
					},
				},
				map[string]any{
					"package_id": "iphone-steward",
					"visibility": "authorized_only",
					"manifest": map[string]any{
						"display_name": "iPhone Steward",
						"codex_surface": map[string]any{
							"configured_codex_plugin_carrier": map[string]any{
								"publication_ref": "ghcr.io/gaofeng21cn/one-person-lab-private-packages/iphone-steward:latest-stable",
							},
						},
						"presentation": map[string]any{
							"display_name_i18n": map[string]any{"en-US": "iPhone Steward"},
							"description_i18n":  map[string]any{"en-US": "iPhone workspace steward"},
						},
						"v2_release": map[string]any{
							"version":              "0.2.11",
							"payload_manifest_ref": "payloads/iphone-steward-0.2.11.json",
							"payload_sha256":       iphonePayloadSHA,
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(index)
	})
	mux.HandleFunc("GET /catalog/packages/payloads/{file}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("file") {
		case "occ-0.2.7.json":
			if tamperPayload.Load() {
				_, _ = w.Write([]byte(`{"package_format":"v2","package_id":"occ","package_version":"0.2.7","archive_sha256":"sha256:` + strings.Repeat("f", 64) + `"}`))
				return
			}
			_, _ = w.Write(occPayload)
		case "glkvm-native-0.1.9.json":
			_, _ = w.Write(glkvmPayload)
		case "iphone-steward-0.2.11.json":
			_, _ = w.Write(iphonePayload)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /v2/gaofeng21cn/one-person-lab-private-packages/glkvm-native/blobs/{digest}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("digest") != "sha256:"+glkvmSHA {
			http.NotFound(w, r)
			return
		}
		registryBlobHits.Add(1)
		_, _ = w.Write(glkvmArchive)
	})
	upstream = httptest.NewServer(mux)
	defer upstream.Close()

	// Note: parseOCIPublicationRef expects host/repo; strip http:// from upstream.URL in manifest.
	upstreamHost := strings.TrimPrefix(upstream.URL, "http://")
	mux2 := http.NewServeMux()
	mux2.HandleFunc("GET /catalog/catalog-index.json", func(w http.ResponseWriter, r *http.Request) {
		catalogHits.Add(1)
		if catalogFail.Load() {
			http.Error(w, "upstream catalog down", http.StatusBadGateway)
			return
		}
		index := map[string]any{
			"schema_version": "opl_software_catalog_index.v1",
			"catalog_id":     "public-registry:opl",
			"packages": []any{
				map[string]any{
					"package_id": "mas",
					"visibility": "public",
					"manifest": map[string]any{
						"display_name": "Med AutoScience",
						"v2_release": map[string]any{
							"version":              "0.3.7",
							"payload_manifest_ref": "payloads/mas-0.3.7.json",
							"payload_sha256":       "sha256:" + strings.Repeat("b", 64),
						},
					},
				},
				map[string]any{
					"package_id": "occ",
					"visibility": "authorized_only",
					"manifest": map[string]any{
						"display_name": "OPL Capital Compass",
						"codex_surface": map[string]any{
							"configured_codex_plugin_carrier": map[string]any{
								"publication_ref": "ghcr.io/gaofeng21cn/one-person-lab-private-packages/occ:latest-stable",
							},
						},
						"presentation": map[string]any{
							"display_name_i18n": map[string]any{"zh-CN": "OPL Capital Compass"},
							"description_i18n":  map[string]any{"zh-CN": "个人投资组合诊断与执行"},
						},
						"v2_release": map[string]any{
							"version":              "0.2.7",
							"payload_manifest_ref": "payloads/occ-0.2.7.json",
							"payload_sha256":       occPayloadSHA,
						},
					},
				},
				map[string]any{
					"package_id": "glkvm-native",
					"visibility": "authorized_only",
					"manifest": map[string]any{
						"display_name": "MAP Desk",
						"codex_surface": map[string]any{
							"configured_codex_plugin_carrier": map[string]any{
								"publication_ref": upstreamHost + "/gaofeng21cn/one-person-lab-private-packages/glkvm-native:latest-stable",
							},
						},
						"presentation": map[string]any{
							"display_name_i18n": map[string]any{"zh-CN": "MAP Desk"},
							"description_i18n":  map[string]any{"zh-CN": "GLKVM 硬件控制面板"},
						},
						"v2_release": map[string]any{
							"version":              "0.1.9",
							"payload_manifest_ref": "payloads/glkvm-native-0.1.9.json",
							"payload_sha256":       glkvmPayloadSHA,
						},
					},
				},
				map[string]any{
					"package_id": "iphone-steward",
					"visibility": "authorized_only",
					"manifest": map[string]any{
						"display_name": "iPhone Steward",
						"codex_surface": map[string]any{
							"configured_codex_plugin_carrier": map[string]any{
								"publication_ref": "ghcr.io/gaofeng21cn/one-person-lab-private-packages/iphone-steward:latest-stable",
							},
						},
						"presentation": map[string]any{
							"display_name_i18n": map[string]any{"en-US": "iPhone Steward"},
							"description_i18n":  map[string]any{"en-US": "iPhone workspace steward"},
						},
						"v2_release": map[string]any{
							"version":              "0.2.11",
							"payload_manifest_ref": "payloads/iphone-steward-0.2.11.json",
							"payload_sha256":       iphonePayloadSHA,
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(index)
	})
	mux2.Handle("/catalog/packages/payloads/", mux)
	mux2.Handle("/v2/", mux)
	upstream2 := httptest.NewServer(mux2)
	defer upstream2.Close()

	// Point glkvm-native publication_ref to upstream2 host.
	upstreamHost = strings.TrimPrefix(upstream2.URL, "http://")

	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSOFTWAREPACKAGES: activationPlatformDecision(
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSOFTWAREPACKAGES,
				api.OwnerEnum_OWNER_ENUM_TENANT,
				api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM,
				"",
				"op-cat-auto",
			),
		},
	}
	tenant := &softwareTenantProbe{
		callerItems: []*api.OperatorPackageEntitlement{
			{PackageId: "glkvm-native", Enabled: true, Reason: "granted"},
		},
	}

	// 1. Fail-closed when payload digest mismatches payload_sha256.
	tamperPayload.Store(true)
	tamperSrv := &Server{
		identity:           identity,
		tenant:             tenant,
		softwareHTTPClient: upstream2.Client(),
		getenv: mapEnv(map[string]string{
			softwareCatalogURLEnv: upstream2.URL + "/catalog/catalog-index.json",
		}),
	}
	tamperReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/software-packages", nil)
	tamperReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	tamperRes := httptest.NewRecorder()
	tamperSrv.Handler().ServeHTTP(tamperRes, tamperReq)
	if tamperRes.Code != http.StatusBadGateway {
		t.Fatalf("tampered payload status=%d want 502 body=%s", tamperRes.Code, tamperRes.Body.String())
	}
	tamperPayload.Store(false)

	// 2. Auto-discovery returns all 3 authorized_only packages (excluding public 'mas'), merges static override, and caches within TTL.
	catalogHits.Store(0)
	cacheRoot := t.TempDir()
	staticOverride := fmt.Sprintf(`[{"packageId":"occ","displayName":"OCC Override","summary":"Static override","version":"0.2.8","sha256":"%s","sizeBytes":10,"repository":"gaofeng21cn/one-person-lab-private-packages/occ"}]`, strings.Repeat("c", 64))
	srv := &Server{
		identity:           identity,
		tenant:             tenant,
		softwareHTTPClient: upstream2.Client(),
		softwareCatalogTTL: 40 * time.Millisecond,
		getenv: mapEnv(map[string]string{
			softwareCatalogURLEnv: upstream2.URL + "/catalog/catalog-index.json",
			softwarePackagesEnv:   staticOverride,
			softwareCacheRootEnv:  cacheRoot,
		}),
	}
	handler := srv.Handler()

	catReq := httptest.NewRequest(http.MethodGet, "/api/v2/operator/software-packages", nil)
	catReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
	catRes := httptest.NewRecorder()
	handler.ServeHTTP(catRes, catReq)
	if catRes.Code != http.StatusOK {
		t.Fatalf("GET operator/software-packages status=%d body=%s", catRes.Code, catRes.Body.String())
	}
	bodyStr := catRes.Body.String()
	if strings.Contains(bodyStr, `"mas"`) || strings.Contains(bodyStr, "repository") {
		t.Fatalf("catalog leaked public package or repository internals: %s", bodyStr)
	}
	var catPayload struct {
		Data struct {
			Configured bool `json:"configured"`
			Items      []struct {
				PackageID   string `json:"packageId"`
				DisplayName string `json:"displayName"`
				Version     string `json:"version"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(catRes.Body.Bytes(), &catPayload); err != nil {
		t.Fatal(err)
	}
	if !catPayload.Data.Configured || len(catPayload.Data.Items) != 3 {
		t.Fatalf("expected 3 restricted packages, got %+v", catPayload.Data)
	}
	if catPayload.Data.Items[0].PackageID != "glkvm-native" || catPayload.Data.Items[1].PackageID != "iphone-steward" || catPayload.Data.Items[2].PackageID != "occ" || catPayload.Data.Items[2].Version != "0.2.8" {
		t.Fatalf("unexpected sorted/merged package list: %+v", catPayload.Data.Items)
	}
	if catalogHits.Load() != 1 {
		t.Fatalf("expected 1 remote catalog fetch, got %d", catalogHits.Load())
	}

	// Second request within TTL hits cache without hitting upstream.
	catRes2 := httptest.NewRecorder()
	handler.ServeHTTP(catRes2, catReq)
	if catRes2.Code != http.StatusOK || catalogHits.Load() != 1 {
		t.Fatalf("expected TTL cache hit, hits=%d status=%d", catalogHits.Load(), catRes2.Code)
	}

	// 3. Stale-while-error fallback after TTL expires when upstream returns 502.
	time.Sleep(50 * time.Millisecond)
	catalogFail.Store(true)
	catRes3 := httptest.NewRecorder()
	handler.ServeHTTP(catRes3, catReq)
	if catRes3.Code != http.StatusOK || !strings.Contains(catRes3.Body.String(), `"glkvm-native"`) {
		t.Fatalf("expected stale-while-error fallback to succeed, status=%d body=%s", catRes3.Code, catRes3.Body.String())
	}
	if catalogHits.Load() != 2 {
		t.Fatalf("expected upstream refresh attempt after TTL expiry, got hits=%d", catalogHits.Load())
	}
	catalogFail.Store(false)

	// 4. End-to-end download for auto-discovered glkvm-native verifies sha256 and caches on PVC.
	dlReq := httptest.NewRequest(http.MethodPost, "/api/v2/software/packages/glkvm-native/download", nil)
	dlReq.Header.Set("Authorization", "Bearer gw-token-glkvm")
	dlRes := httptest.NewRecorder()
	handler.ServeHTTP(dlRes, dlReq)
	if dlRes.Code != http.StatusOK || dlRes.Body.String() != string(glkvmArchive) {
		t.Fatalf("glkvm-native download failed: status=%d body=%s", dlRes.Code, dlRes.Body.String())
	}
	if dlRes.Header().Get("X-Content-Sha256") != glkvmSHA || registryBlobHits.Load() != 1 {
		t.Fatalf("unexpected glkvm-native download headers=%v hits=%d", dlRes.Header(), registryBlobHits.Load())
	}
}

func TestRemoteSoftwareCatalogParallelIsolationAndSizeCompatibility(t *testing.T) {
	archive := []byte("OPL-PARALLEL-CATALOG-ARCHIVE\n")
	archiveSum := sha256.Sum256(archive)
	archiveSHA := hex.EncodeToString(archiveSum[:])

	makePayload := func(id, version string, fields map[string]any) ([]byte, string) {
		payload := map[string]any{
			"package_format":  "v2",
			"package_id":      id,
			"package_version": version,
			"archive_sha256":  "sha256:" + archiveSHA,
		}
		for key, value := range fields {
			payload[key] = value
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		return raw, "sha256:" + hex.EncodeToString(sum[:])
	}

	type payloadFixture struct {
		id      string
		version string
		raw     []byte
		sha     string
		status  int
	}
	fixtures := make([]payloadFixture, 0, 8)
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("parallel-%d", i)
		version := fmt.Sprintf("0.1.%d", i)
		fields := map[string]any{}
		if i == 0 {
			fields["archive_size_bytes"] = int64(101)
		}
		if i == 1 {
			fields["size_bytes"] = int64(202)
		}
		raw, digest := makePayload(id, version, fields)
		status := http.StatusOK
		if i == 7 {
			status = http.StatusBadGateway
		}
		fixtures = append(fixtures, payloadFixture{
			id:      id,
			version: version,
			raw:     raw,
			sha:     digest,
			status:  status,
		})
	}

	var active atomic.Int32
	var peak atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/catalog/catalog-index.json":
			packages := make([]map[string]any, 0, len(fixtures))
			for _, fixture := range fixtures {
				packages = append(packages, map[string]any{
					"package_id": fixture.id,
					"visibility": "authorized_only",
					"manifest": map[string]any{
						"display_name": fixture.id,
						"codex_surface": map[string]any{
							"configured_codex_plugin_carrier": map[string]any{
								"publication_ref": "ghcr.io/gaofeng21cn/one-person-lab-private-packages/" + fixture.id + ":latest-stable",
							},
						},
						"v2_release": map[string]any{
							"version":              fixture.version,
							"payload_manifest_ref": "payloads/" + fixture.id + "-" + fixture.version + ".json",
							"payload_sha256":       fixture.sha,
						},
					},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version": "opl_software_catalog_index.v1",
				"catalog_id":     "public-registry:opl",
				"packages":       packages,
			})
		case strings.HasPrefix(r.URL.Path, "/catalog/packages/payloads/"):
			current := active.Add(1)
			defer active.Add(-1)
			for {
				seen := peak.Load()
				if current <= seen || peak.CompareAndSwap(seen, current) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			name := strings.TrimSuffix(path.Base(r.URL.Path), ".json")
			for _, fixture := range fixtures {
				if name == fixture.id+"-"+fixture.version {
					if fixture.status != http.StatusOK {
						http.Error(w, "package upstream unavailable", fixture.status)
						return
					}
					_, _ = w.Write(fixture.raw)
					return
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	srv := &Server{
		softwareHTTPClient: upstream.Client(),
		getenv: mapEnv(map[string]string{
			softwareCatalogURLEnv: upstream.URL + "/catalog/catalog-index.json",
		}),
	}
	entries, err := srv.fetchRemoteSoftwareCatalog(context.Background(), upstream.URL+"/catalog/catalog-index.json")
	if err != nil {
		t.Fatalf("fetch remote catalog: %v", err)
	}
	if peak.Load() > 6 {
		t.Fatalf("payload concurrency exceeded bound: peak=%d", peak.Load())
	}
	if peak.Load() < 2 {
		t.Fatalf("payload fetches did not run in parallel: peak=%d", peak.Load())
	}
	if len(entries) != 7 {
		t.Fatalf("expected 7 healthy packages after isolated failure, got %d: %+v", len(entries), entries)
	}
	if entries[0].PackageID != "parallel-0" || entries[0].SizeBytes != 101 {
		t.Fatalf("archive_size_bytes compatibility failed: %+v", entries[0])
	}
	if entries[1].PackageID != "parallel-1" || entries[1].SizeBytes != 202 {
		t.Fatalf("size_bytes compatibility failed: %+v", entries[1])
	}

	badFixture := fixtures[2]
	badRaw, badSHA := makePayload(badFixture.id, badFixture.version, map[string]any{"archive_size_bytes": int64(-1)})
	badUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/catalog/catalog-index.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version": "opl_software_catalog_index.v1",
				"catalog_id":     "public-registry:opl",
				"packages": []any{
					map[string]any{
						"package_id": badFixture.id,
						"visibility": "authorized_only",
						"manifest": map[string]any{
							"codex_surface": map[string]any{
								"configured_codex_plugin_carrier": map[string]any{
									"publication_ref": "ghcr.io/gaofeng21cn/one-person-lab-private-packages/" + badFixture.id + ":latest-stable",
								},
							},
							"v2_release": map[string]any{
								"version":              badFixture.version,
								"payload_manifest_ref": "payloads/" + badFixture.id + "-" + badFixture.version + ".json",
								"payload_sha256":       badSHA,
							},
						},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/catalog/packages/payloads/"):
			_, _ = w.Write(badRaw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer badUpstream.Close()

	badSrv := &Server{
		softwareHTTPClient: badUpstream.Client(),
		getenv: mapEnv(map[string]string{
			softwareCatalogURLEnv: badUpstream.URL + "/catalog/catalog-index.json",
		}),
	}
	_, err = badSrv.fetchRemoteSoftwareCatalog(context.Background(), badUpstream.URL+"/catalog/catalog-index.json")
	if !errors.Is(err, errSoftwareCatalogInvalid) {
		t.Fatalf("negative size must fail closed, got %v", err)
	}
}
