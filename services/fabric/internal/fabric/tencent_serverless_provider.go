package fabric

import (
	"context"
	"encoding/json"
	"errors"
)

// ProviderTencentTKEServerless is the converged hosted substrate: TKE Super
// Node Serverless Pods with a per-Pod pay-as-you-go CLOUD_BSSD volume and no
// cold archive.
const ProviderTencentTKEServerless = "tencent-tke-serverless"

// ErrTencentServerlessUnwired marks every provider-side call the TKE
// Serverless Pod adapter still owes.
//
// This repository has no TKE Serverless Pod API client: no endpoint, no
// credential, no response shape. The adapter therefore carries the provider
// identity and refuses every mutation with this typed error instead of
// inventing a client. The owner-level lifecycle, its fences and its readback
// discipline are real and exercised against the adapters that own a substrate;
// the provider calls below are the remaining work.
var ErrTencentServerlessUnwired = errors.New("tencent_tke_serverless_provider_unwired")

// TencentServerlessProvider is the Fabric adapter for the converged hosted
// substrate.
//
// It owns the provider identity and refuses every provider mutation while the
// TKE Serverless Pod API client is missing. A refusal is loud and typed: no
// caller can mistake it for a confirmed provider fact.
type TencentServerlessProvider struct{}

// NewTencentServerlessProvider returns the serverless substrate adapter.
func NewTencentServerlessProvider() *TencentServerlessProvider { return &TencentServerlessProvider{} }

// NewTencentServerlessProviderWithEnv returns the serverless substrate adapter
// for the module's env-driven provider selection.
func NewTencentServerlessProviderWithEnv(_ func(string) string) *TencentServerlessProvider {
	return &TencentServerlessProvider{}
}

// Descriptor names the substrate and the storage class it uses. The package
// catalog belongs to the Resource Catalog owner, so the adapter publishes no
// plan of its own until the Super Node Pod manifests and their tier plans
// exist.
func (p *TencentServerlessProvider) Descriptor() ProviderDescriptor {
	return ProviderDescriptor{
		Name: ProviderTencentTKEServerless, Plans: map[string]ComputePlan{}, DefaultComputePoolIDs: map[string]string{},
		Catalog: Catalog{
			SchemaVersion: 1, Owner: "OPL Fabric",
			WorkspacePackages: []WorkspacePackage{},
			StorageClasses:    []StorageClass{{ID: "workspace-cloud-bssd", StorageClassName: "cloud-bssd", Provider: ProviderTencentTKEServerless, Available: true}},
			IngressDomains:    []IngressDomain{},
		},
	}
}

// ResolveWorkspacePlan refuses until the Super Node Pod plan exists.
func (p *TencentServerlessProvider) ResolveWorkspacePlan(context.Context, WorkspaceLaunchPlanInput) (json.RawMessage, error) {
	return nil, ErrTencentServerlessUnwired
}

// ValidateWorkspaceImageReference refuses until the serverless image policy
// exists. An empty reference is never a valid Workspace image.
func (p *TencentServerlessProvider) ValidateWorkspaceImageReference(string) bool { return false }

// MonthlyPreflight refuses until the multi-zone Super Node capacity preflight
// exists. A preflight that cannot read capacity may not admit a Pod.
func (p *TencentServerlessProvider) MonthlyPreflight(context.Context, MonthlyPreflightInput) (MonthlyPreflight, error) {
	return MonthlyPreflight{}, ErrTencentServerlessUnwired
}

// Readiness refuses until the adapter can read its own substrate.
func (p *TencentServerlessProvider) Readiness(context.Context) (FabricReadiness, error) {
	return FabricReadiness{}, ErrTencentServerlessUnwired
}

// PrepareComputeAllocation refuses until the Super Node Pod preparation
// exists.
func (p *TencentServerlessProvider) PrepareComputeAllocation(context.Context, ComputeAllocationInput) (ComputeAllocationPreparation, error) {
	return ComputeAllocationPreparation{}, ErrTencentServerlessUnwired
}

// CreateComputeAllocation refuses until the Super Node Pod creation exists.
func (p *TencentServerlessProvider) CreateComputeAllocation(context.Context, ComputeAllocationExecution) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrTencentServerlessUnwired
}

// TagComputeMachine refuses until the Super Node Pod ownership tag exists.
func (p *TencentServerlessProvider) TagComputeMachine(context.Context, ProviderMachine, MachineOwnership) error {
	return ErrTencentServerlessUnwired
}

// SyncComputeAllocation refuses until the Super Node Pod readback exists.
func (p *TencentServerlessProvider) SyncComputeAllocation(context.Context, ComputeAllocation) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrTencentServerlessUnwired
}

// RenewComputeAllocation refuses until the pay-as-you-go ceiling bookkeeping
// exists. The serverless substrate has no prepaid provider deadline to
// extend.
func (p *TencentServerlessProvider) RenewComputeAllocation(context.Context, ComputeAllocation) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrTencentServerlessUnwired
}

// DestroyComputeAllocation refuses until the Super Node Pod deletion exists.
func (p *TencentServerlessProvider) DestroyComputeAllocation(context.Context, ComputeAllocation) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrTencentServerlessUnwired
}

// ValidateComputeAllocation refuses until a confirmed Pod readback exists.
func (p *TencentServerlessProvider) ValidateComputeAllocation(ComputeAllocation, ComputeAllocationPreparation) error {
	return ErrTencentServerlessUnwired
}

// CreateStorageVolume refuses until the pay-as-you-go CLOUD_BSSD creation
// exists.
func (p *TencentServerlessProvider) CreateStorageVolume(context.Context, StorageVolumeInput) (StorageVolume, error) {
	return StorageVolume{}, ErrTencentServerlessUnwired
}

// SyncStorageVolume refuses until the CLOUD_BSSD readback exists.
func (p *TencentServerlessProvider) SyncStorageVolume(context.Context, StorageVolume) (StorageVolume, error) {
	return StorageVolume{}, ErrTencentServerlessUnwired
}

// RenewStorageVolume refuses until the pay-as-you-go ceiling bookkeeping
// exists.
func (p *TencentServerlessProvider) RenewStorageVolume(context.Context, StorageVolume) (StorageVolume, error) {
	return StorageVolume{}, ErrTencentServerlessUnwired
}

// DestroyStorageVolume refuses until the CLOUD_BSSD immediate deletion
// exists.
func (p *TencentServerlessProvider) DestroyStorageVolume(context.Context, StorageVolume) (StorageVolume, error) {
	return StorageVolume{}, ErrTencentServerlessUnwired
}

// CreateStorageAttachment refuses until the PVC binding exists.
func (p *TencentServerlessProvider) CreateStorageAttachment(context.Context, StorageAttachmentInput, ComputeAllocation, StorageVolume) (StorageAttachment, error) {
	return StorageAttachment{}, ErrTencentServerlessUnwired
}

// DetachStorageAttachment refuses until the PVC detachment exists.
func (p *TencentServerlessProvider) DetachStorageAttachment(context.Context, StorageAttachment) (StorageAttachment, error) {
	return StorageAttachment{}, ErrTencentServerlessUnwired
}

// UpsertGatewaySecret refuses until the serverless Secret binding exists.
func (p *TencentServerlessProvider) UpsertGatewaySecret(context.Context, GatewaySecretInput) (GatewaySecret, error) {
	return GatewaySecret{}, ErrTencentServerlessUnwired
}

// CreateWorkspaceRuntime refuses until the Super Node Pod workload exists.
func (p *TencentServerlessProvider) CreateWorkspaceRuntime(context.Context, WorkspaceRuntimeInput, ComputeAllocation, StorageVolume) (WorkspaceRuntime, error) {
	return WorkspaceRuntime{}, ErrTencentServerlessUnwired
}

// DestroyWorkspaceRuntime refuses until the Super Node Pod deletion exists.
func (p *TencentServerlessProvider) DestroyWorkspaceRuntime(context.Context, string) (WorkspaceRuntime, error) {
	return WorkspaceRuntime{}, ErrTencentServerlessUnwired
}

// WorkspaceRuntimeStatus refuses until the Super Node Pod readback exists.
func (p *TencentServerlessProvider) WorkspaceRuntimeStatus(context.Context, string) (WorkspaceRuntime, error) {
	return WorkspaceRuntime{}, ErrTencentServerlessUnwired
}

// StopWorkspaceCompute refuses until the Super Node Pod termination and its
// confirmed pod_absent readback exist.
func (p *TencentServerlessProvider) StopWorkspaceCompute(context.Context, WorkspaceStopInput) (WorkspaceStopResult, error) {
	return WorkspaceStopResult{Provider: ProviderTencentTKEServerless}, ErrTencentServerlessUnwired
}

// StartWorkspaceCompute refuses until the Super Node Pod start and its PVC
// reattachment exist.
func (p *TencentServerlessProvider) StartWorkspaceCompute(context.Context, WorkspaceStartInput) (WorkspaceStartResult, error) {
	return WorkspaceStartResult{Provider: ProviderTencentTKEServerless}, ErrTencentServerlessUnwired
}

// ReleaseWorkspaceVolume refuses until the CLOUD_BSSD immediate deletion and
// its confirmed release readback exist.
func (p *TencentServerlessProvider) ReleaseWorkspaceVolume(context.Context, WorkspaceReleaseInput) (WorkspaceReleaseResult, error) {
	return WorkspaceReleaseResult{Provider: ProviderTencentTKEServerless}, ErrTencentServerlessUnwired
}

// The serverless substrate is provider-neutral about the Workspace runtime's
// Gateway Secret: the Secret is injected by the Kubernetes apply layer, not by
// a provider Secret API, so the adapter does not implement the optional
// Gateway Secret ports.
