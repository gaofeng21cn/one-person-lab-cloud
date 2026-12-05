package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	softwarePackagesEnv         = "OPL_SOFTWARE_PACKAGES_JSON"
	softwareCatalogURLEnv       = "OPL_SOFTWARE_CATALOG_URL"
	softwareRegistryUsernameEnv = "OPL_SOFTWARE_REGISTRY_USERNAME"
	softwareRegistryTokenEnv    = "OPL_SOFTWARE_REGISTRY_TOKEN"
	softwareCacheRootEnv        = "OPL_SOFTWARE_CACHE_ROOT"

	defaultOfficialSoftwareCatalogURL = "https://raw.githubusercontent.com/gaofeng21cn/opl-catalog/main/catalog-index.json"
	softwareDefaultRegistryHost       = "ghcr.io"
	softwareMaxCatalogBytes           = 256 << 10
	softwareMaxRemoteCatalogBytes     = 16 << 20
	softwareMaxPayloadBytes           = 256 << 10
	softwareMaxBlobBytes              = 2 << 30
	softwareMaxChallengeBytes         = 64 << 10
	defaultSoftwareCatalogTTL         = 5 * time.Minute
	softwareCatalogFetchTimeout       = 15 * time.Second
)

var (
	softwarePackageIDPattern         = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	softwareSHA256Pattern            = regexp.MustCompile(`^[a-f0-9]{64}$`)
	softwarePayloadManifestRefRegexp = regexp.MustCompile(`^payloads/[a-z0-9][a-z0-9._-]*\.json$`)
	bearerParamPattern               = regexp.MustCompile(`([a-zA-Z0-9_]+)="([^"]*)"`)

	errSoftwareCatalogInvalid     = errors.New("software package catalog configuration is invalid")
	errSoftwareCacheUnconfigured  = errors.New("software cache directory is not configured")
	errSoftwareUpstreamFailed     = errors.New("software registry upstream request failed")
	errSoftwareDigestMismatch     = errors.New("software archive digest verification failed")
	errSoftwareSourceUnconfigured = errors.New("software package download source is not configured")
)

type softwareCatalogEntry struct {
	PackageID    string
	DisplayName  string
	Summary      string
	Version      string
	SHA256       string
	SizeBytes    int64
	Filename     string
	RegistryHost string
	Repository   string
	BlobDigest   string
	BlobURL      string
}

type rawSoftwareCatalogEntry struct {
	PackageID    string `json:"packageId"`
	DisplayName  string `json:"displayName"`
	Summary      string `json:"summary"`
	Version      string `json:"version"`
	SHA256       string `json:"sha256"`
	SizeBytes    int64  `json:"sizeBytes"`
	Filename     string `json:"filename"`
	RegistryHost string `json:"registryHost"`
	Repository   string `json:"repository"`
	BlobDigest   string `json:"blobDigest"`
	BlobURL      string `json:"blobUrl"`
}

func (e softwareCatalogEntry) publicMetadata() map[string]any {
	return map[string]any{
		"packageId":   e.PackageID,
		"displayName": e.DisplayName,
		"summary":     e.Summary,
		"version":     e.Version,
		"sha256":      e.SHA256,
		"sizeBytes":   e.SizeBytes,
		"filename":    e.Filename,
	}
}

type softwareBlobStore struct {
	mu             sync.Mutex
	flights        map[string]*softwareFetchFlight
	catalogMu      sync.Mutex
	catalogCache   map[string]cachedRemoteSoftwareCatalog
	catalogFlights map[string]*softwareCatalogFlight
}

type cachedRemoteSoftwareCatalog struct {
	entries   []softwareCatalogEntry
	fetchedAt time.Time
}

type softwareCatalogFlight struct {
	done    chan struct{}
	entries []softwareCatalogEntry
	err     error
}

type softwareFetchFlight struct {
	done chan struct{}
	path string
	err  error
}

func validSoftwarePackageID(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw || !softwarePackageIDPattern.MatchString(trimmed) {
		return "", false
	}
	return trimmed, true
}

func sanitizeSoftwareFilename(raw, packageID, version string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" {
		safeVer := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
				return r
			default:
				return '-'
			}
		}, version)
		safeVer = strings.Trim(safeVer, ".-_")
		if safeVer == "" {
			safeVer = "release"
		}
		name = packageID + "-" + safeVer + ".tar.gz"
	}
	if len(name) > 128 || strings.ContainsAny(name, `/\"`+"\r\n\t") || strings.Contains(name, "..") || name != filepath.Base(name) {
		return "", false
	}
	return name, true
}

func (s *Server) allowInsecureSoftwareTestURL(parsed *url.URL) bool {
	if parsed == nil {
		return false
	}
	if parsed.Scheme == "https" {
		return true
	}
	return s != nil && s.softwareHTTPClient != nil && parsed.Scheme == "http"
}

func (s *Server) resolveSoftwareCatalogURL() string {
	raw := strings.TrimSpace(s.env(softwareCatalogURLEnv))
	switch strings.ToLower(raw) {
	case "off", "none", "disabled", "false":
		return ""
	}
	if raw != "" {
		return raw
	}
	return strings.TrimSpace(s.defaultSoftwareCatalogURL)
}

func (s *Server) remoteSoftwareCatalogTTL() time.Duration {
	if s != nil && s.softwareCatalogTTL > 0 {
		return s.softwareCatalogTTL
	}
	return defaultSoftwareCatalogTTL
}

func (s *Server) parseStaticSoftwareCatalog() (hasStatic bool, entries []softwareCatalogEntry, err error) {
	raw := strings.TrimSpace(s.env(softwarePackagesEnv))
	if raw == "" {
		return false, nil, nil
	}
	if len(raw) > softwareMaxCatalogBytes {
		return true, nil, errSoftwareCatalogInvalid
	}

	var items []rawSoftwareCatalogEntry
	if strings.HasPrefix(raw, "[") {
		if decodeErr := json.Unmarshal([]byte(raw), &items); decodeErr != nil {
			return true, nil, errSoftwareCatalogInvalid
		}
	} else {
		var envelope struct {
			Packages []rawSoftwareCatalogEntry `json:"packages"`
		}
		if decodeErr := json.Unmarshal([]byte(raw), &envelope); decodeErr != nil || envelope.Packages == nil {
			return true, nil, errSoftwareCatalogInvalid
		}
		items = envelope.Packages
	}

	seen := make(map[string]struct{}, len(items))
	out := make([]softwareCatalogEntry, 0, len(items))
	for _, item := range items {
		packageID, ok := validSoftwarePackageID(item.PackageID)
		if !ok {
			return true, nil, errSoftwareCatalogInvalid
		}
		if _, dup := seen[packageID]; dup {
			return true, nil, errSoftwareCatalogInvalid
		}
		seen[packageID] = struct{}{}

		version := strings.TrimSpace(item.Version)
		sha := strings.ToLower(strings.TrimSpace(item.SHA256))
		if version == "" || !softwareSHA256Pattern.MatchString(sha) || item.SizeBytes < 0 {
			return true, nil, errSoftwareCatalogInvalid
		}
		filename, ok := sanitizeSoftwareFilename(item.Filename, packageID, version)
		if !ok {
			return true, nil, errSoftwareCatalogInvalid
		}

		displayName := strings.TrimSpace(item.DisplayName)
		if displayName == "" {
			displayName = packageID
		}
		registryHost := strings.TrimSpace(item.RegistryHost)
		if registryHost == "" {
			registryHost = softwareDefaultRegistryHost
		}
		repository := strings.Trim(strings.TrimSpace(item.Repository), "/")
		blobDigest := strings.ToLower(strings.TrimSpace(item.BlobDigest))
		if blobDigest == "" {
			blobDigest = "sha256:" + sha
		} else if !strings.HasPrefix(blobDigest, "sha256:") || !softwareSHA256Pattern.MatchString(strings.TrimPrefix(blobDigest, "sha256:")) {
			return true, nil, errSoftwareCatalogInvalid
		}
		blobURL := strings.TrimSpace(item.BlobURL)
		if blobURL != "" {
			parsed, parseErr := url.Parse(blobURL)
			if parseErr != nil || parsed.Host == "" || !s.allowInsecureSoftwareTestURL(parsed) {
				return true, nil, errSoftwareCatalogInvalid
			}
		} else if repository == "" {
			return true, nil, errSoftwareCatalogInvalid
		} else if strings.ContainsAny(registryHost, "/\\ \t\r\n") {
			return true, nil, errSoftwareCatalogInvalid
		}

		out = append(out, softwareCatalogEntry{
			PackageID:    packageID,
			DisplayName:  displayName,
			Summary:      strings.TrimSpace(item.Summary),
			Version:      version,
			SHA256:       sha,
			SizeBytes:    item.SizeBytes,
			Filename:     filename,
			RegistryHost: registryHost,
			Repository:   repository,
			BlobDigest:   blobDigest,
			BlobURL:      blobURL,
		})
	}
	return true, out, nil
}

type officialCatalogIndex struct {
	SchemaVersion string `json:"schema_version"`
	CatalogID     string `json:"catalog_id"`
	Packages      []struct {
		PackageID  string `json:"package_id"`
		Visibility string `json:"visibility"`
		Manifest   struct {
			DisplayName  string `json:"display_name"`
			CodexSurface struct {
				ConfiguredCodexPluginCarrier struct {
					PublicationRef string `json:"publication_ref"`
				} `json:"configured_codex_plugin_carrier"`
			} `json:"codex_surface"`
			Presentation struct {
				DisplayNameI18n map[string]string `json:"display_name_i18n"`
				DescriptionI18n map[string]string `json:"description_i18n"`
			} `json:"presentation"`
			V2Release *struct {
				Version            string `json:"version"`
				PayloadManifestRef string `json:"payload_manifest_ref"`
				PayloadSHA256      string `json:"payload_sha256"`
			} `json:"v2_release"`
		} `json:"manifest"`
	} `json:"packages"`
}

type officialCatalogPayload struct {
	PackageFormat    string `json:"package_format"`
	PackageID        string `json:"package_id"`
	PackageVersion   string `json:"package_version"`
	ArchiveSHA256    string `json:"archive_sha256"`
	ArchiveSizeBytes int64  `json:"archive_size_bytes"`
	SizeBytes        int64  `json:"size_bytes"`
}

func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func parseOCIPublicationRef(ref string) (registryHost, repository string, ok bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(ref, "oci://"))
	slash := strings.IndexByte(trimmed, '/')
	if slash <= 0 || slash >= len(trimmed)-1 {
		return "", "", false
	}
	registryHost = trimmed[:slash]
	rest := trimmed[slash+1:]
	if at := strings.IndexByte(rest, '@'); at > 0 {
		rest = rest[:at]
	} else if colon := strings.LastIndexByte(rest, ':'); colon > strings.LastIndexByte(rest, '/') {
		rest = rest[:colon]
	}
	repository = strings.Trim(rest, "/")
	if registryHost == "" || repository == "" || strings.ContainsAny(registryHost, "/\\ \t\r\n") {
		return "", "", false
	}
	return registryHost, repository, true
}

func resolveCatalogPayloadURL(catalogBase *url.URL, payloadManifestRef string) (string, error) {
	if !softwarePayloadManifestRefRegexp.MatchString(payloadManifestRef) || strings.Contains(payloadManifestRef, "..") {
		return "", errSoftwareCatalogInvalid
	}
	baseDir := path.Dir(catalogBase.Path)
	cloned := *catalogBase
	if baseDir == "/" || baseDir == "." {
		cloned.Path = "/packages/" + payloadManifestRef
	} else {
		cloned.Path = strings.TrimRight(baseDir, "/") + "/packages/" + payloadManifestRef
	}
	cloned.RawPath = ""
	cloned.RawQuery = ""
	cloned.Fragment = ""
	return cloned.String(), nil
}

func (s *Server) fetchBoundedCatalogDocument(ctx context.Context, targetURL string, maxBytes int64) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, softwareCatalogFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, errSoftwareCatalogInvalid
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.softwareHTTP().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSoftwareUpstreamFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: catalog HTTP %d", errSoftwareUpstreamFailed, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSoftwareUpstreamFailed, err)
	}
	if int64(len(body)) > maxBytes {
		return nil, errSoftwareCatalogInvalid
	}
	return body, nil
}

func (s *Server) fetchRemoteSoftwareCatalog(ctx context.Context, catalogURL string) ([]softwareCatalogEntry, error) {
	parsedURL, err := url.Parse(catalogURL)
	if err != nil || parsedURL.Host == "" || !s.allowInsecureSoftwareTestURL(parsedURL) {
		return nil, errSoftwareCatalogInvalid
	}
	indexBytes, err := s.fetchBoundedCatalogDocument(ctx, parsedURL.String(), softwareMaxRemoteCatalogBytes)
	if err != nil {
		return nil, err
	}
	var index officialCatalogIndex
	if err := json.Unmarshal(indexBytes, &index); err != nil {
		return nil, errSoftwareCatalogInvalid
	}
	if index.SchemaVersion != "opl_software_catalog_index.v1" || index.CatalogID != "public-registry:opl" {
		return nil, errSoftwareCatalogInvalid
	}

	type catalogCandidate struct {
		packageID          string
		version            string
		expectedPayloadSHA string
		payloadURL         string
		registryHost       string
		repository         string
		filename           string
		displayName        string
		summary            string
	}
	seen := make(map[string]struct{})
	candidates := make([]catalogCandidate, 0, len(index.Packages))
	for _, pkg := range index.Packages {
		if pkg.Visibility != "authorized_only" {
			continue
		}
		packageID, ok := validSoftwarePackageID(pkg.PackageID)
		if !ok {
			return nil, errSoftwareCatalogInvalid
		}
		if _, dup := seen[packageID]; dup {
			return nil, errSoftwareCatalogInvalid
		}
		seen[packageID] = struct{}{}

		v2 := pkg.Manifest.V2Release
		if v2 == nil {
			continue
		}
		version := strings.TrimSpace(v2.Version)
		expectedPayloadSHA := strings.ToLower(strings.TrimSpace(v2.PayloadSHA256))
		if version == "" || !strings.HasPrefix(expectedPayloadSHA, "sha256:") || !softwareSHA256Pattern.MatchString(strings.TrimPrefix(expectedPayloadSHA, "sha256:")) {
			return nil, errSoftwareCatalogInvalid
		}
		registryHost, repository, refOK := parseOCIPublicationRef(pkg.Manifest.CodexSurface.ConfiguredCodexPluginCarrier.PublicationRef)
		if !refOK {
			continue
		}
		payloadURL, err := resolveCatalogPayloadURL(parsedURL, strings.TrimSpace(v2.PayloadManifestRef))
		if err != nil {
			return nil, err
		}
		filename, fileOK := sanitizeSoftwareFilename("", packageID, version)
		if !fileOK {
			return nil, errSoftwareCatalogInvalid
		}
		displayName := firstNonEmptyText(
			pkg.Manifest.Presentation.DisplayNameI18n["zh-CN"],
			pkg.Manifest.Presentation.DisplayNameI18n["en-US"],
			pkg.Manifest.DisplayName,
			packageID,
		)
		summary := firstNonEmptyText(
			pkg.Manifest.Presentation.DescriptionI18n["zh-CN"],
			pkg.Manifest.Presentation.DescriptionI18n["en-US"],
		)
		candidates = append(candidates, catalogCandidate{
			packageID:          packageID,
			version:            version,
			expectedPayloadSHA: expectedPayloadSHA,
			payloadURL:         payloadURL,
			registryHost:       registryHost,
			repository:         repository,
			filename:           filename,
			displayName:        displayName,
			summary:            summary,
		})
	}

	type fetchResult struct {
		entry softwareCatalogEntry
		err   error
	}
	results := make([]fetchResult, len(candidates))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for idx, cand := range candidates {
		wg.Add(1)
		go func(i int, c catalogCandidate) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[i] = fetchResult{err: ctx.Err()}
				return
			}
			defer func() { <-sem }()

			payloadBytes, err := s.fetchBoundedCatalogDocument(ctx, c.payloadURL, softwareMaxPayloadBytes)
			if err != nil {
				results[i] = fetchResult{err: err}
				return
			}
			sum := sha256.Sum256(payloadBytes)
			if "sha256:"+hex.EncodeToString(sum[:]) != c.expectedPayloadSHA {
				results[i] = fetchResult{err: errSoftwareDigestMismatch}
				return
			}
			var payload officialCatalogPayload
			if err := json.Unmarshal(payloadBytes, &payload); err != nil {
				results[i] = fetchResult{err: errSoftwareCatalogInvalid}
				return
			}
			archiveDigest := strings.ToLower(strings.TrimSpace(payload.ArchiveSHA256))
			if payload.PackageFormat != "v2" ||
				payload.PackageID != c.packageID ||
				strings.TrimSpace(payload.PackageVersion) != c.version ||
				!strings.HasPrefix(archiveDigest, "sha256:") ||
				payload.ArchiveSizeBytes < 0 ||
				payload.SizeBytes < 0 {
				results[i] = fetchResult{err: errSoftwareCatalogInvalid}
				return
			}
			archiveHex := strings.TrimPrefix(archiveDigest, "sha256:")
			if !softwareSHA256Pattern.MatchString(archiveHex) {
				results[i] = fetchResult{err: errSoftwareCatalogInvalid}
				return
			}
			sizeBytes := payload.ArchiveSizeBytes
			if sizeBytes == 0 && payload.SizeBytes > 0 {
				sizeBytes = payload.SizeBytes
			}
			results[i] = fetchResult{
				entry: softwareCatalogEntry{
					PackageID:    c.packageID,
					DisplayName:  c.displayName,
					Summary:      c.summary,
					Version:      c.version,
					SHA256:       archiveHex,
					SizeBytes:    sizeBytes,
					Filename:     c.filename,
					RegistryHost: c.registryHost,
					Repository:   c.repository,
					BlobDigest:   archiveDigest,
				},
			}
		}(idx, cand)
	}
	wg.Wait()

	entries := make([]softwareCatalogEntry, 0, len(candidates))
	var firstUpstreamErr error
	for _, res := range results {
		if res.err != nil {
			if errors.Is(res.err, errSoftwareDigestMismatch) || errors.Is(res.err, errSoftwareCatalogInvalid) {
				return nil, res.err
			}
			if firstUpstreamErr == nil {
				firstUpstreamErr = res.err
			}
			continue
		}
		entries = append(entries, res.entry)
	}
	if len(entries) == 0 && firstUpstreamErr != nil {
		return nil, firstUpstreamErr
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].PackageID < entries[j].PackageID
	})
	return entries, nil
}

func (s *Server) getCachedOrFetchRemoteCatalog(ctx context.Context, catalogURL string) ([]softwareCatalogEntry, error) {
	ttl := s.remoteSoftwareCatalogTTL()
	s.softwareStore.catalogMu.Lock()
	cached, hasCached := s.softwareStore.catalogCache[catalogURL]
	if hasCached && time.Since(cached.fetchedAt) < ttl {
		out := append([]softwareCatalogEntry(nil), cached.entries...)
		s.softwareStore.catalogMu.Unlock()
		return out, nil
	}
	if s.softwareStore.catalogFlights == nil {
		s.softwareStore.catalogFlights = make(map[string]*softwareCatalogFlight)
	}
	if active, ok := s.softwareStore.catalogFlights[catalogURL]; ok {
		s.softwareStore.catalogMu.Unlock()
		select {
		case <-active.done:
			if active.err != nil && hasCached {
				return append([]softwareCatalogEntry(nil), cached.entries...), nil
			}
			return append([]softwareCatalogEntry(nil), active.entries...), active.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	flight := &softwareCatalogFlight{done: make(chan struct{})}
	s.softwareStore.catalogFlights[catalogURL] = flight
	s.softwareStore.catalogMu.Unlock()

	entries, err := s.fetchRemoteSoftwareCatalog(ctx, catalogURL)
	flight.entries = entries
	flight.err = err
	close(flight.done)

	s.softwareStore.catalogMu.Lock()
	delete(s.softwareStore.catalogFlights, catalogURL)
	if err == nil {
		if s.softwareStore.catalogCache == nil {
			s.softwareStore.catalogCache = make(map[string]cachedRemoteSoftwareCatalog)
		}
		s.softwareStore.catalogCache[catalogURL] = cachedRemoteSoftwareCatalog{
			entries:   append([]softwareCatalogEntry(nil), entries...),
			fetchedAt: time.Now(),
		}
	} else if stale, ok := s.softwareStore.catalogCache[catalogURL]; ok {
		s.softwareStore.catalogMu.Unlock()
		return append([]softwareCatalogEntry(nil), stale.entries...), nil
	}
	s.softwareStore.catalogMu.Unlock()

	if err != nil {
		return nil, err
	}
	return append([]softwareCatalogEntry(nil), entries...), nil
}

func mergeSoftwareCatalogEntries(remoteEntries, staticEntries []softwareCatalogEntry) []softwareCatalogEntry {
	byID := make(map[string]softwareCatalogEntry, len(remoteEntries)+len(staticEntries))
	for _, entry := range remoteEntries {
		byID[entry.PackageID] = entry
	}
	for _, entry := range staticEntries {
		byID[entry.PackageID] = entry
	}
	merged := make([]softwareCatalogEntry, 0, len(byID))
	for _, entry := range byID {
		merged = append(merged, entry)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].PackageID < merged[j].PackageID
	})
	return merged
}

func (s *Server) loadSoftwareCatalog() (configured bool, entries []softwareCatalogEntry, err error) {
	return s.loadSoftwareCatalogContext(context.Background())
}

func (s *Server) loadSoftwareCatalogContext(ctx context.Context) (configured bool, entries []softwareCatalogEntry, err error) {
	hasStatic, staticEntries, staticErr := s.parseStaticSoftwareCatalog()
	if staticErr != nil {
		return true, nil, staticErr
	}
	catalogURL := s.resolveSoftwareCatalogURL()
	if catalogURL == "" {
		return hasStatic, staticEntries, nil
	}
	remoteEntries, remoteErr := s.getCachedOrFetchRemoteCatalog(ctx, catalogURL)
	if remoteErr != nil {
		if len(staticEntries) > 0 {
			return true, staticEntries, nil
		}
		return true, nil, remoteErr
	}
	return true, mergeSoftwareCatalogEntries(remoteEntries, staticEntries), nil
}

func (s *Server) findSoftwareCatalogEntry(packageID string) (configured bool, entry softwareCatalogEntry, found bool, err error) {
	return s.findSoftwareCatalogEntryContext(context.Background(), packageID)
}

func (s *Server) findSoftwareCatalogEntryContext(ctx context.Context, packageID string) (configured bool, entry softwareCatalogEntry, found bool, err error) {
	configured, entries, err := s.loadSoftwareCatalogContext(ctx)
	if err != nil {
		return configured, softwareCatalogEntry{}, false, err
	}
	for _, candidate := range entries {
		if candidate.PackageID == packageID {
			return configured, candidate, true, nil
		}
	}
	return configured, softwareCatalogEntry{}, false, nil
}

func (s *Server) softwareHTTP() *http.Client {
	if s != nil && s.softwareHTTPClient != nil {
		return s.softwareHTTPClient
	}
	return &http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			// Never leak GHCR registry tokens onto CDN/S3 object storage redirects.
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

func (s *Server) ensureSoftwareBlob(ctx context.Context, entry softwareCatalogEntry) (string, error) {
	cacheRoot := strings.TrimSpace(s.env(softwareCacheRootEnv))
	if cacheRoot == "" {
		return "", errSoftwareCacheUnconfigured
	}
	blobDir := filepath.Join(cacheRoot, "blobs", "sha256")
	finalPath := filepath.Join(blobDir, entry.SHA256)
	if cachedPath, ok := cachedBlobReady(finalPath, entry.SizeBytes); ok {
		return cachedPath, nil
	}

	s.softwareStore.mu.Lock()
	if cachedPath, ok := cachedBlobReady(finalPath, entry.SizeBytes); ok {
		s.softwareStore.mu.Unlock()
		return cachedPath, nil
	}
	if s.softwareStore.flights == nil {
		s.softwareStore.flights = make(map[string]*softwareFetchFlight)
	}
	if existing, active := s.softwareStore.flights[entry.SHA256]; active {
		s.softwareStore.mu.Unlock()
		select {
		case <-existing.done:
			return existing.path, existing.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	flight := &softwareFetchFlight{done: make(chan struct{})}
	s.softwareStore.flights[entry.SHA256] = flight
	s.softwareStore.mu.Unlock()

	path, err := s.fetchAndCacheSoftwareBlob(ctx, blobDir, finalPath, entry)
	flight.path = path
	flight.err = err
	close(flight.done)

	s.softwareStore.mu.Lock()
	delete(s.softwareStore.flights, entry.SHA256)
	s.softwareStore.mu.Unlock()
	return path, err
}

func cachedBlobReady(finalPath string, expectedSize int64) (string, bool) {
	info, err := os.Stat(finalPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	if expectedSize > 0 && info.Size() != expectedSize {
		return "", false
	}
	return finalPath, true
}

func (s *Server) sourceBlobURL(e softwareCatalogEntry) (string, error) {
	if e.BlobURL != "" {
		return e.BlobURL, nil
	}
	if e.RegistryHost == "" || e.Repository == "" || e.BlobDigest == "" {
		return "", errSoftwareSourceUnconfigured
	}
	segments := strings.Split(e.Repository, "/")
	for i, seg := range segments {
		if seg == "" {
			return "", errSoftwareSourceUnconfigured
		}
		segments[i] = url.PathEscape(seg)
	}
	scheme := "https"
	if s != nil && s.softwareHTTPClient != nil && (strings.HasPrefix(e.RegistryHost, "127.0.0.1:") || strings.HasPrefix(e.RegistryHost, "localhost:") || strings.HasPrefix(e.RegistryHost, "[::1]:")) {
		scheme = "http"
	}
	return (&url.URL{
		Scheme: scheme,
		Host:   e.RegistryHost,
		Path:   "/v2/" + strings.Join(segments, "/") + "/blobs/" + url.PathEscape(e.BlobDigest),
	}).String(), nil
}

func (s *Server) fetchAndCacheSoftwareBlob(ctx context.Context, blobDir, finalPath string, entry softwareCatalogEntry) (string, error) {
	if err := os.MkdirAll(blobDir, 0o750); err != nil {
		return "", fmt.Errorf("create software blob cache dir: %w", err)
	}
	sourceURL, err := s.sourceBlobURL(entry)
	if err != nil {
		return "", err
	}

	username := strings.TrimSpace(s.env(softwareRegistryUsernameEnv))
	token := strings.TrimSpace(s.env(softwareRegistryTokenEnv))
	httpClient := s.softwareHTTP()

	resp, err := s.doSoftwareBlobRequest(ctx, httpClient, sourceURL, "", username, token)
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("WWW-Authenticate")
		_ = resp.Body.Close()
		bearerToken, challengeErr := s.exchangeBearerRegistryToken(ctx, httpClient, challenge, username, token)
		if challengeErr != nil {
			return "", challengeErr
		}
		resp, err = s.doSoftwareBlobRequest(ctx, httpClient, sourceURL, bearerToken, "", "")
		if err != nil {
			return "", err
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: HTTP %d", errSoftwareUpstreamFailed, resp.StatusCode)
	}

	tmpFile, err := os.CreateTemp(blobDir, ".tmp-*")
	if err != nil {
		return "", fmt.Errorf("create temporary blob file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, softwareMaxBlobBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), limited)
	if copyErr != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("%w: %v", errSoftwareUpstreamFailed, copyErr)
	}
	if written > softwareMaxBlobBytes {
		_ = tmpFile.Close()
		return "", errSoftwareUpstreamFailed
	}
	actualDigest := hex.EncodeToString(hasher.Sum(nil))
	if actualDigest != entry.SHA256 || (entry.SizeBytes > 0 && written != entry.SizeBytes) {
		_ = tmpFile.Close()
		return "", errSoftwareDigestMismatch
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", err
	}
	cleanupTmp = false
	return finalPath, nil
}

func (s *Server) doSoftwareBlobRequest(ctx context.Context, client *http.Client, targetURL, bearerToken, username, password string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, errSoftwareSourceUnconfigured
	}
	req.Header.Set("Accept", "application/octet-stream, application/vnd.oci.image.layer.v1.tar+gzip")
	switch {
	case bearerToken != "":
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	case username != "" || password != "":
		req.SetBasicAuth(username, password)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSoftwareUpstreamFailed, err)
	}
	return resp, nil
}

func parseBearerChallenge(header string) (realm, service, scope string, ok bool) {
	trimmed := strings.TrimSpace(header)
	if len(trimmed) < 7 || !strings.EqualFold(trimmed[:7], "Bearer ") {
		return "", "", "", false
	}
	matches := bearerParamPattern.FindAllStringSubmatch(trimmed[7:], -1)
	for _, m := range matches {
		switch strings.ToLower(m[1]) {
		case "realm":
			realm = m[2]
		case "service":
			service = m[2]
		case "scope":
			scope = m[2]
		}
	}
	return realm, service, scope, realm != ""
}

func (s *Server) exchangeBearerRegistryToken(ctx context.Context, client *http.Client, challenge, username, password string) (string, error) {
	realm, service, scope, ok := parseBearerChallenge(challenge)
	if !ok {
		return "", errSoftwareUpstreamFailed
	}
	parsed, err := url.Parse(realm)
	if err != nil || parsed.Host == "" || !s.allowInsecureSoftwareTestURL(parsed) {
		return "", errSoftwareUpstreamFailed
	}
	query := parsed.Query()
	if service != "" {
		query.Set("service", service)
	}
	if scope != "" {
		query.Set("scope", scope)
	}
	parsed.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return "", errSoftwareUpstreamFailed
	}
	req.Header.Set("Accept", "application/json")
	if username != "" || password != "" {
		req.SetBasicAuth(username, password)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errSoftwareUpstreamFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: auth HTTP %d", errSoftwareUpstreamFailed, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, softwareMaxChallengeBytes))
	if err != nil {
		return "", fmt.Errorf("%w: %v", errSoftwareUpstreamFailed, err)
	}
	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", errSoftwareUpstreamFailed
	}
	token := strings.TrimSpace(payload.Token)
	if token == "" {
		token = strings.TrimSpace(payload.AccessToken)
	}
	if token == "" {
		return "", errSoftwareUpstreamFailed
	}
	return token, nil
}

func formatContentLengthHeader(size int64) string {
	return strconv.FormatInt(size, 10)
}
