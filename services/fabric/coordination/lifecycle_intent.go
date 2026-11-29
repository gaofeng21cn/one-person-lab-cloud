package coordination

import (
	"time"
)

// ResourceStopIntent names one hot-retention stop of one accepted resource
// set. It carries the confirmed resource identities, so the adapter stops
// exactly the compute the set owns and keeps exactly the volume the set
// retains.
type ResourceStopIntent struct {
	TenantID      string
	WorkspaceID   string
	OperationID   string
	ResourceSetID string
	// ExecutionEpoch is the dispatch fence of this attempt. One epoch sends
	// at most one provider mutation.
	ExecutionEpoch int64
	// HotRetentionDeadlineAt is the owner's retention window. The adapter
	// may neither shorten nor extend it.
	HotRetentionDeadlineAt time.Time
	IdempotencyKey         string
	// Mutate reports whether this attempt may still send the provider
	// mutation. A readback of an unknown outcome must not send it again.
	Mutate bool
	// Current is the provider-confirmed resource set this stop acts on.
	Current *ResourceResult
}

// ResourceStopFact is one provider readback of a hot-retained stop.
type ResourceStopFact struct {
	Provider                 string
	ComputeID                string
	VolumeID                 string
	ComputeProviderReference string
	VolumeProviderReference  string
	// ComputeStopped is the provider's confirmed fact that the compute no
	// longer runs.
	ComputeStopped bool
	// VolumeRetained is the provider's confirmed fact that the volume is
	// still there under its original identity.
	VolumeRetained bool
	// HotRetentionDeadlineAt is the retention window the provider honoured.
	HotRetentionDeadlineAt time.Time
	// DispatchState classifies a mutation that did not complete:
	// pending_retry means the readback proves it never applied, and
	// unconfirmed_send means it may already have been sent.
	DispatchState  string
	ProviderStatus string
	EvidenceRef    string
	ObservedAt     time.Time
}

// ResourceStartIntent names one restart of one hot-retained resource set on
// the retained volume it already owns.
type ResourceStartIntent struct {
	TenantID      string
	WorkspaceID   string
	OperationID   string
	ResourceSetID string
	// ExecutionEpoch is the dispatch fence of this attempt. One epoch sends
	// at most one provider mutation.
	ExecutionEpoch int64
	// ObligationID names the obligation whose confirmed charge pays for the
	// restarted compute.
	ObligationID   string
	IdempotencyKey string
	// Mutate reports whether this attempt may still send the provider
	// mutation. A readback of an unknown outcome must not send it again.
	Mutate bool
	// Current is the provider-confirmed resource set this start acts on.
	Current *ResourceResult
}

// ResourceStartFact is one provider readback of a restarted compute.
type ResourceStartFact struct {
	Provider                 string
	ComputeID                string
	VolumeID                 string
	ComputeProviderReference string
	VolumeProviderReference  string
	// ComputeRunning is the provider's confirmed fact that the compute runs
	// again.
	ComputeRunning bool
	// VolumeReattached is the provider's confirmed fact that the retained
	// volume is attached to the restarted compute.
	VolumeReattached bool
	// DispatchState classifies a mutation that did not complete.
	DispatchState  string
	ProviderStatus string
	EvidenceRef    string
	ObservedAt     time.Time
}

// ResourceReleaseIntent names one release of one retained volume.
type ResourceReleaseIntent struct {
	TenantID      string
	WorkspaceID   string
	OperationID   string
	ResourceSetID string
	// ExecutionEpoch is the dispatch fence of this attempt. One epoch sends
	// at most one provider mutation.
	ExecutionEpoch int64
	// ObligationID names the purge obligation that authorizes the release.
	ObligationID   string
	IdempotencyKey string
	// Mutate reports whether this attempt may still send the provider
	// mutation. A readback of an unknown outcome must not send it again.
	Mutate bool
	// Current is the provider-confirmed resource set this release acts on.
	Current *ResourceResult
}

// ResourceReleaseFact is one provider readback of a released volume.
type ResourceReleaseFact struct {
	Provider                string
	VolumeID                string
	VolumeProviderReference string
	// VolumeAbsent is the provider's confirmed absence of the volume.
	VolumeAbsent bool
	// DispatchState classifies a mutation that did not complete.
	DispatchState  string
	ProviderStatus string
	EvidenceRef    string
	ObservedAt     time.Time
}
