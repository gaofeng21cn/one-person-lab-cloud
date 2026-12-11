package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// fakeReader is a typed owner reader double. Each owner read either returns the
// configured fact or a configured error, so a missing owner is a real failure.
type fakeReader struct {
	mu               sync.Mutex
	workspace        *api.Workspace
	deployments      *api.DeploymentPage
	access           *api.WorkspaceAccess
	build            *api.BuildJob
	version          *api.CapabilityVersion
	operation        *api.Operation
	err              error
	deploymentCursor string
	deploymentLimit  int32
	deploymentCalls  int
}

func (f *fakeReader) Workspace(context.Context, string) (*api.Workspace, error) {
	return f.workspace, f.err
}

func (f *fakeReader) Deployments(_ context.Context, _ string, cursor string, limit int32) (*api.DeploymentPage, error) {
	f.mu.Lock()
	f.deploymentCursor, f.deploymentLimit = cursor, limit
	f.deploymentCalls++
	f.mu.Unlock()
	return f.deployments, f.err
}

func (f *fakeReader) WorkspaceAccess(context.Context, string) (*api.WorkspaceAccess, error) {
	return f.access, f.err
}

func (f *fakeReader) Build(context.Context, string) (*api.BuildJob, error) {
	return f.build, f.err
}

func (f *fakeReader) CapabilityVersion(context.Context, string) (*api.CapabilityVersion, error) {
	return f.version, f.err
}

func (f *fakeReader) Operation(_ context.Context, _ owneridentity.Owner, _ string) (*api.Operation, error) {
	return f.operation, f.err
}

// fakeIdentity is a typed CloudIdentity double. The session and the authorization
// decision are configured separately so a test can show that a valid session alone
// does not authorize an action.
type fakeIdentity struct {
	mu        sync.Mutex
	session   *api.Session
	decision  *api.AuthorizationDecision
	decisions map[api.AuthorizationActionEnum]*api.AuthorizationDecision
	err       error
	requests  []*api.AuthorizationRequest
}

func (f *fakeIdentity) Session(context.Context, string) (*api.Session, error) {
	return f.session, f.err
}

func (f *fakeIdentity) Authorize(_ context.Context, request *api.AuthorizationRequest) (*api.AuthorizationDecision, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	// A composed route authorizes more than one owner, so a test may pin one action
	// at a time. Anything not pinned still answers with the single configured
	// decision, which keeps a denial a denial.
	if decision, ok := f.decisions[request.GetAction()]; ok {
		return decision, nil
	}
	return f.decision, nil
}

// allowFor builds an allowed decision for one exact request shape, so a composed
// route's second owner check can be pinned without weakening the first.
func allowFor(actor, tenant string, audience api.OwnerEnum, action api.AuthorizationActionEnum, kind api.AuthorizationResourceKind, resourceID string) *api.AuthorizationDecision {
	return &api.AuthorizationDecision{
		ActorId: actor, SessionId: ptr(owneridentity.SessionReference("session-1")),
		Scope:             &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: tenant}}},
		PermissionVersion: 1, IssuedAt: timestamppb.New(time.Now().Add(-time.Minute)), ExpiresAt: timestamppb.New(time.Now().Add(time.Minute)),
		Result: api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED, Issuer: api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
		Action: action, AudienceOwner: audience,
		Resource: &api.AuthorizationResource{Kind: kind, Id: ptr(resourceID)},
	}
}

func allowedIdentity() *fakeIdentity {
	return &fakeIdentity{
		session: &api.Session{ActorId: "actor-1", TenantId: ptr("tenant-1"), CsrfToken: "csrf-1"},
		// The delivery view checks a Workspace read and then a Serve access read.
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEACCESS:   allowFor("actor-1", "tenant-1", api.OwnerEnum_OWNER_ENUM_SERVE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEACCESS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, "ws-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTDEPLOYMENTS:      allowFor("actor-1", "tenant-1", api.OwnerEnum_OWNER_ENUM_SERVE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTDEPLOYMENTS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, "ws-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION: allowFor("actor-1", "tenant-1", api.OwnerEnum_OWNER_ENUM_CAPABILITY, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION, "cv-1"),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETBUILD:             allowFor("actor-1", "tenant-1", api.OwnerEnum_OWNER_ENUM_BUILD, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETBUILD, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_BUILD, "build-1"),
		},
		decision: &api.AuthorizationDecision{
			ActorId: "actor-1", SessionId: ptr(owneridentity.SessionReference("session-1")),
			Scope:             &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-1"}}},
			PermissionVersion: 1, IssuedAt: timestamppb.New(time.Now().Add(-time.Minute)), ExpiresAt: timestamppb.New(time.Now().Add(time.Minute)),
			Result:        api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED,
			Issuer:        api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
			Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE,
			AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			Resource:      &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: ptr("ws-1")},
		},
	}
}

// sessionRequest is the BFF request shape: a browser session cookie and the same
// origin path the browser calls.
func sessionRequest(method, path string) *http.Request {
	request := httptest.NewRequest(method, path, nil)
	request.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-1"})
	return request
}

func resolvedReader() *fakeReader {
	return &fakeReader{
		workspace: &api.Workspace{
			Id:                  "ws-1",
			ComputePlanId:       "compute-plan-a",
			StoragePlanId:       "storage-plan-a",
			CapabilityVersionId: ptr("cv-1"),
			Status:              api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_ACTIVE,
		},
		deployments: activeDeployment(),
		access:      &api.WorkspaceAccess{WorkspaceId: "ws-1", DeploymentId: "dep-1", Url: "https://agent.example.test"},
		build:       &api.BuildJob{Id: "build-1", Stage: "succeeded", Status: api.BuildJobStatusEnum_BUILD_JOB_STATUS_ENUM_SUCCEEDED},
		version: &api.CapabilityVersion{
			Id:             "cv-1",
			BuildJobId:     ptr("build-1"),
			ArtifactDigest: "sha256:" + strings.Repeat("a", 64),
			Status:         api.CapabilityVersionStatusEnum_CAPABILITY_VERSION_STATUS_ENUM_READY,
			Artifact:       &api.ArtifactReference{Repository: "registry.example.test/opl/agent", Digest: "sha256:" + strings.Repeat("a", 64)},
		},
	}
}

func TestDeliveryViewAttributesEachLayerToItsOwner(t *testing.T) {
	server := NewServer(resolvedReader(), allowedIdentity())
	request := sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var view DeliveryView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, layer := range []OwnerFact{view.Workspace, view.Serve, view.Capability, view.Build} {
		if layer.Owner == "" || layer.State == "" {
			t.Fatalf("layer without owner attribution: %+v", layer)
		}
	}
	if view.Serve.Details["accessUrl"] != "https://agent.example.test" {
		t.Fatalf("serve access url not composed: %+v", view.Serve.Details)
	}
	if view.Capability.Details["artifactDigest"] == "" {
		t.Fatalf("capability digest not composed: %+v", view.Capability.Details)
	}
}

// defaultAppReader is the second supported delivery combination: the default App
// has no CapabilityVersion and no Build, so Serve names none.
func defaultAppReader() *fakeReader {
	reader := resolvedReader()
	reader.workspace.CapabilityVersionId = nil
	reader.deployments.Items[0].CapabilityVersionId = ""
	reader.version = nil
	reader.build = nil
	return reader
}

func TestDeliveryViewReportsDefaultAppLayersAsNotApplicable(t *testing.T) {
	reader := defaultAppReader()
	rvID := "rv-103"
	reader.deployments.Items[0].RuntimeVersionId = &rvID
	server := NewServer(reader, allowedIdentity())
	request := sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("default App delivery must not fail: status = %d, body = %s", response.Code, response.Body.String())
	}
	var view DeliveryView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// The default App keeps real Workspace and Serve facts and reports the two
	// layers it does not have as not applicable, attributed to their owners.
	if view.Serve.Owner != "serve" || view.Serve.Details["accessUrl"] != "https://agent.example.test" || view.Serve.Details["runtimeVersionId"] != "rv-103" {
		t.Fatalf("default App must still compose the Serve access fact: %+v", view.Serve)
	}
	if view.Capability.Owner != "capability" || view.Capability.State != "not_applicable" {
		t.Fatalf("capability layer must be not applicable for the default App: %+v", view.Capability)
	}
	if view.Build.Owner != "build" || view.Build.State != "not_applicable" {
		t.Fatalf("build layer must be not applicable for the default App: %+v", view.Build)
	}
}

func TestDeliveryViewReportsMissingOwnerAsFailure(t *testing.T) {
	server := NewServer(&fakeReader{err: errors.New("serve unavailable")}, allowedIdentity())
	request := sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", response.Code)
	}
	if !strings.Contains(response.Body.String(), "owner_read_failed") {
		t.Fatalf("missing owner did not surface as an owner read failure: %s", response.Body.String())
	}
}

func TestDeliveryViewFailsClosedOnEmptyOwnerReadback(t *testing.T) {
	reader := resolvedReader()
	reader.access = nil
	server := NewServer(reader, allowedIdentity())
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1"))

	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "empty owner readback") {
		t.Fatalf("empty Serve readback was not rejected: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestOperationRoutingRejectsUnknownOwner(t *testing.T) {
	server := NewServer(resolvedReader(), allowedIdentity())
	request := sessionRequest(http.MethodGet, "/api/v2/operations/not-an-owner/op-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", response.Code)
	}
	if !strings.Contains(response.Body.String(), "unknown_owner") {
		t.Fatalf("unknown owner was not rejected: %s", response.Body.String())
	}
}

// servedOperation is a contract-valid Operation as an owner returns it: the
// public readback requires the owner's real status, kind, stage and request
// identity, so a bare message is not an acceptable stand-in.
func servedOperation(owner api.OperationOwnerEnum) *api.Operation {
	return &api.Operation{
		OperationId: "op-1", Owner: owner,
		Kind: api.OperationKindEnum_OPERATION_KIND_ENUM_CREATE_WORKSPACE, ResourceId: "ws-1",
		Status: api.OperationStatusEnum_OPERATION_STATUS_ENUM_RUNNING, Stage: api.OperationStageEnum_OPERATION_STAGE_ENUM_ADMISSION,
		RequestId: "request-1", PollAfterSeconds: proto.Int32(3),
		CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now(),
	}
}

func TestOperationRoutingUsesNamedOwner(t *testing.T) {
	reader := resolvedReader()
	reader.operation = servedOperation(api.OperationOwnerEnum_OPERATION_OWNER_ENUM_CAPABILITY)
	identity := allowedIdentity()
	identity.decision.Action = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATION
	identity.decision.AudienceOwner = api.OwnerEnum_OWNER_ENUM_CAPABILITY
	identity.decision.Resource = &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_OPERATION, Id: ptr("op-1")}
	server := NewServer(reader, identity)
	request := sessionRequest(http.MethodGet, "/api/v2/operations/capability/op-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK || response.Header().Get("Retry-After") != "3" {
		t.Fatalf("status = %d retry-after = %q body = %s", response.Code, response.Header().Get("Retry-After"), response.Body.String())
	}
	// The caller polls this route for the contract's own public Operation shape.
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["operationId"] != "op-1" || body["owner"] != "capability" || body["status"] != "running" || body["kind"] != "create_workspace" {
		t.Fatalf("operation not published in the public shape: %v", body)
	}
}

func ptr[T any](value T) *T { return &value }

func TestDeliveryRequiresABrowserSession(t *testing.T) {
	server := NewServer(resolvedReader(), allowedIdentity())
	request := httptest.NewRequest(http.MethodGet, "/api/v2/delivery/ws-1", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "session_required") {
		t.Fatalf("a missing session was not reported: %s", response.Body.String())
	}
}

func TestDeliveryRequiresCloudIdentityAuthorization(t *testing.T) {
	identity := allowedIdentity()
	identity.decision = &api.AuthorizationDecision{
		// A valid session with no explicit CloudIdentity allow decision must not read
		// another owner's facts: service identity is not user authorization.
		Result: api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED,
		Issuer: api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
	}
	server := NewServer(resolvedReader(), identity)
	request := sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "authorization_required") {
		t.Fatalf("a denied action was not reported as an authorization failure: %s", response.Body.String())
	}
}

func TestDeliveryRejectsAuthorizationFromAnotherIssuer(t *testing.T) {
	identity := allowedIdentity()
	identity.decision.Issuer = api.AuthorizationIssuer_AUTHORIZATION_ISSUER_UNSPECIFIED
	server := NewServer(resolvedReader(), identity)
	request := sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", response.Code, response.Body.String())
	}
}

func TestOperationRoutingAcceptsTheServeOwner(t *testing.T) {
	reader := resolvedReader()
	reader.operation = servedOperation(api.OperationOwnerEnum_OPERATION_OWNER_ENUM_SERVE)
	identity := allowedIdentity()
	identity.decision.Action = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATION
	identity.decision.AudienceOwner = api.OwnerEnum_OWNER_ENUM_SERVE
	identity.decision.Resource = &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_OPERATION, Id: ptr("op-1")}
	server := NewServer(reader, identity)
	request := sessionRequest(http.MethodGet, "/api/v2/operations/serve/op-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestAuthorizationRequestCarriesTheSessionScope(t *testing.T) {
	identity := allowedIdentity()
	server := NewServer(resolvedReader(), identity)
	request := sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(identity.requests) != 5 {
		t.Fatalf("authorization requests = %d, want 5 (one decision per owner read)", len(identity.requests))
	}
	audiences := map[api.AuthorizationActionEnum]api.OwnerEnum{}
	for _, sent := range identity.requests {
		if sent.GetActorId() != "actor-1" {
			t.Fatalf("authorization actor = %q, want the session actor", sent.GetActorId())
		}
		if sent.GetScope().GetTenant().GetTenantId() != "tenant-1" {
			t.Fatalf("authorization scope = %+v, want the session tenant", sent.GetScope())
		}
		audiences[sent.GetAction()] = sent.GetAudienceOwner()
	}
	if audiences[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE] != api.OwnerEnum_OWNER_ENUM_WORKSPACE {
		t.Fatalf("workspace read audience = %v, want workspace", audiences[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE])
	}
}

// strictReadContext verifies the exact authorization context at the caller
// boundary, where reusing the previous owner's decision would be refused.
type strictReadContext struct {
	*fakeReader
	identity *fakeIdentity
}

func (f *strictReadContext) check(ctx context.Context, action api.AuthorizationActionEnum) error {
	call := clients.CallContext(ctx)
	expected := f.identity.decision
	if d, ok := f.identity.decisions[action]; ok {
		expected = d
	}
	if call == nil || call.GetAuthorizationContextId() != expected.GetAuthorizationContextId() {
		return errors.New("wrong action authorization context")
	}
	return nil
}
func (f *strictReadContext) Workspace(ctx context.Context, id string) (*api.Workspace, error) {
	if err := f.check(ctx, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE); err != nil {
		return nil, err
	}
	return f.fakeReader.Workspace(ctx, id)
}
func (f *strictReadContext) Deployments(ctx context.Context, id, cursor string, limit int32) (*api.DeploymentPage, error) {
	if err := f.check(ctx, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTDEPLOYMENTS); err != nil {
		return nil, err
	}
	return f.fakeReader.Deployments(ctx, id, cursor, limit)
}
func (f *strictReadContext) WorkspaceAccess(ctx context.Context, id string) (*api.WorkspaceAccess, error) {
	if err := f.check(ctx, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEACCESS); err != nil {
		return nil, err
	}
	return f.fakeReader.WorkspaceAccess(ctx, id)
}
func (f *strictReadContext) CapabilityVersion(ctx context.Context, id string) (*api.CapabilityVersion, error) {
	if err := f.check(ctx, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION); err != nil {
		return nil, err
	}
	return f.fakeReader.CapabilityVersion(ctx, id)
}
func (f *strictReadContext) Build(ctx context.Context, id string) (*api.BuildJob, error) {
	if err := f.check(ctx, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETBUILD); err != nil {
		return nil, err
	}
	return f.fakeReader.Build(ctx, id)
}
func (f *strictReadContext) Deployment(ctx context.Context, workspace, id string) (*api.Deployment, error) {
	return f.deployments.Items[0], f.err
}
func TestDeliveryBindsEachOwnerReadToItsOwnDecision(t *testing.T) {
	identity := allowedIdentity()
	identity.decision.AuthorizationContextId = ptr("workspace-context")
	for action, d := range identity.decisions {
		d.AuthorizationContextId = ptr(action.String())
	}
	reader := &strictReadContext{fakeReader: resolvedReader(), identity: identity}
	response := httptest.NewRecorder()
	NewServer(reader, identity).Handler().ServeHTTP(response, sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1"))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}
func TestServeReadsAreRegisteredOnProductMux(t *testing.T) {
	identity := allowedIdentity()
	reader := &strictReadContext{fakeReader: resolvedReader(), identity: identity}
	response := httptest.NewRecorder()
	NewServer(reader, identity).Handler().ServeHTTP(response, sessionRequest(http.MethodGet, "/api/v2/workspaces/ws-1/deployments"))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestServeDeploymentListPassesPagination(t *testing.T) {
	for _, test := range []struct {
		name, query, cursor string
		limit               int32
		status              int
	}{
		{"default", "", "", 25, http.StatusOK},
		{"second_page", "?cursor=dep-older&limit=1", "dep-older", 1, http.StatusOK},
		{"maximum", "?limit=100", "", 100, http.StatusOK},
		{"negative", "?limit=-1", "", 0, http.StatusBadRequest},
		{"zero", "?limit=0", "", 0, http.StatusBadRequest},
		{"too_large", "?limit=101", "", 0, http.StatusBadRequest},
		{"empty", "?limit=", "", 0, http.StatusBadRequest},
		{"nonnumeric", "?limit=invalid", "", 0, http.StatusBadRequest},
		{"fraction", "?limit=1.5", "", 0, http.StatusBadRequest},
		{"overflow", "?limit=2147483648", "", 0, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity := allowedIdentity()
			reader := &strictReadContext{fakeReader: resolvedReader(), identity: identity}
			response := httptest.NewRecorder()
			NewServeDeliveryHandler(reader, identity).ServeHTTP(response, sessionRequest(http.MethodGet, "/api/v2/workspaces/ws-1/deployments"+test.query))
			if response.Code != test.status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if test.status == http.StatusOK {
				if reader.deploymentCalls != 1 || reader.deploymentCursor != test.cursor || reader.deploymentLimit != test.limit {
					t.Fatalf("owner pagination = calls %d, cursor %q, limit %d", reader.deploymentCalls, reader.deploymentCursor, reader.deploymentLimit)
				}
			} else if reader.deploymentCalls != 0 {
				t.Fatal("invalid limit reached the owner")
			}
		})
	}
}

func TestDeliveryViewUsesServeSelectionOutsideHistoryPage(t *testing.T) {
	reader := resolvedReader()
	reader.deployments.Items = []*api.Deployment{{Id: "newer-failure", WorkspaceId: "ws-1", Status: api.DeploymentStatusEnum_DEPLOYMENT_STATUS_ENUM_FAILED}}
	reader.deployments.LatestAttempt = reader.deployments.Items[0]
	reader.deployments.NextCursor = ptr("older-attempt")
	server := NewServer(reader, allowedIdentity())
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1"))
	var view DeliveryView
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil || view.Serve.Details["deploymentId"] != "dep-1" || view.Serve.Details["accessUrl"] != "https://agent.example.test" {
		t.Fatalf("Serve selection was replaced by paginated history: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDeliveryViewDoesNotUseOriginalWorkspaceCapabilityForCurrentDefaultApp(t *testing.T) {
	reader := resolvedReader()
	reader.deployments.CurrentDeployment.CapabilityVersionId = ""
	reader.version, reader.build = nil, nil
	server := NewServer(reader, allowedIdentity())
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1"))
	var view DeliveryView
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil || view.Capability.State != "not_applicable" || view.Build.State != "not_applicable" {
		t.Fatalf("original Workspace selection overrode current default App: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDeliveryViewRejectsAccessForAnotherDeployment(t *testing.T) {
	reader := resolvedReader()
	reader.access.DeploymentId = "replacement-committed-between-reads"
	server := NewServer(reader, allowedIdentity())
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, sessionRequest(http.MethodGet, "/api/v2/delivery/ws-1"))
	if response.Code != http.StatusBadGateway {
		t.Fatalf("different deployment facts were combined: status=%d body=%s", response.Code, response.Body.String())
	}
}
