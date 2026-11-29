package launch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore"
)

type renewalConsentSnapshot struct {
	ConsentID               string `json:"consentId"`
	SubscriptionID          string `json:"subscriptionId"`
	WorkspaceID             string `json:"workspaceId"`
	ActorID                 string `json:"actorId"`
	AcceptedAt              string `json:"acceptedAt"`
	AcceptedPolicyVersionID string `json:"acceptedPolicyVersionId,omitempty"`
	SettingsVersion         int64  `json:"settingsVersion"`
	RenewalMode             string `json:"renewalMode"`
}

// UpdateRenewalSettings records explicit customer consent or revocation for
// automatic renewal under optimistic settings-version locking.
func (s *Service) UpdateRenewalSettings(ctx context.Context, r *api.UpdateRenewalSettingsRpcRequest) (*api.Operation, error) {
	c, b := r.GetContext(), r.GetBody()
	tid := c.GetScope().GetTenant().GetTenantId()
	workspaceID := strings.TrimSpace(r.GetWorkspaceId())
	if tid == "" || b == nil || workspaceID == "" || c.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant, workspace, renewal settings body and idempotency key are required")
	}
	var targetMode string
	switch b.GetRenewalMode() {
	case api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_AUTOMATIC:
		if !b.GetAutomaticRenewalConsent() {
			return nil, status.Error(codes.InvalidArgument, "explicit automaticRenewalConsent=true is required for automatic renewal")
		}
		targetMode = "automatic"
	case api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_MANUAL:
		if b.GetAutomaticRenewalConsent() {
			return nil, status.Error(codes.InvalidArgument, "automaticRenewalConsent must not be true for manual renewal")
		}
		targetMode = "manual"
	default:
		return nil, status.Error(codes.InvalidArgument, "a valid renewalMode is required")
	}
	if b.GetExpectedRenewalSettingsVersion() < 0 {
		return nil, status.Error(codes.InvalidArgument, "expectedRenewalSettingsVersion must be non-negative")
	}
	if err := s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATERENEWALSETTINGS, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}
	normalized, err := (proto.MarshalOptions{Deterministic: true}).Marshal(b)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid renewal settings request")
	}
	idem := ownerstore.IdempotencyInput{
		ID:             id("idem_"),
		TenantScope:    tid,
		ActorScope:     c.GetActorId(),
		OperationName:  "updateRenewalSettings",
		IdempotencyKey: c.GetIdempotencyKey(),
		RequestSHA256:  ownerstore.HashRequestBody(normalized),
		ResponseStatus: 202,
	}
	tx, err := s.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, dbError(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, tid+"/"+c.GetActorId()+"/updateRenewalSettings/"+c.GetIdempotencyKey()); err != nil {
		return nil, dbError(err)
	}
	replay, found, err := s.Store.LookupIdempotency(ctx, tx, idem)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, owneridentity.WithErrorCode(status.Error(codes.AlreadyExists, "idempotency key has different renewal settings input"), api.ErrorCodeEnum_ERROR_CODE_ENUM_IDEMPOTENCY_CONFLICT)
	}
	if err != nil {
		return nil, dbError(err)
	}
	if found {
		tx.Rollback()
		op, err := s.Store.ReadOperation(ctx, replay.OperationID)
		if err != nil {
			return nil, dbError(err)
		}
		return updateRenewalSettingsOperation(op)
	}
	// Re-validate fresh authorization under the idempotency lock before mutating state.
	if err := s.authorize(ctx, c, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATERENEWALSETTINGS, workspaceResource(workspaceID), tid); err != nil {
		return nil, err
	}

	var subscriptionID, workspaceStatus string
	var currentSettingsVersion int64
	var pricePolicy sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT s.id,w.status,s.renewal_settings_version,s.current_price_policy_version_id
		FROM workspace.subscriptions s
		JOIN workspace.workspaces w ON w.id=s.workspace_id
		WHERE s.workspace_id=$1 AND w.tenant_id=$2
		FOR UPDATE OF s`, workspaceID, tid).Scan(&subscriptionID, &workspaceStatus, &currentSettingsVersion, &pricePolicy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "subscription not found for this Workspace")
	}
	if err != nil {
		return nil, dbError(err)
	}
	if workspaceStatus == "deleted" || workspaceStatus == "deleting" || workspaceStatus == "failed" {
		return nil, status.Error(codes.FailedPrecondition, "renewal settings cannot be changed for an inactive or deleted Workspace")
	}
	if currentSettingsVersion != b.GetExpectedRenewalSettingsVersion() {
		return nil, owneridentity.WithErrorCode(status.Error(codes.Aborted, "renewal settings version conflict"), api.ErrorCodeEnum_ERROR_CODE_ENUM_VERSION_CONFLICT)
	}

	oid := id("op_")
	nextVersion := currentSettingsVersion + 1
	var consentID string
	var snapBytes []byte
	now := time.Now().UTC()
	if targetMode == "automatic" {
		consentID = derivedID("rconsent-", oid)
		snapBytes, err = json.Marshal(renewalConsentSnapshot{
			ConsentID:               consentID,
			SubscriptionID:          subscriptionID,
			WorkspaceID:             workspaceID,
			ActorID:                 c.GetActorId(),
			AcceptedAt:              now.Format(time.RFC3339Nano),
			AcceptedPolicyVersionID: pricePolicy.String,
			SettingsVersion:         nextVersion,
			RenewalMode:             targetMode,
		})
		if err != nil {
			return nil, status.Error(codes.Internal, "renewal consent cannot be encoded")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE workspace.subscriptions
			SET renewal_mode='automatic',renewal_consent_id=$2,renewal_consent_snapshot=$3,renewal_settings_version=$4,version=version+1,updated_at=now()
			WHERE id=$1`, subscriptionID, consentID, snapBytes, nextVersion); err != nil {
			return nil, dbError(err)
		}
	} else {
		if _, err = tx.ExecContext(ctx, `UPDATE workspace.subscriptions
			SET renewal_mode='manual',renewal_consent_id=NULL,renewal_consent_snapshot=NULL,renewal_settings_version=$2,version=version+1,updated_at=now()
			WHERE id=$1`, subscriptionID, nextVersion); err != nil {
			return nil, dbError(err)
		}
	}

	acceptedInput, _ := json.Marshal(struct {
		Request        json.RawMessage `json:"request"`
		SubscriptionID string          `json:"subscriptionId"`
	}{wire(b), subscriptionID})
	op, err := s.Store.CreateOperation(ctx, tx, ownerstore.OperationInput{
		ID:            oid,
		TenantID:      tid,
		ActorID:       c.GetActorId(),
		Kind:          "update_renewal_settings",
		ResourceID:    workspaceID,
		Stage:         "consent_commit",
		RequestID:     c.GetRequestId(),
		AcceptedInput: acceptedInput,
	})
	if err != nil {
		return nil, dbError(err)
	}
	resultBytes, _ := json.Marshal(map[string]any{
		"subscriptionId":  subscriptionID,
		"renewalMode":     targetMode,
		"renewalConsent":  consentID,
		"settingsVersion": nextVersion,
	})
	var completedAt sql.NullTime
	if err = tx.QueryRowContext(ctx, `UPDATE workspace.operations
		SET status='succeeded',stage='consent_commit',observation_result='confirmed',result=$2,completed_at=now(),updated_at=now()
		WHERE id=$1 RETURNING status,stage,observation_result,updated_at,completed_at`, oid, resultBytes).
		Scan(&op.Status, &op.Stage, &op.Observation, &op.UpdatedAt, &completedAt); err != nil {
		return nil, dbError(err)
	}
	acceptedOperation, err := updateRenewalSettingsOperation(op)
	if err != nil {
		return nil, err
	}
	idem.ResourceID = workspaceID
	idem.OperationID = oid
	idem.ResponseBody = wire(acceptedOperation)
	if err = s.Store.RecordIdempotency(ctx, tx, idem); err != nil {
		return nil, dbError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, dbError(err)
	}
	return acceptedOperation, nil
}

// ReadRenewalConsent is the internal readback CloudIdentity uses before
// issuing an automatic-renewal continuation grant. It confirms that the named
// consent ID matches the subscription's live automatic renewal consent.
func (s *Service) ReadRenewalConsent(ctx context.Context, r *api.ReadRenewalConsentRequest) (*api.RenewalConsentReadback, error) {
	peerOwner, ok := ownerservice.PeerOwner(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "verified CloudIdentity peer required")
	}
	if peerOwner != owneridentity.Tenant.Service() {
		return nil, status.Error(codes.PermissionDenied, "CloudIdentity peer required")
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	subOrWorkspaceID := strings.TrimSpace(r.GetSubscriptionId())
	consentID := strings.TrimSpace(r.GetConsentId())
	if subOrWorkspaceID == "" || consentID == "" {
		return nil, status.Error(codes.InvalidArgument, "subscriptionId and consentId are required")
	}
	var subscriptionID, mode string
	var storedConsent, pricePolicy sql.NullString
	var snapRaw []byte
	var settingsVersion int64
	var updated time.Time
	err := s.Store.DB().QueryRowContext(ctx, `SELECT id,renewal_mode,renewal_consent_id,COALESCE(renewal_consent_snapshot,'{}'::jsonb),renewal_settings_version,current_price_policy_version_id,updated_at
		FROM workspace.subscriptions WHERE id=$1 OR workspace_id=$1 LIMIT 1`, subOrWorkspaceID).
		Scan(&subscriptionID, &mode, &storedConsent, &snapRaw, &settingsVersion, &pricePolicy, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "subscription not found")
	}
	if err != nil {
		return nil, dbError(err)
	}
	out := &api.RenewalConsentReadback{
		SubscriptionId:       subscriptionID,
		ConsentId:            consentID,
		SubscriptionPeriodId: r.GetSubscriptionPeriodId(),
		SettingsVersion:      settingsVersion,
		Active:               false,
		Outcome:              api.Observation_OBSERVATION_REJECTED,
	}
	if mode != "automatic" || !storedConsent.Valid || storedConsent.String != consentID {
		return out, nil
	}
	var snap renewalConsentSnapshot
	_ = json.Unmarshal(snapRaw, &snap)
	acceptedAt := updated.UTC()
	if snap.AcceptedAt != "" {
		if parsed, parseErr := time.Parse(time.RFC3339Nano, snap.AcceptedAt); parseErr == nil {
			acceptedAt = parsed.UTC()
		}
	}
	policyID := snap.AcceptedPolicyVersionID
	if policyID == "" {
		policyID = pricePolicy.String
	}
	out.Active = true
	out.Outcome = api.Observation_OBSERVATION_CONFIRMED
	out.AcceptedPolicyVersionId = policyID
	out.ActorId = snap.ActorID
	out.AcceptedAt = timestamppb.New(acceptedAt)
	return out, nil
}

func updateRenewalSettingsOperation(o ownerstore.Operation) (*api.Operation, error) {
	obs := api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED
	return &api.Operation{
		OperationId:       o.ID,
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_UPDATE_RENEWAL_SETTINGS,
		ResourceId:        o.ResourceID,
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		Stage:             api.OperationStageEnum_OPERATION_STAGE_ENUM_CONSENT_COMMIT,
		ObservationResult: &obs,
		RequestId:         o.RequestID,
		CreatedAt:         timestamppb.New(o.CreatedAt.UTC()),
		UpdatedAt:         timestamppb.New(o.UpdatedAt.UTC()),
	}, nil
}
