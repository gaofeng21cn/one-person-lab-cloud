package identity

import (
	"testing"
	"time"
)

func TestParseSessionTTL(t *testing.T) {
	if got := ParseSessionTTL(""); got != defaultPersistentSessionTTL {
		t.Fatalf("empty TTL = %v, want %v", got, defaultPersistentSessionTTL)
	}
	if got := ParseSessionTTL("invalid"); got != defaultPersistentSessionTTL {
		t.Fatalf("invalid TTL = %v, want %v", got, defaultPersistentSessionTTL)
	}
	if got := ParseSessionTTL("5m"); got != minSessionTTL {
		t.Fatalf("below-min TTL = %v, want %v", got, minSessionTTL)
	}
	if got := ParseSessionTTL("5000h"); got != maxSessionTTL {
		t.Fatalf("above-max TTL = %v, want %v", got, maxSessionTTL)
	}
	if got := ParseSessionTTL("240h"); got != 240*time.Hour {
		t.Fatalf("explicit 240h TTL = %v, want 240h", got)
	}
}

func TestParsePasskeyConfigFromEnv(t *testing.T) {
	unconfigured, err := parsePasskeyConfigFromEnv(func(string) string { return "" })
	if err != nil || unconfigured != nil {
		t.Fatalf("unconfigured = (%+v, %v), want (nil, nil)", unconfigured, err)
	}

	derived, err := parsePasskeyConfigFromEnv(func(key string) string {
		if key == "OPL_PUBLIC_URL" {
			return "https://cloud.medopl.com/login"
		}
		return ""
	})
	if err != nil || derived == nil {
		t.Fatalf("derived = (%+v, %v), want valid config", derived, err)
	}
	if derived.RPID != "cloud.medopl.com" {
		t.Fatalf("RPID = %q, want cloud.medopl.com", derived.RPID)
	}
	if derived.RPDisplayName != "OPL Cloud" {
		t.Fatalf("RPDisplayName = %q, want OPL Cloud", derived.RPDisplayName)
	}
	if len(derived.RPOrigins) != 1 || derived.RPOrigins[0] != "https://cloud.medopl.com" {
		t.Fatalf("RPOrigins = %v, want [https://cloud.medopl.com]", derived.RPOrigins)
	}
	if derived.AuthenticatorSelection.AuthenticatorAttachment != "" {
		t.Fatalf("AuthenticatorAttachment = %q, want empty so both platform & roaming passkeys work", derived.AuthenticatorSelection.AuthenticatorAttachment)
	}

	overridden, err := parsePasskeyConfigFromEnv(func(key string) string {
		switch key {
		case "OPL_PUBLIC_URL":
			return "https://cloud.medopl.com"
		case "OPL_WEBAUTHN_RP_ID":
			return "medopl.com"
		case "OPL_WEBAUTHN_RP_ORIGINS":
			return "https://cloud.medopl.com, https://admin.medopl.com"
		case "OPL_WEBAUTHN_RP_DISPLAY_NAME":
			return "MedOPL Cloud"
		default:
			return ""
		}
	})
	if err != nil || overridden == nil {
		t.Fatalf("overridden = (%+v, %v)", overridden, err)
	}
	if overridden.RPID != "medopl.com" || overridden.RPDisplayName != "MedOPL Cloud" || len(overridden.RPOrigins) != 2 {
		t.Fatalf("unexpected override config: %+v", overridden)
	}

	if _, err := parsePasskeyConfigFromEnv(func(key string) string {
		if key == "OPL_PUBLIC_URL" {
			return "not-a-url"
		}
		return ""
	}); err == nil {
		t.Fatal("expected invalid OPL_PUBLIC_URL to fail")
	}
}

func TestConfigurePasskeysFromEnvIPAndLocalhost(t *testing.T) {
	for _, rawURL := range []string{"https://127.0.0.1:8189", "https://[::1]:8189"} {
		svc := &Service{}
		err := svc.ConfigurePasskeysFromEnv(func(key string) string {
			if key == "OPL_PUBLIC_URL" {
				return rawURL
			}
			return ""
		})
		if err != nil {
			t.Fatalf("ConfigurePasskeysFromEnv(%s) unexpected error: %v", rawURL, err)
		}
		if svc.webauthn != nil || svc.webauthnRPID != "" {
			t.Fatalf("ConfigurePasskeysFromEnv(%s) expected unconfigured passkeys, got rpid=%q", rawURL, svc.webauthnRPID)
		}
	}

	explicitErr := (&Service{}).ConfigurePasskeysFromEnv(func(key string) string {
		switch key {
		case "OPL_PUBLIC_URL":
			return "https://127.0.0.1:8189"
		case "OPL_WEBAUTHN_RP_ID":
			return "127.0.0.1"
		default:
			return ""
		}
	})
	if explicitErr == nil {
		t.Fatal("expected explicit IP OPL_WEBAUTHN_RP_ID to fail")
	}

	localhostSvc := &Service{}
	if err := localhostSvc.ConfigurePasskeysFromEnv(func(key string) string {
		if key == "OPL_PUBLIC_URL" {
			return "http://localhost:8080"
		}
		return ""
	}); err != nil {
		t.Fatalf("ConfigurePasskeysFromEnv(localhost) unexpected error: %v", err)
	}
	if localhostSvc.webauthn == nil || localhostSvc.webauthnRPID != "localhost" {
		t.Fatalf("ConfigurePasskeysFromEnv(localhost) = (configured=%v, rpid=%q), want (true, localhost)", localhostSvc.webauthn != nil, localhostSvc.webauthnRPID)
	}
}

func TestActorWebAuthnHandleRoundTrip(t *testing.T) {
	raw := actorWebAuthnHandle("101")
	actor, ok := parseActorWebAuthnHandle(raw)
	if !ok || actor != "101" {
		t.Fatalf("parseActorWebAuthnHandle = (%q, %v), want (101, true)", actor, ok)
	}
	if _, ok := parseActorWebAuthnHandle([]byte("foreign:101")); ok {
		t.Fatal("expected foreign prefix to be rejected")
	}
	if _, ok := parseActorWebAuthnHandle([]byte("opl-actor: ")); ok {
		t.Fatal("expected blank actor id to be rejected")
	}
}
