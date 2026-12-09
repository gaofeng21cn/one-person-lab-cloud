package httpapi

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"opl-cloud/apps/console-bff/internal/webdist"
)

// handleConsoleStatic serves the compiled Console SPA bundle for the cloud
// identity so Console BFF no longer depends on the retained Control Plane for
// static assets or browser root requests.
func (s *Server) handleConsoleStatic(w http.ResponseWriter, r *http.Request) {
	s.serveConsoleStatic(w, r, webdist.EmbeddedFS())
}

func (s *Server) serveConsoleStatic(w http.ResponseWriter, r *http.Request, builtIn fs.FS) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	if isRejectedAPIOrInternalPath(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	dist := s.consoleStaticSource(builtIn)
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		rel := strings.TrimPrefix(r.URL.Path, "/assets/")
		if !filepath.IsLocal(rel) || !serveConsoleStaticFile(w, r, dist, filepath.Join("assets", rel), "public,max-age=31536000,immutable") {
			http.NotFound(w, r)
		}
		return
	}
	if filepath.Ext(r.URL.Path) != "" {
		rel := strings.TrimPrefix(r.URL.Path, "/")
		if !filepath.IsLocal(rel) || !serveConsoleStaticFile(w, r, dist, rel, "public,max-age=86400") {
			http.NotFound(w, r)
		}
		return
	}
	if serveConsoleIndexHTML(w, r, dist) {
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	title := "Cloud · One Person Lab"
	if isWorkspaceRequestHost(r.Host) {
		title = "Workspace · One Person Lab"
	}
	fallback := []byte(`<!doctype html><html><head><title>` + title + `</title></head><body><div id="root"></div></body></html>`)
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(fallback))
}

func isWorkspaceRequestHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.HasPrefix(h, "workspace.")
}

func serveConsoleIndexHTML(w http.ResponseWriter, r *http.Request, dist fs.FS) bool {
	if !isWorkspaceRequestHost(r.Host) {
		return serveConsoleStaticFile(w, r, dist, "index.html", "no-cache")
	}
	if dist == nil || !fs.ValidPath("index.html") {
		return false
	}
	opened, err := dist.Open("index.html")
	if err != nil {
		return false
	}
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	raw, err := io.ReadAll(opened)
	if err != nil {
		return false
	}
	rewritten := strings.ReplaceAll(string(raw), "Cloud · One Person Lab", "Workspace · One Person Lab")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, info.Name(), info.ModTime(), strings.NewReader(rewritten))
	return true
}

func isRejectedAPIOrInternalPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/") ||
		path == "/internal" || strings.HasPrefix(path, "/internal/") ||
		path == "/.well-known" || strings.HasPrefix(path, "/.well-known/") ||
		path == "/oauth2" || strings.HasPrefix(path, "/oauth2/")
}

func containsDotDotSegment(rawPath string) bool {
	for _, segment := range strings.Split(rawPath, "/") {
		if segment == ".." || strings.EqualFold(segment, "%2e%2e") {
			return true
		}
	}
	return false
}

func (s *Server) consoleStaticSource(embedded fs.FS) fs.FS {
	explicit := strings.TrimSpace(s.env("OPL_CONSOLE_DIST_DIR"))
	if explicit != "" {
		if info, err := os.Stat(filepath.Join(explicit, "index.html")); err == nil && info.Mode().IsRegular() {
			return os.DirFS(explicit)
		}
	}
	if embedded != nil {
		if info, err := fs.Stat(embedded, "index.html"); err == nil && info.Mode().IsRegular() {
			return embedded
		}
	}
	for _, dir := range []string{"/app/dist", "dist", "../../dist", "../../../../dist"} {
		if info, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && info.Mode().IsRegular() {
			return os.DirFS(dir)
		}
	}
	return nil
}

func serveConsoleStaticFile(w http.ResponseWriter, r *http.Request, dist fs.FS, rel string, cacheControl string) bool {
	rel = filepath.ToSlash(rel)
	if dist == nil || !fs.ValidPath(rel) {
		return false
	}
	opened, err := dist.Open(rel)
	if err != nil {
		return false
	}
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, seekable := opened.(io.ReadSeeker)
	if !seekable {
		data, err := io.ReadAll(opened)
		if err != nil {
			return false
		}
		file = bytes.NewReader(data)
	}
	w.Header().Set("Cache-Control", cacheControl)
	contentType := mime.TypeByExtension(filepath.Ext(rel))
	if contentType == "" && strings.EqualFold(filepath.Ext(rel), ".webmanifest") {
		contentType = "application/manifest+json; charset=utf-8"
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if !compressibleConsoleStaticAsset(rel) {
		http.ServeContent(w, r, info.Name(), info.ModTime(), file)
		return true
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if r.Header.Get("Range") != "" || !acceptsConsoleStaticGzip(r.Header.Get("Accept-Encoding")) {
		http.ServeContent(w, r, info.Name(), info.ModTime(), file)
		return true
	}
	var compressed bytes.Buffer
	zipper := gzip.NewWriter(&compressed)
	if _, err := io.Copy(zipper, file); err != nil {
		_ = zipper.Close()
		http.Error(w, "static asset read failed", http.StatusInternalServerError)
		return true
	}
	if err := zipper.Close(); err != nil {
		http.Error(w, "static asset compression failed", http.StatusInternalServerError)
		return true
	}
	w.Header().Set("Content-Encoding", "gzip")
	http.ServeContent(w, r, info.Name(), info.ModTime(), bytes.NewReader(compressed.Bytes()))
	return true
}

func compressibleConsoleStaticAsset(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".css", ".js", ".json", ".map", ".mjs", ".svg", ".txt", ".webmanifest", ".xml":
		return true
	default:
		return false
	}
}

func acceptsConsoleStaticGzip(value string) bool {
	for _, item := range strings.Split(value, ",") {
		parts := strings.Split(item, ";")
		if !strings.EqualFold(strings.TrimSpace(parts[0]), "gzip") {
			continue
		}
		for _, part := range parts[1:] {
			name, raw, ok := strings.Cut(part, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(name), "q") {
				continue
			}
			quality, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
			return err == nil && quality > 0
		}
		return true
	}
	return false
}
