package httpapi

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

const (
	companionUsageReportPath = "/api/v2/companion/usage-reports"
	companionUsageMaxBody    = 64 * 1024
	companionUsageMaxPerIP   = 60
	companionUsageMaxPerSvc  = 120
)

var companionUsageBearerPattern = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

type companionUsageReportInput struct {
	ServiceID   string                      `json:"service_id"`
	ReporterID  string                      `json:"reporter_id"`
	WindowStart time.Time                   `json:"window_start"`
	WindowEnd   time.Time                   `json:"window_end"`
	Records     []companionUsageRecordInput `json:"records"`
}

type companionUsageRecordInput struct {
	ActorID             string     `json:"actor_id"`
	SessionCount        *int64     `json:"session_count"`
	ClientActiveSeconds *int64     `json:"client_active_seconds"`
	HostOnlineSeconds   *int64     `json:"host_online_seconds"`
	LastUsedAt          *time.Time `json:"last_used_at"`
}

func (s *Server) registerCompanionUsageReportRoutes(mux routeRegistrar) {
	mux.HandleFunc("POST /api/v2/companion/usage-reports", s.ingestCompanionUsageReportHandler)
}

func (s *Server) ingestCompanionUsageReportHandler(w http.ResponseWriter, r *http.Request) {
	publisherRequestID(r)
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "query parameters are not accepted")
		return
	}
	if _, err := r.Cookie(SessionCookieName); err == nil {
		writePublisherError(w, r, http.StatusUnauthorized, "unauthorized", "browser session cookies are not accepted")
		return
	}
	values := r.Header.Values("Authorization")
	bearer := ""
	if len(values) == 1 {
		scheme, token, _ := strings.Cut(values[0], " ")
		if strings.EqualFold(scheme, "Bearer") && len(token) <= 256 && companionUsageBearerPattern.MatchString(token) {
			bearer = token
		}
	}
	if bearer == "" {
		writePublisherError(w, r, http.StatusUnauthorized, "unauthorized", "valid Bearer token required")
		return
	}
	limiter, now := s.serviceGrantLimiterInstance(), time.Now()
	allow := func(key string, limit int) bool {
		ok, retry := limiter.allow(key, limit, now)
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()+0.999))))
			writePublisherError(w, r, http.StatusTooManyRequests, "rate_limited", "too many usage reports")
		}
		return ok
	}
	if !allow("usage-ip:"+clientRateLimitIP(r), companionUsageMaxPerIP) {
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "application/json content type required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, companionUsageMaxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var input companionUsageReportInput
	if err := dec.Decode(&input); err != nil || dec.Decode(new(any)) != io.EOF ||
		!serviceGrantNamePattern.MatchString(input.ServiceID) || input.Records == nil ||
		input.WindowStart.IsZero() || input.WindowEnd.IsZero() || len(input.Records) > 1000 {
		writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid usage report")
		return
	}
	if !allow("usage-service:"+input.ServiceID, companionUsageMaxPerSvc) {
		return
	}

	request := &api.IngestCompanionServiceUsageReportRpcRequest{
		BearerToken: bearer, ServiceId: input.ServiceID, ReporterId: input.ReporterID,
		WindowStart: timestamppb.New(input.WindowStart), WindowEnd: timestamppb.New(input.WindowEnd),
		Records: make([]*api.CompanionServiceUsageRecord, 0, len(input.Records)),
	}
	for _, record := range input.Records {
		if record.SessionCount == nil || record.ClientActiveSeconds == nil || record.HostOnlineSeconds == nil {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "usage records require session and duration counters")
			return
		}
		pb := &api.CompanionServiceUsageRecord{
			ActorId: record.ActorID, SessionCount: *record.SessionCount,
			ClientActiveSeconds: *record.ClientActiveSeconds, HostOnlineSeconds: *record.HostOnlineSeconds,
		}
		if record.LastUsedAt != nil {
			pb.LastUsedAt = timestamppb.New(*record.LastUsedAt)
		}
		request.Records = append(request.Records, pb)
	}
	if s.tenant == nil {
		w.Header().Set("Retry-After", "2")
		writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "tenant owner is not configured")
		return
	}
	response, err := s.tenant.IngestCompanionServiceUsageReport(r.Context(), request)
	if err != nil {
		switch status.Code(err) {
		case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted:
			w.Header().Set("Retry-After", "2")
		}
		writeOwnerCallFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Accepted     bool `json:"accepted"`
		Deduplicated bool `json:"deduplicated"`
	}{response.GetAccepted(), response.GetDeduplicated()})
}
