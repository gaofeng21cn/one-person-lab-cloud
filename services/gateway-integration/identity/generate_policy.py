"""Compile the canonical API contract into the contract-derived runtime tables.

It emits two tables that must not drift from the SSOT and must not be
hand-maintained:

  1. the CloudIdentity authorization policy, and
  2. the Console BFF's HTTP success status per routed action.

Both are read from the same `03_api_contract_complete.yaml`, so a declared
permission or success code reaches the running guard without a second, hand-
written list.


The table is the role/delegation policy AuthorizeAction enforces. It is generated
wholesale per served owner from the single canonical owner/action/permission
source, so a role rule can neither be hand-maintained twice nor hand-minimized
into a second policy. A row is policy, not a capability: authorization still
requires a live session, the current role and an actual RPC caller, so a row for
an operation this tree does not yet route is inert rather than an enabled feature.

Session-only operations (anonymous/authenticated) and the invitee-bound
acceptInvitation are not role rows: a live session together with the owner's own
object readback is what authorizes them, so they are handled explicitly and never
appear as a grantable tenant role.
"""
from pathlib import Path
import subprocess
import yaml
root=Path(__file__).resolve().parents[3]
api=yaml.safe_load((root/'docs/spec/target/03_api_contract_complete.yaml').read_text())
# Owner surfaces served by CloudIdentity's policy: the current owner processes and
# the ones whose work packages are switching their real callers to this authority.
# Owner surfaces CloudIdentity authorizes. The set is every owner whose operations
# are reachable through the BFF or whose work package has already switched a real
# caller to this authority; an owner is added once, wholesale, never per action.
# 'bff' is admitted so the audience_overrides below can name the workspace
# audience the Console's two administrative-operation reads actually carry;
# session-only and route-resolved reads are exempted and never become rows.
owners={'capability','build','tenant','resource_catalog','serve','workspace','gateway','runtime_control','bff','ledger'}
# Runtime Control policy rows live in this table because CloudIdentity is the one
# authorization owner; the x-owner below is the audience the decision names.
runtime={'listRuntimeVersions','registerRuntimeVersion','setRuntimeVersionStatus','getBuildRuntimePolicy','setBuildRuntimePolicy'}
# getWorkspaceAccess is the Serve access fact reachable through the BFF. Its
# operation is named on ServeProductService and Serve owns
# serve.agent_runtime_instances/serve.access_bindings, so the audience is serve
# even though the operation routes through the Workspace product path.
# The Console's two admin-operation surfaces are read through the Workspace
# administrative product path, so the audience CloudIdentity names is
# workspace even though the contract operation carries no x-owner of its
# own (getOperation is a route-resolved session read and stays exempt).
audience_overrides={'getWorkspaceAccess':'serve','listAdminOperations':'workspace','reconcileOperation':'workspace'}
session_only={'getLoginContext','login','logout','getSession','beginPasskeyLogin','finishPasskeyLogin','listPasskeys','beginPasskeyRegistration','finishPasskeyRegistration','deletePasskey','getNotificationEmail','startNotificationEmailVerification','confirmNotificationEmailVerification','deleteNotificationEmail','getSelfUserExternalBinding','issueServiceGrant','getServiceGrantJWKS','upsertClientPushDevice','deleteClientPushDevice','registerOidcClient','getRuntimeFeatures'}
# The personal Gateway Key surface belongs to the signed-in User, not to a Tenant
# role: the reads and the writes over the same personal Key are both bound to the
# live User's own delegated Sub2API credential. They never become grantable tenant
# roles, so they carry no role row.
# The announcement surface is bound the same way: a platform announcement is read by
# every authenticated User, and the read receipt belongs to that User alone. Neither
# the read nor the receipt is a Tenant grant, so both stay session-bound. The
# publication and withdrawal commands remain platform administrator rows.
subject_bound={'acceptInvitation','getWallet','getUsageSummary','listPersonalGatewayKeys','getPersonalGatewayKey','listPersonalGatewayGroups','listPersonalGatewayKeyUsage','getPersonalGatewayKeyUsageSummary','listPersonalGatewayUsage','getPersonalGatewayUsageSummary','createPersonalGatewayKey','updatePersonalGatewayKey','revealPersonalGatewayKey','revokePersonalGatewayKey','getLinkRelayEntitlement','listSoftwareEntitlements','downloadSoftwarePackage','listCallerServiceEntitlements','listAnnouncements','markAnnouncementRead','listPersonalGatewayUsageMonths','exportPersonalGatewayUsage'}
# An Operation is read through an explicit owner route, so the contract names no
# single Operation writer and getOperation carries no x-owner of its own. The
# audience is the route the caller chose, so CloudIdentity decides it as a
# route-resolved session read rather than as one owner's role row; emitting a row
# would pin every owner's Operation read to one arbitrary owner.
route_resolved={'getOperation'}
# Companion ingestion authenticates against the service catalog digest.
service_authenticated={'ingestCompanionServiceUsageReport'}
lines=['// Code generated from the canonical API permissions; DO NOT EDIT.','package identity','import api "opl-cloud/packages/contracts/go/api"','type actionPolicy struct {owner api.OwnerEnum; roles []string}','var actions = map[api.AuthorizationActionEnum]actionPolicy{']
for methods in api['paths'].values():
 for x in methods.values():
  if not isinstance(x,dict) or x.get('x-owner') not in owners: continue
  action=x['operationId'];owner=x['x-owner']
  if action in session_only or action in subject_bound or action in route_resolved or action in service_authenticated: continue
  if action in runtime:owner='runtime_control'
  if action in audience_overrides:owner=audience_overrides[action]
  roles=','.join('"'+v+'"' for v in x['x-permission'])
  lines.append(f'api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_{action.upper()}:{{api.OwnerEnum_OWNER_ENUM_{owner.upper()},[]string{{{roles}}}}},')
# Internal read-only policies share the same canonical owner/role source without
# adding a public Fabric HTTP route or broadening accepted-operation actions.
for action, policy in api.get('x-internal-action-policies', {}).items():
 owner = policy['owner']
 roles = ','.join('"'+v+'"' for v in policy['permission'])
 lines.append(f'api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_{action.upper()}:{{api.OwnerEnum_OWNER_ENUM_{owner.upper()},[]string{{{roles}}}}},')
# Internal owner-action policies share the same canonical owner/role source
# without adding a public HTTP route or broadening accepted-operation actions.
# A platform-scoped operator read also carries the resource shape it is
# allowed to name; a tenant-scoped owner action binds its own Tenant instead
# and is authorized against that Tenant.
for action, policy in api.get('x-internal-action-policies', {}).items():
 if (policy['scope'], policy['resource']) not in (('platform', 'workspace'), ('platform', 'tenant'), ('tenant', 'tenant')):
  raise ValueError(f'Unsupported internal action scope/resource: {action}')
lines+=['}', '', '// Internal read constraints come from the same canonical policy as their roles.',
        'type internalReadPolicy struct { scope string; resource api.AuthorizationResourceKind }',
        'var internalReadPolicies = map[api.AuthorizationActionEnum]internalReadPolicy{']
for action, policy in api.get('x-internal-action-policies', {}).items():
 if policy['scope'] == 'platform' and policy['resource'] == 'workspace':
  lines.append(f'api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_{action.upper()}:{{"platform",api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE}},')
 elif policy['scope'] == 'platform' and policy['resource'] == 'tenant':
  lines.append(f'api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_{action.upper()}:{{"platform",api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT}},')
lines+=['}']
# Project only the continuation methods consumed by the current Serve update
# chain. The canonical workflow may describe later capabilities; they do not
# become issuable runtime grants until there is an admitted consumer.
serve_update_supported = {
 'listRuntimeVersions', 'getCapabilityVersion', 'acquireReference',
 'bindReference', 'releaseReference', 'observeResources',
}
serve_update = api['x-accepted-operation-actions']['update_workspace']
missing = serve_update_supported - set(serve_update)
if missing:
 raise ValueError(f'Serve update continuations missing from canonical workflow: {sorted(missing)}')
lines += ['', '// serveUpdateActions is the implemented subset of update_workspace.',
          'var serveUpdateActions = []api.AuthorizationActionEnum{']
for action in serve_update:
 if action in serve_update_supported:
  lines.append(f'api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_{action.upper()},')
lines += ['}']
serve_rollback_supported = {
 'listRuntimeVersions', 'acquireReference', 'bindReference',
 'releaseReference', 'observeResources',
}
serve_rollback = api['x-accepted-operation-actions']['rollback_workspace']
missing_rollback = serve_rollback_supported - set(serve_rollback)
if missing_rollback:
 raise ValueError(f'Serve rollback continuations missing from canonical workflow: {sorted(missing_rollback)}')
lines += ['', '// serveRollbackActions is the implemented subset of rollback_workspace.',
          'var serveRollbackActions = []api.AuthorizationActionEnum{']
for action in serve_rollback:
 if action in serve_rollback_supported:
  lines.append(f'api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_{action.upper()},')
lines += ['}']
out=Path(__file__).with_name('policy_generated.go')
out.write_text('\n'.join(lines)+'\n')
# The generated tables are committed source, so emit them already formatted;
# otherwise a regeneration would show formatting churn unrelated to a change.
subprocess.run(['gofmt','-w',str(out)],check=True)

# The BFF guard answers with the status the contract declares for the operation,
# so an operation whose declared code is not the write default (202/204/200)
# cannot silently answer 201 instead.
bff=root/'apps/console-bff/internal/httpapi/status_generated.go'
status=['// Code generated from the canonical API success codes; DO NOT EDIT.','package httpapi','import api "opl-cloud/packages/contracts/go/api"','','// successStatus is the HTTP status the canonical contract declares for each routed','// operation. publisherRoute answers with this value, so a response code cannot be','// hand-maintained per route and cannot drift from the contract.','var successStatus = map[api.AuthorizationActionEnum]int{']
for methods in api['paths'].values():
 for x in methods.values():
  if not isinstance(x,dict) or 'operationId' not in x: continue
  if x.get('x-response-status-owner') == 'admin_system_handler': continue
  codes=sorted(int(c) for c in x.get('responses',{}) if str(c).startswith('2'))
  if not codes: continue
  action=x['operationId']
  if action in service_authenticated: continue
  enum='api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_'+action.upper()
  status.append(f'{enum}: {min(codes)},')
status+=['}']
status+=['', '// errorStatus is the canonical public status for an owner-supplied business error.', 'var errorStatus = map[api.ErrorCodeEnum]int{']
for code, definition in api['x-error-http-status'].items():
 if definition['httpStatus'] is None: continue
 status.append(f'api.ErrorCodeEnum_ERROR_CODE_ENUM_{code}: {definition["httpStatus"]},')
status+=['}']
bff.write_text('\n'.join(status)+'\n')
subprocess.run(['gofmt','-w',str(bff)],check=True)
