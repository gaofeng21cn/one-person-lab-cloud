package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/tkeapply"

	"k8s.io/client-go/kubernetes"
)

const TencentServerlessProviderName = "tencent-tke-serverless"
const TencentServerlessBilling = "SERVERLESS_CEILING"
const TencentServerlessProfileEnv = "OPL_FABRIC_TENCENT_TKE_SERVERLESS_PROFILE_JSON"

var ErrServerlessPending = errors.New("serverless_provider_readback_pending")
var ErrServerlessUnavailable = errors.New("serverless_provider_unavailable")
var ErrServerlessCapacityRejected = errors.New("serverless_capacity_rejected")
var serverlessSegment = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$")
var fullCardGPU = regexp.MustCompile("^1\\*(A10\\*GNV4|L40S|RTX4090|RTX 4090)$")

type TencentServerlessProfile struct {
	SchemaVersion                int
	Targets                      []TencentServerlessTarget
	DefaultAccountID             string
	AccountBindings              []tencentAccountBinding
	MaxActiveWorkspacesPerTenant int
}

type TencentServerlessTarget struct {
	ID, Region, ClusterID, Namespace, StorageClass, NetworkIsolationMode string
	Zones, PodSecurityGroupIDs                                           []string
	COSBucket, COSRegion, COSPrefix                                      string
	KubeconfigRef                                                        string
	Packages                                                             []TencentServerlessPackage
	EgressEIPAttributes                                                  string `json:"egressEipAttributes,omitempty"`
}

func (target *TencentServerlessTarget) UnmarshalJSON(data []byte) error {
	type targetFields TencentServerlessTarget
	fields := struct {
		*targetFields
		EgressEIPAttributes json.RawMessage `json:"egressEipAttributes"`
	}{targetFields: (*targetFields)(target)}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields.EgressEIPAttributes == nil {
		return nil
	}
	if fields.EgressEIPAttributes[0] != '"' {
		return ErrProviderPlanInvalid
	}
	return json.Unmarshal(fields.EgressEIPAttributes, &target.EgressEIPAttributes)
}

type TencentServerlessPackage struct {
	ID, CPUType, GPUType, BillingMode                  string
	CPU, MemoryGB, StorageSizeGB, GPUCount, GPUVRAMGiB int32
	ComputeSKU, StorageSKU                             string
}

func ParseTencentServerlessProfile(raw string) (TencentServerlessProfile, error) {
	var profile TencentServerlessProfile
	if json.Unmarshal([]byte(raw), &profile) != nil || profile.SchemaVersion != 1 || len(profile.Targets) == 0 || profile.MaxActiveWorkspacesPerTenant < 0 ||
		(profile.DefaultAccountID == "" && len(profile.AccountBindings) == 0) {
		return profile, ErrProviderPlanInvalid
	}
	targets := map[string]bool{}
	namespaces := map[[2]string]bool{}
	for i := range profile.Targets {
		target := &profile.Targets[i]
		attributes, err := tkeapply.NormalizeEgressEIPAttributes(target.EgressEIPAttributes)
		if err != nil {
			return profile, ErrProviderPlanInvalid
		}
		target.EgressEIPAttributes = attributes
		scope := [2]string{target.ClusterID, target.Namespace}
		if !serverlessSegment.MatchString(target.ID) || targets[target.ID] || namespaces[scope] || target.Region == "" || target.ClusterID == "" || target.Namespace == "" ||
			target.StorageClass == "" || len(target.Zones) == 0 || !uniqueServerlessSegments(target.Zones) || len(target.Packages) == 0 ||
			(target.NetworkIsolationMode != "enp" && target.NetworkIsolationMode != "pod_security_group") ||
			(target.NetworkIsolationMode == "pod_security_group" && (len(target.PodSecurityGroupIDs) == 0 || !uniqueServerlessSegments(target.PodSecurityGroupIDs))) ||
			!serverlessSegment.MatchString(target.COSBucket) || !serverlessSegment.MatchString(target.COSRegion) ||
			(target.COSPrefix != "" && !uniqueServerlessPath(strings.Trim(target.COSPrefix, "/"))) {
			return profile, ErrProviderPlanInvalid
		}
		targets[target.ID], namespaces[scope] = true, true
		packages := map[string]bool{}
		for _, pkg := range target.Packages {
			if !serverlessSegment.MatchString(pkg.ID) || packages[pkg.ID] || !pkg.valid() || pkg.GPUCount > 0 && len(target.Zones) < 2 {
				return profile, ErrProviderPlanInvalid
			}
			packages[pkg.ID] = true
		}
	}
	bindings := map[string]bool{}
	for _, binding := range profile.AccountBindings {
		if binding.TenantID == "" || binding.AccountID == "" || bindings[binding.TenantID] {
			return profile, ErrProviderPlanInvalid
		}
		bindings[binding.TenantID] = true
	}
	return profile, nil
}

func uniqueServerlessPath(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if !serverlessSegment.MatchString(segment) {
			return false
		}
	}
	return true
}

func uniqueServerlessSegments(values []string) bool {
	seen := map[string]bool{}
	for _, value := range values {
		if !serverlessSegment.MatchString(value) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func (p TencentServerlessPackage) valid() bool {
	if p.CPU <= 0 || p.CPU > 1024 || p.MemoryGB <= 0 || p.MemoryGB > 2048 || p.StorageSizeGB <= 0 || p.BillingMode != TencentServerlessBilling {
		return false
	}
	if p.GPUType == "" {
		return p.GPUCount == 0 && p.GPUVRAMGiB == 0 && (p.CPUType == "" || strings.EqualFold(p.CPUType, "amd"))
	}
	return p.GPUCount == 1 && p.GPUVRAMGiB >= 24 && fullCardGPU.MatchString(strings.ToUpper(p.GPUType))
}

type ServerlessPlacement struct {
	Target    TencentServerlessTarget
	Package   TencentServerlessPackage
	AccountID string
}

type ServerlessCapacityZone struct {
	Zone      string
	Available bool
}

type ServerlessCapacityReadback struct {
	ZoneAvailability []ServerlessCapacityZone
	AvailableZones   []string
	ObservedAt       time.Time
}

type TencentServerlessProvider struct {
	profile  TencentServerlessProfile
	env      func(string) string
	cluster  func(TencentServerlessTarget) (kubernetes.Interface, error)
	capacity func(context.Context, ServerlessPlacement) ([]ServerlessCapacityZone, error)
	cos      func(TencentServerlessTarget) (ServerlessCOS, error)
	disk     func(context.Context, string, string) (*serverlessDisk, error)
}

func NewTencentServerlessProviderWithEnv(env func(string) string) (*TencentServerlessProvider, error) {
	profile, err := ParseTencentServerlessProfile(env(TencentServerlessProfileEnv))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", TencentServerlessProfileEnv, err)
	}
	if len(profile.Targets) > 1 {
		for _, target := range profile.Targets {
			if target.KubeconfigRef == "" {
				return nil, fmt.Errorf("multi-target TKE target %s requires kubeconfigRef", target.ID)
			}
		}
	}
	p := &TencentServerlessProvider{profile: profile, env: env}
	p.cluster = func(target TencentServerlessTarget) (kubernetes.Interface, error) {
		return tkeapply.NewKubernetesClient(firstNonEmptyFabric(target.KubeconfigRef, env("TENCENT_DEPLOY_KUBECONFIG_REF")))
	}
	p.capacity = p.tencentCapacity
	p.disk = p.readServerlessDisk
	p.cos = func(target TencentServerlessTarget) (ServerlessCOS, error) {
		return NewTencentServerlessCOS(target.COSBucket, target.COSRegion, env)
	}
	return p, nil
}

func (p *TencentServerlessProvider) Target(id string) (TencentServerlessTarget, error) {
	for _, target := range p.profile.Targets {
		if id == target.ID {
			return target, nil
		}
	}
	return TencentServerlessTarget{}, ErrProviderPlanUnavailable
}

func (p *TencentServerlessProvider) TenantActiveLimit() int {
	return p.profile.MaxActiveWorkspacesPerTenant
}

func (p *TencentServerlessProvider) ResolvePlacement(tenant string, plan *api.ResourcePlanSnapshot) (ServerlessPlacement, error) {
	account := p.profile.DefaultAccountID
	for _, binding := range p.profile.AccountBindings {
		if binding.TenantID == tenant {
			account = binding.AccountID
			break
		}
	}
	if tenant == "" || account == "" || plan.GetProvider() != TencentServerlessProviderName ||
		plan.GetBillingMode() != TencentServerlessBilling || plan.GetPeriodDays() <= 0 || plan.GetPrepaidMonths() < 0 {
		return ServerlessPlacement{}, ErrProviderPlanInvalid
	}
	var candidates []ServerlessPlacement
	for _, target := range p.profile.Targets {
		if (plan.GetFabricTargetId() != "" && plan.GetFabricTargetId() != target.ID) || plan.GetRegion() != target.Region {
			continue
		}
		for _, pkg := range target.Packages {
			if plan.GetProviderComputeSkuId() == firstNonEmptyFabric(pkg.ComputeSKU, pkg.ID) &&
				plan.GetProviderStorageSkuId() == firstNonEmptyFabric(pkg.StorageSKU, "cloud-bssd") &&
				plan.GetVcpus() == pkg.CPU && plan.GetMemoryMib() == pkg.MemoryGB*1024 && plan.GetCapacityGib() == pkg.StorageSizeGB &&
				plan.GetGpuType() == pkg.GPUType && plan.GetGpuCount() == pkg.GPUCount && plan.GetGpuVramGiB() == pkg.GPUVRAMGiB {
				candidates = append(candidates, ServerlessPlacement{Target: target, Package: pkg, AccountID: account})
			}
		}
	}
	if len(candidates) != 1 {
		return ServerlessPlacement{}, ErrProviderPlanUnavailable
	}
	return candidates[0], nil
}

func firstNonEmptyFabric(first, fallback string) string {
	if first != "" {
		return first
	}
	return fallback
}

func (p *TencentServerlessProvider) PreflightCapacity(ctx context.Context, placement ServerlessPlacement) (ServerlessCapacityReadback, error) {
	client, err := p.cluster(placement.Target)
	if err != nil {
		return ServerlessCapacityReadback{}, err
	}
	if _, err = p.checkStorageClass(ctx, client, placement.Target); err != nil {
		return ServerlessCapacityReadback{}, err
	}
	zoneAvailability, err := p.capacity(ctx, placement)
	if err != nil {
		return ServerlessCapacityReadback{}, err
	}
	if len(zoneAvailability) != len(placement.Target.Zones) {
		return ServerlessCapacityReadback{}, ErrServerlessUnavailable
	}
	readback := ServerlessCapacityReadback{ZoneAvailability: zoneAvailability, ObservedAt: time.Now().UTC()}
	for _, zone := range zoneAvailability {
		if zone.Available {
			readback.AvailableZones = append(readback.AvailableZones, zone.Zone)
		}
	}
	if len(readback.AvailableZones) == 0 || (placement.Package.GPUCount > 0 && len(readback.AvailableZones) < 2) {
		return ServerlessCapacityReadback{}, ErrServerlessCapacityRejected
	}
	return readback, nil
}

func (p *TencentServerlessProvider) mutationAllowed() error {
	if p.env("RUN_TENCENT_CREATE_RELEASE_EXECUTION") != "1" {
		return ErrServerlessUnavailable
	}
	return nil
}

func (p *TencentServerlessProvider) Descriptor() ProviderDescriptor {
	return ProviderDescriptor{Name: TencentServerlessProviderName}
}

func (p *TencentServerlessProvider) ResolveWorkspacePlan(context.Context, WorkspaceLaunchPlanInput) (json.RawMessage, error) {
	return nil, ErrProviderPlanUnavailable
}

func (p *TencentServerlessProvider) ValidateWorkspaceImageReference(image string) bool {
	return NewTencentProviderWithEnv(p.env).ValidateWorkspaceImageReference(image)
}

func (p *TencentServerlessProvider) Readiness(ctx context.Context) (FabricReadiness, error) {
	for _, target := range p.profile.Targets {
		client, err := p.cluster(target)
		if err != nil {
			return FabricReadiness{}, err
		}
		if _, err = p.checkStorageClass(ctx, client, target); err != nil {
			return FabricReadiness{}, err
		}
	}
	return FabricReadiness{Ready: true, Provider: TencentServerlessProviderName}, nil
}
