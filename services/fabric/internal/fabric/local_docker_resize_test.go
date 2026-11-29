package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestLocalDockerExpandStorageVolumeAndIdempotentReplay(t *testing.T) {
	root := localDockerStorageTestRoot(t)
	provider := newLocalDockerProvider(localDockerStorageTestConfig(root), &recordingDockerRunner{})
	created, err := provider.CreateStorageVolume(context.Background(), StorageVolumeInput{
		ID: "storage-resize-1", OperationID: "op-create-1", IdempotencyKey: "idem-create-1",
		AccountID: "acct-alpha", WorkspaceID: "ws-resize-1", SizeGB: 10,
	})
	if err != nil {
		t.Fatalf("CreateStorageVolume: %v", err)
	}
	expanded, err := provider.ExpandStorageVolume(context.Background(), created, 30, 10)
	if err != nil {
		t.Fatalf("ExpandStorageVolume: %v", err)
	}
	if expanded.SizeGB != 30 || expanded.Status != "ready" {
		t.Fatalf("unexpected expanded volume: %#v", expanded)
	}
	// Idempotent replay with original expectedCurrentSizeGB succeeds after size has reached 30GB.
	replayed, err := provider.ExpandStorageVolume(context.Background(), created, 30, 10)
	if err != nil || replayed.SizeGB != 30 {
		t.Fatalf("expected idempotent replay at 30GB, got vol=%#v err=%v", replayed, err)
	}
	if _, err := provider.ExpandStorageVolume(context.Background(), expanded, 20, 30); !errors.Is(err, ErrStorageShrinkUnsupported) {
		t.Fatalf("expected ErrStorageShrinkUnsupported, got %v", err)
	}
	if _, err := provider.ExpandStorageVolume(context.Background(), expanded, 30, 30); !errors.Is(err, ErrStorageSizeUnchanged) {
		t.Fatalf("expected ErrStorageSizeUnchanged, got %v", err)
	}
	if _, err := provider.ReadStorageVolume(context.Background(), expanded); err != nil {
		t.Fatalf("ReadStorageVolume after expand: %v", err)
	}
}

func TestLocalDockerResizeComputeAllocationValidatesLiveOwnershipAndPlan(t *testing.T) {
	root := localDockerStorageTestRoot(t)
	profile, err := json.Marshal(localDockerProviderProfile{
		SchemaVersion:    1,
		DefaultAccountID: "acct-alpha",
		Packages: []localDockerPackageProfile{
			{ID: "basic", Name: "Basic", Available: true, Compute: ComputePlan{ID: "local-basic", Server: "2c4g", CPU: 2, MemoryGB: 4, DiskGB: 10, InstanceType: "local-2c4g"}, Storage: localDockerStoragePlan{ID: "local-storage", SizeGB: 10, QuotaPolicy: "linux-project"}},
			{ID: "pro", Name: "Pro", Available: true, Compute: ComputePlan{ID: "local-pro", Server: "4c8g", CPU: 4, MemoryGB: 8, DiskGB: 30, InstanceType: "local-4c8g"}, Storage: localDockerStoragePlan{ID: "local-storage", SizeGB: 30, QuotaPolicy: "linux-project"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := localDockerStorageTestConfig(root)
	cfg.ProviderProfileJSON = profile
	runner := &localDockerComputeRoundTripRunner{}
	provider := newLocalDockerProvider(cfg, runner)

	created, err := provider.CreateComputeAllocation(context.Background(), ComputeAllocationExecution{
		Allocation: ComputeAllocation{ID: "compute-resize-1", OperationID: "op-create-1", AccountID: "acct-alpha", WorkspaceID: "ws-resize-1", PackageID: "basic"},
		Plan:       ComputeAllocationPreparation{PoolID: "local-basic", PackageID: "basic", NodePoolID: "local-docker", InstanceType: "local-2c4g"},
	})
	if err != nil {
		t.Fatalf("CreateComputeAllocation: %v", err)
	}
	resized, err := provider.ResizeComputeAllocation(context.Background(), created, "pro")
	if err != nil {
		t.Fatalf("ResizeComputeAllocation: %v", err)
	}
	if resized.PackageID != "pro" || resized.PoolID != "local-pro" || resized.InstanceType != "local-4c8g" || resized.Status != "running" {
		t.Fatalf("unexpected resized compute: %#v", resized)
	}
	if _, err := provider.ResizeComputeAllocation(context.Background(), created, "unknown-pkg"); !errors.Is(err, ErrUnsupportedComputePackage) {
		t.Fatalf("expected ErrUnsupportedComputePackage, got %v", err)
	}
}
