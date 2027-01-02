# OPL Cloud Roadmap And Current Gaps

Owner: `opl-cloud`
Purpose: `open_outcomes_and_acceptance`
State: `active`

This page tracks **only open implementation gaps and unverified production
acceptance outcomes**, ordered by priority (`P0 -> P1 -> P2 -> Phased Extensions`).
Implemented capabilities belong to [status.md](status.md), durable rules to
[invariants.md](invariants.md), and architecture decisions to [decisions.md](decisions.md).
Completed items are removed from this file and preserved in Git history.

## P0: Live Instance Qualification & Retired Control-Plane Closeouts

### 1. Protected `tencent-tke-serverless` Qualification & Prepaid Node Retirement (Stage 6.5)
Cloud-side Serverless contracts, `tencent-tke-serverless` Fabric adapter, whole-day
`stop_refund` & COS cold-archive sagas, Console 3-tier UI, and qualification
harnesses (`tools/workspace-qualification-tencent-tke-serverless.ts`,
`tools/workspace-prepaid-retirement-census.ts`) are implemented (see [status.md](status.md)).
Remaining live Instance obligations on `opl-instance-medopl`:

- Execute the protected Silicon Valley AMD `Air` (`2C4G + 30G`) pilot receipt
  verifying multi-zone capacity preflight, Super Node launch, stop-with-whole-day-refund,
  `24h` hot restart, SHA-256/`HEAD`-verified COS cold archive + immediate `CLOUD_BSSD`
  release, archive download, restore-and-start, `Secret`/`ConfigMap` `subPath`
  rollout, and Pod security-group (`eNP`) network isolation. (Default census for
  non-medopl installations continues to require both `Air` and `Pro`.)
- Verify Super Node traffic-billed Direct EIP ingress isolation, registry/COS
  reachability, EIP reclamation, and digest-addressed ephemeral BuildKit cleanup
  readback on target TKE installations.
- Confirm zero remaining prepaid obligations via `workspace-prepaid-retirement-census.ts`
  before retiring legacy `tencent-tke` CVM NodePool and CBS recycle-bin paths.

### 2. Protected Same-Candidate Paid Customer Lifecycle Acceptance
Verify live end-to-end paid customer paths for the current Cloud Candidate on TKE:

- Default OPL App launch (`create -> quote -> debit -> Fabric provision -> Serve delivery -> readiness -> access -> deletion -> refund/reconcile -> Ledger receipt`) and custom Agent Package build-to-serve E2E.
- Live paid qualification of manual pre-expiry renewal, background `sweepAutoRenewals`,
  post-expiry `ReviveWorkspace`, and D17 `PlanChange` v2 (immediate upgrade
  supplement debit, next-period scheduled downgrade, cancellation CAS, and
  unused-supplement deletion refund).
- Unattended customer deletion reaching confirmed CBS final release, compute
  absence, and settlement without manual recycle-bin intervention, plus J0 READY
  profile-digest-bound installation summary receipts.

### 3. Remaining Post-Control-Plane Instance & Backend Obligations
`services/control-plane` is retired and all 10 PostgreSQL owner databases plus
stateless `apps/console-bff` role-isolation suites are live on `main`. Open
follow-up obligations:

- **Instance Probe & Topology Sync (`opl-instance-medopl`)**: Align remaining
  Instance auth/health probes, legacy read callers (`GET /api/management/state`,
  `GET /api/operator/application-deployments/{operationId}`,
  `GET /api/operator/workspace-runtime-image-policy`), and
  `tests/fixtures/opl-cloud-owner-topology.contract.json` onto `/api/v2/auth/*`
  and `/readyz`; land forward `release-opl-cloud-image.yml` + `release_tag`
  rollout and retire the legacy root `compose.yaml`.
- **Retained Backend Gaps**:
  1. Complete operator acceptance readback for historical OCI destination
     handover (`tenant.tenant_repository_bindings` -> `gateway.identity_mappings`).
  2. Implement a native owner executor for retained `workspace.application.deploy`
     child operations (currently lacking an active driver since Control Plane retirement).
  3. Restore read-only `NewKeyID -> OldKeyID` resolution decoding so historical
     rotated Workspaces can still close out cleanly on deletion.
  4. Populate `workspace_count` on `GET /api/v2/operator/accounts` and remove
     remaining dead `control_plane` / Ledger HMAC literals across test/qualification helpers.

## P1: Cross-Host Runtime Links, Client Alignment & Runtime Config Waves 2–3

1. **Generic Agent WebUI Cross-Host Console Links**: Wire the Workspace Runtime
   `/api/auth/user` endpoint to read Serve's injected `X-Opl-Console-Url` and
   `X-Opl-Console-Workspace-Id` headers so `webui/cloud-agent` renders Console
   and model-config links across isolated origins.
2. **Ecosystem Client Cutover**: Complete `opl-link` Gateway-token admission
   mapping (`403` -> `companion_access_denied`), `@opl/pack` Gateway-session
   source consumption in `one-person-lab`, `opl-studio` Software Center
   streamlining, and Stage 2 private COS presigned URLs for Software Center
   package downloads.
3. **Runtime Configuration Decoupling Waves 2–3** (Wave 1 `service_catalog`,
   `oidc_clients`, and PKCE DCR are landed; design in
   [runtime-configuration-and-decoupling.md](runtime-configuration-and-decoupling.md)):
   - **Wave 2 (`P1`)**: Move restricted package metadata (`tenant.software_packages`)
     and auto-segmentation thresholds (`tenant.instance_settings`) to runtime DB
     configuration, removing hardcoded domain/threshold constants.
   - **Wave 3 (`P2`)**: Drive `/console/overview` entitled companion app cards
     (`show_in_console`, `homepage_url`) and instance branding dynamically from
     runtime metadata.

4. **Companion Service Usage Telemetry Phase 2**: The Cloud intake and token
   rotation are implemented. Add downstream reporters for interactive sessions
   and background host uptime, then migrate companion services off their
   static allowlists. See the
   [telemetry and governance plan](service-usage-telemetry-and-governance.md#5-phase-2-downstream-duration-telemetry--static-allowlist-retirement).

## P2: Workspace UX Parity & Proto Contract Hygiene

1. **Cloud Workspace Detail Parity & Seamless Login Tickets**: Surface Workspace
   budget and managed-key status on `WorkspaceOwnerDetailPage` and introduce
   short-lived one-time Console-to-Runtime login tickets.
2. **Build Three-Input W01 & Studio Read-Only MCP Rollout**: Exercise production
   TKE builds with independent `packageVersionId` + `runtimeVersionId` +
   `webuiVersionId` claims (`build.artifact_confirmed.v1`), and roll out
   `/api/v2/mcp` + 1-hour session-bound helper credentials (`runtime/cloud-connect.md`)
   to installed OPL App / Studio Hosts.
3. **`internal.proto` Contract Cleanup**:
   - **Superseded RPCs Scheduled for Removal (6 RPCs)**:
     `GatewayProductService.{ListUsage,ListGatewayKeys,CreateGatewayKey,RevealGatewayKey,RevokeGatewayKey}`
     (superseded by `PersonalGatewayKey` APIs) and
     `TenantProductService.BindTenantWallet` (superseded by `GatewayCoordination.BindWallet`).
   - **Deferred Enhancements (11 RPCs)**: `WorkspaceAdmission.CheckAdmission`,
     `TenantProductService.{ListTenants,GetAdminTenant}`,
     `CapabilityProductService.{DeleteCapabilityVersion,PublishOfficialPackage}`,
     `WorkspaceProductService.{ListAdminOperations,ReconcileOperation,AdoptWorkspace}`,
     `LedgerProductService.ListQualifications`,
     `CapabilityCoordination.ResolvePublisherContract`, and
     `FabricCoordination.AdmitResources`.

## Phased Product Extensions (Beyond Core Convergence)

- **External OPL Serve Publishing Surfaces**: Consumer API keys/quotas/rate
  limiting, short-lived `Embed` widgets, and branded `Hosted UI` templates.
- **OPL Serve Modular Single-Service Docker (Phase C.1 / C.2)**:
  - **Phase C.1 Landed (`PR #1493` `9d3858a8`, `PR #1494` `43da1345`, `PR #1497` `013e1bdd`)**:
    `docs/spec/service-stack-profile.v1.schema.json`, shared
    `services/internal/stackprofile`, `internal.proto` optional
    `service_stack_profile` fields, `capability/catalog` & `build` 3+1 wiring,
    `serve/internal/delivery/access.go` `HMACOwnerAdminVerifier` boundary,
    `tkeapply/runtime.go` `EnsureServePersistenceMount`, `runtime/serve-stack/`,
    and `webui/cloud-agent/` 4+1 templates + `/_owner_admin` view.
  - **Phase C.2 Code Landed (Live TKE Cluster Qualification Open)**:
    `services/internal/tkeapply/opensandbox_pod.go`,
    `services/fabric/internal/fabric/opensandbox_fabric.go` (same-namespace
    `eklet` Pod/NetworkPolicy, idle TTL & orphan sweep, idempotent metering),
    `services/ledger/internal/ledger/opensandbox_receipt.go`,
    `runtime/serve-stack/serve_stack/lifecycle.py` (`TRUNCATE` WAL checkpoint &
    restore verifier), `apps/console-bff/internal/httpapi/serve_stack_wizard.go`
    (delegating validation/digest to `packages/contracts/go/stackprofile`,
    re-exported by `services/internal/stackprofile`, and
    issuing `/_owner_admin?owner_admin_ticket=...` compatible with
    `HMACOwnerAdminVerifier`), and `apps/console-ui` 4-step
    `ServeStackWizardPanel` (unit + headless Playwright verified). Live
    protected `tencent-tke-serverless` OpenSandbox + COS archive/restore E2E
    remains open pending cluster credentials. See
    [serve-modular-service-docker-ssot.md](product/serve-modular-service-docker-ssot.md).
- **OPL Fabric Connect & Compute Expansion**: External data/device connectors
  (`OPL Connect`) and additional SSH/HPC or non-Tencent compute adapters.
- **Local-to-Cloud Project Sync & Research Lineage**: Bidirectional `OPL App` <->
  `Workspace` artifact sync and domain research-lineage receipts in `OPL Ledger`.
- **Customer Self-Service Top-Up**: Online self-service payment channels beyond
  administrator wallet adjustments.
