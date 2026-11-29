package coordination_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/fabric/coordination"
	"opl-cloud/services/fabric/internal/fabric"
	"opl-cloud/services/internal/ownerservice"
)

type catalogPlansFixture struct {
	api.UnimplementedResourceCatalogProductServiceServer
	computes []*api.ComputePlan
	storages []*api.StoragePlan
}

func (c *catalogPlansFixture) ListComputePlans(_ context.Context, _ *api.ListComputePlansRpcRequest) (*api.ComputePlanPage, error) {
	return &api.ComputePlanPage{Items: c.computes}, nil
}

func (c *catalogPlansFixture) ListStoragePlans(_ context.Context, _ *api.ListStoragePlansRpcRequest) (*api.StoragePlanPage, error) {
	return &api.StoragePlanPage{Items: c.storages}, nil
}

type resizeDispatcherFixture struct {
	mu       sync.Mutex
	provider string
	calls    int
	lastIn   coordination.ResourceResizeIntent
	err      error
}

func (d *resizeDispatcherFixture) Provider() string {
	if d.provider != "" {
		return d.provider
	}
	return "local-docker"
}

func (d *resizeDispatcherFixture) EnsureResources(_ context.Context, in coordination.ResourceIntent) (*coordination.ResourceResult, error) {
	prov := d.Provider()
	netRef := "network/rz-init"
	if prov == "tencent-tke" {
		netRef = "tke-node-pool/np-rz-init"
	}
	return &coordination.ResourceResult{
		Binding: &api.ResourceExecutionBinding{
			ComputeAllocationId:       in.ComputeID,
			StorageVolumeId:           in.StorageID,
			DataAttachmentId:          "att-rz-init",
			DataAttachmentOperationId: in.OperationID + ":attachment",
			AccountId:                 "acct-rz-init",
		},
		Compute: fabric.ComputeAllocation{
			ID:                 in.ComputeID,
			AccountID:          "acct-rz-init",
			WorkspaceID:        in.WorkspaceID,
			PackageID:          in.Plan.GetComputePlanId(),
			Status:             "running",
			Provider:           prov,
			ProviderResourceID: "compute/" + in.ComputeID,
			ProviderRequestID:  "req-init-c",
		},
		Storage: fabric.StorageVolume{
			ID:                 in.StorageID,
			AccountID:          "acct-rz-init",
			WorkspaceID:        in.WorkspaceID,
			SizeGB:             int(in.Plan.GetCapacityGib()),
			Status:             "ready",
			Provider:           prov,
			ProviderResourceID: "storage/" + in.StorageID,
			ProviderRequestID:  "req-init-s",
		},
		Attachment: fabric.StorageAttachment{
			ID:                   "att-rz-init",
			OperationID:          in.OperationID + ":attachment",
			WorkspaceID:          in.WorkspaceID,
			ComputeID:            in.ComputeID,
			VolumeID:             in.StorageID,
			Status:               "attached",
			Provider:             prov,
			ProviderAttachmentID: "pv/init",
		},
		Network:    &coordination.NetworkFact{ProviderReference: netRef},
		ObservedAt: time.Now().UTC(),
	}, nil
}

func (d *resizeDispatcherFixture) BindSecret(context.Context, coordination.SecretBindIntent) (coordination.SecretBindResult, error) {
	return coordination.SecretBindResult{}, fmt.Errorf("bind not used in resize fixture")
}

func (d *resizeDispatcherFixture) PutManagedSecret(context.Context, coordination.PutManagedSecretIntent) (coordination.ManagedSecretResult, error) {
	return coordination.ManagedSecretResult{}, fmt.Errorf("put secret not used in resize fixture")
}

func (d *resizeDispatcherFixture) DeleteResource(context.Context, coordination.ResourceDeletionIntent, string) (coordination.ResourceDeletionFact, error) {
	return coordination.ResourceDeletionFact{}, fmt.Errorf("delete not used in resize fixture")
}

func (d *resizeDispatcherFixture) RenewResource(context.Context, coordination.ResourceRenewalIntent) (coordination.ResourceRenewalResult, error) {
	return coordination.ResourceRenewalResult{}, fmt.Errorf("renew not used in resize fixture")
}

func (d *resizeDispatcherFixture) ResizeResources(_ context.Context, in coordination.ResourceResizeIntent) (coordination.ResourceResizeResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	d.lastIn = in
	if d.err != nil {
		return coordination.ResourceResizeResult{}, d.err
	}
	res := *in.Current
	binding := proto.Clone(in.Current.Binding).(*api.ResourceExecutionBinding)
	res.Storage.SizeGB = int(in.Target.GetCapacityGib())
	res.Storage.ProviderRequestID = "req-resize-storage-" + in.PlanChangeID
	res.Compute.PackageID = in.Target.GetComputePlanId()
	res.Compute.InstanceType = fmt.Sprintf("local-%dc%dg", in.Target.GetVcpus(), in.Target.GetMemoryMib()/1024)
	res.Compute.ProviderRequestID = "req-resize-compute-" + in.PlanChangeID
	if in.ExecutionPlan.GetReference().GetStrategy() == api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_CLAIM_TARGET_POOL_AND_REBIND_EXISTING_STORAGE {
		newComputeID := "cmp_rz_" + in.PlanChangeID
		res.Compute.ID = newComputeID
		res.Compute.NodeName = "node-target-" + in.Target.GetComputePlanId()
		res.Compute.MachineName = "machine-" + newComputeID
		res.Attachment.ID = "att_rz_" + in.PlanChangeID
		res.Attachment.OperationID = in.OperationID + ":attachment_resize"
		res.Attachment.ComputeID = newComputeID
		binding.ComputeAllocationId = newComputeID
		binding.DataAttachmentId = res.Attachment.ID
		binding.DataAttachmentOperationId = res.Attachment.OperationID
	}
	res.Binding = binding
	res.ObservedAt = time.Now().UTC()
	return coordination.ResourceResizeResult{
		Result:          &res,
		StorageExpanded: in.ExecutionPlan.GetStorageAction() == api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND,
	}, nil
}

type resizeHarness struct {
	db       *sql.DB
	svc      *coordination.Service
	ledger   *renewalLedger
	dispatch *resizeDispatcherFixture
	setID    string
	version  string
}

func setupResizeHarness(t *testing.T, providerName, billingMode string) *resizeHarness {
	t.Helper()
	db := database(t)
	ctx := context.Background()

	catalogOwner := &catalog{acceptances: map[string]*api.QuoteAcceptance{}}
	catalogPlans := &catalogPlansFixture{
		computes: []*api.ComputePlan{
			{Id: "cp-small", Name: "Small", Vcpus: 2, MemoryMiB: 4096, Availability: api.ComputePlanAvailabilityEnum_COMPUTE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_PREPAID_MONTHLY, ProviderCapabilityVersion: "v1"},
			{Id: "cp-medium", Name: "Medium", Vcpus: 4, MemoryMiB: 8192, Availability: api.ComputePlanAvailabilityEnum_COMPUTE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_PREPAID_MONTHLY, ProviderCapabilityVersion: "v1"},
			{Id: "cp-large", Name: "Large", Vcpus: 8, MemoryMiB: 16384, Availability: api.ComputePlanAvailabilityEnum_COMPUTE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_PREPAID_MONTHLY, ProviderCapabilityVersion: "v1"},
			{Id: "cp-local-s", Name: "LocalS", Vcpus: 2, MemoryMiB: 4096, Availability: api.ComputePlanAvailabilityEnum_COMPUTE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_LOCAL_NO_CHARGE, ProviderCapabilityVersion: "v1"},
			{Id: "cp-local-m", Name: "LocalM", Vcpus: 4, MemoryMiB: 8192, Availability: api.ComputePlanAvailabilityEnum_COMPUTE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_LOCAL_NO_CHARGE, ProviderCapabilityVersion: "v1"},
		},
		storages: []*api.StoragePlan{
			{Id: "sp-20", Name: "20G", CapacityGiB: 20, Availability: api.StoragePlanAvailabilityEnum_STORAGE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_PREPAID_MONTHLY, ShrinkSupported: false},
			{Id: "sp-50", Name: "50G", CapacityGiB: 50, Availability: api.StoragePlanAvailabilityEnum_STORAGE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_PREPAID_MONTHLY, ShrinkSupported: false},
			{Id: "sp-local-20", Name: "Local20G", CapacityGiB: 20, Availability: api.StoragePlanAvailabilityEnum_STORAGE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_LOCAL_NO_CHARGE, ShrinkSupported: false},
			{Id: "sp-local-50", Name: "Local50G", CapacityGiB: 50, Availability: api.StoragePlanAvailabilityEnum_STORAGE_PLAN_AVAILABILITY_ENUM_AVAILABLE, BillingMode: api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_LOCAL_NO_CHARGE, ShrinkSupported: false},
		},
	}

	srv := grpc.NewServer()
	api.RegisterCatalogCoordinationServer(srv, catalogOwner)
	api.RegisterResourceCatalogProductServiceServer(srv, catalogPlans)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	auth := &identity{}
	svc, err := coordination.New(db, func(ctx context.Context, c *api.CallContext, a api.AuthorizationActionEnum, r *api.AuthorizationResource, _ ownerservice.ResourceScope) error {
		_, err := auth.AuthorizeAction(ctx, &api.AuthorizationRequest{Scope: c.Scope, ActorId: c.ActorId, SessionId: c.SessionId, AcceptedOperationGrantId: c.AcceptedOperationGrantId, AudienceOwner: api.OwnerEnum_OWNER_ENUM_FABRIC, Action: a, Resource: r, RequestId: c.RequestId})
		return err
	}, api.NewCatalogCoordinationClient(conn))
	if err != nil {
		t.Fatal(err)
	}
	svc.CatalogPlans = api.NewResourceCatalogProductServiceClient(conn)

	srcCompute, srcStorage := "cp-small", "sp-20"
	if billingMode == "LOCAL_NO_CHARGE" {
		srcCompute, srcStorage = "cp-local-s", "sp-local-20"
	}
	cmd := command("rz")
	cmd.Plan.ComputePlanId = srcCompute
	cmd.Plan.StoragePlanId = srcStorage
	cmd.Plan.Vcpus = 2
	cmd.Plan.MemoryMib = 4096
	cmd.Plan.CapacityGib = 20
	cmd.Plan.Provider = providerName
	cmd.Plan.ProviderProfileId = providerName
	cmd.Plan.BillingMode = billingMode
	cmd.QuoteAcceptance.Quote.ComputePlanId = srcCompute
	cmd.QuoteAcceptance.Quote.StoragePlanId = srcStorage
	cmd.QuoteAcceptance.ResourcePlan = proto.Clone(cmd.Plan).(*api.ResourcePlanSnapshot)
	catalogOwner.acceptances[cmd.QuoteAcceptance.Quote.Id] = proto.Clone(cmd.QuoteAcceptance).(*api.QuoteAcceptance)

	svc.Dispatcher = &localFixture{}
	lgr := &renewalLedger{receipts: map[string]*api.Receipt{}}
	svc.Ledger = lgr
	// Seed confirmed initial resource set directly using localFixture + synthetic confirmed charge/evidence.
	baseOp := "op-init-rz"
	_ = baseOp
	cmd.Context.IdempotencyKey = "init-key-rz"
	svc.Dispatcher = &resizeDispatcherFixture{provider: providerName}
	// Seed via EnsureResources with a local ledger answering local no-charge/wallet charge.
	lgr.receipts[cmd.ObligationId] = &api.Receipt{
		Id: "rcpt-init", Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String(cmd.ObligationId),
		Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION, Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
	}
	cmd.ConfirmedChargeReceiptId = "rcpt-init"
	// Use a temporary local-compatible ledger wrapper for initial EnsureResources.
	svc.Ledger = &seedResizeLedger{renewalLedger: lgr, acc: cmd.QuoteAcceptance, cmd: cmd}
	op, err := svc.EnsureResources(ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service()), cmd)
	if err != nil {
		t.Fatalf("seed EnsureResources: %v", err)
	}
	if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("expected seeded EnsureResources succeeded, got %v (%v)", op.GetStatus(), op.GetErrorCode())
	}
	dispatch := &resizeDispatcherFixture{provider: providerName}
	svc.Dispatcher = dispatch
	svc.Ledger = lgr

	rb, err := svc.ReadResources(ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service()), &api.ResourceReadbackRequest{
		Context: cmd.Context, WorkspaceId: cmd.WorkspaceId, ResourceSetId: op.GetResourceId(),
	})
	if err != nil {
		t.Fatalf("ReadResources seed: %v", err)
	}
	return &resizeHarness{db: db, svc: svc, ledger: lgr, dispatch: dispatch, setID: op.GetResourceId(), version: rb.GetResourceVersion()}
}

type seedResizeLedger struct {
	*renewalLedger
	acc *api.QuoteAcceptance
	cmd *api.EnsureResourcesCommand
}

func (l *seedResizeLedger) ReadLocalNoChargeReceipt(_ context.Context, r *api.GetReceiptByReferenceRequest, _ ...grpc.CallOption) (*api.LocalNoChargeReceiptEvidence, error) {
	return &api.LocalNoChargeReceiptEvidence{
		Receipt: &api.Receipt{Id: "rcpt-init", Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String(r.GetOwnerEvidenceReference()), Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_LOCAL_NO_CHARGE, Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED},
		OwnerCommitEvidence: &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: r.GetOwnerEvidenceReference(), ResourceId: l.cmd.WorkspaceId, ActorId: l.cmd.Context.ActorId, Scope: l.cmd.Context.Scope, CommittedVersion: 1},
		QuoteAcceptance:     l.acc,
		EvidenceDigest:      l.acc.SnapshotDigest,
	}, nil
}

func TestFabricPlanTransitionClassificationAndExecutionPlanDigestPostgres(t *testing.T) {
	ctx := context.Background()
	h := setupResizeHarness(t, "tencent-tke", "PREPAID_MONTHLY")
	catCtx := ownerservice.WithPeerOwner(ctx, owneridentity.ResourceCatalog.Service())
	wsCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service())
	call := command("rz").Context

	// 1. No-op rejected
	_, noOpErr := h.svc.ReadApprovedPlanTransition(catCtx, &api.PlanTransitionRequest{
		Context: call, WorkspaceId: "workspace-rz",
		SourceComputePlanId: "cp-small", SourceStoragePlanId: "sp-20",
		TargetComputePlanId: "cp-small", TargetStoragePlanId: "sp-20",
	})
	if code, ok := owneridentity.ErrorCode(noOpErr); !ok || code != api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_NO_OP {
		t.Fatalf("expected PLAN_CHANGE_NO_OP, got %v", noOpErr)
	}

	// 2. Stale resource version rejected with VERSION_CONFLICT
	_, err := h.svc.ReadApprovedPlanTransition(catCtx, &api.PlanTransitionRequest{
		Context: call, WorkspaceId: "workspace-rz", ResourceSetId: h.setID, ExpectedResourceVersion: "stale-ver",
		SourceComputePlanId: "cp-small", SourceStoragePlanId: "sp-20",
		TargetComputePlanId: "cp-medium", TargetStoragePlanId: "sp-50",
	})
	if code, ok := owneridentity.ErrorCode(err); !ok || code != api.ErrorCodeEnum_ERROR_CODE_ENUM_VERSION_CONFLICT {
		t.Fatalf("expected VERSION_CONFLICT, got %v", err)
	}

	// 3. Approved UPGRADE_IMMEDIATE freezes prepare_resize + ClaimTargetPool strategy + ReadExecutionPlan verification
	tr, err := h.svc.ReadApprovedPlanTransition(catCtx, &api.PlanTransitionRequest{
		Context: call, WorkspaceId: "workspace-rz", ResourceSetId: h.setID, ExpectedResourceVersion: h.version,
		SourceComputePlanId: "cp-small", SourceStoragePlanId: "sp-20",
		TargetComputePlanId: "cp-medium", TargetStoragePlanId: "sp-50",
	})
	if err != nil {
		t.Fatalf("ReadApprovedPlanTransition(upgrade): %v", err)
	}
	if tr.GetKind() != api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UPGRADE_IMMEDIATE ||
		tr.GetReversibility() != api.TransitionReversibility_TRANSITION_REVERSIBILITY_IRREVERSIBLE_STORAGE_GROWTH ||
		tr.GetStorageShrinkSupported() ||
		tr.GetExecutionPlan().GetStrategy() != api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_CLAIM_TARGET_POOL_AND_REBIND_EXISTING_STORAGE {
		t.Fatalf("unexpected upgrade transition: %#v", tr)
	}

	plan, err := h.svc.ReadExecutionPlan(wsCtx, &api.ReadProviderExecutionPlanRequest{
		Context: call, WorkspaceId: "workspace-rz", Reference: tr.GetExecutionPlan(),
	})
	if err != nil {
		t.Fatalf("ReadExecutionPlan: %v", err)
	}
	if plan.GetStorageAction() != api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND || !plan.GetDrainRequired() || !plan.GetPreserveStorageIdentity() {
		t.Fatalf("unexpected frozen execution plan: %#v", plan)
	}

	// 4. Tampered digest rejected by ReadExecutionPlan
	badRef := proto.Clone(tr.GetExecutionPlan()).(*api.ProviderPlanChangeExecutionPlanReference)
	badRef.Digest = "sha256:" + "0000000000000000000000000000000000000000000000000000000000000000"
	if _, err := h.svc.ReadExecutionPlan(wsCtx, &api.ReadProviderExecutionPlanRequest{
		Context: call, WorkspaceId: "workspace-rz", Reference: badRef,
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition on tampered digest, got %v", err)
	}
}

func TestFabricResizeResourcesLifecycleAndBoundariesPostgres(t *testing.T) {
	ctx := context.Background()
	h := setupResizeHarness(t, "local-docker", "LOCAL_NO_CHARGE")
	wsCtx := ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service())
	catCtx := ownerservice.WithPeerOwner(ctx, owneridentity.ResourceCatalog.Service())
	call := command("rz").Context

	tr, err := h.svc.ReadApprovedPlanTransition(catCtx, &api.PlanTransitionRequest{
		Context: call, WorkspaceId: "workspace-rz", ResourceSetId: h.setID, ExpectedResourceVersion: h.version,
		SourceComputePlanId: "cp-local-s", SourceStoragePlanId: "sp-local-20",
		TargetComputePlanId: "cp-local-m", TargetStoragePlanId: "sp-local-50",
	})
	if err != nil {
		t.Fatalf("ReadApprovedPlanTransition: %v", err)
	}

	cmdCall := proto.Clone(call).(*api.CallContext)
	cmdCall.IdempotencyKey = "idem-rz-1"
	resizeCmd := &api.ResizeResourcesCommand{
		Context:                 cmdCall,
		WorkspaceId:             "workspace-rz",
		ResourceSetId:           h.setID,
		ExpectedResourceVersion: h.version,
		Target:                  tr.GetTarget(),
		QuoteAcceptanceId:       "accept-rz-1",
		PlanChangeId:            "pc-rz-1",
		TransitionId:            tr.GetId(),
		ExecutionEpoch:          1,
		ExecutionPlan:           tr.GetExecutionPlan(),
		FundingEvidence: &api.PlanChangeFundingEvidence{
			Funding: &api.PlanChangeFundingEvidence_ZeroAmount{
				ZeroAmount: &api.ZeroAmountPlanChangeEvidence{ZeroAmountReceiptId: "rcpt-zero-1"},
			},
		},
	}

	// 1. Without confirmed Ledger receipt, operation remains awaiting_confirmation and dispatches 0 times.
	pendingOp, err := h.svc.ResizeResources(wsCtx, resizeCmd)
	if err != nil {
		t.Fatalf("ResizeResources without receipt: %v", err)
	}
	if pendingOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION || h.dispatch.calls != 0 {
		t.Fatalf("expected awaiting_confirmation & 0 dispatch calls, got status=%v calls=%d", pendingOp.GetStatus(), h.dispatch.calls)
	}

	// 2. Grant Ledger zero-amount plan-change receipt -> replay succeeds and ReadResources reflects new version & placement.
	h.ledger.receipts["pc-rz-1"] = &api.Receipt{
		Id: "rcpt-zero-1", Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String("pc-rz-1"),
		Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE, Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
	}
	doneOp, err := h.svc.ResizeResources(wsCtx, resizeCmd)
	if err != nil {
		t.Fatalf("ResizeResources replay with receipt: %v", err)
	}
	if doneOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED || h.dispatch.calls != 1 {
		t.Fatalf("expected succeeded & 1 dispatch call, got status=%v calls=%d", doneOp.GetStatus(), h.dispatch.calls)
	}

	// Third idempotent replay must not re-dispatch provider.
	replayedOp, err := h.svc.ResizeResources(wsCtx, resizeCmd)
	if err != nil || replayedOp.GetOperationId() != doneOp.GetOperationId() || h.dispatch.calls != 1 {
		t.Fatalf("expected cached succeeded replay with 1 call, got op=%v calls=%d err=%v", replayedOp, h.dispatch.calls, err)
	}

	// ReadResources reflects updated resource_version & cp-local-m plan persisted in Fabric.
	rbAfter, err := h.svc.ReadResources(wsCtx, &api.ResourceReadbackRequest{
		Context: call, WorkspaceId: "workspace-rz", ResourceSetId: h.setID,
	})
	if err != nil {
		t.Fatalf("ReadResources after resize: %v", err)
	}
	var dbComputePlan, dbStoragePlan string
	if err := h.db.QueryRowContext(ctx, `SELECT compute_plan_id,storage_plan_id FROM fabric.resource_sets WHERE id=$1`, h.setID).Scan(&dbComputePlan, &dbStoragePlan); err != nil {
		t.Fatal(err)
	}
	if rbAfter.GetResourceVersion() == h.version || dbComputePlan != "cp-local-m" || dbStoragePlan != "sp-local-50" {
		t.Fatalf("expected advanced resource_version & cp-local-m/sp-local-50, got ver=%s (was %s) db=(%s,%s)", rbAfter.GetResourceVersion(), h.version, dbComputePlan, dbStoragePlan)
	}

	// 3. Prepare another resize to test stale epoch + irreversible failure -> needs_attention
	tr2, err := h.svc.ReadApprovedPlanTransition(catCtx, &api.PlanTransitionRequest{
		Context: call, WorkspaceId: "workspace-rz", ResourceSetId: h.setID, ExpectedResourceVersion: rbAfter.GetResourceVersion(),
		SourceComputePlanId: "cp-local-m", SourceStoragePlanId: "sp-local-50",
		TargetComputePlanId: "cp-local-s", TargetStoragePlanId: "sp-local-50",
	})
	if err != nil || tr2.GetKind() != api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD {
		t.Fatalf("expected DOWNGRADE_NEXT_PERIOD transition, got tr=%v err=%v", tr2, err)
	}

	// Stale execution_epoch <= 1 must fail.
	staleCall := proto.Clone(call).(*api.CallContext)
	staleCall.IdempotencyKey = "idem-rz-stale-epoch"
	if _, err := h.svc.ResizeResources(wsCtx, &api.ResizeResourcesCommand{
		Context:                 staleCall,
		WorkspaceId:             "workspace-rz",
		ResourceSetId:           h.setID,
		ExpectedResourceVersion: rbAfter.GetResourceVersion(),
		Target:                  tr2.GetTarget(),
		QuoteAcceptanceId:       "accept-rz-2",
		PlanChangeId:            "pc-rz-2",
		TransitionId:            tr2.GetId(),
		ExecutionEpoch:          1,
		ExecutionPlan:           tr2.GetExecutionPlan(),
		FundingEvidence:         resizeCmd.FundingEvidence,
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition for stale execution epoch, got %v", err)
	}

	// Irreversible storage expand partial failure -> needs_attention
	h.dispatch.err = fmt.Errorf("%w: target compute failed after expand", coordination.ErrIrreversibleStorageExpanded)
	h.ledger.receipts["pc-rz-3"] = &api.Receipt{
		Id: "rcpt-charge-3", Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String("pc-rz-3"),
		Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE, Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
	}
	irrevCall := proto.Clone(call).(*api.CallContext)
	irrevCall.IdempotencyKey = "idem-rz-irrev"
	irrevOp, err := h.svc.ResizeResources(wsCtx, &api.ResizeResourcesCommand{
		Context:                 irrevCall,
		WorkspaceId:             "workspace-rz",
		ResourceSetId:           h.setID,
		ExpectedResourceVersion: rbAfter.GetResourceVersion(),
		Target:                  tr2.GetTarget(),
		QuoteAcceptanceId:       "accept-rz-3",
		PlanChangeId:            "pc-rz-3",
		TransitionId:            tr2.GetId(),
		ExecutionEpoch:          2,
		ExecutionPlan:           tr2.GetExecutionPlan(),
		FundingEvidence: &api.PlanChangeFundingEvidence{
			Funding: &api.PlanChangeFundingEvidence_ConfirmedCharge{
				ConfirmedCharge: &api.ConfirmedPlanChangeCharge{WalletOperationId: "wop-3", ChargeReceiptId: "rcpt-charge-3", AmountUsdMicros: 500},
			},
		},
	})
	if err != nil || irrevOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_NEEDS_ATTENTION {
		t.Fatalf("expected NEEDS_ATTENTION on ErrIrreversibleStorageExpanded, got op=%v err=%v", irrevOp, err)
	}
}
