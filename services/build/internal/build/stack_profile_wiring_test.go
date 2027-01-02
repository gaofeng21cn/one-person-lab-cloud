package build

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/stackprofile"
)

func TestBuildRunnerAndDescriptorServiceStackProfileWiring(t *testing.T) {
	t.Run("legacy 3-input remains byte-identical", func(t *testing.T) {
		jobID := "build_" + strings.Repeat("a", 32)
		rt, webui := gapContracts(t)
		in := gapSnapshot(t, rt, webui)
		pkg := packageZIP(t, zipEntry{"src/payload", "legacy", 0644})
		d := digest(pkg)
		in.PackageObject = &api.SourceObjectReference{StorageObjectId: d, VersionId: d, Sha256: d, SizeBytes: int64(len(pkg))}
		dockerfile := FixedDockerfile(in)
		recipe := archiveEntry(t, "Dockerfile", tar.TypeReg, string(dockerfile))
		rt.BuildRecipe.Recipe.Digest = digest(recipe)
		in.SnapshotDigest = digest(BuildInputDigestBytes(in))

		if err := gapRunner().ValidateInput(in); err != nil {
			t.Fatalf("legacy ValidateInput failed: %v", err)
		}
		artifact := &api.ArtifactReference{Repository: "registry.example/test/out", Digest: "sha256:" + strings.Repeat("3", 64), Platform: rt.GetImage().GetPlatform()}
		desc := descriptor(in, artifact, jobID)
		if desc.ServiceStackProfileJson != nil || desc.ServiceStackProfileDigest != nil {
			t.Fatalf("legacy descriptor must omit ServiceStackProfile fields")
		}

		commands := runFakeBuildx(t, jobID, in, pkg, recipe)
		if strings.Contains(commands, "stack_profile=") {
			t.Fatalf("legacy 3-input build must not pass stack_profile build-context: %s", commands)
		}
		if !strings.Contains(commands, "--network=none --provenance=false --sbom=false") {
			t.Fatalf("missing BuildKit isolation flags: %s", commands)
		}
	})

	t.Run("valid 3+1 injects canonical stack-profile context and binds descriptor", func(t *testing.T) {
		jobID := "build_" + strings.Repeat("b", 32)
		rt, webui := gapContracts(t)
		in := gapSnapshot(t, rt, webui)
		profile, err := stackprofile.ParseServiceStackProfile([]byte(validMedicalProfileJSON()))
		if err != nil {
			t.Fatal(err)
		}
		canonical, profDigest, err := stackprofile.CanonicalServiceStackProfileJSON(profile)
		if err != nil {
			t.Fatal(err)
		}
		in.ServiceStackProfileJson = proto.String(string(canonical))
		in.ServiceStackProfileDigest = proto.String(profDigest)

		pkg := packageZIP(t, zipEntry{"src/payload", "modular", 0644})
		d := digest(pkg)
		in.PackageObject = &api.SourceObjectReference{StorageObjectId: d, VersionId: d, Sha256: d, SizeBytes: int64(len(pkg))}
		dockerfile, err := FixedDockerfileWithProfile(in, profile, "stack-profile.json")
		if err != nil {
			t.Fatal(err)
		}
		recipe := archiveEntry(t, "Dockerfile", tar.TypeReg, string(dockerfile))
		rt.BuildRecipe.Recipe.Digest = digest(recipe)
		in.SnapshotDigest = digest(BuildInputDigestBytes(in))

		if err := gapRunner().ValidateInput(in); err != nil {
			t.Fatalf("3+1 ValidateInput failed: %v", err)
		}
		artifact := &api.ArtifactReference{Repository: "registry.example/test/out", Digest: "sha256:" + strings.Repeat("4", 64), Platform: rt.GetImage().GetPlatform()}
		desc := descriptor(in, artifact, jobID)
		if desc.GetServiceStackProfileJson() != string(canonical) || desc.GetServiceStackProfileDigest() != profDigest {
			t.Fatalf("descriptor did not preserve ServiceStackProfile JSON/digest")
		}

		commands := runFakeBuildx(t, jobID, in, pkg, recipe)
		if !strings.Contains(commands, "--build-context stack_profile=") {
			t.Fatalf("expected stack_profile build-context in args: %s", commands)
		}
		if !strings.Contains(commands, "--network=none --provenance=false --sbom=false") {
			t.Fatalf("missing BuildKit isolation flags: %s", commands)
		}
		if !strings.Contains(commands, "PROFILE_OK=1") {
			t.Fatalf("expected fake docker to verify canonical stack-profile.json: %s", commands)
		}
	})

	t.Run("tampered digest and invalid profile fail closed", func(t *testing.T) {
		rt, webui := gapContracts(t)
		in := gapSnapshot(t, rt, webui)
		profile, err := stackprofile.ParseServiceStackProfile([]byte(validMedicalProfileJSON()))
		if err != nil {
			t.Fatal(err)
		}
		canonical, profDigest, err := stackprofile.CanonicalServiceStackProfileJSON(profile)
		if err != nil {
			t.Fatal(err)
		}
		in.ServiceStackProfileJson = proto.String(string(canonical))
		in.ServiceStackProfileDigest = proto.String("sha256:" + strings.Repeat("f", 64))
		in.SnapshotDigest = digest(BuildInputDigestBytes(in))
		if err := gapRunner().ValidateInput(in); err == nil {
			t.Fatal("accepted tampered ServiceStackProfile digest")
		}

		// Partial field without digest fails closed.
		in.ServiceStackProfileDigest = nil
		in.SnapshotDigest = digest(BuildInputDigestBytes(in))
		if err := gapRunner().ValidateInput(in); err == nil {
			t.Fatal("accepted ServiceStackProfile JSON without digest")
		}

		// Invalid combo: tier_a with constrained_local.
		bad := strings.Replace(validMedicalProfileJSON(), `"adapter": "none"`, `"adapter": "constrained_local"`, 1)
		in.ServiceStackProfileJson = proto.String(bad)
		in.ServiceStackProfileDigest = proto.String(profDigest)
		in.SnapshotDigest = digest(BuildInputDigestBytes(in))
		if err := gapRunner().ValidateInput(in); err == nil {
			t.Fatal("accepted invalid tier_a + constrained_local combo")
		}
	})
}

func runFakeBuildx(t *testing.T, jobID string, in *api.BuildInputSnapshot, pkg, recipe []byte) string {
	t.Helper()
	runner := gapRunner()
	runner.Builder = "static-builder"
	runner.Timeout = 10 * time.Second
	runner.StorageURL = "https://package.example/objects"
	runner.RegistryPrefix = "registry.example/test"
	runner.WorkDir = t.TempDir()
	runner.DockerConfig = t.TempDir()
	runner.PathEnv = t.TempDir()
	t.Setenv("PATH", runner.PathEnv)
	if err := os.WriteFile(filepath.Join(runner.DockerConfig, "config.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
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
	cmdLog := filepath.Join(t.TempDir(), "commands")
	script := "#!/bin/sh\n" +
		"PROFILE_OK=0\n" +
		"prev=''\n" +
		"for arg in \"$@\"; do\n" +
		"  if [ \"$prev\" = '--build-context' ]; then\n" +
		"    case \"$arg\" in stack_profile=*) dir=\"${arg#stack_profile=}\"; test -s \"$dir/stack-profile.json\" && PROFILE_OK=1 ;; esac\n" +
		"  fi\n" +
		"  prev=\"$arg\"\n" +
		"done\n" +
		"printf '%s PROFILE_OK=%s\\n' \"$*\" \"$PROFILE_OK\" >> '" + cmdLog + "'\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(runner.PathEnv, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	_ = runner.Execute(context.Background(), jobID, "registry.example/test/output", in, func(string) {})
	out, err := os.ReadFile(cmdLog)
	if err != nil {
		t.Fatalf("fake docker was not invoked: %v", err)
	}
	return string(out)
}
