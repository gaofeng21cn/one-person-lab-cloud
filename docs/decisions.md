# Durable Decisions

This document synthesizes lasting architectural and product decisions. It does
not maintain chronological changelogs; completed implementation history belongs in
Git log.

## Repository And Authority Separation

- **Single Cloud repo vs external owners**: `one-person-lab-cloud` (`opl-cloud`)
  owns Cloud product architecture, Console UI/BFF, domain services, contracts and
  portable releases. `opl-instance-medopl` owns domains, Tencent/TKE profile,
  Secrets, deployment, rollback and installation receipts. External Sub2API owns
  user credentials, spendable wallet balance, API Keys, routing and usage.
  OPL Framework (`one-person-lab`), App (`one-person-lab-app`) and Studio
  (`opl-studio`) retain Host/desktop/runtime authorities.
- **Medical Agent Platform reuse**: Medical domains reuse OPL Cloud Workspace,
  Gateway, Fabric, Serve and Ledger rather than building a parallel platform
  stack.
- **Backend unit composition**: Domain write isolation does not require one
  container or Kubernetes Deployment per domain. Services may share a single
  composed deployment unit while keeping separate database roles, single-writer
  boundaries, idempotency fences and privileged BuildKit / running Workspace
  execution outside the ordinary backend trust boundary.
- **Slim Go-only runtime image & single-binary packaging**: `Dockerfile`
  compiles **4** stamped Go binaries in a single shared `go-build` stage
  (`/usr/local/bin/opl-cloud` from `cmd/opl-cloud`, plus `opl-tencent-provisioner`,
  `opl-node-image-retire` and `opl-owner-probe`) and **11** BusyBox-style
  symlinks (`opl-cloud-composition` and every `opl-<service>` -> `opl-cloud`),
  packaging `debian:bookworm-slim` without Node.js or `node_modules` while baking
  `/app/dist` and `/app/contracts/opl-cloud-owner-topology.json`. The image's
  entry point is the owner topology contract
  (`CMD ["/usr/local/bin/opl-cloud", "--topology", "/app/contracts/opl-cloud-owner-topology.json"]`).
- **Single-binary in-process backend convergence (P1)**: `opl-cloud-composition`
  runs all 10 declared modules (`services/*/module`, `apps/console-bff/module`)
  in-process as concurrent goroutines inside **1 OS PID / 1 Go runtime** via
  `composition.InProcStarter` with strict contract-allowlisted
  `owneridentity.ModuleEnv`. Internal owner-to-owner gRPC traffic uses zero-copy
  `owneridentity.InProcTransport` (`InProcAuthInfo` unforgeable caller identity +
  bearer token + `CloudIdentity` authorization) instead of intra-pod loopback
  TLS handshakes, while retaining external TCP+mTLS/HTTP listeners for health
  probes, reverse proxy and Kubernetes Services, and preserving separate per-owner
  PostgreSQL databases/roles. The retired Control Plane service is not one of
  those modules: it is gone, and no owner has taken over the behaviour it held.
- **Unified 3-container portable Compose**: `deploy/portable/compose.cloud.yaml`
  standardizes single-host portable installations on 3 containers (`postgres`,
  single-PID `cloud-backend` running `opl-cloud-composition`, and `cloud-local-v2`
  proxy) instead of one container per domain.
- **Console SPA ownership**: `apps/console-bff` serves the compiled Console SPA
  static bundle (`/app/dist`) on `/` for the `cloud` Console identity, so
  Console static delivery depends on no second service.

## Workspace Application Model

### Default OPL App And Optional Agent Delivery

- New Workspace delivery supports exactly two product combinations:
  1. **Default OPL App** (`opl_app(runtimeVersionId)`): uses an approved
     Runtime Release and its built-in UI straight through Serve without synthetic
     Package, BuildJob or CapabilityVersion rows.
  2. **Custom Built Agent** (`agent(capabilityVersionId)`): requires explicit
     exact `packageVersionId`, `runtimeVersionId` and independent approved
     `webuiVersionId` fixed by Build into one immutable OCI digest.
- Partial/mixed combinations (Package without approved WebUI, WebUI without
  Package, or attaching an independent WebUI to default App) are rejected
  explicitly. A provisioned Workspace may also hold zero applications.
- **Separate Workspace Identity**: Account may own 0..N Workspaces (`workspace_id`
  keyed). Data bindings attach to stable application identity rather than tags or
  attempts, and `host/namespace/repository@digest` is the sole executable image
  reference format.

### Application Origin & Tenant Container Repositories

- Each Workspace application binding receives a deterministic, non-overlapping
  browser origin derived from binding identity (reversible DNS encoding under
  the tenant root). Application origins never carry platform routes or cookies.
- Publisher custom OCI images push only to CloudIdentity-verified user/tenant-scoped
  destinations (`Gateway.ReadUserExternalIdentity` / `PUBLISHER_NAMESPACE_MISMATCH`
  enforcement), preventing cross-tenant image overwrite.

### The Console Facts A Workspace Application Receives

- A Workspace application can only guide a customer back to the Console when it
  knows the Console's absolute address and the Workspace it belongs to. The
  Console and the Workspace entry run on separate hosts by installation
  contract, so those two facts are published by Serve on the request it
  forwards: `X-Opl-Console-Url` and `X-Opl-Console-Workspace-Id`.
- **The Console address is the installation's declared one, or nothing at all.**
  Serve publishes it only when the declaration is an absolute http/https URL. An
  installation that declared none, or declared one a customer could not open,
  states no address: no relative path, no Workspace domain, no inferred host. A
  guessed Console address sends the customer to a page that does not exist and
  reads as a broken product.
- **The Workspace is the confirmed route's own.** The Workspace a request was
  routed to is a fact Serve confirmed before it forwards anything; the caller's
  own value for either name is replaced by Serve's, because an application that
  builds a Console link from these headers must not be steerable by its caller.
- **The names are new because `X-Opl-Workspace-Id` already means something
  else.** That header is the caller's route selector, and Serve strips it
  before forwarding. Repurposing it would change what an existing header means
  and would let a caller appear to select a Workspace it did not reach.

## Identity, Gateway & Workspace Key Boundary

- **Cloud Login Boundary**: Cloud login delegates identity verification to the
  existing Gateway/Sub2API credential boundary and binds the live CloudIdentity
  session; external User-to-Sub2API and User-to-OCI-Destination mappings stay in
  `gateway.identity_mappings` (keyed by verified external subject, never email).
- **Explicit Gateway & Secret Ownership**: `Gateway Integration` is the sole
  writer of `gateway.key_bindings` for Workspace-managed Gateway Keys and model
  scopes; `Fabric` holds explicit initial `BindSecret` and predecessor-checked
  `RebindSecret` authority (`one active binding per runtime purpose`). Routine
  Workspace model changes adjust approved scope on the existing Key rather than
  rotating keys; automated Workspace Key rotation is retired.
- **Delegated User Read Custody**: Personal Gateway Key and balance-history
  views require live CloudIdentity proof and reciprocal subject bindings;
  CloudIdentity User delegated credentials never bypass Tenant/Role fences.
- **Account Purchase-Eligibility Policy Ownership**: `CloudIdentity`
  (`services/gateway-integration`, `tenant.workspace_purchase_eligibility`) is
  the canonical owner of new-Workspace purchase eligibility per Gateway
  subject (`actor_id`). Platform administrators grant or revoke eligibility
  through the Console BFF route
  `POST /api/v2/operator/accounts/{actorId}/workspace-purchase-eligibility`
  backed by `TenantProductService.SetWorkspacePurchaseEligibility`, which
  commits the policy row, audit event and idempotency record in one
  `opl_tenant` transaction; customer activation persists the initial eligibility
  there as well. The native Workspace owner gates every new purchase directly
  through `CloudIdentityAuthorization.ReadWorkspacePurchaseEligibility`
  (`services/workspace/internal/launch/purchase_eligibility.go`) over its
  existing gRPC channel, which retired the transitional Control Plane HTTP reader
  `GET /internal/cloud/workspace-purchase-eligibility` and
  `OPL_CONTROL_PLANE_WORKSPACE_TOKEN`. Missing rows for non-admin subjects fail
  closed (`false`).
- **Private Software Package, Link Relay & Admin Delegation Ownership**:
  All Cloud-governed Gateway-user permissions follow one uniform fail-closed
  allowlist model inside `CloudIdentity` (`opl_tenant`): restricted Software
  Center packages (`tenant.package_entitlements`, keeping public packages
  anonymous on GitHub with zero client-side GHCR secrets and two-stage
  Cloud/COS delivery), OPL Link Relay forwarding
  (`tenant.link_relay_entitlements` checked only at control-plane registration
  and host enrollment routes, with existing active Gateway users explicitly
  seeded into the allowlist during initial rollout for zero-config UX), and
  planned runtime operator delegation (`tenant.platform_admins` backed by
  Console `/operator` with audit + idempotency + last-admin lockout protection,
  keeping `OPL_PLATFORM_ADMIN_SUBJECTS` as immutable bootstrap/break-glass root
  admins) ([software-package-entitlements.md](software-package-entitlements.md)).
- **Unified Companion Service Entitlements & Endpoint Discovery Ownership**:
  `CloudIdentity` (`opl_tenant`, `tenant.service_entitlements`) is the single
  authority for companion-service admission (`allowlist_only` or
  `active_gateway_default_with_overrides`), per-instance service-origin
  dispatch, and short-lived Ed25519 `service-grant` token issuance over
  `POST /api/v2/client/service-grant` and `/.well-known/opl-grant-jwks.json`,
  allowing companion services to verify grants offline and isolate tenants by
  immutable numeric `actor_id` without static email allowlists or client-side
  endpoint configuration ([service-entitlements-and-discovery.md](service-entitlements-and-discovery.md)).
- **Personal Gateway Key Write Ownership**: `Gateway Integration` owns the native
  personal Gateway Key create/update/reveal/revoke capability over the delegated
  Sub2API authority, projecting the same `PersonalGatewayKey` fact the personal
  reads use. The Tenant-managed `GatewayKey` contract is a different contract and
  is not reused for personal writes — it cannot express a group, an IP list, a
  quota or a rate limit. The public surface is the Console BFF, which carries the
  customer's whole instruction to that owner and projects its answer; the
  Control Plane's own `/api/gateway/keys` write routes are gone with the retired
  service, so that owner is the only writer of a personal Key.
- **Customer Gateway Balance History And Endpoint Ownership**: `Gateway
  Integration` owns the customer's own balance history and the public Gateway
  endpoint, because the Gateway keeps the spendable balance and the endpoint is a
  fact of the owner's own configuration. The owner resolves the subject from the
  caller's own verified identity binding (`gateway.identity_mappings`) and never
  from a request field, so a read can only return the caller's own money; the
  Gateway's two monetary record streams (`balance` and `admin_balance`) are read
  and merged by the owner, because an unfiltered upstream read would mix
  subscriptions and concurrency into the customer's USD. The public surface is
  the Console BFF, which projects the owner's answer. The Control Plane's
  `GET /internal/cloud/gateway/balance-history` and
  `GET /internal/cloud/gateway/endpoint` bridges and its legacy `/api/gateway/*`
  read routes are gone with the retired service, so the Gateway owner is the
  only reader of those facts.
- **Historical OCI Destination Attribution And Handover**: A historical OCI
  destination moves from the frozen `tenant.tenant_repository_bindings` table into
  `gateway.identity_mappings` only when its Tenant is `active` and has exactly one
  registered owner (`tenant.tenant_members` with `role='owner'` and no
  revocation). That owner's `actor_id` is the Gateway/Sub2API subject id, so the
  mapping's `actor_id` and `sub2api_user_id` are the same value. The handover runs
  in the owner process, because the two tables live in two databases, and it writes
  only through the owner's own storage action (`GatewayStore.bindAuthenticatedUser`).
  It never guesses an actor, never overwrites a live destination, and never writes
  to the frozen table: a `retired` reservation is released, an ambiguous or inactive
  owner is unattributable, and a mapping that holds a different destination, is
  revoked, or lacks its destination verification is a conflict for an operator. The
  handover inherits the recorded reservation fact; it does not re-verify the
  destination against the OCI registry, because the retired write path never did.
- **Destination Occupancy Belongs To The Gateway Owner**: Which actor may hold
  an OCI destination is decided by the Gateway owner's own unique index
  `identity_mappings_destination` on `gateway.identity_mappings`, and by no other
  reader. The second reader that guarded a historical reservation in the frozen
  `tenant.tenant_repository_bindings` table is retired: the one-time handover
  moved the attributable historical destinations into the owner, and the frozen
  table stays readable for provenance only. A released historical row still
  records a destination, and no code in this repository ever wrote the `retired`
  status, so the uniform rule is that every historical row recording a
  destination the owner does not hold is a residual, and the startup gate
  refuses to serve while one exists. The reason is that a second reader of a
  retired table is a second authority over the same fact and cannot be
  consistent with the owner — a destination the owner holds is refused to every
  other actor by the index, while a destination the owner does not hold is free
  for any new actor to take, which would put another Tenant's OCI artifacts
  within its reach. The gate makes that an owner decision instead of a
  deployment-order habit.

- **Tenant Lifecycle Ownership**: `CloudIdentity` (`services/gateway-integration`,
  `tenant.tenants`) owns the Tenant lifecycle, because the owner's own fences
  already read that status: a session, an authorization and a Tenant read all
  require an active Tenant. Suspending a Tenant therefore suspends the
  customer, and the owner writes the status, the durable Operation and the
  audit evidence in one transaction before revoking the Tenant's live
  sessions. A personal customer owns exactly one Tenant, so this is the
  customer's account status rather than a second copy of it. The public surface
  is the Console BFF route `POST /api/v2/admin/tenants/{tenantId}/suspend`,
  which carries the platform administrator's command to the owner. The Control
  Plane's `POST /api/operator/accounts/{accountId}/disable` is gone with the
  retired service, so this owner is the only writer of a customer's account
  status.
- **Tenant Re-enable Ownership**: `CloudIdentity` (`services/gateway-integration`,
  `tenant.tenants`) owns the re-enable half of the customer's account status,
  because it already owns the suspend half and because the owner's own fences
  read that status: a session, an authorization and a Tenant read all require
  an active Tenant. Re-enabling a Tenant is therefore re-enabling the account,
  and the owner writes the status, the durable Operation and the audit evidence
  in one transaction before the owner's fences serve that customer again. The
  revoked sessions stay revoked, because they are the history of why the
  account was disabled, and the customer signs in again for a live session. The
  public surface is the Console BFF route
  `POST /api/v2/admin/tenants/{tenantId}/reenable`, which carries the platform
  administrator's command to the owner over the typed client.
  The Workspace resume continuation that the published re-enable contract
  describes is deliberately **not** claimed here. It is not a missing line in
  this command: the Workspace owner suspends a Workspace only for a paid term
  that expired or a resource that went absent, and it recovers those on its own
  sweep when the paid term is valid again and the resources are present. The
  Cloud's tenant suspension pauses no Workspace and the Workspace owner never
  reads the Tenant's status, so "the Workspaces that the tenant suspension
  stopped" is an empty set today. The tenant-to-workspace coordination rpc
  (`TenantWorkspaceCoordination`) and the `getTenantLifecycleOperation`
  readback that would carry the sub-operations are published but implemented
  nowhere; they are the next slice, and until they exist this command cannot
  pretend to have resumed a Workspace.
- **Platform Announcement Ownership**: The platform announcements and their read
  receipts are owned by CloudIdentity rather than by a new service. The audience
  is every authenticated Cloud User and the receipt is keyed by the reader
  alone, so the fact is an identity fact and not a Tenant-scoped one; the
  publisher is a platform administrator, which CloudIdentity already
  adjudicates; and the Console BFF already holds a resident connection to that
  owner, so no new service, credential or address is introduced and no second
  writer is created. The reader is resolved from the live session and never from
  a request field, and the announcement table carries no Tenant column. Customer
  read and receipt are registered as session-bound actions rather than tenant
  role rows, because they are bound to the reader's own live session and not to
  a role a Tenant grants. Publication and withdrawal are owner commands carrying
  the caller's idempotency key, so a repeated call publishes one announcement.

- **Administrator Balance Change Ownership**: The Gateway owner
  (`services/gateway-integration`, `gateway.wallet_operations`) owns the
  administrator's change to a customer's spendable balance, because the Gateway
  is the external wallet authority and the owner already resolves the balance
  from the Gateway's own records. The owner's existing settlement machinery is
  reused unchanged: the operation is reserved under the operator's idempotency
  key before any money moves, exactly one adjustment is dispatched, and the
  outcome is settled from the Gateway's own balance history, so a lost response
  is reconciled from the native record and never charged again. The operator
  adjustment is recorded as a wallet operation of its own kinds (`recharge`,
  `debit`, `business_refund`), so it can never be read as a Workspace purchase
  or as a deletion refund, and a business refund shares the original charge's
  cumulative refund cap. The operation row carries the operator and the reason
  with the money, because the adjustment and who ordered it are one fact. The
  public surface is the Console BFF route
  `POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments` plus the owner's
  `GET /api/v2/admin/recharge-records` readback. The receipt this owner names
  is appended to the Ledger by the Gateway owner itself: the Ledger admits one
  receipt kind per owner, so the administrator's balance change is the
  Gateway owner's own kind, its evidence is the owner's own confirmed wallet
  operation, and the Ledger re-reads that operation from the owner before it
  stores anything. The retired Control Plane writer of
  `gateway.wallet_adjustment.v1` was a different, account-scoped fact, and it is
  gone with that service.
- **Customer Account Ownership And Opening**: The customer account (email,
  display name, admission, status, opened-at) is a Cloud account fact, so it
  lives in `tenant.customer_accounts` next to the contract's `x-owner: tenant`
  surface, while the Gateway identity binding and the Gateway wallet binding
  stay in the gateway schema where the contract already places them. That table
  records the accounts this product opened; it is not the operator account list.
  The operator list is the Gateway directory read the tenant owner serves, so it
  shows every active OPL Gateway user joined with the owner's eligibility and
  entitlement policies instead of hiding the pre-existing accounts this product
  never opened. The two schemas cannot commit together, so the command converges
  by reading the Gateway account back instead of writing it twice. The published
  activation receipt is a dedicated `OperatorAccountCommand` (operation id,
  account id, status, Workspace purchase eligibility, poll cadence) rather than
  the generic `Operation`: the Console controller requires the opened account and
  the granted eligibility to read the command back, and the owner reports both as
  its own facts. Each owner step re-authorizes its own action against the live
  session, because an authorization context issued for one action is not evidence
  for another. The Control Plane's BFF-facing `/internal/cloud/operator/accounts`
  read and write bridges and its legacy `GET /api/operator/accounts` route are
  gone with the retired service, so the tenant owner no longer shares account
  opening or reading with a second service.

## Non-Spending Publication & Incremental Retirement

- **Non-Spending Release Admission**: Formal Cloud Candidate/Release
  qualification proves clean-host installation, `LOCAL_NO_CHARGE` lifecycle,
  and exact-source CI / business-entry readiness (`paidBusinessExecuted: false`)
  without executing live cost-incurring Tencent purchases; paid Tencent/TKE
  acceptance belongs to explicitly authorized protected Instance qualification.
- **Consumer-First Path Retirement**: Legacy writers, routes and tests are
  retired only after live callers move and persisted customer/financial
  obligations retain explicit dispositions.
- **Lifecycle Execution Retirement Evidence**. Before removing a deletion, refund
  or renewal executor, migrate its live callers and use an owner-scoped
  operation census to settle or transfer the obligations it can still advance.
  The census must identify the relevant operation types and the stage needed to
  determine terminality. A partial observation of the current owner API leaves
  the disposition of unobserved obligations unknown.
- **Executor Retention**: An execution path is kept until the obligations it
  carries complete or migrate. New purchases enter through the Workspace owner,
  and a carried-forward customer Key continuation uses the operation owner's
  Gateway credential. A retirement that removes an executor before its
  obligations settle must record the disposition of those obligations.
- **Application Deployment Executor**: An accepted pending or running deployment
  operation must complete under its original operation and resource identities,
  or be transferred to an owner that will complete it. The deployment worker,
  activation store and deployment wiring that did that are gone with the retired
  Control Plane service, so the accepted operations they carried have no
  executor today; that disposition is open in
  [roadmap.md](roadmap.md).

## Workspace Subscription Renewal

- **Renewal Is A Manual Continuation, Not A New Purchase**: A renewal continues
  the subscription a Workspace already owns. The Resource Catalog prices one
  month of that Workspace's own plan pair and binds the offer to it; the Fabric
  owner extends the prepaid period of the compute and storage the Workspace
  already runs, in place; the CloudIdentity owner grants a renewal obligation
  whose surface is separate from the launch and the deletion surface; and the
  Workspace owner accepts the offer, charges it once through the single Gateway
  wallet, and commits the renewed paid period. The provider's prepaid month and
  the Cloud's paid period are one fact seen from two sides, so both move
  together in one obligation.
- **The Renewed Period Is Anchored On The Paid-Through**: The renewed period
  continues the confirmed paid-through — the later of the paid-through and the
  moment of the renewal — so the customer keeps the days it already paid for
  and receives a full month on top of them. The billing anchor day does not
  drift, and the Catalog places no period itself: where the renewed period
  lands belongs to the owner of the subscription.
- **An Expired Workspace Is Not Renewable, And Is Never Charged**: A renewal
  whose paid term has already ended is refused before any charge. The provider
  extends its prepaid period from its own expiry date, so a month that starts
  after the term ended is a month the provider does not cover; charging for it
  would take the customer's money for compute nobody delivers. A Workspace that
  stopped at expiry therefore has no renewal path back to its paid state, and
  reviving it requires a separate owner-authorized path rather than a renewal.
  A renewal that is refused for any other reason — resources the provider has
  lost, a Workspace that is not active, a paid month the subscription already
  confirmed — is refused on the same boundary, before the charge.
- **The Charge Precedes The Provider, And The Provider Precedes The Period**:
  The customer is charged once, the provider is extended only after the Ledger
  confirms the charge of that exact renewal obligation, and the renewed paid
  period is written only after the provider confirmed the extension. A pending
  provider leaves the renewal pending rather than recording a period nobody
  paid for.
- **Transitional Scope For In-Place Prepaid Renewal**: These prepaid-extension
  renewal rules continue to govern transitional prepaid subscriptions
  (`tencent-tke` / `local-docker`), whereas the converged
  `tencent-tke-serverless` model uses upfront ceiling prepayment with explicit
  `StopWorkspace`/`ReviveWorkspace` transitions defined below.

## Serverless Pure-Container Workspace Model And Zero-Loss Settlement

- **Dual Pure-Container Substrates (Retire Dedicated Prepaid CVM Pools)**:
  Standardize Workspace compute on two pure-container Fabric adapters:
  `local-docker` (Linux ext4/XFS project-quota local storage for lightweight
  self-hosted/portable editions) and `tencent-tke-serverless` (Tencent Cloud
  TKE Super Node Serverless Pods with micro-VM isolation, zero CVM node-pool
  maintenance, per-Pod pay-as-you-go `CLOUD_BSSD`, and a private Tencent COS
  cold archive for Cloud-hosted multi-tenant editions). Because AMD Super Node Pods
  running 7×24 are cost-competitive with or cheaper than dedicated prepaid
  CVM + CBS pools while removing CVM lifecycle overhead, 20-disk-per-CVM
  bottlenecks, and prepaid CBS 7-day recycle-bin delays, dedicated prepaid CVM
  NodePools (`tencent-tke`) become transitional and retire once
  `tencent-tke-serverless` qualification and migration finish.
- **At Most Three Bundled All-In-One Tiers (Zero Storage-Mounting UX)**: Expose
  at most three customer-facing all-in-one Workspace tiers bundling compute and
  persistent storage together (hiding cloud disks, PV/PVC bindings, and node
  pools):
  1. **Lite (`轻享版`)**: `2C 4G` AMD Super Node + bundled persistent storage
     (baseline `30 GiB` `CLOUD_BSSD`);
  2. **Pro (`专业版`)**: `8C 16G` AMD Super Node + bundled persistent storage
     (baseline `100 GiB` `CLOUD_BSSD`);
  3. **AI Research (`AI 科研版` — GPU)**: TKE Super Node GPU Pod (`T4` /
     `1/2*T4` / `A10` per regional/instance catalog profile, honoring TKE's
     mandatory GPU+CPU+Memory pairings such as `1*T4` with `8C 32G` or
     `1/2*T4` with `8C 32G`) + bundled persistent storage (`100–200 GiB`
     `CLOUD_BSSD`), gated by instance-profile enablement and multi-zone
     capacity preflight before any debit.
- **No Default Auto-Sleep (Long-Running Agent Task Protection)**: Running
  Workspaces default to 7×24 always-on and never auto-sleep on HTTP idle
  because autonomous Agent tasks can run for hours without browser traffic. Any
  future optional idle-sleep policy must be explicitly opt-in by the Workspace
  owner and gated on fresh Runtime readback proving `active_agent_runs == 0`.
- **Daily-Deposit Ceiling Prepayment With Manual Stop-And-Refund
  (`StopWorkspace` / `ReviveWorkspace`)**: Keep low-frequency Sub2API wallet
  settlement while never gambling on user idle rates: each active period is
  prepaid upfront at its 100% 7×24 ceiling price (standard 30-day monthly
  ceiling for CPU tiers; optional shorter ceiling blocks such as 7-day or
  30-day for high-cost GPU tiers under the identical formula) via one Sub2API
  debit. Customers may manually invoke `StopWorkspace`
  (`关机省钱（保留数据）`) anytime: Fabric immediately terminates the Super Node
  Pod (`replicas=0`, halting compute billing), Workspace settles consumed
  compute whole days (rounded up, minimum 1 day) and refunds unused compute
  whole days back to Sub2API immediately
  ([invariants](invariants.md#serverless-prepayment-and-data-custody)). Invoking
  `ReviveWorkspace` quotes and prepays a new ceiling period and reattaches the
  preserved persistent data.
- **Cost-Parity Daily Pricing (No Premium)**: The published daily price is the
  measured real cost of one AMD Super Node Pod plus its independent
  pay-as-you-go `CLOUD_BSSD` at the account's actual rates, with no added
  premium on top of provider cost. Provider cost stays reconciliation
  evidence, not a customer price formula. A day is the settlement unit: the
  opening charge reserves `daily price × 30` days and is split into a compute
  component and a storage/retention component, so the stop settlement can
  refund one without refunding the other.
- **The Customer Covers Retained Storage, And "Zero-Loss" Is Not "Zero Extra
  Cost"**: Ceiling prepayment guarantees that the platform never loses money at
  100% 7×24 utilization; it does not promise that a stopped Workspace costs the
  customer nothing. Stopping halts compute billing only. The 7-day hot-retained
  `CLOUD_BSSD` disk and the 90-day COS archive keep incurring real provider
  charges, and the customer covers them through the upfront
  storage/retention charge that the deposit already contains. The stop
  settlement therefore refunds **unused compute days only**; the
  storage/retention component is not refunded, is not a platform subsidy, and
  is never presented as a free service.
- **Four-Tier Beginner-Friendly, Hard-To-Lose Data Custody (v1.0)**: A
  Workspace's data-custody axis has exactly four tiers, and it is layered on the
  entitlement axis (`active` / `suspended` / `expired` / `deleting` / `deleted`)
  instead of replacing it:
  1. **Compute attached (`DATA_CUSTODY_ATTACHED`)**: an AMD Super Node
     Serverless Pod (fast start/stop; `replicas=0` stops compute billing
     immediately) bound to its dedicated on-demand `CLOUD_BSSD` block volume,
     or the equivalent `local-docker` project-quota volume;
  2. **Hot retention, 7 days (`DATA_CUSTODY_HOT_RETAINED`)**: after a stop or
     an expiry, the dedicated on-demand `CLOUD_BSSD` volume is retained intact
     for 7 days, enabling fast in-place revival (~10s) on the same volume;
  3. **Cold archive, 90 days (`DATA_CUSTODY_ARCHIVED_COLD`)**: after 7 days
     stopped without revival, an archive (`tar.zst`) is written to a **single
     platform-managed private COS bucket** with strict per-tenant prefix
     isolation and Private ACL (Standard storage class, short-lived signed
     download URLs) and kept for 90 days, so a customer can download the backup
     or revive on demand without per-account bucket limits and without
     deep-archive thaw delays; the `CLOUD_BSSD` volume is released only after
     that archive is confirmed;
  4. **Final expiry (`DATA_CUSTODY_PURGED`)**: after 90 days in the cold
     archive the object is permanently purged and the Workspace serves no
     further access to the data.
- **Retention Terms Require Explicit Customer Consent**: Both the quote
  (`Quote.retention_terms`) and the stop confirmation flow disclose the 7-day
  hot retention window, the 90-day cold archive window and permanent deletion
  after 90 days, and the customer's explicit acknowledgment is recorded before
  the stop or expiry action that starts the clock. A Workspace never enters hot
  retention or cold archive on a consent the platform cannot produce.
- **Ledger Receipts For The Three Lifecycle Milestones**: The Ledger records an
  immutable receipt for each of the three lifecycle milestones: (a) the
  financial debit / stop-settlement refund, (b) cold-archive completion (the
  7-day handoff to COS plus the confirmed `CLOUD_BSSD` deletion), and (c) the
  90-day final purge. A receipt is evidence of an outcome the owner already
  confirmed; it is never the authorization to act.
- **Durable Obligation Before Every Destructive Release (Precedent: #1109)**:
  Every destructive resource release — deleting the `CLOUD_BSSD` volume after a
  verified COS archive, or deleting the COS archive object after 90 days —
  follows one strict four-step ordering:
  1. persist a durable, Workspace- and resource-specific authorization
     obligation (`archive_obligation` / `purge_obligation`) that names the exact
     `volume_id` or `archive_ref` and its expiry deadline, **before** provider
     dispatch;
  2. execute the deletion and confirm absence through provider readback;
  3. persist the immutable Ledger archive/deletion receipt;
  4. only **after** the Ledger receipt is durably written may Workspace report
     `archived_cold` or `purged`.
  An unknown or failed deletion keeps the resource and enters retry/manual
  review; a release that cannot record its Ledger receipt is not a completed
  transition.
- **Data Custody Is Orthogonal To Entitlement**: The custody axis
  (`attached` / `hot_retained` / `archived_cold` / `purged`) and
  `Workspace.status` (entitlement: `active` / `suspended` / `expired` /
  `deleting` / `deleted`) are independent facts. A suspended or expired
  entitlement therefore coexists cleanly with retained data, and a purged
  Workspace can still carry a live entitlement record. Existing Console BFF
  consumers keep their `status` shape and gain the custody fact as an
  additional, separately-owned projection, so this model stays
  backward-compatible.
- **One Operation, One Authority**: `StopWorkspace` authorizes compute
  termination and the compute settlement refund only; `ReviveWorkspace`
  requires its own confirmed charge (a paid restart, never implied by a stop);
  `ArchiveWorkspace` and `PurgeWorkspace` each require their own durable
  resource-specific obligation, and neither is implied by a stop, an expiry or
  another operation's consent.

## Ordinary Source Development And CI

Ordinary source and documentation changes follow standard Git hygiene: narrow
branch off verified `origin/main`, focused behavioral tests, PR template summary,
and required PR CI checks. No external task form, phase-plan registration or
standalone `source-check` JSON ledger is required. Production mutations,
financial paths and Instance configuration retain explicit owner authorization.

## Target Convergence & Contract Governance

- **Composed Unit Topology Stability After Control Plane Retirement**: Because
  `opl-cloud-composition` already consolidates all 11 domain modules into one
  OS PID over `owneridentity.InProcTransport`, physical consolidation of
  lightweight modules (such as `services/runtime-control`) is no longer gated
  on the retired `services/control-plane` (`S10` complete) and still needs a
  bounded owner decision, so it does not churn topology, distribution, and
  instance PKI/DB bindings prematurely. Runtime
  performance optimization targets concurrent BFF read fan-out using cloned
  per-branch `CallContext`s and eliminating duplicate `AuthorizationContext`
  database lookups inside `CloudIdentity`.
- **Tenant-Native Billing Read Primary Path**: Global customer transaction
  history and 14-day settlement trends read directly from `GatewayProductService`
  scoped by `tenant_id` (`gateway.wallet_operations`, preserving deleted
  Workspaces' purchase and refund records). `/api/v2/legacy-billing/*` remains a
  conditional archive only when an existing account has live historical
  records; new accounts see zero legacy migration copy.
- **Symmetric Customer Ecosystem Entitlement Visibility**: Fail-closed
  allowlists governed in `CloudIdentity` (`OPL Link Relay`, `tenant.service_entitlements`,
  and `tenant.package_entitlements`) are readable by the signed-in caller
  through `Console BFF` alongside direct access to local Agent connection
  credentials (`/api/v2/agent/connections` and `/api/v2/auth/agent-credentials`).
- **Phased Proto Contract Governance**: Unimplemented RPCs in
  `packages/contracts/proto/internal.proto` are tracked in three explicit tiers
  inside [roadmap.md](roadmap.md): (a) active P2 convergence targets (D17
  PlanChange, `TenantWorkspaceCoordination`, renewal-failure refunds,
  `ReviveWorkspace` + scheduled non-downgrade auto-renewal continuation, and
  native `LedgerProductService` reads — now landed in Cloud ahead of serverless
  compute lifecycle RPCs), (b) deferred operator/capability enhancements, and (c)
  6 superseded RPCs replaced by personal Gateway or Gateway-owner wallet bindings
  (`GatewayProductService.{ListUsage,ListGatewayKeys,CreateGatewayKey,RevealGatewayKey,RevokeGatewayKey}`
  and `TenantProductService.BindTenantWallet`).
- **Consent-Backed Automatic Renewal & Explicit Revival Separation**: Enabling
  `renewalMode=automatic` persists a durable `RENEWWORKSPACE` authorization
  context (`renewal_authorization_context_id`, `clock_timestamp()` commit instant,
  and actor) derived from the live `UPDATERENEWALSETTINGS` decision; scheduled
  auto-renewal runs strictly within the 24-hour lead window on active non-downgrade
  subscriptions via `ReadRenewalConsent`-gated `IssueAcceptedOperationGrant` and
  Catalog `CreateQuote(renew)` without touching live sessions, while already-expired
  suspended Workspaces (never `tenant_suspended` or `provider_resource_absent`)
  require fresh customer authorization via explicit `ReviveWorkspace`
  (`purpose=revive` quote -> single charge -> `RenewResources` -> `ResumeResources`
  -> managed key reactivation -> fresh `[now, now+periodMonths]` period).
