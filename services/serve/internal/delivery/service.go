// Package delivery owns the Serve product read surface over Serve's own
// database.
//
// Serve is the sole owner of per-Workspace Agent delivery state: the current
// selected Deployment, the Agent runtime instance with its readiness/access
// facts, and the access binding. This package reads exactly those owner-local
// rows and never substitutes another owner's fact for Serve's own delivery
// truth:
//
//   - a Fabric resource being ready is NOT application readiness; only Serve's
//     persisted runtime-instance observation proves the Agent is available;
//   - the Workspace does not store a deployment pointer or access copy here;
//   - an access URL is reported only for the current Agent whose own runtime
//     instance is ready, never composed from history.
//
// Reserve and Deploy retain original delivery identity and require live owner
// readbacks; version switching and external route CAS remain separate actions.
package delivery

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

// AuthorizeFunc is the thin adapter to the live CloudIdentity typed authority.
// It stores no decisions; the owner fails closed when it is absent or refuses.
type AuthorizeFunc func(context.Context, *api.CallContext, api.AuthorizationActionEnum, *api.AuthorizationResource, ownerservice.ResourceScope) error

// Service implements the ServeProductService read surface over Serve's own
// store.
type Service struct {
	api.UnimplementedServeProductServiceServer
	api.UnimplementedServeAgentCoordinationServer
	api.UnimplementedServeRuntimeAdapterServer
	api.UnimplementedServeAccessControlServer
	api.UnimplementedServePlanChangeControlServer
	api.UnimplementedOwnerCommitReadbackServer
	api.UnimplementedClaimUsageReadbackServer
	DB         *sql.DB
	Store      *ownerstore.Store
	Authorize  AuthorizeFunc
	Identity   api.CloudIdentityAuthorizationClient
	Capability api.CapabilityProductServiceClient
	References api.CapabilityCoordinationClient
	// RuntimeReleases is the Runtime Control read surface Serve uses to confirm the
	// exact approved Runtime Release behind a default OPL App selection. It carries
	// no Build or CapabilityVersion; the release's own publisher contract supplies
	// the immutable artifact and the application revision template.
	RuntimeReleases api.RuntimeControlProductServiceClient
	Resources       api.FabricCoordinationClient
	// Gateway is the only owner that may mint a Workspace-managed Gateway key and
	// write it to the approved Secret store. Serve never holds the raw key; it
	// carries only the opaque binding identity into the deployment.
	Gateway api.GatewayCoordinationClient
	Runtime RuntimeAdapter
	// Access serves the Workspace application entry. It reads the same
	// Serve-owned access binding the route state machine commits, so the process
	// that decides which instance is current and the process that proxies to it
	// can never disagree.
	Access      *AccessEntry
	LedgerInbox api.DomainInboxClient
}

type deliveryCanceler struct{ cancel context.CancelFunc }

func (c deliveryCanceler) Close() error {
	c.cancel()
	return nil
}

// New binds the read surface to Serve's own database and the live authorizer.
func New(db *sql.DB, authorize AuthorizeFunc) (*Service, error) {
	if db == nil || authorize == nil {
		return nil, errors.New("serve database and live authorization are required")
	}
	store, err := ownerstore.New(db, "serve")
	if err != nil {
		return nil, err
	}
	return &Service{DB: db, Store: store, Authorize: authorize}, nil
}

// Register exposes the Serve product surface behind the shared identity
// interceptor.
func (s *Service) Register(server *ownerservice.Server) error {
	return server.RegisterGroup("ServeProductService", func(g *grpc.Server) {
		api.RegisterServeProductServiceServer(g, s)
		api.RegisterServeAgentCoordinationServer(g, s)
		api.RegisterServeRuntimeAdapterServer(g, s)
		api.RegisterServeAccessControlServer(g, s)
		api.RegisterServePlanChangeControlServer(g, s)
		api.RegisterOwnerCommitReadbackServer(g, s)
		api.RegisterClaimUsageReadbackServer(g, s)
	})
}

// Configure is the Serve owner process's product wiring: it opens the live
// CloudIdentity authorizer, binds the read surface to Serve's own database and
// registers the product group. It is the single wiring path the process and its
// tests both use, so readiness and the served surface cannot drift from what a
// test proves.
//
// A process without its own database has nothing to read and reports
// handlers-not-implemented, exactly like an owner with no product group.
func Configure(server *ownerservice.Server, database *ownerservice.Database, config ownerservice.Config) error {
	return ConfigureWithEnv(server, database, config, os.Getenv)
}

func ConfigureWithEnv(server *ownerservice.Server, database *ownerservice.Database, config ownerservice.Config, getenv func(string) string) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	if database == nil {
		return ownerservice.ErrHandlersNotImplemented
	}
	authorizer, conn, err := ownerservice.AuthorizerFromConfig(config)
	if err != nil {
		return err
	}
	if conn != nil {
		if err := server.TrackCloser(conn); err != nil {
			return err
		}
	}
	service, err := New(database.DB(), authorizer.Authorize)
	if err != nil {
		return err
	}
	if conn != nil {
		service.Identity = api.NewCloudIdentityAuthorizationClient(conn)
	}
	if address := getenv("OPL_CAPABILITY_ADDR"); address != "" {
		options, err := config.TLS.DialOptions(config.Owner.Service(), owneridentity.DeploymentUnitTransportPrincipal(owneridentity.Capability), getenv("OPL_CAPABILITY_TOKEN"))
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(address, options...)
		if err != nil {
			return err
		}
		if err = server.TrackCloser(conn); err != nil {
			return err
		}
		service.Capability = api.NewCapabilityProductServiceClient(conn)
		service.References = api.NewCapabilityCoordinationClient(conn)
	}
	if address := getenv("OPL_RUNTIME_CONTROL_ADDR"); address != "" {
		options, err := config.TLS.DialOptions(config.Owner.Service(), owneridentity.DeploymentUnitTransportPrincipal(owneridentity.RuntimeControl), getenv("OPL_RUNTIME_CONTROL_TOKEN"))
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(address, options...)
		if err != nil {
			return err
		}
		if err = server.TrackCloser(conn); err != nil {
			return err
		}
		service.RuntimeReleases = api.NewRuntimeControlProductServiceClient(conn)
	}
	if address := getenv("OPL_FABRIC_COORDINATION_ADDR"); address != "" {
		options, err := config.TLS.DialOptions(config.Owner.Service(), owneridentity.DeploymentUnitTransportPrincipal(owneridentity.Fabric), getenv("OPL_FABRIC_COORDINATION_TOKEN"))
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(address, options...)
		if err != nil {
			return err
		}
		if err = server.TrackCloser(conn); err != nil {
			return err
		}
		service.Resources = api.NewFabricCoordinationClient(conn)
	}
	if address := getenv("OPL_GATEWAY_ADDR"); address != "" {
		options, err := config.TLS.DialOptions(config.Owner.Service(), owneridentity.DeploymentUnitTransportPrincipal(owneridentity.Gateway), getenv("OPL_GATEWAY_TOKEN"))
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(address, options...)
		if err != nil {
			return err
		}
		if err = server.TrackCloser(conn); err != nil {
			return err
		}
		service.Gateway = api.NewGatewayCoordinationClient(conn)
	}
	origin := RouteOriginFromEnvWith(getenv)
	if err := configureAgentExecutionWithEnv(service, origin, getenv); err != nil {
		return err
	}
	if address := strings.TrimSpace(getenv("OPL_LEDGER_ADDR")); address != "" {
		options, err := config.TLS.DialOptions(config.Owner.Service(), owneridentity.DeploymentUnitTransportPrincipal(owneridentity.Ledger), getenv("OPL_LEDGER_TOKEN"))
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(address, options...)
		if err != nil {
			return err
		}
		if err = server.TrackCloser(conn); err != nil {
			return err
		}
		service.LedgerInbox = api.NewDomainInboxClient(conn)
	}
	accessEntry, err := NewAccessEntry(database.DB(), origin)
	if err != nil {
		return err
	}
	if address := strings.TrimSpace(getenv("OPL_WORKSPACE_ADDR")); address != "" {
		options, err := config.TLS.DialOptions(config.Owner.Service(), owneridentity.DeploymentUnitTransportPrincipal(owneridentity.Workspace), getenv("OPL_WORKSPACE_TOKEN"))
		if err != nil {
			return err
		}
		conn, err := grpc.NewClient(address, options...)
		if err != nil {
			return err
		}
		if err = server.TrackCloser(conn); err != nil {
			return err
		}
		accessEntry.Entitlement = WorkspaceEntitlement{Client: api.NewWorkspaceAccessReadbackClient(conn)}
	}
	service.Access = accessEntry
	if err := startAccessEntry(server, accessEntry, getenv("OPL_SERVE_ACCESS_ADDR")); err != nil {
		return err
	}
	if service.LedgerInbox != nil {
		deliveryCtx, cancel := context.WithCancel(context.Background())
		if err := server.TrackCloser(deliveryCanceler{cancel: cancel}); err != nil {
			cancel()
			return err
		}
		go service.RunLedgerDelivery(deliveryCtx)
	}
	if service.Runtime != nil && service.Resources != nil && service.References != nil && service.Identity != nil {
		replacementCtx, cancel := context.WithCancel(context.Background())
		if err := server.TrackCloser(deliveryCanceler{cancel: cancel}); err != nil {
			cancel()
			return err
		}
		go service.RunReplacementDriver(replacementCtx, defaultReplacementSweepInterval)
	}
	return service.Register(server)
}

// DeliverLedgerEvents retries Serve's declared Ledger consumer independently
// from Workspace. A missing Ledger connection leaves the delivery pending so a
// later process restart can replay the same immutable event identity.
func (s *Service) DeliverLedgerEvents(ctx context.Context) error {
	_, err := s.deliverLedgerEvents(ctx)
	return err
}

func (s *Service) deliverLedgerEvents(ctx context.Context) (bool, error) {
	worked := false
	if s.LedgerInbox == nil {
		return worked, nil
	}
	pending, err := s.Store.PendingDeliveries(ctx, "ledger", 20)
	if err != nil {
		return worked, err
	}
	for _, delivery := range pending {
		e := delivery.Event
		if e.EventType != "serve.agent_readiness_observed.v1" {
			continue
		}
		worked = true
		payload := &api.RuntimeReadinessObservedEvent{}
		if err := protojson.Unmarshal(e.Payload, payload); err != nil {
			_ = s.Store.RecordDeliveryFailure(ctx, delivery.DeliveryID, "invalid_payload", time.Now().UTC().Add(time.Minute))
			continue
		}
		envelope := &api.EventEnvelope{EventId: e.ID, EventType: e.EventType, SchemaVersion: e.SchemaVersion, Owner: "serve", TenantId: e.TenantID, Scope: "tenant", AggregateId: e.AggregateID, AggregateVersion: e.AggregateRevision, RequestId: e.CorrelationID, OccurredAt: timestamppb.New(e.OccurredAt), Payload: &api.EventEnvelope_RuntimeReadinessObserved{RuntimeReadinessObserved: payload}}
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		ack, callErr := s.LedgerInbox.Deliver(callCtx, &api.DeliverEventRequest{AuthenticatedProducer: "serve", Event: envelope})
		cancel()
		if callErr != nil || ack.GetEventId() != e.ID || ack.GetConsumer() != "ledger" || !ack.GetCommitted() {
			if err := s.Store.RecordDeliveryFailure(ctx, delivery.DeliveryID, "consumer_unavailable", time.Now().UTC().Add(5*time.Second)); err != nil {
				return worked, err
			}
			continue
		}
		if err := s.Store.AcknowledgeDelivery(ctx, "ledger", e.ID); err != nil {
			return worked, err
		}
	}
	return worked, nil
}

func (s *Service) RunLedgerDelivery(ctx context.Context) {
	runDeliveryPoll(ctx, time.Second, s.deliverLedgerEvents)
}

func runDeliveryPoll(ctx context.Context, base time.Duration, poll func(context.Context) (bool, error)) {
	const maxIdle = 15 * time.Second
	delay := base
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if ctx.Err() != nil {
				return
			}
		}
		worked, _ := poll(ctx)
		if worked {
			delay = base
		}
		timer.Reset(delay)
		if delay < maxIdle {
			delay = min(2*delay, maxIdle)
		}
	}
}

func limit(n int32) int {
	if n <= 0 {
		return 50
	}
	if n > 100 {
		return 100
	}
	return int(n)
}

func upper(v string) string { return strings.ToUpper(strings.TrimSpace(v)) }

func dbError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return status.Error(codes.NotFound, "resource not found")
	}
	return status.Error(codes.Internal, "serve persistence failed")
}

// workspaceTenant resolves the owning tenant of a Workspace from Serve's own
// records: the Operation that created the delivery carries the tenant. A
// Workspace Serve has never delivered has no tenant here, so a tenant-scoped
// caller cannot claim it.
func workspaceTenantAt(ctx context.Context, q rowQueryer, workspaceID string) (string, bool, error) {
	var tenant sql.NullString
	var count int
	err := q.QueryRowContext(ctx, `
		SELECT tenant_id,COUNT(*) OVER() FROM (
		 SELECT o.tenant_id FROM serve.agent_deployments d JOIN serve.operations o ON o.id=d.operation_id WHERE d.workspace_id=$1 AND o.tenant_id IS NOT NULL
		 UNION SELECT tenant_id FROM serve.operations WHERE kind='runtime_retire' AND resource_id=$1 AND tenant_id IS NOT NULL
		) owners`, workspaceID).Scan(&tenant, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if count != 1 {
		return "", false, status.Error(codes.DataLoss, "Workspace delivery ownership is ambiguous")
	}
	return tenant.String, true, nil
}

// authorize resolves the persisted owner of the target Workspace, enforces that
// the caller's own scope covers it, then defers the live decision to
// CloudIdentity. A caller cannot widen its scope by presenting a different
// workspace id: Serve's persisted tenant decides, not the request.
//
// This admission serves actions that may create a Workspace's first Serve
// record, so a Workspace with no delivery record yet is decided by the live
// authority alone. Reads of an existing delivery fact use authorizeRead.
func (s *Service) authorize(ctx context.Context, call *api.CallContext, action api.AuthorizationActionEnum, workspaceID string) error {
	return s.authorizeWorkspace(ctx, call, action, workspaceID, false)
}

// authorizeRead admits a read of Serve's delivery facts for one Workspace.
//
// A read answers only for a Workspace Serve has delivered to the caller's own
// tenant. A Workspace whose delivery belongs to another tenant and a Workspace
// with no delivery record at all are refused with the same decision, so a read
// cannot be used to learn whether Serve has delivered an opaque Workspace id.
func (s *Service) authorizeRead(ctx context.Context, call *api.CallContext, action api.AuthorizationActionEnum, workspaceID string) error {
	return s.authorizeWorkspace(ctx, call, action, workspaceID, true)
}

// authorizeWorkspace is the shared admission behind authorize and authorizeRead.
// refuseUndelivered makes a tenant-scoped read of a Workspace with no delivery
// record the same refusal as a read of another tenant's Workspace.
func (s *Service) authorizeWorkspace(ctx context.Context, call *api.CallContext, action api.AuthorizationActionEnum, workspaceID string, refuseUndelivered bool) error {
	return s.authorizeWorkspaceAt(ctx, s.DB, call, action, workspaceID, refuseUndelivered)
}

func (s *Service) authorizeWorkspaceAt(ctx context.Context, q rowQueryer, call *api.CallContext, action api.AuthorizationActionEnum, workspaceID string, refuseUndelivered bool) error {
	workspaceID = strings.TrimSpace(workspaceID)
	if call == nil || workspaceID == "" {
		return status.Error(codes.InvalidArgument, "authenticated call context and workspace are required")
	}
	if err := ownerservice.ValidateCallContext(ctx, call); err != nil {
		return err
	}
	tenant, known, err := workspaceTenantAt(ctx, q, workspaceID)
	if err != nil {
		return dbError(err)
	}
	callerTenant := call.GetScope().GetTenant().GetTenantId()
	platform := call.GetScope().GetPlatform() != nil
	// Serve's own delivery records are authoritative for the tenant of a Workspace
	// it has delivered; a caller whose own scope names a different tenant is
	// refused before the live authority is even consulted. On the read surface the
	// same refusal covers a Workspace with no delivery record: the denial is
	// identical in code and message, so the read cannot separate another tenant's
	// Workspace from an id Serve has never delivered.
	foreign := known && callerTenant != tenant
	undelivered := !known && refuseUndelivered
	if !platform && (foreign || undelivered) {
		return status.Error(codes.PermissionDenied, "workspace belongs to another tenant")
	}
	// The declared scope must match the caller's own scope or the shared authorizer
	// refuses before CloudIdentity is even asked. A platform-scoped caller is
	// therefore declared as a platform resource; a tenant-scoped caller is declared
	// with the persisted tenant, or with its own tenant when Serve has no delivery
	// record and must not invent one — the live decision remains the authority for
	// that case.
	scope := ownerservice.ResourceScope{}
	if !platform {
		scope.TenantID = tenant
		if !known {
			scope.TenantID = callerTenant
		}
	}
	resource := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: &workspaceID}
	return s.Authorize(ctx, call, action, resource, scope)
}

// ListDeployments returns the Serve-owned delivery attempts for one Workspace.
func (s *Service) ListDeployments(ctx context.Context, r *api.ListDeploymentsRpcRequest) (*api.DeploymentPage, error) {
	return s.listDeployments(ctx, r, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTDEPLOYMENTS)
}

// ListOperatorDeployments reads the same Serve snapshot under the dedicated
// platform permission. Customer permissions never change with caller scope.
func (s *Service) ListOperatorDeployments(ctx context.Context, r *api.ListDeploymentsRpcRequest) (*api.DeploymentPage, error) {
	if err := validateOperatorReadContext(ctx, r.GetContext(), r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	return s.listDeployments(ctx, r, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORDEPLOYMENTS)
}

// validateOperatorReadContext admits only a verified platform caller and an
// exact resource identity. Authorization and persistence must use the same ID.
func validateOperatorReadContext(ctx context.Context, call *api.CallContext, workspaceID string) error {
	if call == nil || workspaceID == "" || workspaceID != strings.TrimSpace(workspaceID) {
		return status.Error(codes.InvalidArgument, "authenticated call context and exact workspace are required")
	}
	if err := ownerservice.ValidateCallContext(ctx, call); err != nil {
		return err
	}
	peer, _ := ownerservice.PeerOwner(ctx)
	if peer != owneridentity.ConsoleBFF {
		return status.Error(codes.PermissionDenied, "operator read requires Console BFF peer")
	}
	if call.GetScope().GetPlatform() == nil {
		return status.Error(codes.PermissionDenied, "operator read requires platform scope")
	}
	return nil
}

func (s *Service) listDeployments(ctx context.Context, r *api.ListDeploymentsRpcRequest, action api.AuthorizationActionEnum) (*api.DeploymentPage, error) {
	if r.GetContext() == nil || strings.TrimSpace(r.GetWorkspaceId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "authenticated call context and workspace are required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	// Tenant attribution, history and selection all read the same owner snapshot.
	if err := s.authorizeWorkspaceAt(ctx, tx, r.GetContext(), action, r.GetWorkspaceId(), true); err != nil {
		return nil, err
	}
	n := limit(r.GetQueryLimit())
	// The page order is the schema's own list index: newest delivery first, with
	// the id breaking ties. The cursor names a row rather than a bare id so the
	// keyset comparison uses the same (created_at, id) pair the index orders by;
	// ordering by id alone would report a different "newest" than the current-Agent
	// selection uses.
	rows, err := tx.QueryContext(ctx, `
		SELECT id, workspace_id, capability_version_id, runtime_instance_id, previous_deployment_id,
		       status, data_compatibility, created_at, updated_at, runtime_version_id
		FROM serve.agent_deployments
		WHERE workspace_id = $1 AND ($2 = '' OR (created_at, id) < (
			SELECT created_at, id FROM serve.agent_deployments WHERE workspace_id = $1 AND id = $2
		))
		ORDER BY created_at DESC, id DESC
		LIMIT $3`, r.GetWorkspaceId(), r.GetQueryCursor(), n+1)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()
	page := &api.DeploymentPage{}
	for rows.Next() {
		item, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError(err)
	}
	if err := rows.Close(); err != nil {
		return nil, dbError(err)
	}
	if len(page.Items) > n {
		page.Items = page.Items[:n]
		cursor := page.Items[n-1].GetId()
		page.NextCursor = &cursor
	}
	// These owner selections cover the whole Workspace, independently of the
	// history cursor and limit. scanDeployment maps only sql.ErrNoRows to
	// NotFound; persistence and decoding errors remain failures.
	page.CurrentDeployment, err = scanDeployment(tx.QueryRowContext(ctx, `
		SELECT id, workspace_id, capability_version_id, runtime_instance_id, previous_deployment_id,
		       status, data_compatibility, created_at, updated_at, runtime_version_id
		FROM serve.agent_deployments
		WHERE workspace_id = $1 AND status = 'active'`, r.GetWorkspaceId()))
	if err != nil && status.Code(err) != codes.NotFound {
		return nil, err
	}
	page.LatestAttempt, err = scanDeployment(tx.QueryRowContext(ctx, `
		SELECT id, workspace_id, capability_version_id, runtime_instance_id, previous_deployment_id,
		       status, data_compatibility, created_at, updated_at, runtime_version_id
		FROM serve.agent_deployments
		WHERE workspace_id = $1
		ORDER BY created_at DESC, id DESC LIMIT 1`, r.GetWorkspaceId()))
	if err != nil && status.Code(err) != codes.NotFound {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	return page, nil
}

// GetDeployment returns one Serve-owned deployment for one Workspace.
func (s *Service) GetDeployment(ctx context.Context, r *api.GetDeploymentRpcRequest) (*api.Deployment, error) {
	if err := s.authorizeRead(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETDEPLOYMENT, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(r.GetDeploymentId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "deployment id is required")
	}
	row := s.DB.QueryRowContext(ctx, `
		SELECT id, workspace_id, capability_version_id, runtime_instance_id, previous_deployment_id,
		       status, data_compatibility, created_at, updated_at, runtime_version_id
		FROM serve.agent_deployments
		WHERE workspace_id = $1 AND id = $2`, r.GetWorkspaceId(), r.GetDeploymentId())
	item, err := scanDeployment(row)
	if err != nil {
		return nil, err
	}
	return item, nil
}

// GetWorkspaceAccess reports the current Agent's access facts for one Workspace.
//
// The authentication mode is projected from the deployment descriptor's declared
// exposure policy, and credentials are reported as available only when the
// current Agent's own runtime instance is ready. Missing or unsupported entry
// facts are refused; a provisioned resource is never a ready application. No
// access expiry is invented when the provider has supplied none.
func (s *Service) GetWorkspaceAccess(ctx context.Context, r *api.GetWorkspaceAccessRpcRequest) (*api.WorkspaceAccess, error) {
	if err := s.authorizeRead(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEACCESS, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	return s.workspaceAccess(ctx, r.GetWorkspaceId())
}

// GetOperatorWorkspaceAccess retains Serve's current runtime/access truth and
// revalidates the dedicated action with the original platform CallContext.
func (s *Service) GetOperatorWorkspaceAccess(ctx context.Context, r *api.GetWorkspaceAccessRpcRequest) (*api.WorkspaceAccess, error) {
	if err := validateOperatorReadContext(ctx, r.GetContext(), r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	if err := s.authorizeRead(ctx, r.GetContext(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATORWORKSPACEACCESS, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	return s.workspaceAccess(ctx, r.GetWorkspaceId())
}

func (s *Service) workspaceAccess(ctx context.Context, workspaceID string) (*api.WorkspaceAccess, error) {
	deploymentID, mode, ready, url, err := s.currentAgentAccess(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if !ready || (mode != api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_APPLICATION_LOGIN && mode != api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_ANONYMOUS) {
		return nil, appAccessUnavailable()
	}
	access := &api.WorkspaceAccess{WorkspaceId: workspaceID, DeploymentId: deploymentID}
	access.AuthenticationMode = mode
	available := mode == api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_APPLICATION_LOGIN
	access.ApplicationCredentialsAvailable = &available
	access.Url = url
	return access, nil
}

func appAccessUnavailable() error {
	return owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "the current application has no confirmed supported access entry"), api.ErrorCodeEnum_ERROR_CODE_ENUM_APP_ACCESS_UNAVAILABLE)
}

// currentAgentAccess reads the current active deployment and its own runtime
// instance. The access URL and readiness come from Serve's runtime observation;
// a Fabric resource fact never appears here.
func (s *Service) currentAgentAccess(ctx context.Context, workspaceID string) (string, api.WorkspaceAccessAuthenticationModeEnum, bool, string, error) {
	var descriptorRaw []byte
	var accessURL sql.NullString
	var deploymentID, statusText string
	err := s.DB.QueryRowContext(ctx, `
		SELECT d.id, i.deployment_descriptor, i.access_url, i.status
		FROM serve.agent_deployments d
		JOIN serve.agent_runtime_instances i ON i.deployment_id = d.id
		WHERE d.workspace_id = $1 AND d.status = 'active'
        AND NOT EXISTS (SELECT 1 FROM serve.access_bindings b WHERE b.workspace_id=d.workspace_id AND b.delivery_drain_operation_id IS NOT NULL)
		ORDER BY d.created_at DESC, d.id DESC
		LIMIT 1`, workspaceID).Scan(&deploymentID, &descriptorRaw, &accessURL, &statusText)
	if errors.Is(err, sql.ErrNoRows) {
		return "", api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_UNSPECIFIED, false, "", nil
	}
	if err != nil {
		return "", 0, false, "", dbError(err)
	}
	descriptor := &api.DeploymentDescriptor{}
	if err := publicjson.Unmarshal(descriptorRaw, descriptor); err != nil {
		return "", 0, false, "", appAccessUnavailable()
	}
	mode := accessMode(descriptor.GetApplicationRevision().GetExposurePolicy())
	observedURL := strings.TrimSpace(accessURL.String)
	entry, parseErr := url.Parse(observedURL)
	validEntry := parseErr == nil && entry.Hostname() != "" && (entry.Scheme == "http" || entry.Scheme == "https") && entry.User == nil
	ready := statusText == "ready" && accessURL.Valid && validEntry
	return deploymentID, mode, ready, observedURL, nil
}

// accessMode maps the descriptor's declared exposure policy to the access
// vocabulary. It is a projection of the deployment's own declaration, never a
// second policy writer.
func accessMode(policy api.WorkspaceApplicationRevisionExposurePolicyEnum) api.WorkspaceAccessAuthenticationModeEnum {
	switch policy {
	case api.WorkspaceApplicationRevisionExposurePolicyEnum_WORKSPACE_APPLICATION_REVISION_EXPOSURE_POLICY_ENUM_ANONYMOUS:
		return api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_ANONYMOUS
	case api.WorkspaceApplicationRevisionExposurePolicyEnum_WORKSPACE_APPLICATION_REVISION_EXPOSURE_POLICY_ENUM_APPLICATION:
		return api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_APPLICATION_LOGIN
	case api.WorkspaceApplicationRevisionExposurePolicyEnum_WORKSPACE_APPLICATION_REVISION_EXPOSURE_POLICY_ENUM_CLOUD_PRIVATE:
		return api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_CLOUD_PRIVATE
	default:
		return api.WorkspaceAccessAuthenticationModeEnum_WORKSPACE_ACCESS_AUTHENTICATION_MODE_ENUM_UNSPECIFIED
	}
}

// rowScanner is the shared shape sql.Row and sql.Rows both satisfy.
type rowScanner interface{ Scan(dest ...any) error }

func scanDeployment(row rowScanner) (*api.Deployment, error) {
	var (
		out              api.Deployment
		runtimeID        sql.NullString
		runtimeVersionID sql.NullString
		previousID       sql.NullString
		rawCompatibility []byte
		statusText       string
		created, updated time.Time
	)
	if err := row.Scan(&out.Id, &out.WorkspaceId, &out.CapabilityVersionId, &runtimeID, &previousID,
		&statusText, &rawCompatibility, &created, &updated, &runtimeVersionID); err != nil {
		return nil, dbError(err)
	}
	if runtimeVersionID.Valid {
		out.RuntimeVersionId = &runtimeVersionID.String
	}
	if runtimeID.Valid {
		out.RuntimeInstanceId = &runtimeID.String
	}
	if previousID.Valid {
		out.PreviousDeploymentId = &previousID.String
	}
	statusValue, ok := api.DeploymentStatusEnum_value["DEPLOYMENT_STATUS_ENUM_"+upper(statusText)]
	if !ok {
		return nil, status.Error(codes.DataLoss, "invalid persisted deployment status")
	}
	out.Status = api.DeploymentStatusEnum(statusValue)
	compatibility := &api.DataCompatibility{}
	if err := publicjson.Unmarshal(rawCompatibility, compatibility); err != nil {
		return nil, status.Error(codes.DataLoss, "invalid persisted data compatibility")
	}
	out.DataCompatibility = compatibility
	out.CreatedAt = timestamppb.New(created.UTC())
	out.UpdatedAt = timestamppb.New(updated.UTC())
	return &out, nil
}
