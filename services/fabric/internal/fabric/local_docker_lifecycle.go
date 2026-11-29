package fabric

import (
	"context"
	"errors"
	"fmt"
	"strings"

	mobyclient "github.com/moby/moby/client"

	contracts "opl-cloud/packages/contracts/go"
)

// StopWorkspaceCompute stops the Workspace's runtime container and keeps its
// project-quota volume.
//
// The local substrate owns the same three-state lifecycle as the hosted one:
// the container stops, the project-quota directory stays, and the start
// reattaches the very same directory. The stop never touches the volume, so
// the retained data is the same bytes the running Workspace had.
func (p *LocalDockerProvider) StopWorkspaceCompute(ctx context.Context, in WorkspaceStopInput) (WorkspaceStopResult, error) {
	result := WorkspaceStopResult{
		Provider: "local-docker", ComputeID: in.Compute.ID, VolumeID: in.Volume.ID,
		HotRetentionDeadlineAt: in.HotRetentionDeadlineAt,
	}
	if err := validateLocalDockerLifecycleIdentity(in.AccountID, in.WorkspaceID, in.Compute, in.Volume); err != nil {
		return result, err
	}
	if in.HotRetentionDeadlineAt.IsZero() {
		return result, fmt.Errorf("local_docker_lifecycle_retention_deadline_required")
	}
	container, exists, err := p.inspectContainer(ctx, localRuntimeName(in.WorkspaceID))
	if err != nil {
		return result, err
	}
	if exists {
		if err = verifyLocalDockerLifecycleOwnership(container, in.WorkspaceID, in.Compute.ID, in.Volume.ID); err != nil {
			return result, err
		}
	}
	switch {
	case !exists:
		// The runtime container is gone: the local compute no longer runs.
		result.ComputeStopped = true
		result.ProviderStatus = "absent"
	case container.State.Running:
		if !in.Mutate {
			// The mutation for this epoch was already sent. Only a readback
			// may resolve it, so no second stop is dispatched.
			result.DispatchState = contracts.WorkspaceDeleteOutcomeUnconfirmedSend
			result.ProviderStatus = container.State.Status
			result.EvidenceRef = providerRequestID("docker-runtime-stop", in.WorkspaceID)
			result.ObservedAt = p.now().UTC()
			return result, nil
		}
		if err = p.docker.ContainerStop(ctx, container.ID, mobyclient.ContainerStopOptions{}); err != nil {
			return result, err
		}
		container, exists, err = p.inspectContainer(ctx, localRuntimeName(in.WorkspaceID))
		if err != nil {
			return result, err
		}
		if !exists || container.State.Running {
			// The stop may still be landing. The owner reads back again
			// instead of reporting a compute that is gone.
			result.DispatchState = contracts.WorkspaceDeleteOutcomeUnconfirmedSend
			result.ProviderStatus = "stop_pending"
			result.EvidenceRef = providerRequestID("docker-runtime-stop", in.WorkspaceID)
			result.ObservedAt = p.now().UTC()
			return result, nil
		}
		result.ComputeStopped = true
		result.ProviderStatus = container.State.Status
	default:
		// The container exists but does not run: the compute is already
		// stopped and the readback alone proves it.
		result.ComputeStopped = true
		result.ProviderStatus = container.State.Status
	}
	retained, err := p.ReadStorageVolume(ctx, in.Volume)
	if err != nil {
		if errors.Is(err, ErrWorkspaceLaunchResourceAbsent) {
			result.ProviderStatus = result.ProviderStatus + ":volume_absent"
			result.ObservedAt = p.now().UTC()
			return result, nil
		}
		return result, err
	}
	result.VolumeRetained = true
	result.VolumeProviderReference = retained.ProviderResourceID
	result.ComputeProviderReference = in.Compute.ProviderResourceID
	result.EvidenceRef = providerRequestID("docker-runtime-stop", in.WorkspaceID)
	result.ObservedAt = p.now().UTC()
	return result, nil
}

// StartWorkspaceCompute restarts the Workspace's runtime container on the
// retained volume. The container keeps its bind mount, so the restarted
// compute reads the very same project-quota directory the stop retained.
func (p *LocalDockerProvider) StartWorkspaceCompute(ctx context.Context, in WorkspaceStartInput) (WorkspaceStartResult, error) {
	result := WorkspaceStartResult{Provider: "local-docker", ComputeID: in.Compute.ID, VolumeID: in.Volume.ID}
	if err := validateLocalDockerLifecycleIdentity(in.AccountID, in.WorkspaceID, in.Compute, in.Volume); err != nil {
		return result, err
	}
	container, exists, err := p.inspectContainer(ctx, localRuntimeName(in.WorkspaceID))
	if err != nil {
		return result, err
	}
	if !exists {
		return result, fmt.Errorf("local_docker_runtime_absent")
	}
	if err = verifyLocalDockerLifecycleOwnership(container, in.WorkspaceID, in.Compute.ID, in.Volume.ID); err != nil {
		return result, err
	}
	if !container.State.Running {
		if !in.Mutate {
			result.DispatchState = contracts.WorkspaceDeleteOutcomeUnconfirmedSend
			result.ProviderStatus = container.State.Status
			result.EvidenceRef = providerRequestID("docker-runtime-start", in.WorkspaceID)
			result.ObservedAt = p.now().UTC()
			return result, nil
		}
		if err = p.docker.ContainerStart(ctx, container.ID, mobyclient.ContainerStartOptions{}); err != nil {
			return result, err
		}
		container, exists, err = p.inspectContainer(ctx, localRuntimeName(in.WorkspaceID))
		if err != nil {
			return result, err
		}
		if !exists || !container.State.Running {
			result.DispatchState = contracts.WorkspaceDeleteOutcomeUnconfirmedSend
			result.ProviderStatus = "start_pending"
			result.EvidenceRef = providerRequestID("docker-runtime-start", in.WorkspaceID)
			result.ObservedAt = p.now().UTC()
			return result, nil
		}
	}
	paths, err := p.storagePaths(in.WorkspaceID)
	if err != nil {
		return result, err
	}
	if !runtimeWritableBindPresent(container, paths.Data, "/data") {
		return result, fmt.Errorf("local_docker_runtime_storage_binding_mismatch")
	}
	retained, err := p.ReadStorageVolume(ctx, in.Volume)
	if err != nil {
		return result, err
	}
	result.ComputeRunning = true
	result.VolumeReattached = true
	result.VolumeProviderReference = retained.ProviderResourceID
	result.ComputeProviderReference = in.Compute.ProviderResourceID
	result.ProviderStatus = container.State.Status
	result.EvidenceRef = providerRequestID("docker-runtime-start", in.WorkspaceID)
	result.ObservedAt = p.now().UTC()
	return result, nil
}

// ReleaseWorkspaceVolume releases the retained project-quota volume. This
// destroys the Workspace's data, so the release only runs against the volume
// identity the stopped resource set confirmed, and its absence is reported
// from the volume readback alone.
func (p *LocalDockerProvider) ReleaseWorkspaceVolume(ctx context.Context, in WorkspaceReleaseInput) (WorkspaceReleaseResult, error) {
	result := WorkspaceReleaseResult{Provider: "local-docker", VolumeID: in.Volume.ID}
	if err := validateLocalDockerLifecycleIdentity(in.AccountID, in.WorkspaceID, in.Compute, in.Volume); err != nil {
		return result, err
	}
	if strings.TrimSpace(in.ObligationID) == "" {
		return result, fmt.Errorf("local_docker_lifecycle_purge_obligation_required")
	}
	if _, err := p.ReadStorageVolume(ctx, in.Volume); err != nil {
		if errors.Is(err, ErrWorkspaceLaunchResourceAbsent) {
			// The volume is already gone: the release is complete and the
			// absence is the volume readback's own fact.
			result.VolumeAbsent = true
			result.ProviderStatus = "absent"
			result.EvidenceRef = providerRequestID("docker-storage-release", in.Volume.ID)
			result.ObservedAt = p.now().UTC()
			return result, nil
		}
		return result, err
	}
	if !in.Mutate {
		result.DispatchState = contracts.WorkspaceDeleteOutcomeUnconfirmedSend
		result.ProviderStatus = "present"
		result.EvidenceRef = providerRequestID("docker-storage-release", in.Volume.ID)
		result.ObservedAt = p.now().UTC()
		return result, nil
	}
	if _, err := p.DestroyStorageVolume(ctx, in.Volume); err != nil {
		return result, err
	}
	if _, err := p.ReadStorageVolume(ctx, in.Volume); err != nil {
		if errors.Is(err, ErrWorkspaceLaunchResourceAbsent) {
			result.VolumeAbsent = true
			result.ProviderStatus = "absent"
			result.EvidenceRef = providerRequestID("docker-storage-release", in.Volume.ID)
			result.ObservedAt = p.now().UTC()
			return result, nil
		}
		return result, err
	}
	// The volume is still there after the release: the destruction is
	// unfinished and stays unknown rather than being reported as released.
	result.DispatchState = contracts.WorkspaceDeleteOutcomeUnconfirmedSend
	result.ProviderStatus = "present"
	result.EvidenceRef = providerRequestID("docker-storage-release", in.Volume.ID)
	result.ObservedAt = p.now().UTC()
	return result, nil
}

// validateLocalDockerLifecycleIdentity refuses a lifecycle intent that does
// not name the complete provider-neutral identity of one accepted resource
// set. The local adapter never resolves an identity from a name it derived
// itself.
func validateLocalDockerLifecycleIdentity(accountID, workspaceID string, compute ComputeAllocation, volume StorageVolume) error {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(workspaceID) == "" ||
		strings.TrimSpace(compute.ID) == "" || strings.TrimSpace(compute.WorkspaceID) == "" || compute.WorkspaceID != workspaceID ||
		strings.TrimSpace(volume.ID) == "" || strings.TrimSpace(volume.WorkspaceID) == "" || volume.WorkspaceID != workspaceID ||
		compute.AccountID != accountID || volume.AccountID != accountID {
		return fmt.Errorf("local_docker_lifecycle_identity_invalid")
	}
	return nil
}

// verifyLocalDockerLifecycleOwnership proves that the container the adapter
// acts on is the one the accepted resource set confirmed.
func verifyLocalDockerLifecycleOwnership(container dockerContainerInspect, workspaceID, computeID, volumeID string) error {
	labels := container.Config.Labels
	if labels["opl.fabric.provider"] != "local-docker" || labels["opl.fabric.kind"] != "runtime" ||
		labels["opl.workspace.id"] != workspaceID ||
		labels["opl.compute.id"] != computeID ||
		labels["opl.storage.id"] != volumeID {
		return fmt.Errorf("local_docker_lifecycle_ownership_mismatch")
	}
	return nil
}
