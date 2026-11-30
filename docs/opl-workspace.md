# OPL Workspace

Owner: `one-person-lab-cloud`
Purpose: `workspace_target_reference`
State: `active_target_reference`
Machine boundary: Human-readable target product reference; implementation and
readiness come from Workspace source, tests, status, and instance readback.

OPL Workspace is an account-owned isolated environment with stable access,
resource entitlement and data bindings. In the Agent delivery path, a Workspace
is the authorized target for at most one current application selection: default
OPL App or an optional Agent. It may have no Agent, and at most one current Agent after
Agent delivery. OPL App is the default
workbench/runtime implementation; other OCI applications may supply their own
UI, API or worker behavior. The
[application boundary](architecture.md#workspace-application-boundary) owns the
runtime implementation, access and data design.

## User Model

| Term | Meaning |
| --- | --- |
| OPL Workspace | One independently addressable, account-owned application environment |
| Current Agent | The single Agent OCI currently delivered to this Workspace; Serve owns the delivery/current-Agent record |
| Application deployment | An application-specific deployment operation; for the Agent path, Serve owns its canonical delivery state |
| Workspace Storage | Bundled persistent data hidden behind at most three all-in-one tiers (Lite `2C4G`, Pro `8C16G`, profile-enabled AI GPU); temporary process state is declared separately |
| Workspace Lifecycle States | Data custody: `attached` (`运行中`) -> `hot_retained` (`已关机・数据热保留`, 7 days on the same `CLOUD_BSSD`, fast restart) -> `archived_cold` (`已归档・冷存保护`, 90 days in the private COS archive, downloadable or restorable) -> `purged` (`已清除`). This axis is orthogonal to `Workspace.status` (entitlement: `active` / `suspended` / `expired` / `deleting` / `deleted`) |

One user account may own zero or more independent OPL Workspaces. The product
does not impose a fixed count limit; each creation is admitted independently by
balance, provider capacity, quota, and policy. Workspace state is keyed by
`workspace_id`, never by an account singleton.

## MVP Boundary

The current delivery target supports default OPL App/native UI or a built Agent
through the owner-backed chain:

```text
Console -> Console BFF -> Workspace / Resource Catalog -> Fabric + Serve + Ledger
```

The Local-Docker path through the Workspace owner remains implemented for its
existing callers. Current Workspace capabilities cover quote-based launch,
manual pre-expiry renewal, D17 plan resizing (`PlanChange`), model updates,
and multi-stage deletion; local-to-cloud project sync/round-trip workflows
remain phased roadmap items, together with the converged Wave 3 Serverless
Super Node lifecycle (`StopWorkspace` whole-day compute refund, 7-day hot
retention, 90-day private COS cold archive, and the ordered purge).
Completion requires create, authoritative readback, use
and lifecycle evidence for the same exact Candidate on a supported host. Compose
startup of the control services does not satisfy this boundary; see
[current capability](status.md) and the current [gaps](roadmap.md).

## Workspace Product Flow

```text
open the account Workspace list
-> provision compute/storage or select an existing provisioned Workspace
-> select default OPL App from an approved Runtime Release, or a built Agent
-> administrator supplies configuration, Secret bindings and optional restore source
-> Workspace authorizes the target and resource plan; Fabric provisions/binds resources
-> Serve delivers immutable OCI to the Workspace's current-application slot
-> Serve verifies delivery and provides application access
-> for an Agent, API / Embed / Hosted UI route to that same current Agent
-> inspect application and Workspace status through their respective owner readbacks
```

Under the converged Serverless model
([decisions](decisions.md#serverless-pure-container-workspace-model-and-zero-loss-settlement)
and [invariants](invariants.md#serverless-prepayment-and-data-custody)),
running Workspaces remain 7×24 always-on by default (no HTTP-idle auto-sleep,
protecting long-running Agent tasks). Owners can invoke `StopWorkspace` anytime
to halt compute billing immediately, settle consumed compute whole days, refund
unused compute whole days to Sub2API, and keep data hot for 7 days for a rapid
`ReviveWorkspace` that reattaches the same volume. The quote and the stop
confirmation both disclose the 7-day hot retention, the 90-day cold archive and
the permanent deletion after 90 days, and record the customer's explicit
acknowledgment before the clock starts.

When the hot window expires without a revival, the retention sweep archives the
data (`tar.zst`) into the single platform-managed private COS bucket under the
Workspace's own prefix and releases the `CLOUD_BSSD` volume only after confirmed
COS readback; the Workspace then reports `archived_cold` for 90 days, during
which the customer can download the backup or revive. After 90 days the archive
object is purged. Every destructive release follows the same four-step order —
durable resource-specific obligation before dispatch, provider readback of
absence, immutable Ledger receipt, and only then the reported state — so
`archived_cold` and `purged` never claim a release the Ledger cannot prove.

### Lifecycle, Data Custody And Operation Authority

`Workspace.status` (entitlement) and the data-custody tier are orthogonal: a
suspended or expired entitlement keeps its data, and a purged Workspace can
still carry an entitlement record. Each operation carries only its own
authority:

| Operation | Authorizes | Does not authorize |
| --- | --- | --- |
| `StopWorkspace` | Compute termination and the compute settlement refund | Archive, purge, revival or any new charge |
| `ReviveWorkspace` | One confirmed charge and the in-place restart of the retained volume | Extending the hot window or skipping the archive |
| `ArchiveWorkspace` | The 7-day handoff to the private COS bucket, then release of the exact `CLOUD_BSSD` volume under its `archive_obligation` | The 90-day purge |
| `PurgeWorkspace` | Permanent deletion of the exact `archive_ref` after 90 days under its `purge_obligation` | Releasing a volume whose archive is unconfirmed |

A provisioned Workspace may have no Agent. Default App uses its approved Runtime
Release without a synthetic Package, BuildJob or CapabilityVersion, as captured in
[workspace application model](decisions.md#default-opl-app-and-optional-agent-delivery).
Resource plan upgrades/downgrades follow the [D17 settlement and lifecycle rules](invariants.md#plan-change-and-settlement-d17). Workspace owns its identity, members,
entitlements, resource plan, lifecycle and authorization to target it. Capability
owns uploaded Agent Package bytes and metadata even when upload begins in a Serve
screen. Build fixes the selected Package, WebUI and Runtime-version inputs and
produces an immutable OCI. Serve owns the delivery operation and the sole
authoritative current-Agent state for that Workspace; replacing the Agent is a
Serve delivery operation, not a second Workspace-owned deployment record.
Fabric provisions/binds compute, storage and network resources and owns their
resource readback. API, Embed and Hosted UI all address the same current Agent.
Historical deliveries may be retained for evidence or rollback, but they are
not simultaneous current Agents. OCI upload/build alone does not deploy it,
change a Workspace, or restore data.

## Workspace Contents

Console exposes application identity, deployment/data progress, resource use,
access and owner evidence. The chosen application owns its internal experience.
When OPL App is selected, it can show projects, task sessions, files, Agent
Instances, artifacts, reviews and continuation entries. Framework supplies its
package state and actions from owner descriptors and fresh native-carrier
readback. Other applications need not implement that workbench model.

The Workspace interface may offer **Deploy Agent with OPL Serve** once Package,
Runtime-version, policy and owner gates are satisfied. The action invokes Serve
with the target `workspace_id`; Serve owns delivery/current-Agent state, while
the Workspace interface displays that state by reading the Serve owner surface.

## Responsibility Boundary

- Capability owns Agent Package identity, uploaded bytes, metadata, capabilities,
  entrypoints and immutable Package versions.
- Build owns fixed Package/WebUI/Runtime inputs, Build operations and immutable
  OCI outputs.
- Runtime Control owns the approved Runtime-version catalog and exact references;
  the OPL App/Framework owner supplies the actual Runtime implementation.
- Serve owns one Agent delivery lifecycle and unique current-Agent state per
  Workspace, plus API/Embed/Hosted UI access and routing to that Agent.
- Workspace owns its identity, membership, lifecycle, entitlements, resource
  plan and target authorization; it does not write a duplicate Agent deployment
  record.
- Fabric provisions/binds compute, storage and network resources and provides
  authoritative resource readback; it does not own Agent OCI deployment.
- CloudIdentity and the owning policy service govern account availability,
  quota and authorization across the Workspace collection. Console presents the
  matching owner facts.
- Gateway supplies AI access when the application requests that binding.
- Ledger records receipt and opaque provenance refs; the selected application
  retains its business state, including OPL App projects, artifacts, reviews and
  continuation when that application is selected.
- The selected application/runtime owns its UI, business data formats and
  restore validation. Cloud governs Workspace access; Serve owns Agent delivery.
- Console presents Workspace operations and dispatches owner actions.

A Workspace URL opens the selected application under its exposure policy;
visitors may be anonymous or use application-owned/optional platform login.
Management still requires role-specific Cloud authorization. Serve's API,
Embed and Hosted UI are access modes for the Workspace's same current Agent,
not a separate Agent Service collection. A Workspace has at most one current
Agent; prior delivery records are history, not parallel current deployments.

Package availability, resource availability and domain readiness are different
states. Workspace must display their owner and next action rather than collapse
them into a single ready flag.
