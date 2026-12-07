package launch

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

type serverlessFabricFixture struct {
	api.FabricCoordinationClient
	now                   time.Time
	version               string
	preflight             bool
	podAbsent             bool
	archiveReady          bool
	rejectStart           bool
	transientStartErr     error
	rejectRestore         bool
	lastDownloadAuthCtxID string
	archiveCalls          int
	resourceCalls         int
}

func (f *serverlessFabricFixture) fact(wid, set string) *api.ResourceReadback {
	return &api.ResourceReadback{WorkspaceId: wid, ResourceSetId: set, ResourceVersion: f.version, Outcome: api.Observation_OBSERVATION_CONFIRMED, ObservedAt: timestamppb.New(f.now)}
}
func (f *serverlessFabricFixture) ReadResources(_ context.Context, r *api.ResourceReadbackRequest, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	return f.fact(r.GetWorkspaceId(), r.GetResourceSetId()), nil
}
func (f *serverlessFabricFixture) PreflightCapacity(_ context.Context, r *api.PreflightCapacityRequest, _ ...grpc.CallOption) (*api.PreflightCapacityResponse, error) {
	if !f.preflight {
		return &api.PreflightCapacityResponse{Outcome: api.Observation_OBSERVATION_UNKNOWN}, nil
	}
	return &api.PreflightCapacityResponse{Outcome: api.Observation_OBSERVATION_CONFIRMED,
		FabricTargetId: r.GetPlan().GetFabricTargetId(), Region: r.GetPlan().GetRegion(), NetworkIsolationReady: true,
		ObservedAt: timestamppb.New(f.now), AvailabilityZones: []string{"zone-a", "zone-b"},
		ZoneAvailability: []*api.ServerlessCapacityZone{{Zone: "zone-a", Available: true}, {Zone: "zone-b", Available: true}}}, nil
}
func (f *serverlessFabricFixture) StopResources(_ context.Context, r *api.StopResourcesCommand, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	out := f.fact(r.GetWorkspaceId(), r.GetResourceSetId())
	out.PodAbsent = f.podAbsent
	return out, nil
}
func (f *serverlessFabricFixture) ArchiveResources(_ context.Context, r *api.ArchiveResourcesCommand, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	f.archiveCalls++
	if !f.archiveReady {
		return nil, status.Error(codes.Unavailable, "archive HEAD unconfirmed")
	}
	out := f.fact(r.GetWorkspaceId(), r.GetResourceSetId())
	out.PodAbsent = true
	out.ArchiveObjectKey = proto.String("archive.tar.zst")
	out.ArchiveSha256 = proto.String(strings.Repeat("a", 64))
	out.ArchiveSizeBytes = proto.Int64(1024)
	return out, nil
}
func (f *serverlessFabricFixture) StartResources(_ context.Context, r *api.StartResourcesCommand, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	if r.GetConfirmedChargeReceiptId() == "" || r.GetPeriodDays() != 7 {
		return nil, status.Error(codes.InvalidArgument, "missing charge or period")
	}
	f.resourceCalls++
	if f.transientStartErr != nil {
		return nil, f.transientStartErr
	}
	if f.rejectStart {
		return &api.ResourceReadback{WorkspaceId: r.GetWorkspaceId(), ResourceSetId: r.GetResourceSetId(), ResourceVersion: f.version, Outcome: api.Observation_OBSERVATION_REJECTED, ObservedAt: timestamppb.New(f.now)}, nil
	}
	out := f.fact(r.GetWorkspaceId(), r.GetResourceSetId())
	out.ExecutionResources = &api.ResourceExecutionBinding{AccountId: "account"}
	return out, nil
}
func (f *serverlessFabricFixture) RestoreResources(_ context.Context, r *api.RestoreResourcesCommand, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	if r.GetExpectedArchiveObjectKey() != "archive.tar.zst" || r.GetExpectedArchiveSha256() != strings.Repeat("a", 64) {
		return nil, status.Error(codes.InvalidArgument, "archive identity differs")
	}
	if f.rejectRestore {
		f.resourceCalls++
		return &api.ResourceReadback{WorkspaceId: r.GetWorkspaceId(), ResourceSetId: r.GetResourceSetId(), ResourceVersion: f.version, Outcome: api.Observation_OBSERVATION_REJECTED, ObservedAt: timestamppb.New(f.now)}, nil
	}
	return f.StartResources(context.Background(), &api.StartResourcesCommand{WorkspaceId: r.GetWorkspaceId(), ResourceSetId: r.GetResourceSetId(), ConfirmedChargeReceiptId: r.GetConfirmedChargeReceiptId(), PeriodDays: r.GetPeriodDays()})
}
func (f *serverlessFabricFixture) GetArchiveDownloadUrl(_ context.Context, r *api.GetArchiveDownloadUrlRequest, _ ...grpc.CallOption) (*api.ArchiveDownloadUrlReadback, error) {
	f.lastDownloadAuthCtxID = r.GetContext().GetAuthorizationContextId()
	return &api.ArchiveDownloadUrlReadback{Outcome: api.Observation_OBSERVATION_CONFIRMED, ArchiveObjectKey: r.GetExpectedArchiveObjectKey(),
		ArchiveSha256: strings.Repeat("a", 64), ArchiveSizeBytes: 1024, DownloadUrl: "https://archive.test/file", ExpiresAt: timestamppb.New(f.now.Add(time.Minute))}, nil
}

type serverlessServeFixture struct {
	api.ServeAgentCoordinationClient
}

func (serverlessServeFixture) DrainDelivery(_ context.Context, r *api.DrainDeliveryCommand, _ ...grpc.CallOption) (*api.DeliveryDrainReadback, error) {
	return &api.DeliveryDrainReadback{WorkspaceId: r.GetWorkspaceId(), Outcome: api.Observation_OBSERVATION_CONFIRMED, RouteFenced: true, RuntimeStopped: true}, nil
}
func (serverlessServeFixture) RestoreDelivery(_ context.Context, r *api.RestoreDeliveryCommand, _ ...grpc.CallOption) (*api.DeliveryRestoreReadback, error) {
	return &api.DeliveryRestoreReadback{WorkspaceId: r.GetWorkspaceId(), Outcome: api.Observation_OBSERVATION_CONFIRMED, RuntimeReady: true, RouteActive: true, AccessUrl: "https://ws.test"}, nil
}

type serverlessWalletFixture struct {
	renewalWalletAuthority
	stopRefund              *api.WalletOperation
	debitCommands           []*api.WalletDebitCommand
	stopCommands            []*api.WalletRefundCommand
	keyState                api.ManagedKeyLifecycleState
	keyDisables, keyEnables int
}

func (w *serverlessWalletFixture) Debit(ctx context.Context, r *api.WalletDebitCommand, opts ...grpc.CallOption) (*api.WalletOperation, error) {
	w.debitCommands = append(w.debitCommands, proto.Clone(r).(*api.WalletDebitCommand))
	out, err := w.renewalWalletAuthority.Debit(ctx, r, opts...)
	if err != nil {
		return nil, err
	}
	out.Id = "charge:" + r.GetObligationId()
	out.ReceiptId = proto.String("receipt:" + r.GetObligationId())
	w.charges[r.GetContext().GetIdempotencyKey()] = out
	return out, nil
}
func (w *serverlessWalletFixture) Refund(ctx context.Context, r *api.WalletRefundCommand, opts ...grpc.CallOption) (*api.WalletOperation, error) {
	if r.GetConfirmedStopActionReference() == "" {
		return w.renewalWalletAuthority.Refund(ctx, r, opts...)
	}
	w.stopCommands = append(w.stopCommands, r)
	w.stopRefund = &api.WalletOperation{Id: fmt.Sprintf("refund-%d", len(w.stopCommands)), WorkspaceId: proto.String(r.GetWorkspaceId()),
		Kind: api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_STOP_REFUND, OriginalChargeOperationId: proto.String(r.GetOriginalWalletOperationId()),
		Status: api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED, AmountUsdMicros: r.GetAmountUsdMicros()}
	return w.stopRefund, nil
}
func (w *serverlessWalletFixture) ReadWalletAction(ctx context.Context, r *api.WalletReadbackRequest, opts ...grpc.CallOption) (*api.WalletOperation, error) {
	if len(w.stopCommands) > 0 && w.stopCommands[len(w.stopCommands)-1].GetContext().GetIdempotencyKey() == r.GetOriginalIdempotencyKey() {
		return w.stopRefund, nil
	}
	return w.renewalWalletAuthority.ReadWalletAction(ctx, r, opts...)
}

func (w *serverlessWalletFixture) ReadManagedKeyLifecycle(_ context.Context, r *api.ManagedKeyLifecycleCommand, _ ...grpc.CallOption) (*api.ManagedKeyLifecycleReadback, error) {
	return &api.ManagedKeyLifecycleReadback{KeyBindingId: r.GetKeyBindingId(), WorkspaceId: r.GetWorkspaceId(), Outcome: api.Observation_OBSERVATION_CONFIRMED, State: w.keyState}, nil
}

func (w *serverlessWalletFixture) DisableManagedKey(ctx context.Context, r *api.ManagedKeyLifecycleCommand, opts ...grpc.CallOption) (*api.ManagedKeyLifecycleReadback, error) {
	if r.GetContext().GetAcceptedOperationGrantId() != "grant-original" {
		return nil, status.Error(codes.PermissionDenied, "Stop must act under the original managed-key grant")
	}
	w.keyDisables++
	w.keyState = api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_DISABLED
	return w.ReadManagedKeyLifecycle(ctx, r, opts...)
}

func (w *serverlessWalletFixture) EnableManagedKey(ctx context.Context, r *api.ManagedKeyLifecycleCommand, opts ...grpc.CallOption) (*api.ManagedKeyLifecycleReadback, error) {
	w.keyEnables++
	w.keyState = api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE
	return w.ReadManagedKeyLifecycle(ctx, r, opts...)
}

type serverlessLedgerFixture struct {
	ledgerAuthority
	receipts []*api.AppendReceiptRequest
}

func (l *serverlessLedgerFixture) AppendReceipt(ctx context.Context, r *api.AppendReceiptRequest, opts ...grpc.CallOption) (*api.Receipt, error) {
	if r.GetReceipt().GetKind() == api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION {
		return l.ledgerAuthority.AppendReceipt(ctx, r, opts...)
	}
	l.receipts = append(l.receipts, r)
	out := proto.Clone(r.GetReceipt()).(*api.Receipt)
	out.Id = "ledger:" + r.GetOwnerEvidenceReference()
	out.CreatedAt = timestamppb.Now()
	return out, nil
}

func serverlessTestOffer(id string, purpose api.QuotePurposeEnum, start time.Time, days int32) *api.QuoteAcceptance {
	const daily = int64(1234567)
	return &api.QuoteAcceptance{
		Quote: &api.Quote{Id: id, WorkspaceId: proto.String("workspace-original"), Purpose: purpose, Status: api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED,
			ComputePlanId: "compute-original", StoragePlanId: "storage-original", PeriodDays: proto.Int32(days), DailyUsdMicros: proto.Int64(daily),
			TotalUsdMicros: daily * int64(days), PeriodStart: timestamppb.New(start), PeriodEnd: timestamppb.New(start.AddDate(0, 0, int(days))),
			ExpiresAt: timestamppb.New(start.Add(time.Hour)), PricePolicyVersionId: "price", RefundPolicyVersionId: "refund", RetentionPolicyVersionId: "retain",
			RefundTerms: "Unused whole days", RetentionTerms: "Retained for one day"},
		ResourcePlan: &api.ResourcePlanSnapshot{BillingMode: serverlessCeiling, ComputePlanId: "compute-original", StoragePlanId: "storage-original",
			Provider: "tencent-tke-serverless", TierCode: proto.String("tier"), FabricTargetId: proto.String("target"), Region: "region",
			PeriodDays: proto.Int32(days), DailyUsdMicros: proto.Int64(daily)},
	}
}

func TestServerlessStopStartArchiveRestorePostgres(t *testing.T) {
	db := runtimeDatabase(t)
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-24 * time.Hour)
	f := renewalWorkspace(t, db, start, start.AddDate(0, 0, 7))
	accepted := serverlessTestOffer("quote-original", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY, start, 7)
	accepted.Quote.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.subscriptions SET accepted_quote_snapshot=$1,billing_mode='SERVERLESS_CEILING',period_days=7,daily_usd_micros=1234567,current_monthly_usd_micros=37037010`, wire(accepted)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.workspaces SET billing_mode='SERVERLESS_CEILING',daily_usd_micros=1234567,current_period_days=7`); err != nil {
		t.Fatal(err)
	}
	fabric := &serverlessFabricFixture{now: now, version: "v1"}
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.operations SET result=result || '{"keyBindingId":"serverless-key"}'::jsonb
		WHERE id='operation-original'`); err != nil {
		t.Fatal(err)
	}
	wallet := &serverlessWalletFixture{keyState: api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE}
	ledger := &serverlessLedgerFixture{}
	s := f.service
	s.Fabric, s.Gateway, s.Ledger, s.Serve = fabric, wallet, ledger, serverlessServeFixture{}
	s.ServerlessInstanceAuthorizationReference = "instance-test"
	s.accessNow = func() time.Time { return fabric.now }
	wid := "workspace-original"
	call := func(key string) *api.CallContext {
		c := proto.Clone(f.call).(*api.CallContext)
		c.IdempotencyKey = key
		return c
	}
	state := func(want string) {
		t.Helper()
		var got string
		if err := db.QueryRowContext(t.Context(), `SELECT status FROM workspace.workspaces WHERE id=$1`, wid).Scan(&got); err != nil || got != want {
			t.Fatalf("state=%s want %s err=%v", got, want, err)
		}
		access, err := s.ReadWorkspaceAccess(ownerservice.WithPeerOwner(f.ctx, owneridentity.Serve.Service()), &api.ReadWorkspaceAccessRequest{WorkspaceId: wid})
		if err != nil || (access.GetVerdict() == api.WorkspaceAccessVerdict_WORKSPACE_ACCESS_VERDICT_PERMITTED) != (want == "active") {
			t.Fatalf("state %s access=%v err=%v", want, access, err)
		}
	}
	stop := func(key string) *api.Operation {
		t.Helper()
		op, err := s.StopWorkspace(f.ctx, &api.StopWorkspaceRpcRequest{Context: call(key), WorkspaceId: wid, Body: &api.StopWorkspaceRequest{}})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	resume := func(op *api.Operation) {
		t.Helper()
		if err := s.Resume(f.ctx, op.GetOperationId()); err != nil {
			t.Fatal(err)
		}
	}
	state("active")
	op := stop("stop-1")
	state("updating")
	if len(wallet.stopCommands) != 0 {
		t.Fatal("refund ran without Pod absence")
	}
	fabric.podAbsent = true
	resume(op)
	state("stopped_hot")
	if len(wallet.stopCommands) != 1 || wallet.stopCommands[0].GetAmountUsdMicros() != 6*1234567 ||
		wallet.stopCommands[0].GetConfirmedStopActionReference() != op.GetOperationId()+":stop" ||
		ledger.receipts[0].GetOwnerEvidenceReference() != op.GetOperationId() || ledger.receipts[0].GetReceipt().GetOperationId() != op.GetOperationId() {
		t.Fatalf("stop refund=%v Ledger=%v", wallet.stopCommands, ledger.receipts)
	}
	if replay := stop("stop-1"); replay.GetOperationId() != op.GetOperationId() || len(wallet.stopCommands) != 1 {
		t.Fatalf("stop replay=%v refunds=%d", replay, len(wallet.stopCommands))
	}
	var used, unused int32
	var hotUntil time.Time
	if err := db.QueryRowContext(t.Context(), `SELECT used_days,unused_days,w.hot_retention_until FROM workspace.stop_settlements a
		JOIN workspace.workspaces w ON w.id=a.workspace_id WHERE a.operation_id=$1`, op.GetOperationId()).Scan(&used, &unused, &hotUntil); err != nil ||
		used != 1 || unused != 6 || !hotUntil.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("settlement used=%d unused=%d hotUntil=%s err=%v", used, unused, hotUntil, err)
	}

	fabric.now = now.Add(time.Minute)
	f.catalog.offer = serverlessTestOffer("quote-start", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_START, fabric.now, 7)
	started, err := s.StartWorkspace(f.ctx, &api.StartWorkspaceRpcRequest{Context: call("start"), WorkspaceId: wid, Body: &api.ApplyQuoteRequest{QuoteId: "quote-start"}})
	if err != nil || wallet.debitCalls != 0 || fabric.resourceCalls != 0 {
		t.Fatalf("unconfirmed preflight start=%v debit=%d resources=%d err=%v", started, wallet.debitCalls, fabric.resourceCalls, err)
	}
	fabric.preflight = true
	resume(started)
	state("active")
	if wallet.debitCalls != 1 || fabric.resourceCalls != 1 {
		t.Fatalf("start debit=%d resources=%d", wallet.debitCalls, fabric.resourceCalls)
	}
	startCharge := wallet.debitCommands[0]
	if startCharge.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_CEILING ||
		!startCharge.GetCoverageStart().AsTime().Equal(f.catalog.offer.GetQuote().GetPeriodStart().AsTime()) ||
		!startCharge.GetCoverageEnd().AsTime().Equal(f.catalog.offer.GetQuote().GetPeriodEnd().AsTime()) ||
		startCharge.GetCoverageStartMilliseconds() != f.catalog.offer.GetQuote().GetPeriodStart().AsTime().UnixMilli() ||
		startCharge.GetCoverageEndMilliseconds() != f.catalog.offer.GetQuote().GetPeriodEnd().AsTime().UnixMilli() {
		t.Fatalf("serverless ceiling charge lost its accepted coverage period: %v", startCharge)
	}

	fabric.now = fabric.now.Add(time.Hour)
	stop("stop-2")
	state("stopped_hot")
	if _, err = s.processServerlessRetention(f.ctx, fabric.now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM workspace.operations WHERE kind='archive_workspace' AND status='accepted'`).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("retention queue=%d err=%v", queued, err)
	}
	archive, err := s.ArchiveWorkspace(f.ctx, &api.ArchiveWorkspaceRpcRequest{Context: call("archive"), WorkspaceId: wid, Body: &api.ArchiveWorkspaceRequest{}})
	if err != nil {
		t.Fatal(err)
	}
	state("archiving")
	if len(ledger.receipts) != 2 || fabric.archiveCalls != 1 {
		t.Fatalf("an unconfirmed archive appended custody evidence: Ledger=%v archive calls=%d", ledger.receipts, fabric.archiveCalls)
	}
	fabric.archiveReady = true
	resume(archive)
	state("archived_cold")
	last := ledger.receipts[len(ledger.receipts)-1]
	if last.GetOwnerEvidenceReference() != archive.GetOperationId()+":archive" || last.GetReceipt().GetOperationId() != archive.GetOperationId() {
		t.Fatalf("incorrect archive receipt identity: %v", last)
	}
	link, err := s.GetArchiveDownloadLink(f.ctx, &api.GetArchiveDownloadLinkRpcRequest{Context: call("download"), WorkspaceId: wid})
	if err != nil || link.GetDownloadUrl() != "https://archive.test/file" || link.GetArchiveSizeBytes() != 1024 || fabric.lastDownloadAuthCtxID == "" {
		t.Fatalf("download=%v ctx=%q err=%v", link, fabric.lastDownloadAuthCtxID, err)
	}

	fabric.now = fabric.now.Add(time.Minute)
	f.catalog.offer = serverlessTestOffer("quote-restore", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESTORE, fabric.now, 7)
	restored, err := s.RestoreWorkspace(f.ctx, &api.RestoreWorkspaceRpcRequest{Context: call("restore"), WorkspaceId: wid, Body: &api.ApplyQuoteRequest{QuoteId: "quote-restore"}})
	if err != nil || restored.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("restore=%v err=%v", restored, err)
	}
	state("active")
	if wallet.debitCalls != 2 || fabric.resourceCalls != 2 || wallet.keyDisables != 2 || wallet.keyEnables != 2 {
		t.Fatalf("restore debit=%d resources=%d key disables=%d enables=%d", wallet.debitCalls, fabric.resourceCalls, wallet.keyDisables, wallet.keyEnables)
	}

	f.catalog.offer = serverlessTestOffer("quote-renew", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RENEW, fabric.now, 7)
	fabric.preflight = false
	renewed, err := s.RenewWorkspace(f.ctx, &api.RenewWorkspaceRpcRequest{Context: call("renew"), WorkspaceId: wid, Body: &api.ApplyQuoteRequest{QuoteId: "quote-renew"}})
	if err != nil || wallet.debitCalls != 2 {
		t.Fatalf("unconfirmed preflight renew=%v debit=%d err=%v", renewed, wallet.debitCalls, err)
	}
	fabric.preflight = true
	resume(renewed)
	state("active")
	subscription, err := s.GetSubscription(f.ctx, &api.GetSubscriptionRpcRequest{Context: call("subscription"), WorkspaceId: wid})
	if err != nil || subscription.GetDailyUsdMicros() != 1234567 || subscription.GetPeriodDays() != 7 ||
		subscription.GetCurrentMonthlyUsdMicros() != 37037010 || !subscription.GetCurrentPeriodEnd().AsTime().Equal(fabric.now.AddDate(0, 0, 14)) ||
		wallet.debitCalls != 3 || fabric.resourceCalls != 2 {
		t.Fatalf("renewed subscription=%v debit=%d resources=%d err=%v", subscription, wallet.debitCalls, fabric.resourceCalls, err)
	}

}

func TestServerlessAutomaticRetentionArchiveAndExpiryPostgres(t *testing.T) {
	db := runtimeDatabase(t)
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-24 * time.Hour)
	f := renewalWorkspace(t, db, start, start.AddDate(0, 0, 7))
	accepted := serverlessTestOffer("quote-original", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY, start, 7)
	accepted.Quote.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.subscriptions SET accepted_quote_snapshot=$1,billing_mode='SERVERLESS_CEILING',period_days=7,daily_usd_micros=1234567,current_monthly_usd_micros=37037010`, wire(accepted)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.workspaces SET billing_mode='SERVERLESS_CEILING',daily_usd_micros=1234567,current_period_days=7`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.operations SET result=result || '{"keyBindingId":"serverless-key"}'::jsonb WHERE id='operation-original'`); err != nil {
		t.Fatal(err)
	}
	fabric := &serverlessFabricFixture{now: now, version: "v1", preflight: true, podAbsent: true, archiveReady: true}
	wallet := &serverlessWalletFixture{keyState: api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE}
	ledger := &serverlessLedgerFixture{}
	s := f.service
	s.Fabric, s.Gateway, s.Ledger, s.Serve = fabric, wallet, ledger, serverlessServeFixture{}
	s.ServerlessInstanceAuthorizationReference = "instance-test"
	s.accessNow = func() time.Time { return fabric.now }
	wid := "workspace-original"
	call := func(key string) *api.CallContext {
		c := proto.Clone(f.call).(*api.CallContext)
		c.IdempotencyKey = key
		return c
	}

	// StopWorkspace derives and stores retentionArchiveAuthorizationContextId so 24h hot retention executes autonomously.
	if _, err := s.StopWorkspace(f.ctx, &api.StopWorkspaceRpcRequest{Context: call("stop-auto"), WorkspaceId: wid, Body: &api.StopWorkspaceRequest{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.processServerlessRetention(f.ctx, fabric.now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var retOpID, authCtx string
	if err := db.QueryRowContext(t.Context(), `SELECT id,COALESCE(accepted_input->>'authorizationContextId','') FROM workspace.operations WHERE resource_id=$1 AND kind='archive_workspace' AND status='accepted'`, wid).Scan(&retOpID, &authCtx); err != nil || authCtx == "" {
		t.Fatalf("expected derived retention auth context on queued op=%q err=%v", authCtx, err)
	}
	if err := s.Resume(f.ctx, retOpID); err != nil {
		t.Fatal(err)
	}
	var wsStatus string
	var opStatus string
	if err := db.QueryRowContext(t.Context(), `SELECT w.status,o.status FROM workspace.workspaces w JOIN workspace.operations o ON o.resource_id=w.id WHERE w.id=$1 AND o.id=$2`, wid, retOpID).Scan(&wsStatus, &opStatus); err != nil || wsStatus != "archived_cold" || opStatus != "succeeded" {
		t.Fatalf("expected automatic hot-to-cold archive succeeded, got ws=%s op=%s err=%v", wsStatus, opStatus, err)
	}

	// Advance past 90d cold expiry -> sweep fences in needs_attention without touching archive data, and download link refuses.
	fabric.now = fabric.now.AddDate(0, 0, 91)
	if _, err := s.processServerlessRetention(f.ctx, fabric.now); err != nil {
		t.Fatal(err)
	}
	var expStatus string
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM workspace.operations WHERE resource_id=$1 AND kind='expire_workspace_archive'`, wid).Scan(&expStatus); err != nil || expStatus != "needs_attention" {
		t.Fatalf("expected cold expiry fenced in needs_attention, got %q err=%v", expStatus, err)
	}
	if _, err := s.GetArchiveDownloadLink(f.ctx, &api.GetArchiveDownloadLinkRpcRequest{Context: call("dl-expired"), WorkspaceId: wid}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected expired archive download refused, got %v", err)
	}
}

func TestServerlessStartAndRestoreRejectionRefundPostgres(t *testing.T) {
	db := runtimeDatabase(t)
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-24 * time.Hour)
	f := renewalWorkspace(t, db, start, start.AddDate(0, 0, 7))
	accepted := serverlessTestOffer("quote-original", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY, start, 7)
	accepted.Quote.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.subscriptions SET accepted_quote_snapshot=$1,billing_mode='SERVERLESS_CEILING',period_days=7,daily_usd_micros=1234567,current_monthly_usd_micros=37037010`, wire(accepted)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.workspaces SET billing_mode='SERVERLESS_CEILING',daily_usd_micros=1234567,current_period_days=7`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE workspace.operations SET result=result || '{"keyBindingId":"serverless-key"}'::jsonb WHERE id='operation-original'`); err != nil {
		t.Fatal(err)
	}
	fabric := &serverlessFabricFixture{now: now, version: "v1", preflight: true, podAbsent: true, archiveReady: true}
	wallet := &serverlessWalletFixture{keyState: api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE}
	ledger := &serverlessLedgerFixture{}
	s := f.service
	s.Fabric, s.Gateway, s.Ledger, s.Serve = fabric, wallet, ledger, serverlessServeFixture{}
	s.ServerlessInstanceAuthorizationReference = "instance-test"
	s.accessNow = func() time.Time { return fabric.now }
	wid := "workspace-original"
	call := func(key string) *api.CallContext {
		c := proto.Clone(f.call).(*api.CallContext)
		c.IdempotencyKey = key
		return c
	}

	if _, err := s.StopWorkspace(f.ctx, &api.StopWorkspaceRpcRequest{Context: call("stop-rej"), WorkspaceId: wid, Body: &api.StopWorkspaceRequest{}}); err != nil {
		t.Fatal(err)
	}

	// 1. Transient Fabric error on StartResources leaves operation non-terminal and issues 0 refunds.
	fabric.transientStartErr = status.Error(codes.Unavailable, "provider timeout")
	f.catalog.offer = serverlessTestOffer("q-start-pend", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_START, fabric.now, 7)
	startPend, err := s.StartWorkspace(f.ctx, &api.StartWorkspaceRpcRequest{Context: call("start-pend"), WorkspaceId: wid, Body: &api.ApplyQuoteRequest{QuoteId: "q-start-pend"}})
	if err != nil || startPend.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION || wallet.refundCalls != 0 {
		t.Fatalf("expected awaiting_confirmation with 0 refunds on transient error, got op=%v refunds=%d err=%v", startPend, wallet.refundCalls, err)
	}

	// 2. Terminal Fabric OBSERVATION_REJECTED on StartResources refunds and preserves stopped_hot.
	fabric.transientStartErr = nil
	fabric.rejectStart = true
	if err := s.Resume(f.ctx, startPend.GetOperationId()); err != nil {
		t.Fatal(err)
	}
	var opStatus, obsRes, wsStatus string
	if err := db.QueryRowContext(t.Context(), `SELECT o.status,o.observation_result,w.status FROM workspace.operations o JOIN workspace.workspaces w ON w.id=o.resource_id WHERE o.id=$1`, startPend.GetOperationId()).Scan(&opStatus, &obsRes, &wsStatus); err != nil ||
		opStatus != "failed" || obsRes != "rejected" || wsStatus != "stopped_hot" || wallet.refundCalls != 1 {
		t.Fatalf("expected failed/rejected start refund & stopped_hot, got op=%s/%s ws=%s refunds=%d err=%v", opStatus, obsRes, wsStatus, wallet.refundCalls, err)
	}

	// 3. Archive, then trigger terminal OBSERVATION_REJECTED on RestoreResources -> refunds and restores status to archived_cold.
	if _, err := s.ArchiveWorkspace(f.ctx, &api.ArchiveWorkspaceRpcRequest{Context: call("arch-rej"), WorkspaceId: wid, Body: &api.ArchiveWorkspaceRequest{}}); err != nil {
		t.Fatal(err)
	}
	fabric.rejectRestore = true
	f.catalog.offer = serverlessTestOffer("q-rest-rej", api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESTORE, fabric.now, 7)
	restOp, err := s.RestoreWorkspace(f.ctx, &api.RestoreWorkspaceRpcRequest{Context: call("rest-rej"), WorkspaceId: wid, Body: &api.ApplyQuoteRequest{QuoteId: "q-rest-rej"}})
	if err != nil || restOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED || wallet.refundCalls != 2 {
		t.Fatalf("expected failed restore with refund #2, got op=%v refunds=%d err=%v", restOp, wallet.refundCalls, err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM workspace.workspaces WHERE id=$1`, wid).Scan(&wsStatus); err != nil || wsStatus != "archived_cold" {
		t.Fatalf("expected rejected restore to revert workspace to archived_cold, got %q err=%v", wsStatus, err)
	}
}
