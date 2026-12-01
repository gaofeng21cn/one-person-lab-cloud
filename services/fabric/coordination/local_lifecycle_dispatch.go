package coordination

import (
	"context"
	"time"

	"opl-cloud/services/fabric/internal/fabric"
)

func (d *localDispatcher) PreflightCapacity(ctx context.Context, in CapacityPreflightIntent) (CapacityPreflightResult, error) {
	bound, err := d.provider.ResolveAcceptedResourcePlan(in.TenantID, in.Plan)
	if err != nil {
		return CapacityPreflightResult{}, err
	}
	for _, kind := range []string{"storage", "compute"} {
		if _, err = d.provider.MonthlyPreflight(ctx, fabric.MonthlyPreflightInput{ResourceType: kind, PackageID: bound.PackageID,
			SizeGB: int(in.Plan.GetCapacityGib()), Zone: "local"}); err != nil {
			return CapacityPreflightResult{}, err
		}
	}
	return CapacityPreflightResult{TargetID: "local", Region: "local", Zones: []string{"local"},
		ZoneAvailability: []fabric.ServerlessCapacityZone{{Zone: "local", Available: true}}, ObservedAt: time.Now().UTC(), NetworkIsolationReady: true}, nil
}

func (d *localDispatcher) StopResources(ctx context.Context, in StopResourcesIntent) (StopResourcesResult, error) {
	absent, err := d.provider.LocalWorkspacePodsAbsent(ctx, in.Current.Binding.GetAccountId(), in.WorkspaceID, true)
	return StopResourcesResult{PodAbsent: absent}, err
}

func (d *localDispatcher) StartResources(ctx context.Context, in StartResourcesIntent) (StartResourcesResult, error) {
	current := *in.Current
	compute, err := d.provider.ReadComputeAllocation(ctx, current.Compute)
	if err != nil {
		return StartResourcesResult{}, err
	}
	volume, err := d.provider.ReadStorageVolume(ctx, current.Storage)
	if err != nil {
		return StartResourcesResult{}, err
	}
	if compute.Status != "running" || volume.Status != "ready" {
		return StartResourcesResult{}, fabric.ErrServerlessPending
	}
	current.Compute, current.Storage, current.ObservedAt = compute, volume, time.Now().UTC()
	return StartResourcesResult{Resources: &current}, nil
}

func (d *localDispatcher) ArchiveResources(ctx context.Context, in ArchiveResourcesIntent) (ArchiveResourcesResult, error) {
	fact, err := d.provider.ArchiveLocalVolume(ctx, in.TenantID, in.ActionID, in.Current.Storage)
	return ArchiveResourcesResult{Archive: fact, PodAbsent: err == nil}, err
}

func (d *localDispatcher) RestoreResources(ctx context.Context, in RestoreResourcesIntent) (RestoreResourcesResult, error) {
	_, err := d.provider.RestoreLocalVolume(ctx, in.TenantID, in.Current.Storage, in.Archive)
	if err != nil {
		return RestoreResourcesResult{}, err
	}
	return d.StartResources(ctx, in)
}

func (*localDispatcher) GetArchiveDownloadUrl(context.Context, ArchiveDownloadIntent) (ArchiveDownloadResult, error) {
	return ArchiveDownloadResult{}, fabric.ErrLocalArchiveDownload
}
