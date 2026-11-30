package ledger

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

const (
	StopRefundReceiptType       = "workspace.stop_refund.v1"
	ArchiveConfirmedReceiptType = "workspace.archive_confirmed.v1"
)

type serverlessReceiptEvidence struct {
	Receipt json.RawMessage         `json:"receipt"`
	Commit  json.RawMessage         `json:"ownerCommitEvidence"`
	Wallet  json.RawMessage         `json:"walletOperation,omitempty"`
	Archive *archiveReceiptEvidence `json:"archive,omitempty"`
}

type archiveReceiptEvidence struct {
	ResourceSetID string `json:"resourceSetId"`
	ObjectKey     string `json:"archiveObjectKey"`
	SHA256        string `json:"archiveSha256"`
	SizeBytes     int64  `json:"archiveSizeBytes"`
}

type ServerlessReceiptRecord struct {
	Receipt     *api.Receipt
	Commit      *api.OwnerCommitEvidence
	TenantID    string
	WorkspaceID string
}

func ValidateServerlessReceiptInput(r *api.AppendReceiptRequest) error {
	receipt, c, call := r.GetReceipt(), r.GetOwnerCommitEvidence(), r.GetContext()
	if receipt == nil || c == nil || call == nil || r.GetQuoteAcceptance() != nil || r.GetGatewayWalletAdjustmentEvidence() != nil ||
		strings.TrimSpace(call.GetIdempotencyKey()) == "" || len(call.GetIdempotencyKey()) > 512 ||
		call.GetScope().GetTenant().GetTenantId() == "" || call.GetActorId() == "" || strings.TrimSpace(r.GetOwnerEvidenceReference()) == "" ||
		receipt.GetId() != "" || receipt.GetCreatedAt() != nil || receipt.GetSourceSha() != "" || receipt.GetArtifactDigest() != "" || receipt.GetWorkflowRunId() != "" ||
		receipt.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE || receipt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED ||
		len(receipt.GetEvidenceSummary()) > 1024 || !artifactDigest.MatchString(r.GetEvidenceDigest()) || r.GetEvidenceDigest() != c.GetAcceptedInputDigest() ||
		c.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE || strings.TrimSpace(c.GetOperationId()) == "" || receipt.GetOperationId() != c.GetOperationId() ||
		strings.TrimSpace(c.GetResourceId()) == "" || c.GetActorId() != call.GetActorId() || !proto.Equal(c.GetScope(), call.GetScope()) ||
		c.GetCommittedVersion() < 1 || !c.GetAcceptedAt().IsValid() || c.GetAuthorizationContextId() == "" ||
		c.GetAuthorizationResource().GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE ||
		c.GetAuthorizationResource().GetId() != c.GetResourceId() {
		return ErrInvalidReceiptInput
	}
	switch receipt.GetKind() {
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND:
		wallet := r.GetWalletOperation()
		if c.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE ||
			r.GetOwnerEvidenceReference() != c.GetOperationId() || wallet == nil || wallet.GetId() == "" ||
			wallet.GetWorkspaceId() != c.GetResourceId() || wallet.GetAmountUsdMicros() < 0 ||
			wallet.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_STOP_REFUND ||
			wallet.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED {
			return ErrInvalidReceiptInput
		}
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED:
		if r.GetWalletOperation() != nil ||
			(c.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE &&
				c.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE) {
			return ErrInvalidReceiptInput
		}
	default:
		return ErrInvalidReceiptInput
	}
	return nil
}

func ValidateArchiveReadback(actual *api.ResourceReadback, workspaceID string) error {
	sha := strings.TrimPrefix(actual.GetArchiveSha256(), "sha256:")
	sum, err := hex.DecodeString(sha)
	if actual.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || !actual.GetPodAbsent() ||
		actual.GetWorkspaceId() != workspaceID || strings.TrimSpace(actual.GetResourceSetId()) == "" ||
		strings.TrimSpace(actual.GetArchiveObjectKey()) == "" || err != nil || len(sum) != 32 || actual.GetArchiveSizeBytes() <= 0 {
		return ErrInvalidReceiptInput
	}
	return nil
}

func serverlessReceiptReferenceKey(receiptType, reference string) string {
	hash, _ := hashJSON([]string{receiptType, "workspace", reference})
	return receiptType + ":reference:" + hash
}

// RecordServerlessReceipt stores the owner evidence after the RPC has re-read
// its authorities. The caller key and reference each bind to the same evidence.
func (s *PostgresStore) RecordServerlessReceipt(ctx context.Context, r *api.AppendReceiptRequest, archive *api.ResourceReadback, authorizeInsert func(context.Context) error) (*api.Receipt, error) {
	if err := ValidateServerlessReceiptInput(r); err != nil {
		return nil, err
	}
	if authorizeInsert == nil {
		return nil, ErrInvalidReceiptInput
	}
	receiptType := StopRefundReceiptType
	var evidence serverlessReceiptEvidence
	var err error
	if r.GetReceipt().GetKind() == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED {
		receiptType = ArchiveConfirmedReceiptType
		if err := ValidateArchiveReadback(archive, r.GetOwnerCommitEvidence().GetResourceId()); err != nil {
			return nil, err
		}
		evidence.Archive = &archiveReceiptEvidence{archive.GetResourceSetId(), archive.GetArchiveObjectKey(), archive.GetArchiveSha256(), archive.GetArchiveSizeBytes()}
	} else {
		evidence.Wallet, err = protojson.Marshal(r.GetWalletOperation())
		if err != nil {
			return nil, err
		}
	}
	evidence.Receipt, err = protojson.Marshal(r.GetReceipt())
	if err != nil {
		return nil, err
	}
	evidence.Commit, err = protojson.Marshal(r.GetOwnerCommitEvidence())
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		return nil, err
	}
	var normalized any
	if json.Unmarshal(raw, &normalized) != nil || containsForbiddenReceiptKey(normalized) {
		return nil, ErrInvalidReceiptInput
	}
	requestHash, err := hashJSON(normalized)
	if err != nil {
		return nil, err
	}

	call := r.GetContext()
	tenant, actor := call.GetScope().GetTenant().GetTenantId(), call.GetActorId()
	refKey := serverlessReceiptReferenceKey(receiptType, r.GetOwnerEvidenceReference())
	callHash, _ := hashJSON([]string{tenant, actor, call.GetIdempotencyKey()})
	callKey := receiptType + ":request:" + callHash
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locks := []string{refKey, callKey}
	sort.Strings(locks)
	for _, key := range locks {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
			return nil, err
		}
	}

	var previousHash, previousRef string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,response_ref FROM idempotency_keys WHERE id=$1 AND service=$2`, callKey, receiptType).Scan(&previousHash, &previousRef)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && (previousHash != requestHash || previousRef != refKey) {
		return nil, ErrIdempotencyConflict
	}

	var storedHash, payload string
	err = tx.QueryRowContext(ctx, `SELECT request_hash,payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`, refKey, receiptType).Scan(&storedHash, &payload)
	switch {
	case err == nil:
		if storedHash != requestHash {
			return nil, ErrIdempotencyConflict
		}
	case errors.Is(err, sql.ErrNoRows):
		if err := authorizeInsert(ctx); err != nil {
			return nil, err
		}
		now := s.now()
		receipt := proto.Clone(r.GetReceipt()).(*api.Receipt)
		receipt.Id = "receipt_serverless_" + strings.TrimPrefix(refKey, receiptType+":reference:")
		receipt.CreatedAt = timestamppb.New(now)
		evidence.Receipt, err = protojson.Marshal(receipt)
		if err != nil {
			return nil, err
		}
		input := ReceiptInput{Type: receiptType, Status: "completed", Surface: "cloud", OrganizationID: tenant,
			WorkspaceID: r.GetOwnerCommitEvidence().GetResourceId(), RequestID: call.GetRequestId(), Actor: map[string]any{"id": actor},
			Owner:     map[string]any{"name": "workspace", "evidenceReference": r.GetOwnerEvidenceReference()},
			InputRefs: map[string]any{"serverlessReceipt": evidence},
		}
		encoded, err := json.Marshal(receiptPayload{ReceiptInput: input})
		if err != nil {
			return nil, err
		}
		payload = string(encoded)
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_receipts (id,receipt_type,status,organization_id,workspace_id,payload_json,idempotency_key,request_hash,created_at)
   VALUES ($1,$2,'completed',$3,$4,$5,$6,$7,$8)`, receipt.Id, receiptType, tenant, input.WorkspaceID, payload, refKey, requestHash, now); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO idempotency_keys (id,service,idempotency_key,request_hash,response_ref) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING`,
		callKey, receiptType, callHash, requestHash, refKey); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	stored, err := decodeServerlessReceipt(payload)
	if err != nil {
		return nil, err
	}
	return stored.Receipt, nil
}

func (s *PostgresStore) ReadServerlessReceipt(ctx context.Context, receiptType, reference string) (*ServerlessReceiptRecord, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM evidence_receipts WHERE idempotency_key=$1 AND receipt_type=$2`,
		serverlessReceiptReferenceKey(receiptType, reference), receiptType).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodeServerlessReceipt(payload)
}

func decodeServerlessReceipt(payload string) (*ServerlessReceiptRecord, error) {
	var stored receiptPayload
	if err := json.Unmarshal([]byte(payload), &stored); err != nil {
		return nil, err
	}
	evidence, err := decodeServerlessEvidence(stored)
	if err != nil {
		return nil, err
	}
	receipt, commit := &api.Receipt{}, &api.OwnerCommitEvidence{}
	if err := protojson.Unmarshal(evidence.Receipt, receipt); err != nil {
		return nil, err
	}
	if err := protojson.Unmarshal(evidence.Commit, commit); err != nil {
		return nil, err
	}
	return &ServerlessReceiptRecord{Receipt: receipt, Commit: commit, TenantID: stored.OrganizationID, WorkspaceID: stored.WorkspaceID}, nil
}

func decodeServerlessEvidence(stored receiptPayload) (serverlessReceiptEvidence, error) {
	var evidence serverlessReceiptEvidence
	raw, err := json.Marshal(stored.InputRefs["serverlessReceipt"])
	if err != nil {
		return evidence, err
	}
	err = json.Unmarshal(raw, &evidence)
	return evidence, err
}
