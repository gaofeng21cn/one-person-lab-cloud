package fabric

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
