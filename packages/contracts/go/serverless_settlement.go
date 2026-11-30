package contracts

import (
	"fmt"
	"math"
	"math/big"
	"time"
)

// ServerlessCeilingTotalMicros returns the upfront price for a whole-day period.
func ServerlessCeilingTotalMicros(dailyUSDMicros int64, periodDays int32) (int64, error) {
	if dailyUSDMicros < 0 || periodDays <= 0 {
		return 0, fmt.Errorf("invalid serverless daily price %d or period days %d", dailyUSDMicros, periodDays)
	}
	if dailyUSDMicros > math.MaxInt64/int64(periodDays) {
		return 0, fmt.Errorf("serverless ceiling exceeds int64 for daily price %d and period days %d", dailyUSDMicros, periodDays)
	}
	return dailyUSDMicros * int64(periodDays), nil
}

// ServerlessStopRefundMicros computes the unused whole days and their share of
// the accepted ceiling, rounded down once to integer micro-USD.
func ServerlessStopRefundMicros(ceilingUSDMicros int64, periodDays int32, periodStart, stoppedAt time.Time) (usedDays int32, unusedDays int32, stopRefundMicros int64, err error) {
	if ceilingUSDMicros < 0 || periodDays <= 0 {
		return 0, 0, 0, fmt.Errorf("invalid serverless ceiling %d or period days %d", ceilingUSDMicros, periodDays)
	}
	// Settlement uses recorded timestamps, independent of any monotonic clock.
	periodStart, stoppedAt = periodStart.Round(0), stoppedAt.Round(0)
	if periodStart.IsZero() || stoppedAt.IsZero() || stoppedAt.Before(periodStart) {
		return 0, 0, 0, fmt.Errorf("invalid serverless period start %v or stop time %v", periodStart, stoppedAt)
	}

	// The nonnegative difference of the two second counters fits in uint64
	// even across the signed Unix second range. Keep nanoseconds separate.
	elapsedSeconds := uint64(stoppedAt.Unix()) - uint64(periodStart.Unix())
	elapsedNanos := stoppedAt.Nanosecond() - periodStart.Nanosecond()
	if elapsedNanos < 0 {
		elapsedSeconds--
		elapsedNanos += int(time.Second)
	}
	const secondsPerDay = uint64(24 * time.Hour / time.Second)
	elapsedDays := elapsedSeconds / secondsPerDay
	if elapsedSeconds%secondsPerDay != 0 || elapsedNanos != 0 {
		elapsedDays++
	}
	usedDays = int32(min(max(elapsedDays, 1), uint64(periodDays)))
	unusedDays = periodDays - usedDays

	refund := big.NewInt(ceilingUSDMicros)
	refund.Mul(refund, big.NewInt(int64(unusedDays)))
	refund.Quo(refund, big.NewInt(int64(periodDays)))
	return usedDays, unusedDays, refund.Int64(), nil
}
