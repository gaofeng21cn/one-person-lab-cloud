package tkeapply

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/distribution/reference"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

const (
	ephemeralBuildKitLabel = "oplcloud.cn/ephemeral-buildkit"
	buildJobIDLabel        = "oplcloud.cn/build-job-id"
	buildKitInstanceLabel  = "app.kubernetes.io/instance"
	buildKitPort           = 1234
	buildKitCleanupTimeout = 30 * time.Second
)

type EphemeralBuildKitSpec struct {
	KubeconfigRef         string            `json:"kubeconfigRef"`
	Namespace             string            `json:"namespace"`
	Image                 string            `json:"image"`
	ImagePullSecretName   string            `json:"imagePullSecretName,omitempty"`
	CPUType               string            `json:"cpuType,omitempty"`
	CPUMillicores         int32             `json:"cpuMillicores,omitempty"`
	MemoryMiB             int32             `json:"memoryMiB,omitempty"`
	Zones                 []string          `json:"zones,omitempty"`
	NetworkIsolationMode  string            `json:"networkIsolationMode"`
	PodSecurityGroupIDs   []string          `json:"podSecurityGroupIds,omitempty"`
	EgressEIPAttributes   string            `json:"egressEipAttributes,omitempty"`
	BackendSelectorLabels map[string]string `json:"backendSelectorLabels"`
	RegistryEgressCIDRs   []string          `json:"registryEgressCidrs,omitempty"`
	Privileged            *bool             `json:"privileged,omitempty"`
}

func parseEphemeralBuildKitSpec(raw string) (EphemeralBuildKitSpec, error) {
	var spec EphemeralBuildKitSpec
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !json.Valid([]byte(raw)) || decoder.Decode(&spec) != nil {
		return spec, errors.New("invalid ephemeral BuildKit configuration JSON")
	}
	err := spec.normalize()
	return spec, err
}

func (spec *EphemeralBuildKitSpec) normalize() error {
	if strings.TrimSpace(spec.KubeconfigRef) == "" || len(validation.IsDNS1123Label(spec.Namespace)) != 0 {
		return errors.New("ephemeral BuildKit requires a kubeconfigRef and valid namespace")
	}
	image, err := reference.Parse(spec.Image)
	pinned, ok := image.(reference.Canonical)
	_, tagged := image.(reference.Tagged)
	if err != nil || !ok || tagged || pinned.Digest().Algorithm().String() != "sha256" {
		return errors.New("ephemeral BuildKit image must be repository@sha256:<digest>")
	}
	if spec.ImagePullSecretName != "" && len(validation.IsDNS1123Subdomain(spec.ImagePullSecretName)) != 0 {
		return errors.New("invalid ephemeral BuildKit imagePullSecretName")
	}
	if spec.CPUType == "" {
		spec.CPUType = "amd"
	}
	if spec.CPUMillicores == 0 {
		spec.CPUMillicores = 2000
	}
	if spec.MemoryMiB == 0 {
		spec.MemoryMiB = 4096
	}
	if !strings.EqualFold(spec.CPUType, "amd") || spec.CPUMillicores < 0 || spec.MemoryMiB < 0 {
		return errors.New("ephemeral BuildKit requires AMD and positive compute limits")
	}
	spec.CPUType = "amd"
	switch spec.NetworkIsolationMode {
	case "enp":
	case "pod_security_group":
		if len(spec.PodSecurityGroupIDs) == 0 {
			return errors.New("ephemeral BuildKit pod_security_group mode requires podSecurityGroupIds")
		}
	default:
		return errors.New("ephemeral BuildKit networkIsolationMode must be enp or pod_security_group")
	}
	for _, values := range [][]string{spec.Zones, spec.PodSecurityGroupIDs} {
		seen := map[string]bool{}
		for _, value := range values {
			if seen[value] || len(validation.IsDNS1123Label(value)) != 0 {
				return errors.New("invalid or duplicate ephemeral BuildKit zone or security group")
			}
			seen[value] = true
		}
	}
	if len(spec.BackendSelectorLabels) == 0 {
		return errors.New("ephemeral BuildKit requires backendSelectorLabels")
	}
	for key, value := range spec.BackendSelectorLabels {
		if len(validation.IsQualifiedName(key)) != 0 || len(validation.IsValidLabelValue(value)) != 0 {
			return errors.New("invalid ephemeral BuildKit backend selector label")
		}
	}
	for _, cidr := range spec.RegistryEgressCIDRs {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil || prefix.Bits() == 0 || prefix != prefix.Masked() {
			return errors.New("invalid ephemeral BuildKit registry egress CIDR")
		}
	}
	spec.EgressEIPAttributes, err = NormalizeEgressEIPAttributes(spec.EgressEIPAttributes)
	return err
}

// EphemeralBuildKit binds the Build owner to one installation namespace.
type EphemeralBuildKit struct {
	client kubernetes.Interface
	spec   EphemeralBuildKitSpec
}

func NewEphemeralBuildKit(raw string) (*EphemeralBuildKit, error) {
	spec, err := parseEphemeralBuildKitSpec(raw)
	if err != nil {
		return nil, err
	}
	client, err := NewKubernetesClient(spec.KubeconfigRef)
	if err != nil {
		return nil, errors.New("ephemeral BuildKit kubeconfig is unavailable or invalid")
	}
	return &EphemeralBuildKit{client: client, spec: spec}, nil
}

func (b *EphemeralBuildKit) Start(ctx context.Context, jobID string) (string, func(context.Context) error, error) {
	return StartEphemeralBuildKit(ctx, b.client, b.spec, jobID)
}

func (b *EphemeralBuildKit) Sweep(ctx context.Context, maxAge time.Duration) error {
	return SweepStaleEphemeralBuildKit(ctx, b.client, b.spec.Namespace, maxAge)
}

func StartEphemeralBuildKit(ctx context.Context, client kubernetes.Interface, spec EphemeralBuildKitSpec, jobID string) (string, func(context.Context) error, error) {
	dialer := &net.Dialer{Timeout: time.Second}
	return startEphemeralBuildKit(ctx, client, spec, jobID, dialer.DialContext, time.Second)
}

func startEphemeralBuildKit(ctx context.Context, client kubernetes.Interface, spec EphemeralBuildKitSpec, jobID string, dial func(context.Context, string, string) (net.Conn, error), interval time.Duration) (string, func(context.Context) error, error) {
	if err := spec.normalize(); err != nil {
		return "", nil, err
	}
	if jobID == "" {
		return "", nil, errors.New("ephemeral BuildKit requires a job ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// A fresh name per attempt avoids adopting or deleting a concurrent builder.
	hash := sha256.Sum256([]byte(jobID + ":" + rand.Text()))
	name := fmt.Sprintf("opl-buildkit-%x", hash[:8])
	meta := metav1.ObjectMeta{Name: name, Namespace: spec.Namespace, Labels: map[string]string{
		ephemeralBuildKitLabel: "true", buildJobIDLabel: k8sCostLabelValue(jobID), buildKitInstanceLabel: name,
	}}
	pods := client.CoreV1().Pods(spec.Namespace)
	policies := client.NetworkingV1().NetworkPolicies(spec.Namespace)
	cleanup := func(ctx context.Context) error {
		return cleanupEphemeralBuildKit(ctx, client, meta, true)
	}
	if _, err := policies.Create(ctx, buildKitNetworkPolicy(meta, spec), metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			err = errors.Join(err, cleanupEphemeralBuildKit(ctx, client, meta, false))
		}
		return "", nil, fmt.Errorf("create ephemeral BuildKit network policy: %w", err)
	}
	if _, err := pods.Create(ctx, buildKitPod(meta, spec), metav1.CreateOptions{}); err != nil {
		return "", nil, errors.Join(fmt.Errorf("create ephemeral BuildKit Pod: %w", err), cleanup(ctx))
	}
	var address string
	err := wait.PollUntilContextCancel(ctx, interval, true, func(ctx context.Context) (bool, error) {
		pod, err := pods.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		if pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			return false, fmt.Errorf("ephemeral BuildKit Pod terminated in phase %s", pod.Status.Phase)
		}
		if pod.Status.Phase != corev1.PodRunning || net.ParseIP(pod.Status.PodIP) == nil {
			return false, nil
		}
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
				address = net.JoinHostPort(pod.Status.PodIP, "1234")
				conn, err := dial(ctx, "tcp", address)
				if err != nil {
					return false, nil
				}
				_ = conn.Close()
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return "", nil, errors.Join(fmt.Errorf("wait for ephemeral BuildKit: %w", err), cleanup(ctx))
	}
	return "tcp://" + address, cleanup, nil
}

func buildKitPod(meta metav1.ObjectMeta, spec EphemeralBuildKitSpec) *corev1.Pod {
	meta.Annotations = SuperNodeAnnotations(Placement{
		CPUType: spec.CPUType, AvailabilityZones: spec.Zones, NetworkIsolationMode: spec.NetworkIsolationMode,
		PodSecurityGroupIDs: spec.PodSecurityGroupIDs, EgressEIPAttributes: spec.EgressEIPAttributes,
	})
	resources := corev1.ResourceList{
		corev1.ResourceCPU:    *resource.NewMilliQuantity(int64(spec.CPUMillicores), resource.DecimalSI),
		corev1.ResourceMemory: *resource.NewQuantity(int64(spec.MemoryMiB)<<20, resource.BinarySI),
	}
	port := intstr.FromInt32(buildKitPort)
	container := corev1.Container{
		Name: "buildkitd", Image: spec.Image,
		Args:      []string{"--addr", "tcp://0.0.0.0:1234"},
		Resources: corev1.ResourceRequirements{Requests: resources, Limits: resources},
		Ports:     []corev1.ContainerPort{{Name: "buildkit", ContainerPort: buildKitPort}},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: port}},
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: meta,
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  new(false),
			ActiveDeadlineSeconds:         new(int64((40 * time.Minute) / time.Second)),
			TerminationGracePeriodSeconds: new(int64(5)),
			NodeSelector:                  map[string]string{"node.kubernetes.io/instance-type": "eklet", corev1.LabelArchStable: "amd64"},
			Tolerations:                   []corev1.Toleration{{Key: "eks.tke.cloud.tencent.com/eklet", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}},
		},
	}
	if spec.ImagePullSecretName != "" {
		pod.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: spec.ImagePullSecretName}}
	}
	if spec.Privileged == nil || *spec.Privileged {
		container.SecurityContext = &corev1.SecurityContext{Privileged: new(true)}
	} else {
		container.Args = append(container.Args, "--oci-worker-no-process-sandbox")
		container.SecurityContext = &corev1.SecurityContext{
			RunAsNonRoot: new(true), RunAsUser: new(int64(1000)), RunAsGroup: new(int64(1000)),
			SeccompProfile:  &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined},
			AppArmorProfile: &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined},
		}
		pod.Spec.SecurityContext = &corev1.PodSecurityContext{FSGroup: new(int64(1000))}
		pod.Spec.Volumes = []corev1.Volume{{Name: "buildkit-state", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
		container.VolumeMounts = []corev1.VolumeMount{{Name: "buildkit-state", MountPath: "/home/user/.local/share/buildkit"}}
	}
	pod.Spec.Containers = []corev1.Container{container}
	return pod
}

func buildKitNetworkPolicy(meta metav1.ObjectMeta, spec EphemeralBuildKitSpec) *networkingv1.NetworkPolicy {
	tcp, udp := corev1.ProtocolTCP, corev1.ProtocolUDP
	port, dns, https := intstr.FromInt32(buildKitPort), intstr.FromInt32(53), intstr.FromInt32(443)
	registryPeers := []networkingv1.NetworkPolicyPeer{
		{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: workspacePrivateIPv4}},
		{IPBlock: &networkingv1.IPBlock{CIDR: "::/0", Except: workspacePrivateIPv6}},
	}
	for _, cidr := range spec.RegistryEgressCIDRs {
		registryPeers = append(registryPeers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
	}
	return &networkingv1.NetworkPolicy{
		ObjectMeta: meta,
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: meta.Labels},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From:  []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: spec.BackendSelectorLabels}}},
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}},
			}},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}},
						PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
					}},
					Ports: []networkingv1.NetworkPolicyPort{{Protocol: &udp, Port: &dns}, {Protocol: &tcp, Port: &dns}},
				},
				{To: registryPeers, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &https}}},
			},
		},
	}
}

func cleanupEphemeralBuildKit(ctx context.Context, client kubernetes.Interface, meta metav1.ObjectMeta, podMayExist bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildKitCleanupTimeout)
	defer cancel()
	if podMayExist {
		pods := client.CoreV1().Pods(meta.Namespace)
		if err := deleteBuildKitResource(ctx, pods, meta); err != nil {
			// Keep ingress isolation until the Pod is confirmed absent.
			return fmt.Errorf("ephemeral BuildKit Pod cleanup: %w", err)
		}
	}
	policies := client.NetworkingV1().NetworkPolicies(meta.Namespace)
	// Pod and policy have distinct Kubernetes UIDs.
	if podMayExist {
		meta.UID = ""
	}
	if err := deleteBuildKitResource(ctx, policies, meta); err != nil {
		return fmt.Errorf("ephemeral BuildKit network policy cleanup: %w", err)
	}
	return nil
}

type buildKitResources[T metav1.Object] interface {
	Get(context.Context, string, metav1.GetOptions) (T, error)
	Delete(context.Context, string, metav1.DeleteOptions) error
}

func deleteBuildKitResource[T metav1.Object](ctx context.Context, resources buildKitResources[T], meta metav1.ObjectMeta) error {
	current, err := resources.Get(ctx, meta.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.GetLabels()[ephemeralBuildKitLabel] != "true" ||
		current.GetLabels()[buildJobIDLabel] != meta.Labels[buildJobIDLabel] ||
		current.GetLabels()[buildKitInstanceLabel] != meta.Name || (meta.UID != "" && current.GetUID() != meta.UID) {
		return errors.New("resource ownership changed")
	}
	uid := current.GetUID()
	err = resources.Delete(ctx, meta.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil && !apierrors.IsTimeout(err) && !apierrors.IsServerTimeout(err) {
		return err
	}
	return wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		_, err := resources.Get(ctx, meta.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
}

// SweepStaleEphemeralBuildKit reaps expired runs and policies left by a stopped owner.
func SweepStaleEphemeralBuildKit(ctx context.Context, client kubernetes.Interface, namespace string, maxAge time.Duration) error {
	if maxAge <= 0 || len(validation.IsDNS1123Label(namespace)) != 0 {
		return errors.New("ephemeral BuildKit sweep requires a valid namespace and positive max age")
	}
	cutoff := time.Now().Add(-maxAge)
	options := metav1.ListOptions{LabelSelector: labels.Set{ephemeralBuildKitLabel: "true"}.String()}
	pods := client.CoreV1().Pods(namespace)
	podList, err := pods.List(ctx, options)
	if err != nil {
		return err
	}
	policies := client.NetworkingV1().NetworkPolicies(namespace)
	policyList, err := policies.List(ctx, options)
	if err != nil {
		return err
	}
	var cleanupErr error
	for _, pod := range podList.Items {
		if ctx.Err() != nil {
			return errors.Join(cleanupErr, ctx.Err())
		}
		if pod.CreationTimestamp.IsZero() || !pod.CreationTimestamp.Time.Before(cutoff) {
			continue
		}
		cleanupErr = errors.Join(cleanupErr, cleanupEphemeralBuildKit(ctx, client, pod.ObjectMeta, true))
	}
	for _, policy := range policyList.Items {
		if ctx.Err() != nil {
			return errors.Join(cleanupErr, ctx.Err())
		}
		if policy.CreationTimestamp.IsZero() || !policy.CreationTimestamp.Time.Before(cutoff) {
			continue
		}
		// Read the Pod again before removing the policy, including Pods omitted by
		// the label filter, and leave its ingress isolation in place if present.
		_, err := pods.Get(ctx, policy.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			cleanupErr = errors.Join(cleanupErr, cleanupEphemeralBuildKit(ctx, client, policy.ObjectMeta, false))
		} else {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	return cleanupErr
}
