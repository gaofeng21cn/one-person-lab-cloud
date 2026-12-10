package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/officialapp"
)

type officialSyncIdentity struct {
	mu           sync.Mutex
	deniedAction api.AuthorizationActionEnum
	requests     []*api.AuthorizationRequest
}

func (i *officialSyncIdentity) Session(context.Context, string) (*api.Session, error) {
	return &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin"}, nil
}

func (i *officialSyncIdentity) Authorize(_ context.Context, r *api.AuthorizationRequest) (*api.AuthorizationDecision, error) {
	i.mu.Lock()
	i.requests = append(i.requests, proto.Clone(r).(*api.AuthorizationRequest))
	i.mu.Unlock()
	result := api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED
	if i.deniedAction != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UNSPECIFIED && r.GetAction() == i.deniedAction {
		result = api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED
	}
	return &api.AuthorizationDecision{
		ActorId:                r.GetActorId(),
		SessionId:              r.SessionId,
		Scope:                  r.GetScope(),
		PermissionVersion:      1,
		IssuedAt:               timestamppb.New(time.Now().Add(-time.Minute)),
		ExpiresAt:              timestamppb.New(time.Now().Add(time.Minute)),
		Result:                 result,
		Issuer:                 api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
		Action:                 r.GetAction(),
		AudienceOwner:          r.GetAudienceOwner(),
		Resource:               r.GetResource(),
		AuthorizationContextId: proto.String("authctx-" + r.GetAction().String()),
	}, nil
}

type officialSyncCapabilityStub struct {
	api.CapabilityProductServiceClient
	namespaces []*api.PublisherNamespace
	created    int
}

func (c *officialSyncCapabilityStub) ListPublisherNamespaces(_ context.Context, _ *api.ListPublisherNamespacesRpcRequest, _ ...grpc.CallOption) (*api.PublisherNamespacePage, error) {
	return &api.PublisherNamespacePage{Items: c.namespaces}, nil
}

func (c *officialSyncCapabilityStub) CreatePublisherNamespace(_ context.Context, r *api.CreatePublisherNamespaceRpcRequest, _ ...grpc.CallOption) (*api.PublisherNamespace, error) {
	prefix := r.GetBody().GetRepositoryPrefix()
	for _, existing := range c.namespaces {
		ep := existing.GetRepositoryPrefix()
		if ep == prefix || strings.HasPrefix(ep, prefix+"/") || strings.HasPrefix(prefix, ep+"/") {
			return nil, status.Error(codes.AlreadyExists, "repository prefix overlaps an admitted publisher")
		}
	}
	c.created++
	ns := &api.PublisherNamespace{
		Id:                 "pub_created_ghcr",
		Name:               r.GetBody().GetName(),
		RegistryId:         r.GetBody().GetRegistryId(),
		RepositoryPrefix:   prefix,
		AdmissionReceiptId: r.GetBody().GetAdmissionReceiptId(),
		Status:             api.PublisherNamespaceStatusEnum_PUBLISHER_NAMESPACE_STATUS_ENUM_APPROVED,
		CreatedAt:          timestamppb.Now(),
	}
	c.namespaces = append(c.namespaces, ns)
	return ns, nil
}

type officialSyncRuntimeStub struct {
	api.RuntimeControlProductServiceClient
	items       []*api.RuntimeVersion
	registered  []*api.RegisterRuntimeVersionRpcRequest
	policy      *api.BuildRuntimePolicy
	policySets  []*api.SetBuildRuntimePolicyRpcRequest
}

func (r *officialSyncRuntimeStub) ListRuntimeVersions(_ context.Context, _ *api.ListRuntimeVersionsRpcRequest, _ ...grpc.CallOption) (*api.RuntimeVersionPage, error) {
	return &api.RuntimeVersionPage{Items: r.items}, nil
}

func (r *officialSyncRuntimeStub) RegisterRuntimeVersion(_ context.Context, req *api.RegisterRuntimeVersionRpcRequest, _ ...grpc.CallOption) (*api.RuntimeVersion, error) {
	r.registered = append(r.registered, req)
	v := &api.RuntimeVersion{
		Id:                   "runtime_" + req.GetBody().GetVersionLabel(),
		Name:                 req.GetBody().GetName(),
		VersionLabel:         req.GetBody().GetVersionLabel(),
		ArtifactDigest:       req.GetBody().GetPublisherContract().GetImage().GetDigest(),
		Status:               api.RuntimeVersionStatusEnum_RUNTIME_VERSION_STATUS_ENUM_APPROVED,
		RuntimeAbiVersion:    req.GetBody().GetPublisherContract().GetRuntimeAbiVersion(),
		AdmissionReceiptId:   req.GetBody().GetAdmissionReceiptId(),
		PublisherNamespaceId: req.GetBody().GetPublisherNamespaceId(),
		PublisherContract:    req.GetBody().GetPublisherContract(),
		CreatedAt:            timestamppb.Now(),
	}
	r.items = append(r.items, v)
	return v, nil
}

func (r *officialSyncRuntimeStub) GetBuildRuntimePolicy(_ context.Context, _ *api.GetBuildRuntimePolicyRpcRequest, _ ...grpc.CallOption) (*api.BuildRuntimePolicy, error) {
	return r.policy, nil
}

func (r *officialSyncRuntimeStub) SetBuildRuntimePolicy(_ context.Context, req *api.SetBuildRuntimePolicyRpcRequest, _ ...grpc.CallOption) (*api.BuildRuntimePolicy, error) {
	r.policySets = append(r.policySets, req)
	r.policy = &api.BuildRuntimePolicy{
		Id:                    "policy-updated",
		RuntimeVersionId:      req.GetBody().GetRuntimeVersionId(),
		DefaultWebuiVersionId: req.GetBody().DefaultWebuiVersionId,
		PolicyVersion:         "policy-v2",
		EffectiveAt:           timestamppb.New(time.Now()),
		CreatedAt:             timestamppb.New(time.Now()),
	}
	return r.policy, nil
}

func TestAdminSyncOfficialRuntimesCreatesPublisherRegistersVersionsAndPromotesLatest(t *testing.T) {
	digest102 := "sha256:" + strings.Repeat("a", 64)
	digest101 := "sha256:" + strings.Repeat("b", 64)

	githubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "v1.0.2", "draft": false, "prerelease": false, "published_at": "2026-12-10T02:38:16Z"},
			{"tag_name": "v1.0.1", "draft": false, "prerelease": false, "published_at": "2026-12-08T10:00:00Z"},
		})
	}))
	defer githubServer.Close()

	ghcrServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "pull-token"})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.2":
			_ = json.NewEncoder(w).Encode(map[string]any{"schemaVersion": 2, "manifests": []map[string]any{{"digest": digest102, "platform": map[string]string{"os": "linux", "architecture": "amd64"}}}})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.1":
			_ = json.NewEncoder(w).Encode(map[string]any{"schemaVersion": 2, "manifests": []map[string]any{{"digest": digest101, "platform": map[string]string{"os": "linux", "architecture": "amd64"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghcrServer.Close()

	capStub := &officialSyncCapabilityStub{
		namespaces: []*api.PublisherNamespace{
			{
				Id:               "publisher_sibling_webui",
				Name:             "opl-webui-publisher-gaofeng21cn-opl-cloud-agent-webui",
				RegistryId:       "ghcr.io",
				RepositoryPrefix: "ghcr.io/gaofeng21cn/opl-cloud-agent-webui",
				Status:           api.PublisherNamespaceStatusEnum_PUBLISHER_NAMESPACE_STATUS_ENUM_APPROVED,
			},
		},
	}
	rtStub := &officialSyncRuntimeStub{
		policy: &api.BuildRuntimePolicy{
			Id:                    "policy-1",
			RuntimeVersionId:      "runtime_legacy",
			DefaultWebuiVersionId: proto.String("webui-1"),
			PolicyVersion:         "policy-v1",
		},
	}
	identity := &officialSyncIdentity{}
	server := &Server{
		identity:       identity,
		capability:     capStub,
		runtimeControl: rtStub,
		officialAppClient: &officialapp.Client{
			HTTPClient:      githubServer.Client(),
			GitHubAPIBase:   githubServer.URL,
			RegistryBase:    ghcrServer.URL,
			ReleaseRepo:     officialapp.DefaultReleaseRepo,
			ImageRepository: officialapp.DefaultImageRepository,
		},
	}
	handler := server.Handler()

	// Unauthenticated / missing CSRF must be rejected.
	noCSRF := adminSessionRequest(http.MethodPost, "/api/v2/admin/catalog/runtime-versions/sync-official")
	noCSRF.Header.Set("Idempotency-Key", "sync-no-csrf")
	noCSRFResp := httptest.NewRecorder()
	handler.ServeHTTP(noCSRFResp, noCSRF)
	if noCSRFResp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", noCSRFResp.Code)
	}

	// Denied owner action must be rejected before calling capability/runtime owners.
	identity.deniedAction = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPUBLISHERNAMESPACE
	deniedReq := adminSessionRequest(http.MethodPost, "/api/v2/admin/catalog/runtime-versions/sync-official")
	prepareAdminWrite(deniedReq, "")
	deniedReq.Header.Del("Content-Type")
	deniedResp := httptest.NewRecorder()
	handler.ServeHTTP(deniedResp, deniedReq)
	if deniedResp.Code != http.StatusForbidden || capStub.created != 0 {
		t.Fatalf("expected 403 when capability creation is denied, got %d created=%d", deniedResp.Code, capStub.created)
	}
	identity.deniedAction = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UNSPECIFIED

	req := adminSessionRequest(http.MethodPost, "/api/v2/admin/catalog/runtime-versions/sync-official")
	prepareAdminWrite(req, "")
	req.Header.Del("Content-Type")
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d body=%s", resp.Code, resp.Body.String())
	}
	if capStub.created != 1 {
		t.Fatalf("expected official namespace created once, got %d", capStub.created)
	}
	createdNS := capStub.namespaces[len(capStub.namespaces)-1]
	if createdNS.GetRegistryId() != "ghcr.io" || createdNS.GetRepositoryPrefix() != officialapp.DefaultImageRepository {
		t.Fatalf("unexpected created publisher namespace: registry=%q prefix=%q", createdNS.GetRegistryId(), createdNS.GetRepositoryPrefix())
	}
	if len(rtStub.registered) != 2 {
		t.Fatalf("expected 2 versions registered, got %d", len(rtStub.registered))
	}
	if len(rtStub.policySets) != 1 || rtStub.policySets[0].GetBody().GetRuntimeVersionId() != "runtime_1.0.2" || rtStub.policySets[0].GetBody().GetDefaultWebuiVersionId() != "webui-1" {
		t.Fatalf("unexpected policy set calls: %+v", rtStub.policySets)
	}

	var decoded officialRuntimeSyncResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if decoded.LatestVersion != "1.0.2" || decoded.DefaultRuntimeVersionID != "runtime_1.0.2" || len(decoded.RegisteredVersions) != 2 || len(decoded.ActiveVersions) != 2 {
		t.Fatalf("unexpected sync response: %+v", decoded)
	}

	// Second call is idempotent: no duplicate namespace or runtime registration or policy update.
	req2 := adminSessionRequest(http.MethodPost, "/api/v2/admin/catalog/runtime-versions/sync-official")
	prepareAdminWrite(req2, "")
	req2.Header.Del("Content-Type")
	resp2 := httptest.NewRecorder()
	handler.ServeHTTP(resp2, req2)
	if resp2.Code != http.StatusOK {
		t.Fatalf("second sync status=%d body=%s", resp2.Code, resp2.Body.String())
	}
	if capStub.created != 1 || len(rtStub.registered) != 2 || len(rtStub.policySets) != 1 {
		t.Fatalf("second sync was not idempotent: ns=%d reg=%d policy=%d", capStub.created, len(rtStub.registered), len(rtStub.policySets))
	}
}
