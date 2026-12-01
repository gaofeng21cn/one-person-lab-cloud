package coordination

import (
	"context"
	"errors"
	"time"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/fabric/internal/fabric"
)

const providerTencentTKEServerless = fabric.TencentServerlessProviderName
const billingServerlessCeiling = fabric.TencentServerlessBilling

type CapacityPreflightIntent struct {
	TenantID, WorkspaceID, ResourceSetID, Purpose string
	Plan                                          *api.ResourcePlanSnapshot
}

type CapacityPreflightResult struct {
	TargetID, Region      string
	Zones                 []string
	ZoneAvailability      []fabric.ServerlessCapacityZone
	ObservedAt            time.Time
	NetworkIsolationReady bool
}

type LifecycleIntent struct {
	TenantID, WorkspaceID, ResourceSetID, ActionID string
	Plan                                           *api.ResourcePlanSnapshot
	Current                                        *ResourceResult
	Archive                                        fabric.ArchiveFact
	ArchiveAttempt                                 *fabric.ArchiveAttempt
}

type StopResourcesIntent = LifecycleIntent
type StartResourcesIntent = LifecycleIntent
type ArchiveResourcesIntent = LifecycleIntent
type RestoreResourcesIntent = LifecycleIntent
type ArchiveDownloadIntent = LifecycleIntent

type StopResourcesResult struct{ PodAbsent bool }
type StartResourcesResult struct{ Resources *ResourceResult }
type ArchiveResourcesResult struct {
	Archive   fabric.ArchiveFact
	PodAbsent bool
}
type RestoreResourcesResult = StartResourcesResult
type ArchiveDownloadResult struct {
	URL       string
	ExpiresAt time.Time
}

type resourceLifecycleDispatcher interface {
	PreflightCapacity(context.Context, CapacityPreflightIntent) (CapacityPreflightResult, error)
	StopResources(context.Context, StopResourcesIntent) (StopResourcesResult, error)
	StartResources(context.Context, StartResourcesIntent) (StartResourcesResult, error)
	ArchiveResources(context.Context, ArchiveResourcesIntent) (ArchiveResourcesResult, error)
	RestoreResources(context.Context, RestoreResourcesIntent) (RestoreResourcesResult, error)
	GetArchiveDownloadUrl(context.Context, ArchiveDownloadIntent) (ArchiveDownloadResult, error)
}

var errLifecycleUnsupported = errors.New("resource_lifecycle_unsupported")

// The retained prepaid dispatcher has its own Suspend, Resume and Delete
// paths. Serverless custody operations cannot release its prepaid disk.
type unsupportedResourceLifecycle struct{}

func (unsupportedResourceLifecycle) PreflightCapacity(context.Context, CapacityPreflightIntent) (CapacityPreflightResult, error) {
	return CapacityPreflightResult{}, errLifecycleUnsupported
}
func (unsupportedResourceLifecycle) StopResources(context.Context, StopResourcesIntent) (StopResourcesResult, error) {
	return StopResourcesResult{}, errLifecycleUnsupported
}
func (unsupportedResourceLifecycle) StartResources(context.Context, StartResourcesIntent) (StartResourcesResult, error) {
	return StartResourcesResult{}, errLifecycleUnsupported
}
func (unsupportedResourceLifecycle) ArchiveResources(context.Context, ArchiveResourcesIntent) (ArchiveResourcesResult, error) {
	return ArchiveResourcesResult{}, errLifecycleUnsupported
}
func (unsupportedResourceLifecycle) RestoreResources(context.Context, RestoreResourcesIntent) (RestoreResourcesResult, error) {
	return RestoreResourcesResult{}, errLifecycleUnsupported
}
func (unsupportedResourceLifecycle) GetArchiveDownloadUrl(context.Context, ArchiveDownloadIntent) (ArchiveDownloadResult, error) {
	return ArchiveDownloadResult{}, errLifecycleUnsupported
}
