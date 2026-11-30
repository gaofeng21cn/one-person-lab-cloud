package ledger

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

// ErrInvalidReceiptCursor reports a malformed or tampered receipt pagination cursor.
var ErrInvalidReceiptCursor = errors.New("invalid receipt cursor")

type publicReceiptCursor struct {
	CreatedAt string `json:"createdAt"`
	ID        string `json:"id"`
}

func encodePublicReceiptCursor(createdAt time.Time, id string) (string, error) {
	raw, err := json.Marshal(publicReceiptCursor{
		CreatedAt: createdAt.UTC().Format(time.RFC3339Nano),
		ID:        id,
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodePublicReceiptCursor(cursor string) (time.Time, string, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" || trimmed != cursor {
		return time.Time{}, "", ErrInvalidReceiptCursor
	}
	decoded, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return time.Time{}, "", ErrInvalidReceiptCursor
	}
	var parsed publicReceiptCursor
	dec := json.NewDecoder(strings.NewReader(string(decoded)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil || parsed.ID == "" || parsed.CreatedAt == "" {
		return time.Time{}, "", ErrInvalidReceiptCursor
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parsed.CreatedAt)
	if err != nil || createdAt.IsZero() {
		return time.Time{}, "", ErrInvalidReceiptCursor
	}
	return createdAt.UTC(), parsed.ID, nil
}

// ListPublicReceipts returns paginated public receipt summaries ordered newest-first.
// Private actor identities and OwnerCommitEvidence blobs are stripped at projection time.
func (s *PostgresStore) ListPublicReceipts(ctx context.Context, cursor string, limit int32, artifactDigestFilter string) (*api.ReceiptPage, error) {
	if limit == 0 {
		limit = DefaultReceiptPageSize
	}
	if limit < 0 || limit > MaxReceiptPageSize {
		return nil, ErrInvalidReceiptQuery
	}
	digest := strings.TrimSpace(artifactDigestFilter)
	if digest != "" && !artifactDigest.MatchString(digest) {
		return nil, ErrInvalidReceiptQuery
	}
	var (
		clauses []string
		args    []any
	)
	if digest != "" {
		args = append(args, digest)
		clauses = append(clauses, fmt.Sprintf("artifact_id = $%d", len(args)))
	}
	if cursor != "" {
		createdAt, id, err := decodePublicReceiptCursor(cursor)
		if err != nil {
			return nil, err
		}
		args = append(args, createdAt, id)
		clauses = append(clauses, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	query := `SELECT id, receipt_type, status, job_id, artifact_id, payload_json, created_at FROM evidence_receipts`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit+1)
	query += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type scannedRow struct {
		id          string
		receiptType string
		status      string
		jobID       string
		artifactID  string
		payloadJSON string
		createdAt   time.Time
	}
	var items []*api.Receipt
	var lastRow scannedRow
	hasMore := false
	for rows.Next() {
		var row scannedRow
		if err := rows.Scan(&row.id, &row.receiptType, &row.status, &row.jobID, &row.artifactID, &row.payloadJSON, &row.createdAt); err != nil {
			return nil, err
		}
		if len(items) == int(limit) {
			hasMore = true
			break
		}
		projected, err := projectPublicReceipt(row.id, row.receiptType, row.status, row.jobID, row.artifactID, row.payloadJSON, row.createdAt)
		if err != nil {
			return nil, err
		}
		items = append(items, projected)
		lastRow = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	page := &api.ReceiptPage{Items: items}
	if hasMore {
		next, err := encodePublicReceiptCursor(lastRow.createdAt, lastRow.id)
		if err != nil {
			return nil, err
		}
		page.NextCursor = proto.String(next)
	}
	return page, nil
}

// GetPublicReceipt returns one public receipt projection by its immutable Ledger ID.
func (s *PostgresStore) GetPublicReceipt(ctx context.Context, receiptID string) (*api.Receipt, error) {
	id := strings.TrimSpace(receiptID)
	if id == "" || id != receiptID {
		return nil, ErrInvalidReceiptQuery
	}
	var receiptType, rowStatus, jobID, artifactID, payloadJSON string
	var createdAt time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT receipt_type, status, job_id, artifact_id, payload_json, created_at FROM evidence_receipts WHERE id = $1`, id).
		Scan(&receiptType, &rowStatus, &jobID, &artifactID, &payloadJSON, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}
	return projectPublicReceipt(id, receiptType, rowStatus, jobID, artifactID, payloadJSON, createdAt)
}

func projectPublicReceipt(id, receiptType, rowStatus, jobID, artifactID, payloadJSON string, createdAt time.Time) (*api.Receipt, error) {
	var stored receiptPayload
	if err := decodeStoredJSON(payloadJSON, &stored); err != nil {
		return nil, err
	}
	if receipt := projectTypedCoordinationReceipt(id, receiptType, rowStatus, stored, createdAt); receipt != nil {
		return receipt, nil
	}
	if eventRaw, ok := stored.InputRefs["domainEvent"]; ok {
		if encoded, err := json.Marshal(eventRaw); err == nil {
			var event api.EventEnvelope
			if protojson.Unmarshal(encoded, &event) == nil {
				return projectDomainEventReceipt(id, rowStatus, jobID, artifactID, &event, createdAt), nil
			}
		}
	}
	out := &api.Receipt{
		Id:              id,
		Kind:            mapReceiptTypeToKind(receiptType),
		Owner:           mapReceiptOwner(stringFromAny(stored.Owner["name"]), receiptType),
		Outcome:         mapReceiptStatusToOutcome(rowStatus),
		EvidenceSummary: nonEmptyEvidenceSummary(receiptType, rowStatus),
		CreatedAt:       timestamppb.New(createdAt.UTC()),
	}
	if artifactDigest.MatchString(artifactID) {
		out.ArtifactDigest = proto.String(artifactID)
	} else if d := stringFromAny(stored.Execution["artifactDigest"]); artifactDigest.MatchString(d) {
		out.ArtifactDigest = proto.String(d)
	}
	if sha := strings.TrimSpace(stringFromAny(stored.Execution["sourceSha"])); sha != "" {
		out.SourceSha = proto.String(sha)
	}
	if opID := firstNonEmptyString(jobID, stringFromAny(stored.Execution["operationId"]), stored.RequestID); opID != "" {
		out.OperationId = proto.String(opID)
	}
	if wfID := strings.TrimSpace(stringFromAny(stored.Execution["workflowRunId"])); wfID != "" {
		out.WorkflowRunId = proto.String(wfID)
	}
	return out, nil
}

func projectTypedCoordinationReceipt(id, receiptType, rowStatus string, stored receiptPayload, createdAt time.Time) *api.Receipt {
	var embedded *api.Receipt
	switch receiptType {
	case StopRefundReceiptType, ArchiveConfirmedReceiptType:
		if evidence, err := decodeServerlessEvidence(stored); err == nil {
			var receipt api.Receipt
			if protojson.Unmarshal(evidence.Receipt, &receipt) == nil {
				embedded = &receipt
			}
		}
	case LocalNoChargeReceiptType:
		if raw, err := json.Marshal(stored.InputRefs["localNoCharge"]); err == nil {
			var ev api.LocalNoChargeReceiptEvidence
			if protojson.Unmarshal(raw, &ev) == nil && ev.GetReceipt() != nil {
				embedded = ev.GetReceipt()
			}
		}
	case WalletActionReceiptType:
		if raw, err := json.Marshal(stored.InputRefs["walletAction"]); err == nil {
			var ev api.WalletActionReceiptEvidence
			if protojson.Unmarshal(raw, &ev) == nil && ev.GetReceipt() != nil {
				embedded = ev.GetReceipt()
			}
		}
	case ProviderActionReceiptType:
		if raw, err := json.Marshal(stored.InputRefs["providerAction"]); err == nil {
			var ev api.ProviderActionReceiptEvidence
			if protojson.Unmarshal(raw, &ev) == nil && ev.GetReceipt() != nil {
				embedded = ev.GetReceipt()
			}
		}
	case GatewayWalletAdjustmentReceiptType:
		if raw, err := json.Marshal(stored.InputRefs["gatewayWalletAdjustment"]); err == nil {
			var ev api.GatewayWalletAdjustmentReceiptEvidence
			if protojson.Unmarshal(raw, &ev) == nil && ev.GetReceipt() != nil {
				embedded = ev.GetReceipt()
			}
		}
	case PlanChangeReceiptType:
		if raw, err := json.Marshal(stored.InputRefs["planChange"]); err == nil {
			var env storedPlanChangeEnvelope
			var r api.Receipt
			if json.Unmarshal(raw, &env) == nil && protojson.Unmarshal(env.Receipt, &r) == nil {
				embedded = &r
			}
		}
	case PlanChangeRefundReceiptType:
		if raw, err := json.Marshal(stored.InputRefs["planChangeRefund"]); err == nil {
			var env storedPlanChangeRefundEnvelope
			var r api.Receipt
			if json.Unmarshal(raw, &env) == nil && protojson.Unmarshal(env.Receipt, &r) == nil {
				embedded = &r
			}
		}
	}
	if embedded == nil {
		return nil
	}
	out := proto.Clone(embedded).(*api.Receipt)
	out.Id = id
	out.CreatedAt = timestamppb.New(createdAt.UTC())
	if out.Kind == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_UNSPECIFIED {
		out.Kind = mapReceiptTypeToKind(receiptType)
	}
	if out.Owner == api.OwnerEnum_OWNER_ENUM_UNSPECIFIED {
		out.Owner = mapReceiptOwner(stringFromAny(stored.Owner["name"]), receiptType)
	}
	if out.Outcome == api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_UNSPECIFIED {
		out.Outcome = mapReceiptStatusToOutcome(rowStatus)
	}
	if strings.TrimSpace(out.EvidenceSummary) == "" {
		out.EvidenceSummary = nonEmptyEvidenceSummary(receiptType, rowStatus)
	}
	if out.ArtifactDigest != nil && !artifactDigest.MatchString(out.GetArtifactDigest()) {
		out.ArtifactDigest = nil
	}
	return out
}

func projectDomainEventReceipt(id, rowStatus, jobID, artifactID string, event *api.EventEnvelope, createdAt time.Time) *api.Receipt {
	out := &api.Receipt{
		Id:              id,
		Kind:            mapReceiptTypeToKind(event.GetEventType()),
		Owner:           mapReceiptOwner(event.GetOwner(), event.GetEventType()),
		Outcome:         mapReceiptStatusToOutcome(rowStatus),
		EvidenceSummary: nonEmptyEvidenceSummary(event.GetEventType(), rowStatus),
		CreatedAt:       timestamppb.New(createdAt.UTC()),
	}
	if artifactDigest.MatchString(artifactID) {
		out.ArtifactDigest = proto.String(artifactID)
	}
	if opID := firstNonEmptyString(jobID, event.GetAggregateId()); opID != "" {
		out.OperationId = proto.String(opID)
	}
	return out
}

func mapReceiptTypeToKind(receiptType string) api.ReceiptKindEnum {
	switch receiptType {
	case StopRefundReceiptType:
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND
	case ArchiveConfirmedReceiptType:
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED
	case GatewayWalletAdjustmentReceiptType:
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_GATEWAY_WALLET_ADJUSTMENT
	case LocalNoChargeReceiptType:
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_LOCAL_NO_CHARGE
	case WalletActionReceiptType:
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION
	case ProviderActionReceiptType, "fabric.resources_observed.v1":
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PROVIDER_ACTION
	case "wallet.operation_observed.v1":
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION
	case "package.uploaded.v1", "build.artifact_confirmed.v1", "build.failed.v1", "capability.version_registered.v1":
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_CANDIDATE
	case "serve.agent_readiness_observed.v1", "serve.access_observed.v1":
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_DEPLOYMENT
	case "catalog.policy_changed.v1":
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_RELEASE
	}
	lower := strings.ToLower(receiptType)
	switch {
	case strings.Contains(lower, "wallet_adjustment"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_GATEWAY_WALLET_ADJUSTMENT
	case strings.Contains(lower, "local_no_charge"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_LOCAL_NO_CHARGE
	case strings.Contains(lower, "wallet_action"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION
	case strings.Contains(lower, "provider_action"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PROVIDER_ACTION
	case strings.Contains(lower, "plan_change_failure"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE_FAILURE_COMPENSATION
	case strings.Contains(lower, "plan_change"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PLAN_CHANGE
	case strings.Contains(lower, "supplemental_charge"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_CHARGE
	case strings.Contains(lower, "supplemental_deletion_refund"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SUPPLEMENTAL_DELETION_REFUND
	case strings.Contains(lower, "next_period_plan_settlement"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_NEXT_PERIOD_PLAN_SETTLEMENT
	case strings.Contains(lower, "rollback"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_ROLLBACK
	case strings.Contains(lower, "release"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_RELEASE
	case strings.Contains(lower, "qualification"):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_QUALIFICATION
	case strings.Contains(lower, "source_check") || strings.HasPrefix(lower, "source."):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_SOURCE_CHECK
	case strings.Contains(lower, "deployment") || strings.Contains(lower, "serve."):
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_DEPLOYMENT
	default:
		return api.ReceiptKindEnum_RECEIPT_KIND_ENUM_CANDIDATE
	}
}

func mapReceiptOwner(ownerName, receiptType string) api.OwnerEnum {
	key := "OWNER_ENUM_" + strings.ToUpper(strings.TrimSpace(ownerName))
	if value, ok := api.OwnerEnum_value[key]; ok && value != 0 {
		return api.OwnerEnum(value)
	}
	lower := strings.ToLower(receiptType)
	switch {
	case strings.HasPrefix(lower, "workspace.") || strings.HasPrefix(lower, "billing."):
		return api.OwnerEnum_OWNER_ENUM_WORKSPACE
	case strings.HasPrefix(lower, "gateway.") || strings.HasPrefix(lower, "wallet."):
		return api.OwnerEnum_OWNER_ENUM_GATEWAY
	case strings.HasPrefix(lower, "fabric."):
		return api.OwnerEnum_OWNER_ENUM_FABRIC
	case strings.HasPrefix(lower, "serve."):
		return api.OwnerEnum_OWNER_ENUM_SERVE
	case strings.HasPrefix(lower, "build."):
		return api.OwnerEnum_OWNER_ENUM_BUILD
	case strings.HasPrefix(lower, "package.") || strings.HasPrefix(lower, "capability."):
		return api.OwnerEnum_OWNER_ENUM_CAPABILITY
	case strings.HasPrefix(lower, "catalog."):
		return api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG
	case strings.HasPrefix(lower, "runtime"):
		return api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL
	case strings.HasPrefix(lower, "tenant."):
		return api.OwnerEnum_OWNER_ENUM_TENANT
	default:
		return api.OwnerEnum_OWNER_ENUM_LEDGER
	}
}

func mapReceiptStatusToOutcome(rowStatus string) api.ReceiptOutcomeEnum {
	switch strings.ToLower(strings.TrimSpace(rowStatus)) {
	case "completed", "succeeded", "confirmed", "recorded":
		return api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED
	case "failed", "rejected":
		return api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_REJECTED
	default:
		return api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_UNKNOWN
	}
}

func nonEmptyEvidenceSummary(receiptType, rowStatus string) string {
	return fmt.Sprintf("%s (%s)", strings.TrimSpace(receiptType), strings.TrimSpace(rowStatus))
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
