// Package httpapi serves the BFF's same-origin REST surface.
//
// The BFF owns no business data. Every value it serves comes from the Cloud owner
// that wrote it, reached over the typed gRPC contract, so a missing or failing
// owner is reported as an upstream failure rather than replaced by a default.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"opl-cloud/apps/console-bff/internal/clients"
	"opl-cloud/apps/console-bff/internal/sysupdate"
	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/packages/contracts/go/officialapp"
)

// Server serves the Console BFF REST surface over typed owner reads.
type Server struct {
	operatorOverview operatorOverviewFlights
	featureTelemetry featureTelemetryRecorder
	featureCache     bffRuntimeFeatureCache
	staticCache      consoleStaticCache
	announcements    AnnouncementReader
	// operatorProvisioner is the retained owner activation command. It is separate
	// from the operator reads so activation is composed only when it is configured.
	operatorProvisioner OperatorProvisioner
	reader              OwnerReader
	identity            IdentityReader
	capability          api.CapabilityProductServiceClient
	runtimeControl      api.RuntimeControlProductServiceClient
	build               api.BuildProductServiceClient
	tenant              api.TenantProductServiceClient
	catalog             api.ResourceCatalogProductServiceClient
	gateway             api.GatewayProductServiceClient
	ledger              api.LedgerProductServiceClient
	// gatewayCoordination is the Gateway owner's typed settlement surface. The
	// one administrator wallet binding command reaches it; every other fact the
	// BFF serves still comes from the product read clients.
	gatewayCoordination       api.GatewayCoordinationClient
	workspace                 api.WorkspaceProductServiceClient
	fabric                    api.FabricCoordinationClient
	grantLimiterOnce          sync.Once
	grantLimiter              *fixedWindowLimiter
	getenv                    func(string) string
	softwareStore             softwareBlobStore
	softwareHTTPClient        *http.Client
	defaultSoftwareCatalogURL string
	softwareCatalogTTL        time.Duration
	systemUpdater             *sysupdate.Manager
	officialAppClient         *officialapp.Client
	ownerAdminSSO             *ownerAdminSSOReplayStore
}

// OwnerReader is the typed read surface the BFF needs. It is satisfied by the
// gRPC client set, and by a test double in unit tests.
type OwnerReader interface {
	DeliveryReader
	Operation(ctx context.Context, owner owneridentity.Owner, operationID string) (*api.Operation, error)
}

// NewServer returns the BFF REST server over the supplied owner reader. The
// caller must also supply the CloudIdentity identity reader the browser session
// and authorization preconditions are resolved through.
func NewServer(reader OwnerReader, identity IdentityReader) *Server {
	return NewServerWithEnv(reader, identity, os.Getenv)
}

// NewServerWithEnv returns the BFF REST server configured with a scoped environment getter.
func NewServerWithEnv(reader OwnerReader, identity IdentityReader, getenv func(string) string) *Server {
	if getenv == nil {
		getenv = os.Getenv
	}
	s := &Server{
		reader:                    reader,
		identity:                  identity,
		getenv:                    getenv,
		defaultSoftwareCatalogURL: defaultOfficialSoftwareCatalogURL,
		officialAppClient:         officialapp.DefaultClient(),
	}
	s.systemUpdater = sysupdate.New(sysupdate.Config{
		Env: getenv, RunningVersion: contracts.BakedProductVersion(),
		RunningSHA: contracts.BakedProductSourceSHA(), BuildType: contracts.BakedProductBuildType(),
	})
	if a, ok := reader.(AnnouncementReader); ok {
		s.announcements = a
	}
	if p, ok := reader.(OperatorProvisioner); ok {
		s.operatorProvisioner = p
	}
	if p, ok := reader.(interface {
		PublisherClients() (api.CapabilityProductServiceClient, api.BuildProductServiceClient)
	}); ok {
		s.capability, s.build = p.PublisherClients()
	}
	if p, ok := reader.(interface {
		RuntimeControlClient() api.RuntimeControlProductServiceClient
	}); ok {
		s.runtimeControl = p.RuntimeControlClient()
	}
	if p, ok := reader.(interface {
		TenantClient() api.TenantProductServiceClient
	}); ok {
		s.tenant = p.TenantClient()
	}
	if p, ok := reader.(interface {
		CatalogClient() api.ResourceCatalogProductServiceClient
	}); ok {
		s.catalog = p.CatalogClient()
	}
	if p, ok := reader.(interface {
		GatewayClient() api.GatewayProductServiceClient
	}); ok {
		s.gateway = p.GatewayClient()
	}
	if p, ok := reader.(interface {
		GatewayCoordinationClient() api.GatewayCoordinationClient
	}); ok {
		s.gatewayCoordination = p.GatewayCoordinationClient()
	}
	if p, ok := reader.(interface {
		WorkspaceClient() api.WorkspaceProductServiceClient
	}); ok {
		s.workspace = p.WorkspaceClient()
	}
	if p, ok := reader.(interface {
		LedgerClient() api.LedgerProductServiceClient
	}); ok {
		s.ledger = p.LedgerClient()
	}
	if p, ok := reader.(interface {
		FabricClient() api.FabricCoordinationClient
	}); ok {
		s.fabric = p.FabricClient()
	}
	return s
}

// Handler returns the BFF's same-origin REST handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// Core kernel routes: authentication, runtime feature control, core operator
	// diagnostics, account entitlements aggregation and read-only MCP/static shell.
	s.registerAuthRoutes(mux)
	s.registerSessionSelfRoute(mux)
	s.registerCoreOperatorRoutes(mux)
	s.registerOperatorActivationRoutes(mux)
	s.registerOperatorAccountClassificationRoutes(mux)
	s.registerOperatorPurchaseEligibilityRoutes(mux)
	s.registerOperatorServiceEntitlementRoutes(mux)
	s.registerFeatureRoutes(mux)
	s.registerOperatorPlatformAdminRoutes(mux)
	s.registerAccountEntitlementRoutes(mux)
	s.registerPersonalGatewayBalanceHistoryRoute(mux)
	s.registerCoreGatewayWalletRoutes(mux, s.gateway)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /api/v2/operations/{owner}/{operationId}", s.handleOperation)
	s.registerAgentReadRoutes(mux)

	// Modular optional capabilities with uniform telemetry and gating.
	s.registerFeatureModules(mux)

	mux.HandleFunc("/", s.handleConsoleStatic)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if containsDotDotSegment(r.URL.Path) || containsDotDotSegment(r.URL.RawPath) {
			http.NotFound(w, r)
			return
		}
		if len(r.Header.Values("Authorization")) != 0 && !allowsGatewayBearerPath(r.URL.Path) {
			writePublisherIdentityError(w, r, ErrSessionRequired)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) handleDelivery(w http.ResponseWriter, r *http.Request) {
	if s.reader == nil {
		writeError(w, http.StatusInternalServerError, "bff_unconfigured", "owner reader is not configured")
		return
	}
	workspaceID := r.PathValue("workspaceId")
	// The delivery view composes facts about one Workspace, so the caller must hold
	// a live CloudIdentity session authorized to read that Workspace. Service
	// identity lets the BFF call the owners; it never stands in for the user's own
	// authorization.
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		s.writeIdentityError(w, err)
		return
	}
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	view, err := s.deliveryView(ctx, caller, workspaceID)
	if err != nil {
		if errors.Is(err, ErrAuthorizationRequired) || errors.Is(err, ErrSessionRequired) {
			s.writeIdentityError(w, err)
			return
		}
		writeError(w, http.StatusBadGateway, "owner_read_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// handleOperation routes to the finite owner enum the contract defines. An owner
// outside that enum is a client error; the BFF never scans services for the id.
func (s *Server) handleOperation(w http.ResponseWriter, r *http.Request) {
	if s.reader == nil {
		writeError(w, http.StatusInternalServerError, "bff_unconfigured", "owner reader is not configured")
		return
	}
	owner, ok := ownerFromPath(r.PathValue("owner"))
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown_owner", fmt.Sprintf("%q is not a Cloud operation owner", r.PathValue("owner")))
		return
	}
	operationID := strings.TrimSpace(r.PathValue("operationId"))
	if operationID == "" {
		writeError(w, http.StatusBadRequest, "operation_id_required", "operation id is required")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		s.writeIdentityError(w, err)
		return
	}
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owner,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATION,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_OPERATION, Id: &operationID},
		clients.CallContext(ctx).GetRequestId()); err != nil {
		s.writeIdentityError(w, err)
		return
	}
	operation, err := s.reader.Operation(ctx, owner, operationID)
	if err != nil {
		if errors.Is(err, errOwnerUnconfigured) {
			writeError(w, http.StatusServiceUnavailable, "owner_unconfigured", err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "owner_read_failed", err.Error())
		return
	}
	// The readback is the contract's public Operation, not the owner's wire
	// message: the caller polls this route and stops on the public terminal status.
	raw, err := publicjson.Marshal(operation)
	if err != nil {
		writeError(w, http.StatusBadGateway, "invalid_owner_response", err.Error())
		return
	}
	if operation.GetPollAfterSeconds() > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(operation.GetPollAfterSeconds())))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// ownerFromPath resolves the path owner token against the contract's finite
// OperationOwner set. An owner outside that enum is a client error; the BFF never
// scans services for the id, and it does not invent an enum member the contract
// does not define.
func ownerFromPath(value string) (owneridentity.Owner, bool) {
	owner, ok := owneridentity.Parse(value)
	if !ok {
		return "", false
	}
	switch owner {
	case owneridentity.Tenant, owneridentity.Capability, owneridentity.Build,
		owneridentity.Workspace, owneridentity.RuntimeControl, owneridentity.Fabric,
		owneridentity.Gateway, owneridentity.ResourceCatalog, owneridentity.Serve:
		return owner, true
	default:
		return "", false
	}
}

// requestIDHeader carries the caller's request identity, which is recorded on the
// authorization request so an owner-side decision can be traced back to it.
const requestIDHeader = "x-opl-request-id"

// writeIdentityError maps a missing session, a denied action, and an unavailable
// authorizer onto distinct statuses. A denial is never reported as an upstream
// failure, and an unavailable CloudIdentity is never reported as allowed.
func (s *Server) writeIdentityError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrSessionRequired):
		writeError(w, http.StatusUnauthorized, "session_required", err.Error())
	case errors.Is(err, ErrAuthorizationRequired):
		writeError(w, http.StatusForbidden, "authorization_required", err.Error())
	default:
		writeError(w, http.StatusServiceUnavailable, "identity_unavailable", err.Error())
	}
}

// errOwnerUnconfigured reports that a required owner is not reachable in this
// deployment. It maps to 503 without inventing the missing owner's facts.
var errOwnerUnconfigured = errors.New("domain owner is not configured")

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": code, "safeMessage": message})
}

func decodeStrictJSON(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}
