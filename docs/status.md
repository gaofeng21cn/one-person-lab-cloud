# OPL Cloud Current Status

Owner: `opl-cloud`
Purpose: `replaceable_current_evidence_snapshot`
State: `current_snapshot`

This page records the current verified implementation state of `one-person-lab-cloud`
from a present-state vantage. Target ownership belongs to [architecture.md](architecture.md),
durable invariants to [invariants.md](invariants.md), architectural rationale to
[decisions.md](decisions.md), and remaining open acceptance items to [roadmap.md](roadmap.md).
Git history preserves chronological migration logs.

## 1. Runtime Composition & Database Isolation Baseline

- **Single-Module, Single-Binary Backend (`module opl-cloud`)**: All Go domain
  owners and the Console BFF compile from the single root `go.mod` using typed
  `database/sql` PostgreSQL stores and `services/internal/postgresmigrate`.
  `Dockerfile` builds **4** stamped Go binaries (`cmd/opl-cloud` plus CLI helpers
  `opl-tencent-provisioner`, `opl-node-image-retire`, and `opl-owner-probe`) and
  **11** BusyBox-style symlinks (`opl-cloud-composition` and all 10 `opl-<service>`
  binaries) onto a Node-free `debian:bookworm-slim` image with embedded Console
  UI assets (`-tags embed_console_ui`) and `/app/contracts/opl-cloud-owner-topology.json`.
- **Portable 3-Container Topology**: `deploy/portable/compose.cloud.yaml` runs
  `postgres` + single-PID `cloud-backend` (hosting all 10 owners in-process via
  `opl-cloud-composition` over `owneridentity.InProcTransport` while preserving
  external TCP+mTLS/HTTP readiness listeners) + `cloud-local-v2`. Clean-host
  `local-v2` qualification executes directly inside forward automated
  `release-opl-cloud-image.yml`, paired with persistent `/var/lib/opl/bin` boot
  (`opl-cloud-entrypoint.sh`) and `/api/v2/admin/system/*` self-update/rollback
  routes.
- **All-10-Owner PostgreSQL Role Isolation & Stateless BFF**: Every owner database
  declared in `deploy/portable/owner-databases.sh` (`build`, `capability`, `fabric`,
  `gateway`, `ledger`, `resource_catalog`, `runtime_control`, `serve`, `tenant`,
  `workspace`) passes per-owner PostgreSQL 16 `TestOwnerDatabaseIsolation` and
  cross-database privilege denial (`TestAllOwnersCrossDatabaseIsolation`).
  `tests/contracts/module-physical-boundaries.test.ts` enforces strict package/SDK
  boundaries across `services/*`, `cmd/opl-cloud`, and `apps/console-bff` (verified
  strictly stateless with zero SQL/`pgx`/`ownerstore` or `DATABASE_URL` dependencies).
  Legacy `services/control-plane` is retired and guarded by `tools/verify-no-control-plane.ts`.
- **On-Demand Static & Route Audits**: `npm run audit:go:deadcode` checks
  unreachable owner functions against `tools/go/deadcode/allowlist.txt`, and
  `npm run test:audit:routes` verifies Console BFF route parity against clients
  and the topology contract.

## 2. Ten-Owner Capability Matrix

| Owner | Database / Role | Current Implemented Scope |
| :--- | :--- | :--- |
| **CloudIdentity (`tenant`)** | `tenant` (`opl_tenant`) | Gateway-first operator account directory & idempotent `POST /api/v2/operator/accounts` provisioning; tenant suspend/reenable coordination (`SuspendTenant` / `ReenableTenant` + `GetTenantLifecycleOperation`); `workspace_purchase_eligibility`; bounded operation grants (launch, manual/auto-renewal `RENEWWORKSPACE`, `REVIVEWORKSPACE`, D17 `PlanChange` grants, serverless `ARCHIVEWORKSPACE` / `stop_refund` caps); platform announcements & per-actor read receipts; fail-closed `link_relay_entitlements`, `package_entitlements`, and `ListCallerServiceEntitlements`; zero-restart runtime `service_catalog` & `oidc_clients` CRUD + host-allowlisted PKCE `S256` RFC 7591 `POST /oauth2/register`. |
| **Gateway (`gateway`)** | `gateway` | Authoritative OCI destination mapping (`gateway.identity_mappings`, with one-way idempotent startup handover from frozen `tenant.tenant_repository_bindings` and residual startup gate); personal Gateway key management (`PersonalGatewayKey` create/edit/revoke/reveal) & customer balance/endpoint reads; idempotent admin wallet adjustments (`POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments`, `GET /api/v2/admin/recharge-records`); native tenant transactions (`GET /api/v2/tenant/transactions{,/trend}`); bounded refunds (`confirmed_deletion_receipt_id` XOR `confirmed_renewal_rejection_reference`, D17 supplement compensation/deletion refunds, and serverless `stop_refund`). |
| **ResourceCatalog (`resource_catalog`)** | `resource_catalog` | Standard launch quotes; manual/auto renewal pricing (preserving deprecated plans for active subscribers while refusing revoked plans); `purpose=revive` post-expiry quotes; D17 `RESIZE` proration quotes (UTC millisecond micro-USD ceil proration with frozen execution-plan digests); and 3-tier Serverless bundled daily-ceiling catalog (`air-2c4g-30g` `$2/day`, `pro-8c16g-100g` `$6/day`, profile-gated `ultra-gpu-100g` `$40/day` across `7d`/`30d` `SERVERLESS_CEILING` periods). |
| **Workspace (`workspace`)** | `workspace` | Native purchase acceptance & launch recovery; manual renewal with `ErrRenewalRejected` bounded refund; optimistic-locked `UpdateRenewalSettings` + `24h`-lead `sweepAutoRenewals`; post-expiry `ReviveWorkspace`; two-way `tenant_suspended` fence; D17 `PlanChange` v2 (`ResizeWorkspace`, immediate upgrade supplement debit/rollback, next-period scheduled downgrade sweeper, `schedule_version` cancellation CAS); and Serverless pure-container lifecycle (`{Stop,Start,Archive,Restore}Workspace` + `GetArchiveDownloadLink`, exact whole-day `stop_refund`, `24h` `stopped_hot` -> verified COS `archived_cold` sweep, and `90d` `needs_attention` closeout fence). |
| **Fabric (`fabric`)** | `fabric` | Provider account resolution (`bindings` + `defaultAccountId`); in-place prepaid renewal, `SuspendResources`/`ResumeResources`, and D17 `ResizeResources`; `local-docker`, `tencent-tke` (verified paid deletion & CBS release recovery), and `tencent-tke-serverless` (`eklet` Super Node AMD/GPU scheduling, read-only multi-zone `PreflightCapacity`, pay-as-you-go `CLOUD_BSSD` immediate deletion, `StopResources` `pod_absent` readback, SHA-256/`HEAD`-verified COS `tar.zst` `ArchiveResources`/`RestoreResources`, presigned archive URLs, optional traffic-billed Super Node EIP projection, and unit-tested same-namespace `OpenSandboxFabricManager` sidecar lifecycle / idle & orphan sweep in `opensandbox_fabric.go`). Live TKE OpenSandbox cluster testing remains open pending credentials. |
| **Serve (`serve`)** | `serve` | Fail-closed data-plane entitlement gate (`403` on `closed`, `503` on `unverified`/unwired); reversible route fencing (`DrainDelivery`/`RestoreDelivery`) for serverless/plan transitions; `HMACOwnerAdminVerifier` `/_owner_admin` single-use ticket boundary (`PR #1497`); and authoritative `X-Opl-Console-Url` + `X-Opl-Console-Workspace-Id` headers on forwarded Workspace requests. |
| **Capability & Build (`capability`, `build`)** | `capability`, `build` | Capability upload/versioning, Stage 1 SHA-256-verified GHCR-to-PVC Software Center package streaming (`POST /api/v2/software/packages/{packageId}/download`), structured publisher build logs (`GET /api/v2/builds/{buildId}/logs`), static or ephemeral Super Node BuildKit execution, and wired Phase C.1 `ServiceStackProfile` v1 (`services/internal/stackprofile`, `internal.proto`, `capability/catalog`, and `build/runner.go` `BuildInputDigestWithProfile` / `FixedDockerfileWithProfile` with 3-input backward compatibility, `PR #1497`). |
| **Ledger (`ledger`)** | `ledger` (`opl_ledger`) | Verified financial and lifecycle receipt custody (re-reading owner-confirmed operations before persistence), native admin receipt queries (`GET /api/v2/admin/receipts{,/{receiptId}}`), D17 plan-change evidence, `workspace.stop_refund.v1` / `workspace.archive_confirmed.v1` receipts, and idempotent `workspace.opensandbox_usage.v1` metering receipts (`opensandbox_receipt.go`). |
| **RuntimeControl (`runtime_control`)** | `runtime_control` | Runtime version catalog and in-process composition health/readiness coordination. |

## 3. Console UI, BFF & Generic Agent WebUI Surfaces

- **Console UI & Stateless BFF (`apps/console-ui`, `apps/console-bff`)**:
  - Unified `/api/v2/*` Console surface with 3-phase concurrent `deliveryView` DAG fan-out (`apps/console-bff/internal/httpapi/delivery.go`), session/CSRF/same-origin/`Idempotency-Key` enforcement, and read-only Agent MCP (`/api/v2/mcp`).
  - Customer & Operator views cover 3-tier Serverless launch (`Air 轻享版` / `Pro 专业版` / `Ultra 智算版`, `7天 / 30天封顶`), `WorkspaceServerlessLifecyclePanel` (`关机省钱` whole-day refund preview, hot restart, cold restore, archive download), `WorkspaceSubscriptionPanel` (auto-renewal & `续费并恢复运行`), `WorkspacePlanChangeModal`, `<WalletAdjustmentModal>`, `/admin/services` runtime catalog & OIDC client management, and `DesktopCapabilitiesPage` (with non-whitelisted navigation de-emphasis), guarded by `tests/ui/ui-ssot-guard.test.ts` and Playwright suites (`test:browser:workspace-lifecycle`).
  - Companion service onboarding defaults to `allowlist_only` with an optional
    administrator self-grant. The service directory shows adoption and usage
    details, and Account Inspector shows per-service activity over 30 days.
    CloudIdentity aggregates successful grants, OIDC logins, and refreshes by
    service and actor on the `Asia/Shanghai` calendar.
  - Phase 2 adds per-service telemetry token issuance and rotation in the
    operator Console. CloudIdentity accepts authenticated usage batches
    idempotently and aggregates interactive client time and background host
    uptime separately. Downstream reporter rollout remains tracked in the
    [roadmap](roadmap.md#p1-cross-host-runtime-links-client-alignment--runtime-config-waves-23).
- **Generic Agent WebUI (`webui/cloud-agent`) & `runtime/serve-stack` Blocks**: `webui/cloud-agent` provides the Simplified Chinese customer interface aligned with OPL Cloud visual tokens (`tokens.css`), reduced-motion accessibility, expired-session/missing-model guidance, IME composition protection, DOM-safe Markdown rendering, explicit `consoleUrl` link gating, and Phase C.1 `4+1` templates + 4 auth gates + `/_owner_admin` view (`PR #1497`). `runtime/serve-stack/` adds Python 3.12 building blocks (`auth_kit.py`, `code_exec.py`, `medical_review.py`, `templates/`, and `lifecycle.py` `TRUNCATE` WAL checkpoint & restore verification). Console adds the 4-step `ServeStackWizardPanel` and BFF `/serve-stack/{validate,owner-admin-sso}` endpoints backed by `packages/contracts/go/stackprofile` and `owner_admin_ticket` (unit + headless Playwright verified). Live TKE cluster qualification remains open in [roadmap.md](roadmap.md).

## 4. Verification Scope & Open Qualification Boundaries

- **Verified in Repository CI / Local Suites**: Go `-race` suites (including `services/internal/stackprofile`, `opensandbox_pod_test.go`, `opensandbox_fabric_test.go`, `opensandbox_receipt_test.go`, and `serve_stack_wizard_test.go`), `runtime/serve-stack/tests` Python unit suites (including `test_lifecycle.py`), disposable PostgreSQL 16 owner migrations, coordination & 10-owner role-isolation suites, `verify:generated-contracts`, `verify:openapi`, `validate:product-boundary`, Console UI `typecheck`/`lint`/`vite build`, `test:source`, `test:ownership`, and Playwright browser suites (including `serve-stack-wizard-browser.test.ts`).
- **Open Live Qualification & Retained Gaps**: Live `opl-instance-medopl` `tencent-tke-serverless` paid lifecycle qualification (Stage 6.5), Same-Candidate paid launch/D17/auto-renewal/revival TKE acceptance, Super Node Direct EIP & ephemeral BuildKit qualification, Runtime `/api/auth/user` cross-host Console link wiring, live protected TKE cluster OpenSandbox + COS archive/restore E2E (pending cluster credentials), retained `workspace.application.deploy` execution driver, and historical rotated-Workspace key decoding (`NewKeyID -> OldKeyID`). All open items are tracked in [roadmap.md](roadmap.md).
