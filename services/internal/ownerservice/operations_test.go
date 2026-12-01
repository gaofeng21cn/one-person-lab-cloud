package ownerservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/services/internal/ownerstore"
)

// TestOperationsRequireAnOwnerStore proves the Operation readback group is only
// constructible over an owner-local store: an owner cannot advertise the surface
// without the table that answers it.
func TestOperationsRequireAnOwnerStore(t *testing.T) {
	if _, err := NewOperations(OwnerServe, nil, nil); err == nil {
		t.Fatal("OwnerOperations was constructed without an owner store")
	}
	if _, err := NewOperations(Owner("not-an-owner"), &ownerstore.Store{}, nil); err == nil {
		t.Fatal("OwnerOperations accepted an unknown owner identity")
	}
}

// TestOperationReadRejectsAMissingID proves a read without an id is a client error
// rather than an empty success.
func TestOperationReadRejectsAMissingID(t *testing.T) {
	operations := &Operations{owner: OwnerServe}
	_, err := operations.Read(context.Background(), &api.OwnerOperationRequest{})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", status.Code(err))
	}
}

// TestOperationOwnerEnumCoversEveryCloudOwner proves every Cloud data owner can be
// named on the Operation readback surface. A missing entry would make that owner's
// Operations unreachable through the contract rather than a routing mistake.
func TestOperationOwnerEnumCoversEveryCloudOwner(t *testing.T) {
	for _, owner := range []Owner{
		OwnerTenant, OwnerCapability, OwnerBuild, OwnerWorkspace, OwnerRuntimeControl,
		OwnerServe, OwnerFabric, OwnerGateway, OwnerResourceCatalog,
	} {
		if operationOwner(owner) == api.OperationOwnerEnum_OPERATION_OWNER_ENUM_UNSPECIFIED {
			t.Fatalf("%s has no OperationOwner enum value, so its operations cannot be routed", owner)
		}
	}
}

// TestOperationReadbackRejectsAnUnknownStoredStage proves an owner that stored a
// stage outside the contract vocabulary fails the read instead of returning a zero
// enum the Console would render as an unspecified stage.
func TestOperationReadbackRejectsAnUnknownStoredStage(t *testing.T) {
	operations := &Operations{owner: OwnerServe}
	_, err := operations.toContract(ownerstore.Operation{
		ID:         "op-1",
		Kind:       "runtime_deploy",
		ResourceID: "resource-1",
		Status:     ownerstore.OperationRunning,
		Stage:      "not_a_contract_stage",
		RequestID:  "request-1",
	})
	if err == nil {
		t.Fatal("a stored stage outside the contract vocabulary was accepted")
	}
}

func TestOperationReadbackProjectsLegacyWorkspaceKeyCloseoutCodes(t *testing.T) {
	for stored, want := range map[string]api.ErrorCodeEnum{
		"KEY_CLOSEOUT_REFUSED":     api.ErrorCodeEnum_ERROR_CODE_ENUM_OWNER_CAPABILITY_UNAVAILABLE,
		"KEY_BINDING_UNRESOLVED":   api.ErrorCodeEnum_ERROR_CODE_ENUM_DEPENDENCY_UNAVAILABLE,
		"KEY_CLOSEOUT_UNKNOWN":     api.ErrorCodeEnum_ERROR_CODE_ENUM_DEPENDENCY_UNAVAILABLE,
		"KEY_CLOSEOUT_UNCONFIRMED": api.ErrorCodeEnum_ERROR_CODE_ENUM_DEPENDENCY_UNAVAILABLE,
	} {
		operations := &Operations{owner: OwnerWorkspace}
		got, err := operations.toContract(ownerstore.Operation{ID: "delete-legacy", Kind: "delete_workspace", ResourceID: "workspace-1", Status: "needs_attention", Stage: "absence_verification", ErrorCode: stored})
		if err != nil {
			t.Fatalf("stored code %s: %v", stored, err)
		}
		if got.GetErrorCode() != want {
			t.Fatalf("stored code %s projected as %s, want %s", stored, got.GetErrorCode(), want)
		}
	}
}

func TestWorkspaceOperationReadbackProjectsServerlessLifecycleEvidence(t *testing.T) {
	preflight := &api.ServerlessCapacityPreflight{
		Stage:          api.ServerlessCapacityPreflightStageEnum_SERVERLESS_CAPACITY_PREFLIGHT_STAGE_ENUM_RESOURCE_PREFLIGHT,
		ObservedAt:     timestamppb.New(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
		FabricTargetId: "target-air", Region: "us-siliconvalley", SourceSha: strings.Repeat("a", 40),
		Zones: []*api.ServerlessCapacityZone{{Zone: "zone-a", Available: true}, {Zone: "zone-b"}}, NetworkIsolationReady: true,
	}
	preflightJSON, err := protojson.Marshal(preflight)
	if err != nil {
		t.Fatal(err)
	}
	settlement := &api.ServerlessStopSettlement{
		PeriodStart: timestamppb.New(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)),
		StoppedAt:   timestamppb.New(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)),
		PeriodDays:  30, UsedDays: 1, UnusedDays: 29, CeilingUsdMicros: 60_000_000, StopRefundUsdMicros: 58_000_000,
	}
	settlementJSON, err := protojson.Marshal(settlement)
	if err != nil {
		t.Fatal(err)
	}
	result, err := json.Marshal(map[string]json.RawMessage{
		"serverlessCapacityPreflight": preflightJSON,
		"serverlessStopSettlement":    settlementJSON,
	})
	if err != nil {
		t.Fatal(err)
	}
	operations := &Operations{owner: OwnerWorkspace}
	operation, err := operations.toContract(ownerstore.Operation{
		ID: "stop-air", Kind: "stop_workspace", ResourceID: "workspace-air", Status: ownerstore.OperationSucceeded,
		Stage: "succeeded", RequestID: "request-stop-air", Result: result,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := operation.GetServerlessCapacityPreflight(); got == nil || got.GetSourceSha() != strings.Repeat("a", 40) || len(got.GetZones()) != 2 {
		t.Fatalf("capacity preflight readback = %+v", got)
	}
	if got := operation.GetServerlessStopSettlement(); got == nil || got.GetUsedDays() != 1 || got.GetStopRefundUsdMicros() != 58_000_000 {
		t.Fatalf("stop settlement readback = %+v", got)
	}
	wire, err := publicjson.Marshal(operation)
	if err != nil {
		t.Fatal(err)
	}
	var published map[string]any
	if err = json.Unmarshal(wire, &published); err != nil {
		t.Fatal(err)
	}
	capacity, ok := published["serverlessCapacityPreflight"].(map[string]any)
	if !ok || capacity["sourceSha"] != strings.Repeat("a", 40) || capacity["stage"] != "resource_preflight" {
		t.Fatalf("capacity preflight public JSON = %s", wire)
	}
	settled, ok := published["serverlessStopSettlement"].(map[string]any)
	if !ok || settled["ceilingUsdMicros"] != "60000000" || settled["stopRefundUsdMicros"] != "58000000" {
		t.Fatalf("virtual stop settlement public JSON = %s", wire)
	}
}

func TestWorkspaceOperationReadbackRejectsInvalidServerlessSettlement(t *testing.T) {
	settlement := &api.ServerlessStopSettlement{
		PeriodStart: timestamppb.New(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)),
		StoppedAt:   timestamppb.New(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)),
		PeriodDays:  30, UsedDays: 1, UnusedDays: 29, CeilingUsdMicros: 60_000_000, StopRefundUsdMicros: 57_000_000,
	}
	settlementJSON, err := protojson.Marshal(settlement)
	if err != nil {
		t.Fatal(err)
	}
	result := []byte(fmt.Sprintf(`{"serverlessStopSettlement":%s}`, settlementJSON))
	operations := &Operations{owner: OwnerWorkspace}
	if _, err = operations.toContract(ownerstore.Operation{
		ID: "stop-air", Kind: "stop_workspace", ResourceID: "workspace-air", Status: ownerstore.OperationSucceeded,
		Stage: "succeeded", RequestID: "request-stop-air", Result: result,
	}); err == nil {
		t.Fatal("operation readback accepted a refund that did not match the stop period")
	}
}

var _ = errors.Is
