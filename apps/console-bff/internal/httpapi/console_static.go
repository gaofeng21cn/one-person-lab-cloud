package httpapi

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"opl-cloud/apps/console-bff/internal/webdist"
)

const (
	maxConsoleStaticCacheEntries   = 256
	maxConsoleStaticCacheFileBytes = 8 << 20
)

type consoleStaticCacheKey struct {
	source   string
	rel      string
	hostKind string
}

type consoleStaticEntry struct {
	raw     []byte
	gzipped []byte
	etag    string
	modTime time.Time
	size    int64
}

type consoleStaticCache struct {
	mu      sync.RWMutex
	entries map[consoleStaticCacheKey]consoleStaticEntry
}

func (c *consoleStaticCache) get(key consoleStaticCacheKey) (consoleStaticEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry, ok := c.entries[key]
	return entry, ok
}

func (c *consoleStaticCache) put(key consoleStaticCacheKey, entry consoleStaticEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[consoleStaticCacheKey]consoleStaticEntry)
	} else if _, exists := c.entries[key]; !exists && len(c.entries) >= maxConsoleStaticCacheEntries {
		clear(c.entries)
	}
	c.entries[key] = entry
}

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
	dist, sourceKey := s.consoleStaticSource(builtIn)
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		rel := strings.TrimPrefix(r.URL.Path, "/assets/")
		if !filepath.IsLocal(rel) || !s.serveConsoleStaticFile(w, r, dist, sourceKey, filepath.Join("assets", rel), "public,max-age=31536000,immutable") {
			http.NotFound(w, r)
		}
		return
	}
	if filepath.Ext(r.URL.Path) != "" {
		rel := strings.TrimPrefix(r.URL.Path, "/")
		if !filepath.IsLocal(rel) || !s.serveConsoleStaticFile(w, r, dist, sourceKey, rel, "public,max-age=86400") {
			http.NotFound(w, r)
		}
		return
	}
	if s.serveConsoleIndexHTML(w, r, dist, sourceKey) {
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

func (s *Server) serveConsoleIndexHTML(w http.ResponseWriter, r *http.Request, dist fs.FS, sourceKey string) bool {
	hostKind := ""
	if isWorkspaceRequestHost(r.Host) {
		hostKind = "workspace"
	}
	return s.serveConsoleStaticVariant(w, r, dist, sourceKey, "index.html", hostKind, "no-cache")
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

func (s *Server) consoleStaticSource(embedded fs.FS) (fs.FS, string) {
	explicit := strings.TrimSpace(s.env("OPL_CONSOLE_DIST_DIR"))
	if explicit != "" {
		if info, err := os.Stat(filepath.Join(explicit, "index.html")); err == nil && info.Mode().IsRegular() {
			return os.DirFS(explicit), "dir:" + explicit
		}
	}
	if embedded != nil {
		if info, err := fs.Stat(embedded, "index.html"); err == nil && info.Mode().IsRegular() {
			return embedded, "embedded"
		}
	}
	for _, dir := range []string{"/app/dist", "dist", "../../dist", "../../../../dist"} {
		if info, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && info.Mode().IsRegular() {
			return os.DirFS(dir), "dir:" + dir
		}
	}
	return nil, ""
}

func (s *Server) serveConsoleStaticFile(w http.ResponseWriter, r *http.Request, dist fs.FS, sourceKey, rel, cacheControl string) bool {
	return s.serveConsoleStaticVariant(w, r, dist, sourceKey, rel, "", cacheControl)
}

func (s *Server) serveConsoleStaticVariant(w http.ResponseWriter, r *http.Request, dist fs.FS, sourceKey, rel, hostKind, cacheControl string) bool {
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

	if info.Size() > maxConsoleStaticCacheFileBytes && hostKind == "" {
		return serveUnbufferedConsoleStatic(w, r, opened, info, rel, cacheControl)
	}

	key := consoleStaticCacheKey{source: sourceKey, rel: rel, hostKind: hostKind}
	entry, ok := s.staticCache.get(key)
	if !ok || !info.ModTime().Equal(entry.modTime) || info.Size() != entry.size {
		raw, err := io.ReadAll(opened)
		if err != nil {
			return false
		}
		if hostKind == "workspace" && rel == "index.html" {
			raw = []byte(strings.ReplaceAll(string(raw), "Cloud · One Person Lab", "Workspace · One Person Lab"))
		}
		sum := sha256.Sum256(raw)
		entry = consoleStaticEntry{
			raw:     raw,
			etag:    fmt.Sprintf("W/\"%x\"", sum[:8]),
			modTime: info.ModTime(),
			size:    info.Size(),
		}
		if compressibleConsoleStaticAsset(rel) {
			var compressed bytes.Buffer
			zipper := gzip.NewWriter(&compressed)
			if _, err := zipper.Write(raw); err != nil {
				_ = zipper.Close()
				http.Error(w, "static asset compression failed", http.StatusInternalServerError)
				return true
			}
			if err := zipper.Close(); err != nil {
				http.Error(w, "static asset compression failed", http.StatusInternalServerError)
				return true
			}
			entry.gzipped = compressed.Bytes()
		}
		if len(raw) <= maxConsoleStaticCacheFileBytes {
			s.staticCache.put(key, entry)
		}
	}

	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", entry.etag)
	if contentType := consoleStaticContentType(rel); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if len(entry.gzipped) > 0 {
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Header.Get("Range") == "" && acceptsConsoleStaticGzip(r.Header.Get("Accept-Encoding")) {
			w.Header().Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, info.Name(), entry.modTime, bytes.NewReader(entry.gzipped))
			return true
		}
	}
	http.ServeContent(w, r, info.Name(), entry.modTime, bytes.NewReader(entry.raw))
	return true
}

func serveUnbufferedConsoleStatic(w http.ResponseWriter, r *http.Request, opened fs.File, info fs.FileInfo, rel, cacheControl string) bool {
	file, seekable := opened.(io.ReadSeeker)
	if !seekable {
		data, err := io.ReadAll(opened)
		if err != nil {
			return false
		}
		file = bytes.NewReader(data)
	}
	w.Header().Set("Cache-Control", cacheControl)
	if contentType := consoleStaticContentType(rel); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	return true
}

func consoleStaticContentType(rel string) string {
	ext := strings.ToLower(filepath.Ext(rel))
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	case ".webmanifest":
		return "application/manifest+json; charset=utf-8"
	default:
		return mime.TypeByExtension(ext)
	}
}

func compressibleConsoleStaticAsset(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".css", ".js", ".json", ".map", ".mjs", ".svg", ".txt", ".webmanifest", ".xml":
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
