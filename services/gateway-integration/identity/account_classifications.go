package identity

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
)

const (
	segmentExternalCommercial = "external_commercial"
	segmentInternalStaff      = "internal_staff"
	segmentSandboxTest        = "sandbox_test"
	segmentUnclassified       = "unclassified"
	cloudActivated            = "cloud_activated"
	gatewayOnlyUnactivated    = "gateway_only_unactivated"
)

type accountClassification struct {
	segment, billingGroup, notes string
}

func normalizeAccountSegment(raw string) (string, error) {
	switch segment := strings.TrimSpace(raw); segment {
	case segmentExternalCommercial, segmentInternalStaff, segmentSandboxTest, segmentUnclassified:
		return segment, nil
	default:
		return "", status.Error(codes.InvalidArgument, "invalid account segment")
	}
}

func canonicalClassification(segment, billingGroup, notes, reason string) (accountClassification, string, error) {
	segment, err := normalizeAccountSegment(segment)
	if err != nil {
		return accountClassification{}, "", err
	}
	billingGroup, notes, reason = strings.TrimSpace(billingGroup), strings.TrimSpace(notes), strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 200 || utf8.RuneCountInString(billingGroup) > 64 || utf8.RuneCountInString(notes) > 500 ||
		strings.ContainsRune(reason+billingGroup+notes, 0) {
		return accountClassification{}, "", status.Error(codes.InvalidArgument, "reason must be 1–200 characters, billingGroup at most 64, and notes at most 500, without NUL characters")
	}
	return accountClassification{segment, billingGroup, notes}, reason, nil
}

func resolveEffectiveSegment(row accountClassification, isAdmin bool) (string, bool) {
	if row.segment != "" {
		return row.segment, true
	}
	if isAdmin {
		return segmentInternalStaff, false
	}
	return segmentUnclassified, false
}

func effectiveBundleEntitlement(enabled, explicit, isAdmin bool, segment string) bool {
	if explicit {
		return enabled
	}
	return isAdmin || segment == segmentExternalCommercial
}

func (s *Service) queryAccountClassificationMap(ctx context.Context, actorIDs []string) (map[string]accountClassification, error) {
	out := make(map[string]accountClassification, len(actorIDs))
	if len(actorIDs) == 0 {
		return out, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT actor_id,segment,billing_group,notes FROM tenant.account_classifications WHERE actor_id = ANY($1::text[])`, actorIDs)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	for rows.Next() {
		var actorID string
		var row accountClassification
		if err := rows.Scan(&actorID, &row.segment, &row.billingGroup, &row.notes); err != nil {
			return nil, persistence(err)
		}
		out[actorID] = row
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}
	return out, nil
}

type classificationReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Service) readActorClassificationDefaults(ctx context.Context, db classificationReader, actorID string) (segment string, explicit, isAdmin bool, err error) {
	var row accountClassification
	var delegated bool
	err = db.QueryRowContext(ctx, `
		SELECT COALESCE((SELECT segment FROM tenant.account_classifications WHERE actor_id=$1), ''),
		       COALESCE((SELECT enabled FROM tenant.platform_admins WHERE actor_id=$1), false)`, actorID).Scan(&row.segment, &delegated)
	if err != nil {
		return "", false, false, persistence(err)
	}
	isAdmin = s.isBootstrapAdmin(actorID) || delegated
	segment, explicit = resolveEffectiveSegment(row, isAdmin)
	return segment, explicit, isAdmin, nil
}

func (s *Service) readActorEffectiveSegment(ctx context.Context, actorID string) (string, bool, error) {
	segment, explicit, _, err := s.readActorClassificationDefaults(ctx, s.DB, actorID)
	return segment, explicit, err
}

func (s *Service) authorizeClassificationCommand(ctx context.Context, c *api.CallContext, action api.AuthorizationActionEnum, targetID string) error {
	if err := s.requirePlatformAdminCall(ctx, c, api.OwnerEnum_OWNER_ENUM_TENANT, action, api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, targetID); err != nil {
		return err
	}
	if strings.TrimSpace(c.GetIdempotencyKey()) == "" {
		return status.Error(codes.InvalidArgument, "idempotency key is required")
	}
	return nil
}

func (s *Service) SetAccountClassification(ctx context.Context, r *api.SetAccountClassificationRpcRequest) (*api.AccountClassificationCommand, error) {
	c, targetID, body := r.GetContext(), r.GetTargetActorId(), r.GetBody()
	if err := s.authorizeClassificationCommand(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETACCOUNTCLASSIFICATION, targetID); err != nil {
		return nil, err
	}
	if _, err := validatePositiveActorID(targetID); err != nil {
		return nil, err
	}
	if body.GetConfirmationAccountId() != targetID {
		return nil, status.Error(codes.InvalidArgument, "confirmationAccountId must match the target account")
	}
	row, reason, err := canonicalClassification(body.GetSegment(), body.GetBillingGroup(), body.GetNotes(), body.GetReason())
	if err != nil {
		return nil, err
	}
	canonical := &api.SetAccountClassificationRequest{ConfirmationAccountId: targetID, Segment: row.segment, BillingGroup: proto.String(row.billingGroup), Notes: proto.String(row.notes), Reason: reason}
	out := &api.AccountClassificationCommand{}
	if _, err := s.Gateway.directoryIdentity(ctx, targetID); err != nil {
		return nil, err
	}
	err = s.command(ctx, c, "platform", "SetAccountClassification", canonical, out, func(tx *sql.Tx) error {
		if err := upsertAccountClassification(ctx, tx, targetID, row, reason, c.GetActorId(), true); err != nil {
			return err
		}
		purchase, relay, err := s.readBundleEntitlements(ctx, tx, targetID)
		if err != nil {
			return err
		}
		if err := s.recordAudit(ctx, tx, auditEvent{
			actorID: c.GetActorId(), action: "account.classification.set", resourceType: "account", resourceID: targetID,
			requestID: c.GetRequestId(), details: map[string]any{"segment": row.segment, "reason": reason}, outcome: "succeeded",
		}); err != nil {
			return err
		}
		out.OperationId, out.AccountId, out.Status = "classification-"+randomID(), targetID, "succeeded"
		out.Segment, out.BillingGroup, out.Notes = row.segment, row.billingGroup, row.notes
		out.WorkspacePurchaseEnabled, out.LinkRelayEnabled = purchase, relay
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) BatchSetAccountClassifications(ctx context.Context, r *api.BatchSetAccountClassificationsRpcRequest) (*api.BatchAccountClassificationCommand, error) {
	c, body := r.GetContext(), r.GetBody()
	if err := s.authorizeClassificationCommand(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BATCHSETACCOUNTCLASSIFICATIONS, ""); err != nil {
		return nil, err
	}
	ids := slices.Clone(body.GetActorIds())
	if len(ids) == 0 || len(ids) > 100 {
		return nil, status.Error(codes.InvalidArgument, "between 1 and 100 actor ids are required")
	}
	slices.Sort(ids)
	for i, id := range ids {
		if _, err := validatePositiveActorID(id); err != nil {
			return nil, err
		}
		if i > 0 && ids[i-1] == id {
			return nil, status.Error(codes.InvalidArgument, "actor ids must be unique")
		}
	}
	row, reason, err := canonicalClassification(body.GetSegment(), body.GetBillingGroup(), "", body.GetReason())
	if err != nil {
		return nil, err
	}
	canonical := &api.BatchSetAccountClassificationsRequest{ActorIds: ids, Segment: row.segment, BillingGroup: proto.String(row.billingGroup), Reason: reason}
	for _, id := range ids {
		if _, err := s.Gateway.directoryIdentity(ctx, id); err != nil {
			return nil, err
		}
	}
	out := &api.BatchAccountClassificationCommand{}
	err = s.command(ctx, c, "platform", "BatchSetAccountClassifications", canonical, out, func(tx *sql.Tx) error {
		for _, id := range ids {
			if err := upsertAccountClassification(ctx, tx, id, row, reason, c.GetActorId(), false); err != nil {
				return err
			}
		}
		out.OperationId, out.Status, out.Segment, out.UpdatedCount = "classification-batch-"+randomID(), "succeeded", row.segment, int32(len(ids))
		return s.recordAudit(ctx, tx, auditEvent{
			actorID: c.GetActorId(), action: "account.classification.batch_set", resourceType: "account_batch", resourceID: out.OperationId,
			requestID: c.GetRequestId(), details: map[string]any{"actorIds": ids, "segment": row.segment, "reason": reason}, outcome: "succeeded",
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func upsertAccountClassification(ctx context.Context, tx *sql.Tx, actorID string, row accountClassification, reason, updatedBy string, updateNotes bool) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO tenant.account_classifications(actor_id,segment,billing_group,notes,reason,updated_by)
		VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT (actor_id) DO UPDATE SET segment=EXCLUDED.segment, billing_group=EXCLUDED.billing_group,
			notes=CASE WHEN $7 THEN EXCLUDED.notes ELSE tenant.account_classifications.notes END,
			reason=EXCLUDED.reason, updated_by=EXCLUDED.updated_by, updated_at=now()`,
		actorID, row.segment, row.billingGroup, row.notes, reason, updatedBy, updateNotes)
	if err != nil {
		return persistence(err)
	}
	return nil
}

// Read the policy after the classification write using the same transaction so
// the idempotent receipt and the classification commit together.
func (s *Service) readBundleEntitlements(ctx context.Context, tx *sql.Tx, actorID string) (purchase, relay bool, err error) {
	segment, _, isAdmin, err := s.readActorClassificationDefaults(ctx, tx, actorID)
	if err != nil {
		return false, false, err
	}
	fallback := effectiveBundleEntitlement(false, false, isAdmin, segment)
	err = tx.QueryRowContext(ctx, `
		SELECT COALESCE((SELECT workspace_purchase_enabled FROM tenant.workspace_purchase_eligibility WHERE actor_id=$1), $2),
		       COALESCE((SELECT relay_enabled FROM tenant.link_relay_entitlements WHERE actor_id=$1), $2)`,
		actorID, fallback).Scan(&purchase, &relay)
	if err != nil {
		return false, false, persistence(err)
	}
	return purchase, relay, nil
}
