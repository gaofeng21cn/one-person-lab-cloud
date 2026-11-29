package identity

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

func TestRevalidateOriginalContextEnforcesExactBindingWithoutDB(t *testing.T) {
	baseReq := func() *api.AuthorizationRequest {
		return &api.AuthorizationRequest{
			Scope:         &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-1"}}},
			ActorId:       "actor-1",
			SessionId:     proto.String("sess-1"),
			AudienceOwner: api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE,
			Resource:      &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("ws-1")},
			RequestId:     "req-1",
		}
	}
	baseDecision := func() *api.AuthorizationDecision {
		return &api.AuthorizationDecision{
			Scope:             &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-1"}}},
			ActorId:           "actor-1",
			SessionId:         proto.String("sess-1"),
			AudienceOwner:     api.OwnerEnum_OWNER_ENUM_WORKSPACE,
			Action:            api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACE,
			Resource:          &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String("ws-1")},
			PermissionVersion: 3,
			ExpiresAt:         timestamppb.New(time.Now().Add(time.Minute)),
		}
	}

	got, err := revalidateOriginalContext(baseDecision(), baseReq(), 3)
	if err != nil {
		t.Fatalf("expected valid original decision to revalidate cleanly, got %v", err)
	}
	if got.GetResult() != api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED || got.GetIssuer() != api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY {
		t.Fatalf("unexpected revalidated decision metadata: result=%v issuer=%v", got.GetResult(), got.GetIssuer())
	}

	cases := []struct {
		name string
		prep func(*api.AuthorizationDecision, *api.AuthorizationRequest)
	}{
		{"permission_version_drift", func(d *api.AuthorizationDecision, _ *api.AuthorizationRequest) { d.PermissionVersion = 2 }},
		{"actor_mismatch", func(_ *api.AuthorizationDecision, r *api.AuthorizationRequest) { r.ActorId = "actor-2" }},
		{"session_mismatch", func(_ *api.AuthorizationDecision, r *api.AuthorizationRequest) { r.SessionId = proto.String("sess-2") }},
		{"scope_mismatch", func(_ *api.AuthorizationDecision, r *api.AuthorizationRequest) {
			r.Scope = &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-2"}}}
		}},
		{"expired_decision", func(d *api.AuthorizationDecision, _ *api.AuthorizationRequest) { d.ExpiresAt = timestamppb.New(time.Now().Add(-time.Second)) }},
		{"different_action", func(_ *api.AuthorizationDecision, r *api.AuthorizationRequest) {
			r.Action = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE
		}},
		{"different_resource", func(_ *api.AuthorizationDecision, r *api.AuthorizationRequest) { r.Resource.Id = proto.String("ws-2") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := baseDecision()
			r := baseReq()
			tc.prep(d, r)
			if out, err := revalidateOriginalContext(d, r, 3); status.Code(err) != codes.PermissionDenied || out != nil {
				t.Fatalf("case %s expected PermissionDenied/nil, got out=%v err=%v", tc.name, out, err)
			}
		})
	}
}
