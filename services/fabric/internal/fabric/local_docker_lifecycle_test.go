package fabric

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	mobyclient "github.com/moby/moby/client"
)

// localDockerLifecycleRunner models one runtime container so the local
// hot-retention lifecycle can be exercised without a Docker daemon.
type localDockerLifecycleRunner struct {
	stubDockerClient
	container dockerContainerInspect
	visible   bool
	stops     int
	starts    int
}

func (r *localDockerLifecycleRunner) ContainerList(context.Context, mobyclient.ContainerListOptions) ([]container.Summary, error) {
	if !r.visible {
		return nil, nil
	}
	return []container.Summary{{ID: r.container.ID, Names: []string{"/" + r.container.Name}}}, nil
}

func (r *localDockerLifecycleRunner) ContainerInspect(context.Context, string) (container.InspectResponse, error) {
	return sdkContainerInspect(r.container), nil
}

func (r *localDockerLifecycleRunner) ContainerStop(context.Context, string, mobyclient.ContainerStopOptions) error {
	r.stops++
	r.container.State.Running = false
	r.container.State.Status = "exited"
	return nil
}

func (r *localDockerLifecycleRunner) ContainerStart(context.Context, string, mobyclient.ContainerStartOptions) error {
	r.starts++
	r.container.State.Running = true
	r.container.State.Status = "running"
	return nil
}

// localDockerLifecycleFixture prepares one local resource set: a real
// project-quota volume and the runtime container that mounts it.
func localDockerLifecycleFixture(t *testing.T) (*LocalDockerProvider, *localDockerLifecycleRunner, ComputeAllocation, StorageVolume) {
	t.Helper()
	root := localDockerStorageTestRoot(t)
	runner := &localDockerLifecycleRunner{visible: true}
	provider := newLocalDockerProvider(localDockerStorageTestConfig(root), runner)
	volume, err := provider.CreateStorageVolume(context.Background(), StorageVolumeInput{
		ID: "storage-lifecycle", OperationID: "operation-lifecycle", IdempotencyKey: "lifecycle",
		AccountID: "acct-lifecycle", WorkspaceID: "ws-lifecycle", SizeGB: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	compute := ComputeAllocation{
		ID: "compute-lifecycle", OperationID: "operation-lifecycle", AccountID: "acct-lifecycle", WorkspaceID: "ws-lifecycle",
		PackageID: "lite", Status: "running", Provider: "local-docker", ProviderResourceID: "network/lifecycle", ProviderRequestID: "req-compute-lifecycle",
	}
	paths, err := provider.storagePaths("ws-lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	inspect := dockerContainerInspect{ID: "container-lifecycle", Name: localRuntimeName("ws-lifecycle"), Image: "workspace:latest"}
	inspect.Config.Labels = map[string]string{
		"opl.fabric.provider": "local-docker", "opl.fabric.kind": "runtime",
		"opl.workspace.id": "ws-lifecycle", "opl.compute.id": compute.ID, "opl.storage.id": volume.ID,
	}
	inspect.State.Running = true
	inspect.State.Status = "running"
	inspect.HostConfig.Mounts = []dockerHostMount{{Type: "bind", Source: paths.Data, Target: "/data", BindOptions: struct {
		Propagation string `json:"Propagation"`
	}{Propagation: "rprivate"}}}
	inspect.Mounts = []dockerRuntimeMount{{Type: "bind", Destination: "/data", RW: true, Propagation: "rprivate"}}
	runner.container = inspect
	return provider, runner, compute, volume
}

// TestLocalDockerStopRetainsTheProjectQuotaVolumeAndStartReattachesIt proves
// that the local substrate owns the same three-state lifecycle as the hosted
// one: the stop ends the compute and keeps the volume, and the start
// reattaches the very same volume.
func TestLocalDockerStopRetainsTheProjectQuotaVolumeAndStartReattachesIt(t *testing.T) {
	provider, runner, compute, volume := localDockerLifecycleFixture(t)
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)

	stopped, err := provider.StopWorkspaceCompute(context.Background(), WorkspaceStopInput{
		AccountID: "acct-lifecycle", WorkspaceID: "ws-lifecycle", Compute: compute, Volume: volume,
		HotRetentionDeadlineAt: deadline, IdempotencyKey: "lifecycle:stop", Mutate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stopped.ComputeStopped || !stopped.VolumeRetained {
		t.Fatalf("the stop did not confirm the stopped compute and the retained volume: %#v", stopped)
	}
	if !stopped.HotRetentionDeadlineAt.Equal(deadline) {
		t.Fatalf("the provider changed the retention window: %v", stopped.HotRetentionDeadlineAt)
	}
	if runner.stops != 1 {
		t.Fatalf("container stops=%d, want 1", runner.stops)
	}
	paths, err := provider.storagePaths("ws-lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(paths.Workspace, "data")); err != nil {
		t.Fatalf("the stop released the project-quota volume: %v", err)
	}
	retained, err := provider.ReadStorageVolume(context.Background(), volume)
	if err != nil {
		t.Fatal(err)
	}
	if retained.ProviderResourceID != volume.ProviderResourceID {
		t.Fatalf("the retained volume changed identity: %q", retained.ProviderResourceID)
	}

	started, err := provider.StartWorkspaceCompute(context.Background(), WorkspaceStartInput{
		AccountID: "acct-lifecycle", WorkspaceID: "ws-lifecycle", Compute: compute, Volume: volume,
		IdempotencyKey: "lifecycle:start", Mutate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !started.ComputeRunning || !started.VolumeReattached {
		t.Fatalf("the start did not confirm the running compute and the reattached volume: %#v", started)
	}
	if started.VolumeProviderReference != volume.ProviderResourceID {
		t.Fatalf("the start reattached another volume: %q", started.VolumeProviderReference)
	}
	if runner.starts != 1 {
		t.Fatalf("container starts=%d, want 1", runner.starts)
	}
}

// TestLocalDockerStopWithoutTheMutationFenceOnlyReadsBack proves that a
// readback of an unknown outcome never sends a second stop.
func TestLocalDockerStopWithoutTheMutationFenceOnlyReadsBack(t *testing.T) {
	provider, runner, compute, volume := localDockerLifecycleFixture(t)
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)

	readback, err := provider.StopWorkspaceCompute(context.Background(), WorkspaceStopInput{
		AccountID: "acct-lifecycle", WorkspaceID: "ws-lifecycle", Compute: compute, Volume: volume,
		HotRetentionDeadlineAt: deadline, IdempotencyKey: "lifecycle:stop", Mutate: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if readback.ComputeStopped {
		t.Fatalf("a readback without a mutation reported a stopped compute: %#v", readback)
	}
	if runner.stops != 0 {
		t.Fatalf("a readback sent a stop: %d", runner.stops)
	}
}

// TestLocalDockerReleaseDestroysOnlyTheRetainedVolume proves that the local
// release destroys the project-quota volume and reports its absence from the
// volume readback.
func TestLocalDockerReleaseDestroysOnlyTheRetainedVolume(t *testing.T) {
	provider, _, compute, volume := localDockerLifecycleFixture(t)

	released, err := provider.ReleaseWorkspaceVolume(context.Background(), WorkspaceReleaseInput{
		AccountID: "acct-lifecycle", WorkspaceID: "ws-lifecycle", Compute: compute, Volume: volume,
		ObligationID: "obligation-purge-lifecycle", IdempotencyKey: "lifecycle:release", Mutate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !released.VolumeAbsent {
		t.Fatalf("the release did not confirm the volume's absence: %#v", released)
	}
	if _, err = provider.ReadStorageVolume(context.Background(), volume); err == nil {
		t.Fatal("the released volume still exists")
	}
}

// TestLocalDockerReleaseRefusesWithoutThePurgeObligation proves that the
// release names the obligation that authorizes it.
func TestLocalDockerReleaseRefusesWithoutThePurgeObligation(t *testing.T) {
	provider, _, compute, volume := localDockerLifecycleFixture(t)
	if _, err := provider.ReleaseWorkspaceVolume(context.Background(), WorkspaceReleaseInput{
		AccountID: "acct-lifecycle", WorkspaceID: "ws-lifecycle", Compute: compute, Volume: volume,
		IdempotencyKey: "lifecycle:release", Mutate: true,
	}); err == nil {
		t.Fatal("a release without a purge obligation destroyed the volume")
	}
	if _, err := provider.ReadStorageVolume(context.Background(), volume); err != nil {
		t.Fatalf("the refused release destroyed the volume: %v", err)
	}
}
