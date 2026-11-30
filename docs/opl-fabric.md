# OPL Fabric

Owner: `one-person-lab-cloud`
Purpose: `fabric_target_reference`
State: `active_target_reference`
Machine boundary: Human-readable target platform reference; implementation and
readiness come from Fabric source, tests, status, and provider readback.

OPL Fabric is the target resource substrate for OPL App, OPL Workspace,
Cloud-managed jobs and approved domain-agent actions. It connects work and
Serve invocations to compute, storage and software environments through a
shared plan, approval, execution, collection and receipt pattern. OPL Connect
defines the logical external-access contract; its backends are replaceable and
domain-specific system adapters remain with their domain Agent.

```text
OPL Fabric
├─ OPL Connect        logical access contract and normalized source refs
├─ OPL Compute        Docker, VM, GPU, SSH, HPC and managed workers
├─ OPL Environments   software stacks and runtime environment refs
├─ Workspace Storage  volumes, private buckets and institutional storage refs
├─ Surface adapters   Gateway/App/Workspace/Serve integration
└─ Execution adapters resource binding, status and output collection
```

## Reusable Capability Boundary

OPL Console governs Cloud-hosted or explicitly managed use, but is not the only
Fabric caller. App, Workspace, Serve through Runway, and approved domain agents
can call Fabric when their capability and policy refs allow it. Ledger records
receipt refs. The resource owner remains authority for the underlying resource
state.

## OPL Connect

Connect owns the logical access contract, normalized source refs, credentials,
error semantics, retries and rate limits. A backend such as `glkvm-native`, an
API/CLI adapter or an MCP path owns its concrete transport and implementation
diagnostics. Package owners supply identity and publication when a backend is
packaged; configured carriers or the Instance read back the effective backend
before Fabric binds it to a run.

Domain-specific retrieval strategy, evidence judgment, synthesis and quality
remain with the domain adapter and domain Agent. Medical hospital-system
semantics, MAP task state and site qualification are MAP concerns. They use the
Connect contract but do not transfer their domain ownership to Fabric or a
selected backend.

## OPL Compute

Compute adapters cover local or managed Docker/VM, GPU workers, SSH/HPC and
later managed workers. Every path follows:

```text
plan -> approve -> execute -> monitor -> collect -> receipt
```

Console policy becomes relevant for Cloud-hosted or explicitly managed
resources. User-provided resources can use the same flow without default Cloud
billing.

## Provider Model

Fabric exposes provider-neutral resource capabilities to callers. Provider-
specific identifiers, retry rules, diagnostics, and mutation sequences stay
inside adapters. The target dual pure-container model pairs `local-docker`
for lightweight self-hosted Linux hosts (Linux 5.14+ ext4/XFS project-quota
storage and cgroup limit readback, failing readiness on unsupported hosts) with
`tencent-tke-serverless` for Cloud-hosted deployments (TKE Super Node AMD/GPU
Pods with micro-VM isolation, zero CVM node-pool maintenance, per-Pod
pay-as-you-go `CLOUD_BSSD`, and a single platform-managed private COS bucket
with per-tenant prefix isolation for the cold archive, see
[decisions.md](decisions.md#serverless-pure-container-workspace-model-and-zero-loss-settlement)).
Transitional `tencent-tke` (prepaid CVM NodePool + prepaid CBS) retires once
`tencent-tke-serverless` qualification and active-obligation migration complete.

An OPL Cloud instance selects an approved primary provider profile through
`OPL_FABRIC_PROVIDER` (startup refuses an unset value) while every Workspace
persists its exact provider binding. Generic Kubernetes outside TKE Super Node
or local Docker remains a future extension. All adapters serve the same
provider-neutral Fabric port, keeping provider mutations and authoritative
readback inside the selected adapter. Beyond Launch/PlanChange/Delete, the
converged Fabric lifecycle adds `PreflightCapacity` (including multi-zone GPU
availability checks), `StopResources` (Pod termination with confirmed
`pod_absent` readback while retaining PVC/volume), `StartResources` (volume
reattach and Pod start), `ArchiveResources` (`tar.zst` archive job into the
private per-tenant COS prefix with SHA-256 and `HEAD` readback **before** any
`CLOUD_BSSD` release), `RestoreResources` (`CLOUD_BSSD` recreate, verified
decompress and Pod start), and `ReleaseResources` (release of the retained
`CLOUD_BSSD` volume, or of the COS archive object after the 90-day window,
after a confirmed release readback), each guarded by immutable CAS and
idempotency bindings. Every destructive release carries the durable
`archive_obligation` / `purge_obligation` that names the exact `volume_id` or
`archive_ref` before dispatch and returns the confirmed absence that the
Workspace turns into the immutable Ledger receipt; Fabric never reports a
release as complete on its own. The real Docker integration gate
exercises compute, storage, attachment, Secret binding, and Runtime, but this
Fabric evidence alone does not prove the complete Console-to-Workspace path.
Current facts belong to [status](status.md), and the remaining end-to-end gap
belongs to the [roadmap](roadmap.md).

Runtime credentials and application parameters (Workspace WebUI username,
password, session secret, bound Gateway API Key, config files, and environment
variables) require zero CVM host-file access on `tencent-tke-serverless`:
they continue using native Kubernetes `Secret`
(`/run/secrets/opl_webui_password`, `/run/secrets/webui_session_secret`,
Gateway Key, `0440` read-only `subPath` mounts), `ConfigMap` (`0444` read-only
`subPath` mounts), and container `Env` injected by `services/internal/tkeapply/`
(`configuration-digest` rollout), while independent per-Workspace URLs
(`*.<OPL_WORKSPACE_APPLICATION_DOMAIN>`) continue routing through `ClusterIP
Service` and `Serve`. Because TKE Super Nodes do not run CVM DaemonSet iptables
controllers, enforcing per-Workspace `NetworkPolicy` isolation on
`tencent-tke-serverless` requires TKE `eNP (eBPF Network Policies)` (VPC-CNI
shared ENI, K8s ≥ 1.22, IPv4) or Pod-level VPC security groups on the cluster.

The Workspace owner owns the durable business state machine for an accepted
Launch; its Create and Resume enter the same owner worker. Fabric owns the
resource-stage implementation, durable operation store, provider/Kubernetes
mutation, and authoritative readback for compute, storage, attachment, Secret
binding, and Runtime.

Every stage request arrives through a typed public Fabric HTTP contract with an
explicit, immutable, provider-neutral binding for the Launch operation, account
and Workspace, stage/action, stable stage operation/idempotency identity, request
hash, and expected resource binding. Fabric persists that binding before a
provider write and returns it with readback. The selected adapter then maps it to
Machine, CVM, Node, CBS, Runtime, or local-Docker identities. The caller must
not derive resource ownership from `:compute` suffixes, unscoped operation
listings, provider tags, or adapter fields.

Recovery may cause the caller to re-enter the original operation only after
an immutable CAS-persisted Resume authorization. It does not call a provider or
provider-specific mutation directly. The current Fabric routes mirror the real
typed caller DTO and accept only the five canonical stage/action pairs. The
current caller and Fabric implementation consume the same golden
request-hash vectors. The end-to-end Console-to-local-Workspace gate remains
separate from this Fabric-owned implementation proof.

Tencent storage deletion checks every remaining PV/PVC against its original
static binding before mutation. A PV's omitted `storageClassName` is equivalent
to the manifest's empty string because that Kubernetes field is serialized with
`omitempty`; the PVC class remains exact. Nonempty, null or mistyped classes and
all other binding identity differences are rejected.

For Serve, Fabric may prepare an isolated sandbox or worker, inject approved
secret refs, apply network/egress policy, enforce resource limits and collect
outputs. The stable public endpoint remains the Serve Agent Edge. Fabric does
not expose sandbox ports or own Service, Revision, Deployment, Invocation or
Session identity.

## OPL Environments

Environments describe software stacks, container/runtime refs, hardware needs
and compatibility constraints. They are resource inputs, not Package locks.
When an environment requires an OPL Package, Fabric consumes the owner
descriptor/publication ref and fresh carrier state exposed through Framework
aggregation, then records the resource binding.

## Package Resource Binding

Fabric may project package requirements for resource planning:

- exact owner descriptor and publication revision refs;
- fresh carrier installed/callable ref;
- compute and hardware requirements;
- storage and data-boundary requirements;
- environment and Connect-backed access requirements;
- review gates and runtime policy refs.

Fabric reports `binding_available`, `binding_blocked`, or equivalent resource
status for the selected owner revision. Publication issues route to the Package
owner, physical-byte issues to the configured carrier through Framework, and
resource issues to Fabric or Console policy as applicable.

## Resource Catalog

| Resource type | User-facing examples | Owner |
| --- | --- | --- |
| Compute | Local Docker, TKE Super Node CPU (AMD) & GPU (T4/A10 + vGPU slices), SSH/HPC, managed worker | OPL Compute / resource provider |
| Storage | Workspace volume (local quota / pay-as-you-go `CLOUD_BSSD`), private per-tenant COS cold archive, institutional storage ref | Storage owner + Fabric binding |
| Connect-backed access | Literature source, database, public/internal tool or device integration | OPL Connect contract + selected backend/source owner |
| Environment | Python/R, CUDA, document tooling, runtime profile | OPL Environments |
| Package requirement | Owner descriptor/publication ref, fresh carrier state and resource requirements | Package owner + native carrier; Framework aggregation; Fabric projection only |
| Serve execution | Sandbox/worker, network, secret and artifact binding for an exact Agent Revision | Runway lifecycle + Fabric resource truth |

This catalog lets products select resources without exposing infrastructure
internals or creating a second package registry.


## Agent Delivery Boundary

For Agent delivery, Fabric is deliberately narrower than the general Fabric
vision: it provisions, binds, and reads back compute, storage, network, and
approved Secret/resource references. Serve remains the only owner of Agent
Deployment, Runtime instance readiness, current traffic selection and
API/Embed/Hosted UI access. Fabric owns resource/execution binding and provider
route-generation facts under the [typed owner boundary](architecture.md#workspace-application-boundary).
Fabric may prepare the sandbox and return resource facts, but a
successful resource readback is not an Agent-ready result. Existing remote jobs,
Connect-backed access, App, Workspace and domain-agent callers remain valid
outside this specific delivery chain.

## Currentness

Current production and portable implementations in `services/fabric/` cover the
transitional prepaid/fixed-resource `tencent-tke` and quota-enforced
`local-docker` adapters. Converging hosted deployments onto
`tencent-tke-serverless` (TKE Super Node AMD/GPU Pods, pay-as-you-go
`CLOUD_BSSD`, the 7-day hot retention and 90-day private COS cold archive with
their ordered release obligations), along with future `OPL Connect`
external connectors and SSH/HPC compute adapters, is tracked in
[status.md](status.md) and [roadmap.md](roadmap.md).
