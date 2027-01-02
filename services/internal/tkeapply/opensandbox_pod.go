package tkeapply

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/distribution/reference"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// OpenSandboxLabel marks Pods and NetworkPolicies managed by the OpenSandbox sidecar adapter.
	OpenSandboxLabel = "oplcloud.cn/opensandbox-sandbox"
	// OpenSandboxAccountIDLabel binds the sandbox resource to one Cloud Account.
	OpenSandboxAccountIDLabel = "oplcloud.cn/account-id"
	// OpenSandboxWorkspaceIDLabel binds the sandbox resource to one Workspace.
	OpenSandboxWorkspaceIDLabel = "oplcloud.cn/workspace-id"
	// OpenSandboxSessionIDLabel identifies one sandbox session inside a Workspace.
	OpenSandboxSessionIDLabel = "oplcloud.cn/opensandbox-session-id"
	// OpenSandboxExpiresAtLabel records the Unix expiration timestamp for orphan sweeps.
	OpenSandboxExpiresAtLabel = "oplcloud.cn/expires-at"
	// OpenSandboxInstanceLabel uniquely names the Pod/NetworkPolicy pair.
	OpenSandboxInstanceLabel = "app.kubernetes.io/instance"

	// OpenSandboxContainerName is the sole container name in an OpenSandbox Pod.
	OpenSandboxContainerName = "opensandbox"
	// OpenSandboxPort is the internal HTTP/RPC port exposed only to the parent Workspace Pod.
	OpenSandboxPort = 8080
	// OpenSandboxNonRootUID is the unprivileged UID/GID/FSGroup enforced on every sandbox Pod.
	OpenSandboxNonRootUID = int64(65532)
	// OpenSandboxScratchMountPath is the bounded emptyDir scratch directory.
	OpenSandboxScratchMountPath = "/tmp"

	defaultOpenSandboxCPU       = int32(1000)
	maxOpenSandboxCPU           = int32(16000)
	defaultOpenSandboxMemoryMiB = int32(512)
	minOpenSandboxMemoryMiB     = int32(64)
	maxOpenSandboxMemoryMiB     = int32(16384)
	defaultOpenSandboxScratch   = int32(512)
	maxOpenSandboxScratch       = int32(8192)
	defaultOpenSandboxPort      = int32(443)
)

// OpenSandboxPodSpec describes one same-Namespace eklet Super Node OpenSandbox sidecar Pod.
type OpenSandboxPodSpec struct {
	AccountID                 string
	WorkspaceID               string
	SessionID                 string
	Namespace                 string
	Image                     string
	ImagePullSecretName       string
	Placement                 Placement
	NetworkEgress             string
	GatewayAllowlistCIDRs     []string
	GatewayPort               int32
	CPUMillicores             int32
	MemoryMiB                 int32
	ScratchLimitMiB           int32
	ExpiresAt                 time.Time
	ParentPodSelectorLabels   map[string]string
	Command                   []string
	Args                      []string
}

// OpenSandboxPodName derives a deterministic DNS-1123 name unique to (workspaceID, sessionID).
func OpenSandboxPodName(workspaceID, sessionID string) string {
	sum := sha256.Sum256([]byte(workspaceID + "\x00" + sessionID))
	return fmt.Sprintf("opl-sbx-%x", sum[:8])
}

func normalizeOpenSandboxPodSpec(spec OpenSandboxPodSpec) (OpenSandboxPodSpec, error) {
	spec.AccountID = strings.TrimSpace(spec.AccountID)
	spec.WorkspaceID = strings.TrimSpace(spec.WorkspaceID)
	spec.SessionID = strings.TrimSpace(spec.SessionID)
	spec.Namespace = strings.TrimSpace(spec.Namespace)
	spec.Image = strings.TrimSpace(spec.Image)
	spec.NetworkEgress = strings.TrimSpace(spec.NetworkEgress)

	if spec.AccountID == "" || spec.WorkspaceID == "" || spec.SessionID == "" {
		return spec, errors.New("opensandbox requires accountId, workspaceId, and sessionId")
	}
	if len(validation.IsDNS1123Label(spec.Namespace)) != 0 {
		return spec, errors.New("opensandbox requires a valid DNS-1123 namespace")
	}
	ref, err := reference.Parse(spec.Image)
	pinned, ok := ref.(reference.Canonical)
	_, tagged := ref.(reference.Tagged)
	if err != nil || !ok || tagged || pinned.Digest().Algorithm().String() != "sha256" {
		return spec, errors.New("opensandbox image must be repository@sha256:<digest>")
	}
	if spec.ImagePullSecretName != "" && len(validation.IsDNS1123Subdomain(spec.ImagePullSecretName)) != 0 {
		return spec, errors.New("invalid opensandbox imagePullSecretName")
	}
	if spec.CPUMillicores == 0 {
		spec.CPUMillicores = defaultOpenSandboxCPU
	}
	if spec.CPUMillicores < 100 || spec.CPUMillicores > maxOpenSandboxCPU {
		return spec, errors.New("opensandbox cpuMillicores must be within [100, 16000]")
	}
	if spec.MemoryMiB == 0 {
		spec.MemoryMiB = defaultOpenSandboxMemoryMiB
	}
	if spec.MemoryMiB < minOpenSandboxMemoryMiB || spec.MemoryMiB > maxOpenSandboxMemoryMiB {
		return spec, errors.New("opensandbox memoryMiB must be within [64, 16384]")
	}
	if spec.ScratchLimitMiB == 0 {
		spec.ScratchLimitMiB = defaultOpenSandboxScratch
	}
	if spec.ScratchLimitMiB < 16 || spec.ScratchLimitMiB > maxOpenSandboxScratch {
		return spec, errors.New("opensandbox scratchLimitMiB must be within [16, 8192]")
	}
	if spec.ExpiresAt.IsZero() {
		return spec, errors.New("opensandbox requires an explicit expiresAt timestamp")
	}
	switch spec.NetworkEgress {
	case "none":
		if len(spec.GatewayAllowlistCIDRs) > 0 {
			return spec, errors.New("opensandbox networkEgress=none forbids gatewayAllowlistCIDRs")
		}
	case "gateway_only":
		if len(spec.GatewayAllowlistCIDRs) == 0 {
			return spec, errors.New("opensandbox networkEgress=gateway_only requires gatewayAllowlistCIDRs")
		}
		if spec.GatewayPort == 0 {
			spec.GatewayPort = defaultOpenSandboxPort
		}
		if spec.GatewayPort < 1 || spec.GatewayPort > 65535 {
			return spec, errors.New("opensandbox gatewayPort must be within [1, 65535]")
		}
		for _, cidr := range spec.GatewayAllowlistCIDRs {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
			if err != nil || prefix.Bits() == 0 || prefix != prefix.Masked() {
				return spec, fmt.Errorf("invalid opensandbox gateway CIDR %q", cidr)
			}
		}
	default:
		return spec, errors.New("opensandbox networkEgress must be none or gateway_only")
	}
	if len(spec.Placement.PodSecurityGroupIDs) > 0 && spec.Placement.NetworkIsolationMode == "" {
		spec.Placement.NetworkIsolationMode = "pod_security_group"
	}
	if spec.Placement.NetworkIsolationMode == "pod_security_group" && len(spec.Placement.PodSecurityGroupIDs) == 0 {
		return spec, errors.New("opensandbox pod_security_group mode requires podSecurityGroupIds")
	}
	seenSG := map[string]bool{}
	for _, sg := range spec.Placement.PodSecurityGroupIDs {
		if seenSG[sg] || len(validation.IsDNS1123Label(sg)) != 0 {
			return spec, errors.New("invalid or duplicate opensandbox security group id")
		}
		seenSG[sg] = true
	}
	for k, v := range spec.ParentPodSelectorLabels {
		if len(validation.IsQualifiedName(k)) != 0 || len(validation.IsValidLabelValue(v)) != 0 {
			return spec, errors.New("invalid opensandbox parentPodSelectorLabels entry")
		}
	}
	spec.Placement.EgressEIPAttributes, err = NormalizeEgressEIPAttributes(spec.Placement.EgressEIPAttributes)
	if err != nil {
		return spec, err
	}
	return spec, nil
}

func openSandboxObjectMeta(spec OpenSandboxPodSpec) metav1.ObjectMeta {
	name := OpenSandboxPodName(spec.WorkspaceID, spec.SessionID)
	return metav1.ObjectMeta{
		Name:      name,
		Namespace: spec.Namespace,
		Labels: map[string]string{
			OpenSandboxLabel:            "true",
			OpenSandboxAccountIDLabel:   k8sCostLabelValue(spec.AccountID),
			OpenSandboxWorkspaceIDLabel: k8sCostLabelValue(spec.WorkspaceID),
			OpenSandboxSessionIDLabel:   k8sCostLabelValue(spec.SessionID),
			OpenSandboxExpiresAtLabel:   strconv.FormatInt(spec.ExpiresAt.UTC().Unix(), 10),
			OpenSandboxInstanceLabel:    name,
		},
	}
}

// BuildOpenSandboxPodSpec renders a hardened, non-privileged, non-root, read-only-rootfs
// eklet Super Node Pod inside the Workspace's Kubernetes Namespace.
// It never mounts docker.sock, never enables privileged mode, and never uses hostNetwork.
func BuildOpenSandboxPodSpec(spec OpenSandboxPodSpec) (*corev1.Pod, error) {
	normalized, err := normalizeOpenSandboxPodSpec(spec)
	if err != nil {
		return nil, err
	}
	meta := openSandboxObjectMeta(normalized)
	meta.Annotations = SuperNodeAnnotations(normalized.Placement)

	cpuQty := *resource.NewMilliQuantity(int64(normalized.CPUMillicores), resource.DecimalSI)
	memQty := *resource.NewQuantity(int64(normalized.MemoryMiB)<<20, resource.BinarySI)
	scratchLimit := *resource.NewQuantity(int64(normalized.ScratchLimitMiB)<<20, resource.BinarySI)

	resources := corev1.ResourceList{
		corev1.ResourceCPU:    cpuQty,
		corev1.ResourceMemory: memQty,
	}

	nodeSelector := map[string]string{
		"node.kubernetes.io/instance-type": "eklet",
	}
	if strings.EqualFold(normalized.Placement.CPUType, "amd") {
		nodeSelector[corev1.LabelArchStable] = "amd64"
	}

	activeDeadline := max(int64(1), int64(time.Until(normalized.ExpiresAt).Seconds()))
	if activeDeadline < 60 {
		// Keep a positive deadline when the caller supplies a synthetic near-term clock.
		activeDeadline = 60
	}

	runAsUser := OpenSandboxNonRootUID
	runAsGroup := OpenSandboxNonRootUID
	fsGroup := OpenSandboxNonRootUID
	priv := false
	allowPrivEsc := false
	readOnlyRoot := true
	nonRoot := true
	automountSA := false
	terminationGrace := int64(5)

	container := corev1.Container{
		Name:      OpenSandboxContainerName,
		Image:     normalized.Image,
		Command:   normalized.Command,
		Args:      normalized.Args,
		Ports:     []corev1.ContainerPort{{Name: "sandbox", ContainerPort: OpenSandboxPort, Protocol: corev1.ProtocolTCP}},
		Resources: corev1.ResourceRequirements{Requests: resources, Limits: resources},
		SecurityContext: &corev1.SecurityContext{
			Privileged:               &priv,
			AllowPrivilegeEscalation: &allowPrivEsc,
			ReadOnlyRootFilesystem:   &readOnlyRoot,
			RunAsNonRoot:             &nonRoot,
			RunAsUser:                &runAsUser,
			RunAsGroup:               &runAsGroup,
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		VolumeMounts: []corev1.VolumeMount{{
			Name:      "scratch",
			MountPath: OpenSandboxScratchMountPath,
		}},
	}

	pod := &corev1.Pod{
		ObjectMeta: meta,
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  &automountSA,
			HostNetwork:                   false,
			HostPID:                       false,
			HostIPC:                       false,
			ActiveDeadlineSeconds:         &activeDeadline,
			TerminationGracePeriodSeconds: &terminationGrace,
			NodeSelector:                  nodeSelector,
			Tolerations: []corev1.Toleration{{
				Key:      "eks.tke.cloud.tencent.com/eklet",
				Operator: corev1.TolerationOpExists,
				Effect:   corev1.TaintEffectNoSchedule,
			}},
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   &nonRoot,
				RunAsUser:      &runAsUser,
				RunAsGroup:     &runAsGroup,
				FSGroup:        &fsGroup,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Volumes: []corev1.Volume{{
				Name: "scratch",
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &scratchLimit},
				},
			}},
			Containers: []corev1.Container{container},
		},
	}
	if normalized.ImagePullSecretName != "" {
		pod.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: normalized.ImagePullSecretName}}
	}
	return pod, nil
}

// BuildOpenSandboxNetworkPolicy renders a fail-closed NetworkPolicy / eNP descriptor
// matching one OpenSandbox Pod in the same Workspace Namespace.
// Egress is either completely denied ("none") or restricted strictly to GatewayAllowlistCIDRs.
func BuildOpenSandboxNetworkPolicy(spec OpenSandboxPodSpec) (*networkingv1.NetworkPolicy, error) {
	normalized, err := normalizeOpenSandboxPodSpec(spec)
	if err != nil {
		return nil, err
	}
	meta := openSandboxObjectMeta(normalized)
	tcp := corev1.ProtocolTCP
	sbxPort := intstr.FromInt32(OpenSandboxPort)

	ingress := []networkingv1.NetworkPolicyIngressRule{}
	if len(normalized.ParentPodSelectorLabels) > 0 {
		ingress = append(ingress, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{{
				PodSelector: &metav1.LabelSelector{MatchLabels: normalized.ParentPodSelectorLabels},
			}},
			Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &sbxPort}},
		})
	}

	egress := []networkingv1.NetworkPolicyEgressRule{}
	if normalized.NetworkEgress == "gateway_only" {
		gwPort := intstr.FromInt32(normalized.GatewayPort)
		peers := make([]networkingv1.NetworkPolicyPeer, 0, len(normalized.GatewayAllowlistCIDRs))
		for _, cidr := range normalized.GatewayAllowlistCIDRs {
			peers = append(peers, networkingv1.NetworkPolicyPeer{
				IPBlock: &networkingv1.IPBlock{CIDR: strings.TrimSpace(cidr)},
			})
		}
		egress = append(egress, networkingv1.NetworkPolicyEgressRule{
			To:    peers,
			Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &gwPort}},
		})
	}

	return &networkingv1.NetworkPolicy{
		ObjectMeta: meta,
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{
					OpenSandboxLabel:            meta.Labels[OpenSandboxLabel],
					OpenSandboxWorkspaceIDLabel: meta.Labels[OpenSandboxWorkspaceIDLabel],
					OpenSandboxSessionIDLabel:   meta.Labels[OpenSandboxSessionIDLabel],
					OpenSandboxInstanceLabel:    meta.Labels[OpenSandboxInstanceLabel],
				},
			},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Ingress: ingress,
			Egress:  egress,
		},
	}, nil
}
