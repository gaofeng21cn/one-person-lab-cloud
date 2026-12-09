package httpapi

import (
	"net/http"
	"net/url"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	api "opl-cloud/packages/contracts/go/api"
)

func resolveEcosystemRootDomain(r *http.Request, getenv func(string) string) string {
	candidates := []string{}
	if getenv != nil {
		if pub := strings.TrimSpace(getenv("OPL_PUBLIC_URL")); pub != "" {
			if parsed, err := url.Parse(pub); err == nil && parsed.Hostname() != "" {
				candidates = append(candidates, parsed.Hostname())
			}
		}
	}
	if r != nil && strings.TrimSpace(r.Host) != "" {
		host := strings.TrimSpace(r.Host)
		if idx := strings.LastIndex(host, ":"); idx > 0 && !strings.Contains(host[idx+1:], "]") {
			host = host[:idx]
		}
		host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
		if host != "" {
			candidates = append(candidates, host)
		}
	}
	for _, rawHost := range candidates {
		host := strings.ToLower(strings.TrimSpace(rawHost))
		if host == "" || host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost") {
			continue
		}
		parts := strings.Split(host, ".")
		if len(parts) >= 3 && parts[0] == "cloud" {
			return strings.Join(parts[1:], ".")
		}
		if len(parts) >= 2 {
			return strings.Join(parts[len(parts)-2:], ".")
		}
	}
	return "medopl.com"
}

func ecosystemOriginsForRequest(r *http.Request, getenv func(string) string) map[string]string {
	root := resolveEcosystemRootDomain(r, getenv)
	return map[string]string{
		"cloud":   "https://cloud." + root,
		"gateway": "https://gateway." + root,
		"link":    "https://link." + root,
		"status":  "https://status." + root,
	}
}

// clientAccountSummaryHandler serves an OIDC-Bearer authenticated summary of
// the caller's OPL Cloud identity, canonical ecosystem URLs, and fail-open Link
// entitlements without requiring a Console browser cookie.
func (s *Server) clientAccountSummaryHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	bearerToken, ok := extractClientBearerToken(w, r)
	if !ok {
		return
	}
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}

	userResp, err := s.tenant.GetOIDCUserInfo(r.Context(), &api.GetOIDCUserInfoRpcRequest{AccessToken: bearerToken})
	if err != nil {
		st, _ := status.FromError(err)
		switch st.Code() {
		case codes.FailedPrecondition:
			writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		case codes.Unauthenticated:
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			writeError(w, http.StatusUnauthorized, "invalid_token", "access token expired, revoked, or unauthorized")
		default:
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "OIDC userinfo unavailable")
		}
		return
	}

	actorID := strings.TrimSpace(userResp.GetSub())
	recordResolvedActor(r.Context(), actorID)

	oplLimits := map[string]any{}
	if userResp.GetOplLimits() != nil {
		oplLimits = userResp.GetOplLimits().AsMap()
	}

	linkRemote := map[string]any{"available": false}
	linkRelay := map[string]any{"available": false}
	origins := ecosystemOriginsForRequest(r, s.env)

	grantScope := "console:login"
	grantResp, grantErr := s.tenant.IssueServiceGrant(r.Context(), &api.IssueServiceGrantRpcRequest{
		BearerToken: bearerToken,
		Body: &api.ServiceGrantRequest{
			Service: "link_relay",
			Scope:   &grantScope,
		},
	})
	if grantErr == nil && grantResp != nil {
		limits := map[string]any{}
		if grantResp.GetLimits() != nil {
			limits = grantResp.GetLimits().AsMap()
		}
		relayEnabled := true
		if rawRelay, present := limits["relay_data_enabled"].(bool); present {
			relayEnabled = rawRelay
		}
		turnEnabled := relayEnabled
		if rawTurn, present := limits["turn_enabled"].(bool); present {
			turnEnabled = rawTurn
		}
		linkRemote = map[string]any{
			"available": true,
			"enabled":   grantResp.GetEnabled(),
			"role":      grantResp.GetRole(),
			"origin":    grantResp.GetOrigin(),
		}
		linkRelay = map[string]any{
			"available":   true,
			"enabled":     relayEnabled,
			"turnEnabled": turnEnabled,
		}
	} else if grantErr != nil {
		st, _ := status.FromError(grantErr)
		if st.Code() == codes.PermissionDenied {
			linkRemote = map[string]any{"available": true, "enabled": false}
			linkRelay = map[string]any{"available": true, "enabled": false, "turnEnabled": false}
		}
	}

	accountPayload := map[string]any{
		"actorId":           actorID,
		"email":             userResp.GetEmail(),
		"emailVerified":     userResp.GetEmailVerified(),
		"name":              userResp.GetName(),
		"preferredUsername": userResp.GetPreferredUsername(),
		"role":              userResp.GetOplRole(),
	}
	if notif := strings.TrimSpace(userResp.GetNotificationEmail()); notif != "" {
		accountPayload["notificationEmail"] = notif
		accountPayload["notificationEmailVerified"] = userResp.GetNotificationEmailVerified()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"account":   accountPayload,
		"oplLimits": oplLimits,
		"origins":   origins,
		"entitlements": map[string]any{
			"linkRemote": linkRemote,
			"linkRelay":  linkRelay,
		},
		"gateway": map[string]any{
			"available":  false,
			"reasonCode": "session_required_for_gateway_wallet",
		},
		"cloudWorkspaces": map[string]any{
			"available":  false,
			"reasonCode": "session_required_for_workspaces",
			"items":      []any{},
		},
	})
}
