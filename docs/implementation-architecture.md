# OPL Cloud Implementation Architecture

This reference owns Cloud's current source topology, request routing, module
ownership and database persistence layout. Product targets belong to
[architecture.md](architecture.md); durable safety and settlement rules belong to
[invariants.md](invariants.md); observed evidence belongs to [status.md](status.md).

## Request Path

```text
Browser Console (apps/console-ui)
  -> Console SPA static assets (/):
       Served by Console BFF (apps/console-bff) from OPL_CONSOLE_DIST_DIR (/app/dist)
  -> CloudIdentity paths (/api/v2/*):
       Console BFF (apps/console-bff)
       -> CloudIdentity session & audience authorization (services/gateway-integration)
       -> typed gRPC owners:
            Capability / Build / Runtime Control / Resource Catalog / Workspace / Serve / Gateway Integration
       -> Fabric (provider resources) & Ledger (receipts/provenance)
```

The retired Control Plane published the legacy `/api/*` surface and the
`/internal/cloud/*` bridges. Both are gone, so no current owner serves a legacy
path and the Console BFF's `/api/v2/*` routes are the only published browser
surface.

Idempotency keys and operation IDs are opaque caller tokens validated for
format; session/tenant authorization, CSRF/origin validation, owner subject
matching and redacted projections enforce security independently.

### Agent Reads And Quote Review

`apps/console-bff` exposes read-only MCP tools at `/api/v2/mcp` (`cloud_list_compute_plans`,
`cloud_list_storage_plans`, `cloud_list_workspaces`, `cloud_get_quote`,
`cloud_get_workspace`, `cloud_get_workspace_operation`). Exact quote reads return
a same-origin `reviewPath`; stale revisions fail with `stale_revision`. External
Agents obtain short-lived (max 1 hour), session-bound connection credentials via
`/api/v2/agent/connections` and [Cloud Connect](runtime/cloud-connect.md) without
translating cookies or minting renewable PATs.

## Console Source Truth

`apps/console-ui` runs one track: the published image builds and labels the
`cloud` identity (`opl.cloud.console-identity`) and the bundle reads no identity
argument, because there is nothing left for it to select. A response commits
only when its `source` tag matches the active caller
(`gateway`, `ledger`, `workspace`, `tenant`, `console-bff`). There is no
cross-identity silent fallback. The Control Plane that served the legacy
identity's `/api/*` routes is retired, so no current owner serves that identity:
the published identity reaches the owners only through the Console BFF's
`/api/v2/*` routes.

The personal Gateway Key management actions are the customer's in every baked
identity: the Gateway owner decides whether a Key may be managed (the Workspace's
own managed Key is neither manageable nor revocable), and the Console offers
create, edit, revoke and reveal against the owner — the cloud identity through
the Console BFF, over the owner's typed client.

### Console Browser Lifecycle

See [Console Browser Lifecycle](implementation/console.md) for route/hook
composition (`use-console-controller.ts`), identity-tagged query isolation,
transitional customer read fences and ephemeral Secret handling.

## Physical Module And Dependency Map

`one-person-lab-cloud` builds and versions all Go services under **one root Go
module** (`go.mod`, `module opl-cloud`) and compiles all 10 declared modules
(`services/<domain>/module`, `apps/console-bff/module`) into one unified
multi-call binary (`/usr/local/bin/opl-cloud` built from `cmd/opl-cloud/`, with
BusyBox-style symlinks for `opl-cloud-composition` and every `opl-<service>`).
Domain isolation is enforced by package boundaries, independent PostgreSQL
databases/roles and boundary tests
(`tests/contracts/module-physical-boundaries.test.ts`), not separate `go.mod`
files or per-service repositories.

| Owner / Module | Path | Persistence / Store | Transport & Allowed Dependencies |
| --- | --- | --- | --- |
| Console UI | `apps/console-ui/` | None (browser SPA) | Same-origin BFF `/api/v2/*` adapters only |
| Console BFF | `apps/console-bff/` | None (stateless HTTP/MCP proxy + Console SPA static host) | CloudIdentity + generated gRPC owner clients |
| CloudIdentity & Gateway Integration | `services/gateway-integration/` | `opl_tenant` & `opl_gateway` (two distinct DBs) | gRPC/protobuf, external Sub2API HTTP APIs, OCI registry identity |
| Capability | `services/capability/` | `opl_capability` | gRPC/protobuf + storage provider (`filesystem` / presigned COS) |
| Build | `services/build/` | `opl_build` | gRPC/protobuf + BuildKit worker + OCI Registry exporter |
| Runtime Control | `services/runtime-control/` | `opl_runtime_control` | gRPC/protobuf + publisher contract admission |
| Resource Catalog | `services/resource-catalog/` | `opl_resource_catalog` | gRPC/protobuf + plan/offer/pricing catalog |
| Workspace | `services/workspace/` | `opl_workspace` | gRPC/protobuf + Fabric/Ledger/Gateway/Serve coordination |
| Serve | `services/serve/` | `opl_serve` | gRPC/protobuf + Fabric/Gateway/first-delivery Runtime adapters |
| Fabric | `services/fabric/` | `opl_fabric` | gRPC + HTTP (`destroy-status` / `reconcile-prepaid-detach`), provider SDKs (`tencentcloud-sdk-go`, Docker) |
| Ledger | `services/ledger/` | `opl_ledger` | gRPC event listener (`ownerservice`) + HTTP receipt APIs |
| Shared Internal Infra | `services/internal/` | None | Policy-free shared runtime libs (`postgresmigrate`, `ownerservice`, etc.) with >=2 callers |
| Shared Contracts | `packages/contracts/` | None | `proto/`, generated Go under `packages/contracts/go/` (same root `go.mod`), immutable JSON schemas |

### Persistence

All Go services use **`database/sql`** with explicit typed SQL stores and
advisory-locked migrations via `services/internal/postgresmigrate` (`ent` ORM is
retired). Each owner connects with its own PostgreSQL schema/writer credentials
defined in `deploy/portable/compose.cloud.yaml` and
`deploy/portable/opl-cloud-owner-topology.json`; cross-owner SQL joins or table
reads are forbidden.

## Deployment & Diagnostic Units

- **Single-Stage Build & Slim Runtime Image**: `Dockerfile` compiles **4** stamped Go binaries in a single shared `go-build` stage (`golang:1.27-bookworm`) — the unified multi-call `/usr/local/bin/opl-cloud` (`cmd/opl-cloud`) plus 3 standalone CLI helpers (`opl-tencent-provisioner`, `opl-node-image-retire`, `opl-owner-probe`) — alongside **11** BusyBox-style symlinks (`opl-cloud-composition` and all 10 `opl-<service>` names -> `opl-cloud`), running on `debian:bookworm-slim` without Node.js or `node_modules` and baking `/app/dist` and `/app/contracts/opl-cloud-owner-topology.json`.
- **Single-Binary In-Process Composed Backend**: `deploy/portable/compose.cloud.yaml` packages a 3-container host unit (`postgres`, single `cloud-backend` running `/usr/local/bin/opl-cloud-composition` -> `opl-cloud`, and same-origin `cloud-local-v2` reverse proxy). `composition.InProcStarter` launches all 10 declared modules in-process as goroutines inside **1 OS PID / 1 Go runtime** with contract-allowlisted `owneridentity.ModuleEnv`, routing intra-unit owner RPCs over zero-copy `owneridentity.InProcTransport` (preserving caller identity verification, bearer tokens, and `CloudIdentity` authorization) while keeping external TCP+mTLS/HTTP listeners for `opl-owner-probe`, reverse proxy, and Kubernetes readiness probes. Clean-host verification runs via `npm run verify:local-v2`.
- **Module Boundary Enforcement**: `tests/contracts/module-physical-boundaries.test.ts` enforces package and SDK isolation across the 10 service directories under `services/`, `apps/console-bff/`, and `services/internal/*`, restricts `cmd/opl-cloud` imports strictly to `packages/contracts/go`, `services/cloud-composition/composition`, and thin `<unit>/module` packages, and forbids direct `os.Getenv`/`os.LookupEnv` in domain `module/` runtime packages.
- **Instance Separation**: `opl-instance-medopl` owns TKE manifests, Secrets,
  domains and install/rollback receipts; protected Cloud diagnostic scripts live
  in `tools/` (`workspace-fabric-dispatch-error-readback.ts`,
  `workspace-compute-live-readback.ts`, `workspace-compute-destroy-journal.ts`,
  `workspace-compute-detach-reconciliation.ts`, `cloud-business-readback.ts`,
  `workspace-qualification-tencent-tke-serverless.ts`,
  `workspace-prepaid-retirement-census.ts`).
- **Serverless Substrate & Custody Flow (`tencent-tke-serverless`)**: Workspaces under
  `billing_mode = 'SERVERLESS_CEILING'` pair immutable Super Node placement (`fabric_target_id`,
  `region`, all-in-one bundled tiers) with pay-as-you-go `CLOUD_BSSD` (immediate release) and
  private tenant COS cold archives, while `PREPAID_MONTHLY` (`tencent-tke`) and `LOCAL_NO_CHARGE`
  (`local-docker`) paths remain intact until zero-obligation retirement. `Workspace` reads optional
  `OPL_WORKSPACE_SERVERLESS_INSTANCE_AUTHORIZATION_REFERENCE` (`deploy/portable/opl-cloud-owner-topology.json`,
  `deploy/portable/compose.local-v2.yaml`), derives `ARCHIVEWORKSPACE` authorization contexts at launch/lifecycle
  admission for `24h` hot-retention / period-end automated COS archiving (`sweepServerlessRetention`),
  uses `deploy/portable/compose.fabric-tencent-tke-serverless.yaml` for Serverless Fabric runtime config,
  and fences `90d` cold-archive expiration (`expire_workspace_archive` -> `needs_attention`) for explicit
  customer/operator closeout rather than silent automated archive deletion.

For a Tencent serverless archive, Fabric records private provider observations on
the original `fabric.resource_actions` row in `approved_input.archiveObservations`.
The row binds the observed COS `objectKey`, `contentSha256`, and `sizeBytes` to
the original `diskId`, `pvcUid`, and `pvName`. Fabric commits the successful COS
`headStatus` and `headAtMs` plus the full GET checksum completion time
(`verifiedAtMs`) before releasing the claim. `releaseRequestedAtMs` dates the
first recorded UID-bound PVC DELETE invocation. `releaseAcknowledgedAtMs` records
a successful response to that invocation. `diskAbsentAtMs` dates a successful
zero-result CBS lookup for the original disk after the PVC and PV disappeared.
Missing observations, including lost acknowledgements or historical request
times, stay absent. Recycle-bin retention needs separate provider evidence.

### TKE BuildKit execution

Build selects the installation's static builder through `OPL_BUILD_BUILDER`.
Set nonempty `OPL_BUILD_EPHEMERAL_CONFIG_JSON` to select a per-job AMD Super Node
instead. Build validates the snapshot, package archive and pinned fixed recipe
before `tkeapply` creates the NetworkPolicy and Pod. The remote client uses a
per-job Docker config. Build retains `--network=none` for recipe execution.
Immediate cleanup reads back Pod and policy absence, and the startup and
periodic sweeps revisit resources older than 45 minutes.

The JSON requires `kubeconfigRef`, `namespace`, an immutable `image`,
`networkIsolationMode` (`enp` or `pod_security_group`) and
`backendSelectorLabels` for the Cloud backend Pod in the same namespace.
`pod_security_group` also requires `podSecurityGroupIds`. Scope the mounted
kubeconfig to create, get, list and delete Pods and NetworkPolicies in that
namespace. The cluster must enforce the policy's TCP 1234 ingress restriction.
Registry access uses HTTPS and kube-dns. Add `registryEgressCidrs` for explicitly
approved private HTTPS mirrors or TCR endpoints. Configure `imagePullSecretName`
when the node needs credentials to pull BuildKit.

`privileged` defaults to `true`. Set it to `false` with a compatible rootless
BuildKit image pinned by digest. The rootless branch uses UID 1000 and requires
the cluster to admit the rootless worker's user namespaces and seccomp/AppArmor
configuration. Qualify the chosen mode on the target Super Node runtime.

## Owner Transition

- **Retired Paths**: Control Plane package pricing catalog/preview, image-replacement
  creation/preview/worker/activation routes, and automated `workspace.gateway_key.rotate`
  creation/child deployments are retired. The legacy Launch descriptor,
  request-hash constructor and preflight confirmation are test fixtures for
  historical operations.
- **The Retired Service Is Gone**: `services/control-plane/` does not exist. The
  single binary no longer dispatches to it, the product image no longer builds
  or starts it, and no deployment surface mounts it, names it or routes to it.
  Its `/api/*` routes, its `/internal/cloud/*` bridges and its
  `GET /api/operator/workspace-runtime-image-policy` read are gone, so no
  current owner serves them. The behaviour that had no other owner is recorded
  as an open outcome in [roadmap.md](roadmap.md).
- **Launch Execution**: The Workspace owner is the only executor of the
  lifecycle operations it accepts; its own worker advances them. See
  [Launch recovery](implementation/workspace-launch-recovery.md).
- **Historical Decoders**: The read-only historical key-rotation decoding
  (`NewKeyID -> OldKeyID`) and the historical image operation decoding were
  preserved in the retired service directory, so no native owner holds them
  today.
- **Personal Gateway Key Writes**: `services/gateway-integration` declares and
  implements the native personal Key create/update/reveal/revoke RPCs on
  `GatewayProductService`, over the same delegated Sub2API authority and the same
  `PersonalGatewayKey` projection the personal reads already use. The Tenant-managed
  `GatewayKey` contract is separate and unchanged. `apps/console-bff` exposes the four
  personal-Key write routes over those RPCs, and the Console's cloud-identity path
  calls them instead of refusing the capability. The Control Plane's four
  `/api/gateway/keys` write routes are gone with that service, so the Gateway
  owner is the only writer of a personal Key.
- **Open Extractions**: Tracked in [roadmap.md](roadmap.md#workspace-key-and-customer-read-boundaries).
