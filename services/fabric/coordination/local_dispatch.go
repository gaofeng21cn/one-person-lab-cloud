package coordination

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/fabric/internal/fabric"
)

type localDispatcher struct {
	service  *fabric.Service
	provider *fabric.LocalDockerProvider
}

// NewLocalDispatcher uses the exact same service and provider as Fabric's HTTP
// runtime routes, preserving their existing operation store and resource maps.
func NewLocalDispatcher(service *fabric.Service, provider *fabric.LocalDockerProvider) ResourceDispatcher {
	if service == nil || provider == nil {
		return nil
	}
	return &localDispatcher{service: service, provider: provider}
}

func (d *localDispatcher) Provider() string { return providerLocalDocker }

func (d *localDispatcher) resolvePlanSKUs(_ string, vcpus, memoryMiB, capacityGiB int32) (string, string, bool) {
	return d.provider.ResolvePlanSKUs(vcpus, memoryMiB, capacityGiB)
}

// DeleteResource releases one kind of the accepted resource set through the same
// internal Fabric service and provider the HTTP runtime routes use.
func (d *localDispatcher) DeleteResource(ctx context.Context, in ResourceDeletionIntent, kind string) (ResourceDeletionFact, error) {
	fact, err := deleteResourceFromOwnSurface(ctx, d.service, in, kind)
	if err == nil && fact.State == DeletionStateAbsent && kind == DeletionKindStorage && len(in.Archives) > 0 {
		err = d.provider.DeleteLocalArchives(in.TenantID, in.WorkspaceID, in.Archives)
	}
	return fact, err
}

// RenewResource refuses a prepaid renewal. The local Docker provider owns no
// prepaid provider period, so there is no provider deadline for it to extend;
// the Workspace owner keeps the only period fact of a zero-charge workspace.
// The coordination service already refuses a zero-charge resource set before
// dispatch, so this method only keeps the interface one provider per process.
func (d *localDispatcher) RenewResource(context.Context, ResourceRenewalIntent) (ResourceRenewalResult, error) {
	return ResourceRenewalResult{}, status.Error(codes.FailedPrecondition, "local Docker resources own no prepaid provider period to renew")
}

// ResizeResources executes storage expansion and/or compute package rebinding on the local-docker provider.
func (d *localDispatcher) ResizeResources(ctx context.Context, in ResourceResizeIntent) (ResourceResizeResult, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Source == nil || in.Target == nil || in.ExecutionPlan == nil {
		return ResourceResizeResult{}, fmt.Errorf("%w: incomplete local resize intent", ErrResizeRejected)
	}
	bound, err := d.provider.ResolveAcceptedResourcePlan(in.TenantID, in.Target)
	if err != nil {
		return ResourceResizeResult{}, fmt.Errorf("%w: %v", ErrResizeRejected, err)
	}
	updated := *in.Current
	binding := proto.Clone(in.Current.Binding).(*api.ResourceExecutionBinding)
	storageExpanded := false

	if in.ExecutionPlan.GetStorageAction() == api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND {
		expanded, err := d.provider.ExpandStorageVolume(ctx, updated.Storage, int(in.Target.GetCapacityGib()), int(in.Source.GetCapacityGib()))
		if err != nil {
			if errors.Is(err, fabric.ErrStorageShrinkUnsupported) {
				return ResourceResizeResult{}, fmt.Errorf("%w: %v", ErrResizeRejected, err)
			}
			return ResourceResizeResult{}, err
		}
		storageExpanded = true
		updated.Storage = expanded
	}

	if in.Target.GetComputePlanId() != in.Source.GetComputePlanId() || in.Target.GetVcpus() != in.Source.GetVcpus() || in.Target.GetMemoryMib() != in.Source.GetMemoryMib() {
		resizedCompute, err := d.provider.ResizeComputeAllocation(ctx, updated.Compute, bound.PackageID)
		if err != nil {
			if storageExpanded {
				return ResourceResizeResult{StorageExpanded: true}, fmt.Errorf("%w: %v", ErrIrreversibleStorageExpanded, err)
			}
			if errors.Is(err, fabric.ErrUnsupportedComputePackage) {
				return ResourceResizeResult{}, fmt.Errorf("%w: %v", ErrResizeRejected, err)
			}
			return ResourceResizeResult{}, err
		}
		updated.Compute = resizedCompute
	}

	att, err := d.provider.ReadStorageAttachment(ctx, updated.Attachment, updated.Compute, updated.Storage)
	if err != nil {
		if storageExpanded {
			return ResourceResizeResult{StorageExpanded: true}, fmt.Errorf("%w: %v", ErrIrreversibleStorageExpanded, err)
		}
		return ResourceResizeResult{}, err
	}
	binding.AccountId = bound.AccountID
	binding.ComputeAllocationId = updated.Compute.ID
	binding.StorageVolumeId = updated.Storage.ID
	updated.Binding = binding
	updated.Attachment = att
	updated.Network = &NetworkFact{ProviderReference: updated.Compute.ProviderResourceID, Zone: updated.Compute.Zone}
	updated.ObservedAt = time.Now().UTC()
	return ResourceResizeResult{Result: &updated, StorageExpanded: storageExpanded}, nil
}

func (d *localDispatcher) BindSecret(ctx context.Context, in SecretBindIntent) (SecretBindResult, error) {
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
func (d *localDispatcher) PutManagedSecret(ctx context.Context, in PutManagedSecretIntent) (ManagedSecretResult, error) {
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

func (d *localDispatcher) EnsureResources(ctx context.Context, in ResourceIntent) (*ResourceResult, error) {
	bound, err := d.provider.ResolveAcceptedResourcePlan(in.TenantID, in.Plan)
	if err != nil {
		return nil, err
	}
	// The quota preflight must pass before even the free Docker network is
	// dispatched, so an unsupported host cannot leave a partial allocation.
	if _, err = d.service.MonthlyPreflight(ctx, fabric.MonthlyPreflightInput{ResourceType: "storage", PackageID: bound.PackageID, SizeGB: int(in.Plan.GetCapacityGib()), Zone: "local"}); err != nil {
		return nil, err
	}
	compute, err := d.service.CreateComputeAllocation(ctx, fabric.ComputeAllocationInput{ID: in.ComputeID, AccountID: bound.AccountID, WorkspaceID: in.WorkspaceID, PackageID: bound.PackageID, NodePoolID: bound.NodePoolID, IdempotencyKey: in.OperationID + ":compute"})
	if err != nil {
		return nil, err
	}
	// Compute uses the provider's existing asynchronous operation. Returning
	// pending lets the next original-order reconcile observe it without a second
	// create or a new workflow worker.
	compute, ok := d.service.GetComputeAllocation(ctx, compute.ID)
	if !ok || compute.Status != "running" {
		return nil, fmt.Errorf("local_compute_pending")
	}
	compute, err = d.provider.ReadComputeAllocation(ctx, compute)
	if err != nil {
		return nil, err
	}
	if compute.ID != in.ComputeID || compute.AccountID != bound.AccountID || compute.WorkspaceID != in.WorkspaceID || compute.Status != "running" || compute.ProviderResourceID == "" {
		return nil, fmt.Errorf("local_compute_readback_mismatch")
	}
	storage, err := d.service.CreateStorageVolume(ctx, fabric.StorageVolumeInput{ID: in.StorageID, AccountID: bound.AccountID, WorkspaceID: in.WorkspaceID, ComputeID: compute.ID, Zone: compute.Zone, SizeGB: int(in.Plan.GetCapacityGib()), IdempotencyKey: in.OperationID + ":storage"})
	if err != nil {
		return nil, err
	}
	storage, err = d.provider.ReadStorageVolume(ctx, storage)
	if err != nil {
		return nil, err
	}
	if storage.ID != in.StorageID || storage.AccountID != bound.AccountID || storage.WorkspaceID != in.WorkspaceID || storage.Status != "ready" || storage.ProviderResourceID == "" {
		return nil, fmt.Errorf("local_storage_readback_mismatch")
	}
	attachment, err := d.service.CreateStorageAttachment(ctx, fabric.StorageAttachmentInput{WorkspaceID: in.WorkspaceID, ComputeID: compute.ID, VolumeID: storage.ID, IdempotencyKey: in.OperationID + ":attachment"})
	if err != nil {
		return nil, err
	}
	attachment, err = d.provider.ReadStorageAttachment(ctx, attachment, compute, storage)
	if err != nil {
		return nil, err
	}
	if attachment.ID == "" || attachment.OperationID != in.OperationID+":attachment" || attachment.WorkspaceID != in.WorkspaceID || attachment.ComputeID != compute.ID || attachment.VolumeID != storage.ID || attachment.Status != "attached" || attachment.ProviderAttachmentID == "" {
		return nil, fmt.Errorf("local_attachment_readback_mismatch")
	}
	// The local compute's provider reference is the Docker network the order
	// joined; that is the provider-authoritative network fact for this set.
	network := &NetworkFact{ProviderReference: compute.ProviderResourceID, Zone: compute.Zone}
	return &ResourceResult{Binding: &api.ResourceExecutionBinding{ComputeAllocationId: compute.ID, StorageVolumeId: storage.ID, DataAttachmentId: attachment.ID, DataAttachmentOperationId: attachment.OperationID, AccountId: bound.AccountID}, Compute: compute, Storage: storage, Attachment: attachment, Network: network, ObservedAt: time.Now().UTC()}, nil
}
