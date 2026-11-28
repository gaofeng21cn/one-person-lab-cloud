package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// The operator console reads the owners that hold the facts. These doubles
// stand for the Tenant, Workspace, Gateway and Fabric owners.

type operatorNativeTenantClient struct {
	api.TenantProductServiceClient
	page *api.OperatorGatewayAccountPage
	err  error
}

func (c *operatorNativeTenantClient) ListOperatorAccounts(_ context.Context, _ *api.ListOperatorAccountsRpcRequest, _ ...grpc.CallOption) (*api.OperatorGatewayAccountPage, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.page, nil
}

type operatorNativeWorkspaceClient struct {
	api.WorkspaceProductServiceClient
	page func(*api.ListOperatorWorkspacesRpcRequest) (*api.OperatorWorkspacePage, error)
	err  error
}

func (c *operatorNativeWorkspaceClient) ListOperatorWorkspaces(_ context.Context, request *api.ListOperatorWorkspacesRpcRequest, _ ...grpc.CallOption) (*api.OperatorWorkspacePage, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.page(request)
}

// operatorNativeWorkspacePage is the Workspace owner's own answer for one
// page: it echoes the page the caller asked for, so a read that spans pages
// is honest about the page it read.
func operatorNativeWorkspacePage(total int64, items []*api.OperatorWorkspace) func(*api.ListOperatorWorkspacesRpcRequest) (*api.OperatorWorkspacePage, error) {
	return func(request *api.ListOperatorWorkspacesRpcRequest) (*api.OperatorWorkspacePage, error) {
		page := &api.OperatorWorkspacePage{
			Total:    total,
			Page:     request.GetPage(),
			PageSize: request.GetPageSize(),
		}
		start := int(request.GetPage()-1) * int(request.GetPageSize())
		for index := start; index < start+int(request.GetPageSize()) && index < len(items); index++ {
			page.Items = append(page.Items, items[index])
		}
		return page, nil
	}
}

type operatorNativeGatewayClient struct {
	api.GatewayProductServiceClient
	err error
}

func (c *operatorNativeGatewayClient) ListRechargeRecords(_ context.Context, _ *api.ListRechargeRecordsRpcRequest, _ ...grpc.CallOption) (*api.WalletOperationPage, error) {
	if c.err != nil {
		return nil, c.err
	}
	return &api.WalletOperationPage{}, nil
}

type operatorNativeFabricClient struct {
	api.FabricCoordinationClient
	read *api.ResourceReadback
	err  error
}

func (c *operatorNativeFabricClient) ReadResources(_ context.Context, _ *api.ResourceReadbackRequest, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.read, nil
}

func operatorNativeServer(identity *operatorIdentity) *Server {
	return &Server{identity: identity}
}

func operatorNativeCaller() (context.Context, Caller) {
	caller := Caller{Session: &api.Session{ActorId: "operator-1"}, SessionID: "session-1"}
	return WithCaller(context.Background(), caller, "operator-request"), caller
}

func operatorNativeOverview(t *testing.T, server *Server) map[string]any {
	t.Helper()
	ctx, caller := operatorNativeCaller()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v2/operator/overview", nil)
	server.writeOperatorOverview(response, request, ctx, caller)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("envelope=%v", envelope)
	}
	return data
}

// TestOperatorOverviewComposesTheOwnersAnswers proves the dashboard is
// composed from the Tenant owner's account facts and the Workspace owner's own
// count, and that the facts no owner holds any more are reported as
// unavailable instead of a zero.
func TestOperatorOverviewComposesTheOwnersAnswers(t *testing.T) {
	identity := &operatorIdentity{}
	server := operatorNativeServer(identity)
	server.tenant = &operatorNativeTenantClient{page: &api.OperatorGatewayAccountPage{
		Total: 2, Page: 1, PageSize: operatorNativeAccountPageSize,
		Items: []*api.OperatorGatewayAccount{
			{ActorId: "42", Status: "active", WalletAvailable: true, WalletUsdMicros: 5000000, KeyCountAvailable: true, KeyCount: 3, UsageAvailable: true, TodayActualCostUsdMicros: 100, TotalActualCostUsdMicros: 900},
			{ActorId: "43", Status: "disabled", WalletAvailable: true, WalletUsdMicros: 1000000, KeyCountAvailable: true, KeyCount: 1, UsageAvailable: true, TodayActualCostUsdMicros: 50, TotalActualCostUsdMicros: 700},
		},
	}}
	ownerWorkspaces := make([]*api.OperatorWorkspace, 0, 37)
	for index := 0; index < 37; index++ {
		workspace := operatorNativeFixture()
		workspace.Workspace.Id = fmt.Sprintf("native-workspace-%d", index)
		ownerWorkspaces = append(ownerWorkspaces, workspace)
	}
	server.workspace = &operatorNativeWorkspaceClient{page: operatorNativeWorkspacePage(37, ownerWorkspaces)}
	server.gateway = &operatorNativeGatewayClient{}

	data := operatorNativeOverview(t, server)

	accounts := data["accounts"].(map[string]any)
	if accounts["source"] != "tenant" || accounts["available"] != true {
		t.Fatalf("accounts=%v", accounts)
	}
	accountFacts := accounts["data"].(map[string]any)
	if accountFacts["total"] != float64(2) || accountFacts["active"] != float64(1) || accountFacts["disabled"] != float64(1) {
		t.Fatalf("account facts=%v", accountFacts)
	}
	wallet := data["wallet"].(map[string]any)
	if wallet["source"] != "gateway" || wallet["available"] != true {
		t.Fatalf("wallet=%v", wallet)
	}
	if got := wallet["data"].(map[string]any)["usdMicros"]; got != "6000000" {
		t.Fatalf("wallet total=%v", got)
	}
	keys := data["keys"].(map[string]any)
	if keys["available"] != true || keys["data"].(map[string]any)["total"] != float64(4) {
		t.Fatalf("keys=%v", keys)
	}
	usage := data["usage"].(map[string]any)
	if usage["available"] != true || usage["data"].(map[string]any)["totalActualCostUsdMicros"] != float64(1600) {
		t.Fatalf("usage=%v", usage)
	}
	workspaces := data["workspaces"].(map[string]any)
	if workspaces["source"] != "workspace" || workspaces["available"] != true || workspaces["data"].(map[string]any)["total"] != float64(37) {
		t.Fatalf("workspaces=%v", workspaces)
	}
	resources := data["resources"].(map[string]any)
	if resources["available"] != false || resources["reasonCode"] != "owner_aggregate_not_available" || resources["data"] != nil {
		t.Fatalf("resources=%v", resources)
	}
	reconciliation := data["reconciliation"].(map[string]any)
	if reconciliation["available"] != false || reconciliation["reasonCode"] != "reconciliation_owner_retired" || reconciliation["data"] != nil {
		t.Fatalf("reconciliation=%v", reconciliation)
	}
	health := data["health"].(map[string]any)
	if health["available"] != true {
		t.Fatalf("health=%v", health)
	}
	healthFacts := health["data"].(map[string]any)
	if healthFacts["gateway"].(map[string]any)["available"] != true {
		t.Fatalf("gateway health=%v", healthFacts["gateway"])
	}
	if healthFacts["fabric"].(map[string]any)["reasonCode"] != "owner_read_not_available" {
		t.Fatalf("fabric health=%v", healthFacts["fabric"])
	}
	if healthFacts["ledger"].(map[string]any)["reasonCode"] != "owner_read_not_available" {
		t.Fatalf("ledger health=%v", healthFacts["ledger"])
	}
	if _, retired := healthFacts["controlPlane"]; retired {
		t.Fatalf("the retired Control Plane is still published as a health domain: %v", healthFacts)
	}
}

// TestOperatorOverviewNeverPublishesAPartialWalletTotal proves an account the
// owner could not answer for makes the wallet field unavailable instead of a
// sum of the accounts it could read.
func TestOperatorOverviewNeverPublishesAPartialWalletTotal(t *testing.T) {
	identity := &operatorIdentity{}
	server := operatorNativeServer(identity)
	server.tenant = &operatorNativeTenantClient{page: &api.OperatorGatewayAccountPage{
		Total: 2, Page: 1, PageSize: operatorNativeAccountPageSize,
		Items: []*api.OperatorGatewayAccount{
			{ActorId: "42", Status: "active", WalletAvailable: true, WalletUsdMicros: 5000000},
			{ActorId: "43", Status: "active", WalletAvailable: false},
		},
	}}
	server.workspace = &operatorNativeWorkspaceClient{page: operatorNativeWorkspacePage(0, nil)}
	server.gateway = &operatorNativeGatewayClient{}

	data := operatorNativeOverview(t, server)

	wallet := data["wallet"].(map[string]any)
	if wallet["available"] != false || wallet["reasonCode"] != "owner_read_incomplete" || wallet["data"] != nil {
		t.Fatalf("wallet=%v", wallet)
	}
	accounts := data["accounts"].(map[string]any)
	if accounts["available"] != true || accounts["data"].(map[string]any)["total"] != float64(2) {
		t.Fatalf("accounts=%v", accounts)
	}
}

// TestOperatorOverviewReportsAnUnreadableOwner proves an owner that cannot
// answer is reported as unavailable rather than as an empty or zero fact.
func TestOperatorOverviewReportsAnUnreadableOwner(t *testing.T) {
	identity := &operatorIdentity{}
	server := operatorNativeServer(identity)
	server.tenant = &operatorNativeTenantClient{err: status.Error(codes.Unavailable, "tenant unavailable")}
	server.workspace = &operatorNativeWorkspaceClient{err: status.Error(codes.DeadlineExceeded, "workspace deadline")}
	server.gateway = &operatorNativeGatewayClient{}

	data := operatorNativeOverview(t, server)

	accounts := data["accounts"].(map[string]any)
	if accounts["available"] != false || accounts["reasonCode"] != "owner_unavailable" || accounts["data"] != nil {
		t.Fatalf("accounts=%v", accounts)
	}
	workspaces := data["workspaces"].(map[string]any)
	if workspaces["available"] != false || workspaces["reasonCode"] != "owner_unavailable" || workspaces["data"] != nil {
		t.Fatalf("workspaces=%v", workspaces)
	}
}

// TestOperatorRuntimeObservationsComposeTheWorkspaceAndFabricOwners proves the
// Runtime observation is read from the Workspace owner's workspace list and the
// Fabric owner's resource readback.
func TestOperatorRuntimeObservationsComposeTheWorkspaceAndFabricOwners(t *testing.T) {
	identity := &operatorIdentity{}
	server := operatorNativeServer(identity)
	server.workspace = &operatorNativeWorkspaceClient{page: operatorNativeWorkspacePage(1, []*api.OperatorWorkspace{operatorNativeFixture()})}
	server.fabric = &operatorNativeFabricClient{read: &api.ResourceReadback{
		ResourceSetId: "native-set", WorkspaceId: "native-workspace", ResourceVersion: "v1",
		Outcome: api.Observation_OBSERVATION_CONFIRMED, ObservedAt: timestamppb.Now(),
		Resources: []*api.ResourceFact{{Id: "runtime-1", Kind: "workspace_runtime", State: "running"}},
	}}

	ctx, caller := operatorNativeCaller()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v2/operator/runtime-observations", nil)
	server.writeOperatorRuntimeObservations(response, request, ctx, caller)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Source string `json:"source"`
		Data   struct {
			BusinessTotal int64 `json:"businessTotal"`
			ObservedTotal int64 `json:"observedTotal"`
			RunningCount  int64 `json:"runningCount"`
			Items         []struct {
				WorkspaceID   string `json:"workspaceId"`
				ObjectRef     string `json:"objectRef"`
				RuntimeID     string `json:"runtimeId"`
				BusinessState string `json:"businessState"`
				DesiredState  string `json:"desiredState"`
				ObservedState string `json:"observedState"`
				Ownership     string `json:"ownership"`
				Status        string `json:"status"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Source != "workspace+fabric" {
		t.Fatalf("source=%v", envelope.Source)
	}
	if envelope.Data.BusinessTotal != 1 || envelope.Data.ObservedTotal != 1 || envelope.Data.RunningCount != 1 {
		t.Fatalf("counts=%+v", envelope.Data)
	}
	if len(envelope.Data.Items) != 1 {
		t.Fatalf("items=%+v", envelope.Data.Items)
	}
	item := envelope.Data.Items[0]
	if item.WorkspaceID != "native-workspace" || item.ObjectRef != "runtime-1" || item.RuntimeID != "runtime-1" {
		t.Fatalf("item=%+v", item)
	}
	if item.BusinessState != "running" || item.DesiredState != "running" || item.ObservedState != "running" {
		t.Fatalf("item states=%+v", item)
	}
	if item.Ownership != "verified" || item.Status != "running" {
		t.Fatalf("item ownership/status=%+v", item)
	}
}

// TestOperatorRuntimeObservationsReportAnUnmatchedRuntime proves a Workspace
// the Fabric owner cannot confirm a runtime for is reported as needing
// attention instead of a running object.
func TestOperatorRuntimeObservationsReportAnUnmatchedRuntime(t *testing.T) {
	identity := &operatorIdentity{}
	server := operatorNativeServer(identity)
	server.workspace = &operatorNativeWorkspaceClient{page: operatorNativeWorkspacePage(1, []*api.OperatorWorkspace{operatorNativeFixture()})}
	server.fabric = &operatorNativeFabricClient{read: &api.ResourceReadback{
		ResourceSetId: "native-set", WorkspaceId: "native-workspace", ResourceVersion: "v1",
		Outcome: api.Observation_OBSERVATION_CONFIRMED, ObservedAt: timestamppb.Now(),
	}}

	ctx, caller := operatorNativeCaller()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v2/operator/runtime-observations", nil)
	server.writeOperatorRuntimeObservations(response, request, ctx, caller)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			AttentionCount int64 `json:"attentionCount"`
			ObservedTotal  int64 `json:"observedTotal"`
			Items          []struct {
				Status     string `json:"status"`
				ReasonCode string `json:"reasonCode"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.AttentionCount != 1 || envelope.Data.ObservedTotal != 0 {
		t.Fatalf("counts=%+v", envelope.Data)
	}
	if len(envelope.Data.Items) != 1 || envelope.Data.Items[0].Status != "attention" || envelope.Data.Items[0].ReasonCode != "runtime_missing" {
		t.Fatalf("items=%+v", envelope.Data.Items)
	}
}

// TestTheRetiredOperatorRoutesAreGone proves the three retired operator
// surfaces answer nothing: the reconciliation list, the workspace launch
// recovery and the account-scoped wallet adjustment read have no owner.
//
// The retired paths are written out as they were: the Control Plane retirement
// gate scans the bridge paths, not the Console BFF's own retired routes, and a
// future check that adds them must be able to see them here.
func TestTheRetiredOperatorRoutesAreGone(t *testing.T) {
	identity := &fakeIdentity{
		session:  &api.Session{ActorId: "operator-1", CsrfToken: "csrf-1"},
		decision: allowOperatorDecision("operator-1"),
	}
	server := NewServer(nil, identity)
	handler := server.Handler()
	for _, path := range []string{
		"/api/v2/operator/reconciliation",
		"/api/v2/operator/workspace-launches/op-1/recovery",
		"/api/v2/operator/wallet-adjustments/op-1",
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, sessionRequest(http.MethodGet, path))
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s status=%d body=%s", path, response.Code, response.Body.String())
		}
	}
}

// TestOperatorOverviewAuthorizesEveryOwnerItReads proves each owner read
// carries its own CloudIdentity decision, so no owner's answer is published
// under another owner's authorization.
func TestOperatorOverviewAuthorizesEveryOwnerItReads(t *testing.T) {
	identity := &operatorIdentity{}
	server := operatorNativeServer(identity)
	server.tenant = &operatorNativeTenantClient{page: &api.OperatorGatewayAccountPage{Total: 0, Page: 1, PageSize: operatorNativeAccountPageSize}}
	server.workspace = &operatorNativeWorkspaceClient{page: operatorNativeWorkspacePage(0, nil)}
	server.gateway = &operatorNativeGatewayClient{}

	operatorNativeOverview(t, server)

	actions := map[api.AuthorizationActionEnum]bool{}
	for _, request := range identity.calls {
		actions[request.GetAction()] = true
	}
	for _, action := range []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORWORKSPACES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECHARGERECORDS,
	} {
		if !actions[action] {
			t.Fatalf("owner decision %v was never asked: %v", action, identity.calls)
		}
	}
	for _, request := range identity.calls {
		if request.GetScope().GetPlatform() == nil || request.GetScope().GetTenant() != nil {
			t.Fatalf("owner decision is not platform scoped: %v", request.GetScope())
		}
	}
}

// allowOperatorDecision is the platform-operator decision the operator reads
// share. It is platform scoped: a tenant administrator never inherits it.
func allowOperatorDecision(actor string) *api.AuthorizationDecision {
	return &api.AuthorizationDecision{
		ActorId:           actor,
		SessionId:         proto.String(owneridentity.SessionReference("session-1")),
		Scope:             &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
		PermissionVersion: 1,
		IssuedAt:          timestamppb.New(time.Now().Add(-time.Minute)),
		ExpiresAt:         timestamppb.New(time.Now().Add(time.Minute)),
		Result:            api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED,
		Issuer:            api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
		Action:            api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPUBLISHERNAMESPACE,
		AudienceOwner:     api.OwnerEnum_OWNER_ENUM_CAPABILITY,
		Resource:          &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
	}
}
