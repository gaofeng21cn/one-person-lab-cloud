package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/publicjson"
)

type serverlessWorkspaceProbe struct {
	api.WorkspaceProductServiceClient
	request   proto.Message
	operation *api.Operation
	link      *api.WorkspaceArchiveDownloadLink
	workspace *api.Workspace
}

func (p *serverlessWorkspaceProbe) StopWorkspace(_ context.Context, r *api.StopWorkspaceRpcRequest, _ ...grpc.CallOption) (*api.Operation, error) {
	p.request = r
	return p.operation, nil
}
func (p *serverlessWorkspaceProbe) StartWorkspace(_ context.Context, r *api.StartWorkspaceRpcRequest, _ ...grpc.CallOption) (*api.Operation, error) {
	p.request = r
	return p.operation, nil
}
func (p *serverlessWorkspaceProbe) ArchiveWorkspace(_ context.Context, r *api.ArchiveWorkspaceRpcRequest, _ ...grpc.CallOption) (*api.Operation, error) {
	p.request = r
	return p.operation, nil
}
func (p *serverlessWorkspaceProbe) RestoreWorkspace(_ context.Context, r *api.RestoreWorkspaceRpcRequest, _ ...grpc.CallOption) (*api.Operation, error) {
	p.request = r
	return p.operation, nil
}
func (p *serverlessWorkspaceProbe) GetArchiveDownloadLink(_ context.Context, r *api.GetArchiveDownloadLinkRpcRequest, _ ...grpc.CallOption) (*api.WorkspaceArchiveDownloadLink, error) {
	p.request = r
	return p.link, nil
}
func (p *serverlessWorkspaceProbe) GetWorkspace(context.Context, *api.GetWorkspaceRpcRequest, ...grpc.CallOption) (*api.Workspace, error) {
	return proto.Clone(p.workspace).(*api.Workspace), nil
}
func (p *serverlessWorkspaceProbe) ListWorkspaces(context.Context, *api.ListWorkspacesRpcRequest, ...grpc.CallOption) (*api.WorkspacePage, error) {
	return &api.WorkspacePage{Items: []*api.Workspace{p.workspace}}, nil
}

func TestServerlessWorkspaceRoutes(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		action     api.AuthorizationActionEnum
		kind       api.OperationKindEnum
		request    proto.Message
	}{
		{"stop", `{"reason":"pause"}`, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE, api.OperationKindEnum_OPERATION_KIND_ENUM_STOP_WORKSPACE, &api.StopWorkspaceRpcRequest{WorkspaceId: "ws-1", Body: &api.StopWorkspaceRequest{Reason: proto.String("pause")}}},
		{"start", `{"quoteId":"q-start"}`, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTWORKSPACE, api.OperationKindEnum_OPERATION_KIND_ENUM_START_WORKSPACE, &api.StartWorkspaceRpcRequest{WorkspaceId: "ws-1", Body: &api.ApplyQuoteRequest{QuoteId: "q-start"}}},
		{"archive", `{}`, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE, api.OperationKindEnum_OPERATION_KIND_ENUM_ARCHIVE_WORKSPACE, &api.ArchiveWorkspaceRpcRequest{WorkspaceId: "ws-1", Body: &api.ArchiveWorkspaceRequest{}}},
		{"restore", `{"quoteId":"q-restore"}`, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREWORKSPACE, api.OperationKindEnum_OPERATION_KIND_ENUM_RESTORE_WORKSPACE, &api.RestoreWorkspaceRpcRequest{WorkspaceId: "ws-1", Body: &api.ApplyQuoteRequest{QuoteId: "q-restore"}}},
		{"archive-download-link", "", api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETARCHIVEDOWNLOADLINK, 0, &api.GetArchiveDownloadLinkRpcRequest{WorkspaceId: "ws-1"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			p := &serverlessWorkspaceProbe{}
			h := NewWorkspaceHandler(p, workspaceIdentity(tc.action, "ws-1"))
			var response proto.Message
			method, want := http.MethodPost, http.StatusAccepted
			if tc.kind == 0 {
				method, want = http.MethodGet, http.StatusOK
				p.link = &api.WorkspaceArchiveDownloadLink{WorkspaceId: "ws-1", DownloadUrl: "https://archive.example/object", ExpiresAt: timestamppb.Now(), ArchiveSha256: strings.Repeat("a", 64), ArchiveSizeBytes: 1234}
				response = p.link
			} else {
				p.operation = &api.Operation{OperationId: "op-1", ResourceId: "ws-1", Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE, Kind: tc.kind,
					Stage: api.OperationStageEnum_OPERATION_STAGE_ENUM_IDENTITY_VERIFICATION, Status: api.OperationStatusEnum_OPERATION_STATUS_ENUM_ACCEPTED, RequestId: "request-1", CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now()}
				response = p.operation
			}
			request := func(body string) *http.Request {
				r := sessionRequest(method, "/api/v2/workspaces/ws-1/"+tc.path)
				if method == http.MethodPost {
					r.Body = io.NopCloser(strings.NewReader(body))
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("X-CSRF-Token", "csrf-1")
					r.Header.Set("Idempotency-Key", "serverless-1")
				}
				return r
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, request(tc.body))
			if w.Code != want || p.request == nil || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d request=%v response=%s", w.Code, p.request, w.Body)
			}
			fields := p.request.ProtoReflect().Descriptor().Fields()
			contextField := fields.ByName("context")
			call := p.request.ProtoReflect().Get(contextField).Message().Interface().(*api.CallContext)
			if call.GetActorId() != "actor-1" || (tc.kind != 0 && call.GetIdempotencyKey() != "serverless-1") {
				t.Fatalf("caller was not forwarded: %v", call)
			}
			p.request.ProtoReflect().Clear(contextField)
			if !proto.Equal(tc.request, p.request) {
				t.Fatalf("owner request=%v want %v", p.request, tc.request)
			}
			if err := publicjson.Unmarshal(w.Body.Bytes(), proto.Clone(response)); err != nil {
				t.Fatalf("strict response decoding: %v", err)
			}
			var objects map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &objects); err != nil {
				t.Fatal(err)
			}
			if tc.kind == 0 {
				if objects["archiveSizeBytes"] != "1234" {
					t.Fatalf("archive size differs from OpenAPI int64 JSON: %v", objects)
				}
				return
			}
			for _, guard := range []struct {
				header, value string
				want          int
			}{
				{"X-CSRF-Token", "", 403}, {"Idempotency-Key", "", 400}, {"Origin", "https://foreign.test", 403},
			} {
				p.request = nil
				r := request(tc.body)
				r.Header.Set(guard.header, guard.value)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != guard.want || p.request != nil {
					t.Fatalf("%s guard status=%d owner=%v", guard.header, w.Code, p.request)
				}
			}
			p.request = nil
			w = httptest.NewRecorder()
			h.ServeHTTP(w, request(`{"forged":true}`))
			if w.Code != 400 || p.request != nil {
				t.Fatalf("strict request status=%d owner=%v", w.Code, p.request)
			}
		})
	}
}

func TestServerlessWorkspaceReadModels(t *testing.T) {
	states := map[api.WorkspaceStatusEnum]string{
		api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_STOPPED_HOT:   "stopped_hot",
		api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_ARCHIVING:     "archiving",
		api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_ARCHIVED_COLD: "archived_cold",
		api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_RESTORING:     "restoring",
	}
	for state, want := range states {
		if got := operatorWorkspaceState(state); got != want {
			t.Errorf("operator state %v = %s, want %s", state, got, want)
		}
	}
	mode := api.WorkspaceBillingModeEnum_WORKSPACE_BILLING_MODE_ENUM_SERVERLESS_CEILING
	p := &serverlessWorkspaceProbe{workspace: &api.Workspace{Id: "ws-1", Name: "Workspace", ComputePlanId: "compute", StoragePlanId: "storage", Version: 1, CreatedAt: timestamppb.Now(), UpdatedAt: timestamppb.Now(),
		Status: api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_ARCHIVED_COLD, BillingMode: &mode, TierCode: proto.String("pro"), Region: proto.String("region"), FabricTargetId: proto.String("target"),
		ApplicationAvailability: api.WorkspaceApplicationAvailabilityEnum_WORKSPACE_APPLICATION_AVAILABILITY_ENUM_UNAVAILABLE,
		ResourceReadiness:       api.WorkspaceResourceReadinessEnum_WORKSPACE_RESOURCE_READINESS_ENUM_UNAVAILABLE,
		DeliveryModel:           api.WorkspaceDeliveryModelEnum_WORKSPACE_DELIVERY_MODEL_ENUM_AGENT_SAAS,
		StoppedAt:               timestamppb.Now(), HotRetentionUntil: timestamppb.Now(), ArchivedAt: timestamppb.Now(), ColdRetentionUntil: timestamppb.Now(),
		ArchiveSha256: proto.String(strings.Repeat("a", 64)), ArchiveSizeBytes: proto.Int64(1234), DailyUsdMicros: proto.Int64(123456), CurrentPeriodDays: proto.Int32(7)}}
	for _, route := range []struct {
		path, id string
		action   api.AuthorizationActionEnum
	}{
		{"/api/v2/workspaces/ws-1", "ws-1", api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE},
		{"/api/v2/workspaces", "", api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWORKSPACES},
	} {
		w := httptest.NewRecorder()
		NewWorkspaceHandler(p, workspaceIdentity(route.action, route.id)).ServeHTTP(w, sessionRequest(http.MethodGet, route.path))
		if w.Code != 200 {
			t.Fatalf("%s status=%d body=%s", route.path, w.Code, w.Body)
		}
		got := &api.Workspace{}
		if route.id == "" {
			page := &api.WorkspacePage{}
			if err := publicjson.Unmarshal(w.Body.Bytes(), page); err != nil {
				t.Fatal(err)
			}
			if len(page.Items) != 1 {
				t.Fatalf("unexpected page: %v", page)
			}
			got = page.Items[0]
		} else if err := publicjson.Unmarshal(w.Body.Bytes(), got); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(p.workspace, got) {
			t.Fatalf("%s lost owner fields: got %v want %v", route.path, got, p.workspace)
		}
	}
}
