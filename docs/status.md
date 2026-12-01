# OPL Cloud Current Status

Owner: `opl-cloud`
Purpose: `replaceable_current_evidence_snapshot`
State: `current_snapshot`

This page records the current verified implementation boundary without copying
commit logs or acting as a release guarantee. Target ownership belongs to
[architecture.md](architecture.md), durable rules to [invariants.md](invariants.md),
and unclosed outcomes to [roadmap.md](roadmap.md). Git history preserves earlier
chronological snapshots.

## Current Capability Baseline

- **Single-Module Go Codebase & Persistence**: All Go services and Console BFF
  live under the single root Go module `go.mod` (`module opl-cloud`), backed by
  typed `database/sql` PostgreSQL stores and `services/internal/postgresmigrate`
  (`ent` ORM has been retired).
- **Dead-Code Boundary Over The Owner Packages**: The repository's dead-code
  boundary is the tool `tools/go/deadcode`, not a service artifact. It runs
  `golang.org/x/tools/cmd/deadcode` over the whole module from the repository
  root, keeps only production declarations in the packages
  `tools/go/deadcode/targets.txt` declares, and compares the unreachable set
  against `tools/go/deadcode/allowlist.txt`. The declared list covers the 44
  production packages under `services/` and `apps/console-bff` (including the
  ten in-process `*/module` entry packages and the exported
  `services/cloud-composition/composition`) — every owner package, not one
  service — and the tool refuses to run when that list no longer equals the
  packages the tree contains, so a package cannot leave the boundary unnoticed.
  Allowlist keys are package-qualified
  (`<import path>.<Symbol>` for a package-level symbol,
  `<import path>.<ReceiverType>.<name>` for a method) and every entry carries
  the reason its declaration cannot simply be deleted. The HTTP surface scanners
  the owner-topology contract tests read live in `tools/go/http-surface-scan` and
  `tools/go/route-scan`.
- **Control Plane Retirement Residue Gate**: The retirement of
  `services/control-plane` is proved by one instrument,
  `tools/verify-no-control-plane.ts`, which runs in the `source` group of
  `npm run verify:local`. It declares thirteen assertions, one per retirement
  slice, and runs the assertions whose slice has arrived; an assertion whose
  slice has not arrived stays pending and is reported as pending rather than as
  a pass. The declared stage table is checked against the assertions'
  `fromSlice` markers, so a check cannot be postponed by editing one copy of
  the plan. The gate scans the bridge implementation surface, the Local-Docker
  gateway label, the published portable deployment surface, the product image
  pipeline, the retired service directory, the local verification targets, the
  compose files, the retired Control Plane environment variables, the retired
  internal bridge prefix and every repository path that still names the retired
  source directory; it does not scan the documentation layer. The retirement has
  reached its last slice: all thirteen assertions are active and none is
  pending, and the gate is green. The route ownership guard reads the browser
  facing process that survives: `tests/contracts/browser-route-client-ownership.test.ts`
  derives the Console BFF's own registrations, the clients that reach them and the
  owners the contracts declare for the rest.
- **Single-Binary In-Process Backend & 3-Container Portable Topology (P1)**:
  `Dockerfile` compiles **4** stamped Go binaries (`cmd/opl-cloud` ->
  `/usr/local/bin/opl-cloud` plus CLI helpers `opl-tencent-provisioner`,
  `opl-node-image-retire`, `opl-owner-probe`) and **11** BusyBox-style symlinks
  (`opl-cloud-composition` and all 10 `opl-<service>` -> `opl-cloud`) in one
  shared `go-build` stage onto a
  Node-free `debian:bookworm-slim` runtime carrying `/app/dist` and baked
  `/app/contracts/opl-cloud-owner-topology.json`. Portable topology
  `deploy/portable/compose.cloud.yaml` runs a 3-container stack (`postgres` +
  single-PID `cloud-backend` running all 10 declared modules in-process via
  `opl-cloud-composition` over `owneridentity.InProcTransport` with retained
  external TCP+mTLS/HTTP readiness listeners + `cloud-local-v2` proxy);
  `apps/console-bff` serves Console SPA static assets on `/`, `opl-owner-probe`
  supports `OPL_GRPC_CERT_DIR`, and
  `tests/contracts/module-physical-boundaries.test.ts` enforces package/SDK
  isolation across the 10 service directories under `services/`, `console-bff`,
  `cmd/opl-cloud`, and `*/module` `ModuleEnv` boundaries. Clean-host `local-v2`
  qualification now executes directly inside the forward automated
  `release-opl-cloud-image.yml` pipeline (retiring reverse gating on private
  `opl-instance-medopl` receipts), with embedded Console UI binaries
  (`-tags embed_console_ui`), persistent `/var/lib/opl/bin` boot via
  `opl-cloud-entrypoint.sh`, and Admin Console self-update/rollback endpoints
  (`/api/v2/admin/system/*`) tracked alongside downstream `opl-instance-medopl`
  `release_tag` rollouts.
- **Fabric Provider Account Resolution**: Fabric resolves the ordering Tenant of
  an accepted plan to the provider account that runs its package. A binding in
  the deployment-owned provider profile names a Tenant that runs in a particular
  account; a Tenant that no binding names runs in the profile's
  `defaultAccountId`, so onboarding a customer needs no profile edit and no
  restart. A profile that declares neither refuses that Tenant. The profile
  itself stays an `opl-instance-medopl` deployment fact.
- **Prepaid Provider Renewal At The Fabric Owner**: The Fabric coordination owner
  extends the prepaid provider period of one accepted resource set. It renews the
  compute and storage the Workspace already owns, in place, with their original
  provider identities and their original durable mutation claim, so a lost
  response can never buy a second resource. The provider is mutated only after
  the Ledger confirms the wallet charge recorded for that exact renewal
  obligation, exactly like the purchase path; an unconfirmed provider stays
  unknown and is retried against the same resources and keys, never reported as
  absent. A provider deadline that does not move forward, or that covers less
  than the prepaid months the Workspace bought, is refused instead of stored,
  and a zero-charge resource set — which owns no provider period — is refused.
  The charge, the renewed Cloud paid period, the authorization group of the
  renewal obligation and the recovery of a stopped Workspace belong to the
  Workspace and identity owners and are not implemented here.
- **Generic Agent WebUI Product Surface**: The runtime WebUI (`webui/cloud-agent`)
  presents a Simplified Chinese customer interface aligned with OPL Cloud visual
  tokens (`tokens.css` sky-blue `--accent-border` and `Inter` typography, with
  `@media (prefers-reduced-motion: reduce)` support and `.btn-*[hidden]` CSS
  guard), with friendly expired-session and missing-model guidance, stale-load
  generation guards, IME composition Enter protection, thread/history reset on
  agent switching, DOM-only safe Markdown answers with code-block and reply
  copy, failed-turn retry, new chat thread reset, and Markdown conversation
  export. Console and model-config links render only when the Runtime explicitly
  publishes an absolute `consoleUrl` (never guessed relative `/console/...`
  paths across hosts). Serve now states that Console address and the confirmed
  route's Workspace on every request it forwards to a Workspace application
  (`X-Opl-Console-Url`, `X-Opl-Console-Workspace-Id`), so the link facts have one
  named source instead of a guessed relative URL; the Runtime still has to
  publish them in `/api/auth/user`, which remains an open item in
  [roadmap.md](roadmap.md).
- **Console / BFF Boundary**:
  - CloudIdentity routes (`/api/v2/*`) serve Workspace, Quote, Launch, Capability
    upload/build, Serve delivery, Gateway wallet/usage summary, Agent read-only
    MCP (`/api/v2/mcp`), quote review, platform announcements and Gateway
    session-backed customer reads. The retired Control Plane bridges that once
    served the announcements and the legacy personal billing reads are gone with
    the service.
  - The publisher can read the structured build log: the contract's
    `GET /api/v2/builds/{buildId}/logs` route is served by the BFF and forwards
    to the Build owner, and the upload page shows the owner's log lines with
    their stage and severity. The log answers why a build stopped; the build
    status alone never carried that reason.
  - The Cloud personal Gateway Key surface is writable: the Gateway owner
    reports a personal Key as manageable and revocable (the Workspace's own
    managed Key is neither), and the Console offers create, edit, revoke and
    reveal against the BFF. The Control Plane's own `/api/gateway/keys` write
    routes wrote Sub2API directly; they are gone with the retired service, so
    the Gateway owner is the only writer of a personal Key.
  - The customer's Gateway balance history and public endpoint are read from the
    Gateway owner. The BFF calls `ListPersonalGatewayBalanceHistory` and
    `GetPersonalGatewayEndpoint` on `GatewayProductService`; the owner resolves
    the caller's own Gateway subject from its own verified identity binding
    before it reads the Gateway's two monetary record streams, so no request
    names a subject and no other service proxies the read. The Control Plane's
    `GET /internal/cloud/gateway/balance-history` and
    `GET /internal/cloud/gateway/endpoint` bridges are gone, and the legacy
    `GET /api/gateway/balance-history` and `GET /api/gateway/endpoint` routes
    went with them; the BFF publishes
    `GET /api/v2/gateway/balance-history` and `GET /api/v2/gateway/endpoint`.
  - A platform administrator can suspend a customer account through the Tenant
    owner: `POST /api/v2/admin/tenants/{tenantId}/suspend` is served by the BFF
    and forwards to `TenantProductService.SuspendTenant`. The owner writes the
    Tenant's status, `last_suspend_operation_id`
    (`services/gateway-integration/migrations/0013_tenant_lifecycle_coordination.sql`),
    its durable Operation, and its audit evidence in one transaction, revokes
    the Tenant's live sessions, advances its permission version, and invokes
    `TenantWorkspaceCoordination.SuspendTenantWorkspaces`
    (`services/workspace/internal/launch/tenant_coordination.go`) post-commit.
    Workspace records the `tenant_suspended` fence
    (`services/workspace/migrations/0003_tenant_suspend_fence.sql`,
    `suspended_by_tenant_operation_id`), suspends active provider resources via
    `FabricCoordination.SuspendResources`
    (`services/fabric/coordination/suspend_resume.go`,
    `services/fabric/ownermigrations/0002_resource_set_suspend_lifecycle.sql`),
    and CloudIdentity closeout grants admit `SUSPENDACCEPTEDRESOURCES` cleanly
    while `TenantProductService.GetTenantLifecycleOperation`
    (`GET /api/v2/admin/tenants/{tenantId}/operations/{operationId}`) projects
    per-Workspace actions and skip reasons.
  - A platform administrator can re-enable a customer account through the Tenant
    owner: `POST /api/v2/admin/tenants/{tenantId}/reenable` is served by the BFF
    and forwards to `TenantProductService.ReenableTenant`. The owner restores
    the Tenant's status, clears its suspension, and advances its permission
    version in one transaction together with the durable Operation and audit
    evidence, and invokes `TenantWorkspaceCoordination.ResumeTenantWorkspaces` ->
    `FabricCoordination.ResumeResources` post-commit while `DeleteTenantWorkspaces`
    cleans tenant-scoped suspension state on deletion. Revoked sessions stay
    revoked so the customer signs in again, and both Workspace's two-way
    `tenant_suspended` fence and CloudIdentity `RESUMEACCEPTEDRESOURCES`
    authorization refuse to resume expired paid periods or independently
    suspended Workspaces.
  - The historical OCI destinations are handed to the Gateway owner. At owner
    startup, `Gateway Integration` (`services/gateway-integration`) reads the
    frozen `tenant.tenant_repository_bindings` table and moves each destination
    into the single live mapping `gateway.identity_mappings`. A destination is
    attributed only to a Tenant that is `active` and has exactly one registered
    owner (`tenant.tenant_members` with `role='owner'` and no revocation); that
    owner's `actor_id` is the Gateway/Sub2API subject id, so the mapping's
    `actor_id` and `sub2api_user_id` are the same value. A `retired` reservation
    is reported as released, an inactive Tenant or any other owner count is
    reported as unattributable, and a live mapping that holds a different
    destination, is revoked, or lacks its destination verification is reported
    as a conflict. The pass is read-only on the frozen table, is idempotent, and
    never overwrites a live destination. It inherits the recorded reservation
    fact and does not re-verify the destination against the OCI registry.
  - The runtime fallback read of the frozen `tenant.tenant_repository_bindings`
    table is retired. The Gateway owner holds the only live destination mapping
    (`gateway.identity_mappings`), and its unique index
    `identity_mappings_destination` decides which actor may hold a destination:
    a second actor for a destination that is already held is refused with
    `AlreadyExists` on the login path and on the platform-admin command path.
    The runtime resolution path reads the owner alone and no longer consults the
    historical table, and the second reader that guarded a historical
    reservation is gone with it. The owner startup gate now holds one uniform
    rule: every historical row that records a destination the owner does not
    hold is a residual, whether the row was unattributable, conflicting, failed
    to move, or released without a holder. A released row still records a
    destination — no code in this repository ever wrote the `retired` status — so
    it is resolved against the owner's live mapping and refused to serve when
    nobody holds it. The gate names how many rows need an operator and shows the
    first ones. The frozen table stays readable for provenance and is never
    deleted.
  - The administrator's balance change is owned by the Gateway owner:
    `POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments` is served by the
    BFF and forwards to `GatewayProductService.AdjustTenantWallet`. A recharge
    credits the customer, a debit collects from the customer, and a business
    refund credits back a confirmed original charge the command names. The
    owner reserves the operation under the operator's idempotency key, moves the
    balance exactly once, and settles the operation from the Gateway's own
    balance history, so a lost response is reconciled from the native record
    instead of being charged again. The operation row is the durable fact: it
    carries the kind, the amount, the operator, the reason, the Gateway's own
    adjustment code and the receipt id the Ledger will record. The operator
    reads the changes back through `GET /api/v2/admin/recharge-records`, which
    the Gateway owner now serves. The confirmed balance change is also
    appended to the Ledger by the Gateway owner itself, as the owner's own
    receipt kind: the Ledger re-reads the owner's confirmed wallet operation
    before it stores anything, and the receipt reads back by its own
    reference. In Cloud `Console UI`, `AdminPages` `<WalletAdjustmentModal>`
    wires directly to `POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments`
    and `GET /api/v2/admin/recharge-records` using `tenantId` /
    `walletBindingActive` from `ListOperatorAccounts`, while customer Billing
    reads native tenant transactions (`GET /api/v2/tenant/transactions{,/trend}`)
    from `GatewayProductService.{ListTenantTransactions, GetTenantTransactionTrend}`.
  - Native Ledger admin receipt reads (`LedgerProductService.{ListReceipts, GetReceipt}`
    in `services/ledger/internal/ledger/admin_receipts.go` and
    `services/ledger/eventconsumer/admin_receipts.go`, indexed by migration
    `202611290001_receipt_admin_list_indexes.sql`) and Console BFF
    `GET /api/v2/admin/receipts{,/{receiptId}}`
    (`apps/console-bff/internal/httpapi/admin_receipts.go`) are implemented and
    verified against PG16 `-race`; retiring Control Plane's legacy billing
    bridges (`S4`) remains tracked in [roadmap.md](roadmap.md).
  - The platform announcements and the customer's read receipts are now owned by
    CloudIdentity (`services/gateway-integration`, `opl_tenant`). The announcement
    is platform content rather than a Tenant fact: its table carries no Tenant
    column, the reader is the live session's own actor, and the receipt is bound
    to that reader alone, so one announcement and one reader is one row and a
    repeated mark keeps its original timestamp. The Console BFF forwards over a
    typed gRPC client and keeps its own session, CSRF, same-origin and
    idempotency-key guards; the customer read and receipt keep their existing
    envelope shape while the administrative surface answers as `cloud-identity`.
    All three Control Plane announcement bridges (`GET /internal/cloud/announcements`,
    `POST /internal/cloud/announcements/{id}/read`,
    `GET /internal/cloud/operator/announcements`) are gone with the retired
    service. The contract now
    publishes five announcement paths and four schemas, and the authorization
    action enum carries the five matching names.
  - The platform operator account-opening command is now one CloudIdentity owner
    command. `POST /api/v2/operator/accounts` publishes `provisionOperatorAccount`
    (202, `OperatorAccountCommand`, `Retry-After` while the command is open) and
    belongs to the tenant owner. The owner opens the Gateway account, admits the
    single-tenant Workspace owner, grants the Workspace purchase eligibility and
    binds the Gateway wallet under one persistent operation record and one
    `Idempotency-Key`, so any replay converges on the same account, Tenant and
    wallet binding and the external Gateway account write is dispatched at most
    once. The Console BFF no longer bridges the account write through
    `/internal/cloud/operator/accounts`, and the account writer that lived in
    the retired Control Plane is gone with it, so the tenant owner is the only
    opener of customer accounts. The operator account *list*
    (`GET /api/v2/operator/accounts`) is not this slice: the tenant owner serves
    it over the OPL Gateway directory, joined with the owner's eligibility and
    entitlement policies, so it lists every active OPL Gateway user rather than
    only the accounts this product opened. The Control Plane account bridges are
    gone with the retired service, so Control Plane no longer answers the Console
    BFF for accounts and no longer opens them. The legacy
    `GET /api/operator/accounts` route went with the service. Verified against
    real PostgreSQL: five
    owner behaviour cases and two live Console activation cases pass, including
    the customer's own workspace read after activation. Not proven here:
    production deployment, Instance installation receipts, and downstream
    adoption of the new published receipt beyond the existing controller
    contract.
  - The Control Plane image-replacement creation/preview/worker commands, the
    admin activation endpoints and the operator image-policy GET
    (`GET /api/operator/workspace-runtime-image-policy`) are gone with the
    retired service; Fabric image replacement and `opl-node-image-retire`
    remain active.
  - Workspace Gateway Key rotation (`workspace.gateway_key.rotate`) creation,
    routes and child deployment constructor are retired. The read-only
    `NewKeyID -> OldKeyID` resolution decoder and the fences that let a
    historical rotated Workspace still be deleted safely lived in the retired
    service directory, so no native owner holds that decoding today; the gap is
    recorded in [roadmap.md](roadmap.md).
  - Workspace new-purchase eligibility has completed its two-sided migration to
    `CloudIdentity` (`opl_tenant`, `tenant.workspace_purchase_eligibility`).
    The Console BFF publishes
    `POST /api/v2/operator/accounts/{actorId}/workspace-purchase-eligibility`,
    persists initial eligibility during customer activation, and projects
    authoritative eligibility onto `GET /api/v2/operator/accounts`; the native
    Workspace owner reads eligibility directly via
    `CloudIdentityAuthorization.ReadWorkspacePurchaseEligibility`, and the
    transitional Control Plane reader `GET
    /internal/cloud/workspace-purchase-eligibility` with its
    `OPL_CONTROL_PLANE_WORKSPACE_TOKEN` is gone with the retired service.
  - The native Workspace owner accepts new purchases and advances its own
    accepted lifecycle operations; there is no second launch executor. See
    [launch recovery](implementation/workspace-launch-recovery.md).
  - A current-owner API observation established that the owner's lifecycle
    operations can be enumerated. Its coverage was partial, and operation
    identities and terminal phases still need a complete readback for the
    deletion, refund, and renewal retirement evidence tracked in the roadmap.
- **Renewal Pricing At The Catalog Owner**: The Resource Catalog prices one
  manual renewal offer: it binds the Workspace the renewal continues, keeps that
  Workspace's application and models untouched, prices the effective price
  version of the Workspace's own plan pair, and refuses an offer whose plan was
  revoked. A deprecated plan stays renewable so a customer who already paid for
  it is not stranded. The renewal itself — the charge, the renewed paid period,
  the provider's prepaid month and the recovery of a stopped Workspace — belongs
  to the Workspace owner and is not implemented here.
- **Application Deployment Driver**: The driver that advanced accepted
  `workspace.application.deploy` children through predecessor suspension,
  activation and receipt lived in the retired Control Plane service. No native
  owner advances those children today, so an accepted pending or running
  deployment has no executor; the gap is recorded in
  [roadmap.md](roadmap.md).
- **Renewal Obligation Authorization At The Identity Owner**: CloudIdentity issues
  and honors the bounded grant of an accepted renewal obligation. A Workspace
  owner that accepted a `renewWorkspace` obligation carries exactly the renewal
  surface: the provider extension that extends the prepaid deadline of the
  compute and storage the Workspace already owns, the renewal offer it reads and
  accepts, the charge that funds it, and the receipt that records it. The renewal
  surface is separate from the launch and the deletion surface, so a renewal can
  neither provision new resources nor release the ones it renews, and a launch
  grant cannot reach the provider extension. The Workspace owner still has to
  request that grant and run the renewal itself.
- **Paid TKE Deletion Recovery**: The November 25, 2026 production readback
  confirmed resource and data deletion, Key closeout, the Ledger deletion
  receipt, and the original-charge refund on the same deletion operation after
  an operator released its recycled CBS. See Instance readback run `45639384732`.
- **Gateway-First User Directory & Fail-Closed Entitlement Center**: In Cloud
  mode, `TenantProductService` lists and searches Gateway (`Sub2API`) users
  directly via `GET /api/v2/operator/accounts` without requiring a legacy
  Control Plane account binding, manages immutable bootstrap root admins vs
  DB-delegated platform administrators (`tenant.platform_admins`), governs
  fail-closed OPL Link Relay admission (`tenant.link_relay_entitlements` with
  one-click active Gateway backfill and Bearer/session readback), and manages
  restricted Software Center package whitelists (`tenant.package_entitlements`
  + `POST /api/v2/operator/accounts/{actorId}/package-entitlements`,
  `GET /api/v2/operator/software-packages`, `GET /api/v2/software/entitlements`,
  and Stage 1 `sha256`-verified GHCR-to-PVC archive streaming at
  `POST /api/v2/software/packages/{packageId}/download`).
- **Console UI Modernization, BFF Concurrency & Interaction Hardening (`apps/console-ui` / `apps/console-bff`)**:
  Core P0/P1 Console UX, BFF hot-path fan-out, and design-token hygiene items
  are landed and covered by source/unit/browser checks:
  - Operator Workspace lists show the native owner and a compact Fabric
    observation; placement, version and individual facts are available in the
    inspector. Receipt lists reserve space for evidence summaries, and Runtime
    versions have one set of management actions per viewport.
  - Customer and operator controls are aligned with design-system
    primitives (`NativeDefaultAppUpgrade`, `AdminRuntimeManager`,
    `CustomerPages`, `AdminPages`, `DesktopCapabilitiesPage`,
    `WorkspaceLaunchPage`, `WorkspaceTransactionsPanel`, `KeysPanel`,
    `ConsoleShell`, `AgentPages`, and `AgentDeliveryPanel`), including
    `TenantProductService.ListCallerServiceEntitlements` ->
    `GET /api/v2/account/entitlements` customer entitlement visibility,
    de-emphasized navigation for non-whitelisted Gateway-only accounts, Launch
    step-1 owner status and non-blocking balance guidance, and
    `tests/ui/ui-ssot-guard.test.ts` enforcement across customer copy and CSS
    tokens (`styles.css`, `components.css`, `sub2api-style.css`).
  - `apps/console-bff/internal/httpapi/delivery.go` runs its delivery read
    aggregation as a 3-phase concurrent DAG with cloned per-branch
    `CallContext`s, and `services/gateway-integration/identity/authorization.go`
    removes the duplicate `s.context` SQL query inside `verifyOriginalContext`.
- **Manual Workspace Renewal, Failure Refund & Renewal Settings At The Workspace Owner**:
  The Workspace owner accepts one manual renewal of a paid Workspace and
  carries it as its own accepted obligation: it asks the identity owner for the
  renewal grant, accepts the renewal offer, observes the resources the renewal
  would extend, charges the customer exactly once, asks the Fabric owner to
  extend the prepaid deadline of those resources, and records the renewed paid
  period. The renewed period continues the confirmed paid-through, so the
  customer keeps the days it already paid for and receives a full month on top
  of them. A renewal whose paid term has ended, whose Workspace is not active,
  whose provider resources are gone, or whose paid month this subscription
  already confirmed is refused before any charge, so a customer is never
  charged for a renewal that cannot be delivered. When `FabricCoordination.RenewResources`
  returns a confirmed terminal provider rejection (`ErrRenewalRejected`),
  `Workspace` issues at most one bounded `GatewayCoordination.Refund`
  (`refundRejectedRenewal` with `ReadWalletAction` read-before-write)
  authorized under `REFUNDRENEWALFAILURE`, and `Gateway` enforces strict XOR
  between `confirmed_deletion_receipt_id` and
  `confirmed_renewal_rejection_reference`; unknown Fabric outcomes never refund
  and remain resumable. In addition, `WorkspaceProductService.UpdateRenewalSettings`
  (`PUT /api/v2/workspaces/{workspaceId}/subscription/renewal` in Console BFF)
  manages manual/automatic `renewal_mode` with optimistic
  `expected_renewal_settings_version` locking and `update_renewal_settings`
  operation tracking, while persisting the derived `RENEWWORKSPACE` authorization
  context, commit timestamp, and actor (`services/workspace/migrations/0004_auto_renewal_and_revival.sql`);
  `WorkspaceAuthorizationReadback.ReadRenewalConsent`, `IssueAcceptedOperationGrant`,
  and `Recovery.RunOnce` (`sweepAutoRenewals` within the 24h lead window) execute
  non-downgrade automatic renewals through `ResourceCatalogProductService.CreateQuote`
  (authorized under the consent-bound `RENEWWORKSPACE` grant) without live user sessions.
  For expired suspended Workspaces (excluding `tenant_suspended` and
  `provider_resource_absent`), `WorkspaceProductService.ReviveWorkspace`
  (`POST /api/v2/workspaces/{workspaceId}/revive` with `purpose=revive` Catalog quotes,
  `services/resource-catalog/migrations/0005_revive_quote_purpose.sql`) charges once,
  extends and resumes Fabric resources (`RenewResources` + `ResumeResources`),
  re-enables the existing Gateway managed key under `REVIVEWORKSPACE`, records a
  fresh `[now, now+periodMonths]` period, and restores the Workspace to `active`. In Cloud
  `Console UI`, `WorkspaceSubscriptionPanel` provides both the auto-renewal
  mode toggle and explicit post-expiry `续费并恢复运行` revival flow. Live
  Tencent/TKE renewal and revival qualification remains tracked in [roadmap.md](roadmap.md).
- **PlanChange v2 (D17 Resource Plan Resize & Next-Period Downgrade Across Owners, BFF & Console)**:
  D17 resize/downgrade lifecycle and settlement are implemented across all five
  participating Go owners (18 proto RPCs: `WorkspacePlanChangeReadback`,
  `FabricPlanTransitionReadback`, `FabricCoordination.ResizeResources`,
  `GatewayPlanChangeSettlement`, `ServePlanChangeControl`,
  `LedgerPlanChangeEvidence`, and
  `WorkspaceProductService.{ResizeWorkspace,ListPlanChanges,GetPlanChange,CancelPlanChange}`),
  `ResourceCatalog` `RESIZE` quote calculation/acceptance (`services/resource-catalog/catalog/resize_quotes.go`
  with exact UTC millisecond micro-USD ceil proration, frozen execution-plan and
  source-financial-snapshot digests), and CloudIdentity `RESIZEWORKSPACE` /
  `EXECUTESCHEDULEDPLANCHANGE` / `REFUNDSUPPLEMENTONDELETION` /
  `REFUNDPLANCHANGECOMPENSATION` grants (`services/gateway-integration/identity`).
  `Fabric` (`services/fabric/migrations/0003_planchange_transitions.sql`,
  `services/fabric/coordination/plan_transition.go`) aligns PostgreSQL readback
  timestamps to UTC and exposes in-place/pool-migration execution plans and
  `ResizeResources`; `Workspace` (`services/workspace/migrations/0004_plan_changes.sql`,
  `services/workspace/internal/launch/plan_change*.go`) orchestrates immediate
  upgrades (single supplement debit, rollback/compensation on definite failure,
  non-refund `UNKNOWN`/`needs_attention` fence, renewal & deletion guards with
  unused supplement floor refunds) and next-period downgrades (`RunOnce` sweeper
  enforcing scheduled downgrade execution before unpaid-expiry suspension, plus
  `schedule_version` cancellation CAS). `Console BFF`
  (`apps/console-bff/internal/httpapi/workspace.go`) exposes `/resize`,
  `/plan-changes`, `/plan-changes/{planChangeId}`, and
  `/plan-changes/{planChangeId}/cancel`, and `Console UI`
  (`WorkspaceSubscriptionPanel`, `WorkspacePlanChangeModal`,
  `WorkspacePlanChangeSection`) delivers upgrade proration previews, scheduled
  downgrades, cancellation, history, and detail readback. Source/contract checks,
  PG16 `-race` owner suites, BFF HTTP unit suites, and Playwright browser
  acceptance pass; live Tencent/TKE paid upgrade/downgrade qualification remains
  open in [roadmap.md](roadmap.md).
- **Serverless Pure-Container Lifecycle, Whole-Day Stop-Refund & COS Cold Archive (Wave 3 / Stages 6.1–6.5 Cloud Code-Complete; Pending Instance Qualification)**:
  - **Contracts, Schemas & 3-Tier Catalog (Stage 6.1)**: `packages/contracts/proto/internal.proto`,
    `docs/spec/target/03_api_contract_complete.yaml`, `packages/contracts/go/serverless_settlement.go`
    (`ServerlessStopRefundMicros`), and the owner migrations (`0006_serverless_tiers_and_daily_pricing.sql`,
    `0005_serverless_stop_refund.sql`, `0003_serverless_lifecycle_and_archive.sql`,
    `0006_reversible_delivery_drain.sql`, `0005_serverless_lifecycle_and_custody.sql`)
    define the bundled tiers (`air-2c4g-30g` `$2/day`, `pro-8c16g-100g` `$6/day`, profile-gated
    `ultra-gpu-100g` `$40/day`), `7d`/`30d` integer daily ceiling periods (`SERVERLESS_CEILING`),
    Workspace states (`stopped_hot`, `archiving`, `archived_cold`, `restoring`),
    `{Stop,Start,Archive,Restore}Workspace` + `GetArchiveDownloadLink`, Gateway `stop_refund`,
    and Ledger `workspace.stop_refund.v1` / `workspace.archive_confirmed.v1` receipts.
  - **Fabric `tencent-tke-serverless` Adapter (Stage 6.2)**: `services/fabric/internal/fabric/tencent_serverless_*.go`,
    `services/fabric/coordination/{serverless_lifecycle,tencent_serverless_dispatch,local_lifecycle_dispatch}.go`,
    and `services/internal/tkeapply/{placement,workspace_pods}.go` implement Super Node AMD/GPU
    scheduling, read-only `PreflightCapacity` (separating deterministic `ErrServerlessCapacityRejected`
    from transient `ErrServerlessUnavailable`), pay-as-you-go `CLOUD_BSSD` immediate deletion,
    `StopResources` (`pod_absent` readback), `ArchiveResources` (COS `tar.zst` SHA-256/`HEAD`
    confirmation before disk release), `RestoreResources`, presigned `GetArchiveDownloadUrl`, and
    replayable `OBSERVATION_REJECTED` readbacks on terminal `StartResources`/`RestoreResources` refusals.
  - **Workspace, Serve, Gateway, Ledger & BFF Coordination (Stage 6.3)**: `services/serve/internal/delivery/delivery_lifecycle.go`
    provides reversible route fencing (`DrainDelivery`/`RestoreDelivery`);
    `services/workspace/internal/launch/{serverless,serverless_effects,serverless_sweep,serverless_terms}.go`
    orchestrates `{Stop,Start,Archive,Restore}Workspace` + `GetArchiveDownloadLink`, exact whole-day refund
    settlement, pre-derived `ARCHIVEWORKSPACE` authorization contexts for `24h` hot-retention / period-end
    automated COS archiving (`retentionSweep`), `needs_attention` fencing on `90d` cold-archive expiration
    (`expire_workspace_archive` — blocking download/restore for explicit closeout instead of silent deletion),
    and `OBSERVATION_REJECTED` payment refund + `'restoring' -> 'archived_cold'` recovery;
    `apps/console-bff/internal/httpapi/workspace.go` publishes `/api/v2/workspaces/{workspaceId}/{stop,start,archive,restore,archive-download-link}`;
    `services/gateway-integration/identity/authorization.go` enforces `stop_refund` cumulative caps and
    `GETARCHIVEDOWNLOADLINK` -> `GETFABRICARCHIVEDOWNLOADURL` and `ARCHIVEWORKSPACE` continuations.
  - **Console UI & Stage 6.5 Cloud Tooling (Stages 6.4–6.5 Cloud-Side)**: `apps/console-ui` ships three-tier
    serverless launch with `7 天封顶 / 30 天封顶` selection, `WorkspaceServerlessLifecyclePanel`,
    `adminOperationKinds` vocabulary parity, `ui-ssot-guard` copy checks, and Playwright browser tests;
    Stage 6.5 adds `deploy/portable/compose.fabric-tencent-tke-serverless.yaml`,
    `services/fabric/ops/production-readiness.ts` / `tools/ops/production-manifest.ts` readiness validators,
    non-spending `tools/workspace-qualification-tencent-tke-serverless.ts`, and
    `tools/workspace-prepaid-retirement-census.ts`. The qualification receipt records the tiers
    exercised. An Instance may explicitly select Air for its prepaid retirement census.
    The default census requires both AMD tiers.
  - **Verification Scope**: Locally verified via Go `-race` non-PG suites, disposable PostgreSQL 16
    migrations and owner coordination suites (all packages pass except the 4 pre-existing baseline failures
    in `services/serve/internal/delivery` unrelated to `delivery_lifecycle_postgres_test.go`),
    `verify:generated-contracts`, `verify:openapi`, Console UI `typecheck`/`lint`/`vite build`,
    `test:source` (`1817/1817`), `test:ownership`, `test:browser:workspace-lifecycle` (`58/58`), and
    `validate:product-boundary`. Live `opl-instance-medopl` TKE Serverless qualification and prepaid CVM
    NodePool retirement remain open Instance obligations in [roadmap.md](roadmap.md).
- **Super Node EIP and BuildKit**. Cloud projects optional traffic-billed EIP
  attributes from the Fabric target into Serve's Super Node Pods. Archive Jobs
  use their existing regional COS route. Build supports ephemeral Super Node
  builders alongside the static mode. Target-cluster EIP reclamation and BuildKit
  qualification are tracked in [the roadmap](roadmap.md).
- **Fail-Closed Serve Data-Plane Entitlement Gate & Native Admin Wallet Backend**:
  `services/serve/internal/delivery/access.go` enforces the Workspace access
  entitlement verdict fail-closed (admitting only `permitted`, returning `403` on
  `closed`, and returning `503` on `unverified` or an unwired gate). On the
  backend/BFF side, `POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments`,
  `GET /api/v2/admin/recharge-records` (`GatewayProductService.AdjustTenantWallet`),
  `GET /api/v2/tenant/transactions{,/trend}`, `GET /api/v2/admin/receipts*`,
  `GET /api/v2/account/entitlements`, and `GET /api/v2/agent/connections` are
  implemented and wired into `Console UI` / `Console BFF`.
- **All-10-Owner PostgreSQL Role Isolation & Stateless Console BFF Boundary**:
  All 10 post-S10 owner databases declared in `deploy/portable/owner-databases.sh`
  (`build`, `capability`, `fabric`, `gateway`, `ledger`, `resource_catalog`,
  `runtime_control`, `serve`, `tenant`, `workspace`) have per-owner PostgreSQL 16
  `TestOwnerDatabaseIsolation` suites (`services/ledger/internal/ledger/isolation_test.go`
  for flat-role `opl_ledger` plus all 9 paired-role owner suites) and a domain-neutral
  cross-database/schema privilege denial suite (`TestAllOwnersCrossDatabaseIsolation`
  in `services/internal/ownerstore/ownerstoretest/all_owners_isolation_test.go`).
  `tests/contracts/module-physical-boundaries.test.ts` pins exact 10-database parity
  and verifies `apps/console-bff` remains strictly stateless with zero SQL/pgx/`ownerstore`
  or `DATABASE_URL` dependencies.
- **What Remains Unproven Here**: Same-Candidate paid customer purchase
  execution on Tencent/TKE, J0 READY qualification bound to the latest
  Candidate, end-to-end custom Agent Package build-to-serve production delivery,
  live Tencent/TKE paid PlanChange (D17), automatic renewal, and Workspace revival
  (`ReviveWorkspace`) qualification, live `opl-instance-medopl` protected
  `tencent-tke-serverless` qualification (`pilot-ready` / `production-proven`)
  and post-census legacy prepaid `tencent-tke` CVM NodePool & CBS recycle-bin
  retirement, and installed qualification of the application deployment driver
  (tracked in [roadmap.md](roadmap.md)).
