package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const (
	operatorDefaultPageSize = 20
	operatorMaxPageSize     = 50
)

// operatorPrivilegeAction is the existing platform-admin-only action the
// console has always used to identify an operator. CloudIdentity derives it from
// the configured platform-admin subject list, so an ALLOWED decision is the
// operator fact; a tenant administrator is denied it.
const operatorPrivilegeAction = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPUBLISHERNAMESPACE

var errInvalidOperatorPage = errors.New("invalid operator pagination")

// registerOperatorRoutes serves the operator console surfaces. Every one of
// them is composed from the owner that holds the fact; the Control Plane
// bridges that used to answer them are retired.
func (s *Server) registerCoreOperatorRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/v2/operator/overview", s.operatorReadHandler("overview"))
	mux.HandleFunc("GET /api/v2/operator/accounts", s.operatorReadHandler("accounts"))
	mux.HandleFunc("GET /api/v2/operator/health", s.operatorReadHandler("health"))
}

func (s *Server) registerOperatorWorkspaceReadRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/v2/operator/workspaces", s.operatorReadHandler("workspaces"))
	mux.HandleFunc("GET /api/v2/operator/workspaces/{workspaceId}", s.operatorReadHandler("workspace"))
	mux.HandleFunc("GET /api/v2/operator/runtime-observations", s.operatorReadHandler("runtime-observations"))
}

// operatorReadHandler resolves the live CloudIdentity session, requires an
// explicit CloudIdentity ALLOWED decision for the platform-operator action, and
// only then reads the declared owners. Each owner is reached with the browser's
// own session reference; the browser's actor, tenant or cookie never selects
// another identity.
func (s *Server) operatorReadHandler(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "private, no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		page, pageSize := 1, operatorDefaultPageSize
		search, segment := "", ""
		switch kind {
		case "accounts":
			if page, pageSize, search, segment, err = operatorAccountsQuery(r); err != nil {
				writePublisherError(w, r, 400, "invalid_pagination", "valid page, pageSize, search and segment are required")
				return
			}
		case "workspaces":
			if page, pageSize, err = operatorPage(r); err != nil {
				writePublisherError(w, r, 400, "invalid_pagination", "one page and pageSize are required")
				return
			}
		default:
			if r.URL.RawQuery != "" || r.ContentLength != 0 {
				writePublisherError(w, r, 400, "invalid_operator_read", "only the declared operator read is accepted")
				return
			}
		}
		workspaceID := ""
		if kind == "workspace" {
			workspaceID = strings.TrimSpace(r.PathValue("workspaceId"))
			if workspaceID == "" || workspaceID != r.PathValue("workspaceId") {
				writePublisherError(w, r, 400, "invalid_workspace_id", "Workspace id is required")
				return
			}
		}
		// Operator surfaces are platform-wide. The authorization scope is the
		// session's own, with the tenant removed exactly as the admin publisher
		// routes do: a tenant administrator must not inherit platform scope.
		caller.Session = proto.Clone(caller.Session).(*api.Session)
		caller.Session.TenantId = nil
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Capability,
			operatorPrivilegeAction,
			&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
			clients.CallContext(ctx).GetRequestId()); err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		switch kind {
		case "overview":
			s.writeOperatorOverview(w, r, ctx, caller)
		case "accounts":
			s.readOperatorAccounts(w, r, ctx, caller, page, pageSize, search, segment)
		case "workspaces", "workspace":
			s.readOperatorWorkspaces(w, r, ctx, caller, workspaceID, page, pageSize)
		case "health":
			s.writeOperatorHealth(w, r, ctx, caller)
		case "runtime-observations":
			s.writeOperatorRuntimeObservations(w, r, ctx, caller)
		}
	}
}

// writeOperatorOverview publishes the composed dashboard. The BFF owns none of
// the facts it carries; every one of them is an owner's own answer.
func (s *Server) writeOperatorOverview(w http.ResponseWriter, r *http.Request, ctx context.Context, caller Caller) {
	data, err := s.readOperatorOverview(ctx, caller)
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, operatorSource("tenant+gateway+workspace+fabric+ledger", data, "", ""))
}

// writeOperatorHealth publishes the composed service health.
func (s *Server) writeOperatorHealth(w http.ResponseWriter, r *http.Request, ctx context.Context, caller Caller) {
	health, err := s.readOperatorHealth(ctx, caller)
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, operatorSource("gateway+workspace+fabric+ledger", health, "", ""))
}

// writeOperatorRuntimeObservations publishes the composed Runtime observation.
func (s *Server) writeOperatorRuntimeObservations(w http.ResponseWriter, r *http.Request, ctx context.Context, caller Caller) {
	observations, err := s.readOperatorRuntimeObservations(ctx, caller)
	if err != nil {
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, operatorSource("workspace+fabric", observations, "", operatorNativeObservedAt(observations)))
}

func operatorAccountsQuery(r *http.Request) (int, int, string, string, error) {
	page, pageSize, search, segment := 1, operatorDefaultPageSize, "", ""
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, 0, "", "", errInvalidOperatorPage
	}
	for key, values := range query {
		if (key != "page" && key != "pageSize" && key != "search" && key != "segment") || len(values) != 1 {
			return 0, 0, "", "", errInvalidOperatorPage
		}
		switch key {
		case "page":
			page, err = strconv.Atoi(values[0])
		case "pageSize":
			pageSize, err = strconv.Atoi(values[0])
		case "segment":
			segment = strings.TrimSpace(values[0])
			if segment != "" && segment != "all" && segment != "internal_and_test" && !validAccountSegment(segment) {
				return 0, 0, "", "", errInvalidOperatorPage
			}
		case "search":
			search = strings.TrimSpace(values[0])
			if utf8.RuneCountInString(search) > 100 {
				return 0, 0, "", "", errInvalidOperatorPage
			}
		}
		if err != nil || page < 1 || pageSize < 1 || pageSize > operatorMaxPageSize {
			return 0, 0, "", "", errInvalidOperatorPage
		}
	}
	return page, pageSize, search, segment, nil
}

func operatorPage(r *http.Request) (int, int, error) {
	page, pageSize := 1, operatorDefaultPageSize
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, 0, errInvalidOperatorPage
	}
	for key, values := range query {
		if (key != "page" && key != "pageSize") || len(values) != 1 {
			return 0, 0, errInvalidOperatorPage
		}
		switch key {
		case "page":
			page, err = strconv.Atoi(values[0])
		case "pageSize":
			pageSize, err = strconv.Atoi(values[0])
		}
		if err != nil || page < 1 || pageSize < 1 || pageSize > operatorMaxPageSize {
			return 0, 0, errInvalidOperatorPage
		}
	}
	return page, pageSize, nil
}
