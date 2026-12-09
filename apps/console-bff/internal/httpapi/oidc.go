package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const (
	oidcTokenMaxBodyBytes    = 16384
	oidcRegisterMaxBodyBytes = 16384
	oidcRegisterMaxPerIP     = 20
)

type oidcDynamicRegistrationInput struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope"`
	ServiceID               string   `json:"service_id"`
	Resource                string   `json:"resource"`
	ClientURI               string   `json:"client_uri"`
	SoftwareID              string   `json:"software_id"`
	SoftwareVersion         string   `json:"software_version"`
}

func (s *Server) registerOIDCCoreRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /.well-known/openid-configuration", s.oidcDiscoveryHandler)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.oidcDiscoveryHandler)
	mux.HandleFunc("GET /.well-known/jwks.json", s.oidcJWKSHandler)
	mux.HandleFunc("GET /oauth2/authorize", s.oidcAuthorizeHandler)
	mux.HandleFunc("POST /oauth2/token", s.oidcTokenHandler)
	mux.HandleFunc("OPTIONS /oauth2/token", s.oidcCORSOptionsHandler)
	mux.HandleFunc("GET /oauth2/userinfo", s.oidcUserInfoHandler)
	mux.HandleFunc("GET /oauth2/push-devices", s.oidcPushDevicesHandler)
	mux.HandleFunc("GET /api/v2/client/account-summary", s.clientAccountSummaryHandler)
}

func (s *Server) registerOIDCDynamicRegistrationRoutes(mux routeRegistrar) {
	mux.HandleFunc("POST /oauth2/register", s.oidcRegisterHandler)
	mux.HandleFunc("OPTIONS /oauth2/register", s.oidcCORSOptionsHandler)
}

func (s *Server) oidcDiscoveryHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}
	resp, err := s.tenant.GetOIDCMetadata(r.Context(), &api.GetOIDCMetadataRpcRequest{})
	if err != nil {
		writeOIDCOwnerError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	metadata := map[string]any{
		"issuer":                                resp.GetIssuer(),
		"authorization_endpoint":                resp.GetAuthorizationEndpoint(),
		"token_endpoint":                        resp.GetTokenEndpoint(),
		"userinfo_endpoint":                     resp.GetUserinfoEndpoint(),
		"jwks_uri":                              resp.GetJwksUri(),
		"response_types_supported":              resp.GetResponseTypesSupported(),
		"subject_types_supported":               resp.GetSubjectTypesSupported(),
		"id_token_signing_alg_values_supported": resp.GetIdTokenSigningAlgValuesSupported(),
		"code_challenge_methods_supported":      resp.GetCodeChallengeMethodsSupported(),
		"scopes_supported":                      resp.GetScopesSupported(),
		"token_endpoint_auth_methods_supported": resp.GetTokenEndpointAuthMethodsSupported(),
		"grant_types_supported":                 resp.GetGrantTypesSupported(),
		"claims_supported":                      resp.GetClaimsSupported(),
	}
	if resp.GetRegistrationEndpoint() != "" {
		metadata["registration_endpoint"] = resp.GetRegistrationEndpoint()
	}
	writeJSON(w, http.StatusOK, metadata)
}

func (s *Server) oidcJWKSHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}
	resp, err := s.tenant.GetOIDCJWKS(r.Context(), &api.GetOIDCJWKSRpcRequest{})
	if err != nil {
		writeOIDCOwnerError(w, err)
		return
	}
	keys := make([]map[string]string, 0, len(resp.GetKeys()))
	for _, k := range resp.GetKeys() {
		keys = append(keys, map[string]string{
			"kty": k.GetKty(),
			"alg": k.GetAlg(),
			"use": k.GetUse(),
			"kid": k.GetKid(),
			"n":   k.GetN(),
			"e":   k.GetE(),
		})
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func hasSingleQueryParam(q url.Values, name string) (string, bool) {
	vals, exists := q[name]
	if !exists {
		return "", true
	}
	if len(vals) != 1 {
		return "", false
	}
	return vals[0], true
}

func (s *Server) oidcAuthorizeHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "no-store")
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}
	q := r.URL.Query()
	clientID, ok1 := hasSingleQueryParam(q, "client_id")
	redirectURI, ok2 := hasSingleQueryParam(q, "redirect_uri")
	responseType, ok3 := hasSingleQueryParam(q, "response_type")
	scope, ok4 := hasSingleQueryParam(q, "scope")
	state, ok5 := hasSingleQueryParam(q, "state")
	nonce, ok6 := hasSingleQueryParam(q, "nonce")
	codeChallenge, ok7 := hasSingleQueryParam(q, "code_challenge")
	codeChallengeMethod, ok8 := hasSingleQueryParam(q, "code_challenge_method")
	accessType, ok9 := hasSingleQueryParam(q, "access_type")
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 || !ok8 || !ok9 {
		writeError(w, http.StatusBadRequest, "invalid_request", "duplicate OAuth2 authorization parameters are not allowed")
		return
	}
	if strings.TrimSpace(clientID) == "" || strings.TrimSpace(redirectURI) == "" ||
		responseType != "code" || codeChallengeMethod != "S256" || strings.TrimSpace(codeChallenge) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "valid client_id, redirect_uri, response_type=code, and PKCE S256 challenge are required")
		return
	}

	rpcReq := &api.AuthorizeOIDCRequestRpcRequest{
		ClientId:            clientID,
		RedirectUri:         redirectURI,
		ResponseType:        responseType,
		Scope:               scope,
		State:               state,
		Nonce:               nonce,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: codeChallengeMethod,
		AccessType:          accessType,
	}
	var rawCookie string
	if cookie, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		rawCookie = strings.TrimSpace(cookie.Value)
		rpcReq.SessionId = &rawCookie
	}

	var respHeader metadata.MD
	resp, err := s.tenant.AuthorizeOIDCRequest(r.Context(), rpcReq, grpc.Header(&respHeader))
	if err != nil {
		writeOIDCOwnerError(w, err)
		return
	}
	// Never redirect when client_id, redirect_uri, or request shape is rejected (Open Redirect defense).
	if !resp.GetClientValid() {
		errCode := resp.GetErrorCode()
		if errCode == "" {
			errCode = "invalid_request"
		}
		writeError(w, http.StatusBadRequest, errCode, resp.GetErrorDescription())
		return
	}
	if resp.GetRequiresLogin() {
		returnTo := "/oauth2/authorize"
		if r.URL.RawQuery != "" {
			returnTo += "?" + r.URL.RawQuery
		}
		loginRedirect := "/?return_to=" + url.QueryEscape(returnTo)
		http.Redirect(w, r, loginRedirect, http.StatusFound)
		return
	}
	if rawCookie != "" {
		if vals := respHeader.Get(owneridentity.SessionExpiresHeader); len(vals) == 1 {
			if expiresAt, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(vals[0])); parseErr == nil {
				if maxAge := int(time.Until(expiresAt).Seconds()); maxAge > 0 {
					http.SetCookie(w, &http.Cookie{
						Name:     SessionCookieName,
						Value:    rawCookie,
						Path:     "/",
						HttpOnly: true,
						Secure:   true,
						SameSite: http.SameSiteLaxMode,
						MaxAge:   maxAge,
					})
				}
			}
		}
	}

	target, parseErr := url.Parse(redirectURI)
	if parseErr != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid redirect_uri")
		return
	}
	params := target.Query()
	if !resp.GetAllowed() {
		errCode := resp.GetErrorCode()
		if errCode == "" {
			errCode = "access_denied"
		}
		params.Set("error", errCode)
		if resp.GetErrorDescription() != "" {
			params.Set("error_description", resp.GetErrorDescription())
		}
		if state != "" {
			params.Set("state", state)
		}
		target.RawQuery = params.Encode()
		http.Redirect(w, r, target.String(), http.StatusFound)
		return
	}

	recordResolvedActor(r.Context(), resp.GetActorId())
	params.Set("code", resp.GetCode())
	if state != "" {
		params.Set("state", state)
	}
	target.RawQuery = params.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func parseBasicClientCredentials(authHeader string) (clientID, clientSecret string, ok bool) {
	if len(authHeader) < 6 || !strings.EqualFold(authHeader[:6], "Basic ") {
		return "", "", false
	}
	encoded := authHeader[6:]
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", "", false
	}
	idPart, secretPart, hasColon := strings.Cut(string(raw), ":")
	if !hasColon {
		return "", "", false
	}
	decodedID, err1 := url.PathUnescape(idPart)
	decodedSecret, err2 := url.PathUnescape(secretPart)
	if err1 != nil || err2 != nil {
		return idPart, secretPart, true
	}
	return decodedID, decodedSecret, true
}

func (s *Server) oidcTokenHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if r.URL.RawQuery != "" {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	if _, err := r.Cookie(SessionCookieName); err == nil {
		writeOIDCTokenError(w, http.StatusUnauthorized, "invalid_client", "token endpoint does not accept browser session cookies")
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/x-www-form-urlencoded" {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_request", "application/x-www-form-urlencoded content type required")
		return
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(r.Body, oidcTokenMaxBodyBytes+1))
	if readErr != nil || len(rawBody) == 0 || len(rawBody) > oidcTokenMaxBodyBytes {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
		return
	}
	form, parseErr := url.ParseQuery(string(rawBody))
	if parseErr != nil {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_request", "malformed form body")
		return
	}

	authHeaders := r.Header.Values("Authorization")
	if len(authHeaders) > 1 {
		writeOIDCTokenError(w, http.StatusUnauthorized, "invalid_client", "duplicate Authorization header")
		return
	}
	clientID := strings.TrimSpace(form.Get("client_id"))
	clientSecret := form.Get("client_secret")
	if len(authHeaders) == 1 {
		basicID, basicSecret, ok := parseBasicClientCredentials(authHeaders[0])
		if !ok || strings.TrimSpace(basicID) == "" {
			w.Header().Set("WWW-Authenticate", `Basic realm="OPL Cloud OIDC"`)
			writeOIDCTokenError(w, http.StatusUnauthorized, "invalid_client", "invalid Basic client credentials")
			return
		}
		if (clientID != "" && clientID != basicID) || clientSecret != "" {
			writeOIDCTokenError(w, http.StatusBadRequest, "invalid_request", "do not mix Basic and form client credentials")
			return
		}
		clientID = basicID
		clientSecret = basicSecret
	}

	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}
	resp, err := s.tenant.ExchangeOIDCCode(r.Context(), &api.ExchangeOIDCCodeRpcRequest{
		GrantType:    form.Get("grant_type"),
		Code:         form.Get("code"),
		ClientId:     clientID,
		ClientSecret: clientSecret,
		RedirectUri:  form.Get("redirect_uri"),
		CodeVerifier: form.Get("code_verifier"),
		RefreshToken: form.Get("refresh_token"),
		Scope:        form.Get("scope"),
	})
	clientSecret = ""
	if err != nil {
		st, _ := status.FromError(err)
		switch st.Code() {
		case codes.FailedPrecondition:
			writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		case codes.Unauthenticated:
			w.Header().Set("WWW-Authenticate", `Basic realm="OPL Cloud OIDC"`)
			writeOIDCTokenError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		case codes.InvalidArgument:
			code := st.Message()
			if code != "unsupported_grant_type" {
				code = "invalid_request"
			}
			writeOIDCTokenError(w, http.StatusBadRequest, code, "invalid token request")
		case codes.PermissionDenied:
			writeOIDCTokenError(w, http.StatusBadRequest, "invalid_grant", "authorization code, PKCE verifier, or entitlement rejected")
		default:
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "OIDC token exchange unavailable")
		}
		return
	}

	response := map[string]any{
		"access_token": resp.GetAccessToken(),
		"token_type":   resp.GetTokenType(),
		"expires_in":   resp.GetExpiresIn(),
		"scope":        resp.GetScope(),
	}
	if resp.GetIdToken() != "" {
		response["id_token"] = resp.GetIdToken()
	}
	if resp.GetRefreshToken() != "" {
		response["refresh_token"] = resp.GetRefreshToken()
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) oidcUserInfoHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "access_token in query parameters is forbidden")
		return
	}
	if _, err := r.Cookie(SessionCookieName); err == nil {
		writeError(w, http.StatusUnauthorized, "invalid_token", "userinfo endpoint requires Bearer token without session cookies")
		return
	}
	authHeaders := r.Header.Values("Authorization")
	if len(authHeaders) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_request"`)
		writeError(w, http.StatusUnauthorized, "invalid_token", "Bearer access token required")
		return
	}
	if len(authHeaders[0]) < 7 || !strings.EqualFold(authHeaders[0][:7], "Bearer ") {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, "invalid_token", "valid Bearer access token required")
		return
	}
	bearer := strings.TrimSpace(authHeaders[0][7:])
	if bearer == "" || strings.ContainsAny(bearer, " \t\r\n") {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, "invalid_token", "valid Bearer access token required")
		return
	}
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}
	resp, err := s.tenant.GetOIDCUserInfo(r.Context(), &api.GetOIDCUserInfoRpcRequest{AccessToken: bearer})
	if err != nil {
		st, _ := status.FromError(err)
		if st.Code() == codes.FailedPrecondition {
			writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
			return
		}
		if st.Code() == codes.Unauthenticated {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			writeError(w, http.StatusUnauthorized, "invalid_token", "access token expired, revoked, or unauthorized")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "OIDC userinfo unavailable")
		return
	}
	limits := map[string]any{}
	if resp.GetOplLimits() != nil {
		limits = resp.GetOplLimits().AsMap()
	}
	recordResolvedActor(r.Context(), resp.GetSub())
	payload := map[string]any{
		"sub":                resp.GetSub(),
		"email":              resp.GetEmail(),
		"email_verified":     resp.GetEmailVerified(),
		"name":               resp.GetName(),
		"preferred_username": resp.GetPreferredUsername(),
		"opl_role":           resp.GetOplRole(),
		"opl_limits":         limits,
	}
	if notifEmail := strings.TrimSpace(resp.GetNotificationEmail()); notifEmail != "" {
		payload["notification_email"] = notifEmail
		payload["notification_email_verified"] = resp.GetNotificationEmailVerified()
	} else if resp.GetEmail() != "" || resp.GetEmailVerified() {
		payload["notification_email_verified"] = false
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) oidcPushDevicesHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	for key := range query {
		if key != "email" {
			writeError(w, http.StatusBadRequest, "invalid_request", "unsupported query parameter")
			return
		}
	}
	if _, err := r.Cookie(SessionCookieName); err == nil {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, "invalid_token", "OIDC push-devices accepts Bearer token only")
		return
	}
	authHeaders := r.Header.Values("Authorization")
	if len(authHeaders) != 1 || len(authHeaders[0]) < 7 || !strings.EqualFold(authHeaders[0][:7], "Bearer ") {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, "invalid_token", "valid Bearer access token required")
		return
	}
	bearer := strings.TrimSpace(authHeaders[0][7:])
	if bearer == "" || strings.ContainsAny(bearer, " \t\r\n") {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeError(w, http.StatusUnauthorized, "invalid_token", "valid Bearer access token required")
		return
	}
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}
	req := &api.ListOIDCPushDevicesRpcRequest{AccessToken: bearer}
	if targetEmail := strings.TrimSpace(query.Get("email")); targetEmail != "" {
		req.TargetEmail = &targetEmail
	}
	resp, err := s.tenant.ListOIDCPushDevices(r.Context(), req)
	if err != nil {
		st, _ := status.FromError(err)
		switch st.Code() {
		case codes.FailedPrecondition:
			writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		case codes.Unauthenticated:
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			writeError(w, http.StatusUnauthorized, "invalid_token", "access token expired, revoked, or unauthorized")
		case codes.PermissionDenied:
			writeError(w, http.StatusForbidden, "access_denied", st.Message())
		case codes.InvalidArgument:
			writeError(w, http.StatusBadRequest, "invalid_request", st.Message())
		case codes.NotFound:
			writeError(w, http.StatusNotFound, "account_not_found", st.Message())
		default:
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "OIDC push-devices unavailable")
		}
		return
	}
	recordResolvedActor(r.Context(), resp.GetActorId())
	devices := make([]clientPushDeviceJSON, 0, len(resp.GetDevices()))
	for _, dev := range resp.GetDevices() {
		devices = append(devices, formatClientPushDeviceJSON(dev))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"actor_id": resp.GetActorId(),
		"email":    resp.GetEmail(),
		"devices":  devices,
	})
}

func writeOIDCTokenError(w http.ResponseWriter, statusCode int, oauthErr, description string) {
	writeJSON(w, statusCode, map[string]any{
		"error":             oauthErr,
		"error_description": description,
	})
}

func writeOIDCOwnerError(w http.ResponseWriter, err error) {
	st, ok := status.FromError(err)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "CloudIdentity owner unavailable")
		return
	}
	switch st.Code() {
	case codes.FailedPrecondition:
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
	case codes.InvalidArgument:
		writeError(w, http.StatusBadRequest, "invalid_request", st.Message())
	case codes.Unauthenticated:
		writeError(w, http.StatusUnauthorized, "unauthorized", st.Message())
	case codes.PermissionDenied:
		writeError(w, http.StatusForbidden, "access_denied", st.Message())
	default:
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", st.Message())
	}
}

func (s *Server) oidcCORSOptionsHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// oidcRegisterHandler serves controlled RFC 7591 Dynamic Client Registration for
// public PKCE S256 OAuth 2.1 / MCP clients gated by per-service redirect host allowlists.
func (s *Server) oidcRegisterHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	if _, err := r.Cookie(SessionCookieName); err == nil {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_request", "dynamic client registration does not accept browser session cookies")
		return
	}
	q := r.URL.Query()
	queryServiceID, okSvc := hasSingleQueryParam(q, "service_id")
	queryResource, okRes := hasSingleQueryParam(q, "resource")
	if !okSvc || !okRes || len(q) > 2 || (len(q) > 0 && queryServiceID == "" && queryResource == "") {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_request", "unsupported query parameters on registration endpoint")
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_client_metadata", "application/json content type is required")
		return
	}
	rawBody, readErr := io.ReadAll(io.LimitReader(r.Body, oidcRegisterMaxBodyBytes+1))
	if readErr != nil || len(rawBody) == 0 || len(rawBody) > oidcRegisterMaxBodyBytes {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_client_metadata", "registration payload must be non-empty JSON up to 16 KB")
		return
	}
	var input oidcDynamicRegistrationInput
	decoder := json.NewDecoder(strings.NewReader(string(rawBody)))
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		writeOIDCTokenError(w, http.StatusBadRequest, "invalid_client_metadata", "malformed JSON client metadata")
		return
	}

	limiter := s.serviceGrantLimiterInstance()
	if allowed, retryAfter := limiter.allow("dcr-ip:"+clientRateLimitIP(r), oidcRegisterMaxPerIP, time.Now()); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retryAfter.Seconds()+0.999))))
		writeOIDCTokenError(w, http.StatusTooManyRequests, "rate_limited", "too many dynamic client registration attempts")
		return
	}

	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		return
	}
	serviceID := strings.TrimSpace(input.ServiceID)
	if serviceID == "" {
		serviceID = strings.TrimSpace(queryServiceID)
	}
	resource := strings.TrimSpace(input.Resource)
	if resource == "" {
		resource = strings.TrimSpace(queryResource)
	}

	resp, err := s.tenant.RegisterOIDCClient(r.Context(), &api.RegisterOIDCClientRpcRequest{
		ClientName:              input.ClientName,
		RedirectUris:            input.RedirectURIs,
		GrantTypes:              input.GrantTypes,
		ResponseTypes:           input.ResponseTypes,
		TokenEndpointAuthMethod: input.TokenEndpointAuthMethod,
		Scope:                   input.Scope,
		ServiceId:               serviceID,
		Resource:                resource,
		ClientUri:               input.ClientURI,
		SoftwareId:              input.SoftwareID,
		SoftwareVersion:         input.SoftwareVersion,
	})
	if err != nil {
		st, _ := status.FromError(err)
		switch st.Code() {
		case codes.FailedPrecondition:
			writeError(w, http.StatusServiceUnavailable, "oidc_unconfigured", "OIDC provider is not configured")
		case codes.InvalidArgument:
			msg := st.Message()
			errCode := "invalid_client_metadata"
			if prefix, rest, hasColon := strings.Cut(msg, ":"); hasColon {
				trimmedPrefix := strings.TrimSpace(prefix)
				if trimmedPrefix == "invalid_redirect_uri" || trimmedPrefix == "invalid_client_metadata" {
					errCode = trimmedPrefix
					msg = strings.TrimSpace(rest)
				}
			}
			writeOIDCTokenError(w, http.StatusBadRequest, errCode, msg)
		case codes.ResourceExhausted:
			writeOIDCTokenError(w, http.StatusTooManyRequests, "rate_limited", st.Message())
		default:
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "OIDC dynamic client registration unavailable")
		}
		return
	}

	payload := map[string]any{
		"client_id":                  resp.GetClientId(),
		"redirect_uris":              resp.GetRedirectUris(),
		"grant_types":                resp.GetGrantTypes(),
		"response_types":             resp.GetResponseTypes(),
		"token_endpoint_auth_method": resp.GetTokenEndpointAuthMethod(),
		"scope":                      resp.GetScope(),
		"service_id":                 resp.GetServiceId(),
		"client_id_issued_at":        resp.GetClientIdIssuedAt(),
		"client_secret_expires_at":   resp.GetClientSecretExpiresAt(),
	}
	if resp.GetClientName() != "" {
		payload["client_name"] = resp.GetClientName()
	}
	writeJSON(w, http.StatusCreated, payload)
}
