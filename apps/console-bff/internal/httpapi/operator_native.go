package httpapi

import (
	"context"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// The operator console reads the owners that hold the facts. The BFF owns no
// business data: every value it publishes comes from the owner that wrote it,
// and a fact no owner can answer is reported as owner unavailable rather than
// as a zero that reads as "nothing wrong".

const (
	// The owner page sizes the platform-wide composition reads. A deployment
	// larger than this bound is not summarized: the affected field reports its
	// owner as unavailable instead of publishing a partial sum.
	operatorNativeAccountPageSize   = 50
	operatorNativeWorkspacePageSize = 100
	operatorNativeMaxPages          = 50
)

// operatorAccountTotals is the Tenant owner's platform-wide answer for every
// account it knows. A field the owner could not answer for one account stays
// incomplete, and the operator console reports that field as unavailable
// instead of publishing the sum of the accounts it could read.
type operatorAccountTotals struct {
	total   int64
	active  int64
	balance int64
	keys    int64
	today   int64
	cost    int64

	walletComplete bool
	keysComplete   bool
	usageComplete  bool
	platform       map[string]*operatorPlatformCost
}

type operatorPlatformCost struct {
	today int64
	cost  int64
}

// authorizeOperatorOwner asks CloudIdentity for one exact platform-operator
// decision on the owner's own boundary. Every owner read gets its own
// decision; a decision for one owner never authorizes another.
func (s *Server) authorizeOperatorOwner(ctx context.Context, caller Caller, owner owneridentity.Owner, action api.AuthorizationActionEnum, resource *api.AuthorizationResource) (*api.CallContext, context.Context, error) {
	call := proto.Clone(clients.CallContext(ctx)).(*api.CallContext)
	call.AuthorizationContextId = ""
	ownerCtx := clients.WithCallContext(ctx, call)
	if err := RequireAuthorizedAction(ownerCtx, s.identity, caller, owner, action, resource, call.GetRequestId()); err != nil {
		return nil, nil, err
	}
	return call, ownerCtx, nil
}

// readOperatorAccountTotals reads every account the Tenant owner knows. The
// owner owns the account facts and the Gateway money they project, so the
// platform totals come from one owner read rather than a second projection.
func (s *Server) readOperatorAccountTotals(ctx context.Context, caller Caller) (*operatorAccountTotals, error) {
	if s.tenant == nil {
		return nil, status.Error(codes.Unavailable, "Tenant owner is not configured")
	}
	call, ownerCtx, err := s.authorizeOperatorOwner(ctx, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM})
	if err != nil {
		return nil, err
	}
	totals := &operatorAccountTotals{
		walletComplete: true,
		keysComplete:   true,
		usageComplete:  true,
		platform:       map[string]*operatorPlatformCost{},
	}
	read := int64(0)
	for page := 1; page <= operatorNativeMaxPages; page++ {
		response, err := s.tenant.ListOperatorAccounts(ownerCtx, &api.ListOperatorAccountsRpcRequest{
			Context: call, Page: int32(page), PageSize: operatorNativeAccountPageSize,
		})
		if err != nil {
			return nil, err
		}
		if response == nil || response.Page != int32(page) || response.PageSize != operatorNativeAccountPageSize ||
			response.Total < 0 || int64(len(response.Items)) > int64(operatorNativeAccountPageSize) {
			return nil, status.Error(codes.DataLoss, "invalid Tenant operator accounts page")
		}
		for _, entry := range response.Items {
			if entry.GetActorId() == "" {
				return nil, status.Error(codes.DataLoss, "invalid operator account actor id")
			}
			totals.total++
			if entry.GetStatus() == "active" {
				totals.active++
			}
			if entry.GetWalletAvailable() {
				if entry.GetWalletUsdMicros() < 0 {
					return nil, status.Error(codes.DataLoss, "invalid operator account wallet")
				}
				totals.balance += entry.GetWalletUsdMicros()
			} else {
				totals.walletComplete = false
			}
			if entry.GetKeyCountAvailable() {
				if entry.GetKeyCount() < 0 {
					return nil, status.Error(codes.DataLoss, "invalid operator account key count")
				}
				totals.keys += int64(entry.GetKeyCount())
			} else {
				totals.keysComplete = false
			}
			if entry.GetUsageAvailable() {
				if entry.GetTodayActualCostUsdMicros() < 0 || entry.GetTotalActualCostUsdMicros() < 0 {
					return nil, status.Error(codes.DataLoss, "invalid operator account usage")
				}
				totals.today += entry.GetTodayActualCostUsdMicros()
				totals.cost += entry.GetTotalActualCostUsdMicros()
				for _, platform := range entry.GetUsageByPlatform() {
					if platform.GetPlatform() == "" {
						return nil, status.Error(codes.DataLoss, "invalid operator account platform usage")
					}
					cost, known := totals.platform[platform.GetPlatform()]
					if !known {
						cost = &operatorPlatformCost{}
						totals.platform[platform.GetPlatform()] = cost
					}
					cost.today += platform.GetTodayActualCostUsdMicros()
					cost.cost += platform.GetTotalActualCostUsdMicros()
				}
			} else {
				totals.usageComplete = false
			}
		}
		read += int64(len(response.Items))
		if read >= response.Total {
			totals.total = response.Total
			return totals, nil
		}
		if len(response.Items) == 0 {
			return nil, status.Error(codes.DataLoss, "Tenant operator accounts page is short")
		}
	}
	return nil, status.Error(codes.ResourceExhausted, "operator account collection is larger than the composition bound")
}

// readOperatorWorkspaceList reads every workspace the Workspace owner knows.
func (s *Server) readOperatorWorkspaceList(ctx context.Context, caller Caller) ([]*api.OperatorWorkspace, int64, error) {
	if s.workspace == nil {
		return nil, 0, status.Error(codes.Unavailable, "Workspace owner is not configured")
	}
	call, ownerCtx, err := s.authorizeOperatorOwner(ctx, caller, owneridentity.Workspace,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORWORKSPACES,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE})
	if err != nil {
		return nil, 0, err
	}
	items := []*api.OperatorWorkspace{}
	total := int64(0)
	for page := 1; page <= operatorNativeMaxPages; page++ {
		response, err := s.workspace.ListOperatorWorkspaces(ownerCtx, &api.ListOperatorWorkspacesRpcRequest{
			Context: call, Page: int32(page), PageSize: operatorNativeWorkspacePageSize,
		})
		if err != nil {
			return nil, 0, err
		}
		if response == nil || response.Page != int32(page) || response.PageSize != operatorNativeWorkspacePageSize ||
			response.Total < 0 || int64(len(response.Items)) > int64(operatorNativeWorkspacePageSize) {
			return nil, 0, status.Error(codes.DataLoss, "invalid Workspace owner page")
		}
		for _, item := range response.Items {
			if item.GetWorkspace().GetId() == "" {
				return nil, 0, status.Error(codes.DataLoss, "invalid Workspace owner identity")
			}
			items = append(items, item)
		}
		total = response.Total
		if int64(len(items)) >= total {
			return items, total, nil
		}
		if len(response.Items) == 0 {
			return nil, 0, status.Error(codes.DataLoss, "Workspace owner page is short")
		}
	}
	return nil, 0, status.Error(codes.ResourceExhausted, "operator workspace collection is larger than the composition bound")
}

// operatorWorkspaceState is the Workspace owner's own business state of one
// workspace, in the observation vocabulary the console renders.
func operatorWorkspaceState(status api.WorkspaceStatusEnum) string {
	switch status {
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_ACTIVE:
		return "running"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_PROVISIONING:
		return "provisioning"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_UPDATING:
		return "pending"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_SUSPENDED:
		return "suspended"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_DELETING:
		return "deleting"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_DELETED:
		return "absent"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_FAILED,
		api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_NEEDS_ATTENTION:
		return "attention"
	default:
		return "unknown"
	}
}

// readOperatorWorkspaceResources reads the Fabric owner's own resource
// readback for one workspace. Each workspace gets its own exact decision.
func (s *Server) readOperatorWorkspaceResources(ctx context.Context, caller Caller, workspaceID, resourceSetID string) (*api.ResourceReadback, error) {
	if s.fabric == nil {
		return nil, status.Error(codes.Unavailable, "Fabric owner is not configured")
	}
	call, ownerCtx, err := s.authorizeOperatorOwner(ctx, caller, owneridentity.Fabric,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READOPERATORRESOURCES,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)})
	if err != nil {
		return nil, err
	}
	read, err := s.fabric.ReadResources(ownerCtx, &api.ResourceReadbackRequest{
		Context: call, ResourceSetId: resourceSetID, WorkspaceId: workspaceID,
	})
	if err != nil {
		return nil, err
	}
	if read.GetResourceSetId() != resourceSetID || read.GetWorkspaceId() != workspaceID ||
		read.GetResourceVersion() == "" || read.GetOutcome() == api.Observation_OBSERVATION_UNSPECIFIED {
		return nil, status.Error(codes.DataLoss, "Fabric readback identity or observation is invalid")
	}
	return read, nil
}

// readOperatorRuntimeObservations composes the Runtime observation from the
// Workspace owner's workspace list and the Fabric owner's resource readback.
// A fact the retired owner used to hold - the persisted launch, renewal and
// deletion progress - has no owner any more and is not published here.
func (s *Server) readOperatorRuntimeObservations(ctx context.Context, caller Caller) (map[string]any, error) {
	workspaces, total, err := s.readOperatorWorkspaceList(ctx, caller)
	if err != nil {
		return nil, err
	}
	items := make([]any, 0, len(workspaces))
	running, suspended, pending, attention := 0, 0, 0, 0
	observed := 0
	observedAt := ""
	for _, workspace := range workspaces {
		observation, err := s.readOperatorRuntimeObservation(ctx, caller, workspace)
		if err != nil {
			return nil, err
		}
		if value, ok := observation["observedAt"].(string); ok && value != "" {
			observedAt = value
		}
		switch observation["status"] {
		case "running":
			running++
		case "suspended":
			suspended++
		case "pending":
			pending++
		default:
			attention++
		}
		if ref, ok := observation["objectRef"].(string); ok && ref != "" {
			observed++
		}
		items = append(items, observation)
	}
	return map[string]any{
		"observedAt":     observedAt,
		"ownershipScope": "operator_workspaces",
		"ready":          attention == 0,
		"businessTotal":  total,
		"observedTotal":  observed,
		"runningCount":   running,
		"suspendedCount": suspended,
		"pendingCount":   pending,
		"attentionCount": attention,
		// Every observation is joined to a Workspace the Workspace owner knows,
		// so no observation can be left without its business record.
		"unmatchedCount": 0,
		"items":          items,
	}, nil
}

// readOperatorRuntimeObservation is one workspace's Runtime observation, read
// from the Workspace owner and the Fabric owner.
func (s *Server) readOperatorRuntimeObservation(ctx context.Context, caller Caller, item *api.OperatorWorkspace) (map[string]any, error) {
	workspace := item.GetWorkspace()
	observation := map[string]any{
		"workspaceId":   workspace.GetId(),
		"businessState": operatorWorkspaceState(workspace.GetStatus()),
		"desiredState":  "running",
		"observedState": "absent",
		"ownership":     "unregistered",
		"status":        "attention",
		"reasonCode":    "runtime_missing",
	}
	if operatorWorkspaceState(workspace.GetStatus()) == "suspended" {
		observation["desiredState"] = "suspended"
	}
	if item.GetResourceSetId() == "" {
		observation["reasonCode"] = "runtime_resource_set_not_assigned"
		return observation, nil
	}
	read, err := s.readOperatorWorkspaceResources(ctx, caller, workspace.GetId(), item.GetResourceSetId())
	if err != nil {
		return nil, err
	}
	observedAt := ""
	if read.GetObservedAt() != nil {
		observedAt = read.GetObservedAt().AsTime().UTC().Format(time.RFC3339Nano)
	}
	observation["observedAt"] = observedAt
	switch read.GetOutcome() {
	case api.Observation_OBSERVATION_CONFIRMED:
		observation["ownership"] = "verified"
	case api.Observation_OBSERVATION_REJECTED:
		observation["ownership"] = "conflict"
	default:
		observation["ownership"] = "unregistered"
	}
	for _, resource := range read.GetResources() {
		if resource.GetKind() != "workspace_runtime" {
			continue
		}
		observation["objectRef"] = resource.GetId()
		observation["runtimeId"] = resource.GetId()
		switch resource.GetState() {
		case "running":
			observation["observedState"] = "running"
		case "suspended":
			observation["observedState"] = "suspended"
		case "stopped":
			observation["observedState"] = "stopped"
		default:
			observation["observedState"] = "pending"
		}
	}
	switch {
	case observation["ownership"] == "conflict":
		observation["status"] = "attention"
		observation["reasonCode"] = "runtime_ownership_conflict"
	case observation["observedState"] == "running":
		observation["status"] = "running"
		observation["reasonCode"] = ""
	case observation["observedState"] == "suspended":
		observation["status"] = "suspended"
		observation["reasonCode"] = ""
	case observation["ownership"] != "verified":
		observation["status"] = "attention"
		observation["reasonCode"] = "runtime_ownership_unregistered"
	case observation["observedState"] == "pending":
		observation["status"] = "pending"
		observation["reasonCode"] = "runtime_not_ready"
	default:
		observation["status"] = "attention"
		observation["reasonCode"] = "runtime_missing"
	}
	return observation, nil
}

// readOperatorHealth composes the service health from the owners that can
// answer it. The Control Plane's own readiness is gone with the Control
// Plane, and an owner whose readiness surface this process cannot read is
// reported as unavailable rather than as ready.
func (s *Server) readOperatorHealth(ctx context.Context, caller Caller) (map[string]any, error) {
	health := map[string]any{}
	gateway, err := s.probeOperatorGateway(ctx, caller)
	if err != nil {
		return nil, err
	}
	health["gateway"] = gateway
	// The Fabric owner's readiness qualification is not readable over the
	// typed contract this process holds, so the fact is reported unavailable.
	health["fabric"] = operatorSource("fabric", nil, "owner_read_not_available", "")
	// The Ledger owner's readiness is not readable over the typed contract
	// this process holds either.
	health["ledger"] = operatorSource("ledger", nil, "owner_read_not_available", "")
	observations, err := s.readOperatorRuntimeObservations(ctx, caller)
	if err != nil {
		if code := status.Code(err); code != codes.Unavailable && code != codes.DeadlineExceeded {
			return nil, err
		}
		// The runtime composition needs the Workspace owner. An owner that
		// cannot answer is reported as unavailable next to the health it
		// cannot answer, instead of failing the whole health composition.
		health["runtime"] = operatorSource("fabric", nil, "owner_unavailable", "")
		return health, nil
	}
	runtime := map[string]any{}
	for key, value := range observations {
		if key == "items" {
			continue
		}
		runtime[key] = value
	}
	health["runtime"] = operatorSource("fabric", runtime, "", operatorNativeObservedAt(observations))
	return health, nil
}

// operatorNativeObservedAt is the owner's own observation time of the runtime
// composition, when the owner published one.
func operatorNativeObservedAt(observations map[string]any) string {
	if value, ok := observations["observedAt"].(string); ok {
		return value
	}
	return ""
}

// probeOperatorGateway asks the Gateway owner for its own administrative
// answer. A Gateway owner that answers is ready; one that cannot is reported
// as unavailable.
func (s *Server) probeOperatorGateway(ctx context.Context, caller Caller) (map[string]any, error) {
	if s.gateway == nil {
		return operatorSource("gateway", nil, "owner_unconfigured", ""), nil
	}
	call, ownerCtx, err := s.authorizeOperatorOwner(ctx, caller, owneridentity.Gateway,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECHARGERECORDS,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT})
	if err != nil {
		return nil, err
	}
	limit := int32(1)
	if _, err = s.gateway.ListRechargeRecords(ownerCtx, &api.ListRechargeRecordsRpcRequest{Context: call, QueryLimit: &limit}); err != nil {
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded:
			return operatorSource("gateway", nil, "owner_unavailable", ""), nil
		default:
			return nil, err
		}
	}
	return operatorSource("gateway", map[string]any{"ready": true}, "", ""), nil
}

// readOperatorOverview composes the operator dashboard from the owners that
// hold each fact. A fact no owner holds any more is reported as unavailable
// instead of being carried over from a retired projection.
func (s *Server) readOperatorOverview(ctx context.Context, caller Caller) (map[string]any, error) {
	data := map[string]any{}
	totals, err := s.readOperatorAccountTotals(ctx, caller)
	if err != nil {
		if code := status.Code(err); code == codes.Unavailable || code == codes.DeadlineExceeded {
			data["accounts"] = operatorSource("tenant", nil, "owner_unavailable", "")
			data["wallet"] = operatorSource("gateway", nil, "owner_unavailable", "")
			data["keys"] = operatorSource("gateway", nil, "owner_unavailable", "")
			data["usage"] = operatorSource("gateway", nil, "owner_unavailable", "")
		} else {
			return nil, err
		}
	} else {
		data["accounts"] = operatorSource("tenant", map[string]any{
			"total": totals.total, "active": totals.active, "disabled": totals.total - totals.active,
		}, "", "")
		if totals.walletComplete {
			data["wallet"] = operatorSource("gateway", map[string]any{
				"currency": "USD", "usdMicros": strconv.FormatInt(totals.balance, 10),
			}, "", "")
		} else {
			data["wallet"] = operatorSource("gateway", nil, "owner_read_incomplete", "")
		}
		if totals.keysComplete {
			data["keys"] = operatorSource("gateway", map[string]any{"total": totals.keys}, "", "")
		} else {
			data["keys"] = operatorSource("gateway", nil, "owner_read_incomplete", "")
		}
		if totals.usageComplete {
			usage := map[string]any{
				"todayActualCostUsdMicros": totals.today,
				"totalActualCostUsdMicros": totals.cost,
			}
			if len(totals.platform) > 0 {
				platforms := make([]any, 0, len(totals.platform))
				for name, cost := range totals.platform {
					platforms = append(platforms, map[string]any{
						"platform":                 name,
						"todayActualCostUsdMicros": cost.today,
						"totalActualCostUsdMicros": cost.cost,
					})
				}
				usage["byPlatform"] = platforms
			}
			data["usage"] = operatorSource("gateway", usage, "", "")
		} else {
			data["usage"] = operatorSource("gateway", nil, "owner_read_incomplete", "")
		}
	}
	workspaces, total, err := s.readOperatorWorkspaceList(ctx, caller)
	if err != nil {
		if code := status.Code(err); code == codes.Unavailable || code == codes.DeadlineExceeded {
			data["workspaces"] = operatorSource("workspace", nil, "owner_unavailable", "")
		} else {
			return nil, err
		}
	} else {
		data["workspaces"] = operatorSource("workspace", map[string]any{"total": total}, "", "")
		_ = workspaces
	}
	// No owner publishes a platform-wide resource aggregate over the typed
	// contract this process holds.
	data["resources"] = operatorSource("fabric", nil, "owner_aggregate_not_available", "")
	// The billing reconciliation rows the retired owner kept have no owner
	// any more, so the count is not published as zero.
	data["reconciliation"] = operatorSource("ledger", nil, "reconciliation_owner_retired", "")
	health, err := s.readOperatorHealth(ctx, caller)
	if err != nil {
		return nil, err
	}
	data["health"] = operatorSource("gateway+workspace+fabric", health, "", "")
	return data, nil
}
