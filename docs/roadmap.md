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

### 1. Legacy Billing Exit (Cloud Console & Billing Cutover)
- Native operator wallet adjustments (`<WalletAdjustmentModal>` ->
  `POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments`), native tenant
  billing (`GET /api/v2/tenant/transactions{,/trend}`), and Launch step-1
  owner status + zero/low-balance guidance are implemented in Cloud Console.
- Collapse `/api/v2/legacy-billing/*` to a conditional archive shown only once
  `S4` exits Control Plane legacy billing bridges cleanly without losing real
  historical records.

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
- Retire the remaining 11 zero-replica split Deployments on Instance only after
  fresh readback confirms zero active traffic.

### 3. Retained Control Plane Retirement (`S4 -> S7` Repo vs `S8 -> S10` Instance-Gated)
Track retirement strictly through `tools/verify-no-control-plane.ts` in
`npm run verify:local` (currently at `S3`, with `S4..S10` gated in order):

- **Repo-Actionable Prep (`S4..S7`)**:
  - **S4 (`legacy-billing-bridges-absent`)**: `LedgerProductService.{ListReceipts, GetReceipt}` and Console BFF `/api/v2/admin/receipts*` are implemented; retiring Control Plane `/internal/cloud/legacy-billing/*` stays open pending Gateway/Tenant historical billing archive cutover.
  - **S5 (`operator-read-bridges-absent`)**: Dead `GET /internal/cloud/operator/accounts` is removed and Control Plane `consoleStatic` fails closed on `/internal/`; migrating the remaining operator read bridges (`overview`, `health`, `runtime-observations`, `reconciliation`, `workspace-launches/*/recovery`, `wallet-adjustments/*`), retiring the retained Control Plane `control_plane_accounts` writer (`PR-5`), and wiring Console Workspace counts plus `GET /api/v2/operations/tenant/{id}` operation readback stay open.
  - **S6 (`announcement-bridges-absent`)**: Publication, withdrawal, customer read, and read receipts are owned by CloudIdentity and the three `/internal/cloud/announcements*` bridges are retired; removing the legacy Control Plane announcement table/routes, unused BFF announcement client, and frontend unlock closes `S6`.
  - **S7 (`local-docker-gateway-not-control-plane`)**: `opl.fabric.local-docker.gateway=opl-cloud` labels/constants are updated across `compose.*` and `local_docker_*`; the gate flips once `S4..S6` close.
- **Instance-Gated Retirement (`S8 -> S10`, Do Not Delete Prematurely)**:
  - Keep `services/control-plane` (`workspace.launch.v2`, `workspace.application.deploy`, deletion/refund/renewal executors, `GET /api/operator/workspace-runtime-image-policy`, `POST /api/operator/accounts/{accountId}/disable` / `workspace-purchase-eligibility`, `/api/gateway/*` reads for non-browser consumers, and legacy `/api/*` Console calls in `workspaces-api.ts`) until an owner-scoped operation census on `opl-instance-medopl` confirms zero non-terminal v0.1.8 obligations (including unresolved `workspace.gateway_key.rotate` parents and pending refunds/renewals) and zero non-browser callers, plus clean `local-v2` and TKE rollout of single-binary `opl-cloud-composition`.
  - Close the historical OCI destination handover gate (`tenant.tenant_repository_bindings` -> `gateway.identity_mappings`) in acceptance with `unattributable=0`, `conflicting=0`, `failed=0`, and `released_unheld=0` (keeping the frozen table read-only for provenance).
  - Extend PostgreSQL role-isolation checks to cover all 11 extracted services and `Console BFF` once remaining legacy bridges retire.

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
  11-module `opl-cloud-composition` boundary stable until Control Plane
  completes `S10`, avoiding premature churn across 20+ topology/distribution
  contracts and instance PKI/DB bindings.

## P2: Lifecycle Completeness & Contract Hygiene

### 1. Renewal Scheduler Closure, Revival & Cloud Workspace Detail Parity
- **Scheduled Auto-Renewal Loop & Post-Expiry Revival**: Cloud owners, BFF, and
  Console UI cover Tenant-to-Workspace suspend/resume coordination
  (`TenantWorkspaceCoordination`, `GetTenantLifecycleOperation`,
  `FabricCoordination.{SuspendResources,ResumeResources}`, `tenant_suspended`
  fence), manual renewal & failure bounded refund (`REFUNDRENEWALFAILURE`),
  D17 scheduled next-period downgrade execution, and the Console UI
  `WorkspaceSubscriptionPanel` auto-renewal mode toggle
  (`PUT /api/v2/workspaces/{workspaceId}/subscription/renewal`). Remaining gaps:
  background scheduled auto-renewal execution loop for non-downgrade
  subscriptions, plus explicit post-expiry Workspace revival (a stopped
  Workspace currently has no renewal path back without separate authorization).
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
- **Active P2 Targets**: Remaining Workspace auto-renewal scheduler and
  post-expiry revival paths (`ReviveWorkspace`). Note: Wave 2A implemented 10
  Stage 4 RPCs (`LedgerProductService.{ListReceipts,GetReceipt}`,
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
  connectors (`OPL Connect`) and additional GPU/SSH/HPC compute adapters beyond
  `local-docker` and `tencent-tke`.
- **Local-to-Cloud Project Sync & Research Lineage**: Bidirectional local
  `OPL App` <-> `Workspace` project/artifact sync and domain research-lineage
  receipts in `OPL Ledger` (beyond current financial/lifecycle receipt custody).
- **Customer Self-Service Top-Up & Billing**: Self-service online payment
  channels beyond administrator wallet adjustments.
