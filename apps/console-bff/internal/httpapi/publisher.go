package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/openapi"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
)

// NewPublisherHandler exposes the same authenticated route implementation used
// by the process, with explicit typed owner dependencies and no BFF persistence.
func NewPublisherHandler(capability api.CapabilityProductServiceClient, runtimeControl api.RuntimeControlProductServiceClient, build api.BuildProductServiceClient, identity IdentityReader) http.Handler {
	return (&Server{identity: identity, capability: capability, runtimeControl: runtimeControl, build: build}).Handler()
}

type publisherCall func(*http.Request, *api.CallContext, proto.Message) (proto.Message, error)

// requirePublisherWriteGuards applies the one write guard every state-changing
// route shares: a live session CSRF token, a same-origin request and a bounded
// idempotency key. GET is the only safe method and carries none of them; a
// command with no request body still needs the guard, so the discriminator is
// the method, not the body. The composed operator activation runs the same guard
// before it reaches any owner.
func requirePublisherWriteGuards(w http.ResponseWriter, r *http.Request, caller Caller, call *api.CallContext) bool {
	if r.Method == http.MethodGet {
		return true
	}
	if caller.Session.GetCsrfToken() == "" || subtle.ConstantTimeCompare([]byte(caller.Session.CsrfToken), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
		writePublisherError(w, r, 403, "csrf_required", "session CSRF token required")
		return false
	}
	origin, originErr := url.Parse(r.Header.Get("Origin"))
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (r.Header.Get("Origin") != "" && (originErr != nil || origin.Host != r.Host || (origin.Scheme != "https" && origin.Scheme != "http"))) {
		writePublisherError(w, r, 403, "origin_rejected", "same-origin request required")
		return false
	}
	call.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if call.IdempotencyKey == "" || len(call.IdempotencyKey) > 256 {
		writePublisherError(w, r, 400, "idempotency_key_required", "Idempotency-Key is required")
		return false
	}
	return true
}

func platformCaller(caller Caller) Caller {
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	return caller
}

func (s *Server) publisherRoute(mux routeRegistrar, pattern string, owner owneridentity.Owner, action api.AuthorizationActionEnum, kind api.AuthorizationResourceKind, resourcePath string, body func() proto.Message, invoke publisherCall) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v2/admin/") || (kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM && strings.HasPrefix(r.URL.Path, "/api/v2/operator/")) {
			caller = platformCaller(caller)
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		call := clients.CallContext(ctx)
		// Every state-changing method carries the same write guard: a live session
		// CSRF token, a same-origin request, and an idempotency key. GET is the only
		// safe method and carries none of them. A command with no request body still
		// needs the guard, so the discriminator is the method, not the body.
		if !requirePublisherWriteGuards(w, r, caller, call) {
			return
		}
		var input proto.Message
		if body != nil {
			media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || media != "application/json" {
				writePublisherError(w, r, 415, "json_required", "application/json required")
				return
			}
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
			input = body()
			if err != nil || publicjson.Unmarshal(raw, input) != nil {
				writePublisherError(w, r, 400, "invalid_request", "invalid or oversized request body")
				return
			}
		}
		resource := &api.AuthorizationResource{Kind: kind}
		if kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT && caller.Session.GetTenantId() != "" {
			resource.Id = proto.String(caller.Session.GetTenantId())
		}
		if resourcePath != "" {
			resource.Id = proto.String(r.PathValue(resourcePath))
		}
		if input, ok := input.(*api.CreateBuildRequest); ok {
			resource.Id = proto.String(input.PackageVersionId)
		}
		if err := RequireAuthorizedAction(ctx, s.identity, caller, owner, action, resource, call.RequestId); err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if (owner == owneridentity.Build && s.build == nil) || (owner == owneridentity.Capability && s.capability == nil) || (owner == owneridentity.RuntimeControl && s.runtimeControl == nil) || (owner == owneridentity.Tenant && s.tenant == nil) || (owner == owneridentity.Gateway && s.gateway == nil) {
			writePublisherError(w, r, 503, "owner_unconfigured", "publisher owner unavailable")
			return
		}
		result, err := invoke(r.WithContext(ctx), call, input)
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		raw, err := publicjson.Marshal(result)
		if err != nil {
			writePublisherError(w, r, 502, "invalid_owner_response", "publisher owner returned an invalid response")
			return
		}
		// The response code is the one the canonical contract declares for this
		// operation. A route whose action carries no declared success code is a
		// programming error, so it is refused rather than answered with a default.
		code, declared := successStatus[action]
		if !declared {
			writePublisherError(w, r, 500, "undeclared_success_status", "this route has no declared success status")
			return
		}
		if op, ok := result.(*api.Operation); ok && op.GetPollAfterSeconds() > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(op.GetPollAfterSeconds())))
		}
		if code == 204 {
			w.WriteHeader(code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(raw)
	})
}

func (s *Server) registerAdminTenantCreateSuspendRoutes(mux routeRegistrar) {
	s.publisherRoute(mux, "POST /api/v2/admin/tenants", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATETENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", func() proto.Message { return &api.CreateTenantRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if s.tenant == nil {
			return nil, status.Error(codes.Unavailable, "tenant owner is not configured")
		}
		return s.tenant.CreateTenant(r.Context(), &api.CreateTenantRpcRequest{Context: c, Body: body.(*api.CreateTenantRequest)})
	})
	// Suspending a Tenant is suspending a customer account: the personal
	// customer owns exactly one Tenant, and the owner refuses that Tenant's
	// members once it is suspended. The owner owns the write; the BFF only
	// carries the platform administrator's command.
	s.publisherRoute(mux, "POST /api/v2/admin/tenants/{tenantId}/suspend", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDTENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "tenantId", func() proto.Message { return &api.TenantActionRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		if s.tenant == nil {
			return nil, status.Error(codes.Unavailable, "tenant owner is not configured")
		}
		return s.tenant.SuspendTenant(r.Context(), &api.SuspendTenantRpcRequest{Context: c, TenantId: r.PathValue("tenantId"), Body: body.(*api.TenantActionRequest)})
	})
}

func (s *Server) registerSessionSelfRoute(mux routeRegistrar) {
	mux.HandleFunc("GET /api/v2/auth/session", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		raw, err := publicjson.Marshal(caller.Session)
		if err != nil {
			writePublisherError(w, r, 502, "invalid_session", "invalid session response")
			return
		}
		if cookie, cookieErr := r.Cookie(SessionCookieName); cookieErr == nil && strings.TrimSpace(cookie.Value) != "" && caller.Session.GetExpiresAt() != nil {
			if maxAge := int(time.Until(caller.Session.GetExpiresAt().AsTime()).Seconds()); maxAge > 0 {
				http.SetCookie(w, &http.Cookie{
					Name:     SessionCookieName,
					Value:    strings.TrimSpace(cookie.Value),
					Path:     "/",
					HttpOnly: true,
					Secure:   true,
					SameSite: http.SameSiteLaxMode,
					MaxAge:   maxAge,
				})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	})
}

func (s *Server) registerAgentPublishingRoutes(mux, createNamespaceMux routeRegistrar) {
	s.publisherRoute(mux, "GET /api/v2/admin/catalog/publisher-namespaces", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPUBLISHERNAMESPACES, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.ListPublisherNamespaces(r.Context(), &api.ListPublisherNamespacesRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor"))})
	})
	s.publisherRoute(createNamespaceMux, "POST /api/v2/admin/catalog/publisher-namespaces", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPUBLISHERNAMESPACE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", func() proto.Message { return &api.CreatePublisherNamespaceRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.CreatePublisherNamespace(r.Context(), &api.CreatePublisherNamespaceRpcRequest{Context: c, Body: body.(*api.CreatePublisherNamespaceRequest)})
	})
	s.publisherRoute(mux, "POST /api/v2/admin/catalog/publisher-namespaces/{publisherNamespaceId}/revoke", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVOKEPUBLISHERNAMESPACE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "publisherNamespaceId", func() proto.Message { return &api.RevokePublisherNamespaceRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.RevokePublisherNamespace(r.Context(), &api.RevokePublisherNamespaceRpcRequest{Context: c, Body: body.(*api.RevokePublisherNamespaceRequest), PublisherNamespaceId: r.PathValue("publisherNamespaceId")})
	})
	s.publisherRoute(mux, "POST /api/v2/admin/catalog/webui-versions", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REGISTERWEBUIVERSION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", func() proto.Message { return &api.RegisterWebuiVersionRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.RegisterWebuiVersion(r.Context(), &api.RegisterWebuiVersionRpcRequest{Context: c, Body: body.(*api.RegisterWebuiVersionRequest)})
	})
	s.publisherRoute(mux, "PUT /api/v2/admin/catalog/webui-versions/{versionId}/status", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETWEBUIVERSIONSTATUS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "versionId", func() proto.Message { return &api.CatalogStatusRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.SetWebuiVersionStatus(r.Context(), &api.SetWebuiVersionStatusRpcRequest{Context: c, Body: body.(*api.CatalogStatusRequest), VersionId: r.PathValue("versionId")})
	})
	s.publisherRoute(mux, "GET /api/v2/namespaces", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTNAMESPACES, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.ListNamespaces(r.Context(), &api.ListNamespacesRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor"))})
	})
	s.publisherRoute(mux, "POST /api/v2/namespaces", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATENAMESPACE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", func() proto.Message { return &api.NamespaceWriteRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.CreateNamespace(r.Context(), &api.CreateNamespaceRpcRequest{Context: c, Body: body.(*api.NamespaceWriteRequest)})
	})
	s.publisherRoute(mux, "GET /api/v2/packages", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPACKAGES, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.ListPackages(r.Context(), &api.ListPackagesRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor")), QueryNamespaceId: proto.String(r.URL.Query().Get("namespaceId"))})
	})
	s.publisherRoute(mux, "POST /api/v2/packages", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPACKAGE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "", func() proto.Message { return &api.CreatePackageRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.CreatePackage(r.Context(), &api.CreatePackageRpcRequest{Context: c, Body: body.(*api.CreatePackageRequest)})
	})
	s.publisherRoute(mux, "GET /api/v2/packages/{packageId}", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPACKAGE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "packageId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.GetPackage(r.Context(), &api.GetPackageRpcRequest{Context: c, PackageId: r.PathValue("packageId")})
	})
	s.publisherRoute(mux, "GET /api/v2/packages/{packageId}/versions", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPACKAGEVERSIONS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "packageId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.ListPackageVersions(r.Context(), &api.ListPackageVersionsRpcRequest{Context: c, PackageId: r.PathValue("packageId"), QueryCursor: proto.String(r.URL.Query().Get("cursor"))})
	})
	s.publisherRoute(mux, "POST /api/v2/packages/{packageId}/uploads", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEUPLOAD, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "packageId", func() proto.Message { return &api.CreateUploadRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.CreateUpload(r.Context(), &api.CreateUploadRpcRequest{Context: c, PackageId: r.PathValue("packageId"), Body: body.(*api.CreateUploadRequest)})
	})
	s.publisherRoute(mux, "GET /api/v2/uploads/{uploadId}", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETUPLOAD, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "uploadId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.GetUpload(r.Context(), &api.GetUploadRpcRequest{Context: c, UploadId: r.PathValue("uploadId")})
	})
	s.publisherRoute(mux, "POST /api/v2/uploads/{uploadId}/parts", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEUPLOADPART, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "uploadId", func() proto.Message { return &api.CreateUploadPartRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.CreateUploadPart(r.Context(), &api.CreateUploadPartRpcRequest{Context: c, UploadId: r.PathValue("uploadId"), Body: body.(*api.CreateUploadPartRequest)})
	})
	s.publisherRoute(mux, "POST /api/v2/uploads/{uploadId}/complete", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEUPLOAD, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "uploadId", func() proto.Message { return &api.CompleteUploadRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.CompleteUpload(r.Context(), &api.CompleteUploadRpcRequest{Context: c, UploadId: r.PathValue("uploadId"), Body: body.(*api.CompleteUploadRequest)})
	})
	s.publisherRoute(mux, "GET /api/v2/catalog/webui-versions", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWEBUIVERSIONS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.ListWebuiVersions(r.Context(), &api.ListWebuiVersionsRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor"))})
	})
	s.publisherRoute(mux, "GET /api/v2/capability-versions", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTCAPABILITYVERSIONS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PACKAGE, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		query := &api.ListCapabilityVersionsRpcRequest{Context: c, QueryCursor: optionalQuery(r, "cursor"), QueryLimit: optionalLimit(r), QueryPackageId: optionalQuery(r, "packageId")}
		if value := r.URL.Query().Get("status"); value != "" {
			n, ok := api.ListCapabilityVersionsRpcRequestStatusEnum_value["LIST_CAPABILITY_VERSIONS_RPC_REQUEST_STATUS_ENUM_"+strings.ToUpper(value)]
			if !ok || n == 0 {
				return nil, status.Error(codes.InvalidArgument, "invalid CapabilityVersion status")
			}
			query.QueryStatus = api.ListCapabilityVersionsRpcRequestStatusEnum(n).Enum()
		}
		return s.capability.ListCapabilityVersions(r.Context(), query)
	})
	s.publisherRoute(mux, "GET /api/v2/builds", owneridentity.Build, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTBUILDS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.build.ListBuilds(r.Context(), &api.ListBuildsRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor")), QueryPackageVersionId: proto.String(r.URL.Query().Get("packageVersionId"))})
	})
	s.publisherRoute(mux, "POST /api/v2/builds", owneridentity.Build, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEBUILD, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION, "", func() proto.Message { return &api.CreateBuildRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.build.CreateBuild(r.Context(), &api.CreateBuildRpcRequest{Context: c, Body: body.(*api.CreateBuildRequest)})
	})
	s.publisherRoute(mux, "GET /api/v2/builds/{buildId}", owneridentity.Build, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETBUILD, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_BUILD, "buildId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.build.GetBuild(r.Context(), &api.GetBuildRpcRequest{Context: c, BuildId: r.PathValue("buildId")})
	})
	// The structured build log is the only answer that says why a build stopped.
	// The contract already declares this route and its success status; the BFF
	// forwards the publisher's read to the Build owner with the paging filters
	// the owner understands, and publishes the owner's own page unchanged.
	s.publisherRoute(mux, "GET /api/v2/builds/{buildId}/logs", owneridentity.Build, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTBUILDLOGS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_BUILD, "buildId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.build.ListBuildLogs(r.Context(), &api.ListBuildLogsRpcRequest{Context: c, BuildId: r.PathValue("buildId"), QueryCursor: optionalQuery(r, "cursor"), QueryLimit: optionalLimit(r)})
	})
	s.publisherRoute(mux, "GET /api/v2/capability-versions/{capabilityVersionId}", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION, "capabilityVersionId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.GetCapabilityVersion(r.Context(), &api.GetCapabilityVersionRpcRequest{Context: c, CapabilityVersionId: r.PathValue("capabilityVersionId")})
	})
	s.publisherRoute(mux, "GET /api/v2/package-versions/{packageVersionId}", owneridentity.Capability, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPACKAGEVERSION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION, "packageVersionId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.capability.GetPackageVersion(r.Context(), &api.GetPackageVersionRpcRequest{Context: c, PackageVersionId: r.PathValue("packageVersionId")})
	})
}

func (s *Server) registerRuntimeReadRoutes(mux routeRegistrar) {
	s.publisherRoute(mux, "GET /api/v2/catalog/runtime-versions", owneridentity.RuntimeControl, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.runtimeControl.ListRuntimeVersions(r.Context(), &api.ListRuntimeVersionsRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor"))})
	})
	// The effective default-build policy is readable by catalog members; writes
	// remain administrator-only. The legacy administrator read is an alias.
	// The read serves the
	// Runtime Control owner's own effective policy and the command records the one
	// default new Builds resolve, so neither the BFF nor the caller decides which
	// approved RuntimeVersion is default.
	for _, path := range []string{"GET /api/v2/catalog/build-policy", "GET /api/v2/admin/catalog/build-policy"} {
		s.publisherRoute(mux, path, owneridentity.RuntimeControl, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETBUILDRUNTIMEPOLICY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
			return s.runtimeControl.GetBuildRuntimePolicy(r.Context(), &api.GetBuildRuntimePolicyRpcRequest{Context: c})
		})
	}
}

func (s *Server) registerRuntimePolicyWriteRoutes(mux routeRegistrar) {
	// The administrator runtime admission command. The path sits under
	// /api/v2/admin/catalog/, so the shared boundary resolves the caller's own
	// platform scope; the Runtime Control owner authorizes the action again and
	// owns the idempotent command record, so a replay returns the recorded
	// RuntimeVersion instead of admitting a second release.
	s.publisherRoute(mux, "POST /api/v2/admin/catalog/runtime-versions", owneridentity.RuntimeControl, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REGISTERRUNTIMEVERSION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", func() proto.Message { return &api.RegisterRuntimeVersionRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.runtimeControl.RegisterRuntimeVersion(r.Context(), &api.RegisterRuntimeVersionRpcRequest{Context: c, Body: body.(*api.RegisterRuntimeVersionRequest)})
	})
	s.publisherRoute(mux, "PUT /api/v2/admin/catalog/runtime-versions/{versionId}/status", owneridentity.RuntimeControl, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETRUNTIMEVERSIONSTATUS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "versionId", func() proto.Message { return &api.CatalogStatusRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		input := body.(*api.CatalogStatusRequest)
		switch input.GetStatus() {
		case api.CatalogStatusRequestStatusEnum_CATALOG_STATUS_REQUEST_STATUS_ENUM_DEPRECATED,
			api.CatalogStatusRequestStatusEnum_CATALOG_STATUS_REQUEST_STATUS_ENUM_REVOKED:
		default:
			return nil, status.Error(codes.InvalidArgument, "invalid status")
		}
		if strings.TrimSpace(input.GetReason()) == "" {
			return nil, status.Error(codes.InvalidArgument, "reason required")
		}
		return s.runtimeControl.SetRuntimeVersionStatus(r.Context(), &api.SetRuntimeVersionStatusRpcRequest{Context: c, Body: input, VersionId: r.PathValue("versionId")})
	})
	s.publisherRoute(mux, "PUT /api/v2/admin/catalog/build-policy", owneridentity.RuntimeControl, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETBUILDRUNTIMEPOLICY, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG, "", func() proto.Message { return &api.SetBuildRuntimePolicyRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.runtimeControl.SetBuildRuntimePolicy(r.Context(), &api.SetBuildRuntimePolicyRpcRequest{Context: c, Body: body.(*api.SetBuildRuntimePolicyRequest)})
	})
	mux.HandleFunc("POST /api/v2/admin/catalog/runtime-versions/sync-official", s.handleAdminSyncOfficialRuntimes)
}

// registerMemberRoutes exposes CloudIdentity's Tenant and membership governance
// commands. The BFF only forwards the authenticated caller context: the actor,
// scope, role, last-owner protection and permission-version bump are decided by
// the CloudIdentity owner, never here.
func (s *Server) registerMemberRoutes(mux routeRegistrar) {
	s.publisherRoute(mux, "GET /api/v2/tenant", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANT, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.GetTenant(r.Context(), &api.GetTenantRpcRequest{Context: c})
	})
	s.publisherRoute(mux, "GET /api/v2/tenant/members", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTMEMBERS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.ListMembers(r.Context(), &api.ListMembersRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor"))})
	})
	s.publisherRoute(mux, "GET /api/v2/tenant/invitations", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTINVITATIONS, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.ListInvitations(r.Context(), &api.ListInvitationsRpcRequest{Context: c, QueryCursor: proto.String(r.URL.Query().Get("cursor"))})
	})
	s.publisherRoute(mux, "POST /api/v2/tenant/invitations", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_INVITEMEMBER, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", func() proto.Message { return &api.InviteMemberRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.InviteMember(r.Context(), &api.InviteMemberRpcRequest{Context: c, Body: body.(*api.InviteMemberRequest)})
	})
	// Accept is authorized by the invitee's own live session rather than a Tenant
	// role: the invitee is not yet a member. The resource is bound to the exact
	// invitation so the decision cannot be replayed for a different one, and the
	// owner re-reads the invitation under that same identity.
	s.publisherRoute(mux, "POST /api/v2/invitations/{invitationId}/accept", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ACCEPTINVITATION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "invitationId", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.AcceptInvitation(r.Context(), &api.AcceptInvitationRpcRequest{Context: c, InvitationId: r.PathValue("invitationId")})
	})
	s.publisherRoute(mux, "POST /api/v2/tenant/invitations/{invitationId}/revoke", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVOKEINVITATION, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.RevokeInvitation(r.Context(), &api.RevokeInvitationRpcRequest{Context: c, InvitationId: r.PathValue("invitationId")})
	})
	s.publisherRoute(mux, "PUT /api/v2/tenant/members/{memberId}", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEMEMBERROLE, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", func() proto.Message { return &api.UpdateMemberRoleRequest{} }, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.UpdateMemberRole(r.Context(), &api.UpdateMemberRoleRpcRequest{Context: c, MemberId: r.PathValue("memberId"), Body: body.(*api.UpdateMemberRoleRequest)})
	})
	s.publisherRoute(mux, "DELETE /api/v2/tenant/members/{memberId}", owneridentity.Tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REMOVEMEMBER, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, "", nil, func(r *http.Request, c *api.CallContext, body proto.Message) (proto.Message, error) {
		return s.tenant.RemoveMember(r.Context(), &api.RemoveMemberRpcRequest{Context: c, MemberId: r.PathValue("memberId")})
	})
}

func publisherRequestID(r *http.Request) {
	if r.Header.Get(requestIDHeader) == "" {
		var id [16]byte
		_, _ = rand.Read(id[:])
		r.Header.Set(requestIDHeader, hex.EncodeToString(id[:]))
	}
}

// writeOwnerCallFailure maps an owner call failure onto its public status and
// typed business code. The passthrough publisher routes and the composed
// Workspace read both answer through it, so an owner's own decision and the
// contract's public status stay identical on every route that calls an owner.
func writeOwnerCallFailure(w http.ResponseWriter, r *http.Request, err error) {
	if ownerCode, ok := owneridentity.ErrorCode(err); ok {
		if httpStatus, declared := errorStatus[ownerCode]; declared {
			// Keep the owner's typed decision and the contract's public status;
			// transport categories cannot distinguish LAST_OWNER from validation.
			if httpStatus == 429 || httpStatus == 503 {
				w.Header().Set("Retry-After", "2")
			}
			writeJSON(w, httpStatus, openapi.NewError(
				openapi.ErrorCode(strings.TrimPrefix(ownerCode.String(), "ERROR_CODE_ENUM_")),
				"publisher request could not be completed",
				r.Header.Get(requestIDHeader),
			))
			return
		}
	}
	code := 502
	switch status.Code(err) {
	case codes.InvalidArgument:
		code = 400
	case codes.Unauthenticated:
		code = 401
	case codes.PermissionDenied:
		code = 403
	case codes.NotFound:
		code = 404
	case codes.AlreadyExists, codes.Aborted:
		code = 409
	case codes.FailedPrecondition:
		code = 422
	case codes.ResourceExhausted:
		code = 429
	case codes.Unavailable, codes.DeadlineExceeded:
		code = 503
	}
	writePublisherError(w, r, code, "owner_request_failed", "publisher request could not be completed")
}

func writePublisherIdentityError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case status.Code(err) == codes.ResourceExhausted:
		writePublisherError(w, r, 429, "RATE_LIMITED", "authentication rate limited")
	case status.Code(err) == codes.FailedPrecondition:
		writePublisherError(w, r, 422, "feature_disabled", "requested feature module is disabled")
	case errors.Is(err, ErrSessionRequired), status.Code(err) == codes.Unauthenticated:
		writePublisherError(w, r, 401, "UNAUTHENTICATED", "session required")
	case errors.Is(err, ErrAuthorizationRequired), status.Code(err) == codes.PermissionDenied:
		writePublisherError(w, r, 403, "FORBIDDEN", "action is not authorized")
	default:
		writePublisherError(w, r, 503, "DEPENDENCY_UNAVAILABLE", "identity authority unavailable")
	}
}
func writePublisherError(w http.ResponseWriter, r *http.Request, httpStatus int, reason, message string) {
	code := "INTERNAL_ERROR"
	switch reason {
	case "csrf_required":
		code = "CSRF_INVALID"
	case "origin_rejected":
		code = "ORIGIN_REJECTED"
	case "idempotency_key_required":
		code = "IDEMPOTENCY_REQUIRED"
	case "update_in_progress":
		code = "UPDATE_IN_PROGRESS"
	case "readonly_mode":
		code = "READONLY_MODE"
	case "restart_unsupported":
		code = "RESTART_UNSUPPORTED"
	case "backup_unavailable":
		code = "BACKUP_UNAVAILABLE"
	case "release_not_found":
		code = "RELEASE_NOT_FOUND"
	case "version_required":
		code = "VERSION_REQUIRED"
	default:
		switch httpStatus {
		case 400, 413, 415, 422:
			code = "VALIDATION_FAILED"
		case 401:
			code = "UNAUTHENTICATED"
		case 403:
			code = "FORBIDDEN"
		case 404:
			code = "NOT_FOUND"
		case 409:
			code = "IDEMPOTENCY_CONFLICT"
		case 429:
			code = "RATE_LIMITED"
		case 503:
			code = "DEPENDENCY_UNAVAILABLE"
		}
	}
	if httpStatus == 429 || httpStatus == 503 {
		w.Header().Set("Retry-After", "2")
	}
	writeJSON(w, httpStatus, openapi.NewError(openapi.ErrorCode(code), message, r.Header.Get(requestIDHeader)))
}
