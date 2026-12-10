package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/packages/contracts/go/officialapp"
)

// OfficialSyncResult summarizes one official OPL App release synchronization pass.
type OfficialSyncResult struct {
	SourceRepo              string   `json:"sourceRepo"`
	ImageRepository         string   `json:"imageRepository"`
	LatestVersion           string   `json:"latestVersion"`
	DefaultRuntimeVersionID string   `json:"defaultRuntimeVersionId"`
	RegisteredVersions      []string `json:"registeredVersions"`
	ActiveVersions          []string `json:"activeVersions"`
	PromotedDefault         bool     `json:"promotedDefault"`
}

type existingOfficialRelease struct {
	ID     string
	Digest string
	Status string
}

// SyncOfficialReleases discovers published official OPL App releases from GitHub
// and GHCR, admits missing versions into runtime_control.runtime_releases as
// approved without deprecating older active releases, and keeps the default
// policy aligned with the latest active release.
func (s *Service) SyncOfficialReleases(ctx context.Context, client *officialapp.Client, publisherNamespaceID string, forcePromoteLatest bool) (OfficialSyncResult, error) {
	if client == nil {
		client = officialapp.DefaultClient()
	}
	if strings.TrimSpace(publisherNamespaceID) == "" {
		publisherNamespaceID = officialapp.OfficialPublisherNamespaceID
	}
	repo := strings.TrimSpace(client.ReleaseRepo)
	if repo == "" {
		repo = officialapp.DefaultReleaseRepo
	}
	imageRepo := strings.TrimSpace(client.ImageRepository)
	if imageRepo == "" {
		imageRepo = officialapp.DefaultImageRepository
	}
	result := OfficialSyncResult{
		SourceRepo:         repo,
		ImageRepository:    imageRepo,
		RegisteredVersions: []string{},
		ActiveVersions:     []string{},
	}

	existingByVersion, knownVersions, err := s.loadOfficialReleases(ctx)
	if err != nil {
		return result, err
	}

	releases, err := client.FetchActiveReleases(ctx, knownVersions)
	if err != nil {
		return result, err
	}
	if len(releases) == 0 {
		return result, nil
	}

	newlyRegistered := make(map[string]bool)
	for _, rel := range releases {
		existing, ok := existingByVersion[rel.Version]
		if !ok {
			insertedID, inserted, err := s.admitOfficialRelease(ctx, publisherNamespaceID, repo, rel)
			if err != nil {
				return result, err
			}
			existing = existingOfficialRelease{ID: insertedID, Digest: rel.ImageDigest, Status: "approved"}
			if inserted {
				result.RegisteredVersions = append(result.RegisteredVersions, rel.Version)
				newlyRegistered[rel.Version] = true
			}
			existingByVersion[rel.Version] = existing
		}
		if existing.Status == "approved" {
			result.ActiveVersions = append(result.ActiveVersions, rel.Version)
		}
	}

	var defaultCandidate *officialapp.Release
	var defaultCandidateID string
	for i := range releases {
		rel := &releases[i]
		existing := existingByVersion[rel.Version]
		if existing.Status == "approved" && existing.ID != "" {
			defaultCandidate = rel
			defaultCandidateID = existing.ID
			break
		}
	}
	if defaultCandidate == nil {
		return result, nil
	}
	result.LatestVersion = defaultCandidate.Version

	currentDefaultID, promoted, err := s.reconcileOfficialDefaultPolicy(
		ctx,
		defaultCandidate.Version,
		defaultCandidateID,
		imageRepo,
		newlyRegistered[defaultCandidate.Version],
		forcePromoteLatest,
	)
	if err != nil {
		return result, err
	}
	result.DefaultRuntimeVersionID = currentDefaultID
	result.PromotedDefault = promoted
	return result, nil
}

func (s *Service) loadOfficialReleases(ctx context.Context) (map[string]existingOfficialRelease, map[string]string, error) {
	rows, err := s.DB.QueryContext(
		ctx,
		`SELECT id, version_label, artifact_digest, status FROM runtime_control.runtime_releases WHERE name = $1`,
		officialapp.RuntimeReleaseName,
	)
	if err != nil {
		return nil, nil, dbError(err)
	}
	defer rows.Close()

	byVersion := make(map[string]existingOfficialRelease)
	knownDigests := make(map[string]string)
	for rows.Next() {
		var idVal, ver, artDigest, statusVal string
		if err := rows.Scan(&idVal, &ver, &artDigest, &statusVal); err != nil {
			return nil, nil, dbError(err)
		}
		byVersion[ver] = existingOfficialRelease{ID: idVal, Digest: artDigest, Status: statusVal}
		knownDigests[ver] = artDigest
	}
	if err := rows.Err(); err != nil {
		return nil, nil, dbError(err)
	}
	return byVersion, knownDigests, nil
}

func (s *Service) admitOfficialRelease(ctx context.Context, publisherNamespaceID, repo string, rel officialapp.Release) (string, bool, error) {
	contract := officialapp.BuildRuntimePublisherContract(publisherNamespaceID, rel.Version, rel.ImageRepository, rel.ImageDigest)
	raw, err := publicjson.Marshal(contract)
	if err != nil {
		return "", false, err
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "", false, err
	}
	if err := s.Schema.Validate(decoded); err != nil {
		return "", false, err
	}

	releaseID := id("runtime")
	contractDigest := digest(raw)
	objectRef := "runtime-contract:" + releaseID + "@" + contractDigest
	receiptID := "official-github-release:" + repo + "@" + rel.Tag
	now := time.Now().UTC()

	var insertedID string
	err = s.DB.QueryRowContext(
		ctx,
		`INSERT INTO runtime_control.runtime_releases(id,name,version_label,artifact_repository,artifact_digest,approved_by,runtime_abi_version,package_format_versions,admission_receipt_id,publisher_namespace_id,publisher_contract_digest,publisher_contract,publisher_contract_object_ref,created_at) VALUES($1,$2,$3,$4,$5,'official-release-sync',$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT (name, version_label) DO NOTHING RETURNING id`,
		releaseID,
		officialapp.RuntimeReleaseName,
		rel.Version,
		rel.ImageRepository,
		rel.ImageDigest,
		contract.RuntimeAbiVersion,
		[]string{},
		receiptID,
		publisherNamespaceID,
		contractDigest,
		raw,
		objectRef,
		now,
	).Scan(&insertedID)
	if err == nil {
		return insertedID, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, dbError(err)
	}

	var existingID string
	if err := s.DB.QueryRowContext(
		ctx,
		`SELECT id FROM runtime_control.runtime_releases WHERE name = $1 AND version_label = $2`,
		officialapp.RuntimeReleaseName,
		rel.Version,
	).Scan(&existingID); err != nil {
		return "", false, dbError(err)
	}
	return existingID, false, nil
}

func (s *Service) reconcileOfficialDefaultPolicy(
	ctx context.Context,
	latestVersion, latestID, officialImageRepo string,
	latestNewlyRegistered, forcePromoteLatest bool,
) (string, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", false, dbError(err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('runtime_catalog_policy',0))`); err != nil {
		return "", false, dbError(err)
	}

	var currentID, defaultWebuiID string
	err = tx.QueryRowContext(
		ctx,
		`SELECT runtime_version_id, default_webui_version_id FROM runtime_control.catalog_policies ORDER BY effective_at DESC, id DESC LIMIT 1`,
	).Scan(&currentID, &defaultWebuiID)

	shouldPromote := false
	switch {
	case errors.Is(err, sql.ErrNoRows):
		shouldPromote = true
	case err != nil:
		return "", false, dbError(err)
	case currentID == latestID:
		shouldPromote = false
	default:
		var currentName, currentVersion, currentRepo, currentStatus string
		rowErr := tx.QueryRowContext(
			ctx,
			`SELECT name, version_label, artifact_repository, status FROM runtime_control.runtime_releases WHERE id = $1`,
			currentID,
		).Scan(&currentName, &currentVersion, &currentRepo, &currentStatus)
		if errors.Is(rowErr, sql.ErrNoRows) {
			shouldPromote = true
		} else if rowErr != nil {
			return "", false, dbError(rowErr)
		} else if currentName == officialapp.RuntimeReleaseName {
			newerThanCurrent := officialapp.CompareVersionLabels(latestVersion, currentVersion) > 0
			shouldPromote = forcePromoteLatest ||
				currentStatus != "approved" ||
				(latestNewlyRegistered && newerThanCurrent) ||
				(currentRepo != officialImageRepo && newerThanCurrent)
		}
	}

	if !shouldPromote {
		return currentID, false, nil
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO runtime_control.catalog_policies(id,runtime_version_id,default_webui_version_id,policy_version,published_by,effective_at) VALUES($1,$2,$3,$4,'official-release-sync',now())`,
		id("policy"),
		latestID,
		defaultWebuiID,
		id("policyversion"),
	); err != nil {
		return "", false, dbError(err)
	}
	if err := tx.Commit(); err != nil {
		return "", false, dbError(err)
	}
	return latestID, true, nil
}
