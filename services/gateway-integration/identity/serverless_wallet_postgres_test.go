package identity_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/internal/ownerservice"
)

func TestServerlessRefundCumulativeCapPostgres(t *testing.T) {
	store := gatewayStoreSystem(t)
	ctx := t.Context()
	if _, err := store.DB().ExecContext(ctx, `INSERT INTO gateway.tenant_wallet_bindings(id,tenant_id,billing_sub2api_user_id,delegation_ref,verification_evidence_ref,bound_at) VALUES('binding','tenant','301','d','v',now())`); err != nil {
		t.Fatal(err)
	}
	charge := identity.WalletRecord{ID: "charge", TenantID: "tenant", WorkspaceID: "workspace", WalletBindingID: "binding", Kind: "charge", AmountUSDMicros: 100, BusinessKey: "charge", RequestFingerprint: "charge", Purpose: "serverless_ceiling"}
	if _, _, err := store.ReserveWalletOperation(ctx, charge); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SettleWalletOperation(ctx, "charge", "confirmed", "external-charge", "receipt-charge", ""); err != nil {
		t.Fatal(err)
	}
	record := func(id, kind string, amount int64) identity.WalletRecord {
		r := identity.WalletRecord{ID: id, TenantID: "tenant", WorkspaceID: "workspace", Kind: kind, AmountUSDMicros: amount, OriginalOperationID: "charge", BusinessKey: id, RequestFingerprint: id, RefundEntitlementRef: "entitlement"}
		switch kind {
		case "business_refund":
			r.ActorID, r.Reason, r.WorkspaceID = "operator", "business refund", ""
		case "stop_refund":
			r.Purpose = "serverless_stop_refund"
			r.RefundEntitlementSnapshot = []byte(`{"subscriptionPeriodId":"period","refundPolicyVersionId":"policy","confirmedStopActionReference":"entitlement"}`)
		}
		return r
	}
	wrong := record("wrong", "stop_refund", 10)
	wrong.WorkspaceID = "other"
	if _, _, err := store.ReserveWalletOperation(ctx, wrong); !errors.Is(err, identity.ErrGatewayWalletConflict) {
		t.Fatalf("foreign Workspace: %v", err)
	}
	stop := record("stop", "stop_refund", 40)
	stored, _, err := store.ReserveWalletOperation(ctx, stop)
	if err != nil {
		t.Fatal(err)
	}
	wire := identity.WalletOperationMessage(stored)
	if wire.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_STOP_REFUND || wire.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_STOP_REFUND || wire.GetOriginalChargeOperationId() != charge.ID {
		t.Fatal(wire)
	}
	if _, err := store.SettleWalletOperation(ctx, stop.ID, "unknown", "", "", ""); err != nil {
		t.Fatal(err)
	}

	// Each remaining route would fit by itself. The charge lock admits exactly one.
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, kind := range []string{"refund", "business_refund"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := store.ReserveWalletOperation(ctx, record(kind, kind, 40))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var winners, conflicts int
	for err := range results {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, identity.ErrGatewayWalletConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("winners=%d conflicts=%d", winners, conflicts)
	}
	if _, _, err := store.ReserveWalletOperation(ctx, record("over", "stop_refund", 21)); !errors.Is(err, identity.ErrGatewayWalletConflict) {
		t.Fatalf("over cap: %v", err)
	}
	if _, _, err := store.ReserveWalletOperation(ctx, record("exact", "stop_refund", 20)); err != nil {
		t.Fatal(err)
	}
	if replay, existing, err := store.ReserveWalletOperation(ctx, stop); err != nil || !existing || replay.Status != "unknown" {
		t.Fatalf("stop replay: %+v %v %v", replay, existing, err)
	}
}

func TestServerlessLifecycleGrantCloseoutPostgres(t *testing.T) {
	s, db, client, _ := system(t)
	raw, _ := login(t, client)
	session := owneridentity.SessionReference(raw)
	type continuation struct {
		action   api.AuthorizationActionEnum
		audience api.OwnerEnum
		peer     owneridentity.Service
		closeout bool
	}
	stop := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES, api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), true}
	archive := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES, api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), true}
	observe := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES, api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), true}
	drain := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY, api.OwnerEnum_OWNER_ENUM_SERVE, owneridentity.Serve.Service(), true}
	refund := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPPEDWORKSPACE, api.OwnerEnum_OWNER_ENUM_GATEWAY, owneridentity.Gateway.Service(), true}
	readWallet := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION, api.OwnerEnum_OWNER_ENUM_GATEWAY, owneridentity.Gateway.Service(), true}
	appendReceipt := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT, api.OwnerEnum_OWNER_ENUM_LEDGER, owneridentity.Ledger.Service(), true}
	preflight := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY, api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), false}
	start := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTFABRICRESOURCES, api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), false}
	restore := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREFABRICRESOURCES, api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), false}
	charge := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION, api.OwnerEnum_OWNER_ENUM_GATEWAY, owneridentity.Gateway.Service(), false}
	delivery := continuation{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORESERVEDELIVERY, api.OwnerEnum_OWNER_ENUM_SERVE, owneridentity.Serve.Service(), false}
	type accepted struct {
		action        api.AuthorizationActionEnum
		continuations []continuation
		grant         *api.AcceptedOperationGrant
		proof         *api.OwnerCommitEvidence
	}
	cases := []accepted{
		{action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE, continuations: []continuation{stop, drain, observe, refund, readWallet, appendReceipt}},
		{action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE, continuations: []continuation{archive, stop, observe, drain, appendReceipt}},
		{action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTWORKSPACE, continuations: []continuation{preflight, start, charge, delivery, readWallet}},
		{action: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREWORKSPACE, continuations: []continuation{preflight, restore, charge, delivery, readWallet}},
	}
	scope := &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-test"}}}
	verify := func(c accepted, suspended bool) {
		t.Helper()
		s.WorkspaceCommit = &workspaceCommitReader{actual: c.proof}
		for _, next := range c.continuations {
			request := workspaceContinuation(c.grant, next.audience, next.action)
			if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), next.peer), request); (!suspended || next.closeout) && err != nil || suspended && !next.closeout && status.Code(err) != codes.PermissionDenied {
				t.Fatalf("%v -> %v, suspended=%v: %v", c.action, next.action, suspended, err)
			}
			request.Resource.Id = proto.String("other-workspace")
			if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), next.peer), request); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("foreign Workspace %v -> %v: %v", c.action, next.action, err)
			}
		}
	}
	for i := range cases {
		c := &cases[i]
		request := &api.AuthorizationRequest{Scope: scope, ActorId: "101", SessionId: &session, AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, Action: c.action, Resource: &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace")}, RequestId: c.action.String()}
		d, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), request)
		if err != nil {
			t.Fatal(err)
		}
		c.proof = &api.OwnerCommitEvidence{Owner: d.AudienceOwner, OperationId: request.RequestId, ResourceId: "workspace", AcceptedInputDigest: "sha256:" + strings.Repeat("a", 64), CommittedVersion: 1, AcceptedAt: timestamppb.Now(), AuthorizationContextId: d.GetAuthorizationContextId(), ActorId: d.ActorId, Scope: scope, AcceptedAction: c.action, AuthorizationResource: d.Resource}
		s.WorkspaceCommit = &workspaceCommitReader{actual: c.proof}
		allowed := make([]api.AuthorizationActionEnum, 0, len(c.continuations))
		for _, next := range c.continuations {
			allowed = append(allowed, next.action)
		}
		c.grant, err = s.IssueAcceptedOperationGrant(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AcceptedOperationGrantRequest{AuthorizationContextId: d.GetAuthorizationContextId(), OwnerCommitEvidence: c.proof, AllowedActions: allowed})
		if err != nil {
			t.Fatal(err)
		}
		verify(*c, false)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE tenant.tenants SET status='suspended' WHERE id='tenant-test'`); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		verify(c, true)
	}
}

func TestServerlessRefundCommandPostgres(t *testing.T) {
	stub := &gatewayWalletStub{}
	s, db, cookie, console, workspace := coordinationSystem(t, stub)
	ctx := t.Context()
	issueGrant(t, db, "launch-grant", "op-1", "ws-1", "createworkspace")
	if _, err := console.BindWallet(ctx, &api.WalletBindingCommand{Context: platformCaller("bind", cookie), TargetTenantId: "tenant-coord", BillingSub2ApiUserId: "77", AuthorizationReceiptId: "bind-approval"}); err != nil {
		t.Fatal(err)
	}
	coverageStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	coverageEnd := coverageStart.AddDate(0, 0, 30)
	charge, err := workspace.Debit(ctx, &api.WalletDebitCommand{Context: grantedCaller("ceiling-charge", "launch-grant"), WorkspaceId: "ws-1", ObligationId: "op-1", QuoteAcceptanceId: "quote-acceptance", AmountUsdMicros: 100_000_000, Currency: "USD",
		Purpose:       api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_CEILING,
		CoverageStart: timestamppb.New(coverageStart), CoverageEnd: timestamppb.New(coverageEnd),
		CoverageStartMilliseconds: proto.Int64(coverageStart.UnixMilli()), CoverageEndMilliseconds: proto.Int64(coverageEnd.UnixMilli())})
	if err != nil {
		t.Fatal(err)
	}
	if charge.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_CEILING ||
		!charge.GetCoverageStart().AsTime().Equal(coverageStart) || !charge.GetCoverageEnd().AsTime().Equal(coverageEnd) {
		t.Fatalf("Gateway charge omitted accepted serverless coverage: %v", charge)
	}
	persistedCharge, err := s.GatewayStore.ReadWalletOperation(ctx, charge.GetId())
	if err != nil || persistedCharge.Purpose != "serverless_ceiling" || !persistedCharge.CoverageStart.Equal(coverageStart) || !persistedCharge.CoverageEnd.Equal(coverageEnd) {
		t.Fatalf("Gateway did not persist charge purpose and coverage: %+v err=%v", persistedCharge, err)
	}

	action := api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE
	session := owneridentity.SessionReference(cookie)
	decision, err := s.AuthorizeAction(ownerservice.WithPeerOwner(ctx, owneridentity.ConsoleBFF), &api.AuthorizationRequest{
		Scope: tenantScope("tenant-coord"), ActorId: "101", SessionId: &session, AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, Action: action, Resource: workspaceResource("ws-1"), RequestId: "stop",
	})
	if err != nil {
		t.Fatal(err)
	}
	commit := &api.OwnerCommitEvidence{Owner: decision.AudienceOwner, OperationId: "stop-op", ResourceId: "ws-1", AcceptedInputDigest: "sha256:" + strings.Repeat("a", 64), CommittedVersion: 1, AcceptedAt: timestamppb.Now(), AuthorizationContextId: decision.GetAuthorizationContextId(), ActorId: decision.ActorId, Scope: decision.Scope, AcceptedAction: action, AuthorizationResource: decision.Resource}
	s.WorkspaceCommit = coordinationCommit{evidence: commit}
	grant, err := s.IssueAcceptedOperationGrant(ownerservice.WithPeerOwner(ctx, owneridentity.Workspace.Service()), &api.AcceptedOperationGrantRequest{
		AuthorizationContextId: commit.GetAuthorizationContextId(), OwnerCommitEvidence: commit, AllowedActions: []api.AuthorizationActionEnum{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPPEDWORKSPACE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE tenant.tenants SET status='suspended' WHERE id='tenant-coord'`); err != nil {
		t.Fatal(err)
	}
	cmd := &api.WalletRefundCommand{Context: grantedCaller("stop-refund", grant.Id), WorkspaceId: "ws-1", OriginalWalletOperationId: charge.Id,
		AmountUsdMicros: 40_000_000, RefundPolicyVersionId: "refund-policy", SubscriptionPeriodId: "subscription-period", ConfirmedStopActionReference: proto.String("fabric-stop")}
	invalid := proto.Clone(cmd).(*api.WalletRefundCommand)
	invalid.ConfirmedDeletionReceiptId = "deletion"
	if _, err := workspace.Refund(ctx, invalid); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("double entitlement: %v", err)
	}
	refund, err := workspace.Refund(ctx, cmd)
	if err != nil || refund.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
		refund.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_STOP_REFUND ||
		refund.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_STOP_REFUND || refund.GetOriginalChargeOperationId() != charge.Id {
		t.Fatalf("stop refund=%v err=%v", refund, err)
	}
	for _, read := range []func() (*api.WalletOperation, error){
		func() (*api.WalletOperation, error) { return workspace.Refund(ctx, cmd) },
		func() (*api.WalletOperation, error) {
			return workspace.ReadWalletAction(ctx, &api.WalletReadbackRequest{Context: cmd.Context, WalletOperationId: refund.Id})
		},
	} {
		if got, err := read(); err != nil || !proto.Equal(got, refund) {
			t.Fatalf("readback=%v err=%v", got, err)
		}
	}
	persisted, err := s.GatewayStore.ReadWalletOperation(ctx, refund.Id)
	if err != nil || persisted.RefundEntitlementRef != "fabric-stop" || !strings.Contains(string(persisted.RefundEntitlementSnapshot), "subscription-period") {
		t.Fatalf("persisted stop entitlement: %+v err=%v", persisted, err)
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.adjustments != 2 || stub.applied != 2 {
		t.Fatalf("dispatches=%d applied=%d", stub.adjustments, stub.applied)
	}
}

func TestServerlessArchiveDownloadAndRetentionDerivationPostgres(t *testing.T) {
	s, db, client, _ := system(t)
	raw, _ := login(t, client)
	session := owneridentity.SessionReference(raw)
	scope := tenantScope("tenant-test")
	wsRes := workspaceResource("workspace")

	t.Run("interactive download link continues to Fabric GETFABRICARCHIVEDOWNLOADURL", func(t *testing.T) {
		downDec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), &api.AuthorizationRequest{
			Scope: scope, ActorId: "101", SessionId: &session,
			AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETARCHIVEDOWNLOADLINK,
			Resource:      wsRes, RequestId: "req-dl-base",
		})
		if err != nil {
			t.Fatal(err)
		}
		fabricReq := &api.AuthorizationRequest{
			Scope: scope, ActorId: "101", SessionId: &session,
			AuthorizationContextId: proto.String(downDec.GetAuthorizationContextId()),
			AudienceOwner:          api.OwnerEnum_OWNER_ENUM_FABRIC,
			Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETFABRICARCHIVEDOWNLOADURL,
			Resource:               wsRes, RequestId: "req-dl-fabric",
		}
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Fabric.Service()), fabricReq); err != nil {
			t.Fatalf("expected Fabric continuation allowed, got %v", err)
		}
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), fabricReq); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("expected non-Fabric peer denied, got %v", err)
		}
		wrongWs := proto.Clone(fabricReq).(*api.AuthorizationRequest)
		wrongWs.Resource = workspaceResource("other-workspace")
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Fabric.Service()), wrongWs); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("expected cross-workspace Fabric download denied, got %v", err)
		}
		missingCtx := proto.Clone(fabricReq).(*api.AuthorizationRequest)
		missingCtx.AuthorizationContextId = nil
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Fabric.Service()), missingCtx); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("expected missing context denied, got %v", err)
		}
		otherDec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), &api.AuthorizationRequest{
			Scope: scope, ActorId: "101", SessionId: &session,
			AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE,
			Resource:      wsRes, RequestId: "req-get-ws",
		})
		if err != nil {
			t.Fatal(err)
		}
		wrongOrig := proto.Clone(fabricReq).(*api.AuthorizationRequest)
		wrongOrig.AuthorizationContextId = proto.String(otherDec.GetAuthorizationContextId())
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Fabric.Service()), wrongOrig); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("expected GETWORKSPACE context denied for download, got %v", err)
		}
	})

	t.Run("CREATE/STOP/START/RESTORE derive ARCHIVEWORKSPACE usable after expiry", func(t *testing.T) {
		var lastDerived *api.AuthorizationDecision
		sources := []struct {
			action api.AuthorizationActionEnum
			res    *api.AuthorizationResource
		}{
			{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE, workspaceResource("")},
			{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE, wsRes},
			{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTWORKSPACE, wsRes},
			{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREWORKSPACE, wsRes},
		}
		for _, src := range sources {
			baseDec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), &api.AuthorizationRequest{
				Scope: scope, ActorId: "101", SessionId: &session,
				AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, Action: src.action, Resource: src.res,
				RequestId: "req-src-" + src.action.String(),
			})
			if err != nil {
				t.Fatalf("base %v: %v", src.action, err)
			}
			deriveReq := &api.AuthorizationRequest{
				Scope: scope, ActorId: "101", SessionId: &session,
				AuthorizationContextId: proto.String(baseDec.GetAuthorizationContextId()),
				AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
				Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE,
				Resource:               wsRes, RequestId: "req-derive-" + src.action.String(),
			}
			derived, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), deriveReq)
			if err != nil || derived.GetAuthorizationContextId() == "" || !derived.GetIssuedAt().IsValid() {
				t.Fatalf("derive %v -> ARCHIVEWORKSPACE: dec=%v err=%v", src.action, derived, err)
			}
			if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), deriveReq); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("non-Workspace peer %v: %v", src.action, err)
			}
			if src.res.GetId() != "" {
				wrongRes := proto.Clone(deriveReq).(*api.AuthorizationRequest)
				wrongRes.Resource = workspaceResource("other-workspace")
				if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), wrongRes); status.Code(err) != codes.PermissionDenied {
					t.Fatalf("cross-workspace derivation %v: %v", src.action, err)
				}
			}
			lastDerived = derived
		}
		// Expire both the interactive session and the short-lived decision, then verify delayed retention grant issuance.
		if _, err := db.ExecContext(t.Context(), `UPDATE tenant.sessions SET expires_at=now()-interval '1 minute'`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), `UPDATE tenant.authorization_contexts SET issued_at=issued_at-interval '2 minutes',expires_at=expires_at-interval '2 minutes' WHERE id=$1`, lastDerived.GetAuthorizationContextId()); err != nil {
			t.Fatal(err)
		}
		proof := &api.OwnerCommitEvidence{
			Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: "op-retention-1", ResourceId: "workspace",
			AcceptedInputDigest: "sha256:" + strings.Repeat("b", 64), CommittedVersion: 1,
			AcceptedAt: timestamppb.New(lastDerived.GetIssuedAt().AsTime().Add(-2 * time.Minute)), AuthorizationContextId: lastDerived.GetAuthorizationContextId(),
			ActorId: "101", Scope: scope, AcceptedAction: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE,
			AuthorizationResource: wsRes, ContinuationResources: []*api.AuthorizationResource{wsRes},
		}
		s.WorkspaceCommit = &workspaceCommitReader{actual: proof}
		grant, err := s.IssueAcceptedOperationGrant(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AcceptedOperationGrantRequest{
			AuthorizationContextId: lastDerived.GetAuthorizationContextId(),
			OwnerCommitEvidence:    proof,
			AllowedActions: []api.AuthorizationActionEnum{
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
			},
		})
		if err != nil || grant.GetId() == "" || grant.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE {
			t.Fatalf("expected delayed retention grant issuance after expiry, got grant=%v err=%v", grant, err)
		}
		_ = time.Now()
	})
}
