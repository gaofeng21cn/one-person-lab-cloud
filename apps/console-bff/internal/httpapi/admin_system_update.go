package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	"opl-cloud/apps/console-bff/internal/sysupdate"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

type systemUpdateRequest struct {
	TargetVersion string `json:"targetVersion"`
	Version       string `json:"version"`
}

func (s *Server) registerAdminSystemRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/v2/admin/system/update-status", s.handleSystemUpdateStatus)
	mux.HandleFunc("POST /api/v2/admin/system/update", s.handleSystemUpdate)
	mux.HandleFunc("POST /api/v2/admin/system/rollback", s.handleSystemRollback)
	mux.HandleFunc("POST /api/v2/admin/system/restart", s.handleSystemRestart)
}

func (s *Server) authorizeSystemOperator(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "private, no-store")
	caller, err := RequireSession(r.Context(), s.identity, r)
	if err != nil {
		writePublisherIdentityError(w, r, err)
		return Caller{}, false
	}
	caller.Session = proto.Clone(caller.Session).(*api.Session)
	caller.Session.TenantId = nil
	ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
	if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Capability,
		operatorPrivilegeAction,
		&api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG},
		clients.CallContext(ctx).GetRequestId()); err != nil {
		writePublisherIdentityError(w, r, err)
		return Caller{}, false
	}
	return caller, true
}

func (s *Server) requireSystemCSRF(w http.ResponseWriter, r *http.Request, caller Caller) bool {
	expected := caller.Session.GetCsrfToken()
	if !s.sameOrigin(r) || expected == "" || subtle.ConstantTimeCompare([]byte(expected), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
		writePublisherError(w, r, http.StatusForbidden, "csrf_required", "same-origin session CSRF required")
		return false
	}
	return true
}

func (s *Server) handleSystemUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeSystemOperator(w, r); !ok {
		return
	}
	force := false
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid query")
		return
	}
	for key, values := range query {
		if key != "force" || len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "only force=true or force=false is accepted")
			return
		}
		force = values[0] == "true"
	}
	status, err := s.systemUpdater.Status(r.Context(), force)
	if err != nil {
		writeSystemUpdateError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleSystemUpdate(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.authorizeSystemOperator(w, r)
	if !ok || !s.requireSystemCSRF(w, r, caller) {
		return
	}
	request, err := decodeSystemUpdateRequest(w, r, true)
	if err != nil {
		return
	}
	result, err := s.systemUpdater.Update(r.Context(), request.TargetVersion)
	if err != nil {
		writeSystemUpdateError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleSystemRollback(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.authorizeSystemOperator(w, r)
	if !ok || !s.requireSystemCSRF(w, r, caller) {
		return
	}
	request, err := decodeSystemUpdateRequest(w, r, false)
	if err != nil {
		return
	}
	result, err := s.systemUpdater.Rollback(r.Context(), request.Version)
	if err != nil {
		writeSystemUpdateError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleSystemRestart(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.authorizeSystemOperator(w, r)
	if !ok || !s.requireSystemCSRF(w, r, caller) {
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		writePublisherError(w, r, 400, "invalid_request", "restart accepts no parameters or body")
		return
	}
	restart, err := s.systemUpdater.PrepareRestart()
	if err != nil {
		writeSystemUpdateError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"restarting","message":"Service restart initiated"}`))
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	restart()
}

func decodeSystemUpdateRequest(w http.ResponseWriter, r *http.Request, update bool) (systemUpdateRequest, error) {
	var request systemUpdateRequest
	if r.URL.RawQuery != "" {
		writePublisherError(w, r, 400, "invalid_request", "query parameters are not accepted")
		return request, errors.New("unexpected query")
	}
	if r.Body == nil {
		return request, nil
	}
	raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if readErr != nil {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid request body")
		return request, readErr
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return request, nil
	}
	media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr != nil || media != "application/json" {
		writePublisherError(w, r, http.StatusUnsupportedMediaType, "json_required", "application/json required")
		return request, errors.New("json_required")
	}
	if strings.TrimSpace(string(raw))[0] != '{' {
		writePublisherError(w, r, 400, "invalid_request", "expected a JSON object")
		return request, errors.New("expected JSON object")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid request body")
		return request, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "only one JSON object is accepted")
		return request, errors.New("multiple_json_values")
	}
	if (update && request.Version != "") || (!update && request.TargetVersion != "") {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "unexpected version field")
		return request, errors.New("unexpected_version")
	}
	return request, nil
}

func writeSystemUpdateError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusBadGateway
	reason := "update_failed"
	message := err.Error()
	var updateErr *sysupdate.Error
	if errors.As(err, &updateErr) {
		reason, message = updateErr.Code, updateErr.Message
		switch updateErr.Code {
		case "update_in_progress", "readonly_mode":
			status = http.StatusConflict
		case "version_required", "release_not_found":
			status = http.StatusBadRequest
		case "restart_unsupported", "csrf_required":
			status = http.StatusConflict
		case "backup_unavailable":
			status = http.StatusNotFound
		}
	}
	writePublisherError(w, r, status, reason, message)
}
