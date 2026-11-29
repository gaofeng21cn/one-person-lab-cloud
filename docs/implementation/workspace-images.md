# Workspace Image Lifecycle

This reference owns the Workspace image-release catalog, the historical
image-operation decoding that did not survive, and Fabric's image-replacement
and node-cache behavior. See
[status](../status.md#current-capability-baseline), [runtime access](workspace-runtime-access.md)
and [launch recovery](workspace-launch-recovery.md).

## Retired Paths And Historical Decoders

- **Retired**: The Control Plane's runtime image-replacement creation, preview,
  dispatch and retry worker (`OPL_WORKSPACE_RUNTIME_IMAGE_REPLACEMENT_WORKER_ENABLED`),
  its admin policy activations
  (`POST /api/operator/workspace-image-release-activations`), its
  replacement-history GETs, its operator image-policy read
  (`GET /api/operator/workspace-runtime-image-policy`) and their Console/BFF UI
  controls are gone with the retired service.
- **Historical Decoders**: The strict decoding of historical `started` image
  operations that let resource reconciliation and the original Launch recovery
  respect frozen replacement digests lived in the retired service directory
  (`workspace_runtime_image_history.go` and `workspace_image_release_policy.go`),
  so no native owner holds that decoding today.
- **Live Catalog**: `OPL_WORKSPACE_IMAGE_RELEASES_JSON` is the approved immutable
  Workspace image release catalog, and the Fabric owner reads it
  (`packages/contracts/go/workspace_image_release.go`).

## Fabric Replacement Capability

Fabric retains its typed replacement API, operation CAS (`resourceVersion` on TKE
`workspace` Deployment containers), provider-mutation journal, locks and owner
readback (`ObservedGeneration` + Ready Pods matching the target digest). Image
replacement reuses existing Compute/CBS/Attachment/Secret/URL identities and reads
back uncertain RPC responses from the original journal before any new action.

## Node Cache Retirement (`opl-node-image-retire`)

The portable Cloud image includes `opl-node-image-retire` for bounded containerd
CRI digest cleanup run by Instance short-lived maintenance Pods (mounting only the
containerd socket): it inspects all active/exited containers, protects pinned
and Instance-protected aliases, executes single-digest `RemoveImage` (never global
prune) and verifies image absence via readback before recording receipts.
