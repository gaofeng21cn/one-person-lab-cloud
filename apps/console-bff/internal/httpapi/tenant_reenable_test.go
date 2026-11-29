package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

type reenableTenantProbe struct {
	api.TenantProductServiceClient
	received         *api.ReenableTenantRpcRequest
	response         *api.Operation
	err              error
	lifecycleReq     *api.GetTenantLifecycleOperationRpcRequest
	lifecycleResp    *api.TenantLifecycleProgress
	lifecycleReadErr error
}

func (p *reenableTenantProbe) GetTenantLifecycleOperation(_ context.Context, r *api.GetTenantLifecycleOperationRpcRequest, _ ...grpc.CallOption) (*api.TenantLifecycleProgress, error) {
	p.lifecycleReq = r
	if p.lifecycleReadErr != nil {
		return nil, p.lifecycleReadErr
	}
	if p.lifecycleResp != nil {
		return p.lifecycleResp, nil
	}
	return &api.TenantLifecycleProgress{
		TenantId:     r.GetTenantId(),
		AccessStatus: api.TenantLifecycleProgressAccessStatusEnum_TENANT_LIFECYCLE_PROGRESS_ACCESS_STATUS_ENUM_REVOKED,
		Operation: &api.Operation{
			OperationId: r.GetOperationId(),
			Owner:       api.OperationOwnerEnum_OPERATION_OWNER_ENUM_TENANT,
			Kind:        api.OperationKindEnum_OPERATION_KIND_ENUM_SUSPEND_TENANT,
			ResourceId:  r.GetTenantId(),
			Status:      api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
			Stage:       api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED,
			RequestId:   r.GetContext().GetRequestId(),
		},
		WorkspaceActions: []*api.TenantWorkspaceAction{
			{
				WorkspaceId:    "ws-1",
				Action:         api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_SUSPEND,
				OperationId:    "op-ws-1",
				OperationOwner: api.TenantWorkspaceActionOperationOwnerEnum_TENANT_WORKSPACE_ACTION_OPERATION_OWNER_ENUM_WORKSPACE,
				Status:         api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_SUCCEEDED,
			},
		},
		Skipped: []*api.TenantWorkspaceSkip{
			{
				WorkspaceId: "ws-del-1",
				Reason:      api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_ALREADY_DELETED,
			},
		},
	}, nil
}

func (p *reenableTenantProbe) ReenableTenant(_ context.Context, r *api.ReenableTenantRpcRequest, _ ...grpc.CallOption) (*api.Operation, error) {
	p.received = r
	if p.err != nil {
		return nil, p.err
	}
	if p.response != nil {
		return p.response, nil
	}
	return &api.Operation{
		OperationId: "op-reenable-1",
		Owner:       api.OperationOwnerEnum_OPERATION_OWNER_ENUM_TENANT,
		Kind:        api.OperationKindEnum_OPERATION_KIND_ENUM_REENABLE_TENANT,
		ResourceId:  r.GetTenantId(),
		Status:      api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		Stage:       api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED,
		RequestId:   r.GetContext().GetRequestId(),
	}, nil
}

func reenableTenantIdentity(tenantID string) *fakeIdentity {
	identity := platformIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REENABLETENANT)
	identity.decision.AudienceOwner = api.OwnerEnum_OWNER_ENUM_TENANT
	identity.decision.Resource = &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, Id: ptr(tenantID)}
	identity.decision.AuthorizationContextId = proto.String("fresh-reenable-tenant-authority")
	return identity
}

func reenableTenantRequest(path, body string) *http.Request {
	request := adminSessionRequest(http.MethodPost, path)
	request.Body = io.NopCloser(strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-CSRF-Token", "csrf-admin")
	request.Header.Set("Idempotency-Key", "reenable-tenant-command-1")
	request.Header.Set("x-opl-request-id", "req-reenable-tenant-1")
	return request
}

// TestReenableTenantAdminRouteUsesTenantOwnerAndPlatformScope proves the
// published re-enable command reaches the Tenant owner over the production
// client, with the operator's own platform scope and the tenant the path
// names.
func TestReenableTenantAdminRouteUsesTenantOwnerAndPlatformScope(t *testing.T) {
	probe := &reenableTenantProbe{}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	handler := NewServer(reader, reenableTenantIdentity("tenant-reenable")).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, reenableTenantRequest("/api/v2/admin/tenants/tenant-reenable/reenable", `{"reason":"operator_requested"}`))
	if response.Code != http.StatusAccepted {
		t.Fatalf("reenable status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"operationId":"op-reenable-1"`) {
		t.Fatalf("reenable response omitted the owner operation: %s", response.Body.String())
	}
	if probe.received == nil {
		t.Fatal("ReenableTenant owner was not called")
	}
	if probe.received.GetTenantId() != "tenant-reenable" {
		t.Fatalf("the owner received another tenant: %q", probe.received.GetTenantId())
	}
	if probe.received.GetBody().GetReason() != "operator_requested" {
		t.Fatalf("the owner received another reason: %q", probe.received.GetBody().GetReason())
	}
	call := probe.received.GetContext()
	if call.GetActorId() != "admin-1" || call.GetSessionId() != owneridentity.SessionReference("session-admin") {
		t.Fatalf("authenticated caller was not preserved: %v", call)
	}
	if call.GetScope().GetPlatform() == nil || call.GetScope().GetTenant() != nil {
		t.Fatalf("admin route did not send platform scope: %v", call.GetScope())
	}
	if call.GetRequestId() != "req-reenable-tenant-1" || call.GetIdempotencyKey() != "reenable-tenant-command-1" || call.GetAuthorizationContextId() != "fresh-reenable-tenant-authority" {
		t.Fatalf("write context was not preserved: %v", call)
	}
}

// TestReenableTenantAdminRouteRefusesMissingWriteGuards proves a re-enable
// without the live write guards never reaches the owner.
func TestReenableTenantAdminRouteRefusesMissingWriteGuards(t *testing.T) {
	for name, mutate := range map[string]func(*http.Request){
		"missing csrf":        func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
		"missing idempotency": func(r *http.Request) { r.Header.Del("Idempotency-Key") },
		"cross site":          func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		t.Run(name, func(t *testing.T) {
			probe := &reenableTenantProbe{}
			reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
			handler := NewServer(reader, reenableTenantIdentity("tenant-reenable")).Handler()
			request := reenableTenantRequest("/api/v2/admin/tenants/tenant-reenable/reenable", `{"reason":"operator_requested"}`)
			mutate(request)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusForbidden && response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			if probe.received != nil {
				t.Fatal("guard failure reached the ReenableTenant owner")
			}
		})
	}
}

// TestReenableTenantAdminRouteRefusesAnUnauthorizedCaller proves a caller the
// identity owner did not allow never reaches the owner.
func TestReenableTenantAdminRouteRefusesAnUnauthorizedCaller(t *testing.T) {
	probe := &reenableTenantProbe{}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	identity := reenableTenantIdentity("tenant-reenable")
	identity.decision.Result = api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED
	handler := NewServer(reader, identity).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, reenableTenantRequest("/api/v2/admin/tenants/tenant-reenable/reenable", `{"reason":"operator_requested"}`))
	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if probe.received != nil {
		t.Fatal("a denied caller reached the ReenableTenant owner")
	}
}

// TestReenableTenantAdminRoutePublishesTheOwnerRefusal proves the owner's own
// refusal keeps its canonical code instead of being masked as a bad gateway.
// The contract publishes TENANT_NOT_SUSPENDED as a conflict, so the route
// answers 409 with that code.
func TestReenableTenantAdminRoutePublishesTheOwnerRefusal(t *testing.T) {
	probe := &reenableTenantProbe{err: owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the tenant is not suspended"), api.ErrorCodeEnum_ERROR_CODE_ENUM_TENANT_NOT_SUSPENDED)}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	handler := NewServer(reader, reenableTenantIdentity("tenant-reenable")).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, reenableTenantRequest("/api/v2/admin/tenants/tenant-reenable/reenable", `{"reason":"operator_requested"}`))
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "TENANT_NOT_SUSPENDED") {
		t.Fatalf("the owner code was not published: %s", response.Body.String())
	}
}

func TestGetTenantLifecycleOperationAdminRoute(t *testing.T) {
	probe := &reenableTenantProbe{}
	reader := &tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe}
	identity := platformIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTLIFECYCLEOPERATION)
	identity.decision.AudienceOwner = api.OwnerEnum_OWNER_ENUM_TENANT
	identity.decision.Resource = &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, Id: ptr("tenant-coord")}
	handler := NewServer(reader, identity).Handler()

	req := adminSessionRequest(http.MethodGet, "/api/v2/admin/tenants/tenant-coord/operations/op-susp-1")
	req.Header.Set("x-opl-request-id", "req-get-op-1")
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.Code, resp.Body.String())
	}
	body := resp.Body.String()
	for _, want := range []string{`"tenantId":"tenant-coord"`, `"accessStatus":"revoked"`, `"workspaceActions"`, `"ws-1"`, `"already_deleted"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("response missing %s: %s", want, body)
		}
	}
	if probe.lifecycleReq.GetTenantId() != "tenant-coord" || probe.lifecycleReq.GetOperationId() != "op-susp-1" {
		t.Fatalf("unexpected gRPC request: %+v", probe.lifecycleReq)
	}

	// Denied caller never reaches Tenant owner.
	probe2 := &reenableTenantProbe{}
	idDenied := platformIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTLIFECYCLEOPERATION)
	idDenied.decision.Result = api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED
	hDenied := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe2}, idDenied).Handler()
	rDenied := httptest.NewRecorder()
	hDenied.ServeHTTP(rDenied, adminSessionRequest(http.MethodGet, "/api/v2/admin/tenants/tenant-coord/operations/op-susp-1"))
	if rDenied.Code != http.StatusForbidden || probe2.lifecycleReq != nil {
		t.Fatalf("denied status=%d probe=%v", rDenied.Code, probe2.lifecycleReq)
	}

	// Missing op maps NotFound to 404.
	probe3 := &reenableTenantProbe{lifecycleReadErr: status.Error(codes.NotFound, "tenant operation not found")}
	hNF := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: probe3}, identity).Handler()
	rNF := httptest.NewRecorder()
	hNF.ServeHTTP(rNF, adminSessionRequest(http.MethodGet, "/api/v2/admin/tenants/tenant-coord/operations/op-missing"))
	if rNF.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d body=%s", rNF.Code, rNF.Body.String())
	}
}
