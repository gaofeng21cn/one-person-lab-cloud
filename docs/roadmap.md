# OPL Cloud Roadmap And Current Gaps

Owner: `opl-cloud`
Purpose: `open_outcomes_and_acceptance`
State: `active`

This page tracks only open gaps and acceptance outcomes. Current evidence belongs
to [status.md](status.md); durable decisions belong to [decisions.md](decisions.md);
target ownership belongs to [architecture.md](architecture.md). Completed work is
removed here and preserved in Git history.

## Priority Outcomes

### Protected Same-Candidate Lifecycle & Paid Customer Acceptance

Close end-to-end customer lifecycle verification for the latest Cloud Candidate on
`opl-instance-medopl` Tencent/TKE:

- Default OPL App launch (`create -> quote -> debit -> Fabric provision -> Serve delivery -> readiness -> access -> renewal -> deletion -> refund/reconcile -> Ledger receipt`), plus custom Agent Package build-to-serve E2E on TKE.
- The renewal step of that chain is implemented end-to-end across Resource
  Catalog, Fabric, CloudIdentity, Workspace, Console BFF, and Console UI for
  active pre-expiry paid Workspaces, and still requires live Tencent/TKE
  acceptance verification. A Workspace whose paid term already ended is refused
  before any charge, because the provider extends the prepaid period from its
  own deadline and cannot cover a month that starts now.
- Verify that one customer deletion reaches confirmed CBS final release, compute
  absence, and settlement through the installed Fabric path without an operator
  releasing the recycled disk.
- Invoke protected J0 READY producer against the same Candidate digest and capture Instance-side profile-digest-bound installation summary receipts.
- Retire the remaining 11 zero-replica split Deployments on Instance only after fresh readback confirms zero active traffic.

### PlanChange v2 (D17 Resource Plan Resize & Downgrade Execution)

Implement the [D17 settlement and lifecycle specification](invariants.md#plan-change-and-settlement-d17):

- Resource Catalog typed `PlanChangePolicy` & exact micro-USD ceil/floor proration (`unusedSupplement` / `upgradeCharge`).
- Workspace `PlanChange` state machine (`upgrade_immediate` and next-period `downgrade_next_period` scheduled at `paidThrough`), cancellation CAS and billing calendar boundary enforcement.
- Fabric compute/CBS provider adaptation (`ResetInstancesType` / pool replacement + `ResizeDisk` without shrinking prepaid disks).
- Console quote preview, active-plan display and explicit error/pending surfaces.

### Build Three-Input W01 End-to-End Parity

- Ensure `packageVersionId` + `runtimeVersionId` + independent approved `webuiVersionId` claims, `build.artifact_confirmed.v1` Outbox/Inbox handoff, and BFF `ownerOperation`/receipt projections are fully exercised by production builds and protected TKE delivery without synthetic fallbacks.

### Agent Read Carrier Adoption

- Roll out Cloud's read-only MCP endpoint (`/api/v2/mcp`), same-origin quote review and 1-hour parent-session-bound helper credentials (`runtime/cloud-connect.md`) to an installed OPL App / Studio Host under the same CloudIdentity account.

### Manual Workspace Renewal

A paid Workspace that reaches the end of its period still has no renewal. The
Resource Catalog prices one renewal offer, the Fabric owner extends the
provider's prepaid month for the same compute and storage the Workspace already
owns, the identity owner grants the renewal obligation, and the Workspace owner
runs the renewal as one accepted obligation: charged once, extended by the
provider, and committed as a new subscription period that continues the
confirmed paid-through. What is still open:

- A Workspace that stopped at expiry does not come back. A renewal of an
  expired Workspace is refused before any charge — the provider extends the
  prepaid period from its own deadline, so a period that already ended cannot
  produce a renewed period the provider also covers — and a stopped Workspace
  therefore has no renewal path back to its paid state. Reviving it needs a
  separate owner-authorized path, not a renewal.
- A provider that refuses the extension after the charge leaves the renewal
  pending with the money already taken. No refund path exists for a renewal the
  provider would not deliver.

### Generic Agent WebUI Console And Model Links

The generic Agent WebUI guides customers when model access is missing or a
session expires, and renders console/model links only if the Runtime explicitly
publishes an absolute `consoleUrl` (plus `workspaceId` for the direct model
configuration path). Because the Console and Workspace entry run on separate
hosts by installation contract and the Runtime does not yet publish those
fields, closing direct cross-host navigation requires one named upstream fact
rather than a guessed relative URL.

Serve now states that fact. It publishes the installation's declared Console
address (`OPL_PUBLIC_URL`) and the confirmed route's Workspace on the request it
forwards to a Workspace application, as `X-Opl-Console-Url` and
`X-Opl-Console-Workspace-Id`. The address is published only when it is an
absolute http/https URL: an installation that declared none states none, and a
caller's own value for either name is replaced by Serve's own. What remains is
the Runtime reading those two headers and publishing them in `/api/auth/user`,
which is where the WebUI reads them from.

### Private Software Package Entitlements & Controlled Delivery

Deliver the Cloud-governed restricted Software Center package authorization flow
defined in [software-package-entitlements.md](software-package-entitlements.md)
after Framework v2 Wave 1 single-writer source storage lands:

- `CloudIdentity` (`opl_tenant`): add `tenant.package_entitlements` and
  `tenant.link_relay_entitlements` (both fail-closed allowlists with atomic
  operator grant/revoke commands, audit/idempotency records, and an initial
  active-Gateway-user allowlist seed step for OPL Link Relay), plus planned
  DB-backed `tenant.platform_admins` delegation preserving
  `OPL_PLATFORM_ADMIN_SUBJECTS` as immutable bootstrap/break-glass roots.
- Console BFF & Operator UI: expose operator package, Link Relay, and
  delegated-admin governance alongside Workspace purchase eligibility, and add
  `GET /api/v2/software/entitlements` plus
  `POST /api/v2/software/packages/{packageId}/download` (Stage 1 server-only
  GHCR fetch with PVC `sha256` blob cache; Stage 2 private COS Presigned URLs).
- Cross-repo alignment: wire OPL Link control-plane admission against
  `CloudIdentity` (`403` -> `companion_access_denied` without touching the WS
  data plane), wire `@opl/pack` Gateway-session source consumption in
  `one-person-lab`, and simplify `opl-studio` Software Center to use the active
  OPL Gateway account by default while keeping public packages zero-login.

### Unified Service Entitlements & Endpoint Discovery

Implement Cloud-governed companion admission and zero-URL client bootstrap as
specified in [service-entitlements-and-discovery.md](service-entitlements-and-discovery.md):

- `CloudIdentity` (`opl_tenant`): add `tenant.service_entitlements` migration,
  admission evaluator (`allowlist_only` and
  `active_gateway_default_with_overrides`), Console `/operator` grant/revoke and
  override governance, and Ed25519 `grant_token` signing with JWKS publication
  (`GET /.well-known/opl-grant-jwks.json`).
- Instance Service Catalog & Console BFF: bind instance-owned `service_id ->
  { default_origin, audience, admission_mode }` configuration and expose
  non-browser `POST /api/v2/client/service-grant` (supporting direct Gateway
  login with optional 2FA challenge or existing Gateway Bearer session).
- Consumer Cutover: adopt `service-grant` verification and `actor_id` isolation
  across `opl-netfleet-cloud` / `site-sync` and unify `opl-link` admission on the
  same entitlement boundary.

## Workspace Key And Customer Read Boundaries

Complete migration of the remaining transitional customer reads off delegated
process-local custody onto canonical domain owners:

1. **Personal Gateway Key & Balance Reads**: The key CRUD and the balance
   history and endpoint reads are owned by the Gateway Integration owner, and
   the Console reaches them through the Console BFF over the owner's typed
   client. The transitional delegated custody and the legacy `/api/*` Gateway
   panels are gone with the retired Control Plane service, so the Gateway owner
   is the only writer and the only reader of those facts.
   - The customer's account status is bidirectional at the Tenant owner:
     suspending a Tenant suspends that customer because a personal customer
     owns exactly one Tenant and the owner's own fences refuse a suspended
     Tenant, and the platform administrator re-enables a suspended account
     through `POST /api/v2/admin/tenants/{tenantId}/reenable`, restoring the
     Tenant, its permission version and its durable Operation in one
     transaction. The Workspace resume continuation the re-enable contract
     describes is still open, and it is open for a concrete reason: the
     Workspace owner suspends a Workspace only for a paid term that expired or a
     resource that went absent, and it recovers those on its own sweep when the
     paid term is valid again and the resources are present. The Cloud's tenant
     suspension pauses no Workspace, so "the Workspaces that the tenant
     suspension stopped" is an empty set today, and the tenant-to-workspace
     coordination rpc (`TenantWorkspaceCoordination`) plus the
     `getTenantLifecycleOperation` readback that would carry the sub-operations
     are published but implemented nowhere.
   - The retired runtime read of the frozen `tenant.tenant_repository_bindings`
     table now has a closed precondition instead of an open one: the owner
     startup gate refuses to serve while the one-time handover leaves any
     historical destination unheld — an unattributable, conflicting or failed
     row, and a released row whose destination the owner does not hold. The
     slice is not closed until an acceptance environment has read a handover
     report with `unattributable=0`, `conflicting=0`, `failed=0` and
     `released_unheld=0` and every reported row has a recorded operator
     decision. The frozen table stays as provenance and is never deleted, and
     the accepted Build executor references and artifact history keep their own
     copies.
   - The administrator's balance change has moved to the Gateway owner: the
     owner reserves the operation, moves the balance once and settles it from
     the Gateway's own balance history. One continuation is still open:
     - **Three platform-operator commands still have no owner.** The operator
       account disable, the billing review resolution and the workspace launch
       recovery have no Cloud BFF route, so the Console refuses them by name
       (`operator_write_unavailable`) rather than posting to a route nobody
       registers. The commands that do have an owner are open: the announcement
       owner's publish and withdraw, the tenant administrator's wallet
       adjustment — which names the contract's `amountUSDMicros` — and the
       customer provisioning receipt reached the owners' own commands in #1374,
       and the `!cloudIdentity` switch and the `operatorWriteRoute`
       interception that used to choose between two tracks are gone with the
       retirement. The platform operator's account-level wallet adjustment had
       no route either and is retired with the legacy track.
2. **Retired Control Plane Residue & Unowned Obligations**: The service is
   retired, so what remains is the residue it left and the obligations it held:
   - The retirement residue gate is green. `tools/verify-no-control-plane.ts`
     has reached its last slice, so all thirteen of its assertions are active and
     none is pending, and no repository path names the retired source directory.
     The route ownership guard reads the browser facing process that survives:
     `tests/contracts/browser-route-client-ownership.test.ts` derives the Console
     BFF's own registrations and the clients that reach them.
   - The retired service is still named in the source comments and in the
     envelope source labels. Measured on the residue gate's own code surface
     (every Go, TypeScript, JavaScript and MJS file outside `docs/`, `deploy/`
     and the gate itself): 315 lines in 124 files still say "Control Plane" or
     "control plane", including the published contract package
     (`packages/contracts/go/workspace_delete.go` still describes the deletion
     policy as "owned by Control Plane"). The same holds for the envelope
     `source` labels that still answer `control-plane` for reads no owner
     publishes. The browser bundle names none of it: the Console's own API
     guard refuses every path outside `/api/v2/`, so the last `/api/` literal
     left the bundle with the retirement. Measured on the same code surface,
     counting each retired route once and never against a prefix of itself,
     40 occurrences of the retired console routes remain in 20 files of the
     qualification and browser test layer; two of those files name the retired
     shape as the negative example of the route guards, and one Go
     qualification test reaches the deployed application's own
     `/api/auth/login`. No path names the retired service and no assertion
     scans that prose, so these are stale statements rather than executable
     residue; they have to be rewritten to the current owners before the
     published contract stops describing a service that no longer exists.
   - The retirement changes the `source` label three of the operator reads
     answer, and the Instance repository reads those labels. On `main` the
     Console BFF answers `control-plane+workspace` for the overview,
     `control-plane` for the health read and `control-plane+fabric` for the
     runtime observations; after the retirement it answers
     `tenant+gateway+workspace+fabric`, `gateway+workspace+fabric` and
     `workspace+fabric`. The remaining operator reads keep their labels. A
     consumer that asserts one of the three changed labels therefore matches
     the product it was written against and nothing else: the Instance's
     re-pointing to `/api/v2/operator/*` works against the product that runs
     today, and its label assertions have to hold for both the product that
     runs today and the one this pull request builds. Asserting that the
     retired owner is no longer named holds for both; asserting one exact
     string holds for only one of them.
   - `opl-instance-medopl` still signs in through the retired service's own
     authentication routes. The retired service was the only process that
     registered `POST /api/auth/login`, `GET /api/auth/me` and
     `POST /api/auth/logout` (`services/control-plane/internal/server/routes_auth.go`),
     so the Instance repository's login calls answer 404 as soon as the service
     is gone, and every readback lane that opens a session fails with them. The
     Console BFF publishes the surviving surface: `POST /api/v2/auth/login`,
     `GET /api/v2/auth/session` and `POST /api/v2/auth/logout`, plus
     `GET /api/v2/auth/context`, which the login reads the CSRF token from.
     The sign-in is a write method, so it carries the same write guard as every
     other command. The Instance owner has to re-point the sign-in; the callers
     are `tools/workspace-application-delivery.mjs:43`,
     `tools/workspace-special-chain-acceptance.mjs:507` and `:732`,
     `tools/workspace-billing-settlement-probe.mjs:88`,
     `tools/workspace-application-deployment-qualification-readback.mjs:412`,
     `tools/workspace-state-observation.mjs:1442`,
     `tools/tke-native-dialogue-readback.mjs:542` and `:879`,
     `tools/fresh-workspace-readback.mjs:617` and `:787`,
     `tools/workspace-runtime-retirement.mjs:385`,
     `tools/workspace-runtime-image-client.mjs:120`,
     `tools/tencent-tke-provider-boundary.mjs:427` and `:484`,
     `tools/validate-workflow-boundary.mjs:196` and `:236`, and the comment in
     `tools/console-browser-login-readback.mjs:21`. The routes the deployed
     application serves under the same names are a different surface and stay
     as they are.
   - `opl-instance-medopl` still calls three routes that no process in this
     repository serves: `GET /api/management/state`,
     `GET /api/operator/application-deployments/{operationId}` and
     `GET /api/operator/workspace-runtime-image-policy`. The Instance owner has to
     change those callers. Verified on the Instance repository's current head, the
     callers are `tools/workspace-application-deployment-qualification-readback.mjs:427`
     and `:444`, `tools/workspace-state-observation.mjs:1453`,
     `tools/workspace-runtime-image-client.mjs:135`,
     `tools/workspace-special-chain-acceptance.mjs:860`, and the allowed-route
     list in `tools/validate-workflow-boundary.mjs:175-176`.
     Two of the three are not leftovers but surfaces the retired service kept
     **only** for the Instance installation, and its own source says so:
     `services/control-plane/internal/server/routes_state.go` registers
     `GET /api/management/state` with the comment "The Instance installation
     reads this surface directly, so the route stays registered even though no
     Cloud repository calls it", and
     `services/control-plane/internal/server/workspace_application_history_routes.go`
     registers `GET /api/operator/application-deployments/{operationId}` with
     the same sentence. The first assembled a snapshot of fourteen fact
     families out of the retired service's own tables; the second read one row
     of the retired service's own `runtime_operations` table. Neither has a
     surviving owner, and neither may simply be retired, because the acceptance
     run this release exists for reads them.
   - Two of the Instance's reads have a surviving route that publishes a
     **thinner projection** than the retired service did, so the Instance
     cannot be re-pointed at them without weakening what it asserts.
     `GET /api/v2/operator/workspaces/{workspaceId}` publishes the Workspace
     owner's canonical DTO composed with the Fabric and Serve facts, and it
     answers the account mapping, the user profile and the purchase receipt as
     unavailable (`retained_account_mapping_not_provided`,
     `user_profile_not_provided`, `receipt_not_read`,
     `apps/console-bff/internal/httpapi/operator_workspaces.go:163-165`), and
     it carries no compute, storage, attachment or runtime bindings. The
     retired service's projection carried all of them, because it read its own
     tables. The Instance's delivery lane binds the delivered Pod's resource
     identifiers to the owner's row and the purchase receipt
     (`tools/workspace-application-delivery.mjs:221`), and its fresh readback
     reads the same owner row (`tools/fresh-workspace-readback.mjs:810`).
     `GET /api/v2/workspaces/{workspaceId}/deletion` publishes the owner's own
     `WorkspaceDeletion` message, while the Instance's delete-and-refund lane
     reads the retired service's deletion vocabulary — `status`, `phase`,
     `stage`, `pageState`, `reasonCode`, `lastReadbackAt`, `refundPolicyVersion`,
     `refundUsdMicros` and `originalChargeUsdMicros`
     (`tools/workspace-delete-refund.mjs:385`). Both are product gaps rather
     than route gaps: either this repository publishes the retained mapping and
     the deletion receipt, or the Instance's lanes accept the thinner
     projection and change what they assert.
   - Two more of the retired service's reads have no owner either, and the
     Instance repository still calls them:
     `GET /api/workspaces/{workspaceId}/runtime-status` and
     `GET /api/workspaces/{workspaceId}/gateway-budget`. The first had no browser
     face at all: the surviving Fabric owner publishes the runtime status on its
     own listener (`GET /fabric/workspace-runtimes/{workspaceId}/status`,
     `services/fabric/internal/http/server.go`), behind the owner's transport
     identity rather than a console session, so it is not a console surface and
     the Instance cannot reach it with the call it makes today. The second is
     worse: the retired service read and wrote the Gateway key's spend limit
     through its **own** Sub2API client (`services/control-plane/internal/clients/sub2api.go`),
     not through the Gateway owner's contract face, and the Gateway owner's
     published service (`GatewayProductService`) has no budget read and no
     budget write. Sub2API remains the authority for spendable balance and
     effective keys, so neither Cloud nor the Instance may grow a second writer
     for that limit. Both capabilities therefore need the owner to name their
     fate before the Instance can be repaired: a console read has to be given an
     owner inside this repository, or the Instance's call is retired with the
     capability it read. The callers are
     `tools/workspace-special-chain-acceptance.mjs:593` and `:839`,
     `tools/fresh-workspace-readback.mjs:812` and `:815`, and
     `tools/workspace-application-login-readback.mjs:244` for the credential
     reveal, whose surviving owner is
     `POST /api/v2/workspaces/{workspaceId}/application-credentials/reveal`.
   - Two of the Instance's reads are the product's own retirement decisions
     rather than accidents. `GET /api/billing/receipts` was the customer's
     **account-scoped** personal billing history, and the product decision
     recorded for this release retires that surface instead of migrating it;
     the workspace-scoped receipt read
     (`GET /api/v2/workspaces/{workspaceId}/financial-receipts/{receiptId}`)
     is a different fact and is not a replacement for it. The Instance must not
     re-point the account-scoped read at the workspace-scoped one. The same
     applies to `GET /api/workspace-launches`: the Console's launch is the
     quote-based flow that calls `POST /api/v2/workspaces`, and the retired
     service's own launch route has no `/api/v2/` equivalent, because the
     quote snapshot alone decides the version, the plan, the models and the
     price. The Instance's callers are
     `tools/workspace-delete-refund.mjs:340`,
     `tools/fresh-workspace-readback.mjs:666` and `:788`,
     `tools/workspace-special-chain-acceptance.mjs:651`, `:746` and `:951`, and
     `tools/workspace-billing-settlement-probe.mjs:94`.
     The Console BFF's own `/api/v2/legacy-billing/*` routes are **not** an
     alternative here: they exist, but they are carried by the retired service
     (`apps/console-bff/internal/clients/legacy_billing.go` calls through to it),
     so they go with it rather than replace it.
   - The installation's own probes point at three routes the retired service was
     the only process to register: `GET /api/healthz`,
     `GET /api/runtime/readiness` and `GET /api/production/readiness`. The base
     topology declared all three with `control-plane` as their owner; no route in
     this repository carries them now. The surviving owners register `/healthz`
     and `/readyz` at the root, so the Instance owner has to point the probes at
     the health surface that survives the retirement. The Instance repository
     still probes them at `tools/deployment-verification-receipt.mjs:1099`, `:1120`
     and `:1124-1125`, including the retired process's own `127.0.0.1:18787`
     origin, and at `tools/fresh-workspace-readback.mjs:827`.
   - `opl-instance-medopl` also still renders a Kubernetes readiness probe for
     the retired principal: `tools/render-tke-manifest.ts` emits
     `opl-owner-probe --owner control_plane --health-only`. The probe no longer
     answers that identity, so the Instance owner has to drop the principal from
     the manifest it renders. The Instance repository builds that command from
     the delivered Cloud contract (`tools/owner-topology-contract.mjs`, which
     reads `deploy/portable/opl-cloud-owner-topology.json` from the product
     revision and never writes one of its own), so this pull request's contract
     removes the probe on its own; the Instance repository's own copy of the
     contract in `tests/fixtures/opl-cloud-owner-topology.contract.json` is
     hand-maintained, still names the retired process and its three probe paths,
     and has already drifted from the delivered contract. The Instance owner has
     to re-sync that copy and drop the `--health-only` special case at
     `tools/render-tke-manifest.ts:808` with the assertion at
     `tests/tools/render-tke-manifest.test.ts:829`.
   - The `control_plane` transport principal and the `GetSelfUserIdentity` read it
     admits are a dead contract face: the principal was only the retired process,
     the read had no caller before the retirement either, and nothing in this
     repository presents that principal now.
   - No production caller signs the Ledger's HMAC capability. The Ledger's HTTP
     receipt surface verifies `X-OPL-Ledger-Capability`, an HMAC-SHA256
     capability whose `caller` claim is `control-plane`; the only signer was
     `services/control-plane/internal/clients/ledger.go`. The native owners reach
     the Ledger over gRPC, so that HTTP surface has no signer in this repository.
   - The retired service's monthly-prepaid billing background — the monthly
     preflight, the monthly compute and storage renewal, and the billing review
     that activated a charged resource — has no native owner. The native
     Workspace owner runs one accepted **manual** renewal
     (`services/workspace/internal/launch/renewal.go`), which is a customer
     command rather than that background behavior; the Gateway owner owns the
     spendable balance and the Ledger owns the receipts.
   - The application deployment driver has no native owner. It advanced accepted
     `workspace.application.deploy` children through predecessor suspension,
     activation and receipt, so an accepted pending or running deployment has no
     executor. One retained Workspace's accepted pending or running child still
     has to complete under its original operation, resource and digest
     identities, with activation and receipt recovered; an unresolved rotation
     parent still fences Workspace deletion, and cross-installation transfer
     requires separate evidence if used.
   - The historical rotated-Workspace key decoder has no native owner. The
     read-only `NewKeyID -> OldKeyID` resolution decoder and the fences that let
     a historical rotated Workspace still be deleted safely lived in the retired
     service directory, so a Workspace whose key was rotated before the
     retirement has no native deletion precondition decoder.
   - The Console account page still has no Workspace count: the BFF answers the
     operator account list with `workspace_count_not_read`, because the count no
     longer comes from a retired source. It must come from the Workspace owner,
     or the page must stop presenting it.
   - A current owner census must still distinguish non-terminal operations from
     completed settlement: accepted refunds that need their first execution and
     renewals whose expiry or Ledger settlement is incomplete stay open whichever
     owner holds them now.
3. **Module & DB-Role Coverage**: `tests/contracts/module-physical-boundaries.test.ts`
   now enforces package and SDK isolation across the 10 service directories under
   `services/` and `apps/console-bff`; extend PostgreSQL role-isolation checks to cover every
   extracted service and Console BFF.

## Backend Single-Binary Follow-Up

- Roll out the converged single-binary `opl-cloud-composition` Candidate to `opl-instance-medopl` (keeping `entrypoint: /usr/local/bin/opl-cloud-composition`), and retire the legacy root `compose.yaml` once the open lifecycle/billing obligations and legacy distribution contracts close.
