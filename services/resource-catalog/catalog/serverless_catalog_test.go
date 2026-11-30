package catalog

import (
	"math"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
)

func ceilingPriceBody(daily int64, days []int32) *api.CreatePricePolicyRequest {
	return &api.CreatePricePolicyRequest{
		DailyUsdMicros: proto.Int64(daily), AllowedPeriodDays: days,
		ComputeMonthlyUsdMicros: daily*30 - 2, StorageMonthlyUsdMicros: 1, ProductMonthlyUsdMicros: 1,
		RenewalPolicy:           &api.RenewalPolicy{Version: api.RenewalPolicyVersionEnum_RENEWAL_POLICY_VERSION_ENUM_SERVERLESS_CEILING_POLICY_V1},
		PlanChangePolicyVersion: api.CreatePricePolicyRequestPlanChangePolicyVersionEnum_CREATE_PRICE_POLICY_REQUEST_PLAN_CHANGE_POLICY_VERSION_ENUM_WORKSPACE_PLAN_CHANGE_V1,
	}
}

func TestServerlessPricePolicyValidation(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*api.CreatePricePolicyRequest)
	}{
		{"zero", func(b *api.CreatePricePolicyRequest) { b.DailyUsdMicros = proto.Int64(0) }},
		{"empty", func(b *api.CreatePricePolicyRequest) { b.AllowedPeriodDays = nil }},
		{"unordered", func(b *api.CreatePricePolicyRequest) { b.AllowedPeriodDays = []int32{30, 7} }},
		{"duplicate", func(b *api.CreatePricePolicyRequest) { b.AllowedPeriodDays = []int32{7, 7} }},
		{"out-of-range", func(b *api.CreatePricePolicyRequest) { b.AllowedPeriodDays = []int32{32} }},
		{"negative-months", func(b *api.CreatePricePolicyRequest) { b.PeriodMonths = -1 }},
		{"wrong-breakdown", func(b *api.CreatePricePolicyRequest) { b.ProductMonthlyUsdMicros++ }},
		{"overflow", func(b *api.CreatePricePolicyRequest) { b.DailyUsdMicros = proto.Int64(math.MaxInt64) }},
		{"monthly-renewal", func(b *api.CreatePricePolicyRequest) { b.RenewalPolicy = renewalPolicy() }},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := ceilingPriceBody(40_000_000, []int32{7, 30})
			test.change(b)
			if err := validatePricePolicy(b, "SERVERLESS_CEILING"); status.Code(err) != codes.InvalidArgument {
				t.Fatal(err)
			}
		})
	}
	if err := validatePricePolicy(ceilingPriceBody(40_000_000, []int32{7, 30}), "SERVERLESS_CEILING"); err != nil {
		t.Fatal(err)
	}
	if err := validatePricePolicy(ceilingPriceBody(40_000_000, []int32{7, 30}), "PREPAID_MONTHLY"); status.Code(err) != codes.InvalidArgument {
		t.Fatal(err)
	}
}

func TestServerlessFullCardValidation(t *testing.T) {
	for _, test := range []struct {
		gpu         string
		count, vram int32
		ok          bool
	}{
		{"L4", 1, 24, true}, {"RTX 4090", 1, 24, true}, {"Tesla T4", 1, 24, false},
		{"L4", 1, 23, false}, {"L4", 0, 24, false}, {"A100 MIG 3g.40gb", 1, 40, false}, {"A100 vGPU", 1, 40, false},
	} {
		t.Run(test.gpu, func(t *testing.T) {
			err := validateComputeGPU(&api.CreateComputePlanRequest{GpuType: proto.String(test.gpu), GpuCount: proto.Int32(test.count), GpuVramGiB: proto.Int32(test.vram)})
			if (err == nil) != test.ok {
				t.Fatalf("full-card acceptance = %v", err)
			}
		})
	}
}
