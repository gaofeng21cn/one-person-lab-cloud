package fabric

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestApplicationExecutionPlacementProjectsOnlyConfirmedFacts proves the workload
// placement is a read projection of the confirmed compute and storage readback,
// and that an incomplete readback projects nothing so a consumer fails closed
// instead of scheduling onto a guessed node, package or claim.
func TestApplicationExecutionPlacementProjectsOnlyConfirmedFacts(t *testing.T) {
	compute := ComputeAllocation{
		ID: "ca-1", AccountID: "acct", WorkspaceID: "ws", PackageID: "pkg-basic", NodePoolID: "np-basic",
		MachineName: "machine-ca-1", NodeName: "10.66.0.10", InstanceID: "ins-ca-1",
	}
	volume := StorageVolume{ID: "vol-1", WorkspaceID: "ws", ProviderResourceID: "pvc/pvc-1-data"}
	placement := ApplicationExecutionPlacement(compute, volume)
	if placement == nil {
		t.Fatal("a confirmed readback projected no placement")
	}
	if placement.GetComputeNodeName() != "10.66.0.10" || placement.GetComputePackageId() != "pkg-basic" || placement.GetComputeNodePoolId() != "np-basic" ||
		placement.GetComputeMachineName() != "machine-ca-1" || placement.GetComputeInstanceId() != "ins-ca-1" || placement.GetStoragePvcName() != "pvc-1-data" {
		t.Fatalf("placement=%v", placement)
	}
	if got := ApplicationExecutionPlacement(compute, StorageVolume{ID: "vol-1"}); got != nil {
		t.Fatalf("storage without a confirmed claim projected a placement: %v", got)
	}
	if got := ApplicationExecutionPlacement(ComputeAllocation{NodeName: "10.66.0.10"}, volume); got != nil {
		t.Fatalf("compute without a confirmed package projected a placement: %v", got)
	}
	if got := ApplicationExecutionPlacement(ComputeAllocation{PackageID: "pkg-basic"}, volume); got != nil {
		t.Fatalf("compute without a confirmed node projected a placement: %v", got)
	}
}

func TestServerlessProfileValidatesAndProjectsEgressEIP(t *testing.T) {
	const attributes = `{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR","InternetMaxBandwidthOut":200}`
	target := TencentServerlessTarget{
		ID: "target", Region: "na-siliconvalley", ClusterID: "cls-test", Namespace: "workspaces", StorageClass: "cloud-bssd",
		Zones: []string{"na-siliconvalley-1"}, NetworkIsolationMode: "enp", COSBucket: "workspace-1250000000", COSRegion: "na-siliconvalley",
		Packages: []TencentServerlessPackage{{ID: "air", CPUType: "amd", CPU: 2, MemoryGB: 4, StorageSizeGB: 30, BillingMode: TencentServerlessBilling}},
	}
	base, err := json.Marshal(TencentServerlessProfile{SchemaVersion: 1, DefaultAccountID: "account", Targets: []TencentServerlessTarget{target}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		raw   any
		valid bool
		want  string
	}{
		{name: "absent", valid: true},
		{name: "empty", raw: "", valid: true},
		{name: "normalized", raw: `{ "InternetMaxBandwidthOut":200,"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR" }`, valid: true, want: attributes},
		{name: "malformed", raw: "{"},
		{name: "not an object", raw: "[]"},
		{name: "null field", raw: json.RawMessage("null")},
		{name: "object field", raw: json.RawMessage(attributes)},
		{name: "fixed bandwidth", raw: strings.Replace(attributes, "TRAFFIC_POSTPAID_BY_HOUR", "BANDWIDTH_POSTPAID_BY_HOUR", 1)},
		{name: "zero bandwidth", raw: strings.Replace(attributes, "200", "0", 1)},
		{name: "excess bandwidth", raw: strings.Replace(attributes, "200", "201", 1)},
		{name: "fractional bandwidth", raw: strings.Replace(attributes, "200", "1.5", 1)},
		{name: "decimal bandwidth token", raw: strings.Replace(attributes, "200", "1.0", 1)},
		{name: "missing bandwidth", raw: `{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR"}`},
		{name: "retention policy", raw: attributes[:len(attributes)-1] + `,"eip-claim-delete-policy":"Never"}`},
		{name: "unknown field", raw: attributes[:len(attributes)-1] + `,"ISP":"BGP"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := base
			if tc.raw != nil {
				field, err := json.Marshal(tc.raw)
				if err != nil {
					t.Fatal(err)
				}
				raw = []byte(strings.Replace(string(base), `"Targets":[{`, `"Targets":[{"egressEipAttributes":`+string(field)+",", 1))
			}
			profile, err := ParseTencentServerlessProfile(string(raw))
			if !tc.valid {
				if !errors.Is(err, ErrProviderPlanInvalid) {
					t.Fatalf("error = %v, want ErrProviderPlanInvalid", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			placement := ServerlessPlacement{Target: profile.Targets[0], Package: target.Packages[0]}
			if got := placement.ApplicationPlacement("pvc", target.Zones).GetEgressEipAttributes(); got != tc.want {
				t.Fatalf("placement EIP = %q, want %q", got, tc.want)
			}
		})
	}
}
