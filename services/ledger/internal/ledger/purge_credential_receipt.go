package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

// PurgeCredentialReceiptType is the evidence type of one confirmed purge
// credential: the immutable record that a hot-retained volume was released and
// the customer data left the platform.
//
// It is distinct from the deletion receipt because it proves a different fact:
// the deletion receipt proves that an original resource set is absent, while the
// purge credential proves that the retained volume of a stopped Workspace was
// released after its hot-retention window ended. Neither moves money, so
// neither carries an accepted quote or a wallet operation, and neither can ever
// be satisfied by a zero-charge record, a funded charge, or the reverse.
const PurgeCredentialReceiptType = "workspace.purge_credential.v1"

const purgeCredentialReceiptService = "ledger.purge_credential"

// PurgeCredentialEvidence is the immutable evidence one purge credential
// carries. It binds the confirmed receipt to the Workspace owner commit that
// accepted the release, to the Workspace the release belongs to, to the exact
// retained volume that was released and to the confirmed release outcome.
//
// The owner commit is the authority: the Ledger re-reads it from the Workspace
// owner before it stores anything, so a fabricated or replayed purge is
// refused.
type PurgeCredentialEvidence struct {
	Receipt             *api.Receipt             `json:"receipt"`
	OwnerCommitEvidence *api.OwnerCommitEvidence `json:"ownerCommitEvidence"`
	EvidenceDigest      string                   `json:"evidenceDigest"`
	WorkspaceID         string                   `json:"workspaceId"`
	ResourceSetID       string                   `json:"resourceSetId"`
	ReleasedVolumeID    string                   `json:"releasedVolumeId"`
	ReleaseOutcome      string                   `json:"releaseOutcome"`
	ReleaseOperationID  string                   `json:"releaseOperationId"`
	RetentionDeadlineAt string                   `json:"retentionDeadlineAt"`
}

// purgeCredentialDocument is the stored form of one purge credential. The two
// contract messages are kept as their own canonical protobuf JSON, so the
// stored evidence is readable and re-readable without a Go type.
type purgeCredentialDocument struct {
	Receipt             json.RawMessage `json:"receipt"`
	OwnerCommitEvidence json.RawMessage `json:"ownerCommitEvidence"`
	EvidenceDigest      string          `json:"evidenceDigest"`
	WorkspaceID         string          `json:"workspaceId"`
	ResourceSetID       string          `json:"resourceSetId"`
	ReleasedVolumeID    string          `json:"releasedVolumeId"`
	ReleaseOutcome      string          `json:"releaseOutcome"`
	ReleaseOperationID  string          `json:"releaseOperationId"`
	RetentionDeadlineAt string          `json:"retentionDeadlineAt"`
}

// PurgeCredentialRecord is one stored purge credential and its provenance.
type PurgeCredentialRecord struct {
	Evidence                       *PurgeCredentialEvidence
	TenantID, ActorID, WorkspaceID string
}

// PurgeCredentialSummary is the structured evidence a purge credential carries
// in its receipt summary. The Workspace owner writes it and this owner
// validates it, so a credential that names no released volume or that claims an
// unconfirmed release is refused.
type PurgeCredentialSummary struct {
	WorkspaceID        string `json:"workspaceId"`
	ResourceSetID      string `json:"resourceSetId"`
	ReleasedVolumeID   string `json:"releasedVolumeId"`
	ReleaseOutcome     string `json:"releaseOutcome"`
	ReleaseOperationID string `json:"releaseOperationId"`
	RetentionDeadline  string `json:"retentionDeadlineAt"`
}

// ParsePurgeCredentialSummary reads the structured evidence of a purge
// credential. An unreadable or incomplete summary is not a credential.
func ParsePurgeCredentialSummary(summary string) (PurgeCredentialSummary, error) {
	var parsed PurgeCredentialSummary
	if err := json.Unmarshal([]byte(summary), &parsed); err != nil {
		return parsed, ErrInvalidReceiptInput
	}
	if strings.TrimSpace(parsed.WorkspaceID) == "" || strings.TrimSpace(parsed.ResourceSetID) == "" ||
		strings.TrimSpace(parsed.ReleasedVolumeID) == "" || strings.TrimSpace(parsed.ReleaseOperationID) == "" ||
		parsed.ReleaseOutcome != "confirmed" {
		return parsed, ErrInvalidReceiptInput
	}
	return parsed, nil
}

// ValidatePurgeCredentialReceiptInput checks the evidence shape, not its
// authority. The authenticated coordination handler must read the Workspace
// owner commit before calling the dedicated writer, and the generic HTTP
// receipt writer rejects this type; only the coordination path may append it.
//
// The credential may only claim a release the provider confirmed: it names the
// exact released volume, the exact release operation and the confirmed outcome,
// and it is bound to the Workspace owner commit that accepted the release.
func ValidatePurgeCredentialReceiptInput(r *api.AppendReceiptRequest) error {
	c, receipt := r.GetOwnerCommitEvidence(), r.GetReceipt()
	call := r.GetContext()
	if c == nil || receipt == nil || call == nil || r.GetQuoteAcceptance() != nil || r.GetWalletOperation() != nil ||
		call.GetIdempotencyKey() == "" || len(call.GetIdempotencyKey()) > 512 ||
		call.GetScope().GetTenant().GetTenantId() == "" || call.GetActorId() == "" || r.GetOwnerEvidenceReference() == "" ||
		receipt.GetId() != "" || receipt.GetCreatedAt() != nil || receipt.GetSourceSha() != "" || receipt.GetArtifactDigest() != "" || receipt.GetWorkflowRunId() != "" ||
		receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PROVIDER_ACTION || receipt.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
		receipt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED || receipt.GetOperationId() != r.GetOwnerEvidenceReference() || len(receipt.GetEvidenceSummary()) > 1024 ||
		!artifactDigest.MatchString(r.GetEvidenceDigest()) || r.GetEvidenceDigest() != c.GetAcceptedInputDigest() {
		return ErrInvalidReceiptInput
	}
	// The Workspace owner commit must be this exact purge of this exact
	// Workspace, by this actor in this tenant, and it must be the release
	// obligation that the hot-retention window created.
	if c.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE || c.GetOperationId() != r.GetOwnerEvidenceReference() || c.GetResourceId() == "" ||
		c.GetActorId() != call.GetActorId() || !proto.Equal(c.GetScope(), call.GetScope()) ||
		c.GetCommittedVersion() < 1 || c.GetAcceptedAt() == nil || c.GetAcceptedAt().CheckValid() != nil || c.GetAuthorizationContextId() == "" ||
		c.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES {
		return ErrInvalidReceiptInput
	}
	if got := c.GetAuthorizationResource(); got.GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE || got.GetId() != c.GetResourceId() {
		return ErrInvalidReceiptInput
	}
	summary, err := ParsePurgeCredentialSummary(receipt.GetEvidenceSummary())
	if err != nil {
		return ErrInvalidReceiptInput
	}
	if summary.WorkspaceID != c.GetResourceId() {
		return ErrInvalidReceiptInput
	}
	return nil
}

func purgeCredentialReceiptReferenceKey(reference string) string {
	hash, _ := hashJSON([]string{purgeCredentialReceiptService, "workspace", reference})
	return purgeCredentialReceiptService + ":reference:" + hash
}

// RecordPurgeCredentialReceipt uses the existing immutable evidence store. Two
// scoped locks keep the caller key and original owner reference atomic, exactly
// as the other typed paths do, so a lost response replays the identical
// credential rather than recording the same release twice.
func (s *PostgresStore) RecordPurgeCredentialReceipt(ctx context.Context, r *api.AppendReceiptRequest, authorizeInsert func(context.Context) error) (*PurgeCredentialRecord, error) {
	if err := ValidatePurgeCredentialReceiptInput(r); err != nil {
		return nil, err
	}
	if authorizeInsert == nil {
		return nil, ErrInvalidReceiptInput
	}
	summary, err := ParsePurgeCredentialSummary(r.GetReceipt().GetEvidenceSummary())
	if err != nil {
		return nil, ErrInvalidReceiptInput
	}
	document := purgeCredentialDocument{
		EvidenceDigest:      r.GetEvidenceDigest(),
		WorkspaceID:         summary.WorkspaceID,
		ResourceSetID:       summary.ResourceSetID,
		ReleasedVolumeID:    summary.ReleasedVolumeID,
		ReleaseOutcome:      summary.ReleaseOutcome,
		ReleaseOperationID:  summary.ReleaseOperationID,
		RetentionDeadlineAt: summary.RetentionDeadline,
	}
	receiptJSON, err := protojson.Marshal(r.Receipt)
	if err != nil {
		return nil, ErrInvalidReceiptInput
	}
	commitJSON, err := protojson.Marshal(r.OwnerCommitEvidence)
	if err != nil {
		return nil, ErrInvalidReceiptInput
	}
	document.Receipt, document.OwnerCommitEvidence = receiptJSON, commitJSON
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, ErrInvalidReceiptInput
	}
	var normalized any
	if json.Unmarshal(raw, &normalized) != nil || containsForbiddenReceiptKey(normalized) {
		return nil, ErrInvalidReceiptInput
	}
	requestHash, err := hashJSON(normalized)
	if err != nil {
		return nil, err
	}
	tenant, actor := r.Context.GetScope().GetTenant().GetTenantId(), r.Context.GetActorId()
	workspaceID := r.OwnerCommitEvidence.GetResourceId()
	referenceKey := purgeCredentialReceiptReferenceKey(r.OwnerEvidenceReference)
	callHash, _ := hashJSON([]string{tenant, actor, r.Context.IdempotencyKey})
	callKey := purgeCredentialReceiptService + ":request:" + callHash
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locks := []string{referenceKey, callKey}
	sort.Strings(locks)
	for _, key := range locks {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
			return nil, err
		}
	}
	var previousHash, previousRef string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,response_ref FROM idempotency_keys WHERE id=$1 AND service=$2`, callKey, purgeCredentialReceiptService).Scan(&previousHash, &previousRef)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && (previousHash != requestHash || previousRef != referenceKey) {
		return nil, ErrIdempotencyConflict
	}
	var storedHash, storedPayload string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, referenceKey, PurgeCredentialReceiptType).Scan(&storedHash, &storedPayload)
	if err == nil {
		if storedHash != requestHash {
			return nil, ErrIdempotencyConflict
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		// Waiting on either identity lock may outlive the caller's admission.
		// Re-authorize this insertion while holding both locks; a replay still
		// uses the handler's normal read admission and never changes stored
		// evidence.
		if err := authorizeInsert(ctx); err != nil {
			return nil, err
		}
		now := s.now()
		receiptID := "receipt_purge_" + strings.TrimPrefix(referenceKey, purgeCredentialReceiptService+":reference:")
		stored := proto.Clone(r.Receipt).(*api.Receipt)
		stored.Id, stored.CreatedAt = receiptID, timestamppb.New(now)
		storedJSON, marshalErr := protojson.Marshal(stored)
		if marshalErr != nil {
			return nil, marshalErr
		}
		document.Receipt = storedJSON
		encoded, marshalErr := json.Marshal(document)
		if marshalErr != nil {
			return nil, marshalErr
		}
		// A purge credential moves no money: it carries no billing mode and no
		// amount, so it can never be read as a settled or a zero charge.
		input := ReceiptInput{Type: PurgeCredentialReceiptType, Status: "completed", Surface: "cloud", OrganizationID: tenant, WorkspaceID: workspaceID,
			RequestID: r.Context.RequestId, Actor: map[string]any{"id": actor}, Owner: map[string]any{"name": "workspace", "evidenceReference": r.OwnerEvidenceReference},
			InputRefs: map[string]any{"purgeCredential": json.RawMessage(encoded)}}
		payload, marshalErr := json.Marshal(receiptPayload{ReceiptInput: input})
		if marshalErr != nil {
			return nil, marshalErr
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO evidence_receipts (id,receipt_type,status,organization_id,workspace_id,payload_json,idempotency_key,request_hash,created_at)
			VALUES ($1,$2,'completed',$3,$4,$5,$6,$7,$8)`, receiptID, PurgeCredentialReceiptType, tenant, input.WorkspaceID, string(payload), referenceKey, requestHash, now)
		if err != nil {
			return nil, err
		}
		storedPayload = string(payload)
	} else {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO idempotency_keys (id,service,idempotency_key,request_hash,response_ref) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING`, callKey, purgeCredentialReceiptService, callHash, requestHash, referenceKey); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return decodePurgeCredential(storedPayload)
}

// ReadPurgeCredentialReceipt reads one stored purge credential by its original
// owner reference.
func (s *PostgresStore) ReadPurgeCredentialReceipt(ctx context.Context, reference string) (*PurgeCredentialRecord, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, purgeCredentialReceiptReferenceKey(reference), PurgeCredentialReceiptType).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodePurgeCredential(payload)
}

func decodePurgeCredential(payload string) (*PurgeCredentialRecord, error) {
	var stored receiptPayload
	if err := json.Unmarshal([]byte(payload), &stored); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(stored.InputRefs["purgeCredential"])
	if err != nil {
		return nil, err
	}
	document := purgeCredentialDocument{}
	if err = json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	evidence := &PurgeCredentialEvidence{
		EvidenceDigest:      document.EvidenceDigest,
		WorkspaceID:         document.WorkspaceID,
		ResourceSetID:       document.ResourceSetID,
		ReleasedVolumeID:    document.ReleasedVolumeID,
		ReleaseOutcome:      document.ReleaseOutcome,
		ReleaseOperationID:  document.ReleaseOperationID,
		RetentionDeadlineAt: document.RetentionDeadlineAt,
	}
	evidence.Receipt = &api.Receipt{}
	if err = protojson.Unmarshal(document.Receipt, evidence.Receipt); err != nil {
		return nil, err
	}
	evidence.OwnerCommitEvidence = &api.OwnerCommitEvidence{}
	if err = protojson.Unmarshal(document.OwnerCommitEvidence, evidence.OwnerCommitEvidence); err != nil {
		return nil, err
	}
	// ActorID is the stored receipt's own provenance projection. It is
	// caller-owned and privacy-mutable, so it is reporting only: it is never
	// authorization authority - that is the immutable OwnerCommitEvidence.
	return &PurgeCredentialRecord{Evidence: evidence, TenantID: stored.OrganizationID, ActorID: stringFromAny(stored.Actor["id"]), WorkspaceID: stored.WorkspaceID}, nil
}
