package delivery_test

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
)

func TestServeReplacementDriverCompletesPendingSwitchAndRollbackWithoutClientReplay(t *testing.T) {
	s, _, original, second, runtime := exclusiveSwitchFixture(t)

	// 1. User triggers a custom Agent switch; initial observation is PENDING,
	//    returning 202 Accepted while the client closes the browser tab.
	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_PENDING
	switchOp, err := switchVersion(t, s, "driver-agent-switch", second.GetId(), original.DeploymentId)
	if err != nil {
		t.Fatalf("initial switch: %v", err)
	}
	if switchOp.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("pending switch reported premature success: %v", switchOp)
	}

	// Runtime becomes READY; Serve's background driver advances and commits the route switch.
	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_READY
	if err := s.SweepPendingReplacements(context.Background()); err != nil {
		t.Fatalf("sweep pending switch: %v", err)
	}
	switchedID, state, epoch, previous := currentDeploymentFacts(t, s, "ws-first")
	if state != "active" || epoch != 2 || previous != original.DeploymentId {
		t.Fatalf("driver switch facts id=%s status=%s epoch=%d previous=%s", switchedID, state, epoch, previous)
	}
	var opStatus string
	if err := s.DB.QueryRow(`SELECT status FROM serve.operations WHERE id=$1`, switchOp.GetOperationId()).Scan(&opStatus); err != nil || opStatus != "succeeded" {
		t.Fatalf("driver switch operation status=%q err=%v", opStatus, err)
	}

	// 2. User triggers a rollback to the original deployment; initial observation is PENDING.
	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_PENDING
	rollbackCall := call("tenant-alpha", false)
	rollbackCall.IdempotencyKey = "driver-rollback"
	rollbackOp, err := s.RollbackWorkspace(serveContext(), &api.RollbackWorkspaceRpcRequest{
		Context:     rollbackCall,
		WorkspaceId: "ws-first",
		Body: &api.RollbackWorkspaceRequest{
			TargetDeploymentId:               original.DeploymentId,
			ExpectedCurrentAgentDeploymentId: switchedID,
		},
	})
	if err != nil {
		t.Fatalf("initial rollback: %v", err)
	}
	if rollbackOp.GetStatus() == api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("pending rollback reported premature success: %v", rollbackOp)
	}

	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_READY
	if err := s.SweepPendingReplacements(context.Background()); err != nil {
		t.Fatalf("sweep pending rollback: %v", err)
	}
	rolledID, state, epoch, previous := currentDeploymentFacts(t, s, "ws-first")
	if state != "active" || epoch != 3 || previous != switchedID {
		t.Fatalf("driver rollback facts id=%s status=%s epoch=%d previous=%s", rolledID, state, epoch, previous)
	}
	if err := s.DB.QueryRow(`SELECT status FROM serve.operations WHERE id=$1`, rollbackOp.GetOperationId()).Scan(&opStatus); err != nil || opStatus != "succeeded" {
		t.Fatalf("driver rollback operation status=%q err=%v", opStatus, err)
	}

	// 3. Definite failure in background retires the failed successor, restores the
	//    stopped writer, and marks the operation failed so the sweep stops.
	runtime.lifecycle = nil
	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_PENDING
	failCall := call("tenant-alpha", false)
	failCall.IdempotencyKey = "driver-fails"
	failOp, err := s.UpdateWorkspaceVersion(serveContext(), &api.UpdateWorkspaceVersionRpcRequest{
		Context:     failCall,
		WorkspaceId: "ws-first",
		Body: &api.UpdateWorkspaceVersionRequest{
			ApplicationSelection: &api.WorkspaceApplicationSelection{
				Kind:                api.WorkspaceApplicationSelectionKindEnum_WORKSPACE_APPLICATION_SELECTION_KIND_ENUM_AGENT,
				CapabilityVersionId: proto.String(second.GetId()),
			},
			ExpectedCurrentAgentDeploymentId: rolledID,
		},
	})
	if err != nil {
		t.Fatalf("initial failing switch: %v", err)
	}
	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_FAILED
	if err := s.SweepPendingReplacements(context.Background()); err != nil {
		t.Fatalf("sweep failing switch: %v", err)
	}
	if !reflect.DeepEqual(runtime.lifecycle, []string{"suspended", "absent", "running"}) {
		t.Fatalf("driver failure lifecycle=%v, want suspended->absent->running", runtime.lifecycle)
	}
	if err := s.DB.QueryRow(`SELECT status FROM serve.operations WHERE id=$1`, failOp.GetOperationId()).Scan(&opStatus); err != nil || opStatus != "failed" {
		t.Fatalf("driver failed operation status=%q err=%v", opStatus, err)
	}
	// A subsequent sweep must be a no-op once the failed operation is terminal.
	runtime.lifecycle = nil
	if err := s.SweepPendingReplacements(context.Background()); err != nil {
		t.Fatalf("subsequent sweep: %v", err)
	}
	if len(runtime.lifecycle) != 0 {
		t.Fatalf("terminal failed operation re-executed on sweep: %v", runtime.lifecycle)
	}
}
