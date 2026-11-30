package coordination

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/fabric/internal/fabric"
)

// TencentResourceProvider is the narrow Tencent resource adapter surface this
// dispatcher uses. *fabric.TencentProvider is the only production implementation;
// the resource orchestration itself stays in the shared Fabric service.
type TencentResourceProvider interface {
	ResolveAcceptedResourcePlan(tenant string, plan *api.ResourcePlanSnapshot) (fabric.AcceptedTencentResourcePlan, error)
	ReadComputeAllocation(context.Context, fabric.ComputeAllocation) (fabric.ComputeAllocation, error)
	ReadStorageAttachment(context.Context, fabric.StorageAttachment, fabric.ComputeAllocation, fabric.StorageVolume) (fabric.StorageAttachment, error)
	ResizeStorageVolume(context.Context, fabric.StorageVolume, int) (fabric.StorageVolume, error)
	BindWorkspaceApplicationSecret(context.Context, fabric.SecretBindInput) (fabric.SecretBindResult, error)
}

type tencentDispatcher struct {
	unsupportedResourceLifecycle
	service  *fabric.Service
	provider TencentResourceProvider
}

// NewTencentDispatcher uses the same Fabric service and Tencent provider as the
// process's HTTP runtime routes, preserving its operation store, provider
// mutation journal and resource maps. It performs resource work only; deploying
// an application stays with Serve.
func NewTencentDispatcher(service *fabric.Service, provider TencentResourceProvider) ResourceDispatcher {
	if service == nil || provider == nil {
		return nil
	}
	return &tencentDispatcher{service: service, provider: provider}
}

func (d *tencentDispatcher) Provider() string { return providerTencentTKE }

func (d *tencentDispatcher) resolvePlanSKUs(_ string, vcpus, memoryMiB, capacityGiB int32) (string, string, bool) {
	if resolver, ok := d.provider.(interface {
		ResolvePlanSKUs(int32, int32, int32) (string, string, bool)
	}); ok {
		return resolver.ResolvePlanSKUs(vcpus, memoryMiB, capacityGiB)
	}
	return "", "", false
}

// DeleteResource releases one kind of the accepted resource set through the same
// internal Fabric service and provider the HTTP runtime routes use.
func (d *tencentDispatcher) DeleteResource(ctx context.Context, in ResourceDeletionIntent, kind string) (ResourceDeletionFact, error) {
	return deleteResourceFromOwnSurface(ctx, d.service, in, kind)
}

// RenewResource extends the prepaid period of the accepted compute and storage
// through the same internal Fabric service and provider the HTTP runtime routes
// use. The renewal reuses the original resource identities and the original
// durable mutation claim, so a lost response never buys a second pair.
func (d *tencentDispatcher) RenewResource(ctx context.Context, in ResourceRenewalIntent) (ResourceRenewalResult, error) {
	return renewResourceFromOwnSurface(ctx, d.service, in)
}

// ResizeResources executes CBS volume expansion and/or target compute pool claim & storage rebinding.
func (d *tencentDispatcher) ResizeResources(ctx context.Context, in ResourceResizeIntent) (ResourceResizeResult, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Source == nil || in.Target == nil || in.ExecutionPlan == nil {
		return ResourceResizeResult{}, fmt.Errorf("%w: incomplete tencent resize intent", ErrResizeRejected)
	}
	bound, err := d.provider.ResolveAcceptedResourcePlan(in.TenantID, in.Target)
	if err != nil {
		return ResourceResizeResult{}, fmt.Errorf("%w: %v", ErrResizeRejected, err)
	}
	updated := *in.Current
	binding := proto.Clone(in.Current.Binding).(*api.ResourceExecutionBinding)
	storageExpanded := false

	failAfterExpand := func(cause error) error {
		if errors.Is(cause, errResourceDispatchPending) {
			return cause
		}
		if storageExpanded {
			return fmt.Errorf("%w: %v", ErrIrreversibleStorageExpanded, cause)
		}
		return cause
	}

	if in.ExecutionPlan.GetStorageAction() == api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND {
		expanded, err := d.provider.ResizeStorageVolume(ctx, updated.Storage, int(in.Target.GetCapacityGib()))
		if err != nil {
			if strings.Contains(err.Error(), "expanding") || strings.Contains(err.Error(), "pending") {
				return ResourceResizeResult{}, errResourceDispatchPending
			}
			if strings.Contains(err.Error(), "shrink") {
				return ResourceResizeResult{}, fmt.Errorf("%w: %v", ErrResizeRejected, err)
			}
			return ResourceResizeResult{}, err
		}
		if expanded.ID != updated.Storage.ID || expanded.SizeGB != int(in.Target.GetCapacityGib()) {
			return ResourceResizeResult{}, fmt.Errorf("tencent_storage_resize_readback_mismatch")
		}
		storageExpanded = true
		updated.Storage = expanded
	}

	switch in.ExecutionPlan.GetReference().GetStrategy() {
	case api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_IN_PLACE_RESIZE:
		if in.Target.GetComputePlanId() != in.Source.GetComputePlanId() || in.Target.GetVcpus() != in.Source.GetVcpus() || in.Target.GetMemoryMib() != in.Source.GetMemoryMib() {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(fmt.Errorf("tencent compute plan change requires target pool claim strategy"))
		}
		compute, err := d.provider.ReadComputeAllocation(ctx, updated.Compute)
		if err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		att, err := d.provider.ReadStorageAttachment(ctx, updated.Attachment, compute, updated.Storage)
		if err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		updated.Compute = compute
		updated.Attachment = att
	case api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_CLAIM_TARGET_POOL_AND_REBIND_EXISTING_STORAGE:
		if _, err := d.service.MonthlyPreflight(ctx, fabric.MonthlyPreflightInput{ResourceType: "compute", PackageID: bound.PackageID, Zone: bound.Zone}); err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		newComputeID := "cmp_rz_" + shortDigest(in.OperationID)
		compute, err := d.service.CreateComputeAllocation(ctx, fabric.ComputeAllocationInput{
			ID:             newComputeID,
			AccountID:      bound.AccountID,
			WorkspaceID:    in.WorkspaceID,
			PackageID:      bound.PackageID,
			NodePoolID:     bound.NodePoolID,
			IdempotencyKey: in.OperationID + ":compute_resize",
		})
		if err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		if !readyComputeStatus(compute.Status) {
			return ResourceResizeResult{}, errResourceDispatchPending
		}
		current, ok := d.service.GetComputeAllocation(ctx, compute.ID)
		if !ok || !readyComputeStatus(current.Status) {
			return ResourceResizeResult{}, errResourceDispatchPending
		}
		compute, err = d.provider.ReadComputeAllocation(ctx, current)
		if err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		if !readyComputeStatus(compute.Status) {
			return ResourceResizeResult{}, errResourceDispatchPending
		}
		checkIntent := ResourceIntent{TenantID: in.TenantID, WorkspaceID: in.WorkspaceID, OperationID: in.OperationID, ResourceSetID: in.ResourceSetID, ComputeID: newComputeID, StorageID: updated.Storage.ID, Plan: in.Target}
		if err := validateTencentComputeReadback(bound, checkIntent, compute); err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		network, err := tencentNetworkFact(compute)
		if err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		attachment, err := d.service.CreateStorageAttachment(ctx, fabric.StorageAttachmentInput{
			WorkspaceID:    in.WorkspaceID,
			ComputeID:      compute.ID,
			VolumeID:       updated.Storage.ID,
			IdempotencyKey: in.OperationID + ":attachment_resize",
		})
		if err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		attachment, err = d.provider.ReadStorageAttachment(ctx, attachment, compute, updated.Storage)
		if err != nil {
			return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(err)
		}
		if attachment.Status != "attached" {
			return ResourceResizeResult{}, errResourceDispatchPending
		}
		binding.AccountId = bound.AccountID
		binding.ComputeAllocationId = compute.ID
		binding.DataAttachmentId = attachment.ID
		binding.DataAttachmentOperationId = attachment.OperationID
		updated.Compute = compute
		updated.Attachment = attachment
		updated.Network = network
	default:
		return ResourceResizeResult{StorageExpanded: storageExpanded}, failAfterExpand(fmt.Errorf("%w: unsupported plan change execution strategy", ErrResizeRejected))
	}
	updated.Binding = binding
	updated.ObservedAt = time.Now().UTC()
	return ResourceResizeResult{Result: &updated, StorageExpanded: storageExpanded}, nil
}

func (d *tencentDispatcher) BindSecret(ctx context.Context, in SecretBindIntent) (SecretBindResult, error) {
	bound, err := d.provider.BindWorkspaceApplicationSecret(ctx, fabric.SecretBindInput{AccountID: in.AccountID, WorkspaceID: in.WorkspaceID, RuntimeInstanceID: in.RuntimeInstanceID, SecretRef: in.SecretRef, Purpose: in.TargetSlot, Fingerprint: in.Fingerprint, TargetSlot: in.TargetSlot})
	if err != nil {
		return SecretBindResult{}, err
	}
	return SecretBindResult{SecretRef: bound.SecretRef, Version: bound.Version, Fingerprint: bound.Fingerprint}, nil
}

// PutManagedSecret writes the raw managed-key value through the provider's
// existing idempotent Secret path and returns its confirmed identity. The
// provider's provider-mutation journal replays one stored Secret for a retry of
// the same original operation key instead of writing a second one.
func (d *tencentDispatcher) PutManagedSecret(ctx context.Context, in PutManagedSecretIntent) (ManagedSecretResult, error) {
	secret, err := d.service.UpsertGatewaySecret(ctx, fabric.GatewaySecretInput{
		AccountID: in.AccountID, WorkspaceID: in.WorkspaceID, WorkspaceAPIKeyID: in.WorkspaceAPIKeyID,
		Fingerprint: in.Fingerprint, GatewayAPIKey: in.GatewayAPIKey,
		IdempotencyKey: in.IdempotencyKey + ":put_managed_secret",
	})
	if err != nil {
		return ManagedSecretResult{}, err
	}
	return ManagedSecretResult{SecretRef: secret.SecretRef, Version: secret.Version, Fingerprint: secret.Fingerprint}, nil
}

func (d *tencentDispatcher) EnsureResources(ctx context.Context, in ResourceIntent) (*ResourceResult, error) {
	bound, err := d.provider.ResolveAcceptedResourcePlan(in.TenantID, in.Plan)
	if err != nil {
		return nil, err
	}
	// Capacity and price checks are read-only. They must both pass, on the same
	// prepaid monthly plan, before any provider mutation is attempted.
	if _, err = d.service.MonthlyPreflight(ctx, fabric.MonthlyPreflightInput{ResourceType: "compute", PackageID: bound.PackageID, Zone: bound.Zone}); err != nil {
		return nil, err
	}
	if _, err = d.service.MonthlyPreflight(ctx, fabric.MonthlyPreflightInput{ResourceType: "storage", PackageID: bound.PackageID, SizeGB: int(in.Plan.GetCapacityGib()), Zone: bound.Zone}); err != nil {
		return nil, err
	}

	// The compute allocation is idempotent by the original operation key. A
	// lost response or restart replays this same key and observes the same CVM.
	compute, err := d.service.CreateComputeAllocation(ctx, fabric.ComputeAllocationInput{ID: in.ComputeID, AccountID: bound.AccountID, WorkspaceID: in.WorkspaceID, PackageID: bound.PackageID, NodePoolID: bound.NodePoolID, IdempotencyKey: in.OperationID + ":compute"})
	if err != nil {
		return nil, err
	}
	// A newly claimed Fabric operation returns its provisioning reservation even
	// when the asynchronous worker finishes before this read. Only a replay that
	// returned a ready allocation may advance this dispatcher to storage; this
	// keeps the first observation pending and preserves the original retry order.
	if !readyComputeStatus(compute.Status) {
		return nil, errResourceDispatchPending
	}
	current, ok := d.service.GetComputeAllocation(ctx, compute.ID)
	if !ok || !readyComputeStatus(current.Status) {
		return nil, errResourceDispatchPending
	}
	compute, err = d.provider.ReadComputeAllocation(ctx, current)
	if err != nil {
		return nil, err
	}
	if !readyComputeStatus(compute.Status) {
		return nil, errResourceDispatchPending
	}
	if err = validateTencentComputeReadback(bound, in, compute); err != nil {
		return nil, err
	}
	network, err := tencentNetworkFact(compute)
	if err != nil {
		return nil, err
	}

	storage, err := d.service.CreateStorageVolume(ctx, fabric.StorageVolumeInput{ID: in.StorageID, AccountID: bound.AccountID, WorkspaceID: in.WorkspaceID, ComputeID: compute.ID, Zone: compute.Zone, SizeGB: int(in.Plan.GetCapacityGib()), IdempotencyKey: in.OperationID + ":storage"})
	if err != nil {
		return nil, err
	}
	// A PVC can bind after creation. Journal the provider readback through
	// Fabric so attachment and a restarted runtime see the same ready volume.
	storage, err = d.service.SyncStorageVolume(ctx, storage.ID)
	if err != nil {
		return nil, err
	}
	if storage.Status != "ready" {
		return nil, errResourceDispatchPending
	}
	if err = validateTencentStorageReadback(bound, in, compute, storage); err != nil {
		return nil, err
	}
	attachment, err := d.service.CreateStorageAttachment(ctx, fabric.StorageAttachmentInput{WorkspaceID: in.WorkspaceID, ComputeID: compute.ID, VolumeID: storage.ID, IdempotencyKey: in.OperationID + ":attachment"})
	if err != nil {
		return nil, err
	}
	attachment, err = d.provider.ReadStorageAttachment(ctx, attachment, compute, storage)
	if err != nil {
		return nil, err
	}
	if attachment.Status != "attached" {
		return nil, errResourceDispatchPending
	}
	if err = validateTencentAttachmentReadback(in, compute, storage, attachment); err != nil {
		return nil, err
	}

	return &ResourceResult{
		Binding: &api.ResourceExecutionBinding{ComputeAllocationId: compute.ID, StorageVolumeId: storage.ID, DataAttachmentId: attachment.ID, DataAttachmentOperationId: attachment.OperationID, AccountId: bound.AccountID},
		Compute: compute, Storage: storage, Attachment: attachment, Network: network, ObservedAt: time.Now().UTC(),
	}, nil
}

func readyComputeStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "ready", "active":
		return true
	default:
		return false
	}
}

// validateTencentComputeReadback proves the CVM/TKE node identity and its prepaid
// monthly billing facts came from the provider, not from this Fabric process.
func validateTencentComputeReadback(bound fabric.AcceptedTencentResourcePlan, in ResourceIntent, compute fabric.ComputeAllocation) error {
	instanceID := firstNonEmptyValue(compute.InstanceID, compute.CVMInstanceID)
	if compute.ID != in.ComputeID || compute.AccountID != bound.AccountID || compute.WorkspaceID != in.WorkspaceID ||
		compute.Provider != providerTencentTKE || !readyComputeStatus(compute.Status) || compute.ProviderResourceID == "" ||
		compute.PackageID != bound.PackageID || compute.NodePoolID != bound.NodePoolID || compute.Zone != bound.Zone ||
		compute.MachineName == "" || compute.NodeName == "" || compute.PrivateIP == "" || !strings.HasPrefix(instanceID, "ins-") ||
		compute.ChargeType != "PREPAID" || compute.RenewFlag != "NOTIFY_AND_MANUAL_RENEW" || compute.Deadline == "" || compute.ProviderRequestID == "" {
		return fmt.Errorf("tencent_compute_readback_mismatch")
	}
	return nil
}

func validateTencentStorageReadback(bound fabric.AcceptedTencentResourcePlan, in ResourceIntent, compute fabric.ComputeAllocation, storage fabric.StorageVolume) error {
	if storage.ID != in.StorageID || storage.WorkspaceID != in.WorkspaceID || storage.AccountID != bound.AccountID ||
		storage.Provider != providerTencentTKE || storage.Status != "ready" || storage.ProviderResourceID == "" ||
		!strings.HasPrefix(storage.ProviderResourceID, "disk-") || storage.SizeGB != int(in.Plan.GetCapacityGib()) ||
		storage.Zone != compute.Zone || storage.DiskType == "" || storage.ProviderData["region"] != bound.Region {
		return fmt.Errorf("tencent_storage_readback_mismatch")
	}
	return nil
}

func validateTencentAttachmentReadback(in ResourceIntent, compute fabric.ComputeAllocation, storage fabric.StorageVolume, attachment fabric.StorageAttachment) error {
	if attachment.ID == "" || attachment.OperationID != in.OperationID+":attachment" || attachment.WorkspaceID != in.WorkspaceID ||
		attachment.ComputeID != compute.ID || attachment.VolumeID != storage.ID || attachment.Provider != providerTencentTKE ||
		attachment.Status != "attached" || !strings.HasPrefix(attachment.ProviderAttachmentID, "pv/") || attachment.ProviderRequestID == "" {
		return fmt.Errorf("tencent_attachment_readback_mismatch")
	}
	return nil
}

// tencentNetworkFact is the provider-authoritative TKE placement the CVM joined.
func tencentNetworkFact(compute fabric.ComputeAllocation) (*NetworkFact, error) {
	region := compute.ProviderData["region"]
	if compute.NodePoolID == "" || compute.Zone == "" || region == "" || region != strings.TrimSpace(region) {
		return nil, fmt.Errorf("tencent_network_readback_mismatch")
	}
	return &NetworkFact{ProviderReference: "tke-node-pool/" + compute.NodePoolID, Zone: compute.Zone, Region: region}, nil
}

func firstNonEmptyValue(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
