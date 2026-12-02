import { readdir, readFile } from "node:fs/promises";
import YAML from "yaml";

import { assetNames } from "../deploy/portable/installer-manifest.mjs";

const root = new URL("../", import.meta.url);
const workflowRoot = new URL(".github/workflows/", root);
const allowedWorkflows = new Set([
  "build-cloud-agent-webui.yml",
  "build-opl-cloud-candidate.yml",
  "clean-host-qualification.yml",
  "cloud-business-readback.yml",
  "codeql.yml",
  "composed-backend-runtime-gate.yml",
  "daily-release.yml",
  "pull-request-ci.yml",
  "qualification.yml",
  "release-opl-cloud-image.yml",
  "release-opl-cloud-public-readback.yml",
  "whitepaper.yml",
  "warm-ci-caches.yml",
  "workspace-compute-readback-handoff.yml"
]);

const workflows = (await readdir(workflowRoot)).filter((name) => name.endsWith(".yml"));
// A second build workflow bypassed the Candidate guard once (an actor-pinned,
// single-branch bridge). Keep exactly one Product-image build entry. The separate
// WebUI input below must not become another Product builder or deployment lane.
const buildWorkflows = workflows.filter((name) => name.startsWith("build-opl-cloud")).sort();
if (JSON.stringify(buildWorkflows) !== JSON.stringify(["build-opl-cloud-candidate.yml"])) {
  throw new Error(`exactly one Cloud build workflow is allowed: ${buildWorkflows.join(",") || "none"}`);
}
const unexpectedWorkflows = workflows.filter((name) => !allowedWorkflows.has(name));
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
for (const name of workflows) {
  const workflow = YAML.parse(await readFile(new URL(name, workflowRoot), "utf8"));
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

const webuiWorkflow = YAML.parse(await readFile(new URL(".github/workflows/build-cloud-agent-webui.yml", root), "utf8"));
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

const release = await readFile(new URL(".github/workflows/release-opl-cloud-image.yml", root), "utf8");
const releaseWorkflow = YAML.parse(release);
const readback = await readFile(new URL(".github/workflows/release-opl-cloud-public-readback.yml", root), "utf8");
const readbackWorkflow = YAML.parse(readback);
const releaseJobs = Object.keys(releaseWorkflow.jobs || {});
if (JSON.stringify(releaseJobs) !== JSON.stringify(["plan", "build_platform", "assemble_bundle", "clean_host_qualification", "publish"]) ||
    !releaseWorkflow.on?.push?.branches?.includes("main") || !releaseWorkflow.on?.push?.tags?.includes("v0.*") ||
    !releaseWorkflow.on?.workflow_dispatch?.inputs?.version || !releaseWorkflow.on?.workflow_dispatch?.inputs?.ref ||
    !releaseWorkflow.on?.workflow_dispatch?.inputs?.skip_clean_host ||
    releaseWorkflow.jobs.plan?.outputs?.product_sha === undefined ||
    releaseWorkflow.jobs.build_platform?.needs?.[0] !== "plan" ||
    releaseWorkflow.jobs.assemble_bundle?.needs?.[1] !== "build_platform" ||
    releaseWorkflow.jobs.clean_host_qualification?.needs?.[1] !== "assemble_bundle" ||
    releaseWorkflow.jobs.publish?.needs?.[1] !== "assemble_bundle" ||
    releaseWorkflow.jobs.publish?.environment !== "cloud-release" ||
    releaseWorkflow.jobs.publish?.concurrency?.group !== "opl-cloud-publication-global" ||
    JSON.stringify(readbackWorkflow.on?.workflow_run?.workflows) !== JSON.stringify(["Release OPL Cloud"]) ||
    JSON.stringify(readbackWorkflow.on?.workflow_run?.types) !== JSON.stringify(["completed"]) ||
    readbackWorkflow.on?.workflow_dispatch?.inputs?.publication_run_id?.required !== true) {
  throw new Error("Cloud Release forward workflow boundary is invalid");
}
for (const [id, job] of Object.entries(releaseWorkflow.jobs || {})) {
  if (JSON.stringify(job).includes("OPL_GITHUB_RELEASE_ADMIN_TOKEN") || JSON.stringify(job).includes("deployment_verified")) {
    throw new Error(`Cloud Release must not gate publication on Instance deployment evidence: ${id}`);
  }
}
const releaseCommands = Object.values(releaseWorkflow.jobs || {}).flatMap((job) => job.steps || []).map((step) => step.run || "").join("\n");
const readbackCommands = Object.values(readbackWorkflow.jobs || {}).flatMap((job) => job.steps || []).map((step) => step.run || "").join("\n");
for (const required of ["docker buildx build", "docker buildx imagetools create", "gh release create", "opl-cloud-linux-$ARCH.tar.gz", "SHA256SUMS", "opl.release-receipt.v1"]) {
  if (!release.includes(required)) throw new Error("Cloud release is missing: " + required);
}
if (!releaseCommands.includes("bundle-installability") || !releaseCommands.includes("OPL_BUILD_TYPE=release") || !releaseCommands.includes("OPL_VERSION")) {
  throw new Error("Cloud Release must build and verify the forward distribution bundle");
}
if (!readbackCommands.includes("gh attestation verify") || !readbackCommands.includes("sha256sum --check --strict SHA256SUMS")) {
  throw new Error("Cloud public readback must warm the verifier and validate public checksums");
}
const candidate = await readFile(new URL(".github/workflows/build-opl-cloud-candidate.yml", root), "utf8");
const candidateWorkflow = YAML.parse(candidate);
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
      { arch: "amd64", platform: "linux/amd64", runner: "ubuntu-latest" },
      { arch: "arm64", platform: "linux/arm64", runner: "ubuntu-24.04-arm" }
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
const candidateCommands = (candidateJob.steps || []).map((step) => step.run || "").join("\n");
const platformCommands = (platformBuild.steps || []).map((step) => step.run || "").join("\n");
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

const contract = JSON.parse(await readFile(new URL("packages/contracts/opl-cloud-distribution-contract.json", root), "utf8"));
const candidateContract = JSON.parse(await readFile(new URL("packages/contracts/opl-cloud-candidate-receipt-contract.json", root), "utf8"));
const candidateReceipt = candidateContract.candidateReceiptV2;
const requiredEvidence = contract.distribution?.publication?.requiredEvidence || {};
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
    !candidateCommands.includes("cloud-portable-assets.ts checksums") ||
    !releaseCommands.includes("cloud-portable-assets.ts assemble-release") ||
    !releaseCommands.includes("cloud-portable-assets.ts validate-release") ||
    !readbackCommands.includes("cloud-portable-assets.ts release-names") ||
    !readbackCommands.includes("cloud-portable-assets.ts validate-release") ||
    (releaseWorkflow.jobs.publish?.steps || []).find(step => step.name === "Attest release assets")?.with?.["subject-path"] !== "artifacts/publication/release/*") {
  throw new Error("distribution asset contract must own all bundle producers and consumers");
}
if (candidateContract.schemaVersion !== 2 || candidateReceipt?.schemaVersion !== 2 ||
    JSON.stringify(candidateReceipt?.platforms) !== JSON.stringify(["linux/amd64", "linux/arm64"]) ||
    JSON.stringify(candidateReceipt?.portableAssets) !== JSON.stringify(legacyFormat.candidateAssets) ||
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
    JSON.stringify(requiredEvidence) !== JSON.stringify({
      source: ["source_ci"], cleanHost: ["clean_host_qualification"], bundle: ["bundle_installability"]
    }) ||
    contract.distribution?.releaseManifestSchemaVersion !== 5 ||
    contract.distribution?.publication?.instanceDeployment !== undefined ||
    contract.distribution?.publication?.instanceEvidenceReader !== undefined ||
    contract.distribution?.publicReadback?.workflow !== ".github/workflows/release-opl-cloud-public-readback.yml" ||
    contract.distribution?.publicReadback?.job !== "public-readback" ||
    contract.distribution?.publicReadback?.trigger !== "workflow_run" ||
    contract.distribution?.publicReadback?.manualRetryInput !== "publication_run_id" ||
    contract.distribution?.publicReadback?.nonBlocking !== true ||
    contract.bundleFormats?.forwardRelease?.binaries?.length !== 2 ||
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
const undeclaredProcesses = (installation.processes || []).filter((name) => !topologyProcesses.includes(name));
if (undeclaredProcesses.length > 0) {
  throw new Error(`distribution contract declares processes the owner topology does not: ${undeclaredProcesses.join(",")}`);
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
