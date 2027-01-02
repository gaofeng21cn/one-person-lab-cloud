package httpapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/featurecatalog"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const bffRuntimeFeaturesCacheTTL = 5 * time.Second

type routeRegistrar interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

type actorTraceKey struct{}

type actorSlot struct {
	mu      sync.Mutex
	actorID string
}

func (a *actorSlot) set(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	a.mu.Lock()
	a.actorID = id
	a.mu.Unlock()
}

func (a *actorSlot) get() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.actorID
}

func withActorSlot(ctx context.Context) (context.Context, *actorSlot) {
	if existing, ok := ctx.Value(actorTraceKey{}).(*actorSlot); ok && existing != nil {
		return ctx, existing
	}
	slot := &actorSlot{}
	return context.WithValue(ctx, actorTraceKey{}, slot), slot
}

func recordResolvedActor(ctx context.Context, actorID string) {
	if slot, ok := ctx.Value(actorTraceKey{}).(*actorSlot); ok && slot != nil {
		slot.set(actorID)
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(p)
}

func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

type bffRuntimeFeatureCache struct {
	mu        sync.Mutex
	features  map[string]bool
	fetchedAt time.Time
}

func (s *Server) invalidateRuntimeFeaturesCache() {
	s.featureCache.mu.Lock()
	s.featureCache.features = nil
	s.featureCache.fetchedAt = time.Time{}
	s.featureCache.mu.Unlock()
}

func (s *Server) isModuleEnabledBFF(r *http.Request, feature string) bool {
	if s.tenant == nil {
		return true
	}
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return true
	}
	now := time.Now()
	s.featureCache.mu.Lock()
	if s.featureCache.features != nil && now.Sub(s.featureCache.fetchedAt) < bffRuntimeFeaturesCacheTTL {
		enabled, present := s.featureCache.features[feature]
		s.featureCache.mu.Unlock()
		return !present || enabled
	}
	s.featureCache.mu.Unlock()

	sessionID := owneridentity.SessionReference(strings.TrimSpace(cookie.Value))
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	resp, err := s.tenant.GetRuntimeFeatures(ctx, &api.GetRuntimeFeaturesRpcRequest{
		Context: &api.CallContext{
			SessionId: &sessionID,
			RequestId: r.Header.Get(requestIDHeader),
		},
	})
	if err != nil {
		if status.Code(err) == codes.Unimplemented {
			return true
		}
		return true
	}
	if resp == nil || len(resp.GetFeatures()) == 0 {
		return true
	}
	snapshot := make(map[string]bool, len(resp.GetFeatures()))
	for k, v := range resp.GetFeatures() {
		snapshot[k] = v
	}
	s.featureCache.mu.Lock()
	s.featureCache.features = snapshot
	s.featureCache.fetchedAt = time.Now()
	s.featureCache.mu.Unlock()
	enabled, present := snapshot[feature]
	return !present || enabled
}

type moduleMux struct {
	server       *Server
	target       routeRegistrar
	feature      string
	enforceAtBFF bool
}

func (s *Server) module(target routeRegistrar, feature string, enforceAtBFF bool) routeRegistrar {
	return &moduleMux{server: s, target: target, feature: feature, enforceAtBFF: enforceAtBFF}
}

func (m *moduleMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.target.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if m.enforceAtBFF && !m.server.isModuleEnabledBFF(r, m.feature) {
			publisherRequestID(r)
			w.Header().Set("Cache-Control", "private, no-store")
			writePublisherError(w, r, 422, "feature_disabled", "requested feature module is disabled")
			return
		}
		ctx, slot := withActorSlot(r.Context())
		rec := &statusRecorder{ResponseWriter: w}
		handler(rec, r.WithContext(ctx))
		code := rec.status
		if code == 0 {
			code = http.StatusOK
		}
		if m.feature != "" && code < http.StatusBadRequest {
			m.server.recordFeatureActor(slot.get(), m.feature)
		}
	})
}

// registerFeatureModules wires all 15 modular optional capabilities through a
// single declarative registry with automatic telemetry and optional BFF gating.
func (s *Server) registerFeatureModules(mux *http.ServeMux) {
	// 1. Billing, Gateway Keys & Archive Export
	gatewayKeysMod := s.module(mux, featurecatalog.GatewayAPIKeys, false)
	archiveMod := s.module(mux, featurecatalog.UsageArchiveExport, false)
	billingMod := s.module(mux, featurecatalog.BillingAndReceipts, false)
	s.registerPersonalGatewayKeyModuleRoutes(gatewayKeysMod, archiveMod, s.gateway)
	s.registerPersonalGatewayEndpointRoute(gatewayKeysMod)
	s.registerModelCatalogRoute(gatewayKeysMod, s.gateway)
	s.registerGatewayUsageSummaryRoute(gatewayKeysMod, s.gateway)
	s.registerOperatorUsageRoutes(archiveMod)
	s.registerGatewayTransactionRoutes(billingMod, s.gateway)
	s.registerFinancialReceiptRoutes(billingMod)
	s.registerAdminReceiptRoutes(billingMod)

	// 2. Workspaces, Managed Runtimes, Agent Publishing & Resource Catalog
	workspacesMod := s.module(mux, featurecatalog.WorkspacesAndAgents, false)
	publishingMod := s.module(mux, featurecatalog.AgentPublishing, false)
	publishingGatedMod := s.module(mux, featurecatalog.AgentPublishing, true)
	runtimeCatalogMod := s.module(mux, featurecatalog.RuntimeCatalogManagement, false)
	s.registerWorkspaceRoutes(workspacesMod, s.workspace)
	if reader, ok := s.reader.(ServeDeliveryReader); ok {
		RegisterServeDeliveryRoutes(workspacesMod, reader, s.identity)
	}
	workspacesMod.HandleFunc("GET /api/v2/delivery/{workspaceId}", s.handleDelivery)
	s.registerServeStackWizardRoutes(workspacesMod)
	s.registerOperatorWorkspaceReadRoutes(workspacesMod)
	s.registerCustomerCatalogReadRoutes(workspacesMod, s.catalog)
	s.registerRuntimeReadRoutes(workspacesMod)
	s.registerAdminCatalogManagementRoutes(runtimeCatalogMod, s.catalog)
	s.registerRuntimePolicyWriteRoutes(runtimeCatalogMod)
	s.registerAgentPublishingRoutes(publishingMod, publishingGatedMod)

	// 3. Auth, OIDC & Companion Service Grants
	oidcMod := s.module(mux, featurecatalog.OIDCProvider, false)
	oidcDCRMod := s.module(mux, featurecatalog.OIDCDynamicRegistration, false)
	companionMod := s.module(mux, featurecatalog.CompanionServiceGrants, false)
	s.registerOIDCCoreRoutes(oidcMod)
	s.registerOperatorOIDCClientRoutes(oidcMod)
	s.registerOIDCDynamicRegistrationRoutes(oidcDCRMod)
	s.registerClientServiceGrantRoutes(companionMod)
	s.registerCompanionUsageReportRoutes(companionMod)
	s.registerClientPushDeviceRoutes(companionMod)
	s.registerOperatorServiceCatalogRoutes(companionMod)

	// 4. Desktop & Local Client Capabilities
	agentCredMod := s.module(mux, featurecatalog.AgentLocalCredentials, false)
	softwareMod := s.module(mux, featurecatalog.RestrictedSoftwareDelivery, true)
	linkRelayMod := s.module(mux, featurecatalog.LinkRelayEntitlements, false)
	s.registerAgentCredentialRoutes(agentCredMod)
	s.registerSoftwareDeliveryRoutes(softwareMod)
	s.registerOperatorLinkRelayRoutes(linkRelayMod)

	// 5. Platform Announcements, Tenant Governance & System Self-Update
	announcementsMod := s.module(mux, featurecatalog.Announcements, false)
	tenantGovMod := s.module(mux, featurecatalog.TenantGovernance, false)
	sysUpdateMod := s.module(mux, featurecatalog.SystemSelfUpdate, true)
	s.registerAnnouncementRoutes(announcementsMod)
	s.registerTenantReenableRoute(tenantGovMod)
	s.registerAdminTenantRoutes(tenantGovMod)
	s.registerMemberRoutes(tenantGovMod)
	s.registerWalletBindingRoute(tenantGovMod)
	s.registerWalletAdjustmentRoutes(tenantGovMod, s.gateway)
	s.registerAdminTenantCreateSuspendRoutes(tenantGovMod)
	s.registerAdminSystemRoutes(sysUpdateMod)
}
