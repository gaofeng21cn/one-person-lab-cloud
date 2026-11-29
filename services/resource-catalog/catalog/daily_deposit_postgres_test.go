package catalog

import (
	"context"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
	"opl-cloud/services/resource-catalog/migrations"
)

// depositSystem provisions the owner's real isolated database under the v1.0
// prepaid daily deposit profile, so the plans it publishes carry the deposit
// billing mode the money mode prices from.
func depositSystem(t *testing.T) *Service {
	t.Helper()
	ctx := t.Context()
	dsn := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	h, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{AdminDSN: dsn, Owner: "resource_catalog", Database: "opl_resource_catalog", SchemaOwnerRole: "opl_resource_catalog_owner", WriterRole: "opl_resource_catalog_writer", RuntimeRole: "opl_resource_catalog_runtime"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close(context.Background()) })
	source, err := migrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Install(ctx, h.OwnerDSN, h.DatabaseName(), source); err != nil {
		t.Fatal(err)
	}
	db, err := h.Open(ctx, h.RuntimeDSN, h.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	service, err := New(db, ownerservice.NewAuthorizer(ownerservice.OwnerResourceCatalog, allowAll{}), Profile{Provider: "local-docker", Region: "local", BillingMode: prepaidDepositDailyBillingMode, ProviderCapabilityVersion: "provider/v1"})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// depositFixture publishes an approved deposit-mode plan pair with an effective
// refund and retention version.
func depositFixture(t *testing.T, service *Service) (compute, storage string) {
	t.Helper()
	ctx := peerContext(t)
	now := time.Now().Add(-time.Hour)
	computePlan, err := service.CreateComputePlan(ctx, &api.CreateComputePlanRpcRequest{Context: platformCall("admin", "d-compute", "d-compute"), Body: &api.CreateComputePlanRequest{Name: "deposit-compute", Vcpus: 2, MemoryMiB: 4096, ProviderProfileId: "p", ProviderSkuId: "s", ProviderCapabilityVersion: "provider/v1", ValidFrom: timestamppb.New(now)}})
	if err != nil {
		t.Fatal(err)
	}
	storagePlan, err := service.CreateStoragePlan(ctx, &api.CreateStoragePlanRpcRequest{Context: platformCall("admin", "d-storage", "d-storage"), Body: &api.CreateStoragePlanRequest{Name: "deposit-storage", CapacityGiB: 10, ProviderProfileId: "p", ProviderSkuId: "s", ValidFrom: timestamppb.New(now)}})
	if err != nil {
		t.Fatal(err)
	}
	retention, err := service.CreateRetentionPolicyVersion(ctx, &api.CreateRetentionPolicyVersionRpcRequest{Context: platformCall("admin", "d-retention", "d-retention"), Body: &api.CreateRetentionPolicyRequest{VersionLabel: "deposit-retention", CustomerTerms: "data destroyed after confirmed deletion"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateRefundPolicyVersion(ctx, &api.CreateRefundPolicyVersionRpcRequest{Context: platformCall("admin", "d-refund", "d-refund"), Body: &api.CreateRefundPolicyRequest{VersionLabel: "deposit-refund", Algorithm: api.CreateRefundPolicyRequestAlgorithmEnum_CREATE_REFUND_POLICY_REQUEST_ALGORITHM_ENUM_WORKSPACE_DELETE_REFUND_V1, RetentionPolicyVersionId: retention.Id, CustomerTerms: "whole-day settlement", ValidFrom: timestamppb.New(now)}}); err != nil {
		t.Fatal(err)
	}
	return computePlan.Id, storagePlan.Id
}

// publishDailyPrice publishes the pair's daily price through the owner's own
// publishing path, so the price an administrator sets is the price the quote
// reads. The contract's price policy version carries the daily amount, so the
// Catalog owner stores it and reads it back; there is no direct write.
func publishDailyPrice(t *testing.T, service *Service, label, computePlanID, storagePlanID string, computeDaily, storageDaily, productDaily int64) *api.PricePolicyVersion {
	t.Helper()
	published, err := service.CreatePricePolicyVersion(peerContext(t), &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", label, label), Body: &api.CreatePricePolicyRequest{
		VersionLabel: label, PeriodMonths: 1, ComputePlanId: computePlanID, StoragePlanId: storagePlanID,
		ComputeDailyUsdMicros: proto.Int64(computeDaily), StorageDailyUsdMicros: proto.Int64(storageDaily), ProductDailyUsdMicros: proto.Int64(productDaily),
		ValidFrom: timestamppb.New(time.Now().Add(-time.Hour)), RenewalPolicy: renewalPolicy(),
		PlanChangePolicyVersion: api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return published
}

// insertMonthlyPriceVersionForDepositPair writes the price version a deposit
// pair cannot be priced from. The owner's publishing path refuses that
// binding, so this row proves the quote's own second line of defence against a
// pair whose effective price carries no daily amount.
func insertMonthlyPriceVersionForDepositPair(t *testing.T, service *Service, computePlanID, storagePlanID string) {
	t.Helper()
	if _, err := service.DB.ExecContext(t.Context(), `INSERT INTO resource_catalog.price_policy_versions(id,version_label,compute_plan_id,storage_plan_id,compute_monthly_usd_micros,storage_monthly_usd_micros,product_monthly_usd_micros,renewal_rules,valid_from,published_by,period_months,plan_change_policy_version)
		VALUES('ppv-deposit-monthly','deposit-monthly',$1,$2,50_000_000,2_580_000,0,'{"version":"renewal-policy/v1","trigger":"manual_or_explicitly_consented_automatic","months":1,"usesAcceptedPriceSnapshot":true}'::jsonb,now(),'admin',1,'workspace-plan-change-v1')`,
		computePlanID, storagePlanID); err != nil {
		t.Fatal(err)
	}
}

// TestPrepaidDepositQuoteReservesTheDailyPriceTimesThePeriod proves a
// deposit-mode pair is quoted as its published daily price reserved for the
// platform's whole-day period, and that the offer reads back unchanged.
func TestPrepaidDepositQuoteReservesTheDailyPriceTimesThePeriod(t *testing.T) {
	service := depositSystem(t)
	ctx := peerContext(t)
	computePlanID, storagePlanID := depositFixture(t, service)
	publishDailyPrice(t, service, "d-quote", computePlanID, storagePlanID, 100_000, 50_000, 7)
	member := tenantCall("101", "tenant-deposit", "d-create", "d-create")

	quote, err := service.CreateQuote(ctx, &api.CreateQuoteRpcRequest{Context: member, Body: &api.QuoteRequest{
		Purpose: api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_DEPLOY, CapabilityVersionId: proto.String("cv-1"),
		ComputePlanId: computePlanID, StoragePlanId: storagePlanID, PeriodMonths: 1,
	}})
	if err != nil {
		t.Fatalf("create deposit quote: %v", err)
	}
	days := int64(contracts.WorkspaceStopSettlementPeriodDays)
	wantTotal := (100_000 + 50_000 + 7) * days
	if quote.GetTotalUsdMicros() != wantTotal {
		t.Fatalf("deposit quote total = %d, want %d", quote.GetTotalUsdMicros(), wantTotal)
	}
	if len(quote.GetLineItems()) != 3 {
		t.Fatalf("deposit quote lines = %d, want 3: %+v", len(quote.GetLineItems()), quote.GetLineItems())
	}
	for _, line := range quote.GetLineItems() {
		if line.GetQuantity() != int32(days) {
			t.Fatalf("deposit line %v quantity = %d, want %d days", line.GetKind(), line.GetQuantity(), days)
		}
	}
	period := quote.GetPeriodEnd().AsTime().Sub(quote.GetPeriodStart().AsTime())
	if period != time.Duration(days)*contracts.WorkspaceStopSettlementDayDuration {
		t.Fatalf("deposit quote period = %v, want %d whole days", period, days)
	}
	read, err := service.GetQuote(ctx, &api.GetQuoteRpcRequest{Context: member, QuoteId: quote.GetId()})
	if err != nil {
		t.Fatalf("read deposit quote: %v", err)
	}
	if read.GetTotalUsdMicros() != wantTotal || len(read.GetLineItems()) != 3 {
		t.Fatalf("deposit quote readback differs: %+v", read)
	}
}

// TestPrepaidDepositQuoteRefusesAPairWithoutAPublishedDailyPrice proves a
// deposit-mode pair is never priced from a monthly version: the owner refuses
// the offer instead of deriving a daily rate from a monthly price.
func TestPrepaidDepositQuoteRefusesAPairWithoutAPublishedDailyPrice(t *testing.T) {
	service := depositSystem(t)
	ctx := peerContext(t)
	computePlanID, storagePlanID := depositFixture(t, service)
	insertMonthlyPriceVersionForDepositPair(t, service, computePlanID, storagePlanID)
	member := tenantCall("101", "tenant-deposit", "d-create-2", "d-create-2")
	if _, err := service.CreateQuote(ctx, &api.CreateQuoteRpcRequest{Context: member, Body: &api.QuoteRequest{
		Purpose: api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_DEPLOY, CapabilityVersionId: proto.String("cv-1"),
		ComputePlanId: computePlanID, StoragePlanId: storagePlanID, PeriodMonths: 1,
	}}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("deposit quote without a daily price = %v, want FailedPrecondition", err)
	}
}

// TestDepositPlansCarryTheDepositBillingMode proves the published plan pair
// declares the deposit money mode, so the offer is priced from the daily price
// rather than the monthly one.
func TestDepositPlansCarryTheDepositBillingMode(t *testing.T) {
	service := depositSystem(t)
	ctx := peerContext(t)
	computePlanID, storagePlanID := depositFixture(t, service)
	publishDailyPrice(t, service, "d-plans", computePlanID, storagePlanID, 100_000, 50_000, 0)
	member := tenantCall("101", "tenant-deposit", "d-list", "d-list")
	page, err := service.ListComputePlans(ctx, &api.ListComputePlansRpcRequest{Context: member, QueryStoragePlanId: proto.String(storagePlanID)})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.GetItems()) != 1 || page.GetItems()[0].GetBillingMode() != api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_PREPAID_DEPOSIT_DAILY {
		t.Fatalf("compute plans did not carry the deposit billing mode: %+v", page.GetItems())
	}
	storagePage, err := service.ListStoragePlans(ctx, &api.ListStoragePlansRpcRequest{Context: member, QueryComputePlanId: proto.String(computePlanID)})
	if err != nil {
		t.Fatal(err)
	}
	if len(storagePage.GetItems()) != 1 || storagePage.GetItems()[0].GetBillingMode() != api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_PREPAID_DEPOSIT_DAILY {
		t.Fatalf("storage plans did not carry the deposit billing mode: %+v", storagePage.GetItems())
	}
}
