package catalog

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/ownerservice"
)

func TestServerlessCatalogQuotesPostgres(t *testing.T) {
	s, _ := system(t)
	s.Profile = Profile{Provider: "tencent-tke-serverless", Region: "ap-guangzhou", BillingMode: "SERVERLESS_CEILING", ProviderCapabilityVersion: "provider/v1"}
	ctx := peerContext(t)
	workspaceCtx := ownerservice.WithPeerOwner(ctx, ownerservice.OwnerWorkspace.Service())
	admin := func(key string) *api.CallContext { return platformCall("admin", key, key) }
	customer := func(key string) *api.CallContext { return tenantCall("actor", "tenant-serverless", key, key) }
	validFrom := timestamppb.New(time.Now().Add(-time.Hour))
	retention, err := s.CreateRetentionPolicyVersion(ctx, &api.CreateRetentionPolicyVersionRpcRequest{Context: admin("retention"), Body: &api.CreateRetentionPolicyRequest{VersionLabel: "serverless-retention", CustomerTerms: "hot and cold storage"}})
	if err != nil || retention.GetHotRetentionHours() != 24 || retention.GetColdRetentionDays() != 90 {
		t.Fatalf("retention=%v err=%v", retention, err)
	}
	if _, err := s.CreateRetentionPolicyVersion(ctx, &api.CreateRetentionPolicyVersionRpcRequest{Context: admin("bad-retention"), Body: &api.CreateRetentionPolicyRequest{VersionLabel: "retention", CustomerTerms: "terms", HotRetentionHours: proto.Int32(0)}}); status.Code(err) != codes.InvalidArgument {
		t.Fatal(err)
	}
	refund, err := s.CreateRefundPolicyVersion(ctx, &api.CreateRefundPolicyVersionRpcRequest{Context: admin("stop-refund"), Body: &api.CreateRefundPolicyRequest{
		VersionLabel: "serverless-refund", RetentionPolicyVersionId: retention.Id, CustomerTerms: "unused whole days", ValidFrom: validFrom,
		Algorithm: api.CreateRefundPolicyRequestAlgorithmEnum_CREATE_REFUND_POLICY_REQUEST_ALGORITHM_ENUM_WORKSPACE_SERVERLESS_STOP_REFUND_V1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := s.DB.QueryRowContext(ctx, `SELECT rules FROM resource_catalog.refund_policy_versions WHERE id=$1`, refund.Id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var rules map[string]any
	if err := json.Unmarshal(raw, &rules); err != nil || rules["usedDaysRounding"] != "ceil" || rules["minUsedDays"] != float64(1) || rules["refundRounding"] != "floor" || rules["unit"] != "usd_micros" {
		t.Fatalf("stop refund rules=%s err=%v", raw, err)
	}
	// A newer monthly refund and retention version must not replace the serverless pair.
	newer, err := s.CreateRetentionPolicyVersion(ctx, &api.CreateRetentionPolicyVersionRpcRequest{Context: admin("new-retention"), Body: &api.CreateRetentionPolicyRequest{VersionLabel: "new-retention", CustomerTerms: "new terms", HotRetentionHours: proto.Int32(48), ColdRetentionDays: proto.Int32(120)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRefundPolicyVersion(ctx, &api.CreateRefundPolicyVersionRpcRequest{Context: admin("new-delete"), Body: &api.CreateRefundPolicyRequest{VersionLabel: "new-delete", RetentionPolicyVersionId: newer.Id, CustomerTerms: "monthly", ValidFrom: timestamppb.New(time.Now().Add(-time.Minute)), Algorithm: api.CreateRefundPolicyRequestAlgorithmEnum_CREATE_REFUND_POLICY_REQUEST_ALGORITHM_ENUM_WORKSPACE_DELETE_REFUND_V1}}); err != nil {
		t.Fatal(err)
	}

	for _, tier := range []struct {
		name    string
		daily   int64
		periods []int32
		gpu     bool
	}{
		{"Air", 2_000_000, []int32{30}, false}, {"Pro", 6_000_000, []int32{30}, false}, {"Ultra", 40_000_000, []int32{7, 30}, true},
	} {
		t.Run(tier.name, func(t *testing.T) {
			target := proto.String("fabric-" + tier.name)
			computeBody := &api.CreateComputePlanRequest{Name: tier.name, TierCode: proto.String(tier.name), Vcpus: 4, MemoryMiB: 8192, FabricTargetId: target, ProviderProfileId: "serverless", ProviderSkuId: tier.name, ProviderCapabilityVersion: "provider/v1", ValidFrom: validFrom}
			if tier.gpu {
				computeBody.GpuCount, computeBody.GpuVramGiB = proto.Int32(1), proto.Int32(24)
				for _, gpu := range []struct {
					name string
					vram int32
				}{{"Tesla T4", 24}, {"L4", 23}} {
					invalid := proto.Clone(computeBody).(*api.CreateComputePlanRequest)
					invalid.GpuType, invalid.GpuVramGiB = proto.String(gpu.name), proto.Int32(gpu.vram)
					if _, err := s.CreateComputePlan(ctx, &api.CreateComputePlanRpcRequest{Context: admin("bad-" + gpu.name), Body: invalid}); status.Code(err) != codes.InvalidArgument {
						t.Fatal(err)
					}
				}
				computeBody.GpuType = proto.String("L4")
			}
			compute, err := s.CreateComputePlan(ctx, &api.CreateComputePlanRpcRequest{Context: admin("compute-" + tier.name), Body: computeBody})
			if err != nil {
				t.Fatal(err)
			}
			addStorage := func(key string, target *string) *api.StoragePlan {
				t.Helper()
				storage, err := s.CreateStoragePlan(ctx, &api.CreateStoragePlanRpcRequest{Context: admin(key), Body: &api.CreateStoragePlanRequest{Name: tier.name + "-storage", CapacityGiB: 100, FabricTargetId: target, ProviderProfileId: "serverless", ProviderSkuId: "hot", ValidFrom: validFrom}})
				if err != nil {
					t.Fatal(err)
				}
				return storage
			}
			storage := addStorage("storage-"+tier.name, target)
			priceBody := ceilingPriceBody(tier.daily, tier.periods)
			priceBody.VersionLabel, priceBody.ComputePlanId, priceBody.StoragePlanId, priceBody.ValidFrom = tier.name, compute.Id, storage.Id, validFrom
			price, err := s.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: admin("price-" + tier.name), Body: priceBody})
			if err != nil {
				t.Fatal(err)
			}
			mismatch := proto.Clone(priceBody).(*api.CreatePricePolicyRequest)
			mismatch.StoragePlanId = addStorage("foreign-"+tier.name, proto.String("different")).Id
			if _, err := s.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{Context: admin("bad-price-" + tier.name), Body: mismatch}); status.Code(err) != codes.FailedPrecondition {
				t.Fatal(err)
			}
			prices, err := s.ListPricePolicyVersions(ctx, &api.ListPricePolicyVersionsRpcRequest{Context: admin("list-prices")})
			if err != nil || !slices.ContainsFunc(prices.GetItems(), func(p *api.PricePolicyVersion) bool {
				return p.GetId() == price.Id && p.GetDailyUsdMicros() == tier.daily && slices.Equal(p.GetAllowedPeriodDays(), tier.periods)
			}) {
				t.Fatalf("price list=%v err=%v", prices, err)
			}
			offers, err := s.ListComputePlans(ctx, &api.ListComputePlansRpcRequest{Context: customer("offers")})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(offers.GetItems(), func(p *api.ComputePlan) bool {
				if p.GetId() != compute.Id || p.GetGpuVramGiB() != computeBody.GetGpuVramGiB() || p.GetRegion() != s.Profile.Region || len(p.GetWorkspaceOffers()) != 1 {
					return false
				}
				o := p.WorkspaceOffers[0]
				return o.GetDailyUsdMicros() == tier.daily && slices.Equal(o.GetAllowedPeriodDays(), tier.periods) && o.GetTierCode() == tier.name && o.GetFabricTargetId() == *target && o.GetRegion() == s.Profile.Region && o.GetHotRetentionHours() == 24 && o.GetColdRetentionDays() == 90 && o.GetMonthlyUsdMicros() == tier.daily*30
			}) {
				t.Fatalf("offer missing or incorrect: %v", offers)
			}

			for _, purpose := range []api.QuoteRequestPurposeEnum{
				api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_DEPLOY, api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RENEW,
				api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_REVIVE, api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_START,
				api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RESTORE,
			} {
				for _, days := range tier.periods {
					key := tier.name + purpose.String() + time.Duration(days).String()
					body := &api.QuoteRequest{Purpose: purpose, ComputePlanId: compute.Id, StoragePlanId: storage.Id, PeriodDays: proto.Int32(days)}
					if days == 30 {
						body.PeriodMonths = 1
						body.PeriodDays = nil
					}
					if purpose == api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_DEPLOY {
						body.CapabilityVersionId = proto.String("agent-version")
					} else {
						body.WorkspaceId = proto.String("ws-serverless")
					}
					quote, err := s.CreateQuote(ctx, &api.CreateQuoteRpcRequest{Context: customer(key), Body: body})
					if err != nil {
						t.Fatal(err)
					}
					sum, err := sumQuoteLines(quote.GetLineItems())
					if err != nil || sum != quote.GetTotalUsdMicros() || sum != tier.daily*int64(days) ||
						quote.GetPeriodDays() != days || quote.GetPeriodEnd().AsTime().Sub(quote.GetPeriodStart().AsTime()) != time.Duration(days)*24*time.Hour ||
						quote.GetRefundPolicyVersionId() != refund.Id || quote.GetRetentionPolicyVersionId() != retention.Id {
						t.Fatalf("quote=%v sum=%d err=%v", quote, sum, err)
					}
					if purpose != api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_START && purpose != api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_RESTORE {
						continue
					}
					_, err = s.AcceptQuote(workspaceCtx, &api.AcceptQuoteRequest{Context: customer("wrong"), QuoteId: quote.Id, WorkspaceId: "wrong", ObligationId: key})
					if status.Code(err) != codes.FailedPrecondition {
						t.Fatalf("wrong Workspace acceptance: %v", err)
					}
					accepted, err := s.AcceptQuote(workspaceCtx, &api.AcceptQuoteRequest{Context: customer(key), QuoteId: quote.Id, WorkspaceId: "ws-serverless", ObligationId: key})
					if err != nil {
						t.Fatal(err)
					}
					read, err := s.ReadQuoteResourcePlan(workspaceCtx, &api.QuoteResourcePlanRequest{Context: customer(key), QuoteId: quote.Id})
					plan := read.GetResourcePlan()
					if err != nil || !proto.Equal(read, accepted) || plan.GetTierCode() != tier.name || plan.GetFabricTargetId() != *target || plan.GetRegion() != s.Profile.Region ||
						plan.GetPeriodDays() != days || plan.GetDailyUsdMicros() != tier.daily || plan.GetHotRetentionHours() != 24 || plan.GetColdRetentionDays() != 90 ||
						plan.GetGpuCount() != computeBody.GetGpuCount() || plan.GetGpuType() != computeBody.GetGpuType() || plan.GetGpuVramGiB() != computeBody.GetGpuVramGiB() {
						t.Fatalf("snapshot=%v err=%v", read, err)
					}
					_, err = s.ReadQuoteResourcePlan(workspaceCtx, &api.QuoteResourcePlanRequest{Context: tenantCall("actor", "other-tenant", "foreign", "foreign"), QuoteId: quote.Id})
					if status.Code(err) != codes.NotFound {
						t.Fatalf("foreign tenant read: %v", err)
					}
				}
			}
		})
	}
}

func TestServerlessCatalogExcludesIncompatibleProviderPlansPostgres(t *testing.T) {
	s, _ := system(t)
	ctx := peerContext(t)
	validFrom := timestamppb.New(time.Now().Add(-time.Hour))

	s.Profile = Profile{Provider: "tencent-tke", Region: "na-siliconvalley", BillingMode: "PREPAID_MONTHLY", ProviderCapabilityVersion: "provider/v1"}
	legacyCompute, err := s.CreateComputePlan(ctx, &api.CreateComputePlanRpcRequest{
		Context: platformCall("admin", "legacy-compute", "legacy-compute"),
		Body: &api.CreateComputePlanRequest{
			Name: "legacy-2c4g", Vcpus: 2, MemoryMiB: 4096,
			ProviderProfileId: "tencent-tke", ProviderSkuId: "legacy",
			ProviderCapabilityVersion: "provider/v1", ValidFrom: validFrom,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyStorage, err := s.CreateStoragePlan(ctx, &api.CreateStoragePlanRpcRequest{
		Context: platformCall("admin", "legacy-storage", "legacy-storage"),
		Body: &api.CreateStoragePlanRequest{
			Name: "legacy-cbs-10gi", CapacityGiB: 10,
			ProviderProfileId: "tencent-tke", ProviderSkuId: "cbs",
			ValidFrom: validFrom,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePricePolicyVersion(ctx, &api.CreatePricePolicyVersionRpcRequest{
		Context: platformCall("admin", "legacy-price", "legacy-price"),
		Body:    monthlyPriceRequest("legacy-price", legacyCompute.Id, legacyStorage.Id, 52_580_000, validFrom.AsTime(), nil),
	}); err != nil {
		t.Fatal(err)
	}

	// Switch instance profile to tencent-tke-serverless. Legacy prepaid plans must
	// not be listed or quoted for new deployments.
	s.Profile = Profile{Provider: "tencent-tke-serverless", Region: "na-siliconvalley", BillingMode: "SERVERLESS_CEILING", ProviderCapabilityVersion: "provider/v1"}
	customer := tenantCall("actor", "tenant-serverless", "list-after-cutover", "")
	computes, err := s.ListComputePlans(ctx, &api.ListComputePlansRpcRequest{Context: customer})
	if err != nil || len(computes.GetItems()) != 0 {
		t.Fatalf("ListComputePlans leaked mismatched provider/billingMode plans: %v err=%v", computes, err)
	}
	storages, err := s.ListStoragePlans(ctx, &api.ListStoragePlansRpcRequest{Context: customer})
	if err != nil || len(storages.GetItems()) != 0 {
		t.Fatalf("ListStoragePlans leaked mismatched provider/billingMode plans: %v err=%v", storages, err)
	}
	_, err = s.CreateQuote(ctx, &api.CreateQuoteRpcRequest{
		Context: tenantCall("actor", "tenant-serverless", "quote-legacy", "quote-legacy"),
		Body: &api.QuoteRequest{
			Purpose:             api.QuoteRequestPurposeEnum_QUOTE_REQUEST_PURPOSE_ENUM_DEPLOY,
			CapabilityVersionId: proto.String("cv-1"),
			ComputePlanId:       legacyCompute.Id,
			StoragePlanId:       legacyStorage.Id,
			PeriodMonths:        1,
		},
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("CreateQuote admitted mismatched provider/billingMode pair: err=%v", err)
	}
}
