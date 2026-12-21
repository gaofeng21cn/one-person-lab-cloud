package tkeapply

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	contracts "opl-cloud/packages/contracts/go"
	"opl-cloud/services/internal/protectedresource"
)

func TestServerlessDeploymentPreservesApplicationContract(t *testing.T) {
	for _, tt := range []struct {
		name        string
		cpu, memory int32
		gpu         string
		eip         string
		count       int32
	}{
		{name: "Air", cpu: 2000, memory: 4096},
		{name: "Pro", cpu: 8000, memory: 16384, eip: `{"InternetChargeType":"TRAFFIC_POSTPAID_BY_HOUR","InternetMaxBandwidthOut":50}`},
		{name: "A10", cpu: 12000, memory: 45056, gpu: "1*A10*GNV4", count: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := testInput(t)
			input.Revision.Credentials = []contracts.WorkspaceApplicationCredential{
				{Name: "admin", Kind: contracts.WorkspaceApplicationCredentialWorkspaceAdminPassword, Target: "/run/secrets/opl_webui_password", Username: "opl"},
				{Name: "session", Kind: contracts.WorkspaceApplicationCredentialWorkspaceSessionSecret, Target: "/run/secrets/webui_session_secret"},
				{Name: "gateway", Kind: contracts.WorkspaceApplicationCredentialGatewayKey, Target: "/run/secrets/gateway"},
			}
			input.SecretBindings = []contracts.WorkspaceApplicationRuntimeSecretBinding{
				{Name: "gateway", SecretRef: contracts.WorkspaceGatewaySecretRef(input.WorkspaceID), Version: "0123456789abcdef", Key: contracts.WorkspaceApplicationGatewayKeyField},
			}
			input.Revision.ConfigInputs = []contracts.WorkspaceApplicationConfigInput{{Name: "settings", Target: "/etc/app/settings.json"}}
			input.Configuration.Files = map[string]string{"settings": "{}"}
			input.Configuration.CredentialVersion = "fixture-v1"
			var err error
			input.ConfigurationDigest, err = contracts.WorkspaceApplicationConfigurationDigest(input.Configuration, input.SecretBindings, input.DataBindingID)
			if err != nil {
				t.Fatal(err)
			}
			placement := Placement{WorkspaceID: input.WorkspaceID, StoragePVCName: "pvc-1", ExecutionSubstrate: SuperNodeSubstrate,
				CPUType: "AMD", CPUMillicores: tt.cpu, MemoryMiB: tt.memory, GPUType: tt.gpu, GPUCount: tt.count, EgressEIPAttributes: tt.eip,
				AvailabilityZones: []string{"zone-a", "zone-b"}, NetworkIsolationMode: "pod_security_group", PodSecurityGroupIDs: []string{"sg-one", "sg-two"}}
			installation := testInstallation(map[string]string{"app": "serve"})
			main := contracts.WorkspaceApplicationRuntimeComponents(input.Revision)[0]
			manifest := BuildComponentDeployment(input, placement, installation, main, nil, placement.StoragePVCName)
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var deployment appsv1.Deployment
			if err = json.Unmarshal(data, &deployment); err != nil {
				t.Fatal(err)
			}
			pod := deployment.Spec.Template
			if _, ok := pod.Spec.NodeSelector["kubernetes.io/hostname"]; ok || pod.Spec.NodeSelector["node.kubernetes.io/instance-type"] != "eklet" ||
				len(pod.Spec.Tolerations) != 1 || pod.Spec.Tolerations[0] != (corev1.Toleration{Key: "eks.tke.cloud.tencent.com/eklet", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}) {
				t.Fatalf("node selector=%v tolerations=%v", pod.Spec.NodeSelector, pod.Spec.Tolerations)
			}
			const prefix = "eks.tke.cloud.tencent.com/"
			if eip, present := pod.Annotations[prefix+"eip-attributes"]; eip != tt.eip || present != (tt.eip != "") {
				t.Fatalf("EIP annotation = %q, present = %v", eip, present)
			}
				if pod.Annotations[prefix+"eks-id"] != "true" {
					t.Fatalf("Pod eks-id annotation = %q", pod.Annotations[prefix+"eks-id"])
				}
			if _, present := pod.Annotations[prefix+"eip-claim-delete-policy"]; present {
				t.Fatal("Pod must use automatic EIP reclamation")
			}
			if pod.Annotations[prefix+"cpu-type"] != "amd" || pod.Annotations[prefix+"zones"] != "zone-a,zone-b" ||
				pod.Annotations[prefix+"security-group-id"] != "sg-one,sg-two" || pod.Annotations[prefix+"gpu-type"] != tt.gpu ||
				(tt.count > 0 && pod.Annotations[prefix+"gpu-count"] != "1") {
				t.Fatalf("Pod annotations=%v", pod.Annotations)
			}
			app := pod.Spec.Containers[0]
			for _, resources := range []corev1.ResourceList{app.Resources.Requests, app.Resources.Limits} {
				cpu, memory, gpu := resources[corev1.ResourceCPU], resources[corev1.ResourceMemory], resources["nvidia.com/gpu"]
				if cpu.MilliValue() != int64(tt.cpu) || memory.Value() != int64(tt.memory)<<20 || gpu.Value() != int64(tt.count) {
					t.Fatalf("incorrect Super Node sizing: %v", resources)
				}
			}
			modes := map[string]int32{}
			for _, volume := range pod.Spec.Volumes {
				switch {
				case volume.Secret != nil:
					modes[volume.Name] = *volume.Secret.DefaultMode
				case volume.ConfigMap != nil:
					modes[volume.Name] = *volume.ConfigMap.DefaultMode
				}
			}
			mounts := map[string]corev1.VolumeMount{}
			for _, mount := range app.VolumeMounts {
				mounts[mount.MountPath] = mount
			}
			for path, mode := range map[string]int32{"/run/secrets/opl_webui_password": 0440, "/run/secrets/webui_session_secret": 0440, "/run/secrets/gateway": 0440, "/etc/app/settings.json": 0444} {
				mount := mounts[path]
				if mount.SubPath == "" || modes[mount.Name] != mode || !mount.ReadOnly {
					t.Fatalf("mount %s=%+v modes=%v", path, mount, modes)
				}
			}
			policy := BuildNetworkPolicy(input, installation, nil)
			service := BuildComponentService(input, placement, main, nil)
			if deployment.Annotations["oplcloud.cn/configuration-digest"] != input.ConfigurationDigest ||
				policy == nil || policy.Spec == nil || len(policy.Spec.Ingress) == 0 || service == nil ||
				service.Spec.Type == nil || *service.Spec.Type != corev1.ServiceTypeClusterIP {
				t.Fatal("configuration rollout, NetworkPolicy or ClusterIP Service missing")
			}
		})
	}
}

func TestServerlessExecutionConfirmsPodAbsenceAndKeepsLegacyPlacement(t *testing.T) {
	ctx := context.Background()
	input := testInput(t)
	cluster := newFakeCluster()
	cluster.storePVC(pvcObject())
	executor := testExecutor(cluster, testInstallation(map[string]string{"app": "serve"}))
	legacy := testPlacement()
	legacy.ExecutionSubstrate = "cvm_nodepool"
	main := contracts.WorkspaceApplicationRuntimeComponents(input.Revision)[0]
	cvm := BuildComponentDeployment(input, legacy, executor.Installation, main, nil, legacy.StoragePVCName).Spec.Template.Spec
	if cvm.NodeSelector["kubernetes.io/hostname"] != legacy.ComputeNodeName ||
		len(cvm.Tolerations) != 1 || *cvm.Tolerations[0].Key != "oplcloud.cn/package-id" {
		t.Fatalf("legacy placement drifted: %+v", cvm)
	}
	executor.Guard = protectedresource.Config{}
	super := Placement{WorkspaceID: input.WorkspaceID, StoragePVCName: "pvc-1", ExecutionSubstrate: SuperNodeSubstrate, CPUMillicores: 2000, MemoryMiB: 4096}
	invalid := super
	invalid.MemoryMiB = 0
	if _, err := executor.EnsureWorkspaceApplicationRuntime(ctx, input, invalid); !errors.Is(err, ErrPlacementUnconfirmed) {
		t.Fatalf("invalid placement error=%v", err)
	}
	if observed, err := executor.EnsureWorkspaceApplicationRuntime(ctx, input, super); err != nil || observed.Status != "ready" {
		t.Fatalf("Super Node runtime=%+v err=%v", observed, err)
	}
	if absent, err := executor.PodsAbsent(ctx, input.AccountID, input.WorkspaceID); err != nil || absent {
		t.Fatalf("running workload present=%v err=%v", !absent, err)
	}
	if absent, err := executor.StopWorkspacePods(ctx, input.AccountID, input.WorkspaceID); err != nil || !absent {
		t.Fatalf("pod absence=%v err=%v", absent, err)
	}
	if _, err := cluster.clientset.CoreV1().PersistentVolumeClaims(testNamespace).Get(ctx, "pvc-1", metav1.GetOptions{}); err != nil {
		t.Fatalf("Stop removed PVC: %v", err)
	}
}

func TestServerlessSizingClampsOverrides(t *testing.T) {
	got := superNodeResources(Placement{CPUMillicores: 2000, MemoryMiB: 4096}, contracts.WorkspaceApplicationCompute{
		CPURequestMilli: 9000, CPULimitMilli: 1000, MemoryRequestBytes: 1 << 30, MemoryLimitBytes: 9 << 30,
	})
	for _, pair := range []struct {
		actual resource.Quantity
		want   string
	}{
		{(*got.Requests)[corev1.ResourceCPU], "1"}, {(*got.Limits)[corev1.ResourceCPU], "1"},
		{(*got.Requests)[corev1.ResourceMemory], "1Gi"}, {(*got.Limits)[corev1.ResourceMemory], "4Gi"},
	} {
		want := resource.MustParse(pair.want)
		if pair.actual.Cmp(want) != 0 {
			t.Fatalf("quantity=%v want=%v", pair.actual, want)
		}
	}
}

func TestServerlessDependencyMicroTierOmitsAMDCpuType(t *testing.T) {
	for _, tt := range []struct {
		name    string
		compute contracts.WorkspaceApplicationCompute
		wantAMD bool
	}{
		{name: "250m 256MiB omits amd", compute: contracts.WorkspaceApplicationCompute{CPURequestMilli: 100, CPULimitMilli: 250, MemoryRequestBytes: 64 << 20, MemoryLimitBytes: 256 << 20}, wantAMD: false},
		{name: "250m 1GiB omits amd", compute: contracts.WorkspaceApplicationCompute{CPULimitMilli: 250, MemoryLimitBytes: 1 << 30}, wantAMD: false},
		{name: "500m 1GiB keeps amd", compute: contracts.WorkspaceApplicationCompute{CPULimitMilli: 500, MemoryLimitBytes: 1 << 30}, wantAMD: true},
		{name: "250m 2GiB keeps amd", compute: contracts.WorkspaceApplicationCompute{CPULimitMilli: 250, MemoryLimitBytes: 2 << 30}, wantAMD: true},
		{name: "undeclared keeps amd", compute: contracts.WorkspaceApplicationCompute{}, wantAMD: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := testInput(t)
			input.Revision.Dependencies = []contracts.WorkspaceApplicationDependency{
				{Name: "sidecar", Image: "ghcr.io/example/sidecar@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Compute: tt.compute},
			}
			depComp := contracts.WorkspaceApplicationRuntimeComponentState{Name: "sidecar", Role: contracts.WorkspaceApplicationComponentDependency, Image: input.Revision.Dependencies[0].Image}
			placement := Placement{
				WorkspaceID: input.WorkspaceID, StoragePVCName: "pvc-1", ExecutionSubstrate: SuperNodeSubstrate,
				CPUType: "AMD", GPUType: "1*A10*GNV4", GPUCount: 1,
				AvailabilityZones: []string{"zone-a"}, NetworkIsolationMode: "pod_security_group", PodSecurityGroupIDs: []string{"sg-one"},
			}
			manifest := BuildComponentDeployment(input, placement, testInstallation(map[string]string{"app": "serve"}), depComp, nil, placement.StoragePVCName)
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var deployment appsv1.Deployment
			if err = json.Unmarshal(data, &deployment); err != nil {
				t.Fatal(err)
			}
			ann := deployment.Spec.Template.Annotations
			const prefix = "eks.tke.cloud.tencent.com/"
			if _, hasGPU := ann[prefix+"gpu-type"]; hasGPU {
				t.Fatalf("dependency must not inherit gpu-type: %v", ann)
			}
			if _, hasGPUCount := ann[prefix+"gpu-count"]; hasGPUCount {
				t.Fatalf("dependency must not inherit gpu-count: %v", ann)
			}
			if ann[prefix+"zones"] != "zone-a" || ann[prefix+"security-group-id"] != "sg-one" || ann[prefix+"eks-id"] != "true" {
				t.Fatalf("dependency lost placement annotations: %v", ann)
			}
			gotCPU, hasCPU := ann[prefix+"cpu-type"]
			if tt.wantAMD && (!hasCPU || gotCPU != "amd") {
				t.Fatalf("cpu-type=(%q, %v), want (amd, true)", gotCPU, hasCPU)
			}
			if !tt.wantAMD && hasCPU {
				t.Fatalf("cpu-type=(%q, %v), want absent", gotCPU, hasCPU)
			}
		})
	}
}
