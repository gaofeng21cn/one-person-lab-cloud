package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/officialapp"
	"opl-cloud/packages/contracts/go/publicjson"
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
	ID                 string
	Digest             string
	Status             string
	AdmissionReceiptID string
	Contract           *api.RuntimePublisherContract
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
		if ok && existing.Status == "approved" && officialReleaseNeedsSupersession(existing) {
			insertedID, inserted, err := s.supersedeOfficialRelease(ctx, publisherNamespaceID, repo, existing.ID, rel)
			if err != nil {
				return result, err
			}
			existing = existingOfficialRelease{
				ID:                 insertedID,
				Digest:             rel.ImageDigest,
				Status:             "approved",
				AdmissionReceiptID: "official-github-release:" + repo + "@" + rel.Tag,
				Contract:           officialapp.BuildRuntimePublisherContract(publisherNamespaceID, rel.Version, rel.ImageRepository, rel.ImageDigest),
			}
			if inserted {
				result.RegisteredVersions = append(result.RegisteredVersions, rel.Version)
				newlyRegistered[rel.Version] = true
			}
			existingByVersion[rel.Version] = existing
		} else if !ok {
			insertedID, inserted, err := s.admitOfficialRelease(ctx, publisherNamespaceID, repo, rel)
			if err != nil {
				return result, err
			}
			existing = existingOfficialRelease{
				ID:                 insertedID,
				Digest:             rel.ImageDigest,
				Status:             "approved",
				AdmissionReceiptID: "official-github-release:" + repo + "@" + rel.Tag,
				Contract:           officialapp.BuildRuntimePublisherContract(publisherNamespaceID, rel.Version, rel.ImageRepository, rel.ImageDigest),
			}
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

func officialReleaseNeedsSupersession(existing existingOfficialRelease) bool {
	return strings.HasPrefix(existing.AdmissionReceiptID, "official-github-release:") &&
		!officialapp.HasCloudWebUIAuthEntrypoint(existing.Contract)
}

func (s *Service) loadOfficialReleases(ctx context.Context) (map[string]existingOfficialRelease, map[string]string, error) {
	rows, err := s.DB.QueryContext(
		ctx,
		`SELECT id, version_label, artifact_digest, status, admission_receipt_id, publisher_contract
		 FROM runtime_control.runtime_releases
		 WHERE name = $1
		 ORDER BY created_at DESC, id DESC`,
		officialapp.RuntimeReleaseName,
	)
	if err != nil {
		return nil, nil, dbError(err)
	}
	defer rows.Close()

	byVersion := make(map[string]existingOfficialRelease)
	knownDigests := make(map[string]string)
	for rows.Next() {
		var idVal, ver, artDigest, statusVal, receiptID string
		var contractRaw []byte
		if err := rows.Scan(&idVal, &ver, &artDigest, &statusVal, &receiptID, &contractRaw); err != nil {
			return nil, nil, dbError(err)
		}
		if _, hasDigest := knownDigests[ver]; !hasDigest && artDigest != "" {
			knownDigests[ver] = artDigest
		}
		if statusVal != "approved" {
			continue
		}
		contract := &api.RuntimePublisherContract{}
		if err := publicjson.Unmarshal(contractRaw, contract); err != nil {
			contract = nil
		}
		byVersion[ver] = existingOfficialRelease{
			ID:                 idVal,
			Digest:             artDigest,
			Status:             statusVal,
			AdmissionReceiptID: receiptID,
			Contract:           contract,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, dbError(err)
	}
	return byVersion, knownDigests, nil
}

type officialReleaseQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *Service) admitOfficialRelease(ctx context.Context, publisherNamespaceID, repo string, rel officialapp.Release) (string, bool, error) {
	return s.admitOfficialReleaseWith(ctx, s.DB, publisherNamespaceID, repo, rel)
}

func (s *Service) supersedeOfficialRelease(ctx context.Context, publisherNamespaceID, repo, supersededID string, rel officialapp.Release) (string, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", false, dbError(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('official_runtime_sync:' || $1, 0))`, rel.Version); err != nil {
		return "", false, dbError(err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE runtime_control.runtime_releases SET status = 'deprecated', updated_at = now() WHERE id = $1 AND status = 'approved'`,
		supersededID,
	); err != nil {
		return "", false, dbError(err)
	}
	insertedID, inserted, err := s.admitOfficialReleaseWith(ctx, tx, publisherNamespaceID, repo, rel)
	if err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, dbError(err)
	}
	return insertedID, inserted, nil
}

func (s *Service) admitOfficialReleaseWith(ctx context.Context, q officialReleaseQueryer, publisherNamespaceID, repo string, rel officialapp.Release) (string, bool, error) {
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
	err = q.QueryRowContext(
		ctx,
		`INSERT INTO runtime_control.runtime_releases(id,name,version_label,artifact_repository,artifact_digest,approved_by,runtime_abi_version,package_format_versions,admission_receipt_id,publisher_namespace_id,publisher_contract_digest,publisher_contract,publisher_contract_object_ref,created_at) VALUES($1,$2,$3,$4,$5,'official-release-sync',$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT (name, version_label) WHERE status = 'approved' DO NOTHING RETURNING id`,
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
	if err := q.QueryRowContext(
		ctx,
		`SELECT id FROM runtime_control.runtime_releases WHERE name = $1 AND version_label = $2 AND status = 'approved'`,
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
