package fabric

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	"opl-cloud/services/internal/tkeapply"
)

var (
	// ErrOpenSandboxCrossNamespace rejects launching a sandbox outside its Workspace Namespace.
	ErrOpenSandboxCrossNamespace = errors.New("opensandbox namespace must match workspace namespace")
	// ErrOpenSandboxCrossWorkspace rejects cross-Workspace session, execution, or destroy access.
	ErrOpenSandboxCrossWorkspace = errors.New("opensandbox session or execution belongs to another workspace")
	// ErrOpenSandboxInvalidInput rejects malformed sandbox launch or destroy requests.
	ErrOpenSandboxInvalidInput = errors.New("invalid opensandbox request")
	// ErrOpenSandboxSecurityViolation rejects any sandbox spec violating zero-DinD/non-root invariants.
	ErrOpenSandboxSecurityViolation = errors.New("opensandbox pod spec violates security invariants")
)

const (
	defaultOpenSandboxIdleTTL     = 5 * time.Minute
	defaultOpenSandboxMaxLifetime = 30 * time.Minute
)

// SandboxExecutionUsage is the deterministic metering record emitted for one sandbox run.
// Billing attaches strictly to the owning Workspace/Account without a second billing system.
type SandboxExecutionUsage struct {
	ExecutionID    string    `json:"executionId"`
	AccountID      string    `json:"accountId"`
	WorkspaceID    string    `json:"workspaceId"`
	SessionID      string    `json:"sessionId"`
	SandboxPodName string    `json:"sandboxPodName"`
	Namespace      string    `json:"namespace"`
	StartedAt      time.Time `json:"startedAt"`
	EndedAt        time.Time `json:"endedAt"`
	BilledSeconds  int64     `json:"billedSeconds"`
	MemoryMB       int32     `json:"memoryMb"`
	NetworkEgress  string    `json:"networkEgress"`
}

// OpenSandboxLaunchRequest describes one request to launch a sidecar OpenSandbox Pod.
type OpenSandboxLaunchRequest struct {
	AccountID                  string
	WorkspaceID                string
	SessionID                  string
	ExecutionID                string
	Namespace                  string
	ExpectedWorkspaceNamespace string
	Image                      string
	ImagePullSecretName        string
	Placement                  tkeapply.Placement
	NetworkEgress              string
	GatewayAllowlistCIDRs      []string
	GatewayPort                int32
	CPUMillicores              int32
	MemoryMB                   int32
	ScratchLimitMB             int32
	IdleTTL                    time.Duration
	MaxLifetime                time.Duration
	ParentPodSelectorLabels    map[string]string
	Command                    []string
	Args                       []string
}

// OpenSandboxHandle tracks an active sandbox Pod and NetworkPolicy pair.
type OpenSandboxHandle struct {
	SessionID         string
	ExecutionID       string
	AccountID         string
	WorkspaceID       string
	Namespace         string
	PodName           string
	NetworkPolicyName string
	StartedAt         time.Time
	LastActiveAt      time.Time
	ExpiresAt         time.Time
	IdleTTL           time.Duration
	MemoryMB          int32
	NetworkEgress     string
}

// OpenSandboxUsageSink optionally persists deterministic usage records (e.g. to Ledger).
type OpenSandboxUsageSink func(ctx context.Context, usage SandboxExecutionUsage) error

// OpenSandboxFabricManager manages same-Namespace eklet Super Node OpenSandbox Pods.
type OpenSandboxFabricManager struct {
	client                kubernetes.Interface
	clock                 func() time.Time
	namespaceForWorkspace func(workspaceID string) string
	onUsage               OpenSandboxUsageSink

	mu         sync.Mutex
	active     map[string]OpenSandboxHandle     // key: workspaceID + "\x00" + sessionID
	executions map[string]string                // executionID -> workspaceID + "\x00" + sessionID
	usageByID  map[string]SandboxExecutionUsage // executionID -> immutable usage
}

// NewOpenSandboxFabricManager creates an adapter backed by the provided Kubernetes client.
func NewOpenSandboxFabricManager(client kubernetes.Interface, namespaceForWorkspace func(workspaceID string) string, onUsage OpenSandboxUsageSink) *OpenSandboxFabricManager {
	return &OpenSandboxFabricManager{
		client:                client,
		clock:                 func() time.Time { return time.Now().UTC() },
		namespaceForWorkspace: namespaceForWorkspace,
		onUsage:               onUsage,
		active:                map[string]OpenSandboxHandle{},
		executions:            map[string]string{},
		usageByID:             map[string]SandboxExecutionUsage{},
	}
}

func sandboxSessionKey(workspaceID, sessionID string) string {
	return workspaceID + "\x00" + sessionID
}

func validateSameNamespace(req OpenSandboxLaunchRequest, resolver func(string) string) error {
	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		return ErrOpenSandboxInvalidInput
	}
	if expected := strings.TrimSpace(req.ExpectedWorkspaceNamespace); expected != "" && ns != expected {
		return ErrOpenSandboxCrossNamespace
	}
	if resolver != nil {
		if expected := strings.TrimSpace(resolver(req.WorkspaceID)); expected != "" && ns != expected {
			return ErrOpenSandboxCrossNamespace
		}
	}
	return nil
}

func assertPodHardened(pod *corev1.Pod) error {
	if pod == nil {
		return ErrOpenSandboxSecurityViolation
	}
	if pod.Spec.HostNetwork || pod.Spec.HostPID || pod.Spec.HostIPC {
		return ErrOpenSandboxSecurityViolation
	}
	for _, vol := range pod.Spec.Volumes {
		if vol.HostPath != nil {
			return ErrOpenSandboxSecurityViolation
		}
	}
	for _, c := range pod.Spec.Containers {
		sc := c.SecurityContext
		if sc == nil || sc.Privileged == nil || *sc.Privileged ||
			sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
			sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
			sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
			return ErrOpenSandboxSecurityViolation
		}
		for _, vm := range c.VolumeMounts {
			if strings.Contains(vm.MountPath, "docker.sock") {
				return ErrOpenSandboxSecurityViolation
			}
		}
	}
	return nil
}

func computeBilledSeconds(startedAt, endedAt time.Time) int64 {
	if endedAt.Before(startedAt) {
		return 1
	}
	seconds := math.Ceil(endedAt.Sub(startedAt).Seconds())
	if seconds < 1 {
		return 1
	}
	return int64(seconds)
}

// LaunchSandboxPod creates a NetworkPolicy and non-privileged OpenSandbox Pod inside the Workspace Namespace.
func (m *OpenSandboxFabricManager) LaunchSandboxPod(ctx context.Context, req OpenSandboxLaunchRequest) (OpenSandboxHandle, error) {
	if m == nil || m.client == nil {
		return OpenSandboxHandle{}, ErrOpenSandboxInvalidInput
	}
	req.AccountID = strings.TrimSpace(req.AccountID)
	req.WorkspaceID = strings.TrimSpace(req.WorkspaceID)
	req.SessionID = strings.TrimSpace(req.SessionID)
	req.ExecutionID = strings.TrimSpace(req.ExecutionID)
	req.Namespace = strings.TrimSpace(req.Namespace)
	if req.AccountID == "" || req.WorkspaceID == "" || req.SessionID == "" || req.ExecutionID == "" {
		return OpenSandboxHandle{}, ErrOpenSandboxInvalidInput
	}
	if err := validateSameNamespace(req, m.namespaceForWorkspace); err != nil {
		return OpenSandboxHandle{}, err
	}
	idleTTL := req.IdleTTL
	if idleTTL <= 0 {
		idleTTL = defaultOpenSandboxIdleTTL
	}
	maxLife := req.MaxLifetime
	if maxLife <= 0 {
		maxLife = defaultOpenSandboxMaxLifetime
	}
	if idleTTL > maxLife {
		idleTTL = maxLife
	}

	key := sandboxSessionKey(req.WorkspaceID, req.SessionID)
	m.mu.Lock()
	if priorUsage, done := m.usageByID[req.ExecutionID]; done {
		m.mu.Unlock()
		if priorUsage.WorkspaceID != req.WorkspaceID || priorUsage.AccountID != req.AccountID {
			return OpenSandboxHandle{}, ErrOpenSandboxCrossWorkspace
		}
		return OpenSandboxHandle{}, fmt.Errorf("opensandbox execution %q already finalized", req.ExecutionID)
	}
	if existingKey, exists := m.executions[req.ExecutionID]; exists {
		existing := m.active[existingKey]
		m.mu.Unlock()
		if existing.WorkspaceID != req.WorkspaceID || existing.AccountID != req.AccountID {
			return OpenSandboxHandle{}, ErrOpenSandboxCrossWorkspace
		}
		return existing, nil
	}
	if existing, exists := m.active[key]; exists {
		m.mu.Unlock()
		if existing.AccountID != req.AccountID {
			return OpenSandboxHandle{}, ErrOpenSandboxCrossWorkspace
		}
		return OpenSandboxHandle{}, fmt.Errorf("opensandbox session %q already active", req.SessionID)
	}
	m.mu.Unlock()

	now := m.clock().UTC()
	expiresAt := now.Add(maxLife)
	podSpec := tkeapply.OpenSandboxPodSpec{
		AccountID:               req.AccountID,
		WorkspaceID:             req.WorkspaceID,
		SessionID:               req.SessionID,
		Namespace:               req.Namespace,
		Image:                   req.Image,
		ImagePullSecretName:     req.ImagePullSecretName,
		Placement:               req.Placement,
		NetworkEgress:           req.NetworkEgress,
		GatewayAllowlistCIDRs:   req.GatewayAllowlistCIDRs,
		GatewayPort:             req.GatewayPort,
		CPUMillicores:           req.CPUMillicores,
		MemoryMiB:               req.MemoryMB,
		ScratchLimitMiB:         req.ScratchLimitMB,
		ExpiresAt:               expiresAt,
		ParentPodSelectorLabels: req.ParentPodSelectorLabels,
		Command:                 req.Command,
		Args:                    req.Args,
	}

	policy, err := tkeapply.BuildOpenSandboxNetworkPolicy(podSpec)
	if err != nil {
		return OpenSandboxHandle{}, err
	}
	pod, err := tkeapply.BuildOpenSandboxPodSpec(podSpec)
	if err != nil {
		return OpenSandboxHandle{}, err
	}
	if err := assertPodHardened(pod); err != nil {
		return OpenSandboxHandle{}, err
	}

	policies := m.client.NetworkingV1().NetworkPolicies(req.Namespace)
	if _, err := policies.Create(ctx, policy, metav1.CreateOptions{}); err != nil {
		return OpenSandboxHandle{}, fmt.Errorf("create opensandbox network policy: %w", err)
	}
	pods := m.client.CoreV1().Pods(req.Namespace)
	if _, err := pods.Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		_ = policies.Delete(context.WithoutCancel(ctx), policy.Name, metav1.DeleteOptions{})
		return OpenSandboxHandle{}, fmt.Errorf("create opensandbox pod: %w", err)
	}

	memoryMB := req.MemoryMB
	if memoryMB == 0 {
		memoryMB = 512
	}
	handle := OpenSandboxHandle{
		SessionID:         req.SessionID,
		ExecutionID:       req.ExecutionID,
		AccountID:         req.AccountID,
		WorkspaceID:       req.WorkspaceID,
		Namespace:         req.Namespace,
		PodName:           pod.Name,
		NetworkPolicyName: policy.Name,
		StartedAt:         now,
		LastActiveAt:      now,
		ExpiresAt:         expiresAt,
		IdleTTL:           idleTTL,
		MemoryMB:          memoryMB,
		NetworkEgress:     req.NetworkEgress,
	}
	m.mu.Lock()
	m.active[key] = handle
	m.executions[req.ExecutionID] = key
	m.mu.Unlock()
	return handle, nil
}

// TouchSandbox refreshes the idle TTL timestamp for an active sandbox owned by workspaceID.
func (m *OpenSandboxFabricManager) TouchSandbox(workspaceID, sessionID string) error {
	now := m.clock().UTC()
	key := sandboxSessionKey(workspaceID, sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.active[key]
	if !ok {
		return fmt.Errorf("opensandbox session %q not found", sessionID)
	}
	if h.WorkspaceID != workspaceID {
		return ErrOpenSandboxCrossWorkspace
	}
	h.LastActiveAt = now
	m.active[key] = h
	return nil
}

func (m *OpenSandboxFabricManager) deletePodAndPolicy(ctx context.Context, namespace, podName, policyName string) error {
	pods := m.client.CoreV1().Pods(namespace)
	if err := pods.Delete(ctx, podName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete opensandbox pod %s: %w", podName, err)
	}
	// Keep network isolation in place until Pod deletion succeeded or returned NotFound.
	policies := m.client.NetworkingV1().NetworkPolicies(namespace)
	if err := policies.Delete(ctx, policyName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete opensandbox network policy %s: %w", policyName, err)
	}
	return nil
}

// DestroySandboxPod deletes the sandbox Pod and NetworkPolicy and emits deterministic usage.
// Repeating the call for the same finalized session/execution returns the exact same usage record.
func (m *OpenSandboxFabricManager) DestroySandboxPod(ctx context.Context, accountID, workspaceID, sessionID string) (SandboxExecutionUsage, error) {
	if accountID == "" || workspaceID == "" || sessionID == "" {
		return SandboxExecutionUsage{}, ErrOpenSandboxInvalidInput
	}
	key := sandboxSessionKey(workspaceID, sessionID)
	m.mu.Lock()
	handle, exists := m.active[key]
	if !exists {
		for _, usage := range m.usageByID {
			if usage.WorkspaceID == workspaceID && usage.SessionID == sessionID {
				if usage.AccountID != accountID {
					m.mu.Unlock()
					return SandboxExecutionUsage{}, ErrOpenSandboxCrossWorkspace
				}
				m.mu.Unlock()
				return usage, nil
			}
		}
		m.mu.Unlock()
		return SandboxExecutionUsage{}, fmt.Errorf("opensandbox session %q not found", sessionID)
	}
	if handle.AccountID != accountID || handle.WorkspaceID != workspaceID {
		m.mu.Unlock()
		return SandboxExecutionUsage{}, ErrOpenSandboxCrossWorkspace
	}
	m.mu.Unlock()

	if err := m.deletePodAndPolicy(ctx, handle.Namespace, handle.PodName, handle.NetworkPolicyName); err != nil {
		return SandboxExecutionUsage{}, err
	}

	endedAt := m.clock().UTC()
	usage := SandboxExecutionUsage{
		ExecutionID:    handle.ExecutionID,
		AccountID:      handle.AccountID,
		WorkspaceID:    handle.WorkspaceID,
		SessionID:      handle.SessionID,
		SandboxPodName: handle.PodName,
		Namespace:      handle.Namespace,
		StartedAt:      handle.StartedAt,
		EndedAt:        endedAt,
		BilledSeconds:  computeBilledSeconds(handle.StartedAt, endedAt),
		MemoryMB:       handle.MemoryMB,
		NetworkEgress:  handle.NetworkEgress,
	}
	if m.onUsage != nil {
		if err := m.onUsage(ctx, usage); err != nil {
			return SandboxExecutionUsage{}, err
		}
	}
	m.mu.Lock()
	delete(m.active, key)
	delete(m.executions, handle.ExecutionID)
	m.usageByID[handle.ExecutionID] = usage
	m.mu.Unlock()
	return usage, nil
}

// SweepIdleAndOrphanSandboxes reaps expired, idle, stopped-workspace, and orphan OpenSandbox Pods
// along with any dangling OpenSandbox NetworkPolicies inside one Namespace.
func (m *OpenSandboxFabricManager) SweepIdleAndOrphanSandboxes(ctx context.Context, namespace, workspaceID string, workspaceStopped bool, now time.Time) ([]SandboxExecutionUsage, error) {
	if strings.TrimSpace(namespace) == "" {
		return nil, ErrOpenSandboxInvalidInput
	}
	if now.IsZero() {
		now = m.clock().UTC()
	} else {
		now = now.UTC()
	}

	selectorMap := labels.Set{tkeapply.OpenSandboxLabel: "true"}
	if strings.TrimSpace(workspaceID) != "" {
		selectorMap[tkeapply.OpenSandboxWorkspaceIDLabel] = workspaceID
	}
	opts := metav1.ListOptions{LabelSelector: selectorMap.String()}

	pods := m.client.CoreV1().Pods(namespace)
	podList, err := pods.List(ctx, opts)
	if err != nil {
		return nil, err
	}
	policies := m.client.NetworkingV1().NetworkPolicies(namespace)
	policyList, err := policies.List(ctx, opts)
	if err != nil {
		return nil, err
	}

	var reaped []SandboxExecutionUsage
	var sweepErr error
	survivingPods := map[string]bool{}

	for _, pod := range podList.Items {
		wsLabel := pod.Labels[tkeapply.OpenSandboxWorkspaceIDLabel]
		sessLabel := pod.Labels[tkeapply.OpenSandboxSessionIDLabel]
		acctLabel := pod.Labels[tkeapply.OpenSandboxAccountIDLabel]
		key := sandboxSessionKey(wsLabel, sessLabel)

		m.mu.Lock()
		handle, tracked := m.active[key]
		m.mu.Unlock()

		reason := ""
		if workspaceStopped {
			reason = "workspace_stopped"
		} else if expRaw := pod.Labels[tkeapply.OpenSandboxExpiresAtLabel]; expRaw == "" {
			reason = "orphan_missing_expiry"
		} else if expUnix, parseErr := strconv.ParseInt(expRaw, 10, 64); parseErr != nil || !now.Before(time.Unix(expUnix, 0).UTC()) {
			reason = "expired"
		} else if tracked && !now.Before(handle.LastActiveAt.Add(handle.IdleTTL)) {
			reason = "idle_ttl"
		} else if !tracked {
			reason = "orphan_untracked"
		}

		if reason == "" {
			survivingPods[pod.Name] = true
			continue
		}

		if err := m.deletePodAndPolicy(ctx, namespace, pod.Name, pod.Name); err != nil {
			survivingPods[pod.Name] = true
			sweepErr = errors.Join(sweepErr, err)
			continue
		}

		if tracked {
			usage := SandboxExecutionUsage{
				ExecutionID:    handle.ExecutionID,
				AccountID:      handle.AccountID,
				WorkspaceID:    handle.WorkspaceID,
				SessionID:      handle.SessionID,
				SandboxPodName: handle.PodName,
				Namespace:      handle.Namespace,
				StartedAt:      handle.StartedAt,
				EndedAt:        now,
				BilledSeconds:  computeBilledSeconds(handle.StartedAt, now),
				MemoryMB:       handle.MemoryMB,
				NetworkEgress:  handle.NetworkEgress,
			}
			if m.onUsage != nil {
				if err := m.onUsage(ctx, usage); err != nil {
					sweepErr = errors.Join(sweepErr, err)
					continue
				}
			}
			m.mu.Lock()
			delete(m.active, key)
			delete(m.executions, handle.ExecutionID)
			m.usageByID[handle.ExecutionID] = usage
			m.mu.Unlock()
			reaped = append(reaped, usage)
		} else {
			started := pod.CreationTimestamp.Time.UTC()
			if started.IsZero() {
				started = now
			}
			usage := SandboxExecutionUsage{
				ExecutionID:    "orphan:" + pod.Name,
				AccountID:      acctLabel,
				WorkspaceID:    wsLabel,
				SessionID:      sessLabel,
				SandboxPodName: pod.Name,
				Namespace:      namespace,
				StartedAt:      started,
				EndedAt:        now,
				BilledSeconds:  computeBilledSeconds(started, now),
				NetworkEgress:  "unknown",
			}
			reaped = append(reaped, usage)
		}
	}

	for _, policy := range policyList.Items {
		if survivingPods[policy.Name] {
			continue
		}
		_, err := pods.Get(ctx, policy.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			if delErr := policies.Delete(ctx, policy.Name, metav1.DeleteOptions{}); delErr != nil && !apierrors.IsNotFound(delErr) {
				sweepErr = errors.Join(sweepErr, delErr)
			}
		} else if err != nil {
			sweepErr = errors.Join(sweepErr, err)
		}
	}

	return reaped, sweepErr
}
