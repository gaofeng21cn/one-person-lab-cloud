package identity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

func TestParseNotificationEmailMailerFromEnv(t *testing.T) {
	unconf, err := parseNotificationEmailMailerFromEnv(func(string) string { return "" })
	if err != nil || unconf != nil {
		t.Fatalf("empty env = (%+v, %v), want (nil, nil)", unconf, err)
	}

	if _, err := parseNotificationEmailMailerFromEnv(func(k string) string {
		if k == "OPL_NOTIFICATION_EMAIL_SMTP_HOST" {
			return "smtp.example.test"
		}
		return ""
	}); err == nil {
		t.Fatal("expected partial config without OPL_NOTIFICATION_EMAIL_FROM to fail")
	}

	if _, err := parseNotificationEmailMailerFromEnv(func(k string) string {
		switch k {
		case "OPL_NOTIFICATION_EMAIL_SMTP_HOST":
			return "smtp.example.test"
		case "OPL_NOTIFICATION_EMAIL_FROM":
			return "noreply@example.test"
		case "OPL_NOTIFICATION_EMAIL_SMTP_PORT":
			return "not-a-port"
		default:
			return ""
		}
	}); err == nil {
		t.Fatal("expected invalid port to fail")
	}

	mailer, err := parseNotificationEmailMailerFromEnv(func(k string) string {
		switch k {
		case "OPL_NOTIFICATION_EMAIL_SMTP_HOST":
			return "smtp.example.test"
		case "OPL_NOTIFICATION_EMAIL_FROM":
			return "OPL Alerts <alerts@example.test>"
		case "OPL_NOTIFICATION_EMAIL_SMTP_PORT":
			return "465"
		case "OPL_NOTIFICATION_EMAIL_SMTP_USERNAME":
			return "mailer"
		case "OPL_NOTIFICATION_EMAIL_SMTP_PASSWORD":
			return "secret"
		default:
			return ""
		}
	})
	if err != nil || mailer == nil || mailer.port != 465 || mailer.host != "smtp.example.test" {
		t.Fatalf("unexpected mailer config: %+v err=%v", mailer, err)
	}
}

func TestNormalizeNotificationEmailAndPushDeviceValidators(t *testing.T) {
	addr, err := normalizeNotificationEmailAddress("  Alerts.User+ops@Example.COM ")
	if err != nil || addr != "alerts.user+ops@example.com" {
		t.Fatalf("normalize valid email = (%q, %v)", addr, err)
	}
	for _, bad := range []string{"", "notanemail", "a@b", "user@example.com\r\nBcc: evil@example.com", "a b@example.com"} {
		if _, err := normalizeNotificationEmailAddress(bad); err == nil {
			t.Fatalf("expected error for invalid email %q", bad)
		}
	}

	if _, err := validatePushDeviceID("iphone-16_pro.1"); err != nil {
		t.Fatalf("valid device id failed: %v", err)
	}
	if _, err := validatePushDeviceID("bad device/id"); err == nil {
		t.Fatal("expected invalid device id to fail")
	}

	tok, err := validateAPNsToken(strings.Repeat("AB", 32))
	if err != nil || tok != strings.Repeat("ab", 32) {
		t.Fatalf("valid APNs token = (%q, %v)", tok, err)
	}
	if _, err := validateAPNsToken("short"); err == nil {
		t.Fatal("expected short APNs token to fail")
	}

	rawKey := make([]byte, 32)
	for i := range rawKey {
		rawKey[i] = byte(i + 1)
	}
	keyB64URL := base64.RawURLEncoding.EncodeToString(rawKey)
	normalizedKey, err := validateX25519PublicKeyBase64(keyB64URL)
	if err != nil || normalizedKey != base64.StdEncoding.EncodeToString(rawKey) {
		t.Fatalf("normalized X25519 key = (%q, %v)", normalizedKey, err)
	}
	if _, err := validateX25519PublicKeyBase64("not-32-bytes"); err == nil {
		t.Fatal("expected invalid key length to fail")
	}
}

func TestOIDCNotificationEmailClaimsScopeGating(t *testing.T) {
	svc, backend, _ := testOIDCServiceSetup(t)
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)

	meta, err := svc.GetOIDCMetadata(ctx, &api.GetOIDCMetadataRpcRequest{})
	if err != nil {
		t.Fatalf("GetOIDCMetadata failed: %v", err)
	}
	if !slices.Contains(meta.GetClaimsSupported(), "notification_email") ||
		!slices.Contains(meta.GetClaimsSupported(), "notification_email_verified") {
		t.Fatalf("ClaimsSupported missing notification_email claims: %v", meta.GetClaimsSupported())
	}

	backend.PutSubject(MemoryOIDCSubject{
		Profile: OIDCSubjectProfile{
			ActorID:                   1001,
			Email:                     "alice@example.test",
			NotificationEmail:         "alerts+alice@example.test",
			NotificationEmailVerified: true,
			Name:                      "Alice",
			PreferredUsername:         "alice",
		},
		Active:  true,
		Segment: segmentExternalCommercial,
	})
	backend.SetEntitlement(1001, "mailx_web", MemoryOIDCEntitlement{
		Enabled: true,
		Role:    "pro",
		Limits:  map[string]any{"max_accounts": 10},
	})
	backend.PutSession("cookie-user-notif", 1001)

	issueForScope := func(scope string) (*api.ExchangeOIDCCodeResponse, map[string]any, *api.OIDCUserInfoResponse) {
		t.Helper()
		verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-extra-entropy-12345"
		challenge := pkceS256Challenge(verifier)
		sess := "cookie-user-notif"
		authResp, err := svc.AuthorizeOIDCRequest(ctx, &api.AuthorizeOIDCRequestRpcRequest{
			SessionId:           &sess,
			ClientId:            "mailx-web",
			RedirectUri:         "https://mail.example.test/api/v1/auth/oidc/callback",
			ResponseType:        "code",
			Scope:               scope,
			State:               "st-notif",
			Nonce:               "nonce-notif",
			CodeChallenge:       challenge,
			CodeChallengeMethod: "S256",
		})
		if err != nil || !authResp.GetAllowed() {
			t.Fatalf("AuthorizeOIDCRequest(%q) failed: resp=%+v err=%v", scope, authResp, err)
		}
		tokResp, err := svc.ExchangeOIDCCode(ctx, &api.ExchangeOIDCCodeRpcRequest{
			GrantType:    "authorization_code",
			Code:         authResp.GetCode(),
			ClientId:     "mailx-web",
			ClientSecret: "super-secret-mailx-client",
			RedirectUri:  "https://mail.example.test/api/v1/auth/oidc/callback",
			CodeVerifier: verifier,
		})
		if err != nil {
			t.Fatalf("ExchangeOIDCCode(%q) failed: %v", scope, err)
		}
		parts := strings.Split(tokResp.GetIdToken(), ".")
		if len(parts) != 3 {
			t.Fatalf("invalid JWT parts for %q", scope)
		}
		rawClaims, decErr := base64.RawURLEncoding.DecodeString(parts[1])
		if decErr != nil {
			t.Fatalf("decode JWT claims: %v", decErr)
		}
		var claims map[string]any
		if jsonErr := json.Unmarshal(rawClaims, &claims); jsonErr != nil {
			t.Fatalf("unmarshal JWT claims: %v", jsonErr)
		}
		uiResp, uiErr := svc.GetOIDCUserInfo(ctx, &api.GetOIDCUserInfoRpcRequest{AccessToken: tokResp.GetAccessToken()})
		if uiErr != nil {
			t.Fatalf("GetOIDCUserInfo(%q) failed: %v", scope, uiErr)
		}
		return tokResp, claims, uiResp
	}

	// With email scope: notification_email and notification_email_verified are emitted.
	_, emailClaims, emailUI := issueForScope("openid profile email")
	if emailClaims["notification_email"] != "alerts+alice@example.test" || emailClaims["notification_email_verified"] != true {
		t.Fatalf("ID token missing verified notification_email claims: %+v", emailClaims)
	}
	if emailUI.GetNotificationEmail() != "alerts+alice@example.test" || !emailUI.GetNotificationEmailVerified() {
		t.Fatalf("UserInfo missing verified notification_email claims: %+v", emailUI)
	}

	// Without email scope: PII claims including notification_email MUST be omitted.
	_, openidClaims, openidUI := issueForScope("openid")
	if _, exists := openidClaims["notification_email"]; exists {
		t.Fatalf("openid-only ID token leaked notification_email: %+v", openidClaims)
	}
	if _, exists := openidClaims["notification_email_verified"]; exists {
		t.Fatalf("openid-only ID token leaked notification_email_verified: %+v", openidClaims)
	}
	if openidUI.GetNotificationEmail() != "" || openidUI.GetNotificationEmailVerified() {
		t.Fatalf("openid-only UserInfo leaked notification_email: %+v", openidUI)
	}
}
