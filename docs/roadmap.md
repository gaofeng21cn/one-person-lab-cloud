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
- **Single-Binary Instance Rollout**: Roll out the converged 10-module
  `opl-cloud-composition` Candidate to `opl-instance-medopl` and retire the
  legacy root `compose.yaml` once open obligations close.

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

## P1 / Wave 3: Serverless Pure-Container Substrate (`tencent-tke-serverless`), Stop-Refund, 7-Day Hot Retention & 90-Day Private COS Archive

Target product architecture and billing invariants are defined in
[decisions.md](decisions.md#serverless-pure-container-workspace-model-and-zero-loss-settlement)
and [invariants.md](invariants.md#serverless-prepayment-and-data-custody).
v1.0 ships **four data-custody tiers**: `attached` -> `hot_retained` (7 days on
the same `CLOUD_BSSD`) -> `archived_cold` (90 days in one platform-managed
private COS bucket with per-tenant prefixes and Private ACL) -> `purged`,
layered on the existing entitlement axis. Both destructive releases (volume
after the archive, archive object after 90 days) follow one ordering: durable
resource-specific obligation before dispatch, provider readback of absence,
immutable Ledger receipt, and only then the reported state. Ordered execution
stages:

1. **Stage 6.1 — Contracts, 3-Tier Catalog & Schema Foundation**: Extend
   Protobuf (`internal.proto`), OpenAPI, and owner schemas for at most three
   all-in-one bundled tiers (`lite-2c4g-30g`, `pro-8c16g-100g`, and
   profile-gated `ai-gpu-*` with mandatory GPU+CPU+Mem pairings and optional
   `7d`/`30d` ceiling periods), the Workspace data-custody axis
   (`attached` / `hot_retained` / `archived_cold` / `purged`) layered on the
   entitlement axis, `{Stop,Revive,Archive,Purge}Workspace` RPCs/BFF routes,
   `Quote.retention_terms` carrying the 7-day / 90-day / permanent-deletion
   disclosure, `FabricCoordination.{PreflightCapacity,
   StopResources,StartResources,ArchiveResources,RestoreResources,ReleaseResources}`,
   the Gateway stop-refund operation kind sharing the original charge's
   cumulative refund cap and refunding unused compute days only, and Ledger
   receipts (`workspace.stop_refund.v1`, `workspace.archive_confirmed.v1`,
   `workspace.purge_confirmed.v1`).
2. **Stage 6.2 — `Fabric` `tencent-tke-serverless` Adapter (Super Node AMD/GPU + Pay-As-You-Go `CLOUD_BSSD` + Private COS Cold Archive)**:
   Implement `OPL_FABRIC_PROVIDER=tencent-tke-serverless` with AMD and GPU
   Super Node Pod manifests (`eks.tke.cloud.tencent.com/cpu-type: amd`,
   `eks.tke.cloud.tencent.com/gpu-type` with mandatory CPU/Memory pairings and
   multi-zone scheduling), read-only `PreflightCapacity`, dynamic pay-as-you-go
   `CLOUD_BSSD` with immediate deletion (no 7-day recycle bin), `StopResources`
   (Pod termination with confirmed `pod_absent` readback retaining PVC),
   `StartResources` (volume reattach and Pod start), `ArchiveResources`
   (ephemeral `tar.zst` Job into the single private COS bucket under the
   Workspace prefix -> SHA-256 + `HEAD` readback **before** releasing
   `CLOUD_BSSD`), `RestoreResources` (verified decompress and Pod start),
   `ReleaseResources` (release of the retained volume or of the expired archive
   object after a confirmed release readback, carrying its obligation), signed
   short-lived download URLs, adapt `services/internal/tkeapply/`
   (`BuildComponentDeployment`) from CVM `kubernetes.io/hostname` +
   prepaid-package tolerations to Super Node annotations/tolerations while
   preserving existing `Secret`/`ConfigMap`/`Env`/`ClusterIP Service` injection
   and Super Node `eNP` / Pod security-group isolation checks, plus
   `local-docker` `StopResources` / `StartResources` parity.
3. **Stage 6.3 — `Workspace`, `Gateway` & `Ledger` Lifecycle + Whole-Day Refund Settlement**:
   Implement `StopWorkspace` Saga (`Serve` drain -> `Fabric.StopResources`
   confirmed `pod_absent` -> exact integer micro-USD whole-day compute refund
   `usedDays = clamp(ceil((T_stop-S)/86400s), 1, N)` and
   `stopRefund = floor(P_compute * (N - usedDays) / N)` -> Gateway
   `stop_refund` -> Ledger receipt -> `stopped_hot` for 7 days), extend
   `ReviveWorkspace` to reattach the retained volume from `stopped_hot`, and
   add the retention sweep (`stopped_hot` past 7d -> `ArchiveResources` ->
   `archive_obligation` -> confirmed COS readback -> `ReleaseResources` ->
   Ledger archive receipt -> `archived_cold` for 90 days -> `purge_obligation`
   -> confirmed object absence -> Ledger purge receipt -> `purged`).
   Keep running Workspaces 7×24 always-on by default (no HTTP-idle auto-sleep).
4. **Stage 6.4 — Console UI 3-Tier Launch & Data-Safe Controls**: Simplify
   Launch to at most three all-in-one cards (`轻享版 2C4G`、`专业版 8C16G`、and
   profile-enabled `AI 科研版 GPU` with optional `7天 / 30天` ceiling selector),
   with zero manual disk-mounting UX; add the retention-terms acknowledgment to
   the stop confirmation, Workspace Detail lifecycle badges and
   actions (`关机省钱（保留数据）` showing the previewed compute-only refund,
   `一键开机`, `恢复并开机`, `下载数据备份`, the 7-day hot countdown and the
   90-day cold countdown), `ui-ssot-guard` glossary
   coverage, and Playwright E2E tests.
5. **Stage 6.5 — Protected TKE Serverless Qualification & Legacy Prepaid `tencent-tke` CVM Retirement**:
   Qualify AMD (`2C4G`/`8C16G`) and GPU (`T4`/`A10`) Super Node launch,
   stop-with-whole-day-compute-refund, hot restart on the same `CLOUD_BSSD`,
   verified COS cold archive + immediate `CLOUD_BSSD` release, archive
   download, restore-and-start, the 90-day purge with its Ledger receipt,
   `Secret`/`ConfigMap` `subPath`
   mount + `configuration-digest` rollout, TKE `eNP (eBPF Network Policies)` (or Pod
   security-group) isolation, and multi-zone capacity preflight refusal on
   `opl-instance-medopl`; migrate remaining active prepaid `tencent-tke`
   obligations and retire dedicated CVM NodePool & CBS recycle-bin code paths
   after zero-obligation census.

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
- **Active P2 Targets**: Future convergence with Stage 6 `{Stop,Start,Archive,Restore}Workspace`
  once `tencent-tke-serverless` lands. Note: Wave 2A implemented 10 Stage 4 RPCs,
  Wave 2B implemented all 18 D17 PlanChange RPCs, and Wave 5 implemented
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
