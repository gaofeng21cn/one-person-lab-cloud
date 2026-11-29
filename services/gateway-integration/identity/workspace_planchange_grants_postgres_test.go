package identity_test

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/internal/ownerservice"
)

func planChangeGrantSystem(t *testing.T, acceptedAction api.AuthorizationActionEnum) (*identity.Service, string, *api.AuthorizationDecision, *api.OwnerCommitEvidence) {
	t.Helper()
	s, _, client, _ := system(t)
	raw, _ := login(t, client)
	ref := owneridentity.SessionReference(raw)
	wsRes := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace-resize-1")}
	req := &api.AuthorizationRequest{
		Scope:         &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-test"}}},
		ActorId:       "101",
		SessionId:     &ref,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:        acceptedAction,
		Resource:      wsRes,
		RequestId:     "req-" + acceptedAction.String(),
	}
	var d *api.AuthorizationDecision
	var err error
	if acceptedAction == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE {
		d, err = s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), req)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		// EXECUTESCHEDULEDPLANCHANGE originates from Workspace background execution context.
		if _, err := s.DB.ExecContext(t.Context(), `
			INSERT INTO tenant.authorization_contexts
			(id,scope_type,tenant_id,actor_id,session_id,permission_version,audience_owner,action,resource_kind,resource_id,issuer,issued_at,expires_at)
			VALUES('ctx-sched-1','tenant','tenant-test','101',$1,1,'workspace','EXECUTESCHEDULEDPLANCHANGE','workspace','workspace-resize-1','cloud_identity',now()-interval '1 second',now()+interval '1 hour')`,
			ref); err != nil {
			t.Fatal(err)
		}
		d = &api.AuthorizationDecision{
			AuthorizationContextId: proto.String("ctx-sched-1"),
			Scope:                  req.Scope,
			ActorId:                req.ActorId,
			AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			Action:                 acceptedAction,
			Resource:               wsRes,
			PermissionVersion:      1,
			IssuedAt:               timestamppb.Now(),
		}
	}
	proof := &api.OwnerCommitEvidence{
		Owner:                  api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId:            "op-pc-" + acceptedAction.String(),
		ResourceId:             "plan-change-1",
		AcceptedInputDigest:    "sha256:" + strings.Repeat("c", 64),
		CommittedVersion:       1,
		AcceptedAt:             timestamppb.Now(),
		AuthorizationContextId: d.GetAuthorizationContextId(),
		ActorId:                req.ActorId,
		Scope:                  req.Scope,
		AcceptedAction:         acceptedAction,
		AuthorizationResource:  proto.Clone(wsRes).(*api.AuthorizationResource),
		ContinuationResources: []*api.AuthorizationResource{
			proto.Clone(wsRes).(*api.AuthorizationResource),
			{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_SUBSCRIPTION, Id: proto.String("sub-resize-1")},
		},
	}
	s.WorkspaceCommit = &workspaceCommitReader{actual: proof}
	return s, ref, d, proof
}

func planChangeAudience(action api.AuthorizationActionEnum) (api.OwnerEnum, owneridentity.Service) {
	switch action {
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES:
		return api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service()
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION:
		return api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG, owneridentity.ResourceCatalog.Service()
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT:
		return api.OwnerEnum_OWNER_ENUM_LEDGER, owneridentity.Ledger.Service()
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE:
		return api.OwnerEnum_OWNER_ENUM_SERVE, owneridentity.Serve.Service()
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEPLANCHANGESUPPLEMENT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DEBITSCHEDULEDPERIOD,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION:
		return api.OwnerEnum_OWNER_ENUM_GATEWAY, owneridentity.Gateway.Service()
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READNEXTPERIODOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READRENEWALCONSENT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE:
		return api.OwnerEnum_OWNER_ENUM_WORKSPACE, owneridentity.Workspace.Service()
	default:
		return api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service()
	}
}

func TestWorkspacePlanChangeResizeGrantAndCloseoutBoundaryPostgres(t *testing.T) {
	// 1. RESIZEWORKSPACE grant + continuation surfaces + cross-workspace rejection + closeout fence.
	s, _, d, proof := planChangeGrantSystem(t, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE)
	resizeAllowed := []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEPLANCHANGESUPPLEMENT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE,
	}
	grant, err := s.IssueAcceptedOperationGrant(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AcceptedOperationGrantRequest{
		AuthorizationContextId: d.GetAuthorizationContextId(),
		OwnerCommitEvidence:    proto.Clone(proof).(*api.OwnerCommitEvidence),
		AllowedActions:         resizeAllowed,
	})
	if err != nil {
		t.Fatalf("IssueAcceptedOperationGrant(RESIZEWORKSPACE): %v", err)
	}
	if grant.GetResourceId() != "plan-change-1" {
		t.Fatalf("expected grant ResourceId=plan-change-1, got %q", grant.GetResourceId())
	}

	wsResource := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace-resize-1")}
	for _, action := range resizeAllowed {
		owner, peer := planChangeAudience(action)
		req := &api.AuthorizationRequest{
			Scope:                    grant.GetScope(),
			ActorId:                  grant.GetActorId(),
			AcceptedOperationGrantId: &grant.Id,
			AudienceOwner:            owner,
			Action:                   action,
			Resource:                 proto.Clone(wsResource).(*api.AuthorizationResource),
			RequestId:                "req-" + action.String(),
		}
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), peer), req); err != nil {
			t.Fatalf("resize continuation %s denied: %v", action, err)
		}
		wrong := proto.Clone(req).(*api.AuthorizationRequest)
		wrong.Resource.Id = proto.String("workspace-other")
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), peer), wrong); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("resize grant crossed workspace boundary for %s: %v", action, err)
		}
	}

	// Launch / delete / wrong action must stay denied.
	for _, forbidden := range []struct {
		owner  api.OwnerEnum
		peer   owneridentity.Service
		action api.AuthorizationActionEnum
	}{
		{api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PROVISIONACCEPTEDRESOURCES},
		{api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEACCEPTEDRESOURCES},
	} {
		req := &api.AuthorizationRequest{
			Scope: grant.GetScope(), ActorId: grant.GetActorId(), AcceptedOperationGrantId: &grant.Id,
			AudienceOwner: forbidden.owner, Action: forbidden.action,
			Resource: proto.Clone(wsResource).(*api.AuthorizationResource), RequestId: "req-forbid",
		}
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), forbidden.peer), req); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("resize grant admitted forbidden action %s: %v", forbidden.action, err)
		}
	}

	// Suspend Tenant -> closeout mode allows compensation/readback/evidence, denies new charges/mutations.
	if _, err := s.DB.ExecContext(t.Context(), `UPDATE tenant.tenants SET status='suspended' WHERE id='tenant-test'`); err != nil {
		t.Fatal(err)
	}
	for _, allowedCloseout := range []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	} {
		owner, peer := planChangeAudience(allowedCloseout)
		req := &api.AuthorizationRequest{
			Scope: grant.GetScope(), ActorId: grant.GetActorId(), AcceptedOperationGrantId: &grant.Id,
			AudienceOwner: owner, Action: allowedCloseout,
			Resource: proto.Clone(wsResource).(*api.AuthorizationResource), RequestId: "closeout-ok",
		}
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), peer), req); err != nil {
			t.Fatalf("closeout denied %s: %v", allowedCloseout, err)
		}
	}
	for _, deniedCloseout := range []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEPLANCHANGESUPPLEMENT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE,
	} {
		owner, peer := planChangeAudience(deniedCloseout)
		req := &api.AuthorizationRequest{
			Scope: grant.GetScope(), ActorId: grant.GetActorId(), AcceptedOperationGrantId: &grant.Id,
			AudienceOwner: owner, Action: deniedCloseout,
			Resource: proto.Clone(wsResource).(*api.AuthorizationResource), RequestId: "closeout-deny",
		}
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), peer), req); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("closeout allowed mutating action %s: %v", deniedCloseout, err)
		}
	}
}

func TestWorkspacePlanChangeScheduledGrantWithConsentPostgres(t *testing.T) {
	// 2. EXECUTESCHEDULEDPLANCHANGE grant with ReadRenewalConsent verification.
	wsResource := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace-resize-1")}
	s2, _, d2, proof2 := planChangeGrantSystem(t, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE)
	schedAllowed := []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DEBITSCHEDULEDPERIOD,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READNEXTPERIODOBLIGATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READRENEWALCONSENT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE,
	}
	consentReader := &stubRenewalConsentReadback{readback: &api.RenewalConsentReadback{
		SubscriptionId: "sub-resize-1", ConsentId: "rconsent-sched-1", Active: true, Outcome: api.Observation_OBSERVATION_CONFIRMED,
	}}
	s2.WorkspaceAuthReadback = consentReader
	schedGrant, err := s2.IssueAcceptedOperationGrant(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AcceptedOperationGrantRequest{
		AuthorizationContextId: d2.GetAuthorizationContextId(),
		OwnerCommitEvidence:    proto.Clone(proof2).(*api.OwnerCommitEvidence),
		AllowedActions:         schedAllowed,
		RenewalConsentId:       proto.String("rconsent-sched-1"),
		SubscriptionPeriodId:   proto.String("period-sched-1"),
	})
	if err != nil || consentReader.calls != 1 || consentReader.last.GetSubscriptionId() != "sub-resize-1" {
		t.Fatalf("IssueAcceptedOperationGrant(EXECUTESCHEDULEDPLANCHANGE): grant=%v err=%v calls=%d last=%v", schedGrant, err, consentReader.calls, consentReader.last)
	}
	for _, action := range []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DEBITSCHEDULEDPERIOD,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE,
	} {
		owner, peer := planChangeAudience(action)
		if _, err := s2.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), peer), &api.AuthorizationRequest{
			Scope: schedGrant.GetScope(), ActorId: schedGrant.GetActorId(), AcceptedOperationGrantId: &schedGrant.Id,
			AudienceOwner: owner, Action: action,
			Resource: proto.Clone(wsResource).(*api.AuthorizationResource), RequestId: "sched-ok",
		}); err != nil {
			t.Fatalf("scheduled continuation %s denied: %v", action, err)
		}
	}
}

func TestWorkspacePlanChangeDeletionSupplementGrantCloseoutPostgres(t *testing.T) {
	// 3. DELETEWORKSPACE grant admits REFUNDSUPPLEMENTONDELETION & APPENDPLANCHANGEEVIDENCE including in closeout mode.
	s3, _, d3, proof3 := deletionGrantFixture(t)
	delGrant, err := s3.IssueAcceptedOperationGrant(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AcceptedOperationGrantRequest{
		AuthorizationContextId: d3.GetAuthorizationContextId(),
		OwnerCommitEvidence:    proto.Clone(proof3).(*api.OwnerCommitEvidence),
		AllowedActions: []api.AuthorizationActionEnum{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEACCEPTEDRESOURCES,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDCONFIRMEDDELETION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSUPPLEMENTONDELETION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
		},
	})
	if err != nil {
		t.Fatalf("IssueAcceptedOperationGrant(DELETEWORKSPACE): %v", err)
	}
	if _, err := s3.DB.ExecContext(t.Context(), `UPDATE tenant.tenants SET status='suspended' WHERE id='tenant-test'`); err != nil {
		t.Fatal(err)
	}
	delRes := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(delGrant.GetResourceId())}
	for _, item := range []struct {
		owner  api.OwnerEnum
		peer   owneridentity.Service
		action api.AuthorizationActionEnum
	}{
		{api.OwnerEnum_OWNER_ENUM_GATEWAY, owneridentity.Gateway.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSUPPLEMENTONDELETION},
		{api.OwnerEnum_OWNER_ENUM_LEDGER, owneridentity.Ledger.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE},
		{api.OwnerEnum_OWNER_ENUM_WORKSPACE, owneridentity.Workspace.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE},
	} {
		if _, err := s3.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), item.peer), &api.AuthorizationRequest{
			Scope: delGrant.GetScope(), ActorId: delGrant.GetActorId(), AcceptedOperationGrantId: &delGrant.Id,
			AudienceOwner: item.owner, Action: item.action,
			Resource: proto.Clone(delRes).(*api.AuthorizationResource), RequestId: "del-d17-ok",
		}); err != nil {
			t.Fatalf("deletion closeout denied %s: %v", item.action, err)
		}
	}
}

func deletionGrantFixture(t *testing.T) (*identity.Service, string, *api.AuthorizationDecision, *api.OwnerCommitEvidence) {
	t.Helper()
	s, _, client, _ := system(t)
	raw, _ := login(t, client)
	ref := owneridentity.SessionReference(raw)
	wsRes := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace-del-d17")}
	req := &api.AuthorizationRequest{
		Scope:         &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-test"}}},
		ActorId:       "101",
		SessionId:     &ref,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEWORKSPACE,
		Resource:      wsRes,
		RequestId:     "req-del-d17",
	}
	d, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), req)
	if err != nil {
		t.Fatal(err)
	}
	proof := &api.OwnerCommitEvidence{
		Owner:                  api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId:            "op-del-d17",
		ResourceId:             "workspace-del-d17",
		AcceptedInputDigest:    "sha256:" + strings.Repeat("d", 64),
		CommittedVersion:       1,
		AcceptedAt:             timestamppb.Now(),
		AuthorizationContextId: d.GetAuthorizationContextId(),
		ActorId:                req.ActorId,
		Scope:                  req.Scope,
		AcceptedAction:         req.Action,
		AuthorizationResource:  proto.Clone(wsRes).(*api.AuthorizationResource),
		ContinuationResources: []*api.AuthorizationResource{
			proto.Clone(wsRes).(*api.AuthorizationResource),
		},
	}
	s.WorkspaceCommit = &workspaceCommitReader{actual: proof}
	return s, ref, d, proof
}

func TestCreateQuoteInteractiveContinuationForResizeReadbacksPostgres(t *testing.T) {
	s, _, client, _ := system(t)
	raw, _ := login(t, client)
	ref := owneridentity.SessionReference(raw)
	scope := &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-test"}}}
	catRes := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG}
	quoteDec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), &api.AuthorizationRequest{
		Scope:         scope,
		ActorId:       "101",
		SessionId:     &ref,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEQUOTE,
		Resource:      catRes,
		RequestId:     "req-createquote-1",
	})
	if err != nil {
		t.Fatalf("AuthorizeAction(CREATEQUOTE): %v", err)
	}
	wsRes := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace-resize-q1")}

	for _, allowed := range []struct {
		owner  api.OwnerEnum
		peer   owneridentity.Service
		action api.AuthorizationActionEnum
	}{
		{api.OwnerEnum_OWNER_ENUM_WORKSPACE, owneridentity.Workspace.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE},
		{api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION},
		{api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service(), api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN},
	} {
		dec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), allowed.peer), &api.AuthorizationRequest{
			Scope:                  scope,
			ActorId:                "101",
			SessionId:              &ref,
			AuthorizationContextId: proto.String(quoteDec.GetAuthorizationContextId()),
			AudienceOwner:          allowed.owner,
			Action:                 allowed.action,
			Resource:               proto.Clone(wsRes).(*api.AuthorizationResource),
			RequestId:              "req-cont-" + allowed.action.String(),
		})
		if err != nil || dec.GetResult() != api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED {
			t.Fatalf("expected CREATEQUOTE continuation %s allowed, got dec=%v err=%v", allowed.action, dec, err)
		}
	}

	// Standalone interactive call without AuthorizationContextId must be denied.
	if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AuthorizationRequest{
		Scope:         scope,
		ActorId:       "101",
		SessionId:     &ref,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE,
		Resource:      proto.Clone(wsRes).(*api.AuthorizationResource),
		RequestId:     "req-noctx",
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected standalone READSUBSCRIPTIONPLANSTATE PermissionDenied, got %v", err)
	}

	// Empty workspace ID or wrong caller or mutating action under CREATEQUOTE continuation must be denied.
	for _, tc := range []struct {
		name  string
		peer  owneridentity.Service
		owner api.OwnerEnum
		act   api.AuthorizationActionEnum
		res   *api.AuthorizationResource
	}{
		{"wrong_caller", owneridentity.Fabric.Service(), api.OwnerEnum_OWNER_ENUM_WORKSPACE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE, wsRes},
		{"write_action", owneridentity.Fabric.Service(), api.OwnerEnum_OWNER_ENUM_FABRIC, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES, wsRes},
		{"empty_ws_id", owneridentity.Fabric.Service(), api.OwnerEnum_OWNER_ENUM_FABRIC, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION, &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE}},
	} {
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), tc.peer), &api.AuthorizationRequest{
			Scope:                  scope,
			ActorId:                "101",
			SessionId:              &ref,
			AuthorizationContextId: proto.String(quoteDec.GetAuthorizationContextId()),
			AudienceOwner:          tc.owner,
			Action:                 tc.act,
			Resource:               proto.Clone(tc.res).(*api.AuthorizationResource),
			RequestId:              "req-deny-" + tc.name,
		}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: expected PermissionDenied, got %v", tc.name, err)
		}
	}

	// GETQUOTE context must not authorize resize readback continuations.
	getQuoteDec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), &api.AuthorizationRequest{
		Scope:         scope,
		ActorId:       "101",
		SessionId:     &ref,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
		Resource:      proto.Clone(catRes).(*api.AuthorizationResource),
		RequestId:     "req-getquote-1",
	})
	if err != nil {
		t.Fatalf("AuthorizeAction(GETQUOTE): %v", err)
	}
	if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AuthorizationRequest{
		Scope:                  scope,
		ActorId:                "101",
		SessionId:              &ref,
		AuthorizationContextId: proto.String(getQuoteDec.GetAuthorizationContextId()),
		AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE,
		Resource:               proto.Clone(wsRes).(*api.AuthorizationResource),
		RequestId:              "req-getquote-deny",
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected GETQUOTE continuation denied, got %v", err)
	}

	// RESIZEWORKSPACE context derives EXECUTESCHEDULEDPLANCHANGE only for Workspace peer on same workspace.
	resizeDec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), &api.AuthorizationRequest{
		Scope:         scope,
		ActorId:       "101",
		SessionId:     &ref,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE,
		Resource:      proto.Clone(wsRes).(*api.AuthorizationResource),
		RequestId:     "req-resize-sched-base",
	})
	if err != nil {
		t.Fatalf("AuthorizeAction(RESIZEWORKSPACE): %v", err)
	}
	schedDec, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AuthorizationRequest{
		Scope:                  scope,
		ActorId:                "101",
		SessionId:              &ref,
		AuthorizationContextId: proto.String(resizeDec.GetAuthorizationContextId()),
		AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE,
		Resource:               proto.Clone(wsRes).(*api.AuthorizationResource),
		RequestId:              "req-resize-sched-derive",
	})
	if err != nil || schedDec.GetAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE || schedDec.GetAuthorizationContextId() == "" {
		t.Fatalf("expected Workspace RESIZEWORKSPACE->EXECUTESCHEDULEDPLANCHANGE derivation, got %v err=%v", schedDec, err)
	}
	if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), &api.AuthorizationRequest{
		Scope:                  scope,
		ActorId:                "101",
		SessionId:              &ref,
		AuthorizationContextId: proto.String(resizeDec.GetAuthorizationContextId()),
		AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE,
		Resource:               proto.Clone(wsRes).(*api.AuthorizationResource),
		RequestId:              "req-resize-sched-bff-deny",
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected non-Workspace EXECUTESCHEDULEDPLANCHANGE derivation denied, got %v", err)
	}
	if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service()), &api.AuthorizationRequest{
		Scope:                  scope,
		ActorId:                "101",
		SessionId:              &ref,
		AuthorizationContextId: proto.String(resizeDec.GetAuthorizationContextId()),
		AudienceOwner:          api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		Action:                 api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE,
		Resource:               &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace-other")},
		RequestId:              "req-resize-sched-ws-deny",
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected cross-workspace EXECUTESCHEDULEDPLANCHANGE derivation denied, got %v", err)
	}
}
