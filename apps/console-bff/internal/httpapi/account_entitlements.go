package httpapi

import (
	"context"
	"net/http"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
)

func (s *Server) registerAccountEntitlementRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/account/entitlements", s.callerAccountEntitlementsHandler)
}

func cloneCallContextForBranch(ctx context.Context) (context.Context, *api.CallContext) {
	cloned := proto.Clone(clients.CallContext(ctx)).(*api.CallContext)
	cloned.AuthorizationContextId = ""
	return clients.WithCallContext(ctx, cloned), cloned
}

// callerAccountEntitlementsHandler aggregates the signed-in caller's ecosystem
// entitlements (Link Relay, companion services, and restricted Software Center
// packages) in parallel with per-source isolation so one unavailable source never
// hides valid entitlements from another.
func (s *Server) callerAccountEntitlementsHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (r.Header.Get("Origin") != "" && !s.sameOrigin(r)) {
		writePublisherError(w, r, http.StatusForbidden, "origin_rejected", "cross-site request rejected")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	if s.tenant == nil {
		writeOwnerCallFailure(w, r, status.Error(codes.Unavailable, "Tenant owner is not configured"))
		return
	}
	baseCtx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))

	var (
		relayResp    *api.LinkRelayEntitlementReadback
		relayErr     error
		servicesResp *api.ServiceEntitlementList
		servicesErr  error
		packagesResp *api.CallerPackageEntitlementsReadback
		packagesErr  error
	)

	var wg sync.WaitGroup
	wg.Add(3)

	go func() {
		defer wg.Done()
		ctx, call := cloneCallContextForBranch(baseCtx)
		relayResp, relayErr = s.tenant.ReadCallerLinkRelayEntitlement(ctx, &api.ReadCallerLinkRelayEntitlementRpcRequest{Context: call})
	}()

	go func() {
		defer wg.Done()
		ctx, call := cloneCallContextForBranch(baseCtx)
		servicesResp, servicesErr = s.tenant.ListCallerServiceEntitlements(ctx, &api.ListCallerServiceEntitlementsRpcRequest{Context: call})
	}()

	go func() {
		defer wg.Done()
		ctx, call := cloneCallContextForBranch(baseCtx)
		packagesResp, packagesErr = s.tenant.ListCallerPackageEntitlements(ctx, &api.ListCallerPackageEntitlementsRpcRequest{Context: call})
	}()

	wg.Wait()

	var linkRelaySection map[string]any
	if relayErr != nil {
		linkRelaySection = map[string]any{"available": false, "reasonCode": "owner_unavailable"}
	} else {
		s.recordFeatureActor(caller.Session.GetActorId(), "link_relay_entitlements")
		linkRelaySection = map[string]any{
			"available":        true,
			"enabled":          relayResp.GetLinkRelayEnabled(),
			"isBootstrapAdmin": relayResp.GetIsBootstrapAdmin(),
			"isPlatformAdmin":  relayResp.GetIsPlatformAdmin(),
		}
		if relayResp.GetUpdatedAt() != nil {
			linkRelaySection["updatedAt"] = relayResp.GetUpdatedAt().AsTime().UTC().Format(time.RFC3339Nano)
		}
	}

	var servicesSection map[string]any
	if servicesErr != nil {
		servicesSection = map[string]any{"available": false, "reasonCode": "owner_unavailable", "items": []any{}}
	} else {
		serviceItems := make([]any, 0, len(servicesResp.GetItems()))
		for _, svc := range servicesResp.GetItems() {
			item := map[string]any{
				"serviceId":        svc.GetServiceId(),
				"displayName":      svc.GetDisplayName(),
				"description":      svc.GetDescription(),
				"homepageUrl":      svc.GetHomepageUrl(),
				"iconKey":          svc.GetIconKey(),
				"showInConsole":    svc.GetShowInConsole(),
				"allowDcr":         svc.GetAllowDcr(),
				"sortOrder":        svc.GetSortOrder(),
				"admissionMode":    svc.GetAdmissionMode(),
				"enabled":          svc.GetEnabled(),
				"effectiveEnabled": svc.GetEffectiveEnabled(),
				"role":             svc.GetRole(),
				"origin":           svc.GetOrigin(),
			}
			if svc.GetLimits() != nil {
				item["limits"] = svc.GetLimits().AsMap()
			}
			if svc.GetExpiresAt() != nil {
				item["expiresAt"] = svc.GetExpiresAt().AsTime().UTC().Format(time.RFC3339Nano)
			}
			serviceItems = append(serviceItems, item)
		}
		servicesSection = map[string]any{"available": true, "items": serviceItems}
	}

	var packagesSection map[string]any
	if packagesErr != nil {
		packagesSection = map[string]any{"available": false, "reasonCode": "owner_unavailable", "catalogConfigured": false, "items": []any{}}
	} else {
		catalogConfigured, pkgItems := s.projectCallerSoftwareItemsContext(r.Context(), packagesResp)
		packagesSection = map[string]any{
			"available":         true,
			"catalogConfigured": catalogConfigured,
			"items":             pkgItems,
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"actorId":            caller.Session.GetActorId(),
		"hasWorkspaceTenant": caller.Session.GetTenantId() != "",
		"linkRelay":          linkRelaySection,
		"services":           servicesSection,
		"softwarePackages":   packagesSection,
	})
}
