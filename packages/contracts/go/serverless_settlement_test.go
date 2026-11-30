package contracts

import (
	"math"
	"testing"
	"time"
)

func TestServerlessCeilingTotalMicros(t *testing.T) {
	for _, tt := range []struct {
		name  string
		daily int64
		days  int32
		want  int64
	}{
		{"Air 30 days", 2_000_000, 30, 60_000_000},
		{"Pro 30 days", 6_000_000, 30, 180_000_000},
		{"Ultra 7 days", 40_000_000, 7, 280_000_000},
		{"Ultra 30 days", 40_000_000, 30, 1_200_000_000},
		{"zero price", 0, 30, 0},
		{"maximum total", math.MaxInt64, 1, math.MaxInt64},
		{"largest daily price for two days", math.MaxInt64 / 2, 2, math.MaxInt64 - 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ServerlessCeilingTotalMicros(tt.daily, tt.days)
			if err != nil || got != tt.want {
				t.Fatalf("got (%d, %v), want (%d, nil)", got, err, tt.want)
			}
		})
	}
	for _, tt := range []struct {
		name  string
		daily int64
		days  int32
	}{
		{"negative price", -1, 30},
		{"zero days", 2_000_000, 0},
		{"negative days", 2_000_000, -1},
		{"overflow", math.MaxInt64/2 + 1, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ServerlessCeilingTotalMicros(tt.daily, tt.days); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestServerlessStopRefundMicros(t *testing.T) {
	const day = 24 * time.Hour
	start := time.Date(2026, time.November, 30, 12, 0, 0, 500_000_000, time.UTC)
	for _, tt := range []struct {
		name   string
		stop   time.Time
		days   int32
		amount int64
		used   int32
		unused int32
		refund int64
	}{
		{"at start", start, 30, 60_000_000, 1, 29, 58_000_000},
		{"one second", start.Add(time.Second), 30, 60_000_000, 1, 29, 58_000_000},
		{"just under one day", start.Add(day - time.Nanosecond), 30, 60_000_000, 1, 29, 58_000_000},
		{"exactly one day", start.Add(day), 30, 60_000_000, 1, 29, 58_000_000},
		{"one day and one nanosecond", start.Add(day + time.Nanosecond), 30, 60_000_000, 2, 28, 56_000_000},
		{"one day and one second", start.Add(day + time.Second), 30, 60_000_000, 2, 28, 56_000_000},
		{"period end", start.Add(30 * day), 30, 60_000_000, 30, 0, 0},
		{"after period end", start.Add(31 * day), 30, 60_000_000, 30, 0, 0},
		{"one day period", start, 1, 2_000_000, 1, 0, 0},
		{"zero ceiling", start, 7, 0, 1, 6, 0},
		{"single floor division", start, 7, 10, 1, 6, 8},
		{"large intermediate product", start, 7, math.MaxInt64, 1, 6, 7_905_747_460_161_236_406},
		{"beyond time.Duration with days remaining", start.AddDate(800, 0, 0), 300_000, 300_000, 292_194, 7_806, 7_806},
		{"extreme future stop clamped to period", time.Date(100_000_000_000, 1, 1, 0, 0, 0, 0, time.UTC), math.MaxInt32, math.MaxInt64, math.MaxInt32, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			used, unused, refund, err := ServerlessStopRefundMicros(tt.amount, tt.days, start, tt.stop)
			if err != nil || used != tt.used || unused != tt.unused || refund != tt.refund {
				t.Fatalf("got (%d, %d, %d, %v), want (%d, %d, %d, nil)", used, unused, refund, err, tt.used, tt.unused, tt.refund)
			}
		})
	}
}

func TestServerlessStopRefundMicrosRejectsInvalidInputs(t *testing.T) {
	start := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name   string
		amount int64
		days   int32
		start  time.Time
		stop   time.Time
	}{
		{"negative ceiling", -1, 30, start, start},
		{"zero days", 60_000_000, 0, start, start},
		{"negative days", 60_000_000, -1, start, start},
		{"zero start", 60_000_000, 30, time.Time{}, start},
		{"zero stop", 60_000_000, 30, start, time.Time{}},
		{"stop before start", 60_000_000, 30, start, start.Add(-time.Nanosecond)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, _, err := ServerlessStopRefundMicros(tt.amount, tt.days, tt.start, tt.stop); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
