# OPL Cloud Durable Invariants

This document contains durable integrity, authority, security and settlement rules
that must survive refactors. Exact HTTP/gRPC fields, DTO definitions and workflow
code belong to source, `packages/contracts/**` and [spec/README.md](spec/README.md).

## Authority

- **Single Writer per Fact**:
  - `CloudIdentity` owns sessions, Tenants, membership and accepted-operation grants.
  - `Workspace` owns Workspace business identity, entitlements, plans, Launch/Stop/Revive/Archive/Purge/Delete/PlanChange Sagas and target authorization.
  - `Resource Catalog` owns compute/storage/product plans and pricing/plan-change policies.
  - `Capability` owns uploaded Package bytes, Package/WebUI catalog metadata and immutable reference claims.
  - `Build` owns three-input BuildJobs, input snapshots and immutable Agent OCI outputs.
  - `Runtime Control` owns approved Runtime Releases; `Serve` owns per-Workspace application delivery, current deployment selection, readiness evidence and API/Embed/Hosted UI access bindings.
  - `Fabric` owns provider-neutral compute, storage, cold archive, attachment, Secret bindings, provider execution and authoritative resource readback.
  - `Gateway Integration` owns Cloud↔Sub2API and Cloud↔OCI-Destination mappings plus `gateway.key_bindings` scope coordination; external `Sub2API` owns effective balance, API Keys, routing and Token usage.
  - `Ledger` owns append-only financial/deletion receipts, reconciliation evidence and caller-owned opaque provenance.
  - `Console BFF` composes owner readbacks without business persistence; it is the only published browser surface, and no owner writes a business fact behind it.
  - `opl-instance-medopl` owns domains, provider profile, production Secrets, deployment, rollback and installation receipts; Cloud keeps customer-business evidence custody and receipt validators.

## Physical Ownership

- Services under the single root `go.mod` (`module opl-cloud`) maintain strict runtime, store and PostgreSQL database-role isolation per owner schema (CloudIdentity and Gateway Integration share one deployment unit while retaining separate Tenant and Gateway databases).
- Cross-owner communication uses typed gRPC/protobuf or authenticated owner HTTP (`Console` → same-origin BFF `/api/v2/*`); an unavailable owner fails explicitly (`unavailable`) and never falls back to another writer or guessed zero values.
- Shared infrastructure in `services/internal/` remains policy-free and serves at least two real consumers.

## Identity And Secrets

- Protected reads and mutations verify the live authenticated session, subject mapping and tenant/role authorization; operator visibility never grants customer data ownership.
- Raw passwords, API Keys, tokens, provider Secrets and private downstream bodies never enter URLs, logs, browser storage, OCI images or Ledger payloads. Secret reveal uses a transient, non-stored, owner-authorized path.
- `gateway.key_bindings` stores only opaque binding IDs referenced by Workspace model configs; ordinary model updates reconcile approved model scopes on the existing key binding through `Serve` and `Fabric.RebindSecret` (at most one active Secret binding per runtime purpose).
- Privacy redaction on a receipt may hide fields from a reader but never bypasses or widens the underlying record's authorization fence.

## Money

- Customer prices, wallet debits and refunds use exact `int64` / bigint USD micros serialized as decimal strings at JSON boundaries; floating-point arithmetic is forbidden. Provider cost is reconciliation evidence, not a customer price formula.
- Sub2API rejects insufficient balance atomically (no debit clamping). Every financial write binds a stable `Idempotency-Key` and canonical request digest; unknown outcomes never trigger automatic duplicate debits or speculative refunds without prior owner readback.
- Business refunds belong to confirmed original charges under atomic reservation guards so cumulative completed plus pending refunds never exceed the original charge. Workspace deletion and customer refund are separate steps: automatic refund requires verified resource absence plus Ledger deletion receipt.
- Receipt persistence failure retries only the receipt, never repeating a confirmed debit, refund or provider mutation.

## Plan Change And Settlement (D17)

- **Upgrade (`upgrade_immediate`)**: Takes effect immediately upon confirmed resource/runtime execution and health readback while **preserving `currentPeriodStart` and `paidThrough`** (`E`). Billing does not reset a new month.
  - Using accepted prior monthly total `P_old`, target monthly total `P_new` (`USDMicros`), period timestamps `S < E`, and quote time `T` (`S <= T < E`), where `D = E - S > 0`, `R = E - T`:
    `upgradeCharge = ceil(max(P_new - P_old, 0) * R / D)`
  - Round up to 1 micro-USD **once** at the final step using arbitrary-precision integer math (no per-component ceil summing, no fixed 720-hour shortcut). If `P_new <= P_old`, charge is `0`.
  - Supplemental charges carry exact coverage `quote_at_ms..period_end_ms`; if an upgraded Workspace is later deleted before `E`, refundable remaining supplement rounds **down**:
    `unusedSupplement = floor(confirmedSupplement * max(E - deleteConfirmedAt, 0) / (E - quoteT))`
- **Downgrade (`downgrade_next_period`)**: Preserves current plan, paid fee and running resources until `E`; queues one `scheduled` change effective at `E` billed at the accepted target plan price. Prepaid storage shrinking is forbidden where the provider (`tencent-tke` CBS) does not support disk shrink, and mixed up/down transitions must be split into explicit directional requests.
- **Mutual Exclusion & Failure**: At most one active/scheduled PlanChange exists per Workspace. Payment or resource `unknown` freezes state until owner readback; unrecoverable partial infrastructure changes (e.g., expanded disk) preserve actual Fabric state and fail closed without charging unfulfilled target plans.

## Serverless Prepayment And Data Custody

- **Ceiling Prepayment & Whole-Day Stop Settlement**: Let the accepted upfront deposit be `P_ceiling = P_compute + P_storage` (`USDMicros`) for a period of `N` whole days (`N = 30` standard; optional `N = 7` for GPU tiers). `P_compute` covers 100% 7×24 compute (including mandatory GPU-paired CPU/memory). `P_storage` covers the bundled `CLOUD_BSSD` while running, its 7-day hot retention and its 90-day COS archive. Upon confirmed `StopWorkspace` Pod termination at `T_stop` after period start `S` (`S <= T_stop < E`):
  - `usedDays = clamp(ceil((T_stop - S) / 86400s), 1, N)`
  - `unusedDays = N - usedDays`
  - `stopRefund = floor(P_compute * unusedDays / N)` (single final floor division in arbitrary-precision integer micro-USD).
  - `P_storage` is **never** refunded: the customer covers the 7-day hot-retained `CLOUD_BSSD` disk and the 90-day COS archive through it, so a stopped Workspace is not free and the platform never subsidizes retained storage.
  - `stopRefund` is dispatched **only after** Fabric readback confirms `pod_absent`, shares the original charge's cumulative refund cap (`completed + pending <= originalCharge`), and persists a Ledger receipt.
- **Long-Running Agent Protection**: Running Workspaces never auto-stop on HTTP idle. Any future opt-in idle-stop automation requires fresh authoritative Runtime readback confirming `active_agent_runs == 0`.
- **Archive-Before-Release And Purge-Order Data Custody Fence**: No destructive release of customer data happens without a durable obligation, a provider readback and a Ledger receipt, in that order. Releasing the underlying `CLOUD_BSSD` volume requires the archive job to write the `tar.zst` object into the single platform-managed private COS bucket (strict per-tenant prefix isolation, Private ACL, Standard storage class), record exact byte length and SHA-256 checksum, and confirm authoritative COS readback (`HEAD`/metadata + checksum match) first. Releasing the COS archive object requires the 90-day cold window to have elapsed. Each release persists its resource-specific `archive_obligation` / `purge_obligation` (naming the exact `volume_id` / `archive_ref` and its expiry deadline) **before** provider dispatch, confirms absence through provider readback, writes the immutable Ledger receipt, and only then lets the Workspace report `archived_cold` or `purged`. Unknown or failed outcomes retain the resource and enter retry/manual review; a release that cannot record its Ledger receipt does not complete.
- **Bounded Pay-As-You-Go Fences**: Pay-as-you-go `tencent-tke-serverless` Pods and `CLOUD_BSSD` disks are admitted only under Workspace-owned operations backed by accepted upfront ceiling prepayment (or explicitly authorized protected Instance qualification), enforced with per-Workspace resource limits, per-tenant concurrency quotas, multi-zone capacity preflight (especially for GPU tiers), and reconciliation sweeps that detect/halt orphaned Pods. Ordinary CI, Candidate builds, and read-only E2E remain strictly non-spending.

## Error & Recovery Handling

- Synchronous and asynchronous errors return structured machine codes (`Validation`, `Unauthenticated`, `Forbidden`, `VersionConflict`, `IdempotencyConflict`, `ExternalOutcomeUnknown`, etc.); clients branch on canonical error codes rather than parsing upstream strings.
- `awaiting_confirmation` / `unknown` means unverified outcome, never `failed` or resource absence. Response-lost retries reuse the exact `Idempotency-Key` and payload; polling honors `Retry-After` / `pollAfterSeconds` and stops on terminal states.

## Workspace Lifecycle & Application Delivery

- **Two Approved Combinations**: New deliveries select either **Default OPL App** (`opl_app(runtimeVersionId)`) or **Custom Built Agent** (`agent(capabilityVersionId)` requiring `packageVersionId` + `runtimeVersionId` + independent approved `webuiVersionId`). Half-selected Agent combinations are rejected. Legacy `resource_only` orders retain only existing obligations.
- **Immutable Artifacts & Bindings**: Executable images use exact `host/namespace/repository@digest`; tags (`latest`) are refused at deployment. Data bindings and deterministic isolated browser origins key on stable application/binding identity (never on mutable tags or individual attempts), and tenant data lives on explicit persistent storage rather than ephemeral layers.
- **Provider & Prepaid Destroy Fences**: Every external mutation persists an atomic epoch / one-send fence before dispatch. On the transitional `tencent-tke` adapter, TKE Machine detachment uses retain mode and prepaid CVM/CBS final release requires fresh absence plus explicit identity/ownership verification; on the converged `tencent-tke-serverless` adapter, `StopWorkspace` / deletion requires `pod_absent` readback before refund or disk mutation, the cold-archive handoff requires confirmed COS object readback and SHA-256 verification before `CLOUD_BSSD` release, and the 90-day purge requires confirmed object absence plus its Ledger receipt. Unknown RPC outcomes require owner readback (`destroy-status` / journal / audit) before any retry or reconciliation.
- **Data Custody Is Orthogonal To Entitlement**: `Workspace.status` (entitlement: `active` / `suspended` / `expired` / `deleting` / `deleted`) and the data-custody tier (`attached` / `hot_retained` / `archived_cold` / `purged`) are independent Workspace-owned facts. A suspended or expired entitlement coexists with retained data, and no consumer may derive one fact from the other.
- **One Operation, One Authority**: `StopWorkspace` authorizes compute termination and the compute settlement refund only; `ReviveWorkspace` requires its own confirmed charge; `ArchiveWorkspace` and `PurgeWorkspace` each require their own durable resource-specific obligation, and none of them is implied by a stop, an expiry or another operation's consent.
- **Expiry Enforcement**: Serving data planes enforce owner entitlement verdicts fail-closed; a running/ready container never overrides an expired or suspended Workspace verdict.

## Release & Environment Isolation

- Release qualification separates layers cleanly: `code-complete` (source/tests/gates pass) -> `pilot-ready` (approved Gateway/Runtime/provider/browser proof) -> `production-proven` (immutable revision deployed & read back on Instance).
- Production artifacts exclude test fixtures, seeds and mock hooks; production credentials stay inside bounded Instance/publish workflows and never enter Console, Build workers or ordinary logs.
