package fabric

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"

	cbs "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cbs/v20170312"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	tke "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/tke/v20180525"
	vpc "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/vpc/v20170312"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"opl-cloud/services/internal/tkeapply"
)

func serverlessDigest(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))[:24]
}

func (p *TencentServerlessProvider) credential() (*common.Credential, error) {
	id, key := p.env("TENCENTCLOUD_SECRET_ID"), p.env("TENCENTCLOUD_SECRET_KEY")
	if id == "" || key == "" {
		return nil, ErrServerlessUnavailable
	}
	return common.NewTokenCredential(id, key, p.env("TENCENTCLOUD_TOKEN")), nil
}

type serverlessDisk struct {
	Size uint64
	Zone string
}

const (
	tencentSuperNodeZoneNameLabel = "eks.tke.cloud.tencent.com/zone-name"
	tencentSuperNodeCBSZoneLabel  = "topology.com.tencent.cloud.csi.cbs/zone"
)

func superNodeMatchesZone(node corev1.Node, zone string) bool {
	if zone == "" {
		return false
	}
	for _, key := range []string{corev1.LabelTopologyZone, tencentSuperNodeZoneNameLabel, tencentSuperNodeCBSZoneLabel} {
		if node.Labels[key] == zone {
			return true
		}
	}
	return false
}

func superNodeReadyInZone(nodes []corev1.Node, zone string) bool {
	return slices.ContainsFunc(nodes, func(node corev1.Node) bool {
		return !node.Spec.Unschedulable && superNodeMatchesZone(node, zone) && slices.ContainsFunc(node.Status.Conditions, func(condition corev1.NodeCondition) bool {
			return condition.Type == corev1.NodeReady && condition.Status == corev1.ConditionTrue
		})
	})
}

func buildServerlessCapacityDryRunPod(image string, pkg TencentServerlessPackage, target TencentServerlessTarget, zone string) *corev1.Pod {
	cpuType := pkg.CPUType
	if cpuType == "" && pkg.GPUCount == 0 {
		cpuType = "amd"
	}
	spec := tkeapply.Placement{CPUType: cpuType, GPUType: pkg.GPUType, GPUCount: pkg.GPUCount,
		AvailabilityZones: []string{zone}, NetworkIsolationMode: target.NetworkIsolationMode, PodSecurityGroupIDs: target.PodSecurityGroupIDs, EgressEIPAttributes: target.EgressEIPAttributes}
	resources := corev1.ResourceList{
		corev1.ResourceCPU:    *resource.NewQuantity(int64(pkg.CPU), resource.DecimalSI),
		corev1.ResourceMemory: *resource.NewQuantity(int64(pkg.MemoryGB)<<30, resource.BinarySI),
	}
	if pkg.GPUCount > 0 {
		resources["nvidia.com/gpu"] = *resource.NewQuantity(int64(pkg.GPUCount), resource.DecimalSI)
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "opl-capacity-", Annotations: tkeapply.SuperNodeAnnotations(spec)},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: common.BoolPtr(false),
			NodeSelector:                 map[string]string{"node.kubernetes.io/instance-type": "eklet"},
			Tolerations:                  []corev1.Toleration{{Key: "eks.tke.cloud.tencent.com/eklet", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}},
			Containers:                   []corev1.Container{{Name: "capacity", Image: image, Resources: corev1.ResourceRequirements{Requests: resources, Limits: resources}}},
		},
	}
}

func (p *TencentServerlessProvider) readServerlessDisk(ctx context.Context, region, id string) (*serverlessDisk, error) {
	credential, err := p.credential()
	if err != nil {
		return nil, err
	}
	client, err := cbs.NewClient(credential, region, profile.NewClientProfile())
	if err != nil {
		return nil, err
	}
	req := cbs.NewDescribeDisksRequest()
	req.DiskIds = common.StringPtrs([]string{id})
	reply, err := client.DescribeDisksWithContext(ctx, req)
	if err != nil || reply == nil || reply.Response == nil || reply.Response.TotalCount == nil {
		return nil, ErrServerlessUnavailable
	}
	if len(reply.Response.DiskSet) == 0 && *reply.Response.TotalCount == 0 {
		return nil, nil
	}
	if len(reply.Response.DiskSet) != 1 || *reply.Response.TotalCount != 1 {
		return nil, ErrLaunchStageBindingConflict
	}
	disk := reply.Response.DiskSet[0]
	if disk == nil || ptrVal(disk.DiskId) != id || ptrVal(disk.DiskType) != serverlessDiskType ||
		ptrVal(disk.DiskChargeType) != serverlessCharge || disk.Placement == nil || disk.Placement.Zone == nil || disk.DiskSize == nil {
		return nil, ErrLaunchStageBindingConflict
	}
	return &serverlessDisk{Size: *disk.DiskSize, Zone: *disk.Placement.Zone}, nil
}

func ptrVal[T any](ptr *T) T {
	if ptr == nil {
		var zero T
		return zero
	}
	return *ptr
}

func (p *TencentServerlessProvider) tencentCapacity(ctx context.Context, placement ServerlessPlacement) ([]ServerlessCapacityZone, error) {
	credential, err := p.credential()
	if err != nil {
		return nil, err
	}
	target := placement.Target
	tkeClient, err := tke.NewClient(credential, target.Region, profile.NewClientProfile())
	if err != nil {
		return nil, err
	}
	switch target.NetworkIsolationMode {
	case "enp":
		name := firstNonEmptyFabric(p.env("OPL_FABRIC_TENCENT_ENP_ADDON_NAME"), "tke-eni-network-policy")
		req := tke.NewDescribeAddonRequest()
		req.ClusterId, req.AddonName = &target.ClusterID, &name
		out, err := tkeClient.DescribeAddonWithContext(ctx, req)
		if err != nil || out == nil || out.Response == nil || !slices.ContainsFunc(out.Response.Addons, func(addon *tke.Addon) bool {
			return addon != nil && ptrVal(addon.AddonName) == name && ptrVal(addon.Phase) == "Succeeded"
		}) {
			return nil, ErrServerlessUnavailable
		}
	case "pod_security_group":
		client, err := vpc.NewClient(credential, target.Region, profile.NewClientProfile())
		if err != nil {
			return nil, err
		}
		req := vpc.NewDescribeSecurityGroupsRequest()
		req.SecurityGroupIds = common.StringPtrs(target.PodSecurityGroupIDs)
		out, err := client.DescribeSecurityGroupsWithContext(ctx, req)
		if err != nil || out == nil || out.Response == nil {
			return nil, ErrServerlessUnavailable
		}
		for _, id := range target.PodSecurityGroupIDs {
			if !slices.ContainsFunc(out.Response.SecurityGroupSet, func(group *vpc.SecurityGroup) bool {
				return group != nil && ptrVal(group.SecurityGroupId) == id
			}) {
				return nil, ErrServerlessUnavailable
			}
		}
	default:
		return nil, ErrProviderPlanInvalid
	}

	client, err := p.cluster(target)
	if err != nil {
		return nil, err
	}
	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: "node.kubernetes.io/instance-type=eklet"})
	if err != nil {
		return nil, err
	}
	quota, quotaErr := describeServerlessDiskConfigQuota(ctx, credential, target)
	return p.checkServerlessCapacityZones(ctx, placement, client, nodes.Items, quota, quotaErr)
}

func describeServerlessDiskConfigQuota(ctx context.Context, credential *common.Credential, target TencentServerlessTarget) (*cbs.DescribeDiskConfigQuotaResponse, error) {
	cbsClient, err := cbs.NewClient(credential, target.Region, profile.NewClientProfile())
	if err != nil {
		return nil, err
	}
	req := cbs.NewDescribeDiskConfigQuotaRequest()
	req.InquiryType, req.DiskChargeType, req.DiskUsage = common.StringPtr("INQUIRY_CBS_CONFIG"), common.StringPtr(serverlessCharge), common.StringPtr("DATA_DISK")
	req.DiskTypes, req.Zones = common.StringPtrs([]string{serverlessDiskType}), common.StringPtrs(target.Zones)
	return cbsClient.DescribeDiskConfigQuotaWithContext(ctx, req)
}

func diskConfigQuotaAllowsZone(configs []*cbs.DiskConfig, zone string, sizeGB uint64) bool {
	if sizeGB == 0 {
		return false
	}
	// With no CBS evidence, the caller still requires a ready node and a successful dry run.
	if len(configs) == 0 {
		return true
	}
	return slices.ContainsFunc(configs, func(config *cbs.DiskConfig) bool {
		return config != nil && ptrVal(config.Available) && ptrVal(config.Zone) == zone &&
			ptrVal(config.DiskType) == serverlessDiskType && ptrVal(config.DiskChargeType) == serverlessCharge &&
			sizeGB >= ptrVal(config.MinDiskSize) && sizeGB <= ptrVal(config.MaxDiskSize)
	})
}

func (p *TencentServerlessProvider) checkServerlessCapacityZones(ctx context.Context, placement ServerlessPlacement, client kubernetes.Interface, nodes []corev1.Node, quota *cbs.DescribeDiskConfigQuotaResponse, quotaErr error) ([]ServerlessCapacityZone, error) {
	target, pkg := placement.Target, placement.Package
	if pkg.StorageSizeGB <= 0 {
		zoneAvailability := make([]ServerlessCapacityZone, 0, len(target.Zones))
		for _, zone := range target.Zones {
			zoneAvailability = append(zoneAvailability, ServerlessCapacityZone{Zone: zone})
		}
		return zoneAvailability, nil
	}
	var configs []*cbs.DiskConfig
	if quotaErr == nil && quota != nil && quota.Response != nil {
		configs = quota.Response.DiskConfigSet
	}
	if len(configs) == 0 {
		slog.WarnContext(ctx, "CBS disk configuration quota unavailable, checking Super Node readiness and pod dry run", "region", target.Region, "error", quotaErr)
	}
	zoneAvailability := make([]ServerlessCapacityZone, 0, len(target.Zones))
	for _, zone := range target.Zones {
		if !diskConfigQuotaAllowsZone(configs, zone, uint64(pkg.StorageSizeGB)) || !superNodeReadyInZone(nodes, zone) {
			zoneAvailability = append(zoneAvailability, ServerlessCapacityZone{Zone: zone})
			continue
		}
		image := firstNonEmptyFabric(p.env("OPL_CLOUD_IMAGE"), p.env("OPL_WORKSPACE_IMAGE"))
		if image == "" {
			return nil, ErrServerlessUnavailable
		}
		pod := buildServerlessCapacityDryRunPod(image, pkg, target, zone)
		_, err := client.CoreV1().Pods(target.Namespace).Create(ctx, pod, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
		zoneAvailability = append(zoneAvailability, ServerlessCapacityZone{Zone: zone, Available: err == nil})
	}
	return zoneAvailability, nil
}

func (p *TencentServerlessProvider) MonthlyPreflight(context.Context, MonthlyPreflightInput) (MonthlyPreflight, error) {
	return MonthlyPreflight{}, ErrProviderPlanUnavailable
}
