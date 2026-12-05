package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const operatorRuntimeConfigMaxBodyBytes = 16384

var operatorOIDCClientIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{2,128}$`)

type operatorServiceCatalogInput struct {
	ServiceID               *string        `json:"serviceId"`
	DisplayName             *string        `json:"displayName"`
	Description             *string        `json:"description"`
	DefaultOrigin           *string        `json:"defaultOrigin"`
	Audience                *string        `json:"audience"`
	AdmissionMode           *string        `json:"admissionMode"`
	DefaultLimits           map[string]any `json:"defaultLimits"`
	HomepageURL             *string        `json:"homepageUrl"`
	IconKey                 *string        `json:"iconKey"`
	ShowInConsole           *bool          `json:"showInConsole"`
	AllowDCR                *bool          `json:"allowDcr"`
	DCRAllowedRedirectHosts []string       `json:"dcrAllowedRedirectHosts"`
	Enabled                 *bool          `json:"enabled"`
	SortOrder               *int32         `json:"sortOrder"`
	Reason                  *string        `json:"reason"`
}

type operatorOIDCClientInput struct {
	ClientID       *string  `json:"clientId"`
	DisplayName    *string  `json:"displayName"`
	RedirectURIs   []string `json:"redirectUris"`
	Scopes         []string `json:"scopes"`
	ServiceID      *string  `json:"serviceId"`
	Public         *bool    `json:"public"`
	Enabled        *bool    `json:"enabled"`
	ClientSecret   *string  `json:"clientSecret"`
	ExpiresAt      *string  `json:"expiresAt"`
	ClearExpiresAt *bool    `json:"clearExpiresAt"`
	Reason         *string  `json:"reason"`
}

type operatorRuntimeReasonInput struct {
	Reason *string `json:"reason"`
}

func (s *Server) registerOperatorServiceCatalogRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/v2/operator/services", s.listOperatorServicesHandler)
	mux.HandleFunc("POST /api/v2/operator/services", s.createOperatorServiceHandler)
	mux.HandleFunc("PUT /api/v2/operator/services/{serviceId}", s.upsertOperatorServiceHandler)
	mux.HandleFunc("DELETE /api/v2/operator/services/{serviceId}", s.deleteOperatorServiceHandler)
}

func (s *Server) registerOperatorOIDCClientRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/v2/operator/oidc-clients", s.listOperatorOIDCClientsHandler)
	mux.HandleFunc("POST /api/v2/operator/oidc-clients", s.createOperatorOIDCClientHandler)
	mux.HandleFunc("PUT /api/v2/operator/oidc-clients/{clientId}", s.upsertOperatorOIDCClientHandler)
	mux.HandleFunc("DELETE /api/v2/operator/oidc-clients/{clientId}", s.deleteOperatorOIDCClientHandler)
	mux.HandleFunc("POST /api/v2/operator/oidc-clients/{clientId}/rotate-secret", s.rotateOperatorOIDCClientSecretHandler)
}

func serializeOperatorServiceCatalogEntry(entry *api.ServiceCatalogEntryReadback) map[string]any {
	hosts := entry.GetDcrAllowedRedirectHosts()
	if hosts == nil {
		hosts = []string{}
	}
	out := map[string]any{
		"serviceId":               entry.GetServiceId(),
		"displayName":             entry.GetDisplayName(),
		"description":             entry.GetDescription(),
		"defaultOrigin":           entry.GetDefaultOrigin(),
		"audience":                entry.GetAudience(),
		"admissionMode":           entry.GetAdmissionMode(),
		"homepageUrl":             entry.GetHomepageUrl(),
		"iconKey":                 entry.GetIconKey(),
		"showInConsole":           entry.GetShowInConsole(),
		"allowDcr":                entry.GetAllowDcr(),
		"dcrAllowedRedirectHosts": hosts,
		"enabled":                 entry.GetEnabled(),
		"sortOrder":               entry.GetSortOrder(),
		"configSource":            entry.GetConfigSource(),
	}
	if entry.GetDefaultLimits() != nil {
		out["defaultLimits"] = entry.GetDefaultLimits().AsMap()
	}
	if entry.GetUpdatedBy() != "" {
		out["updatedBy"] = entry.GetUpdatedBy()
	}
	if entry.GetUpdatedAt() != nil {
		out["updatedAt"] = entry.GetUpdatedAt().AsTime().UTC().Format(time.RFC3339)
	}
	return out
}

func serializeOperatorServiceCatalogItems(items []*api.ServiceCatalogEntryReadback) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, serializeOperatorServiceCatalogEntry(item))
	}
	return out
}

func serializeOperatorOIDCClientEntry(entry *api.OIDCClientReadback) map[string]any {
	redirects := entry.GetRedirectUris()
	if redirects == nil {
		redirects = []string{}
	}
	scopes := entry.GetScopes()
	if scopes == nil {
		scopes = []string{}
	}
	out := map[string]any{
		"clientId":           entry.GetClientId(),
		"displayName":        entry.GetDisplayName(),
		"redirectUris":       redirects,
		"scopes":             scopes,
		"public":             entry.GetPublic(),
		"registrationSource": entry.GetRegistrationSource(),
		"enabled":            entry.GetEnabled(),
		"configSource":       entry.GetConfigSource(),
		"hasClientSecret":    entry.GetHasClientSecret(),
	}
	if entry.ServiceId != nil && entry.GetServiceId() != "" {
		out["serviceId"] = entry.GetServiceId()
	}
	if entry.OwnerActorId != nil && entry.GetOwnerActorId() != "" {
		out["ownerActorId"] = entry.GetOwnerActorId()
	}
	if entry.GetExpiresAt() != nil {
		out["expiresAt"] = entry.GetExpiresAt().AsTime().UTC().Format(time.RFC3339)
	}
	if entry.GetLastUsedAt() != nil {
		out["lastUsedAt"] = entry.GetLastUsedAt().AsTime().UTC().Format(time.RFC3339)
	}
	if entry.GetUpdatedBy() != "" {
		out["updatedBy"] = entry.GetUpdatedBy()
	}
	if entry.GetUpdatedAt() != nil {
		out["updatedAt"] = entry.GetUpdatedAt().AsTime().UTC().Format(time.RFC3339)
	}
	return out
}

func (s *Server) listOperatorServicesHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (r.Header.Get("Origin") != "" && !s.sameOrigin(r)) {
		writePublisherError(w, r, http.StatusForbidden, "origin_rejected", "cross-site request rejected")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	if s.tenant == nil {
		writeOwnerCallFailure(w, r, status.Error(codes.Unavailable, "Tenant owner is not configured"))
		return
	}
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	call := clients.CallContext(ctx)
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORSERVICES,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM},
		call.GetRequestId()); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	includeDisabled := true
	if raw := strings.TrimSpace(r.URL.Query().Get("includeDisabled")); raw == "false" || raw == "0" {
		includeDisabled = false
	}
	resp, err := s.tenant.ListServiceCatalog(ctx, &api.ListServiceCatalogRpcRequest{
		Context:         clients.CallContext(ctx),
		IncludeDisabled: includeDisabled,
	})
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": serializeOperatorServiceCatalogItems(resp.GetItems()),
	})
}

func (s *Server) createOperatorServiceHandler(w http.ResponseWriter, r *http.Request) {
	s.handleUpsertOperatorService(w, r, "")
}

func (s *Server) upsertOperatorServiceHandler(w http.ResponseWriter, r *http.Request) {
	serviceID := strings.TrimSpace(r.PathValue("serviceId"))
	if !operatorServiceIDPattern.MatchString(serviceID) || serviceID != r.PathValue("serviceId") {
		publisherRequestID(r)
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "a valid serviceId path parameter is required")
		return
	}
	s.handleUpsertOperatorService(w, r, serviceID)
}

func (s *Server) handleUpsertOperatorService(w http.ResponseWriter, r *http.Request, routeServiceID string) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if !requirePublisherWriteGuards(w, r, caller, clients.CallContext(ctx)) {
		return
	}

	raw, readErr := io.ReadAll(io.LimitReader(r.Body, operatorRuntimeConfigMaxBodyBytes+1))
	if readErr != nil || len(raw) == 0 || len(raw) > operatorRuntimeConfigMaxBodyBytes {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	var input operatorServiceCatalogInput
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
		return
	}

	serviceID := routeServiceID
	if input.ServiceID != nil && strings.TrimSpace(*input.ServiceID) != "" {
		bodyID := strings.TrimSpace(*input.ServiceID)
		if serviceID != "" && serviceID != bodyID {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "serviceId in body must match route parameter")
			return
		}
		serviceID = bodyID
	}
	if !operatorServiceIDPattern.MatchString(serviceID) {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "a valid serviceId matching ^[a-z][a-z0-9_]{1,63}$ is required")
		return
	}
	if input.Audience == nil || input.AdmissionMode == nil || input.Reason == nil {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "audience, admissionMode, and reason are required")
		return
	}
	reason := strings.TrimSpace(*input.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > serviceEntitlementMaxReasonRunes {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "reason must be between 1 and 200 characters")
		return
	}
	var limitsPB *structpb.Struct
	if input.DefaultLimits != nil {
		var structErr error
		limitsPB, structErr = structpb.NewStruct(input.DefaultLimits)
		if structErr != nil {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "defaultLimits must be a valid JSON object")
			return
		}
	}
	if s.tenant == nil {
		writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "tenant owner is not configured")
		return
	}

	requestID := r.Header.Get(requestIDHeader)
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATORSERVICE,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, Id: proto.String(serviceID)},
		requestID); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}

	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	sortOrder := int32(100)
	if input.SortOrder != nil {
		sortOrder = *input.SortOrder
	}
	defaultOrigin := ""
	if input.DefaultOrigin != nil {
		defaultOrigin = strings.TrimSpace(*input.DefaultOrigin)
	}
	displayName := ""
	if input.DisplayName != nil {
		displayName = strings.TrimSpace(*input.DisplayName)
	}
	description := ""
	if input.Description != nil {
		description = strings.TrimSpace(*input.Description)
	}
	homepageURL := ""
	if input.HomepageURL != nil {
		homepageURL = strings.TrimSpace(*input.HomepageURL)
	}
	iconKey := ""
	if input.IconKey != nil {
		iconKey = strings.TrimSpace(*input.IconKey)
	}
	resp, err := s.tenant.UpsertServiceCatalogEntry(ctx, &api.UpsertServiceCatalogEntryRpcRequest{
		Context:   clients.CallContext(ctx),
		ServiceId: serviceID,
		Body: &api.UpsertServiceCatalogEntryRequest{
			ServiceId:               serviceID,
			DisplayName:             displayName,
			Description:             description,
			DefaultOrigin:           defaultOrigin,
			Audience:                strings.TrimSpace(*input.Audience),
			AdmissionMode:           strings.TrimSpace(*input.AdmissionMode),
			DefaultLimits:           limitsPB,
			HomepageUrl:             homepageURL,
			IconKey:                 iconKey,
			ShowInConsole:           input.ShowInConsole != nil && *input.ShowInConsole,
			AllowDcr:                input.AllowDCR != nil && *input.AllowDCR,
			DcrAllowedRedirectHosts: input.DCRAllowedRedirectHosts,
			Enabled:                 enabled,
			SortOrder:               sortOrder,
			Reason:                  reason,
		},
	})
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"operationId": resp.GetOperationId(),
		"status":      resp.GetStatus(),
		"entry":       serializeOperatorServiceCatalogEntry(resp.GetEntry()),
	})
}

func decodeOptionalOperatorReason(w http.ResponseWriter, r *http.Request, defaultReason string) (string, bool) {
	if r.Body == nil {
		return defaultReason, true
	}
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, operatorRuntimeConfigMaxBodyBytes+1))
	if readErr != nil || len(raw) > operatorRuntimeConfigMaxBodyBytes {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid request body")
		return "", false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return defaultReason, true
	}
	var input operatorRuntimeReasonInput
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
		return "", false
	}
	if input.Reason == nil || strings.TrimSpace(*input.Reason) == "" {
		return defaultReason, true
	}
	reason := strings.TrimSpace(*input.Reason)
	if utf8.RuneCountInString(reason) > serviceEntitlementMaxReasonRunes {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "reason must be at most 200 characters")
		return "", false
	}
	return reason, true
}

func (s *Server) deleteOperatorServiceHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if !requirePublisherWriteGuards(w, r, caller, clients.CallContext(ctx)) {
		return
	}
	serviceID := strings.TrimSpace(r.PathValue("serviceId"))
	if !operatorServiceIDPattern.MatchString(serviceID) || serviceID != r.PathValue("serviceId") {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "a valid serviceId is required")
		return
	}
	reason, ok := decodeOptionalOperatorReason(w, r, "operator deleted service catalog entry")
	if !ok {
		return
	}
	if s.tenant == nil {
		writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "tenant owner is not configured")
		return
	}
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATORSERVICE,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, Id: proto.String(serviceID)},
		r.Header.Get(requestIDHeader)); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	resp, err := s.tenant.DeleteServiceCatalogEntry(ctx, &api.DeleteServiceCatalogEntryRpcRequest{
		Context:   clients.CallContext(ctx),
		ServiceId: serviceID,
		Body:      &api.DeleteServiceCatalogEntryRequest{Reason: reason},
	})
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"operationId": resp.GetOperationId(),
		"serviceId":   resp.GetServiceId(),
		"status":      resp.GetStatus(),
		"deleted":     resp.GetDeleted(),
		"tombstoned":  resp.GetTombstoned(),
	})
}

func (s *Server) listOperatorOIDCClientsHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (r.Header.Get("Origin") != "" && !s.sameOrigin(r)) {
		writePublisherError(w, r, http.StatusForbidden, "origin_rejected", "cross-site request rejected")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	if s.tenant == nil {
		writeOwnerCallFailure(w, r, status.Error(codes.Unavailable, "Tenant owner is not configured"))
		return
	}
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	call := clients.CallContext(ctx)
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATOROIDCCLIENTS,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM},
		call.GetRequestId()); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	includeDisabled := true
	q := r.URL.Query()
	if raw := strings.TrimSpace(q.Get("includeDisabled")); raw == "false" || raw == "0" {
		includeDisabled = false
	}
	resp, err := s.tenant.ListOIDCClients(ctx, &api.ListOIDCClientsRpcRequest{
		Context:            clients.CallContext(ctx),
		IncludeDisabled:    includeDisabled,
		ServiceId:          strings.TrimSpace(q.Get("serviceId")),
		RegistrationSource: strings.TrimSpace(q.Get("registrationSource")),
	})
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(resp.GetItems()))
	for _, entry := range resp.GetItems() {
		items = append(items, serializeOperatorOIDCClientEntry(entry))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createOperatorOIDCClientHandler(w http.ResponseWriter, r *http.Request) {
	s.handleUpsertOperatorOIDCClient(w, r, "")
}

func (s *Server) upsertOperatorOIDCClientHandler(w http.ResponseWriter, r *http.Request) {
	clientID := strings.TrimSpace(r.PathValue("clientId"))
	if !operatorOIDCClientIDPattern.MatchString(clientID) || clientID != r.PathValue("clientId") {
		publisherRequestID(r)
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "a valid clientId path parameter is required")
		return
	}
	s.handleUpsertOperatorOIDCClient(w, r, clientID)
}

func (s *Server) handleUpsertOperatorOIDCClient(w http.ResponseWriter, r *http.Request, routeClientID string) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if !requirePublisherWriteGuards(w, r, caller, clients.CallContext(ctx)) {
		return
	}

	raw, readErr := io.ReadAll(io.LimitReader(r.Body, operatorRuntimeConfigMaxBodyBytes+1))
	if readErr != nil || len(raw) == 0 || len(raw) > operatorRuntimeConfigMaxBodyBytes {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	var input operatorOIDCClientInput
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
		return
	}

	clientID := routeClientID
	if input.ClientID != nil && strings.TrimSpace(*input.ClientID) != "" {
		bodyID := strings.TrimSpace(*input.ClientID)
		if clientID != "" && clientID != bodyID {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "clientId in body must match route parameter")
			return
		}
		clientID = bodyID
	}
	if clientID != "" && !operatorOIDCClientIDPattern.MatchString(clientID) {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "clientId must be 2..128 URL-safe characters")
		return
	}
	if len(input.RedirectURIs) == 0 || input.Reason == nil {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "redirectUris and reason are required")
		return
	}
	reason := strings.TrimSpace(*input.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > serviceEntitlementMaxReasonRunes {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "reason must be between 1 and 200 characters")
		return
	}
	var expiresAtPB *timestamppb.Timestamp
	if input.ExpiresAt != nil && strings.TrimSpace(*input.ExpiresAt) != "" {
		parsedTime, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(*input.ExpiresAt))
		if parseErr != nil {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "expiresAt must be an RFC3339 timestamp")
			return
		}
		expiresAtPB = timestamppb.New(parsedTime.UTC())
	}
	if s.tenant == nil {
		writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "tenant owner is not configured")
		return
	}
	resObj := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM}
	if clientID != "" {
		resObj.Id = proto.String(clientID)
	}
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPSERTOPERATOROIDCCLIENT,
		resObj, r.Header.Get(requestIDHeader)); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}

	displayName := ""
	if input.DisplayName != nil {
		displayName = strings.TrimSpace(*input.DisplayName)
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	reqBody := &api.UpsertOIDCClientRequest{
		ClientId:       clientID,
		DisplayName:    displayName,
		RedirectUris:   input.RedirectURIs,
		Scopes:         input.Scopes,
		Public:         input.Public != nil && *input.Public,
		Enabled:        enabled,
		ExpiresAt:      expiresAtPB,
		ClearExpiresAt: input.ClearExpiresAt != nil && *input.ClearExpiresAt,
		Reason:         reason,
	}
	if input.ServiceID != nil {
		trimmedSvc := strings.TrimSpace(*input.ServiceID)
		reqBody.ServiceId = &trimmedSvc
	}
	if input.ClientSecret != nil && strings.TrimSpace(*input.ClientSecret) != "" {
		sec := strings.TrimSpace(*input.ClientSecret)
		reqBody.ClientSecret = &sec
	}

	resp, err := s.tenant.UpsertOIDCClient(ctx, &api.UpsertOIDCClientRpcRequest{
		Context:  clients.CallContext(ctx),
		ClientId: clientID,
		Body:     reqBody,
	})
	reqBody.ClientSecret = nil
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	payload := map[string]any{
		"operationId": resp.GetOperationId(),
		"status":      resp.GetStatus(),
		"client":      serializeOperatorOIDCClientEntry(resp.GetClient()),
	}
	if resp.IssuedClientSecret != nil && resp.GetIssuedClientSecret() != "" {
		payload["issuedClientSecret"] = resp.GetIssuedClientSecret()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) rotateOperatorOIDCClientSecretHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if !requirePublisherWriteGuards(w, r, caller, clients.CallContext(ctx)) {
		return
	}
	clientID := strings.TrimSpace(r.PathValue("clientId"))
	if !operatorOIDCClientIDPattern.MatchString(clientID) || clientID != r.PathValue("clientId") {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "a valid clientId is required")
		return
	}
	reason, ok := decodeOptionalOperatorReason(w, r, "operator rotated OIDC client secret")
	if !ok {
		return
	}
	if s.tenant == nil {
		writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "tenant owner is not configured")
		return
	}
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROTATEOPERATOROIDCCLIENTSECRET,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, Id: proto.String(clientID)},
		r.Header.Get(requestIDHeader)); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	resp, err := s.tenant.RotateOIDCClientSecret(ctx, &api.RotateOIDCClientSecretRpcRequest{
		Context:  clients.CallContext(ctx),
		ClientId: clientID,
		Body:     &api.RotateOIDCClientSecretRequest{Reason: reason},
	})
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	payload := map[string]any{
		"operationId": resp.GetOperationId(),
		"status":      resp.GetStatus(),
		"client":      serializeOperatorOIDCClientEntry(resp.GetClient()),
	}
	if resp.IssuedClientSecret != nil && resp.GetIssuedClientSecret() != "" {
		payload["issuedClientSecret"] = resp.GetIssuedClientSecret()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) deleteOperatorOIDCClientHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if !requirePublisherWriteGuards(w, r, caller, clients.CallContext(ctx)) {
		return
	}
	clientID := strings.TrimSpace(r.PathValue("clientId"))
	if !operatorOIDCClientIDPattern.MatchString(clientID) || clientID != r.PathValue("clientId") {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "a valid clientId is required")
		return
	}
	reason, ok := decodeOptionalOperatorReason(w, r, "operator deleted OIDC client")
	if !ok {
		return
	}
	if s.tenant == nil {
		writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "tenant owner is not configured")
		return
	}
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEOPERATOROIDCCLIENT,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, Id: proto.String(clientID)},
		r.Header.Get(requestIDHeader)); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	resp, err := s.tenant.DeleteOIDCClient(ctx, &api.DeleteOIDCClientRpcRequest{
		Context:  clients.CallContext(ctx),
		ClientId: clientID,
		Body:     &api.DeleteOIDCClientRequest{Reason: reason},
	})
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"operationId": resp.GetOperationId(),
		"clientId":    resp.GetClientId(),
		"status":      resp.GetStatus(),
		"deleted":     resp.GetDeleted(),
		"tombstoned":  resp.GetTombstoned(),
	})
}
