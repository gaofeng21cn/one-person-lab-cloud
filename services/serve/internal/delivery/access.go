package delivery

// Serve owns the Workspace application entry. This file is the data plane that
// reads the same access binding the route state machine commits and forwards a
// request to the exact running instance that binding names.
//
// The rules here are the owner boundary, not a policy layer:
//
//   - The upstream is never composed from the request. Only the confirmed
//     binding selects a target, and only that target's own runtime-instance row
//     supplies the in-cluster Service the request is forwarded to.
//   - A route that was fenced but never activated, a target that is not ready,
//     or a target whose in-cluster destination is unknown is refused. There is
//     no fallback to another owner's route and no best-effort destination.
//   - The application origin carries the application identity, so a request for
//     an origin that no longer matches the current target is refused instead of
//     being served by the replacement application.
//   - Expiry is a Workspace owner verdict. Every request must obtain a permitted
//     verdict; an unwired, unreadable or unverified answer refuses access. Serve
//     neither stores a subscription term nor computes its deadline.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// accessDefaultAddress is the entry's listen address when the installation
// declares none. It is an installation fact like every other owner address, and
// it must stay distinct from every other declared owner address: the Serve
// process already listens for its owner surface on OPL_SERVE_ADDR, and the
// gateway-integration process defaults to :8187.
const accessDefaultAddress = ":8188"

// accessRefusal is one typed reason the entry did not serve a request. The status
// is the transport answer and the code is the stable reason a client can act on.
type accessRefusal struct {
	status int
	code   string
}

func (e accessRefusal) Error() string { return e.code }

var (
	// errAccessOriginUnresolved: the request names no Workspace the installation
	// publishes.
	errAccessOriginUnresolved = accessRefusal{status: http.StatusNotFound, code: "workspace_application_origin_unresolved"}
	// errAccessRouteUnconfirmed: the Workspace has no confirmed route target.
	errAccessRouteUnconfirmed = accessRefusal{status: http.StatusServiceUnavailable, code: "workspace_application_route_unconfirmed"}
	// errAccessTargetNotReady: the confirmed target has no ready runtime instance
	// with an in-cluster destination.
	errAccessTargetNotReady = accessRefusal{status: http.StatusServiceUnavailable, code: "workspace_application_target_not_ready"}
	// errAccessApplicationSuperseded: the origin's application label does not
	// describe the confirmed target.
	errAccessApplicationSuperseded = accessRefusal{status: http.StatusGone, code: "workspace_application_origin_retired"}
	// errAccessEntitlementClosed: the owner withdrew the Workspace's entitlement.
	// A confirmed binding and a ready runtime do not restore the right to be
	// served, so this refusal is reached before either is read.
	errAccessEntitlementClosed = accessRefusal{status: http.StatusForbidden, code: "workspace_application_entitlement_closed"}
	// errAccessEntitlementUnavailable: the owner's verdict could not be read, or
	// was a verdict this build does not name. Serve refuses that answer as
	// unavailable rather than guessing that a Workspace whose answer it cannot
	// interpret is either entitled or not.
	errAccessEntitlementUnavailable = accessRefusal{status: http.StatusServiceUnavailable, code: "workspace_application_entitlement_unavailable"}
	// errOwnerAdminVerifierUnavailable refuses /_owner_admin when no ticket
	// verifier is wired on this Serve instance.
	errOwnerAdminVerifierUnavailable = accessRefusal{status: http.StatusServiceUnavailable, code: "workspace_owner_admin_verifier_unavailable"}
	// errOwnerAdminTicketRequired refuses /_owner_admin requests without a ticket.
	errOwnerAdminTicketRequired = accessRefusal{status: http.StatusUnauthorized, code: "workspace_owner_admin_ticket_required"}
	// errOwnerAdminTicketInvalid refuses invalid, expired, or mismatched tickets.
	errOwnerAdminTicketInvalid = accessRefusal{status: http.StatusUnauthorized, code: "workspace_owner_admin_ticket_invalid"}
	// errOwnerAdminTicketReplayed refuses a nonce that was already consumed.
	errOwnerAdminTicketReplayed = accessRefusal{status: http.StatusUnauthorized, code: "workspace_owner_admin_ticket_replayed"}
	// ErrOwnerAdminTicketReplayed signals a single-use nonce replay from a verifier.
	ErrOwnerAdminTicketReplayed = errors.New("owner_admin_ticket_replayed")
)

const (
	ownerAdminPathPrefix     = "/_owner_admin"
	ownerAdminTicketParam    = "owner_admin_ticket"
	ownerAdminTicketHeader   = "X-Opl-Owner-Admin-Ticket"
	ownerAdminHeaderPrefix   = "x-opl-owner-admin-"
	ownerAdminVerifiedHeader = "X-Opl-Owner-Admin-Verified"
	ownerAdminActorHeader    = "X-Opl-Owner-Admin-Actor"
	// MaxOwnerAdminTicketTTL bounds short-lived /_owner_admin SSO tickets.
	MaxOwnerAdminTicketTTL = 60 * time.Second
)

// OwnerAdminClaims carries the verified identity of a short-lived /_owner_admin ticket.
type OwnerAdminClaims struct {
	WorkspaceID string
	ActorID     string
	Nonce       string
	ExpiresAt   time.Time
}

// OwnerAdminVerifier validates short-lived, single-use /_owner_admin tickets
// bound to a single workspace before Serve proxies the request.
type OwnerAdminVerifier interface {
	VerifyOwnerAdminTicket(ctx context.Context, workspaceID, ticket string, now time.Time) (OwnerAdminClaims, error)
}

type ownerAdminTicketPayload struct {
	WorkspaceID string `json:"wid"`
	ActorID     string `json:"sub"`
	Nonce       string `json:"nonce"`
	IssuedAt    int64  `json:"iat"`
	ExpiresAt   int64  `json:"exp"`
}

// HMACOwnerAdminVerifier verifies HMAC-SHA256 short-lived (<=60s) single-use
// nonce tickets bound to one workspace_id.
type HMACOwnerAdminVerifier struct {
	secret []byte
	maxTTL time.Duration
	mu     sync.Mutex
	used   map[string]time.Time
}

// NewHMACOwnerAdminVerifier constructs an HMAC-SHA256 owner-admin ticket verifier.
func NewHMACOwnerAdminVerifier(secret []byte, maxTTL time.Duration) (*HMACOwnerAdminVerifier, error) {
	if len(secret) < 32 {
		return nil, errors.New("owner-admin HMAC secret must be at least 32 bytes")
	}
	if maxTTL <= 0 {
		maxTTL = MaxOwnerAdminTicketTTL
	}
	if maxTTL > MaxOwnerAdminTicketTTL {
		return nil, errors.New("owner-admin ticket maxTTL must not exceed 60s")
	}
	copied := make([]byte, len(secret))
	copy(copied, secret)
	return &HMACOwnerAdminVerifier{
		secret: copied,
		maxTTL: maxTTL,
		used:   map[string]time.Time{},
	}, nil
}

// IssueTicket mints a signed, short-lived, single-use nonce ticket bound to workspaceID.
func (v *HMACOwnerAdminVerifier) IssueTicket(workspaceID, actorID string, ttl time.Duration, now time.Time) (string, OwnerAdminClaims, error) {
	if v == nil || len(v.secret) < 32 {
		return "", OwnerAdminClaims{}, errors.New("owner-admin verifier is not configured")
	}
	workspaceID = strings.TrimSpace(workspaceID)
	actorID = strings.TrimSpace(actorID)
	if workspaceID == "" || actorID == "" {
		return "", OwnerAdminClaims{}, errors.New("workspace_id and actor_id are required")
	}
	if ttl <= 0 || ttl > v.maxTTL {
		return "", OwnerAdminClaims{}, fmt.Errorf("ticket ttl must be within (0, %s]", v.maxTTL)
	}
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", OwnerAdminClaims{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes)
	iat := now.UTC().Truncate(time.Second)
	exp := iat.Add(ttl.Truncate(time.Second))
	if !exp.After(iat) {
		exp = iat.Add(time.Second)
	}
	if exp.Sub(iat) > v.maxTTL {
		exp = iat.Add(v.maxTTL)
	}
	payloadBytes, err := json.Marshal(ownerAdminTicketPayload{
		WorkspaceID: workspaceID,
		ActorID:     actorID,
		Nonce:       nonce,
		IssuedAt:    iat.Unix(),
		ExpiresAt:   exp.Unix(),
	})
	if err != nil {
		return "", OwnerAdminClaims{}, err
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := hmacSHA256(v.secret, encodedPayload)
	ticket := encodedPayload + "." + base64.RawURLEncoding.EncodeToString(sig)
	return ticket, OwnerAdminClaims{
		WorkspaceID: workspaceID,
		ActorID:     actorID,
		Nonce:       nonce,
		ExpiresAt:   exp,
	}, nil
}

// VerifyOwnerAdminTicket verifies signature, TTL, workspace binding, and single-use nonce.
func (v *HMACOwnerAdminVerifier) VerifyOwnerAdminTicket(_ context.Context, workspaceID, ticket string, now time.Time) (OwnerAdminClaims, error) {
	if v == nil || len(v.secret) < 32 {
		return OwnerAdminClaims{}, errors.New("owner-admin verifier is not configured")
	}
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(ticket) == "" {
		return OwnerAdminClaims{}, errors.New("missing workspace_id or ticket")
	}
	parts := strings.Split(ticket, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return OwnerAdminClaims{}, errors.New("malformed owner-admin ticket")
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return OwnerAdminClaims{}, errors.New("invalid owner-admin ticket signature encoding")
	}
	wantSig := hmacSHA256(v.secret, parts[0])
	if !hmac.Equal(gotSig, wantSig) {
		return OwnerAdminClaims{}, errors.New("invalid owner-admin ticket signature")
	}
	rawPayload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return OwnerAdminClaims{}, errors.New("invalid owner-admin ticket payload encoding")
	}
	dec := json.NewDecoder(strings.NewReader(string(rawPayload)))
	dec.DisallowUnknownFields()
	var payload ownerAdminTicketPayload
	if err := dec.Decode(&payload); err != nil {
		return OwnerAdminClaims{}, errors.New("invalid owner-admin ticket payload")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return OwnerAdminClaims{}, errors.New("trailing data in owner-admin ticket payload")
	}
	if payload.WorkspaceID == "" || payload.ActorID == "" || payload.Nonce == "" || payload.IssuedAt <= 0 || payload.ExpiresAt <= payload.IssuedAt {
		return OwnerAdminClaims{}, errors.New("incomplete owner-admin ticket claims")
	}
	if payload.WorkspaceID != workspaceID {
		return OwnerAdminClaims{}, errors.New("owner-admin ticket workspace mismatch")
	}
	ttl := time.Duration(payload.ExpiresAt-payload.IssuedAt) * time.Second
	if ttl <= 0 || ttl > v.maxTTL {
		return OwnerAdminClaims{}, errors.New("owner-admin ticket ttl exceeds policy")
	}
	nowUTC := now.UTC()
	iat := time.Unix(payload.IssuedAt, 0).UTC()
	exp := time.Unix(payload.ExpiresAt, 0).UTC()
	if nowUTC.Before(iat) || !nowUTC.Before(exp) {
		return OwnerAdminClaims{}, errors.New("owner-admin ticket expired or not yet valid")
	}
	nonceKey := workspaceID + "\x00" + payload.Nonce
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, expiry := range v.used {
		if !nowUTC.Before(expiry) {
			delete(v.used, k)
		}
	}
	if _, seen := v.used[nonceKey]; seen {
		return OwnerAdminClaims{}, ErrOwnerAdminTicketReplayed
	}
	v.used[nonceKey] = exp
	return OwnerAdminClaims{
		WorkspaceID: payload.WorkspaceID,
		ActorID:     payload.ActorID,
		Nonce:       payload.Nonce,
		ExpiresAt:   exp,
	}, nil
}

func hmacSHA256(secret []byte, message string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}

func isOwnerAdminPath(requestPath string) bool {
	cleaned := strings.ToLower(path.Clean("/" + strings.TrimPrefix(requestPath, "/")))
	return cleaned == ownerAdminPathPrefix || strings.HasPrefix(cleaned, ownerAdminPathPrefix+"/")
}

func extractOwnerAdminTicket(r *http.Request) (string, error) {
	query := r.URL.Query()
	values := query[ownerAdminTicketParam]
	if len(values) > 1 {
		return "", errOwnerAdminTicketInvalid
	}
	if len(values) == 1 && strings.TrimSpace(values[0]) != "" {
		return strings.TrimSpace(values[0]), nil
	}
	if hdr := strings.TrimSpace(r.Header.Get(ownerAdminTicketHeader)); hdr != "" {
		return hdr, nil
	}
	return "", errOwnerAdminTicketRequired
}

func stripOwnerAdminTicketQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return ""
	}
	values.Del(ownerAdminTicketParam)
	return values.Encode()
}

// AccessEntry is Serve's Workspace application entry.
type AccessEntry struct {
	DB *sql.DB
	// Origin is the installation's declared route origin. An installation that
	// declares no application domain serves only the retained path entry.
	Origin RouteOrigin
	// Transport is the proxy transport. It stays nil in production, keeping the
	// reverse proxy's own defaults.
	Transport http.RoundTripper
	// Entitlement is the owner's answer about this Workspace's paid term. It
	// must be wired by the installation; a missing gate refuses access.
	Entitlement EntitlementGate
	// OwnerAdmin optionally verifies short-lived single-use tickets on
	// /_owner_admin routes. When nil, /_owner_admin fails closed while regular
	// application routes remain unaffected.
	OwnerAdmin OwnerAdminVerifier
	// Now reads the observation time a served response reports. It is overridable
	// only so a test can pin it.
	Now func() time.Time
}

// NewAccessEntry binds the entry to Serve's own database and the installation's
// declared origin.
func NewAccessEntry(db *sql.DB, origin RouteOrigin) (*AccessEntry, error) {
	if db == nil {
		return nil, errors.New("serve access entry requires the owner database")
	}
	return &AccessEntry{DB: db, Origin: origin}, nil
}

// accessRoute is one resolved request: the confirmed binding, its target
// instance, and the exact in-cluster destination to forward to.
type accessRoute struct {
	WorkspaceID       string
	ApplicationID     string
	pathBased         bool
	RuntimeInstanceID string
	DeploymentID      string
	RouteGeneration   int64
	SwitchID          string
	Revision          string
	upstreamService   string
	upstreamPort      int
	forwardPath       string
}

// Handler returns the entry's HTTP handler.
func (e *AccessEntry) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", e.serve)
	return mux
}

// serve resolves the request against Serve's own binding and proxies it. The
// application sees its own paths, cookies and streaming behavior: the entry
// forwards the external host and scheme and never rewrites the body. It also
// states the Console facts the application needs to guide a customer back to
// the Console.
func (e *AccessEntry) serve(w http.ResponseWriter, r *http.Request) {
	route, err := e.Resolve(r.Context(), r.Host, r.URL.Path)
	if err != nil {
		var refusal accessRefusal
		if errors.As(err, &refusal) {
			writeAccessRefusal(w, r, refusal)
			return
		}
		writeAccessRefusal(w, r, accessRefusal{status: http.StatusServiceUnavailable, code: "workspace_application_route_unavailable"})
		return
	}
	var ownerAdmin *OwnerAdminClaims
	if isOwnerAdminPath(route.forwardPath) {
		if e.OwnerAdmin == nil {
			writeAccessRefusal(w, r, errOwnerAdminVerifierUnavailable)
			return
		}
		ticket, ticketErr := extractOwnerAdminTicket(r)
		if ticketErr != nil {
			var refusal accessRefusal
			if errors.As(ticketErr, &refusal) {
				writeAccessRefusal(w, r, refusal)
				return
			}
			writeAccessRefusal(w, r, errOwnerAdminTicketInvalid)
			return
		}
		now := time.Now().UTC()
		if e.Now != nil {
			now = e.Now().UTC()
		}
		claims, verifyErr := e.OwnerAdmin.VerifyOwnerAdminTicket(r.Context(), route.WorkspaceID, ticket, now)
		if verifyErr != nil {
			if errors.Is(verifyErr, ErrOwnerAdminTicketReplayed) {
				writeAccessRefusal(w, r, errOwnerAdminTicketReplayed)
				return
			}
			writeAccessRefusal(w, r, errOwnerAdminTicketInvalid)
			return
		}
		ownerAdmin = &claims
	}
	e.accessProxyWithOwnerAdmin(route, ownerAdmin).ServeHTTP(w, r)
}

// accessProxy builds the proxy that forwards one resolved request to the
// confirmed target. The route is already confirmed: this function decides
// nothing about which Workspace or which instance answers.
func (e *AccessEntry) accessProxy(route accessRoute) *httputil.ReverseProxy {
	return e.accessProxyWithOwnerAdmin(route, nil)
}

func (e *AccessEntry) accessProxyWithOwnerAdmin(route accessRoute, ownerAdmin *OwnerAdminClaims) *httputil.ReverseProxy {
	target := &url.URL{Scheme: "http", Host: net.JoinHostPort(route.upstreamService, strconv.Itoa(route.upstreamPort))}
	return &httputil.ReverseProxy{
		Transport: e.Transport,
		// Streaming responses (SSE, chunked logs) must reach the client as they
		// arrive instead of being buffered by the entry.
		FlushInterval: -1,
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.URL.Path = route.forwardPath
			request.Out.URL.RawQuery = stripOwnerAdminTicketQuery(request.Out.URL.RawQuery)
			request.Out.Host = request.In.Host
			request.Out.Header.Set("X-Forwarded-Host", request.In.Host)
			request.Out.Header.Set("X-Forwarded-Proto", externalScheme(request.In))
			// Only the confirmed route determines the application base. Never
			// forward a client-supplied prefix to a root or sibling deployment.
			request.Out.Header.Del("X-Forwarded-Prefix")
			if route.pathBased {
				request.Out.Header.Set("X-Forwarded-Prefix", "/w/"+route.WorkspaceID)
			}
			sanitizeAccessRequest(request.Out, route.pathBased)
			request.Out.Header.Del("X-Opl-Workspace-Id")
			request.Out.Header.Del("X-Opl-Route-Generation")
			if ownerAdmin != nil {
				request.Out.Header.Set(ownerAdminVerifiedHeader, "1")
				if ownerAdmin.ActorID != "" {
					request.Out.Header.Set(ownerAdminActorHeader, ownerAdmin.ActorID)
				}
			}
			publishConsoleFacts(request.Out.Header, route.WorkspaceID, e.Origin.ConsoleURL)
		},
		ModifyResponse: confineAccessResponseCookies,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeAccessRefusal(w, r, accessRefusal{status: http.StatusBadGateway, code: "workspace_application_upstream_failed"})
		},
	}
}

// Resolve maps one request to the confirmed target it must be served from. It is
// the only place that decides which Workspace a request names and which instance
// serves it.
func (e *AccessEntry) Resolve(ctx context.Context, host, requestPath string) (accessRoute, error) {
	workspaceID, applicationLabel, pathBased, refusal := e.resolveIdentity(host, requestPath)
	if refusal != nil {
		return accessRoute{}, refusal
	}
	// The owner's entitlement verdict is asked before any binding or runtime row
	// is read: a Workspace the owner has closed must not resolve a route at all,
	// so it never reaches a destination this process could forward to.
	if e.Entitlement == nil {
		return accessRoute{}, errAccessEntitlementUnavailable
	}
	verdict, err := e.Entitlement.Verdict(ctx, workspaceID)
	if err != nil {
		return accessRoute{}, errAccessEntitlementUnavailable
	}
	switch verdict {
	case EntitlementPermitted:
		// The owner confirmed this Workspace may be served.
	case EntitlementUnverified:
		return accessRoute{}, errAccessEntitlementUnavailable
	case EntitlementClosed:
		return accessRoute{}, errAccessEntitlementClosed
	default:
		// A verdict this build does not name — an empty answer, a misspelling,
		// or a value an owner adds later — is an answer Serve cannot
		// interpret, not permission. Refusing it exactly as a failed read is
		// refused keeps it from passing silently at the one place that can
		// see it.
		return accessRoute{}, errAccessEntitlementUnavailable
	}
	route := accessRoute{WorkspaceID: workspaceID, pathBased: pathBased}
	err = e.DB.QueryRowContext(ctx, `
		SELECT b.route_generation, COALESCE(b.last_confirmed_switch_id,''), COALESCE(b.route_revision,''),
		       COALESCE(b.target_runtime_instance_id,''), COALESCE(b.target_deployment_id,'')
		FROM serve.access_bindings b WHERE b.workspace_id = $1 AND b.delivery_drain_operation_id IS NULL`, workspaceID).
		Scan(&route.RouteGeneration, &route.SwitchID, &route.Revision, &route.RuntimeInstanceID, &route.DeploymentID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return accessRoute{}, errAccessRouteUnconfirmed
	case err != nil:
		return accessRoute{}, err
	}
	if route.SwitchID == "" || route.RuntimeInstanceID == "" || route.DeploymentID == "" {
		return accessRoute{}, errAccessRouteUnconfirmed
	}
	var status string
	err = e.DB.QueryRowContext(ctx, `
		SELECT status, COALESCE(access_upstream_service,''), COALESCE(access_upstream_port,0),
		       COALESCE(deployment_descriptor #>> '{applicationRevision,applicationId}','')
		FROM serve.agent_runtime_instances
		WHERE id=$1 AND workspace_id=$2 AND deployment_id=$3`,
		route.RuntimeInstanceID, workspaceID, route.DeploymentID).
		Scan(&status, &route.upstreamService, &route.upstreamPort, &route.ApplicationID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return accessRoute{}, errAccessTargetNotReady
	case err != nil:
		return accessRoute{}, err
	}
	if status != "ready" || route.upstreamService == "" || route.upstreamPort < 1 || route.upstreamPort > 65535 {
		return accessRoute{}, errAccessTargetNotReady
	}
	if !pathBased {
		expected, ok := applicationOriginLabel(workspaceID, route.ApplicationID)
		if !ok || expected != applicationLabel {
			return accessRoute{}, errAccessApplicationSuperseded
		}
	}
	switch {
	case pathBased:
		route.forwardPath = strings.TrimPrefix(requestPath, "/w/"+workspaceID)
		if route.forwardPath == "" {
			route.forwardPath = "/"
		}
	case requestPath == "":
		route.forwardPath = "/"
	default:
		route.forwardPath = requestPath
	}
	return route, nil
}

// resolveIdentity reads the Workspace and application a request names. A
// per-binding application origin carries both; the retained path entry names
// only the Workspace and therefore serves whatever that Workspace's confirmed
// target is.
func (e *AccessEntry) resolveIdentity(host, requestPath string) (workspaceID, applicationLabel string, pathBased bool, refusal error) {
	if id, label, ok := e.Origin.ParseApplicationEntryHost(host); ok {
		return id, label, false, nil
	}
	if id, ok := retainedWorkspaceIDFromPath(requestPath); ok {
		if !e.Origin.WorkspaceEntryHostMatches(host) {
			return "", "", false, errAccessOriginUnresolved
		}
		return id, "", true, nil
	}
	return "", "", false, errAccessOriginUnresolved
}

// retainedWorkspaceIDFromPath reads the Workspace identity out of the retained
// path entry, scheme://<workspace domain>/w/<workspaceId>/....
func retainedWorkspaceIDFromPath(requestPath string) (string, bool) {
	if !strings.HasPrefix(requestPath, "/w/") {
		return "", false
	}
	rest := strings.TrimPrefix(requestPath, "/w/")
	if index := strings.Index(rest, "/"); index >= 0 {
		rest = rest[:index]
	}
	if !workspacePathIDValid(rest) {
		return "", false
	}
	return rest, true
}

func externalScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func writeAccessRefusal(w http.ResponseWriter, _ *http.Request, refusal accessRefusal) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(refusal.status)
	_, _ = fmt.Fprintf(w, `{"error":%q,"retryable":%t}`, refusal.code, refusal.status == http.StatusServiceUnavailable)
}

// The Console facts Serve states on the request it forwards to the
// application. The application turns them into the links that bring a customer
// back to the Console, so both values are Serve's own facts: the
// installation's declared Console address and the Workspace the confirmed route
// belongs to.
//
// The names are new because X-Opl-Workspace-Id names the caller's own route
// selector, which Serve strips: reusing it would change what an existing
// header means.
const (
	consoleURLHeader         = "X-Opl-Console-Url"
	consoleWorkspaceIDHeader = "X-Opl-Console-Workspace-Id"
)

// publishConsoleFacts states the Console facts on a forwarded request: the
// installation's declared Console address and the Workspace of the confirmed
// route. The Workspace is the confirmed route's own, never the caller's.
//
// A caller's own value for either name is replaced by Serve's, because an
// application that builds a Console link from these headers must not be
// steerable by its caller.
//
// The Console address is stated only when it is an absolute http/https URL.
// The entry checks that here, at the boundary that states it, so an
// installation that declared none — or declared something a customer could not
// open — states no address at all: no relative path, no Workspace domain, no
// guess.
func publishConsoleFacts(header http.Header, workspaceID, address string) {
	header.Del(consoleURLHeader)
	if declared := consoleURL(address); declared != "" {
		header.Set(consoleURLHeader, declared)
	}
	header.Del(consoleWorkspaceIDHeader)
	if workspaceID != "" {
		header.Set(consoleWorkspaceIDHeader, workspaceID)
	}
}

// sanitizeAccessRequest removes platform credentials at the trusted proxy
// boundary. A dedicated application origin keeps application Authorization and
// cookies; the retained shared path cannot safely carry a platform Authorization
// header to the application.
func sanitizeAccessRequest(request *http.Request, pathBased bool) {
	for _, name := range []string{"X-OPL-CSRF", "X-OPL-CSRF-Token"} {
		request.Header.Del(name)
	}
	for name := range request.Header {
		if strings.HasPrefix(strings.ToLower(name), ownerAdminHeaderPrefix) {
			request.Header.Del(name)
		}
	}
	if pathBased {
		request.Header.Del("Authorization")
	}
	remaining := make([]string, 0, len(request.Cookies()))
	for _, cookie := range request.Cookies() {
		// Both platform session namespaces are stripped: Control Plane's legacy
		// opl_session and the Console BFF's own opl_console_session. Leaking either
		// one to a customer application would be worse than the collision this
		// separation fixes.
		if cookie.Name == "opl_session" || cookie.Name == "opl_console_session" || cookie.Name == "opl_ws_active" || strings.HasPrefix(cookie.Name, "opl_ws_session_") {
			continue
		}
		remaining = append(remaining, cookie.Name+"="+cookie.Value)
	}
	if len(remaining) == 0 {
		request.Header.Del("Cookie")
		return
	}
	request.Header.Set("Cookie", strings.Join(remaining, "; "))
}

// confineAccessResponseCookies prevents an application from widening a cookie
// onto sibling bindings or the Console origin.
func confineAccessResponseCookies(response *http.Response) error {
	if len(response.Header.Values("Set-Cookie")) == 0 {
		return nil
	}
	cookies := response.Cookies()
	response.Header.Del("Set-Cookie")
	for _, cookie := range cookies {
		cookie.Domain = ""
		response.Header.Add("Set-Cookie", cookie.String())
	}
	return nil
}
