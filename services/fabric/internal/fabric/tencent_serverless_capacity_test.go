package fabric

import (
	"context"
	"errors"
	"slices"
	"testing"

	cbs "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cbs/v20170312"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func readySuperNode(labels map[string]string) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Labels: labels},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
	}
}

func TestSuperNodeReadyInZoneRecognizesTencentZoneLabels(t *testing.T) {
	const zone = "na-siliconvalley-1"
	for _, tt := range []struct {
		name   string
		labels map[string]string
	}{
		{name: "numeric topology label with zone name", labels: map[string]string{corev1.LabelTopologyZone: "150001", tencentSuperNodeZoneNameLabel: zone}},
		{name: "CBS zone label", labels: map[string]string{tencentSuperNodeCBSZoneLabel: zone}},
		{name: "standard topology label", labels: map[string]string{corev1.LabelTopologyZone: zone}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !superNodeMatchesZone(readySuperNode(tt.labels), zone) {
				t.Fatalf("labels %v did not match zone %q", tt.labels, zone)
			}
			if !superNodeReadyInZone([]corev1.Node{readySuperNode(tt.labels)}, zone) {
				t.Fatalf("labels %v were not ready in zone %q", tt.labels, zone)
			}
		})
	}
}

func TestSuperNodeReadyInZoneRejectsUnavailableNodes(t *testing.T) {
	const zone = "na-siliconvalley-1"
	unschedulable := readySuperNode(map[string]string{tencentSuperNodeZoneNameLabel: zone})
	unschedulable.Spec.Unschedulable = true
	notReady := readySuperNode(map[string]string{tencentSuperNodeZoneNameLabel: zone})
	notReady.Status.Conditions[0].Status = corev1.ConditionFalse
	wrongZone := readySuperNode(map[string]string{tencentSuperNodeZoneNameLabel: "na-siliconvalley-2"})
	for _, tt := range []struct {
		name string
		node corev1.Node
	}{
		{name: "unschedulable", node: unschedulable},
		{name: "not ready", node: notReady},
		{name: "wrong zone", node: wrongZone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if superNodeReadyInZone([]corev1.Node{tt.node}, zone) {
				t.Fatalf("node %s unexpectedly matched", tt.name)
			}
		})
	}
}

func TestBuildServerlessCapacityDryRunPodUsesSuperNodeAnnotations(t *testing.T) {
	const zone = "na-siliconvalley-1"
	pod := buildServerlessCapacityDryRunPod("registry.example/opl-cloud:dev", TencentServerlessPackage{CPU: 2, MemoryGB: 4, StorageSizeGB: 30}, TencentServerlessTarget{
		NetworkIsolationMode: "pod_security_group",
		PodSecurityGroupIDs:  []string{"sg-123"},
	}, zone)
	if _, ok := pod.Spec.NodeSelector[corev1.LabelTopologyZone]; ok {
		t.Fatalf("dry-run pod has topology zone selector: %v", pod.Spec.NodeSelector)
	}
	if len(pod.Spec.NodeSelector) != 1 || pod.Spec.NodeSelector["node.kubernetes.io/instance-type"] != "eklet" {
		t.Fatalf("dry-run pod selector = %v", pod.Spec.NodeSelector)
	}
	if got := pod.Annotations["eks.tke.cloud.tencent.com/zones"]; got != zone {
		t.Fatalf("zones annotation = %q", got)
	}
	if got := pod.Annotations["eks.tke.cloud.tencent.com/security-group-id"]; got != "sg-123" {
		t.Fatalf("security group annotation = %q", got)
	}
}

func TestServerlessCapacityDiskConfigQuota(t *testing.T) {
	const zone = "na-siliconvalley-1"
	placement := ServerlessPlacement{
		Target:  TencentServerlessTarget{Region: "na-siliconvalley", Namespace: "workspaces", Zones: []string{zone}},
		Package: TencentServerlessPackage{CPU: 2, MemoryGB: 4, StorageSizeGB: 30},
	}
	quota := func(maxSize uint64) *cbs.DescribeDiskConfigQuotaResponse {
		return &cbs.DescribeDiskConfigQuotaResponse{Response: &cbs.DescribeDiskConfigQuotaResponseParams{
			DiskConfigSet: []*cbs.DiskConfig{{
				Available:      common.BoolPtr(true),
				Zone:           common.StringPtr(zone),
				DiskType:       common.StringPtr(serverlessDiskType),
				DiskChargeType: common.StringPtr(serverlessCharge),
				MinDiskSize:    common.Uint64Ptr(20),
				MaxDiskSize:    common.Uint64Ptr(maxSize),
			}},
		}}
	}
	for _, tt := range []struct {
		name          string
		quota         *cbs.DescribeDiskConfigQuotaResponse
		quotaErr      error
		noReadyNode   bool
		dryRunErr     error
		wantDryRuns   int
		wantAvailable bool
	}{
		{name: "matching quota and successful dry run", quota: quota(30), wantDryRuns: 1, wantAvailable: true},
		{name: "nonmatching quota blocks dry run", quota: quota(29)},
		{name: "API error ignores partial quota", quota: quota(29), quotaErr: errors.New("CBS temporarily unavailable"), wantDryRuns: 1, wantAvailable: true},
		{name: "CBS timeout falls back to dry run", quotaErr: context.DeadlineExceeded, wantDryRuns: 1, wantAvailable: true},
		{name: "nil reply with ready node", wantDryRuns: 1, wantAvailable: true},
		{name: "nil response body with ready node", quota: &cbs.DescribeDiskConfigQuotaResponse{}, wantDryRuns: 1, wantAvailable: true},
		{name: "empty quota with ready node", quota: &cbs.DescribeDiskConfigQuotaResponse{Response: &cbs.DescribeDiskConfigQuotaResponseParams{}}, wantDryRuns: 1, wantAvailable: true},
		{name: "quota error with no ready node", quotaErr: errors.New("CBS temporarily unavailable"), noReadyNode: true},
		{name: "missing quota with rejected dry run", dryRunErr: errors.New("pod rejected by admission"), wantDryRuns: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &TencentServerlessProvider{env: func(key string) string {
				if key == "OPL_CLOUD_IMAGE" {
					return "registry.example/opl-cloud:dev"
				}
				return ""
			}}
			var nodes []corev1.Node
			if !tt.noReadyNode {
				nodes = append(nodes, readySuperNode(map[string]string{tencentSuperNodeZoneNameLabel: zone}))
			}
			client := fake.NewSimpleClientset()
			client.PrependReactor("create", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
				create := action.(ktesting.CreateActionImpl)
				if create.GetNamespace() != placement.Target.Namespace || !slices.Equal(create.GetCreateOptions().DryRun, []string{metav1.DryRunAll}) {
					t.Fatalf("unexpected pod create action: %+v", create)
				}
				return true, create.GetObject(), tt.dryRunErr
			})
			got, err := p.checkServerlessCapacityZones(t.Context(), placement, client, nodes, tt.quota, tt.quotaErr)
			want := []ServerlessCapacityZone{{Zone: zone, Available: tt.wantAvailable}}
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("zone availability = %v, %v; want %v", got, err, want)
			}
			if actions := client.Actions(); len(actions) != tt.wantDryRuns {
				t.Fatalf("pod create actions = %v, want %d dry runs", actions, tt.wantDryRuns)
			}
		})
	}
}

func TestServerlessCapacityRejectsNonPositiveStorageSize(t *testing.T) {
	const zone = "na-siliconvalley-1"
	p := &TencentServerlessProvider{env: func(string) string { return "registry.example/opl-cloud:dev" }}
	nodes := []corev1.Node{readySuperNode(map[string]string{tencentSuperNodeZoneNameLabel: zone})}
	for _, sizeGB := range []int32{0, -10} {
		client := fake.NewSimpleClientset()
		placement := ServerlessPlacement{
			Target:  TencentServerlessTarget{Region: "na-siliconvalley", Namespace: "workspaces", Zones: []string{zone}},
			Package: TencentServerlessPackage{CPU: 2, MemoryGB: 4, StorageSizeGB: sizeGB},
		}
		got, err := p.checkServerlessCapacityZones(t.Context(), placement, client, nodes, nil, nil)
		want := []ServerlessCapacityZone{{Zone: zone, Available: false}}
		if err != nil || !slices.Equal(got, want) || len(client.Actions()) != 0 {
			t.Fatalf("sizeGB=%d got=%v err=%v actions=%d", sizeGB, got, err, len(client.Actions()))
		}
	}
}
