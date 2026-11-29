package launch

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

func TestUpdateRenewalSettingsAndReadConsentPostgres(t *testing.T) {
	db := runtimeDatabase(t)
	start, end := runningPaidTerm()
	fixture := renewalWorkspace(t, db, start, end)
	var snapshotJSON []byte
	if err := db.QueryRowContext(context.Background(), `SELECT accepted_quote_snapshot FROM workspace.subscriptions WHERE workspace_id = $1`, "workspace-original").Scan(&snapshotJSON); err != nil {
		t.Fatalf("read accepted_quote_snapshot: %v", err)
	}
	qa := &api.QuoteAcceptance{}
	if err := protojson.Unmarshal(snapshotJSON, qa); err != nil {
		t.Fatalf("unmarshal accepted_quote_snapshot: %v", err)
	}
	if qa.GetQuote() == nil {
		t.Fatal("expected quote in renewalWorkspace snapshot")
	}
	qa.Quote.RefundPolicyVersionId = "refund-policy-v1"
	qa.Quote.RetentionPolicyVersionId = "retention-policy-v1"
	qa.Quote.RefundTerms = "refund-terms"
	qa.Quote.RetentionTerms = "retention-terms"
	updatedSnapshot, err := protojson.Marshal(qa)
	if err != nil {
		t.Fatalf("marshal accepted_quote_snapshot: %v", err)
	}
	if _, err := db.ExecContext(context.Background(), `UPDATE workspace.subscriptions SET accepted_quote_snapshot = $1::jsonb WHERE workspace_id = $2`, updatedSnapshot, "workspace-original"); err != nil {
		t.Fatalf("update accepted_quote_snapshot: %v", err)
	}
	ctx := fixture.ctx

	// 1. Validation: automatic without consent is InvalidArgument; manual with consent=true is InvalidArgument.
	c1 := proto.Clone(fixture.call).(*api.CallContext)
	c1.IdempotencyKey = "idem-settings-bad-1"
	if _, err := fixture.service.UpdateRenewalSettings(ctx, &api.UpdateRenewalSettingsRpcRequest{
		Context:     c1,
		WorkspaceId: "workspace-original",
		Body: &api.UpdateRenewalSettingsRequest{
			RenewalMode:                    api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_AUTOMATIC,
			ExpectedRenewalSettingsVersion: 0,
			AutomaticRenewalConsent:        proto.Bool(false),
		},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("automatic without consent err = %v, want InvalidArgument", err)
	}
	if _, err := fixture.service.UpdateRenewalSettings(ctx, &api.UpdateRenewalSettingsRpcRequest{
		Context:     c1,
		WorkspaceId: "workspace-original",
		Body: &api.UpdateRenewalSettingsRequest{
			RenewalMode:                    api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_MANUAL,
			ExpectedRenewalSettingsVersion: 0,
			AutomaticRenewalConsent:        proto.Bool(true),
		},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("manual with consent=true err = %v, want InvalidArgument", err)
	}

	// 2. Enable automatic renewal with version 0.
	cAuto := proto.Clone(fixture.call).(*api.CallContext)
	cAuto.IdempotencyKey = "idem-settings-auto-1"
	reqAuto := &api.UpdateRenewalSettingsRpcRequest{
		Context:     cAuto,
		WorkspaceId: "workspace-original",
		Body: &api.UpdateRenewalSettingsRequest{
			RenewalMode:                    api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_AUTOMATIC,
			ExpectedRenewalSettingsVersion: 0,
			AutomaticRenewalConsent:        proto.Bool(true),
		},
	}
	opAuto, err := fixture.service.UpdateRenewalSettings(ctx, reqAuto)
	if err != nil {
		t.Fatalf("UpdateRenewalSettings to automatic: %v", err)
	}
	if opAuto.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_UPDATE_RENEWAL_SETTINGS ||
		opAuto.GetStage() != api.OperationStageEnum_OPERATION_STAGE_ENUM_CONSENT_COMMIT ||
		opAuto.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("unexpected UpdateRenewalSettings operation: %+v", opAuto)
	}

	// GetOperation projects update_renewal_settings cleanly.
	readOp, err := fixture.service.GetOperation(ctx, &api.GetOperationRpcRequest{
		Context:     cAuto,
		Owner:       api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE,
		OperationId: opAuto.GetOperationId(),
	})
	if err != nil || readOp.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_UPDATE_RENEWAL_SETTINGS {
		t.Fatalf("GetOperation failed: op=%v err=%v", readOp, err)
	}

	// Idempotent replay returns same operationId without bumping version.
	replayAuto, err := fixture.service.UpdateRenewalSettings(ctx, reqAuto)
	if err != nil || replayAuto.GetOperationId() != opAuto.GetOperationId() {
		t.Fatalf("idempotent replay mismatch: op=%v err=%v", replayAuto, err)
	}
	// Mismatched body on same key returns AlreadyExists / IDEMPOTENCY_CONFLICT.
	conflictAuto := proto.Clone(reqAuto).(*api.UpdateRenewalSettingsRpcRequest)
	conflictAuto.Body.ExpectedRenewalSettingsVersion = 9
	if _, err := fixture.service.UpdateRenewalSettings(ctx, conflictAuto); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("expected AlreadyExists on idempotency conflict, got %v", err)
	}

	// GetSubscription reflects AUTOMATIC mode, consent ID, and settings version 1.
	sub, err := fixture.service.GetSubscription(ctx, &api.GetSubscriptionRpcRequest{Context: cAuto, WorkspaceId: "workspace-original"})
	if err != nil {
		t.Fatalf("GetSubscription: %v", err)
	}
	if sub.GetRenewalMode() != api.SubscriptionRenewalModeEnum_SUBSCRIPTION_RENEWAL_MODE_ENUM_AUTOMATIC ||
		sub.GetRenewalSettingsVersion() != 1 || sub.GetRenewalConsentId() == "" {
		t.Fatalf("unexpected subscription after auto enable: %+v", sub)
	}

	// ReadRenewalConsent rejects non-Tenant peers and confirms matching active consent for Tenant peer.
	consentReq := &api.ReadRenewalConsentRequest{
		Context:              cAuto,
		SubscriptionId:       sub.GetId(),
		ConsentId:            sub.GetRenewalConsentId(),
		SubscriptionPeriodId: "period-original",
	}
	if _, err := fixture.service.ReadRenewalConsent(ownerservice.WithPeerOwner(ctx, owneridentity.ConsoleBFF), consentReq); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-Tenant peer read consent: %v", err)
	}
	tenantCtx := ownerservice.WithPeerOwner(context.Background(), owneridentity.Tenant.Service())
	rbActive, err := fixture.service.ReadRenewalConsent(tenantCtx, consentReq)
	if err != nil || !rbActive.GetActive() || rbActive.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED ||
		rbActive.GetSettingsVersion() != 1 || rbActive.GetAcceptedPolicyVersionId() != "workspace-price-v1" {
		t.Fatalf("unexpected active ReadRenewalConsent: %+v err=%v", rbActive, err)
	}
	// Wrong consent ID reports inactive/rejected.
	rbWrong, err := fixture.service.ReadRenewalConsent(tenantCtx, &api.ReadRenewalConsentRequest{
		Context: cAuto, SubscriptionId: sub.GetId(), ConsentId: "rconsent-wrong",
	})
	if err != nil || rbWrong.GetActive() || rbWrong.GetOutcome() != api.Observation_OBSERVATION_REJECTED {
		t.Fatalf("wrong consent readback: %+v err=%v", rbWrong, err)
	}

	// 3. Stale expected_renewal_settings_version returns Aborted / VERSION_CONFLICT.
	cStale := proto.Clone(fixture.call).(*api.CallContext)
	cStale.IdempotencyKey = "idem-settings-stale"
	if _, err := fixture.service.UpdateRenewalSettings(ctx, &api.UpdateRenewalSettingsRpcRequest{
		Context:     cStale,
		WorkspaceId: "workspace-original",
		Body: &api.UpdateRenewalSettingsRequest{
			RenewalMode:                    api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_MANUAL,
			ExpectedRenewalSettingsVersion: 0,
		},
	}); status.Code(err) != codes.Aborted {
		t.Fatalf("expected Aborted on stale version, got %v", err)
	}

	// 4. Switch back to manual with expected version 1; previous consent becomes inactive.
	cManual := proto.Clone(fixture.call).(*api.CallContext)
	cManual.IdempotencyKey = "idem-settings-manual-1"
	if _, err := fixture.service.UpdateRenewalSettings(ctx, &api.UpdateRenewalSettingsRpcRequest{
		Context:     cManual,
		WorkspaceId: "workspace-original",
		Body: &api.UpdateRenewalSettingsRequest{
			RenewalMode:                    api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_MANUAL,
			ExpectedRenewalSettingsVersion: 1,
		},
	}); err != nil {
		t.Fatalf("UpdateRenewalSettings back to manual: %v", err)
	}
	rbRevoked, err := fixture.service.ReadRenewalConsent(tenantCtx, consentReq)
	if err != nil || rbRevoked.GetActive() || rbRevoked.GetOutcome() != api.Observation_OBSERVATION_REJECTED {
		t.Fatalf("revoked consent stayed active: %+v err=%v", rbRevoked, err)
	}
}
