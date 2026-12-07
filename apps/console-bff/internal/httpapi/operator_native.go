package httpapi

import (
	"context"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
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
	operatorNativeAccountPageSize    = 50
	operatorNativeWorkspacePageSize  = 100
	operatorNativeMaxPages           = 50
	operatorWorkspaceReadConcurrency = 6
)

// operatorAccountTotals aggregates the Tenant owner's commercial account pages. A field the owner could not answer for one account stays
// incomplete, and the operator console reports that field as unavailable
// instead of publishing the sum of the accounts it could read.
const operatorCommercialSegment = "external_commercial"

type operatorAccountTotals struct {
	summary *api.OperatorAccountSegmentSummary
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

type operatorOverviewFlights struct {
	accounts   singleflight.Group
	workspaces singleflight.Group
	fabric     singleflight.Group
	gateway    singleflight.Group
	ledger     singleflight.Group
}

type operatorOverviewFlightKey struct{}

func shareOperatorRead[T any](ctx context.Context, selectGroup func(*operatorOverviewFlights) *singleflight.Group, key string, read func() (T, error)) (T, error) {
	flights, ok := ctx.Value(operatorOverviewFlightKey{}).(*operatorOverviewFlights)
	if !ok {
		return read()
	}
	var zero T
	result := selectGroup(flights).DoChan(key, func() (any, error) { return read() })
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case completed := <-result:
		if completed.Err != nil {
			return zero, completed.Err
		}
		return completed.Val.(T), nil
	}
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

// readOperatorAccountTotals reads the Tenant owner's commercial accounts and Gateway readbacks.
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
	return shareOperatorRead(ctx, func(f *operatorOverviewFlights) *singleflight.Group { return &f.accounts }, "", func() (*operatorAccountTotals, error) {
		return s.collectOperatorAccountTotals(ownerCtx, call)
	})
}

func (s *Server) collectOperatorAccountTotals(ownerCtx context.Context, call *api.CallContext) (*operatorAccountTotals, error) {
	totals := &operatorAccountTotals{
		walletComplete: true,
		keysComplete:   true,
		usageComplete:  true,
		platform:       map[string]*operatorPlatformCost{},
	}
	read := int64(0)
	var expectedTotal int64
	seen := map[string]struct{}{}
	for page := 1; page <= operatorNativeMaxPages; page++ {
		response, err := s.tenant.ListOperatorAccounts(ownerCtx, &api.ListOperatorAccountsRpcRequest{
			Context: call, Page: int32(page), PageSize: operatorNativeAccountPageSize, Segment: operatorCommercialSegment,
		})
		if err != nil {
			return nil, err
		}
		if response == nil || response.Page != int32(page) || response.PageSize != operatorNativeAccountPageSize ||
			response.Total < 0 || int64(len(response.Items)) > int64(operatorNativeAccountPageSize) {
			return nil, status.Error(codes.DataLoss, "invalid Tenant operator accounts page")
		}
		if page == 1 {
			totals.summary = response.GetSummary()
			expectedTotal = response.GetTotal()
			if totals.summary != nil && totals.summary.GetExternalCommercialCount() != expectedTotal {
				return nil, status.Error(codes.Unavailable, "commercial account count changed during pagination")
			}
		}
		if response.GetTotal() != expectedTotal || read+int64(len(response.Items)) > expectedTotal {
			return nil, status.Error(codes.Unavailable, "commercial account page changed during pagination")
		}
		for _, entry := range response.Items {
			actorID := entry.GetActorId()
			if actorID == "" {
				return nil, status.Error(codes.DataLoss, "invalid operator account actor id")
			}
			if entry.GetSegment() != operatorCommercialSegment {
				return nil, status.Error(codes.Unavailable, "owner did not confirm commercial account membership")
			}
			if _, duplicate := seen[actorID]; duplicate {
				return nil, status.Error(codes.Unavailable, "commercial account page changed during pagination")
			}
			seen[actorID] = struct{}{}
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
	result, err := shareOperatorRead(ctx, func(f *operatorOverviewFlights) *singleflight.Group { return &f.workspaces }, "", func() (operatorWorkspaceList, error) {
		return s.collectOperatorWorkspaceList(ownerCtx, call)
	})
	return result.items, result.total, err
}

type operatorWorkspaceList struct {
	items []*api.OperatorWorkspace
	total int64
}

func (s *Server) collectOperatorWorkspaceList(ownerCtx context.Context, call *api.CallContext) (operatorWorkspaceList, error) {
	items := []*api.OperatorWorkspace{}
	total := int64(0)
	seen := map[string]bool{}
	for page := 1; page <= operatorNativeMaxPages; page++ {
		response, err := s.workspace.ListOperatorWorkspaces(ownerCtx, &api.ListOperatorWorkspacesRpcRequest{
			Context: call, Page: int32(page), PageSize: operatorNativeWorkspacePageSize,
		})
		if err != nil {
			return operatorWorkspaceList{}, err
		}
		if response == nil || response.Page != int32(page) || response.PageSize != operatorNativeWorkspacePageSize ||
			response.Total < 0 || int64(len(response.Items)) > int64(operatorNativeWorkspacePageSize) {
			return operatorWorkspaceList{}, status.Error(codes.DataLoss, "invalid Workspace owner page")
		}
		for _, item := range response.Items {
			id := item.GetWorkspace().GetId()
			if id == "" || seen[id] {
				return operatorWorkspaceList{}, status.Error(codes.DataLoss, "invalid Workspace owner identity")
			}
			seen[id] = true
			items = append(items, item)
		}
		total = response.Total
		if int64(len(items)) > total {
			return operatorWorkspaceList{}, status.Error(codes.DataLoss, "Workspace owner count is inconsistent")
		}
		if int64(len(items)) == total {
			return operatorWorkspaceList{items, total}, nil
		}
		if len(response.Items) == 0 {
			return operatorWorkspaceList{}, status.Error(codes.DataLoss, "Workspace owner page is short")
		}
	}
	return operatorWorkspaceList{}, status.Error(codes.ResourceExhausted, "operator workspace collection is larger than the composition bound")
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
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_STOPPED_HOT:
		return "stopped_hot"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_ARCHIVING:
		return "archiving"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_ARCHIVED_COLD:
		return "archived_cold"
	case api.WorkspaceStatusEnum_WORKSPACE_STATUS_ENUM_RESTORING:
		return "restoring"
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
	read, err := shareOperatorRead(ctx, func(f *operatorOverviewFlights) *singleflight.Group { return &f.fabric },
		strconv.Itoa(len(workspaceID))+":"+workspaceID+resourceSetID, func() (*api.ResourceReadback, error) {
			return s.fabric.ReadResources(ownerCtx, &api.ResourceReadbackRequest{
				Context: call, ResourceSetId: resourceSetID, WorkspaceId: workspaceID,
			})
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

// readOperatorWorkspaceRows bounds the number of owner reads in flight and
// records results and errors by input position.
func readOperatorWorkspaceRows[T any](workspaces []*api.OperatorWorkspace, read func(*api.OperatorWorkspace) (T, error)) ([]T, []error) {
	results := make([]T, len(workspaces))
	errs := make([]error, len(workspaces))
	workers := min(operatorWorkspaceReadConcurrency, len(workspaces))
	var group sync.WaitGroup
	for worker := range workers {
		group.Go(func() {
			for index := worker; index < len(workspaces); index += workers {
				results[index], errs[index] = read(workspaces[index])
			}
		})
	}
	group.Wait()
	return results, errs
}

type operatorWorkspaceObservations struct {
	runtime            map[string]any
	observedWorkspaces int
	resourceTotal      int
}

type operatorRuntimeObservation struct {
	data     map[string]any
	readback *api.ResourceReadback
}

func (s *Server) readOperatorRuntimeObservations(ctx context.Context, caller Caller) (map[string]any, error) {
	workspaces, total, err := s.readOperatorWorkspaceList(ctx, caller)
	if err != nil {
		return nil, err
	}
	observations, err := s.observeOperatorWorkspaces(ctx, caller, workspaces, total)
	return observations.runtime, err
}

// observeOperatorWorkspaces uses the same Fabric readback for runtime state and
// resource counts. Publish an aggregate only after all assigned sets are read.
func (s *Server) observeOperatorWorkspaces(ctx context.Context, caller Caller, workspaces []*api.OperatorWorkspace, total int64) (operatorWorkspaceObservations, error) {
	rows, errs := readOperatorWorkspaceRows(workspaces, func(workspace *api.OperatorWorkspace) (operatorRuntimeObservation, error) {
		return s.readOperatorRuntimeObservation(ctx, caller, workspace)
	})
	var readErr error
	for _, err := range errs {
		if err == nil {
			continue
		}
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded, codes.NotFound:
			if readErr == nil || status.Code(readErr) == codes.NotFound {
				readErr = err
			}
		default:
			return operatorWorkspaceObservations{}, err
		}
	}
	if readErr != nil {
		return operatorWorkspaceObservations{}, readErr
	}

	var result operatorWorkspaceObservations
	items := make([]any, 0, len(rows))
	running, suspended, pending, attention := 0, 0, 0, 0
	observed := 0
	var latest time.Time
	for _, row := range rows {
		observation := row.data
		if row.readback != nil {
			result.observedWorkspaces++
			result.resourceTotal += len(row.readback.GetResources())
			if stamp := row.readback.GetObservedAt(); stamp != nil && stamp.AsTime().After(latest) {
				latest = stamp.AsTime()
			}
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
	observedAt := ""
	if !latest.IsZero() {
		observedAt = latest.UTC().Format(time.RFC3339Nano)
	}
	result.runtime = map[string]any{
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
	}
	return result, nil
}

// readOperatorRuntimeObservation is one workspace's Runtime observation, read
// from the Workspace owner and the Fabric owner.
func (s *Server) readOperatorRuntimeObservation(ctx context.Context, caller Caller, item *api.OperatorWorkspace) (operatorRuntimeObservation, error) {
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
		return operatorRuntimeObservation{data: observation}, nil
	}
	read, err := s.readOperatorWorkspaceResources(ctx, caller, workspace.GetId(), item.GetResourceSetId())
	if err != nil {
		return operatorRuntimeObservation{}, err
	}
	observedAt := operatorTime(read.GetObservedAt())
	if read.GetObservedAt() != nil && observedAt == "" {
		return operatorRuntimeObservation{}, status.Error(codes.DataLoss, "invalid Fabric observation time")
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
	return operatorRuntimeObservation{data: observation, readback: read}, nil
}

type operatorWorkspaceSnapshot struct {
	total          int64
	listErr        error
	observations   operatorWorkspaceObservations
	observationErr error
}

func (s *Server) readOperatorWorkspaceSnapshot(ctx context.Context, caller Caller) (snapshot operatorWorkspaceSnapshot) {
	var workspaces []*api.OperatorWorkspace
	workspaces, snapshot.total, snapshot.listErr = s.readOperatorWorkspaceList(ctx, caller)
	if snapshot.listErr == nil {
		snapshot.observations, snapshot.observationErr = s.observeOperatorWorkspaces(ctx, caller, workspaces, snapshot.total)
	}
	return snapshot
}

func (s *Server) readOperatorHealth(ctx context.Context, caller Caller) (map[string]any, error) {
	var group sync.WaitGroup
	var gateway, ledger map[string]any
	var gatewayErr, ledgerErr error
	var workspaces operatorWorkspaceSnapshot
	group.Go(func() { gateway, gatewayErr = s.probeOperatorGateway(ctx, caller) })
	group.Go(func() { ledger, ledgerErr = s.probeOperatorLedger(ctx, caller) })
	group.Go(func() { workspaces = s.readOperatorWorkspaceSnapshot(ctx, caller) })
	group.Wait()
	if gatewayErr != nil {
		return nil, gatewayErr
	}
	if ledgerErr != nil {
		return nil, ledgerErr
	}
	return s.composeOperatorHealth(gateway, ledger, workspaces)
}

func (s *Server) composeOperatorHealth(gateway, ledger map[string]any, workspaces operatorWorkspaceSnapshot) (map[string]any, error) {
	fabricReason := ""
	runtimeReason := ""
	if s.fabric == nil {
		fabricReason = "owner_unconfigured"
	}
	if err := workspaces.listErr; err != nil {
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded:
			runtimeReason = "owner_unavailable"
		default:
			return nil, err
		}
	}
	if err := workspaces.observationErr; err != nil {
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded:
			runtimeReason = "owner_unavailable"
		case codes.NotFound:
			runtimeReason = "owner_read_incomplete"
		default:
			return nil, err
		}
	}
	if fabricReason == "" {
		fabricReason = runtimeReason
	}
	observations := workspaces.observations.runtime
	runtime := map[string]any{}
	for key, value := range observations {
		if key != "items" {
			runtime[key] = value
		}
	}
	observedAt := operatorNativeObservedAt(observations)
	var fabric any
	if fabricReason == "" {
		fabric = map[string]any{"ready": true, "observedWorkspaces": workspaces.observations.observedWorkspaces}
	}
	return map[string]any{
		"gateway": gateway,
		"ledger":  ledger,
		"fabric":  operatorSource("fabric", fabric, fabricReason, observedAt),
		"runtime": operatorSource("fabric", runtime, runtimeReason, observedAt),
	}, nil
}

// operatorNativeObservedAt is the owner's own observation time of the runtime
// composition, when the owner published one.
func operatorNativeObservedAt(observations map[string]any) string {
	if value, ok := observations["observedAt"].(string); ok {
		return value
	}
	return ""
}

func shareOperatorProbe(ctx context.Context, group func(*operatorOverviewFlights) *singleflight.Group, probe func() error) error {
	_, err := shareOperatorRead(ctx, group, "", func() (struct{}, error) { return struct{}{}, probe() })
	return err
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
	err = shareOperatorProbe(ctx, func(f *operatorOverviewFlights) *singleflight.Group { return &f.gateway }, func() error {
		_, err := s.gateway.ListRechargeRecords(ownerCtx, &api.ListRechargeRecordsRpcRequest{Context: call, QueryLimit: &limit})
		return err
	})
	if err != nil {
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded:
			return operatorSource("gateway", nil, "owner_unavailable", ""), nil
		default:
			return nil, err
		}
	}
	return operatorSource("gateway", map[string]any{"ready": true}, "", ""), nil
}

func (s *Server) probeOperatorLedger(ctx context.Context, caller Caller) (map[string]any, error) {
	if s.ledger == nil {
		return operatorSource("ledger", nil, "owner_unconfigured", ""), nil
	}
	call, ownerCtx, err := s.authorizeOperatorOwner(ctx, caller, owneridentity.Ledger,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECEIPTS,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_RECEIPT})
	if err != nil {
		return nil, err
	}
	err = shareOperatorProbe(ctx, func(f *operatorOverviewFlights) *singleflight.Group { return &f.ledger }, func() error {
		_, err := s.ledger.ListReceipts(ownerCtx, &api.ListReceiptsRpcRequest{Context: call, QueryLimit: proto.Int32(1)})
		return err
	})
	if err != nil {
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded:
			return operatorSource("ledger", nil, "owner_unavailable", ""), nil
		default:
			return nil, err
		}
	}
	return operatorSource("ledger", map[string]any{"ready": true}, "", ""), nil
}

// readOperatorOverview composes the operator dashboard from the owners that
// hold each fact. A fact no owner holds any more is reported as unavailable
// instead of being carried over from a retired projection.
func (s *Server) readOperatorOverview(ctx context.Context, caller Caller) (map[string]any, error) {
	// Each branch authorizes this caller before joining its platform-wide read.
	ctx = context.WithValue(ctx, operatorOverviewFlightKey{}, &s.operatorOverview)
	data := map[string]any{}
	var group sync.WaitGroup
	var totals *operatorAccountTotals
	var err, gatewayErr, ledgerErr error
	var workspaces operatorWorkspaceSnapshot
	var gateway, ledger map[string]any
	group.Go(func() { totals, err = s.readOperatorAccountTotals(ctx, caller) })
	group.Go(func() { workspaces = s.readOperatorWorkspaceSnapshot(ctx, caller) })
	group.Go(func() { gateway, gatewayErr = s.probeOperatorGateway(ctx, caller) })
	group.Go(func() { ledger, ledgerErr = s.probeOperatorLedger(ctx, caller) })
	group.Wait()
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
		accounts := map[string]any{
			"total": totals.total, "active": totals.active, "disabled": totals.total - totals.active,
			"scope": operatorCommercialSegment,
		}
		if summary := totals.summary; summary != nil {
			accounts["totalGatewayUsers"] = summary.GetTotalGatewayUsers()
			accounts["unclassifiedCount"] = summary.GetUnclassifiedCount()
			accounts["unclassifiedWithBalanceCount"] = summary.GetUnclassifiedWithBalanceCount()
			accounts["internalAndTestCount"] = summary.GetInternalStaffCount() + summary.GetSandboxTestCount()
			accounts["otherCount"] = summary.GetOtherCount() + summary.GetSandboxTestCount() + summary.GetUnclassifiedCount()
		}
		data["accounts"] = operatorSource("tenant", accounts, "", "")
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
	if workspaces.listErr != nil {
		data["workspaces"] = operatorSource("workspace", nil, "owner_unavailable", "")
	} else {
		data["workspaces"] = operatorSource("workspace", map[string]any{"total": workspaces.total}, "", "")
	}
	if gatewayErr != nil {
		return nil, gatewayErr
	}
	if ledgerErr != nil {
		return nil, ledgerErr
	}
	health, err := s.composeOperatorHealth(gateway, ledger, workspaces)
	if err != nil {
		return nil, err
	}
	fabric := health["fabric"].(map[string]any)
	if reason, unavailable := fabric["reasonCode"].(string); unavailable {
		data["resources"] = operatorSource("fabric", nil, reason, "")
	} else {
		data["resources"] = operatorSource("fabric", map[string]any{"total": workspaces.observations.resourceTotal}, "", operatorNativeObservedAt(workspaces.observations.runtime))
	}
	data["reconciliation"] = operatorSource("ledger", nil, "reconciliation_owner_retired", "")
	data["health"] = operatorSource("gateway+workspace+fabric+ledger", health, "", "")
	return data, nil
}
