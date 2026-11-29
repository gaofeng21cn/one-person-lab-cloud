package fabric

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestTencentServerlessProviderRefusesEveryProviderMutation proves that the
// serverless substrate is a real provider identity that refuses loudly while
// the TKE Serverless Pod client is missing. It never invents a provider fact
// and never reports a mutation it did not perform.
func TestTencentServerlessProviderRefusesEveryProviderMutation(t *testing.T) {
	provider := NewTencentServerlessProvider()
	if provider.Descriptor().Name != ProviderTencentTKEServerless {
		t.Fatalf("provider name = %q", provider.Descriptor().Name)
	}
	ctx := context.Background()
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)

	if _, err := provider.PrepareComputeAllocation(ctx, ComputeAllocationInput{}); !errors.Is(err, ErrTencentServerlessUnwired) {
		t.Fatalf("compute preparation error = %v", err)
	}
	if _, err := provider.CreateComputeAllocation(ctx, ComputeAllocationExecution{}); !errors.Is(err, ErrTencentServerlessUnwired) {
		t.Fatalf("compute creation error = %v", err)
	}
	if _, err := provider.CreateStorageVolume(ctx, StorageVolumeInput{}); !errors.Is(err, ErrTencentServerlessUnwired) {
		t.Fatalf("storage creation error = %v", err)
	}
	if _, err := provider.DestroyStorageVolume(ctx, StorageVolume{}); !errors.Is(err, ErrTencentServerlessUnwired) {
		t.Fatalf("storage destruction error = %v", err)
	}
	if _, err := provider.StopWorkspaceCompute(ctx, WorkspaceStopInput{HotRetentionDeadlineAt: deadline}); !errors.Is(err, ErrTencentServerlessUnwired) {
		t.Fatalf("stop error = %v", err)
	}
	if _, err := provider.StartWorkspaceCompute(ctx, WorkspaceStartInput{}); !errors.Is(err, ErrTencentServerlessUnwired) {
		t.Fatalf("start error = %v", err)
	}
	if _, err := provider.ReleaseWorkspaceVolume(ctx, WorkspaceReleaseInput{}); !errors.Is(err, ErrTencentServerlessUnwired) {
		t.Fatalf("release error = %v", err)
	}
	if provider.ValidateWorkspaceImageReference("workspace/image@sha256:"+"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef") {
		t.Fatal("the unwired adapter admitted a Workspace image")
	}
}

// TestTencentServerlessProviderImplementsTheLifecyclePort proves that the
// converged substrate is wired into the same provider port every other
// adapter implements.
func TestTencentServerlessProviderImplementsTheLifecyclePort(t *testing.T) {
	var lifecycle WorkspaceLifecycleProvider = NewTencentServerlessProvider()
	if lifecycle == nil {
		t.Fatal("the serverless adapter does not implement the lifecycle port")
	}
}
