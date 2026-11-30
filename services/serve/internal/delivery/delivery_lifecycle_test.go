package delivery

import (
	"reflect"
	"testing"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/tkeapply"
)

func TestPlacementForSuperNode(t *testing.T) {
	const eip = `{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR","InternetMaxBandwidthOut":50}`
	target := ExecutionTarget{
		Binding: &api.ResourceExecutionBinding{AccountId: "account", ComputeAllocationId: "compute", StorageVolumeId: "volume"},
		Placement: &api.ApplicationExecutionPlacement{
			ComputeNodeName: "node", ComputePackageId: "package", ComputeNodePoolId: "pool", ComputeMachineName: "machine",
			ComputeInstanceId: "instance", StoragePvcName: "pvc", ExecutionSubstrate: tkeapply.SuperNodeSubstrate,
			FabricTargetId: "fabric", Region: "region", AvailabilityZones: []string{"zone-a", "zone-b"}, CpuType: "amd",
			CpuMillicores: 2000, MemoryMiB: 4096, GpuType: "gpu", GpuCount: 2, NetworkIsolationMode: "enp",
			PodSecurityGroupIds: []string{"sg-1"}, EgressEipAttributes: eip,
		},
	}
	want := tkeapply.Placement{
		AccountID: "account", WorkspaceID: "ws", ComputeID: "compute", StorageVolumeID: "volume",
		ComputeNodeName: "node", ComputePackageID: "package", ComputeNodePoolID: "pool", ComputeMachineName: "machine",
		ComputeInstanceID: "instance", StoragePVCName: "pvc", ExecutionSubstrate: tkeapply.SuperNodeSubstrate,
		FabricTargetID: "fabric", Region: "region", AvailabilityZones: []string{"zone-a", "zone-b"}, CPUType: "amd",
		CPUMillicores: 2000, MemoryMiB: 4096, GPUType: "gpu", GPUCount: 2, NetworkIsolationMode: "enp",
		PodSecurityGroupIDs: []string{"sg-1"}, EgressEIPAttributes: eip,
	}
	if got := placementFor(target, "ws"); !reflect.DeepEqual(got, want) {
		t.Fatalf("placement=%+v want %+v", got, want)
	}
}
