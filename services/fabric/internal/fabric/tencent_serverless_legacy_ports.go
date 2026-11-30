package fabric

import "context"

// Retained Fabric routes require the legacy Provider interface. Super Node
// allocations and runtimes enter through FabricCoordination and Serve.
func (*TencentServerlessProvider) PrepareComputeAllocation(context.Context, ComputeAllocationInput) (ComputeAllocationPreparation, error) {
	return ComputeAllocationPreparation{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) CreateComputeAllocation(context.Context, ComputeAllocationExecution) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) SyncComputeAllocation(context.Context, ComputeAllocation) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) RenewComputeAllocation(context.Context, ComputeAllocation) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) DestroyComputeAllocation(context.Context, ComputeAllocation) (ComputeAllocation, error) {
	return ComputeAllocation{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) CreateStorageVolume(context.Context, StorageVolumeInput) (StorageVolume, error) {
	return StorageVolume{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) SyncStorageVolume(context.Context, StorageVolume) (StorageVolume, error) {
	return StorageVolume{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) RenewStorageVolume(context.Context, StorageVolume) (StorageVolume, error) {
	return StorageVolume{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) DestroyStorageVolume(context.Context, StorageVolume) (StorageVolume, error) {
	return StorageVolume{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) CreateStorageAttachment(context.Context, StorageAttachmentInput, ComputeAllocation, StorageVolume) (StorageAttachment, error) {
	return StorageAttachment{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) DetachStorageAttachment(context.Context, StorageAttachment) (StorageAttachment, error) {
	return StorageAttachment{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) CreateWorkspaceRuntime(context.Context, WorkspaceRuntimeInput, ComputeAllocation, StorageVolume) (WorkspaceRuntime, error) {
	return WorkspaceRuntime{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) DestroyWorkspaceRuntime(context.Context, string) (WorkspaceRuntime, error) {
	return WorkspaceRuntime{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) WorkspaceRuntimeStatus(context.Context, string) (WorkspaceRuntime, error) {
	return WorkspaceRuntime{}, ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) TagComputeMachine(context.Context, ProviderMachine, MachineOwnership) error {
	return ErrProviderPlanUnavailable
}
func (*TencentServerlessProvider) ValidateComputeAllocation(ComputeAllocation, ComputeAllocationPreparation) error {
	return ErrProviderPlanUnavailable
}
