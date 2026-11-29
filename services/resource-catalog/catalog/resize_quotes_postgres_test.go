package catalog

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

type stubWorkspacePlanStateClient struct {
	api.WorkspacePlanChangeReadbackClient
	state *api.SubscriptionPlanState
	err   error
}

func (c *stubWorkspacePlanStateClient) ReadSubscriptionPlanState(context.Context, *api.ReadSubscriptionPlanStateRequest, ...grpc.CallOption) (*api.SubscriptionPlanState, error) {
	if c.err != nil {
		return nil, c.err
	}
	return proto.Clone(c.state).(*api.SubscriptionPlanState), nil
}

type stubFabricTransitionClient struct {
	api.FabricPlanTransitionReadbackClient
	transition *api.ApprovedPlanTransition
	execPlan   *api.ProviderPlanChangeExecutionPlan
	err        error
}

func (c *stubFabricTransitionClient) ReadApprovedPlanTransition(_ context.Context, r *api.PlanTransitionRequest, _ ...grpc.CallOption) (*api.ApprovedPlanTransition, error) {
	if c.err != nil {
		return nil, c.err
	}
	tr := proto.Clone(c.transition).(*api.ApprovedPlanTransition)
	tr.WorkspaceId = r.GetWorkspaceId()
	return tr, nil
}

func (c *stubFabricTransitionClient) ReadExecutionPlan(context.Context, *api.ReadProviderExecutionPlanRequest, ...grpc.CallOption) (*api.ProviderPlanChangeExecutionPlan, error) {
	return proto.Clone(c.execPlan).(*api.ProviderPlanChangeExecutionPlan), nil
}

func seedResizeCatalogFixture(t *testing.T, svc *Service) (cpSmall, spSmall, priceSmall, cpLarge, spLarge string) {
	t.Helper()
	ctx := peerContext(t)
	now := time.Now().Add(-time.Hour)
	cpS, err := svc.CreateComputePlan(ctx, &api.CreateComputePlanRpcRequest{Context: platformCall("admin", "req-cps", "idem-cps"), Body: &api.CreateComputePlanRequest{Name: "small", Vcpus: 2, MemoryMiB: 4096, ProviderProfileId: "p", ProviderSkuId: "sku-s", ProviderCapabilityVersion: "provider/v1", ValidFrom: timestamppb.New(now)}})
	if err != nil {
		t.Fatal(err)
	}
	cpL, err := svc.CreateComputePlan(ctx, &api.CreateComputePlanRpcRequest{Context: platformCall("admin", "req-cpl", "idem-cpl"), Body: &api.CreateComputePlanRequest{Name: "large", Vcpus: 4, MemoryMiB: 8192, ProviderProfileId: "p", ProviderSkuId: "sku-l", ProviderCapabilityVersion: "provider/v1", ValidFrom: timestamppb.New(now)}})
	if err != nil {
		t.Fatal(err)
	}
	spS, err := svc.CreateStoragePlan(ctx, &api.CreateStoragePlanRpcRequest{Context: platformCall("admin", "req-sps", "idem-sps"), Body: &api.CreateStoragePlanRequest{Name: "s20", CapacityGiB: 20, ProviderProfileId: "p", ProviderSkuId: "disk-s", ShrinkSupported: false, ValidFrom: timestamppb.New(now)}})
	if err != nil {
		t.Fatal(err)
	}
	spL, err := svc.CreateStoragePlan(ctx, &api.CreateStoragePlanRpcRequest{Context: platformCall("admin", "req-spl", "idem-spl"), Body: &api.CreateStoragePlanRequest{Name: "s40", CapacityGiB: 40, ProviderProfileId: "p", ProviderSkuId: "disk-l", ShrinkSupported: false, ValidFrom: timestamppb.New(now)}})
	if err != nil {
		t.Fatal(err)
	}
	pSmall, err := svc.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", "req-ps", "idem-ps"), Body: &api.CreatePricePolicyRequest{VersionLabel: "small-v1", PeriodMonths: 1, ComputeMonthlyUsdMicros: 10_000_000, StorageMonthlyUsdMicros: 2_000_000, ProductMonthlyUsdMicros: 0, ValidFrom: timestamppb.New(now), ComputePlanId: cpS.Id, StoragePlanId: spS.Id, RenewalPolicy: renewalPolicy(), PlanChangePolicyVersion: api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", "req-pl", "idem-pl"), Body: &api.CreatePricePolicyRequest{VersionLabel: "large-v1", PeriodMonths: 1, ComputeMonthlyUsdMicros: 30_000_000, StorageMonthlyUsdMicros: 4_000_000, ProductMonthlyUsdMicros: 0, ValidFrom: timestamppb.New(now), ComputePlanId: cpL.Id, StoragePlanId: spL.Id, RenewalPolicy: renewalPolicy(), PlanChangePolicyVersion: api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1}})
	if err != nil {
		t.Fatal(err)
	}
	// Downgrade pair price (large compute -> small compute on expanded 40G storage).
	_, err = svc.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", "req-pd", "idem-pd"), Body: &api.CreatePricePolicyRequest{VersionLabel: "down-v1", PeriodMonths: 1, ComputeMonthlyUsdMicros: 10_000_000, StorageMonthlyUsdMicros: 4_000_000, ProductMonthlyUsdMicros: 0, ValidFrom: timestamppb.New(now), ComputePlanId: cpS.Id, StoragePlanId: spL.Id, RenewalPolicy: renewalPolicy(), PlanChangePolicyVersion: api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1}})
	if err != nil {
		t.Fatal(err)
	}
	ret, err := svc.CreateRetentionPolicyVersion(ctx, &api.CreateRetentionPolicyVersionRpcRequest{Context: platformCall("admin", "req-ret", "idem-ret"), Body: &api.CreateRetentionPolicyRequest{VersionLabel: "ret-v1", CustomerTerms: "retention terms"}})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := svc.CreateRefundPolicyVersion(ctx, &api.CreateRefundPolicyVersionRpcRequest{Context: platformCall("admin", "req-ref", "idem-ref"), Body: &api.CreateRefundPolicyRequest{VersionLabel: "ref-v1", Algorithm: api.CreateRefundPolicyRequestAlgorithmEnum_CREATE_REFUND_POLICY_REQUEST_ALGORITHM_ENUM_WORKSPACE_DELETE_REFUND_V1, RetentionPolicyVersionId: ret.Id, CustomerTerms: "refund terms", ValidFrom: timestamppb.New(now)}})
	if err != nil {
		t.Fatal(err)
	}
	_ = ref
	return cpS.Id, spS.Id, pSmall.Id, cpL.Id, spL.Id
}

func makeSubState(subVer int64, computeID, storageID, priceID string, monthly int64, periodStart, periodEnd time.Time, runtimeReq bool) *api.SubscriptionPlanState {
	snap := &api.SourceFinancialSnapshot{
		SchemaVersion:                1,
		SubscriptionId:               "sub-1",
		SubscriptionVersion:          subVer,
		PeriodId:                     "period-1",
		ComputePlanId:                computeID,
		StoragePlanId:                storageID,
		AcceptedPricePolicyVersionId: priceID,
		AcceptedMonthlyUsdMicros:     monthly,
		OriginalPeriodStart:          periodStart.UTC().Format(time.RFC3339),
		OriginalPeriodEnd:            periodEnd.UTC().Format(time.RFC3339),
		PeriodStartMilliseconds:      periodStart.UnixMilli(),
		PeriodEndMilliseconds:        periodEnd.UnixMilli(),
		BillingAnchorDay:             int32(periodStart.UTC().Day()),
		SourceOwnerEvidenceReference: "obl-init-1",
	}
	raw, _ := protojson.Marshal(snap)
	nextStart := periodEnd.UTC()
	nextEnd := nextStart.AddDate(0, 1, 0)
	return &api.SubscriptionPlanState{
		SubscriptionId:                 "sub-1",
		WorkspaceId:                    "ws-resize-1",
		SubscriptionVersion:            subVer,
		CurrentPeriodId:                "period-1",
		PeriodStart:                    timestamppb.New(periodStart),
		PeriodEnd:                      timestamppb.New(periodEnd),
		BillingAnchorDay:               int32(periodStart.UTC().Day()),
		ComputePlanId:                  computeID,
		StoragePlanId:                  storageID,
		AcceptedPricePolicyVersionId:   proto.String(priceID),
		AcceptedMonthlyUsdMicros:       proto.Int64(monthly),
		NextPeriodStart:                timestamppb.New(nextStart),
		NextPeriodEnd:                  timestamppb.New(nextEnd),
		RenewalMode:                    api.SubscriptionRenewalModeEnum_SUBSCRIPTION_RENEWAL_MODE_ENUM_MANUAL,
		Outcome:                        api.Observation_OBSERVATION_CONFIRMED,
		RuntimeReadbackRequired:        runtimeReq,
		PeriodStartMilliseconds:        periodStart.UnixMilli(),
		PeriodEndMilliseconds:          periodEnd.UnixMilli(),
		SourceFinancialSnapshotBytes:   raw,
		SourceFinancialSnapshotDigest:  digest(raw),
		SourceFinancialSnapshot:        snap,
	}
}

func TestResizeUpgradeAndDowngradeQuotesAndAcceptancePostgres(t *testing.T) {
	svc, _ := system(t)
	ctx := peerContext(t)
	cpS, spS, priceS, cpL, spL := seedResizeCatalogFixture(t, svc)

	now := time.Now().UTC().Truncate(time.Millisecond)
	periodStart := now.Add(-10 * 24 * time.Hour)
	periodEnd := periodStart.Add(30 * 24 * time.Hour)

	epRef := &api.ProviderPlanChangeExecutionPlanReference{
		Id:                "exec-plan-up-1",
		Digest:            "sha256:" + "1111111111111111111111111111111111111111111111111111111111111111",
		Strategy:          api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_IN_PLACE_RESIZE,
		ApprovalReceiptId: "prep-1",
	}
	targetSnap := &api.ResourcePlanSnapshot{ComputePlanId: cpL, StoragePlanId: spL, Provider: "local-docker", Region: "local", BillingMode: "LOCAL_NO_CHARGE", PrepaidMonths: 1}
	trStub := &stubFabricTransitionClient{
		transition: &api.ApprovedPlanTransition{
			Id:                   "tr-up-1",
			Kind:                 api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UPGRADE_IMMEDIATE,
			Target:               targetSnap,
			ExpectedInterruption: "brief_runtime_restart",
			Outcome:              api.Observation_OBSERVATION_CONFIRMED,
			ExecutionPlan:        epRef,
		},
		execPlan: &api.ProviderPlanChangeExecutionPlan{Reference: epRef, WorkspaceId: "ws-resize-1", Target: targetSnap},
	}
	wsStub := &stubWorkspacePlanStateClient{state: makeSubState(3, cpS, spS, priceS, 12_000_000, periodStart, periodEnd, false)}
	svc.WorkspacePlanState = wsStub
	svc.FabricPlanTransition = trStub

	member := tenantCall("101", "tenant-test", "req-up-q", "idem-up-q")
	upQuote, err := svc.CreateQuote(ctx, &api.CreateQuoteRpcRequest{
		Context: member,
		Body: &api.QuoteRequest{
			Purpose:       api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RESIZE,
			WorkspaceId:   proto.String("ws-resize-1"),
			ComputePlanId: cpL,
			StoragePlanId: spL,
			PeriodMonths:  1,
		},
	})
	if err != nil {
		t.Fatalf("CreateQuote(upgrade): %v", err)
	}
	calc := upQuote.GetPlanChangeCalculation()
	if upQuote.GetPurpose() != api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_RESIZE ||
		upQuote.GetSourceSubscriptionVersion() != 3 ||
		upQuote.GetRuntimeReadbackRequirement() != api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE ||
		calc.GetKind() != api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_UPGRADE_IMMEDIATE ||
		calc.GetExecutionPlanId() != epRef.Id ||
		calc.GetUpgradeProration().GetRounding() != api.UpgradeProrationRoundingEnum_UPGRADE_PRORATION_ROUNDING_ENUM_CEIL_ONCE_USD_MICRO {
		t.Fatalf("unexpected upgrade quote: %+v", upQuote)
	}
	wantCharge, ok := upgradeChargeMicros(12_000_000, 34_000_000, calc.GetPeriodEndMilliseconds()-calc.GetPeriodStartMilliseconds(), calc.GetUpgradeProration().GetRemainingMilliseconds())
	if !ok || upQuote.GetTotalUsdMicros() != wantCharge || calc.GetChargeUsdMicros() != wantCharge {
		t.Fatalf("proration mismatch: quoteTotal=%d calcCharge=%d want=%d", upQuote.GetTotalUsdMicros(), calc.GetChargeUsdMicros(), wantCharge)
	}

	// GetQuote preserves D17 fields & legacy false -> NOT_APPLICABLE requirement.
	gotQuote, err := svc.GetQuote(ctx, &api.GetQuoteRpcRequest{Context: member, QuoteId: upQuote.GetId()})
	if err != nil || gotQuote.GetRuntimeReadbackRequirement() != api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_NOT_APPLICABLE || gotQuote.GetPlanChangeCalculation().GetExecutionPlanId() != epRef.Id {
		t.Fatalf("GetQuote mismatch: %v err=%v", gotQuote, err)
	}

	// AcceptQuote enforces sourceSubscriptionVersion CAS and preserves SourceFinancialSnapshotBytes & PlanChangeCalculation.
	wsPeer := ownerservice.WithPeerOwner(context.Background(), ownerservice.OwnerWorkspace.Service())
	_, err = svc.AcceptQuote(wsPeer, &api.AcceptQuoteRequest{
		Context: member, QuoteId: upQuote.GetId(), WorkspaceId: "ws-resize-1", ObligationId: "pc-1",
		PlanChangeId: proto.String("pc-1"), SourceSubscriptionVersion: proto.Int64(999),
	})
	if code, ok := owneridentity.ErrorCode(err); !ok || code != api.ErrorCodeEnum_ERROR_CODE_ENUM_SUBSCRIPTION_VERSION_CONFLICT {
		t.Fatalf("expected SUBSCRIPTION_VERSION_CONFLICT, got %v", err)
	}

	accepted, err := svc.AcceptQuote(wsPeer, &api.AcceptQuoteRequest{
		Context: member, QuoteId: upQuote.GetId(), WorkspaceId: "ws-resize-1", ObligationId: "pc-1",
		PlanChangeId: proto.String("pc-1"), SourceSubscriptionVersion: proto.Int64(3),
	})
	if err != nil {
		t.Fatalf("AcceptQuote(resize): %v", err)
	}
	if len(accepted.GetSourceFinancialSnapshotBytes()) == 0 ||
		accepted.GetSourceFinancialSnapshotDigest() != wsStub.state.GetSourceFinancialSnapshotDigest() ||
		accepted.GetQuote().GetPlanChangeCalculation().GetExecutionPlanId() != epRef.Id ||
		accepted.GetQuote().GetSourceSubscriptionVersion() != 3 {
		t.Fatalf("unexpected resize acceptance: %+v", accepted)
	}

	readPlan, err := svc.ReadQuoteResourcePlan(wsPeer, &api.QuoteResourcePlanRequest{Context: member, QuoteId: upQuote.GetId()})
	if err != nil || readPlan.GetSnapshotDigest() != accepted.GetSnapshotDigest() || len(readPlan.GetSourceFinancialSnapshotBytes()) == 0 {
		t.Fatalf("ReadQuoteResourcePlan mismatch: got=%+v err=%v", readPlan, err)
	}

	// Downgrade next-period quote check (runtime_readback_required=true, charge=0 now, total=14M next period).
	downState := makeSubState(4, cpL, spL, "p-large", 34_000_000, periodStart, periodEnd, true)
	wsStub.state = downState
	downEP := &api.ProviderPlanChangeExecutionPlanReference{Id: "exec-down-1", Digest: "sha256:" + "2222222222222222222222222222222222222222222222222222222222222222", Strategy: api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_IN_PLACE_RESIZE, ApprovalReceiptId: "prep-2"}
	downTarget := &api.ResourcePlanSnapshot{ComputePlanId: cpS, StoragePlanId: spL, Provider: "local-docker", Region: "local", BillingMode: "LOCAL_NO_CHARGE", PrepaidMonths: 1}
	trStub.transition = &api.ApprovedPlanTransition{Id: "tr-down-1", Kind: api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD, Target: downTarget, ExpectedInterruption: "brief_runtime_restart", Outcome: api.Observation_OBSERVATION_CONFIRMED, ExecutionPlan: downEP}
	trStub.execPlan = &api.ProviderPlanChangeExecutionPlan{Reference: downEP, WorkspaceId: "ws-resize-1", Target: downTarget}

	downQuote, err := svc.CreateQuote(ctx, &api.CreateQuoteRpcRequest{
		Context: tenantCall("101", "tenant-test", "req-down-q", "idem-down-q"),
		Body: &api.QuoteRequest{
			Purpose:       api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RESIZE,
			WorkspaceId:   proto.String("ws-resize-1"),
			ComputePlanId: cpS,
			StoragePlanId: spL,
			PeriodMonths:  1,
		},
	})
	if err != nil {
		t.Fatalf("CreateQuote(downgrade): %v", err)
	}
	if downQuote.GetRuntimeReadbackRequirement() != api.QuoteRuntimeReadbackRequirementEnum_QUOTE_RUNTIME_READBACK_REQUIREMENT_ENUM_REQUIRED ||
		downQuote.GetPlanChangeCalculation().GetKind() != api.PlanChangeCalculationKindEnum_PLAN_CHANGE_CALCULATION_KIND_ENUM_DOWNGRADE_NEXT_PERIOD ||
		downQuote.GetPlanChangeCalculation().GetChargeUsdMicros() != 0 ||
		downQuote.GetTotalUsdMicros() != 14_000_000 {
		t.Fatalf("unexpected downgrade quote: %+v", downQuote)
	}
}

func TestResizeQuoteRefusalBoundariesPostgres(t *testing.T) {
	svc, _ := system(t)
	ctx := peerContext(t)
	cpS, spS, priceS, cpL, spL := seedResizeCatalogFixture(t, svc)

	now := time.Now().UTC().Truncate(time.Millisecond)
	periodStart := now.Add(-10 * 24 * time.Hour)
	periodEnd := periodStart.Add(30 * 24 * time.Hour)
	wsStub := &stubWorkspacePlanStateClient{state: makeSubState(1, cpS, spS, priceS, 12_000_000, periodStart, periodEnd, true)}
	trStub := &stubFabricTransitionClient{}
	svc.WorkspacePlanState = wsStub
	svc.FabricPlanTransition = trStub

	req := func(k string) *api.CreateQuoteRpcRequest {
		return &api.CreateQuoteRpcRequest{
			Context: tenantCall("101", "tenant-test", k, k),
			Body:    &api.QuoteRequest{Purpose: api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RESIZE, WorkspaceId: proto.String("ws-resize-1"), ComputePlanId: cpL, StoragePlanId: spL, PeriodMonths: 1},
		}
	}

	wsStub.state.UnfinishedPlanChangeId = proto.String("pc-open")
	_, err := svc.CreateQuote(ctx, req("ref-unfinished"))
	if code, ok := owneridentity.ErrorCode(err); !ok || code != api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_EXISTS {
		t.Fatalf("expected PLAN_CHANGE_EXISTS, got %v", err)
	}
	wsStub.state.UnfinishedPlanChangeId = nil

	wsStub.state.OtherFutureCommittedObligationId = proto.String("obl-future")
	_, err = svc.CreateQuote(ctx, req("ref-future"))
	if code, ok := owneridentity.ErrorCode(err); !ok || code != api.ErrorCodeEnum_ERROR_CODE_ENUM_FUTURE_PERIOD_COMMITTED {
		t.Fatalf("expected FUTURE_PERIOD_COMMITTED, got %v", err)
	}
	wsStub.state.OtherFutureCommittedObligationId = nil

	// Tampered snapshot digest rejected
	origDigest := wsStub.state.SourceFinancialSnapshotDigest
	wsStub.state.SourceFinancialSnapshotDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if _, err := svc.CreateQuote(ctx, req("ref-snap")); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition on tampered financial snapshot, got %v", err)
	}
	wsStub.state.SourceFinancialSnapshotDigest = origDigest

	// Elapsed period rejected
	wsStub.state = makeSubState(1, cpS, spS, priceS, 12_000_000, now.Add(-40*24*time.Hour), now.Add(-time.Second), true)
	_, err = svc.CreateQuote(ctx, req("ref-elapsed"))
	if code, ok := owneridentity.ErrorCode(err); !ok || code != api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_PERIOD_ELAPSED {
		t.Fatalf("expected PLAN_CHANGE_PERIOD_ELAPSED, got %v", err)
	}
}
