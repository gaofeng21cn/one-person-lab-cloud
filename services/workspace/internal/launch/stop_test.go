package launch

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
	"opl-cloud/services/workspace/migrations"
)

// stopIdentity answers the Workspace owner's stop authorization with the exact
// decision CloudIdentity would issue, and issues the stop's own accepted grant.
type stopIdentity struct {
	api.CloudIdentityAuthorizationClient
	denial        error
	grantedAction []api.AuthorizationActionEnum
}

func (i *stopIdentity) AuthorizeAction(_ context.Context, r *api.AuthorizationRequest, _ ...grpc.CallOption) (*api.AuthorizationDecision, error) {
	if i.denial != nil {
		return nil, i.denial
	}
	return &api.AuthorizationDecision{
		Issuer: api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY, Result: api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED,
		ActorId: r.GetActorId(), Scope: r.GetScope(), SessionId: r.SessionId, AcceptedOperationGrantId: r.AcceptedOperationGrantId,
		AudienceOwner: r.GetAudienceOwner(), Action: r.GetAction(), Resource: r.GetResource(),
		AuthorizationContextId: proto.String("authorization-stop"),
		PermissionVersion:      1, IssuedAt: timestamppb.New(time.Now().Add(-time.Second)), ExpiresAt: timestamppb.New(time.Now().Add(time.Minute)),
	}, nil
}

func (i *stopIdentity) IssueAcceptedOperationGrant(_ context.Context, r *api.AcceptedOperationGrantRequest, _ ...grpc.CallOption) (*api.AcceptedOperationGrant, error) {
	if i.denial != nil {
		return nil, i.denial
	}
	commit := r.GetOwnerCommitEvidence()
	i.grantedAction = append([]api.AuthorizationActionEnum(nil), r.GetAllowedActions()...)
	return &api.AcceptedOperationGrant{
		Id: "grant-stop-original", AcceptedOperationOwner: commit.GetOwner(), AcceptedOperationId: commit.GetOperationId(),
		AcceptedAction: commit.GetAcceptedAction(), ResourceId: commit.GetResourceId(), ActorId: commit.GetActorId(), Scope: commit.GetScope(),
		AllowedActions: append([]api.AuthorizationActionEnum(nil), r.GetAllowedActions()...),
	}, nil
}

// stopFabricClient answers one provider stop, start and release for the exact
// resource set of the Workspace under test. The confirmed outcomes are
// configurable, so a test can prove that no money and no data move before the
// provider confirmed its own effect.
type stopFabricClient struct {
	api.FabricCoordinationClient
	stopCalls, startCalls, releaseCalls int
	// stopConfirmed, startConfirmed and releaseConfirmed answer the provider's
	// own observation. A false value is an unanswered provider, never an
	// absence.
	stopConfirmed, startConfirmed, releaseConfirmed bool
	readCalls                                       int
	volumeID                                        string
	// workspaces maps each resource set to the Workspace that owns it, so a
	// readback always identifies the exact Workspace of the resource set.
	workspaces map[string]string
}

func (c *stopFabricClient) owner(resourceSetID string) (string, bool) {
	workspace, known := c.workspaces[resourceSetID]
	return workspace, known
}

func (c *stopFabricClient) ReadResources(_ context.Context, r *api.ResourceReadbackRequest, _ ...grpc.CallOption) (*api.ResourceReadback, error) {
	c.readCalls++
	workspace, known := c.owner(r.GetResourceSetId())
	if !known {
		return nil, status.Error(codes.NotFound, "different resources")
	}
	return &api.ResourceReadback{ResourceSetId: r.GetResourceSetId(), WorkspaceId: workspace, ResourceVersion: "version-current", Outcome: api.Observation_OBSERVATION_CONFIRMED, ObservedAt: timestamppb.Now(),
		ExecutionResources: &api.ResourceExecutionBinding{StorageVolumeId: c.volumeID, DataAttachmentId: "attachment-original"}}, nil
}

func (c *stopFabricClient) StopResources(_ context.Context, r *api.StopResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	c.stopCalls++
	workspace, known := c.owner(r.GetResourceSetId())
	if !known || r.GetWorkspaceId() != workspace {
		return nil, status.Error(codes.InvalidArgument, "different original resources")
	}
	if r.GetHotRetentionDeadlineAt() == nil {
		return nil, status.Error(codes.InvalidArgument, "the stop must name the retention deadline")
	}
	out := &api.Operation{OperationId: "fabric-stop-original", Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC, ResourceId: r.GetResourceSetId(), Status: api.OperationStatusEnum_OPERATION_STATUS_ENUM_RUNNING, Stage: api.OperationStageEnum_OPERATION_STAGE_ENUM_COMPUTE}
	if c.stopConfirmed {
		out.Status = api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED
		out.ObservationResult = api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum()
	}
	return out, nil
}

func (c *stopFabricClient) StartResources(_ context.Context, r *api.StartResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	c.startCalls++
	if _, known := c.owner(r.GetResourceSetId()); !known {
		return nil, status.Error(codes.InvalidArgument, "different original resources")
	}
	out := &api.Operation{OperationId: "fabric-start-original", Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC, ResourceId: r.GetResourceSetId(), Status: api.OperationStatusEnum_OPERATION_STATUS_ENUM_RUNNING, Stage: api.OperationStageEnum_OPERATION_STAGE_ENUM_PROVIDER_RESUME}
	if c.startConfirmed {
		out.Status = api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED
		out.ObservationResult = api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum()
	}
	return out, nil
}

func (c *stopFabricClient) ReleaseResources(_ context.Context, r *api.ReleaseResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	c.releaseCalls++
	if _, known := c.owner(r.GetResourceSetId()); !known {
		return nil, status.Error(codes.InvalidArgument, "different original resources")
	}
	out := &api.Operation{OperationId: "fabric-release-original", Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC, ResourceId: r.GetResourceSetId(), Status: api.OperationStatusEnum_OPERATION_STATUS_ENUM_RUNNING, Stage: api.OperationStageEnum_OPERATION_STAGE_ENUM_ASSET_CUSTODY}
	if c.releaseConfirmed {
		out.Status = api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED
		out.ObservationResult = api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum()
	}
	return out, nil
}

// stopGatewayClient records the one settlement refund of a stopped period.
type stopGatewayClient struct {
	api.GatewayCoordinationClient
	refunds []*api.WalletRefundCommand
	status  api.WalletOperationStatusEnum
}

func (g *stopGatewayClient) Refund(_ context.Context, r *api.WalletRefundCommand, _ ...grpc.CallOption) (*api.WalletOperation, error) {
	g.refunds = append(g.refunds, proto.Clone(r).(*api.WalletRefundCommand))
	out := api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED
	if g.status != 0 {
		out = g.status
	}
	workspace := r.GetWorkspaceId()
	return &api.WalletOperation{Id: "wallet-refund-stop", WorkspaceId: &workspace, Kind: api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND, AmountUsdMicros: r.GetAmountUsdMicros(), OriginalChargeOperationId: proto.String(r.GetOriginalWalletOperationId()), Status: out, CreatedAt: timestamppb.Now()}, nil
}

// stopLedgerClient records the one purge credential of a released volume.
type stopLedgerClient struct {
	api.LedgerCoordinationClient
	appends int
	receipt *api.Receipt
}

func (l *stopLedgerClient) AppendReceipt(_ context.Context, r *api.AppendReceiptRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	l.appends++
	receipt := proto.Clone(r.GetReceipt()).(*api.Receipt)
	receipt.Id = "receipt-purge-original"
	receipt.CreatedAt = timestamppb.Now()
	l.receipt = receipt
	return proto.Clone(receipt).(*api.Receipt), nil
}

func (l *stopLedgerClient) ReadReceiptByReference(_ context.Context, _ *api.GetReceiptByReferenceRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	if l.receipt == nil {
		return nil, status.Error(codes.NotFound, "no receipt")
	}
	return proto.Clone(l.receipt).(*api.Receipt), nil
}

// stopFixture is one paid, running Workspace with a confirmed paid period, a
// delivered launch and a confirmed resource set.
type stopFixture struct {
	service  *Service
	fabric   *stopFabricClient
	gateway  *stopGatewayClient
	ledger   *stopLedgerClient
	identity *stopIdentity
	db       *sql.DB
}

const (
	stopWorkspaceID   = "workspace-original"
	stopTenantID      = "tenant-original"
	stopActorID       = "actor-original"
	stopResourceSet   = "resource-set-original"
	stopChargeOpID    = "wallet-charge-original"
	stopChargeReceipt = "receipt-charge-original"
	stopPeriodStart   = "2026-11-01T00:00:00Z"
	stopDailyMicros   = 100000
	stopChargeMicros  = 30 * stopDailyMicros
)

// stopDatabase provisions the same isolated Workspace database the owner tests
// use, so the stop and the purge run against the owner's real schema.
func stopDatabase(t *testing.T) *sql.DB {
	t.Helper()
	ctx := t.Context()
	dsn := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	h, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{AdminDSN: dsn, Owner: "workspace", Database: "opl_workspace", SchemaOwnerRole: "opl_workspace_owner", WriterRole: "opl_workspace_writer", RuntimeRole: "opl_workspace_runtime"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close(context.Background()) })
	source, err := migrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Install(ctx, h.OwnerDSN, h.DatabaseName(), source); err != nil {
		t.Fatal(err)
	}
	db, err := h.Open(ctx, h.RuntimeDSN, h.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// stopQuoteAcceptance is the accepted paid order the Workspace was funded with:
// thirty prepaid days at one hundred thousand micro-USD per day.
func stopQuoteAcceptance(t *testing.T) *api.QuoteAcceptance {
	t.Helper()
	accepted := &api.QuoteAcceptance{
		Quote: &api.Quote{Id: "quote-original", Status: api.QuoteStatusEnum_QUOTE_STATUS_ENUM_ACCEPTED, Purpose: api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_DEPLOY,
			CapabilityVersionId: proto.String("capability-original"), ComputePlanId: "compute-original", StoragePlanId: "storage-original",
			PeriodMonths: 1, TotalUsdMicros: stopChargeMicros, PricePolicyVersionId: "price-policy-original",
			PeriodStart: timestamppb.New(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)), PeriodEnd: timestamppb.New(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))},
		ResourcePlan: &api.ResourcePlanSnapshot{ComputePlanId: "compute-original", StoragePlanId: "storage-original", Provider: "tencent", BillingMode: "PREPAID_MONTHLY", PrepaidMonths: 1},
		WorkspaceId:  stopWorkspaceID, ObligationId: "operation-original", AcceptanceId: "acceptance-original", SnapshotDigest: "sha256:original",
	}
	return accepted
}

// seedStoppedWorkspace commits one Workspace in the given state with its paid
// period, its delivered launch and its confirmed resource set.
func seedStoppedWorkspace(t *testing.T, db *sql.DB, state, suspendReason string) {
	t.Helper()
	ctx := t.Context()
	store, err := ownerstore.New(db, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	accepted := stopQuoteAcceptance(t)
	input, _ := json.Marshal(acceptedOrder{Quote: wire(accepted), AuthorizationContextID: "authorization-original", InputDigest: "sha256:original"})
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	op, err := store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: "operation-original", TenantID: stopTenantID, ActorID: stopActorID, Kind: "create_workspace", ResourceID: stopWorkspaceID, Stage: "succeeded", RequestID: "request-original", AcceptedInput: input})
	if err != nil {
		t.Fatal(err)
	}
	tenantOperation := ""
	if suspendReason == lifecycleReasonTenantSuspended {
		tenantOperation = "tenant-operation-original"
	}
	stoppedAt, deadline, deletedAt := any(nil), any(nil), any(nil)
	switch state {
	case "stopped_hot":
		stoppedAt, deadline = time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	case "deleted":
		deletedAt = time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.workspaces(id,tenant_id,name,status,compute_plan_id,storage_plan_id,active_operation_id,created_by,suspend_reason,suspended_by_tenant_operation_id,stopped_at,hot_retention_deadline_at,deleted_at,version) VALUES($1,$2,'Stoppable workspace',$3,'compute-original','storage-original',$4,$5,$6,$7,$8,$9,$10,1)`, stopWorkspaceID, stopTenantID, state, op.ID, stopActorID, suspendReason, tenantOperation, stoppedAt, deadline, deletedAt); err != nil {
		t.Fatal(err)
	}
	periodStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	snapshot := []byte(wire(accepted))
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.subscriptions(id,workspace_id,accepted_quote_id,accepted_quote_snapshot,billing_subject_ref,current_period_start,current_period_end,last_charge_wallet_operation_id,period_months,provenance,renewal_mode,current_price_policy_version_id,current_monthly_usd_micros,billing_anchor_day,version)
		VALUES('subscription-original',$1,'quote-original',$2,'subject-original',$3,$4,$5,1,'quoted','manual','price-policy-original',$6,1,1)`, stopWorkspaceID, snapshot, periodStart, periodEnd, stopChargeOpID, stopChargeMicros); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.subscription_periods(id,subscription_id,quote_id,accepted_quote_snapshot,period_start,period_end,billing_key,charge_wallet_operation_id,charge_receipt_id,provenance)
		VALUES('period-original','subscription-original','quote-original',$1,$2,$3,'billing:original',$4,$5,'quoted')`, snapshot, periodStart, periodEnd, stopChargeOpID, stopChargeReceipt); err != nil {
		t.Fatal(err)
	}
	result, _ := json.Marshal(orderResult{GrantID: "grant-original", ResourceSetID: stopResourceSet})
	if _, err = tx.ExecContext(ctx, `UPDATE workspace.operations SET status='succeeded',stage='succeeded',observation_result='confirmed',completed_at=now(),result=$2 WHERE id=$1`, op.ID, result); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// stopService builds one Workspace worker over the persisted rows.
func stopService(t *testing.T, db *sql.DB) *stopFixture {
	t.Helper()
	store, err := ownerstore.New(db, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	identity := &stopIdentity{}
	fabric := &stopFabricClient{stopConfirmed: true, startConfirmed: true, releaseConfirmed: true, volumeID: "volume-retained", workspaces: map[string]string{"resource-set-original": stopWorkspaceID}}
	gateway := &stopGatewayClient{}
	ledger := &stopLedgerClient{}
	service := &Service{Store: store, Identity: identity, Fabric: fabric, Gateway: gateway, Ledger: ledger}
	service.Auth = ownerservice.NewAuthorizer(owneridentity.Workspace, identity)
	return &stopFixture{service: service, fabric: fabric, gateway: gateway, ledger: ledger, identity: identity, db: db}
}

// stopCallContext is the Console BFF's session-scoped stop request.
func stopCallContext(tenant, idempotencyKey string) (*api.CallContext, context.Context) {
	session := "session-stop"
	call := &api.CallContext{
		ActorId: stopActorID, SessionId: &session, RequestId: "request-stop", IdempotencyKey: idempotencyKey,
		Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: tenant}}},
	}
	return call, ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
}

// TestStopWorkspaceRefusesAWorkspaceThatIsNotStoppable proves a Workspace whose
// own confirmed facts do not allow a stop never reaches the provider and never
// settles money.
func TestStopWorkspaceRefusesAWorkspaceThatIsNotStoppable(t *testing.T) {
	for _, tc := range []struct {
		name          string
		state         string
		suspendReason string
	}{
		{name: "tenant suspended", state: "active", suspendReason: lifecycleReasonTenantSuspended},
		{name: "suspended", state: "suspended", suspendReason: ""},
		{name: "already stopped", state: "stopped_hot", suspendReason: ""},
		{name: "already deleted", state: "deleted", suspendReason: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := stopDatabase(t)
			seedStoppedWorkspace(t, db, tc.state, tc.suspendReason)
			fixture := stopService(t, db)
			call, ctx := stopCallContext(stopTenantID, "stop-key-"+tc.name)
			_, err := fixture.service.StopWorkspace(ctx, &api.StopWorkspaceRpcRequest{Context: call, WorkspaceId: stopWorkspaceID})
			if status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("a non-stoppable workspace was not refused: %v", err)
			}
			if fixture.fabric.stopCalls != 0 {
				t.Fatal("a refused stop reached the provider")
			}
			if len(fixture.gateway.refunds) != 0 {
				t.Fatal("a refused stop settled money")
			}
		})
	}
}

// TestStopWorkspaceRefundsOnlyAfterTheConfirmedComputeAbsence proves the
// settlement is dispatched only after the provider confirmed that the compute
// is gone, and that an unanswered provider keeps the Workspace in its current
// state.
func TestStopWorkspaceRefundsOnlyAfterTheConfirmedComputeAbsence(t *testing.T) {
	db := stopDatabase(t)
	seedStoppedWorkspace(t, db, "active", "")
	fixture := stopService(t, db)
	fixture.fabric.stopConfirmed = false
	call, ctx := stopCallContext(stopTenantID, "stop-key-unconfirmed")
	operation, err := fixture.service.StopWorkspace(ctx, &api.StopWorkspaceRpcRequest{Context: call, WorkspaceId: stopWorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	if len(fixture.gateway.refunds) != 0 {
		t.Fatal("the settlement was dispatched before the provider confirmed the stop")
	}
	var state string
	if err = db.QueryRowContext(t.Context(), `SELECT status FROM workspace.workspaces WHERE id=$1`, stopWorkspaceID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "active" {
		t.Fatalf("an unconfirmed stop changed the Workspace state to %q", state)
	}
	if operation.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_STOP_WORKSPACE {
		t.Fatalf("the stop returned kind %v", operation.GetKind())
	}
	// The provider confirms on the next pass. The same operation settles then,
	// and the Workspace becomes hot-retained with its retention deadline.
	fixture.fabric.stopConfirmed = true
	if err = fixture.service.Resume(t.Context(), operation.GetOperationId()); err != nil {
		t.Fatal(err)
	}
	if len(fixture.gateway.refunds) != 1 {
		t.Fatalf("the confirmed stop settled %d times", len(fixture.gateway.refunds))
	}
	if err = db.QueryRowContext(t.Context(), `SELECT status,hot_retention_deadline_at FROM workspace.workspaces WHERE id=$1`, stopWorkspaceID).Scan(&state, new(sql.NullTime)); err != nil {
		t.Fatal(err)
	}
	if state != "stopped_hot" {
		t.Fatalf("the confirmed stop left the Workspace in %q", state)
	}
}

// TestStopSettlementNeverExceedsTheOriginalCharge proves the settlement of the
// unused whole days is computed by the platform policy, is bounded by the
// original charge and is issued against that same original charge, so it
// shares the original charge's cumulative refund cap.
func TestStopSettlementNeverExceedsTheOriginalCharge(t *testing.T) {
	db := stopDatabase(t)
	seedStoppedWorkspace(t, db, "active", "")
	fixture := stopService(t, db)
	// The stop happens ten days into the thirty day period, so twenty unused
	// whole days are refunded.
	fixture.service.accessNow = func() time.Time { return time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC) }
	call, ctx := stopCallContext(stopTenantID, "stop-key-settlement")
	if _, err := fixture.service.StopWorkspace(ctx, &api.StopWorkspaceRpcRequest{Context: call, WorkspaceId: stopWorkspaceID}); err != nil {
		t.Fatal(err)
	}
	if len(fixture.gateway.refunds) != 1 {
		t.Fatalf("the stop settled %d times", len(fixture.gateway.refunds))
	}
	refund := fixture.gateway.refunds[0]
	if refund.GetAmountUsdMicros() <= 0 || refund.GetAmountUsdMicros() > stopChargeMicros {
		t.Fatalf("the settlement %d does not stay within the original charge %d", refund.GetAmountUsdMicros(), stopChargeMicros)
	}
	usedDays, expectedRefund, err := contracts.PlatformWorkspaceStopSettlement(stopChargeMicros, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC), contracts.WorkspaceStopSettlementPeriodDays)
	if err != nil {
		t.Fatal(err)
	}
	if usedDays != 10 {
		t.Fatalf("the platform policy charged %d whole days", usedDays)
	}
	if refund.GetAmountUsdMicros() != expectedRefund {
		t.Fatalf("the settlement %d differs from the platform policy %d", refund.GetAmountUsdMicros(), expectedRefund)
	}
	if refund.GetOriginalWalletOperationId() != stopChargeOpID {
		t.Fatalf("the settlement was issued against %q", refund.GetOriginalWalletOperationId())
	}
	if refund.GetConfirmedStopSettlementReference() == "" {
		t.Fatal("the settlement carried no confirmed stop reference")
	}
	if refund.GetRefundPolicyVersionId() != contracts.WorkspaceStopSettlementPolicyVersion {
		t.Fatalf("the settlement carried policy %q", refund.GetRefundPolicyVersionId())
	}
}

// TestStopWorkspaceReplayConvergesOnOneOperation proves a repeated stop intent
// converges on the one accepted operation and settles the unused whole days
// exactly once.
func TestStopWorkspaceReplayConvergesOnOneOperation(t *testing.T) {
	db := stopDatabase(t)
	seedStoppedWorkspace(t, db, "active", "")
	fixture := stopService(t, db)
	call, ctx := stopCallContext(stopTenantID, "stop-key-first")
	first, err := fixture.service.StopWorkspace(ctx, &api.StopWorkspaceRpcRequest{Context: call, WorkspaceId: stopWorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	// The same intent under a new idempotency key is the same stop.
	secondCall, secondCtx := stopCallContext(stopTenantID, "stop-key-second")
	second, err := fixture.service.StopWorkspace(secondCtx, &api.StopWorkspaceRpcRequest{Context: secondCall, WorkspaceId: stopWorkspaceID})
	if err != nil {
		t.Fatal(err)
	}
	if first.GetOperationId() != second.GetOperationId() {
		t.Fatalf("the replay created a second operation %q", second.GetOperationId())
	}
	if len(fixture.gateway.refunds) != 1 {
		t.Fatalf("the replay settled the period %d times", len(fixture.gateway.refunds))
	}
	if fixture.fabric.stopCalls != 1 {
		t.Fatalf("the replay halted the compute %d times", fixture.fabric.stopCalls)
	}
}

// seedHotRetainedWorkspace commits one Workspace whose compute is stopped and
// whose volume is retained, with the stop obligation that created the window.
func seedHotRetainedWorkspace(t *testing.T, db *sql.DB, workspaceID string, deadline time.Time) {
	t.Helper()
	ctx := t.Context()
	store, err := ownerstore.New(db, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	accepted := stopQuoteAcceptance(t)
	input, _ := json.Marshal(acceptedOrder{Quote: wire(accepted), AuthorizationContextID: "authorization-original", InputDigest: "sha256:original"})
	resourceSet := "resource-set-" + workspaceID
	chargeOperation := "wallet-charge-" + workspaceID
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	op, err := store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: "launch-" + workspaceID, TenantID: stopTenantID, ActorID: stopActorID, Kind: "create_workspace", ResourceID: workspaceID, Stage: "succeeded", RequestID: "request-" + workspaceID, AcceptedInput: input})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := json.Marshal(orderResult{GrantID: "grant-" + workspaceID, ResourceSetID: resourceSet})
	if _, err = tx.ExecContext(ctx, `UPDATE workspace.operations SET status='succeeded',stage='succeeded',observation_result='confirmed',completed_at=now(),result=$2 WHERE id=$1`, op.ID, result); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.workspaces(id,tenant_id,name,status,compute_plan_id,storage_plan_id,active_operation_id,created_by,stopped_at,hot_retention_deadline_at,version) VALUES($1,$2,'Retained workspace','stopped_hot','compute-original','storage-original',$3,$4,$5,$6,1)`, workspaceID, stopTenantID, op.ID, stopActorID, deadline.Add(-7*24*time.Hour), deadline); err != nil {
		t.Fatal(err)
	}
	periodStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	snapshot := []byte(wire(accepted))
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.subscriptions(id,workspace_id,accepted_quote_id,accepted_quote_snapshot,billing_subject_ref,current_period_start,current_period_end,last_charge_wallet_operation_id,period_months,provenance,renewal_mode,current_price_policy_version_id,current_monthly_usd_micros,billing_anchor_day,version)
		VALUES('subscription-'||$1,$1,'quote-original',$2,'subject-original',$3,$4,$5,1,'quoted','manual','price-policy-original',$6,1,1)`, workspaceID, snapshot, periodStart, periodEnd, chargeOperation, stopChargeMicros); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workspace.subscription_periods(id,subscription_id,quote_id,accepted_quote_snapshot,period_start,period_end,billing_key,charge_wallet_operation_id,charge_receipt_id,provenance)
		VALUES('period-'||$1,'subscription-'||$1,'quote-original',$2,$3,$4,$5,$6,$7,'quoted')`, workspaceID, snapshot, periodStart, periodEnd, "billing:"+workspaceID, chargeOperation, stopChargeReceipt+"-"+workspaceID); err != nil {
		t.Fatal(err)
	}
	stopOrder, _ := json.Marshal(stopOrder{AuthorizationContextID: "authorization-stop", InputDigest: "sha256:stop", ResourceSetID: resourceSet, StopAt: deadline.Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano), HotRetentionDeadlineAt: deadline.Format(time.RFC3339Nano)})
	stopOp, err := store.CreateOperation(ctx, tx, ownerstore.OperationInput{ID: "stop-" + workspaceID, TenantID: stopTenantID, ActorID: stopActorID, Kind: stopKind, ResourceID: workspaceID, Stage: "compute", RequestID: "request-stop-" + workspaceID, AcceptedInput: stopOrder})
	if err != nil {
		t.Fatal(err)
	}
	stopResult, _ := json.Marshal(stopResult{GrantID: "grant-" + workspaceID})
	if _, err = tx.ExecContext(ctx, `UPDATE workspace.operations SET status='succeeded',stage='succeeded',observation_result='confirmed',completed_at=now(),result=$2 WHERE id=$1`, stopOp.ID, stopResult); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// TestHotRetentionSweepReleasesOnlyPastTheDeadline proves the retention sweep
// releases a retained volume only after its window ended, and leaves a
// Workspace whose window is still open untouched.
func TestHotRetentionSweepReleasesOnlyPastTheDeadline(t *testing.T) {
	db := stopDatabase(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	seedHotRetainedWorkspace(t, db, "workspace-past", now.Add(-time.Hour))
	seedHotRetainedWorkspace(t, db, "workspace-open", now.Add(24*time.Hour))
	fixture := stopService(t, db)
	fixture.fabric.workspaces["resource-set-workspace-past"] = "workspace-past"
	fixture.fabric.workspaces["resource-set-workspace-open"] = "workspace-open"
	fixture.service.accessNow = func() time.Time { return now }
	if err := fixture.service.sweepHotRetention(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if fixture.fabric.releaseCalls != 1 {
		t.Fatalf("the sweep released %d volumes", fixture.fabric.releaseCalls)
	}
	var past, open string
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM workspace.workspaces WHERE id='workspace-past'`).Scan(&past); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM workspace.workspaces WHERE id='workspace-open'`).Scan(&open); err != nil {
		t.Fatal(err)
	}
	if past != "purged" {
		t.Fatalf("the expired retention left the Workspace in %q", past)
	}
	if open != "stopped_hot" {
		t.Fatalf("the open retention released the volume and left %q", open)
	}
}

// TestUnknownReleaseKeepsTheRetainedVolume proves an unanswered release keeps
// the customer's data and never records a purge credential.
func TestUnknownReleaseKeepsTheRetainedVolume(t *testing.T) {
	db := stopDatabase(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	seedHotRetainedWorkspace(t, db, "workspace-unknown", now.Add(-time.Hour))
	fixture := stopService(t, db)
	fixture.fabric.workspaces["resource-set-workspace-unknown"] = "workspace-unknown"
	fixture.fabric.releaseConfirmed = false
	fixture.service.accessNow = func() time.Time { return now }
	if err := fixture.service.sweepHotRetention(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if fixture.ledger.appends != 0 {
		t.Fatal("an unconfirmed release recorded a purge credential")
	}
	var state string
	if err := db.QueryRowContext(t.Context(), `SELECT status FROM workspace.workspaces WHERE id='workspace-unknown'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "stopped_hot" {
		t.Fatalf("an unconfirmed release left the Workspace in %q", state)
	}
}

// TestPurgeCredentialIsWrittenOnlyAfterAConfirmedReleaseAndIsIdempotent proves
// the purge credential records the confirmed release of the exact retained
// volume, and that a repeated sweep neither releases the volume twice nor
// records a second credential.
func TestPurgeCredentialIsWrittenOnlyAfterAConfirmedReleaseAndIsIdempotent(t *testing.T) {
	db := stopDatabase(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	seedHotRetainedWorkspace(t, db, "workspace-purged", now.Add(-time.Hour))
	fixture := stopService(t, db)
	fixture.fabric.workspaces["resource-set-workspace-purged"] = "workspace-purged"
	fixture.service.accessNow = func() time.Time { return now }
	if err := fixture.service.sweepHotRetention(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if fixture.fabric.releaseCalls != 1 {
		t.Fatalf("the sweep released %d volumes", fixture.fabric.releaseCalls)
	}
	if fixture.ledger.appends != 1 {
		t.Fatalf("the sweep recorded %d purge credentials", fixture.ledger.appends)
	}
	credential := fixture.ledger.receipt
	if credential == nil {
		t.Fatal("the purge credential was not recorded")
	}
	summary := purgeCredentialSummary{}
	if err := json.Unmarshal([]byte(credential.GetEvidenceSummary()), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.WorkspaceID != "workspace-purged" || summary.ReleasedVolumeID != "volume-retained" || summary.ReleaseOutcome != "confirmed" {
		t.Fatalf("the purge credential names %+v", summary)
	}
	var state, credentialID string
	if err := db.QueryRowContext(t.Context(), `SELECT status,purge_credential_id FROM workspace.workspaces WHERE id='workspace-purged'`).Scan(&state, &credentialID); err != nil {
		t.Fatal(err)
	}
	if state != "purged" || credentialID != credential.GetId() {
		t.Fatalf("the purged Workspace records %q with credential %q", state, credentialID)
	}
	// A repeated sweep finds the Workspace already purged and does nothing.
	if err := fixture.service.sweepHotRetention(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if fixture.fabric.releaseCalls != 1 {
		t.Fatalf("the repeated sweep released %d volumes", fixture.fabric.releaseCalls)
	}
	if fixture.ledger.appends != 1 {
		t.Fatalf("the repeated sweep recorded %d purge credentials", fixture.ledger.appends)
	}
}

// TestReviveAdmissionOfAHotRetainedWorkspaceFollowsItsRetentionWindow proves a
// hot-retained Workspace is revivable inside its retention window and refused
// once the window ended.
func TestReviveAdmissionOfAHotRetainedWorkspaceFollowsItsRetentionWindow(t *testing.T) {
	if !paidPrepaidBillingModes["PREPAID_DEPOSIT_DAILY"] {
		t.Fatal("the contract does not declare the daily deposit money mode")
	}
	db := stopDatabase(t)
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	seedHotRetainedWorkspace(t, db, stopWorkspaceID, now.Add(24*time.Hour))
	fixture := stopService(t, db)
	fixture.fabric.workspaces["resource-set-"+stopWorkspaceID] = stopWorkspaceID
	fixture.service.accessNow = func() time.Time { return now }
	st, err := fixture.service.readWorkspaceStanding(t.Context(), stopWorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != "stopped_hot" {
		t.Fatalf("the fixture Workspace is in %q", st.Status)
	}
	// The admission rule accepts a hot-retained Workspace inside its window.
	state, err := fixture.service.requireRevivableWorkspace(t.Context(), stopTenantID, stopWorkspaceID, stopQuoteAcceptance(t).GetQuote())
	if err != nil {
		t.Fatalf("a hot-retained workspace was not revivable: %v", err)
	}
	if !state.HotRetained {
		t.Fatal("the hot-retained Workspace was not recognized")
	}
	// The same rule refuses it once the window ended.
	fixture.service.accessNow = func() time.Time { return now.Add(48 * time.Hour) }
	if _, err = fixture.service.requireRevivableWorkspace(t.Context(), stopTenantID, stopWorkspaceID, stopQuoteAcceptance(t).GetQuote()); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("an expired retention was not refused: %v", err)
	}
}

// hotRetainedFabricClient answers the provider start of a hot-retained
// Workspace. It reattaches the same retained volume, so it never renews and
// never resumes a different resource set.
type hotRetainedFabricClient struct {
	revivalFabricClient
	startCalls    int
	startCommands []*api.StartResourcesCommand
}

func (f *hotRetainedFabricClient) StartResources(_ context.Context, r *api.StartResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	f.startCalls++
	f.startCommands = append(f.startCommands, r)
	return &api.Operation{
		OperationId:       "fabric-start-1",
		ResourceId:        r.GetResourceSetId(),
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESUME,
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
	}, nil
}

// TestReviveOfAHotRetainedWorkspaceReattachesTheSameVolume proves a Workspace
// whose compute is stopped and whose volume is retained is revived by
// reattaching that same volume, not by renewing or resuming a resource set.
func TestReviveOfAHotRetainedWorkspaceReattachesTheSameVolume(t *testing.T) {
	db := runtimeDatabase(t)
	now := time.Now().UTC().Truncate(time.Second)
	fixture := renewalWorkspace(t, db, now.AddDate(0, -1, -2), now.Add(-48*time.Hour))
	fabric := &hotRetainedFabricClient{revivalFabricClient: revivalFabricClient{renewalFabricClient: *fixture.fabric}}
	gateway := &revivalGatewayClient{renewalWalletAuthority: *fixture.wallet, keyState: api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE, lifecycle: 2}
	fixture.service.Fabric = fabric
	fixture.service.Gateway = gateway
	fixture.service.accessNow = func() time.Time { return now }

	// The Workspace's compute is stopped and its volume is retained until the
	// retention deadline.
	if _, err := db.ExecContext(fixture.ctx, `UPDATE workspace.workspaces SET status='stopped_hot', stopped_at=$1, hot_retention_deadline_at=$2 WHERE id='workspace-original'`, now.Add(-24*time.Hour), now.Add(6*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	offer := renewalOffer()
	offer.Quote.Id = "quote-revive-hot"
	offer.Quote.Purpose = api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_REVIVE
	offer.Quote.ExpiresAt = timestamppb.New(now.Add(time.Hour))
	fixture.catalog.offer = offer
	fixture.call.IdempotencyKey = "idem-revive-hot-1"

	op, err := fixture.service.ReviveWorkspace(fixture.ctx, &api.ReviveWorkspaceRpcRequest{
		Context: fixture.call, WorkspaceId: "workspace-original", Body: &api.ApplyQuoteRequest{QuoteId: "quote-revive-hot"},
	})
	if err != nil {
		t.Fatalf("ReviveWorkspace of a hot-retained workspace: %v", err)
	}
	if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("the revival of a hot-retained workspace did not succeed: %+v", op)
	}
	if fabric.startCalls != 1 {
		t.Fatalf("the revival reattached the volume %d times", fabric.startCalls)
	}
	if fabric.renewCalls != 0 || fabric.resumeCalls != 0 {
		t.Fatalf("the revival renewed %d and resumed %d resource sets instead of reattaching the retained volume", fabric.renewCalls, fabric.resumeCalls)
	}
	if len(fabric.startCommands) != 1 || fabric.startCommands[0].GetResourceSetId() != "resource-set-original" {
		t.Fatalf("the revival reattached %v", fabric.startCommands)
	}
	if fabric.startCommands[0].GetConfirmedChargeReceiptId() == "" {
		t.Fatal("the revival reattached the volume without the confirmed charge receipt of the new paid period")
	}
	var status string
	if err := db.QueryRowContext(fixture.ctx, `SELECT status FROM workspace.workspaces WHERE id='workspace-original'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		t.Fatalf("the revived workspace is in %q", status)
	}
	var deadline sql.NullTime
	if err := db.QueryRowContext(fixture.ctx, `SELECT hot_retention_deadline_at FROM workspace.workspaces WHERE id='workspace-original'`).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	if deadline.Valid {
		t.Fatal("the revived workspace still claims a hot-retention window")
	}
}

// TestDeletingAStoppedWorkspaceSettlesNothingASecondTime proves the deletion of
// a stopped Workspace does not refund the paid period a second time: the stop
// already settled the unused whole days against the same original charge, and a
// second refund would exceed that charge's cumulative cap.
func TestDeletingAStoppedWorkspaceSettlesNothingASecondTime(t *testing.T) {
	db := runtimeDatabase(t)
	service, call, ctx, _, _ := deletionWorkspace(t, db)
	if _, err := db.ExecContext(ctx, `UPDATE workspace.workspaces SET status='stopped_hot', stopped_at=now(), hot_retention_deadline_at=now()+interval '7 days' WHERE id='workspace-original'`); err != nil {
		t.Fatal(err)
	}
	call.IdempotencyKey = "idempotency-deletion-stopped"
	created, err := service.DeleteWorkspace(ctx, &api.DeleteWorkspaceRpcRequest{Context: call, WorkspaceId: "workspace-original", Body: &api.DeleteWorkspaceRequest{ConfirmationName: "Original workspace", AcknowledgeDataDestruction: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err = service.Resume(ctx, created.GetOperationId()); err != nil {
		t.Fatal(err)
	}
	if refunds := service.Gateway.(*deletionGatewayClient).refunds; refunds != 0 {
		t.Fatalf("the deletion of a stopped workspace refunded %d times", refunds)
	}
	var status string
	if err = db.QueryRowContext(ctx, `SELECT status FROM workspace.workspaces WHERE id='workspace-original'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "deleted" {
		t.Fatalf("the stopped workspace was not deleted: %q", status)
	}
	readback, err := service.GetWorkspaceDeletion(ctx, &api.GetWorkspaceDeletionRpcRequest{Context: call, WorkspaceId: "workspace-original"})
	if err != nil {
		t.Fatal(err)
	}
	if readback.GetRefundStatus() != api.WorkspaceDeletionRefundStatusEnum_WORKSPACE_DELETION_REFUND_STATUS_ENUM_NOT_APPLICABLE {
		t.Fatalf("the deletion of a stopped workspace reported refund status %v", readback.GetRefundStatus())
	}
}
