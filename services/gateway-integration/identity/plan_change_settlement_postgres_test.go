package identity_test

import (
	"context"
	"database/sql"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/gateway-integration/migrations"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

type stubWorkspaceCommitMap struct {
	commits map[string]*api.OwnerCommitEvidence
}

func (m *stubWorkspaceCommitMap) ReadOwnerCommit(_ context.Context, r *api.ReadOwnerCommitRequest, _ ...grpc.CallOption) (*api.OwnerCommitEvidence, error) {
	if ev, ok := m.commits[r.GetOperationId()]; ok && r.GetResourceId() == ev.GetResourceId() {
		return proto.Clone(ev).(*api.OwnerCommitEvidence), nil
	}
	return nil, status.Error(codes.NotFound, "workspace commit not found")
}

type stubWorkspacePlanChangeClient struct {
	api.WorkspacePlanChangeReadbackClient
	planChanges map[string]*api.PlanChange
	obligations map[string]*api.NextPeriodObligation
	failures    map[string]*api.PlanChangeEvidence
}

func (c *stubWorkspacePlanChangeClient) ReadPlanChange(_ context.Context, r *api.ReadPlanChangeRequest, _ ...grpc.CallOption) (*api.PlanChange, error) {
	if pc, ok := c.planChanges[r.GetPlanChangeId()]; ok && pc.GetWorkspaceId() == r.GetWorkspaceId() {
		return proto.Clone(pc).(*api.PlanChange), nil
	}
	return nil, status.Error(codes.NotFound, "plan change not found")
}

func (c *stubWorkspacePlanChangeClient) ReadNextPeriodObligation(_ context.Context, r *api.ReadNextPeriodObligationRequest, _ ...grpc.CallOption) (*api.NextPeriodObligation, error) {
	if obl, ok := c.obligations[r.GetObligationId()]; ok && obl.GetSubscriptionId() == r.GetSubscriptionId() {
		return proto.Clone(obl).(*api.NextPeriodObligation), nil
	}
	return nil, status.Error(codes.NotFound, "next period obligation not found")
}

func (c *stubWorkspacePlanChangeClient) ReadPlanChangeFailure(_ context.Context, r *api.ReadPlanChangeFailureRequest, _ ...grpc.CallOption) (*api.PlanChangeEvidence, error) {
	key := r.GetPlanChangeId() + ":" + r.GetFailureReceiptId()
	if ev, ok := c.failures[key]; ok && ev.GetWorkspaceId() == r.GetWorkspaceId() {
		return proto.Clone(ev).(*api.PlanChangeEvidence), nil
	}
	return nil, status.Error(codes.NotFound, "plan change failure not found")
}

func planChangeSettlementSystem(t *testing.T, stub *gatewayWalletStub) (*identity.Service, *sql.DB, string, api.GatewayPlanChangeSettlementClient, api.GatewayCoordinationClient, api.GatewayPlanChangeSettlementClient, *stubWorkspaceCommitMap, *stubWorkspacePlanChangeClient) {
	t.Helper()
	ctx := t.Context()
	admin := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)

	tenant, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{AdminDSN: admin, Owner: "tenant", Database: "opl_tenant", SchemaOwnerRole: "opl_tenant_owner", WriterRole: "opl_tenant_writer", RuntimeRole: "opl_tenant_runtime"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tenant.Close(context.Background()) })
	tenantSource, err := migrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err = tenant.Install(ctx, tenant.OwnerDSN, tenant.DatabaseName(), tenantSource); err != nil {
		t.Fatal(err)
	}
	tenantDB, err := tenant.Open(ctx, tenant.RuntimeDSN, tenant.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tenantDB.Close() })

	if _, err = tenantDB.ExecContext(ctx, `INSERT INTO tenant.tenants(id,name)VALUES('tenant-coord','Coord')`); err != nil {
		t.Fatal(err)
	}
	if _, err = tenantDB.ExecContext(ctx, `INSERT INTO tenant.tenant_members(id,tenant_id,actor_id,role)VALUES('member-coord','tenant-coord','101','admin')`); err != nil {
		t.Fatal(err)
	}

	gateway, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{AdminDSN: admin, Owner: "gateway", Database: "opl_gateway", SchemaOwnerRole: "opl_gateway_owner", WriterRole: "opl_gateway_writer", RuntimeRole: "opl_gateway_runtime"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gateway.Close(context.Background()) })
	gatewaySource, err := gatewaymigrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err = gateway.Install(ctx, gateway.OwnerDSN, gateway.DatabaseName(), gatewaySource); err != nil {
		t.Fatal(err)
	}
	gatewayDB, err := gateway.Open(ctx, gateway.RuntimeDSN, gateway.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gatewayDB.Close() })

	sub2api := httptest.NewServer(stub.handler())
	t.Cleanup(sub2api.Close)
	g, err := identity.NewGatewayWithDirectory(sub2api.URL, &identity.GatewayDirectory{Email: "admin@example.test", Password: "password"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := identity.New(tenantDB, g, []byte(strings.Repeat("s", 32)), []string{"101"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	store, err := identity.NewGatewayStore(gatewayDB)
	if err != nil {
		t.Fatal(err)
	}
	s.GatewayStore = store
	commits := &stubWorkspaceCommitMap{commits: map[string]*api.OwnerCommitEvidence{}}
	pcStub := &stubWorkspacePlanChangeClient{
		planChanges: map[string]*api.PlanChange{},
		obligations: map[string]*api.NextPeriodObligation{},
		failures:    map[string]*api.PlanChangeEvidence{},
	}
	s.WorkspaceCommit = commits
	s.WorkspacePlanChange = pcStub

	const consoleToken = "isolated-pc-console-bff-token-0001"
	const workspaceToken = "isolated-pc-workspace-token-00001"
	config := ownerservice.Config{Owner: owneridentity.Tenant, TLS: owneridentity.TLSConfig{AllowInsecureLocal: true},
		Peers: map[owneridentity.Service]string{owneridentity.ConsoleBFF: consoleToken, owneridentity.Workspace.Service(): workspaceToken}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server, err := ownerservice.NewServer(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Register(server); err != nil {
		t.Fatal(err)
	}
	go server.ServeOn(listener)
	t.Cleanup(server.Stop)

	consoleConn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(owneridentity.OutboundInterceptor(owneridentity.ConsoleBFF, consoleToken)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { consoleConn.Close() })
	workspaceConn, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(owneridentity.OutboundInterceptor(owneridentity.Workspace.Service(), workspaceToken)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { workspaceConn.Close() })

	var header metadata.MD
	if _, err = api.NewTenantProductServiceClient(consoleConn).GetLoginContext(ctx, &api.GetLoginContextRpcRequest{}, grpc.Header(&header)); err != nil {
		t.Fatal(err)
	}
	challenge := header.Get(owneridentity.SessionCookieHeader)[0]
	if _, err := api.NewTenantProductServiceClient(consoleConn).Login(ctx, &api.LoginRpcRequest{Context: &api.CallContext{SessionId: &challenge}, Body: &api.LoginRequest{Username: "admin@example.test", Password: "password"}}, grpc.Header(&header)); err != nil {
		t.Fatal(err)
	}
	cookie := header.Get(owneridentity.SessionCookieHeader)[0]

	consoleCoord := api.NewGatewayCoordinationClient(consoleConn)
	if _, err := consoleCoord.BindWallet(ctx, &api.WalletBindingCommand{Context: platformCaller("bind", cookie), TargetTenantId: "tenant-coord", BillingSub2ApiUserId: "77", AuthorizationReceiptId: "auth-receipt-1"}); err != nil {
		t.Fatalf("bind wallet: %v", err)
	}
	return s, tenantDB, cookie, api.NewGatewayPlanChangeSettlementClient(consoleConn), api.NewGatewayCoordinationClient(workspaceConn), api.NewGatewayPlanChangeSettlementClient(workspaceConn), commits, pcStub
}

func seedPlanChangeAuthContextAndGrant(t *testing.T, tenantDB *sql.DB, commits *stubWorkspaceCommitMap, cookie, grantID, ctxID, opID, resourceID, workspaceID string, acceptedAction api.AuthorizationActionEnum, allowed []string) {
	t.Helper()
	issued := time.Now().Add(-time.Minute).UTC()
	expires := time.Now().Add(time.Hour).UTC()
	actionStr := strings.TrimPrefix(acceptedAction.String(), "AUTHORIZATION_ACTION_ENUM_")
	if _, err := tenantDB.ExecContext(t.Context(), `
		INSERT INTO tenant.authorization_contexts(id,scope_type,tenant_id,actor_id,session_id,permission_version,audience_owner,action,resource_kind,resource_id,issuer,issued_at,expires_at)
		VALUES($1,'tenant','tenant-coord','101',$2,1,'workspace',$3,'workspace',$4,'cloud_identity',$5,$6)`,
		ctxID, owneridentity.SessionReference(cookie), actionStr, workspaceID, issued, expires); err != nil {
		t.Fatal(err)
	}
	if _, err := tenantDB.ExecContext(t.Context(), `
		INSERT INTO tenant.accepted_operation_grants(id,scope_type,tenant_id,actor_id,accepted_operation_owner,accepted_operation_id,accepted_action,resource_id,accepted_permission_version,allowed_actions,issued_at,mode)
		VALUES($1,'tenant','tenant-coord','101','workspace',$2,$3,$4,1,$5,$6,'continue_original')`,
		grantID, opID, actionStr, resourceID, allowed, issued); err != nil {
		t.Fatal(err)
	}
	commits.commits[opID] = &api.OwnerCommitEvidence{
		Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: opID, ResourceId: resourceID,
		AuthorizationContextId: ctxID, ActorId: "101", Scope: tenantScope("tenant-coord"),
		AcceptedAction: acceptedAction, AcceptedAt: timestamppb.New(issued.Add(time.Second)),
		AcceptedInputDigest: "sha256:" + strings.Repeat("a", 64), CommittedVersion: 1,
		AuthorizationResource: workspaceResource(workspaceID),
		ContinuationResources: []*api.AuthorizationResource{workspaceResource(workspaceID)},
	}
}

func TestGatewayPlanChangeDebitSupplementAndDeletionRefundPostgres(t *testing.T) {
	stub := &gatewayWalletStub{}
	s, tenantDB, cookie, consoleSettlement, _, settlement, commits, pcStub := planChangeSettlementSystem(t, stub)
	seedPlanChangeAuthContextAndGrant(t, tenantDB, commits, cookie, "grant-resize", "ctx-resize", "op-resize-1", "pc-up-1", "ws-pc-1",
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE,
		[]string{"CHARGEPLANCHANGESUPPLEMENT", "REFUNDPLANCHANGECOMPENSATION", "READWALLETACTION"})
	seedPlanChangeAuthContextAndGrant(t, tenantDB, commits, cookie, "grant-delete", "ctx-delete", "op-delete-1", "ws-pc-1", "ws-pc-1",
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEWORKSPACE,
		[]string{"REFUNDSUPPLEMENTONDELETION", "REFUNDCONFIRMEDDELETION", "READWALLETACTION"})

	// Window: 1000ms .. 4000ms (3000ms total), quoteAt = 2000ms (2000ms remaining).
	// Delta = 10_000_000 (30 -> 40 USD): ceil(10_000_000 * 2000 / 3000) = 6_666_667 micros.
	periodStart := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	quoteAt := periodStart.Add(10 * 24 * time.Hour)
	periodEnd := periodStart.Add(30 * 24 * time.Hour)
	deleteAt := periodStart.Add(17 * 24 * time.Hour) // 13 days remaining in [quoteAt, periodEnd] of 20 days.
	// Expected supplement: ceil(10_000_000 * 20 / 30) = 6_666_667.
	const expectedSupplement = int64(6_666_667)
	// Expected deletion floor refund: floor(6_666_667 * 13 / 20) = floor(86_666_671 / 20) = 4_333_333.
	const expectedDeletionRefund = int64(4_333_333)
	const snapshotDigest = "sha256:" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	pcStub.planChanges["pc-up-1"] = &api.PlanChange{
		Id: "pc-up-1", WorkspaceId: "ws-pc-1",
		Kind: api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UPGRADE_IMMEDIATE, Status: api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_AWAITING_PAYMENT,
		SourcePeriodId: "period-1", SourceSubscriptionVersion: 2,
		SourceMonthlyUsdMicros: 30_000_000, TargetMonthlyUsdMicros: 40_000_000,
		ChargeUsdMicros: expectedSupplement,
		QuoteAt: timestamppb.New(quoteAt), PeriodStart: timestamppb.New(periodStart), PeriodEnd: timestamppb.New(periodEnd),
		QuoteAtMilliseconds: quoteAt.UnixMilli(), PeriodStartMilliseconds: periodStart.UnixMilli(), PeriodEndMilliseconds: periodEnd.UnixMilli(),
		SourceFinancialSnapshotDigest: snapshotDigest,
	}

	cmd := &api.PlanChangeSupplementChargeCommand{
		Context:                       grantedCaller("pc-sup-1", "grant-resize"),
		WorkspaceId:                   "ws-pc-1",
		PlanChangeId:                  "pc-up-1",
		SubscriptionPeriodId:          "period-1",
		QuoteAcceptanceId:             "qa-pc-1",
		OriginalChargeIdentity:        "charge:pc-up-1",
		AmountUsdMicros:               expectedSupplement,
		CoverageStart:                 timestamppb.New(quoteAt),
		CoverageEnd:                   timestamppb.New(periodEnd),
		PolicyVersion:                 "workspace-plan-change-v1",
		SourceSubscriptionVersion:     2,
		CoverageStartMilliseconds:     quoteAt.UnixMilli(),
		CoverageEndMilliseconds:       periodEnd.UnixMilli(),
		SourceFinancialSnapshotDigest: snapshotDigest,
	}

	// Zero amount must be rejected without touching Sub2API.
	zeroCmd := proto.Clone(cmd).(*api.PlanChangeSupplementChargeCommand)
	zeroCmd.AmountUsdMicros = 0
	if _, err := settlement.DebitSupplement(t.Context(), zeroCmd); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("DebitSupplement(0) code = %v (%v), want InvalidArgument", status.Code(err), err)
	}
	if stub.adjustments != 0 {
		t.Fatalf("DebitSupplement(0) called Sub2API adjustments=%d", stub.adjustments)
	}

	// Tampered amount must fail D17 formula recomputation.
	badAmtCmd := proto.Clone(cmd).(*api.PlanChangeSupplementChargeCommand)
	badAmtCmd.AmountUsdMicros = expectedSupplement - 1
	if _, err := settlement.DebitSupplement(t.Context(), badAmtCmd); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("DebitSupplement(tampered) code = %v (%v), want FailedPrecondition", status.Code(err), err)
	}

	// Unwired WorkspacePlanChange must fail closed with Unavailable.
	origWPC := s.WorkspacePlanChange
	s.WorkspacePlanChange = nil
	if _, err := settlement.DebitSupplement(t.Context(), cmd); status.Code(err) != codes.Unavailable {
		t.Fatalf("DebitSupplement(unwired) code = %v (%v), want Unavailable", status.Code(err), err)
	}
	s.WorkspacePlanChange = origWPC

	// Non-Workspace peer must be rejected.
	if _, err := consoleSettlement.DebitSupplement(t.Context(), cmd); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("DebitSupplement(non-workspace peer) code = %v, want PermissionDenied", status.Code(err))
	}

	// Happy path.
	op, err := settlement.DebitSupplement(t.Context(), cmd)
	if err != nil {
		t.Fatalf("DebitSupplement: %v", err)
	}
	if op.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
		op.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE ||
		op.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_UPGRADE_SUPPLEMENT ||
		op.GetPlanChangeId() != "pc-up-1" ||
		op.GetAmountUsdMicros() != expectedSupplement ||
		op.GetCoverageStartMilliseconds() != quoteAt.UnixMilli() ||
		op.GetCoverageEndMilliseconds() != periodEnd.UnixMilli() ||
		op.GetReceiptId() == "" || op.GetExternalReference() == "" {
		t.Fatalf("unexpected supplement wallet operation: %+v", op)
	}

	// Idempotent replay hits existing row and does not dispatch a second Sub2API POST.
	replay, err := settlement.DebitSupplement(t.Context(), cmd)
	if err != nil {
		t.Fatalf("DebitSupplement replay: %v", err)
	}
	if replay.GetId() != op.GetId() || stub.adjustments != 1 {
		t.Fatalf("supplement charge not idempotent: id=%s/%s adjustments=%d", op.GetId(), replay.GetId(), stub.adjustments)
	}

	// Suspend tenant (closeout): new supplement charge must be denied while deletion supplement refund stays allowed.
	pcStub.planChanges["pc-up-1"].Status = api.PlanChangeStatusEnum_PLAN_CHANGE_STATUS_ENUM_APPLIED
	pcStub.planChanges["pc-up-1"].ChargeOperationId = proto.String(op.GetId())
	if _, err := tenantDB.ExecContext(t.Context(), `UPDATE tenant.tenants SET status='suspended' WHERE id='tenant-coord'`); err != nil {
		t.Fatal(err)
	}
	cmd2 := proto.Clone(cmd).(*api.PlanChangeSupplementChargeCommand)
	cmd2.Context = grantedCaller("pc-sup-2", "grant-resize")
	if _, err := settlement.DebitSupplement(t.Context(), cmd2); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("DebitSupplement during closeout code = %v, want PermissionDenied", status.Code(err))
	}

	// Deletion supplement refund: rounded floor formula & over-cap enforcement.
	delEv := &api.SupplementalRefundEvidence{
		SchemaVersion:                1,
		Purpose:                      api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_SUPPLEMENT_DELETE_UNUSED,
		WorkspaceId:                  "ws-pc-1",
		PlanChangeId:                 "pc-up-1",
		OriginalChargeOperationId:    op.GetId(),
		OriginalChargeReceiptId:      op.GetReceiptId(),
		OriginalConfirmedUsdMicros:   expectedSupplement,
		RequestedRefundUsdMicros:     expectedDeletionRefund,
		PolicyVersion:                api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
		CoverageStart:                timestamppb.New(quoteAt),
		CoverageEnd:                  timestamppb.New(periodEnd),
		DeleteConfirmedAt:            timestamppb.New(deleteAt),
		DeletionReceiptId:            proto.String("rcpt-del-1"),
		CoverageStartMilliseconds:    quoteAt.UnixMilli(),
		CoverageEndMilliseconds:      periodEnd.UnixMilli(),
		DeleteConfirmedAtMilliseconds: proto.Int64(deleteAt.UnixMilli()),
	}
	wrongFloor := proto.Clone(delEv).(*api.SupplementalRefundEvidence)
	wrongFloor.RequestedRefundUsdMicros = expectedDeletionRefund + 1
	if _, err := settlement.RefundSupplementOnDeletion(t.Context(), &api.SupplementDeletionRefundCommand{
		Context: grantedCaller("pc-delref-bad", "grant-delete"), Evidence: wrongFloor,
		OriginalExternalPaymentReference: op.GetExternalReference(), RefundIdentity: "refund-del-bad",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("RefundSupplementOnDeletion(ceil) code = %v, want FailedPrecondition", status.Code(err))
	}

	delRefund, err := settlement.RefundSupplementOnDeletion(t.Context(), &api.SupplementDeletionRefundCommand{
		Context: grantedCaller("pc-delref-1", "grant-delete"), Evidence: delEv,
		OriginalExternalPaymentReference: op.GetExternalReference(), RefundIdentity: "refund-del-1",
	})
	if err != nil {
		t.Fatalf("RefundSupplementOnDeletion during closeout: %v", err)
	}
	if delRefund.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
		delRefund.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND ||
		delRefund.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SUPPLEMENT_DELETE_UNUSED ||
		delRefund.GetOriginalChargeOperationId() != op.GetId() ||
		delRefund.GetAmountUsdMicros() != expectedDeletionRefund {
		t.Fatalf("unexpected deletion supplement refund: %+v", delRefund)
	}

	// Second failure refund exceeding remaining confirmed supplement (6_666_667 - 4_333_333) must fail FOR UPDATE cap.
	pcStub.failures["pc-up-1:fail-rcpt-1"] = &api.PlanChangeEvidence{
		SchemaVersion: 1, PlanChangeId: "pc-up-1", WorkspaceId: "ws-pc-1",
		Outcome: api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED,
		DeliveryOutcome: api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_FAILED,
		ResourceOutcome: api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_IRREVERSIBLE_RESIDUAL,
		ChargeOperationId: proto.String(op.GetId()), ChargeUsdMicros: expectedSupplement,
		FailureReceiptId: proto.String("fail-rcpt-1"),
	}
	if _, err := settlement.RefundFailure(t.Context(), &api.PlanChangeFailureRefundCommand{
		Context: grantedCaller("pc-failref-over", "grant-resize"),
		Evidence: &api.SupplementalRefundEvidence{
			SchemaVersion: 1, Purpose: api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_UPGRADE_FAILURE_FULL,
			WorkspaceId: "ws-pc-1", PlanChangeId: "pc-up-1",
			OriginalChargeOperationId: op.GetId(), OriginalChargeReceiptId: op.GetReceiptId(),
			OriginalConfirmedUsdMicros: expectedSupplement, RequestedRefundUsdMicros: expectedSupplement,
			PolicyVersion:     api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
			FailureReceiptId:  proto.String("fail-rcpt-1"),
			FenceReceiptId:    proto.String("fence-rcpt-1"),
		},
		OriginalExternalPaymentReference: op.GetExternalReference(),
		RefundIdentity:                   "refund-fail-over",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("over-refund exceeding original confirmed amount succeeded or returned %v, want FailedPrecondition", status.Code(err))
	}
}

func TestGatewayPlanChangeDebitScheduledPeriodAndFailureRefundPostgres(t *testing.T) {
	stub := &gatewayWalletStub{}
	_, tenantDB, cookie, _, _, settlement, commits, pcStub := planChangeSettlementSystem(t, stub)
	seedPlanChangeAuthContextAndGrant(t, tenantDB, commits, cookie, "grant-sched", "ctx-sched", "op-sched-1", "pc-down-1", "ws-pc-2",
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE,
		[]string{"DEBITSCHEDULEDPERIOD", "REFUNDPLANCHANGECOMPENSATION", "READWALLETACTION"})

	pStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	pEnd := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pcStub.obligations["obl-1"] = &api.NextPeriodObligation{
		Id: "obl-1", WorkspaceId: "ws-pc-2", SubscriptionId: "sub-2",
		PeriodStart: timestamppb.New(pStart), PeriodEnd: timestamppb.New(pEnd),
		PlanChangeId: proto.String("pc-down-1"),
		AcceptedTargetPricePolicyVersionId: "ppv-target-1", AmountUsdMicros: 12_000_000,
		AcceptedQuoteId: "quote-target-1", Status: api.PeriodObligationStatus_PERIOD_OBLIGATION_STATUS_AWAITING_PAYMENT,
		RenewalConsentId: proto.String("rconsent-1"), Outcome: api.Observation_OBSERVATION_CONFIRMED, Version: 1,
	}

	schedCmd := &api.ScheduledPeriodChargeCommand{
		Context:                    grantedCaller("sched-charge-1", "grant-sched"),
		WorkspaceId:                "ws-pc-2",
		PlanChangeId:               "pc-down-1",
		SubscriptionId:             "sub-2",
		PeriodObligationId:         "obl-1",
		PeriodStart:                timestamppb.New(pStart),
		PeriodEnd:                  timestamppb.New(pEnd),
		AcceptedTargetQuoteId:      "quote-target-1",
		TargetPricePolicyVersionId: "ppv-target-1",
		AmountUsdMicros:            12_000_000,
		RenewalConsentId:           proto.String("rconsent-1"),
	}

	zeroSched := proto.Clone(schedCmd).(*api.ScheduledPeriodChargeCommand)
	zeroSched.AmountUsdMicros = 0
	if _, err := settlement.DebitScheduledPeriod(t.Context(), zeroSched); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("DebitScheduledPeriod(0) code = %v, want InvalidArgument", status.Code(err))
	}

	chargeOp, err := settlement.DebitScheduledPeriod(t.Context(), schedCmd)
	if err != nil {
		t.Fatalf("DebitScheduledPeriod: %v", err)
	}
	if chargeOp.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
		chargeOp.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_BASE_PERIOD ||
		chargeOp.GetPlanChangeId() != "pc-down-1" ||
		chargeOp.GetAmountUsdMicros() != 12_000_000 {
		t.Fatalf("unexpected scheduled period charge: %+v", chargeOp)
	}

	replay, err := settlement.DebitScheduledPeriod(t.Context(), schedCmd)
	if err != nil || replay.GetId() != chargeOp.GetId() || stub.adjustments != 1 {
		t.Fatalf("scheduled period replay: op=%v err=%v adj=%d", replay, err, stub.adjustments)
	}

	// Unknown outcome failure must NEVER be refunded.
	pcStub.failures["pc-down-1:fail-unknown"] = &api.PlanChangeEvidence{
		SchemaVersion: 1, PlanChangeId: "pc-down-1", WorkspaceId: "ws-pc-2",
		Outcome: api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED,
		DeliveryOutcome: api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_UNKNOWN,
		ResourceOutcome: api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_UNCHANGED,
		ChargeOperationId: proto.String(chargeOp.GetId()), ChargeUsdMicros: 12_000_000,
		FailureReceiptId: proto.String("fail-unknown"),
	}
	if _, err := settlement.RefundFailure(t.Context(), &api.PlanChangeFailureRefundCommand{
		Context: grantedCaller("sched-ref-unk", "grant-sched"),
		Evidence: &api.SupplementalRefundEvidence{
			SchemaVersion: 1, Purpose: api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_NEXT_PERIOD_PLAN_FAILURE_FULL,
			WorkspaceId: "ws-pc-2", PlanChangeId: "pc-down-1",
			OriginalChargeOperationId: chargeOp.GetId(), OriginalChargeReceiptId: chargeOp.GetReceiptId(),
			OriginalConfirmedUsdMicros: 12_000_000, RequestedRefundUsdMicros: 12_000_000,
			PolicyVersion: api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
			FailureReceiptId: proto.String("fail-unknown"), FenceReceiptId: proto.String("fence-sched-1"),
		},
		OriginalExternalPaymentReference: chargeOp.GetExternalReference(),
		RefundIdentity:                   "refund-sched-unk",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("RefundFailure with UNKNOWN delivery outcome code = %v, want FailedPrecondition", status.Code(err))
	}

	// Definite failed delivery with restored resources refunds full 12_000_000 even in closeout.
	if _, err := tenantDB.ExecContext(t.Context(), `UPDATE tenant.tenants SET status='suspended' WHERE id='tenant-coord'`); err != nil {
		t.Fatal(err)
	}
	pcStub.failures["pc-down-1:fail-definite"] = &api.PlanChangeEvidence{
		SchemaVersion: 1, PlanChangeId: "pc-down-1", WorkspaceId: "ws-pc-2",
		Outcome: api.PlanChangeEvidenceOutcomeEnum_PLAN_CHANGE_EVIDENCE_OUTCOME_ENUM_FAILED,
		DeliveryOutcome: api.PlanChangeEvidenceDeliveryOutcomeEnum_PLAN_CHANGE_EVIDENCE_DELIVERY_OUTCOME_ENUM_FAILED,
		ResourceOutcome: api.PlanChangeEvidenceResourceOutcomeEnum_PLAN_CHANGE_EVIDENCE_RESOURCE_OUTCOME_ENUM_RESTORED,
		ChargeOperationId: proto.String(chargeOp.GetId()), ChargeUsdMicros: 12_000_000,
		FailureReceiptId: proto.String("fail-definite"),
	}
	refundCmd := &api.PlanChangeFailureRefundCommand{
		Context: grantedCaller("sched-ref-ok", "grant-sched"),
		Evidence: &api.SupplementalRefundEvidence{
			SchemaVersion: 1, Purpose: api.SupplementalRefundEvidencePurposeEnum_SUPPLEMENTAL_REFUND_EVIDENCE_PURPOSE_ENUM_NEXT_PERIOD_PLAN_FAILURE_FULL,
			WorkspaceId: "ws-pc-2", PlanChangeId: "pc-down-1",
			OriginalChargeOperationId: chargeOp.GetId(), OriginalChargeReceiptId: chargeOp.GetReceiptId(),
			OriginalConfirmedUsdMicros: 12_000_000, RequestedRefundUsdMicros: 12_000_000,
			PolicyVersion: api.SupplementalRefundEvidencePolicyVersionEnum_SUPPLEMENTAL_REFUND_EVIDENCE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
			FailureReceiptId: proto.String("fail-definite"), FenceReceiptId: proto.String("fence-sched-1"),
		},
		OriginalExternalPaymentReference: chargeOp.GetExternalReference(),
		RefundIdentity:                   "refund-sched-ok",
	}
	refundOp, err := settlement.RefundFailure(t.Context(), refundCmd)
	if err != nil {
		t.Fatalf("RefundFailure(NEXT_PERIOD_PLAN_FAILURE_FULL): %v", err)
	}
	if refundOp.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
		refundOp.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND ||
		refundOp.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_NEXT_PERIOD_PLAN_FAILURE_FULL ||
		refundOp.GetAmountUsdMicros() != 12_000_000 {
		t.Fatalf("unexpected failure refund operation: %+v", refundOp)
	}
}
