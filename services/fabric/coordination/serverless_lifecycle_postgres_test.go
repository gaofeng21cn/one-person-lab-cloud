package coordination_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/fabric/coordination"
	"opl-cloud/services/fabric/internal/fabric"
	"opl-cloud/services/internal/ownerservice"
)

type archiveLifecycleDispatcher struct {
	coordination.ResourceDispatcher
	calls int
	fact  fabric.ArchiveFact
}

func (*archiveLifecycleDispatcher) Provider() string { return "local-docker" }
func (d *archiveLifecycleDispatcher) ArchiveResources(_ context.Context, in coordination.ArchiveResourcesIntent) (coordination.ArchiveResourcesResult, error) {
	d.calls++
	return coordination.ArchiveResourcesResult{Archive: d.fact, PodAbsent: true}, nil
}

func TestLedgerReadsConfirmedArchiveByOriginalActionWithoutExecution(t *testing.T) {
	db := database(t)
	ctx := context.Background()
	const setID, workspace, tenant = "rset_archive", "workspace_archive", "tenant_archive"
	seedOperatorReadSet(t, ctx, db, setID, workspace, tenant)
	if _, err := db.ExecContext(ctx, `UPDATE fabric.resource_sets SET observation_result='confirmed',stopped_at=now() WHERE id=$1`, setID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fabric.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,observation_result,request_id,accepted_input,result,completed_at)
		VALUES('archive_fixture',$1,'actor','resource_provision',$2,'succeeded','actual_resource_evidence','confirmed','fixture','{}',$3,now())`, tenant, setID, []byte(`{"binding":{"account_id":"account","compute_allocation_id":"compute","storage_volume_id":"storage","data_attachment_id":"attachment","data_attachment_operation_id":"attachment-op"}}`)); err != nil {
		t.Fatal(err)
	}
	var authorized []api.AuthorizationActionEnum
	service, err := coordination.New(db, func(_ context.Context, _ *api.CallContext, action api.AuthorizationActionEnum, res *api.AuthorizationResource, s ownerservice.ResourceScope) error {
		if res.GetId() != workspace || s.TenantID != tenant {
			t.Fatalf("authorization resource=%v scope=%+v", res, s)
		}
		authorized = append(authorized, action)
		return nil
	}, &operatorCatalogClient{})
	if err != nil {
		t.Fatal(err)
	}
	fact := fabric.ArchiveFact{Key: "tenants/tenant_archive/workspaces/workspace_archive/archives/archive-action-123.tar.gz",
		SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SizeBytes: 12345}
	dispatch := &archiveLifecycleDispatcher{fact: fact}
	service.Dispatcher = dispatch
	call := operatorReadCall(&api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: tenant}}})
	workspaceCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service())
	previous, err := service.ReadResources(workspaceCtx, &api.ResourceReadbackRequest{Context: call, WorkspaceId: workspace, ResourceSetId: setID})
	if err != nil {
		t.Fatal(err)
	}
	command := &api.ArchiveResourcesCommand{Context: call, WorkspaceId: workspace, ResourceSetId: setID,
		ExpectedResourceVersion: previous.GetResourceVersion(), ArchiveActionId: "archive-action-123"}
	for range 2 {
		out, err := service.ArchiveResources(workspaceCtx, command)
		if err != nil || out.GetArchiveObjectKey() != fact.Key || !out.GetPodAbsent() {
			t.Fatalf("archive response %v, %v", out, err)
		}
	}
	if dispatch.calls != 1 {
		t.Fatalf("archive dispatched %d times", dispatch.calls)
	}
	var actionID string
	if err = db.QueryRowContext(ctx, `SELECT a.id FROM fabric.resource_actions a JOIN fabric.resource_sets rs ON rs.id=a.resource_set_id
		WHERE a.command_id=$1 AND a.action='archive' AND a.observation_result='confirmed'
		AND rs.archived_at IS NOT NULL AND rs.archive_confirmed_at IS NOT NULL`, command.ArchiveActionId).Scan(&actionID); err != nil || actionID == "" || actionID == command.ArchiveActionId {
		t.Fatalf("archive action ID=%q err=%v", actionID, err)
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM fabric.operations WHERE id='archive_fixture'`); err != nil {
		t.Fatal(err)
	}
	ledgerCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Ledger.Service())
	for _, tt := range []struct{ name, set, ref string }{
		{name: "command ID", ref: command.ArchiveActionId},
		{name: "action row ID", ref: actionID, set: setID},
		{name: "resource set ID", set: setID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			read, err := service.ReadResources(ledgerCtx, &api.ResourceReadbackRequest{Context: call, WorkspaceId: workspace, ResourceSetId: tt.set, ResourceActionId: tt.ref})
			if err != nil || read.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || !read.GetPodAbsent() ||
				read.GetArchiveObjectKey() != fact.Key || read.GetArchiveSha256() != fact.SHA256 || read.GetArchiveSizeBytes() != fact.SizeBytes ||
				read.GetExecutionResources() != nil {
				t.Fatalf("Ledger read=%v err=%v", read, err)
			}
			if authorized[len(authorized)-1] != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES {
				t.Fatalf("authorization actions=%v", authorized)
			}
		})
	}
	request := &api.ResourceReadbackRequest{Context: call, WorkspaceId: workspace, ResourceActionId: command.ArchiveActionId}
	request.ResourceSetId = "foreign-set"
	if _, err = service.ReadResources(ledgerCtx, request); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("mismatched set err=%v", err)
	}
	request.ResourceSetId = ""
	request.WorkspaceId = ""
	if _, err = service.ReadResources(ledgerCtx, request); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty workspace err=%v", err)
	}
	request.WorkspaceId = "other"
	if _, err = service.ReadResources(ledgerCtx, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("foreign workspace err=%v", err)
	}
	request.WorkspaceId = workspace
	if _, err = db.ExecContext(ctx, `UPDATE fabric.resource_sets SET archive_object_key = archive_object_key || '.new' WHERE id=$1`, setID); err != nil {
		t.Fatal(err)
	}
	if _, err = service.ReadResources(ledgerCtx, request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale archive action err=%v", err)
	}
}

type serverlessArchiveReplay struct {
	coordination.ResourceDispatcher
	t     *testing.T
	fact  fabric.ArchiveFact
	calls int
}

func (*serverlessArchiveReplay) Provider() string { return "tencent-tke-serverless" }
func (d *serverlessArchiveReplay) ArchiveResources(ctx context.Context, in coordination.ArchiveResourcesIntent) (coordination.ArchiveResourcesResult, error) {
	d.calls++
	obs := &in.ArchiveAttempt.Observations
	switch d.calls {
	case 1:
		if *obs != (fabric.ArchiveObservations{}) {
			d.t.Fatalf("unexpected initial evidence: %+v", obs)
		}
		*obs = fabric.ArchiveObservations{ObjectKey: d.fact.Key, ContentSHA256: d.fact.SHA256, SizeBytes: d.fact.SizeBytes, DiskID: "disk-original", PVCUID: "claim-uid", PVName: "pv-original", HeadStatus: 200, HeadAtMs: 100, VerifiedAtMs: 110}
		return coordination.ArchiveResourcesResult{}, fabric.ErrArchiveCheckpoint
	case 2:
		if obs.DiskID != "disk-original" || obs.VerifiedAtMs != 110 {
			d.t.Fatalf("missing verified checkpoint: %+v", obs)
		}
		obs.ReleaseRequestedAtMs = 150
		return coordination.ArchiveResourcesResult{}, fabric.ErrServerlessUnavailable
	case 3:
		if obs.ReleaseRequestedAtMs != 150 || obs.ReleaseAcknowledgedAtMs != 0 {
			d.t.Fatalf("lost or invented DELETE response: %+v", obs)
		}
		obs.DiskAbsentAtMs = 200
		return coordination.ArchiveResourcesResult{Archive: d.fact, PodAbsent: true}, nil
	default:
		d.t.Fatalf("confirmed action called provider again")
		return coordination.ArchiveResourcesResult{}, nil
	}
}

func TestServerlessArchivePersistsObservationsAcrossRequests(t *testing.T) {
	ctx := t.Context()
	db := database(t)
	db.SetMaxOpenConns(1)
	const setID, workspace, tenant = "set_archive_serverless", "ws_archive_serverless", "tenant"
	seedOperatorReadSet(t, ctx, db, setID, workspace, tenant)
	if _, err := db.ExecContext(ctx, `UPDATE fabric.resource_sets SET provider='tencent-tke-serverless', observation_result='confirmed',stopped_at=now() WHERE id=$1`, setID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fabric.operations(id,tenant_id,actor_id,kind,resource_id,status,stage,observation_result,request_id,accepted_input,result,completed_at)
		VALUES('prov_archive',$1,'actor','resource_provision',$2,'succeeded','actual_resource_evidence','confirmed','fixture','{}',$3,now())`, tenant, setID, []byte(`{"binding":{"account_id":"account","compute_allocation_id":"compute","storage_volume_id":"storage","data_attachment_id":"attachment","data_attachment_operation_id":"op"}}`)); err != nil {
		t.Fatal(err)
	}
	svc, err := coordination.New(db, func(context.Context, *api.CallContext, api.AuthorizationActionEnum, *api.AuthorizationResource, ownerservice.ResourceScope) error {
		return nil
	}, &operatorCatalogClient{})
	if err != nil {
		t.Fatal(err)
	}
	fact := fabric.ArchiveFact{Key: "archive.tar.zst", SHA256: strings.Repeat("a", 64), SizeBytes: 16}
	dispatch := &serverlessArchiveReplay{t: t, fact: fact}
	svc.Dispatcher = dispatch
	scope := &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: tenant}}}
	call := operatorReadCall(scope)
	wsCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service())
	prev, err := svc.ReadResources(wsCtx, &api.ResourceReadbackRequest{Context: call, WorkspaceId: workspace, ResourceSetId: setID})
	if err != nil {
		t.Fatal(err)
	}
	cmd := &api.ArchiveResourcesCommand{Context: call, WorkspaceId: workspace, ResourceSetId: setID, ExpectedResourceVersion: prev.GetResourceVersion(), ArchiveActionId: "archive-retry", InstanceAuthorizationReference: "qualification"}
	if _, err = svc.ArchiveResources(wsCtx, cmd); status.Code(err) != codes.Unavailable {
		t.Fatalf("first response=%v", err)
	}
	var state string
	var raw []byte
	read := func() fabric.ArchiveObservations {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT observation_result,approved_input->'archiveObservations' FROM fabric.resource_actions WHERE command_id=$1`, cmd.ArchiveActionId).Scan(&state, &raw); err != nil {
			t.Fatal(err)
		}
		var obs fabric.ArchiveObservations
		if err := json.Unmarshal(raw, &obs); err != nil {
			t.Fatal(err)
		}
		return obs
	}
	partial := read()
	if state != "unknown" || partial.ReleaseRequestedAtMs != 150 || partial.DiskAbsentAtMs != 0 || strings.Contains(string(raw), "releaseAcknowledgedAtMs") {
		t.Fatalf("partial=%s %s", state, raw)
	}
	for range 2 {
		rb, err := svc.ArchiveResources(wsCtx, cmd)
		if err != nil || rb.GetArchiveObjectKey() != fact.Key || !rb.GetPodAbsent() {
			t.Fatalf("replay=%v, err=%v", rb, err)
		}
	}
	final := read()
	partial.DiskAbsentAtMs = 200
	if state != "confirmed" || final != partial || dispatch.calls != 3 {
		t.Fatalf("final=%s %s, calls=%d", state, raw, dispatch.calls)
	}
	// A confirmed action from a previous release can still replay with no stage observations.
	if _, err = db.ExecContext(ctx, `UPDATE fabric.resource_actions SET approved_input=approved_input-'archiveObservations' WHERE command_id=$1`, cmd.ArchiveActionId); err != nil {
		t.Fatal(err)
	}
	if rb, err := svc.ArchiveResources(wsCtx, cmd); err != nil || rb.GetArchiveObjectKey() != fact.Key || dispatch.calls != 3 {
		t.Fatalf("legacy replay=%v, err=%v", rb, err)
	}
}

type startRejectDispatcher struct {
	coordination.ResourceDispatcher
	calls    int
	startErr error
}

func (*startRejectDispatcher) Provider() string       { return "tencent-tke-serverless" }
func (*startRejectDispatcher) TenantActiveLimit() int { return 0 }
func (d *startRejectDispatcher) StartResources(_ context.Context, _ coordination.StartResourcesIntent) (coordination.StartResourcesResult, error) {
	d.calls++
	return coordination.StartResourcesResult{}, d.startErr
}
func (d *startRejectDispatcher) RestoreResources(_ context.Context, _ coordination.RestoreResourcesIntent) (coordination.RestoreResourcesResult, error) {
	d.calls++
	return coordination.RestoreResourcesResult{}, d.startErr
}

type serverlessLedgerStub struct {
	api.LedgerCoordinationClient
	evidence *api.WalletActionReceiptEvidence
}

func (l *serverlessLedgerStub) ReadWalletActionReceipt(_ context.Context, _ *api.GetReceiptByReferenceRequest, _ ...grpc.CallOption) (*api.WalletActionReceiptEvidence, error) {
	return proto.Clone(l.evidence).(*api.WalletActionReceiptEvidence), nil
}

func TestStartAndRestoreTerminalRejectionAndPendingSemanticsPostgres(t *testing.T) {
	db := database(t)
	ctx := context.Background()
	const setID, workspace, tenant = "rset_start_rej", "workspace_start_rej", "tenant_start_rej"
	spec, _ := json.Marshal(map[string]any{
		"provider": "tencent-tke-serverless", "billingMode": "SERVERLESS_CEILING",
		"region": "na-siliconvalley", "periodDays": 7, "dailyUsdMicros": 2000000,
	})
	if _, err := db.ExecContext(ctx, `INSERT INTO fabric.resource_sets
		(id,tenant_id,workspace_id,provider,provider_profile_ref,region,compute_plan_id,storage_plan_id,accepted_quote_id,approved_specification,observation_result,observed_at,stopped_at)
		VALUES($1,$2,$3,'tencent-tke-serverless','profile','na-siliconvalley','cp','sp','quote',$4::jsonb,'confirmed',now(),now())`,
		setID, tenant, workspace, string(spec)); err != nil {
		t.Fatal(err)
	}
	resJSON, _ := json.Marshal(coordination.ResourceResult{
		Binding: &api.ResourceExecutionBinding{
			AccountId: "account", ComputeAllocationId: "compute", StorageVolumeId: "storage",
			DataAttachmentId: "attachment", DataAttachmentOperationId: "attachment-op",
		},
		Storage:    fabric.StorageVolume{ID: "storage", WorkspaceID: workspace, ProviderResourceID: "cbs-1"},
		ObservedAt: time.Now().UTC(),
	})
	if _, err := db.ExecContext(ctx, `INSERT INTO fabric.operations
		(id,tenant_id,actor_id,kind,resource_id,status,stage,observation_result,request_id,accepted_input,result,completed_at)
		VALUES('prov_start_rej',$1,'actor','resource_provision',$2,'succeeded','actual_resource_evidence','confirmed','fixture','{}',$3,now())`,
		tenant, setID, resJSON); err != nil {
		t.Fatal(err)
	}
	service, err := coordination.New(db, func(context.Context, *api.CallContext, api.AuthorizationActionEnum, *api.AuthorizationResource, ownerservice.ResourceScope) error {
		return nil
	}, &operatorCatalogClient{})
	if err != nil {
		t.Fatal(err)
	}
	scope := &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: tenant}}}
	ledger := &serverlessLedgerStub{evidence: &api.WalletActionReceiptEvidence{}}
	mkEvidence := func(obID, receiptID string) *api.WalletActionReceiptEvidence {
		plan := &api.ResourcePlanSnapshot{Provider: "tencent-tke-serverless", BillingMode: "SERVERLESS_CEILING", Region: "na-siliconvalley", PeriodDays: proto.Int32(7), DailyUsdMicros: proto.Int64(2000000)}
		qa := &api.QuoteAcceptance{
			WorkspaceId: workspace, ObligationId: obID, ResourcePlan: plan,
			Quote: &api.Quote{PeriodDays: proto.Int32(7), DailyUsdMicros: proto.Int64(2000000), TotalUsdMicros: 14000000},
		}
		return &api.WalletActionReceiptEvidence{
			Receipt:             &api.Receipt{Id: receiptID, Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION, Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String(obID), Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED},
			WalletOperation:     &api.WalletOperation{Id: "wop-" + obID, Kind: api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE, Status: api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED, Purpose: api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_CEILING.Enum(), WorkspaceId: proto.String(workspace), AmountUsdMicros: 14000000},
			QuoteAcceptance:     qa,
			OwnerCommitEvidence: &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: obID, ResourceId: workspace, Scope: scope, CommittedVersion: 1},
		}
	}
	service.Ledger = ledger
	dispatcher := &startRejectDispatcher{startErr: fabric.ErrServerlessCapacityRejected}
	service.Dispatcher = dispatcher
	wsCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service())

	prev, err := service.ReadResources(wsCtx, &api.ResourceReadbackRequest{Context: operatorReadCall(scope), WorkspaceId: workspace, ResourceSetId: setID})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Deterministic capacity rejection on StartResources returns OBSERVATION_REJECTED, keeps stopped_at, and replays cleanly.
	startCall := operatorReadCall(scope)
	startCall.IdempotencyKey = "idem-start-rej"
	ledger.evidence = mkEvidence("ob-start-rej", "rcpt-start-rej")
	cmd := &api.StartResourcesCommand{
		Context: startCall, WorkspaceId: workspace, ResourceSetId: setID, ExpectedResourceVersion: prev.GetResourceVersion(),
		ConfirmedChargeReceiptId: "rcpt-start-rej", InstanceAuthorizationReference: "inst-ref", ObligationId: "ob-start-rej", PeriodDays: 7,
	}
	rb, err := service.StartResources(wsCtx, cmd)
	if err != nil || rb.GetOutcome() != api.Observation_OBSERVATION_REJECTED || rb.GetWorkspaceId() != workspace || rb.GetResourceSetId() != setID {
		t.Fatalf("expected OBSERVATION_REJECTED, got rb=%v err=%v", rb, err)
	}
	replay, err := service.StartResources(wsCtx, cmd)
	if err != nil || !proto.Equal(replay, rb) || dispatcher.calls != 1 {
		t.Fatalf("expected cached rejection replay (calls=%d), got replay=%v err=%v", dispatcher.calls, replay, err)
	}
	var obsState string
	var stoppedAtPresent bool
	if err := db.QueryRowContext(ctx, `SELECT a.observation_result,(rs.stopped_at IS NOT NULL) FROM fabric.resource_actions a JOIN fabric.resource_sets rs ON rs.id=a.resource_set_id WHERE a.authorization_receipt_ref='rcpt-start-rej'`).Scan(&obsState, &stoppedAtPresent); err != nil || obsState != "rejected" || !stoppedAtPresent {
		t.Fatalf("obsState=%q stopped=%v err=%v", obsState, stoppedAtPresent, err)
	}

	// 2. Transient provider error returns codes.Unavailable and keeps action unknown (never rejected).
	dispatcher.startErr = fabric.ErrServerlessUnavailable
	pendCall := operatorReadCall(scope)
	pendCall.IdempotencyKey = "idem-start-pend"
	ledger.evidence = mkEvidence("ob-start-pend", "rcpt-start-pend")
	_, err = service.StartResources(wsCtx, &api.StartResourcesCommand{
		Context: pendCall, WorkspaceId: workspace, ResourceSetId: setID, ExpectedResourceVersion: prev.GetResourceVersion(),
		ConfirmedChargeReceiptId: "rcpt-start-pend", InstanceAuthorizationReference: "inst-ref", ObligationId: "ob-start-pend", PeriodDays: 7,
	})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable on transient error, got %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT observation_result FROM fabric.resource_actions WHERE authorization_receipt_ref='rcpt-start-pend'`).Scan(&obsState); err != nil || obsState != "unknown" {
		t.Fatalf("transient error must stay unknown, got %q err=%v", obsState, err)
	}

	// 3. Deterministic archive integrity failure on RestoreResources returns OBSERVATION_REJECTED and preserves archived_at.
	if _, err := db.ExecContext(ctx, `UPDATE fabric.resource_actions SET observation_result='rejected' WHERE authorization_receipt_ref='rcpt-start-pend'`); err != nil {
		t.Fatal(err)
	}
	const key = "tenants/t/workspaces/w/archives/a.tar.zst"
	sha := strings.Repeat("b", 64)
	if _, err := db.ExecContext(ctx, `UPDATE fabric.resource_sets SET archived_at=now(),archive_confirmed_at=now(),archive_object_key=$2,archive_sha256=$3,archive_size_bytes=123 WHERE id=$1`, setID, key, sha); err != nil {
		t.Fatal(err)
	}
	prevArch, err := service.ReadResources(wsCtx, &api.ResourceReadbackRequest{Context: operatorReadCall(scope), WorkspaceId: workspace, ResourceSetId: setID})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher.calls = 0
	dispatcher.startErr = fabric.ErrArchiveIntegrity
	restCall := operatorReadCall(scope)
	restCall.IdempotencyKey = "idem-restore-rej"
	ledger.evidence = mkEvidence("ob-restore-rej", "rcpt-restore-rej")
	restCmd := &api.RestoreResourcesCommand{
		Context: restCall, WorkspaceId: workspace, ResourceSetId: setID, ExpectedResourceVersion: prevArch.GetResourceVersion(),
		ConfirmedChargeReceiptId: "rcpt-restore-rej", InstanceAuthorizationReference: "inst-ref", ObligationId: "ob-restore-rej", PeriodDays: 7,
		ExpectedArchiveObjectKey: key, ExpectedArchiveSha256: sha,
	}
	rbRest, err := service.RestoreResources(wsCtx, restCmd)
	if err != nil || rbRest.GetOutcome() != api.Observation_OBSERVATION_REJECTED {
		t.Fatalf("expected RestoreResources OBSERVATION_REJECTED, got %v err=%v", rbRest, err)
	}
	replayRest, err := service.RestoreResources(wsCtx, restCmd)
	if err != nil || !proto.Equal(replayRest, rbRest) || dispatcher.calls != 1 {
		t.Fatalf("expected RestoreResources cached rejection (calls=%d), got %v err=%v", dispatcher.calls, replayRest, err)
	}
}
