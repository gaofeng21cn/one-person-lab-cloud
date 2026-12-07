package launch

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

type tenantCoordIdentity struct {
	api.CloudIdentityAuthorizationClient
	deny bool
}

func (c *tenantCoordIdentity) AuthorizeAction(_ context.Context, r *api.AuthorizationRequest, _ ...grpc.CallOption) (*api.AuthorizationDecision, error) {
	if c.deny {
		return nil, status.Error(codes.PermissionDenied, "platform admin required")
	}
	return &api.AuthorizationDecision{
		Issuer:            api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
		Result:            api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED,
		Scope:             r.GetScope(),
		ActorId:           r.GetActorId(),
		SessionId:         r.SessionId,
		AudienceOwner:     r.GetAudienceOwner(),
		Action:            r.GetAction(),
		Resource:          r.GetResource(),
		PermissionVersion: 1,
		IssuedAt:          timestamppb.New(time.Now().Add(-time.Second)),
		ExpiresAt:         timestamppb.New(time.Now().Add(time.Minute)),
	}, nil
}

func seedExtraWorkspace(t *testing.T, db *sql.DB, wid, tenantID, wsStatus, suspendReason, suspendedByTenantOp string, expired, hasDeletedOp bool) {
	t.Helper()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	start, end := now.Add(-24*time.Hour), now.Add(29*24*time.Hour)
	if expired {
		start, end = now.Add(-32*24*time.Hour), now.Add(-time.Hour)
	}
	quote := &api.Quote{
		Id: "quote-" + wid, Status: api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED, Purpose: api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY,
		CapabilityVersionId: proto.String("cap-" + wid), ComputePlanId: "compute-1", StoragePlanId: "storage-1",
		PeriodMonths: 1, TotalUsdMicros: 720000000, PeriodStart: timestamppb.New(start), PeriodEnd: timestamppb.New(end),
		PricePolicyVersionId: "workspace-price-v1", ExpiresAt: timestamppb.New(now.Add(time.Hour)),
		RefundPolicyVersionId: "workspace-refund-v1", RetentionPolicyVersionId: "workspace-retention-v1",
		RefundTerms: "refund-terms", RetentionTerms: "retention-terms",
	}
	snap, err := protojson.Marshal(&api.QuoteAcceptance{
		Quote: quote, ResourcePlan: &api.ResourcePlanSnapshot{ComputePlanId: "compute-1", StoragePlanId: "storage-1", PrepaidMonths: 1},
		WorkspaceId: wid, ObligationId: "op-" + wid, AcceptanceId: "acc-" + wid, SnapshotDigest: "sha256:snap-" + wid,
	})
	if err != nil {
		t.Fatal(err)
	}
	resJSON, _ := protojson.Marshal(&api.ResourceReadback{ResourceSetId: "rset-" + wid, WorkspaceId: wid, ResourceVersion: "1", Outcome: api.Observation_OBSERVATION_CONFIRMED})
	_ = resJSON
	deletedAt := sql.NullTime{}
	if wsStatus == "deleted" {
		deletedAt = sql.NullTime{Time: now, Valid: true}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO workspace.workspaces(id,tenant_id,name,status,suspend_reason,suspended_by_tenant_operation_id,compute_plan_id,storage_plan_id,created_by,deleted_at,version) VALUES($1,$2,$3,$4,$5,$6,'compute-1','storage-1','actor-1',$7,1)`,
		wid, tenantID, "WS "+wid, wsStatus, suspendReason, suspendedByTenantOp, deletedAt); err != nil {
		t.Fatal(err)
	}
	launchResult := `{"grantId":"grant-` + wid + `","resourceSetId":"resource-set-original"}`
	if _, err := db.ExecContext(ctx, `INSERT INTO workspace.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,request_id,accepted_input,result,observation_result,completed_at) VALUES($1,$2,'actor-1','create_workspace',$3,'succeeded','succeeded',$4,'{}'::jsonb,$5,'confirmed',now())`,
		"launch-"+wid, tenantID, wid, "req-launch-"+wid, launchResult); err != nil {
		t.Fatal(err)
	}
	subID := "sub-" + wid
	if _, err := db.ExecContext(ctx, `INSERT INTO workspace.subscriptions(id,workspace_id,accepted_quote_id,accepted_quote_snapshot,billing_subject_ref,current_period_start,current_period_end,last_charge_wallet_operation_id,period_months,provenance,renewal_mode,renewal_settings_version,version,current_price_policy_version_id,current_monthly_usd_micros,billing_anchor_day) VALUES($1,$2,$3,$4,'tenant:'||$5,$6,$7,$8,1,'quoted','manual',0,0,'workspace-price-v1',720000000,$9)`,
		subID, wid, "quote-"+wid, snap, tenantID, start, end, "wallet-charge-"+wid, start.Day()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO workspace.subscription_periods(id,subscription_id,quote_id,accepted_quote_snapshot,period_start,period_end,billing_key,charge_wallet_operation_id,charge_receipt_id,provenance) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'quoted')`,
		"period-"+wid, subID, "quote-"+wid, snap, start, end, "billing:"+wid, "wallet-charge-"+wid, "receipt-"+wid); err != nil {
		t.Fatal(err)
	}
	if hasDeletedOp {
		if _, err := db.ExecContext(ctx, `INSERT INTO workspace.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,request_id,accepted_input,result,observation_result,completed_at) VALUES($1,$2,'actor-1','delete_workspace',$3,'succeeded','absence_verification',$4,'{}'::jsonb,'{}'::jsonb,'confirmed',now())`,
			"del-"+wid, tenantID, wid, "req-del-"+wid); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTenantWorkspaceCoordinationAndFencePostgres(t *testing.T) {
	db := runtimeDatabase(t)
	ctx := t.Context()
	store, err := ownerstore.New(db, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	gateway := &lifecycleGatewayClient{state: api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE, version: 1}
	fabric := &deletionFabricClient{present: true}
	authClient := &tenantCoordIdentity{}
	service := &Service{
		Store:   store,
		Auth:    ownerservice.NewAuthorizer(owneridentity.Workspace, authClient),
		Fabric:  fabric,
		Gateway: gateway,
	}

	// Seed Tenant workspaces:
	// 1) ws-active-paid: active & paid -> suspended by tenant suspend, then resumed on matching reenable.
	// 2) ws-expired-active: active (about to be suspended by tenant), then period expires before reenable -> skipped with PAID_PERIOD_EXPIRED.
	// 3) ws-unpaid-susp: already suspended by unpaid_expiry -> untouched by tenant suspend, skipped NOT_SUSPENDED_BY_TENANT on reenable.
	// 4) ws-deleted: already deleted -> skipped ALREADY_DELETED.
	seedExtraWorkspace(t, db, "ws-active-paid", "tenant-coord", "active", "", "", false, false)
	seedExtraWorkspace(t, db, "ws-expired-active", "tenant-coord", "active", "", "", false, false)
	seedExtraWorkspace(t, db, "ws-unpaid-susp", "tenant-coord", "suspended", lifecycleReasonUnpaidExpiry, "", true, false)
	seedExtraWorkspace(t, db, "ws-deleted", "tenant-coord", "deleted", "", "", false, true)

	platformCall := &api.CallContext{
		ActorId:        "admin-1",
		SessionId:      proto.String("sess-admin"),
		RequestId:      "req-susp-1",
		IdempotencyKey: "idem-susp-1",
		Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
	}

	// Non-Tenant peer is rejected.
	if _, err := service.SuspendTenantWorkspaces(ownerservice.WithPeerOwner(ctx, owneridentity.ConsoleBFF), &api.TenantWorkspaceLifecycleCommand{
		Context: platformCall, TargetTenantId: "tenant-coord", TenantOperationId: "op_tenant_susp_1", Reason: "abuse",
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for non-Tenant peer, got %v", err)
	}

	tenantCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Tenant.Service())
	suspendResp, err := service.SuspendTenantWorkspaces(tenantCtx, &api.TenantWorkspaceLifecycleCommand{
		Context:           platformCall,
		TargetTenantId:    "tenant-coord",
		TenantOperationId: "op_tenant_susp_1",
		Reason:            "operator_suspend",
	})
	if err != nil {
		t.Fatalf("SuspendTenantWorkspaces: %v", err)
	}
	if suspendResp.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED {
		t.Fatalf("suspend outcome = %v, want CONFIRMED", suspendResp.GetOutcome())
	}
	if len(suspendResp.GetWorkspaceActions()) != 2 || len(suspendResp.GetSkipped()) != 2 {
		t.Fatalf("suspend actions=%d skipped=%d, want 2 and 2", len(suspendResp.GetWorkspaceActions()), len(suspendResp.GetSkipped()))
	}
	if fabric.suspendCalls != 2 {
		t.Fatalf("fabric suspend calls = %d, want 2", fabric.suspendCalls)
	}

	// Verify ws-active-paid carries tenant_suspended fence.
	var sr, sop string
	if err := db.QueryRowContext(ctx, `SELECT suspend_reason,suspended_by_tenant_operation_id FROM workspace.workspaces WHERE id='ws-active-paid'`).Scan(&sr, &sop); err != nil {
		t.Fatal(err)
	}
	if sr != lifecycleReasonTenantSuspended || sop != "op_tenant_susp_1" {
		t.Fatalf("fence=%q,%q", sr, sop)
	}

	// CRITICAL FENCE TEST: background paid-period recovery worker MUST NOT auto-revive ws-active-paid.
	if _, err := service.recoverRestoredWorkspaces(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("recoverRestoredWorkspaces: %v", err)
	}
	var stAfterSweep string
	if err := db.QueryRowContext(ctx, `SELECT status FROM workspace.workspaces WHERE id='ws-active-paid'`).Scan(&stAfterSweep); err != nil {
		t.Fatal(err)
	}
	if stAfterSweep != "suspended" {
		t.Fatalf("recoverRestoredWorkspaces bypassed tenant_suspended fence: status=%q", stAfterSweep)
	}

	// Idempotent replay of SuspendTenantWorkspaces does not open duplicate operations.
	replaySusp, err := service.SuspendTenantWorkspaces(tenantCtx, &api.TenantWorkspaceLifecycleCommand{
		Context:           platformCall,
		TargetTenantId:    "tenant-coord",
		TenantOperationId: "op_tenant_susp_1",
		Reason:            "operator_suspend",
	})
	if err != nil || len(replaySusp.GetWorkspaceActions()) != 2 || fabric.suspendCalls != 2 {
		t.Fatalf("replay suspend mismatch: %v actions=%d calls=%d", err, len(replaySusp.GetWorkspaceActions()), fabric.suspendCalls)
	}

	// Simulate ws-expired-active paid period expiring while tenant was suspended.
	past := time.Now().UTC().Add(-2 * time.Hour)
	if _, err := db.ExecContext(ctx, `UPDATE workspace.subscriptions SET current_period_end=$1 WHERE workspace_id='ws-expired-active'`, past); err != nil {
		t.Fatal(err)
	}

	// Wrong original_tenant_suspend_operation_id skips ws-active-paid cleanly.
	wrongResp, err := service.ResumeTenantWorkspaces(tenantCtx, &api.ResumeTenantWorkspacesRequest{
		Context:                          platformCall,
		TargetTenantId:                   "tenant-coord",
		ReenableOperationId:              "op_tenant_reenable_wrong",
		OriginalTenantSuspendOperationId: "op_other_suspend",
	})
	if err != nil || len(wrongResp.GetWorkspaceActions()) != 0 {
		t.Fatalf("wrong suspend op should not resume any workspace: err=%v actions=%v", err, wrongResp.GetWorkspaceActions())
	}

	// Matching re-enable resumes ONLY ws-active-paid and skips expired/unpaid/deleted properly.
	resumeResp, err := service.ResumeTenantWorkspaces(tenantCtx, &api.ResumeTenantWorkspacesRequest{
		Context:                          platformCall,
		TargetTenantId:                   "tenant-coord",
		ReenableOperationId:              "op_tenant_reenable_1",
		OriginalTenantSuspendOperationId: "op_tenant_susp_1",
	})
	if err != nil {
		t.Fatalf("ResumeTenantWorkspaces: %v", err)
	}
	if resumeResp.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED {
		t.Fatalf("resume outcome = %v, want CONFIRMED", resumeResp.GetOutcome())
	}
	if len(resumeResp.GetWorkspaceActions()) != 1 || resumeResp.GetWorkspaceActions()[0].GetWorkspaceId() != "ws-active-paid" ||
		resumeResp.GetWorkspaceActions()[0].GetStatus() != api.TenantWorkspaceActionStatusEnum_TENANT_WORKSPACE_ACTION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("unexpected resumed actions: %+v", resumeResp.GetWorkspaceActions())
	}
	if fabric.resumeCalls != 1 {
		t.Fatalf("fabric resume calls = %d, want 1", fabric.resumeCalls)
	}

	skipReasons := map[string]api.TenantWorkspaceSkipReasonEnum{}
	for _, s := range resumeResp.GetSkipped() {
		skipReasons[s.GetWorkspaceId()] = s.GetReason()
	}
	if skipReasons["ws-expired-active"] != api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_PAID_PERIOD_EXPIRED ||
		skipReasons["ws-unpaid-susp"] != api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_NOT_SUSPENDED_BY_TENANT ||
		skipReasons["ws-deleted"] != api.TenantWorkspaceSkipReasonEnum_TENANT_WORKSPACE_SKIP_REASON_ENUM_ALREADY_DELETED {
		t.Fatalf("unexpected skip reasons: %+v", skipReasons)
	}

	// Verify fence cleared on ws-active-paid.
	var stActive string
	if err := db.QueryRowContext(ctx, `SELECT status,suspend_reason,suspended_by_tenant_operation_id FROM workspace.workspaces WHERE id='ws-active-paid'`).Scan(&stActive, &sr, &sop); err != nil {
		t.Fatal(err)
	}
	if stActive != "active" || sr != "" || sop != "" {
		t.Fatalf("after resume ws-active-paid = (%q, %q, %q)", stActive, sr, sop)
	}

	// Idempotent replay of ResumeTenantWorkspaces returns the already-succeeded resume operation without calling Fabric again.
	replayResume, err := service.ResumeTenantWorkspaces(tenantCtx, &api.ResumeTenantWorkspacesRequest{
		Context:                          platformCall,
		TargetTenantId:                   "tenant-coord",
		ReenableOperationId:              "op_tenant_reenable_1",
		OriginalTenantSuspendOperationId: "op_tenant_susp_1",
	})
	if err != nil || len(replayResume.GetWorkspaceActions()) != 1 || fabric.resumeCalls != 1 {
		t.Fatalf("replay resume mismatch: %v actions=%d fabricCalls=%d", err, len(replayResume.GetWorkspaceActions()), fabric.resumeCalls)
	}
}
