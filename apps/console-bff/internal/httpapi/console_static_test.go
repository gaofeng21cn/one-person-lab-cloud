package httpapi

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	t.Run("embedded index and assets support ETag 304, gzip HTML, and workspace distinct ETag", func(t *testing.T) {
		t.Setenv("OPL_CONSOLE_DIST_DIR", "")
		htmlFS := fstest.MapFS{
			"index.html":    {Data: []byte("<!doctype html><html><head><title>Cloud · One Person Lab</title></head><body>ok</body></html>")},
			"assets/app.js": {Data: []byte("console.log('embedded');")},
		}
		serveWith := func(host, target, acceptEncoding, ifNoneMatch string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			if host != "" {
				req.Host = host
			}
			if acceptEncoding != "" {
				req.Header.Set("Accept-Encoding", acceptEncoding)
			}
			if ifNoneMatch != "" {
				req.Header.Set("If-None-Match", ifNoneMatch)
			}
			rec := httptest.NewRecorder()
			s.serveConsoleStatic(rec, req, htmlFS)
			return rec
		}

		cloudResp := serveWith("cloud.medopl.com", "/", "gzip", "")
		cloudETag := cloudResp.Header().Get("ETag")
		if cloudResp.Code != http.StatusOK || !strings.HasPrefix(cloudETag, `W/"`) {
			t.Fatalf("cloud initial = (%d, ETag=%q)", cloudResp.Code, cloudETag)
		}
		if cloudResp.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(cloudResp.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("cloud headers = %v", cloudResp.Header())
		}
		cloud304 := serveWith("cloud.medopl.com", "/", "gzip", cloudETag)
		if cloud304.Code != http.StatusNotModified || cloud304.Body.Len() != 0 || cloud304.Header().Get("ETag") != cloudETag {
			t.Fatalf("cloud 304 = (%d, len=%d, ETag=%q)", cloud304.Code, cloud304.Body.Len(), cloud304.Header().Get("ETag"))
		}

		wsResp := serveWith("workspace.medopl.com", "/", "", "")
		wsETag := wsResp.Header().Get("ETag")
		if wsResp.Code != http.StatusOK || !strings.Contains(wsResp.Body.String(), "Workspace · One Person Lab") {
			t.Fatalf("workspace = (%d, %q)", wsResp.Code, wsResp.Body.String())
		}
		if wsETag == "" || wsETag == cloudETag {
			t.Fatalf("expected workspace ETag %q to differ from cloud ETag %q", wsETag, cloudETag)
		}
		ws304 := serveWith("workspace.medopl.com", "/", "", wsETag)
		if ws304.Code != http.StatusNotModified || ws304.Body.Len() != 0 {
			t.Fatalf("workspace 304 = (%d, len=%d)", ws304.Code, ws304.Body.Len())
		}

		assetResp := serveWith("cloud.medopl.com", "/assets/app.js", "gzip", "")
		assetETag := assetResp.Header().Get("ETag")
		if assetResp.Code != http.StatusOK || assetETag == "" || assetResp.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("asset initial = (%d, ETag=%q, enc=%q)", assetResp.Code, assetETag, assetResp.Header().Get("Content-Encoding"))
		}
		asset304 := serveWith("cloud.medopl.com", "/assets/app.js", "gzip", assetETag)
		if asset304.Code != http.StatusNotModified || asset304.Body.Len() != 0 {
			t.Fatalf("asset 304 = (%d, len=%d)", asset304.Code, asset304.Body.Len())
		}
	})
	t.Run("explicit directory cache invalidates when file updates on disk", func(t *testing.T) {
		dir := t.TempDir()
		indexPath := filepath.Join(dir, "index.html")
		if err := os.WriteFile(indexPath, []byte("<!doctype html><html><title>v1</title></html>"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("OPL_CONSOLE_DIST_DIR", dir)
		r1 := serve(http.MethodGet, "/", "")
		etag1 := r1.Header().Get("ETag")
		if r1.Code != http.StatusOK || !strings.Contains(r1.Body.String(), "v1") {
			t.Fatalf("v1 = (%d, %q)", r1.Code, r1.Body.String())
		}
		if err := os.WriteFile(indexPath, []byte("<!doctype html><html><title>v2-updated</title></html>"), 0o644); err != nil {
			t.Fatal(err)
		}
		r2 := serve(http.MethodGet, "/", "")
		etag2 := r2.Header().Get("ETag")
		if r2.Code != http.StatusOK || !strings.Contains(r2.Body.String(), "v2-updated") || etag2 == etag1 {
			t.Fatalf("v2 = (%d, %q, etag1=%q, etag2=%q)", r2.Code, r2.Body.String(), etag1, etag2)
		}
	})
}
