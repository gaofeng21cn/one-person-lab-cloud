package delivery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testOwnerAdminVerifier(t *testing.T) *HMACOwnerAdminVerifier {
	t.Helper()
	secret := []byte("0123456789abcdef0123456789abcdef")
	v, err := NewHMACOwnerAdminVerifier(secret, 60*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOwnerAdminVerifierBoundsAndReplayProtection(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	if _, err := NewHMACOwnerAdminVerifier([]byte("too-short"), 60*time.Second); err == nil {
		t.Fatal("accepted weak HMAC secret")
	}
	if _, err := NewHMACOwnerAdminVerifier([]byte("0123456789abcdef0123456789abcdef"), 61*time.Second); err == nil {
		t.Fatal("accepted maxTTL > 60s")
	}
	v := testOwnerAdminVerifier(t)
	ticket, _, err := v.IssueTicket("ws-alpha", "owner-1", 45*time.Second, now)
	if err != nil {
		t.Fatal(err)
	}
	// Wrong workspace must fail closed.
	if _, err := v.VerifyOwnerAdminTicket(context.Background(), "ws-beta", ticket, now); err == nil {
		t.Fatal("accepted ticket for different workspace")
	}
	// Valid first use succeeds.
	claims, err := v.VerifyOwnerAdminTicket(context.Background(), "ws-alpha", ticket, now)
	if err != nil || claims.WorkspaceID != "ws-alpha" || claims.ActorID != "owner-1" {
		t.Fatalf("valid ticket failed: claims=%+v err=%v", claims, err)
	}
	// Replay must fail closed.
	if _, err := v.VerifyOwnerAdminTicket(context.Background(), "ws-alpha", ticket, now); err == nil {
		t.Fatal("accepted replayed single-use nonce ticket")
	}
	// Expired ticket fails closed.
	expiredTicket, _, err := v.IssueTicket("ws-alpha", "owner-1", 30*time.Second, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.VerifyOwnerAdminTicket(context.Background(), "ws-alpha", expiredTicket, now.Add(30*time.Second)); err == nil {
		t.Fatal("accepted expired ticket")
	}
}

func TestAccessEntryStripsForgedOwnerAdminHeadersAndPlatformCookies(t *testing.T) {
	origin := RouteOrigin{
		Scheme:            "https",
		WorkspaceDomain:   "workspace.example",
		ApplicationDomain: "apps.example",
		ConsoleURL:        "https://console.example",
	}
	entry := &AccessEntry{Origin: origin}
	transport := &consoleFactsTransport{}
	entry.Transport = transport

	req, err := http.NewRequest(http.MethodGet, "https://app-main.example/api/chat?owner_admin_ticket=leaked&q=hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "app-main.example"
	req.Header.Set("X-Opl-Owner-Admin-Verified", "1")
	req.Header.Set("X-Opl-Owner-Admin-Actor", "forged-root")
	req.Header.Set("X-Opl-Owner-Admin-Ticket", "forged-ticket")
	req.AddCookie(&http.Cookie{Name: "opl_console_session", Value: "platform-cookie"})
	req.AddCookie(&http.Cookie{Name: "opl_session", Value: "legacy-platform-cookie"})
	req.AddCookie(&http.Cookie{Name: "opl_ws_session_abc", Value: "ws-cookie"})
	req.AddCookie(&http.Cookie{Name: "app_session", Value: "tenant-session"})

	rec := httptest.NewRecorder()
	entry.accessProxyWithOwnerAdmin(confirmedRoute(), nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	got := transport.forwarded
	if got == nil {
		t.Fatal("request was not forwarded")
	}
	for name := range got.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-opl-owner-admin-") {
			t.Fatalf("forged owner-admin header leaked: %s=%v", name, got.Header.Values(name))
		}
	}
	if strings.Contains(got.URL.RawQuery, "owner_admin_ticket") {
		t.Fatalf("raw ticket query leaked: %s", got.URL.RawQuery)
	}
	if got.URL.Query().Get("q") != "hello" {
		t.Fatalf("unrelated query param lost: %s", got.URL.RawQuery)
	}
	cookie := got.Header.Get("Cookie")
	if !strings.Contains(cookie, "app_session=tenant-session") ||
		strings.Contains(cookie, "opl_console_session") ||
		strings.Contains(cookie, "opl_session") ||
		strings.Contains(cookie, "opl_ws_session_") {
		t.Fatalf("unexpected cookies forwarded: %q", cookie)
	}
}

func TestAccessEntryOwnerAdminPathDetectionAndVerifiedInjection(t *testing.T) {
	for _, p := range []string{"/_owner_admin", "/_owner_admin/", "/_owner_admin/users", "/foo/../_owner_admin/invites", "/_OWNER_ADMIN/usage"} {
		if !isOwnerAdminPath(p) {
			t.Fatalf("expected %q to match /_owner_admin boundary", p)
		}
	}
	for _, p := range []string{"/", "/api/chat", "/_owner_admin_other", "/api/_owner_admin"} {
		if isOwnerAdminPath(p) {
			t.Fatalf("unexpected /_owner_admin match for %q", p)
		}
	}

	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	v := testOwnerAdminVerifier(t)
	ticket, claims, err := v.IssueTicket("ws-route", "owner-42", 30*time.Second, now)
	if err != nil {
		t.Fatal(err)
	}
	origin := RouteOrigin{
		Scheme:            "https",
		WorkspaceDomain:   "workspace.example",
		ApplicationDomain: "apps.example",
		ConsoleURL:        "https://console.example",
	}
	entry := &AccessEntry{Origin: origin, OwnerAdmin: v}
	transport := &consoleFactsTransport{}
	entry.Transport = transport

	route := confirmedRoute()
	route.forwardPath = "/_owner_admin/users"
	req, err := http.NewRequest(http.MethodGet, "https://app-main.example/_owner_admin/users?owner_admin_ticket="+ticket+"&tab=active", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "app-main.example"
	req.Header.Set("X-Opl-Owner-Admin-Actor", "forged")
	req.AddCookie(&http.Cookie{Name: "opl_console_session", Value: "platform-session"})

	gotClaims, err := entry.OwnerAdmin.VerifyOwnerAdminTicket(req.Context(), route.WorkspaceID, ticket, now)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	entry.accessProxyWithOwnerAdmin(route, &gotClaims).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || transport.forwarded == nil {
		t.Fatalf("verified proxy failed: code=%d", rec.Code)
	}
	fwd := transport.forwarded
	if fwd.Header.Get("X-Opl-Owner-Admin-Verified") != "1" {
		t.Fatalf("missing X-Opl-Owner-Admin-Verified: 1")
	}
	if fwd.Header.Get("X-Opl-Owner-Admin-Actor") != claims.ActorID {
		t.Fatalf("actor=%q want %q", fwd.Header.Get("X-Opl-Owner-Admin-Actor"), claims.ActorID)
	}
	if strings.Contains(fwd.URL.RawQuery, "owner_admin_ticket") || fwd.URL.Query().Get("tab") != "active" {
		t.Fatalf("raw query not sanitized properly: %s", fwd.URL.RawQuery)
	}
	if strings.Contains(fwd.Header.Get("Cookie"), "opl_console_session") {
		t.Fatalf("platform CloudIdentity cookie leaked to /_owner_admin container")
	}
}
