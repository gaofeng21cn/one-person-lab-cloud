package build

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

func archiveEntry(t *testing.T, name string, kind byte, body string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(body)), Typeflag: kind}); err != nil {
		t.Fatal(err)
	}
	if kind == tar.TypeReg {
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestExtractRejectsTraversalAndLinks(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind byte
	}{
		{name: "../escape", kind: tar.TypeReg},
		{name: "link", kind: tar.TypeSymlink},
	} {
		dir := t.TempDir()
		if err := extract(archiveEntry(t, tc.name, tc.kind, "x"), dir, 1024, 10); err == nil {
			t.Fatalf("extract accepted unsafe archive entry %q", tc.name)
		}
	}
}

func TestExtractEnforcesLimits(t *testing.T) {
	if err := extract(archiveEntry(t, "package/file", tar.TypeReg, "0123456789"), t.TempDir(), 4, 10); err == nil {
		t.Fatal("extract accepted an archive over the expansion limit")
	}
}

func confirmedUserDestination() *api.UserExternalBindingReadback {
	at := timestamppb.New(time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC))
	return &api.UserExternalBindingReadback{
		ActorId: "user-1", Sub2ApiUserId: "101", RegistryHost: "uswccr.ccs.tencentyun.com", RegistryNamespace: "oplcloud", Repository: "testcloud4",
		Status: api.UserExternalBindingReadbackStatusEnum_USER_EXTERNAL_BINDING_READBACK_STATUS_ENUM_ACTIVE, Verification: api.UserExternalBindingReadbackVerificationEnum_USER_EXTERNAL_BINDING_READBACK_VERIFICATION_ENUM_CONFIRMED, VerificationEvidenceRef: "sub2api:user:101",
		VerifiedAt: at, DestinationVerifiedAt: at, CreatedAt: at, UpdatedAt: at,
	}
}

func TestDestinationRepositoryUsesInstallationNamespace(t *testing.T) {
	for _, tc := range []struct{ prefix, host, namespace string }{
		{"uswccr.ccs.tencentyun.com/oplcloud", "uswccr.ccs.tencentyun.com", "oplcloud"},
		{"127.0.0.1:5000/result", "127.0.0.1:5000", "result"},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			binding := confirmedUserDestination()
			binding.RegistryHost, binding.RegistryNamespace = tc.host, tc.namespace
			got, err := (&Runner{RegistryPrefix: tc.prefix}).DestinationRepository(binding)
			want := tc.host + "/" + tc.namespace + "/testcloud4"
			if err != nil || got != want {
				t.Fatalf("destination=%q, err=%v; want %q", got, err, want)
			}
		})
	}
}

func TestDestinationRepositoryRejectsUnverifiedOrUnsafeBinding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*api.UserExternalBindingReadback)
	}{
		{"missing actor", func(b *api.UserExternalBindingReadback) { b.ActorId = "" }},
		{"missing upstream user", func(b *api.UserExternalBindingReadback) { b.Sub2ApiUserId = "" }},
		{"revoked", func(b *api.UserExternalBindingReadback) { b.Status = api.UserExternalBindingReadbackStatusEnum(999) }},
		{"unverified", func(b *api.UserExternalBindingReadback) {
			b.Verification = api.UserExternalBindingReadbackVerificationEnum_USER_EXTERNAL_BINDING_READBACK_VERIFICATION_ENUM_UNSPECIFIED
		}},
		{"rejected", func(b *api.UserExternalBindingReadback) {
			b.Verification = api.UserExternalBindingReadbackVerificationEnum(999)
		}},
		{"missing evidence", func(b *api.UserExternalBindingReadback) { b.VerificationEvidenceRef = "" }},
		{"missing identity time", func(b *api.UserExternalBindingReadback) { b.VerifiedAt = nil }},
		{"missing destination time", func(b *api.UserExternalBindingReadback) { b.DestinationVerifiedAt = nil }},
		{"missing creation time", func(b *api.UserExternalBindingReadback) { b.CreatedAt = nil }},
		{"missing update time", func(b *api.UserExternalBindingReadback) { b.UpdatedAt = nil }},
		{"invalid time", func(b *api.UserExternalBindingReadback) { b.VerifiedAt = &timestamppb.Timestamp{Nanos: -1} }},
		{"zero time", func(b *api.UserExternalBindingReadback) { b.DestinationVerifiedAt = timestamppb.New(time.Time{}) }},
		{"host override", func(b *api.UserExternalBindingReadback) { b.RegistryHost = "other.example.test" }},
		{"namespace override", func(b *api.UserExternalBindingReadback) { b.RegistryNamespace = "other" }},
		{"host path", func(b *api.UserExternalBindingReadback) { b.RegistryHost += "/extra" }},
		{"host credentials", func(b *api.UserExternalBindingReadback) { b.RegistryHost = "user@uswccr.ccs.tencentyun.com" }},
		{"host scheme", func(b *api.UserExternalBindingReadback) { b.RegistryHost = "https://" + b.RegistryHost }},
		{"namespace path", func(b *api.UserExternalBindingReadback) { b.RegistryNamespace += "/extra" }},
		{"namespace traversal", func(b *api.UserExternalBindingReadback) { b.RegistryNamespace = "../oplcloud" }},
		{"repository path", func(b *api.UserExternalBindingReadback) { b.Repository = "other/testcloud4" }},
		{"repository traversal", func(b *api.UserExternalBindingReadback) { b.Repository = "../testcloud4" }},
		{"repository parent", func(b *api.UserExternalBindingReadback) { b.Repository = ".." }},
		{"repository encoded traversal", func(b *api.UserExternalBindingReadback) { b.Repository = "%2e%2e" }},
		{"repository tag", func(b *api.UserExternalBindingReadback) { b.Repository += ":tag" }},
		{"repository digest", func(b *api.UserExternalBindingReadback) { b.Repository += "@sha256:abcd" }},
		{"repository empty", func(b *api.UserExternalBindingReadback) { b.Repository = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := proto.Clone(confirmedUserDestination()).(*api.UserExternalBindingReadback)
			tc.change(binding)
			if got, err := (&Runner{RegistryPrefix: "uswccr.ccs.tencentyun.com/oplcloud"}).DestinationRepository(binding); err == nil || got != "" {
				t.Fatalf("unsafe binding accepted: destination=%q err=%v", got, err)
			}
		})
	}
	if _, err := (&Runner{RegistryPrefix: "uswccr.ccs.tencentyun.com/oplcloud"}).DestinationRepository(nil); err == nil {
		t.Fatal("nil binding accepted")
	}
}

func TestDestinationRepositoryRejectsInvalidInstallationPrefix(t *testing.T) {
	for _, prefix := range []string{"", "uswccr.ccs.tencentyun.com", "https://uswccr.ccs.tencentyun.com/oplcloud", "uswccr.ccs.tencentyun.com/oplcloud/", "uswccr.ccs.tencentyun.com/oplcloud/../escape", "uswccr.ccs.tencentyun.com/oplcloud//escape", "registry.example.test/installation/output"} {
		t.Run(prefix, func(t *testing.T) {
			if _, err := (&Runner{RegistryPrefix: prefix}).DestinationRepository(confirmedUserDestination()); err == nil {
				t.Fatal("unsafe installation prefix accepted")
			}
		})
	}
}

func TestExecuteProvisioningFollowsValidationAndCleansUp(t *testing.T) {
	for _, scenario := range []string{"invalid snapshot", "package digest mismatch", "invalid zip", "unapproved recipe", "static", "remote create failure", "remote build"} {
		t.Run(scenario, func(t *testing.T) {
			jobID := "build_" + strings.Repeat("1", 32)
			rt, webui := gapContracts(t)
			in := gapSnapshot(t, rt, webui)
			pkg := packageZIP(t, zipEntry{"src/payload", "validated bytes", 0644})
			if scenario == "invalid zip" {
				pkg = []byte("invalid ZIP")
			}
			d := digest(pkg)
			in.PackageObject = &api.SourceObjectReference{StorageObjectId: d, VersionId: d, Sha256: d, SizeBytes: int64(len(pkg))}
			dockerfile := string(FixedDockerfile(in))
			if scenario == "unapproved recipe" {
				dockerfile += "RUN unwanted\n"
			}
			recipe := archiveEntry(t, "Dockerfile", tar.TypeReg, dockerfile)
			rt.BuildRecipe.Recipe.Digest = digest(recipe)
			in.SnapshotDigest = digest(BuildInputDigestBytes(in))
			if scenario == "invalid snapshot" {
				in.SnapshotDigest = "invalid"
			}
			if scenario == "package digest mismatch" {
				pkg = append(pkg, 'x')
			}
			runner := gapRunner()
			runner.Builder = "static-builder"
			runner.Timeout = time.Second * 10
			runner.StorageURL = "https://package.example/objects"
			runner.RegistryPrefix = "registry.example/test"
			runner.WorkDir = t.TempDir()
			runner.DockerConfig = t.TempDir()
			runner.PathEnv = t.TempDir()
			t.Setenv("PATH", runner.PathEnv)
			runner.HTTP = &http.Client{Transport: runnerHTTPFixture(func(req *http.Request) (*http.Response, error) {
				code, data := http.StatusOK, pkg
				switch {
				case strings.Contains(req.URL.Path, "/blobs/"):
					data = recipe
				case strings.Contains(req.URL.Path, "/manifests/"):
					code, data = http.StatusNotFound, nil
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(data)), Header: make(http.Header)}, nil
			})}
			config := filepath.Join(runner.DockerConfig, "config.json")
			if err := os.WriteFile(config, []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(runner.DockerConfig, "buildx"), 0700); err != nil {
				t.Fatal(err)
			}
			commands := filepath.Join(t.TempDir(), "commands")
			script := "#!/bin/sh\n" + fmt.Sprintf("printf '%%s|%%s\\n' \"$*\" \"$DOCKER_CONFIG\" >> '%s'\n", commands) +
				"test -f \"$DOCKER_CONFIG/config.json\" || exit 81\n" +
				"if [ \"$2\" = create ]; then\n" +
				"  test ! -d \"$DOCKER_CONFIG/buildx\" || exit 82\n" +
				"fi\n"
			if scenario == "remote create failure" {
				script += "test \"$2\" != create || exit 83\n"
			}
			script += "test \"$2\" != build\n"
			if err := os.WriteFile(filepath.Join(runner.PathEnv, "docker"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			starts, cleanups := 0, 0
			if scenario != "static" {
				runner.StartEphemeralBuilder = func(_ context.Context, job string) (string, func(context.Context) error, error) {
					starts++
					if job != jobID {
						t.Fatalf("provisioned job %s", job)
					}
					return "tcp://192.0.2.10:1234", func(context.Context) error {
						cleanups++
						return nil
					}, nil
				}
			}
			if err := runner.Validate(); err != nil {
				t.Fatal(err)
			}
			result := runner.Execute(t.Context(), jobID, "registry.example/test/output", in, func(string) {})
			log, logErr := os.ReadFile(commands)
			if result.Err == nil {
				t.Fatal("fixture must fail or reject the build")
			}
			switch scenario {
			case "invalid snapshot", "package digest mismatch", "invalid zip", "unapproved recipe":
				if result.Started || starts != 0 || cleanups != 0 || !os.IsNotExist(logErr) {
					t.Fatalf("invalid input started a builder: %+v start=%d cleanup=%d commands=%s", result, starts, cleanups, log)
				}
				return
			case "static":
				if !result.Started || !errors.Is(result.Err, ErrBuildRejected) || logErr != nil || starts != 0 ||
					!strings.Contains(string(log), "buildx build --builder static-builder --network=none") ||
					!strings.HasSuffix(string(log), "|"+runner.DockerConfig+"\n") {
					t.Fatalf("static build result %+v commands %s", result, log)
				}
				return
			}
			if logErr != nil || starts != 1 || cleanups != 1 {
				t.Fatalf("remote build did not provision and clean up exactly once: %+v start=%d cleanup=%d", result, starts, cleanups)
			}
			lines := strings.Split(strings.TrimSpace(string(log)), "\n")
			first, isolatedConfig, ok := strings.Cut(lines[0], "|")
			builder := filepath.Base(filepath.Dir(isolatedConfig))
			if !ok || isolatedConfig == runner.DockerConfig || filepath.Base(isolatedConfig) != "docker-config" ||
				first != "buildx create --name "+builder+" --driver remote tcp://192.0.2.10:1234" ||
				lines[len(lines)-1] != "buildx rm "+builder+"|"+isolatedConfig {
				t.Fatalf("unexpected remote builder commands: %s", log)
			}
			if scenario == "remote create failure" {
				if result.Started || len(lines) != 2 {
					t.Fatalf("failed registration ran an exporter: %+v commands %s", result, log)
				}
			} else if !result.Started || !errors.Is(result.Err, ErrBuildRejected) || len(lines) != 3 ||
				!strings.Contains(lines[1], "buildx build --builder "+builder+" --network=none") ||
				!strings.Contains(lines[1], "--push") || !strings.HasSuffix(lines[1], "|"+isolatedConfig) {
				t.Fatalf("remote export result %+v commands %s", result, log)
			}
			if _, err := os.Stat(isolatedConfig); !os.IsNotExist(err) {
				t.Fatalf("per-build Docker config remains: %v", err)
			}
		})
	}
}

type runnerHTTPFixture func(*http.Request) (*http.Response, error)

func (fixture runnerHTTPFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	return fixture(req)
}
