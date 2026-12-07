package delivery

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestDeliveryPollBacksOffUntilWorkAndStopsOnCancel(t *testing.T) {
	for _, base := range []time.Duration{time.Second, defaultReplacementSweepInterval} {
		t.Run(base.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				start := time.Now()
				var gaps []time.Duration
				last := start
				runDeliveryPoll(ctx, base, func(context.Context) (bool, error) {
					now := time.Now()
					gaps = append(gaps, now.Sub(last))
					last = now
					switch len(gaps) {
					case 6:
						return true, nil
					case 8:
						cancel()
					}
					return false, nil
				})
				want := []time.Duration{0, base, 2 * base, 4 * base, min(8*base, 15*time.Second), 15 * time.Second, base, 2 * base}
				if !slices.Equal(gaps, want) {
					t.Fatalf("poll gaps=%v want=%v", gaps, want)
				}
			})
		})
	}
}
