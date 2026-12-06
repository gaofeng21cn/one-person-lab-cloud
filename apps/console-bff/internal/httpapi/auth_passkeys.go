package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	api "opl-cloud/packages/contracts/go/api"
)

const (
	passkeyLoginChallengeCookie    = "opl_passkey_login_challenge"
	passkeyRegisterChallengeCookie = "opl_passkey_register_challenge"
	passkeyChallengeMaxAge         = 300
)

// PasskeyReader forwards typed WebAuthn / Passkey ceremonies and user credential
// management to CloudIdentity without interpreting cryptographic assertions in BFF.
type PasskeyReader interface {
	BeginPasskeyLogin(context.Context) (*api.PasskeyOptionsResponse, string, error)
	FinishPasskeyLogin(context.Context, string, *api.FinishPasskeyLoginRequest) (*api.Session, string, error)
	ListPasskeys(context.Context) (*api.PasskeyListResponse, error)
	BeginPasskeyRegistration(context.Context, *api.BeginPasskeyRegistrationRequest) (*api.PasskeyOptionsResponse, string, error)
	FinishPasskeyRegistration(context.Context, string, *api.FinishPasskeyRegistrationRequest) (*api.PasskeyCredential, error)
	DeletePasskey(context.Context, string) error
}

func setPasskeyChallengeCookie(w http.ResponseWriter, name, path, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func writePasskeyError(w http.ResponseWriter, r *http.Request, err error) {
	switch status.Code(err) {
	case codes.InvalidArgument:
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", status.Convert(err).Message())
	case codes.NotFound:
		writePublisherError(w, r, http.StatusNotFound, "credential_not_found", "passkey credential not found")
	case codes.AlreadyExists:
		writePublisherError(w, r, http.StatusConflict, "credential_exists", "passkey credential already registered")
	case codes.FailedPrecondition:
		writePublisherError(w, r, http.StatusUnprocessableEntity, "passkey_precondition", status.Convert(err).Message())
	default:
		writePublisherIdentityError(w, r, err)
	}
}

func writePasskeyOptionsJSON(w http.ResponseWriter, r *http.Request, out *api.PasskeyOptionsResponse) {
	if out == nil || !json.Valid([]byte(out.GetOptionsJson())) {
		writePublisherError(w, r, http.StatusBadGateway, "invalid_passkey_options", "CloudIdentity returned invalid passkey options")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		PublicKey json.RawMessage `json:"publicKey"`
		RPID      string          `json:"rpId"`
	}{
		PublicKey: json.RawMessage(strings.TrimSpace(out.GetOptionsJson())),
		RPID:      out.GetRpId(),
	})
}

type passkeyVerifyBody struct {
	Credential     json.RawMessage `json:"credential"`
	CredentialJSON string          `json:"credentialJson"`
	Label          *string         `json:"label"`
	RememberMe     *bool           `json:"rememberMe"`
}

func parsePasskeyVerifyBody(w http.ResponseWriter, r *http.Request) (passkeyVerifyBody, string, bool) {
	var body passkeyVerifyBody
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return body, "", false
	}
	raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	if readErr != nil || json.Unmarshal(raw, &body) != nil {
		return body, "", false
	}
	credJSON := strings.TrimSpace(body.CredentialJSON)
	if credJSON == "" && len(bytes.TrimSpace(body.Credential)) > 0 {
		trimmed := bytes.TrimSpace(body.Credential)
		if !bytes.Equal(trimmed, []byte("null")) && json.Valid(trimmed) {
			credJSON = string(trimmed)
		}
	}
	if credJSON == "" {
		return body, "", false
	}
	return body, credJSON, true
}

func (s *Server) registerPasskeyAuthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/auth/passkeys/login/options", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		if !s.sameOrigin(r) {
			writePublisherError(w, r, http.StatusForbidden, "origin_rejected", "same-origin passkey login required")
			return
		}
		passkeys, ok := s.identity.(PasskeyReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		out, challenge, err := passkeys.BeginPasskeyLogin(r.Context())
		if err != nil {
			writePasskeyError(w, r, err)
			return
		}
		if challenge == "" || out == nil {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		setPasskeyChallengeCookie(w, passkeyLoginChallengeCookie, "/api/v2/auth/passkeys/login", challenge, passkeyChallengeMaxAge)
		writePasskeyOptionsJSON(w, r, out)
	})

	mux.HandleFunc("POST /api/v2/auth/passkeys/login/verify", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		if !s.sameOrigin(r) {
			writePublisherError(w, r, http.StatusForbidden, "origin_rejected", "same-origin passkey login required")
			return
		}
		passkeys, ok := s.identity.(PasskeyReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		challenge, err := r.Cookie(passkeyLoginChallengeCookie)
		if err != nil || strings.TrimSpace(challenge.Value) == "" {
			writePublisherError(w, r, http.StatusForbidden, "csrf_required", "passkey login challenge required")
			return
		}
		body, credJSON, ok := parsePasskeyVerifyBody(w, r)
		if !ok {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "valid passkey assertion required")
			return
		}
		out, cookie, err := passkeys.FinishPasskeyLogin(r.Context(), strings.TrimSpace(challenge.Value), &api.FinishPasskeyLoginRequest{
			CredentialJson: credJSON,
			RememberMe:     body.RememberMe,
		})
		setPasskeyChallengeCookie(w, passkeyLoginChallengeCookie, "/api/v2/auth/passkeys/login", "", -1)
		if err != nil {
			writePasskeyError(w, r, err)
			return
		}
		if cookie == "" || out == nil {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		projected, err := identityProjection(r, out)
		if err != nil {
			writeIdentityProjectionError(w, r)
			return
		}
		maxAge := int(time.Until(out.ExpiresAt.AsTime()).Seconds())
		if maxAge < 0 {
			maxAge = 0
		}
		http.SetCookie(w, &http.Cookie{
			Name:     SessionCookieName,
			Value:    cookie,
			Path:     "/",
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   maxAge,
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(projected)
	})

	mux.HandleFunc("GET /api/v2/auth/passkeys", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		passkeys, ok := s.identity.(PasskeyReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		out, err := passkeys.ListPasskeys(ctx)
		if err != nil {
			writePasskeyError(w, r, err)
			return
		}
		authJSON(w, r, out)
	})

	mux.HandleFunc("POST /api/v2/auth/passkeys/register/options", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if !s.sameOrigin(r) || subtle.ConstantTimeCompare([]byte(caller.Session.GetCsrfToken()), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
			writePublisherError(w, r, http.StatusForbidden, "csrf_required", "same-origin session CSRF required")
			return
		}
		passkeys, ok := s.identity.(PasskeyReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		var reqBody api.BeginPasskeyRegistrationRequest
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid passkey registration request")
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			var decoded struct {
				Label *string `json:"label"`
			}
			if json.Unmarshal(raw, &decoded) != nil {
				writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON body")
				return
			}
			reqBody.Label = decoded.Label
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		out, challenge, err := passkeys.BeginPasskeyRegistration(ctx, &reqBody)
		if err != nil {
			writePasskeyError(w, r, err)
			return
		}
		if challenge == "" || out == nil {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		setPasskeyChallengeCookie(w, passkeyRegisterChallengeCookie, "/api/v2/auth/passkeys/register", challenge, passkeyChallengeMaxAge)
		writePasskeyOptionsJSON(w, r, out)
	})

	mux.HandleFunc("POST /api/v2/auth/passkeys/register/verify", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if !s.sameOrigin(r) || subtle.ConstantTimeCompare([]byte(caller.Session.GetCsrfToken()), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
			writePublisherError(w, r, http.StatusForbidden, "csrf_required", "same-origin session CSRF required")
			return
		}
		passkeys, ok := s.identity.(PasskeyReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		challenge, err := r.Cookie(passkeyRegisterChallengeCookie)
		if err != nil || strings.TrimSpace(challenge.Value) == "" {
			writePublisherError(w, r, http.StatusForbidden, "csrf_required", "passkey registration challenge required")
			return
		}
		body, credJSON, ok := parsePasskeyVerifyBody(w, r)
		if !ok {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "valid passkey registration credential required")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		cred, err := passkeys.FinishPasskeyRegistration(ctx, strings.TrimSpace(challenge.Value), &api.FinishPasskeyRegistrationRequest{
			CredentialJson: credJSON,
			Label:          body.Label,
		})
		setPasskeyChallengeCookie(w, passkeyRegisterChallengeCookie, "/api/v2/auth/passkeys/register", "", -1)
		if err != nil {
			writePasskeyError(w, r, err)
			return
		}
		authJSON(w, r, cred)
	})

	mux.HandleFunc("DELETE /api/v2/auth/passkeys/{passkeyId}", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		if !s.sameOrigin(r) || subtle.ConstantTimeCompare([]byte(caller.Session.GetCsrfToken()), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
			writePublisherError(w, r, http.StatusForbidden, "csrf_required", "same-origin session CSRF required")
			return
		}
		passkeys, ok := s.identity.(PasskeyReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity passkeys unavailable")
			return
		}
		passkeyID := strings.TrimSpace(r.PathValue("passkeyId"))
		if passkeyID == "" {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "passkeyId is required")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		if err := passkeys.DeletePasskey(ctx, passkeyID); err != nil {
			writePasskeyError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
