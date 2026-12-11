package sysupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type sysupdateFixture struct {
	t                *testing.T
	server           *httptest.Server
	latest           githubRelease
	releases         []githubRelease
	releasesETag     string
	releasesStatus   int
	lastIfNoneMatch  string
	assets           map[string][]byte
	workflowRuns     []workflowRun
	workflowRunsAuth string
	dispatchBody     []byte
	dispatchAuth     string
	requestCounts    map[string]int
	blockTag         <-chan struct{}
	tagStarted       chan<- struct{}
	tagStartedOnce   sync.Once
}

func newSysupdateFixture(t *testing.T, latest githubRelease, releases []githubRelease) *sysupdateFixture {
	t.Helper()
	fixture := &sysupdateFixture{
		t:             t,
		latest:        latest,
		releases:      releases,
		assets:        make(map[string][]byte),
		requestCounts: make(map[string]int),
	}
	fixture.server = httptest.NewServer(http.HandlerFunc(fixture.handler))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *sysupdateFixture) handler(w http.ResponseWriter, r *http.Request) {
	f.requestCounts[r.Method+" "+r.URL.Path]++
	if r.Method == http.MethodGet && r.URL.Path == "/repos/cloud/releases/latest" {
		writeSysupdateJSON(w, f.latest)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/repos/cloud/releases" {
		f.lastIfNoneMatch = r.Header.Get("If-None-Match")
		if f.releasesStatus != 0 {
			w.WriteHeader(f.releasesStatus)
			return
		}
		if f.releasesETag != "" {
			w.Header().Set("ETag", f.releasesETag)
			if f.lastIfNoneMatch == f.releasesETag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		writeSysupdateJSON(w, f.releases)
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/cloud/releases/tags/") {
		if f.tagStarted != nil {
			f.tagStartedOnce.Do(func() { close(f.tagStarted) })
		}
		if f.blockTag != nil {
			<-f.blockTag
		}
		tag := strings.TrimPrefix(r.URL.Path, "/repos/cloud/releases/tags/")
		for _, release := range append([]githubRelease{f.latest}, f.releases...) {
			if release.TagName == tag {
				writeSysupdateJSON(w, release)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dispatches") {
		f.dispatchBody, _ = io.ReadAll(r.Body)
		f.dispatchAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs") {
		f.workflowRunsAuth = r.Header.Get("Authorization")
		writeSysupdateJSON(w, struct {
			WorkflowRuns []workflowRun `json:"workflow_runs"`
		}{WorkflowRuns: f.workflowRuns})
		return
	}
	if r.Method == http.MethodGet {
		name := filepath.Base(r.URL.Path)
		if value, ok := f.assets[name]; ok {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(value)
			return
		}
	}
	http.NotFound(w, r)
}

func writeSysupdateJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func sysupdateRelease(tag string) githubRelease {
	return githubRelease{
		TagName:     tag,
		Name:        "Cloud " + tag,
		Body:        "release notes for " + tag,
		PublishedAt: "2026-12-01T00:00:00Z",
		HTMLURL:     "https://github.com/gaofeng21cn/one-person-lab-cloud/releases/tag/" + tag,
	}
}

func (f *sysupdateFixture) addAssets(release *githubRelease, archive, sums []byte) {
	archiveName := "opl-cloud-linux-" + runtime.GOARCH + ".tar.gz"
	f.assets["SHA256SUMS"] = sums
	f.assets[archiveName] = archive
	release.Assets = []githubAsset{
		{Name: "SHA256SUMS", URL: f.server.URL + "/assets/SHA256SUMS"},
		{Name: archiveName, URL: f.server.URL + "/assets/" + archiveName},
	}
}

func sysupdateEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func sysupdateClock(value time.Time) (func() time.Time, func(time.Time)) {
	var mu sync.Mutex
	now := value
	read := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	set := func(next time.Time) {
		mu.Lock()
		now = next
		mu.Unlock()
	}
	return read, set
}

func sysupdateBinary(version, sourceSHA string) []byte {
	return []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"version\" ] && [ \"$2\" = \"--json\" ]; then\nprintf '{\"version\":\"%s\",\"sha\":\"%s\"}\\n'\nelse\nexit 1\nfi\n", version, sourceSHA))
}

func writeSysupdateBinary(t *testing.T, path string, version, sourceSHA string) []byte {
	t.Helper()
	data := sysupdateBinary(version, sourceSHA)
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatalf("write active binary: %v", err)
	}
	return data
}

func sysupdateArchive(t *testing.T, name string, binary []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	if err := tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(binary)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tarWriter.Write(binary); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buffer.Bytes()
}

func emptySysupdateArchive(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("close empty tar: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close empty gzip: %v", err)
	}
	return buffer.Bytes()
}

func checksumLine(archiveName string, archive []byte) []byte {
	hash := sha256.Sum256(archive)
	return []byte(hex.EncodeToString(hash[:]) + "  " + archiveName + "\n")
}

func sysupdateErrorCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var updateErr *Error
	if errors.As(err, &updateErr) {
		return updateErr.Code
	}
	return ""
}

func inPlaceConfig(path string, env func(string) string, now func() time.Time) Config {
	return Config{
		Env:            env,
		BaseURL:        "",
		ReleaseRepo:    "cloud",
		ActiveBinPath:  path,
		RunningVersion: "v0.1.0",
		RunningSHA:     strings.Repeat("a", 40),
		BuildType:      "release",
		Now:            now,
	}
}

func TestManagerRejectsNonAllowlistedReleaseHosts(t *testing.T) {
	manager := New(Config{BaseURL: "https://evil.example"})
	for _, raw := range []string{"https://evil.example/releases/latest", "http://github.com/releases/latest", "https://user:pass@github.com/releases/latest"} {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if manager.allowedURL(parsed) {
			t.Fatalf("allowedURL accepted %q", raw)
		}
	}
	if _, err := manager.endpoint("/repos/cloud/releases/latest"); sysupdateErrorCode(t, err) != "release_host_rejected" {
		t.Fatalf("endpoint error=%v, want release_host_rejected", err)
	}
	if _, err := manager.downloadAsset(context.Background(), "https://evil.example/archive", 1024); sysupdateErrorCode(t, err) != "release_host_rejected" {
		t.Fatalf("download error=%v, want release_host_rejected", err)
	}
}

func TestManagerStatusCachesReleasesAndComputesRollbackVersions(t *testing.T) {
	latest := sysupdateRelease("v0.3.0")
	fixture := newSysupdateFixture(t, latest, []githubRelease{
		sysupdateRelease("v0.3.0"),
		sysupdateRelease("v0.2.0"),
		sysupdateRelease("v0.1.9"),
		sysupdateRelease("v0.1.5"),
		sysupdateRelease("v0.1.0"),
		func() githubRelease { release := sysupdateRelease("v0.9.0"); release.Prerelease = true; return release }(),
		func() githubRelease { release := sysupdateRelease("v0.8.0"); release.Draft = true; return release }(),
	})
	now, setNow := sysupdateClock(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	config := inPlaceConfig(filepath.Join(t.TempDir(), "opl-cloud"), sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeInPlace}), now)
	config.RunningVersion = "v0.2.0"
	manager := New(config)
	manager.cfg.BaseURL = fixture.server.URL

	first, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("first status: %v", err)
	}
	if first.Cached || first.LatestVersion != "v0.3.0" || !first.HasUpdate {
		t.Fatalf("first status=%+v", first)
	}
	if got := []string{first.RollbackVersions[0].TagName, first.RollbackVersions[1].TagName, first.RollbackVersions[2].TagName}; !equalStrings(got, []string{"v0.1.9", "v0.1.5", "v0.1.0"}) {
		t.Fatalf("rollback versions=%v", got)
	}
	second, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("cached status: %v", err)
	}
	if !second.Cached {
		t.Fatalf("second status=%+v, want cached", second)
	}
	if got := fixture.requestCounts["GET /repos/cloud/releases"]; got != 1 {
		t.Fatalf("releases calls=%d, want 1 while cached", got)
	}
	if got := fixture.requestCounts["GET /repos/cloud/releases/latest"]; got != 0 {
		t.Fatalf("releases/latest calls=%d, want 0", got)
	}
	forced, err := manager.Status(context.Background(), true)
	if err != nil {
		t.Fatalf("forced status: %v", err)
	}
	if forced.Cached || fixture.requestCounts["GET /repos/cloud/releases"] != 2 {
		t.Fatalf("forced status=%+v calls=%d", forced, fixture.requestCounts["GET /repos/cloud/releases"])
	}
	setNow(time.Date(2026, 12, 2, 0, 21, 0, 0, time.UTC))
	expired, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("expired status: %v", err)
	}
	if expired.Cached || fixture.requestCounts["GET /repos/cloud/releases"] != 3 {
		t.Fatalf("expired status=%+v calls=%d", expired, fixture.requestCounts["GET /repos/cloud/releases"])
	}
}

func TestManagerInPlaceUpdateVerifiesAndAtomicallyInstallsBinary(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "opl-cloud")
	initial := writeSysupdateBinary(t, active, "v0.1.0", strings.Repeat("a", 40))
	updated := sysupdateBinary("v0.2.0", strings.Repeat("b", 40))
	archiveName := "opl-cloud-linux-" + runtime.GOARCH + ".tar.gz"
	archive := sysupdateArchive(t, "opl-cloud", updated)
	latest := sysupdateRelease("v0.2.0")
	fixture := newSysupdateFixture(t, latest, []githubRelease{latest})
	fixture.addAssets(&fixture.latest, archive, checksumLine(archiveName, archive))
	fixture.releases[0].Assets = fixture.latest.Assets
	manager := New(inPlaceConfig(active, sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeInPlace}), time.Now))
	manager.cfg.BaseURL = fixture.server.URL

	result, err := manager.Update(context.Background(), "")
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if result.Status != "applied" || !result.NeedRestart || result.TargetVersion != "v0.2.0" {
		t.Fatalf("result=%+v", result)
	}
	got, err := os.ReadFile(active)
	if err != nil || !bytes.Equal(got, updated) {
		t.Fatalf("active binary changed=%v equal=%v", err, bytes.Equal(got, updated))
	}
	backup, err := os.ReadFile(active + ".backup")
	if err != nil || !bytes.Equal(backup, initial) {
		t.Fatalf("backup binary changed=%v equal=%v", err, bytes.Equal(backup, initial))
	}
	status, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("status after update: %v", err)
	}
	if !status.NeedRestart || !status.BackupAvailable {
		t.Fatalf("status after update=%+v", status)
	}
}

func TestManagerInPlaceUpdateRejectsChecksumAndArchiveFailures(t *testing.T) {
	tests := []struct {
		name      string
		archive   func(*testing.T) []byte
		sums      func(string, []byte) []byte
		wantError string
	}{
		{
			name: "checksum mismatch",
			archive: func(t *testing.T) []byte {
				return sysupdateArchive(t, "opl-cloud", sysupdateBinary("v0.2.0", strings.Repeat("b", 40)))
			},
			sums: func(name string, archive []byte) []byte {
				return []byte(strings.Repeat("0", 64) + "  " + name + "\n")
			},
			wantError: "checksum_mismatch",
		},
		{
			name: "tar path traversal",
			archive: func(t *testing.T) []byte {
				return sysupdateArchive(t, "../opl-cloud", sysupdateBinary("v0.2.0", strings.Repeat("b", 40)))
			},
			sums:      func(name string, archive []byte) []byte { return checksumLine(name, archive) },
			wantError: "archive_invalid",
		},
		{
			name:      "missing opl-cloud member",
			archive:   emptySysupdateArchive,
			sums:      func(name string, archive []byte) []byte { return checksumLine(name, archive) },
			wantError: "archive_invalid",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			active := filepath.Join(dir, "opl-cloud")
			writeSysupdateBinary(t, active, "v0.1.0", strings.Repeat("a", 40))
			archive := tc.archive(t)
			latest := sysupdateRelease("v0.2.0")
			fixture := newSysupdateFixture(t, latest, []githubRelease{latest})
			archiveName := "opl-cloud-linux-" + runtime.GOARCH + ".tar.gz"
			fixture.addAssets(&fixture.latest, archive, tc.sums(archiveName, archive))
			fixture.releases[0].Assets = fixture.latest.Assets
			manager := New(inPlaceConfig(active, sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeInPlace}), time.Now))
			manager.cfg.BaseURL = fixture.server.URL
			_, err := manager.Update(context.Background(), "")
			if got := sysupdateErrorCode(t, err); got != tc.wantError {
				t.Fatalf("error=%v code=%q, want %q", err, got, tc.wantError)
			}
			if _, statErr := os.Stat(active + ".backup"); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("failed update left a backup, stat error=%v", statErr)
			}
		})
	}
}

func TestManagerInPlaceRollbackRestoresBackupAndAppliesExplicitVersion(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "opl-cloud")
	initial := writeSysupdateBinary(t, active, "v0.1.0", strings.Repeat("a", 40))
	updated := sysupdateBinary("v0.2.0", strings.Repeat("b", 40))
	older := sysupdateBinary("v0.1.5", strings.Repeat("c", 40))
	archiveName := "opl-cloud-linux-" + runtime.GOARCH + ".tar.gz"
	latest := sysupdateRelease("v0.2.0")
	olderRelease := sysupdateRelease("v0.1.5")
	fixture := newSysupdateFixture(t, latest, []githubRelease{latest, olderRelease})
	latestArchive := sysupdateArchive(t, "opl-cloud", updated)
	olderArchive := sysupdateArchive(t, "opl-cloud", older)
	fixture.addAssets(&fixture.latest, latestArchive, checksumLine(archiveName, latestArchive))
	fixture.releases[0].Assets = fixture.latest.Assets
	fixture.assets["SHA256SUMS-v0.1.5"] = checksumLine(archiveName, olderArchive)
	fixture.assets[archiveName+"-v0.1.5"] = olderArchive
	fixture.releases[1].Assets = []githubAsset{
		{Name: "SHA256SUMS", URL: fixture.server.URL + "/assets/SHA256SUMS-v0.1.5"},
		{Name: archiveName, URL: fixture.server.URL + "/assets/" + archiveName + "-v0.1.5"},
	}
	manager := New(inPlaceConfig(active, sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeInPlace}), time.Now))
	manager.cfg.BaseURL = fixture.server.URL
	if _, err := manager.Update(context.Background(), ""); err != nil {
		t.Fatalf("update before rollback: %v", err)
	}
	result, err := manager.Rollback(context.Background(), "")
	if err != nil || result.TargetVersion != "v0.1.0" || !result.NeedRestart {
		t.Fatalf("backup rollback result=%+v error=%v", result, err)
	}
	got, err := os.ReadFile(active)
	if err != nil || !bytes.Equal(got, initial) {
		t.Fatalf("restored active binary error=%v equal=%v", err, bytes.Equal(got, initial))
	}
	if _, err := os.Stat(active + ".backup"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup should be consumed, stat error=%v", err)
	}
	result, err = manager.Rollback(context.Background(), "v0.1.5")
	if err != nil || result.TargetVersion != "v0.1.5" || !result.NeedRestart {
		t.Fatalf("explicit rollback result=%+v error=%v", result, err)
	}
	if version, _ := binaryIdentity(active); version != "v0.1.5" {
		t.Fatalf("explicit rollback active version=%q", version)
	}
}

func TestManagerPrepareRestartUsesInjectedExitAndRejectsOtherModes(t *testing.T) {
	exited := make(chan int, 1)
	manager := New(Config{
		Env:            sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeInPlace}),
		ActiveBinPath:  filepath.Join(t.TempDir(), "opl-cloud"),
		RunningVersion: "v0.1.0",
		Now:            time.Now,
		Exit:           func(code int) { exited <- code },
	})
	restart, err := manager.PrepareRestart()
	if err != nil {
		t.Fatalf("prepare restart: %v", err)
	}
	restart()
	select {
	case code := <-exited:
		if code != 0 {
			t.Fatalf("exit code=%d, want 0", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("injected exit was not called asynchronously")
	}
	readonly := New(Config{Env: sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeReadonly})})
	if _, err := readonly.PrepareRestart(); sysupdateErrorCode(t, err) != "restart_unsupported" {
		t.Fatalf("readonly restart error=%v", err)
	}
}

func TestManagerGitHubWorkflowDispatchAndActiveRunReadback(t *testing.T) {
	latest := sysupdateRelease("v0.2.0")
	fixture := newSysupdateFixture(t, latest, []githubRelease{latest, sysupdateRelease("v0.0.9")})
	now, setNow := sysupdateClock(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	values := map[string]string{
		"OPL_SYSTEM_UPDATE_MODE":        ModeGitHub,
		"OPL_INSTANCE_UPGRADE_REPO":     "org/instance",
		"OPL_INSTANCE_UPGRADE_TOKEN":    "token-1",
		"OPL_INSTANCE_UPGRADE_WORKFLOW": "install-upgrade.yml",
	}
	manager := New(Config{Env: sysupdateEnv(values), BaseURL: fixture.server.URL, ReleaseRepo: "cloud", RunningVersion: "v0.1.0", Now: now})
	result, err := manager.Update(context.Background(), "")
	if err != nil || result.Status != "dispatched" || result.WorkflowURL == "" {
		t.Fatalf("dispatch result=%+v error=%v", result, err)
	}
	var payload struct {
		Ref    string            `json:"ref"`
		Inputs map[string]string `json:"inputs"`
	}
	if err := json.Unmarshal(fixture.dispatchBody, &payload); err != nil {
		t.Fatalf("dispatch payload: %v", err)
	}
	if payload.Ref != "main" || payload.Inputs["installation_mode"] != "upgrade" || payload.Inputs["release_tag"] != "v0.2.0" || payload.Inputs["allow_downgrade"] != "" || fixture.dispatchAuth != "Bearer token-1" {
		t.Fatalf("dispatch payload=%+v auth=%q", payload, fixture.dispatchAuth)
	}

	// Optimistic readback during webhook registration gap (empty /runs).
	optimistic, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("optimistic status: %v", err)
	}
	if optimistic.ActiveOperation == nil || optimistic.ActiveOperation.Status != "dispatched" || optimistic.ActiveOperation.TargetVersion != "v0.2.0" {
		t.Fatalf("optimistic status=%+v", optimistic.ActiveOperation)
	}
	if fixture.workflowRunsAuth != "Bearer token-1" {
		t.Fatalf("workflow status auth=%q, want Bearer token-1", fixture.workflowRunsAuth)
	}

	// Duplicate Update for same target is refused while within dedup/grace window.
	if _, err := manager.Update(context.Background(), "v0.2.0"); sysupdateErrorCode(t, err) != "update_in_progress" {
		t.Fatalf("duplicate dispatch error=%v, want update_in_progress", err)
	}

	// Once GitHub registers the queued run, Status preserves targetVersion during grace window.
	fixture.workflowRuns = []workflowRun{{Status: "queued", HTMLURL: "https://github.com/org/instance/actions/runs/42", Created: "2026-12-03T00:00:02Z"}}
	queuedStatus, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("queued status: %v", err)
	}
	if queuedStatus.ActiveOperation == nil || queuedStatus.ActiveOperation.Status != "queued" || queuedStatus.ActiveOperation.TargetVersion != "v0.2.0" || queuedStatus.ActiveOperation.WorkflowURL != fixture.workflowRuns[0].HTMLURL {
		t.Fatalf("queued status=%+v", queuedStatus.ActiveOperation)
	}

	// Transitions cleanly to in_progress and blocks concurrent Update / Rollback.
	fixture.workflowRuns[0].Status = "in_progress"
	status, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("workflow status: %v", err)
	}
	if status.UpdateMode != ModeGitHub || status.ActiveOperation == nil || status.ActiveOperation.Status != "in_progress" || status.ActiveOperation.WorkflowURL != fixture.workflowRuns[0].HTMLURL {
		t.Fatalf("workflow status=%+v", status)
	}
	if _, err := manager.Update(context.Background(), ""); sysupdateErrorCode(t, err) != "update_in_progress" {
		t.Fatalf("overlapping update error=%v, want update_in_progress", err)
	}
	if _, err := manager.Rollback(context.Background(), "v0.0.9"); sysupdateErrorCode(t, err) != "update_in_progress" {
		t.Fatalf("overlapping rollback error=%v, want update_in_progress", err)
	}

	// Once workflow finishes and grace window elapses, Rollback passes allow_downgrade=true.
	fixture.workflowRuns[0].Status = "completed"
	setNow(now().Add(dispatchGraceWindow + time.Second))
	cleared, err := manager.Status(context.Background(), false)
	if err != nil || cleared.ActiveOperation != nil {
		t.Fatalf("cleared status=%+v err=%v", cleared.ActiveOperation, err)
	}
	rollbackResult, err := manager.Rollback(context.Background(), "v0.0.9")
	if err != nil || rollbackResult.Status != "dispatched" {
		t.Fatalf("rollback result=%+v err=%v", rollbackResult, err)
	}
	if err := json.Unmarshal(fixture.dispatchBody, &payload); err != nil {
		t.Fatalf("rollback payload: %v", err)
	}
	if payload.Inputs["release_tag"] != "v0.0.9" || payload.Inputs["allow_downgrade"] != "true" {
		t.Fatalf("rollback inputs=%+v", payload.Inputs)
	}
	fixture.workflowRuns = nil
	if _, err := manager.Rollback(context.Background(), "v0.0.9"); sysupdateErrorCode(t, err) != "update_in_progress" {
		t.Fatalf("duplicate rollback error=%v, want update_in_progress", err)
	}
}

func TestManagerReleasesUsesETag304AndStaleCacheFallback(t *testing.T) {
	latest := sysupdateRelease("v0.4.0")
	fixture := newSysupdateFixture(t, latest, []githubRelease{latest, sysupdateRelease("v0.2.0")})
	fixture.releasesETag = `W/"rel-v040"`
	now, setNow := sysupdateClock(time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC))
	manager := New(Config{
		Env:            sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeReadonly}),
		BaseURL:        fixture.server.URL,
		ReleaseRepo:    "cloud",
		RunningVersion: "v0.3.0",
		Now:            now,
	})

	first, err := manager.Status(context.Background(), false)
	if err != nil || first.LatestVersion != "v0.4.0" || !first.HasUpdate || first.Cached {
		t.Fatalf("first status=%+v err=%v", first, err)
	}
	forced, err := manager.Status(context.Background(), true)
	if err != nil || forced.LatestVersion != "v0.4.0" || forced.Cached || fixture.lastIfNoneMatch != `W/"rel-v040"` {
		t.Fatalf("forced 304 status=%+v ifNoneMatch=%q err=%v", forced, fixture.lastIfNoneMatch, err)
	}

	// Expire TTL and simulate GitHub 503; stale cache preserves LatestVersion & RollbackVersions with a warning.
	setNow(now().Add(releaseCacheTTL + time.Minute))
	fixture.releasesStatus = http.StatusServiceUnavailable
	degraded, err := manager.Status(context.Background(), false)
	if err != nil {
		t.Fatalf("degraded status err=%v", err)
	}
	if degraded.LatestVersion != "v0.4.0" || !degraded.HasUpdate || !degraded.Cached || degraded.Warning == "" || len(degraded.RollbackVersions) != 1 {
		t.Fatalf("degraded status=%+v", degraded)
	}
}

func TestManagerGitHubModeDegradesToReadonlyWithoutInstanceConfiguration(t *testing.T) {
	latest := sysupdateRelease("v0.2.0")
	fixture := newSysupdateFixture(t, latest, []githubRelease{latest})
	manager := New(Config{
		Env:            sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeGitHub}),
		BaseURL:        fixture.server.URL,
		ReleaseRepo:    "cloud",
		RunningVersion: "v0.1.0",
		Now:            time.Now,
	})
	status, err := manager.Status(context.Background(), false)
	if err != nil || status.UpdateMode != ModeReadonly || !strings.Contains(status.Warning, "github_workflow requires") {
		t.Fatalf("degraded status=%+v error=%v", status, err)
	}
	if _, err := manager.Update(context.Background(), ""); sysupdateErrorCode(t, err) != "readonly_mode" {
		t.Fatalf("degraded update error=%v", err)
	}
}

func TestManagerReadonlyRefusesWritesAndProvidesUpgradeHint(t *testing.T) {
	latest := sysupdateRelease("v0.2.0")
	fixture := newSysupdateFixture(t, latest, []githubRelease{latest})
	manager := New(Config{
		Env:            sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeReadonly}),
		BaseURL:        fixture.server.URL,
		ReleaseRepo:    "cloud",
		RunningVersion: "v0.1.0",
		Now:            time.Now,
	})
	status, err := manager.Status(context.Background(), false)
	if err != nil || status.UpdateMode != ModeReadonly || !strings.Contains(status.UpgradeCommandHint, "gh workflow run install-upgrade.yml") {
		t.Fatalf("readonly status=%+v error=%v", status, err)
	}
	if _, err := manager.Update(context.Background(), ""); sysupdateErrorCode(t, err) != "readonly_mode" {
		t.Fatalf("readonly update error=%v", err)
	}
	if _, err := manager.Rollback(context.Background(), "v0.1.0"); sysupdateErrorCode(t, err) != "readonly_mode" {
		t.Fatalf("readonly rollback error=%v", err)
	}
}

func TestManagerPreventsOverlappingUpdateAndRollback(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "opl-cloud")
	writeSysupdateBinary(t, active, "v0.1.0", strings.Repeat("a", 40))
	archiveName := "opl-cloud-linux-" + runtime.GOARCH + ".tar.gz"
	archive := sysupdateArchive(t, "opl-cloud", sysupdateBinary("v0.2.0", strings.Repeat("b", 40)))
	latest := sysupdateRelease("v0.2.0")
	fixture := newSysupdateFixture(t, latest, []githubRelease{latest})
	fixture.addAssets(&fixture.latest, archive, checksumLine(archiveName, archive))
	fixture.releases[0].Assets = fixture.latest.Assets
	block := make(chan struct{})
	started := make(chan struct{})
	fixture.blockTag, fixture.tagStarted = block, started
	manager := New(inPlaceConfig(active, sysupdateEnv(map[string]string{"OPL_SYSTEM_UPDATE_MODE": ModeInPlace}), time.Now))
	manager.cfg.BaseURL = fixture.server.URL
	firstDone := make(chan error, 1)
	go func() {
		_, err := manager.Update(context.Background(), "")
		firstDone <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first update did not reach release tag request")
	}
	if _, err := manager.Rollback(context.Background(), "v0.2.0"); sysupdateErrorCode(t, err) != "update_in_progress" {
		t.Fatalf("overlapping rollback error=%v", err)
	}
	close(block)
	if err := <-firstDone; err != nil {
		t.Fatalf("first update: %v", err)
	}
}

func TestValidReleaseTagAndSemVerComparison(t *testing.T) {
	for _, valid := range []string{"v0.1.66", "v1.0.0", "v2.10.3"} {
		if !validReleaseTag(valid) {
			t.Fatalf("validReleaseTag(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"v01.0.0", "1.0.0", "v1.0", "v1.0.0-rc1"} {
		if validReleaseTag(invalid) {
			t.Fatalf("validReleaseTag(%q) = true, want false", invalid)
		}
	}
	if compareVersions("v1.0.0", "v0.99.99") != 1 {
		t.Fatalf("compareVersions(v1.0.0, v0.99.99) = %d, want 1", compareVersions("v1.0.0", "v0.99.99"))
	}
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
