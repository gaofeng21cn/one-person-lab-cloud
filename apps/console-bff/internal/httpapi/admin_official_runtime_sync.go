package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/officialapp"
)

type officialRuntimeSyncResponse struct {
	SyncedAt                string   `json:"syncedAt"`
	SourceRepo              string   `json:"sourceRepo"`
	ImageRepository         string   `json:"imageRepository"`
	LatestVersion           string   `json:"latestVersion"`
	DefaultRuntimeVersionID string   `json:"defaultRuntimeVersionId"`
	RegisteredVersions      []string `json:"registeredVersions"`
	ActiveVersions          []string `json:"activeVersions"`
}

func (s *Server) handleAdminSyncOfficialRuntimes(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "no-store")
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	caller = platformCaller(caller)
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	baseCall := clients.CallContext(ctx)
	if !requirePublisherWriteGuards(w, r, caller, baseCall) {
		return
	}
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.RuntimeControl,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REGISTERRUNTIMEVERSION,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
		baseCall.GetRequestId()); err != nil {
		writePublisherIdentityError(w, r, err)
		return
	}
	if s.capability == nil || s.runtimeControl == nil {
		writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "publisher owner unavailable")
		return
	}

	client := s.officialAppClient
	if client == nil {
		client = officialapp.DefaultClient()
	}
	imageRepo := strings.TrimSpace(client.ImageRepository)
	if imageRepo == "" {
		imageRepo = officialapp.DefaultImageRepository
	}
	sourceRepo := strings.TrimSpace(client.ReleaseRepo)
	if sourceRepo == "" {
		sourceRepo = officialapp.DefaultReleaseRepo
	}

	publisherID, err := s.ensureOfficialPublisherNamespaceViaRPC(ctx, caller, imageRepo)
	if err != nil {
		writeSyncCallError(w, r, err)
		return
	}

	existingByVersion, knownDigests, err := s.listExistingOfficialRuntimesViaRPC(ctx, caller)
	if err != nil {
		writeSyncCallError(w, r, err)
		return
	}

	releases, err := client.FetchActiveReleases(ctx, knownDigests)
	if err != nil {
		writePublisherError(w, r, http.StatusBadGateway, "official_source_unavailable", "unable to query official OPL App releases")
		return
	}

	registeredVersions := make([]string, 0)
	activeVersions := make([]string, 0, len(releases))
	for _, rel := range releases {
		existing, ok := existingByVersion[rel.Version]
		if ok && strings.HasPrefix(existing.GetAdmissionReceiptId(), "official-github-release:") &&
			!officialapp.HasCloudWebUIAuthEntrypoint(existing.GetPublisherContract()) {
			depCall, depCtx, authErr := s.authorizeOperatorOwner(
				ctx,
				caller,
				owneridentity.RuntimeControl,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETRUNTIMEVERSIONSTATUS,
				&api.AuthorizationResource{
					Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG,
					Id:   proto.String(existing.GetId()),
				},
			)
			if authErr != nil {
				writePublisherIdentityError(w, r, authErr)
				return
			}
			depCall.IdempotencyKey = "official-app-deprecate:" + existing.GetId() + ":cloud-auth"
			if _, depErr := s.runtimeControl.SetRuntimeVersionStatus(depCtx, &api.SetRuntimeVersionStatusRpcRequest{
				Context:   depCall,
				VersionId: existing.GetId(),
				Body: &api.CatalogStatusRequest{
					Status: api.CatalogStatusRequestStatusEnum_CATALOG_STATUS_REQUEST_STATUS_ENUM_DEPRECATED,
					Reason: "superseded by cloud-auth runtime publisher contract",
				},
			}); depErr != nil {
				writeOwnerCallFailure(w, r, depErr)
				return
			}
			ok = false
		}
		if !ok {
			regCall, regCtx, authErr := s.authorizeOperatorOwner(
				ctx,
				caller,
				owneridentity.RuntimeControl,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REGISTERRUNTIMEVERSION,
				&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
			)
			if authErr != nil {
				writePublisherIdentityError(w, r, authErr)
				return
			}
			regCall.IdempotencyKey = "official-app-sync:" + rel.Version + ":" + rel.ImageDigest + ":cloud-auth"
			contract := officialapp.BuildRuntimePublisherContract(publisherID, rel.Version, rel.ImageRepository, rel.ImageDigest)
			admitted, regErr := s.runtimeControl.RegisterRuntimeVersion(regCtx, &api.RegisterRuntimeVersionRpcRequest{
				Context: regCall,
				Body: &api.RegisterRuntimeVersionRequest{
					Name:                 officialapp.RuntimeReleaseName,
					VersionLabel:         rel.Version,
					PublisherNamespaceId: publisherID,
					AdmissionReceiptId:   "official-github-release:" + sourceRepo + "@" + rel.Tag,
					PublisherContract:    contract,
				},
			})
			if regErr != nil {
				writeOwnerCallFailure(w, r, regErr)
				return
			}
			existing = admitted
			existingByVersion[rel.Version] = admitted
			registeredVersions = append(registeredVersions, rel.Version)
		}
		if existing != nil && existing.GetStatus() == api.RuntimeVersionStatusEnum_RUNTIME_VERSION_STATUS_ENUM_APPROVED {
			activeVersions = append(activeVersions, rel.Version)
		}
	}

	latestVersion := ""
	defaultRuntimeID := ""
	for _, rel := range releases {
		row := existingByVersion[rel.Version]
		if row != nil && row.GetStatus() == api.RuntimeVersionStatusEnum_RUNTIME_VERSION_STATUS_ENUM_APPROVED {
			latestVersion = rel.Version
			defaultRuntimeID = row.GetId()
			break
		}
	}

	if defaultRuntimeID != "" {
		policyCall, policyCtx, authErr := s.authorizeOperatorOwner(
			ctx,
			caller,
			owneridentity.RuntimeControl,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETBUILDRUNTIMEPOLICY,
			&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
		)
		if authErr != nil {
			writePublisherIdentityError(w, r, authErr)
			return
		}
		currentPolicy, policyErr := s.runtimeControl.GetBuildRuntimePolicy(policyCtx, &api.GetBuildRuntimePolicyRpcRequest{Context: policyCall})
		if policyErr != nil && status.Code(policyErr) != codes.NotFound {
			writeOwnerCallFailure(w, r, policyErr)
			return
		}
		if policyErr != nil || currentPolicy.GetRuntimeVersionId() != defaultRuntimeID {
			setCall, setCtx, authErr := s.authorizeOperatorOwner(
				ctx,
				caller,
				owneridentity.RuntimeControl,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETBUILDRUNTIMEPOLICY,
				&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
			)
			if authErr != nil {
				writePublisherIdentityError(w, r, authErr)
				return
			}
			policyVer := ""
			var defaultWebuiID *string
			if policyErr == nil && currentPolicy != nil {
				policyVer = currentPolicy.GetPolicyVersion()
				if currentPolicy.GetDefaultWebuiVersionId() != "" {
					defaultWebuiID = proto.String(currentPolicy.GetDefaultWebuiVersionId())
				}
			}
			setCall.IdempotencyKey = "official-app-sync-policy:" + defaultRuntimeID + ":" + policyVer
			updated, setErr := s.runtimeControl.SetBuildRuntimePolicy(setCtx, &api.SetBuildRuntimePolicyRpcRequest{
				Context: setCall,
				Body: &api.SetBuildRuntimePolicyRequest{
					RuntimeVersionId:        defaultRuntimeID,
					ExpectedPolicyVersionId: proto.String(policyVer),
					DefaultWebuiVersionId:   defaultWebuiID,
				},
			})
			if setErr != nil {
				writeOwnerCallFailure(w, r, setErr)
				return
			}
			defaultRuntimeID = updated.GetRuntimeVersionId()
		}
	}

	writeJSON(w, http.StatusOK, officialRuntimeSyncResponse{
		SyncedAt:                time.Now().UTC().Format(time.RFC3339),
		SourceRepo:              sourceRepo,
		ImageRepository:         imageRepo,
		LatestVersion:           latestVersion,
		DefaultRuntimeVersionID: defaultRuntimeID,
		RegisteredVersions:      registeredVersions,
		ActiveVersions:          activeVersions,
	})
}

func writeSyncCallError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrSessionRequired) || errors.Is(err, ErrAuthorizationRequired) ||
		status.Code(err) == codes.PermissionDenied || status.Code(err) == codes.Unauthenticated {
		writePublisherIdentityError(w, r, err)
		return
	}
	writeOwnerCallFailure(w, r, err)
}

func (s *Server) ensureOfficialPublisherNamespaceViaRPC(ctx context.Context, caller Caller, imageRepository string) (string, error) {
	cursor := ""
	seenCursors := map[string]struct{}{}
	for {
		call, callCtx, err := s.authorizeOperatorOwner(
			ctx,
			caller,
			owneridentity.Capability,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPUBLISHERNAMESPACES,
			&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
		)
		if err != nil {
			return "", err
		}
		page, err := s.capability.ListPublisherNamespaces(callCtx, &api.ListPublisherNamespacesRpcRequest{
			Context:     call,
			QueryCursor: proto.String(cursor),
		})
		if err != nil {
			return "", err
		}
		for _, ns := range page.GetItems() {
			if ns.GetStatus() != api.PublisherNamespaceStatusEnum_PUBLISHER_NAMESPACE_STATUS_ENUM_APPROVED {
				continue
			}
			prefix := ns.GetRepositoryPrefix()
			if imageRepository == prefix || strings.HasPrefix(imageRepository, prefix+"/") {
				return ns.GetId(), nil
			}
		}
		next := page.GetNextCursor()
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}

	createCall, createCtx, err := s.authorizeOperatorOwner(
		ctx,
		caller,
		owneridentity.Capability,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPUBLISHERNAMESPACE,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
	)
	if err != nil {
		return "", err
	}
	targetPrefix := strings.TrimSpace(imageRepository)
	if targetPrefix == "" {
		targetPrefix = officialapp.DefaultPublisherPrefix
	}
	registryID, _, _ := strings.Cut(targetPrefix, "/")
	if registryID == "" {
		registryID = "ghcr.io"
	}
	createCall.IdempotencyKey = "official-publisher-namespace:" + targetPrefix
	created, err := s.capability.CreatePublisherNamespace(createCtx, &api.CreatePublisherNamespaceRpcRequest{
		Context: createCall,
		Body: &api.CreatePublisherNamespaceRequest{
			Name:               officialapp.OfficialPublisherName,
			Kind:               api.CreatePublisherNamespaceRequestKindEnum_CREATE_PUBLISHER_NAMESPACE_REQUEST_KIND_ENUM_OFFICIAL,
			RegistryId:         registryID,
			RepositoryPrefix:   targetPrefix,
			AdmissionReceiptId: "official-source:" + targetPrefix,
		},
	})
	if err != nil {
		return "", err
	}
	return created.GetId(), nil
}

func (s *Server) listExistingOfficialRuntimesViaRPC(ctx context.Context, caller Caller) (map[string]*api.RuntimeVersion, map[string]string, error) {
	byVersion := make(map[string]*api.RuntimeVersion)
	knownDigests := make(map[string]string)
	cursor := ""
	seenCursors := map[string]struct{}{}
	for {
		call, callCtx, err := s.authorizeOperatorOwner(
			ctx,
			caller,
			owneridentity.RuntimeControl,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS,
			&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
		)
		if err != nil {
			return nil, nil, err
		}
		page, err := s.runtimeControl.ListRuntimeVersions(callCtx, &api.ListRuntimeVersionsRpcRequest{
			Context:     call,
			QueryCursor: proto.String(cursor),
		})
		if err != nil {
			return nil, nil, err
		}
		for _, item := range page.GetItems() {
			if item.GetName() != officialapp.RuntimeReleaseName {
				continue
			}
			if _, hasDigest := knownDigests[item.GetVersionLabel()]; !hasDigest && item.GetArtifactDigest() != "" {
				knownDigests[item.GetVersionLabel()] = item.GetArtifactDigest()
			}
			if item.GetStatus() == api.RuntimeVersionStatusEnum_RUNTIME_VERSION_STATUS_ENUM_APPROVED {
				byVersion[item.GetVersionLabel()] = item
			}
		}
		next := page.GetNextCursor()
		if next == "" {
			break
		}
		if _, dup := seenCursors[next]; dup {
			break
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return byVersion, knownDigests, nil
}
