package coordination

import (
	"context"
	"slices"
	"time"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/fabric/internal/fabric"
)

type tencentServerlessDispatcher struct {
	provider *fabric.TencentServerlessProvider
}

func NewTencentServerlessDispatcher(provider *fabric.TencentServerlessProvider) ResourceDispatcher {
	return &tencentServerlessDispatcher{provider: provider}
}
func (d *tencentServerlessDispatcher) Provider() string       { return providerTencentTKEServerless }
func (d *tencentServerlessDispatcher) TenantActiveLimit() int { return d.provider.TenantActiveLimit() }

func (d *tencentServerlessDispatcher) PreflightCapacity(ctx context.Context, in CapacityPreflightIntent) (CapacityPreflightResult, error) {
	placement, err := d.provider.ResolvePlacement(in.TenantID, in.Plan)
	if err != nil {
		return CapacityPreflightResult{}, err
	}
	readback, err := d.provider.PreflightCapacity(ctx, placement)
	if err != nil {
		return CapacityPreflightResult{}, err
	}
	zones := make([]string, 0, len(readback.ZoneAvailability))
	for _, zone := range readback.ZoneAvailability {
		zones = append(zones, zone.Zone)
	}
	return CapacityPreflightResult{TargetID: placement.Target.ID, Region: placement.Target.Region, Zones: zones,
		ZoneAvailability: readback.ZoneAvailability, ObservedAt: readback.ObservedAt, NetworkIsolationReady: true}, nil
}

func (d *tencentServerlessDispatcher) EnsureResources(ctx context.Context, in ResourceIntent) (*ResourceResult, error) {
	placement, err := d.provider.ResolvePlacement(in.TenantID, in.Plan)
	if err != nil {
		return nil, err
	}
	zones := in.CapacityZones
	if len(zones) == 0 {
		readback, preflightErr := d.provider.PreflightCapacity(ctx, placement)
		err = preflightErr
		if err != nil {
			return nil, err
		}
		zones = readback.AvailableZones
	}
	volumeIntent := fabric.ServerlessVolumeIntent{Placement: placement, TenantID: in.TenantID, WorkspaceID: in.WorkspaceID, StorageID: in.StorageID, ActionID: in.OperationID}
	volume, err := d.provider.EnsureVolume(ctx, volumeIntent)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(zones, volume.Zone) {
		return nil, fabric.ErrServerlessUnavailable
	}
	account := placement.AccountID
	attachmentID := "attach_" + shortDigest(in.ResourceSetID, in.StorageID)
	attachmentOp := in.OperationID + ":attach"
	return &ResourceResult{
		Placement: placement.ApplicationPlacement(volumeIntent.Name(), []string{volume.Zone}),
		Binding: &api.ResourceExecutionBinding{ComputeAllocationId: in.ComputeID, StorageVolumeId: in.StorageID,
			DataAttachmentId: attachmentID, DataAttachmentOperationId: attachmentOp, AccountId: account},
		Compute: fabric.ComputeAllocation{ID: in.ComputeID, AccountID: account, WorkspaceID: in.WorkspaceID, PackageID: placement.Package.ID,
			Status: "ready", Provider: d.Provider(), ProviderResourceID: "super-node/" + placement.Target.ID + "/" + in.WorkspaceID, Zone: volume.Zone},
		Storage: volume,
		Attachment: fabric.StorageAttachment{ID: attachmentID, OperationID: attachmentOp, WorkspaceID: in.WorkspaceID, ComputeID: in.ComputeID,
			VolumeID: in.StorageID, Status: "attached", Provider: d.Provider(), ProviderAttachmentID: volumeIntent.Name(), ProviderRequestID: volume.ProviderRequestID},
		Network:    &NetworkFact{ProviderReference: placement.Target.ClusterID + "/" + placement.Target.Namespace, Zone: volume.Zone, Region: placement.Target.Region},
		ObservedAt: time.Now().UTC(),
	}, nil
}

func (d *tencentServerlessDispatcher) volumeIntent(in LifecycleIntent) (fabric.ServerlessVolumeIntent, error) {
	placement, err := d.provider.ResolvePlacement(in.TenantID, in.Plan)
	if err != nil {
		return fabric.ServerlessVolumeIntent{}, err
	}
	volume := fabric.ServerlessVolumeIntent{Placement: placement, TenantID: in.TenantID, WorkspaceID: in.WorkspaceID, ActionID: in.ActionID}
	if in.Current != nil {
		if in.Current.Binding.GetAccountId() != placement.AccountID || in.Current.Placement.GetFabricTargetId() != placement.Target.ID ||
			in.Current.Storage.WorkspaceID != in.WorkspaceID || in.Current.Storage.ID == "" {
			return fabric.ServerlessVolumeIntent{}, fabric.ErrLaunchStageBindingConflict
		}
		volume.StorageID = in.Current.Storage.ID
	}
	return volume, nil
}

func (d *tencentServerlessDispatcher) StopResources(ctx context.Context, in StopResourcesIntent) (StopResourcesResult, error) {
	volume, err := d.volumeIntent(in)
	if err != nil {
		return StopResourcesResult{}, err
	}
	absent, err := d.provider.PodsAbsent(ctx, volume, true)
	return StopResourcesResult{PodAbsent: absent}, err
}

func (d *tencentServerlessDispatcher) StartResources(ctx context.Context, in StartResourcesIntent) (StartResourcesResult, error) {
	return d.activate(ctx, in, false)
}

func (d *tencentServerlessDispatcher) RestoreResources(ctx context.Context, in RestoreResourcesIntent) (RestoreResourcesResult, error) {
	return d.activate(ctx, in, true)
}

func (d *tencentServerlessDispatcher) activate(ctx context.Context, in LifecycleIntent, restore bool) (StartResourcesResult, error) {
	volume, err := d.volumeIntent(in)
	if err != nil {
		return StartResourcesResult{}, err
	}
	readback, err := d.provider.PreflightCapacity(ctx, volume.Placement)
	if err != nil {
		return StartResourcesResult{}, err
	}
	var storage fabric.StorageVolume
	if restore {
		storage, err = d.provider.RestoreVolume(ctx, volume, in.Archive)
	} else {
		storage, err = d.provider.ReadVolume(ctx, volume)
		if err == nil && storage.ProviderRequestID != in.Current.Storage.ProviderRequestID {
			err = fabric.ErrLaunchStageBindingConflict
		}
	}
	if err != nil {
		return StartResourcesResult{}, err
	}
	if !slices.Contains(readback.AvailableZones, storage.Zone) {
		if !restore {
			return StartResourcesResult{}, fabric.ErrServerlessCapacityRejected
		}
		return StartResourcesResult{}, fabric.ErrServerlessUnavailable
	}
	result := *in.Current
	result.Storage = storage
	result.Placement = volume.Placement.ApplicationPlacement(volume.Name(), []string{storage.Zone})
	result.Attachment.ProviderRequestID = storage.ProviderRequestID
	result.Compute.Zone = storage.Zone
	network := *result.Network
	network.Zone = storage.Zone
	result.Network = &network
	result.ObservedAt = time.Now().UTC()
	return StartResourcesResult{Resources: &result}, nil
}

func (d *tencentServerlessDispatcher) ArchiveResources(ctx context.Context, in ArchiveResourcesIntent) (ArchiveResourcesResult, error) {
	volume, err := d.volumeIntent(in)
	if err != nil {
		return ArchiveResourcesResult{}, err
	}
	fact, err := d.provider.ArchiveVolume(ctx, volume, in.Current.Storage, in.ArchiveAttempt)
	return ArchiveResourcesResult{Archive: fact, PodAbsent: err == nil}, err
}

func (d *tencentServerlessDispatcher) GetArchiveDownloadUrl(ctx context.Context, in ArchiveDownloadIntent) (ArchiveDownloadResult, error) {
	volume, err := d.volumeIntent(in)
	if err != nil {
		return ArchiveDownloadResult{}, err
	}
	url, expiry, err := d.provider.ArchiveDownload(ctx, volume, in.Archive)
	return ArchiveDownloadResult{URL: url, ExpiresAt: expiry}, err
}

func (d *tencentServerlessDispatcher) BindSecret(ctx context.Context, in SecretBindIntent) (SecretBindResult, error) {
	bound, err := d.provider.BindWorkspaceApplicationSecret(ctx, in.FabricTargetID, fabric.SecretBindInput{AccountID: in.AccountID,
		WorkspaceID: in.WorkspaceID, RuntimeInstanceID: in.RuntimeInstanceID, SecretRef: in.SecretRef, Fingerprint: in.Fingerprint, TargetSlot: in.TargetSlot, Purpose: in.TargetSlot})
	return SecretBindResult{SecretRef: bound.SecretRef, Version: bound.Version, Fingerprint: bound.Fingerprint}, err
}

func (d *tencentServerlessDispatcher) PutManagedSecret(ctx context.Context, in PutManagedSecretIntent) (ManagedSecretResult, error) {
	secret, err := d.provider.ConfirmManagedSecret(ctx, in.FabricTargetID, fabric.GatewaySecretInput{
		AccountID: in.AccountID, WorkspaceID: in.WorkspaceID, WorkspaceAPIKeyID: in.WorkspaceAPIKeyID,
		Fingerprint: in.Fingerprint, GatewayAPIKey: in.GatewayAPIKey, IdempotencyKey: in.IdempotencyKey})
	return ManagedSecretResult{SecretRef: secret.SecretRef, Version: secret.Version, Fingerprint: secret.Fingerprint}, err
}

func (d *tencentServerlessDispatcher) RenewResource(context.Context, ResourceRenewalIntent) (ResourceRenewalResult, error) {
	return ResourceRenewalResult{}, errLifecycleUnsupported
}

func (d *tencentServerlessDispatcher) ResizeResources(context.Context, ResourceResizeIntent) (ResourceResizeResult, error) {
	return ResourceResizeResult{}, ErrResizeRejected
}

func (d *tencentServerlessDispatcher) DeleteResource(ctx context.Context, in ResourceDeletionIntent, kind string) (ResourceDeletionFact, error) {
	fact := ResourceDeletionFact{Kind: kind, State: DeletionStateUnknown}
	volume, err := d.volumeIntent(LifecycleIntent{TenantID: in.TenantID, WorkspaceID: in.WorkspaceID, ActionID: in.OperationID, Plan: in.Plan, Current: in.Current})
	if err != nil || in.Current == nil {
		return fact, fabric.ErrLaunchStageBindingConflict
	}
	var absent bool
	if kind == DeletionKindRuntime {
		absent, err = d.provider.DeleteWorkspaceRuntimeObjects(ctx, volume)
	} else {
		absent, err = d.provider.PodsAbsent(ctx, volume, false)
	}
	if err != nil {
		return fact, err
	}
	if !absent {
		fact.State = DeletionStatePending
		return fact, nil
	}
	switch kind {
	case DeletionKindRuntime:
		fact.ResourceID = in.WorkspaceID
	case DeletionKindSecret:
		fact.ResourceID = in.WorkspaceID
		if err = d.provider.DeleteManagedSecret(ctx, volume); err != nil {
			return fact, err
		}
	case DeletionKindAttachment:
		fact.ResourceID = in.AttachmentID
	case DeletionKindStorage:
		fact.ResourceID = in.StorageID
		if err = d.provider.ReleaseVolume(ctx, volume, in.Current.Storage); err != nil {
			return fact, err
		}
		for _, archive := range in.Archives {
			if err = d.provider.DeleteArchive(ctx, volume, archive); err != nil {
				return fact, err
			}
		}
	case DeletionKindCompute:
		fact.ResourceID = in.ComputeID
	default:
		return fact, errLifecycleUnsupported
	}
	fact.State, fact.ProviderStatus, fact.EvidenceRef, fact.ObservedAt = DeletionStateAbsent, "absent", in.OperationID+":"+kind, time.Now().UTC()
	return fact, nil
}
