package catalog

import (
	"database/sql"
	"fmt"
	"math/big"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
)

// prepaidDepositDailyBillingMode is the stored billing mode of a plan pair
// priced as a prepaid daily deposit. The v1.0 money mode reserves the daily
// price of the pair upfront instead of charging a month at a time.
const prepaidDepositDailyBillingMode = "PREPAID_DEPOSIT_DAILY"

// depositPeriodDays is the number of whole days one deposit reserves. It is
// the platform's settlement period, which the contract fixes so the Catalog,
// the Workspace owner and the stop settlement arithmetic agree on one number.
// The price of a day is data; the length of the period is policy.
func depositPeriodDays() int { return contracts.WorkspaceStopSettlementPeriodDays }

// dailyPrice is the published daily price of one plan pair, read from the
// effective price version. A price version without a daily price prices a
// monthly plan pair only; there is no derived daily rate and no fallback.
type dailyPrice struct {
	present          bool
	computeUSDMicros int64
	storageUSDMicros int64
	productUSDMicros int64
}

// totalUSDMicros is the published daily price of the whole pair.
func (d dailyPrice) totalUSDMicros() int64 {
	return d.computeUSDMicros + d.storageUSDMicros + d.productUSDMicros
}

// publishedDailyPrice reads the daily price an administrator published with a
// price policy version. The three amounts travel together: a version carries
// either the monthly amounts or the daily ones, never both and never a
// partial daily set, so one version can never be read as two kinds of money.
//
// The amount is administrator-published data. There is no default rate, no
// derived rate from a monthly amount and no fallback: a version without a
// published daily price simply cannot price a deposit.
func publishedDailyPrice(compute, storage, product *int64) (dailyPrice, error) {
	if compute == nil && storage == nil && product == nil {
		return dailyPrice{}, nil
	}
	if compute == nil || storage == nil || product == nil {
		return dailyPrice{}, status.Error(codes.InvalidArgument, "a daily price carries the compute, storage and product daily amounts together")
	}
	daily := dailyPrice{present: true, computeUSDMicros: *compute, storageUSDMicros: *storage, productUSDMicros: *product}
	if daily.computeUSDMicros < 0 || daily.storageUSDMicros < 0 || daily.productUSDMicros < 0 {
		return dailyPrice{}, status.Error(codes.InvalidArgument, "the daily price amounts must be nonnegative")
	}
	if daily.totalUSDMicros() <= 0 {
		return dailyPrice{}, status.Error(codes.InvalidArgument, "the daily price of a plan pair must be greater than zero")
	}
	return daily, nil
}

// nullableDailyAmounts renders the published daily price for the money row.
// A monthly version stores no daily amount at all, so the daily columns stay
// null and the row cannot be read as a deposit price.
func nullableDailyAmounts(daily dailyPrice) (sql.NullInt64, sql.NullInt64, sql.NullInt64) {
	if !daily.present {
		return sql.NullInt64{}, sql.NullInt64{}, sql.NullInt64{}
	}
	return sql.NullInt64{Int64: daily.computeUSDMicros, Valid: true},
		sql.NullInt64{Int64: daily.storageUSDMicros, Valid: true},
		sql.NullInt64{Int64: daily.productUSDMicros, Valid: true}
}

// assertPriceKindMatchesPlanPair refuses a price version whose money kind does
// not match the billing mode of the plan pair it prices. A daily-deposit pair
// is priced by a daily price version and a monthly pair by a monthly one, so a
// version that could never quote its own plan pair is not published.
func assertPriceKindMatchesPlanPair(daily dailyPrice, billingMode string) error {
	if strings.EqualFold(strings.TrimSpace(billingMode), prepaidDepositDailyBillingMode) {
		if !daily.present {
			return status.Error(codes.InvalidArgument, "a daily-deposit plan pair is priced by a price version that carries the daily price")
		}
		return nil
	}
	if daily.present {
		return status.Error(codes.InvalidArgument, "a monthly plan pair is priced by a price version that carries no daily price")
	}
	return nil
}

// pricedPlanLines prices one approved plan pair under the money mode its
// plans declare. A prepaid-deposit pair reserves the published daily price for
// the deposit period; a monthly pair keeps the monthly lines exactly as they
// were, so the deposit branch never reaches the monthly arithmetic.
func pricedPlanLines(billingMode string, price *api.PricePolicyVersion, daily dailyPrice) ([]*api.QuoteLine, int64, error) {
	if strings.EqualFold(strings.TrimSpace(billingMode), prepaidDepositDailyBillingMode) {
		return pricedDepositLineItems(daily)
	}
	// A deposit price version carries no monthly amount, so a monthly plan pair
	// priced from it would offer the customer a zero-priced plan. The money
	// mode of the plan and of its price version must agree, and neither path
	// falls back to the other one's amounts.
	if daily.present {
		return nil, 0, status.Error(codes.FailedPrecondition, "the approved price version carries a daily deposit price for a monthly plan pair")
	}
	return pricedLineItems(price)
}

// quotePeriodWindow returns the period one quote covers. A prepaid daily
// deposit reserves exactly the platform's whole-day settlement period, so the
// stop settlement computes the unused days from the same window the quote
// published; a monthly quote keeps its calendar month.
func quotePeriodWindow(start time.Time, billingMode string, months int32) (time.Time, time.Time) {
	if strings.EqualFold(strings.TrimSpace(billingMode), prepaidDepositDailyBillingMode) {
		return start, start.Add(time.Duration(depositPeriodDays()) * contracts.WorkspaceStopSettlementDayDuration)
	}
	return start, start.AddDate(0, int(months), 0)
}

// depositBillingMode reports the money mode a quote is bound to. A monthly
// quote has no deposit mode, so its admission snapshot keeps exactly the shape
// it had before the daily deposit existed.
func depositBillingMode(billingMode string) string {
	if strings.EqualFold(strings.TrimSpace(billingMode), prepaidDepositDailyBillingMode) {
		return prepaidDepositDailyBillingMode
	}
	return ""
}

// depositDailyPrice reports the published daily price a deposit quote reserved.
func depositDailyPrice(billingMode string, daily dailyPrice) int64 {
	if !strings.EqualFold(strings.TrimSpace(billingMode), prepaidDepositDailyBillingMode) {
		return 0
	}
	return daily.totalUSDMicros()
}

// depositPeriodLength reports the whole-day deposit period a deposit quote
// reserved.
func depositPeriodLength(billingMode string) int {
	if !strings.EqualFold(strings.TrimSpace(billingMode), prepaidDepositDailyBillingMode) {
		return 0
	}
	return depositPeriodDays()
}

// pricedDepositLineItems prices one prepaid daily deposit: the published daily
// price of the pair reserved for the platform's deposit period.
//
// Every line is the daily price multiplied by the deposit period in
// arbitrary-precision integer micro-dollars, so a large daily price cannot
// overflow the intermediate product and no floating point is involved.
func pricedDepositLineItems(daily dailyPrice) ([]*api.QuoteLine, int64, error) {
	if !daily.present {
		return nil, 0, status.Error(codes.FailedPrecondition, "the approved price version carries no daily deposit price")
	}
	days := int32(depositPeriodDays())
	lines := make([]*api.QuoteLine, 0, 3)
	add := func(kind api.QuoteLineKindEnum, description string, dailyMicros int64) error {
		if dailyMicros == 0 {
			return nil
		}
		amount, err := multiplyMicros(dailyMicros, int64(days))
		if err != nil {
			return err
		}
		lines = append(lines, &api.QuoteLine{Kind: kind, Description: description, Quantity: days, AmountUsdMicros: amount})
		return nil
	}
	if err := add(api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_COMPUTE, fmt.Sprintf("compute daily deposit (%d days)", days), daily.computeUSDMicros); err != nil {
		return nil, 0, err
	}
	if err := add(api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_STORAGE, fmt.Sprintf("storage daily deposit (%d days)", days), daily.storageUSDMicros); err != nil {
		return nil, 0, err
	}
	if err := add(api.QuoteLineKindEnum_QUOTE_LINE_KIND_ENUM_PRODUCT, fmt.Sprintf("product daily deposit (%d days)", days), daily.productUSDMicros); err != nil {
		return nil, 0, err
	}
	total, err := sumQuoteLines(lines)
	if err != nil {
		return nil, 0, err
	}
	return lines, total, nil
}

// multiplyMicros multiplies a micro-dollar amount by a whole-number factor in
// arbitrary precision, so a large price times a large period cannot overflow
// the intermediate product.
func multiplyMicros(amount, factor int64) (int64, error) {
	if amount < 0 || factor <= 0 {
		return 0, status.Error(codes.InvalidArgument, "a deposit price and its period must be positive")
	}
	product := new(big.Int).Mul(big.NewInt(amount), big.NewInt(factor))
	if !product.IsInt64() {
		return 0, status.Error(codes.InvalidArgument, "the deposit price exceeds the int64 micro-dollar range")
	}
	return product.Int64(), nil
}
