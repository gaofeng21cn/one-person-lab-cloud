package fabric

import (
	"context"
	"errors"
	"time"
)

// ErrLifecycleUnsupported marks a provider adapter that does not own the
// converged hot-retention lifecycle. An adapter that cannot stop a compute
// while retaining its volume, start that compute again on the same volume, or
// release that volume says so instead of inventing a second lifecycle.
var ErrLifecycleUnsupported = errors.New("provider_lifecycle_unsupported")

// WorkspaceStopInput names one stop of one Workspace's compute. A stop ends
// the compute; it never ends the data, so the volume travels with the intent.
type WorkspaceStopInput struct {
	AccountID   string
	WorkspaceID string
	// Compute, Volume and Attachment are the provider-neutral identities the
	// original accepted resource set confirmed. The adapter stops exactly
	// these resources and no other.
	Compute    ComputeAllocation
	Volume     StorageVolume
	Attachment StorageAttachment
	// HotRetentionDeadlineAt is the owner's retention fact. The adapter
	// records the window it was given and may neither shorten nor extend it.
	HotRetentionDeadlineAt time.Time
	IdempotencyKey         string
	// Mutate reports whether this attempt may still send the provider
	// mutation. A readback of an unknown outcome must not send it again.
	Mutate bool
}

// WorkspaceStopResult is one provider readback of a hot-retained stop.
type WorkspaceStopResult struct {
	Provider                 string
	ComputeID                string
	VolumeID                 string
	ComputeProviderReference string
	VolumeProviderReference  string
	// ComputeStopped is the provider's confirmed fact that the compute no
	// longer runs. A pending or unreadable compute is never reported
	// stopped, because the owner may only refund or mutate the disk after
	// this confirmation.
	ComputeStopped bool
	// VolumeRetained is the provider's confirmed fact that the volume is
	// still there under its original identity.
	VolumeRetained bool
	// HotRetentionDeadlineAt is the retention window the provider honoured.
	// The owner compares it with the window it asked for.
	HotRetentionDeadlineAt time.Time
	// DispatchState classifies a mutation that did not complete:
	// pending_retry means the readback proves it never applied, and
	// unconfirmed_send means it may already have been sent.
	DispatchState  string
	ProviderStatus string
	EvidenceRef    string
	ObservedAt     time.Time
}

// WorkspaceStartInput names one start of one hot-retained resource set. The
// compute is restarted on the retained volume; it is never a second volume
// and never a second purchase.
type WorkspaceStartInput struct {
	AccountID      string
	WorkspaceID    string
	Compute        ComputeAllocation
	Volume         StorageVolume
	Attachment     StorageAttachment
	IdempotencyKey string
	// Mutate reports whether this attempt may still send the provider
	// mutation. A readback of an unknown outcome must not send it again.
	Mutate bool
}

// WorkspaceStartResult is one provider readback of a restarted compute.
type WorkspaceStartResult struct {
	Provider                 string
	ComputeID                string
	VolumeID                 string
	ComputeProviderReference string
	VolumeProviderReference  string
	// ComputeRunning is the provider's confirmed fact that the compute runs
	// again.
	ComputeRunning bool
	// VolumeReattached is the provider's confirmed fact that the retained
	// volume is attached to the restarted compute under its original
	// identity.
	VolumeReattached bool
	DispatchState    string
	ProviderStatus   string
	EvidenceRef      string
	ObservedAt       time.Time
}

// WorkspaceReleaseInput names one release of one retained volume. Releasing
// the volume destroys the Workspace's data, so the intent names the purge
// obligation that authorizes it.
type WorkspaceReleaseInput struct {
	AccountID   string
	WorkspaceID string
	Compute     ComputeAllocation
	Volume      StorageVolume
	Attachment  StorageAttachment
	// ObligationID names the purge obligation this release settles.
	ObligationID   string
	IdempotencyKey string
	// Mutate reports whether this attempt may still send the provider
	// mutation. A readback of an unknown outcome must not send it again.
	Mutate bool
}

// WorkspaceReleaseResult is one provider readback of a released volume.
type WorkspaceReleaseResult struct {
	Provider                string
	VolumeID                string
	VolumeProviderReference string
	// VolumeAbsent is the provider's confirmed absence of the volume. An
	// unknown or unfinished release is never reported absent.
	VolumeAbsent   bool
	DispatchState  string
	ProviderStatus string
	EvidenceRef    string
	ObservedAt     time.Time
}

// WorkspaceLifecycleProvider is the provider port of the converged
// hot-retention lifecycle. Stopping a compute while retaining its volume,
// starting that compute again on the same volume, and releasing the retained
// volume are provider-side mutations with provider-side readback, so they
// stay inside the adapter exactly like every other provider mutation.
type WorkspaceLifecycleProvider interface {
	StopWorkspaceCompute(context.Context, WorkspaceStopInput) (WorkspaceStopResult, error)
	StartWorkspaceCompute(context.Context, WorkspaceStartInput) (WorkspaceStartResult, error)
	ReleaseWorkspaceVolume(context.Context, WorkspaceReleaseInput) (WorkspaceReleaseResult, error)
}
