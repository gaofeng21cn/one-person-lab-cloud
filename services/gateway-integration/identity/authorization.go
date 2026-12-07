package identity

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/featurecatalog"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/postgresmigrate"
)

// AuthStateCleanupResult reports rows deleted by this bounded maintenance pass.
type AuthStateCleanupResult struct {
	AuthorizationContexts int64
	Sessions              int64
	EmailChallenges       int64
}

// Keep the original session decisions that an owner can cite as commit evidence,
// even after the interactive authorization itself expires.
const cleanupExpiredAuthorizationContextsSQL = `
	DELETE FROM tenant.authorization_contexts WHERE id IN (
		SELECT id FROM tenant.authorization_contexts WHERE expires_at < $1
		AND (accepted_operation_grant_id IS NOT NULL OR action NOT IN (
			'CREATEBUILD','UPDATEWORKSPACEVERSION','ROLLBACKWORKSPACE','CREATEWORKSPACE',
			'DELETEWORKSPACE','RENEWWORKSPACE','REVIVEWORKSPACE','RESIZEWORKSPACE',
			'STOPWORKSPACE','STARTWORKSPACE','ARCHIVEWORKSPACE','RESTOREWORKSPACE',
			'EXECUTESCHEDULEDPLANCHANGE'))
		LIMIT 5000)`

func (s *Service) CleanupExpiredAuthState(ctx context.Context, now time.Time) (AuthStateCleanupResult, error) {
	var result AuthStateCleanupResult
	for _, batch := range []struct {
		query  string
		cutoff time.Time
		count  *int64
	}{
		{cleanupExpiredAuthorizationContextsSQL, now.Add(-time.Hour), &result.AuthorizationContexts},
		{`DELETE FROM tenant.sessions WHERE id IN (
			SELECT s.id FROM tenant.sessions s WHERE s.expires_at < $1
			AND NOT EXISTS (SELECT 1 FROM tenant.authorization_contexts a WHERE a.session_id = s.id)
			AND NOT EXISTS (SELECT 1 FROM tenant.agent_credentials c WHERE c.parent_session_id = s.id OR c.session_id = s.id)
			LIMIT 2000)`, now.Add(-24 * time.Hour), &result.Sessions},
		{`DELETE FROM tenant.notification_email_challenges WHERE id IN (
			SELECT id FROM tenant.notification_email_challenges WHERE expires_at < $1 LIMIT 2000)`,
			now.Add(-7 * 24 * time.Hour), &result.EmailChallenges},
	} {
		deleted, err := s.DB.ExecContext(ctx, batch.query, batch.cutoff)
		if err != nil {
			return result, err
		}
		*batch.count, err = deleted.RowsAffected()
		if err != nil {
			return result, err
		}
	}
	return result, nil
}

func actionName(a api.AuthorizationActionEnum) string {
	return strings.TrimPrefix(a.String(), "AUTHORIZATION_ACTION_ENUM_")
}
func ownerName(a api.OwnerEnum) string {
	return strings.ToLower(strings.TrimPrefix(a.String(), "OWNER_ENUM_"))
}
func resourceName(a api.AuthorizationResourceKind) string {
	return strings.ToLower(strings.TrimPrefix(a.String(), "AUTHORIZATION_RESOURCE_KIND_"))
}
func permitted(p actionPolicy, role string, admin bool) bool {
	for _, want := range p.roles {
		if want == "platform_admin" {
			if admin {
				return true
			}
			continue
		}
		if want == role || want == "member" && (role == "admin" || role == "owner") || want == "admin" && role == "owner" {
			return true
		}
	}
	return false
}
func null(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func operationOwnerAudience(owner api.OwnerEnum) bool {
	_, ok := api.OwnerEnum_name[int32(owner)]
	return ok && owner != api.OwnerEnum_OWNER_ENUM_UNSPECIFIED
}

// personalGatewayAction identifies the personal Gateway Key surface bound to the
// live User, including a User without a Tenant: the reads over the caller's own
// Keys and the writes over those same Keys. The exact audience, resource and
// scope are still checked.
func personalGatewayAction(action api.AuthorizationActionEnum) bool {
	switch action {
	case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWALLET,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETUSAGESUMMARY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYKEYS,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYKEY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYGROUPS,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYKEYUSAGE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYKEYUSAGESUMMARY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYUSAGE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYUSAGESUMMARY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYUSAGEMONTHS,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXPORTPERSONALGATEWAYUSAGE,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPERSONALGATEWAYKEY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEPERSONALGATEWAYKEY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALPERSONALGATEWAYKEY,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVOKEPERSONALGATEWAYKEY:
		return true
	default:
		return false
	}
}

func (s *Service) AuthorizeAction(ctx context.Context, r *api.AuthorizationRequest) (*api.AuthorizationDecision, error) {
	caller, ok := ownerservice.PeerOwner(ctx)
	if !ok || r.GetActorId() == "" || r.GetRequestId() == "" || r.GetScope() == nil || r.GetResource().GetKind() == 0 || ((r.GetSessionId() == "") == (r.GetAcceptedOperationGrantId() == "")) {
		return nil, denied()
	}
	// Only the BFF may originate an interactive authorization. Owners revalidate
	// their own action or a narrowly specified owner continuation.
	audience := owneridentity.Service(ownerName(r.GetAudienceOwner()))
	if caller != owneridentity.ConsoleBFF && caller != audience {
		return nil, denied()
	}
	if isAgentSession(r.GetSessionId()) && !agentReadAction(r) {
		return nil, denied()
	}
	if p, internalRead := internalReadPolicies[r.Action]; internalRead {
		// Internal operator reads require a live session and the exact resource
		// shape declared by the canonical policy, never an accepted obligation.
		if p.scope != "platform" || r.Scope.GetPlatform() == nil || r.Resource.GetKind() != p.resource || strings.TrimSpace(r.Resource.GetId()) == "" || r.GetSessionId() == "" {
			return nil, denied()
		}
	}
	if r.GetAcceptedOperationGrantId() != "" {
		if caller == owneridentity.ConsoleBFF {
			return nil, denied()
		}
		return s.authorizeGrant(ctx, r)
	}
	session, version, admin, e := s.authorizationSession(ctx, r.GetSessionId())
	if e != nil {
		return nil, e
	}
	if session.ActorId != r.ActorId || (r.ExpectedPermissionVersion != nil && r.GetExpectedPermissionVersion() != version) {
		return nil, denied()
	}
	if isAgentSession(r.GetSessionId()) && !scopeMatchesSession(session, r.Scope) {
		return nil, denied()
	}
	if personalGatewayAction(r.Action) {
		// These are the live User's own Gateway actions, independent of Tenant
		// membership. Scope/resource still bind this exact session and cannot
		// select another Tenant, payer or User. Gateway resolves the persisted
		// User-to-Sub2API binding again before serving the read or the write.
		if r.AudienceOwner != api.OwnerEnum_OWNER_ENUM_GATEWAY || r.Resource.GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT || r.Resource.GetId() != session.GetTenantId() || !scopeMatchesSession(session, r.Scope) {
			return nil, denied()
		}
		if caller == owneridentity.ConsoleBFF {
			if featureKey := requiredFeatureForAuthorizedAction(r.AudienceOwner, r.Action); featureKey != "" {
				if err := s.requireFeature(ctx, featureKey); err != nil {
					return nil, err
				}
			}
		}
		if r.AuthorizationContextId != nil {
			return s.verifyOriginalContext(ctx, r, version)
		}
		return s.saveDecision(ctx, r, version)
	}
	if r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ACCEPTINVITATION {
		// Accepting an invitation is bound to the invitee's own live session rather
		// than to a Tenant role, because the invitee is not yet a member of the
		// inviting Tenant. The scope must still be the one the session itself
		// carries, and the accepting transaction re-checks the invitation subject.
		if r.AudienceOwner != api.OwnerEnum_OWNER_ENUM_TENANT || r.Resource.GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT || !scopeMatchesSession(session, r.Scope) {
			return nil, denied()
		}
		// A presented context is verified like any other action, so a decision
		// issued for a different action or invitation cannot be reused to accept.
		if r.AuthorizationContextId != nil {
			original, e := s.verifyOriginalContext(ctx, r, version)
			if e != nil {
				return nil, e
			}
			return original, nil
		}
		return s.saveDecision(ctx, r, version)
	}
	tid := r.Scope.GetTenant().GetTenantId()
	if tid != "" {
		if session.GetTenantId() != tid && !admin {
			return nil, denied()
		}
	} else if r.Scope.GetPlatform() == nil || !admin {
		return nil, denied()
	}
	// An Operation is read through an explicit owner route
	// (/api/v2/operations/{owner}/{operationId}); the contract names no single
	// Operation writer, so the contract-derived table has no getOperation row and
	// the audience is the route the caller chose. The decision is therefore a live
	// session's member read against that audience over an owner-local record. The
	// receiving owner re-reads its own row and re-authorizes against its own
	// audience, so this allow cannot be replayed for another owner, and the tenant
	// or platform fence above still applies.
	if r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETOPERATION {
		if r.Resource.GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_OPERATION || !operationOwnerAudience(r.GetAudienceOwner()) {
			return nil, denied()
		}
		return s.saveDecision(ctx, r, version)
	}
	p, exists := actions[r.Action]
	if !exists {
		switch {
		case r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESOLVEBUILDINPUT && caller == owneridentity.Capability.Service():
			// ResolveBuildInput is the pre-admission owner call made by CreateBuild.
			p = actionPolicy{api.OwnerEnum_OWNER_ENUM_CAPABILITY, []string{"admin", "owner"}}
		case r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES && caller == owneridentity.Fabric.Service() &&
			r.GetAuthorizationContextId() != "" && tid != "" && r.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE && strings.TrimSpace(r.Resource.GetId()) != "":
			// This is only the resource check needed for explicit credential reveal,
			// not a standalone interactive Fabric permission. Inherit the canonical
			// reveal roles; the original decision is checked below before allowing it.
			p = actions[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALWORKSPACEAPPLICATIONCREDENTIALS]
			p.owner = api.OwnerEnum_OWNER_ENUM_FABRIC
		case r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE && caller == owneridentity.Workspace.Service() &&
			r.GetAuthorizationContextId() != "" && tid != "" && r.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE && strings.TrimSpace(r.Resource.GetId()) != "":
			// Live-session CreateQuote(purpose=resize) continues across Workspace to read the
			// active subscription plan state; the original CREATEQUOTE decision is verified below.
			p = actions[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEQUOTE]
			p.owner = api.OwnerEnum_OWNER_ENUM_WORKSPACE
		case (r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN) && caller == owneridentity.Fabric.Service() &&
			r.GetAuthorizationContextId() != "" && tid != "" && r.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE && strings.TrimSpace(r.Resource.GetId()) != "":
			// Live-session CreateQuote(purpose=resize) continues across Fabric to read the
			// approved plan transition and provider execution plan; the original CREATEQUOTE decision is verified below.
			p = actions[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEQUOTE]
			p.owner = api.OwnerEnum_OWNER_ENUM_FABRIC
		case r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE && caller == owneridentity.Workspace.Service() &&
			r.GetAuthorizationContextId() != "" && tid != "" && r.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE && strings.TrimSpace(r.Resource.GetId()) != "":
			// Live-session ResizeWorkspace schedules a downgrade_next_period by deriving an
			// EXECUTESCHEDULEDPLANCHANGE context from its verified RESIZEWORKSPACE decision.
			p = actions[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE]
			p.owner = api.OwnerEnum_OWNER_ENUM_WORKSPACE
		case r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETFABRICARCHIVEDOWNLOADURL && caller == owneridentity.Fabric.Service() &&
			r.GetAuthorizationContextId() != "" && tid != "" && r.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE && strings.TrimSpace(r.Resource.GetId()) != "":
			// Live-session GetArchiveDownloadLink continues across Fabric to read a
			// signed download URL; the original GETARCHIVEDOWNLOADLINK decision is verified below.
			p = actions[api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETARCHIVEDOWNLOADLINK]
			p.owner = api.OwnerEnum_OWNER_ENUM_FABRIC
		default:
			return nil, denied()
		}
	}
	if p.owner != r.AudienceOwner || !permitted(p, strings.ToLower(strings.TrimPrefix(session.GetRole().String(), "TENANT_ROLE_ENUM_")), admin) {
		return nil, denied()
	}
	if caller == owneridentity.ConsoleBFF {
		if featureKey := requiredFeatureForAuthorizedAction(r.AudienceOwner, r.Action); featureKey != "" {
			if err := s.requireFeature(ctx, featureKey); err != nil {
				return nil, err
			}
		}
	}
	if r.AuthorizationContextId != nil {
		original, e := s.context(ctx, r.GetAuthorizationContextId())
		if e != nil {
			return nil, e
		}
		if original.PermissionVersion != version || original.GetActorId() != r.ActorId || original.GetSessionId() != r.GetSessionId() || !proto.Equal(original.Scope, r.Scope) || !original.ExpiresAt.AsTime().After(time.Now()) {
			return nil, denied()
		}
		if !sameAction(original, r) && !publisherContinuation(original, r, caller) {
			return nil, denied()
		}
		if sameAction(original, r) {
			return revalidateOriginalContext(original, r, version)
		}
	}
	return s.saveDecision(ctx, r, version)
}

func revalidateOriginalContext(original *api.AuthorizationDecision, r *api.AuthorizationRequest, version int64) (*api.AuthorizationDecision, error) {
	if original.PermissionVersion != version || original.GetActorId() != r.ActorId || original.GetSessionId() != r.GetSessionId() || !proto.Equal(original.Scope, r.Scope) || !original.ExpiresAt.AsTime().After(time.Now()) || !sameAction(original, r) {
		return nil, denied()
	}
	original.Result = api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED
	original.Issuer = api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY
	return original, nil
}

// verifyOriginalContext revalidates a presented authorization context against the
// current live facts and returns the original decision only when it is still
// exactly this actor, session, scope, permission version and action/resource. It
// is the single place that decides whether an introspected context may be reused,
// so no action can bypass the binding by minting its own path.
func (s *Service) verifyOriginalContext(ctx context.Context, r *api.AuthorizationRequest, version int64) (*api.AuthorizationDecision, error) {
	original, e := s.context(ctx, r.GetAuthorizationContextId())
	if e != nil {
		return nil, e
	}
	return revalidateOriginalContext(original, r, version)
}

func requiredFeatureForAuthorizedAction(audience api.OwnerEnum, action api.AuthorizationActionEnum) string {
	switch audience {
	case api.OwnerEnum_OWNER_ENUM_WORKSPACE, api.OwnerEnum_OWNER_ENUM_SERVE:
		return featurecatalog.WorkspacesAndAgents
	case api.OwnerEnum_OWNER_ENUM_BUILD:
		return featurecatalog.AgentPublishing
	case api.OwnerEnum_OWNER_ENUM_CAPABILITY:
		// CREATEPUBLISHERNAMESPACE is shared as the BFF's platform-admin identity
		// probe (operatorPrivilegeAction) across operator overview, accounts, health
		// and system update routes; BFF enforces agent_publishing on its write route.
		if action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPUBLISHERNAMESPACE {
			return ""
		}
		return featurecatalog.AgentPublishing
	case api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL:
		switch action {
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REGISTERRUNTIMEVERSION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETRUNTIMEVERSIONSTATUS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETBUILDRUNTIMEPOLICY:
			return featurecatalog.RuntimeCatalogManagement
		default:
			return featurecatalog.WorkspacesAndAgents
		}
	case api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG:
		switch action {
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATECOMPUTEPLAN,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETCOMPUTEPLANAVAILABILITY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATESTORAGEPLAN,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETSTORAGEPLANAVAILABILITY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPRICEPOLICYVERSIONS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPRICEPOLICYVERSION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTREFUNDPOLICYVERSIONS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEREFUNDPOLICYVERSION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRETENTIONPOLICYVERSIONS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATERETENTIONPOLICYVERSION:
			return featurecatalog.RuntimeCatalogManagement
		default:
			return featurecatalog.WorkspacesAndAgents
		}
	case api.OwnerEnum_OWNER_ENUM_LEDGER:
		return featurecatalog.BillingAndReceipts
	case api.OwnerEnum_OWNER_ENUM_TENANT:
		switch action {
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATETENANT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDTENANT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORETENANT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETETENANT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REENABLETENANT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETADMINTENANT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTASSETCUSTODY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDTENANTWALLET,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTLIFECYCLEOPERATION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTMEMBERS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTINVITATIONS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_INVITEMEMBER,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVOKEINVITATION,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEMEMBERROLE,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REMOVEMEMBER,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ACCEPTINVITATION:
			return featurecatalog.TenantGovernance
		default:
			return ""
		}
	case api.OwnerEnum_OWNER_ENUM_GATEWAY:
		switch action {
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWORKSPACETRANSACTIONS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETWORKSPACETRANSACTIONTREND,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTTRANSACTIONS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETTENANTTRANSACTIONTREND:
			return featurecatalog.BillingAndReceipts
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ADJUSTTENANTWALLET,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETADJUSTMENT,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECHARGERECORDS:
			return featurecatalog.TenantGovernance
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETUSAGESUMMARY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTUSAGE,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTMODELS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTGATEWAYKEYS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEGATEWAYKEY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALGATEWAYKEY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVOKEGATEWAYKEY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYKEYS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYKEY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYGROUPS,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPERSONALGATEWAYKEYUSAGE,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPERSONALGATEWAYKEYUSAGESUMMARY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEPERSONALGATEWAYKEY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEPERSONALGATEWAYKEY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALPERSONALGATEWAYKEY,
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVOKEPERSONALGATEWAYKEY:
			return featurecatalog.GatewayAPIKeys
		default:
			return ""
		}
	default:
		return ""
	}
}

// scopeMatchesSession reports whether the request scope is exactly the scope the
// live session itself carries: the session's Tenant when it has one, otherwise
// platform. A caller cannot widen or relocate its own scope.
func scopeMatchesSession(session *api.Session, scope *api.AuthorizationScope) bool {
	if session.GetTenantId() == "" {
		return scope.GetPlatform() != nil
	}
	return scope.GetTenant().GetTenantId() == session.GetTenantId()
}

func sameAction(d *api.AuthorizationDecision, r *api.AuthorizationRequest) bool {
	return d.Action == r.Action && d.AudienceOwner == r.AudienceOwner && proto.Equal(d.Resource, r.Resource)
}
func publisherContinuation(d *api.AuthorizationDecision, r *api.AuthorizationRequest, caller owneridentity.Service) bool {
	if d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEQUOTE {
		if d.AudienceOwner != api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG ||
			d.Resource.GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG ||
			d.Resource.GetId() != "" ||
			r.Resource.GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE ||
			strings.TrimSpace(r.Resource.GetId()) == "" {
			return false
		}
		if caller == owneridentity.Workspace.Service() {
			return r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE &&
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE
		}
		if caller == owneridentity.Fabric.Service() {
			return r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_FABRIC &&
				(r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION ||
					r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN)
		}
		return false
	}
	if d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE {
		return d.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE && caller == owneridentity.Workspace.Service() &&
			r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE &&
			r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE &&
			proto.Equal(d.Resource, r.Resource)
	}
	if d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATERENEWALSETTINGS {
		return d.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE && caller == owneridentity.Workspace.Service() &&
			r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE &&
			r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE &&
			proto.Equal(d.Resource, r.Resource)
	}
	if d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVEALWORKSPACEAPPLICATIONCREDENTIALS {
		return d.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE && caller == owneridentity.Fabric.Service() &&
			r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_FABRIC && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES && proto.Equal(d.Resource, r.Resource)
	}
	if d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETARCHIVEDOWNLOADLINK {
		return d.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE && caller == owneridentity.Fabric.Service() &&
			r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_FABRIC && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETFABRICARCHIVEDOWNLOADURL && proto.Equal(d.Resource, r.Resource)
	}
	if (d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE ||
		d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE ||
		d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTWORKSPACE ||
		d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREWORKSPACE) &&
		r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE {
		return d.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE &&
			caller == owneridentity.Workspace.Service() &&
			r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE &&
			d.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE &&
			r.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE &&
			strings.TrimSpace(r.Resource.GetId()) != "" &&
			(d.Resource.GetId() == "" || proto.Equal(d.Resource, r.Resource))
	}
	if d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEBUILD {
		return (caller == owneridentity.Capability.Service() && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESOLVEBUILDINPUT && proto.Equal(d.Resource, r.Resource)) || (caller == owneridentity.RuntimeControl.Service() && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS && r.Resource.GetId() == "")
	}
	if d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETBUILDRUNTIMEPOLICY && caller == owneridentity.Capability.Service() && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTWEBUIVERSIONS {
		return r.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG && r.Resource.GetId() == ""
	}
	return (d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REGISTERRUNTIMEVERSION || d.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETBUILDRUNTIMEPOLICY) && caller == owneridentity.Capability.Service() && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTPUBLISHERNAMESPACES && r.Resource.GetId() == ""
}
func (s *Service) saveDecision(ctx context.Context, r *api.AuthorizationRequest, version int64) (*api.AuthorizationDecision, error) {
	now := time.Now()
	id := "auth_" + randomID()
	scope := "platform"
	tid := r.Scope.GetTenant().GetTenantId()
	if tid != "" {
		scope = "tenant"
	}
	_, e := s.DB.ExecContext(ctx, `INSERT INTO tenant.authorization_contexts(id,scope_type,tenant_id,actor_id,session_id,permission_version,audience_owner,action,resource_kind,resource_id,issuer,issued_at,expires_at,accepted_operation_grant_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'cloud_identity',$11,$12,$13)`, id, scope, null(tid), r.ActorId, null(r.GetSessionId()), version, ownerName(r.AudienceOwner), actionName(r.Action), resourceName(r.Resource.Kind), null(r.Resource.GetId()), now, now.Add(30*time.Second), null(r.GetAcceptedOperationGrantId()))
	if e != nil {
		return nil, persistence(e)
	}
	return &api.AuthorizationDecision{Result: api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED, Issuer: api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY, AuthorizationContextId: &id, Scope: r.Scope, ActorId: r.ActorId, SessionId: r.SessionId, AcceptedOperationGrantId: r.AcceptedOperationGrantId, AudienceOwner: r.AudienceOwner, Action: r.Action, Resource: r.Resource, PermissionVersion: version, IssuedAt: timestamppb.New(now), ExpiresAt: timestamppb.New(now.Add(30 * time.Second))}, nil
}
func (s *Service) context(ctx context.Context, id string) (*api.AuthorizationDecision, error) {
	d := &api.AuthorizationDecision{Resource: &api.AuthorizationResource{}}
	var tid, session, grant, resource sql.NullString
	var scope, owner, action, kind string
	var issued, expires time.Time
	e := s.DB.QueryRowContext(ctx, `SELECT scope_type,tenant_id,actor_id,session_id,permission_version,audience_owner,action,resource_kind,resource_id,issued_at,expires_at,accepted_operation_grant_id FROM tenant.authorization_contexts WHERE id=$1 AND revoked_at IS NULL`, id).Scan(&scope, &tid, &d.ActorId, &session, &d.PermissionVersion, &owner, &action, &kind, &resource, &issued, &expires, &grant)
	if e != nil {
		return nil, persistence(e)
	}
	d.Scope = &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}}
	if tid.Valid {
		d.Scope.Scope = &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: tid.String}}
	}
	if session.Valid {
		d.SessionId = &session.String
	}
	if grant.Valid {
		d.AcceptedOperationGrantId = &grant.String
	}
	if resource.Valid {
		d.Resource.Id = &resource.String
	}
	d.AudienceOwner = api.OwnerEnum(api.OwnerEnum_value["OWNER_ENUM_"+strings.ToUpper(owner)])
	d.Action = api.AuthorizationActionEnum(api.AuthorizationActionEnum_value["AUTHORIZATION_ACTION_ENUM_"+action])
	d.Resource.Kind = api.AuthorizationResourceKind(api.AuthorizationResourceKind_value["AUTHORIZATION_RESOURCE_KIND_"+strings.ToUpper(kind)])
	d.IssuedAt = timestamppb.New(issued)
	d.ExpiresAt = timestamppb.New(expires)
	d.AuthorizationContextId = &id
	return d, nil
}
func (s *Service) GetAuthorizationContext(ctx context.Context, r *api.GetAuthorizationContextRequest) (*api.AuthorizationDecision, error) {
	if e := peer(ctx, owneridentity.Service(ownerName(r.GetExpectedAudienceOwner()))); e != nil {
		return nil, e
	}
	d, e := s.context(ctx, r.GetAuthorizationContextId())
	if e != nil {
		return nil, e
	}
	if !d.ExpiresAt.AsTime().After(time.Now()) || d.AudienceOwner != r.ExpectedAudienceOwner || d.Action != r.ExpectedAction || !proto.Equal(d.Resource, r.ExpectedResource) {
		return nil, denied()
	}
	return s.AuthorizeAction(ctx, &api.AuthorizationRequest{Scope: d.Scope, ActorId: d.ActorId, SessionId: d.SessionId, AcceptedOperationGrantId: d.AcceptedOperationGrantId, AudienceOwner: d.AudienceOwner, Action: d.Action, Resource: d.Resource, RequestId: r.RequestId, AuthorizationContextId: d.AuthorizationContextId})
}

var buildActions = []api.AuthorizationActionEnum{api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ACQUIREREFERENCE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDREFERENCE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEREFERENCE, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION}

// The default OPL App resolves its approved Runtime Release from Runtime
// Control, so the accepted Workspace obligation must be able to read the one
// catalog entry its quote froze; the read is bounded to the Runtime Control
// catalog and never to a second owner's version.
var workspaceListRuntimeVersions = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS

// workspaceLaunchActions is the continuation surface of an accepted
// create_workspace obligation: the canonical x-accepted-operation-actions group
// for that operation.
var workspaceLaunchActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PROVISIONACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESERVERUNTIME,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ACQUIREREFERENCE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDREFERENCE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEREFERENCE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	// The accepted launch obligation is funded through the Gateway wallet, so the
	// canonical x-accepted-operation-actions for create_workspace include the charge
	// and its readback. Without them a paid order's original grant cannot authorize
	// the one settlement the customer already accepted.
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	// A paid workspace deletion refunds the confirmed original charge, and a
	// managed-key binding delivers the Workspace's Gateway credential. Both are
	// gateway-audience continuations of the same accepted obligation.
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDCONFIRMEDDELETION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
	// Deleting a Workspace stops the exact runtime the accepted order delivered
	// before its resources are released. Serve owns that stop, so the retirement
	// is a Serve-audience continuation of the same accepted obligation rather than
	// a new effect under a fresh grant.
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RETIRERUNTIME,
	// The default OPL App reads its frozen Runtime Release from Runtime Control
	// through the same accepted obligation. The read names no other owner's
	// resource, so it is a bound continuation rather than a widened grant.
	workspaceListRuntimeVersions,
	// Suspending or resuming the accepted Fabric resources during Workspace
	// lifecycle or Tenant suspension/re-enablement continues the same Workspace
	// obligation without widening it into resource creation or release.
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESUMEACCEPTEDRESOURCES,
}

// workspaceDeletionActions is the continuation surface of an accepted
// delete_workspace obligation: retiring the delivered runtime, releasing the
// accepted resource set, observing the frozen resources, recording the
// confirmed deletion evidence, closing out the Workspace-managed key and
// settling the original charge. It is a separate group from the launch
// obligation, so a deletion cannot be issued under a launch grant or carry a
// launch's effects. The canonical surface deliberately excludes the
// provisioning write: Fabric authorizes its resource-creation entry points
// (EnsureResources and its resume) with provisionAcceptedResources, so a
// deletion grant that carried that write could replay resource creation. The
// release arrives as the deletion's own contract-declared owner action
// (deleteAcceptedResources), which Fabric's DeleteResources requires, rather
// than by widening this grant with the creation write. bindManagedSecret is the
// managed-key coordination action: the deletion names one exact existing
// binding and Gateway Integration, as the sole key-lifecycle writer, decides
// whether that key may be disabled. It cannot mint a key or widen its scope.
var workspaceDeletionActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RETIRERUNTIME,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDCONFIRMEDDELETION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSUPPLEMENTONDELETION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEREFERENCE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE,
}

var workspaceResizeActions = []api.AuthorizationActionEnum{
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

var workspaceScheduledPlanChangeActions = []api.AuthorizationActionEnum{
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

// workspaceRenewalActions is the continuation surface of an accepted
// renew_workspace obligation: reading and accepting the renewal offer, charging
// it once, recording its receipt, and extending the prepaid period of the
// resources the Workspace already owns.
//
// It is a separate group from the launch and the deletion obligation, so a
// renewal can neither provision new resources nor release the ones it renews.
// The canonical surface deliberately excludes the provisioning write: Fabric
// authorizes its resource-creation entry points (EnsureResources and its
// resume) with provisionAcceptedResources, so a renewal grant that carried
// that write could replay resource creation. The provider extension arrives as
// the renewal's own contract-declared owner action (renewAcceptedResources),
// which Fabric's RenewResources requires, and it only extends the prepaid
// deadline of the existing compute and storage. The charge and its receipt are
// the same Gateway and Ledger continuations the launch obligation already
// carries, because a renewal is funded through the same single wallet.
var workspaceRenewalActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORESERVEDELIVERY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETFABRICARCHIVEDOWNLOADURL,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE,
}

var workspaceReviveActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESUMEACCEPTEDRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE,
}

// grantOwner resolves the owner readback, the accepted action and the
// continuation surface for one accepted obligation. The accepted action decides
// the surface: the same owner can accept more than one kind of obligation, and
// each kind admits exactly its own contract-declared group.
// containsAction reports whether one continuation surface admits an action. Close
// out reuses it so an ended authority keeps exactly the surface the accepted
// obligation already carried instead of a separately maintained list.
var workspaceStopActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPPEDWORKSPACE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
}

var workspaceStartActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTFABRICRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORESERVEDELIVERY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE,
}

var workspaceArchiveActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
}

var workspaceRestoreActions = []api.AuthorizationActionEnum{
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREFABRICRESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORESERVEDELIVERY,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
	api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE,
}

func containsAction(actions []api.AuthorizationActionEnum, action api.AuthorizationActionEnum) bool {
	for _, candidate := range actions {
		if candidate == action {
			return true
		}
	}
	return false
}

func (s *Service) grantOwner(owner api.OwnerEnum, accepted api.AuthorizationActionEnum) (api.OwnerCommitReadbackClient, api.AuthorizationActionEnum, []api.AuthorizationActionEnum) {
	switch owner {
	case api.OwnerEnum_OWNER_ENUM_BUILD:
		if accepted != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEBUILD {
			return nil, 0, nil
		}
		return s.BuildCommit, accepted, buildActions
	case api.OwnerEnum_OWNER_ENUM_SERVE:
		switch accepted {
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEWORKSPACEVERSION:
			return s.ServeCommit, accepted, serveUpdateActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROLLBACKWORKSPACE:
			return s.ServeCommit, accepted, serveRollbackActions
		}
	case api.OwnerEnum_OWNER_ENUM_WORKSPACE:
		switch accepted {
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceLaunchActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceDeletionActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceRenewalActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REVIVEWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceReviveActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceResizeActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceStopActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceStartActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceArchiveActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREWORKSPACE:
			return s.WorkspaceCommit, accepted, workspaceRestoreActions
		case api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE:
			return s.WorkspaceCommit, accepted, workspaceScheduledPlanChangeActions
		}
	}
	return nil, 0, nil
}

// The accepting owner keeps the immutable input and original authorization
// evidence. A later readback must still identify the same accepted operation,
// including when the short-lived interactive decision has since expired.
func validOwnerCommit(actual *api.OwnerCommitEvidence, d *api.AuthorizationDecision, owner api.OwnerEnum, action api.AuthorizationActionEnum) bool {
	return actual != nil && actual.Owner == owner && actual.OperationId != "" && actual.ResourceId != "" &&
		actual.AuthorizationContextId == d.GetAuthorizationContextId() && d.Action == action && d.AudienceOwner == owner &&
		d.ActorId == actual.ActorId && proto.Equal(d.Scope, actual.Scope) && proto.Equal(d.Resource, actual.AuthorizationResource) &&
		actual.AcceptedAction == action && actual.AcceptedAt.IsValid() && !actual.AcceptedAt.AsTime().Before(d.IssuedAt.AsTime()) &&
		!actual.AcceptedAt.AsTime().After(d.ExpiresAt.AsTime()) && actual.AcceptedInputDigest != "" && actual.CommittedVersion >= 1 &&
		(owner != api.OwnerEnum_OWNER_ENUM_SERVE || validServeUpdateCommit(actual)) &&
		(owner != api.OwnerEnum_OWNER_ENUM_WORKSPACE || validWorkspaceCommitResource(actual, d, action))
}

func validWorkspaceCommitResource(actual *api.OwnerCommitEvidence, d *api.AuthorizationDecision, action api.AuthorizationActionEnum) bool {
	if action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE ||
		action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE {
		return validWorkspacePlanChangeCommit(actual, d)
	}
	return d.Resource.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE && (d.Resource.GetId() == "" || d.Resource.GetId() == actual.ResourceId)
}

func validWorkspacePlanChangeCommit(actual *api.OwnerCommitEvidence, d *api.AuthorizationDecision) bool {
	if d.GetResource().GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE || strings.TrimSpace(d.GetResource().GetId()) == "" {
		return false
	}
	for _, resource := range actual.GetContinuationResources() {
		if proto.Equal(resource, actual.GetAuthorizationResource()) {
			return true
		}
	}
	return false
}

// A Serve replacement (version switch or rollback) owns a new deployment, while
// the interactive authorization names the original Workspace. Its continuation is
// exactly that Workspace and the one accepted application version, never the
// deployment ID as a Workspace.
func validServeUpdateCommit(e *api.OwnerCommitEvidence) bool {
	if (e.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_UPDATEWORKSPACEVERSION &&
		e.GetAcceptedAction() != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ROLLBACKWORKSPACE) ||
		e.GetAuthorizationResource().GetKind() != api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE ||
		e.GetAuthorizationResource().GetId() == "" || len(e.GetContinuationResources()) != 2 {
		return false
	}
	version, workspace := false, false
	for _, resource := range e.ContinuationResources {
		switch resource.GetKind() {
		case api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION:
			if version || resource.GetId() == "" {
				return false
			}
			version = true
		case api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE:
			if workspace || !proto.Equal(resource, e.AuthorizationResource) {
				return false
			}
			workspace = true
		default:
			return false
		}
	}
	return version && workspace
}

func (s *Service) IssueAcceptedOperationGrant(ctx context.Context, r *api.AcceptedOperationGrantRequest) (*api.AcceptedOperationGrant, error) {
	claimed := r.GetOwnerCommitEvidence()
	if claimed == nil {
		return nil, denied()
	}
	client, action, actions := s.grantOwner(claimed.GetOwner(), claimed.GetAcceptedAction())
	if e := peer(ctx, owneridentity.Service(ownerName(claimed.GetOwner()))); e != nil {
		return nil, e
	}
	if client == nil {
		return nil, denied()
	}
	hasConsent := r.GetRenewalConsentId() != "" || r.GetSubscriptionPeriodId() != ""
	if hasConsent {
		if claimed.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE ||
			(action != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWWORKSPACE &&
				action != api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE) ||
			strings.TrimSpace(r.GetRenewalConsentId()) == "" ||
			strings.TrimSpace(r.GetSubscriptionPeriodId()) == "" ||
			s.WorkspaceAuthReadback == nil {
			return nil, denied()
		}
	}
	actual, e := client.ReadOwnerCommit(ctx, &api.ReadOwnerCommitRequest{Owner: claimed.Owner, OperationId: claimed.OperationId, ResourceId: claimed.ResourceId})
	if e != nil {
		return nil, e
	}
	if actual == nil || !proto.Equal(actual, claimed) || actual.GetAuthorizationContextId() != r.AuthorizationContextId {
		return nil, denied()
	}
	d, e := s.context(ctx, r.AuthorizationContextId)
	if e != nil {
		return nil, e
	}
	if !validOwnerCommit(actual, d, claimed.Owner, action) {
		return nil, denied()
	}
	if hasConsent {
		subscriptionID := actual.GetResourceId()
		for _, res := range actual.GetContinuationResources() {
			if res.GetKind() == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_SUBSCRIPTION && strings.TrimSpace(res.GetId()) != "" {
				subscriptionID = res.GetId()
				break
			}
		}
		rb, rbErr := s.WorkspaceAuthReadback.ReadRenewalConsent(ctx, &api.ReadRenewalConsentRequest{
			Context: &api.CallContext{
				ActorId:                  d.GetActorId(),
				SessionId:                d.SessionId,
				AcceptedOperationGrantId: d.AcceptedOperationGrantId,
				Scope:                    d.GetScope(),
				RequestId:                "read-renewal-consent:" + actual.GetOperationId(),
			},
			SubscriptionId:       subscriptionID,
			ConsentId:            r.GetRenewalConsentId(),
			SubscriptionPeriodId: r.GetSubscriptionPeriodId(),
		})
		if rbErr != nil || rb.GetOutcome() != api.Observation_OBSERVATION_CONFIRMED || !rb.GetActive() || rb.GetConsentId() != r.GetRenewalConsentId() {
			return nil, denied()
		}
	}
	names := []string{}
	seen := map[api.AuthorizationActionEnum]bool{}
	for _, a := range r.AllowedActions {
		allowed := false
		for _, v := range actions {
			if a == v {
				allowed = true
			}
		}
		if !allowed || seen[a] {
			return nil, denied()
		}
		seen[a] = true
		names = append(names, actionName(a))
	}
	if len(names) == 0 {
		return nil, denied()
	}
	// Serialize duplicate issuance; recovery is bound to the immutable original
	// context and committed operation, and does not depend on a still-live cookie.
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, persistence(e)
	}
	defer tx.Rollback()
	_, e = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "grant:"+ownerName(actual.Owner)+":"+actual.OperationId)
	if e != nil {
		return nil, persistence(e)
	}
	tid := d.Scope.GetTenant().GetTenantId()
	scope := "platform"
	if tid != "" {
		scope = "tenant"
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO tenant.accepted_operation_grants(id,scope_type,tenant_id,actor_id,accepted_operation_owner,accepted_operation_id,accepted_action,resource_id,accepted_permission_version,allowed_actions,issued_at,mode) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,now(),'continue_original') ON CONFLICT(accepted_operation_owner,accepted_operation_id) DO NOTHING`, "grant_"+randomID(), scope, null(tid), d.ActorId, ownerName(actual.Owner), actual.OperationId, actionName(d.Action), actual.ResourceId, d.PermissionVersion, names)
	if e != nil {
		return nil, persistence(e)
	}
	g, e := readGrant(ctx, tx, actual.OperationId, actual.Owner)
	if e != nil {
		return nil, e
	}
	if g.ActorId != d.ActorId || g.AcceptedOperationOwner != actual.Owner || g.AcceptedAction != action || g.AcceptedPermissionVersion != d.PermissionVersion || g.ResourceId != actual.ResourceId || !proto.Equal(g.Scope, d.Scope) || len(g.AllowedActions) != len(r.AllowedActions) {
		return nil, denied()
	}
	for _, a := range g.AllowedActions {
		if !seen[a] {
			return nil, denied()
		}
	}
	if e = tx.Commit(); e != nil {
		return nil, persistence(e)
	}
	return g, nil
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readGrant(ctx context.Context, db queryer, key string, owner api.OwnerEnum) (*api.AcceptedOperationGrant, error) {
	where := "id=$1"
	args := []any{key}
	if owner != 0 {
		where = "accepted_operation_id=$1 AND accepted_operation_owner=$2"
		args = append(args, ownerName(owner))
	}
	g := &api.AcceptedOperationGrant{}
	var tid sql.NullString
	var actions []string
	var mode, acceptedOwner, acceptedAction string
	var issued time.Time
	e := db.QueryRowContext(ctx, `SELECT id,tenant_id,actor_id,accepted_operation_owner,accepted_operation_id,accepted_action,resource_id,accepted_permission_version,allowed_actions,mode,issued_at FROM tenant.accepted_operation_grants WHERE `+where+` AND revoked_at IS NULL AND obligation_completed_at IS NULL AND (expires_at IS NULL OR expires_at>now())`, args...).Scan(&g.Id, &tid, &g.ActorId, &acceptedOwner, &g.AcceptedOperationId, &acceptedAction, &g.ResourceId, &g.AcceptedPermissionVersion, postgresmigrate.StringArrayScanner(&actions), &mode, &issued)
	if e != nil {
		return nil, persistence(e)
	}
	g.Scope = &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}}
	if tid.Valid {
		g.Scope.Scope = &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: tid.String}}
	}
	for _, a := range actions {
		g.AllowedActions = append(g.AllowedActions, api.AuthorizationActionEnum(api.AuthorizationActionEnum_value["AUTHORIZATION_ACTION_ENUM_"+a]))
	}
	g.Mode = api.AcceptedGrantMode(api.AcceptedGrantMode_value["ACCEPTED_GRANT_MODE_"+strings.ToUpper(mode)])
	g.IssuedAt = timestamppb.New(issued)
	g.AcceptedOperationOwner = api.OwnerEnum(api.OwnerEnum_value["OWNER_ENUM_"+strings.ToUpper(acceptedOwner)])
	g.AcceptedAction = api.AuthorizationActionEnum(api.AuthorizationActionEnum_value["AUTHORIZATION_ACTION_ENUM_"+acceptedAction])
	return g, nil
}
func (s *Service) authorizeGrant(ctx context.Context, r *api.AuthorizationRequest) (*api.AuthorizationDecision, error) {
	g, e := readGrant(ctx, s.DB, r.GetAcceptedOperationGrantId(), 0)
	if e != nil {
		return nil, e
	}
	client, action, actions := s.grantOwner(g.AcceptedOperationOwner, g.AcceptedAction)
	if g.Mode == api.AcceptedGrantMode_ACCEPTED_GRANT_MODE_REVOKED || g.ActorId != r.ActorId || !proto.Equal(g.Scope, r.Scope) || client == nil || g.AcceptedAction != action {
		return nil, denied()
	}
	allowed := false
	for _, a := range g.AllowedActions {
		if a == r.Action {
			for _, permitted := range actions {
				allowed = allowed || a == permitted
			}
		}
	}
	if !allowed {
		return nil, denied()
	}
	var active bool
	e = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tenant.tenants t JOIN tenant.tenant_members m ON m.tenant_id=t.id WHERE t.id=$1 AND m.actor_id=$2 AND t.status='active' AND m.revoked_at IS NULL AND m.role IN ('admin','owner'))`, g.Scope.GetTenant().GetTenantId(), g.ActorId).Scan(&active)
	if e != nil {
		return nil, persistence(e)
	}
	if !active && g.Mode == api.AcceptedGrantMode_ACCEPTED_GRANT_MODE_CONTINUE_ORIGINAL {
		if _, e = s.DB.ExecContext(ctx, `UPDATE tenant.accepted_operation_grants SET mode='closeout_only' WHERE id=$1 AND mode='continue_original'`, g.Id); e != nil {
			return nil, persistence(e)
		}
		g.Mode = api.AcceptedGrantMode_ACCEPTED_GRANT_MODE_CLOSEOUT_ONLY
	}
	if !active || g.Mode == api.AcceptedGrantMode_ACCEPTED_GRANT_MODE_CLOSEOUT_ONLY {
		closeout := r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEREFERENCE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION
		switch {
		case g.AcceptedOperationOwner == api.OwnerEnum_OWNER_ENUM_SERVE:
			// Resolve and close only the accepted delivery. Acquiring or binding a
			// new reference remains a mutation and ends with the authority.
			closeout = closeout || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES
		case g.AcceptedOperationOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE && g.AcceptedAction == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEWORKSPACE:
			// A deletion is itself the closeout of its Workspace: retiring the
			// delivered runtime, releasing the frozen resources, recording the
			// confirmed deletion and settling the original charge all finish the
			// obligation that was already accepted. The surface stays exactly the
			// deletion's own, so ending the interactive authority cannot widen it.
			closeout = containsAction(workspaceDeletionActions, r.Action)
		case g.AcceptedOperationOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE:
			// A charge is a new effect and stops with the authority; the readback of the
			// charge already issued stays available so an unknown obligation can still
			// be reconciled against its own original code. Suspending accepted Fabric
			// resources is also allowed in closeout mode so a newly suspended Tenant can
			// freeze its Workspace resources, whereas resuming remains denied while the
			// Tenant is inactive. Refunding a failed renewal reverses a charge that
			// failed at provider renewal.
			closeout = ((g.AcceptedAction == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE ||
				g.AcceptedAction == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE) &&
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT) ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPPEDWORKSPACE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDACCEPTEDRESOURCES ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSUPPLEMENTONDELETION ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READNEXTPERIODOBLIGATION ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READRENEWALCONSENT ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEREFERENCE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE ||
				r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION
		}
		if !closeout {
			return nil, denied()
		}
	}
	evidence, e := client.ReadOwnerCommit(ctx, &api.ReadOwnerCommitRequest{Owner: g.AcceptedOperationOwner, OperationId: g.AcceptedOperationId, ResourceId: g.ResourceId})
	if e != nil {
		return nil, e
	}
	d, e := s.context(ctx, evidence.GetAuthorizationContextId())
	if e != nil {
		return nil, e
	}
	if !validOwnerCommit(evidence, d, g.AcceptedOperationOwner, action) || evidence.OperationId != g.AcceptedOperationId || evidence.ResourceId != g.ResourceId || evidence.ActorId != g.ActorId || !proto.Equal(evidence.Scope, g.Scope) || d.PermissionVersion != g.AcceptedPermissionVersion {
		return nil, denied()
	}
	matched := false
	if g.AcceptedOperationOwner == api.OwnerEnum_OWNER_ENUM_SERVE {
		switch r.AudienceOwner {
		case api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL:
			matched = r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS &&
				r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG && r.Resource.GetId() == ""
		case api.OwnerEnum_OWNER_ENUM_CAPABILITY:
			if r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION &&
				(r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION ||
					r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ACQUIREREFERENCE ||
					r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDREFERENCE ||
					r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEREFERENCE) {
				for _, resource := range evidence.ContinuationResources {
					matched = matched || proto.Equal(resource, r.Resource)
				}
			}
		case api.OwnerEnum_OWNER_ENUM_FABRIC:
			matched = r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES &&
				proto.Equal(r.Resource, evidence.AuthorizationResource)
		}
	} else if g.AcceptedOperationOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE {
		workspaceResourceID := g.ResourceId
		if g.AcceptedAction == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEWORKSPACE ||
			g.AcceptedAction == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_EXECUTESCHEDULEDPLANCHANGE {
			workspaceResourceID = evidence.GetAuthorizationResource().GetId()
		}
		// The frozen Runtime Release read is a catalog read, not a Workspace-resource
		// action: it names the Runtime Control catalog with no resource id, so it is
		// matched as its own bounded clause rather than under the Workspace resource.
		matched = (r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL && r.Action == workspaceListRuntimeVersions && r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG && r.Resource.GetId() == "") ||
			(r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CREATEQUOTE && r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG && r.Resource.GetId() == "") ||
			(r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE && r.Resource.GetId() == workspaceResourceID &&
				((r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_FABRIC && (r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PROVISIONACCEPTEDRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_PREFLIGHTFABRICCAPACITY || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPFABRICRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STARTFABRICRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEFABRICRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREFABRICRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETFABRICARCHIVEDOWNLOADURL || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DELETEACCEPTEDRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RENEWACCEPTEDRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SUSPENDACCEPTEDRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESUMEACCEPTEDRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESIZEACCEPTEDRESOURCES || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_OBSERVERESOURCES)) ||
					(r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_RESOURCE_CATALOG && (r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETQUOTE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_COMPLETEACCEPTEDOBLIGATION)) ||
					(r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_LEDGER && (r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDRECEIPT || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_APPENDPLANCHANGEEVIDENCE)) ||
					(r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_SERVE && (r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESERVERUNTIME || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DRAINSERVEDELIVERY || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTORESERVEDELIVERY || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RETIRERUNTIME || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RESTOREAFTERRESOURCECHANGE)) ||
					(r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_GATEWAY && (r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEACCEPTEDOBLIGATION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSTOPPEDWORKSPACE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_CHARGEPLANCHANGESUPPLEMENT || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_DEBITSCHEDULEDPERIOD || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READWALLETACTION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDCONFIRMEDDELETION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDRENEWALFAILURE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDPLANCHANGECOMPENSATION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_REFUNDSUPPLEMENTONDELETION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET)) ||
					(r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_WORKSPACE && (r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READSUBSCRIPTIONPLANSTATE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READNEXTPERIODOBLIGATION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READPLANCHANGEFAILURE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READRENEWALCONSENT || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETPLANCHANGE)) ||
					// Delivering the accepted model configuration splits the managed-key binding across
					// its two owners: Gateway issues and allowlists the opaque key, while Fabric binds
					// the approved Secret into the exact runtime and reads the version back. Both are
					// continuations of the same accepted Workspace obligation, so the action is
					// admitted at the audience that owns each RPC rather than only at Gateway.
					(r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_FABRIC && r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDMANAGEDSECRET)))
		if r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_CAPABILITY && r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_VERSION &&
			(r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ACQUIREREFERENCE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BINDREFERENCE || r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEREFERENCE) {
			for _, v := range evidence.ContinuationResources {
				matched = matched || proto.Equal(v, r.Resource)
			}
		}
	} else if r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRUNTIMEVERSIONS {
		matched = r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_RUNTIME_CONTROL && r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_CATALOG && r.Resource.GetId() == ""
	} else if r.Action == api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETCAPABILITYVERSION {
		matched = r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_CAPABILITY && r.Resource.Kind == api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_BUILD && r.Resource.GetId() == g.ResourceId
	} else if r.AudienceOwner == api.OwnerEnum_OWNER_ENUM_CAPABILITY {
		for _, v := range evidence.ContinuationResources {
			if proto.Equal(v, r.Resource) {
				matched = true
			}
		}
	}
	if !matched {
		return nil, denied()
	}
	return s.saveDecision(ctx, r, g.AcceptedPermissionVersion)
}
