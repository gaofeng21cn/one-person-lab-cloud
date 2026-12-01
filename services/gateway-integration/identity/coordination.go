package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

// GatewayCoordination is the Gateway Integration owner's implementation of the
// typed internal settlement/key surface. It is the only writer that moves
// customer money: Sub2API remains the external wallet authority, and this owner
// persists the original charge/refund intent and its owner readback. The
// Workspace owner holds the client; this owner holds the truth.
func (s *Service) BindWallet(ctx context.Context, r *api.WalletBindingCommand) (*api.WalletBindingReadback, error) {
	if err := s.coordinationCaller(ctx, owneridentity.Tenant.Service(), owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet persistence is not configured")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	tenantID := strings.TrimSpace(r.GetTargetTenantId())
	if tenantID == "" || strings.TrimSpace(r.GetBillingSub2ApiUserId()) == "" || strings.TrimSpace(r.GetAuthorizationReceiptId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "target tenant, billing subject and authorization receipt are required")
	}
	// The wallet subject must be a real, active Gateway subject: Cloud never
	// fabricates a billing identity from browser input, so it is read through the
	// service's own administrative directory identity.
	subject, err := s.Gateway.directoryIdentity(ctx, r.GetBillingSub2ApiUserId())
	if err != nil {
		return nil, err
	}
	if subject.ID <= 0 || subject.Status != "active" {
		return nil, status.Error(codes.FailedPrecondition, "billing wallet subject is not an active Gateway identity")
	}
	if err := s.authorizeWalletBinding(ctx, r.GetContext(), tenantID); err != nil {
		return nil, err
	}
	// The binding identity is the caller's command identity, not the one-shot
	// authorization receipt: a retried activation that re-derives the same key
	// reads the binding it already made back instead of attempting a second one.
	// The receipt remains the delegation evidence stored on that binding.
	bindingKey := walletBusinessKey(r.GetContext())
	if bindingKey == "" {
		bindingKey = r.GetAuthorizationReceiptId()
	}
	binding, err := s.GatewayStore.BindWalletBinding(ctx, WalletBinding{
		ID:                   "wallet-binding-" + shortDigest(tenantID+":"+r.GetBillingSub2ApiUserId()+":"+bindingKey),
		TenantID:             tenantID,
		BillingSub2APIUserID: r.GetBillingSub2ApiUserId(),
		DelegationRef:        r.GetAuthorizationReceiptId(),
		VerificationRef:      r.GetAuthorizationReceiptId(),
	}, r.GetExpectedBindingVersion())
	if err != nil {
		if err == ErrWalletBindingVersionConflict {
			return nil, status.Error(codes.Aborted, "wallet binding version conflict")
		}
		return nil, status.Error(codes.Unavailable, "Gateway wallet binding unavailable")
	}
	return &api.WalletBindingReadback{TenantId: tenantID, BillingSub2ApiUserId: binding.BillingSub2APIUserID,
		BindingVersion: binding.Version, Outcome: api.Observation_OBSERVATION_CONFIRMED, AuthorizationReceiptId: r.GetAuthorizationReceiptId()}, nil
}

// Debit issues at most one charge for an accepted Workspace obligation. The
// obligation is the durability key: a retry, a second worker or a lost response
// all replay this same command identity instead of moving money twice.
func (s *Service) Debit(ctx context.Context, r *api.WalletDebitCommand) (*api.WalletOperation, error) {
	purpose := ""
	coverageStart, coverageEnd := time.Time{}, time.Time{}
	switch r.GetPurpose() {
	case api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_UNSPECIFIED:
		if r.GetCoverageStart() != nil || r.GetCoverageEnd() != nil || r.CoverageStartMilliseconds != nil || r.CoverageEndMilliseconds != nil {
			return nil, status.Error(codes.InvalidArgument, "wallet coverage requires a declared charge purpose")
		}
	case api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_CEILING:
		start, startErr := resolveTimestampMillis(r.GetCoverageStart(), r.GetCoverageStartMilliseconds())
		end, endErr := resolveTimestampMillis(r.GetCoverageEnd(), r.GetCoverageEndMilliseconds())
		if startErr != nil || endErr != nil || start <= 0 || end <= start {
			return nil, status.Error(codes.InvalidArgument, "serverless ceiling charge requires a valid whole-period coverage window")
		}
		purpose = "serverless_ceiling"
		coverageStart, coverageEnd = time.UnixMilli(start).UTC(), time.UnixMilli(end).UTC()
	default:
		return nil, status.Error(codes.InvalidArgument, "wallet debit purpose is not supported")
	}
	return s.walletAction(ctx, walletActionRequest{
		call: r.GetContext(), kind: "charge", workspaceID: r.GetWorkspaceId(), amount: r.GetAmountUsdMicros(),
		currency: r.GetCurrency(), businessKey: walletBusinessKey(r.GetContext()), obligation: r.GetObligationId(),
		quoteAcceptanceID: r.GetQuoteAcceptanceId(), purpose: purpose, coverageStart: coverageStart, coverageEnd: coverageEnd,
	})
}

// Refund reverses a confirmed charge against one Workspace-owned entitlement.
func (s *Service) Refund(ctx context.Context, r *api.WalletRefundCommand) (*api.WalletOperation, error) {
	req, err := workspaceRefundRequest(r)
	if err != nil {
		return nil, err
	}
	return s.walletAction(ctx, req)
}

func workspaceRefundRequest(r *api.WalletRefundCommand) (walletActionRequest, error) {
	deletion := strings.TrimSpace(r.GetConfirmedDeletionReceiptId())
	rejection := strings.TrimSpace(r.GetConfirmedRenewalRejectionReference())
	stop := strings.TrimSpace(r.GetConfirmedStopActionReference())
	count := 0
	for _, ref := range []string{deletion, rejection, stop} {
		if ref != "" {
			count++
		}
	}
	if strings.TrimSpace(r.GetOriginalWalletOperationId()) == "" || strings.TrimSpace(r.GetRefundPolicyVersionId()) == "" || count != 1 {
		return walletActionRequest{}, status.Error(codes.InvalidArgument, "original charge, refund policy and exactly one confirmed deletion, renewal rejection or stop reference are required")
	}
	req := walletActionRequest{
		call: r.GetContext(), kind: "refund", workspaceID: r.GetWorkspaceId(), amount: r.GetAmountUsdMicros(),
		currency: "USD", businessKey: walletBusinessKey(r.GetContext()), original: r.GetOriginalWalletOperationId(),
		entitlement: r.GetRefundPolicyVersionId(), deletionReceipt: deletion, renewalRejectionRef: rejection,
	}
	if stop != "" {
		period := strings.TrimSpace(r.GetSubscriptionPeriodId())
		if period == "" {
			return walletActionRequest{}, status.Error(codes.InvalidArgument, "stop refund requires a subscription period")
		}
		req.kind, req.purpose, req.entitlement = "stop_refund", "serverless_stop_refund", stop
		req.stopRefund = &stopRefundEntitlement{period, r.GetRefundPolicyVersionId(), stop}
	}
	return req, nil
}

type stopRefundEntitlement struct {
	SubscriptionPeriodID         string `json:"subscriptionPeriodId"`
	RefundPolicyVersionID        string `json:"refundPolicyVersionId"`
	ConfirmedStopActionReference string `json:"confirmedStopActionReference"`
}

// ReadWalletAction returns the owner's recorded answer for one wallet operation.
// It is read by its own id or by the original idempotency key, never fabricated.
func (s *Service) ReadWalletAction(ctx context.Context, r *api.WalletReadbackRequest) (*api.WalletOperation, error) {
	if err := s.coordinationCaller(ctx, owneridentity.Workspace.Service(), owneridentity.Ledger.Service(), owneridentity.Fabric.Service()); err != nil {
		return nil, err
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet persistence is not configured")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if r.GetConfirmClosedAbsence() {
		tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
		if tenant == "" || r.GetWorkspaceId() == "" || r.GetOriginalIdempotencyKey() == "" || r.GetWalletOperationId() != "" {
			return nil, status.Error(codes.InvalidArgument, "original Workspace charge identity required")
		}
		if err := s.authorizeWalletRead(ctx, r.GetContext(), WalletRecord{TenantID: tenant, WorkspaceID: r.GetWorkspaceId()}); err != nil {
			return nil, err
		}
		closed, err := s.GatewayStore.workspaceKeyClosing(ctx, tenant, r.GetWorkspaceId())
		if err != nil || !closed {
			return nil, status.Error(codes.Unavailable, "Workspace creation is not confirmed fenced")
		}
	}
	var record WalletRecord
	var err error
	switch {
	case strings.TrimSpace(r.GetWalletOperationId()) != "":
		record, err = s.GatewayStore.ReadWalletOperation(ctx, r.GetWalletOperationId())
	case strings.TrimSpace(r.GetOriginalIdempotencyKey()) != "":
		record, err = s.GatewayStore.ReadWalletOperationByBusinessKey(ctx, r.GetOriginalIdempotencyKey())
	default:
		return nil, status.Error(codes.InvalidArgument, "a wallet operation id or original idempotency key is required")
	}
	if err == ErrGatewayWalletUnknown {
		if r.GetConfirmClosedAbsence() {
			var otherCharge bool
			if readErr := s.GatewayStore.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gateway.wallet_operations WHERE tenant_id=$1 AND workspace_id=$2 AND kind='charge')`, r.GetContext().GetScope().GetTenant().GetTenantId(), r.GetWorkspaceId()).Scan(&otherCharge); readErr != nil {
				return nil, status.Error(codes.Unavailable, "original Workspace charge readback unavailable")
			}
			if otherCharge {
				return nil, status.Error(codes.FailedPrecondition, "Workspace has a charge outside this original command")
			}
		}
		return nil, status.Error(codes.NotFound, "wallet operation not found")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet readback unavailable")
	}
	if r.GetConfirmClosedAbsence() && (record.WorkspaceID != r.GetWorkspaceId() || record.TenantID != r.GetContext().GetScope().GetTenant().GetTenantId() || record.Kind != "charge") {
		return nil, status.Error(codes.FailedPrecondition, "original Workspace charge identity differs")
	}
	if err := s.authorizeWalletRead(ctx, r.GetContext(), record); err != nil {
		return nil, err
	}
	// A terminal answer is the owner's recorded authoritative readback. A
	// non-terminal answer - requested or unknown - converges from the native
	// history under its original code; the answer is only ever read, never a
	// second charge or refund. A code the native history still cannot confirm
	// stays explicitly non-terminal rather than being guessed.
	if record.Status == "confirmed" || record.Status == "rejected" {
		return WalletOperationMessage(record), nil
	}
	binding, err := s.GatewayStore.ReadWalletBinding(ctx, record.WalletBindingID)
	if err != nil {
		return WalletOperationMessage(record), nil
	}
	return s.reconcileWalletOperation(ctx, record, binding)
}

type walletActionRequest struct {
	call                *api.CallContext
	kind                string
	purpose             string
	stopRefund          *stopRefundEntitlement
	workspaceID         string
	amount              int64
	currency            string
	businessKey         string
	obligation          string
	quoteAcceptanceID   string
	coverageStart       time.Time
	coverageEnd         time.Time
	original            string
	entitlement         string
	deletionReceipt     string
	renewalRejectionRef string
}

// walletAction resolves at most one money movement for the business key. The
// accepted operation grant names either CHARGEACCEPTEDOBLIGATION or the matching
// refund action for the caller's audience, so a charge cannot be issued under a
// refund grant and the reverse.
func (s *Service) walletAction(ctx context.Context, req walletActionRequest) (*api.WalletOperation, error) {
	if err := s.coordinationCaller(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet persistence is not configured")
	}
	if err := ownerservice.ValidateCallContext(ctx, req.call); err != nil {
		return nil, err
	}
	if req.workspaceID == "" || req.amount <= 0 || req.businessKey == "" {
		return nil, status.Error(codes.InvalidArgument, "workspace, positive amount and business idempotency key are required")
	}
	if req.kind == "charge" && req.currency != "USD" {
		return nil, status.Error(codes.InvalidArgument, "only USD wallet operations are supported")
	}
	if req.kind == "charge" && req.purpose == "serverless_ceiling" &&
		(req.quoteAcceptanceID == "" || req.coverageStart.IsZero() || !req.coverageEnd.After(req.coverageStart)) {
		return nil, status.Error(codes.InvalidArgument, "serverless ceiling charge lacks its accepted quote period")
	}
	tenantID := req.call.GetScope().GetTenant().GetTenantId()
	if tenantID == "" {
		return nil, status.Error(codes.PermissionDenied, "a tenant-scoped wallet operation is required")
	}
	if err := s.authorizeWalletWrite(ctx, req.call, req.kind, req.renewalRejectionRef, tenantID, req.workspaceID); err != nil {
		return nil, err
	}
	if req.kind == "charge" {
		guard, guardErr := s.GatewayStore.guardWorkspaceKey(ctx, tenantID, req.workspaceID)
		if guardErr != nil {
			return nil, status.Error(codes.Unavailable, "Workspace charge guard unavailable")
		}
		defer guard.Rollback()
		if err := s.authorizeWalletWrite(ctx, req.call, req.kind, req.renewalRejectionRef, tenantID, req.workspaceID); err != nil {
			return nil, err
		}
		closing, readErr := s.GatewayStore.workspaceKeyClosing(ctx, tenantID, req.workspaceID)
		if readErr != nil {
			return nil, status.Error(codes.Unavailable, "Workspace closeout readback unavailable")
		}
		if closing {
			return nil, status.Error(codes.FailedPrecondition, "Workspace charging is closed")
		}
	}
	var binding WalletBinding
	var err error
	if req.kind == "refund" || req.kind == "stop_refund" {
		original, readErr := s.GatewayStore.ReadWalletOperation(ctx, req.original)
		if readErr == ErrGatewayWalletUnknown || (readErr == nil && (original.TenantID != tenantID || original.WorkspaceID != req.workspaceID)) {
			return nil, status.Error(codes.FailedPrecondition, "refund does not identify the original charge")
		}
		if readErr != nil {
			return nil, status.Error(codes.Unavailable, "original charge readback unavailable")
		}
		binding, err = s.GatewayStore.ReadWalletBinding(ctx, original.WalletBindingID)
	} else {
		binding, err = s.GatewayStore.ReadActiveWalletBinding(ctx, tenantID)
	}
	if err == ErrWalletBindingAbsent {
		return nil, status.Error(codes.FailedPrecondition, "the tenant has no active wallet binding")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet binding unavailable")
	}
	var entitlementSnapshot []byte
	if req.stopRefund != nil {
		entitlementSnapshot, err = json.Marshal(req.stopRefund)
		if err != nil {
			return nil, status.Error(codes.Internal, "encode stop refund entitlement")
		}
	}
	fingerprint := walletRequestFingerprint(req)
	record, existing, err := s.GatewayStore.ReserveWalletOperation(ctx, WalletRecord{
		ID:                        "wallet-op-" + shortDigest(req.businessKey),
		TenantID:                  tenantID,
		WorkspaceID:               req.workspaceID,
		WalletBindingID:           binding.ID,
		Kind:                      req.kind,
		AmountUSDMicros:           req.amount,
		OriginalOperationID:       req.original,
		BusinessKey:               req.businessKey,
		RequestFingerprint:        fingerprint,
		RefundEntitlementRef:      req.entitlement,
		Purpose:                   req.purpose,
		CoverageStart:             req.coverageStart,
		CoverageEnd:               req.coverageEnd,
		RefundEntitlementSnapshot: entitlementSnapshot,
	})
	if err == ErrGatewayWalletConflict {
		return nil, status.Error(codes.FailedPrecondition, "wallet command differs from its original execution")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet reservation unavailable")
	}
	if binding.ID != record.WalletBindingID {
		binding, err = s.GatewayStore.ReadWalletBinding(ctx, record.WalletBindingID)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "original wallet binding unavailable")
		}
	}
	// A terminal answer is the owner's recorded authoritative readback and is
	// never re-derived. A non-terminal answer - the original answer was not
	// persisted, or the external outcome was unknown - is resolved from the
	// native history by its original code, so an unknown outcome converges to
	// confirmed or stays explicitly unknown. It is never re-charged or refunded
	// to probe.
	if record.Status == "confirmed" || record.Status == "rejected" {
		return WalletOperationMessage(record), nil
	}
	// The original answer was not persisted: dispatch exactly one adjustment under
	// the business code, and if the response is lost leave the operation pending.
	// The caller reads it back rather than re-issuing it.
	if existing {
		// A row already exists but is not terminal: the original dispatch may or
		// may not have reached Sub2API. Resolve the answer from native history only.
		return s.reconcileWalletOperation(ctx, record, binding)
	}
	subject, err := parseGatewaySubject(binding.BillingSub2APIUserID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "the tenant wallet binding subject is invalid")
	}
	operation := "subtract"
	if req.kind == "refund" || req.kind == "stop_refund" {
		operation = "add"
	}
	externalCode := gatewayAdjustmentCode(record.BusinessKey)
	if err := s.Gateway.AdjustBalance(ctx, subject, externalCode, req.amount, operation); err != nil {
		if isUnknownAdjustmentError(err) {
			if _, settleErr := s.GatewayStore.SettleWalletOperation(ctx, record.ID, "unknown", "", "", "EXTERNAL_OUTCOME_UNKNOWN"); settleErr != nil {
				return nil, status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
			}
			return s.gatewayStoreRead(ctx, record.ID)
		}
		if _, settleErr := s.GatewayStore.SettleWalletOperation(ctx, record.ID, "rejected", "", "", errorCodeForAdjustment(err)); settleErr != nil {
			return nil, status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
		}
		return s.gatewayStoreRead(ctx, record.ID)
	}
	return s.confirmWalletOperation(ctx, record, binding)
}

// confirmWalletOperation records the confirmed answer using the native balance
// history as positive evidence. A confirmed charge names the receipt id the
// downstream Ledger will record; a refund names its own receipt id.
func (s *Service) confirmWalletOperation(ctx context.Context, record WalletRecord, binding WalletBinding) (*api.WalletOperation, error) {
	subject, err := parseGatewaySubject(binding.BillingSub2APIUserID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "the tenant wallet binding subject is invalid")
	}
	externalCode := gatewayAdjustmentCode(record.BusinessKey)
	history, err := s.Gateway.PositiveBalanceHistoryByCodes(ctx, subject, []string{externalCode})
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway balance history unavailable")
	}
	entry, ok := history[externalCode]
	if !ok || entry.Micros != nativeAdjustmentMicros(record) {
		// The POST reported success but the native audit record is not yet visible.
		// It is not proof the money moved, so stay non-terminal and let the caller
		// read back instead of claiming a confirmed charge.
		if _, err := s.GatewayStore.SettleWalletOperation(ctx, record.ID, "unknown", "", "", "EXTERNAL_OUTCOME_UNKNOWN"); err != nil {
			return nil, status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
		}
		return s.gatewayStoreRead(ctx, record.ID)
	}
	receiptID := record.Kind + "-receipt-" + shortDigest(record.ID)
	if _, err := s.GatewayStore.SettleWalletOperation(ctx, record.ID, "confirmed", externalCode, receiptID, ""); err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
	}
	return s.gatewayStoreRead(ctx, record.ID)
}

// reconcileWalletOperation resolves a non-terminal row from native history only;
// it never re-issues the adjustment.
func (s *Service) reconcileWalletOperation(ctx context.Context, record WalletRecord, binding WalletBinding) (*api.WalletOperation, error) {
	subject, err := parseGatewaySubject(binding.BillingSub2APIUserID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "the tenant wallet binding subject is invalid")
	}
	externalCode := gatewayAdjustmentCode(record.BusinessKey)
	history, err := s.Gateway.PositiveBalanceHistoryByCodes(ctx, subject, []string{externalCode})
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway balance history unavailable")
	}
	if entry, ok := history[externalCode]; ok {
		if entry.Micros != nativeAdjustmentMicros(record) {
			return nil, status.Error(codes.FailedPrecondition, "native wallet adjustment differs from the recorded amount")
		}
		receiptID := record.Kind + "-receipt-" + shortDigest(record.ID)
		if _, err := s.GatewayStore.SettleWalletOperation(ctx, record.ID, "confirmed", externalCode, receiptID, ""); err != nil {
			return nil, status.Error(codes.Unavailable, "Gateway wallet settlement unavailable")
		}
		return s.gatewayStoreRead(ctx, record.ID)
	}
	return WalletOperationMessage(record), nil
}

// nativeAdjustmentMicros is the signed delta the native wallet records for one
// wallet action. A charge subtracts from the balance, so the wallet owner's
// history carries its negative; a refund adds and stays positive. Evidence is
// matched against this signed value, exactly as the retained Control Plane
// settlement semantics did, so an opposite-sign record can never confirm the
// obligation.
func nativeAdjustmentMicros(record WalletRecord) int64 {
	if record.Kind == "charge" || record.Kind == "debit" {
		return -record.AmountUSDMicros
	}
	return record.AmountUSDMicros
}

func (s *Service) gatewayStoreRead(ctx context.Context, id string) (*api.WalletOperation, error) {
	record, err := s.GatewayStore.ReadWalletOperation(ctx, id)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet readback unavailable")
	}
	return WalletOperationMessage(record), nil
}

// CreateManagedKey mints one Workspace-scoped Gateway key and records only its
// opaque delivery reference and fingerprint. The raw key never enters the owner's
// normal tables, logs, Outbox or receipts: it is handed to the approved Secret
// store through the delivery reference. Both the key issuer and the Secret store
// are required dependencies; a deployment missing either fails closed rather than
// persisting or emitting a raw credential.
//
// The original command is registered in this owner's existing
// gateway.idempotency_records before any external issuance, under the caller's
// immutable idempotency key and normalized input digest. A replay of the same
// command reads the recorded answer back instead of issuing a second key; a
// replayed command with a different input is refused. When the external outcome
// was never confirmed - a lost ACK, or a recorded refusal the owner could not
// settle - the operation stays explicitly unresolved and is never re-dispatched:
// this owner has no approved idempotent lookup of an existing key by its original
// issue identity, so re-issuing could create a second key for one accepted
// command.
func (s *Service) CreateManagedKey(ctx context.Context, r *api.ManagedKeyCommand) (*api.ManagedKeyBinding, error) {
	if err := s.coordinationCaller(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway key persistence is not configured")
	}
	if s.KeyIssuer == nil {
		return nil, status.Error(codes.FailedPrecondition, "no approved Gateway key issuer is configured")
	}
	if s.SecretStore == nil {
		return nil, status.Error(codes.FailedPrecondition, "no approved Secret store is configured for managed key delivery")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if r.GetWorkspaceId() == "" {
		return nil, status.Error(codes.InvalidArgument, "a workspace is required")
	}
	tenantID := r.GetContext().GetScope().GetTenant().GetTenantId()
	if tenantID == "" {
		return nil, status.Error(codes.PermissionDenied, "a tenant-scoped key operation is required")
	}
	if err := s.authorizeManagedKey(ctx, r.GetContext(), tenantID, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	guard, err := s.GatewayStore.guardWorkspaceKey(ctx, tenantID, r.GetWorkspaceId())
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Workspace key guard unavailable")
	}
	defer guard.Rollback()
	if err := s.authorizeManagedKey(ctx, r.GetContext(), tenantID, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	closing, err := s.GatewayStore.workspaceKeyClosing(ctx, tenantID, r.GetWorkspaceId())
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Workspace key closeout readback unavailable")
	}
	if closing {
		return nil, status.Error(codes.FailedPrecondition, "Workspace key issuance is closed")
	}
	// The declared model selection is forwarded as Workspace intent, while the
	// external Gateway Group remains the effective routing and permission truth.
	modelIDs := normalizeManagedKeyModelIDs(r.GetModelIds())
	call := r.GetContext()
	if strings.TrimSpace(call.GetIdempotencyKey()) == "" {
		return nil, owneridentity.WithErrorCode(status.Error(codes.InvalidArgument, "idempotency key is required"), api.ErrorCodeEnum_ERROR_CODE_ENUM_IDEMPOTENCY_REQUIRED)
	}
	// The wallet binding is a local read with no external effect, so it is resolved
	// before the original command is registered: only an issuance that may reach
	// the external authority needs the durable original-command record.
	binding, err := s.GatewayStore.ReadActiveWalletBinding(ctx, tenantID)
	if err == ErrWalletBindingAbsent {
		return nil, status.Error(codes.FailedPrecondition, "the tenant has no active wallet binding")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet binding unavailable")
	}
	var delegation *ManagedKeyDelegation
	if requires, ok := s.KeyIssuer.(interface{ requiresDelegatedCredential() bool }); ok && requires.requiresDelegatedCredential() {
		delegation, err = s.delegatedCredentialForSubject(ctx, binding.BillingSub2APIUserID)
		if err != nil {
			return nil, err
		}
	}
	reservation := ManagedKeyCommandReservation{
		TenantID: tenantID, ActorID: call.GetActorId(), WorkspaceID: r.GetWorkspaceId(),
		IdempotencyKey:     call.GetIdempotencyKey(),
		CommandFingerprint: managedKeyCommandFingerprint(r.GetWorkspaceId(), r.GetTargetRuntimeInstanceId(), modelIDs),
	}
	record, existing, err := s.GatewayStore.ReserveManagedKeyCommand(ctx, reservation)
	if errors.Is(err, ErrManagedKeyCommandConflict) {
		return nil, owneridentity.WithErrorCode(status.Error(codes.AlreadyExists, "idempotency key reused with a different managed key command"), api.ErrorCodeEnum_ERROR_CODE_ENUM_IDEMPOTENCY_CONFLICT)
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway key command registration unavailable")
	}
	priorState := managedKeyCommandState{}
	if existing {
		if json.Unmarshal(record.Body, &priorState) != nil || record.ResponseStatus != managedKeyCommandPendingStatus {
			return s.managedKeyCommandAnswer(ctx, reservation, record, nil)
		}
		if retryable, ok := s.KeyIssuer.(interface{ supportsIdempotentRetry() bool }); !ok || !retryable.supportsIdempotentRetry() {
			return s.managedKeyCommandAnswer(ctx, reservation, record, nil)
		}
	}
	issued, err := s.KeyIssuer.IssueWorkspaceKey(ctx, ManagedKeyIssueRequest{
		Subject: binding.BillingSub2APIUserID, WorkspaceID: r.GetWorkspaceId(), LaunchOperationID: call.GetIdempotencyKey(),
		ExactName: workspaceKeyExactName(r.GetWorkspaceId()), GroupName: s.WorkspaceKeyGroup, ModelIDs: modelIDs, IdempotencyKey: call.GetIdempotencyKey(), Delegation: delegation,
	})
	if err != nil {
		if status.Code(err) == codes.Unauthenticated {
			// A user bearer can expire after the preflight read. Keep the original
			// command pending so a fresh Cloud login can replay the same Gateway
			// idempotency key without minting a second external Key.
			if retryable, ok := s.KeyIssuer.(interface{ supportsIdempotentRetry() bool }); ok && retryable.supportsIdempotentRetry() {
				return nil, err
			}
		}
		if !definiteManagedKeyRefusal(err) {
			// The external effect may or may not exist. The original command stays
			// pending so a later attempt reads it back instead of issuing a second
			// key; no new effect is dispatched without an approved lookup.
			return nil, status.Error(codes.Unavailable, "managed key issuance outcome unknown")
		}
		body, marshalErr := json.Marshal(managedKeyCommandState{
			Outcome: "rejected", ErrorCode: status.Code(err).String(), ExternalKeyID: issued.ExternalKeyID,
		})
		if marshalErr != nil {
			return nil, status.Error(codes.Unavailable, "Gateway key settlement unavailable")
		}
		if settleErr := s.GatewayStore.SettleManagedKeyCommand(ctx, reservation, managedKeyCommandRejectedStatus, body, ""); settleErr != nil {
			return nil, status.Error(codes.Unavailable, "Gateway key settlement unavailable")
		}
		return nil, status.Error(codes.FailedPrecondition, "the managed key issuance was refused")
	}
	externalKeyID, raw := issued.ExternalKeyID, issued.Raw
	if _, parseErr := parseGatewaySubject(externalKeyID); parseErr != nil || strings.TrimSpace(raw) == "" {
		// The issuance returned an unusable identity. The original command stays
		// pending: re-issuing could mint a second key under the same accepted
		// command, and the observed identity must be reconciled by its original
		// issue identity instead.
		return nil, status.Error(codes.Unavailable, "managed key issuance returned an invalid key identity")
	}
	resolvedModelIDs, err := validateResolvedWorkspaceKeyModels(issued.ModelIDs)
	if err != nil {
		// The authority returned a resolved scope this owner cannot record. The
		// command stays unresolved and nothing is recorded: a scope that violates
		// the bounded contract is never stored as an approved allowlist.
		return nil, status.Error(codes.Unavailable, "managed key issuance returned an invalid resolved model scope")
	}
	// If an issuer supplies a concrete scope projection, a declared non-empty
	// selection must still match it. The Gateway issuer confirms a declared
	// selection against the issued Key's own catalog, so its projection is the
	// Key's observed permission; an issuer that resolves nothing leaves the
	// external Group authoritative and declares no scope of its own.
	if len(modelIDs) > 0 && !equalDeclaredModelScope(modelIDs, resolvedModelIDs) {
		return nil, status.Error(codes.Unavailable, "managed key issuance returned a model scope that differs from the declared selection")
	}
	// The fingerprint is Fabric's format - the SHA-256 of the raw value in
	// lowercase hex - so the Serve-side Secret handover equality check against
	// Fabric's provider readback holds.
	digest := sha256.Sum256([]byte(raw))
	fingerprint := "sha256:" + hex.EncodeToString(digest[:])
	// The external identity this issuance actually produced is recorded before the
	// Secret write, so a lost delivery is read back as this one original key
	// instead of a second issuance.
	if priorState.ExternalKeyID == "" {
		if err = s.GatewayStore.AdvanceManagedKeyCommandPending(ctx, reservation, externalKeyID, fingerprint, resolvedModelIDs); err != nil {
			return nil, status.Error(codes.Unavailable, "Gateway key command readback unavailable")
		}
	} else if priorState.ExternalKeyID != externalKeyID || priorState.Fingerprint != fingerprint {
		return nil, status.Error(codes.DataLoss, "Gateway replay returned a different observed key identity")
	}
	delivery, err := s.SecretStore.PutSecret(ctx, SecretDelivery{
		TenantID: tenantID, WorkspaceID: r.GetWorkspaceId(), Purpose: "workspace_managed", Fingerprint: fingerprint, Raw: raw,
		ExternalKeyID: externalKeyID, Call: derivedManagedKeyCall(call),
	})
	if err != nil {
		// The key exists but its delivery is unconfirmed; the command stays
		// unresolved with the observed key identity recorded, and is read back
		// rather than being re-issued.
		return nil, status.Error(codes.Unavailable, "approved Secret store write failed")
	}
	if delivery.Reference != contracts.WorkspaceGatewaySecretRef(r.GetWorkspaceId()) || delivery.Fingerprint != fingerprint || delivery.Raw != "" {
		// The approved store did not confirm the exact delivered Secret identity.
		// The key exists, so the command stays unresolved with its observed
		// identity rather than being re-issued.
		return nil, status.Error(codes.Unavailable, "approved Secret store returned a different identity")
	}
	state := managedKeyCommandState{Outcome: "confirmed", ExternalKeyID: externalKeyID, Fingerprint: fingerprint,
		SecretRef: delivery.Reference, KeyBindingID: "gateway-key-" + shortDigest(tenantID+":"+r.GetWorkspaceId()+":"+externalKeyID),
		TargetRuntimeInstanceID: r.GetTargetRuntimeInstanceId(), ResolvedModelIDs: resolvedModelIDs}
	body, marshalErr := json.Marshal(state)
	if marshalErr != nil {
		return nil, status.Error(codes.Unavailable, "Gateway key settlement unavailable")
	}
	keyBinding, err := s.GatewayStore.InsertConfirmedManagedKeyBinding(ctx, ManagedKeyBinding{
		TenantID: tenantID, WorkspaceID: r.GetWorkspaceId(), ActorID: call.GetActorId(),
		ExternalKeyID: externalKeyID, Fingerprint: fingerprint, SecretRef: delivery.Reference,
		Purpose: "workspace_managed", ModelIDs: resolvedModelIDs, TargetRuntimeInstanceID: r.GetTargetRuntimeInstanceId(), TTL: managedKeyTTL,
	}, reservation, body)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway key binding unavailable")
	}
	// The binding row is the recorded effect; its id is the opaque readback
	// identity the command answer names. The stored answer already carries the
	// same identities, so resolving from the record keeps one source of truth.
	record, err = s.GatewayStore.ReadManagedKeyCommand(ctx, reservation)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "Gateway key command readback unavailable")
	}
	return s.managedKeyCommandAnswer(ctx, reservation, record, &keyBinding)
}

// managedKeyCommandAnswer resolves the recorded answer of one original managed
// key command. A confirmed answer is read back from the recorded Gateway key
// binding row, so the returned identity is the owner's stored fact rather than a
// re-derived one. A pending answer stays explicitly unresolved: the observed
// external key identity, when the issuance produced one, is reported so the
// original effect can be reconciled, and it is never re-issued.
func (s *Service) managedKeyCommandAnswer(ctx context.Context, reservation ManagedKeyCommandReservation, record ManagedKeyCommandRecord, recorded *ManagedKeyBinding) (*api.ManagedKeyBinding, error) {
	state := managedKeyCommandState{}
	if err := json.Unmarshal(record.Body, &state); err != nil {
		return nil, status.Error(codes.DataLoss, "stored managed key command answer is invalid")
	}
	switch record.ResponseStatus {
	case managedKeyCommandPendingStatus:
		if state.ExternalKeyID != "" {
			return nil, status.Error(codes.Unavailable, "managed key issuance outcome is unresolved for its observed external key; the original command is never re-issued")
		}
		return nil, status.Error(codes.Unavailable, "managed key issuance outcome is unresolved; the original command is never re-issued")
	case managedKeyCommandRejectedStatus:
		return nil, status.Error(codes.FailedPrecondition, "the managed key issuance was refused: "+state.ErrorCode)
	case managedKeyCommandConfirmedStatus:
	default:
		return nil, status.Error(codes.DataLoss, "stored managed key command answer has an unknown state")
	}
	keyBinding := ManagedKeyBinding{}
	if recorded != nil {
		keyBinding = *recorded
	} else {
		var err error
		keyBinding, err = s.GatewayStore.ReadManagedKeyBinding(ctx, state.KeyBindingID)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "Gateway key binding readback unavailable")
		}
	}
	if keyBinding.TenantID != reservation.TenantID || keyBinding.WorkspaceID != reservation.WorkspaceID ||
		keyBinding.ExternalKeyID != state.ExternalKeyID || keyBinding.Fingerprint != state.Fingerprint ||
		keyBinding.SecretRef != state.SecretRef {
		return nil, status.Error(codes.DataLoss, "Gateway key binding differs from its original command")
	}
	if !equalStringSets(keyBinding.ModelIDs, state.ResolvedModelIDs) {
		return nil, status.Error(codes.DataLoss, "Gateway key binding model scope differs from its original command")
	}
	out := &api.ManagedKeyBinding{KeyBindingId: keyBinding.ID, Fingerprint: keyBinding.Fingerprint, SecretDeliveryReference: keyBinding.SecretRef,
		WorkspaceId: keyBinding.WorkspaceID, TargetRuntimeInstanceId: state.TargetRuntimeInstanceID, ModelIds: append([]string(nil), keyBinding.ModelIDs...)}
	if !keyBinding.ExpiresAt.IsZero() {
		out.ExpiresAt = timestamppb.New(keyBinding.ExpiresAt)
	}
	return out, nil
}

// RevokeManagedKey retires one Workspace-managed key binding. The key is revoked
// through the issuer first; a lost revoke response leaves the binding non-terminal
// so a later pass re-reads the native state rather than claiming success.
//
// Every outcome this owner cannot confirm is recorded as a revocation attempt
// (see managed_key_revocation.go), including the case where no issuer is wired at
// all - which is the default production state - so an asked-for revocation is
// never left indistinguishable from one nobody ever asked for. Recording an
// attempt never marks the key revoked: only the issuer can do that, and its
// refusal still reaches the caller unchanged.
func (s *Service) RevokeManagedKey(ctx context.Context, r *api.ManagedKeyRevoke) (*api.Operation, error) {
	if err := s.coordinationCaller(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway key persistence is not configured")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(r.GetKeyBindingId()) == "" || strings.TrimSpace(r.GetWorkspaceId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "key binding and workspace are required")
	}
	tenantID := r.GetContext().GetScope().GetTenant().GetTenantId()
	if tenantID == "" {
		return nil, status.Error(codes.PermissionDenied, "a tenant-scoped key operation is required")
	}
	if err := s.authorizeManagedKey(ctx, r.GetContext(), tenantID, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	key, err := s.GatewayStore.ReadManagedKeyBinding(ctx, r.GetKeyBindingId())
	if err != nil {
		return nil, status.Error(codes.NotFound, "Gateway key binding not found")
	}
	if key.TenantID != tenantID || key.WorkspaceID != r.GetWorkspaceId() {
		return nil, status.Error(codes.PermissionDenied, "key binding belongs to another tenant or workspace")
	}
	// The absent-issuer check sits here rather than at the top of the handler:
	// checking it first made the default production state - no Sub2API
	// configuration - fail closed before anything could be recorded, so the most
	// common way this revoke fails left no trace at all. It is still fail-closed:
	// nothing is minted or revoked without an approved issuer.
	if s.KeyIssuer == nil {
		return nil, s.revocationFailed(ctx, r, tenantID, key, status.Error(codes.FailedPrecondition, "no approved Gateway key issuer is configured"))
	}
	binding, err := s.GatewayStore.ReadActiveWalletBinding(ctx, tenantID)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "the tenant has no active wallet binding")
	}
	if key.RevokedAt.IsZero() {
		if err := s.KeyIssuer.RevokeWorkspaceKey(ctx, binding.BillingSub2APIUserID, key.ExternalKeyID); err != nil {
			return nil, s.revocationFailed(ctx, r, tenantID, key, err)
		}
		if _, err := s.GatewayStore.MarkManagedKeyRevoked(ctx, key.ID); err != nil {
			// The issuer confirmed the revocation but this owner's record of it did
			// not commit, so whether the key is retired is unconfirmed rather than
			// settled. The outcome is recorded as unknown, never as confirmed.
			return nil, s.revocationFailed(ctx, r, tenantID, key,
				status.Error(codes.Unavailable, "Gateway key revocation readback unavailable"))
		}
	}
	if err = s.noteRevocationAttempt(ctx, tenantID, r.GetContext().GetActorId(), r.GetContext().GetIdempotencyKey(), key,
		managedKeyRevocationOutcomeConfirmed, nil); err != nil {
		return nil, status.Errorf(codes.Unavailable, "the Gateway key revocation was confirmed but recording it failed: %v", err)
	}
	now := time.Now().UTC()
	return &api.Operation{OperationId: key.ID, Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_GATEWAY, Kind: api.OperationKindEnum_OPERATION_KIND_ENUM_REVOKE_KEY,
		ResourceId: key.ID, Status: api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED, Stage: api.OperationStageEnum_OPERATION_STAGE_ENUM_SUCCEEDED,
		RequestId: r.GetContext().GetRequestId(), CreatedAt: stampOf(key.CreatedAt), UpdatedAt: stampOf(now)}, nil
}

// ReadManagedKey reads one Workspace-managed key binding for its owning
// Workspace. The answer carries the binding's approved model scope and delivery
// reference so the Workspace can prove that a model change stays inside the
// key's existing allowlist; it never carries the external key id or the raw
// Secret. A revoked or non-managed binding is refused rather than presented as
// usable, because a model update must never be applied under a retired key.
func (s *Service) ReadManagedKey(ctx context.Context, r *api.ManagedKeyReadCommand) (*api.ManagedKeyBinding, error) {
	if err := s.coordinationCaller(ctx, owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway key persistence is not configured")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(r.GetKeyBindingId()) == "" || strings.TrimSpace(r.GetWorkspaceId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "key binding and workspace are required")
	}
	tenantID := r.GetContext().GetScope().GetTenant().GetTenantId()
	if tenantID == "" {
		return nil, status.Error(codes.PermissionDenied, "a tenant-scoped key operation is required")
	}
	if err := s.authorizeManagedKey(ctx, r.GetContext(), tenantID, r.GetWorkspaceId()); err != nil {
		return nil, err
	}
	key, err := s.GatewayStore.ReadManagedKeyBinding(ctx, r.GetKeyBindingId())
	if err != nil {
		return nil, status.Error(codes.NotFound, "Gateway key binding not found")
	}
	if key.TenantID != tenantID || key.WorkspaceID != r.GetWorkspaceId() {
		return nil, status.Error(codes.PermissionDenied, "key binding belongs to another tenant or workspace")
	}
	if key.Purpose != "workspace_managed" {
		return nil, status.Error(codes.FailedPrecondition, "the key binding is not a Workspace managed key")
	}
	if !key.RevokedAt.IsZero() {
		return nil, status.Error(codes.FailedPrecondition, "the managed key binding is revoked")
	}
	if !key.DisabledAt.IsZero() {
		return nil, status.Error(codes.FailedPrecondition, "the managed key binding is disabled")
	}
	out := &api.ManagedKeyBinding{KeyBindingId: key.ID, Fingerprint: key.Fingerprint, SecretDeliveryReference: key.SecretRef,
		WorkspaceId: key.WorkspaceID, ModelIds: append([]string(nil), key.ModelIDs...)}
	if !key.ExpiresAt.IsZero() {
		out.ExpiresAt = timestamppb.New(key.ExpiresAt)
	}
	return out, nil
}

// revocationFailed records one refused or unconfirmed revocation attempt and
// returns the error the caller must see.
//
// The issuer's own code is preserved exactly, because that refusal is the fact
// the caller acts on and rewriting it would misreport why the key is still live.
// When the attempt could not be written down either, the returned message says so
// instead of failing silently: an unrecorded refusal is exactly the state this
// record exists to end.
func (s *Service) revocationFailed(ctx context.Context, r *api.ManagedKeyRevoke, tenantID string, key ManagedKeyBinding, cause error) error {
	if recordErr := s.noteRevocationAttempt(ctx, tenantID, r.GetContext().GetActorId(), r.GetContext().GetIdempotencyKey(), key,
		managedKeyRevocationOutcome(cause), cause); recordErr != nil {
		return status.Errorf(status.Code(cause), "%s (the attempt could not be recorded: %v)", status.Convert(cause).Message(), recordErr)
	}
	return cause
}

// coordinationCaller refuses a call whose authenticated peer is not one of the
// owners that may originate this settlement.
func (s *Service) coordinationCaller(ctx context.Context, allowed ...owneridentity.Service) error {
	peer, ok := ownerservice.PeerOwner(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "verified calling owner required")
	}
	for _, service := range allowed {
		if peer == service {
			return nil
		}
	}
	return status.Error(codes.PermissionDenied, "calling owner may not use Gateway coordination")
}

func (s *Service) authorizeWalletBinding(ctx context.Context, call *api.CallContext, tenantID string) error {
	req := &api.AuthorizationRequest{
		Scope: call.GetScope(), ActorId: call.GetActorId(), SessionId: call.SessionId, AcceptedOperationGrantId: call.AcceptedOperationGrantId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_TENANT, Action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDTENANTWALLET,
		Resource:  &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, Id: proto.String(tenantID)},
		RequestId: call.GetRequestId(),
	}
	return s.authorizeInternal(ctx, owneridentity.ConsoleBFF, req)
}

func (s *Service) authorizeWalletWrite(ctx context.Context, call *api.CallContext, kind, renewalRejectionRef, tenantID, workspaceID string) error {
	action := api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION
	if kind == "stop_refund" {
		action = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPPEDWORKSPACE
	} else if kind == "refund" {
		if renewalRejectionRef != "" {
			action = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE
		} else {
			action = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDCONFIRMEDDELETION
		}
	}
	return s.authorizeInternal(ctx, owneridentity.Gateway.Service(), &api.AuthorizationRequest{
		Scope: call.GetScope(), ActorId: call.GetActorId(), SessionId: call.SessionId, AcceptedOperationGrantId: call.AcceptedOperationGrantId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_GATEWAY, Action: action,
		Resource:  &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)},
		RequestId: call.GetRequestId(),
	})
}

// authorizeWalletRead admits a read of one wallet operation.
//
// A Workspace obligation names the Workspace it funds, so the read is
// authorized against that Workspace. An administrator balance change names no
// Workspace: it is a tenant-scoped fact about the Tenant whose spendable
// balance changed, so the read is authorized against that Tenant under the
// operator's own adjustment action. A wallet operation that is neither is
// refused rather than read against an empty resource.
func (s *Service) authorizeWalletRead(ctx context.Context, call *api.CallContext, record WalletRecord) error {
	if operatorAdjustmentKind(record.Kind) {
		return s.authorizeInternal(ctx, owneridentity.Gateway.Service(), &api.AuthorizationRequest{
			Scope: call.GetScope(), ActorId: call.GetActorId(), SessionId: call.SessionId, AcceptedOperationGrantId: call.AcceptedOperationGrantId,
			AudienceOwner: api.OwnerEnum_OWNER_ENUM_GATEWAY, Action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETADJUSTMENT,
			Resource:  &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, Id: proto.String(record.TenantID)},
			RequestId: call.GetRequestId(),
		})
	}
	if strings.TrimSpace(record.WorkspaceID) == "" {
		return status.Error(codes.PermissionDenied, "a wallet operation without a Workspace cannot be read")
	}
	return s.authorizeInternal(ctx, owneridentity.Gateway.Service(), &api.AuthorizationRequest{
		Scope: call.GetScope(), ActorId: call.GetActorId(), SessionId: call.SessionId, AcceptedOperationGrantId: call.AcceptedOperationGrantId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_GATEWAY, Action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
		Resource:  &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(record.WorkspaceID)},
		RequestId: call.GetRequestId(),
	})
}

func (s *Service) authorizeManagedKey(ctx context.Context, call *api.CallContext, tenantID, workspaceID string) error {
	return s.authorizeInternal(ctx, owneridentity.Gateway.Service(), &api.AuthorizationRequest{
		Scope: call.GetScope(), ActorId: call.GetActorId(), SessionId: call.SessionId, AcceptedOperationGrantId: call.AcceptedOperationGrantId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_GATEWAY, Action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
		Resource:  &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)},
		RequestId: call.GetRequestId(),
	})
}

// authorizeInternal resolves an authorization decision against the CloudIdentity
// authority that shares this process. The CloudIdentity caller check requires the
// presenting principal to be the audience owner, exactly as the typed
// ownerservice.Authorizer presents the receiving owner over its own gRPC
// connection. This method reproduces that identity locally before re-validating
// the returned decision, so an in-process owner cannot present a peer it does not
// hold.
func (s *Service) authorizeInternal(ctx context.Context, _ owneridentity.Service, req *api.AuthorizationRequest) error {
	audience := owneridentity.Service(strings.ToLower(strings.TrimPrefix(req.GetAudienceOwner().String(), "OWNER_ENUM_")))
	local := ownerservice.WithPeerOwner(ctx, audience)
	decision, err := s.AuthorizeAction(local, req)
	if err != nil {
		return err
	}
	if err := owneridentity.ValidateDecision(req, decision, time.Now()); err != nil {
		return status.Error(codes.PermissionDenied, err.Error())
	}
	return nil
}

func walletBusinessKey(call *api.CallContext) string {
	if call == nil {
		return ""
	}
	return call.GetIdempotencyKey()
}

func walletRequestFingerprint(req walletActionRequest) string {
	parts := []string{req.kind, req.workspaceID, req.businessKey, req.original, req.entitlement, req.deletionReceipt, req.purpose}
	if !req.coverageStart.IsZero() {
		parts = append(parts, req.coverageStart.UTC().Format(time.RFC3339Nano), req.coverageEnd.UTC().Format(time.RFC3339Nano))
	}
	if req.renewalRejectionRef != "" {
		parts = append(parts, req.renewalRejectionRef)
	}
	if req.stopRefund != nil {
		parts = append(parts, req.stopRefund.SubscriptionPeriodID, req.stopRefund.RefundPolicyVersionID)
	}
	return shortDigest(strings.Join(parts, "\x00") + "|" + itoa(req.amount))
}

func shortDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:16])
}

// derivedManagedKeyCall is the continuation context of the approved Secret write.
// The caller's authorization context is never forwarded: Fabric reauthorizes the
// original accepted obligation from its own evidence. The idempotency key stays
// the original command's bounded key, so the approved store sees the same write
// identity on every retry of this command.
func derivedManagedKeyCall(call *api.CallContext) *api.CallContext {
	if call == nil {
		return nil
	}
	derived := proto.Clone(call).(*api.CallContext)
	derived.AuthorizationContextId = ""
	return derived
}

// equalDeclaredModelScope reports whether a shape-validated resolved scope is
// exactly the declared selection as a set: no superset, no subset, no
// substitution and no repeat. Ordering carries no meaning, and a repeated
// declared entry names the same model as its first occurrence.
func equalDeclaredModelScope(declared, resolved []string) bool {
	unique := make(map[string]struct{}, len(declared))
	for _, id := range declared {
		unique[id] = struct{}{}
	}
	if len(unique) != len(resolved) {
		return false
	}
	for _, id := range resolved {
		if _, ok := unique[id]; !ok {
			return false
		}
	}
	return true
}

// equalStringSets compares two model scopes as sets, because a resolved scope is
// an unordered selection and a readback must not fail on ordering alone.
func equalStringSets(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := make(map[string]int, len(left))
	for _, value := range left {
		counts[value]++
	}
	for _, value := range right {
		if counts[value] == 0 {
			return false
		}
		counts[value]--
	}
	return true
}

// gatewayAdjustmentCode derives the stable business code carried in the native
// Sub2API balance adjustment. The upstream note code is limited to 32 characters,
// so the full obligation key is hashed; the hash is deterministic, so a replay
// lands on the one original native adjustment and its native history lookup.
func gatewayAdjustmentCode(businessKey string) string {
	sum := sha256.Sum256([]byte(businessKey))
	return "gw" + hex.EncodeToString(sum[:15])
}

func itoa(value int64) string { return strconv.FormatInt(value, 10) }

func parseGatewaySubject(subject string) (int64, error) {
	var out int64
	for _, r := range strings.TrimSpace(subject) {
		if r < '0' || r > '9' {
			return 0, status.Error(codes.FailedPrecondition, "invalid Gateway wallet subject")
		}
		out = out*10 + int64(r-'0')
	}
	if out <= 0 {
		return 0, status.Error(codes.FailedPrecondition, "invalid Gateway wallet subject")
	}
	return out, nil
}

func isUnknownAdjustmentError(err error) bool {
	return err != nil && strings.Contains(err.Error(), ErrGatewayChargeUnknown.Error())
}

func errorCodeForAdjustment(err error) string {
	if err == nil {
		return ""
	}
	if strings.Contains(err.Error(), ErrGatewayAdjustmentUnrepresentable.Error()) {
		return "INVALID_ARGUMENT"
	}
	return "DEPENDENCY_UNAVAILABLE"
}
