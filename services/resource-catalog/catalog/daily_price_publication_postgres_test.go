package catalog

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

// dailyPriceRequest builds the administrator's price publication for a deposit
// plan pair: the three daily amounts travel with the version and no monthly
// amount does, because a version prices its pair in one money kind only.
func dailyPriceRequest(label, computePlanID, storagePlanID string, computeDaily, storageDaily, productDaily int64) *api.CreatePricePolicyRequest {
	return &api.CreatePricePolicyRequest{
		VersionLabel: label, PeriodMonths: 1, ComputePlanId: computePlanID, StoragePlanId: storagePlanID,
		ComputeDailyUsdMicros: proto.Int64(computeDaily), StorageDailyUsdMicros: proto.Int64(storageDaily), ProductDailyUsdMicros: proto.Int64(productDaily),
		ValidFrom: timestamppb.New(time.Now().Add(-time.Hour)), RenewalPolicy: renewalPolicy(),
		PlanChangePolicyVersion: api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
	}
}

// TestPricePolicyVersionPublishesAndReadsBackTheDailyPrice proves the daily
// deposit price is published, stored and read back by the owner that owns the
// price, through the same path an administrator uses. The amount is data the
// administrator published: it is never a default and never derived.
func TestPricePolicyVersionPublishesAndReadsBackTheDailyPrice(t *testing.T) {
	service := depositSystem(t)
	ctx := peerContext(t)
	computePlanID, storagePlanID := depositFixture(t, service)

	published, err := service.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", "pub", "pub"), Body: dailyPriceRequest("deposit-daily", computePlanID, storagePlanID, 100_000, 50_000, 7)})
	if err != nil {
		t.Fatalf("publish a daily price version: %v", err)
	}
	if published.GetComputeDailyUsdMicros() != 100_000 || published.GetStorageDailyUsdMicros() != 50_000 || published.GetProductDailyUsdMicros() != 7 {
		t.Fatalf("published daily price = %d/%d/%d, want 100000/50000/7", published.GetComputeDailyUsdMicros(), published.GetStorageDailyUsdMicros(), published.GetProductDailyUsdMicros())
	}
	if published.GetComputeMonthlyUsdMicros() != 0 || published.GetStorageMonthlyUsdMicros() != 0 || published.GetProductMonthlyUsdMicros() != 0 {
		t.Fatalf("a daily price version carried a monthly amount: %+v", published)
	}

	page, err := service.ListPricePolicyVersions(ctx, &api.ListPricePolicyVersionsRpcRequest{Context: platformCall("admin", "list", "list")})
	if err != nil {
		t.Fatalf("list price policy versions: %v", err)
	}
	var read *api.PricePolicyVersion
	for _, item := range page.GetItems() {
		if item.GetId() == published.GetId() {
			read = item
		}
	}
	if read == nil {
		t.Fatalf("the published daily price version did not read back: %+v", page.GetItems())
	}
	if read.GetComputeDailyUsdMicros() != 100_000 || read.GetStorageDailyUsdMicros() != 50_000 || read.GetProductDailyUsdMicros() != 7 {
		t.Fatalf("read back daily price = %d/%d/%d, want 100000/50000/7", read.GetComputeDailyUsdMicros(), read.GetStorageDailyUsdMicros(), read.GetProductDailyUsdMicros())
	}
}

// TestPricePolicyVersionRefusesAnUnusableDailyPrice proves a price version can
// never be published in a shape the owner could not read back: the three daily
// amounts travel together, they are nonnegative and not all zero, and a daily
// price version carries no monthly amount.
func TestPricePolicyVersionRefusesAnUnusableDailyPrice(t *testing.T) {
	service := depositSystem(t)
	ctx := peerContext(t)
	computePlanID, storagePlanID := depositFixture(t, service)

	for _, tc := range []struct {
		name   string
		mutate func(*api.CreatePricePolicyRequest)
	}{
		{"partial_daily_set", func(r *api.CreatePricePolicyRequest) { r.ProductDailyUsdMicros = nil }},
		{"negative_daily_amount", func(r *api.CreatePricePolicyRequest) { r.ComputeDailyUsdMicros = proto.Int64(-1) }},
		{"all_zero_daily_amount", func(r *api.CreatePricePolicyRequest) {
			r.ComputeDailyUsdMicros = proto.Int64(0)
			r.StorageDailyUsdMicros = proto.Int64(0)
			r.ProductDailyUsdMicros = proto.Int64(0)
		}},
		{"daily_and_monthly_amounts", func(r *api.CreatePricePolicyRequest) { r.ComputeMonthlyUsdMicros = 1_000_000 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := dailyPriceRequest("deposit-"+tc.name, computePlanID, storagePlanID, 100_000, 50_000, 7)
			tc.mutate(body)
			_, err := service.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", "pub-"+tc.name, "pub-"+tc.name), Body: body})
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("%s = %v, want InvalidArgument", tc.name, err)
			}
		})
	}
}

// TestPricePolicyVersionRefusesADailyPriceForAMonthlyPair proves the money kind
// of a price version and the money kind of the plan pair it prices are the same
// fact: a monthly pair is never priced by a daily version.
func TestPricePolicyVersionRefusesADailyPriceForAMonthlyPair(t *testing.T) {
	service, _ := system(t)
	ctx := peerContext(t)
	computePlanID, storagePlanID := monthlyPricePlans(t, service, "monthly-pair")

	_, err := service.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", "wrong-kind", "wrong-kind"), Body: dailyPriceRequest("wrong-kind", computePlanID, storagePlanID, 100_000, 50_000, 7)})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a daily price for a monthly pair = %v, want InvalidArgument", err)
	}
}

// TestPricePolicyVersionRefusesAMonthlyPriceForADepositPair proves a
// daily-deposit pair is priced by a daily price version, so an administrator
// cannot publish a binding that no quote could ever price.
func TestPricePolicyVersionRefusesAMonthlyPriceForADepositPair(t *testing.T) {
	service := depositSystem(t)
	ctx := peerContext(t)
	computePlanID, storagePlanID := depositFixture(t, service)

	_, err := service.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: platformCall("admin", "monthly-kind", "monthly-kind"), Body: &api.CreatePricePolicyRequest{
		VersionLabel: "monthly-for-deposit", PeriodMonths: 1, ComputePlanId: computePlanID, StoragePlanId: storagePlanID,
		ComputeMonthlyUsdMicros: 50_000_000, StorageMonthlyUsdMicros: 2_580_000,
		ValidFrom: timestamppb.New(time.Now().Add(-time.Hour)), RenewalPolicy: renewalPolicy(),
		PlanChangePolicyVersion: api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
	}})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a monthly price for a deposit pair = %v, want InvalidArgument", err)
	}
}
