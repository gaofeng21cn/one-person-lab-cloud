package identity_test

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

type stubTenantWorkspacesClient struct {
	api.TenantWorkspaceCoordinationClient
	suspendCalls int
	resumeCalls  int
	lastSuspend  *api.TenantWorkspaceLifecycleCommand
	lastResume   *api.ResumeTenantWorkspacesRequest
	suspendErr   error
	resumeErr    error
	suspendResp  *api.TenantWorkspaceLifecycleReadback
	resumeResp   *api.TenantWorkspaceLifecycleReadback
}

func (c *stubTenantWorkspacesClient) SuspendTenantWorkspaces(_ context.Context, r *api.TenantWorkspaceLifecycleCommand, _ ...grpc.CallOption) (*api.TenantWorkspaceLifecycleReadback, error) {
	c.suspendCalls++
	c.lastSuspend = proto.Clone(r).(*api.TenantWorkspaceLifecycleCommand)
	if c.suspendErr != nil {
		return nil, c.suspendErr
	}
	return proto.Clone(c.suspendResp).(*api.TenantWorkspaceLifecycleReadback), nil
}

func (c *stubTenantWorkspacesClient) ResumeTenantWorkspaces(_ context.Context, r *api.ResumeTenantWorkspacesRequest, _ ...grpc.CallOption) (*api.TenantWorkspaceLifecycleReadback, error) {
	c.resumeCalls++
	c.lastResume = proto.Clone(r).(*api.ResumeTenantWorkspacesRequest)
	if c.resumeErr != nil {
		return nil, c.resumeErr
	}
	return proto.Clone(c.resumeResp).(*api.TenantWorkspaceLifecycleReadback), nil
}

func TestTenantLifecycleCoordinationAndProgressPostgres(t *testing.T) {
	sys := tenantSuspensionSystem(t)
	ctx := t.Context()
	if _, err := sys.db.ExecContext(ctx, `
		INSERT INTO tenant.tenants(id,name) VALUES('tenant-coord-1','Coordinated customer');
		INSERT INTO tenant.tenant_members(id,tenant_id,actor_id,role) VALUES('member-coord-1','tenant-coord-1','201','owner')`); err != nil {
		t.Fatal(err)
	}
	adminCookie, _ := memberLogin(t, sys.bffClient, "admin@example.test")
	customerCookie, _ := memberLogin(t, sys.bffClient, "customer@example.test")
	adminSession := owneridentity.SessionReference(adminCookie)
	customerSession := owneridentity.SessionReference(customerCookie)

	coord := &stubTenantWorkspacesClient{
		suspendErr: status.Error(codes.Unavailable, "workspace temporarily unreachable"),
		suspendResp: &api.TenantWorkspaceLifecycleReadback{
			TargetTenantId: "tenant-coord-1",
			Outcome:        api.Observation_OBSERVATION_CONFIRMED,
			WorkspaceActions: []*api.TenantWorkspaceAction{
				{
					WorkspaceId:    "ws-active-1",
					Action:         api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_SUSPEND,
					OperationId:    "op-ws-susp-1",
					OperationOwner: api.TenantWorkspaceActionOperationOwnerEnum_TENANT_WORKSPACE_ACTION_OPERATION_OWNER_ENUM_WORKSPACE,
					Status:         api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_SUCCEEDED,
				},
			},
			Skipped: []*api.TenantWorkspaceSkip{
				{
					WorkspaceId: "ws-deleted-1",
					Reason:      api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_ALREADY_DELETED,
				},
			},
		},
		resumeResp: &api.TenantWorkspaceLifecycleReadback{
			TargetTenantId: "tenant-coord-1",
			Outcome:        api.Observation_OBSERVATION_CONFIRMED,
			WorkspaceActions: []*api.TenantWorkspaceAction{
				{
					WorkspaceId:    "ws-active-1",
					Action:         api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_RESUME,
					OperationId:    "op-ws-res-1",
					OperationOwner: api.TenantWorkspaceActionOperationOwnerEnum_TENANT_WORKSPACE_ACTION_OPERATION_OWNER_ENUM_WORKSPACE,
					Status:         api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_SUCCEEDED,
				},
			},
			Skipped: []*api.TenantWorkspaceSkip{
				{
					WorkspaceId: "ws-expired-1",
					Reason:      api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_PAID_PERIOD_EXPIRED,
				},
			},
		},
	}
	sys.svc.TenantWorkspaces = coord

	// 1. Transient Workspace unavailability leaves Tenant access REVOKED immediately,
	// records last_suspend_operation_id, and keeps operation awaiting_confirmation.
	suspOp, err := sys.bffClient.SuspendTenant(ctx, &api.SuspendTenantRpcRequest{
		Context:  platformCall("103", adminSession, "req-coord-susp", "idem-coord-susp"),
		TenantId: "tenant-coord-1",
		Body:     &api.TenantActionRequest{Reason: "abuse"},
	})
	if err != nil {
		t.Fatalf("SuspendTenant with transient Workspace error failed: %v", err)
	}
	if suspOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION {
		t.Fatalf("expected AWAITING_CONFIRMATION on transient Workspace error, got %v", suspOp.GetStatus())
	}
	if _, err := sys.bffClient.GetSession(ctx, &api.GetSessionRpcRequest{Context: &api.CallContext{SessionId: proto.String(customerSession)}}); err == nil {
		t.Fatal("customer session remained live despite Workspace coordination delay")
	}
	var lastSuspendID string
	if err := sys.db.QueryRowContext(ctx, `SELECT last_suspend_operation_id FROM tenant.tenants WHERE id='tenant-coord-1'`).Scan(&lastSuspendID); err != nil {
		t.Fatal(err)
	}
	if lastSuspendID != suspOp.GetOperationId() {
		t.Fatalf("last_suspend_operation_id = %q, want %q", lastSuspendID, suspOp.GetOperationId())
	}

	// Non-admin cannot read GetTenantLifecycleOperation; unknown op returns NotFound.
	if _, err := sys.bffClient.GetTenantLifecycleOperation(ctx, &api.GetTenantLifecycleOperationRpcRequest{
		Context:     platformCall("202", adminSession, "req-non-admin", ""),
		TenantId:    "tenant-coord-1",
		OperationId: suspOp.GetOperationId(),
	}); err == nil {
		t.Fatal("non-admin was allowed to read lifecycle operation")
	}
	if _, err := sys.bffClient.GetTenantLifecycleOperation(ctx, &api.GetTenantLifecycleOperationRpcRequest{
		Context:     platformCall("103", adminSession, "req-missing-op", ""),
		TenantId:    "tenant-coord-1",
		OperationId: "op_missing",
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound for missing op, got %v", err)
	}

	// Progress read reflects REVOKED access while still awaiting Workspace confirmation.
	progressPending, err := sys.bffClient.GetTenantLifecycleOperation(ctx, &api.GetTenantLifecycleOperationRpcRequest{
		Context:     platformCall("103", adminSession, "req-progress-pending", ""),
		TenantId:    "tenant-coord-1",
		OperationId: suspOp.GetOperationId(),
	})
	if err != nil {
		t.Fatalf("GetTenantLifecycleOperation pending failed: %v", err)
	}
	if progressPending.GetAccessStatus() != api.TenantLifecycleProgressAccessStatusEnum_TENANT_LIFECYCLE_PROGRESS_ACCESS_STATUS_ENUM_REVOKED ||
		progressPending.GetOperation().GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION {
		t.Fatalf("unexpected pending progress: %+v", progressPending)
	}

	// 2. Idempotent replay once Workspace recovers drives coordination to SUCCEEDED.
	coord.suspendErr = nil
	suspReplay, err := sys.bffClient.SuspendTenant(ctx, &api.SuspendTenantRpcRequest{
		Context:  platformCall("103", adminSession, "req-coord-susp-retry", "idem-coord-susp"),
		TenantId: "tenant-coord-1",
		Body:     &api.TenantActionRequest{Reason: "abuse"},
	})
	if err != nil {
		t.Fatalf("SuspendTenant replay failed: %v", err)
	}
	if suspReplay.GetOperationId() != suspOp.GetOperationId() || suspReplay.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("unexpected replay suspend op: %+v", suspReplay)
	}
	if coord.lastSuspend.GetTenantOperationId() != suspOp.GetOperationId() || coord.lastSuspend.GetContext().GetAuthorizationContextId() != "" {
		t.Fatalf("unexpected SuspendTenantWorkspaces request: %+v", coord.lastSuspend)
	}

	progressSusp, err := sys.bffClient.GetTenantLifecycleOperation(ctx, &api.GetTenantLifecycleOperationRpcRequest{
		Context:     platformCall("103", adminSession, "req-progress-susp", ""),
		TenantId:    "tenant-coord-1",
		OperationId: suspOp.GetOperationId(),
	})
	if err != nil {
		t.Fatalf("GetTenantLifecycleOperation after suspend: %v", err)
	}
	if len(progressSusp.GetWorkspaceActions()) != 1 || len(progressSusp.GetSkipped()) != 1 ||
		progressSusp.GetWorkspaceActions()[0].GetWorkspaceId() != "ws-active-1" ||
		progressSusp.GetSkipped()[0].GetReason() != api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_ALREADY_DELETED {
		t.Fatalf("unexpected suspend progress: %+v", progressSusp)
	}

	// 3. ReenableTenant passes exact OriginalTenantSuspendOperationId and settles SUCCEEDED.
	reenableOp, err := sys.bffClient.ReenableTenant(ctx, &api.ReenableTenantRpcRequest{
		Context:  platformCall("103", adminSession, "req-coord-reenable", "idem-coord-reenable"),
		TenantId: "tenant-coord-1",
		Body:     &api.ReenableTenantRequest{Reason: "resolved"},
	})
	if err != nil {
		t.Fatalf("ReenableTenant failed: %v", err)
	}
	if reenableOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("expected SUCCEEDED reenable op, got %+v", reenableOp)
	}
	if coord.resumeCalls != 1 || coord.lastResume.GetOriginalTenantSuspendOperationId() != suspOp.GetOperationId() ||
		coord.lastResume.GetReenableOperationId() != reenableOp.GetOperationId() ||
		coord.lastResume.GetContext().GetAuthorizationContextId() != "" {
		t.Fatalf("unexpected ResumeTenantWorkspaces request: %+v", coord.lastResume)
	}

	progressReenable, err := sys.bffClient.GetTenantLifecycleOperation(ctx, &api.GetTenantLifecycleOperationRpcRequest{
		Context:     platformCall("103", adminSession, "req-progress-reenable", ""),
		TenantId:    "tenant-coord-1",
		OperationId: reenableOp.GetOperationId(),
	})
	if err != nil {
		t.Fatalf("GetTenantLifecycleOperation after reenable: %v", err)
	}
	if progressReenable.GetAccessStatus() != api.TenantLifecycleProgressAccessStatusEnum_TENANT_LIFECYCLE_PROGRESS_ACCESS_STATUS_ENUM_ENABLED ||
		len(progressReenable.GetWorkspaceActions()) != 1 || progressReenable.GetWorkspaceActions()[0].GetAction() != api.TenantWorkspaceActionActionEnum_TENANT_WORKSPACE_ACTION_ACTION_ENUM_RESUME ||
		len(progressReenable.GetSkipped()) != 1 || progressReenable.GetSkipped()[0].GetReason() != api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_PAID_PERIOD_EXPIRED {
		t.Fatalf("unexpected reenable progress: %+v", progressReenable)
	}
}
