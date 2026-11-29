package contracts

import (
	"math"
	"math/big"
	"testing"
	"time"
)

func TestPlatformWorkspaceStopSettlementConsumedWholeDays(t *testing.T) {
	start := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	charge := int64(3_000_000)

	cases := []struct {
		name         string
		stopAt       time.Time
		periodDays   int
		wantUsedDays int
		wantRefund   int64
	}{
		{
			name:         "stopped immediately still consumes one day",
			stopAt:       start,
			periodDays:   30,
			wantUsedDays: 1,
			wantRefund:   charge * 29 / 30,
		},
		{
			name:         "stopped exactly one day in consumes one day",
			stopAt:       start.Add(24 * time.Hour),
			periodDays:   30,
			wantUsedDays: 1,
			wantRefund:   charge * 29 / 30,
		},
		{
			name:         "a partial day rounds up",
			stopAt:       start.Add(36 * time.Hour),
			periodDays:   30,
			wantUsedDays: 2,
			wantRefund:   charge * 28 / 30,
		},
		{
			name:         "stopped after the period consumes the whole period",
			stopAt:       start.Add(40 * 24 * time.Hour),
			periodDays:   30,
			wantUsedDays: 30,
			wantRefund:   0,
		},
		{
			name:         "a short gpu period settles on its own length",
			stopAt:       start.Add(3 * 24 * time.Hour),
			periodDays:   7,
			wantUsedDays: 3,
			wantRefund:   charge * 4 / 7,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			usedDays, refund, err := PlatformWorkspaceStopSettlement(charge, start, testCase.stopAt, testCase.periodDays)
			if err != nil {
				t.Fatalf("settlement failed: %v", err)
			}
			if usedDays != testCase.wantUsedDays {
				t.Fatalf("used days = %d, want %d", usedDays, testCase.wantUsedDays)
			}
			if refund != testCase.wantRefund {
				t.Fatalf("refund = %d, want %d", refund, testCase.wantRefund)
			}
			if refund < 0 || refund > charge {
				t.Fatalf("refund %d is outside the original charge %d", refund, charge)
			}
		})
	}
}

func TestPlatformWorkspaceStopSettlementRefusesAnInvalidPeriod(t *testing.T) {
	start := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

	if _, _, err := PlatformWorkspaceStopSettlement(0, start, start.Add(time.Hour), 30); err == nil {
		t.Fatal("a zero original charge must be refused")
	}
	if _, _, err := PlatformWorkspaceStopSettlement(100, start, start.Add(-time.Hour), 30); err == nil {
		t.Fatal("a stop before the period start must be refused")
	}
	if _, _, err := PlatformWorkspaceStopSettlement(100, start, start.Add(time.Hour), 0); err == nil {
		t.Fatal("a non-positive period must be refused")
	}
}

func TestPlatformWorkspaceStopSettlementDoesNotOverflow(t *testing.T) {
	// A large original charge multiplied by the unused days overflows int64
	// before the division; the settlement must still return the exact floor.
	start := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	charge := int64(math.MaxInt64 / 4)

	usedDays, refund, err := PlatformWorkspaceStopSettlement(charge, start, start.Add(24*time.Hour), 30)
	if err != nil {
		t.Fatalf("settlement failed: %v", err)
	}
	if usedDays != 1 {
		t.Fatalf("used days = %d, want 1", usedDays)
	}
	want := new(big.Int).Mul(big.NewInt(charge), big.NewInt(29))
	want.Div(want, big.NewInt(30))
	if refund != want.Int64() {
		t.Fatalf("refund = %d, want %d", refund, want.Int64())
	}
}

func TestWorkspaceHotRetentionDeadline(t *testing.T) {
	stopAt := time.Date(2026, 11, 30, 8, 30, 0, 0, time.UTC)
	deadline := WorkspaceHotRetentionDeadline(stopAt)
	want := stopAt.Add(7 * 24 * time.Hour)
	if !deadline.Equal(want) {
		t.Fatalf("hot retention deadline = %s, want %s", deadline, want)
	}
}
