package launch

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

type autoCatalogProductClient struct {
	api.ResourceCatalogProductServiceClient
	offer            *api.QuoteAcceptance
	createQuoteCalls int
	lastReq          *api.CreateQuoteRpcRequest
}

func (c *autoCatalogProductClient) CreateQuote(_ context.Context, r *api.CreateQuoteRpcRequest, _ ...grpc.CallOption) (*api.Quote, error) {
	c.createQuoteCalls++
	c.lastReq = proto.Clone(r).(*api.CreateQuoteRpcRequest)
	q := proto.Clone(c.offer.GetQuote()).(*api.Quote)
	q.Status = api.QuoteStatusEnum_QUOTE_STATUS_ENUM_OFFERED
	return q, nil
}

type revivalFabricClient struct {
	renewalFabricClient
	resumeCalls int
}

func (f *revivalFabricClient) ResumeResources(_ context.Context, r *api.MutateResourcesCommand, _ ...grpc.CallOption) (*api.Operation, error) {
	f.resumeCalls++
	return &api.Operation{
		OperationId:       "fabric-resume-1",
		ResourceId:        r.GetResourceSetId(),
		Owner:             api.OperationOwnerEnum_OPERATION_OWNER_ENUM_FABRIC,
		Kind:              api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESUME,
		Status:            api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED,
		ObservationResult: api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED.Enum(),
	}, nil
}

type revivalGatewayClient struct {
	renewalWalletAuthority
	keyState    api.ManagedKeyLifecycleState
	readKeyHits int
	enableCalls int
	lifecycle   int64
}

func (g *revivalGatewayClient) ReadManagedKeyLifecycle(_ context.Context, r *api.ManagedKeyLifecycleCommand, _ ...grpc.CallOption) (*api.ManagedKeyLifecycleReadback, error) {
	g.readKeyHits++
	return &api.ManagedKeyLifecycleReadback{
		KeyBindingId:     r.GetKeyBindingId(),
		WorkspaceId:      r.GetWorkspaceId(),
		State:            g.keyState,
		Outcome:          api.Observation_OBSERVATION_CONFIRMED,
		LifecycleVersion: g.lifecycle,
	}, nil
}

func (g *revivalGatewayClient) EnableManagedKey(_ context.Context, r *api.ManagedKeyLifecycleCommand, _ ...grpc.CallOption) (*api.ManagedKeyLifecycleReadback, error) {
	g.enableCalls++
	g.keyState = api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE
	g.lifecycle++
	return &api.ManagedKeyLifecycleReadback{
		KeyBindingId:     r.GetKeyBindingId(),
		WorkspaceId:      r.GetWorkspaceId(),
		State:            g.keyState,
		Outcome:          api.Observation_OBSERVATION_CONFIRMED,
		LifecycleVersion: g.lifecycle,
	}, nil
}

func (g *revivalGatewayClient) ReadManagedKey(_ context.Context, r *api.ManagedKeyReadCommand, _ ...grpc.CallOption) (*api.ManagedKeyBinding, error) {
	if g.keyState != api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_ACTIVE {
		return nil, status.Error(codes.FailedPrecondition, "key is not active")
	}
	return &api.ManagedKeyBinding{
		KeyBindingId: r.GetKeyBindingId(),
		WorkspaceId:  r.GetWorkspaceId(),
	}, nil
}

func TestScheduledAutoRenewalLifecyclePostgres(t *testing.T) {
	db := runtimeDatabase(t)
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-28 * 24 * time.Hour)
	end := now.Add(48 * time.Hour)
	fixture := renewalWorkspace(t, db, start, end)

	// Populate PREPAID_MONTHLY + policy metadata on seeded subscription snapshot.
	var snapJSON []byte
	if err := db.QueryRowContext(fixture.ctx, `SELECT accepted_quote_snapshot FROM workspace.subscriptions WHERE workspace_id='workspace-original'`).Scan(&snapJSON); err != nil {
		t.Fatal(err)
	}
	qa := &api.QuoteAcceptance{}
	if err := protojson.Unmarshal(snapJSON, qa); err != nil {
		t.Fatal(err)
	}
	qa.ResourcePlan.BillingMode = "PREPAID_MONTHLY"
	qa.Quote.RefundPolicyVersionId = "refund-policy-v1"
	qa.Quote.RetentionPolicyVersionId = "retention-policy-v1"
	qa.Quote.RefundTerms = "refund-terms"
	qa.Quote.RetentionTerms = "retention-terms"
	updatedSnap, _ := protojson.Marshal(qa)
	if _, err := db.ExecContext(fixture.ctx, `UPDATE workspace.subscriptions SET accepted_quote_snapshot=$1::jsonb WHERE workspace_id='workspace-original'`, updatedSnap); err != nil {
		t.Fatal(err)
	}

	autoOffer := renewalOffer()
	catProduct := &autoCatalogProductClient{offer: autoOffer}
	fixture.service.CatalogProduct = catProduct
	fixture.service.accessNow = func() time.Time { return now }

	// Enable automatic renewal and verify durable auth context & committed timestamp persisted.
	enableCall := proto.Clone(fixture.call).(*api.CallContext)
	enableCall.IdempotencyKey = "idem-auto-enable-1"
	if _, err := fixture.service.UpdateRenewalSettings(fixture.ctx, &api.UpdateRenewalSettingsRpcRequest{
		Context:     enableCall,
		WorkspaceId: "workspace-original",
		Body: &api.UpdateRenewalSettingsRequest{
			RenewalMode:                    api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_AUTOMATIC,
			ExpectedRenewalSettingsVersion: 0,
			AutomaticRenewalConsent:        proto.Bool(true),
		},
	}); err != nil {
		t.Fatalf("UpdateRenewalSettings(automatic): %v", err)
	}
	var authCtx, consentActor string
	var committedAt time.Time
	if err := db.QueryRowContext(fixture.ctx, `SELECT renewal_authorization_context_id, renewal_consent_committed_at, renewal_consent_actor_id FROM workspace.subscriptions WHERE workspace_id='workspace-original'`).Scan(&authCtx, &committedAt, &consentActor); err != nil {
		t.Fatalf("read persisted auto-renewal consent metadata: %v", err)
	}
	if authCtx == "" || committedAt.IsZero() || consentActor == "" {
		t.Fatalf("incomplete persisted consent columns: authCtx=%q committedAt=%v actor=%q", authCtx, committedAt, consentActor)
	}

	// Outside 24h lead window -> RunOnce must not quote or charge.
	if err := fixture.service.RunOnce(fixture.ctx); err != nil {
		t.Fatalf("RunOnce outside lead window: %v", err)
	}
	if catProduct.createQuoteCalls != 0 || fixture.wallet.debitCalls != 0 {
		t.Fatalf("unexpected auto-renewal outside lead window: quote=%d debit=%d", catProduct.createQuoteCalls, fixture.wallet.debitCalls)
	}

	// Advance inside 24h lead window -> sweeps, creates quote, charges once, renews Fabric, advances period.
	fixture.service.accessNow = func() time.Time { return end.Add(-12 * time.Hour) }
	if err := fixture.service.RunOnce(fixture.ctx); err != nil {
		t.Fatalf("RunOnce inside lead window: %v", err)
	}
	if catProduct.createQuoteCalls != 1 || fixture.wallet.debitCalls != 1 || fixture.fabric.renewCalls != 1 {
		t.Fatalf("expected 1 auto-renewal execution, got quote=%d debit=%d fabric=%d", catProduct.createQuoteCalls, fixture.wallet.debitCalls, fixture.fabric.renewCalls)
	}
	if len(fixture.identity.grants) != 1 || fixture.identity.grants[0].GetRenewalConsentId() == "" || fixture.identity.grants[0].GetSubscriptionPeriodId() == "" {
		t.Fatalf("expected consent-bound grant request, got %+v", fixture.identity.grants)
	}
	var newStart, newEnd time.Time
	if err := db.QueryRowContext(fixture.ctx, `SELECT current_period_start, current_period_end FROM workspace.subscriptions WHERE workspace_id='workspace-original'`).Scan(&newStart, &newEnd); err != nil {
		t.Fatal(err)
	}
	if !newStart.UTC().Equal(end.UTC()) || !newEnd.UTC().Equal(end.UTC().AddDate(0, 1, 0)) {
		t.Fatalf("unexpected renewed period: start=%v (want %v) end=%v", newStart, end, newEnd)
	}

	// Subsequent RunOnce must be a complete no-op.
	if err := fixture.service.RunOnce(fixture.ctx); err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if catProduct.createQuoteCalls != 1 || fixture.wallet.debitCalls != 1 || fixture.fabric.renewCalls != 1 {
		t.Fatalf("second RunOnce re-executed renewal: quote=%d debit=%d fabric=%d", catProduct.createQuoteCalls, fixture.wallet.debitCalls, fixture.fabric.renewCalls)
	}

	// Switching back to manual revokes consent before the next lead window: no renewal or charge occurs.
	revokeCall := proto.Clone(fixture.call).(*api.CallContext)
	revokeCall.IdempotencyKey = "idem-auto-disable-1"
	if _, err := fixture.service.UpdateRenewalSettings(fixture.ctx, &api.UpdateRenewalSettingsRpcRequest{
		Context:     revokeCall,
		WorkspaceId: "workspace-original",
		Body: &api.UpdateRenewalSettingsRequest{
			RenewalMode:                    api.UpdateRenewalSettingsRequestRenewalModeEnum_UPDATE_RENEWAL_SETTINGS_REQUEST_RENEWAL_MODE_ENUM_MANUAL,
			ExpectedRenewalSettingsVersion: 1,
		},
	}); err != nil {
		t.Fatalf("UpdateRenewalSettings(manual): %v", err)
	}
	fixture.service.accessNow = func() time.Time { return newEnd.Add(-12 * time.Hour) }
	if err := fixture.service.RunOnce(fixture.ctx); err != nil {
		t.Fatalf("RunOnce after manual switch: %v", err)
	}
	if catProduct.createQuoteCalls != 1 || fixture.wallet.debitCalls != 1 || fixture.fabric.renewCalls != 1 {
		t.Fatalf("revoked consent still triggered renewal: quote=%d debit=%d fabric=%d", catProduct.createQuoteCalls, fixture.wallet.debitCalls, fixture.fabric.renewCalls)
	}
}

func TestReviveWorkspaceLifecyclePostgres(t *testing.T) {
	t.Run("happy path with Fabric resume and managed key reactivation", func(t *testing.T) {
		db := runtimeDatabase(t)
		now := time.Now().UTC().Truncate(time.Second)
		start := now.AddDate(0, -1, -2)
		end := now.Add(-48 * time.Hour)
		fixture := renewalWorkspace(t, db, start, end)

		revFabric := &revivalFabricClient{renewalFabricClient: *fixture.fabric}
		revGW := &revivalGatewayClient{renewalWalletAuthority: *fixture.wallet, keyState: api.ManagedKeyLifecycleState_MANAGED_KEY_LIFECYCLE_STATE_DISABLED, lifecycle: 2}
		fixture.service.Fabric = revFabric
		fixture.service.Gateway = revGW
		fixture.service.accessNow = func() time.Time { return now }

		// Mark workspace suspended due to unpaid expiry and seed a managed key binding on create_workspace result.
		launchRes, _ := json.Marshal(orderResult{GrantID: "grant-original", ResourceSetID: "resource-set-original", KeyBindingID: "key-bind-original"})
		if _, err := db.ExecContext(fixture.ctx, `UPDATE workspace.operations SET result=$1 WHERE id='operation-original'`, launchRes); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(fixture.ctx, `UPDATE workspace.workspaces SET status='suspended', suspend_reason='unpaid_expiry' WHERE id='workspace-original'`); err != nil {
			t.Fatal(err)
		}

		offer := renewalOffer()
		offer.Quote.Id = "quote-revive-1"
		offer.Quote.Purpose = api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_REVIVE
		offer.Quote.ExpiresAt = timestamppb.New(now.Add(time.Hour))
		fixture.catalog.offer = offer

		// Tenant-suspended fence blocks ReviveWorkspace before any charge.
		if _, err := db.ExecContext(fixture.ctx, `UPDATE workspace.workspaces SET suspend_reason='tenant_suspended', suspended_by_tenant_operation_id='op-ten-1' WHERE id='workspace-original'`); err != nil {
			t.Fatal(err)
		}
		blockedCall := proto.Clone(fixture.call).(*api.CallContext)
		blockedCall.IdempotencyKey = "idem-revive-tenant-suspended"
		if _, err := fixture.service.ReviveWorkspace(fixture.ctx, &api.ReviveWorkspaceRpcRequest{
			Context: blockedCall, WorkspaceId: "workspace-original", Body: &api.ApplyQuoteRequest{QuoteId: "quote-revive-1"},
		}); status.Code(err) != codes.FailedPrecondition || revGW.debitCalls != 0 {
			t.Fatalf("tenant_suspended should refuse before charge: err=%v debits=%d", err, revGW.debitCalls)
		}
		if _, err := db.ExecContext(fixture.ctx, `UPDATE workspace.workspaces SET suspend_reason='unpaid_expiry', suspended_by_tenant_operation_id='' WHERE id='workspace-original'`); err != nil {
			t.Fatal(err)
		}

		// Execute ReviveWorkspace cleanly.
		fixture.call.IdempotencyKey = "idem-revive-happy-1"
		op, err := fixture.service.ReviveWorkspace(fixture.ctx, &api.ReviveWorkspaceRpcRequest{
			Context: fixture.call, WorkspaceId: "workspace-original", Body: &api.ApplyQuoteRequest{QuoteId: "quote-revive-1"},
		})
		if err != nil {
			t.Fatalf("ReviveWorkspace: %v", err)
		}
		if op.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_REVIVE_WORKSPACE ||
			op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
			op.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED {
			t.Fatalf("unexpected revive operation: %+v", op)
		}
		if revGW.debitCalls != 1 || revFabric.renewCalls != 1 || revFabric.resumeCalls != 1 || revGW.enableCalls != 1 {
			t.Fatalf("counts debit=%d renew=%d resume=%d enable=%d", revGW.debitCalls, revFabric.renewCalls, revFabric.resumeCalls, revGW.enableCalls)
		}
		var wsStatus, suspendReason string
		var pStart, pEnd time.Time
		if err := db.QueryRowContext(fixture.ctx, `SELECT w.status, w.suspend_reason, s.current_period_start, s.current_period_end FROM workspace.workspaces w JOIN workspace.subscriptions s ON s.workspace_id=w.id WHERE w.id='workspace-original'`).Scan(&wsStatus, &suspendReason, &pStart, &pEnd); err != nil {
			t.Fatal(err)
		}
		if wsStatus != "active" || suspendReason != "" || !pStart.UTC().Equal(now.UTC()) || !pEnd.UTC().Equal(now.UTC().AddDate(0, 1, 0)) {
			t.Fatalf("unexpected state after revive: status=%q reason=%q start=%v end=%v", wsStatus, suspendReason, pStart, pEnd)
		}
		if _, err := fixture.service.GetOperation(ownerservice.WithPeerOwner(fixture.ctx, owneridentity.ConsoleBFF), &api.GetOperationRpcRequest{
			Context: fixture.call, Owner: api.OperationOwnerEnum_OPERATION_OWNER_ENUM_WORKSPACE, OperationId: op.GetOperationId(),
		}); err != nil {
			t.Fatalf("GetOperation(revive): %v", err)
		}
	})

	t.Run("terminal Fabric rejection triggers bounded refund", func(t *testing.T) {
		db := runtimeDatabase(t)
		now := time.Now().UTC().Truncate(time.Second)
		fixture := renewalWorkspace(t, db, now.AddDate(0, -1, -1), now.Add(-24*time.Hour))
		revFabric := &revivalFabricClient{renewalFabricClient: *fixture.fabric}
		revFabric.renewErr = status.Error(codes.FailedPrecondition, "expired host cannot renew")
		revGW := &revivalGatewayClient{renewalWalletAuthority: *fixture.wallet}
		fixture.service.Fabric = revFabric
		fixture.service.Gateway = revGW
		fixture.service.accessNow = func() time.Time { return now }

		if _, err := db.ExecContext(fixture.ctx, `UPDATE workspace.workspaces SET status='suspended', suspend_reason='unpaid_expiry' WHERE id='workspace-original'`); err != nil {
			t.Fatal(err)
		}
		offer := renewalOffer()
		offer.Quote.Id = "quote-revive-refund"
		offer.Quote.Purpose = api.QuotePurposeEnum_QUOTE_PURPOSE_ENUM_REVIVE
		offer.Quote.ExpiresAt = timestamppb.New(now.Add(time.Hour))
		fixture.catalog.offer = offer

		fixture.call.IdempotencyKey = "idem-revive-refund-1"
		op, err := fixture.service.ReviveWorkspace(fixture.ctx, &api.ReviveWorkspaceRpcRequest{
			Context: fixture.call, WorkspaceId: "workspace-original", Body: &api.ApplyQuoteRequest{QuoteId: "quote-revive-refund"},
		})
		if err != nil {
			t.Fatalf("ReviveWorkspace on Fabric rejection: %v", err)
		}
		if op.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_FAILED || revGW.debitCalls != 1 || revGW.refundCalls != 1 || revFabric.resumeCalls != 0 {
			t.Fatalf("expected bounded refund without resume: op=%+v debit=%d refund=%d resume=%d", op, revGW.debitCalls, revGW.refundCalls, revFabric.resumeCalls)
		}
	})
}
