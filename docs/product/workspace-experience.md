# Console Workspace Experience

This document owns the Workspace product capability boundary. The
[Console experience guide](console-experience-guide.md) describes durable user
outcomes without freezing navigation or visual implementation; APIs and domain
contracts own field-level facts and permissions.

## User Job

```text
register -> sign in -> observe zero balance -> receive administrator top-up
         -> inspect desktop/service entitlements -> list Workspaces
         -> select default OPL App or a built Agent and plans (with non-blocking low-balance notice in step 1)
         -> confirm one accepted quote -> resources and application progress
         -> inspect owner readiness -> open the delivered application
administrator: govern approved releases, Agent builds, wallet adjustments, entitlements, configuration and data
```

The target public beta allows one customer to register one Account and create multiple
independent Workspaces after an administrator funds its Sub2API wallet via the
native Cloud wallet-adjustment path (`POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments`).
A new Account starts at zero balance, and registration performs no purchase or
Fabric mutation. Each provisioned Workspace has its own launch identity, resources,
entitlement and purchase Receipt, with at most one current application selection.
The
[application model decision](../decisions.md#default-opl-app-and-optional-agent-delivery)
owns the default-App/optional-Agent target. The Workspace owner is the only
caller of the Launch surfaces; the current implementation is mapped in
[implementation architecture](../implementation-architecture.md#console-source-truth).

## Application Selection Target

Workspace identity is independent of its selected application; the
[architecture boundary](../architecture.md#workspace-application-boundary)
owns that decision. Resource provisioning and deployment have independent
progress and success states. A provisioned empty Workspace is usable for later
installation; an application failure does not make the resource purchase fail.
New customer delivery selects an approved Runtime Release for default OPL App,
or an already built immutable Agent version. Default App uses its native UI and
does not create a Package, BuildJob or CapabilityVersion; independent WebUI
selection belongs to the custom Agent build flow. One confirmation must reach
an application that can actually be used, while resource and application
progress remain separate facts.

For retained administrator-managed application installation, the administrator
selects the target Workspace, registry connection,
repository and image/tag,
resolves the immutable version, then supplies startup/configuration/Secret
inputs, persistent mounts, exposure policy and optional data restoration.
Resource-fit preview precedes deployment onto the existing Workspace. One
application can include several private services. OPL App is the
default selection, and its Package/task controls appear only when applicable.

Registration of a TCR reference, restoration of data and replacement of an
application are distinct actions with distinct results. Selecting a revision
for one Workspace does not change other Workspaces or the installation default.
A new registry version or default change does not upgrade existing Workspaces.
Arbitrary registry/image installation remains an admin capability; account
ownership does not authorize it. The approved default-App/Agent selection does
not introduce customer self-service image browsing.
The preview explains data compatibility, any planned interruption and whether
additional capacity would require a separate purchase. Cloud management always
requires role-specific authorization. Visitor access follows the selected exposure:
IBD may allow anonymous use, OPL App may use its own password, and a private
entry may additionally require a Cloud account. Application login is not a
universal provisioning or deployment requirement.
The OPL App credential and image controls described below have no owner-backed
maintenance today; that is an
[open outcome](../roadmap.md).

## Owner Surface

The retained Console surface shows:

- live Sub2API USD balance;
- up to three all-in-one bundled Workspace tiers in USD (`轻享版 2C4G`、`专业版 8C16G`, and profile-enabled `AI 科研版 GPU`, each bundling compute and persistent storage with zero manual disk-mounting UX), showing 7×24 ceiling price (30-day standard; optional 7-day/30-day block for GPU), daily settlement rate, and default 7×24 online behavior (no auto-sleep interrupting long-running Agent tasks);
- general Gateway Key create, enable/disable, delete, reveal/copy, and per-Key
  Usage readback;
- resource status, `paidThrough`, auto-renew, and manual-review state;
- Workspace access, billing receipts, messages, and account information.

The [experience guide](console-experience-guide.md) owns the customer task
hierarchy and navigation. The Support ticket surface is retired.

The Workspace access area answers, in one place and from owner readback: URL,
用户名, 密码 reveal/copy, and the corresponding Workspace Key reveal/copy. The
Workspace Key reuses `POST /api/gateway/keys/{keyId}/reveal`; it does not create a
second secret store or Key API. Console does not expose a Gateway base-address
card or link to the server-only Sub2API backend.

Console does not show raw request fingerprints, provider credentials, generic
Fabric/Ledger APIs, Sub2API admin operations, or internal identifiers in the
default customer layer. Useful source and diagnostic facts remain available in
closed `技术详情` disclosures where the current surface has a diagnostic need.

## Admin Surface

Operations sees account mappings, roles, wallet recharge/debit/business refund,
receipt and review evidence, reconciliation reports, readiness, announcements,
and only server-authorized reconciliation or recovery actions. Resource rows
show owner account/user, Workspace, resource type, package/spec, provider ID,
Zone, status, created and expiry times, last readback, and operation/Receipt
references. A missing owner source displays unavailable; Fabric or Ledger facts
are not copied into a new Cloud truth table.

Keep the existing resource-list and Workspace-detail structure. Extend the
Workspace's administrator controls with application deployment, image/version
selection, data bindings, preview, progress and compatible rollback. Show
resource readiness independently of the selected application/version and its
availability: a provisioned Workspace can display “待部署”, and an application
failure does not make its delivered compute/storage failed. Each operation
shows its explicit target Workspace; changing a default does not imply a fleet
update. The customer surface presents assigned application status and access.

## Purchase Confirmation

Workspace confirmation shows the selected all-in-one tier (compute, GPU spec when
applicable, and bundled persistent space), exact upfront ceiling USD charge,
current balance, entitlement period, and transparent stop-refund disclosure:
clicking `关机省钱（保留数据）` later stops compute immediately, settles consumed
compute whole days (minimum 1 day), and refunds unused compute whole days
directly to the Sub2API balance. The confirmation also states the retention
terms in plain language — 7 days hot retention on the same disk, 90 days in the
cold archive, then permanent deletion — and the customer must acknowledge them
explicitly before the stop or expiry clock starts. The storage/retention charge
is part of the deposit and is not refunded, so the page never promises that a
stopped Workspace is free. When available balance is zero or below the selected plan price,
step 1 renders a non-blocking notice directing the user to administrator top-up
before reaching quote confirmation without hiding available plans.

The operation is resumable. Read-only provider preflight failure (including
multi-zone GPU capacity checks) or insufficient balance stops before debit and
before every Fabric write. Ambiguous external results enter manual review.
Confirmed single charge activates the Workspace after fulfillment and emits one
purchase Receipt. Compute and storage never debit the customer independently.

## Workspace And Storage

A Workspace keeps stable identity and access while application and data
bindings have separate lifecycles. Customers never manually create or mount cloud
disks: persistent space is bundled into each tier and protected across four
intuitive lifecycle states (`运行中` -> `已关机・数据热保留` for 7 days enabling
fast `一键开机` -> `已归档・冷存保护` for 90 days, supporting one-click
`下载数据备份` or `恢复并开机` -> `已清除` when the cold window expires without
a revival, which purges the archive and records a Ledger receipt). On Tencent
Serverless, retained data lives on Workspace-owned `CLOUD_BSSD` while running or
hot-stopped, moves into the private per-tenant COS archive before the disk is
released, and leaves the platform only through that ordered purge; compatible image
updates keep existing data bindings, unrelated applications keep separate data
sets, and transitional prepaid `tencent-tke` Workspaces retain their existing
pre-Wave-3 expiry behavior until Wave 3 lands (see [status](../status.md) and
[roadmap](../roadmap.md)). Merely running container layers never persist
ephemeral process writes.

An unpaid or expired Workspace stops compute access cleanly and protects data
through the bounded retention flow above without losing committed files silently.
Details show live state (`运行中`, `已关机・数据热保留`, `已归档・冷存保护`,
`已清除`, or explicit expiry recovery status). Recharging balance alone never
auto-submits a start or recovery mutation; `一键开机` / `恢复并开机` /
`续费并恢复` always quotes and confirms explicitly before charging.

Permanent deletion confirms the customer's intent once and continues in the
background. Reopening details reads the original deletion progress. Removing a
Workspace from the list is insufficient to show success while its deletion
Receipt is pending. Deletion and any permitted original-charge or stop refund
remain separate verified operations.

## Availability

This document defines the intended interaction. Current implemented and verified
capability is recorded in [status](../status.md), with open outcomes in
[roadmap](../roadmap.md).
