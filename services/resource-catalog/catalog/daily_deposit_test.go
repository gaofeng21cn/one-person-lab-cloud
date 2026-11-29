package catalog

import (
	"math"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
)

// TestPrepaidDepositReservesThePublishedDailyPrice proves the v1.0 money mode:
// a prepaid-deposit plan pair reserves its published daily price for the
// platform's whole-day period, and a monthly pair keeps the monthly lines.
func TestPrepaidDepositReservesThePublishedDailyPrice(t *testing.T) {
	days := int64(contracts.WorkspaceStopSettlementPeriodDays)
	daily := dailyPrice{present: true, computeUSDMicros: 100_000, storageUSDMicros: 50_000, productUSDMicros: 7}
	lines, total, err := pricedPlanLines(prepaidDepositDailyBillingMode, nil, daily)
	if err != nil {
		t.Fatal(err)
	}
	want := map[api.QuoteLineKindEnum]int64{
		api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_COMPUTE: 100_000 * days,
		api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_STORAGE: 50_000 * days,
		api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_PRODUCT: 7 * days,
	}
	if len(lines) != len(want) {
		t.Fatalf("deposit lines = %d, want %d: %+v", len(lines), len(want), lines)
	}
	for _, line := range lines {
		amount, ok := want[line.GetKind()]
		if !ok {
			t.Fatalf("unexpected deposit line kind %v", line.GetKind())
		}
		if line.GetAmountUsdMicros() != amount {
			t.Fatalf("line %v amount = %d, want %d", line.GetKind(), line.GetAmountUsdMicros(), amount)
		}
		if line.GetQuantity() != int32(days) {
			t.Fatalf("line %v quantity = %d, want %d days", line.GetKind(), line.GetQuantity(), days)
		}
	}
	if wantTotal := (100_000 + 50_000 + 7) * days; total != wantTotal {
		t.Fatalf("deposit total = %d, want %d", total, wantTotal)
	}
}

// TestMonthlyPricingIsUnchangedByTheDepositMode proves the deposit branch never
// reaches the monthly arithmetic: a monthly pair keeps exactly the monthly
// lines, the monthly total and the monthly period.
func TestMonthlyPricingIsUnchangedByTheDepositMode(t *testing.T) {
	monthly := &api.PricePolicyVersion{ComputeMonthlyUsdMicros: 10_000, StorageMonthlyUsdMicros: 5_000, ProductMonthlyUsdMicros: 1}
	lines, total, err := pricedPlanLines("PREPAID_MONTHLY", monthly, dailyPrice{})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 || total != 15_001 {
		t.Fatalf("monthly lines = %+v total = %d, want the untouched monthly pricing", lines, total)
	}
	for _, line := range lines {
		if line.GetQuantity() != 1 {
			t.Fatalf("monthly line %v quantity = %d, want 1", line.GetKind(), line.GetQuantity())
		}
	}
	if got := depositDailyPrice("PREPAID_MONTHLY", dailyPrice{present: true, computeUSDMicros: 100_000}); got != 0 {
		t.Fatalf("a monthly quote carried a daily price of %d", got)
	}
	if got := depositPeriodLength("PREPAID_MONTHLY"); got != 0 {
		t.Fatalf("a monthly quote carried a deposit period of %d days", got)
	}
	if got := depositBillingMode("PREPAID_MONTHLY"); got != "" {
		t.Fatalf("a monthly quote carried the deposit billing mode %q", got)
	}
}

// TestDepositWithoutAPublishedDailyPriceIsRefused proves a deposit-mode pair is
// never priced from a monthly version and never from an invented rate.
func TestDepositWithoutAPublishedDailyPriceIsRefused(t *testing.T) {
	monthly := &api.PricePolicyVersion{ComputeMonthlyUsdMicros: 10_000}
	if _, _, err := pricedPlanLines(prepaidDepositDailyBillingMode, monthly, dailyPrice{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a deposit without a published daily price = %v, want FailedPrecondition", err)
	}
}

// TestMonthlyPlanPairIsNotPricedFromADailyPriceVersion proves a monthly plan
// pair is never priced from a deposit price version, which carries no monthly
// amount and would offer the customer a zero-priced plan.
func TestMonthlyPlanPairIsNotPricedFromADailyPriceVersion(t *testing.T) {
	monthly := &api.PricePolicyVersion{}
	if _, _, err := pricedPlanLines("PREPAID_MONTHLY", monthly, dailyPrice{present: true, computeUSDMicros: 100_000}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a monthly plan pair priced from a daily price version = %v, want FailedPrecondition", err)
	}
}

// TestDepositPeriodIsTheWholeDaySettlementPeriod proves the deposit reserves
// exactly the platform's whole-day settlement period, so the stop settlement
// computes the unused days from the same window the quote published.
func TestDepositPeriodIsTheWholeDaySettlementPeriod(t *testing.T) {
	start := time.Date(2026, 11, 30, 1, 2, 3, 0, time.UTC)
	from, to := quotePeriodWindow(start, prepaidDepositDailyBillingMode, 1)
	if to.Sub(from) != time.Duration(contracts.WorkspaceStopSettlementPeriodDays)*contracts.WorkspaceStopSettlementDayDuration {
		t.Fatalf("deposit period = %v, want %d whole days", to.Sub(from), contracts.WorkspaceStopSettlementPeriodDays)
	}
	monthlyFrom, monthlyTo := quotePeriodWindow(start, "PREPAID_MONTHLY", 1)
	if monthlyTo.Sub(monthlyFrom) != start.AddDate(0, 1, 0).Sub(start) {
		t.Fatalf("monthly period = %v, want one calendar month", monthlyTo.Sub(monthlyFrom))
	}
}

// TestDepositMoneyArithmeticIsExactInteger proves the deposit price is exact
// integer micro-dollars: a product that cannot be represented is refused rather
// than wrapped or rounded.
func TestDepositMoneyArithmeticIsExactInteger(t *testing.T) {
	if _, err := multiplyMicros(math.MaxInt64, 2); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("an overflowing deposit = %v, want InvalidArgument", err)
	}
	if amount, err := multiplyMicros(1, 30); err != nil || amount != 30 {
		t.Fatalf("deposit amount = %d (err %v), want 30", amount, err)
	}
	if _, err := multiplyMicros(1, 0); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a zero deposit period = %v, want InvalidArgument", err)
	}
}
