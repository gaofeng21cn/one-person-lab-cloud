package delivery_test

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/serve/internal/delivery"
)

func TestDrainAndRestoreDeliveryPostgres(t *testing.T) {
	s, reservation, _ := reservationFixture(t)
	ctx := workspaceContext()
	reserved, err := s.Reserve(ctx, reservation)
	if err != nil {
		t.Fatal(err)
	}
	resources := &resourcesForServe{confirmed: true}
	runtime := &routedDeliveryRuntime{}
	s.Resources, s.Runtime = resources, runtime
	command := deployReserved(reservation, reserved)
	if _, err = s.Deploy(ctx, command); err != nil {
		t.Fatal(err)
	}

	entry, err := delivery.NewAccessEntry(s.DB, accessOrigin())
	if err != nil {
		t.Fatal(err)
	}
	entry.Entitlement = staticEntitlementGate{verdict: delivery.EntitlementPermitted}
	path := "/w/" + reservation.GetWorkspaceId()
	resolve := func() error {
		_, err := entry.Resolve(ctx, "workspace.example", path)
		return err
	}
	if err = resolve(); err != nil {
		t.Fatalf("first delivery is inaccessible: %v", err)
	}

	call := proto.Clone(reservation.GetContext()).(*api.CallContext)
	drain := &api.DrainDeliveryCommand{Context: call, WorkspaceId: reservation.GetWorkspaceId(), OperationId: "op-stop"}
	if _, err = s.DrainDelivery(serveContext(), drain); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("foreign peer: %v", err)
	}
	resources.confirmed = false
	if _, err = s.DrainDelivery(ctx, drain); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unconfirmed execution binding: %v", err)
	}
	if err = resolve(); err == nil {
		t.Fatal("route remained open after an unconfirmed runtime stop")
	}
	resources.confirmed = true
	stopped, err := s.DrainDelivery(ctx, drain)
	if err != nil || !stopped.GetRouteFenced() || !stopped.GetRuntimeStopped() || len(runtime.lifecycle) != 1 || runtime.lifecycle[0] != "suspended" {
		t.Fatalf("drain=%v lifecycle=%v err=%v", stopped, runtime.lifecycle, err)
	}

	restore := &api.RestoreDeliveryCommand{Context: call, WorkspaceId: drain.WorkspaceId, OperationId: "op-start", ResourceSetId: command.GetResourceSetId()}
	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_PENDING
	if pending, err := s.RestoreDelivery(ctx, restore); err != nil || pending.GetRouteActive() {
		t.Fatalf("unready restore=%v err=%v", pending, err)
	}
	if err = resolve(); err == nil {
		t.Fatal("unready restore reopened the route")
	}
	runtime.state = api.AgentRuntimeObservationState_RUNTIME_INSTANCE_STATE_READY
	ready, err := s.RestoreDelivery(ctx, restore)
	if err != nil || !ready.GetRouteActive() || !ready.GetRuntimeReady() || ready.GetAccessUrl() != "https://ws.example/app" {
		t.Fatalf("restore=%v err=%v", ready, err)
	}
	if err = resolve(); err != nil {
		t.Fatalf("restored access: %v", err)
	}
	var runtimeState, deploymentState string
	if err = s.DB.QueryRowContext(ctx, `SELECT r.status,d.status FROM serve.agent_runtime_instances r JOIN serve.agent_deployments d ON d.id=r.deployment_id WHERE r.id=$1`, reserved.GetRuntimeInstanceId()).Scan(&runtimeState, &deploymentState); err != nil || runtimeState != "ready" || deploymentState != "active" {
		t.Fatalf("runtime and deployment lineage: %s %s %v", runtimeState, deploymentState, err)
	}
}

type routedDeliveryRuntime struct{ runtimeForServe }

func (r *routedDeliveryRuntime) Observe(ctx context.Context, cmd *api.RuntimeDeployCommand, target delivery.ExecutionTarget) (delivery.RuntimeObservation, error) {
	observed, err := r.runtimeForServe.Observe(ctx, cmd, target)
	if observed.ApplicationEntry != nil {
		observed.ApplicationEntry = &contracts.WorkspaceApplicationEntry{ServiceName: "app-main", Port: 8080}
		observed.AccessUpstreamService, observed.AccessUpstreamPort = "app-main", 8080
	}
	return observed, err
}
