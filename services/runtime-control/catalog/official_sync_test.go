package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/packages/contracts/go/officialapp"
	"opl-cloud/services/internal/ownerservice"
)

func TestSyncOfficialReleasesAdmitsAllActiveVersionsAndPromotesLatestOverLegacy(t *testing.T) {
	digest102 := "sha256:" + strings.Repeat("a", 64)
	digest101 := "sha256:" + strings.Repeat("b", 64)
	digest100 := "sha256:" + strings.Repeat("c", 64)

	githubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "v1.0.2", "draft": false, "prerelease": false, "published_at": "2026-12-10T02:38:16Z"},
			{"tag_name": "v1.0.1", "draft": false, "prerelease": false, "published_at": "2026-12-08T10:00:00Z"},
			{"tag_name": "v1.0.0", "draft": false, "prerelease": false, "published_at": "2026-12-06T10:00:00Z"},
		})
	}))
	defer githubServer.Close()

	ghcrServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "pull-token"})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.2":
			_ = json.NewEncoder(w).Encode(map[string]any{"schemaVersion": 2, "manifests": []map[string]any{{"digest": digest102, "platform": map[string]string{"os": "linux", "architecture": "amd64"}}}})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.1":
			_ = json.NewEncoder(w).Encode(map[string]any{"schemaVersion": 2, "manifests": []map[string]any{{"digest": digest101, "platform": map[string]string{"os": "linux", "architecture": "amd64"}}}})
		case "/v2/gaofeng21cn/one-person-lab-webui/manifests/1.0.0":
			_ = json.NewEncoder(w).Encode(map[string]any{"schemaVersion": 2, "manifests": []map[string]any{{"digest": digest100, "platform": map[string]string{"os": "linux", "architecture": "amd64"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghcrServer.Close()

	service := runtimeServiceWithPublishers(t, &api.PublisherNamespacePage{
		Items: []*api.PublisherNamespace{{
			Id:                 officialapp.OfficialPublisherNamespaceID,
			Name:               officialapp.OfficialPublisherName,
			RegistryId:         "ghcr",
			RepositoryPrefix:   officialapp.DefaultPublisherPrefix,
			AdmissionReceiptId: "official-source:ghcr.io/gaofeng21cn",
			Status:             api.PublisherNamespaceStatusEnum_PUBLISHER_NAMESPACE_STATUS_ENUM_APPROVED,
		}},
	})
	ctx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)

	// Seed a legacy TCR CalVer release 26.12.5 as the initial default policy (preserving a defaultWebuiVersionId).
	legacyDigest := "sha256:" + strings.Repeat("9", 64)
	legacyContract := officialapp.BuildRuntimePublisherContract(
		"publisher_legacy_tcr",
		"26.12.5",
		"uswccr.ccs.tencentyun.com/oplcloud/one-person-lab-app",
		legacyDigest,
	)
	legacyRaw, err := publicjson.Marshal(legacyContract)
	if err != nil {
		t.Fatalf("marshal legacy contract failed: %v", err)
	}
	_, err = service.DB.ExecContext(
		ctx,
		`INSERT INTO runtime_control.runtime_releases(id,name,version_label,artifact_repository,artifact_digest,approved_by,runtime_abi_version,package_format_versions,admission_receipt_id,publisher_namespace_id,publisher_contract_digest,publisher_contract,publisher_contract_object_ref)
		 VALUES('runtime_legacy','one-person-lab-app','26.12.5','uswccr.ccs.tencentyun.com/oplcloud/one-person-lab-app',$1,'operator','opl-runtime/v1','{}','legacy-receipt','publisher_legacy_tcr',$2,$3,$4)`,
		legacyDigest,
		digest(legacyRaw),
		string(legacyRaw),
		"runtime-contract:runtime_legacy@"+digest(legacyRaw),
	)
	if err != nil {
		t.Fatalf("seed legacy release failed: %v", err)
	}
	if _, err := service.DB.ExecContext(
		ctx,
		`INSERT INTO runtime_control.catalog_policies(id,runtime_version_id,default_webui_version_id,policy_version,published_by,effective_at)
		 VALUES('policy_legacy','runtime_legacy','webui_keep','pv_legacy','operator',now() - interval '1 hour')`,
	); err != nil {
		t.Fatalf("seed legacy policy failed: %v", err)
	}

	client := &officialapp.Client{
		HTTPClient:      githubServer.Client(),
		GitHubAPIBase:   githubServer.URL,
		RegistryBase:    ghcrServer.URL,
		ReleaseRepo:     officialapp.DefaultReleaseRepo,
		ImageRepository: officialapp.DefaultImageRepository,
	}

	res, err := service.SyncOfficialReleases(ctx, client, officialapp.OfficialPublisherNamespaceID, false)
	if err != nil {
		t.Fatalf("SyncOfficialReleases failed: %v", err)
	}
	if res.LatestVersion != "1.0.2" || !res.PromotedDefault {
		t.Fatalf("expected 1.0.2 promoted as default, got %+v", res)
	}
	if len(res.RegisteredVersions) != 3 || len(res.ActiveVersions) != 3 {
		t.Fatalf("expected 3 registered and 3 active versions, got %+v", res)
	}

	// Verify all three official versions remain approved and policy kept default_webui_version_id.
	page, err := service.ListRuntimeVersions(ctx, &api.ListRuntimeVersionsRpcRequest{Context: adminCall("list-synced")})
	if err != nil {
		t.Fatalf("ListRuntimeVersions failed: %v", err)
	}
	approvedOfficial := 0
	defaultVersion := ""
	for _, item := range page.Items {
		if item.PublisherNamespaceId == officialapp.OfficialPublisherNamespaceID && item.Status == api.RuntimeVersionStatusEnum_RUNTIME_VERSION_STATUS_ENUM_APPROVED {
			approvedOfficial++
		}
		if item.DefaultForNewBuilds {
			defaultVersion = item.VersionLabel
		}
	}
	if approvedOfficial != 3 {
		t.Fatalf("expected all 3 official versions approved (not deprecated), got %d", approvedOfficial)
	}
	if defaultVersion != "1.0.2" {
		t.Fatalf("expected defaultForNewBuilds version 1.0.2, got %q", defaultVersion)
	}

	policy, err := service.GetBuildRuntimePolicy(ctx, &api.GetBuildRuntimePolicyRpcRequest{Context: adminCall("get-policy")})
	if err != nil {
		t.Fatalf("GetBuildRuntimePolicy failed: %v", err)
	}
	if policy.GetDefaultWebuiVersionId() != "webui_keep" {
		t.Fatalf("expected defaultWebuiVersionId preserved, got %q", policy.GetDefaultWebuiVersionId())
	}

	// Re-running sync is idempotent and does not register duplicate rows.
	res2, err := service.SyncOfficialReleases(ctx, client, officialapp.OfficialPublisherNamespaceID, false)
	if err != nil {
		t.Fatalf("second SyncOfficialReleases failed: %v", err)
	}
	if len(res2.RegisteredVersions) != 0 || res2.PromotedDefault {
		t.Fatalf("expected idempotent second sync, got %+v", res2)
	}
}
