// Package officialapp discovers active official One Person Lab App releases
// from GitHub Releases and resolves their immutable linux/amd64 GHCR digests
// into canonical opl-publisher-contract/v1 RuntimePublisherContract payloads.
package officialapp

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
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
)

const (
	DefaultReleaseRepo           = "gaofeng21cn/one-person-lab-app"
	DefaultImageRepository       = "ghcr.io/gaofeng21cn/one-person-lab-webui"
	DefaultPublisherPrefix       = DefaultImageRepository
	OfficialPublisherName        = "opl-official-ghcr"
	OfficialPublisherNamespaceID = "publisher_opl_official_ghcr"
	RuntimeReleaseName           = "one-person-lab-app"
	DefaultGitHubAPIBase         = "https://api.github.com"
	DefaultRegistryBase          = "https://ghcr.io"
)

var (
	epoch1SemverTagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	semverLabelPattern     = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:[-+].*)?$`)
	sha256DigestPattern    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// Release describes one published, non-prerelease official OPL App WebUI OCI release.
type Release struct {
	Tag             string
	Version         string
	ImageRepository string
	ImageDigest     string
	PublishedAt     time.Time
	IsLatest        bool
}

// Client fetches active official OPL App releases and resolves their linux/amd64 digests.
type Client struct {
	HTTPClient      *http.Client
	GitHubAPIBase   string
	RegistryBase    string
	ReleaseRepo     string
	ImageRepository string
	GitHubToken     string
}

// DefaultClient returns a Client configured for the public official OPL App channels.
func DefaultClient() *Client {
	return &Client{
		HTTPClient:      &http.Client{Timeout: 15 * time.Second},
		GitHubAPIBase:   DefaultGitHubAPIBase,
		RegistryBase:    DefaultRegistryBase,
		ReleaseRepo:     DefaultReleaseRepo,
		ImageRepository: DefaultImageRepository,
	}
}

type githubReleasePayload struct {
	TagName     string `json:"tag_name"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
}

type registryTokenPayload struct {
	Token       string `json:"token"`
	AccessToken string `json:"access_token"`
}

type registryManifestPayload struct {
	SchemaVersion int              `json:"schemaVersion"`
	Config        json.RawMessage  `json:"config"`
	Manifests     []registryChoice `json:"manifests"`
}

type registryChoice struct {
	Digest   string `json:"digest"`
	Platform struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	} `json:"platform"`
}

// CompareVersionLabels orders Epoch-1 SemVer releases (major < 20) ahead of
// historical CalVer labels (major >= 20), comparing numeric components and
// falling back to lexical comparison for non-SemVer strings.
func CompareVersionLabels(a, b string) int {
	pa, okA := parseVersionTuple(a)
	pb, okB := parseVersionTuple(b)
	if okA && okB {
		for i := range pa {
			if pa[i] != pb[i] {
				if pa[i] < pb[i] {
					return -1
				}
				return 1
			}
		}
		return strings.Compare(strings.TrimPrefix(strings.TrimSpace(a), "v"), strings.TrimPrefix(strings.TrimSpace(b), "v"))
	}
	if okA != okB {
		if okA {
			return 1
		}
		return -1
	}
	return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
}

func parseVersionTuple(raw string) ([4]int, bool) {
	var out [4]int
	m := semverLabelPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return out, false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	patch, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return out, false
	}
	epoch := 0
	if major < 20 {
		epoch = 1
	}
	out = [4]int{epoch, major, minor, patch}
	return out, true
}

func (c *Client) effective() *Client {
	if c == nil {
		return DefaultClient()
	}
	copyClient := *c
	if copyClient.HTTPClient == nil {
		copyClient.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if strings.TrimSpace(copyClient.GitHubAPIBase) == "" {
		copyClient.GitHubAPIBase = DefaultGitHubAPIBase
	}
	if strings.TrimSpace(copyClient.RegistryBase) == "" {
		copyClient.RegistryBase = DefaultRegistryBase
	}
	if strings.TrimSpace(copyClient.ReleaseRepo) == "" {
		copyClient.ReleaseRepo = DefaultReleaseRepo
	}
	if strings.TrimSpace(copyClient.ImageRepository) == "" {
		copyClient.ImageRepository = DefaultImageRepository
	}
	return &copyClient
}

// FetchActiveReleases retrieves all active non-draft, non-prerelease Epoch-1
// SemVer releases from GitHub and resolves their immutable linux/amd64 digests.
// Digests already present in knownVersions are reused without querying GHCR.
func (c *Client) FetchActiveReleases(ctx context.Context, knownVersions map[string]string) ([]Release, error) {
	client := c.effective()
	candidates, err := client.fetchGitHubReleases(ctx)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	sort.Slice(candidates, func(i, j int) bool {
		return CompareVersionLabels(candidates[i].Version, candidates[j].Version) > 0
	})

	repoPath, err := registryRepoPath(client.ImageRepository)
	if err != nil {
		return nil, err
	}

	var token string
	tokenFetched := false
	resolved := make([]Release, 0, len(candidates))

	for _, item := range candidates {
		if digest := strings.TrimSpace(knownVersions[item.Version]); sha256DigestPattern.MatchString(digest) {
			item.ImageDigest = digest
			resolved = append(resolved, item)
			continue
		}
		if !tokenFetched {
			token, err = client.fetchRegistryPullToken(ctx, repoPath)
			if err != nil {
				return nil, err
			}
			tokenFetched = true
		}
		digest, found, err := client.resolveAmd64Digest(ctx, repoPath, item.Version, token)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		item.ImageDigest = digest
		resolved = append(resolved, item)
	}

	if len(resolved) > 0 {
		resolved[0].IsLatest = true
	}
	return resolved, nil
}

func (c *Client) fetchGitHubReleases(ctx context.Context) ([]Release, error) {
	endpoint := strings.TrimRight(c.GitHubAPIBase, "/") + "/repos/" + c.ReleaseRepo + "/releases?per_page=30"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "opl-cloud-official-app-sync/1.0")
	if token := strings.TrimSpace(c.GitHubToken); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch official GitHub releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("official GitHub releases returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read official GitHub releases: %w", err)
	}
	var payloads []githubReleasePayload
	if err := json.Unmarshal(body, &payloads); err != nil {
		return nil, fmt.Errorf("decode official GitHub releases: %w", err)
	}

	out := make([]Release, 0, len(payloads))
	seen := make(map[string]struct{}, len(payloads))
	for _, entry := range payloads {
		if entry.Draft || entry.Prerelease {
			continue
		}
		tag := strings.TrimSpace(entry.TagName)
		m := epoch1SemverTagPattern.FindStringSubmatch(tag)
		if m == nil {
			continue
		}
		major, err := strconv.Atoi(m[1])
		if err != nil || major >= 20 {
			continue
		}
		version := strings.TrimPrefix(tag, "v")
		if _, dup := seen[version]; dup {
			continue
		}
		seen[version] = struct{}{}
		publishedAt, _ := time.Parse(time.RFC3339, strings.TrimSpace(entry.PublishedAt))
		out = append(out, Release{
			Tag:             tag,
			Version:         version,
			ImageRepository: c.ImageRepository,
			PublishedAt:     publishedAt,
		})
	}
	return out, nil
}

func registryRepoPath(imageRepository string) (string, error) {
	trimmed := strings.TrimSpace(imageRepository)
	_, repoPath, found := strings.Cut(trimmed, "/")
	if !found || repoPath == "" {
		return "", fmt.Errorf("invalid image repository %q", imageRepository)
	}
	return repoPath, nil
}

func (c *Client) fetchRegistryPullToken(ctx context.Context, repoPath string) (string, error) {
	endpoint := strings.TrimRight(c.RegistryBase, "/") + "/token?scope=" + url.QueryEscape("repository:"+repoPath+":pull")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "opl-cloud-official-app-sync/1.0")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch registry pull token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry token endpoint returned status %d", resp.StatusCode)
	}
	var payload registryTokenPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&payload); err != nil {
		return "", fmt.Errorf("decode registry pull token: %w", err)
	}
	token := strings.TrimSpace(payload.Token)
	if token == "" {
		token = strings.TrimSpace(payload.AccessToken)
	}
	if token == "" {
		return "", errors.New("registry token endpoint returned empty token")
	}
	return token, nil
}

func (c *Client) resolveAmd64Digest(ctx context.Context, repoPath, tag, token string) (string, bool, error) {
	endpoint := strings.TrimRight(c.RegistryBase, "/") + "/v2/" + repoPath + "/manifests/" + url.PathEscape(tag)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", "))
	req.Header.Set("User-Agent", "opl-cloud-official-app-sync/1.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("fetch manifest %s: %w", tag, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("registry manifest %s returned status %d", tag, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", false, fmt.Errorf("read manifest %s: %w", tag, err)
	}
	var manifest registryManifestPayload
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return "", false, fmt.Errorf("decode manifest %s: %w", tag, err)
	}
	if len(manifest.Manifests) > 0 {
		for _, item := range manifest.Manifests {
			if item.Platform.OS == "linux" && item.Platform.Architecture == "amd64" && sha256DigestPattern.MatchString(item.Digest) {
				return item.Digest, true, nil
			}
		}
		return "", false, nil
	}
	if len(manifest.Config) > 0 && string(manifest.Config) != "null" {
		digest := strings.TrimSpace(resp.Header.Get("Docker-Content-Digest"))
		if !sha256DigestPattern.MatchString(digest) {
			sum := sha256.Sum256(raw)
			digest = "sha256:" + hex.EncodeToString(sum[:])
		}
		return digest, true, nil
	}
	return "", false, nil
}

// CloudWebUIEntrypoint returns the canonical application entrypoint required by
// OPL App's cloud runtime contract (app-runtime-bridge.json) so Serve secret
// files activate password authentication behind Cloud proxies.
func CloudWebUIEntrypoint() []string {
	return []string{
		"/usr/bin/env",
		"OPL_WEBUI_DEPLOYMENT_MODE=cloud",
		"OPL_WEBUI_AUTH_MODE=password",
		"OPL_WEBUI_USERNAME=opl",
		"OPL_WEBUI_PASSWORD_FILE=/run/secrets/opl_webui_password",
		"OPL_WEBUI_SESSION_SECRET_FILE=/run/secrets/webui_session_secret",
		"/usr/local/bin/opl-webui-entrypoint",
	}
}

// HasCloudWebUIAuthEntrypoint reports whether contract configures cloud password
// auth environment variables alongside mounted secret files in Entrypoint.
func HasCloudWebUIAuthEntrypoint(contract *api.RuntimePublisherContract) bool {
	if contract == nil || contract.GetApplicationRevisionTemplate() == nil {
		return false
	}
	ep := contract.GetApplicationRevisionTemplate().GetEntrypoint()
	for _, required := range []string{
		"OPL_WEBUI_DEPLOYMENT_MODE=cloud",
		"OPL_WEBUI_AUTH_MODE=password",
		"OPL_WEBUI_PASSWORD_FILE=/run/secrets/opl_webui_password",
		"OPL_WEBUI_SESSION_SECRET_FILE=/run/secrets/webui_session_secret",
	} {
		if !slices.Contains(ep, required) {
			return false
		}
	}
	return true
}

// BuildRuntimePublisherContract constructs the canonical opl-publisher-contract/v1
// contract for an official One Person Lab WebUI container release.
func BuildRuntimePublisherContract(publisherNamespaceID, version, imageRepository, amd64Digest string) *api.RuntimePublisherContract {
	imageRef := imageRepository + "@" + amd64Digest
	return &api.RuntimePublisherContract{
		SchemaVersion:        api.RuntimePublisherContractSchemaVersionEnum_RUNTIME_PUBLISHER_CONTRACT_SCHEMA_VERSION_ENUM_OPL_PUBLISHER_CONTRACT_V1,
		Kind:                 api.RuntimePublisherContractKindEnum_RUNTIME_PUBLISHER_CONTRACT_KIND_ENUM_RUNTIME,
		PublisherNamespaceId: publisherNamespaceID,
		Image: &api.ArtifactReference{
			Repository: imageRepository,
			Digest:     amd64Digest,
			Platform: &api.ImagePlatform{
				Os:           api.ImagePlatformOsEnum_IMAGE_PLATFORM_OS_ENUM_LINUX,
				Architecture: api.ImagePlatformArchitectureEnum_IMAGE_PLATFORM_ARCHITECTURE_ENUM_AMD64,
			},
		},
		RuntimeAbiVersion: "opl-runtime/v1",
		ApplicationAccess: &api.ApplicationAccessContract{
			Value: &api.ApplicationAccessContract_ApplicationOwnedAccessContract{
				ApplicationOwnedAccessContract: &api.ApplicationOwnedAccessContract{
					Mode:                   api.ApplicationOwnedAccessContractModeEnum_APPLICATION_OWNED_ACCESS_CONTRACT_MODE_ENUM_APPLICATION,
					LoginPath:              "/login",
					LogoutPath:             "/api/auth/logout",
					UsernameCredentialName: proto.String("admin-password"),
				},
			},
		},
		Data: &api.DataContract{
			SchemaVersion: "opl-webui-app-data/v1",
			Upgrade: &api.DataUpgradeContract{
				Mode:                         api.DataUpgradeContractModeEnum_DATA_UPGRADE_CONTRACT_MODE_ENUM_COMPATIBLE,
				CompatibleFromSchemaVersions: []string{"opl-webui-app-data/v1"},
				BackupRequired:               false,
			},
			Rollback: &api.DataRollbackContract{
				Safe:                     true,
				CompatibleSchemaVersions: []string{"opl-webui-app-data/v1"},
			},
			MountPolicies: []*api.DataMountPolicy{
				{MountName: "data", ConcurrentWritersSupported: false},
				{MountName: "projects", ConcurrentWritersSupported: false},
			},
		},
		ApplicationRevisionTemplate: &api.WorkspaceApplicationRevision{
			SchemaVersion: 1,
			ApplicationId: "opl-app",
			Version:       version,
			Platform:      "linux/amd64",
			Image:         imageRef,
			Entrypoint:    CloudWebUIEntrypoint(),
			Ports: []*api.WorkspaceApplicationPort{
				{Name: "webui", Port: 3000, Protocol: api.WorkspaceApplicationPortProtocolEnum_WORKSPACE_APPLICATION_PORT_PROTOCOL_ENUM_TCP},
			},
			EntryPort: proto.String("webui"),
			HealthChecks: []*api.WorkspaceApplicationHealthCheck{
				{Port: 3000, Path: "/healthz", InitialDelaySeconds: proto.Int32(10)},
			},
			PersistentMounts: []*api.WorkspaceApplicationMount{
				{Name: "data", MountPath: "/data"},
				{Name: "projects", MountPath: "/projects"},
			},
			ScratchMounts: []*api.WorkspaceApplicationMount{
				{Name: "recovery", MountPath: "/recovery"},
			},
			Credentials: []*api.WorkspaceApplicationCredential{
				{
					Name:     "admin-password",
					Kind:     api.WorkspaceApplicationCredentialKindEnum_WORKSPACE_APPLICATION_CREDENTIAL_KIND_ENUM_WORKSPACE_ADMIN_PASSWORD,
					Target:   "/run/secrets/opl_webui_password",
					Username: proto.String("opl"),
				},
				{
					Name:   "session-secret",
					Kind:   api.WorkspaceApplicationCredentialKindEnum_WORKSPACE_APPLICATION_CREDENTIAL_KIND_ENUM_WORKSPACE_SESSION_SECRET,
					Target: "/run/secrets/webui_session_secret",
				},
				{
					Name:   "gateway",
					Kind:   api.WorkspaceApplicationCredentialKindEnum_WORKSPACE_APPLICATION_CREDENTIAL_KIND_ENUM_GATEWAY_KEY,
					Target: "/run/secrets/opl_gateway_api_key",
				},
			},
			ExposurePolicy: api.WorkspaceApplicationRevisionExposurePolicyEnum_WORKSPACE_APPLICATION_REVISION_EXPOSURE_POLICY_ENUM_APPLICATION,
		},
	}
}
