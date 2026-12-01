# Product Release Operations

OPL Cloud owns reusable source, contracts, forward automated Releases, in-console
self-update delivery and customer-business diagnostic validators/custody.
`opl-instance-medopl` owns concrete installation profiles, Secrets, TKE
deployment, rollback and installation receipts. See
[Installation](../installation.md), [Architecture](../architecture.md) and
[Status](../status.md).

## Forward Automated Release Pipeline

Merging delivery-path changes into `main`, pushing a `v0.*` tag, or dispatching
`.github/workflows/release-opl-cloud-image.yml` executes a single forward
pipeline with zero manual Run-ID copying and zero version-bump commits back to
`main`:

1. **`plan`**: Resolves exact source SHA and determines target tag (`inputs.version`,
   pushed tag, or next `v0.1.(max_tag+1)` computed read-only from existing Git tags).
2. **`build_platform` (`linux/amd64` + `linux/arm64`)**:
   - Builds Console SPA (`apps/console-ui`), embeds `dist/` directly into
     `opl-cloud` via `-tags embed_console_ui`, stamps `ProductVersion`,
     `ProductSourceSHA`, and `ProductBuildType=release` via `-ldflags`, and
     publishes immutable platform OCI digests + portable single-binary tarballs
     `opl-cloud-linux-{amd64,arm64}.tar.gz`.
3. **`assemble_bundle`**: Seals the multi-arch GHCR index digest, portable
   installation scripts (`compose.cloud.yaml`, `opl-cloud-entrypoint.sh`,
   `install.mjs`), embedded-UI binary tarballs, `opl-cloud-release.json`
   (schema v5), and `SHA256SUMS`, and runs offline bundle installability dry-run.
4. **`clean_host_qualification` (`local-v2`)**: Exercises native owner stores,
   HTTPS Console access, restart continuity and delete/replay (`LOCAL_NO_CHARGE`,
   `p0Ready: false`) directly against the exact assembled OCI index digest.
5. **`publish`**: Promotes immutable GHCR tags (`:v0.x.y` + `:latest`), creates/updates
   the GitHub Release (`--latest`) with portable assets + single-binary tarballs +
   `SHA256SUMS`, emits OIDC release attestations and standard `opl.release-receipt.v1`.
6. **`release-opl-cloud-public-readback.yml`**: Runs automatically after
   `Release OPL Cloud` completes, warming the Sigstore TUF verifier serially once
   before parallel verification so anonymous GHCR, GitHub Release asset, and
   attestation checks do not flake on concurrent TUF initialization.

### Retired Reverse-Gated Release & Compatibility Workflows

- Public Cloud Releases no longer block on private `opl-instance-medopl`
  `deployment_verified` receipts. Instance rollout is a clean downstream
  consumer of published `release_tag` Releases (or ad-hoc `candidate_receipt_b64`
  pre-release overrides).
- `.github/workflows/build-opl-cloud-candidate.yml` remains available strictly for
  ad-hoc pre-merge branch Candidate builds (`github.sha == inputs.product_sha`).
- `.github/workflows/daily-release.yml` remains as a thin compatibility entrypoint
  for scheduled/fleet continuation (`opl-release`), routing directly to forward
  `Release OPL Cloud` status/dispatch without awaiting Instance approval.

## In-Console Self-Update & Rollback (Dual-Mode)

Platform administrators (verified via CloudIdentity `operatorPrivilegeAction`)
manage version inspection, one-click upgrades, restarts, and rollbacks from the
Admin Console topbar `AdminVersionBadge` (`/api/v2/admin/system/*`):

1. **Docker / Single-Host (`OPL_SYSTEM_UPDATE_MODE=in_place`)**:
   - `opl-cloud-entrypoint.sh` seeds and executes the active binary on persistent
     storage (`/var/lib/opl/bin/opl-cloud`), preserving upgrades across container
     recreation while advancing automatically when a newer container image ships.
   - `POST /api/v2/admin/system/update` and `rollback` download the matching arch
     tarball solely from GitHub release hosts, verify `SHA256SUMS`, atomically
     swap `$OPL_SYSTEM_BIN_DIR/opl-cloud` via same-filesystem `os.Rename` (keeping
     `.backup`), and let `POST /api/v2/admin/system/restart` exit cleanly (`os.Exit(0)`
     after 500ms) so Docker `restart: unless-stopped` brings up the updated process.
2. **Managed TKE Cluster (`OPL_SYSTEM_UPDATE_MODE=github_workflow`)**:
   - Pod containers preserve `automountServiceAccountToken: false` (zero cluster RBAC).
   - BFF uses optional scoped Secret `OPL_INSTANCE_UPGRADE_TOKEN` to dispatch
     `install-upgrade.yml` on `OPL_INSTANCE_UPGRADE_REPO` with `release_tag` and
     surfaces live workflow status/link in the Console popover.
3. **Readonly Fallback (`OPL_SYSTEM_UPDATE_MODE=readonly`)**:
   - Surfaces version notifications, release notes, and an exact copyable CLI
     command without mutating runtime binaries or dispatching workflows.

## Candidate, Instance Profile And Receipt Boundary

1. **Release / Candidate Bundle**: Binds exact Git SHA, tree hash, multi-arch OCI
   digests, portable install assets, embedded-UI binary archives, and `SHA256SUMS`.
2. **Instance Profile**: Supplied solely by the target Instance repo (non-secret
   provider, resource, database, storage and Secret-reference declarations). Cloud
   never reads Instance Secret values, DSNs, kubeconfig or cluster config.
3. **Receipts**: Instance validates installation against its profile and emits
   redacted installation/profile-digest receipts for audit custody; Cloud never
   requires Instance credentials or private network access during publication.

## Workspace Deletion Diagnostics And Evidence Custody

Cloud owns customer-deletion diagnostic tooling and final redacted custody while
Instance workflows provide bounded read-only transport in protected clusters:

| Tool (`tools/*.ts`) | Purpose | Safety Fence |
| --- | --- | --- |
| `workspace-fabric-dispatch-error-readback.ts` | Classify Fabric dispatcher `kubectl logs --timestamps` UTC excerpts against bound operation | Fails closed on symlinks; `unknown` / `blocked` never imply deletion or refund |
| `workspace-compute-live-readback.ts` | Inspect live `GET /fabric/compute-allocations/{id}/destroy-status` (Machine then CVM) | Never mutates resources or writes journals; `SHUTDOWN`/`MANMADE` stays present |
| `workspace-compute-destroy-journal.ts` | Query Fabric domain operation journal bound to pinned container `DATABASE_URL` | Diagnostic readback only; v1/v2 decoders stay strict |
| `workspace-compute-detach-reconciliation.ts` | Execute explicitly authorized `POST .../reconcile-prepaid-detach` for stuck prepaid detach | Permanent DB one-send fence per destroy; replays read only |

Protected Instance handoff artifacts (`cloud-workspace-compute-readback-handoff-*`)
are validated and retained by `.github/workflows/workspace-compute-readback-handoff.yml`.
Optional CloudAudit correlation (`include_provider_audit`) reads only bounded
`LookUpEvents` for the frozen cluster/Machine/window and never clears a send fence.

## Cloud Agent WebUI Build Input

`.github/workflows/build-cloud-agent-webui.yml` builds `webui/cloud-agent` at an
exact `product_sha` into multi-arch images under `ghcr.io/<owner>/opl-cloud-agent-webui`
and emits `cloud-agent-webui-<sha>-<attempt>` artifacts (per-platform child digests
are fixed as Build inputs).
