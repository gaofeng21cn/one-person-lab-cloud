# Console Browser Lifecycle

This reference owns current browser composition and state semantics. Product
outcomes belong to [the experience guide](../product/console-experience-guide.md);
durable facts remain in the owning Cloud services and external Sub2API. The
[implementation request map](../implementation-architecture.md#request-path)
owns the current service and API boundaries.

## Composition

`console-router.ts` owns the typed `ConsoleRoute`: route kind, normalized path,
surface, title, Session requirement and navigation identity. The root loader
and page dispatch switch exhaustively on that fact; navigation
consumes its identity. Unknown paths and malformed Workspace IDs remain
unknown. Route aliases resolve through the same parser rather than maintaining
another route list. `/admin/announcements` composes the existing announcement
controller and loads that projection independently of operator Overview.

[`use-console-controller.ts`](../../apps/console-ui/src/app/use-console-controller.ts)
composes Session/Auth, Router, global toast and shell state, cross-owner route
loading, reset and dependency ordering. Operator Overview, Reconciliation and
Health are single-request projections. A capability hook receives narrow typed
ports rather than the complete root controller, root setters or sibling state.
The current exports in that directory own the capability inventory. Session was
not extracted first because its reset boundary spans every capability; moving it
without explicit child reset contracts would merely relocate the broad coupling.

Each extracted capability owns its intent, busy claims, request freshness,
command validation, readback and reset. A new extraction requires an independent
selection, pagination, timer, stale-write or failure lifecycle; file size alone
is not a reason. Session changes invalidate every protected capability before
new data can commit.

## Query Isolation

A cloud-identity Console reads Workspace list, overview and detail through
`/api/v2/workspaces` and the Workspace owner. The identity-specific DTO validator
refuses the other owner's projection in both directions. Cloud access uses the
owner's returned URL and facts. The legacy credential, renewal and budget
controllers are gone with the routes they addressed: the Console reads the
owner's own application credential, manual renewal, subscription and transaction
surfaces instead. Missing owner maintenance routes remain a [roadmap gap](../roadmap.md#workspace-key-and-customer-read-boundaries).

Gateway Account Read's wallet projection follows the same baked identity as the
reader: a cloud build commits the Gateway owner's envelope, a legacy build the
retained Sub2API envelope, and the apply guard refuses the other identity's
answer. Under the cloud identity, account usage, balance history, the Gateway
endpoint, personal Keys, groups and per-Key usage also read `/api/v2/*` BFF
routes; Billing reads the Gateway owner's transaction and trend routes, and
announcements read the CloudIdentity owner's `/api/v2/announcements*` routes.
The launch flow's own BFF
wallet/catalog read is a separate caller and does not go through Gateway Account
Read. The package pricing catalog and preview are
withdrawn: no owner publishes a current price or a preview, the cloud launch surface prices
through the Resource Catalog quote, and a launch surface that presents an
accepted operation's own terms does not price one.

### Identity Fences & Delegated Customer Reads

- **Build-time Identity**: the published image builds and labels one identity (`VITE_CONSOLE_IDENTITY=cloud`, image label `opl.cloud.console-identity`) and the Console bundle reads no identity argument: there is one track, the BFF's `/api/v2/*` surface. There is never runtime identity switching, cookie translation or catch-and-retry fallback to an alternate owner. The identity is an image fact — an installation reads the label instead of inferring the track — and no owner serves the `/api/*` surface any more.
- **Envelope Guard**: Responses commit only when `source` matches the active caller (`gateway`, `ledger`, `workspace`, `tenant`, `console-bff`). Missing/unavailable owners surface explicit `{ status: "unavailable", available: false }` envelopes rather than zeroed values.
- **Delegated Reads**: Gateway Key CRUD (delegated custody) retains live CloudIdentity proof + reciprocal mapping checks. The Gateway balance history and the public Gateway endpoint are no longer transitional: a cloud build reads both from the Gateway owner. The announcements are the CloudIdentity owner's, and the personal billing history of a retired account has no owner that serves it, so the cloud build refuses that read with `historical_billing_not_served` instead of asking a route that no longer exists.
- **Retired Routes**: The legacy Workspace renewal, runtime-status, Gateway-budget, runtime credential and launch list/detail routes are gone with the service that served them, and no owner publishes them. The platform operator's account-level wallet adjustment is gone for the same reason: it had no Cloud BFF route and the cloud track refused it by name. The tenant administrator's wallet adjustment on the owner's own command stays.

A response commits only for its current Session, route and request generation.
Pagination parameters and source identity must match.
Independent sources settle independently: Runtime failure cannot replace
Workspace detail; Usage failure cannot hide a valid Summary; operator resource
page and selected Workspace detail settle independently.

| Query owner | Scope and completion |
| --- | --- |
| Customer Workspace Read | Overview, list, detail and Billing terms; owns the monotonic detail projection lease and committed page |
| Gateway Account Read | Wallet, monthly account usage, endpoint and 20-item balance-history pages; a failed page never advances the committed page |
| Gateway Usage | Searchable/paginated Key query, independently selected Key, period/committed Usage page and separate Usage/Summary generations; only authoritative single-Key absence clears an established selection |
| Billing / Receipt | Ledger list/detail, selected Receipt and opaque cursor stack; Overview requests 3 without adopting Billing cursor state, Billing requests 20 |
| Workspace Settlement Trend | One owner read of the fixed 14-day Workspace wallet-movement window; Console renders the returned days and totals without re-bucketing, keeps unconfirmed, in-flight, unattributed and out-of-window counts separate from them, and presents an incomplete window as its confirmed part instead of a zero or absent charge |
| Operator Resource Read | Resource page and selected Workspace detail; each projection has independent identity/freshness and failure settlement |

The root owns no Workspace Budget lease: the budget controller and the legacy
renewal readback went with the routes they addressed, and the Workspace
subscription panel drives the owner's own quote-based renewal instead. The
remaining Workspace lookups are thin API adapters used by each owning command,
not another Workspace state owner.

Gateway Usage derives the selected identity from its current Key object. Key
search and pagination only choose candidates; they cannot change the active
Usage range. Explicit Key selection or period changes hide
the old range and load Summary and Usage separately. Page refresh confirms the
selected Key through single-Key readback, then loads Summary and Usage page 1.
An authoritative `404` clears the selection; transient failure retains its
identity but hides stale results. Each source retries independently, and Usage
pagination commits its new page only after an identity-matching success,
without reloading Summary. Search explicitly submits, starts at page 1 and
retains its query across pagination; late dialog responses cannot change the
committed range. An initial authoritative empty collection leaves no selection
and does not request Usage.

`customer-experience-model.ts` and `workspace-experience-model.ts` own pure,
exact presentation mappings. Unknown values remain unconfirmed and unavailable
values remain unavailable. Presenters do not decode APIs, calculate billing,
poll, retain Secrets or own command state. Workspace and Gateway Usage page
components compose these projections; `CustomerPages` remains their route
composition layer.

The CP image-policy, replacement-preview and replacement-result reads are gone
from Console API adapters and from the BFF, together with the image activation
and replacement command controllers and controls. The CP operator reads and the
CP policy-activation writer went with the retired service, so no Console surface
exposes an image action or read; the [image lifecycle](workspace-images.md)
owns what the Fabric owner still does.

## Commands And Authoritative Completion

Unresolved same-input mutations retain their idempotency identity across response
loss. Typed response identity and the capability's authoritative completion must
both match before clearing an intent. This browser rule does not imply that every
backend command implements server-side replay.

| Command owner | Required completion |
| --- | --- |
| Workspace Launch | Stable input/key, zero or one recoverable operation, bounded polling, then authoritative paged Workspace confirmation before navigation; `manual_review`, terminal and refunded results stop polling |
| Workspace Delete | The Workspace owner's deletion read proves final absence; no refund or wallet conclusion is inferred |
| Workspace Renewal | The owner's subscription read and its quote-based renewal answer agree on the Workspace and the renewal state; command scheduling and lifecycle projection remain separate |
| Operator Account | Provision/disable/purchase-eligibility response and authoritative paged Account projection match target identity and fields |
| Wallet Adjustment / Recovery | Typed wallet operation reaches terminal or manual review and its operation/account readback is refreshed |
| Operator Announcement | Create/publish/withdraw response and operator collection agree on identity, content, schedule and target state |

The table describes the commands the Console issues to the owners. Cloud-identity Workspace
creation uses the BFF quote/original-operation path and owner readback described
in the [delivery-chain reference](agent-package-runtime-webui-chain.md); its
unimplemented maintenance actions do not use another owner's command as a
fallback.

Launch forces `autoRenew=false` for `resourceBillingMode=none`. Its hook and
focused model own polling limits; the browser never reconstructs the server
stage machine. Delete and the manual renewal keep independent intents, busy and
freshness state. Route changes invalidate pending completions without discarding
unresolved per-Workspace intents; Session replacement clears them.

Launch confirmation takes the amount due from `selectedPrice`, not the catalog
component preview. Confirmed entitlement mode requires zero due; billed mode
requires a positive due amount. Missing or contradictory input cannot submit.
Unknown results, ambiguous recovery operations or missing success identity
retain the original intent and offer status recheck, not another purchase.

Operator announcement claims survive route exit until their request settles;
route and Session generations reject stale completion. Views retain dialog and
draft fields only. Wallet Adjustment receives the narrow Account refresh port
and does not acquire Account lifecycle state.

## Customer Announcement Receipts

Customer announcements have a separate owner from operator content mutation.
Overview reads page 1 with 3 items; the list reads page 1 with 20. A receipt must
name the requested announcement and carry a valid RFC3339 `readAt`. Once accepted,
it completes the intent and projects the announcement as read for that Session.
A later GET failure preserves that fact. Absence from a bounded active collection
is valid, but a visible `read=false` conflict cannot commit.

Per-announcement unresolved intents, one active claim and scope generations are
owned by `useCustomerAnnouncementController`. Session reset clears them and
replaces the claim namespace, so an old `finally` cannot release a new claim.

## Ephemeral Workspace Credentials

`WorkspaceApplicationCredentialsPanel` reveals an application credential through
the owner's own command (`POST /api/v2/workspaces/{workspaceId}/application-credentials/reveal`).
It owns the busy state, the request generation and the 60-second lifetime: a
scope change hides the old value immediately, abort cleanup prevents a late
completion from restoring it, and unmount clears the value and the clipboard
timer. Only an identity-matching owner response can reveal it. Clipboard is a
transient interaction; raw values never enter browser storage, logs, receipts
or ordinary persisted state.

The legacy Runtime credential controller, the Workspace Gateway Key secret and
the password-rotation command are gone with the routes they addressed, and their
worker and original operator retry went with the retired Control Plane service.
Native credential reveal does not provide password rotation. Gateway Key CRUD
remains with its own panel because its pagination and mutation lifecycle differ.

## Verification Sources

Pure models and `tests/ui/*controller-model.test.ts` cover identity, intent and
freshness decisions. The corresponding browser tests verify navigation,
response loss, independent failures, credential cleanup and real rendered
consumers.
Use [the developer guide](../../DEV_GUIDE.md) for the current local commands.
