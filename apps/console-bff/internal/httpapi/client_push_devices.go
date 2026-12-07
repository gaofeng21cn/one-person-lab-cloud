package httpapi

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	api "opl-cloud/packages/contracts/go/api"
)

const pushDeviceMaxBodyBytes = 8192

type clientPushDeviceInput struct {
	DeviceID  *string `json:"device_id"`
	Name      *string `json:"name"`
	APNsToken *string `json:"apns_token"`
	PublicKey *string `json:"public_key"`
	Sandbox   *bool   `json:"sandbox"`
}

type clientPushDeviceJSON struct {
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	APNsToken string `json:"apns_token"`
	PublicKey string `json:"public_key"`
	Sandbox   bool   `json:"sandbox"`
	UpdatedAt string `json:"updated_at"`
}

func formatClientPushDeviceJSON(dev *api.ClientPushDevice) clientPushDeviceJSON {
	updatedAt := ""
	if dev.GetUpdatedAt() != nil {
		updatedAt = dev.GetUpdatedAt().AsTime().UTC().Format(time.RFC3339)
	}
	return clientPushDeviceJSON{
		DeviceID:  dev.GetDeviceId(),
		Name:      dev.GetName(),
		APNsToken: dev.GetApnsToken(),
		PublicKey: dev.GetPublicKey(),
		Sandbox:   dev.GetSandbox(),
		UpdatedAt: updatedAt,
	}
}

func (s *Server) registerClientPushDeviceRoutes(mux routeRegistrar) {
	mux.HandleFunc("PUT /api/v2/client/push-devices", s.clientUpsertPushDeviceHandler)
	mux.HandleFunc("DELETE /api/v2/client/push-devices/{deviceId}", s.clientDeletePushDeviceHandler)
}

func extractClientBearerToken(w http.ResponseWriter, r *http.Request) (string, bool) {
	if _, err := r.Cookie(SessionCookieName); err == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "client push device registration does not accept browser session cookies")
		return "", false
	}
	authHeader := r.Header.Values("Authorization")
	if len(authHeader) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "valid Bearer token required")
		return "", false
	}
	if len(authHeader[0]) < 7 || !strings.EqualFold(authHeader[0][:7], "Bearer ") {
		writeError(w, http.StatusUnauthorized, "unauthorized", "valid Bearer token required")
		return "", false
	}
	token := strings.TrimSpace(authHeader[0][7:])
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		writeError(w, http.StatusUnauthorized, "unauthorized", "valid Bearer token required")
		return "", false
	}
	return token, true
}

func (s *Server) clientUpsertPushDeviceHandler(w http.ResponseWriter, r *http.Request) {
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
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		writeError(w, http.StatusBadRequest, "invalid_request", "application/json content type required")
		return
	}
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, pushDeviceMaxBodyBytes+1))
	if readErr != nil || len(raw) == 0 || len(raw) > pushDeviceMaxBodyBytes {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	var input clientPushDeviceInput
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON payload")
		return
	}
	if input.DeviceID == nil || input.APNsToken == nil || input.PublicKey == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_id, apns_token, and public_key are required")
		return
	}
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "CloudIdentity owner is not configured")
		return
	}

	req := &api.UpsertClientPushDeviceRpcRequest{
		BearerToken: bearerToken,
		Body: &api.UpsertClientPushDeviceRequest{
			DeviceId:  strings.TrimSpace(*input.DeviceID),
			Name:      input.Name,
			ApnsToken: strings.TrimSpace(*input.APNsToken),
			PublicKey: strings.TrimSpace(*input.PublicKey),
			Sandbox:   input.Sandbox,
		},
	}
	resp, rpcErr := s.tenant.UpsertClientPushDevice(r.Context(), req)
	if rpcErr != nil {
		writeServiceGrantOwnerError(w, rpcErr)
		return
	}
	recordResolvedActor(r.Context(), bearerToken[:min(8, len(bearerToken))])
	writeJSON(w, http.StatusOK, formatClientPushDeviceJSON(resp))
}

func (s *Server) clientDeletePushDeviceHandler(w http.ResponseWriter, r *http.Request) {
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
	deviceID := strings.TrimSpace(r.PathValue("deviceId"))
	if deviceID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "deviceId is required")
		return
	}
	if s.tenant == nil {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "CloudIdentity owner is not configured")
		return
	}
	if _, rpcErr := s.tenant.DeleteClientPushDevice(r.Context(), &api.DeleteClientPushDeviceRpcRequest{
		BearerToken: bearerToken,
		DeviceId:    deviceID,
	}); rpcErr != nil {
		writeServiceGrantOwnerError(w, rpcErr)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
