package tkeapply

import (
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

func openSandboxFixture() OpenSandboxPodSpec {
	return OpenSandboxPodSpec{
		AccountID:   "acct-1",
		WorkspaceID: "ws-alpha",
		SessionID:   "sess-01",
		Namespace:   "opl-ws-alpha",
		Image:       "registry.example/opl/opensandbox@sha256:" + strings.Repeat("b", 64),
		Placement: Placement{
			CPUType:              "amd",
			AvailabilityZones:    []string{"na-siliconvalley-1"},
			NetworkIsolationMode: "pod_security_group",
			PodSecurityGroupIDs:  []string{"sg-ws-alpha"},
		},
		NetworkEgress:           "none",
		CPUMillicores:           1000,
		MemoryMiB:               1024,
		ScratchLimitMiB:         256,
		ExpiresAt:               time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC),
		ParentPodSelectorLabels: map[string]string{"oplcloud.cn/workspace-id": "ws-alpha"},
	}
}

func TestBuildOpenSandboxPodSpecHardened(t *testing.T) {
	spec := openSandboxFixture()
	pod, err := BuildOpenSandboxPodSpec(spec)
	if err != nil {
		t.Fatalf("BuildOpenSandboxPodSpec failed: %v", err)
	}
	if pod.Namespace != spec.Namespace {
		t.Fatalf("namespace mismatch: got %q want %q", pod.Namespace, spec.Namespace)
	}
	if pod.Labels[OpenSandboxLabel] != "true" ||
		pod.Labels[OpenSandboxWorkspaceIDLabel] != "ws-alpha" ||
		pod.Labels[OpenSandboxSessionIDLabel] != "sess-01" ||
		pod.Labels[OpenSandboxExpiresAtLabel] == "" {
		t.Fatalf("missing required labels: %+v", pod.Labels)
	}
	if pod.Annotations["eks.tke.cloud.tencent.com/security-group-id"] != "sg-ws-alpha" ||
		pod.Annotations["eks.tke.cloud.tencent.com/cpu-type"] != "amd" {
		t.Fatalf("expected SuperNodeAnnotations to be reused: %+v", pod.Annotations)
	}
	if pod.Spec.HostNetwork || pod.Spec.HostPID || pod.Spec.HostIPC {
		t.Fatal("host namespaces must be disabled")
	}
	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Fatal("automountServiceAccountToken must be false")
	}
	if pod.Spec.NodeSelector["node.kubernetes.io/instance-type"] != "eklet" {
		t.Fatalf("expected eklet nodeSelector, got %+v", pod.Spec.NodeSelector)
	}
	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("expected 1 container, got %d", len(pod.Spec.Containers))
	}
	sc := pod.Spec.Containers[0].SecurityContext
	if sc == nil || sc.Privileged == nil || *sc.Privileged {
		t.Fatal("privileged must be explicitly false")
	}
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Fatal("allowPrivilegeEscalation must be explicitly false")
	}
	if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
		t.Fatal("readOnlyRootFilesystem must be true")
	}
	if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.RunAsUser == nil || *sc.RunAsUser != OpenSandboxNonRootUID {
		t.Fatalf("non-root UID mismatch: %+v", sc)
	}
	if sc.Capabilities == nil || !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) {
		t.Fatalf("expected capabilities.drop=[ALL], got %+v", sc.Capabilities)
	}
	if len(pod.Spec.Volumes) != 1 || pod.Spec.Volumes[0].EmptyDir == nil || pod.Spec.Volumes[0].EmptyDir.SizeLimit == nil {
		t.Fatalf("expected single bounded emptyDir scratch volume, got %+v", pod.Spec.Volumes)
	}
	if pod.Spec.Volumes[0].HostPath != nil {
		t.Fatal("hostPath volumes forbidden")
	}
}

func TestBuildOpenSandboxNetworkPolicyIsolation(t *testing.T) {
	t.Run("egress_none", func(t *testing.T) {
		pol, err := BuildOpenSandboxNetworkPolicy(openSandboxFixture())
		if err != nil {
			t.Fatal(err)
		}
		if pol.Namespace != "opl-ws-alpha" {
			t.Fatalf("wrong namespace: %s", pol.Namespace)
		}
		if !slices.Equal(pol.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}) {
			t.Fatalf("unexpected policyTypes: %+v", pol.Spec.PolicyTypes)
		}
		if len(pol.Spec.Egress) != 0 {
			t.Fatalf("expected zero egress rules for none, got %+v", pol.Spec.Egress)
		}
		if len(pol.Spec.Ingress) != 1 || len(pol.Spec.Ingress[0].From) != 1 || pol.Spec.Ingress[0].From[0].PodSelector.MatchLabels["oplcloud.cn/workspace-id"] != "ws-alpha" {
			t.Fatalf("unexpected ingress selector: %+v", pol.Spec.Ingress)
		}
	})

	t.Run("gateway_only", func(t *testing.T) {
		spec := openSandboxFixture()
		spec.NetworkEgress = "gateway_only"
		spec.GatewayAllowlistCIDRs = []string{"198.51.100.10/32"}
		spec.GatewayPort = 8443
		pol, err := BuildOpenSandboxNetworkPolicy(spec)
		if err != nil {
			t.Fatal(err)
		}
		if len(pol.Spec.Egress) != 1 || len(pol.Spec.Egress[0].To) != 1 || pol.Spec.Egress[0].To[0].IPBlock.CIDR != "198.51.100.10/32" {
			t.Fatalf("unexpected gateway egress rule: %+v", pol.Spec.Egress)
		}
		if pol.Spec.Egress[0].Ports[0].Port.IntVal != 8443 {
			t.Fatalf("unexpected gateway port: %+v", pol.Spec.Egress[0].Ports)
		}
	})
}

func TestOpenSandboxValidationRejectsUnsafeSpecs(t *testing.T) {
	cases := map[string]func(*OpenSandboxPodSpec){
		"tagged_image": func(s *OpenSandboxPodSpec) { s.Image = "registry.example/opl/opensandbox:latest" },
		"wildcard_cidr": func(s *OpenSandboxPodSpec) {
			s.NetworkEgress = "gateway_only"
			s.GatewayAllowlistCIDRs = []string{"0.0.0.0/0"}
		},
		"missing_gateway_cidr": func(s *OpenSandboxPodSpec) {
			s.NetworkEgress = "gateway_only"
			s.GatewayAllowlistCIDRs = nil
		},
		"cidr_with_none": func(s *OpenSandboxPodSpec) {
			s.NetworkEgress = "none"
			s.GatewayAllowlistCIDRs = []string{"198.51.100.10/32"}
		},
		"missing_expiry": func(s *OpenSandboxPodSpec) { s.ExpiresAt = time.Time{} },
		"bad_namespace":  func(s *OpenSandboxPodSpec) { s.Namespace = "ws/invalid" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			spec := openSandboxFixture()
			mutate(&spec)
			if _, err := BuildOpenSandboxPodSpec(spec); err == nil {
				t.Fatalf("expected error for %s", name)
			}
			if _, err := BuildOpenSandboxNetworkPolicy(spec); err == nil {
				t.Fatalf("expected network policy error for %s", name)
			}
		})
	}
}
