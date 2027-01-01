package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/ownerstore"
)

// GatewayStore is the owner-local persistence for the `gateway` schema. It is a
// second data owner inside the Gateway Integration deployment unit: it never
// touches the tenant schema and the tenant store never touches this one.
type GatewayStore struct {
	db    *sql.DB
	store *ownerstore.Store
}

// ErrGatewayWalletUnknown reports an unknown wallet operation in this owner.
var ErrGatewayWalletUnknown = errors.New("gateway wallet operation not found")

// ErrGatewayWalletConflict reports a stored wallet operation that differs from
// the submitted command identity.
var ErrGatewayWalletConflict = errors.New("gateway wallet operation conflicts with stored evidence")

// NewGatewayStore opens the gateway owner store over an already-migrated
// opl_gateway connection.
func NewGatewayStore(db *sql.DB) (*GatewayStore, error) {
	if db == nil {
		return nil, errors.New("gateway database connection required")
	}
	store, err := ownerstore.New(db, "gateway")
	if err != nil {
		return nil, err
	}
	return &GatewayStore{db: db, store: store}, nil
}

// Store exposes the policy-free ownerstore handle for owner Operations and
// command idempotency.
func (s *GatewayStore) Store() *ownerstore.Store { return s.store }

// DB exposes the owner connection for transactional call sites.
func (s *GatewayStore) DB() *sql.DB { return s.db }

// Ready reports whether the gateway database answers.
func (s *GatewayStore) Ready(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("gateway database is not open")
	}
	return s.db.PingContext(ctx)
}

// WalletBinding is one active tenant-wallet binding.
type WalletBinding struct {
	ID                   string
	TenantID             string
	BillingSub2APIUserID string
	DelegationRef        string
	VerificationRef      string
	BoundAt              time.Time
	Version              int64
}

// ErrWalletBindingAbsent reports that the Tenant has no active wallet binding.
var ErrWalletBindingAbsent = errors.New("tenant has no active wallet binding")

// ErrWalletBindingVersionConflict reports a stale expected binding version.
var ErrWalletBindingVersionConflict = errors.New("wallet binding version conflict")

// ReadActiveWalletBinding returns the one active binding for a tenant. An absent
// binding is reported, never synthesized.
func (s *GatewayStore) ReadActiveWalletBinding(ctx context.Context, tenantID string) (WalletBinding, error) {
	var binding WalletBinding
	err := s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at
		FROM gateway.tenant_wallet_bindings
		WHERE tenant_id = $1 AND revoked_at IS NULL`, tenantID).
		Scan(&binding.ID, &binding.TenantID, &binding.BillingSub2APIUserID, &binding.DelegationRef, &binding.VerificationRef, &binding.BoundAt)
	if errors.Is(err, sql.ErrNoRows) {
		return WalletBinding{}, ErrWalletBindingAbsent
	}
	if err != nil {
		return WalletBinding{}, err
	}
	version, err := s.bindingVersion(ctx, tenantID)
	if err != nil {
		return WalletBinding{}, err
	}
	binding.Version = version
	return binding, nil
}

// ReadWalletBinding resolves the immutable binding of a recorded operation.
// Revocation changes new spending authority, not the wallet of prior obligations.
func (s *GatewayStore) ReadWalletBinding(ctx context.Context, id string) (WalletBinding, error) {
	var binding WalletBinding
	err := s.db.QueryRowContext(ctx, `SELECT id,tenant_id,billing_sub2api_user_id,delegation_ref,verification_evidence_ref,bound_at FROM gateway.tenant_wallet_bindings WHERE id=$1`, id).Scan(&binding.ID, &binding.TenantID, &binding.BillingSub2APIUserID, &binding.DelegationRef, &binding.VerificationRef, &binding.BoundAt)
	return binding, err
}

// ReadActiveWalletBindingsBySubjects batch-resolves active tenant bindings keyed
// by Gateway subject ID (`billing_sub2api_user_id`).
func (s *GatewayStore) ReadActiveWalletBindingsBySubjects(ctx context.Context, subjectIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(subjectIDs))
	if len(subjectIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(subjectIDs))
	placeholders := make([]string, 0, len(subjectIDs))
	for _, id := range subjectIDs {
		args = append(args, id)
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT billing_sub2api_user_id, tenant_id
		FROM gateway.tenant_wallet_bindings
		WHERE billing_sub2api_user_id IN (`+strings.Join(placeholders, ",")+`) AND revoked_at IS NULL`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var subjectID, tenantID string
		if scanErr := rows.Scan(&subjectID, &tenantID); scanErr != nil {
			return nil, scanErr
		}
		out[subjectID] = tenantID
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *GatewayStore) bindingVersion(ctx context.Context, tenantID string) (int64, error) {
	var count int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM gateway.tenant_wallet_bindings WHERE tenant_id = $1`, tenantID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// BindWalletBinding atomically revokes the previous active binding and records the
// new one at the next monotonically increasing version. The expected version is a
// compare-and-set: a stale caller never overwrites a newer binding.
func (s *GatewayStore) BindWalletBinding(ctx context.Context, binding WalletBinding, expectedVersion int64) (WalletBinding, error) {
	binding = WalletBinding{ID: binding.ID, TenantID: binding.TenantID, BillingSub2APIUserID: binding.BillingSub2APIUserID, DelegationRef: binding.DelegationRef, VerificationRef: binding.VerificationRef}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletBinding{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "gateway.wallet_binding:"+binding.TenantID); err != nil {
		return WalletBinding{}, err
	}
	var current int64
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM gateway.tenant_wallet_bindings WHERE tenant_id = $1`, binding.TenantID).Scan(&current); err != nil {
		return WalletBinding{}, err
	}
	// Replay of the same command identity: this exact binding already exists and
	// is still active, so the owner answers with it and writes nothing. A revoked
	// row means a newer binding replaced it, and the version check below refuses
	// the stale command instead of resurrecting it.
	var existing WalletBinding
	replay := tx.QueryRowContext(ctx, `
		SELECT id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at
		FROM gateway.tenant_wallet_bindings WHERE id = $1 AND revoked_at IS NULL`, binding.ID)
	err = replay.Scan(&existing.ID, &existing.TenantID, &existing.BillingSub2APIUserID, &existing.DelegationRef, &existing.VerificationRef, &existing.BoundAt)
	if err == nil {
		existing.Version = current
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return WalletBinding{}, err
	}
	if current != expectedVersion {
		return WalletBinding{}, ErrWalletBindingVersionConflict
	}
	now := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `UPDATE gateway.tenant_wallet_bindings SET revoked_at = $2, updated_at = $2 WHERE tenant_id = $1 AND revoked_at IS NULL`, binding.TenantID, now); err != nil {
		return WalletBinding{}, err
	}
	binding.BoundAt = now
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO gateway.tenant_wallet_bindings (id, tenant_id, billing_sub2api_user_id, delegation_ref, verification_evidence_ref, bound_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $6, $6)`,
		binding.ID, binding.TenantID, binding.BillingSub2APIUserID, binding.DelegationRef, binding.VerificationRef, binding.BoundAt); err != nil {
		return WalletBinding{}, err
	}
	if err = tx.Commit(); err != nil {
		return WalletBinding{}, err
	}
	binding.Version = current + 1
	return binding, nil
}

// WalletRecord is one owner-local wallet operation.
type WalletRecord struct {
	ID                        string
	TenantID                  string
	WorkspaceID               string
	WalletBindingID           string
	Kind                      string
	Status                    string
	AmountUSDMicros           int64
	OriginalOperationID       string
	BusinessKey               string
	RequestFingerprint        string
	ExternalReference         string
	ReceiptID                 string
	RefundEntitlementRef      string
	ErrorCode                 string
	Purpose                   string
	PlanChangeID              string
	CoverageStart             time.Time
	CoverageEnd               time.Time
	RefundEntitlementSnapshot []byte
	ConfirmedAt               time.Time
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
	// ActorID and Reason name the operator who ordered an operator-initiated
	// balance change and why. A Workspace obligation carries no operator, so
	// exactly one of the two attributions is present.
	ActorID string
	Reason  string
}

// ReadWalletOperation reads one wallet operation by its own id.
func (s *GatewayStore) ReadWalletOperation(ctx context.Context, id string) (WalletRecord, error) {
	return s.scanWallet(ctx, s.db.QueryRowContext(ctx, walletSelect+` WHERE id = $1`, id))
}

// ReadWalletOperationByBusinessKey reads one wallet operation by its immutable
// business idempotency key (the Workspace order step key).
func (s *GatewayStore) ReadWalletOperationByBusinessKey(ctx context.Context, key string) (WalletRecord, error) {
	return s.scanWallet(ctx, s.db.QueryRowContext(ctx, walletSelect+` WHERE business_idempotency_key = $1`, key))
}

const walletSelect = `SELECT id, tenant_id, COALESCE(workspace_id,''), wallet_binding_id, kind, status, amount_usd_micros,
	COALESCE(original_wallet_operation_id,''), business_idempotency_key, request_fingerprint,
	COALESCE(external_reference,''), COALESCE(receipt_id,''), COALESCE(refund_entitlement_ref,''), COALESCE(error_code,''),
	COALESCE(purpose,''), confirmed_at, created_at, updated_at, COALESCE(plan_change_id,''), coverage_start, coverage_end,
	refund_entitlement_snapshot, COALESCE(actor_id,''), COALESCE(reason,'')
	FROM gateway.wallet_operations`

type rowScanner interface{ Scan(...any) error }

func (s *GatewayStore) scanWallet(ctx context.Context, row rowScanner) (WalletRecord, error) {
	var record WalletRecord
	var confirmed sql.NullTime
	var coverageStart, coverageEnd sql.NullTime
	var refundSnapshot []byte
	err := row.Scan(&record.ID, &record.TenantID, &record.WorkspaceID, &record.WalletBindingID, &record.Kind, &record.Status, &record.AmountUSDMicros,
		&record.OriginalOperationID, &record.BusinessKey, &record.RequestFingerprint, &record.ExternalReference, &record.ReceiptID,
		&record.RefundEntitlementRef, &record.ErrorCode, &record.Purpose, &confirmed, &record.CreatedAt, &record.UpdatedAt, &record.PlanChangeID, &coverageStart, &coverageEnd,
		&refundSnapshot, &record.ActorID, &record.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return WalletRecord{}, ErrGatewayWalletUnknown
	}
	if err != nil {
		return WalletRecord{}, err
	}
	record.CreatedAt = record.CreatedAt.UTC()
	record.UpdatedAt = record.UpdatedAt.UTC()
	if len(refundSnapshot) > 0 {
		record.RefundEntitlementSnapshot = append([]byte(nil), refundSnapshot...)
	}
	if confirmed.Valid {
		record.ConfirmedAt = confirmed.Time.UTC()
	}
	if coverageStart.Valid {
		record.CoverageStart = coverageStart.Time.UTC()
	}
	if coverageEnd.Valid {
		record.CoverageEnd = coverageEnd.Time.UTC()
	}
	return record, nil
}

// ReserveWalletOperation inserts the requested wallet operation and returns the
// existing row when the same business key already exists, so a replayed command
// resolves to the one original operation instead of a second one.
func (s *GatewayStore) ReserveWalletOperation(ctx context.Context, record WalletRecord) (WalletRecord, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletRecord{}, false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "gateway.wallet_operation:"+record.BusinessKey); err != nil {
		return WalletRecord{}, false, err
	}
	existing, err := s.scanWallet(ctx, tx.QueryRowContext(ctx, walletSelect+` WHERE business_idempotency_key = $1`, record.BusinessKey))
	switch {
	case err == nil:
		if existing.RequestFingerprint != record.RequestFingerprint || existing.TenantID != record.TenantID || existing.WorkspaceID != record.WorkspaceID {
			return WalletRecord{}, false, ErrGatewayWalletConflict
		}
		return existing, true, nil
	case !errors.Is(err, ErrGatewayWalletUnknown):
		return WalletRecord{}, false, err
	}
	// Serialize all refund routes on the original charge, including pending amounts.
	if record.Kind == "refund" || record.Kind == "business_refund" || record.Kind == "stop_refund" {
		original, readErr := s.scanWallet(ctx, tx.QueryRowContext(ctx, walletSelect+` WHERE id=$1 FOR UPDATE`, record.OriginalOperationID))
		if errors.Is(readErr, ErrGatewayWalletUnknown) {
			return WalletRecord{}, false, ErrGatewayWalletConflict
		}
		if readErr != nil {
			return WalletRecord{}, false, readErr
		}
		if original.Kind != "charge" || original.Status != "confirmed" || original.TenantID != record.TenantID || record.AmountUSDMicros <= 0 {
			return WalletRecord{}, false, ErrGatewayWalletConflict
		}
		// A Workspace refund stays inside the Workspace it refunds. An operator
		// business refund is the Tenant's own wallet, so it names the Tenant's
		// confirmed charge without naming a Workspace.
		if record.Kind != "business_refund" && (record.WorkspaceID == "" || original.WorkspaceID != record.WorkspaceID) {
			return WalletRecord{}, false, ErrGatewayWalletConflict
		}
		var reserved int64
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_usd_micros),0) FROM gateway.wallet_operations WHERE original_wallet_operation_id=$1 AND kind IN ('refund','business_refund','stop_refund') AND status<>'rejected'`, original.ID).Scan(&reserved); err != nil {
			return WalletRecord{}, false, err
		}
		if record.AmountUSDMicros > original.AmountUSDMicros-reserved {
			return WalletRecord{}, false, ErrGatewayWalletConflict
		}
		record.WalletBindingID = original.WalletBindingID
	}
	now := time.Now().UTC()
	record.Status = "requested"
	record.CreatedAt, record.UpdatedAt = now, now
	var coverageStart, coverageEnd any
	if !record.CoverageStart.IsZero() {
		coverageStart = record.CoverageStart.UTC()
	}
	if !record.CoverageEnd.IsZero() {
		coverageEnd = record.CoverageEnd.UTC()
	}
	var refundSnapshot any
	if len(record.RefundEntitlementSnapshot) > 0 {
		refundSnapshot = string(record.RefundEntitlementSnapshot)
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO gateway.wallet_operations (id, tenant_id, wallet_binding_id, workspace_id, kind, status, amount_usd_micros,
			original_wallet_operation_id, business_idempotency_key, request_fingerprint, refund_entitlement_ref, purpose,
			plan_change_id, coverage_start, coverage_end, refund_entitlement_snapshot, actor_id, reason, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,'requested',$6,$7,$8,$9,$10,$11,$12,$13,$14,$15::jsonb,$16,$17,$18,$18)`,
		record.ID, record.TenantID, record.WalletBindingID, nullString(record.WorkspaceID), record.Kind, record.AmountUSDMicros,
		nullString(record.OriginalOperationID), record.BusinessKey, record.RequestFingerprint, nullString(record.RefundEntitlementRef), nullString(record.Purpose),
		nullString(record.PlanChangeID), coverageStart, coverageEnd, refundSnapshot,
		nullString(record.ActorID), nullString(record.Reason), now); err != nil {
		return WalletRecord{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return WalletRecord{}, false, err
	}
	return record, false, nil
}

// ErrGatewayWalletTerminalTransition reports an attempt to overwrite a terminal
// wallet operation (confirmed or rejected) with a different status or evidence.
var ErrGatewayWalletTerminalTransition = errors.New("wallet operation is already in a terminal status")

func walletSettlementError(err error) error {
	if errors.Is(err, ErrGatewayWalletTerminalTransition) {
		return status.Error(codes.FailedPrecondition, "wallet operation is already in a terminal status")
	}
	return status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
}

// SettleWalletOperation records the terminal answer for a dispatched operation.
// A confirmed operation must name its external reference and confirmation instant,
// so a caller can never read "confirmed" without that evidence. Transitions are
// strictly monotonic out of requested/unknown: a terminal confirmed or rejected
// row is never overwritten with a conflicting state or external reference.
func (s *GatewayStore) SettleWalletOperation(ctx context.Context, id, status, externalReference, receiptID, errorCode string) (WalletRecord, error) {
	if status != "confirmed" && status != "rejected" && status != "unknown" {
		return WalletRecord{}, errors.New("invalid wallet operation settlement status")
	}
	now := time.Now().UTC()
	var confirmedAt any
	if status == "confirmed" {
		if strings.TrimSpace(externalReference) == "" {
			return WalletRecord{}, errors.New("a confirmed wallet operation requires an external reference")
		}
		confirmedAt = now
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE gateway.wallet_operations
		SET status = $2, external_reference = $3, receipt_id = $4, error_code = $5, confirmed_at = $6, updated_at = $7
		WHERE id = $1 AND status IN ('requested', 'unknown')`, id, status, nullString(externalReference), nullString(receiptID), nullString(errorCode), confirmedAt, now)
	if err != nil {
		return WalletRecord{}, err
	}
	affected, affErr := res.RowsAffected()
	if affErr != nil {
		return WalletRecord{}, affErr
	}
	if affected == 0 {
		current, readErr := s.ReadWalletOperation(ctx, id)
		if readErr != nil {
			return WalletRecord{}, readErr
		}
		if current.Status == status &&
			current.ExternalReference == strings.TrimSpace(externalReference) {
			return current, nil
		}
		return WalletRecord{}, ErrGatewayWalletTerminalTransition
	}
	return s.ReadWalletOperation(ctx, id)
}

func nullString(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

// WalletOperationMessage converts the stored operation to its typed contract form.
func WalletOperationMessage(record WalletRecord) *api.WalletOperation {
	out := &api.WalletOperation{
		Id:              record.ID,
		Kind:            walletKindEnum(record.Kind),
		AmountUsdMicros: record.AmountUSDMicros,
		Status:          walletStatusEnum(record.Status),
		CreatedAt:       stampOf(record.CreatedAt),
		UpdatedAt:       stampOf(record.UpdatedAt),
	}
	if record.WorkspaceID != "" {
		out.WorkspaceId = &record.WorkspaceID
	}
	if record.ExternalReference != "" {
		out.ExternalReference = &record.ExternalReference
	}
	if record.ReceiptID != "" {
		out.ReceiptId = &record.ReceiptID
	}
	if record.ErrorCode != "" {
		if code, ok := api.ErrorCodeEnum_value["ERROR_CODE_ENUM_"+record.ErrorCode]; ok {
			out.ErrorCode = api.ErrorCodeEnum(code).Enum()
		}
	}
	if record.OriginalOperationID != "" {
		out.OriginalChargeOperationId = &record.OriginalOperationID
	}
	if record.PlanChangeID != "" {
		out.PlanChangeId = &record.PlanChangeID
	}
	// The operator and the reason belong to the money row, so the readback of
	// an administrator balance change carries the same attribution the owner
	// recorded. A Workspace obligation carries no operator, so exactly one of
	// the two attributions is present.
	if record.ActorID != "" {
		out.ActorId = &record.ActorID
	}
	if record.Reason != "" {
		out.Reason = &record.Reason
	}
	if !record.CoverageStart.IsZero() {
		out.CoverageStart = stampOf(record.CoverageStart)
		milliseconds := record.CoverageStart.UnixMilli()
		out.CoverageStartMilliseconds = &milliseconds
	}
	if !record.CoverageEnd.IsZero() {
		out.CoverageEnd = stampOf(record.CoverageEnd)
		milliseconds := record.CoverageEnd.UnixMilli()
		out.CoverageEndMilliseconds = &milliseconds
	}
	if record.Purpose != "" {
		if purpose, ok := api.WalletOperationPurposeEnum_value["WALLET_OPERATION_PURPOSE_ENUM_"+strings.ToUpper(record.Purpose)]; ok {
			out.Purpose = api.WalletOperationPurposeEnum(purpose).Enum()
		}
	}
	return out
}

func walletKindEnum(kind string) api.WalletOperationKindEnum {
	switch kind {
	case "charge":
		return api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE
	case "refund":
		return api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND
	case "stop_refund":
		return api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_STOP_REFUND
	case "recharge":
		return api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_RECHARGE
	case "debit":
		return api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_DEBIT
	case "business_refund":
		return api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_BUSINESS_REFUND
	default:
		return api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_UNSPECIFIED
	}
}

func walletStatusEnum(status string) api.WalletOperationStatusEnum {
	switch status {
	case "requested":
		return api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REQUESTED
	case "confirmed":
		return api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED
	case "rejected":
		return api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_REJECTED
	default:
		return api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_UNKNOWN
	}
}
