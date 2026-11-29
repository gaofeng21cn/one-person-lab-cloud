package fabric

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrStorageShrinkUnsupported reports a request to shrink a provisioned persistent storage volume.
var ErrStorageShrinkUnsupported = errors.New("storage_shrink_unsupported")

// ErrStorageSizeUnchanged reports an expansion request whose target size equals the active size.
var ErrStorageSizeUnchanged = errors.New("storage_size_unchanged")

// ExpandStorageVolume grows a local-docker workspace storage directory quota and metadata atomically.
func (p *LocalDockerProvider) ExpandStorageVolume(ctx context.Context, current StorageVolume, newSizeGB int, expectedCurrentSizeGB int) (StorageVolume, error) {
	if current.ID == "" || current.AccountID == "" || current.WorkspaceID == "" || expectedCurrentSizeGB <= 0 || newSizeGB <= 0 {
		return StorageVolume{}, fmt.Errorf("local_docker_storage_identity_invalid")
	}
	if newSizeGB < expectedCurrentSizeGB {
		return StorageVolume{}, ErrStorageShrinkUnsupported
	}
	if newSizeGB == expectedCurrentSizeGB {
		return StorageVolume{}, ErrStorageSizeUnchanged
	}
	if err := p.storageQuota.Preflight(p.hostStorageRoot); err != nil {
		return StorageVolume{}, err
	}
	paths, err := p.storagePaths(current.WorkspaceID)
	if err != nil {
		return StorageVolume{}, err
	}
	newLimitBytes, err := localDockerStorageLimitBytes(newSizeGB)
	if err != nil {
		return StorageVolume{}, err
	}
	oldLimitBytes, err := localDockerStorageLimitBytes(expectedCurrentSizeGB)
	if err != nil {
		return StorageVolume{}, err
	}
	root, err := p.openStorageRoot()
	if err != nil {
		return StorageVolume{}, err
	}
	defer root.Close()

	err = p.withStorageQuotaLock(ctx, func() error {
		if err := p.resumePendingStorageDeletionsLocked(root); err != nil {
			return err
		}
		if err := p.resumePendingStorageCreationsLocked(root); err != nil {
			return err
		}
		if err := p.validateStorageMetadataInventoryLocked(root); err != nil {
			return err
		}
		metadata, readErr := readLocalDockerStorageMetadata(root, paths)
		if readErr != nil {
			return readErr
		}
		if metadata.SchemaVersion != localDockerStorageMetadataSchemaVersion ||
			metadata.StorageID != current.ID ||
			metadata.AccountID != current.AccountID ||
			metadata.WorkspaceID != current.WorkspaceID ||
			metadata.ProjectID == 0 ||
			(current.ProviderResourceID != "" && current.ProviderResourceID != "directory/"+paths.WorkspaceName) {
			return ErrLaunchStageBindingConflict
		}
		if metadata.SizeGB > newSizeGB {
			return ErrStorageShrinkUnsupported
		}
		if metadata.SizeGB == newSizeGB {
			if err := p.storageQuota.Apply(paths.Workspace, metadata.ProjectID, newLimitBytes); err != nil {
				return err
			}
			return p.verifyStorageQuotaPaths(paths, metadata.ProjectID, newLimitBytes)
		}
		if metadata.SizeGB != expectedCurrentSizeGB {
			return ErrLaunchStageBindingConflict
		}
		if err := p.checkStorageReservationCapacityLocked(root, newSizeGB, metadata.StorageID); err != nil {
			return err
		}
		if err := p.storageQuota.Apply(paths.Workspace, metadata.ProjectID, newLimitBytes); err != nil {
			return err
		}
		if err := p.verifyStorageQuotaPaths(paths, metadata.ProjectID, newLimitBytes); err != nil {
			_ = p.storageQuota.Apply(paths.Workspace, metadata.ProjectID, oldLimitBytes)
			return err
		}
		tmpSuffix, err := localDockerSecretStagingName()
		if err != nil {
			_ = p.storageQuota.Apply(paths.Workspace, metadata.ProjectID, oldLimitBytes)
			return err
		}
		tmpName := paths.WorkspaceName + "/.resize-" + strings.TrimPrefix(tmpSuffix, ".")
		metadata.SizeGB = newSizeGB
		if err := writeLocalDockerStorageMetadataJSON(root, tmpName, metadata); err != nil {
			_ = root.Remove(tmpName)
			_ = p.storageQuota.Apply(paths.Workspace, metadata.ProjectID, oldLimitBytes)
			return err
		}
		if err := root.Rename(tmpName, paths.WorkspaceName+"/"+localDockerStorageMetadataFile); err != nil {
			_ = root.Remove(tmpName)
			_ = p.storageQuota.Apply(paths.Workspace, metadata.ProjectID, oldLimitBytes)
			return err
		}
		return syncLocalDockerStorageDirectory(root, paths.WorkspaceName)
	})
	if err != nil {
		return StorageVolume{}, err
	}
	return StorageVolume{
		ID:                 current.ID,
		OperationID:        current.OperationID,
		AccountID:          current.AccountID,
		WorkspaceID:        current.WorkspaceID,
		Status:             "ready",
		Provider:           "local-docker",
		ProviderResourceID: "directory/" + paths.WorkspaceName,
		ProviderRequestID:  providerRequestID("docker-storage-resize", current.ID+":"+strconv.Itoa(newSizeGB)),
		SizeGB:             newSizeGB,
		StorageClass:       "host-directory",
		DiskType:           "local-directory",
		RenewFlag:          "NOT_APPLICABLE",
		Deadline:           current.Deadline,
		Zone:               "local",
		CreatedAt:          current.CreatedAt,
	}, nil
}

// ResizeComputeAllocation rebinds a live local-docker compute allocation to the approved target package.
func (p *LocalDockerProvider) ResizeComputeAllocation(ctx context.Context, current ComputeAllocation, targetPackageID string) (ComputeAllocation, error) {
	if current.ID == "" || current.AccountID == "" || current.WorkspaceID == "" || targetPackageID == "" {
		return ComputeAllocation{}, fmt.Errorf("local_docker_compute_identity_invalid")
	}
	targetItem, ok := p.localDockerPackagePlan(targetPackageID)
	if !ok {
		return ComputeAllocation{}, ErrUnsupportedComputePackage
	}
	readback, err := p.ReadComputeAllocation(ctx, current)
	if err != nil {
		return ComputeAllocation{}, err
	}
	prepared, err := p.prepareComputeAllocationWithPlan(ctx, ComputeAllocationInput{
		ID:          current.ID,
		AccountID:   current.AccountID,
		WorkspaceID: current.WorkspaceID,
		PackageID:   targetPackageID,
		NodePoolID:  "local-docker",
	}, targetItem.Compute)
	if err != nil {
		return ComputeAllocation{}, err
	}
	readback.PackageID = targetPackageID
	readback.PoolID = prepared.PoolID
	readback.NodePoolID = prepared.NodePoolID
	readback.InstanceType = prepared.InstanceType
	readback.ChargeType = "LOCAL"
	readback.RenewFlag = "NOT_APPLICABLE"
	readback.ProviderRequestID = providerRequestID("docker-compute-resize", current.ID+":"+targetPackageID)
	return readback, nil
}

// ResolvePlanSKUs resolves the configured local-docker compute and storage SKU IDs matching the target plan dimensions.
func (p *LocalDockerProvider) ResolvePlanSKUs(vcpus, memoryMiB, capacityGiB int32) (string, string, bool) {
	if p == nil || p.profileErr != nil {
		return "", "", false
	}
	for _, candidate := range p.profile.Packages {
		if candidate.Available && int32(candidate.Compute.CPU) == vcpus && int32(candidate.Compute.MemoryGB*1024) == memoryMiB && int32(candidate.Storage.SizeGB) == capacityGiB && candidate.Compute.ID != "" && candidate.Storage.ID != "" {
			return candidate.Compute.ID, candidate.Storage.ID, true
		}
	}
	return "", "", false
}
