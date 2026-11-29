package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
)

type planChangeWorkspaceProbe struct {
	api.WorkspaceProductServiceClient
	resized    *api.ResizeWorkspaceRpcRequest
	listed     *api.ListPlanChangesRpcRequest
	fetched    *api.GetPlanChangeRpcRequest
	cancelled  *api.CancelPlanChangeRpcRequest
	operation  *api.Operation
	planChange *api.PlanChange
	page       *api.PlanChangePage
	err        error
}

func (p *planChangeWorkspaceProbe) ResizeWorkspace(_ context.Context, r *api.ResizeWorkspaceRpcRequest, _ ...grpc.CallOption) (*api.Operation, error) {
	p.resized = r
	if p.err != nil {
		return nil, p.err
	}
	if p.operation != nil {
		return p.operation, nil
	}
	return &api.Operation{
		OperationId:      "op-resize-1",
		ResourceId:       "pc-1",
		Owner:            api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE,
		Kind:             api.OperationKindEnum_OPERATION_KIND_ENUM_RESIZE_WORKSPACE,
		Stage:            api.OperationStageEnum_OPERATION_STAGE_ENUM_QUOTE_BINDING,
		Status:           api.OperationStatusEnum_OPERATION_STATUS_ENUM_ACCEPTED,
		RequestId:        r.GetContext().GetRequestId(),
		CreatedAt:        timestamppb.Now(),
		UpdatedAt:        timestamppb.Now(),
		PollAfterSeconds: proto.Int32(4),
	}, nil
}

func (p *planChangeWorkspaceProbe) ListPlanChanges(_ context.Context, r *api.ListPlanChangesRpcRequest, _ ...grpc.CallOption) (*api.PlanChangePage, error) {
	p.listed = r
	if p.err != nil {
		return nil, p.err
	}
	if p.page != nil {
		return p.page, nil
	}
	return &api.PlanChangePage{Items: []*api.PlanChange{sampleBFFPlanChange()}}, nil
}

func (p *planChangeWorkspaceProbe) GetPlanChange(_ context.Context, r *api.GetPlanChangeRpcRequest, _ ...grpc.CallOption) (*api.PlanChange, error) {
	p.fetched = r
	if p.err != nil {
		return nil, p.err
	}
	if p.planChange != nil {
		return p.planChange, nil
	}
	return sampleBFFPlanChange(), nil
}

func (p *planChangeWorkspaceProbe) CancelPlanChange(_ context.Context, r *api.CancelPlanChangeRpcRequest, _ ...grpc.CallOption) (*api.Operation, error) {
	p.cancelled = r
	if p.err != nil {
		return nil, p.err
	}
	if p.operation != nil {
		return p.operation, nil
	}
	return &api.Operation{
		OperationId:       "op-cancel-pc-1",
		ResourceId:        r.GetPlanChangeId(),
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_CANCEL_PLAN_CHANGE,
		Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_SCHEDULE_CANCEL,
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
		RequestId:         r.GetContext().GetRequestId(),
		CreatedAt:         timestamppb.Now(),
		UpdatedAt:         timestamppb.Now(),
	}, nil
}

func sampleBFFPlanChange() *api.PlanChange {
	t := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	s := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	e := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ns := e
	ne := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return &api.PlanChange{
		Id:                            "pc-1",
		WorkspaceId:                   "ws-1",
		Kind:                          api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD,
		Status:                        api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_SCHEDULED,
		SourceComputePlanId:           "compute-pro",
		SourceStoragePlanId:           "storage-100",
		TargetComputePlanId:           "compute-basic",
		TargetStoragePlanId:           "storage-100",
		SourcePricePolicyVersionId:    "price-v1",
		TargetPricePolicyVersionId:    "price-v1",
		SourceSubscriptionId:          "sub-1",
		SourceSubscriptionVersion:     1,
		SourcePeriodId:                "period-1",
		SourceMonthlyUsdMicros:        50_000_000,
		TargetMonthlyUsdMicros:        20_000_000,
		QuoteId:                       "quote-resize-1",
		PolicyVersion:                 api.PlanChangePolicyVersionEnum_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		QuoteAt:                       timestamppb.New(t),
		PeriodStart:                   timestamppb.New(s),
		PeriodEnd:                     timestamppb.New(e),
		ChargeUsdMicros:               0,
		PlannedEffectiveAt:            timestamppb.New(e),
		OperationId:                   "op-resize-sched-1",
		ChargeStatus:                  api.PlanChangeChargeStatusEnum_PLAN_CHANGE_CHARGE_STATUS_ENUM_NOT_REQUIRED,
		NextPeriodStart:               timestamppb.New(ns),
		NextPeriodEnd:                 timestamppb.New(ne),
		NextPeriodChargeUsdMicros:     proto.Int64(20_000_000),
		NextPeriodChargeStatus:        api.PlanChangeNextPeriodChargeStatusEnum_PLAN_CHANGE_NEXT_PERIOD_CHARGE_STATUS_ENUM_NOT_REQUESTED.Enum(),
		ScheduleVersion:               0,
		ObservationResult:             api.PlanChangeObservationResultEnum_PLAN_CHANGE_OBSERVATION_RESULT_ENUM_CONFIRMED,
		Cancellable:                   true,
		CreatedAt:                     timestamppb.New(t),
		UpdatedAt:                     timestamppb.New(t),
		DeliveryOutcome:               api.PlanChangeDeliveryOutcomeEnum_PLAN_CHANGE_DELIVERY_OUTCOME_ENUM_PENDING,
		ResourceOutcome:               api.PlanChangeResourceOutcomeEnum_PLAN_CHANGE_RESOURCE_OUTCOME_ENUM_UNCHANGED,
		RuntimeReadbackRequirement:    api.PlanChangeRuntimeReadbackRequirementEnum_PLAN_CHANGE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED,
		CurrentRequirementValidation:  api.PlanChangeCurrentRequirementValidationEnum_PLAN_CHANGE_CURRENT_REQUIREMENT_VALIDATION_ENUM_VALID,
		ExecutionPlanId:               "exec-plan-1",
		ExecutionPlanDigest:           "sha256:exec",
		QuoteAtMilliseconds:           t.UnixMilli(),
		PeriodStartMilliseconds:       s.UnixMilli(),
		PeriodEndMilliseconds:         e.UnixMilli(),
		SourceFinancialSnapshotDigest: "sha256:snap",
	}
}

func planChangeWriteRequest(path, body, idem string) *http.Request {
	r := sessionRequest(http.MethodPost, path)
	r.Body = io.NopCloser(strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", "csrf-1")
	r.Header.Set("Idempotency-Key", idem)
	return r
}

func TestWorkspaceResizeRouteForwardsAndPublishesOwnerOperation(t *testing.T) {
	p := &planChangeWorkspaceProbe{}
	id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE, "ws-1")
	w := httptest.NewRecorder()
	NewWorkspaceHandler(p, id).ServeHTTP(w, planChangeWriteRequest("/api/v2/workspaces/ws-1/resize", `{"quoteId":"quote-resize-1"}`, "resize-idem-1"))

	if w.Code != http.StatusAccepted || w.Header().Get("Retry-After") != "4" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("response: %d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
	}
	if p.resized == nil || p.resized.GetWorkspaceId() != "ws-1" || p.resized.GetBody().GetQuoteId() != "quote-resize-1" {
		t.Fatalf("unexpected resize command: %+v", p.resized)
	}
	call := p.resized.GetContext()
	if call.GetActorId() != "actor-1" || call.GetScope().GetTenant().GetTenantId() != "tenant-1" || call.GetIdempotencyKey() != "resize-idem-1" {
		t.Fatalf("caller not preserved: %+v", call)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["operationId"] != "op-resize-1" || got["kind"] != "resize_workspace" || got["status"] != "accepted" {
		t.Fatalf("unexpected body: %v", got)
	}
}

func TestWorkspacePlanChangeListGetAndCancelRoutes(t *testing.T) {
	t.Run("list forwards pagination and serializes USDMicros spelling", func(t *testing.T) {
		p := &planChangeWorkspaceProbe{}
		id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPLANCHANGES, "ws-1")
		w := httptest.NewRecorder()
		NewWorkspaceHandler(p, id).ServeHTTP(w, sessionRequest(http.MethodGet, "/api/v2/workspaces/ws-1/plan-changes?cursor=cur-1&limit=10"))

		if w.Code != http.StatusOK || p.listed == nil {
			t.Fatalf("status=%d listed=%v body=%s", w.Code, p.listed, w.Body.String())
		}
		if p.listed.GetWorkspaceId() != "ws-1" || p.listed.GetQueryCursor() != "cur-1" || p.listed.GetQueryLimit() != 10 {
			t.Fatalf("unexpected list args: %+v", p.listed)
		}
		body := w.Body.String()
		for _, want := range []string{`"chargeUSDMicros":"0"`, `"sourceMonthlyUSDMicros":"50000000"`, `"targetMonthlyUSDMicros":"20000000"`, `"nextPeriodChargeUSDMicros":"20000000"`, `"scheduleVersion":"0"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing contract spelling %s in %s", want, body)
			}
		}
		if strings.Contains(body, "UsdMicros") {
			t.Fatalf("protobuf UsdMicros spelling leaked: %s", body)
		}
	})

	t.Run("list rejects invalid limit before calling owner", func(t *testing.T) {
		for _, query := range []string{"?limit=0", "?limit=101", "?limit=abc"} {
			p := &planChangeWorkspaceProbe{}
			id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPLANCHANGES, "ws-1")
			w := httptest.NewRecorder()
			NewWorkspaceHandler(p, id).ServeHTTP(w, sessionRequest(http.MethodGet, "/api/v2/workspaces/ws-1/plan-changes"+query))
			if w.Code != http.StatusBadRequest || p.listed != nil {
				t.Fatalf("%s: status=%d listed=%v body=%s", query, w.Code, p.listed, w.Body.String())
			}
		}
	})

	t.Run("get plan change forwards exact identifiers", func(t *testing.T) {
		p := &planChangeWorkspaceProbe{}
		id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE, "ws-1")
		expected, err := publicjson.Marshal(sampleBFFPlanChange())
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		NewWorkspaceHandler(p, id).ServeHTTP(w, sessionRequest(http.MethodGet, "/api/v2/workspaces/ws-1/plan-changes/pc-1"))
		if w.Code != http.StatusOK || p.fetched == nil || p.fetched.GetWorkspaceId() != "ws-1" || p.fetched.GetPlanChangeId() != "pc-1" {
			t.Fatalf("status=%d fetched=%+v body=%s", w.Code, p.fetched, w.Body.String())
		}
		if w.Body.String() != string(expected) {
			t.Fatalf("response mismatch:\ngot  %s\nwant %s", w.Body.String(), string(expected))
		}
	})

	t.Run("cancel decodes expectedScheduleVersion string and returns 202", func(t *testing.T) {
		p := &planChangeWorkspaceProbe{}
		id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CANCELPLANCHANGE, "ws-1")
		w := httptest.NewRecorder()
		NewWorkspaceHandler(p, id).ServeHTTP(w, planChangeWriteRequest("/api/v2/workspaces/ws-1/plan-changes/pc-1/cancel", `{"expectedScheduleVersion":"3","reason":"customer_requested"}`, "cancel-idem-1"))
		if w.Code != http.StatusAccepted || p.cancelled == nil {
			t.Fatalf("status=%d cancelled=%v body=%s", w.Code, p.cancelled, w.Body.String())
		}
		if p.cancelled.GetWorkspaceId() != "ws-1" || p.cancelled.GetPlanChangeId() != "pc-1" || p.cancelled.GetBody().GetExpectedScheduleVersion() != 3 || p.cancelled.GetBody().GetReason() != "customer_requested" {
			t.Fatalf("unexpected cancel request: %+v", p.cancelled)
		}
	})
}

func TestWorkspacePlanChangeWriteGuardsAndBusinessErrors(t *testing.T) {
	writeGuardCases := []struct {
		name   string
		mutate func(*http.Request, *fakeIdentity)
		want   int
	}{
		{"no session", func(r *http.Request, _ *fakeIdentity) { r.Header.Del("Cookie") }, 401},
		{"missing csrf", func(r *http.Request, _ *fakeIdentity) { r.Header.Del("X-CSRF-Token") }, 403},
		{"missing idempotency", func(r *http.Request, _ *fakeIdentity) { r.Header.Del("Idempotency-Key") }, 400},
		{"cross origin", func(r *http.Request, _ *fakeIdentity) { r.Header.Set("Origin", "https://foreign.test") }, 403},
		{"denied", func(_ *http.Request, i *fakeIdentity) {
			i.decision.Result = api.AuthorizationResult_AUTHORIZATION_RESULT_DENIED
		}, 403},
		{"unknown body field", func(r *http.Request, _ *fakeIdentity) {
			r.Body = io.NopCloser(strings.NewReader(`{"quoteId":"q","extra":"nope"}`))
		}, 400},
	}

	for _, tc := range writeGuardCases {
		t.Run("resize/"+tc.name, func(t *testing.T) {
			p := &planChangeWorkspaceProbe{}
			id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE, "ws-1")
			r := planChangeWriteRequest("/api/v2/workspaces/ws-1/resize", `{"quoteId":"q"}`, "idem-rg")
			tc.mutate(r, id)
			w := httptest.NewRecorder()
			NewWorkspaceHandler(p, id).ServeHTTP(w, r)
			if w.Code != tc.want || p.resized != nil {
				t.Fatalf("status=%d resized=%v body=%s", w.Code, p.resized, w.Body.String())
			}
		})
		t.Run("cancel/"+tc.name, func(t *testing.T) {
			p := &planChangeWorkspaceProbe{}
			id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CANCELPLANCHANGE, "ws-1")
			r := planChangeWriteRequest("/api/v2/workspaces/ws-1/plan-changes/pc-1/cancel", `{"expectedScheduleVersion":"0","reason":"cancel"}`, "idem-cg")
			tc.mutate(r, id)
			w := httptest.NewRecorder()
			NewWorkspaceHandler(p, id).ServeHTTP(w, r)
			if w.Code != tc.want || p.cancelled != nil {
				t.Fatalf("status=%d cancelled=%v body=%s", w.Code, p.cancelled, w.Body.String())
			}
		})
	}

	errorCases := []struct {
		code       api.ErrorCodeEnum
		grpcCode   codes.Code
		wantStatus int
		wantText   string
	}{
		{api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_EXISTS, codes.FailedPrecondition, 409, "PLAN_CHANGE_EXISTS"},
		{api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_NOT_CANCELLABLE, codes.FailedPrecondition, 409, "PLAN_CHANGE_NOT_CANCELLABLE"},
		{api.ErrorCodeEnum_ERROR_CODE_ENUM_SUBSCRIPTION_VERSION_CONFLICT, codes.FailedPrecondition, 409, "SUBSCRIPTION_VERSION_CONFLICT"},
		{api.ErrorCodeEnum_ERROR_CODE_ENUM_STORAGE_SHRINK_UNSUPPORTED, codes.InvalidArgument, 422, "STORAGE_SHRINK_UNSUPPORTED"},
		{api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_MIXED, codes.InvalidArgument, 422, "PLAN_TRANSITION_MIXED"},
	}
	for _, tc := range errorCases {
		t.Run("error/"+tc.wantText, func(t *testing.T) {
			p := &planChangeWorkspaceProbe{err: owneridentity.WithErrorCode(status.Error(tc.grpcCode, "internal diagnostic detail xyz"), tc.code)}
			id := workspaceIdentity(api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE, "ws-1")
			w := httptest.NewRecorder()
			NewWorkspaceHandler(p, id).ServeHTTP(w, planChangeWriteRequest("/api/v2/workspaces/ws-1/resize", `{"quoteId":"quote-1"}`, "idem-err"))
			if w.Code != tc.wantStatus || !strings.Contains(w.Body.String(), tc.wantText) {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.wantStatus, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "internal diagnostic detail xyz") {
				t.Fatalf("leaked internal diagnostic detail: %s", w.Body.String())
			}
		})
	}
}
