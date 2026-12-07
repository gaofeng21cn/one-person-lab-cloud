package identity

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/featurecatalog"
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
		{"expired_decision", func(d *api.AuthorizationDecision, _ *api.AuthorizationRequest) {
			d.ExpiresAt = timestamppb.New(time.Now().Add(-time.Second))
		}},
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

func TestRequiredFeatureForAuthorizedActionDecoupling(t *testing.T) {
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_CAPABILITY, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPUBLISHERNAMESPACE); got != "" {
		t.Fatalf("operatorPrivilegeAction must stay uncoupled from feature gates, got %q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_CAPABILITY, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPACKAGES); got != featurecatalog.AgentPublishing {
		t.Fatalf("capability list packages feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_BUILD, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEBUILD); got != featurecatalog.AgentPublishing {
		t.Fatalf("build create feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_WORKSPACE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWORKSPACES); got != featurecatalog.WorkspacesAndAgents {
		t.Fatalf("workspace list feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REGISTERRUNTIMEVERSION); got != featurecatalog.RuntimeCatalogManagement {
		t.Fatalf("register runtime version feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS); got != featurecatalog.WorkspacesAndAgents {
		t.Fatalf("list runtime versions feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_LEDGER, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECEIPTS); got != featurecatalog.BillingAndReceipts {
		t.Fatalf("list receipts feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_GATEWAY, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWALLET); got != "" {
		t.Fatalf("core wallet read should not be feature-blocked, got %q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_GATEWAY, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYKEYS); got != featurecatalog.GatewayAPIKeys {
		t.Fatalf("personal keys feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_GATEWAY, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ADJUSTTENANTWALLET); got != featurecatalog.TenantGovernance {
		t.Fatalf("wallet adjustment feature=%q", got)
	}
	if got := requiredFeatureForAuthorizedAction(api.OwnerEnum_OWNER_ENUM_TENANT, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORACCOUNTS); got != "" {
		t.Fatalf("operator accounts read should remain unblocked, got %q", got)
	}

	svc := &Service{}
	svc.ConfigureFeatureFlags(func(key string) string {
		if key == featurecatalog.EnvVar(featurecatalog.WorkspacesAndAgents) {
			return "false"
		}
		return ""
	})
	if err := svc.requireFeature(context.Background(), featurecatalog.AgentPublishing); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition for suppressed agent_publishing, got %v", err)
	}
}

func TestCleanupProtectsEveryOwnerCommitAction(t *testing.T) {
	service := &Service{}
	expected := map[string]bool{}
	for owner := range api.OwnerEnum_name {
		for action := range api.AuthorizationActionEnum_name {
			_, commit, _ := service.grantOwner(api.OwnerEnum(owner), api.AuthorizationActionEnum(action))
			if commit != 0 {
				expected[actionName(commit)] = true
			}
		}
	}
	_, predicate, found := strings.Cut(cleanupExpiredAuthorizationContextsSQL, "action NOT IN (")
	list, _, closed := strings.Cut(predicate, ")")
	if !found || !closed || len(expected) != 13 {
		t.Fatalf("cleanup predicate missing or grantOwner returned %d commit actions", len(expected))
	}
	for _, quoted := range strings.Split(list, ",") {
		action := strings.Trim(strings.TrimSpace(quoted), "'")
		if !expected[action] {
			t.Fatalf("unexpected or repeated excluded action %q", action)
		}
		delete(expected, action)
	}
	if len(expected) != 0 {
		t.Fatalf("owner commit actions exposed to cleanup: %v", expected)
	}
}
