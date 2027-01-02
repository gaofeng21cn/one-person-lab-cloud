package fabric

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"opl-cloud/services/internal/tkeapply"
)

func sandboxReq(wsID, ns, sessID, execID string) OpenSandboxLaunchRequest {
	return OpenSandboxLaunchRequest{
		AccountID:                  "acct-1",
		WorkspaceID:                wsID,
		SessionID:                  sessID,
		ExecutionID:                execID,
		Namespace:                  ns,
		ExpectedWorkspaceNamespace: ns,
		Image:                      "registry.example/opl/opensandbox@sha256:" + strings.Repeat("c", 64),
		Placement: tkeapply.Placement{
			CPUType:              "amd",
			NetworkIsolationMode: "pod_security_group",
			PodSecurityGroupIDs:  []string{"sg-" + wsID},
		},
		NetworkEgress:           "none",
		CPUMillicores:           1000,
		MemoryMB:                512,
		ScratchLimitMB:          256,
		IdleTTL:                 2 * time.Minute,
		MaxLifetime:             10 * time.Minute,
		ParentPodSelectorLabels: map[string]string{"oplcloud.cn/workspace-id": wsID},
	}
}

func TestOpenSandboxFabricLifecycleAndIdempotency(t *testing.T) {
	ctx := t.Context()
	client := fake.NewSimpleClientset()
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	var recorded []SandboxExecutionUsage
	mgr := NewOpenSandboxFabricManager(client, func(wsID string) string { return "opl-" + wsID }, func(_ context.Context, u SandboxExecutionUsage) error {
		recorded = append(recorded, u)
		return nil
	})
	mgr.clock = func() time.Time { return now }

	req := sandboxReq("ws-a", "opl-ws-a", "sess-1", "exec-1")
	h1, err := mgr.LaunchSandboxPod(ctx, req)
	if err != nil {
		t.Fatalf("LaunchSandboxPod failed: %v", err)
	}
	// Duplicate ExecutionID for same Workspace is idempotent and creates no second Pod.
	h2, err := mgr.LaunchSandboxPod(ctx, req)
	if err != nil || h2.PodName != h1.PodName {
		t.Fatalf("expected idempotent launch handle, got %+v err=%v", h2, err)
	}
	pods, _ := client.CoreV1().Pods("opl-ws-a").List(ctx, metav1.ListOptions{})
	if len(pods.Items) != 1 {
		t.Fatalf("expected 1 pod, got %d", len(pods.Items))
	}
	if err := assertPodHardened(&pods.Items[0]); err != nil {
		t.Fatalf("pod failed hardening check: %v", err)
	}

	now = now.Add(12500 * time.Millisecond)
	u1, err := mgr.DestroySandboxPod(ctx, "acct-1", "ws-a", "sess-1")
	if err != nil {
		t.Fatalf("DestroySandboxPod failed: %v", err)
	}
	if u1.BilledSeconds != 13 || u1.ExecutionID != "exec-1" || u1.SandboxPodName != h1.PodName {
		t.Fatalf("unexpected usage: %+v", u1)
	}
	// Second destroy returns identical usage with zero duplicate sink emission.
	u2, err := mgr.DestroySandboxPod(ctx, "acct-1", "ws-a", "sess-1")
	if err != nil || u2.BilledSeconds != u1.BilledSeconds || len(recorded) != 1 {
		t.Fatalf("expected idempotent destroy usage, got %+v recorded=%d err=%v", u2, len(recorded), err)
	}
	podsAfter, _ := client.CoreV1().Pods("opl-ws-a").List(ctx, metav1.ListOptions{})
	polsAfter, _ := client.NetworkingV1().NetworkPolicies("opl-ws-a").List(ctx, metav1.ListOptions{})
	if len(podsAfter.Items) != 0 || len(polsAfter.Items) != 0 {
		t.Fatalf("expected zero leftover pods/policies, got pods=%d pols=%d", len(podsAfter.Items), len(polsAfter.Items))
	}
}

func TestOpenSandboxFabricIsolationAndAdversarialGuards(t *testing.T) {
	ctx := t.Context()
	client := fake.NewSimpleClientset()
	mgr := NewOpenSandboxFabricManager(client, func(wsID string) string { return "opl-" + wsID }, nil)

	// Same-Namespace guard blocks cross-namespace placement.
	crossNS := sandboxReq("ws-a", "opl-ws-b", "sess-1", "exec-xns")
	if _, err := mgr.LaunchSandboxPod(ctx, crossNS); !errors.Is(err, ErrOpenSandboxCrossNamespace) {
		t.Fatalf("expected ErrOpenSandboxCrossNamespace, got %v", err)
	}

	// Launch ws-a cleanly.
	if _, err := mgr.LaunchSandboxPod(ctx, sandboxReq("ws-a", "opl-ws-a", "sess-a", "exec-shared")); err != nil {
		t.Fatal(err)
	}
	// Cross-Workspace reuse of ExecutionID is blocked.
	if _, err := mgr.LaunchSandboxPod(ctx, sandboxReq("ws-b", "opl-ws-b", "sess-b", "exec-shared")); !errors.Is(err, ErrOpenSandboxCrossWorkspace) {
		t.Fatalf("expected ErrOpenSandboxCrossWorkspace on execution collision, got %v", err)
	}
	// Cross-Workspace touch & destroy are blocked.
	if err := mgr.TouchSandbox("ws-b", "sess-a"); err == nil {
		t.Fatal("cross-workspace touch should fail")
	}
	if _, err := mgr.DestroySandboxPod(ctx, "acct-2", "ws-a", "sess-a"); !errors.Is(err, ErrOpenSandboxCrossWorkspace) {
		t.Fatalf("cross-account destroy should fail with ErrOpenSandboxCrossWorkspace, got %v", err)
	}
}

func TestOpenSandboxFabricSweepIdleStoppedAndOrphans(t *testing.T) {
	ctx := t.Context()
	client := fake.NewSimpleClientset()
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	mgr := NewOpenSandboxFabricManager(client, nil, nil)
	mgr.clock = func() time.Time { return now }

	if _, err := mgr.LaunchSandboxPod(ctx, sandboxReq("ws-a", "opl-ws-a", "sess-idle", "exec-idle")); err != nil {
		t.Fatal(err)
	}
	// Inject an untracked orphan Pod and dangling NetworkPolicy.
	_, _ = client.CoreV1().Pods("opl-ws-a").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "opl-sbx-orphan",
			Namespace: "opl-ws-a",
			Labels: map[string]string{
				tkeapply.OpenSandboxLabel:            "true",
				tkeapply.OpenSandboxWorkspaceIDLabel: "ws-a",
				tkeapply.OpenSandboxSessionIDLabel:   "sess-orphan",
			},
		},
	}, metav1.CreateOptions{})
	_, _ = client.NetworkingV1().NetworkPolicies("opl-ws-a").Create(ctx, &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "opl-sbx-dangling-np",
			Namespace: "opl-ws-a",
			Labels: map[string]string{
				tkeapply.OpenSandboxLabel:            "true",
				tkeapply.OpenSandboxWorkspaceIDLabel: "ws-a",
			},
		},
	}, metav1.CreateOptions{})

	// Advance past idle TTL (2m).
	now = now.Add(3 * time.Minute)
	reaped, err := mgr.SweepIdleAndOrphanSandboxes(ctx, "opl-ws-a", "ws-a", false, now)
	if err != nil {
		t.Fatalf("SweepIdleAndOrphanSandboxes failed: %v", err)
	}
	if len(reaped) != 2 {
		t.Fatalf("expected 2 reaped sandboxes (idle + orphan), got %d: %+v", len(reaped), reaped)
	}
	pods, _ := client.CoreV1().Pods("opl-ws-a").List(ctx, metav1.ListOptions{})
	pols, _ := client.NetworkingV1().NetworkPolicies("opl-ws-a").List(ctx, metav1.ListOptions{})
	if len(pods.Items) != 0 || len(pols.Items) != 0 {
		t.Fatalf("expected zero orphan pods/policies, got pods=%d pols=%d", len(pods.Items), len(pols.Items))
	}

	// Verify workspaceStopped=true sweeps even freshly launched active sandboxes immediately.
	if _, err := mgr.LaunchSandboxPod(ctx, sandboxReq("ws-a", "opl-ws-a", "sess-stop", "exec-stop")); err != nil {
		t.Fatal(err)
	}
	reapedStop, err := mgr.SweepIdleAndOrphanSandboxes(ctx, "opl-ws-a", "ws-a", true, now)
	if err != nil || len(reapedStop) != 1 || reapedStop[0].ExecutionID != "exec-stop" {
		t.Fatalf("expected stopped workspace sweep to reap exec-stop, got %+v err=%v", reapedStop, err)
	}
}
