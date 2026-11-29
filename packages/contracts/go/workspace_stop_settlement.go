package contracts

import (
	"fmt"
	"math/big"
	"time"
)

// Platform stop settlement policy. The daily deposit period, the settlement
// unit and the hot-retention window are versioned constants of the platform
// billing policy, so the Workspace owner, the Resource Catalog and the Fabric
// adapter agree on one arithmetic.
const (
	// WorkspaceStopSettlementPolicyVersion names the stop-settlement arithmetic.
	WorkspaceStopSettlementPolicyVersion = "workspace-stop-settlement-v1"
	// WorkspaceStopSettlementPeriodDays is the standard prepaid deposit period:
	// the opening charge reserves this many days.
	WorkspaceStopSettlementPeriodDays = 30
	// WorkspaceStopSettlementDayDuration is the billing precision of the
	// settlement: one day, rounded up.
	WorkspaceStopSettlementDayDuration = 24 * time.Hour
	// WorkspaceHotRetentionDays is the free hot-retention window a stopped
	// Workspace keeps its data for before the purge sweep releases it.
	WorkspaceHotRetentionDays = 7
)

// PlatformWorkspaceStopSettlement settles one prepaid deposit period that the
// customer stopped before it ended, and returns the consumed whole days and
// the refund of the unused whole days.
//
// The consumed days are rounded up and never below one day, and the refund is
// the floor of the original charge times the unused days over the period. The
// multiplication runs in arbitrary precision, so a large original charge
// cannot overflow the intermediate product.
//
// The caller owns the remaining fences: the refund is dispatched only after
// the provider confirms the compute is gone, and it shares the original
// charge's cumulative refund cap.
func PlatformWorkspaceStopSettlement(originalChargeUSDMicros int64, periodStart, stopAt time.Time, periodDays int) (int, int64, error) {
	if originalChargeUSDMicros <= 0 {
		return 0, 0, fmt.Errorf("workspace_stop_settlement_original_charge_required")
	}
	if periodStart.IsZero() || stopAt.IsZero() {
		return 0, 0, fmt.Errorf("workspace_stop_settlement_period_invalid")
	}
	if periodDays <= 0 {
		return 0, 0, fmt.Errorf("workspace_stop_settlement_period_days_invalid")
	}
	if stopAt.Before(periodStart) {
		return 0, 0, fmt.Errorf("workspace_stop_settlement_period_invalid")
	}

	elapsed := stopAt.Sub(periodStart)
	usedDays := int(elapsed / WorkspaceStopSettlementDayDuration)
	if elapsed%WorkspaceStopSettlementDayDuration != 0 {
		usedDays++
	}
	if usedDays < 1 {
		usedDays = 1
	}
	if usedDays > periodDays {
		usedDays = periodDays
	}

	unusedDays := periodDays - usedDays
	if unusedDays <= 0 {
		return usedDays, 0, nil
	}

	refund := new(big.Int).Mul(big.NewInt(originalChargeUSDMicros), big.NewInt(int64(unusedDays)))
	refund.Div(refund, big.NewInt(int64(periodDays)))
	if !refund.IsInt64() {
		return 0, 0, fmt.Errorf("workspace_stop_settlement_amount_invalid")
	}
	amount := refund.Int64()
	if amount < 0 {
		return 0, 0, fmt.Errorf("workspace_stop_settlement_amount_invalid")
	}
	return usedDays, amount, nil
}

// WorkspaceHotRetentionDeadline returns the instant a hot-retained Workspace's
// retention window ends. The purge sweep releases the retained volume after it,
// and never before.
func WorkspaceHotRetentionDeadline(stopAt time.Time) time.Time {
	return stopAt.Add(time.Duration(WorkspaceHotRetentionDays) * 24 * time.Hour)
}
