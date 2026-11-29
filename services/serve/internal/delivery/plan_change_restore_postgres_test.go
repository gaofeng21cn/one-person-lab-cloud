package delivery_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/serve/internal/delivery"
)

type resizedResourcesStub struct {
	api.FabricCoordinationClient
	confirmed       bool
	workspace       string
	attachment      string
	computeAllocID  string
	storageVolumeID string
	nodeName        string
	packageID       string
	lastReq         *api.ResourceReadbackRequest
}

func (f *resizedResourcesStub) ReadResources(_ context.Context, r *api.ResourceReadbackRequest, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	f.lastReq = proto.Clone(r).(*api.ResourceReadbackRequest)
	out := &api.ResourceReadback{
		ResourceSetId: r.GetResourceSetId(),
		WorkspaceId:   f.workspace,
		Outcome:       api.Observation_OBSERVATION_UNKNOWN,
	}
	if f.confirmed {
		out.Outcome = api.Observation_OBSERVATION_CONFIRMED
		out.ExecutionResources = &api.ResourceExecutionBinding{
			AccountId:               "account-original",
			ComputeAllocationId:     f.computeAllocID,
			StorageVolumeId:         f.storageVolumeID,
			DataAttachmentId:        f.attachment,
			DataAttachmentOperationId: "attach-operation-original",
		}
		out.ApplicationPlacement = &api.ApplicationExecutionPlacement{
			ComputeNodeName:  f.nodeName,
			ComputePackageId: f.packageID,
			StoragePvcName:   "pvc-original",
		}
	}
	return out, nil
}

type capturingRuntimeStub struct {
	runtimeForServe
	lastStartCmd    *api.RuntimeDeployCommand
	lastStartTarget delivery.ExecutionTarget
}

func (f *capturingRuntimeStub) Start(ctx context.Context, c *api.RuntimeDeployCommand, target delivery.ExecutionTarget) (delivery.RuntimeObservation, error) {
	f.lastStartCmd = proto.Clone(c).(*api.RuntimeDeployCommand)
	f.lastStartTarget = target
	return f.runtimeForServe.Start(ctx, c, target)
}

func TestServeRestoreAfterResourceChangePreservesIdentityAndReplaysPostgres(t *testing.T) {
	s, r, cap := reservationFixture(t)
	ctx := workspaceContext()
	initResources := &resizedResourcesStub{
		confirmed: true, workspace: "ws-first", attachment: "attachment-original",
		computeAllocID: "compute-initial", storageVolumeID: "volume-initial",
		nodeName: "node-initial", packageID: "basic-2c4g",
	}
	rt := &capturingRuntimeStub{}
	rt.readiness = "readback-initial"
	s.Resources = initResources
	s.Runtime = rt

	res, err := s.Reserve(ctx, r)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	depCmd := deployReserved(r, res)
	_ = cap
	if _, err := s.Deploy(ctx, depCmd); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if rt.starts != 1 {
		t.Fatalf("expected 1 initial Start, got %d", rt.starts)
	}

	// Simulate Fabric confirmed resize onto new compute allocation and expanded volume.
	initResources.computeAllocID = "compute-resized-4c8g"
	initResources.storageVolumeID = "volume-expanded-80g"
	initResources.nodeName = "node-target"
	initResources.packageID = "pro-4c8g"
	rt.readiness = "readback-restored-pc1"

	restoreCall := proto.Clone(r.GetContext()).(*api.CallContext)
	restoreCall.RequestId = "req-restore-1"
	restoreCall.IdempotencyKey = "opl-restore:pc-1"

	restoreCmd := &api.RestorePlanChangeRuntimeCommand{
		Context:                              restoreCall,
		WorkspaceId:                          "ws-first",
		PlanChangeId:                         "pc-resize-1",
		DeploymentId:                         res.GetDeploymentId(),
		RuntimeInstanceId:                    res.GetRuntimeInstanceId(),
		ConfirmedResourceActionId:            "act-resize-1",
		Target:                               &api.ResourcePlanSnapshot{Vcpus: 4, MemoryMib: 8192, CapacityGib: 80},
		ExecutionEpoch:                       2,
		UnchangedApplicationDescriptorDigest: res.GetDeploymentDescriptorDigest(),
		CurrentWorkspaceVersion:              3,
	}

	// Non-Workspace peer must be denied.
	if _, err := s.RestoreAfterResourceChange(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), restoreCmd); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-workspace peer code = %v, want PermissionDenied", status.Code(err))
	}

	// Changed descriptor digest must fail precondition.
	badDigest := proto.Clone(restoreCmd).(*api.RestorePlanChangeRuntimeCommand)
	badDigest.UnchangedApplicationDescriptorDigest = "sha256:" + strings.Repeat("9", 64)
	if _, err := s.RestoreAfterResourceChange(ctx, badDigest); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("tampered descriptor digest code = %v, want FailedPrecondition", status.Code(err))
	}

	// Happy path restore.
	rb, err := s.RestoreAfterResourceChange(ctx, restoreCmd)
	if err != nil {
		t.Fatalf("RestoreAfterResourceChange: %v", err)
	}
	if rb.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED ||
		!rb.GetTargetLimitsConfirmed() ||
		rb.GetReceiptId() != "readback-restored-pc1" ||
		rb.GetRuntime().GetExecutionEpoch() != 2 ||
		rb.GetRuntime().GetDeploymentDescriptorDigest() != res.GetDeploymentDescriptorDigest() ||
		initResources.lastReq.GetResourceActionId() != "act-resize-1" {
		t.Fatalf("unexpected restore readback: %+v (last fabric req=%+v)", rb, initResources.lastReq)
	}
	if rt.starts != 2 ||
		rt.lastStartTarget.Binding.GetComputeAllocationId() != "compute-resized-4c8g" ||
		rt.lastStartTarget.Binding.GetStorageVolumeId() != "volume-expanded-80g" ||
		rt.lastStartTarget.Binding.GetDataAttachmentId() != "attachment-original" ||
		rt.lastStartCmd.GetDataAttachmentId() != "attachment-original" ||
		rt.lastStartCmd.GetResourceSetId() != "resource-set-original" ||
		!proto.Equal(rt.lastStartCmd.GetManagedKeyBinding(), depCmd.GetManagedKeyBinding()) ||
		!proto.Equal(rt.lastStartCmd.GetDeploymentDescriptor().GetArtifact(), depCmd.GetDeploymentDescriptor().GetArtifact()) {
		t.Fatalf("restore mutated image/data/key identity or wrong target: target=%+v cmd=%+v", rt.lastStartTarget, rt.lastStartCmd)
	}

	var recordedAction, recordedFabricAction, recordedResult, recordedEvidence string
	if err := s.DB.QueryRowContext(t.Context(), `
		SELECT action, COALESCE(fabric_action_id,''), observation_result, COALESCE(evidence_ref,'')
		FROM serve.agent_runtime_actions
		WHERE runtime_instance_id=$1 AND action='reload'`, res.GetRuntimeInstanceId()).
		Scan(&recordedAction, &recordedFabricAction, &recordedResult, &recordedEvidence); err != nil {
		t.Fatalf("read reload action row: %v", err)
	}
	if recordedFabricAction != "act-resize-1" || recordedResult != "confirmed" || recordedEvidence != "readback-restored-pc1" {
		t.Fatalf("unexpected action row: action=%s fabric=%s res=%s ev=%s", recordedAction, recordedFabricAction, recordedResult, recordedEvidence)
	}

	// Idempotent replay must NOT call Runtime.Start a second time.
	replay, err := s.RestoreAfterResourceChange(ctx, restoreCmd)
	if err != nil {
		t.Fatalf("RestoreAfterResourceChange replay: %v", err)
	}
	if rt.starts != 2 || replay.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || replay.GetReceiptId() != "readback-restored-pc1" {
		t.Fatalf("restore replay re-ran Start (%d) or changed result: %+v", rt.starts, replay)
	}

	// Conflicting resource action for same (planChangeId, deploymentId, epoch) is rejected.
	conflict := proto.Clone(restoreCmd).(*api.RestorePlanChangeRuntimeCommand)
	conflict.ConfirmedResourceActionId = "act-other"
	if _, err := s.RestoreAfterResourceChange(ctx, conflict); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflicting action code = %v, want AlreadyExists", status.Code(err))
	}

	// Stale execution epoch (1 < 2) must be rejected with Aborted.
	stale := proto.Clone(restoreCmd).(*api.RestorePlanChangeRuntimeCommand)
	stale.PlanChangeId = "pc-resize-2"
	stale.ExecutionEpoch = 1
	if _, err := s.RestoreAfterResourceChange(ctx, stale); status.Code(err) != codes.Aborted {
		t.Fatalf("stale epoch code = %v, want Aborted", status.Code(err))
	}

	// Unconfirmed Fabric readback at epoch 3 must be rejected cleanly.
	initResources.confirmed = false
	epoch3 := proto.Clone(restoreCmd).(*api.RestorePlanChangeRuntimeCommand)
	epoch3.PlanChangeId = "pc-resize-3"
	epoch3.ConfirmedResourceActionId = "act-resize-3"
	epoch3.ExecutionEpoch = 3
	if _, err := s.RestoreAfterResourceChange(ctx, epoch3); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unconfirmed Fabric readback code = %v, want FailedPrecondition", status.Code(err))
	}

	// Pending/starting observation must return UNKNOWN & TargetLimitsConfirmed=false, never fake READY.
	initResources.confirmed = true
	rt.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_PENDING
	epoch4 := proto.Clone(restoreCmd).(*api.RestorePlanChangeRuntimeCommand)
	epoch4.PlanChangeId = "pc-resize-4"
	epoch4.ConfirmedResourceActionId = "act-resize-4"
	epoch4.ExecutionEpoch = 4
	pendingRb, err := s.RestoreAfterResourceChange(ctx, epoch4)
	if err != nil {
		t.Fatalf("RestoreAfterResourceChange(pending): %v", err)
	}
	if pendingRb.GetOutcome() != api.Observation_OBSERVATION_UNKNOWN || pendingRb.GetTargetLimitsConfirmed() {
		t.Fatalf("pending observation faked ready: %+v", pendingRb)
	}
	_ = time.Second
}
