package launch

import (
	"context"
	"database/sql"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/internal/ownerstore"
)

const serverlessCeiling = "SERVERLESS_CEILING"

func serverlessTerms(accepted *api.QuoteAcceptance) (days int32, daily int64, monthly int64, err error) {
	q, p := accepted.GetQuote(), accepted.GetResourcePlan()
	days, daily = q.GetPeriodDays(), q.GetDailyUsdMicros()
	monthly, err = contracts.ServerlessCeilingTotalMicros(daily, 30)
	total, totalErr := contracts.ServerlessCeilingTotalMicros(daily, days)
	if err != nil || totalErr != nil || daily <= 0 || p.GetPeriodDays() != days || p.GetDailyUsdMicros() != daily || q.GetTotalUsdMicros() != total ||
		!q.GetPeriodStart().IsValid() || !q.GetPeriodEnd().IsValid() ||
		!q.GetPeriodEnd().AsTime().Equal(q.GetPeriodStart().AsTime().AddDate(0, 0, int(days))) {
		return 0, 0, 0, status.Error(codes.FailedPrecondition, "quote does not define an exact serverless ceiling period")
	}
	return days, daily, monthly, nil
}

func (s *Service) serverlessPreflight(ctx context.Context, op ownerstore.Operation, token string, accepted *api.QuoteAcceptance, set, purpose string, result *orderResult) error {
	if result.CapacityConfirmed {
		return nil
	}
	if _, _, _, err := serverlessTerms(accepted); err != nil {
		return err
	}
	plan := accepted.GetResourcePlan()
	call := &api.PreflightCapacityRequest{Context: continuation(op, result.GrantID, "capacity_preflight"),
		WorkspaceId: op.ResourceID, ExistingResourceSetId: set, Purpose: purpose, Plan: plan}
	if err := s.beginStep(ctx, op, token, "capacity_preflight", 2, "fabric", "resource_preflight", call); err != nil {
		return err
	}
	out, err := s.Fabric.PreflightCapacity(ctx, call)
	if err != nil {
		return s.failedCall(ctx, op, token, "capacity_preflight", "resource_preflight", *result, err)
	}
	if out.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || !out.GetNetworkIsolationReady() ||
		out.GetRegion() == "" || out.GetRegion() != plan.GetRegion() || out.GetFabricTargetId() == "" ||
		(plan.GetFabricTargetId() != "" && out.GetFabricTargetId() != plan.GetFabricTargetId()) {
		return s.failedCall(ctx, op, token, "capacity_preflight", "resource_preflight", *result,
			status.Error(codes.FailedPrecondition, "Fabric capacity and network isolation are unconfirmed"))
	}
	result.CapacityConfirmed, result.FabricTargetID = true, out.GetFabricTargetId()
	return s.checkpoint(ctx, op, token, "capacity_preflight", "resource_preflight", "running", "confirmed", out.GetFabricTargetId(), "", *result)
}

func updateServerlessWorkspaceTerms(ctx context.Context, tx *sql.Tx, workspace string, accepted *api.QuoteAcceptance, target string) error {
	days, daily, _, err := serverlessTerms(accepted)
	if err != nil {
		return err
	}
	plan := accepted.GetResourcePlan()
	_, err = tx.ExecContext(ctx, `UPDATE workspace.workspaces SET billing_mode=$2,tier_code=NULLIF($3,''),
		fabric_target_id=NULLIF($4,''),region=NULLIF($5,''),daily_usd_micros=$6,current_period_days=$7,
		version=version+1,updated_at=now() WHERE id=$1`, workspace, serverlessCeiling, plan.GetTierCode(), target, plan.GetRegion(), daily, days)
	return dbErrorIfPresent(err)
}

func dbErrorIfPresent(err error) error {
	if err != nil {
		return dbError(err)
	}
	return nil
}

func nullableString(value sql.NullString) *string {
	if value.Valid {
		return proto.String(value.String)
	}
	return nil
}

func periodEndForQuote(start time.Time, quote *api.Quote, serverless bool) time.Time {
	if serverless {
		return start.AddDate(0, 0, int(quote.GetPeriodDays()))
	}
	return start.AddDate(0, int(quote.GetPeriodMonths()), 0)
}

func launchActions(offer *api.QuoteAcceptance) []api.AuthorizationActionEnum {
	if offer.GetResourcePlan().GetBillingMode() != serverlessCeiling {
		return continuationActions
	}
	return append(append([]api.AuthorizationActionEnum(nil), continuationActions...), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY)
}
