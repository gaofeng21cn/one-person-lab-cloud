// Package httpapi serves the BFF's same-origin REST surface. It aggregates the
// owner that wrote each fact and never stores or invents a business value.
package httpapi

import (
	"context"
	"fmt"
	"strings"
	"sync"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// DeliveryView is the composed product view of one Workspace's Agent delivery
// chain. Every layer names the owner that reported it, so the Console renders the
// same facts the owners persist rather than a BFF copy.
type DeliveryView struct {
	WorkspaceID string    `json:"workspaceId"`
	Workspace   OwnerFact `json:"workspace"`
	Serve       OwnerFact `json:"serve"`
	Capability  OwnerFact `json:"capabilityVersion"`
	Build       OwnerFact `json:"build"`
}

// OwnerFact names the reporting owner and its typed readback for one layer.
type OwnerFact struct {
	Owner   string         `json:"owner"`
	State   string         `json:"state"`
	Details map[string]any `json:"details"`
}

// DeliveryReader reads the typed owner facts the delivery view composes.
type DeliveryReader interface {
	Workspace(ctx context.Context, workspaceID string) (*api.Workspace, error)
	Deployments(ctx context.Context, workspaceID, cursor string, limit int32) (*api.DeploymentPage, error)
	WorkspaceAccess(ctx context.Context, workspaceID string) (*api.WorkspaceAccess, error)
	Build(ctx context.Context, buildID string) (*api.BuildJob, error)
	CapabilityVersion(ctx context.Context, capabilityVersionID string) (*api.CapabilityVersion, error)
}

// DeliveryView assembles the chain from the owners. A missing owner readback is a
// real error: the BFF never substitutes a default for a fact it did not read. The
// current deployment and access come from Serve, the pinned version from
// Capability, the build input/output from Build, and the Workspace identity and
// plan from Workspace.
func (s *Server) deliveryView(ctx context.Context, caller Caller, workspaceID string) (DeliveryView, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return DeliveryView{}, fmt.Errorf("workspace id is required")
	}
	if s.reader == nil {
		return DeliveryView{}, fmt.Errorf("delivery reader is not configured")
	}
	reader := s.reader

	view := DeliveryView{WorkspaceID: workspaceID}
	// Each decision is bound to its own action, audience and resource. Each
	// concurrent branch receives a cloned CallContext so independent authorization
	// contexts never race on shared pointer state.
	authorizeBranch := func(branchCtx context.Context, owner owneridentity.Owner, action api.AuthorizationActionEnum, kind api.AuthorizationResourceKind, id string) (context.Context, error) {
		bCtx, call := cloneCallContextForBranch(branchCtx)
		err := RequireAuthorizedAction(bCtx, s.identity, caller, owner, action, &api.AuthorizationResource{Kind: kind, Id: &id}, call.GetRequestId())
		return bCtx, err
	}

	// Phase 1: Workspace identity/plan and Serve deployment list in parallel.
	var (
		workspace   *api.Workspace
		wsErr       error
		deployments *api.DeploymentPage
		depErr      error
		wg1         sync.WaitGroup
	)
	wg1.Add(2)
	go func() {
		defer wg1.Done()
		wCtx, err := authorizeBranch(ctx, owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, workspaceID)
		if err != nil {
			wsErr = err
			return
		}
		workspace, wsErr = reader.Workspace(wCtx, workspaceID)
		if wsErr != nil {
			wsErr = fmt.Errorf("workspace: %w", wsErr)
		} else if workspace == nil {
			wsErr = fmt.Errorf("workspace: empty owner readback")
		}
	}()
	go func() {
		defer wg1.Done()
		dCtx, err := authorizeBranch(ctx, owneridentity.Serve, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTDEPLOYMENTS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, workspaceID)
		if err != nil {
			depErr = err
			return
		}
		deployments, depErr = reader.Deployments(dCtx, workspaceID, "", 1)
		if depErr != nil {
			depErr = fmt.Errorf("serve deployments: %w", depErr)
		}
	}()
	wg1.Wait()

	if wsErr != nil {
		return DeliveryView{}, wsErr
	}
	view.Workspace = OwnerFact{
		Owner: workspaceOwner,
		State: workspace.GetStatus().String(),
		Details: map[string]any{
			"computePlanId":     workspace.GetComputePlanId(),
			"storagePlanId":     workspace.GetStoragePlanId(),
			"resourceReadiness": workspace.GetResourceReadiness().String(),
			"capabilityVersion": workspace.GetCapabilityVersionId(),
		},
	}

	if depErr != nil {
		return DeliveryView{}, depErr
	}
	current, latest, err := serveDeploymentSelection(deployments, workspaceID)
	if err != nil {
		return DeliveryView{}, err
	}
	displayed := current
	if displayed == nil {
		displayed = latest
	}
	if displayed == nil {
		return DeliveryView{}, fmt.Errorf("serve: workspace %s has no deployment", workspaceID)
	}
	serveDetails := map[string]any{
		"deploymentId":        displayed.GetId(),
		"capabilityVersionId": displayed.GetCapabilityVersionId(),
	}
	if runtimeVersionID := strings.TrimSpace(displayed.GetRuntimeVersionId()); runtimeVersionID != "" {
		serveDetails["runtimeVersionId"] = runtimeVersionID
	}
	view.Serve = OwnerFact{
		Owner:   serveOwner,
		State:   displayed.GetStatus().String(),
		Details: serveDetails,
	}

	// Phase 2: Serve workspace access (if current != nil) and CapabilityVersion (if any) in parallel.
	capabilityVersionID := displayed.GetCapabilityVersionId()
	var (
		access     *api.WorkspaceAccess
		accessErr  error
		version    *api.CapabilityVersion
		versionErr error
		wg2        sync.WaitGroup
	)
	if current != nil {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			aCtx, err := authorizeBranch(ctx, owneridentity.Serve, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEACCESS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, workspaceID)
			if err != nil {
				accessErr = err
				return
			}
			access, accessErr = reader.WorkspaceAccess(aCtx, workspaceID)
			if accessErr != nil {
				accessErr = fmt.Errorf("serve access: %w", accessErr)
			} else if access == nil {
				accessErr = fmt.Errorf("serve access: empty owner readback")
			} else if access.GetWorkspaceId() != workspaceID || access.GetDeploymentId() != current.GetId() {
				accessErr = fmt.Errorf("serve access: current deployment was not confirmed")
			}
		}()
	}
	if capabilityVersionID != "" {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			cCtx, err := authorizeBranch(ctx, owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION, capabilityVersionID)
			if err != nil {
				versionErr = err
				return
			}
			version, versionErr = reader.CapabilityVersion(cCtx, capabilityVersionID)
			if versionErr != nil {
				versionErr = fmt.Errorf("capability version: %w", versionErr)
			} else if version == nil {
				versionErr = fmt.Errorf("capability version: empty owner readback")
			}
		}()
	}
	wg2.Wait()

	if accessErr != nil {
		return DeliveryView{}, accessErr
	}
	if access != nil {
		view.Serve.Details["accessUrl"] = access.GetUrl()
		view.Serve.Details["accessAuthenticationMode"] = access.GetAuthenticationMode().String()
		view.Serve.Details["applicationCredentialsAvailable"] = access.GetApplicationCredentialsAvailable()
	}

	if capabilityVersionID == "" {
		// The default App is delivered from an approved Runtime Release and needs
		// no synthetic Package, Build or CapabilityVersion, so a deployment that
		// names none is the second supported combination rather than a broken one.
		// Report the Capability and Build layers as genuinely not applicable: the
		// view stays owner-attributed and honest without inventing a version,
		// calling an owner that has no such fact, or failing the whole chain.
		view.Capability = OwnerFact{Owner: capabilityOwner, State: defaultAppLayerState, Details: map[string]any{"reason": defaultAppLayerReason}}
		view.Build = OwnerFact{Owner: buildOwner, State: defaultAppLayerState, Details: map[string]any{"reason": defaultAppLayerReason}}
		return view, nil
	}
	if versionErr != nil {
		return DeliveryView{}, versionErr
	}
	view.Capability = OwnerFact{
		Owner: capabilityOwner,
		State: version.GetStatus().String(),
		Details: map[string]any{
			"capabilityVersionId":        version.GetId(),
			"artifactDigest":             version.GetArtifactDigest(),
			"artifactRepository":         version.GetArtifact().GetRepository(),
			"deploymentDescriptorDigest": version.GetDeploymentDescriptorDigest(),
			"buildJobId":                 version.GetBuildJobId(),
		},
	}

	// Phase 3: Build job read depends on CapabilityVersion's buildJobId.
	if buildID := version.GetBuildJobId(); buildID != "" {
		bCtx, err := authorizeBranch(ctx, owneridentity.Build, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETBUILD, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_BUILD, buildID)
		if err != nil {
			return DeliveryView{}, err
		}
		job, err := reader.Build(bCtx, buildID)
		if err != nil {
			return DeliveryView{}, fmt.Errorf("build: %w", err)
		}
		if job == nil {
			return DeliveryView{}, fmt.Errorf("build: empty owner readback")
		}
		view.Build = OwnerFact{
			Owner: buildOwner,
			State: job.GetStatus().String(),
			Details: map[string]any{
				"buildId":        job.GetId(),
				"stage":          job.GetStage(),
				"artifactDigest": job.GetArtifactDigest(),
				"operationId":    job.GetOperationId(),
			},
		}
	}
	return view, nil
}

// serveDeploymentSelection validates the owner's explicit readback. History is
// paginated; it never selects the current application or supplies missing facts.
func serveDeploymentSelection(page *api.DeploymentPage, workspaceID string) (*api.Deployment, *api.Deployment, error) {
	invalid := func() (*api.Deployment, *api.Deployment, error) {
		return nil, nil, fmt.Errorf("serve: invalid deployment selection readback")
	}
	if page == nil {
		return invalid()
	}
	current, latest := page.GetCurrentDeployment(), page.GetLatestAttempt()
	for _, item := range []*api.Deployment{current, latest} {
		if item != nil && (item.GetId() == "" || item.GetWorkspaceId() != workspaceID) {
			return invalid()
		}
	}
	if current != nil && (current.GetStatus() != api.DeploymentStatusEnum_DEPLOYMENT_STATUS_ENUM_ACTIVE || latest == nil) {
		return invalid()
	}
	if latest == nil && (len(page.GetItems()) != 0 || page.GetNextCursor() != "") {
		return invalid()
	}
	if latest.GetStatus() == api.DeploymentStatusEnum_DEPLOYMENT_STATUS_ENUM_ACTIVE && (current == nil || latest.GetId() != current.GetId()) {
		return invalid()
	}
	return current, latest, nil
}

// The default App carries no CapabilityVersion and no Build. The delivery view
// reports those two layers as not applicable rather than as a failure or an
// invented value, matching the adopted delivery invariant that the default App
// needs no synthetic Package, Build or CapabilityVersion.
const (
	defaultAppLayerState  = "not_applicable"
	defaultAppLayerReason = "default_app_runtime_release"
)

// The owner names are the fixed Cloud owner identities, not a second vocabulary.
const (
	capabilityOwner = string(owneridentity.Capability)
	buildOwner      = string(owneridentity.Build)
	workspaceOwner  = string(owneridentity.Workspace)
	serveOwner      = string(owneridentity.Serve)
)
