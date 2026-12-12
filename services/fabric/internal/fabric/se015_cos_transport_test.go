package fabric

import (
	"testing"
	"time"
)

func TestSE015TencentServerlessCOSConfiguresBoundedHTTPTransport(t *testing.T) {
	env := map[string]string{
		"TENCENTCLOUD_SECRET_ID":  "akid-test",
		"TENCENTCLOUD_SECRET_KEY": "secret-test",
		"TENCENTCLOUD_TOKEN":      "token-test",
	}
	store, err := NewTencentServerlessCOS("workspaces-1250000000", "na-siliconvalley", func(k string) string {
		return env[k]
	})
	if err != nil || store == nil || store.client == nil {
		t.Fatalf("NewTencentServerlessCOS: store=%v err=%v", store, err)
	}
	inner := newServerlessCOSTransport()
	if inner.TLSHandshakeTimeout != 10*time.Second {
		t.Fatalf("expected 10s TLSHandshakeTimeout, got %v", inner.TLSHandshakeTimeout)
	}
	if inner.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("expected 30s ResponseHeaderTimeout, got %v", inner.ResponseHeaderTimeout)
	}
	if inner.IdleConnTimeout != 90*time.Second {
		t.Fatalf("expected 90s IdleConnTimeout, got %v", inner.IdleConnTimeout)
	}
	if inner.DialContext == nil {
		t.Fatalf("expected explicit DialContext timeout on COS transport")
	}
}
