package identity

import (
	"testing"

	api "opl-cloud/packages/contracts/go/api"
)

func policyFor(t *testing.T, action string) actionPolicy {
	t.Helper()
	value, ok := api.AuthorizationActionEnum_value["AUTHORIZATION_ACTION_ENUM_"+action]
	if !ok {
		t.Fatalf("action %s is not in the wire contract", action)
	}
	policy, ok := actions[api.AuthorizationActionEnum(value)]
	if !ok {
		t.Fatalf("the policy has no row for %s", action)
	}
	return policy
}

func TestMemberCanReadEffectiveBuildPolicyButCannotWriteIt(t *testing.T) {
	read, write := policyFor(t, "GETBUILDRUNTIMEPOLICY"), policyFor(t, "SETBUILDRUNTIMEPOLICY")
	if read.owner != api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL || !permitted(read, "member", false) {
		t.Fatal("catalog member cannot read the Runtime Control effective defaults")
	}
	for _, role := range []string{"member", "admin", "owner"} {
		if permitted(write, role, false) {
			t.Fatalf("tenant role %s may change platform Build policy", role)
		}
	}
	if !permitted(write, "", true) || !permitted(read, "", true) {
		t.Fatal("platform administrator policy authority was removed")
	}
}

// TestGeneratedPolicyCoversAssignedOwners fixes the generated surface to the
// contract's per-owner operation counts and to the exact audience/role of the
// operations the coordinator assigned. A hand-added row, a missing owner or a
// changed role changes the surface this asserts, so the table cannot drift from
// the single canonical permission source.
func TestGeneratedPolicyCoversAssignedOwners(t *testing.T) {
	counts := map[api.OwnerEnum]int{}
	for action, policy := range actions {
		if action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UNSPECIFIED {
			t.Fatal("the policy contains the unspecified action")
		}
		if policy.owner == api.OwnerEnum_OWNER_ENUM_UNSPECIFIED || len(policy.roles) == 0 {
			t.Fatalf("%v has no audience or no role", action)
		}
		for _, role := range policy.roles {
			if role == "" {
				t.Fatalf("%v has an empty role", action)
			}
		}
		counts[policy.owner]++
	}
	for owner, want := range map[api.OwnerEnum]int{
		api.OwnerEnum_OWNER_ENUM_CAPABILITY:       25,
		api.OwnerEnum_OWNER_ENUM_BUILD:            5,
		api.OwnerEnum_OWNER_ENUM_TENANT:           48,
		api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL:  5,
		api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG: 14,
		api.OwnerEnum_OWNER_ENUM_SERVE:            7,
		api.OwnerEnum_OWNER_ENUM_WORKSPACE:        29,
		api.OwnerEnum_OWNER_ENUM_FABRIC:           1,
		api.OwnerEnum_OWNER_ENUM_GATEWAY:          16,
		api.OwnerEnum_OWNER_ENUM_LEDGER:           5,
	} {
		if counts[owner] != want {
			t.Fatalf("owner %v has %d policy rows, expected %d", owner, counts[owner], want)
		}
	}
	if len(counts) != 10 {
		t.Fatalf("the policy names %d owners, expected 10", len(counts))
	}
}

// TestGeneratedPolicyAudienceAndRoles pins the audience and roles of the
// operations the resource catalog and Serve work packages asked this owner to
// authorize. A platform administrator action must stay platform-scoped and never
// be granted to a tenant role, and a member read must stay tenant-scoped.
func TestGeneratedPolicyAudienceAndRoles(t *testing.T) {
	for _, action := range []string{
		"CREATECOMPUTEPLAN", "SETCOMPUTEPLANAVAILABILITY", "CREATESTORAGEPLAN", "SETSTORAGEPLANAVAILABILITY",
		"LISTPRICEPOLICYVERSIONS", "CREATEPRICEPOLICYVERSION", "LISTREFUNDPOLICYVERSIONS", "CREATEREFUNDPOLICYVERSION",
		"LISTRETENTIONPOLICYVERSIONS", "CREATERETENTIONPOLICYVERSION",
	} {
		policy := policyFor(t, action)
		if policy.owner != api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG || len(policy.roles) != 1 || policy.roles[0] != "platform_admin" {
			t.Fatalf("%s is %v/%v, expected the resource_catalog platform administrator", action, policy.owner, policy.roles)
		}
	}
	for _, action := range []string{"LISTCOMPUTEPLANS", "LISTSTORAGEPLANS"} {
		policy := policyFor(t, action)
		if policy.owner != api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG || len(policy.roles) != 1 || policy.roles[0] != "member" {
			t.Fatalf("%s is %v/%v, expected the resource_catalog member read", action, policy.owner, policy.roles)
		}
	}
	for _, action := range []string{"LISTDEPLOYMENTS", "GETDEPLOYMENT"} {
		policy := policyFor(t, action)
		if policy.owner != api.OwnerEnum_OWNER_ENUM_SERVE || len(policy.roles) != 1 || policy.roles[0] != "member" {
			t.Fatalf("%s is %v/%v, expected the serve member read", action, policy.owner, policy.roles)
		}
	}
	// getWorkspaceAccess reports Serve's access facts, so its audience is Serve even
	// though the operation routes through the Workspace product path. A workspace
	// audience must not authorize it, or the fact would be authorized by the wrong
	// owner.
	access := policyFor(t, "GETWORKSPACEACCESS")
	if access.owner != api.OwnerEnum_OWNER_ENUM_SERVE || len(access.roles) != 1 || access.roles[0] != "member" {
		t.Fatalf("GETWORKSPACEACCESS is %v/%v, expected the serve access owner", access.owner, access.roles)
	}
	wallet := policyFor(t, "GETTENANTWALLET")
	if wallet.owner != api.OwnerEnum_OWNER_ENUM_GATEWAY || permitted(wallet, "member", false) ||
		!permitted(wallet, "admin", false) || !permitted(wallet, "owner", false) {
		t.Fatalf("GETTENANTWALLET is %v/%v, expected the Gateway owner and admin read", wallet.owner, wallet.roles)
	}
	eligibility := policyFor(t, "SETWORKSPACEPURCHASEELIGIBILITY")
	if eligibility.owner != api.OwnerEnum_OWNER_ENUM_TENANT || len(eligibility.roles) != 1 || eligibility.roles[0] != "platform_admin" {
		t.Fatalf("SETWORKSPACEPURCHASEELIGIBILITY is %v/%v, expected the tenant platform administrator", eligibility.owner, eligibility.roles)
	}
	serviceEntitlement := policyFor(t, "SETSERVICEENTITLEMENT")
	if serviceEntitlement.owner != api.OwnerEnum_OWNER_ENUM_TENANT || len(serviceEntitlement.roles) != 1 || serviceEntitlement.roles[0] != "platform_admin" {
		t.Fatalf("SETSERVICEENTITLEMENT is %v/%v, expected the tenant platform administrator", serviceEntitlement.owner, serviceEntitlement.roles)
	}
	for _, action := range []string{"LISTOPERATORACCOUNTS", "SETACCOUNTCLASSIFICATION", "BATCHSETACCOUNTCLASSIFICATIONS", "ENROLLGATEWAYACCOUNT", "SETPLATFORMADMIN", "SETLINKRELAYENTITLEMENT", "SEEDACTIVEGATEWAYLINKRELAYENTITLEMENTS", "SETPACKAGEENTITLEMENT", "LISTOPERATORSOFTWAREPACKAGES", "LISTOPERATORSERVICES", "CREATEOPERATORSERVICE", "UPSERTOPERATORSERVICE", "DELETEOPERATORSERVICE", "GETOPERATORSERVICESUSAGESUMMARY", "LISTOPERATORSERVICEUSAGEUSERS", "LISTOPERATOROIDCCLIENTS", "CREATEOPERATOROIDCCLIENT", "UPSERTOPERATOROIDCCLIENT", "ROTATEOPERATOROIDCCLIENTSECRET", "ROTATEOPERATORSERVICETELEMETRYTOKEN", "DELETEOPERATOROIDCCLIENT"} {
		policy := policyFor(t, action)
		if policy.owner != api.OwnerEnum_OWNER_ENUM_TENANT || len(policy.roles) != 1 || policy.roles[0] != "platform_admin" {
			t.Fatalf("%s is %v/%v, expected the tenant platform administrator", action, policy.owner, policy.roles)
		}
	}
	// The administrator's balance change is the Gateway owner's money command, so
	// its audience is the Gateway owner and only the platform administrator. A
	// tenant role must never inherit it, or one workspace could move another
	// tenant's spendable balance.
	adjustment := policyFor(t, "ADJUSTTENANTWALLET")
	if adjustment.owner != api.OwnerEnum_OWNER_ENUM_GATEWAY || len(adjustment.roles) != 1 || adjustment.roles[0] != "platform_admin" {
		t.Fatalf("ADJUSTTENANTWALLET is %v/%v, expected the Gateway platform administrator", adjustment.owner, adjustment.roles)
	}
	for _, role := range []string{"member", "admin", "owner"} {
		if permitted(adjustment, role, false) {
			t.Fatalf("tenant role %s may change a tenant's balance", role)
		}
	}
	// The administrator's balance change is recorded in the Ledger as the
	// Gateway owner's own receipt. The append is a platform administrator
	// action on the receipt owner, and the readback of the adjustment is the
	// same authority against the Gateway owner; a tenant role must inherit
	// neither, or one tenant could read another tenant's balance change.
	append := policyFor(t, "APPENDRECEIPT")
	if append.owner != api.OwnerEnum_OWNER_ENUM_LEDGER || len(append.roles) != 1 || append.roles[0] != "platform_admin" {
		t.Fatalf("APPENDRECEIPT is %v/%v, expected the receipt owner platform administrator", append.owner, append.roles)
	}
	readback := policyFor(t, "READWALLETADJUSTMENT")
	if readback.owner != api.OwnerEnum_OWNER_ENUM_GATEWAY || len(readback.roles) != 1 || readback.roles[0] != "platform_admin" {
		t.Fatalf("READWALLETADJUSTMENT is %v/%v, expected the Gateway platform administrator", readback.owner, readback.roles)
	}
	for _, role := range []string{"member", "admin", "owner"} {
		if permitted(append, role, false) || permitted(readback, role, false) {
			t.Fatalf("tenant role %s inherited the administrator's balance-change authority", role)
		}
	}
	for _, action := range []string{"LISTTENANTTRANSACTIONS", "GETTENANTTRANSACTIONTREND"} {
		policy := policyFor(t, action)
		if policy.owner != api.OwnerEnum_OWNER_ENUM_GATEWAY || permitted(policy, "member", false) ||
			!permitted(policy, "admin", false) || !permitted(policy, "owner", false) {
			t.Fatalf("%s is %v/%v, expected the Gateway owner and admin read", action, policy.owner, policy.roles)
		}
	}
	// The invitee-bound and caller subject-bound operations are deliberately not grantable role rows.
	for _, action := range []string{"ACCEPTINVITATION", "LISTCALLERSERVICEENTITLEMENTS", "REGISTEROIDCCLIENT"} {
		if _, ok := actions[api.AuthorizationActionEnum(api.AuthorizationActionEnum_value["AUTHORIZATION_ACTION_ENUM_"+action])]; ok {
			t.Fatalf("%s must not be a tenant role row", action)
		}
	}
	// An Operation is read through an explicit owner route, so the contract names
	// no single Operation writer and the table has no getOperation row: CloudIdentity
	// decides it as a route-resolved session read whose audience is the route the
	// caller chose. A row here would pin every owner's Operation read to one owner.
	if _, ok := actions[api.AuthorizationActionEnum(api.AuthorizationActionEnum_value["AUTHORIZATION_ACTION_ENUM_GETOPERATION"])]; ok {
		t.Fatal("getOperation must not be one owner's role row")
	}
	// The composed BFF read guards the Workspace identity fact, so the workspace
	// owner needs its own row for that read; the count is pinned by the surface test.
	if policy := policyFor(t, "GETWORKSPACE"); policy.owner != api.OwnerEnum_OWNER_ENUM_WORKSPACE || policy.roles[0] != "member" {
		t.Fatalf("GETWORKSPACE is %v/%v, expected the workspace member read", policy.owner, policy.roles)
	}
	// A serve-audience row must not exist for a workspace-only action, so the
	// corrected ownership cannot be read as "serve may do anything workspace may".
	for action, policy := range actions {
		if policy.owner != api.OwnerEnum_OWNER_ENUM_SERVE {
			continue
		}
		switch action {
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTDEPLOYMENTS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETDEPLOYMENT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACEACCESS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTOPERATORDEPLOYMENTS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATORWORKSPACEACCESS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEWORKSPACEVERSION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROLLBACKWORKSPACE:
		default:
			t.Fatalf("unexpected serve audience row: %v", action)
		}
	}
}

func TestOperatorReadPoliciesAreIndependentPlatformActions(t *testing.T) {
	for action, owner := range map[string]api.OwnerEnum{
		"LISTOPERATORWORKSPACES":     api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		"GETOPERATORWORKSPACE":       api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		"LISTOPERATORDEPLOYMENTS":    api.OwnerEnum_OWNER_ENUM_SERVE,
		"GETOPERATORWORKSPACEACCESS": api.OwnerEnum_OWNER_ENUM_SERVE,
		"READOPERATORRESOURCES":      api.OwnerEnum_OWNER_ENUM_FABRIC,
		"SUSPENDTENANTWORKSPACES":    api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		"DELETETENANTWORKSPACES":     api.OwnerEnum_OWNER_ENUM_WORKSPACE,
		"RESUMETENANTWORKSPACES":     api.OwnerEnum_OWNER_ENUM_WORKSPACE,
	} {
		policy := policyFor(t, action)
		if policy.owner != owner || !permitted(policy, "", true) {
			t.Fatalf("wrong operator policy %s: %+v", action, policy)
		}
		for _, role := range []string{"member", "admin", "owner"} {
			if permitted(policy, role, false) {
				t.Fatalf("tenant %s inherited %s", role, action)
			}
		}
	}
}
