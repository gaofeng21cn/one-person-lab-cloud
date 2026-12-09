# OPL Cloud Architecture

Owner: `opl-cloud`
Purpose: `architecture_boundary`
State: `active_target_reference`

This document defines static responsibility boundaries, repository/instance
topology and domain ownership for OPL Cloud. Current implementation details
belong to [implementation-architecture.md](implementation-architecture.md);
durable safety and settlement formulas belong to [invariants.md](invariants.md);
evidence and open gaps belong to [status.md](status.md) and [roadmap.md](roadmap.md).

## OPL Family Position

The external product model is `OPL Base + OPL App + OPL Packages + OPL Cloud`:

| Layer / Repo | Canonical Responsibility |
| --- | --- |
| `one-person-lab` (OPL Framework) | Generic runtime, Package projection/discovery, Cordis Base/Host graph, Runway execution |
| `one-person-lab-app` | Desktop App product, client profiles, GUI/MCP ABI and app releases |
| `opl-studio` | Active DSH/Cordis desktop, WebUI and Docker Application Host |
| `opl-link` | Unified Web, iOS, and Android E2EE remote companion and relay/pairing transport |
| `one-person-lab-cloud` (`opl-cloud`) | Online Console/BFF, Cloud domain services, contracts and portable Cloud releases |
| `opl-instance-medopl` | Concrete production instance: domains, Tencent/TKE profile, Secrets, deploy/rollback and install receipts |
| External `Sub2API` | Spendable balance, API Keys, model routing and Token usage authority |

Framework's in-process `Console` contribution and Cloud's account/governance `OPL Console` remain distinct authorities. Switching the App shell or local host never turns Cloud services into desktop plugins.

## Family Capability Domains And Cloud Surfaces

| Domain | Cloud Surface & Owner | Outside Cloud |
| --- | --- | --- |
| `Console` | Console UI/BFF (`/api/v2/*`) | App local UI; Framework operator projections |
| `Workspace` | Workspace service (identity, membership, plans, Launch/Stop/Start/Archive/Delete/PlanChange Sagas) | Package bytes (`Capability`), Agent deployment (`Serve`) |
| `Capability` / `Build` / `Runtime Control` | Package & WebUI catalog, three-input OCI BuildKit jobs, approved Runtime catalog | Upstream OPL App/Framework runtime implementation |
| `Serve` | Unique per-Workspace current-application selection, deployment, readiness & access routing (`API / Embed / Hosted UI`) | Provider VM/disk CRUD (`Fabric`) |
| `Fabric` | Provider-neutral compute, storage, cold archive, attachment, Secret binding & adapters (`tencent-tke-serverless`, `local-docker`, transitional `tencent-tke`) + logical `Connect` | Application logic, spendable wallet |
| `Gateway / Wallet` | `Gateway Integration` (`tenant` + `gateway` mappings, `gateway.key_bindings`, read proxies) | `Sub2API` ledger & Key authority |
| `Ledger` | Append-only financial/deletion receipts, reconciliation & opaque provenance | Domain workflow orchestration |

## Repository And Instance Topology

```text
one-person-lab-cloud (module opl-cloud)
  -> portable Candidate / Release bundle + compose.cloud.yaml + owner containers
        | immutable product SHA + image digest + schema hashes
        v
opl-instance-medopl (Instance profile + protected workflows)
  -> resolves production Secrets, TKE profile, deploy/rollback & install receipts
```

### Target Directory And Service Map

| Path | Boundary | Owns |
| --- | --- | --- |
| `apps/console-ui/` | React / TypeScript SPA | Presentation & same-origin BFF/CP requests |
| `apps/console-bff/` | Go BFF in `opl-cloud` | Session security, CSRF, MCP `/api/v2/mcp`, owner DTO aggregation, Console SPA serving (embed-capable) & admin system update endpoints (`/api/v2/admin/system/*`) |
| `services/gateway-integration/` | Go service (`tenant` + `gateway` DBs) | CloudIdentity sessions/Tenants, external identity mappings, `key_bindings` |
| `services/capability/` | Go service (`capability` DB) | Publisher namespaces, Agent Package uploads/versions, approved WebUI catalog |
| `services/build/` | Go service (`build` DB) | Immutable BuildJobs & OCI artifacts (no Cloud/Sub2API DB access) |
| `services/runtime-control/` | Go service (`runtime_control` DB) | Approved Runtime Release catalog |
| `services/resource-catalog/` | Go service (`resource_catalog` DB) | Compute/storage/product offers & PlanChange policies |
| `services/workspace/` | Go service (`workspace` DB) | Workspace orders, entitlements, Sagas & target authorization |
| `services/serve/` | Go service (`serve` DB) | Per-Workspace deployment lifecycle, readiness & access bindings |
| `services/fabric/` | Go service (`fabric` DB) | Compute/storage/network/Secret operations & provider adapters |
| `services/ledger/` | Go service (`ledger` DB) | Financial/deletion receipts & reconciliation evidence |
| `services/internal/` | Shared policy-free internal Go libs | Narrow cross-owner utilities (two-caller minimum, e.g. `postgresmigrate`) |
| `packages/contracts/` | Single repo root `go.mod` + proto + JSON schemas | Cross-owner gRPC/protobuf (`proto/`, `go/`) and immutable byte contracts |

### Deployment Model & Unit Composition

- `OPL_DEPLOYMENT_MODE` (`platform_owned`, `managed_tke`, `customer_owned`) and `OPL_FABRIC_PROVIDER` (`local-docker`, `tencent-tke-serverless`, transitional `tencent-tke`) vary independently; hosted TKE instances converge on `managed_tke` + `tencent-tke-serverless` (TKE Super Node AMD/GPU Pods + pay-as-you-go `CLOUD_BSSD` + COS cold archive) while portable/self-hosted Linux hosts use `local-docker` + local project-quota storage (see [decisions.md](decisions.md#serverless-pure-container-workspace-model-and-zero-loss-settlement)). macOS does not support `local-docker` project quotas for production Workspace verification.
- Domain boundaries do not force separate deployment containers: Cloud ships a unified 3-container portable topology (`compose.cloud.yaml`: PostgreSQL + single-PID `cloud-backend` running all 11 domain modules in-process via `opl-cloud-composition` -> `opl-cloud` over `owneridentity.InProcTransport` and external mTLS/HTTP listeners against the image-baked `/app/contracts/opl-cloud-owner-topology.json` + same-origin proxy `cloud-local-v2`) while keeping BuildKit workers and running customer Workspace containers outside backend privileges. The runtime image (`debian:bookworm-slim`) contains no Node.js runtime or `node_modules`.
- **Composed Unit Stability vs Hot-Path Optimization**: Because single-PID composition already eliminates multi-container overhead, physical topology consolidation (such as merging lightweight modules like `runtime-control`) waits until `services/control-plane` completes full retirement (`S10`) to avoid churning 20+ topology and distribution contracts prematurely; latency optimization focuses on concurrent BFF read fan-out with cloned `CallContext`s and removing duplicate authorization lookups inside `CloudIdentity`.

## Release, Self-Update And Instance Boundary

- **Forward Product Releases**: Merging into Cloud `main` (delivery paths), pushing a `v0.*` tag, or dispatching `release-opl-cloud-image.yml` builds multi-arch OCI images plus embedded-UI `opl-cloud` binary archives, runs Clean Host `local-v2` qualification on the exact digest, and publishes GitHub Release + GHCR `:v0.x.y` / `:latest` assets and provenance attestations before running public readback verification.
- **Dual-Mode Console Self-Update**: Platform administrators inspect release/update state and trigger upgrades or rollbacks from Console topbar (`AdminVersionBadge` -> `/api/v2/admin/system/*`). Single-host Docker installations run `in_place` atomic binary swap on a persistent volume (`/var/lib/opl/bin/opl-cloud`) with `os.Exit(0)` container restart; managed TKE Instances run either `github_workflow` dispatch (targeting Instance `install-upgrade.yml` via optional scoped secret while preserving `automountServiceAccountToken: false`) or `readonly` CLI hints.
- **Instance Separation**: `opl-instance-medopl` supplies one canonical non-secret **Instance profile** and consumes immutable published `release_tag` manifests (or pre-release `candidate_receipt_b64` overrides), injecting Secrets/kubeconfig solely in protected Instance runners. Cloud never reads Instance Secrets, DSNs or raw cluster state.

## Workspace Application Boundary

### Provisioning And Application Combinations

Customer purchases decouple resource fulfillment from application delivery:

1. **Default OPL App (`opl_app(runtimeVersionId)`)**: Workspace provisions compute/storage (`Fabric`) and deploys the approved Runtime Release and built-in UI straight through `Serve`, generating no synthetic Package, BuildJob or CapabilityVersion.
2. **Custom Built Agent (`agent(capabilityVersionId)`)**: User selects uploaded `packageVersionId` + approved `runtimeVersionId` + independent approved `webuiVersionId`. **Build** freezes all three inputs (rejecting partial selections or raw Dockerfiles/arbitrary URLs) into one immutable OCI digest and `DeploymentDescriptor` before `Capability` registers `CapabilityVersion` and `Serve` deploys it.

### DDD Consistency & Ownership Rules

- **One Current Application**: A Workspace has 0 or 1 active application selection owned solely by `Serve` (`serve.agent_runtime_instances`). Replacing an Agent or Runtime updates the active Serve slot without repurchasing compute/storage unless resource expansion requires a `PlanChange`.
- **Isolated Origins & Persistence**: Each Workspace-application binding derives its own deterministic HTTPS origin (`*.<root>`) isolated from Cloud platform cookies/routes. Persistent application data attaches to Workspace volumes (`CLOUD_BSSD` on TKE Serverless or project-quota volume on `local-docker`) keyed by stable application identity rather than tags or attempts, preserving identity across `Running -> Stopped (Hot Retention) -> Archived (COS Cold Retention)` lifecycle transitions.
- **Model Config & Secret Lifecycle**: Public model updates reconcile allowed models through `Gateway Integration` (never rotating keys automatically), bind or replace runtime Secrets via `Fabric.BindSecret`/`RebindSecret` (at most one active binding per purpose), and advance Workspace revision only after `Serve` readback succeeds.

## Host, Client, And Cloud Authority Boundary

`one-person-lab-cloud` does not import Framework/App Hosts (`@deepseek-ai/cordis` / desktop GUI shells), and App/Studio never embeds Cloud database roles, Sub2API credentials, provider SDKs or Cloud billing/Saga writes. Cross-surface integration occurs only through published Cloud APIs/BFF `/api/v2/*`, `/api/v2/mcp` and `runtime/cloud-connect.md`.

## Capability Design Review

Before introducing a new service, contract or cross-owner integration, verify:
1. Exactly one canonical writer owns each stateful table/fact;
2. Cross-owner data flows use typed public protobuf/gRPC or authenticated HTTP readbacks (no cross-DB joins or sibling source imports);
3. Provider-specific SDKs (`tencentcloud-sdk-go`, `github.com/moby/*`) remain isolated inside `services/fabric/`; Kubernetes SSA client access stays isolated behind `services/internal/tkeapply` (`services/fabric/` and `services/serve/`), and BuildKit CLI invocation stays isolated inside `services/build/`;
4. Monetary, Secret, and irreversible deletion paths enforce idempotency keys, CAS revisions and readback-before-retry fences;
5. Proto contract additions/retirements distinguish active P2 roadmap RPCs from superseded RPCs (recorded in [decisions.md](decisions.md)) rather than leaving parallel implementations or unattributed dead contracts.
