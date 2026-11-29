# Workspace Runtime Access

This page contains the current implementation facts and the target boundary:
Serve owns application route selection and access, and its access data plane is
the only route that serves a Workspace application.

## Selected Application Access

New installations resolve the selected application deployment independently of
the original resource Launch. `currentApplication` reports that generation's
live readiness and declared entry; `applicationInstallation` separately reports
pending or failed default installation. A ready application without a declared
web entry does not show an Open action. Fabric read failure cannot replay a
previous ready observation. Serve owns the current route binding and access
data plane.

The access gate that admitted a request only while the Workspace row still
agreed with the Launch that created it lived in the retired Control Plane
service, so no native owner holds that comparison today. Serve's access entry
resolves against its own confirmed binding and the Workspace owner's
entitlement verdict instead.

A declared public entry uses the application's own origin and root path. Serve's
access data plane does not route a generic application through OPL App's `/w`
cookie proxy or transfer management credentials. The application owns its
sessions, assets, APIs and streaming behavior; stable DNS/TLS/Ingress and real
browser qualification are Instance obligations. `cloud_private` does not
expose an anonymous public URL.

The origin is one hostname per (Workspace, application) pair, derived from the
binding identity rather than allocated:

```text
<dnsIdentity>-<label>.<OPL_WORKSPACE_APPLICATION_DOMAIN>
```

`label` is the first 12 hex characters of the SHA-1 over the null-separated
parts `"workspace-application-origin"`, the Workspace id and the application id.
`dnsIdentity` is the Workspace id itself for a DNS-safe identity, and
`w-<32 hex>` for a native `workspace_<32 hex>` identity, whose label then
carries an `n` marker (`w-<32 hex>-n<label>`) so the native namespace cannot
collide with an already published hostname.

`OPL_WORKSPACE_APPLICATION_DOMAIN` is its own installation value, not an
inference from `OPL_WORKSPACE_DOMAIN`. Which domain the origins sit under decides
which DNS record and which certificate the installation must hold, so making it
explicit keeps an installation requirement from hiding behind an inference. An
installation that publishes no such domain has no application origins, and every
binding keeps the retained path-based entry.

The origins deliberately sit **one label under the zone** rather than under the
Workspace host. A public DNS proxy's free edge certificate covers a root domain
and its first-level subdomains, so a first-level layout needs no origin-side
certificate at all; a second-level layout would require both a paid edge
certificate and a purchased certificate on the load balancer. Because the proxy
terminates TLS for these names, the origins carry no Ingress TLS entry.

`contracts.WorkspaceApplicationOriginHost` and
`contracts.ParseWorkspaceApplicationOriginHost` in
`packages/contracts/go/workspace_application_origin.go` are the pair that owns
this shape, and Serve's `services/serve/internal/delivery/routeorigin.go` uses
them. Routing reads the Workspace identity out of the name,
so it needs no allocation table and no second writer. The application part is
then confirmed against the Workspace's current binding: a name that no longer
matches belonged to a superseded application and answers `410`
`workspace_application_origin_retired`, so the previous application's service
worker or browser storage cannot act on its replacement. A compatible update
keeps the same application identity and therefore the same origin, which is what
lets a visitor's session survive an update.

A binding origin belongs entirely to its application. The request is dispatched
before the management route table, so this server's own routes never answer on
an application host. Only platform credentials are removed from the forwarded
request (`opl_session`, `opl_console_session`, `opl_ws_active`,
`opl_ws_session_*`, and the `X-OPL-CSRF`
headers); the application keeps its own `Authorization` header and cookies. On
the response side the application may set whatever cookies it needs, but a
`Domain` attribute is removed so a cookie cannot widen onto a sibling binding or
onto the Console's origin.

Serve's access entry resolves a request in one order, and entitlement is the
first thing it may refuse on. It names the Workspace from the origin, then asks
the owner's entitlement verdict, and only then reads the binding and the
runtime-instance row. The verdict is one of `unverified`, `permitted` or
`closed`, and it is the entry's only entitlement input: Serve reads no
subscription term, stores no copy of one and compares no deadline, so it cannot
become a second authority for expiry.

A `closed` verdict answers `403` `workspace_application_entitlement_closed`, on
the application origin and on the retained path entry alike. A verdict this
build does not name — an empty answer, a misspelling, or a value an owner adds
later — and a verdict the entry could not read at all answer `503`
`workspace_application_entitlement_unavailable`; an owner answer Serve cannot
interpret is never passed through as permission. `unverified` and `permitted`
both proceed, which is the posture the entry has always run in; whether an
unanswered Workspace may be served is an owner decision that this page records
rather than settles. An entry wired to no verdict source resolves on binding
readiness alone and logs that once at startup, so the gap is visible in the
process log instead of being implicit in the resolve path.

This stage is what makes "an expired Workspace is refused at access" executable
at all. It is not expiry enforcement by itself: whether a Workspace ever
reaches `closed` depends on the owner's renewal sweep reaching the data plane,
and that link is not built yet.

The proxy states the external origin itself: `X-Forwarded-Host` from the request
and `X-Forwarded-Proto` from the installation's TLS fact. A client-supplied value
is overwritten, because an application that builds absolute redirects or cookie
domains from these headers must not be steerable by its caller.

The external scheme is read from the installation's own `OPL_PUBLIC_URL`, which
Serve reads at startup. The in-cluster hop is
plain HTTP behind the instance's TLS terminator, so a request cannot report the
external scheme; stating it once means the published entry URLs and the forwarded
header cannot disagree. An installation that declares no usable `OPL_PUBLIC_URL`
publishes no address at all: Serve records the delivery as running but not open
rather than publishing an address that cannot resolve.

An installation whose `OPL_WORKSPACE_DOMAIN` is absent, or a binding whose
Workspace identity cannot form a DNS label, has no derivable origin. Such a
binding keeps the retained path-based entry below instead of an address that
cannot resolve.

Only a declared OPL runtime profile enables OPL password and Gateway controls.
It uses username `opl`, `/run/secrets/opl_webui_password`,
`/run/secrets/webui_session_secret` and its declared Gateway Key file. Retained
accepted commands preserve their frozen credential identity and proven source.
The service that constructed ordinary image-update or reinstall commands is
gone, so no owner constructs them today.
The legacy password-rotation creator and its Console action are removed. Already
accepted credential deployments retain their frozen successor identity and data
binding and the shared worker. Fresh legacy Workspace-Key
rotation acceptance and its store claim are also removed. The original rotation
POST only resumed a persisted operation with its original identity; confirmed
absence returned HTTP 410. No accepted rotation can still create a successor from
the selected application, revision, resources and data; the constructor, the
frozen child claim and the parent's Key/receipt closeout leave with the rotation
command. The accepted rotation operations stay readable as history.
HTTP 202 means the operation is pending, not that a new password is already in
use. Console keeps read-only pending refresh, drops revealed credentials when the
selection changes and keeps passwords only in component memory. Native credential
reveal does not provide password rotation.

Native credential reveal carries its existing short-lived Workspace authorization
context through Serve only to Fabric's resource read. CloudIdentity permits that
continuation only for the Fabric audience, the same Workspace and the same live
owner session, scope and permission version. Fabric independently checks its
persisted resource-set ownership. A standalone interactive `observeResources`
request is refused; a historical deployment grant cannot authorize a reveal.
The execution adapter receives the live session without the reveal context.

## Full Launch Access

The Tencent/TKE adapter access path is:

```text
Browser
  -> configured Instance Workspace domain
  -> shared CLB / TKE Ingress
  -> Serve access entry
  -> Fabric-created per-Workspace ClusterIP Service :3000
  -> Workspace runtime
```

Serve's access entry resolves the Serve-owned committed binding and forwards
only to that ready target. For Runtime status and authorized repair readback, a
provider may report only the
observed `ServiceName` when this installation publishes the entry. A
provider-published `URL` remains a runtime observation, not a second route
authority. Runtime identity, health, entitlement and credential checks still
apply; `unready` stays unready, and an absent Runtime gains no entry.

The current Workspace Runtime compatibility boundary fixes the internal WebUI
port at `3000`. `opl-cloud-workspace-runtime-abi-contract.json` is its versioned
cross-module owner; both Fabric adapters project the fixed value through named
constants. The ABI is not an environment
override, an Instance-selectable option, an installation default, or a separate
feature lane. The contract still declares a `control_plane_proxy_target`
projection, but no Control Plane proxy remains to project it.

Cloud requires the Instance to supply `OPL_WORKSPACE_DOMAIN`; the Tencent/TKE
startup fails closed when it is absent. There is no access-domain
fallback in current source. The `.cn` Kubernetes label and annotation keys are
persisted metadata identifiers rather than access domains; they require owner
inventory and a bounded metadata namespace migration instead of a mechanical
`.com` replacement.

`/w/<workspaceId>/` selects a Workspace from the URL, and a per-binding
application origin selects the Workspace and the application together. A
request that names neither is refused. Serve strips the platform cookies
(`opl_session`, `opl_console_session`, `opl_ws_active`, `opl_ws_session_*`) and
the `X-OPL-CSRF` headers from the forwarded request; nothing writes
`opl_ws_active` any more, and the cookie was never an authentication
credential. Serve forwards traffic only after the confirmed binding names a
ready runtime instance.

Access uses the current paid entitlement. After renewal, its period is accepted
only from the original-period committed renewal and exact debit confirmation,
with the same account, owner and resources. The immutable initial Launch record
is not rewritten. An existing proxied connection rechecks entitlement at its
paid-through boundary: a confirmed renewal extends the connection's deadline;
unpaid, deleted or unconfirmed access closes it. Runtime suspension and recovery
remain Fabric operations described in the lifecycle implementation reference.
Whether the Workspace owner's renewal sweep must be running for that verdict to
stay current is not settled by this page and is not asserted by current source;
it needs an owner decision before it can be called a precondition.

Fabric runs the Workspace image in `cloud` deployment mode with `password`
authentication. Fabric derives the runtime password and session secret from a
stable per-Workspace credential seed. Tencent/TKE stores them in a Kubernetes
Secret; `local-docker` stores immutable versions under a protected host-owned
root and mounts only the selected version read-only into the Runtime.
The service that resolved the target Workspace's persisted `workspaceApiKeyId`
and handed the Key transiently to Fabric is gone; the native credential path is
the Workspace owner's `RevealWorkspaceApplicationCredentials`, which authorizes
every explicit reveal against the live identity owner and asks Serve for the
current application's installed credential. Fabric writes or rotates a deterministic
Workspace-scoped secret bound to account, Workspace, Key ID, and fingerprint,
and records only its ref, version, and fingerprint. Existing
account-scoped Secrets remain read-compatible; an already accepted rotation no
longer finishes the replacement binding. Ordinary reads never infer scope from Workspace
count or Key name.
Ordinary runtime status is non-secret. The dedicated owner-only POST reveals the
password transiently; the legacy password-rotation command is removed. No owner
persists the password, and Console retains it only in Workspace detail
component memory. A Workspace image candidate
combines exact `one-person-lab-app`, active-shell, and Framework revisions. The
Workspace owner publishes that image independently; an instance pins its
immutable `repository@sha256` alongside the OPL Cloud product release. The Cloud
product release does not build, publish, or promote an instance Workspace image.
Deployment acceptance requires the exact Ready-Pod `imageID`. A configured
digest, placeholder or local timestamp does not substitute for that readback.
Retained Instance evidence is reported only in [status](../status.md).

Serve's access entry carries Workspace HTML, API, and WebSocket traffic, so its
availability is coupled to every Workspace connection. It selects the Runtime
Service; the Runtime owns password validation, its authenticated session, and
WebSocket access. A 2xx/non-empty-page check proves routing only; acceptance
requires an authenticated Workspace session and the exact Ready-Pod `imageID`
readback described above.

The operator-provisioned Pilot retains this single shared entry. Revisit a
dedicated Workspace Router when measured connection load or CLB rule limits
require a separate scaling owner.

## Local-Docker Routing

`OPL_FABRIC_LOCAL_DOCKER_PUBLISH_HOST` chooses the Docker published-port bind
address; `OPL_FABRIC_LOCAL_DOCKER_HOST` chooses the host used for Runtime URLs
when Docker reports a loopback, unspecified or empty HostIP. The portable
environment example supplies both explicitly. The adapter otherwise defaults
the publish address to the configured Runtime host. Neither value changes the
fixed internal port or bypasses Runtime readiness.

Runtime readback verifies the persisted operation and live container identity.
For retained failed `local_docker_runtime_readback_mismatch` operations, the
current read engine additionally requires exact Service name, image, username,
credential status/version and Secret ref before recovering the binding. This
is a read-only persisted-data constraint, not a second creation or mutation
entrypoint.

The operator network-recovery command and its Fabric
client adapter are gone with the retired Control Plane service. Fabric's
provider-owned network operations and
strict Runtime network-membership readback remain; a missing gateway binding
continues to fail readback rather than triggering an implicit repair.

The customer Launch readback publishes `provisioningMode` from the persisted
operation as `full` or `resource_only`. Readback consumers must use that owner
fact to distinguish purchase resources from a separately installed application;
an empty Launch key, service name or URL does not establish its mode.
The application-backed runtime readback also publishes the Fabric owner's
`entry` observation. Instance consumers select the application workload from
that service identity, instead of reusing a service name from the resource Launch.
