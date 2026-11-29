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

// stopGrantSystem issues the accepted stop obligation of a Workspace and returns
// the grant together with the authorization context that backs it.
//
// The stop originates from the Workspace owner's own lifecycle execution rather
// than from an interactive session, so its authorization context is bound
// directly, exactly as the scheduled plan change's context is.
func stopGrantSystem(t *testing.T) (*identity.Service, string, *api.OwnerCommitEvidence) {
	t.Helper()
	s, _, client, _ := system(t)
	raw, _ := login(t, client)
	ref := owneridentity.SessionReference(raw)
	workspaceResource := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("workspace-stop-1")}
	if _, err := s.DB.ExecContext(t.Context(), `
		INSERT INTO tenant.authorization_contexts
		(id,scope_type,tenant_id,actor_id,session_id,permission_version,audience_owner,action,resource_kind,resource_id,issuer,issued_at,expires_at)
		VALUES('ctx-stop-1','tenant','tenant-test','101',$1,1,'workspace','STOPACCEPTEDRESOURCES','workspace','workspace-stop-1','cloud_identity',now()-interval '1 second',now()+interval '1 hour')`,
		ref); err != nil {
		t.Fatal(err)
	}
	proof := &api.OwnerCommitEvidence{
		Owner:                  api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		OperationId:            "op-stop-1",
		ResourceId:             "workspace-stop-1",
		AcceptedInputDigest:    "sha256:" + strings.Repeat("d", 64),
		CommittedVersion:       1,
		AcceptedAt:             timestamppb.Now(),
		AuthorizationContextId: "ctx-stop-1",
		ActorId:                "101",
		Scope:                  &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-test"}}},
		AcceptedAction:         api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES,
		AuthorizationResource:  proto.Clone(workspaceResource).(*api.AuthorizationResource),
	}
	s.WorkspaceCommit = &workspaceCommitReader{actual: proof}
	return s, ref, proof
}

// stopAudience is the owner each stop action is addressed to: the accepted
// resources are Fabric's, the settlement of the unused days is the Gateway
// wallet's and the receipt is the Ledger's.
func stopAudience(action api.AuthorizationActionEnum) (api.OwnerEnum, owneridentity.Service) {
	switch action {
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES:
		return api.OwnerEnum_OWNER_ENUM_FABRIC, owneridentity.Fabric.Service()
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPREFUND:
		return api.OwnerEnum_OWNER_ENUM_GATEWAY, owneridentity.Gateway.Service()
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT:
		return api.OwnerEnum_OWNER_ENUM_LEDGER, owneridentity.Ledger.Service()
	default:
		return api.OwnerEnum_OWNER_ENUM_CAPABILITY, owneridentity.Capability.Service()
	}
}

// TestStopWorkspaceGrantCarriesTheStopSurface proves the accepted stop
// obligation is granted to the Workspace owner with the canonical stop surface:
// the resources are stopped, started again on a revive and released on a purge,
// the unused days of a prepaid deposit are settled through the Gateway, and the
// receipt is appended to the Ledger.
//
// A foreign owner, a foreign audience and an unrelated Workspace stay refused,
// so the grant cannot be replayed outside the Workspace it names.
func TestStopWorkspaceGrantCarriesTheStopSurface(t *testing.T) {
	s, _, proof := stopGrantSystem(t)
	wsCtx := ownerservice.WithPeerOwner(t.Context(), owneridentity.Workspace.Service())

	stopSurface := []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPREFUND,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	}
	grant, err := s.IssueAcceptedOperationGrant(wsCtx, &api.AcceptedOperationGrantRequest{
		AuthorizationContextId: "ctx-stop-1",
		OwnerCommitEvidence:    proof,
		AllowedActions:         stopSurface,
	})
	if err != nil {
		t.Fatalf("IssueAcceptedOperationGrant(STOPACCEPTEDRESOURCES): %v", err)
	}
	if grant.GetAcceptedOperationOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
		grant.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPACCEPTEDRESOURCES ||
		grant.GetResourceId() != "workspace-stop-1" {
		t.Fatalf("the stop grant lost its Workspace owner/action/resource: %+v", grant)
	}
	if len(grant.GetAllowedActions()) != len(stopSurface) {
		t.Fatalf("the stop grant carried %d actions, want %d", len(grant.GetAllowedActions()), len(stopSurface))
	}

	// The stop obligation may not carry a launch, a deletion or a renewal write:
	// those belong to other accepted operations and would let a stop provision,
	// release the Workspace or charge it again.
	for _, forbidden := range []api.AuthorizationActionEnum{
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PROVISIONACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWACCEPTEDRESOURCES,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	} {
		if _, err := s.IssueAcceptedOperationGrant(wsCtx, &api.AcceptedOperationGrantRequest{
			AuthorizationContextId: "ctx-stop-1",
			OwnerCommitEvidence:    proof,
			AllowedActions:         []api.AuthorizationActionEnum{forbidden},
		}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("the stop grant accepted the foreign action %s: %v", forbidden, err)
		}
	}

	continuation := func(owner api.OwnerEnum, action api.AuthorizationActionEnum) *api.AuthorizationRequest {
		return &api.AuthorizationRequest{
			Scope:                    grant.GetScope(),
			ActorId:                  grant.GetActorId(),
			AcceptedOperationGrantId: proto.String(grant.GetId()),
			AudienceOwner:            owner,
			Action:                   action,
			Resource:                 &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(grant.GetResourceId())},
			RequestId:                "continue-stop",
		}
	}
	for _, action := range stopSurface {
		owner, peer := stopAudience(action)
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), peer), continuation(owner, action)); err != nil {
			t.Fatalf("the stop continuation %s was denied: %v", action, err)
		}
		// A foreign peer may not spend the stop grant.
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.ConsoleBFF), continuation(owner, action)); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("a foreign peer used the stop grant for %s: %v", action, err)
		}
		// The action may not be addressed to an owner that does not own it.
		wrongAudience := continuation(owner, action)
		wrongAudience.AudienceOwner = api.OwnerEnum_OWNER_ENUM_CAPABILITY
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), owneridentity.Capability.Service()), wrongAudience); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("the stop action %s reached a foreign owner: %v", action, err)
		}
		// The grant stays bound to the Workspace it names.
		wrongResource := continuation(owner, action)
		wrongResource.Resource.Id = proto.String("unrelated-workspace")
		if _, err := s.AuthorizeAction(ownerservice.WithPeerOwner(t.Context(), peer), wrongResource); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("the stop grant escaped its Workspace for %s: %v", action, err)
		}
	}
}
