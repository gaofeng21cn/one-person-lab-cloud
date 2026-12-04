# OPL Cloud Roadmap And Current Gaps

Owner: `opl-cloud`
Purpose: `open_outcomes_and_acceptance`
State: `active`

This page tracks only open gaps and acceptance outcomes ordered by priority
(`P0 -> P1 -> P2 -> Phased Extensions`). Current evidence belongs to
[status.md](status.md); durable decisions belong to [decisions.md](decisions.md);
target ownership belongs to [architecture.md](architecture.md). Completed work is
removed here and preserved in Git history.

## P0: Immediate Product Closures & Legacy Retirement Prep

### 1. Legacy Billing Exit (Closed In UI/BFF — Instance Readback Alignment Pending)
- Native operator wallet adjustments (`<WalletAdjustmentModal>` ->
  `POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments`), native tenant
  billing (`GET /api/v2/tenant/transactions{,/trend}`), and Launch step-1
  owner status + zero/low-balance guidance are implemented in Cloud Console,
  and the retired personal history routes refuse explicitly on the single
  `/api/v2/` Console track.
- Remaining Instance alignment for legacy billing/launch reads is tracked under
  [Retired Control Plane Residue & Open Instance Obligations](#3-retired-control-plane-residue--open-instance-obligations).

### 2. Protected Same-Candidate Lifecycle & Paid Customer Acceptance
Close end-to-end customer lifecycle verification for the latest Cloud Candidate on
`opl-instance-medopl` Tencent/TKE:

- Default OPL App launch (`create -> quote -> debit -> Fabric provision -> Serve delivery -> readiness -> access -> renewal -> deletion -> refund/reconcile -> Ledger receipt`), plus custom Agent Package build-to-serve E2E on TKE.
- Manual pre-expiry renewal and D17 PlanChange v2 (immediate paid upgrade,
  next-period scheduled downgrade, cancellation CAS, failure compensation, and
  deletion unused-supplement refund) are implemented end-to-end across Cloud
  owners, Console BFF, and Console UI, and still require live Tencent/TKE paid
  acceptance verification.
- Verify that one customer deletion reaches confirmed CBS final release, compute
  absence, and settlement through the installed Fabric path without an operator
  releasing the recycled disk.
- Invoke protected J0 READY producer against the same Candidate digest and capture
  Instance-side profile-digest-bound installation summary receipts.
- Retire the remaining zero-replica split Deployments on Instance only after
  fresh readback confirms zero active traffic.

### 3. Retired Control Plane Residue & Open Instance Obligations
`services/control-plane` is retired and `tools/verify-no-control-plane.ts`
enforces all 13 `S10` assertions on `main`. Open follow-up obligations:

- **Instance Repository Alignment (`opl-instance-medopl`)**: Re-point Instance
  auth/health probes and sync `tests/fixtures/opl-cloud-owner-topology.contract.json`
  away from retired `control-plane` / `/api/auth/login` / `/api/healthz` /
  `control_plane --health-only` onto surviving `/api/v2/auth/*` and `/readyz`
  surfaces; address remaining legacy read surfaces (`GET /api/management/state`,
  `GET /api/operator/application-deployments/{operationId}`,
  `GET /api/operator/workspace-runtime-image-policy`, thinner
  `operator/workspaces` & `deletion` projections, and `runtime-status` /
  `gateway-budget` decisions).
- **Retained Backend Obligations**: Complete acceptance verification for
  historical OCI destination handover (`tenant.tenant_repository_bindings` ->
  `gateway.identity_mappings`, keeping the frozen table read-only for
  provenance), retained `workspace.application.deploy` recovery, historical
  rotated-Workspace key resolution (`NewKeyID -> OldKeyID`), Console operator
  account Workspace count (`workspace_count_not_read`), and cleanup of dead
  `control_plane` / Ledger HMAC / prose references (`315` lines across `124`
  code files, `40` qualification route literals).
- **PostgreSQL Role-Isolation Coverage**: Extend PostgreSQL role-isolation
  tests to cover all 10 extracted owners (including `ledger`) and verify
  stateless `apps/console-bff` has zero direct PostgreSQL ownership.
- **Single-Binary Instance Rollout & Forward Release Activation**: Land and verify the first forward automated `release-opl-cloud-image.yml` cutover plus `opl-instance-medopl` `release_tag` upgrade rollout (`OPL_SYSTEM_UPDATE_MODE=github_workflow` / `readonly`), and retire the legacy root `compose.yaml` once open obligations close.

## P1: Customer UX Coherence, Ecosystem Symmetry & Hot-Path Optimization

### 1. Symmetric Ecosystem & Cross-Host Runtime Links
- Customer Desktop Capabilities (`GET /api/v2/account/entitlements` /
  `DesktopCapabilitiesPage`), non-whitelisted navigation de-emphasis, and
  `ui-ssot-guard` Chinese glossary enforcement are complete.
- **Generic Agent WebUI Cross-Host Links**: Serve already publishes
  `OPL_PUBLIC_URL` and the confirmed route's Workspace as `X-Opl-Console-Url`
  and `X-Opl-Console-Workspace-Id` on requests forwarded to Workspace apps;
  what remains is the Runtime reading those headers into `/api/auth/user` so
  `webui/cloud-agent` renders Console and model-config links cleanly across
  isolated origins.
- **Cross-Repo Client Alignment**: Complete `opl-link` Gateway-token admission
  enforcement (`403` -> `companion_access_denied`), `@opl/pack` Gateway-session
  source consumption in `one-person-lab`, `opl-studio` Software Center
  simplification, and `opl-netfleet-cloud` / `site-sync` `service-grant` cutover
  (with Stage 2 private COS Presigned URLs for Software Center downloads).

### 2. Single-Binary Topology Stability
- BFF 3-phase concurrent `deliveryView` fan-out (`delivery.go`) and duplicate
  `verifyOriginalContext` SQL query removal (`authorization.go`) are complete.
- **Single-Binary Topology Stability**: Keep `services/runtime-control` and the
  10-module `opl-cloud-composition` boundary converged without adding parallel
  registries or control processes.

### 3. Runtime Configuration Decoupling & Self-Service OAuth 2.1 / DCR
Target design, security red lines, schema plan, and wave acceptance gates live
in [runtime-configuration-and-decoupling.md](runtime-configuration-and-decoupling.md):

- **Wave 1 (`P0` — Zero-Restart Catalog, OIDC Registry, Controlled DCR & UI De-Hardcoding — `Cloud Code-Complete & Verified`)**:
  Delivered `0018_runtime_service_catalog_and_oidc_clients.sql` (`tenant.service_catalog`
  and `tenant.oidc_clients` under `CloudIdentity` with `DB Overrides Env > Env Seed > Minimal Core Fallback`
  and tombstone precedence), operator CRUD/secret-rotation gRPC + Console BFF
  routes (`/api/v2/operator/services*`, `/api/v2/operator/oidc-clients*`) and
  `/admin/services` UI, host-allowlisted PKCE `S256` RFC 7591
  `POST /oauth2/register`, and removed all 5 hardcoded service lists in
  `apps/console-ui`.
- **Wave 2 (`P1` — Software Package Catalog & Segment Rule De-Hardcoding)**:
  Persist restricted package metadata (`tenant.software_packages`) and
  auto-segmentation rules (`tenant.instance_settings`) at runtime, removing
  private domain/threshold constants from Go and UI source.
- **Wave 3 (`P2` — Instance Branding & Dynamic Customer App Launcher)**: Render
  entitled companion apps dynamically on `/console/overview` using runtime
  service metadata (`show_in_console`, `homepage_url`) and configurable branding.

## P1 / Wave 3: Serverless Pure-Container Substrate (`tencent-tke-serverless`), Stop-Refund & COS Cold Archive

Target product architecture and billing invariants are defined in
[decisions.md](decisions.md#serverless-pure-container-workspace-model-and-zero-loss-settlement)
and [invariants.md](invariants.md#serverless-prepayment-and-data-custody).
Ordered execution stages:

1. **Stage 6.1 — Contracts, 3-Tier Catalog & Schema Foundation (`Cloud Code-Complete & Locally Verified`)**: Extend
   Protobuf (`internal.proto`), OpenAPI, and owner schemas for three
   all-in-one bundled tiers (`air-2c4g-30g` `$2/day`, `pro-8c16g-100g`
   `$6/day`, and profile-gated `ultra-gpu-100g` `$40/day` with full-card
   `>=24 GiB` VRAM GPU specs and optional `7d`/`30d` integer daily ceiling
   periods), reserving explicit `fabric_target_id` / `region` target routing for
   Phase 1 Silicon Valley (`Air` + `Pro`) and deferred on-demand `Ultra` pools
   (dynamic Guangzhou `A10*GNV4` cluster activation/teardown or future overseas
   `RTX 4090 / L40S` providers), Workspace `running / stopped_hot / archiving /
   archived_cold / restoring` states and `{Stop,Start,Archive,Restore}Workspace`
   + `GetArchiveDownloadLink` RPCs/BFF routes, `FabricCoordination.{PreflightCapacity,
   StopResources,StartResources,ArchiveResources,RestoreResources}`, Gateway
   `stop_refund` operation kind sharing the original charge's cumulative refund
   cap, and Ledger receipts (`workspace.stop_refund.v1`,
   `workspace.archive_confirmed.v1`).
2. **Stage 6.2 — `Fabric` `tencent-tke-serverless` Adapter (Super Node AMD/GPU + Pay-As-You-Go `CLOUD_BSSD` + COS Cold Archive) (`Cloud Code-Complete & Locally Verified`)**:
   Implement `OPL_FABRIC_PROVIDER=tencent-tke-serverless` with AMD and GPU
   Super Node Pod manifests (`eks.tke.cloud.tencent.com/cpu-type: amd`,
   `eks.tke.cloud.tencent.com/gpu-type` with mandatory CPU/Memory pairings and
   multi-zone scheduling), read-only `PreflightCapacity`, dynamic pay-as-you-go
   `CLOUD_BSSD` with immediate deletion (no 7-day recycle bin), `StopResources`
   (Pod termination with confirmed `pod_absent` readback retaining PVC),
   `StartResources`, `ArchiveResources` (ephemeral `tar.zst` Job -> private
   tenant COS -> SHA-256 + `HEAD` readback **before** releasing `CLOUD_BSSD`),
   `RestoreResources`, signed download URLs, adapt `services/internal/tkeapply/`
   (`BuildComponentDeployment`) from CVM `kubernetes.io/hostname` +
   prepaid-package tolerations to Super Node annotations/tolerations while
   preserving existing `Secret`/`ConfigMap`/`Env`/`ClusterIP Service` injection
   and Super Node `eNP` / Pod security-group isolation checks, plus
   `local-docker` `StopResources` / `StartResources` parity.
3. **Stage 6.3 — `Workspace`, `Gateway`, `Serve` & `Ledger` Lifecycle + Whole-Day Refund Settlement (`Cloud Code-Complete & Locally Verified`)**:
   Implement `StopWorkspace` Saga (`Serve` drain -> `Fabric.StopResources`
   confirmed `pod_absent` -> exact integer micro-USD whole-day refund
   `usedDays = clamp(ceil((T_stop-S)/86400s), 1, N)` and
   `stopRefund = floor(P_ceiling * (N - usedDays) / N)` -> Gateway
   `stop_refund` -> Ledger receipt -> `stopped_hot` for `24 hours`),
   `StartWorkspace` / `RestoreWorkspace` Sagas (including deterministic provider
   `OBSERVATION_REJECTED` refund and `'restoring' -> 'archived_cold'` recovery),
   and recovery sweep (`stopped_hot` past `24h` or expired `running` ->
   automatic verified COS `ArchiveResources` under pre-derived
   `ARCHIVEWORKSPACE` context -> `archived_cold` for 90d -> explicit
   `expire_workspace_archive` `needs_attention` closeout gate blocking download
   and restore rather than silent deletion). Keep running Workspaces 7×24
   always-on by default (no HTTP-idle auto-sleep).
4. **Stage 6.4 — Console UI 3-Tier Launch & Data-Safe Controls (`Cloud Code-Complete & Locally Verified`)**: Simplify
   Launch to three all-in-one cards (`Air 轻享版`、`Pro 专业版`, and
   profile-enabled `Ultra 智算版` with optional `7天 / 30天` ceiling selector),
   displaying simple integer daily prices (`$2 / $6 / $40` per day), `24h` hot
   retention, and 90-day cold archive protection with zero manual disk-mounting
   UX; add Workspace Detail lifecycle badges and actions (`关机省钱（保留数据）`
   showing previewed whole-day refund, `一键开机`, `恢复并开机`, `下载归档备份`),
   `ui-ssot-guard` glossary coverage, and Playwright E2E tests.
5. **Stage 6.5 — Protected TKE Serverless Qualification & Legacy Prepaid `tencent-tke` CVM Retirement (`Cloud Tooling Ready; Open Instance Obligations`)**:
   Cloud-side compose overlay (`deploy/portable/compose.fabric-tencent-tke-serverless.yaml`),
   readiness/manifest validators (`services/fabric/ops/production-readiness.ts`,
   `tools/ops/production-manifest.ts`), non-spending qualification harness
   (`tools/workspace-qualification-tencent-tke-serverless.ts`), and prepaid
   retirement census helper (`tools/workspace-prepaid-retirement-census.ts`)
   are delivered. The protected medopl pilot targets Silicon Valley AMD
   `Air` (`2C4G + 30G`). Its receipt must verify Super Node
   launch, stop-with-whole-day-refund, `24h` hot restart, verified COS cold
   archive + immediate CBS release, archive download, restore-and-start,
   `Secret`/`ConfigMap` `subPath` mount + `configuration-digest` rollout, TKE
   `eNP (eBPF Network Policies)` (or Pod security-group) isolation, and
   source-bound successful multi-zone capacity preflight before charging or
   creating provider resources. The matching Cloud owner tests verify that a
   refused preflight prevents debit and provider writes. The medopl retirement
   census can explicitly select the Air tier and must report zero prepaid
   obligations before retiring its dedicated CVM NodePool and CBS recycle-bin
   paths.
   The default retirement scope for other installations still requires Air and
   Pro. A receipt covering `Pro` (`8C16G + 100G`) or an activated `Ultra` GPU
   tier requires protected observations for that tier.

6. **Direct EIP and ephemeral BuildKit qualification**. Verify TCP ingress
   isolation, registry and regional COS connectivity, and reclamation of the
   Pod and traffic-billed EIP on the target TKE installation before retiring
   its NAT gateway. Qualify the selected BuildKit execution mode with a
   digest-addressed build and cleanup readback.

## P2: Lifecycle Completeness & Contract Hygiene

### 1. Renewal Scheduler Closure, Revival & Cloud Workspace Detail Parity
- **Scheduled Auto-Renewal Loop & Post-Expiry Revival (Implemented in Cloud; Pending Live TKE Qualification)**: Cloud owners, BFF, and
  Console UI now implement Tenant-to-Workspace suspend/resume coordination
  (`TenantWorkspaceCoordination`, `GetTenantLifecycleOperation`,
  `FabricCoordination.{SuspendResources,ResumeResources}`, `tenant_suspended`
  fence), manual renewal & failure bounded refund (`REFUNDRENEWALFAILURE`),
  D17 scheduled next-period downgrade execution, the background non-downgrade
  scheduled auto-renewal execution loop (`sweepAutoRenewals` with consent-derived
  `RENEWWORKSPACE` authorization context & `ReadRenewalConsent` verification), and
  full-stack post-expiry Workspace revival (`WorkspaceProductService.ReviveWorkspace`,
  `POST /api/v2/workspaces/{workspaceId}/revive`, Catalog `purpose=revive` quotes,
  and Console UI `续费并恢复运行` action). Live TKE qualification remains open
  above under Stage 6.5 and converges with `{Start,Restore}Workspace` when
  `tencent-tke-serverless` lands.
- **Cloud Workspace Detail Parity & Seamless Runtime Entry**: Surface Workspace
  budget/managed-key visibility on Cloud `WorkspaceOwnerDetailPage` and
  introduce short-lived one-time Console->Runtime login tickets to replace
  manual credential copy-paste.

### 2. Build Three-Input W01, Agent Read Carrier & Retained Deployment Qualification
- Ensure `packageVersionId` + `runtimeVersionId` + independent approved
  `webuiVersionId` claims, `build.artifact_confirmed.v1` Outbox/Inbox handoff,
  and BFF `ownerOperation`/receipt projections are exercised on production TKE
  builds without synthetic fallbacks.
- Roll out Cloud's read-only MCP endpoint (`/api/v2/mcp`), same-origin quote
  review, and 1-hour session-bound helper credentials (`runtime/cloud-connect.md`)
  to an installed OPL App / Studio Host under the same CloudIdentity account.
- Qualify installed upgrade recovery for retained `workspace.application.deploy`
  children on Instance TKE or Local Workspace overlays.

### 3. Proto Contract Tier Inventory (`internal.proto` Unimplemented RPCs)
- **Active P2 Targets**: None open below Stage 6 (`Wave 3` implemented `{Stop,Start,Archive,Restore}Workspace` + `GetArchiveDownloadLink`, `FabricCoordination.{PreflightCapacity,StopResources,StartResources,ArchiveResources,RestoreResources}`, and `ServeAgentCoordination.{DrainDelivery,RestoreDelivery}` in Cloud; live Instance qualification remains open under Stage 6.5 above). Note: Wave 2A implemented 10 Stage 4 RPCs,
  Wave 2B implemented all 18 D17 PlanChange RPCs, Wave 3 implemented Serverless lifecycle RPCs, and Wave 5 implemented
  `WorkspaceProductService.ReviveWorkspace`. (`LedgerProductService.{ListReceipts,GetReceipt}`,
  `TenantWorkspaceCoordination.{SuspendTenantWorkspaces,ResumeTenantWorkspaces,DeleteTenantWorkspaces}`,
  `TenantProductService.GetTenantLifecycleOperation`,
  `FabricCoordination.{SuspendResources,ResumeResources}`,
  `WorkspaceProductService.UpdateRenewalSettings`, and
  `WorkspaceAuthorizationReadback.ReadRenewalConsent`), and Wave 2B implemented
  all 18 D17 PlanChange RPCs (`WorkspacePlanChangeReadback`,
  `FabricPlanTransitionReadback`, `FabricCoordination.ResizeResources`,
  `GatewayPlanChangeSettlement`, `ServePlanChangeControl`,
  `LedgerPlanChangeEvidence`, and
  `WorkspaceProductService.{ResizeWorkspace,ListPlanChanges,GetPlanChange,CancelPlanChange}`).
- **Deferred Enhancements (11 RPCs)**: `WorkspaceAdmission.CheckAdmission`,
  `TenantProductService.{ListTenants,GetAdminTenant}`,
  `CapabilityProductService.{DeleteCapabilityVersion,PublishOfficialPackage}`,
  `WorkspaceProductService.{ListAdminOperations,ReconcileOperation,AdoptWorkspace}`,
  `LedgerProductService.ListQualifications`,
  `CapabilityCoordination.ResolvePublisherContract`, and
  `FabricCoordination.AdmitResources`.
- **Superseded RPCs Scheduled for Removal (6 RPCs)**:
  `GatewayProductService.{ListUsage,ListGatewayKeys,CreateGatewayKey,RevealGatewayKey,RevokeGatewayKey}`
  (replaced by `PersonalGatewayKey` APIs) and
  `TenantProductService.BindTenantWallet` (replaced by `GatewayCoordination.BindWallet`).

## Phased Product Extensions (Beyond Current Core Convergence)

- **External OPL Serve Publishing Surfaces**: Consumer API keys/quotas/rate
  limiting, `Embed` interactive widgets with short-lived tokens, and branded
  `Hosted UI` templates (`Task`, `Report`, `Workflow`, `Chat`).
- **OPL Fabric Connect & Compute Expansion**: Logical external data/device
  connectors (`OPL Connect`) and additional SSH/HPC and non-Tencent compute
  adapters beyond `local-docker` and `tencent-tke-serverless`.
- **Local-to-Cloud Project Sync & Research Lineage**: Bidirectional local
  `OPL App` <-> `Workspace` project/artifact sync and domain research-lineage
  receipts in `OPL Ledger` (beyond current financial/lifecycle receipt custody).
- **Customer Self-Service Top-Up & Billing**: Self-service online payment
  channels beyond administrator wallet adjustments.
