package httpapi

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestConsoleStaticHosting(t *testing.T) {
	dist := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dist, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("<!doctype html><html><body>console-bff-spa</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "assets", "app.js"), []byte("console.log('ok');"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "favicon.ico"), []byte("icon"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPL_CONSOLE_DIST_DIR", dist)

	handler := NewServer(nil, nil).Handler()

	t.Run("serves immutable gzipped assets", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "public,max-age=31536000,immutable" {
			t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
		}
		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", rec.Header().Get("Content-Encoding"))
		}
		reader, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		body, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "console.log('ok');" {
			t.Fatalf("body = %q", string(body))
		}
	})

	t.Run("serves root static file", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/favicon.ico", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "icon" {
			t.Fatalf("got (%d, %q)", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "public,max-age=86400" {
			t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
		}
	})

	t.Run("falls back SPA routes to index.html", func(t *testing.T) {
		for _, target := range []string{"/", "/workspaces/ws-123", "/operator/accounts"} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
				t.Fatalf("%s: status=%d cache=%q", target, rec.Code, rec.Header().Get("Cache-Control"))
			}
			if rec.Body.String() != "<!doctype html><html><body>console-bff-spa</body></html>" {
				t.Fatalf("%s: body=%q", target, rec.Body.String())
			}
		}
	})

	t.Run("rejects path traversal and missing files", func(t *testing.T) {
		for _, target := range []string{"/assets/../index.html", "/../etc/passwd", "/missing.js"} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s: status=%d, want 404", target, rec.Code)
			}
		}
	})

	t.Run("never serves HTML fallback for unknown api or internal paths", func(t *testing.T) {
		for _, target := range []string{"/api", "/api/missing", "/api/v2/missing", "/internal", "/internal/missing"} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s: status=%d, want 404", target, rec.Code)
			}
		}
	})

	t.Run("rejects non-GET/HEAD requests to root", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/workspaces", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d, want 404", rec.Code)
		}
	})
}

func TestConsoleStaticEmbeddedHosting(t *testing.T) {
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("explicit console"), 0o644); err != nil {
		t.Fatal(err)
	}
	builtIn := fstest.MapFS{
		"index.html":    {Data: []byte("embedded console")},
		"assets/app.js": {Data: []byte("embedded script")},
	}
	s := NewServer(nil, nil)
	serve := func(method, path, encoding string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Accept-Encoding", encoding)
		response := httptest.NewRecorder()
		s.serveConsoleStatic(response, request, builtIn)
		return response
	}

	t.Run("valid explicit directory wins", func(t *testing.T) {
		t.Setenv("OPL_CONSOLE_DIST_DIR", dist)
		response := serve(http.MethodGet, "/operator/accounts", "")
		if response.Code != http.StatusOK || response.Body.String() != "explicit console" {
			t.Fatalf("explicit index response = (%d, %q)", response.Code, response.Body)
		}
	})
	t.Run("missing explicit directory falls back to embedded SPA", func(t *testing.T) {
		t.Setenv("OPL_CONSOLE_DIST_DIR", filepath.Join(dist, "missing"))
		response := serve(http.MethodGet, "/operator/accounts", "")
		if response.Code != http.StatusOK || response.Body.String() != "embedded console" || response.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("embedded index response = (%d, %q, %v)", response.Code, response.Body, response.Header())
		}
	})
	t.Run("assets preserve compression and caching", func(t *testing.T) {
		t.Setenv("OPL_CONSOLE_DIST_DIR", "")
		response := serve(http.MethodGet, "/assets/app.js", "gzip")
		if response.Code != http.StatusOK || response.Header().Get("Content-Encoding") != "gzip" ||
			response.Header().Get("Vary") != "Accept-Encoding" ||
			response.Header().Get("Cache-Control") != "public,max-age=31536000,immutable" {
			t.Fatalf("embedded asset response = (%d, %v)", response.Code, response.Header())
		}
		reader, err := gzip.NewReader(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		body, err := io.ReadAll(reader)
		if err != nil || string(body) != "embedded script" {
			t.Fatalf("embedded asset body = (%q, %v)", body, err)
		}
		response = serve(http.MethodHead, "/assets/app.js", "gzip;q=0")
		if response.Code != http.StatusOK || response.Body.Len() != 0 || response.Header().Get("Content-Encoding") != "" {
			t.Fatalf("embedded HEAD response = (%d, %q, %v)", response.Code, response.Body, response.Header())
		}
	})
	t.Run("missing assets and API paths return 404", func(t *testing.T) {
		t.Setenv("OPL_CONSOLE_DIST_DIR", "")
		for _, path := range []string{"/assets/missing.js", "/assets/../index.html", "/api/v2/missing"} {
			if response := serve(http.MethodGet, path, ""); response.Code != http.StatusNotFound {
				t.Errorf("%s: got %d, want 404", path, response.Code)
			}
		}
	})
}
