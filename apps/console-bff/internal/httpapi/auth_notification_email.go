package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	api "opl-cloud/packages/contracts/go/api"
)

// NotificationEmailReader forwards user notification email OTP binding and
// removal commands to CloudIdentity.
type NotificationEmailReader interface {
	GetNotificationEmail(context.Context) (*api.NotificationEmailState, error)
	StartNotificationEmailVerification(context.Context, *api.StartNotificationEmailVerificationRequest) (*api.NotificationEmailState, error)
	ConfirmNotificationEmailVerification(context.Context, *api.ConfirmNotificationEmailVerificationRequest) (*api.NotificationEmailState, error)
	DeleteNotificationEmail(context.Context) error
}

type notificationEmailStateJSON struct {
	Email            string  `json:"email"`
	Verified         bool    `json:"verified"`
	VerifiedAt       *string `json:"verifiedAt,omitempty"`
	PendingEmail     string  `json:"pendingEmail"`
	PendingExpiresAt *string `json:"pendingExpiresAt,omitempty"`
	MailerConfigured bool    `json:"mailerConfigured"`
}

func formatNotificationEmailStateJSON(state *api.NotificationEmailState) notificationEmailStateJSON {
	out := notificationEmailStateJSON{}
	if state == nil {
		return out
	}
	out.Email = state.GetEmail()
	out.Verified = state.GetVerified()
	out.PendingEmail = state.GetPendingEmail()
	out.MailerConfigured = state.GetMailerConfigured()
	if state.GetVerifiedAt() != nil {
		formatted := state.GetVerifiedAt().AsTime().UTC().Format(time.RFC3339)
		out.VerifiedAt = &formatted
	}
	if state.GetPendingExpiresAt() != nil {
		formatted := state.GetPendingExpiresAt().AsTime().UTC().Format(time.RFC3339)
		out.PendingExpiresAt = &formatted
	}
	return out
}

func writeNotificationEmailError(w http.ResponseWriter, r *http.Request, err error) {
	st := status.Convert(err)
	msg := st.Message()
	switch st.Code() {
	case codes.InvalidArgument:
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", msg)
	case codes.ResourceExhausted:
		writePublisherError(w, r, http.StatusTooManyRequests, "rate_limited", msg)
	case codes.FailedPrecondition:
		if strings.Contains(msg, "expired") {
			writePublisherError(w, r, http.StatusGone, "verification_code_expired", msg)
			return
		}
		if strings.Contains(msg, "notification_email_mailer_unconfigured") {
			writePublisherError(w, r, http.StatusPreconditionFailed, "notification_email_mailer_unconfigured", "notification email delivery is not configured")
			return
		}
		writePublisherError(w, r, http.StatusPreconditionFailed, "notification_email_precondition", msg)
	default:
		writePublisherIdentityError(w, r, err)
	}
}

func (s *Server) registerNotificationEmailAuthRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/v2/auth/notification-email", func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		reader, ok := s.identity.(NotificationEmailReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity notification email unavailable")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		state, err := reader.GetNotificationEmail(ctx)
		if err != nil {
			writeNotificationEmailError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, formatNotificationEmailStateJSON(state))
	})

	mux.HandleFunc("POST /api/v2/auth/notification-email/start", func(w http.ResponseWriter, r *http.Request) {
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
		reader, ok := s.identity.(NotificationEmailReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity notification email unavailable")
			return
		}
		media, _, mimeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mimeErr != nil || media != "application/json" {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "application/json content type required")
			return
		}
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, 4096+1))
		if readErr != nil || len(raw) == 0 || len(raw) > 4096 {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
			return
		}
		var input struct {
			Email string `json:"email"`
		}
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid notification email payload")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		state, err := reader.StartNotificationEmailVerification(ctx, &api.StartNotificationEmailVerificationRequest{
			Email: strings.TrimSpace(input.Email),
		})
		if err != nil {
			writeNotificationEmailError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, formatNotificationEmailStateJSON(state))
	})

	mux.HandleFunc("POST /api/v2/auth/notification-email/verify", func(w http.ResponseWriter, r *http.Request) {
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
		reader, ok := s.identity.(NotificationEmailReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity notification email unavailable")
			return
		}
		media, _, mimeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mimeErr != nil || media != "application/json" {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "application/json content type required")
			return
		}
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, 4096+1))
		if readErr != nil || len(raw) == 0 || len(raw) > 4096 {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid JSON request body")
			return
		}
		var input struct {
			Code string `json:"code"`
		}
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid verification code payload")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		state, err := reader.ConfirmNotificationEmailVerification(ctx, &api.ConfirmNotificationEmailVerificationRequest{
			Code: strings.TrimSpace(input.Code),
		})
		if err != nil {
			writeNotificationEmailError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, formatNotificationEmailStateJSON(state))
	})

	mux.HandleFunc("DELETE /api/v2/auth/notification-email", func(w http.ResponseWriter, r *http.Request) {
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
		reader, ok := s.identity.(NotificationEmailReader)
		if !ok {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "CloudIdentity notification email unavailable")
			return
		}
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		if err := reader.DeleteNotificationEmail(ctx); err != nil {
			writeNotificationEmailError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
