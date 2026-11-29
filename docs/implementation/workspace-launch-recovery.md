# Workspace Launch Recovery Reference

This reference owns the Workspace owner's launch and lifecycle execution: what
the owner accepts, what its own worker advances, and what it can still recover.
New purchase intent enters through the owner itself. The retired Control Plane
launch reconciler is gone, and the operator recovery, result-check and
image-revision surfaces that served it went with it; the obligations it carried
that no owner holds now are recorded in
[roadmap.md](../roadmap.md#workspace-key-and-customer-read-boundaries).
Current evidence belongs to [status.md](../status.md).

## Accepted Work And The Worker

The Workspace owner accepts a Workspace creation, a deletion, a suspension, a
resumption and a renewal as its own durable operations (`create_workspace`,
`delete_workspace`, `suspend_workspace`, `resume_workspace`,
`renew_workspace`). Every accepted operation carries its own immutable command
and idempotency key, so a lost response is reconciled from the owner's own
record rather than by issuing the effect again.

The owner's worker is the single background entry
(`services/workspace/internal/launch/recovery.go`). It runs one pass every five
seconds. Each pass first sweeps the owner's own lifecycle facts — a confirmed
paid term that ended, a provider-confirmed loss of the original resources, an
authorized recovery — and then continues whatever is still open.

A pass selects the owner's own pending operations whose worker lease has
expired and whose saga step is due, at most twenty rows at a time, and resumes
each of them. A deletion, suspension or resumption parked in `needs_attention`
is kept for a freshly authorized replay instead of being dispatched again on a
guessed cause: the legacy status cannot distinguish a retry-limit wait from
invalid owner evidence, because both used the same unknown dependency code.

A continuation runs under the accepted operation's own grant. The grant that
authorizes the launch covers the provider write, the observation, the quote, the
charge and its readback, the receipt, and the reference binding; the deletion
has its own narrower surface, which carries the resource release and the
managed-key closeout but deliberately excludes the launch's provisioning write,
so a deletion can never replay resource creation under its own grant.

## Lifecycle Events

Suspension and authorized recovery are two lifecycle events that move one
Workspace's standing and, with it, the exact managed key the launch delivered.
Suspension closes the entitlement at a confirmed boundary — an unpaid period end
or a provider-confirmed loss of the original resources — and then asks the
Gateway owner to reversibly disable that binding. Recovery re-enables the same
binding before it restores the Workspace, because the customer's original order
is still the one that owns the key.

Both events are the owner's own decisions and both reuse the route the deletion
established instead of introducing a second key writer: the owner resolves the
exact live binding from its own confirmed records, names it to Gateway
Integration under the original launch grant, and records the typed answer. It
never mints, repurchases or rewrites a key, never disables a key it cannot
name, and never turns a refusal or an unanswered call into a claimed key state.
A key answer that is not confirmed is a recorded fact of the event; it never
blocks the deletion, the settlement or the recovery of the Workspace itself.

Each event is a durable operation, so the two triggers that can fire on the same
Workspace at the same time — the expiry sweep and the provider resource
reconcile — serialize on one event identity and one idempotency key instead of
sending two effects for one binding. A non-confirmed answer is retried a
bounded number of times and then left visible as `needs_attention`; the
Workspace's own standing never waits for it.

## Renewal

A renewal is one accepted **manual** renewal (`renewal.go`): it continues the
subscription a Workspace already owns, and it is authorized, charged and
recorded under its own identity instead of under the launch that created the
Workspace. The renewal surface is separate from the launch and the deletion
surface, so a renewal can neither provision new resources nor give up the ones
it renews, and a launch grant cannot reach the provider extension.

The owner asks the identity owner for the renewal grant, accepts the renewal
offer the Resource Catalog priced, observes the resources the renewal would
extend, charges the customer exactly once through the single Gateway wallet,
asks the Fabric owner to extend the prepaid deadline of those resources in
place, and records the renewed paid period. The provider is extended only after
the Ledger confirms the charge of that exact renewal; a pending provider keeps
the renewal pending instead of recording a period nobody paid for. A renewal
whose paid term has ended, whose Workspace is not active, whose provider
resources are gone, or whose paid month this subscription already confirmed is
refused before any charge.

## Deletion And Closeout

A deletion is one durable deletion intent per Workspace that retires the exact
original runtime, removes the original provider resources, records the confirmed
deletion evidence and settles the original charge through the wallet authority.
The owners stay separate on purpose: Serve proves the application runtime is
gone, Fabric proves the provider resources are absent, Ledger records the
deletion evidence, and Gateway is the only writer that may move the refund. The
Workspace owner coordinates and never fabricates another owner's fact — a stage
advances only on that owner's own confirmed readback, and "not found in a list"
is never absence.

Every cross-owner call is derived from the recorded original facts, so a resume
never re-derives a runtime, a resource set, a period or a charge from current
state that may have moved.

An unfinished create has no delivered subscription period. The owner accepts
its closing intent without inventing one: the downstream absence and the funding
remain unresolved until their original owners answer through the existing
deletion operation.

## Stage Binding

Fabric exposes a typed public HTTP contract for the launch stages:
`/fabric/workspace-launches/preflight`, the persisted binding readback
`/fabric/workspace-launches/preflight/read`, `/fabric/workspace-launches/stages/read`,
`/fabric/workspace-launches/stages/observe`,
`/fabric/workspace-launches/stages/ensure`, and the closeout routes
`/fabric/workspace-launches/closeout/read`,
`/fabric/workspace-launches/closeout/freeze` and
`/fabric/workspace-launches/closeout`. Fabric persists the parent binding and a
deterministic child record before each provider write, then reads both by exact
operation identity; typed readback never scans operation listings or
reconstructs Launch ownership from suffixes or provider tags.

Those routes have no production caller in this repository today. The Workspace
owner reaches the Fabric owner over its typed gRPC coordination client, and the
signed-HTTP caller that used them went with the retired Control Plane service.
The routes and their tests remain, so the surface is still exercised, but no
live caller binds them.

## Capability Boundary

Fabric's own signed HTTP surface verifies a short-lived capability binding that
names the account, Workspace, resource kind and id, action, operation identity,
expiry and request-body digest, and it derives the expected scope from the typed
request itself. The signer that produced that capability for the launch stages
went with the retired Control Plane service; no production caller in this
repository signs it for those routes today. Serve's execution bridge signs its
own capability for the application-runtime requests it makes.

Ordinary Fabric Runtime status is a non-secret read and always redacts the
provider password. Credential reveal is a separate POST that requires the same
short-lived request-bound capability and independently matches the account and
Workspace to the persisted Runtime operation before returning the password.
Fabric's internal reconciliation methods remain owned by the service and are not
transport-token-only public writes.

The targeted compute-pool-head terminalization route is the only operator
exception on that surface. Its protected Instance workflow must sign
`caller=operator` for the exact request body, while Fabric independently derives
the account, Workspace, node-pool, approval and replay scope from its persisted
candidate or exact terminal evidence before accepting the capability. The
product source and tests define this protocol; Instance credential wiring,
deployment and runtime readback remain owned by `opl-instance-medopl` and are
not implied by source absorption.

## Operator Surface

The owner exposes its own operator reads: `ListOperatorWorkspaces` and
`GetOperatorWorkspace` project the owner's Workspace and its resource rows,
`GetOperation` reads one accepted operation back, and `ReconcileOperation`
re-reads the owner's own state for an operation. A terminal operation is
returned unchanged, and the owner never invents a success for an unknown
external result.

`ReconcileOperation` carries one command: the operator's acknowledgement that
the original image command was repaired, which replays the original Workspace-to-Serve
command under the original accepted grant. The operator authorizes the replay;
no caller supplies deployment input.

## Retired With The Control Plane

These behaviors lived in the retired Control Plane service and no native owner
holds them today:

- The launch reconciler, its per-stage authorization budgets and its
  `workspace.launch.v2` operation kind.
- The operator result check and the operator recovery route
  (`GET .../workspace-launches/{id}/recovery`,
  `POST .../workspace-launches/{id}/recover`) and the `close_unfulfilled`
  command they served.
- The runtime image revision path, its proof and its replacement authorization.
- The Local-Docker fulfillment repair command and its persisted repair
  authorization.
- The `workspaceLaunchOperationDiagnostics` projection and its redacted
  categories.
- The read-only historical key-rotation decoder (`NewKeyID -> OldKeyID`) and the
  historical image operation decoder.

The strict decode of the business cursor, the operation status and the current
observation, and the bounded canonical-fact repair that kept a typed readback
fail-closed, are the owner's own rules today and are enforced by its own
persisted ingress and egress.

## Strict Decode And Bounded Canonical-Fact Repair

The persisted ingress and egress retain allowlisted values and cross-field
validation. Succeeded cursor and status must agree, and a non-ready observation
carries no canonical facts. Named string types do not validate untrusted
serialized bytes by themselves, so the owner's own decoders reject a value the
schema does not name instead of passing it through.

## Redacted Diagnostics

Operator reads publish bounded summaries: identity digests, valid timestamps,
recognized scalar metadata, counts and enums, and the names of missing or
forbidden keys. They do not expose raw identities, canonical values,
credentials, provider payloads or arbitrary error strings. A diagnostic never
authorizes a migration or a reset.
