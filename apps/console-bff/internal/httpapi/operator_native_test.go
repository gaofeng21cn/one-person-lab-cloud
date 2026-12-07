package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opl-cloud/apps/console-bff/internal/clients"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
	read func(context.Context, *api.ListOperatorAccountsRpcRequest) error
	err  error
}

func (c *operatorNativeTenantClient) ListOperatorAccounts(ctx context.Context, request *api.ListOperatorAccountsRpcRequest, _ ...grpc.CallOption) (*api.OperatorGatewayAccountPage, error) {
	if request.GetSegment() != "external_commercial" {
		return nil, status.Error(codes.InvalidArgument, "overview must request commercial accounts")
	}
	if c.err != nil {
		return nil, c.err
	}
	if c.read != nil {
		return c.page, c.read(ctx, request)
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
	read func(context.Context, *api.ListRechargeRecordsRpcRequest) error
	err  error
}

func (c *operatorNativeGatewayClient) ListRechargeRecords(ctx context.Context, request *api.ListRechargeRecordsRpcRequest, _ ...grpc.CallOption) (*api.WalletOperationPage, error) {
	if c.err != nil {
		return nil, c.err
	}
	if c.read != nil {
		return &api.WalletOperationPage{}, c.read(ctx, request)
	}
	return &api.WalletOperationPage{}, nil
}

type operatorNativeFabricClient struct {
	api.FabricCoordinationClient
	observe func(context.Context, *api.ResourceReadbackRequest) (*api.ResourceReadback, error)
	read    *api.ResourceReadback
	err     error
}

func (c *operatorNativeFabricClient) ReadResources(ctx context.Context, request *api.ResourceReadbackRequest, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	if c.err != nil {
		return nil, c.err
	}
	if c.observe != nil {
		return c.observe(ctx, request)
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
		Summary: &api.OperatorAccountSegmentSummary{
			TotalGatewayUsers: 20, ExternalCommercialCount: 2, UnclassifiedCount: 7,
			UnclassifiedWithBalanceCount: 3, InternalStaffCount: 6, SandboxTestCount: 5,
		},
		Items: []*api.OperatorGatewayAccount{
			{ActorId: "42", Segment: "external_commercial", Status: "active", WalletAvailable: true, WalletUsdMicros: 5000000, KeyCountAvailable: true, KeyCount: 3, UsageAvailable: true, TodayActualCostUsdMicros: 100, TotalActualCostUsdMicros: 900},
			{ActorId: "43", Segment: "external_commercial", Status: "disabled", WalletAvailable: true, WalletUsdMicros: 1000000, KeyCountAvailable: true, KeyCount: 1, UsageAvailable: true, TodayActualCostUsdMicros: 50, TotalActualCostUsdMicros: 700},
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
	if accountFacts["scope"] != "external_commercial" || accountFacts["totalGatewayUsers"] != float64(20) ||
		accountFacts["unclassifiedCount"] != float64(7) || accountFacts["unclassifiedWithBalanceCount"] != float64(3) ||
		accountFacts["internalAndTestCount"] != float64(11) {
		t.Fatalf("commercial scope or directory summary missing: %v", accountFacts)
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
	if resources["available"] != false || resources["reasonCode"] != "owner_unconfigured" || resources["data"] != nil {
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
	if healthFacts["fabric"].(map[string]any)["reasonCode"] != "owner_unconfigured" {
		t.Fatalf("fabric health=%v", healthFacts["fabric"])
	}
	if healthFacts["ledger"].(map[string]any)["reasonCode"] != "owner_unconfigured" {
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
			{ActorId: "42", Segment: "external_commercial", Status: "active", WalletAvailable: true, WalletUsdMicros: 5000000},
			{ActorId: "43", Segment: "external_commercial", Status: "active", WalletAvailable: false},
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

type operatorNativeLedgerClient struct {
	api.LedgerProductServiceClient
	read func(context.Context, *api.ListReceiptsRpcRequest) error
}

func (c *operatorNativeLedgerClient) ListReceipts(ctx context.Context, request *api.ListReceiptsRpcRequest, _ ...grpc.CallOption) (*api.ReceiptPage, error) {
	return &api.ReceiptPage{}, c.read(ctx, request)
}

func TestOperatorHealthAndOverviewProbeOwnersConcurrently(t *testing.T) {
	for _, overview := range []bool{false, true} {
		t.Run(fmt.Sprintf("overview=%t", overview), func(t *testing.T) {
			s := operatorNativeServer(&operatorIdentity{})
			ctx, caller := operatorNativeCaller()
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			started := make(chan *api.CallContext, 4)
			release := make(chan struct{})
			probe := func(ctx context.Context, call *api.CallContext, action api.AuthorizationActionEnum) error {
				if call != clients.CallContext(ctx) || call.GetAuthorizationContextId() != action.String() {
					t.Errorf("probe %s used another owner's context: %v", action, call)
				}
				started <- call
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			s.tenant = &operatorNativeTenantClient{
				page: &api.OperatorGatewayAccountPage{Page: 1, PageSize: operatorNativeAccountPageSize},
				read: func(ctx context.Context, request *api.ListOperatorAccountsRpcRequest) error {
					return probe(ctx, request.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS)
				},
			}
			s.gateway = &operatorNativeGatewayClient{read: func(ctx context.Context, request *api.ListRechargeRecordsRpcRequest) error {
				return probe(ctx, request.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECHARGERECORDS)
			}}
			s.ledger = &operatorNativeLedgerClient{read: func(ctx context.Context, request *api.ListReceiptsRpcRequest) error {
				if request.GetQueryLimit() != 1 {
					t.Errorf("Ledger probe limit=%d", request.GetQueryLimit())
				}
				return probe(ctx, request.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECEIPTS)
			}}
			var lists atomic.Int32
			s.workspace = &operatorNativeWorkspaceClient{page: func(request *api.ListOperatorWorkspacesRpcRequest) (*api.OperatorWorkspacePage, error) {
				lists.Add(1)
				return operatorNativeWorkspacePage(1, []*api.OperatorWorkspace{operatorNativeFixture()})(request)
			}}
			s.fabric = &operatorNativeFabricClient{observe: func(ctx context.Context, request *api.ResourceReadbackRequest) (*api.ResourceReadback, error) {
				return &api.ResourceReadback{WorkspaceId: request.WorkspaceId, ResourceSetId: request.ResourceSetId,
						ResourceVersion: "1", Outcome: api.Observation_OBSERVATION_CONFIRMED,
						Resources: []*api.ResourceFact{{Id: "runtime", Kind: "workspace_runtime", State: "running"}, {Id: "storage", Kind: "storage", State: "confirmed"}}},
					probe(ctx, request.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READOPERATORRESOURCES)
			}}
			type response struct {
				data map[string]any
				err  error
			}
			done := make(chan response, 1)
			want := 3
			go func() {
				read := s.readOperatorHealth
				if overview {
					read = s.readOperatorOverview
				}
				data, err := read(ctx, caller)
				done <- response{data, err}
			}()
			if overview {
				want++
			}
			seen := map[*api.CallContext]bool{}
			for range want {
				select {
				case call := <-started:
					if seen[call] || call == clients.CallContext(ctx) {
						t.Errorf("shared authorization context: %v", call)
					}
					seen[call] = true
				case <-ctx.Done():
					t.Fatal("owner reads did not overlap")
				}
			}
			close(release)
			result := <-done
			if result.err != nil || lists.Load() != 1 {
				t.Fatalf("result=%+v lists=%d", result, lists.Load())
			}
			health := result.data
			if overview {
				health = result.data["health"].(map[string]any)["data"].(map[string]any)
				resources := result.data["resources"].(map[string]any)
				if resources["available"] != true || resources["data"].(map[string]any)["total"] != 2 {
					t.Fatalf("resources=%v", resources)
				}
			}
			for _, name := range []string{"gateway", "ledger", "fabric", "runtime"} {
				if source := health[name].(map[string]any); source["available"] != true || source["data"].(map[string]any)["ready"] != true {
					t.Errorf("%s health=%v", name, source)
				}
			}
		})
	}
}

func TestOperatorOverviewWithPartialFabricRead(t *testing.T) {
	s := operatorNativeServer(&operatorIdentity{})
	first, second := operatorNativeFixture(), operatorNativeFixture()
	second.Workspace.Id, second.ResourceSetId = "other-workspace", "other-set"
	s.workspace = &operatorNativeWorkspaceClient{page: operatorNativeWorkspacePage(2, []*api.OperatorWorkspace{first, second})}
	s.fabric = &operatorNativeFabricClient{observe: func(_ context.Context, request *api.ResourceReadbackRequest) (*api.ResourceReadback, error) {
		if request.GetWorkspaceId() == second.Workspace.Id {
			return nil, status.Error(codes.DeadlineExceeded, "timed out")
		}
		return &api.ResourceReadback{WorkspaceId: request.WorkspaceId, ResourceSetId: request.ResourceSetId, ResourceVersion: "1",
			Outcome: api.Observation_OBSERVATION_CONFIRMED, Resources: []*api.ResourceFact{{Id: "compute", Kind: "compute", State: "confirmed"}}}, nil
	}}
	s.ledger = &operatorNativeLedgerClient{read: func(context.Context, *api.ListReceiptsRpcRequest) error {
		return status.Error(codes.Unavailable, "Ledger unavailable")
	}}

	overview := operatorNativeOverview(t, s)
	health := overview["health"].(map[string]any)["data"].(map[string]any)
	for name, source := range map[string]any{"resources": overview["resources"], "fabric": health["fabric"], "runtime": health["runtime"], "ledger": health["ledger"]} {
		envelope := source.(map[string]any)
		if envelope["available"] != false || envelope["reasonCode"] != "owner_unavailable" || envelope["data"] != nil {
			t.Errorf("%s=%v", name, envelope)
		}
	}
	if workspace := overview["workspaces"].(map[string]any); workspace["data"].(map[string]any)["total"] != float64(2) {
		t.Fatalf("workspace count=%v", workspace)
	}
}

func TestOperatorRuntimeFanoutBoundsReadsAndPreservesOrder(t *testing.T) {
	s := operatorNativeServer(&operatorIdentity{})
	var workspaces []*api.OperatorWorkspace
	for index := range operatorWorkspaceReadConcurrency + 2 {
		workspace := operatorNativeFixture()
		workspace.Workspace.Id = fmt.Sprintf("workspace-%d", index)
		workspaces = append(workspaces, workspace)
	}
	s.workspace = &operatorNativeWorkspaceClient{page: operatorNativeWorkspacePage(int64(len(workspaces)), workspaces)}
	ctx, caller := operatorNativeCaller()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	entered := make(chan struct{}, len(workspaces))
	release := make(chan struct{})
	latest := time.Date(2026, 11, 29, 10, 0, 0, 1, time.UTC)
	s.fabric = &operatorNativeFabricClient{observe: func(ctx context.Context, request *api.ResourceReadbackRequest) (*api.ResourceReadback, error) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		at := latest.Truncate(time.Second)
		if request.WorkspaceId == workspaces[0].Workspace.Id {
			at = latest
		}
		return &api.ResourceReadback{WorkspaceId: request.WorkspaceId, ResourceSetId: request.ResourceSetId, ResourceVersion: "1",
			Outcome: api.Observation_OBSERVATION_CONFIRMED, ObservedAt: timestamppb.New(at)}, nil
	}}
	done := make(chan map[string]any, 1)
	go func() {
		result, err := s.readOperatorRuntimeObservations(ctx, caller)
		if err != nil {
			t.Error(err)
		}
		done <- result
	}()
	for range operatorWorkspaceReadConcurrency {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("runtime observations did not fan out")
		}
	}
	select {
	case <-entered:
		t.Error("runtime observations exceeded the concurrency limit")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	result := <-done
	items := result["items"].([]any)
	for index, item := range items {
		if item.(map[string]any)["workspaceId"] != workspaces[index].Workspace.Id {
			t.Fatalf("items out of order: %v", items)
		}
	}
	if result["observedAt"] != latest.Format(time.RFC3339Nano) {
		t.Fatalf("observedAt=%v", result["observedAt"])
	}
}

func TestOperatorOverviewSharesAccountReadAfterCheckingBothCallers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := &operatorIdentity{}
		server := operatorNativeServer(id)
		started, release := make(chan struct{}), make(chan struct{})
		var reads atomic.Int32
		server.tenant = &operatorNativeTenantClient{
			page: &api.OperatorGatewayAccountPage{Page: 1, PageSize: operatorNativeAccountPageSize},
			read: func(context.Context, *api.ListOperatorAccountsRpcRequest) error {
				if reads.Add(1) == 1 {
					close(started)
				}
				<-release
				return nil
			},
		}
		errors := make(chan error, 2)
		read := func(actor string) {
			caller := Caller{Session: &api.Session{ActorId: actor}, SessionID: actor + "-session"}
			_, err := server.readOperatorOverview(WithCaller(t.Context(), caller, actor+"-request"), caller)
			errors <- err
		}
		go read("operator-1")
		<-started
		go read("operator-2")
		synctest.Wait()
		close(release)
		for range 2 {
			if err := <-errors; err != nil {
				t.Fatal(err)
			}
		}
		if got := reads.Load(); got != 1 {
			t.Fatalf("two concurrent overviews made %d account reads", got)
		}
		if len(id.calls) != 2 || id.calls[0].GetActorId() != "operator-1" || id.calls[1].GetActorId() != "operator-2" {
			t.Fatalf("account authorization did not separately check each caller: %v", id.calls)
		}
	})
}
