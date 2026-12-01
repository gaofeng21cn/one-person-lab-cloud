package launch

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/ownerstore"
)

func confirmedServerlessResources(op ownerstore.Operation, set string, observed *api.ResourceReadback) bool {
	return observed.GetOutcome() == api.Observation_OBSERVATION_CONFIRMED && observed.GetWorkspaceId() == op.ResourceID &&
		observed.GetResourceSetId() == set && observed.GetResourceVersion() != "" && observed.GetObservedAt().IsValid() && !observed.GetAbsenceConfirmed()
}

// Freeze the version before a mutation. A lost response must replay the same
// version against Fabric's action journal, even after the resource version advanced.
func (s *Service) freezeServerlessVersion(ctx context.Context, op ownerstore.Operation, token string, order *serverlessOrder, result *orderResult) error {
	if result.ServerlessVersion != "" {
		return nil
	}
	request := &api.ResourceReadbackRequest{Context: continuation(op, result.GrantID, "read_lifecycle_resources"),
		WorkspaceId: op.ResourceID, ResourceSetId: order.ResourceSetID}
	out, err := s.Fabric.ReadResources(ctx, request)
	if err != nil {
		return err
	}
	if !confirmedServerlessResources(op, order.ResourceSetID, out) {
		return status.Error(codes.Unavailable, "Fabric has not confirmed the resource version")
	}
	result.ServerlessVersion = out.GetResourceVersion()
	return s.checkpoint(ctx, op, token, "read_lifecycle_resources", "resource_preflight", "running", "confirmed", result.ServerlessVersion, "", *result)
}

func (s *Service) closeServerless(ctx context.Context, op ownerstore.Operation, token string, order *serverlessOrder, result *orderResult) error {
	stop := &api.ResourceReadback{}
	if order.State == "active" {
		if len(result.ServerlessStop) == 0 {
			if err := s.drainServerless(ctx, op, token, order, result); err != nil {
				return err
			}
		}
		if protojson.Unmarshal(result.ServerlessStop, stop) != nil || !confirmedServerlessResources(op, order.ResourceSetID, stop) || !stop.GetPodAbsent() {
			return status.Error(codes.DataLoss, "stored stop lacks confirmed Pod absence")
		}
	}
	if op.Kind == stopWorkspaceKind {
		return s.settleServerlessStop(ctx, op, token, order, stop, result)
	}
	return s.archiveServerless(ctx, op, token, order, result)
}

func (s *Service) drainServerless(ctx context.Context, op ownerstore.Operation, token string, order *serverlessOrder, result *orderResult) error {
	const drainStep, stopStep = "drain_delivery", "stop_resources"
	if s.Serve == nil {
		return status.Error(codes.Unavailable, "Serve lifecycle is not configured")
	}
	drain := &api.DrainDeliveryCommand{Context: continuation(op, result.GrantID, drainStep), WorkspaceId: op.ResourceID, OperationId: op.ID}
	if err := s.beginStep(ctx, op, token, drainStep, 2, "serve", "draining_delivery", drain); err != nil {
		return err
	}
	delivery, err := s.Serve.DrainDelivery(ctx, drain)
	if err == nil && (delivery.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || delivery.GetWorkspaceId() != op.ResourceID ||
		!delivery.GetRouteFenced() || !delivery.GetRuntimeStopped()) {
		err = status.Error(codes.Unavailable, "Serve route fence and runtime stop are unconfirmed")
	}
	if err != nil {
		return s.failedCall(ctx, op, token, drainStep, "draining_delivery", *result, err)
	}
	if err = s.freezeServerlessVersion(ctx, op, token, order, result); err != nil {
		return err
	}
	command := &api.StopResourcesCommand{Context: continuation(op, result.GrantID, stopStep), WorkspaceId: op.ResourceID,
		ResourceSetId: order.ResourceSetID, ExpectedResourceVersion: result.ServerlessVersion, StopActionId: op.ID + ":stop",
		InstanceAuthorizationReference: order.InstanceReference}
	if err = s.beginStep(ctx, op, token, stopStep, 3, "fabric", "stopping_resources", command); err != nil {
		return err
	}
	out, err := s.Fabric.StopResources(ctx, command)
	if err == nil && (!confirmedServerlessResources(op, order.ResourceSetID, out) || !out.GetPodAbsent()) {
		err = status.Error(codes.Unavailable, "Fabric has not confirmed Pod absence")
	}
	if err != nil {
		return s.failedCall(ctx, op, token, stopStep, "stopping_resources", *result, err)
	}
	result.ServerlessStop = wire(out)
	result.ServerlessVersion = out.GetResourceVersion()
	return s.checkpoint(ctx, op, token, stopStep, "stopping_resources", "running", "confirmed", command.GetStopActionId(), "", *result)
}

func (s *Service) settleServerlessStop(ctx context.Context, op ownerstore.Operation, token string, order *serverlessOrder, stop *api.ResourceReadback, result *orderResult) error {
	stopped := stop.GetObservedAt().AsTime()
	used, unused, refund, err := contracts.ServerlessStopRefundMicros(order.Ceiling, order.PeriodDays, order.PeriodStart, stopped)
	if err != nil {
		return status.Error(codes.DataLoss, "confirmed stop cannot be settled against the paid period")
	}
	var walletID string
	if refund > 0 {
		wallet, err := s.serverlessStopRefund(ctx, op, token, order, refund, result)
		if err != nil {
			return err
		}
		walletID = wallet.GetId()
		if result.RefundReceiptID == "" {
			result.RefundReceiptID, err = s.serverlessReceipt(ctx, op, token, result, api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND, op.ID, wallet)
			if err != nil {
				return err
			}
		}
	}
	if err = s.serverlessManagedKey(ctx, op, token, result, false); err != nil {
		return err
	}
	var walletRefundID, receiptID *string
	if walletID != "" {
		walletRefundID = proto.String(walletID)
	}
	if result.RefundReceiptID != "" {
		receiptID = proto.String(result.RefundReceiptID)
	}
	settlement, err := protojson.Marshal(&api.ServerlessStopSettlement{
		PeriodStart: timestamppb.New(order.PeriodStart), StoppedAt: stop.GetObservedAt(), PeriodDays: order.PeriodDays,
		UsedDays: used, UnusedDays: unused, CeilingUsdMicros: order.Ceiling, StopRefundUsdMicros: refund,
		WalletRefundOperationId: walletRefundID, ReceiptId: receiptID,
	})
	if err != nil {
		return status.Error(codes.Internal, "stop settlement could not be encoded")
	}
	result.ServerlessStopSettlement = settlement
	hotHours := order.HotHours
	if hotHours <= 0 {
		hotHours = 24
	}
	return s.completeServerless(ctx, op, token, result, func(tx *sql.Tx) error {
		if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.stop_settlements(id,workspace_id,subscription_period_id,operation_id,
			period_start,stopped_at,period_days,used_days,unused_days,ceiling_usd_micros,stop_refund_micros,wallet_refund_operation_id,receipt_id)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,''),NULLIF($13,''))`,
			derivedID("stop-", op.ID), op.ResourceID, order.PeriodID, op.ID, order.PeriodStart, stopped, order.PeriodDays,
			used, unused, order.Ceiling, refund, walletID, result.RefundReceiptID); err != nil {
			return dbError(err)
		}
		return updateServerlessState(ctx, tx, `UPDATE workspace.workspaces SET status='stopped_hot',stopped_at=$2,
			hot_retention_until=$3,version=version+1,updated_at=now() WHERE id=$1 AND status='updating' AND suspend_reason=''`,
			op.ResourceID, stopped, stopped.Add(time.Duration(hotHours)*time.Hour))
	})
}

func (s *Service) serverlessStopRefund(ctx context.Context, op ownerstore.Operation, token string, order *serverlessOrder, amount int64, result *orderResult) (*api.WalletOperation, error) {
	const step, stage = "stop_refund", "refunding_unused_days"
	if s.Gateway == nil {
		return nil, status.Error(codes.Unavailable, "Gateway wallet is not configured")
	}
	valid := func(w *api.WalletOperation) bool {
		return w.GetId() != "" && w.GetWorkspaceId() == op.ResourceID && w.GetKind() == api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_STOP_REFUND &&
			w.GetOriginalChargeOperationId() == order.ChargeID && w.GetAmountUsdMicros() == amount &&
			w.GetStatus() == api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED
	}
	readback := &api.WalletOperation{}
	if len(result.WalletRefund) != 0 {
		if protojson.Unmarshal(result.WalletRefund, readback) != nil || !valid(readback) {
			return nil, status.Error(codes.DataLoss, "stored stop refund is invalid")
		}
		return readback, nil
	}
	command := &api.WalletRefundCommand{Context: continuation(op, result.GrantID, step), WorkspaceId: op.ResourceID,
		OriginalWalletOperationId: order.ChargeID, AmountUsdMicros: amount, RefundPolicyVersionId: order.RefundPolicy,
		SubscriptionPeriodId: order.PeriodID, ConfirmedStopActionReference: proto.String(op.ID + ":stop")}
	if err := s.beginStep(ctx, op, token, step, 4, "gateway", stage, command); err != nil {
		return nil, err
	}
	read := &api.WalletReadbackRequest{Context: continuation(op, result.GrantID, "read_stop_refund"),
		WorkspaceId: op.ResourceID, OriginalIdempotencyKey: command.GetContext().GetIdempotencyKey()}
	readback, err := s.Gateway.ReadWalletAction(ctx, read)
	if status.Code(err) == codes.NotFound {
		// Gateway's durable business key fences a retry of this same refund.
		if _, err = s.Gateway.Refund(ctx, command); err == nil || walletReadCanRecover(err) {
			readback, err = s.Gateway.ReadWalletAction(ctx, read)
		}
	}
	if err == nil && !valid(readback) {
		err = status.Error(codes.Unavailable, "Gateway stop refund is unconfirmed")
	}
	if err != nil {
		return nil, s.failedCall(ctx, op, token, step, stage, *result, err)
	}
	result.WalletRefund = wire(readback)
	return readback, s.checkpoint(ctx, op, token, step, stage, "running", "confirmed", readback.GetId(), "", *result)
}

func (s *Service) archiveServerless(ctx context.Context, op ownerstore.Operation, token string, order *serverlessOrder, result *orderResult) error {
	const step, stage = "archive_resources", "archiving_resources"
	action := op.ID + ":archive"
	out := &api.ResourceReadback{}
	if len(result.ServerlessArchive) == 0 {
		if err := s.freezeServerlessVersion(ctx, op, token, order, result); err != nil {
			return err
		}
		command := &api.ArchiveResourcesCommand{Context: continuation(op, result.GrantID, step), WorkspaceId: op.ResourceID,
			ResourceSetId: order.ResourceSetID, ExpectedResourceVersion: result.ServerlessVersion, ArchiveActionId: action,
			InstanceAuthorizationReference: order.InstanceReference}
		if err := s.beginStep(ctx, op, token, step, 4, "fabric", stage, command); err != nil {
			return err
		}
		var err error
		out, err = s.Fabric.ArchiveResources(ctx, command)
		if err == nil && !confirmedServerlessArchive(op, order.ResourceSetID, out) {
			err = status.Error(codes.Unavailable, "Fabric has not confirmed archive custody and Pod absence")
		}
		if err != nil {
			return s.failedCall(ctx, op, token, step, stage, *result, err)
		}
		result.ServerlessArchive = wire(out)
		if err = s.checkpoint(ctx, op, token, step, stage, "running", "confirmed", action, "", *result); err != nil {
			return err
		}
	} else if protojson.Unmarshal(result.ServerlessArchive, out) != nil || !confirmedServerlessArchive(op, order.ResourceSetID, out) {
		return status.Error(codes.DataLoss, "stored archive readback is invalid")
	}
	if err := s.serverlessManagedKey(ctx, op, token, result, false); err != nil {
		return err
	}
	if result.RefundReceiptID == "" {
		receipt, err := s.serverlessReceipt(ctx, op, token, result, api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED, action, nil)
		if err != nil {
			return err
		}
		result.RefundReceiptID = receipt
	}
	archived := out.GetObservedAt().AsTime()
	coldDays := order.ColdDays
	if coldDays <= 0 {
		coldDays = 90
	}
	return s.completeServerless(ctx, op, token, result, func(tx *sql.Tx) error {
		return updateServerlessState(ctx, tx, `UPDATE workspace.workspaces SET status='archived_cold',archived_at=$2,
			cold_retention_until=$3,archive_object_key=$4,archive_sha256=$5,archive_size_bytes=$6,archive_receipt_id=$7,
			hot_retention_until=NULL,version=version+1,updated_at=now() WHERE id=$1 AND status='archiving' AND suspend_reason=''`,
			op.ResourceID, archived, archived.AddDate(0, 0, int(coldDays)), out.GetArchiveObjectKey(), out.GetArchiveSha256(),
			out.GetArchiveSizeBytes(), result.RefundReceiptID)
	})
}

func confirmedServerlessArchive(op ownerstore.Operation, set string, out *api.ResourceReadback) bool {
	sha, err := hex.DecodeString(strings.TrimPrefix(out.GetArchiveSha256(), "sha256:"))
	return confirmedServerlessResources(op, set, out) && out.GetPodAbsent() && out.GetArchiveObjectKey() != "" &&
		err == nil && len(sha) == 32 && out.GetArchiveSizeBytes() > 0
}

func (s *Service) serverlessReceipt(ctx context.Context, op ownerstore.Operation, token string, result *orderResult,
	kind api.ReceiptKindEnum, reference string, wallet *api.WalletOperation) (string, error) {
	const step = "serverless_receipt"
	if s.Ledger == nil {
		return "", status.Error(codes.Unavailable, "Ledger is not configured")
	}
	commit, err := serverlessEvidence(op)
	if err != nil {
		return "", err
	}
	request := &api.AppendReceiptRequest{Context: continuation(op, result.GrantID, step),
		Receipt: &api.Receipt{Kind: kind, Owner: commit.GetOwner(), OperationId: proto.String(op.ID),
			Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED},
		EvidenceDigest: commit.GetAcceptedInputDigest(), OwnerCommitEvidence: commit,
		OwnerEvidenceReference: reference, WalletOperation: wallet}
	if err = s.beginStep(ctx, op, token, step, 6, "ledger", "receipt", request); err != nil {
		return "", err
	}
	out, err := s.Ledger.AppendReceipt(ctx, request)
	if err == nil && (out.GetId() == "" || out.GetKind() != kind || out.GetOwner() != commit.GetOwner() ||
		out.GetOperationId() != op.ID || out.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED) {
		err = status.Error(codes.DataLoss, "Ledger receipt does not identify the confirmed Workspace operation")
	}
	if err != nil {
		return "", s.failedCall(ctx, op, token, step, "receipt", *result, err)
	}
	result.RefundReceiptID = out.GetId()
	return out.GetId(), s.checkpoint(ctx, op, token, step, "receipt", "running", "confirmed", out.GetId(), "", *result)
}

func (s *Service) serverlessManagedKey(ctx context.Context, op ownerstore.Operation, token string, result *orderResult, enable bool) error {
	if result.ServerlessKeyDone {
		return nil
	}
	binding, unresolved, err := s.managedKeyBindingForCloseout(ctx, op.ResourceID)
	if err != nil {
		return err
	}
	if unresolved {
		return status.Error(codes.Unavailable, "Workspace managed key binding is unresolved")
	}
	if binding == "" {
		return nil
	}
	if s.Gateway == nil {
		return status.Error(codes.Unavailable, "Gateway is not configured")
	}
	const step = "serverless_managed_key"
	call := continuation(op, result.GrantID, step)
	if !enable {
		// Stop and archive grants do not carry key authority. Reuse the exact
		// launch's existing managed-key lifecycle permission for this binding.
		st, err := s.readWorkspaceStanding(ctx, op.ResourceID)
		if err != nil {
			return err
		}
		if st.LaunchGrantID == "" {
			return status.Error(codes.Unavailable, "Workspace launch managed key authority is unavailable")
		}
		call = lifecycleContinuation(st.Launch, op, st.LaunchGrantID, step)
	}
	command := &api.ManagedKeyLifecycleCommand{Context: call, WorkspaceId: op.ResourceID, KeyBindingId: binding}
	if op.Kind == archiveWorkspaceKind {
		observed, readErr := s.Gateway.ReadManagedKeyLifecycle(ctx, command)
		if readErr != nil {
			return readErr
		}
		if observed.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || observed.GetWorkspaceId() != op.ResourceID ||
			observed.GetKeyBindingId() != binding {
			return status.Error(codes.Unavailable, "Gateway managed key state is unconfirmed")
		}
		switch observed.GetState() {
		case api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_DISABLED, api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_REVOKED:
			return nil
		case api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE:
		default:
			return status.Error(codes.Unavailable, "Gateway managed key state is unknown")
		}
	}
	if err = s.beginStep(ctx, op, token, step, 7, "gateway", "key", command); err != nil {
		return err
	}
	desired := api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_DISABLED
	var out *api.ManagedKeyLifecycleReadback
	if enable {
		desired = api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE
		out, err = s.Gateway.EnableManagedKey(ctx, command)
	} else {
		out, err = s.Gateway.DisableManagedKey(ctx, command)
	}
	if err == nil && (out.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || out.GetWorkspaceId() != op.ResourceID ||
		out.GetKeyBindingId() != binding || out.GetState() != desired) {
		err = status.Error(codes.Unavailable, "Gateway managed key state is unconfirmed")
	}
	if err != nil {
		return s.failedCall(ctx, op, token, step, "key", *result, err)
	}
	result.ServerlessKeyDone = true
	return s.checkpoint(ctx, op, token, step, "key", "running", "confirmed", binding, "", *result)
}

func (s *Service) completeServerless(ctx context.Context, op ownerstore.Operation, token string, result *orderResult, commit func(*sql.Tx) error) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return dbError(err)
	}
	defer tx.Rollback()
	updated, err := tx.ExecContext(ctx, `UPDATE workspace.operations SET result=$3,status='succeeded',stage='succeeded',
		observation_result='confirmed',error_code=NULL,updated_at=now(),completed_at=now()
		WHERE id=$1 AND worker_lease_token=$2 AND worker_lease_until>clock_timestamp()
		AND status NOT IN ('succeeded','failed','cancelled')`, op.ID, token, raw)
	if err = fenced(updated, err); err != nil {
		return err
	}
	if err = commit(tx); err != nil {
		return err
	}
	return dbErrorIfPresent(tx.Commit())
}

func updateServerlessState(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	updated, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return dbError(err)
	}
	count, err := updated.RowsAffected()
	if err != nil {
		return dbError(err)
	}
	if count != 1 {
		return status.Error(codes.Aborted, "Workspace lifecycle state changed")
	}
	return nil
}

func (s *Service) restartServerless(ctx context.Context, op ownerstore.Operation, token string, order acceptedOrder, result *orderResult) error {
	offer := &api.QuoteAcceptance{}
	if protojson.Unmarshal(order.Quote, offer) != nil || offer.GetResourcePlan().GetBillingMode() != serverlessCeiling {
		return status.Error(codes.DataLoss, "stored Workspace restart quote is invalid")
	}
	purpose := "start"
	if op.Kind == restoreWorkspaceKind {
		purpose = "restore"
	}
	if err := s.serverlessPreflight(ctx, op, token, offer, order.Serverless.ResourceSetID, purpose, result); err != nil {
		return err
	}
	accepted := &api.QuoteAcceptance{}
	if len(result.Acceptance) == 0 {
		req := &api.AcceptQuoteRequest{Context: continuation(op, result.GrantID, "accept_quote"), QuoteId: offer.GetQuote().GetId(), WorkspaceId: op.ResourceID, ObligationId: op.ID}
		if err := s.beginStep(ctx, op, token, "accept_quote", 3, "resource_catalog", "quote_binding", req); err != nil {
			return err
		}
		var err error
		accepted, err = s.Catalog.AcceptQuote(ctx, req)
		if err != nil {
			return s.failedCall(ctx, op, token, "accept_quote", "quote_binding", *result, err)
		}
		if err = validateAcceptance(op, offer, accepted); err != nil {
			return err
		}
		result.Acceptance = wire(accepted)
		if err = s.checkpoint(ctx, op, token, "accept_quote", "quote_binding", "running", "confirmed", accepted.GetAcceptanceId(), "", *result); err != nil {
			return err
		}
	} else if protojson.Unmarshal(result.Acceptance, accepted) != nil {
		return status.Error(codes.DataLoss, "stored Workspace restart acceptance is invalid")
	}
	if err := validateAcceptance(op, offer, accepted); err != nil {
		return err
	}
	if order.Serverless.InstanceReference == "" {
		return s.failedCall(ctx, op, token, "capacity_preflight", "resource_preflight", *result,
			status.Error(codes.FailedPrecondition, "serverless Instance authorization reference is unavailable"))
	}
	if result.RenewalRejectionReference != "" {
		return s.refundServerlessRejection(ctx, op, token, accepted, result)
	}
	if err := s.freezeServerlessVersion(ctx, op, token, order.Serverless, result); err != nil {
		return err
	}
	receipt, refused, err := s.fundingEvidence(ctx, op, token, accepted, result)
	if err != nil {
		return err
	}
	if refused {
		charge, _, err := readWalletCharge(op, accepted, result)
		if err != nil {
			return err
		}
		return s.checkpoint(ctx, op, token, "wallet_charge", "resource_preflight", "failed", "rejected",
			charge.GetId(), errorCodeText(charge.GetErrorCode()), *result)
	}
	if receipt == "" {
		return nil
	}
	if !resourceReadbackConfirmed(result.ResourceReadback, op.ResourceID, order.Serverless.ResourceSetID) {
		ok, err := s.restartServerlessResources(ctx, op, token, order.Serverless, accepted, receipt, result)
		if err != nil || !ok {
			return err
		}
	}
	if err = s.serverlessManagedKey(ctx, op, token, result, true); err != nil {
		return err
	}
	if s.Serve == nil {
		return status.Error(codes.Unavailable, "Serve lifecycle is not configured")
	}
	const step, stage = "restore_delivery", "restoring_delivery"
	req := &api.RestoreDeliveryCommand{Context: continuation(op, result.GrantID, step), WorkspaceId: op.ResourceID,
		OperationId: op.ID, ResourceSetId: order.Serverless.ResourceSetID}
	if err = s.beginStep(ctx, op, token, step, 8, "serve", stage, req); err != nil {
		return err
	}
	delivered, err := s.Serve.RestoreDelivery(ctx, req)
	if err == nil && (delivered.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || delivered.GetWorkspaceId() != op.ResourceID ||
		!delivered.GetRuntimeReady() || !delivered.GetRouteActive() || delivered.GetAccessUrl() == "") {
		err = status.Error(codes.Unavailable, "Serve has not confirmed a ready runtime and active route")
	}
	if err != nil {
		return s.failedCall(ctx, op, token, step, stage, *result, err)
	}
	return s.completeServerless(ctx, op, token, result, func(tx *sql.Tx) error {
		return activateServerlessRestart(ctx, tx, op, order.Serverless, accepted, result)
	})
}

func (s *Service) restartServerlessResources(ctx context.Context, op ownerstore.Operation, token string, order *serverlessOrder,
	accepted *api.QuoteAcceptance, receipt string, result *orderResult) (bool, error) {
	days := accepted.GetQuote().GetPeriodDays()
	var out *api.ResourceReadback
	var err error
	step, stage := "start_resources", "starting_resources"
	if op.Kind == restoreWorkspaceKind {
		step, stage = "restore_resources", "restoring_resources"
		cmd := &api.RestoreResourcesCommand{Context: continuation(op, result.GrantID, step), WorkspaceId: op.ResourceID,
			ResourceSetId: order.ResourceSetID, ExpectedResourceVersion: result.ServerlessVersion, ConfirmedChargeReceiptId: receipt,
			InstanceAuthorizationReference: order.InstanceReference, ObligationId: op.ID, PeriodDays: days,
			ExpectedArchiveObjectKey: order.ArchiveKey, ExpectedArchiveSha256: order.ArchiveSHA}
		if err = s.beginStep(ctx, op, token, step, 5, "fabric", stage, cmd); err != nil {
			return false, err
		}
		out, err = s.Fabric.RestoreResources(ctx, cmd)
	} else {
		cmd := &api.StartResourcesCommand{Context: continuation(op, result.GrantID, step), WorkspaceId: op.ResourceID,
			ResourceSetId: order.ResourceSetID, ExpectedResourceVersion: result.ServerlessVersion, ConfirmedChargeReceiptId: receipt,
			InstanceAuthorizationReference: order.InstanceReference, ObligationId: op.ID, PeriodDays: days}
		if err = s.beginStep(ctx, op, token, step, 5, "fabric", stage, cmd); err != nil {
			return false, err
		}
		out, err = s.Fabric.StartResources(ctx, cmd)
	}
	if err == nil && out.GetOutcome() == api.Observation_OBSERVATION_REJECTED &&
		out.GetWorkspaceId() == op.ResourceID && out.GetResourceSetId() == order.ResourceSetID {
		result.RenewalRejectionReference = op.ID + ":" + step
		if err = s.checkpoint(ctx, op, token, step, stage, "running", "rejected", result.RenewalRejectionReference, "", *result); err != nil {
			return false, err
		}
		return false, s.refundServerlessRejection(ctx, op, token, accepted, result)
	}
	if err == nil && (!confirmedServerlessResources(op, order.ResourceSetID, out) || out.GetExecutionResources() == nil) {
		err = status.Error(codes.Unavailable, "Fabric has not confirmed the restarted execution resources")
	}
	if err != nil {
		return false, s.failedCall(ctx, op, token, step, stage, *result, err)
	}
	result.ResourceReadback = wire(out)
	return true, s.checkpoint(ctx, op, token, step, stage, "running", "confirmed", order.ResourceSetID, "", *result)
}

func (s *Service) refundServerlessRejection(ctx context.Context, op ownerstore.Operation, token string, accepted *api.QuoteAcceptance, result *orderResult) error {
	if err := s.refundRejectedRenewal(ctx, op, token, accepted, result); err != nil {
		return err
	}
	if op.Kind != restoreWorkspaceKind {
		return nil
	}
	_, err := s.Store.DB().ExecContext(ctx, `UPDATE workspace.workspaces SET status='archived_cold',version=version+1,updated_at=now()
		WHERE id=$1 AND status='restoring' AND suspend_reason=''
		AND EXISTS (SELECT 1 FROM workspace.operations WHERE id=$2 AND status='failed' AND observation_result='rejected')`,
		op.ResourceID, op.ID)
	return dbErrorIfPresent(err)
}

func activateServerlessRestart(ctx context.Context, tx *sql.Tx, op ownerstore.Operation, order *serverlessOrder, accepted *api.QuoteAcceptance, result *orderResult) error {
	funding, err := result.paidFundingEvidence()
	if err != nil {
		return err
	}
	if err = validatePaidFundingEvidence(op, accepted, funding); err != nil {
		return err
	}
	days, daily, monthly, err := serverlessTerms(accepted)
	if err != nil {
		return err
	}
	q := accepted.GetQuote()
	start, end := q.GetPeriodStart().AsTime(), q.GetPeriodEnd().AsTime()
	periodID, billingKey := derivedID("period-", op.ID), "billing:"+op.ID
	charge, receipt := funding.GetWalletOperation(), funding.GetReceipt()
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.subscription_periods
		(id,subscription_id,quote_id,accepted_quote_snapshot,period_start,period_end,billing_key,
		charge_wallet_operation_id,charge_receipt_id,provenance) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'quoted')`,
		periodID, order.SubscriptionID, q.GetId(), wire(accepted), start, end, billingKey, charge.GetId(), receipt.GetId()); err != nil {
		return dbError(err)
	}
	if err = updateServerlessState(ctx, tx, `UPDATE workspace.subscriptions SET current_period_start=$2,current_period_end=$3,
		last_charge_wallet_operation_id=$4,accepted_quote_id=$5,accepted_quote_snapshot=$6,current_price_policy_version_id=$7,
		current_monthly_usd_micros=$8,billing_anchor_day=$9,period_months=$10,period_days=$11,daily_usd_micros=$12,billing_mode=$13,
		version=version+1,updated_at=now() WHERE id=$1`, order.SubscriptionID, start, end, charge.GetId(), q.GetId(), wire(accepted),
		q.GetPricePolicyVersionId(), monthly, start.Day(), q.GetPeriodMonths(), days, daily, serverlessCeiling); err != nil {
		return err
	}
	previous := "stopped_hot"
	if op.Kind == restoreWorkspaceKind {
		previous = "restoring"
	}
	if err = updateServerlessState(ctx, tx, `UPDATE workspace.workspaces SET status='active',stopped_at=NULL,hot_retention_until=NULL,
		archived_at=NULL,cold_retention_until=NULL,archive_object_key=NULL,archive_sha256=NULL,archive_size_bytes=NULL,archive_receipt_id=NULL
		WHERE id=$1 AND status=$2 AND suspend_reason=''`, op.ResourceID, previous); err != nil {
		return err
	}
	return updateServerlessWorkspaceTerms(ctx, tx, op.ResourceID, accepted, result.FabricTargetID)
}
