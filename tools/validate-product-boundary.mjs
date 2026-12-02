import { readdir, readFile } from "node:fs/promises";
import YAML from "yaml";

import { assetNames } from "../deploy/portable/installer-manifest.mjs";

const root = new URL("../", import.meta.url);
const workflowRoot = new URL(".github/workflows/", root);
const contract = JSON.parse(await readFile(new URL("packages/contracts/opl-cloud-distribution-contract.json", root), "utf8"));
const distribution = contract.distribution;
const publication = distribution.publication;
const readbackContract = distribution.publicReadback;
const allowedWorkflows = new Set([
  "build-cloud-agent-webui.yml",
  contract.candidate.workflow.split("/").at(-1),
  "clean-host-qualification.yml",
  "cloud-business-readback.yml",
  "codeql.yml",
  "composed-backend-runtime-gate.yml",
  "daily-release.yml",
  "pull-request-ci.yml",
  "qualification.yml",
  distribution.workflow.split("/").at(-1),
  readbackContract.workflow.split("/").at(-1),
  "whitepaper.yml",
  "warm-ci-caches.yml",
  "workspace-compute-readback-handoff.yml"
]);

const workflowNames = (await readdir(workflowRoot)).filter((name) => name.endsWith(".yml"));
// A second build workflow bypassed the Candidate guard once (an actor-pinned,
// single-branch bridge). Keep exactly one Product-image build entry. The separate
// WebUI input below must not become another Product builder or deployment lane.
const buildWorkflows = workflowNames.filter((name) => name.startsWith("build-opl-cloud"));
if (buildWorkflows.length !== 1 || !contract.candidate.workflow.endsWith(`/${buildWorkflows[0]}`)) {
  throw new Error(`exactly one Cloud build workflow is allowed: ${buildWorkflows.join(",") || "none"}`);
}
const unexpectedWorkflows = workflowNames.filter((name) => !allowedWorkflows.has(name));
if (unexpectedWorkflows.length > 0) {
  throw new Error(`unexpected Cloud workflow: ${unexpectedWorkflows.join(",")}`);
}

// The reused publisher credential has broader permissions than these reads
// require. Keep every reference behind the existing main-only owner gate and
// its exact protected environment; never expose it to Candidate or PR jobs.
const credentialEnvironments = {
  "cloud-business-readback.yml:readback": "cloud-business-qualification",
  "workspace-compute-readback-handoff.yml:admission": "cloud-release"
};
const workflows = new Map();
for (const name of workflowNames) {
  const workflow = YAML.parse(await readFile(new URL(name, workflowRoot), "utf8"));
  workflows.set(`.github/workflows/${name}`, workflow);
  if (JSON.stringify(workflow.env || {}).includes("secrets.OPL_GITHUB_RELEASE_ADMIN_TOKEN")) {
    throw new Error("Cloud publisher credential cannot be exposed at workflow scope");
  }
  for (const [id, job] of Object.entries(workflow.jobs || {})) {
    if (!JSON.stringify(job).includes("secrets.OPL_GITHUB_RELEASE_ADMIN_TOKEN")) continue;
    const environment = credentialEnvironments[`${name}:${id}`];
    const manualGate = "${{ github.ref == 'refs/heads/main' && github.actor == github.triggering_actor && (github.actor == github.repository_owner || github.actor == 'RenDeHuang') }}";
    if (!environment || job.environment !== environment || job.if !== manualGate) {
      throw new Error(`Cloud publisher credential requires its protected environment and owner gate: ${name}:${id}`);
    }
  }
}

const webuiWorkflow = workflows.get(".github/workflows/build-cloud-agent-webui.yml");
const webuiJob = webuiWorkflow.jobs?.artifact;
const webuiCommands = (webuiJob?.steps || []).map(step => step.run || "").join("\n");
if (JSON.stringify(Object.keys(webuiWorkflow.on || {})) !== JSON.stringify(["workflow_dispatch"]) ||
    JSON.stringify(Object.keys(webuiWorkflow.on?.workflow_dispatch?.inputs || {})) !== JSON.stringify(["product_sha"]) ||
    webuiWorkflow.on.workflow_dispatch.inputs.product_sha.required !== true ||
    JSON.stringify(Object.keys(webuiWorkflow.jobs || {})) !== JSON.stringify(["artifact"]) ||
    webuiJob?.if !== "${{ github.ref_type == 'branch' && github.sha == inputs.product_sha && github.actor == github.triggering_actor }}" ||
    webuiJob?.["runs-on"] !== "ubuntu-latest" || webuiJob?.environment !== undefined ||
    JSON.stringify(webuiJob?.permissions) !== JSON.stringify({ contents: "read", packages: "write" }) ||
    !webuiCommands.includes('git archive "$PRODUCT_SHA" webui/cloud-agent') ||
    !webuiCommands.includes('printf \'BUILD_CONTEXT=%s/webui/cloud-agent\\n\' "$build_context"') ||
    !webuiCommands.includes('IMAGE_REPOSITORY=ghcr.io/%s/opl-cloud-agent-webui') ||
    !webuiCommands.includes('sha256sum build-metadata.json source.txt index.json amd64.image.json arm64.image.json') ||
    JSON.stringify(webuiWorkflow).includes("secrets.")) {
  throw new Error("Cloud Agent WebUI workflow authority boundary is invalid");
}

const commands = (job) => (job?.steps || []).map((step) => step.run || "").join("\n");
const same = (left, right) => JSON.stringify(left) === JSON.stringify(right);
const releaseWorkflow = workflows.get(distribution.workflow);
const readbackWorkflow = workflows.get(readbackContract.workflow);
const { plan, build_platform: build, assemble_bundle: assemble, clean_host_qualification: qualify } = releaseWorkflow.jobs;
const { ownerJob, concurrencyGroup, unlockedJobs } = publication.serialization;
const publish = releaseWorkflow.jobs[ownerJob];
const readback = readbackWorkflow.jobs?.[readbackContract.job];
const dispatch = releaseWorkflow.on?.workflow_dispatch;
const productSHA = "${{ needs.plan.outputs.product_sha }}";
const assembledDigest = "${{ needs.assemble_bundle.outputs.image_digest }}";
const imageRepository = "ghcr.io/${{ github.repository }}";
const manualCleanHostSkip = "github.event_name == 'workflow_dispatch' && needs.plan.outputs.skip_clean_host == 'true'";
if (!same(Object.keys(releaseWorkflow.jobs).sort(), [...unlockedJobs, ownerJob].sort()) ||
    !same(releaseWorkflow.on?.push?.branches, ["main"]) || !same(releaseWorkflow.on?.push?.tags, ["v0.*"]) ||
    !dispatch?.inputs?.version || !dispatch?.inputs?.ref || dispatch?.inputs?.skip_clean_host?.default !== false ||
    plan?.outputs?.product_sha === undefined ||
    !same(build?.needs, ["plan"]) || !same(assemble?.needs, ["plan", "build_platform"]) ||
    !same(build?.strategy?.matrix?.include?.map(row => row.platform), distribution.platforms) ||
    !same(qualify?.needs, ["plan", "assemble_bundle"]) ||
    qualify?.uses !== "./.github/workflows/clean-host-qualification.yml" || qualify?.with?.mode !== "local-v2" ||
    qualify?.with?.ref !== productSHA || qualify?.with?.cloud_image_ref !== `${imageRepository}@${assembledDigest}` ||
    !same(publish?.needs, ["plan", "assemble_bundle", "clean_host_qualification"]) ||
    publish?.environment !== "cloud-release" ||
    !publish?.if?.includes(`needs.clean_host_qualification.result == 'success' || (${manualCleanHostSkip})`) ||
    publish?.concurrency?.group !== concurrencyGroup || publish?.concurrency?.["cancel-in-progress"] !== false ||
    publish?.permissions?.["id-token"] !== "write" ||
    publish?.env?.PRODUCT_SHA !== productSHA || publish?.env?.DIGEST !== assembledDigest || publish?.env?.IMAGE !== imageRepository ||
    !same(readbackWorkflow.on?.[readbackContract.trigger]?.workflows, [releaseWorkflow.name]) ||
    !same(readbackWorkflow.on?.[readbackContract.trigger]?.types, ["completed"]) ||
    readbackWorkflow.on?.workflow_dispatch?.inputs?.[readbackContract.manualRetryInput]?.required !== true || !readback) {
  throw new Error("Cloud Release forward workflow boundary is invalid");
}
for (const [id, job] of Object.entries(releaseWorkflow.jobs)) {
  if (JSON.stringify(job).includes("OPL_GITHUB_RELEASE_ADMIN_TOKEN") || JSON.stringify(job).includes("deployment_verified")) {
    throw new Error(`Cloud Release must not gate publication on Instance deployment evidence: ${id}`);
  }
}
const planCommands = commands(plan);
const publishCommands = commands(publish);
if (!planCommands.includes('git merge-base --is-ancestor "$product_sha" origin/main') ||
    !planCommands.includes("npm run verify:local -- --group source") ||
    !commands(build).includes("OPL_BUILD_TYPE=release") ||
    !commands(assemble).includes("tools/bundle-installability.ts verify") ||
    !publishCommands.includes("validateLocalV2ReadyReceipt") ||
    !publishCommands.includes('imagetools create --tag "$IMAGE:$VERSION" "$IMAGE@$DIGEST"') ||
    !publishCommands.includes('imagetools create --tag "$IMAGE:latest" "$IMAGE@$DIGEST"') ||
    publishCommands.includes("docker buildx build")) {
  throw new Error("Cloud Release must verify its source and promote only the qualified bundle digest");
}
const readbackCommands = commands(readback);
if (!readbackCommands.includes("gh attestation verify") ||
    !readbackCommands.includes("sha256sum --check --strict SHA256SUMS") ||
    !readbackCommands.includes('imagetools inspect "$IMAGE_REPOSITORY:latest"')) {
  throw new Error("Cloud public readback must verify attestations, checksums and the published image");
}
const candidateWorkflow = workflows.get(contract.candidate.workflow);
const candidateInputs = Object.keys(candidateWorkflow.on?.workflow_dispatch?.inputs || {});
const candidateJobs = Object.keys(candidateWorkflow.jobs || {});
const candidateJob = candidateWorkflow.jobs?.candidate;
const platformBuild = candidateWorkflow.jobs?.build_platform;
if (JSON.stringify(candidateInputs) !== JSON.stringify(["product_sha", "release_tag"]) ||
    JSON.stringify(candidateJobs.sort()) !== JSON.stringify(["build_platform", "candidate"]) ||
    JSON.stringify(candidateJob?.needs) !== JSON.stringify(["build_platform"]) ||
    platformBuild?.if !== candidateJob?.if ||
    [platformBuild, candidateJob].some((job) => job?.environment !== undefined ||
      job?.env?.IMAGE_REPOSITORY !== "ghcr.io/${{ github.repository }}" ||
      JSON.stringify(job?.permissions) !== JSON.stringify({ contents: "read", packages: "write" }))) {
  throw new Error("Cloud Candidate workflow authority boundary is invalid");
}
const platforms = platformBuild.strategy?.matrix?.include;
if (platformBuild["runs-on"] !== "${{ matrix.runner }}" ||
    JSON.stringify(platforms) !== JSON.stringify([
      { arch: "amd64", platform: distribution.platforms[0], runner: "ubuntu-latest" },
      { arch: "arm64", platform: distribution.platforms[1], runner: "ubuntu-24.04-arm" }
    ])) {
  throw new Error("Cloud Candidate requires one native build for each supported platform");
}
// Exact branch heads remain available to write-access collaborators. Main may
// continue a frozen annotated canonical tag with the same source identity.
const candidateGuard = String(candidateJob?.if ?? "");
for (const required of ["github.ref_type == 'branch'", "github.sha == inputs.product_sha", "github.actor == github.triggering_actor"]) {
  if (!candidateGuard.includes(required)) throw new Error(`Cloud Candidate guard is missing: ${required}`);
}
if (candidateGuard.includes("github.repository_owner")) {
  throw new Error("Cloud Candidate guard must not be owner-only; publication already admits a write-access collaborator");
}
// The build guard must not become an actor allowlist of its own. Only the release
// gate may name an actor, and naming one here would silently refuse the
// write-access collaborator this boundary admits while still satisfying the check
// above. This catches a literal account comparison, which the repository_owner
// check cannot see.
if (/github\.actor\s*(==|!=)\s*'[^']+'/.test(candidateGuard)) {
  throw new Error("Cloud Candidate guard must not name an actor; only the release gate may allowlist one");
}
if (!candidateGuard.includes("github.sha == inputs.product_sha || (github.ref == 'refs/heads/main' && inputs.release_tag != '')")) {
  throw new Error("Cloud Candidate must bind either the dispatch head or a frozen main product tag");
}
const candidateCommands = commands(candidateJob);
const platformCommands = commands(platformBuild);
const candidateArtifact = (candidateJob.steps || []).find((step) => step.id === "candidate_artifact");
if (candidateArtifact?.with?.name !== "opl-cloud-candidate-${{ inputs.product_sha }}-${{ github.run_attempt }}") {
  throw new Error("Cloud Candidate artifact locator does not include the workflow run attempt");
}
for (const required of ["docker buildx imagetools create", "tools/cloud-candidate-receipt.ts validate-bundle", "tools/cloud-portable-assets.ts checksums", "opl-cloud-candidate.json"]) {
  if (!candidateCommands.includes(required)) throw new Error(`Cloud Candidate is missing: ${required}`);
}
for (const required of ['git archive --format=tar "$PRODUCT_SHA"', "npm run validate:product-boundary",
  '--platform "$PLATFORM"', "push-by-digest=true", "--provenance=false --sbom=false"]) {
  if (!platformCommands.includes(required)) throw new Error(`Cloud Candidate native build is missing: ${required}`);
}
// The Candidate image is the shipped cloud product: it must bake the cloud
// Console identity explicitly and prove it on the emitted OCI, so a product
// image can never silently install the legacy Console bundle (no "智能体" nav).
if (!platformCommands.includes("--build-arg VITE_CONSOLE_IDENTITY=cloud")) {
  throw new Error("Cloud Candidate must explicitly build the cloud Console identity");
}
if (!candidateCommands.includes('opl.cloud.console-identity"] == "cloud')) {
  throw new Error("Cloud Candidate must read back the cloud console identity from the emitted image");
}

const dockerfile = await readFile(new URL("Dockerfile", root), "utf8");
const baseImages = dockerfile
  .split("\n")
  .map((line) => line.trim())
  .filter((line) => line.startsWith("FROM"));
for (const line of baseImages) {
  if (!/@sha256:[0-9a-f]{64}\b/.test(line)) {
    throw new Error(`release base image is not digest-pinned: ${line}`);
  }
}
const kubectlAmd64 = dockerfile.match(/amd64\)\s*KUBECTL_SHA256="([0-9a-f]{64})"/);
const kubectlArm64 = dockerfile.match(/arm64\)\s*KUBECTL_SHA256="([0-9a-f]{64})"/);
if (!kubectlAmd64 || !kubectlArm64) {
  throw new Error("release kubectl download is not checksum-bound per architecture");
}
if (!/sha256sum\s+-c\s/.test(dockerfile)) {
  throw new Error("release kubectl download is not checksum-verified");
}

const candidateContract = JSON.parse(await readFile(new URL("packages/contracts/opl-cloud-candidate-receipt-contract.json", root), "utf8"));
const candidateReceipt = candidateContract.candidateReceiptV2;
const bundleFormats = contract.bundleFormats;
const currentFormat = bundleFormats?.formats?.[bundleFormats?.current];
const legacyFormat = bundleFormats?.formats?.["legacy-v2"];
if (!currentFormat || !legacyFormat ||
    contract.distribution?.releaseAssets?.$ref !== "#/bundleFormats" ||
    candidateReceipt?.currentPortableAssets?.$ref !== "opl-cloud-distribution-contract.json#/bundleFormats" ||
    !Array.isArray(currentFormat.candidateAssets) ||
    new Set(currentFormat.candidateAssets).size !== currentFormat.candidateAssets.length ||
    currentFormat.candidateAssets.some(name => !/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)) ||
    JSON.stringify(legacyFormat.candidateAssets) !== JSON.stringify(candidateReceipt?.portableAssets) ||
    !candidateCommands.includes("cloud-portable-assets.ts copy-candidate") ||
    !commands(assemble).includes("cloud-portable-assets.ts assemble-release") ||
    !publishCommands.includes("cloud-portable-assets.ts validate-release") ||
    !readbackCommands.includes("cloud-portable-assets.ts release-names") ||
    !readbackCommands.includes("cloud-portable-assets.ts validate-release") ||
    (publish.steps || []).find(step => step.name === "Attest release assets")?.with?.["subject-path"] !== "artifacts/publication/release/*") {
  throw new Error("distribution asset contract must own all bundle producers and consumers");
}
if (candidateContract.schemaVersion !== 2 || candidateReceipt?.schemaVersion !== 2 ||
    JSON.stringify(candidateReceipt?.platforms) !== JSON.stringify(distribution.platforms) ||
    candidateReceipt?.manifest !== "opl-cloud-candidate.json" ||
    candidateReceipt?.checksumManifest !== "SHA256SUMS") {
  throw new Error("Candidate receipt contract boundary is invalid");
}
if (contract.schemaVersion !== 9 || contract.productRepository !== "gaofeng21cn/one-person-lab-cloud" ||
    contract.instanceHandoff?.repository !== "gaofeng21cn/opl-instance-medopl" ||
    contract.candidate?.formalPublication !== false || contract.candidate?.instanceDeployment !== false ||
    contract.portableInstallation?.providerSelection !== "instance_or_installer_owned" ||
    contract.portableInstallation?.composeScope !== "owner_topology_processes_only" ||
    contract.distribution?.publication?.promotionMode !== "forward_build_and_qualified_digest" ||
    JSON.stringify(publication.requiredEvidence) !== JSON.stringify({
      source: ["source_ci"], cleanHost: ["clean_host_qualification"], bundle: ["bundle_installability"]
    }) ||
    contract.distribution?.releaseManifestSchemaVersion !== 5 ||
    contract.distribution?.publication?.instanceDeployment !== undefined ||
    contract.distribution?.publication?.instanceEvidenceReader !== undefined ||
    contract.distribution?.publicReadback?.nonBlocking !== true ||
    !same(bundleFormats?.forwardRelease?.binaries, distribution.platforms.map(platform =>
      `opl-cloud-${platform.replace("/", "-")}.tar.gz`)) ||
    !contract.bundleFormats.forwardRelease.additionalAssets.includes("opl-cloud-entrypoint.sh") ||
    contract.instanceHandoff?.artifactLocatorContract !== "packages/contracts/opl-cloud-distribution-contract.json#candidate.artifactLocator" ||
    JSON.stringify(contract.instanceHandoff?.inputs) !== JSON.stringify(["release_tag", "candidate_receipt_b64"])) {
  throw new Error("distribution owner boundary is invalid");
}

// The published surface is the owner topology. The distribution contract
// declares which Compose file realizes that topology, which processes it runs
// and that the owner topology contract itself is a Candidate-only asset. The
// assertions below read the owner topology contract and the declared
// entrypoint, so a declaration that drifts from the shipped surface fails the
// boundary instead of shipping.
const installation = contract.portableInstallation || {};
const topology = JSON.parse(await readFile(new URL("deploy/portable/opl-cloud-owner-topology.json", root), "utf8"));
const topologyProcesses = (topology.processes || []).map((process) => process.service);
const ownerTopologyContractAsset = installation.ownerTopology?.contract;
const ownerTopologyComposeAsset = installation.ownerTopology?.compose;
const candidateOnlyAssets = bundleFormats.candidateOnlyAssets || [];
const currentCandidateAssets = assetNames(contract, bundleFormats.current, "candidate");
const currentReleaseAssets = assetNames(contract, bundleFormats.current, "release");
const assetSourcePath = (name) => bundleFormats.assetSources?.[name] ?? `${bundleFormats.defaultAssetSourceDirectory}/${name}`;

if (installation.entrypoint !== ownerTopologyComposeAsset) {
  throw new Error(`distribution contract entrypoint must be the owner topology Compose file: ${installation.entrypoint} != ${ownerTopologyComposeAsset}`);
}
if (JSON.stringify(installation.processes) !== JSON.stringify(topologyProcesses)) {
  throw new Error(`distribution contract processes must equal the owner topology processes in order: ${JSON.stringify(installation.processes)} != ${JSON.stringify(topologyProcesses)}`);
}
if (!candidateOnlyAssets.includes(ownerTopologyContractAsset)) {
  throw new Error(`distribution contract must declare the owner topology contract Candidate-only: ${ownerTopologyContractAsset}`);
}
if (typeof currentFormat.releaseAssets === "string") {
  throw new Error(`the current bundle format must declare its release assets explicitly instead of aliasing the candidate assets: ${bundleFormats.current}`);
}
if (!Array.isArray(currentFormat.releaseAssets)) {
  throw new Error(`the current bundle format must declare its release assets as an ordered list: ${bundleFormats.current}`);
}
if (!currentCandidateAssets.includes(installation.entrypoint)) {
  throw new Error(`candidate bundle must carry the declared entrypoint: ${installation.entrypoint}`);
}
if (!currentCandidateAssets.includes(ownerTopologyContractAsset)) {
  throw new Error(`candidate bundle must carry the owner topology contract: ${ownerTopologyContractAsset}`);
}
if (currentReleaseAssets.includes(ownerTopologyContractAsset)) {
  throw new Error(`the owner topology contract must not be published in the Release bundle: ${ownerTopologyContractAsset}`);
}

const entrypointDocument = YAML.parseDocument(await readFile(new URL(assetSourcePath(installation.entrypoint), root), "utf8"), {
  customTags: [
    { tag: "!override", collection: "seq" },
    { tag: "!override", collection: "map" },
    { tag: "!reset", resolve: () => null }
  ],
  logLevel: "silent"
});
if (entrypointDocument.errors.length > 0) {
  throw new Error(`the declared entrypoint is not a readable Compose file: ${installation.entrypoint}`);
}
const entrypointModel = entrypointDocument.toJS();
const entrypointServices = entrypointModel.services || {};
const referencedFiles = new Set();
for (const service of Object.values(entrypointServices)) {
  const extended = service?.extends?.file;
  if (typeof extended === "string") referencedFiles.add(extended.replace(/^\.\//, "").split("/").pop());
}
for (const config of Object.values(entrypointModel.configs || {})) {
  if (typeof config?.file === "string") referencedFiles.add(config.file.replace(/^\.\//, "").split("/").pop());
}
for (const name of referencedFiles) {
  if (!currentCandidateAssets.includes(name)) {
    throw new Error(`candidate bundle must carry every file the entrypoint references: ${name}`);
  }
}
const cloudBackend = entrypointServices["cloud-backend"];
const unitEntrypoint = topology.deploymentUnit?.unit?.entrypoint;
if (!cloudBackend || !Array.isArray(cloudBackend.command) || cloudBackend.command[0] !== unitEntrypoint) {
  throw new Error(`the published Compose surface must run the composed Cloud backend entrypoint (${unitEntrypoint}) in service cloud-backend`);
}
if (cloudBackend.environment?.OPL_CLOUD_OWNER_TOPOLOGY !== "/app/contracts/opl-cloud-owner-topology.json") {
  throw new Error("the published Compose cloud-backend service must point OPL_CLOUD_OWNER_TOPOLOGY at /app/contracts/opl-cloud-owner-topology.json");
}

// Every service the published Compose file declares must carry an image, and
// every image must be either digest-pinned or the OPL_CLOUD_IMAGE parameter
// the deployment resolves to an immutable digest. The check reads the Compose
// file the distribution contract declares as the entrypoint, so the surface
// that is actually published is the surface that gets checked.
//
// The parameter is compared as one exact string, the way the legacy check
// compared the legacy Compose file's parameter. The allowlist is a declared
// value, so it cannot drift unnoticed: a parameter that still names
// OPL_CLOUD_IMAGE but reads differently is reported as a changed parameter
// instead of being accepted, and it is never reported as an unpinned image,
// because that is not what it is.
const productImageParameter = "${OPL_CLOUD_IMAGE:?Set OPL_CLOUD_IMAGE to the product image digest}";
const productImageParameterShape = /^\$\{OPL_CLOUD_IMAGE:\?[^}]*\}$/;
for (const [name, service] of Object.entries(entrypointServices)) {
  const image = String(service?.image ?? "").trim();
  if (!image) {
    throw new Error(`the published Compose file declares a service without an image: ${name}`);
  }
  if (/@sha256:[0-9a-f]{64}$/.test(image) || image === productImageParameter) continue;
  if (productImageParameterShape.test(image)) {
    throw new Error(`the published Compose image parameter text changed: ${name}`);
  }
  throw new Error(`the published Compose image is not digest-pinned: ${name}`);
}

// Every format publishes exactly its candidate assets minus the assets the
// contract declares Candidate-only. The alias that used to publish the whole
// candidate list would publish the owner topology contract as well.
for (const format of Object.keys(bundleFormats.formats || {})) {
  const candidate = assetNames(contract, format, "candidate");
  const release = assetNames(contract, format, "release");
  for (const name of candidateOnlyAssets) {
    if (!candidate.includes(name)) {
      throw new Error(`candidate-only asset must stay in the Candidate bundle: ${format}:${name}`);
    }
    if (release.includes(name)) {
      throw new Error(`candidate-only asset must not be published in the Release bundle: ${format}:${name}`);
    }
  }
  const expectedRelease = candidate.filter((name) => !candidateOnlyAssets.includes(name));
  if (JSON.stringify(release) !== JSON.stringify(expectedRelease)) {
    throw new Error(`release asset set must be the candidate assets minus the candidate-only assets: ${format}`);
  }
}

console.log("OPL Cloud product distribution boundary is valid");
