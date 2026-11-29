package coordination

import (
	"context"
	"fmt"

	"opl-cloud/services/fabric/internal/fabric"
)

// StopResources stops the compute of one accepted resource set and retains the
// volume, through the same local provider the HTTP runtime routes use.
//
// The local substrate owns the same three-state lifecycle as the hosted one:
// the container stops, the project-quota directory stays, and the start
// reattaches the very same directory.
func (d *localDispatcher) StopResources(ctx context.Context, in ResourceStopIntent) (ResourceStopFact, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Current.Compute.ID == "" || in.Current.Storage.ID == "" {
		return ResourceStopFact{}, fmt.Errorf("local_lifecycle_intent_incomplete")
	}
	result, err := d.provider.StopWorkspaceCompute(ctx, fabric.WorkspaceStopInput{
		AccountID:              in.Current.Binding.GetAccountId(),
		WorkspaceID:            in.WorkspaceID,
		Compute:                in.Current.Compute,
		Volume:                 in.Current.Storage,
		Attachment:             in.Current.Attachment,
		HotRetentionDeadlineAt: in.HotRetentionDeadlineAt,
		IdempotencyKey:         in.IdempotencyKey,
		Mutate:                 in.Mutate,
	})
	if err != nil {
		return ResourceStopFact{}, err
	}
	return ResourceStopFact{
		Provider: result.Provider, ComputeID: result.ComputeID, VolumeID: result.VolumeID,
		ComputeProviderReference: result.ComputeProviderReference, VolumeProviderReference: result.VolumeProviderReference,
		ComputeStopped: result.ComputeStopped, VolumeRetained: result.VolumeRetained,
		HotRetentionDeadlineAt: result.HotRetentionDeadlineAt, DispatchState: result.DispatchState,
		ProviderStatus: result.ProviderStatus, EvidenceRef: result.EvidenceRef, ObservedAt: result.ObservedAt,
	}, nil
}

// StartResources restarts the stopped runtime container on the retained
// project-quota volume.
func (d *localDispatcher) StartResources(ctx context.Context, in ResourceStartIntent) (ResourceStartFact, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Current.Compute.ID == "" || in.Current.Storage.ID == "" {
		return ResourceStartFact{}, fmt.Errorf("local_lifecycle_intent_incomplete")
	}
	result, err := d.provider.StartWorkspaceCompute(ctx, fabric.WorkspaceStartInput{
		AccountID:      in.Current.Binding.GetAccountId(),
		WorkspaceID:    in.WorkspaceID,
		Compute:        in.Current.Compute,
		Volume:         in.Current.Storage,
		Attachment:     in.Current.Attachment,
		IdempotencyKey: in.IdempotencyKey,
		Mutate:         in.Mutate,
	})
	if err != nil {
		return ResourceStartFact{}, err
	}
	return ResourceStartFact{
		Provider: result.Provider, ComputeID: result.ComputeID, VolumeID: result.VolumeID,
		ComputeProviderReference: result.ComputeProviderReference, VolumeProviderReference: result.VolumeProviderReference,
		ComputeRunning: result.ComputeRunning, VolumeReattached: result.VolumeReattached,
		DispatchState: result.DispatchState, ProviderStatus: result.ProviderStatus,
		EvidenceRef: result.EvidenceRef, ObservedAt: result.ObservedAt,
	}, nil
}

// ReleaseResources releases the retained project-quota volume.
func (d *localDispatcher) ReleaseResources(ctx context.Context, in ResourceReleaseIntent) (ResourceReleaseFact, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Current.Storage.ID == "" {
		return ResourceReleaseFact{}, fmt.Errorf("local_lifecycle_intent_incomplete")
	}
	result, err := d.provider.ReleaseWorkspaceVolume(ctx, fabric.WorkspaceReleaseInput{
		AccountID:      in.Current.Binding.GetAccountId(),
		WorkspaceID:    in.WorkspaceID,
		Compute:        in.Current.Compute,
		Volume:         in.Current.Storage,
		Attachment:     in.Current.Attachment,
		ObligationID:   in.ObligationID,
		IdempotencyKey: in.IdempotencyKey,
		Mutate:         in.Mutate,
	})
	if err != nil {
		return ResourceReleaseFact{}, err
	}
	return ResourceReleaseFact{
		Provider: result.Provider, VolumeID: result.VolumeID, VolumeProviderReference: result.VolumeProviderReference,
		VolumeAbsent: result.VolumeAbsent, DispatchState: result.DispatchState,
		ProviderStatus: result.ProviderStatus, EvidenceRef: result.EvidenceRef, ObservedAt: result.ObservedAt,
	}, nil
}

// The transitional prepaid CVM NodePool adapter owns no hot-retention
// lifecycle: its compute is a prepaid monthly instance and its volume a
// prepaid CBS disk, so there is no retained pay-as-you-go volume to stop on,
// restart on, or release. The adapter refuses the converged lifecycle instead
// of inventing a second one for the same substrate.
func (d *tencentDispatcher) StopResources(context.Context, ResourceStopIntent) (ResourceStopFact, error) {
	return ResourceStopFact{}, fmt.Errorf("%w: the transitional prepaid provider owns no hot-retention lifecycle", fabric.ErrLifecycleUnsupported)
}

func (d *tencentDispatcher) StartResources(context.Context, ResourceStartIntent) (ResourceStartFact, error) {
	return ResourceStartFact{}, fmt.Errorf("%w: the transitional prepaid provider owns no hot-retention lifecycle", fabric.ErrLifecycleUnsupported)
}

func (d *tencentDispatcher) ReleaseResources(context.Context, ResourceReleaseIntent) (ResourceReleaseFact, error) {
	return ResourceReleaseFact{}, fmt.Errorf("%w: the transitional prepaid provider owns no hot-retention lifecycle", fabric.ErrLifecycleUnsupported)
}

// serverlessDispatcher dispatches against the converged hosted substrate.
//
// Every provider call it owns is refused by the adapter until the TKE
// Serverless Pod client exists. The owner-level lifecycle, its epoch and
// one-send fences and its readback discipline are real and run here: the
// refusal is a provider fact, not an owner fact.
type serverlessDispatcher struct {
	service  *fabric.Service
	provider *fabric.TencentServerlessProvider
}

// NewServerlessDispatcher uses the same Fabric service and serverless
// provider as the process's HTTP runtime routes.
func NewServerlessDispatcher(service *fabric.Service, provider *fabric.TencentServerlessProvider) ResourceDispatcher {
	if service == nil || provider == nil {
		return nil
	}
	return &serverlessDispatcher{service: service, provider: provider}
}

func (d *serverlessDispatcher) Provider() string { return providerTencentTKEServerless }

func (d *serverlessDispatcher) EnsureResources(context.Context, ResourceIntent) (*ResourceResult, error) {
	return nil, fabric.ErrTencentServerlessUnwired
}

func (d *serverlessDispatcher) BindSecret(context.Context, SecretBindIntent) (SecretBindResult, error) {
	return SecretBindResult{}, fabric.ErrTencentServerlessUnwired
}

func (d *serverlessDispatcher) PutManagedSecret(context.Context, PutManagedSecretIntent) (ManagedSecretResult, error) {
	return ManagedSecretResult{}, fabric.ErrTencentServerlessUnwired
}

func (d *serverlessDispatcher) DeleteResource(context.Context, ResourceDeletionIntent, string) (ResourceDeletionFact, error) {
	return ResourceDeletionFact{}, fabric.ErrTencentServerlessUnwired
}

func (d *serverlessDispatcher) RenewResource(context.Context, ResourceRenewalIntent) (ResourceRenewalResult, error) {
	return ResourceRenewalResult{}, fabric.ErrTencentServerlessUnwired
}

func (d *serverlessDispatcher) ResizeResources(context.Context, ResourceResizeIntent) (ResourceResizeResult, error) {
	return ResourceResizeResult{}, fabric.ErrTencentServerlessUnwired
}

// StopResources dispatches the hot-retention stop against the serverless
// adapter. The adapter owns the Super Node Pod termination and its confirmed
// pod_absent readback, and refuses while that client is missing.
func (d *serverlessDispatcher) StopResources(ctx context.Context, in ResourceStopIntent) (ResourceStopFact, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Current.Compute.ID == "" || in.Current.Storage.ID == "" {
		return ResourceStopFact{}, fmt.Errorf("serverless_lifecycle_intent_incomplete")
	}
	result, err := d.provider.StopWorkspaceCompute(ctx, fabric.WorkspaceStopInput{
		AccountID:              in.Current.Binding.GetAccountId(),
		WorkspaceID:            in.WorkspaceID,
		Compute:                in.Current.Compute,
		Volume:                 in.Current.Storage,
		Attachment:             in.Current.Attachment,
		HotRetentionDeadlineAt: in.HotRetentionDeadlineAt,
		IdempotencyKey:         in.IdempotencyKey,
		Mutate:                 in.Mutate,
	})
	if err != nil {
		return ResourceStopFact{}, err
	}
	return ResourceStopFact{
		Provider: result.Provider, ComputeID: result.ComputeID, VolumeID: result.VolumeID,
		ComputeProviderReference: result.ComputeProviderReference, VolumeProviderReference: result.VolumeProviderReference,
		ComputeStopped: result.ComputeStopped, VolumeRetained: result.VolumeRetained,
		HotRetentionDeadlineAt: result.HotRetentionDeadlineAt, DispatchState: result.DispatchState,
		ProviderStatus: result.ProviderStatus, EvidenceRef: result.EvidenceRef, ObservedAt: result.ObservedAt,
	}, nil
}

// StartResources dispatches the hot-retention start against the serverless
// adapter.
func (d *serverlessDispatcher) StartResources(ctx context.Context, in ResourceStartIntent) (ResourceStartFact, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Current.Compute.ID == "" || in.Current.Storage.ID == "" {
		return ResourceStartFact{}, fmt.Errorf("serverless_lifecycle_intent_incomplete")
	}
	result, err := d.provider.StartWorkspaceCompute(ctx, fabric.WorkspaceStartInput{
		AccountID:      in.Current.Binding.GetAccountId(),
		WorkspaceID:    in.WorkspaceID,
		Compute:        in.Current.Compute,
		Volume:         in.Current.Storage,
		Attachment:     in.Current.Attachment,
		IdempotencyKey: in.IdempotencyKey,
		Mutate:         in.Mutate,
	})
	if err != nil {
		return ResourceStartFact{}, err
	}
	return ResourceStartFact{
		Provider: result.Provider, ComputeID: result.ComputeID, VolumeID: result.VolumeID,
		ComputeProviderReference: result.ComputeProviderReference, VolumeProviderReference: result.VolumeProviderReference,
		ComputeRunning: result.ComputeRunning, VolumeReattached: result.VolumeReattached,
		DispatchState: result.DispatchState, ProviderStatus: result.ProviderStatus,
		EvidenceRef: result.EvidenceRef, ObservedAt: result.ObservedAt,
	}, nil
}

// ReleaseResources dispatches the retained volume release against the
// serverless adapter.
func (d *serverlessDispatcher) ReleaseResources(ctx context.Context, in ResourceReleaseIntent) (ResourceReleaseFact, error) {
	if in.Current == nil || in.Current.Binding == nil || in.Current.Storage.ID == "" {
		return ResourceReleaseFact{}, fmt.Errorf("serverless_lifecycle_intent_incomplete")
	}
	result, err := d.provider.ReleaseWorkspaceVolume(ctx, fabric.WorkspaceReleaseInput{
		AccountID:      in.Current.Binding.GetAccountId(),
		WorkspaceID:    in.WorkspaceID,
		Compute:        in.Current.Compute,
		Volume:         in.Current.Storage,
		Attachment:     in.Current.Attachment,
		ObligationID:   in.ObligationID,
		IdempotencyKey: in.IdempotencyKey,
		Mutate:         in.Mutate,
	})
	if err != nil {
		return ResourceReleaseFact{}, err
	}
	return ResourceReleaseFact{
		Provider: result.Provider, VolumeID: result.VolumeID, VolumeProviderReference: result.VolumeProviderReference,
		VolumeAbsent: result.VolumeAbsent, DispatchState: result.DispatchState,
		ProviderStatus: result.ProviderStatus, EvidenceRef: result.EvidenceRef, ObservedAt: result.ObservedAt,
	}, nil
}
