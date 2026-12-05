package httpapi

import (
	"errors"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
)

// NewWorkspaceHandler exposes the same authenticated routes as the BFF process.
func NewWorkspaceHandler(workspace api.WorkspaceProductServiceClient, identity IdentityReader) http.Handler {
	return (&Server{identity: identity, workspace: workspace}).Handler()
}

func (s *Server) registerWorkspaceRoutes(mux *http.ServeMux, workspace api.WorkspaceProductServiceClient) {
	s.registerWorkspaceCredentialRoutes(mux, workspace)
	const kind = api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE
	require := func() error {
		if workspace == nil {
			return status.Error(codes.Unavailable, "workspace owner is not configured")
		}
		return nil
	}
	s.publisherRoute(mux, "POST /api/v2/workspaces", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE, kind, "", func() proto.Message { return &api.CreateWorkspaceRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.CreateWorkspace(r.Context(), &api.CreateWorkspaceRpcRequest{Context: call, Body: body.(*api.CreateWorkspaceRequest)})
		})
	s.publisherRoute(mux, "GET /api/v2/workspaces", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWORKSPACES, kind, "", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			limit, err := boundedLimit(r)
			if err != nil {
				return nil, err
			}
			return workspace.ListWorkspaces(r.Context(), &api.ListWorkspacesRpcRequest{Context: call, QueryCursor: optionalQuery(r, "cursor"), QueryLimit: limit})
		})
	// Subscription financial facts retain their own authorization and route; the
	// member-readable Workspace detail never embeds them.
	s.publisherRoute(mux, "GET /api/v2/workspaces/{workspaceId}/subscription", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETSUBSCRIPTION, kind, "workspaceId", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.GetSubscription(r.Context(), &api.GetSubscriptionRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId")})
		})
	// The manual renewal is a Workspace-owner command. The owner prices the
	// renewal, charges the wallet and extends the accepted period, so the BFF
	// forwards only the caller's own renewal quote identifier and publishes the
	// owner's accepted operation. The BFF never prices a period, never charges a
	// wallet and never derives a renewal date of its own.
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/renew", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.ApplyQuoteRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.RenewWorkspace(r.Context(), &api.RenewWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.ApplyQuoteRequest)})
		})
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/revive", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVIVEWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.ApplyQuoteRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.ReviveWorkspace(r.Context(), &api.ReviveWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.ApplyQuoteRequest)})
		})
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/stop", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.StopWorkspaceRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.StopWorkspace(r.Context(), &api.StopWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.StopWorkspaceRequest)})
		})
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/start", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.ApplyQuoteRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.StartWorkspace(r.Context(), &api.StartWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.ApplyQuoteRequest)})
		})
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/archive", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.ArchiveWorkspaceRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.ArchiveWorkspace(r.Context(), &api.ArchiveWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.ArchiveWorkspaceRequest)})
		})
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/restore", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.ApplyQuoteRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.RestoreWorkspace(r.Context(), &api.RestoreWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.ApplyQuoteRequest)})
		})
	s.publisherRoute(mux, "GET /api/v2/workspaces/{workspaceId}/archive-download-link", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETARCHIVEDOWNLOADLINK, kind, "workspaceId", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.GetArchiveDownloadLink(r.Context(), &api.GetArchiveDownloadLinkRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId")})
		})
	s.publisherRoute(mux, "PUT /api/v2/workspaces/{workspaceId}/subscription/renewal", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATERENEWALSETTINGS, kind, "workspaceId", func() proto.Message { return &api.UpdateRenewalSettingsRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.UpdateRenewalSettings(r.Context(), &api.UpdateRenewalSettingsRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.UpdateRenewalSettingsRequest)})
		})
	// PlanChange (D17) belongs to the Workspace owner: the BFF forwards only the
	// caller's own quote identifier or schedule cancellation request and projects
	// the owner's authoritative Operation / PlanChange records without local pricing
	// or policy re-derivation.
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/resize", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.ApplyQuoteRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.ResizeWorkspace(r.Context(), &api.ResizeWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.ApplyQuoteRequest)})
		})
	s.publisherRoute(mux, "GET /api/v2/workspaces/{workspaceId}/plan-changes", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPLANCHANGES, kind, "workspaceId", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			limit, err := boundedLimit(r)
			if err != nil {
				return nil, err
			}
			return workspace.ListPlanChanges(r.Context(), &api.ListPlanChangesRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), QueryCursor: optionalQuery(r, "cursor"), QueryLimit: limit})
		})
	s.publisherRoute(mux, "GET /api/v2/workspaces/{workspaceId}/plan-changes/{planChangeId}", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE, kind, "workspaceId", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.GetPlanChange(r.Context(), &api.GetPlanChangeRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), PlanChangeId: r.PathValue("planChangeId")})
		})
	s.publisherRoute(mux, "POST /api/v2/workspaces/{workspaceId}/plan-changes/{planChangeId}/cancel", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CANCELPLANCHANGE, kind, "workspaceId", func() proto.Message { return &api.CancelPlanChangeRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.CancelPlanChange(r.Context(), &api.CancelPlanChangeRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), PlanChangeId: r.PathValue("planChangeId"), Body: body.(*api.CancelPlanChangeRequest)})
		})
	// The model configuration belongs to the Workspace owner: the owner persists the
	// accepted intent, its own applied version, and the operation that carries the
	// reload. The BFF only forwards the caller's own request to that owner, so a
	// Console never reimplements the configuration or reads it from another service.
	s.publisherRoute(mux, "GET /api/v2/workspaces/{workspaceId}/models", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEMODELS, kind, "workspaceId", nil,
		func(r *http.Request, call *api.CallContext, _ proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.GetWorkspaceModels(r.Context(), &api.GetWorkspaceModelsRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId")})
		})
	s.publisherRoute(mux, "PUT /api/v2/workspaces/{workspaceId}/models", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEWORKSPACEMODELS, kind, "workspaceId", func() proto.Message { return &api.UpdateWorkspaceModelsRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.UpdateWorkspaceModels(r.Context(), &api.UpdateWorkspaceModelsRpcRequest{Context: call, Body: body.(*api.UpdateWorkspaceModelsRequest), WorkspaceId: r.PathValue("workspaceId")})
		})
	// The canonical Workspace schema is the console-bff's derived read model: its
	// applicationAvailability, accessUrl and modelConfigurationVersion are
	// compositions of the Serve-owned deployment, runtime instance and access
	// readbacks, not Workspace columns. The detail route therefore composes the
	// Workspace owner's own readback with the Serve facts under the caller's own
	// per-owner authorization.
	mux.HandleFunc("GET /api/v2/workspaces/{workspaceId}", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		resource := &api.AuthorizationResource{Kind: kind, Id: proto.String(r.PathValue("workspaceId"))}
		if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Workspace,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE, resource, r.Header.Get(requestIDHeader)); err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if err := require(); err != nil {
			writePublisherError(w, r, 503, "owner_unconfigured", "publisher owner unavailable")
			return
		}
		read, err := s.workspaceApplication(ctx, caller, r.PathValue("workspaceId"))
		if err != nil {
			// A denied Serve decision is an authorization boundary, not an upstream
			// failure, so it keeps its own status; everything else is mapped as the
			// publisher routes map an owner call.
			if errors.Is(err, ErrAuthorizationRequired) || errors.Is(err, ErrSessionRequired) {
				writePublisherIdentityError(w, r, err)
				return
			}
			writeOwnerCallFailure(w, r, err)
			return
		}
		raw, err := publicjson.Marshal(read)
		if err != nil {
			writePublisherError(w, r, 502, "invalid_owner_response", "publisher owner returned an invalid response")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		s.recordFeatureActor(caller.Session.GetActorId(), "workspaces_and_agents")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	// Deletion is a Workspace-owner operation. The BFF registers the two owner
	// methods the contract already declares; it never derives progress, refund or
	// resource facts of its own. The command carries the Workspace's exact name and
	// the caller's destruction acknowledgement, which the owner refuses unless both
	// match.
	s.publisherRoute(mux, "DELETE /api/v2/workspaces/{workspaceId}", owneridentity.Workspace, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEWORKSPACE, kind, "workspaceId", func() proto.Message { return &api.DeleteWorkspaceRequest{} },
		func(r *http.Request, call *api.CallContext, body proto.Message) (proto.Message, error) {
			if err := require(); err != nil {
				return nil, err
			}
			return workspace.DeleteWorkspace(r.Context(), &api.DeleteWorkspaceRpcRequest{Context: call, WorkspaceId: r.PathValue("workspaceId"), Body: body.(*api.DeleteWorkspaceRequest)})
		})
	// The owner uses NotFound for two different facts: no accepted deletion and
	// no Workspace. Resolve that distinction through the owner's Workspace read so
	// Console can render an empty deletion entry point without hiding a bad id.
	mux.HandleFunc("GET /api/v2/workspaces/{workspaceId}/deletion", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		workspaceID := r.PathValue("workspaceId")
		resource := &api.AuthorizationResource{Kind: kind, Id: proto.String(workspaceID)}
		if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Workspace,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEDELETION, resource, r.Header.Get(requestIDHeader)); err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if err := require(); err != nil {
			writePublisherError(w, r, 503, "owner_unconfigured", "publisher owner unavailable")
			return
		}
		call := clients.CallContext(ctx)
		deletion, err := workspace.GetWorkspaceDeletion(ctx, &api.GetWorkspaceDeletionRpcRequest{Context: call, WorkspaceId: workspaceID})
		if status.Code(err) == codes.NotFound {
			if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Workspace,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE, resource, call.GetRequestId()); err != nil {
				writePublisherIdentityError(w, r, err)
				return
			}
			_, workspaceErr := workspace.GetWorkspace(ctx, &api.GetWorkspaceRpcRequest{Context: call, WorkspaceId: workspaceID})
			if workspaceErr != nil {
				writeOwnerCallFailure(w, r, workspaceErr)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			s.recordFeatureActor(caller.Session.GetActorId(), "workspaces_and_agents")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("null"))
			return
		}
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		raw, err := publicjson.Marshal(deletion)
		if err != nil {
			writePublisherError(w, r, 502, "invalid_owner_response", "publisher owner returned an invalid response")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		s.recordFeatureActor(caller.Session.GetActorId(), "workspaces_and_agents")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})
}

func boundedLimit(r *http.Request) (*int32, error) {
	limit := int32(25)
	if r.URL.Query().Has("limit") {
		value := optionalLimit(r)
		if value == nil || *value < 1 || *value > 100 {
			return nil, status.Error(codes.InvalidArgument, "limit must be an integer from 1 to 100")
		}
		limit = *value
	}
	return &limit, nil
}
