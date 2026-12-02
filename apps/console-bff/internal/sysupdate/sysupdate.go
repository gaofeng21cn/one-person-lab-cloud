// Package sysupdate owns the portable Cloud binary's release discovery and
// self-update mechanics. It deliberately uses only the standard library so the
// single-binary release remains usable on a clean host.
package sysupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ModeInPlace      = "in_place"
	ModeGitHub       = "github_workflow"
	ModeReadonly     = "readonly"
	defaultAPIBase   = "https://api.github.com"
	defaultWorkflow  = "install-upgrade.yml"
	releaseCacheTTL  = 20 * time.Minute
	maxDownloadBytes = 256 << 20
)

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$`)
var workflowPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+\.ya?ml$`)
var releasePattern = regexp.MustCompile(`^v0\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

var allowedHosts = map[string]bool{
	"api.github.com":                       true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
}

// Config controls the process-local updater. BaseURL and HTTPClient are
// injectable for tests. Production callers should leave both at their defaults.
type Config struct {
	Env            func(string) string
	HTTPClient     *http.Client
	BaseURL        string
	ReleaseRepo    string
	ActiveBinPath  string
	RunningVersion string
	RunningSHA     string
	BuildType      string
	Now            func() time.Time
	Exit           func(int)
}

// ReleaseInfo is the public GitHub release projection.
type ReleaseInfo struct {
	TagName     string    `json:"tagName"`
	Name        string    `json:"name"`
	Body        string    `json:"body,omitempty"`
	PublishedAt time.Time `json:"publishedAt"`
	HTMLURL     string    `json:"htmlUrl"`
}

type ActiveOperation struct {
	Kind          string    `json:"kind"`
	TargetVersion string    `json:"targetVersion"`
	Status        string    `json:"status"`
	Message       string    `json:"message"`
	WorkflowURL   string    `json:"workflowUrl,omitempty"`
	StartedAt     time.Time `json:"startedAt"`
}

type Status struct {
	CurrentVersion     string           `json:"currentVersion"`
	CurrentSHA         string           `json:"currentSha"`
	BuildType          string           `json:"buildType"`
	UpdateMode         string           `json:"updateMode"`
	LatestVersion      string           `json:"latestVersion"`
	HasUpdate          bool             `json:"hasUpdate"`
	Cached             bool             `json:"cached"`
	NeedRestart        bool             `json:"needRestart"`
	BackupAvailable    bool             `json:"backupAvailable"`
	ReleaseInfo        *ReleaseInfo     `json:"releaseInfo,omitempty"`
	RollbackVersions   []ReleaseInfo    `json:"rollbackVersions"`
	ActiveOperation    *ActiveOperation `json:"activeOperation,omitempty"`
	UpgradeCommandHint string           `json:"upgradeCommandHint,omitempty"`
	Warning            string           `json:"warning,omitempty"`
}

type Result struct {
	Status        string `json:"status"`
	TargetVersion string `json:"targetVersion"`
	NeedRestart   bool   `json:"needRestart"`
	Message       string `json:"message"`
	WorkflowURL   string `json:"workflowUrl,omitempty"`
}

// Error carries the stable API error reason used by the BFF.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

type Manager struct {
	cfg    Config
	mu     sync.Mutex
	cache  releaseCache
	active *ActiveOperation
}

type releaseCache struct {
	at       time.Time
	latest   ReleaseInfo
	releases []ReleaseInfo
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	PublishedAt string        `json:"published_at"`
	HTMLURL     string        `json:"html_url"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

type workflowRun struct {
	Status  string `json:"status"`
	HTMLURL string `json:"html_url"`
	Created string `json:"created_at"`
}

func New(cfg Config) *Manager {
	if cfg.Env == nil {
		cfg.Env = os.Getenv
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = http.DefaultClient
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = defaultAPIBase
	}
	if strings.TrimSpace(cfg.ReleaseRepo) == "" {
		cfg.ReleaseRepo = "gaofeng21cn/one-person-lab-cloud"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Exit == nil {
		cfg.Exit = os.Exit
	}
	if cfg.ActiveBinPath == "" {
		dir := strings.TrimSpace(cfg.Env("OPL_SYSTEM_BIN_DIR"))
		if dir == "" {
			dir = "/var/lib/opl/bin"
		}
		cfg.ActiveBinPath = filepath.Join(dir, "opl-cloud")
	}
	m := &Manager{cfg: cfg}
	client := *cfg.HTTPClient
	if client.Timeout == 0 {
		client.Timeout = 2 * time.Minute
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !m.allowedURL(req.URL) || via[0].Header.Get("Authorization") != "" {
			return errors.New("GitHub redirect rejected")
		}
		return nil
	}
	m.cfg.HTTPClient = &client
	return m
}

func (m *Manager) effectiveMode() (string, string) {
	mode := strings.TrimSpace(m.cfg.Env("OPL_SYSTEM_UPDATE_MODE"))
	if mode == "" {
		mode = ModeReadonly
	}
	if mode != ModeInPlace && mode != ModeGitHub && mode != ModeReadonly {
		return ModeReadonly, "unsupported update mode, using readonly"
	}
	if mode == ModeGitHub {
		repo := strings.TrimSpace(m.cfg.Env("OPL_INSTANCE_UPGRADE_REPO"))
		if !repoPattern.MatchString(repo) || !workflowPattern.MatchString(workflowName(m.cfg.Env("OPL_INSTANCE_UPGRADE_WORKFLOW"))) || strings.TrimSpace(m.cfg.Env("OPL_INSTANCE_UPGRADE_TOKEN")) == "" {
			return ModeReadonly, "github_workflow requires an Instance repository, workflow and token"
		}
	}
	return mode, ""
}

func (m *Manager) Status(ctx context.Context, force bool) (Status, error) {
	mode, warning := m.effectiveMode()
	latest, releases, cached, err := m.releases(ctx, force)
	if err != nil {
		warning = strings.Trim(strings.Join([]string{warning, "GitHub release information is unavailable"}, "; "), "; ")
	}
	active := m.activeOperation(ctx, mode)
	result := Status{
		CurrentVersion: m.cfg.RunningVersion, CurrentSHA: m.cfg.RunningSHA,
		BuildType: m.cfg.BuildType, UpdateMode: mode, LatestVersion: latest.TagName,
		HasUpdate: latest.TagName != "" && compareVersions(latest.TagName, m.cfg.RunningVersion) > 0, Cached: cached,
		NeedRestart: mode == ModeInPlace && m.needsRestart(), BackupAvailable: mode == ModeInPlace && fileExists(m.cfg.ActiveBinPath+".backup"),
		RollbackVersions: make([]ReleaseInfo, 0), ReleaseInfo: &latest, ActiveOperation: active,
		Warning: warning,
	}
	if latest.TagName == "" {
		result.ReleaseInfo = nil
	}
	for _, release := range releases {
		if compareVersions(release.TagName, m.cfg.RunningVersion) >= 0 {
			continue
		}
		release.Body = ""
		result.RollbackVersions = append(result.RollbackVersions, release)
		if len(result.RollbackVersions) == 3 {
			break
		}
	}
	if mode != ModeInPlace && latest.TagName != "" {
		repo := strings.TrimSpace(m.cfg.Env("OPL_INSTANCE_UPGRADE_REPO"))
		if repo == "" {
			repo = "gaofeng21cn/opl-instance-medopl"
		}
		if repoPattern.MatchString(repo) && workflowPattern.MatchString(workflowName(m.cfg.Env("OPL_INSTANCE_UPGRADE_WORKFLOW"))) {
			result.UpgradeCommandHint = fmt.Sprintf("gh workflow run %s --repo %s --ref main -f installation_mode=upgrade -f release_tag=%s", workflowName(m.cfg.Env("OPL_INSTANCE_UPGRADE_WORKFLOW")), repo, latest.TagName)
		}
	}
	return result, nil
}

func (m *Manager) Update(ctx context.Context, target string) (Result, error) {
	mode, warning := m.effectiveMode()
	if mode == ModeReadonly {
		return Result{}, &Error{Code: "readonly_mode", Message: warningOr(warning, "system update is readonly")}
	}
	if !m.reserve("update", target) {
		return Result{}, &Error{Code: "update_in_progress", Message: "another system update is already in progress"}
	}
	defer m.finish()
	latest, releases, _, err := m.releases(ctx, false)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(target) == "" {
		target = latest.TagName
	}
	release, ok := findRelease(releases, target)
	if !ok && latest.TagName == target {
		release, ok = latest, true
	}
	if !ok {
		return Result{}, &Error{Code: "release_not_found", Message: "requested release is unavailable"}
	}
	if target == m.cfg.RunningVersion {
		return Result{Status: "already_up_to_date", TargetVersion: target, Message: "service is already running this release"}, nil
	}
	m.setTarget(target)
	if mode == ModeGitHub {
		workflowURL, err := m.dispatchWorkflow(ctx, target)
		if err != nil {
			return Result{}, err
		}
		m.setWorkflowURL(workflowURL)
		return Result{Status: "dispatched", TargetVersion: target, Message: "Instance upgrade workflow dispatched", WorkflowURL: workflowURL}, nil
	}
	if err := m.applyRelease(ctx, release); err != nil {
		return Result{}, err
	}
	return Result{Status: "applied", TargetVersion: target, NeedRestart: true, Message: "binary updated, restart required"}, nil
}

func (m *Manager) Rollback(ctx context.Context, target string) (Result, error) {
	mode, warning := m.effectiveMode()
	if mode == ModeReadonly {
		return Result{}, &Error{Code: "readonly_mode", Message: warningOr(warning, "system update is readonly")}
	}
	if !m.reserve("rollback", target) {
		return Result{}, &Error{Code: "update_in_progress", Message: "another system update is already in progress"}
	}
	defer m.finish()
	if mode == ModeInPlace && strings.TrimSpace(target) == "" {
		backup := m.cfg.ActiveBinPath + ".backup"
		if !fileExists(backup) {
			return Result{}, &Error{Code: "backup_unavailable", Message: "no binary backup is available"}
		}
		version, _ := binaryIdentity(backup)
		if version == "" {
			return Result{}, &Error{Code: "backup_unavailable", Message: "binary backup identity is unavailable"}
		}
		if err := atomicRestore(m.cfg.ActiveBinPath, backup); err != nil {
			return Result{}, &Error{Code: "rollback_failed", Message: err.Error()}
		}
		return Result{Status: "applied", TargetVersion: version, NeedRestart: true, Message: "backup binary restored, restart required"}, nil
	}
	if mode == ModeGitHub && strings.TrimSpace(target) == "" {
		return Result{}, &Error{Code: "version_required", Message: "github_workflow rollback requires an explicit version"}
	}
	_, releases, _, err := m.releases(ctx, false)
	if err != nil {
		return Result{}, err
	}
	release, ok := findRelease(releases, target)
	if !ok {
		return Result{}, &Error{Code: "release_not_found", Message: "requested rollback release is unavailable"}
	}
	m.setTarget(target)
	if mode == ModeGitHub {
		workflowURL, err := m.dispatchWorkflow(ctx, target)
		if err != nil {
			return Result{}, err
		}
		m.setWorkflowURL(workflowURL)
		return Result{Status: "dispatched", TargetVersion: target, Message: "Instance rollback workflow dispatched", WorkflowURL: workflowURL}, nil
	}
	if err := m.applyRelease(ctx, release); err != nil {
		return Result{}, err
	}
	return Result{Status: "applied", TargetVersion: target, NeedRestart: true, Message: "rollback binary applied, restart required"}, nil
}

// PrepareRestart reserves the operation and returns the action to run after flushing.
func (m *Manager) PrepareRestart() (func(), error) {
	mode, warning := m.effectiveMode()
	if mode != ModeInPlace {
		return nil, &Error{Code: "restart_unsupported", Message: warningOr(warning, "service restart is supported only in in_place mode")}
	}
	if !m.reserve("update", m.cfg.RunningVersion) {
		return nil, &Error{Code: "update_in_progress", Message: "another system update is already in progress"}
	}
	return func() { time.AfterFunc(500*time.Millisecond, func() { m.cfg.Exit(0) }) }, nil
}

func (m *Manager) reserve(kind, target string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		return false
	}
	m.active = &ActiveOperation{Kind: kind, TargetVersion: target, Status: "in_progress", Message: "operation in progress", StartedAt: m.cfg.Now().UTC()}
	return true
}

func (m *Manager) setTarget(target string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active.TargetVersion = target
}
func (m *Manager) finish() { m.mu.Lock(); defer m.mu.Unlock(); m.active = nil }
func (m *Manager) setWorkflowURL(value string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		m.active.WorkflowURL = value
	}
}

func (m *Manager) activeOperation(ctx context.Context, mode string) *ActiveOperation {
	m.mu.Lock()
	local := cloneActive(m.active)
	m.mu.Unlock()
	if local != nil {
		return local
	}
	if mode != ModeGitHub {
		return nil
	}
	workflow := workflowName(m.cfg.Env("OPL_INSTANCE_UPGRADE_WORKFLOW"))
	path := "/repos/" + strings.Trim(m.cfg.Env("OPL_INSTANCE_UPGRADE_REPO"), "/") + "/actions/workflows/" + url.PathEscape(workflow) + "/runs?branch=main&event=workflow_dispatch&per_page=10"
	var response struct {
		WorkflowRuns []workflowRun `json:"workflow_runs"`
	}
	if err := m.githubJSON(ctx, path, &response); err != nil {
		return nil
	}
	for _, run := range response.WorkflowRuns {
		if run.Status == "queued" || run.Status == "in_progress" {
			started, _ := time.Parse(time.RFC3339, run.Created)
			return &ActiveOperation{Kind: "update", TargetVersion: "", Status: run.Status, Message: "Instance workflow is running", WorkflowURL: run.HTMLURL, StartedAt: started}
		}
	}
	return nil
}

func (m *Manager) releases(ctx context.Context, force bool) (ReleaseInfo, []ReleaseInfo, bool, error) {
	m.mu.Lock()
	if !force && !m.cache.at.IsZero() && m.cfg.Now().Sub(m.cache.at) < releaseCacheTTL {
		latest, releases := m.cache.latest, append([]ReleaseInfo(nil), m.cache.releases...)
		m.mu.Unlock()
		return latest, releases, true, nil
	}
	m.mu.Unlock()
	var latestRaw githubRelease
	if err := m.githubJSON(ctx, "/repos/"+m.cfg.ReleaseRepo+"/releases/latest", &latestRaw); err != nil {
		return ReleaseInfo{}, nil, false, err
	}
	var listRaw []githubRelease
	if err := m.githubJSON(ctx, "/repos/"+m.cfg.ReleaseRepo+"/releases?per_page=20", &listRaw); err != nil {
		return ReleaseInfo{}, nil, false, err
	}
	latest := convertRelease(latestRaw)
	if latestRaw.Draft || latestRaw.Prerelease || !validReleaseTag(latest.TagName) {
		return ReleaseInfo{}, nil, false, &Error{Code: "release_invalid", Message: "GitHub latest release has an invalid version tag"}
	}
	releases := make([]ReleaseInfo, 0, 20)
	for _, raw := range listRaw {
		if raw.Draft || raw.Prerelease || !validReleaseTag(raw.TagName) {
			continue
		}
		releases = append(releases, convertRelease(raw))
	}
	if _, ok := findRelease(releases, latest.TagName); !ok {
		releases = append([]ReleaseInfo{latest}, releases...)
	}
	m.mu.Lock()
	sort.SliceStable(releases, func(i, j int) bool { return compareVersions(releases[i].TagName, releases[j].TagName) > 0 })
	m.cache = releaseCache{at: m.cfg.Now(), latest: latest, releases: releases}
	m.mu.Unlock()
	return latest, releases, false, nil
}

func (m *Manager) githubJSON(ctx context.Context, path string, target any) error {
	endpoint, err := m.endpoint(path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "opl-cloud-system-updater")
	response, err := m.cfg.HTTPClient.Do(req)
	if err != nil {
		return &Error{Code: "release_unavailable", Message: err.Error()}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &Error{Code: "release_unavailable", Message: "GitHub release API returned " + response.Status}
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(target); err != nil {
		return &Error{Code: "release_invalid", Message: err.Error()}
	}
	return nil
}

func (m *Manager) endpoint(path string) (string, error) {
	base, err := url.Parse(strings.TrimRight(m.cfg.BaseURL, "/"))
	if err != nil || !m.allowedURL(base) {
		return "", &Error{Code: "release_host_rejected", Message: "release API host is not allowlisted"}
	}
	joined := strings.TrimRight(base.String(), "/") + "/" + strings.TrimLeft(path, "/")
	return joined, nil
}

func (m *Manager) dispatchWorkflow(ctx context.Context, target string) (string, error) {
	repo := strings.Trim(m.cfg.Env("OPL_INSTANCE_UPGRADE_REPO"), "/")
	workflow := workflowName(m.cfg.Env("OPL_INSTANCE_UPGRADE_WORKFLOW"))
	endpoint, err := m.endpoint("/repos/" + repo + "/actions/workflows/" + url.PathEscape(workflow) + "/dispatches")
	if err != nil {
		return "", err
	}
	payload := map[string]any{"ref": "main", "inputs": map[string]string{"installation_mode": "upgrade", "release_tag": target}}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(m.cfg.Env("OPL_INSTANCE_UPGRADE_TOKEN")))
	req.Header.Set("Content-Type", "application/json")
	response, err := m.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", &Error{Code: "workflow_dispatch_failed", Message: err.Error()}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", &Error{Code: "workflow_dispatch_failed", Message: "Instance workflow dispatch returned " + response.Status}
	}
	return "https://github.com/" + repo + "/actions/workflows/" + workflow, nil
}

func (m *Manager) applyRelease(ctx context.Context, release ReleaseInfo) error {
	// The release API payload is fetched again so the exact asset URLs and
	// checksums remain bound to the selected tag after cache expiry.
	var raw githubRelease
	if err := m.githubJSON(ctx, "/repos/"+m.cfg.ReleaseRepo+"/releases/tags/"+url.PathEscape(release.TagName), &raw); err != nil {
		return err
	}
	if raw.TagName != release.TagName || raw.Draft || raw.Prerelease {
		return &Error{Code: "release_invalid", Message: "release does not match selected tag"}
	}
	var sumsURL, binaryURL string
	for _, asset := range raw.Assets {
		switch asset.Name {
		case "SHA256SUMS":
			sumsURL = asset.URL
		case "opl-cloud-linux-" + runtime.GOARCH + ".tar.gz":
			binaryURL = asset.URL
		}
	}
	if sumsURL == "" || binaryURL == "" {
		return &Error{Code: "release_asset_missing", Message: "release is missing the platform binary or SHA256SUMS"}
	}
	sums, err := m.downloadAsset(ctx, sumsURL, 2<<20)
	if err != nil {
		return err
	}
	archiveBytes, err := m.downloadAsset(ctx, binaryURL, maxDownloadBytes)
	if err != nil {
		return err
	}
	want, ok := checksumFor(sums, "opl-cloud-linux-"+runtime.GOARCH+".tar.gz")
	if !ok {
		return &Error{Code: "checksum_missing", Message: "SHA256SUMS has no platform archive entry"}
	}
	hash := sha256.Sum256(archiveBytes)
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(hash[:])), []byte(want)) != 1 {
		return &Error{Code: "checksum_mismatch", Message: "release archive checksum mismatch"}
	}
	binary, err := extractBinary(archiveBytes)
	if err != nil {
		return err
	}
	if err := atomicInstall(m.cfg.ActiveBinPath, binary, release.TagName); err != nil {
		return &Error{Code: "install_failed", Message: err.Error()}
	}
	return nil
}

func (m *Manager) downloadAsset(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || !m.allowedURL(parsed) {
		return nil, &Error{Code: "release_host_rejected", Message: "release asset host is not allowlisted"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "opl-cloud-system-updater")
	response, err := m.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, &Error{Code: "release_download_failed", Message: err.Error()}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &Error{Code: "release_download_failed", Message: "release asset returned " + response.Status}
	}
	if response.ContentLength > limit {
		return nil, &Error{Code: "release_too_large", Message: "release asset exceeds the maximum size"}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, &Error{Code: "release_download_failed", Message: err.Error()}
	}
	if int64(len(data)) > limit {
		return nil, &Error{Code: "release_too_large", Message: "release asset exceeds the maximum size"}
	}
	return data, nil
}

func extractBinary(data []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, &Error{Code: "archive_invalid", Message: err.Error()}
	}
	defer reader.Close()
	tarReader := tar.NewReader(io.LimitReader(reader, maxDownloadBytes+1))
	var binary []byte
	count := 0
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, &Error{Code: "archive_invalid", Message: err.Error()}
		}
		count++
		if count > 1 || header.Typeflag != tar.TypeReg || header.Name != "opl-cloud" || header.Size <= 0 || header.Size > maxDownloadBytes {
			return nil, &Error{Code: "archive_invalid", Message: "archive must contain one regular opl-cloud binary"}
		}
		binary, err = io.ReadAll(io.LimitReader(tarReader, maxDownloadBytes+1))
		if err != nil || int64(len(binary)) != header.Size {
			return nil, &Error{Code: "archive_invalid", Message: "binary payload is invalid"}
		}
	}
	if count != 1 || len(binary) == 0 {
		return nil, &Error{Code: "archive_invalid", Message: "archive does not contain exactly one binary"}
	}
	return binary, nil
}

func atomicInstall(active string, binary []byte, expectedVersion string) error {
	dir := filepath.Dir(active)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".opl-cloud-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(binary); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if version, sha := binaryIdentity(tmpPath); version != expectedVersion || !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) {
		return errors.New("release binary identity does not match the selected version")
	}
	backup := active + ".backup"
	if err := os.Rename(active, backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmpPath, active); err != nil {
		_ = os.Rename(backup, active)
		return err
	}
	return nil
}

func atomicRestore(active, backup string) error {
	old := active + ".rollback-old"
	if err := os.Rename(active, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(backup, active); err != nil {
		_ = os.Rename(old, active)
		return err
	}
	_ = os.Remove(old)
	return nil
}

func checksumFor(data []byte, name string) (string, bool) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[len(fields)-1] == name && len(fields[0]) == sha256.Size*2 {
			if _, err := hex.DecodeString(fields[0]); err == nil {
				return strings.ToLower(fields[0]), true
			}
		}
	}
	return "", false
}

func convertRelease(value githubRelease) ReleaseInfo {
	published, _ := time.Parse(time.RFC3339, value.PublishedAt)
	return ReleaseInfo{TagName: value.TagName, Name: value.Name, Body: value.Body, PublishedAt: published.UTC(), HTMLURL: value.HTMLURL}
}
func validReleaseTag(value string) bool { return releasePattern.MatchString(value) }

func compareVersions(a, b string) int {
	parse := func(value string) [3]int {
		var out [3]int
		parts := strings.Split(strings.TrimPrefix(value, "v"), ".")
		for i := 0; i < len(parts) && i < 3; i++ {
			out[i], _ = strconv.Atoi(parts[i])
		}
		return out
	}
	left, right := parse(a), parse(b)
	for i := range left {
		if left[i] < right[i] {
			return -1
		}
		if left[i] > right[i] {
			return 1
		}
	}
	return 0
}
func findRelease(releases []ReleaseInfo, tag string) (ReleaseInfo, bool) {
	for _, release := range releases {
		if release.TagName == tag {
			return release, true
		}
	}
	return ReleaseInfo{}, false
}
func fileExists(path string) bool { _, err := os.Stat(path); return err == nil }
func warningOr(warning, fallback string) string {
	if warning != "" {
		return warning
	}
	return fallback
}
func workflowName(value string) string {
	name := strings.TrimSpace(value)
	if name == "" {
		return defaultWorkflow
	}
	return name
}
func cloneActive(value *ActiveOperation) *ActiveOperation {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (m *Manager) allowedURL(value *url.URL) bool {
	if value == nil || value.User != nil {
		return false
	}
	if value.Scheme == "https" && allowedHosts[value.Hostname()] {
		return true
	}
	base, _ := url.Parse(m.cfg.BaseURL)
	return base != nil && (base.Hostname() == "localhost" || base.Hostname() == "127.0.0.1") && value.Hostname() == base.Hostname() && value.Port() == base.Port() && value.Scheme == base.Scheme
}

func (m *Manager) needsRestart() bool {
	if m.cfg.ActiveBinPath == "" || m.cfg.RunningVersion == "" {
		return false
	}
	version, sha := binaryIdentity(m.cfg.ActiveBinPath)
	return version != "" && (version != m.cfg.RunningVersion || sha != m.cfg.RunningSHA)
}

func binaryIdentity(path string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, path, "version", "--json").Output()
	if err != nil {
		return "", ""
	}
	var identity struct {
		Version string `json:"version"`
		SHA     string `json:"sha"`
	}
	if json.Unmarshal(data, &identity) != nil {
		return "", ""
	}
	return strings.TrimSpace(identity.Version), strings.TrimSpace(identity.SHA)
}
