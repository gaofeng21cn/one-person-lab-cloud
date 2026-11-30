package tkeapply

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const buildKitEIPFixture = `{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR","InternetMaxBandwidthOut":50}`

func buildKitFixture() EphemeralBuildKitSpec {
	return EphemeralBuildKitSpec{
		KubeconfigRef: "/fixtures/kubeconfig", Namespace: "build",
		Image: "registry.example/opl/buildkit@sha256:" + strings.Repeat("a", 64), ImagePullSecretName: "pull",
		NetworkIsolationMode: "pod_security_group", PodSecurityGroupIDs: []string{"sg-build"},
		Zones: []string{"na-siliconvalley-1"}, EgressEIPAttributes: buildKitEIPFixture,
		BackendSelectorLabels: map[string]string{"app": "opl-cloud-backend"},
		RegistryEgressCIDRs:   []string{"10.20.0.32/32"},
	}
}

func TestEphemeralBuildKitConfig(t *testing.T) {
	spec := buildKitFixture()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseEphemeralBuildKitSpec(string(raw))
	if err != nil || got.CPUType != "amd" || got.CPUMillicores != 2000 || got.MemoryMiB != 4096 || got.EgressEIPAttributes != buildKitEIPFixture {
		t.Fatalf("parsed spec %+v, error %v", got, err)
	}
	for name, mutate := range map[string]func(*EphemeralBuildKitSpec){
		"kubeconfig":       func(s *EphemeralBuildKitSpec) { s.KubeconfigRef = "" },
		"namespace":        func(s *EphemeralBuildKitSpec) { s.Namespace = "ns/sub" },
		"mutable image":    func(s *EphemeralBuildKitSpec) { s.Image = "registry.example/opl/buildkit:latest" },
		"digest":           func(s *EphemeralBuildKitSpec) { s.Image = strings.Replace(s.Image, "sha256:", "sha512:", 1) },
		"mode":             func(s *EphemeralBuildKitSpec) { s.NetworkIsolationMode = "none" },
		"groups":           func(s *EphemeralBuildKitSpec) { s.PodSecurityGroupIDs = nil },
		"backend":          func(s *EphemeralBuildKitSpec) { s.BackendSelectorLabels = nil },
		"egress allowlist": func(s *EphemeralBuildKitSpec) { s.EgressEIPAttributes = `{"eip-claim-delete-policy":"Never"}` },
		"registry CIDR":    func(s *EphemeralBuildKitSpec) { s.RegistryEgressCIDRs = []string{"0.0.0.0/0"} },
	} {
		t.Run(name, func(t *testing.T) {
			spec := buildKitFixture()
			mutate(&spec)
			raw, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseEphemeralBuildKitSpec(string(raw)); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestEphemeralBuildKitLifecycle(t *testing.T) {
	for _, rootless := range []bool{false, true} {
		name := "privileged"
		if rootless {
			name = "rootless"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			spec := buildKitFixture()
			if rootless {
				spec.Privileged = new(false)
				spec.EgressEIPAttributes = ""
			}
			client := fake.NewSimpleClientset()
			phaseBuildKit(client, corev1.PodRunning)
			dials := 0
			endpoint, cleanup, err := startEphemeralBuildKit(ctx, client, spec, "build/job", func(_ context.Context, network, address string) (net.Conn, error) {
				dials++
				if network != "tcp" || address != "192.0.2.10:1234" {
					t.Fatalf("dial %s %s", network, address)
				}
				if dials == 1 {
					return nil, errors.New("not listening yet")
				}
				local, remote := net.Pipe()
				_ = remote.Close()
				return local, nil
			}, time.Millisecond)
			if err != nil || endpoint != "tcp://192.0.2.10:1234" || dials != 2 {
				t.Fatalf("endpoint=%q dials=%d err=%v", endpoint, dials, err)
			}
			actions := client.Actions()
			if !actions[0].Matches("create", "networkpolicies") || !actions[1].Matches("create", "pods") {
				t.Fatalf("resource creation order: %v", actions)
			}
			pod := actions[1].(ktesting.CreateAction).GetObject().(*corev1.Pod)
			policy := actions[0].(ktesting.CreateAction).GetObject().(*networkingv1.NetworkPolicy)
			if !regexp.MustCompile(`^opl-buildkit-[a-f0-9]{16}$`).MatchString(pod.Name) || pod.Name != policy.Name ||
				pod.Labels[ephemeralBuildKitLabel] != "true" || pod.Labels[buildJobIDLabel] != k8sCostLabelValue("build/job") ||
				!reflect.DeepEqual(policy.Spec.PodSelector.MatchLabels, pod.Labels) {
				t.Fatalf("invalid Pod/policy binding: %v %v", pod.ObjectMeta, policy.Spec.PodSelector)
			}
			container := pod.Spec.Containers[0]
			if pod.Spec.RestartPolicy != corev1.RestartPolicyNever || *pod.Spec.AutomountServiceAccountToken ||
				pod.Spec.NodeSelector["node.kubernetes.io/instance-type"] != "eklet" || len(pod.Spec.Tolerations) != 1 ||
				pod.Spec.ImagePullSecrets[0].Name != spec.ImagePullSecretName || container.Image != spec.Image ||
				container.Resources.Requests.Cpu().MilliValue() != 2000 || container.Resources.Limits.Memory().Value() != 4096<<20 {
				t.Fatalf("invalid Pod spec: %#v", pod.Spec)
			}
			const prefix = "eks.tke.cloud.tencent.com/"
			if _, exists := pod.Annotations[prefix+"eip-claim-delete-policy"]; exists {
				t.Fatal("EIP retention policy present")
			}
			if value, exists := pod.Annotations[prefix+"eip-attributes"]; value != spec.EgressEIPAttributes || exists == rootless {
				t.Fatalf("EIP annotation = %q, exists = %v", value, exists)
			}
			if rootless {
				if container.SecurityContext.Privileged != nil || *container.SecurityContext.RunAsUser != 1000 ||
					!slices.Contains(container.Args, "--oci-worker-no-process-sandbox") || len(container.VolumeMounts) != 1 {
					t.Fatalf("rootless configuration: %#v", container.SecurityContext)
				}
			} else if !*container.SecurityContext.Privileged || slices.Contains(container.Args, "--oci-worker-no-process-sandbox") {
				t.Fatal("default BuildKit must request privileged mode")
			}
			ingress := policy.Spec.Ingress[0]
			egress := policy.Spec.Egress
			if len(ingress.From) != 1 || !reflect.DeepEqual(ingress.From[0].PodSelector.MatchLabels, spec.BackendSelectorLabels) ||
				ingress.Ports[0].Port.IntValue() != 1234 || *ingress.Ports[0].Protocol != corev1.ProtocolTCP ||
				len(egress) != 2 || egress[0].To[0].PodSelector.MatchLabels["k8s-app"] != "kube-dns" ||
				egress[0].Ports[0].Port.IntValue() != 53 || egress[1].Ports[0].Port.IntValue() != 443 ||
				!slices.Contains(egress[1].To[0].IPBlock.Except, "10.0.0.0/8") || egress[1].To[2].IPBlock.CIDR != "10.20.0.32/32" {
				t.Fatalf("invalid network admission: %+v", policy.Spec)
			}
			cancel()
			if err := cleanup(ctx); err != nil {
				t.Fatal(err)
			}
			if err := cleanup(ctx); err != nil {
				t.Fatalf("cleanup replay: %v", err)
			}
			requireBuildKitCounts(t, client, 0, 0)
		})
	}
}

func TestEphemeralBuildKitRollsBackFailedStarts(t *testing.T) {
	for _, failure := range []string{"policy creation response lost", "pod creation response lost", "failed pod", "succeeded pod", "canceled while waiting"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := fake.NewSimpleClientset()
			switch failure {
			case "policy creation response lost", "pod creation response lost":
				resource := "pods"
				if failure == "policy creation response lost" {
					resource = "networkpolicies"
				}
				client.PrependReactor("create", resource, func(action ktesting.Action) (bool, runtime.Object, error) {
					object := action.(ktesting.CreateAction).GetObject()
					if err := client.Tracker().Create(action.GetResource(), object, action.GetNamespace()); err != nil {
						t.Fatal(err)
					}
					return true, nil, errors.New("creation response lost")
				})
			case "failed pod":
				phaseBuildKit(client, corev1.PodFailed)
			case "succeeded pod":
				phaseBuildKit(client, corev1.PodSucceeded)
			case "canceled while waiting":
				client.PrependReactor("get", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
					cancel()
					return false, nil, nil
				})
			}
			ep, cleanup, err := startEphemeralBuildKit(ctx, client, buildKitFixture(), "job", nil, time.Millisecond)
			if err == nil || cleanup != nil || ep != "" {
				t.Fatalf("expected provisioning failure, got endpoint=%q cleanup=%v error=%v", ep, cleanup != nil, err)
			}
			requireBuildKitCounts(t, client, 0, 0)
		})
	}
}

func TestSweepStaleEphemeralBuildKit(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	meta := func(name string, age time.Duration, marked bool) metav1.ObjectMeta {
		m := metav1.ObjectMeta{Name: name, Namespace: "build", CreationTimestamp: metav1.NewTime(now.Add(-age))}
		if marked {
			m.Labels = map[string]string{ephemeralBuildKitLabel: "true", buildJobIDLabel: name, buildKitInstanceLabel: name}
		}
		return m
	}
	stale := meta("stale", time.Hour, true)
	fresh := meta("fresh", time.Minute, true)
	unrelated := meta("unrelated", time.Hour, false)
	orphan := meta("orphan", time.Hour, true)
	client := fake.NewSimpleClientset(
		&corev1.Pod{ObjectMeta: stale}, &networkingv1.NetworkPolicy{ObjectMeta: stale},
		&corev1.Pod{ObjectMeta: fresh}, &networkingv1.NetworkPolicy{ObjectMeta: fresh},
		&corev1.Pod{ObjectMeta: unrelated}, &networkingv1.NetworkPolicy{ObjectMeta: unrelated},
		&networkingv1.NetworkPolicy{ObjectMeta: orphan},
	)
	if err := SweepStaleEphemeralBuildKit(ctx, client, "build", 45*time.Minute); err != nil {
		t.Fatal(err)
	}
	requireBuildKitCounts(t, client, 2, 2)
	for _, name := range []string{"fresh", "unrelated"} {
		if _, err := client.CoreV1().Pods("build").Get(ctx, name, metav1.GetOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, err := client.NetworkingV1().NetworkPolicies("build").Get(ctx, name, metav1.GetOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

func phaseBuildKit(client *fake.Clientset, phase corev1.PodPhase) {
	client.PrependReactor("create", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
		pod := action.(ktesting.CreateAction).GetObject().(*corev1.Pod)
		pod.Status = corev1.PodStatus{Phase: phase, PodIP: "192.0.2.10",
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}
		return false, nil, nil
	})
}

func requireBuildKitCounts(t *testing.T, client *fake.Clientset, podCount, policyCount int) {
	t.Helper()
	pods, podErr := client.CoreV1().Pods("build").List(t.Context(), metav1.ListOptions{})
	policies, policyErr := client.NetworkingV1().NetworkPolicies("build").List(t.Context(), metav1.ListOptions{})
	if podErr != nil || policyErr != nil || len(pods.Items) != podCount || len(policies.Items) != policyCount {
		t.Fatalf("remaining pods=%v policy=%v errors=%v/%v", pods, policies, podErr, policyErr)
	}
}
