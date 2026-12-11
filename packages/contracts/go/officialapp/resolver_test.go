package officialapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"opl-cloud/packages/contracts/go/publicjson"
)

func TestCompareVersionLabels(t *testing.T) {
	if CompareVersionLabels("1.0.2", "1.0.1") <= 0 {
		t.Fatal("expected 1.0.2 > 1.0.1")
	}
	if CompareVersionLabels("1.0.10", "1.0.2") <= 0 {
		t.Fatal("expected 1.0.10 > 1.0.2")
	}
	if CompareVersionLabels("1.0.0", "26.12.5") <= 0 {
		t.Fatal("expected Epoch-1 SemVer 1.0.0 > CalVer 26.12.5")
	}
	if CompareVersionLabels("v1.0.2", "1.0.2") != 0 {
		t.Fatal("expected v1.0.2 == 1.0.2")
	}
}

func TestFetchActiveReleasesFiltersResolvesAndReusesKnownDigests(t *testing.T) {
	digest102 := "sha256:" + strings.Repeat("a", 64)
	digest101 := "sha256:" + strings.Repeat("b", 64)
	digest100 := "sha256:" + strings.Repeat("c", 64)
	manifestCalls := map[string]int{}

	githubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/gaofeng21cn/one-person-lab-app/releases" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "android-v1.0.1-beta.6", "draft": false, "prerelease": true, "published_at": "2026-12-09T10:00:00Z"},
			{"tag_name": "v1.0.3-draft", "draft": true, "prerelease": false, "published_at": "2026-12-10T05:00:00Z"},
			{"tag_name": "v1.0.2", "draft": false, "prerelease": false, "published_at": "2026-12-10T02:38:16Z"},
			{"tag_name": "v1.0.1", "draft": false, "prerelease": false, "published_at": "2026-12-08T10:00:00Z"},
			{"tag_name": "v1.0.0", "draft": false, "prerelease": false, "published_at": "2026-12-06T10:00:00Z"},
			{"tag_name": "v26.12.5", "draft": false, "prerelease": false, "published_at": "2026-12-05T10:00:00Z"},
			{"tag_name": "v0.9.0", "draft": false, "prerelease": false, "published_at": "2026-12-01T10:00:00Z"},
		})
	}))
	defer githubServer.Close()

	ghcrServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "pull-token"})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.2":
			manifestCalls["1.0.2"]++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schemaVersion": 2,
				"manifests": []map[string]any{
					{"digest": digest102, "platform": map[string]string{"os": "linux", "architecture": "amd64"}},
					{"digest": "sha256:" + strings.Repeat("f", 64), "platform": map[string]string{"os": "linux", "architecture": "arm64"}},
				},
			})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.1":
			manifestCalls["1.0.1"]++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schemaVersion": 2,
				"manifests": []map[string]any{
					{"digest": digest101, "platform": map[string]string{"os": "linux", "architecture": "amd64"}},
				},
			})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.0":
			manifestCalls["1.0.0"]++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schemaVersion": 2,
				"config":        map[string]any{"digest": "sha256:" + strings.Repeat("d", 64)},
			})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/0.9.0":
			manifestCalls["0.9.0"]++
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghcrServer.Close()

	// Note: 1.0.0 returns single-arch manifest without Docker-Content-Digest header,
	// so it hashes raw body; set digest100 dynamically or accept valid sha256 digest.
	_ = digest100

	client := &Client{
		HTTPClient:      githubServer.Client(),
		GitHubAPIBase:   githubServer.URL,
		RegistryBase:    ghcrServer.URL,
		ReleaseRepo:     DefaultReleaseRepo,
		ImageRepository: DefaultImageRepository,
	}

	releases, err := client.FetchActiveReleases(context.Background(), map[string]string{
		"1.0.1": digest101,
	})
	if err != nil {
		t.Fatalf("FetchActiveReleases failed: %v", err)
	}
	if len(releases) != 3 {
		t.Fatalf("expected 3 active releases (0.9.0 skipped on 404, 26.12.5/android/draft excluded), got %d: %+v", len(releases), releases)
	}
	if releases[0].Version != "1.0.2" || !releases[0].IsLatest || releases[0].ImageDigest != digest102 {
		t.Fatalf("unexpected first release: %+v", releases[0])
	}
	if releases[1].Version != "1.0.1" || releases[1].IsLatest || releases[1].ImageDigest != digest101 {
		t.Fatalf("unexpected second release: %+v", releases[1])
	}
	if manifestCalls["1.0.1"] != 0 {
		t.Fatalf("expected known version 1.0.1 to reuse cached digest without calling GHCR, got %d calls", manifestCalls["1.0.1"])
	}
	if releases[2].Version != "1.0.0" || !sha256DigestPattern.MatchString(releases[2].ImageDigest) {
		t.Fatalf("unexpected third release: %+v", releases[2])
	}
}

func TestBuildRuntimePublisherContractValidatesAgainstSchema(t *testing.T) {
	schemaBytes, err := os.ReadFile("../../../../docs/spec/target/contracts/publisher-contract.schema.json")
	if err != nil {
		t.Fatalf("read publisher schema: %v", err)
	}
	var rawSchema any
	if err := json.Unmarshal(schemaBytes, &rawSchema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	compiler := publicjson.NewSchemaCompiler()
	if err := compiler.AddResource("publisher.json", rawSchema); err != nil {
		t.Fatalf("add schema resource: %v", err)
	}
	schema, err := compiler.Compile("publisher.json")
	if err != nil {
		t.Fatalf("compile schema: %v", err)
	}

	digest := "sha256:" + strings.Repeat("a", 64)
	contract := BuildRuntimePublisherContract(OfficialPublisherNamespaceID, "1.0.2", DefaultImageRepository, digest)
	encoded, err := publicjson.Marshal(contract)
	if err != nil {
		t.Fatalf("marshal contract: %v", err)
	}
	var payload any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("unmarshal encoded contract: %v", err)
	}
	if err := schema.Validate(payload); err != nil {
		t.Fatalf("generated contract failed schema validation: %v\nJSON:\n%s", err, string(encoded))
	}
	if !HasCloudWebUIAuthEntrypoint(contract) {
		t.Fatalf("expected generated official contract to enable cloud WebUI password auth, got entrypoint=%v", contract.GetApplicationRevisionTemplate().GetEntrypoint())
	}
	legacy := BuildRuntimePublisherContract(OfficialPublisherNamespaceID, "1.0.2", DefaultImageRepository, digest)
	legacy.ApplicationRevisionTemplate.Entrypoint = []string{"/usr/local/bin/opl-webui-entrypoint"}
	if HasCloudWebUIAuthEntrypoint(legacy) {
		t.Fatal("expected bare /usr/local/bin/opl-webui-entrypoint contract to fail cloud auth entrypoint check")
	}
}
