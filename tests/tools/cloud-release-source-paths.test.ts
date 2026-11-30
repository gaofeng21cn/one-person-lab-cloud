import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { spawnSync } from "node:child_process";
import test from "node:test";
import YAML from "yaml";
import { candidateReceiptDigest, canonicalJson } from "../../tools/cloud-candidate-receipt.ts";
import { RELEASE_SOURCE_PATHS, verifyReleaseSourcePaths } from "../../tools/cloud-release-source-paths.ts";

const hash = (value: string) => `sha256:${createHash("sha256").update(value).digest("hex")}`;
const sha = "a".repeat(40);
const digest = (value: string) => `sha256:${value.repeat(64)}`;
async function fixture(shards = 2) {
  const root = await mkdtemp(join(tmpdir(), "cloud-release-paths-"));
  const contract = JSON.parse(await readFile("packages/contracts/opl-cloud-candidate-receipt-contract.json", "utf8"));
  const candidate = {
    schemaVersion: 2, kind: "opl_cloud_candidate",
    product: { repository: "gaofeng21cn/one-person-lab-cloud", sha, tree: "b".repeat(40) },
    cloudImage: { repository: "ghcr.io/gaofeng21cn/one-person-lab-cloud", indexRef: `ghcr.io/gaofeng21cn/one-person-lab-cloud@${digest("c")}`,
      indexDigest: digest("c"), revision: sha,
      platforms: [{ platform: "linux/amd64", digest: digest("d") }, { platform: "linux/arm64", digest: digest("e") }] },
    assets: contract.candidateReceiptV2.portableAssets.map((name: string) => ({ name, sha256: "1".repeat(64) })),
    provenance: { workflowRepository: "gaofeng21cn/one-person-lab-cloud", workflowSha: sha, workflowRunId: "11", workflowRunAttempt: "1" },
  };
  for (const path of RELEASE_SOURCE_PATHS) {
    await mkdir(dirname(join(root, path)), { recursive: true });
    await writeFile(join(root, path), "fixture source\n");
  }
  const run = { id: 77, run_attempt: 1, repository: { full_name: candidate.product.repository }, head_sha: sha,
    path: ".github/workflows/pull-request-ci.yml", event: "pull_request", status: "completed", conclusion: "success" };
  const browserJobs = Array.from({ length: shards }, (_, index) => `browser (${index + 1}/${shards})`);
  const jobs = { total_count: 4 + shards, jobs: ["source", "go", ...browserJobs, "dependency-review", "validate"].map(name =>
    ({ name, run_id: 77, head_sha: sha, status: "completed", conclusion: "success" })) };
  return { root, candidate, run, jobs, input: { candidate, productRoot: root, run, jobs } };
}

test("source evidence binds exact completed CI and entry bytes without claiming live business", async () => {
  const f = await fixture();
  try {
    const result = await verifyReleaseSourcePaths(f.input);
    assert.equal(result.status, "source_verified");
    assert.equal(result.productSha, sha);
    assert.equal(result.paidBusinessExecuted, false);
    assert.equal(result.customerReadsExecuted, false);
    assert.equal(result.paths.length, RELEASE_SOURCE_PATHS.length);
    assert.equal(result.paths[0].digest, hash("fixture source\n"));
    for (const patch of [{ head_sha: "f".repeat(40) }, { conclusion: "failure" }, { status: "in_progress" },
      { path: ".github/workflows/build-opl-cloud-candidate.yml" }, { event: "workflow_dispatch" }, { id: 0 },
      { repository: { full_name: "other/repo" } }]) {
      await assert.rejects(verifyReleaseSourcePaths({ ...f.input, run: { ...f.run, ...patch } }), /release_source_ci_invalid/);
    }
    for (const patch of [{ conclusion: "skipped" }, { head_sha: "f".repeat(40) }, { run_id: 78 }]) {
      const jobs = structuredClone(f.jobs); Object.assign(jobs.jobs[0], patch);
      await assert.rejects(verifyReleaseSourcePaths({ ...f.input, jobs }), /release_source_ci_invalid/);
    }
    await assert.rejects(verifyReleaseSourcePaths({ ...f.input, jobs: { ...f.jobs, total_count: 7 } }), /release_source_ci_invalid/);
    await assert.rejects(verifyReleaseSourcePaths({ ...f.input, jobs: { jobs: [], total_count: 0 } }), /release_source_ci_invalid/);
  } finally { await rm(f.root, { recursive: true, force: true }); }
});

test("source CI admits four complete browser shards and rejects incomplete or unproven sets", async () => {
  const f = await fixture(4);
  try {
    const jobs = f.jobs.jobs;
    const shard = jobs.find((job) => job.name === "browser (4/4)")!;
    const others = jobs.filter((job) => job !== shard);
    const verify = (rows: typeof jobs) => verifyReleaseSourcePaths({
      ...f.input, jobs: { jobs: rows, total_count: rows.length }
    });
    assert.equal((await verify([...jobs].reverse())).status, "source_verified");
    await assert.rejects(verify(others), /release_source_ci_invalid/);
    await assert.rejects(verify([...jobs, jobs[0]]), /release_source_ci_invalid/);
    for (const patch of [
      { name: "browser (3/4)" }, { name: "browser (4/5)" }, { name: "browser (5/4)" },
      { conclusion: "skipped" }, { conclusion: "failure" }, { status: "in_progress" },
      { run_id: 78 }, { head_sha: "f".repeat(40) },
    ]) {
      await assert.rejects(verify([...others, { ...shard, ...patch }]), /release_source_ci_invalid/);
    }
    await assert.rejects(verify([...jobs, shard]), /release_source_ci_invalid/);
    await assert.rejects(verify([...jobs.filter((job) => !job.name.startsWith("browser ")),
      { ...shard, name: "browser (1/1)" }]), /release_source_ci_invalid/);
  } finally { await rm(f.root, { recursive: true, force: true }); }
});

test("source-path inspection refuses absent, empty and symlinked entry files", async () => {
  const f = await fixture();
  const path = join(f.root, RELEASE_SOURCE_PATHS[0]);
  try {
    await rm(path);
    await assert.rejects(verifyReleaseSourcePaths(f.input));
    await writeFile(path, "");
    await assert.rejects(verifyReleaseSourcePaths(f.input), /release_source_path_invalid/);
    await rm(path); await symlink(join(f.root, RELEASE_SOURCE_PATHS[1]), path);
    await assert.rejects(verifyReleaseSourcePaths(f.input), /release_source_path_invalid/);
  } finally { await rm(f.root, { recursive: true, force: true }); }
});

test("source CI accepts an identical merged PR tree and rejects changed merge bytes", async () => {
  const f = await fixture();
  const git = (...args: string[]) => {
    const result = spawnSync('git', ['-C', f.root, ...args], { encoding: 'utf8' });
    assert.equal(result.status, 0, result.stderr);
    return result.stdout.trim();
  };
  try {
    git('init', '-b', 'main'); git('config', 'user.name', 'Synthetic Fixture');
    git('config', 'user.email', 'fixture@example.invalid'); git('add', '.'); git('commit', '-m', 'base');
    git('checkout', '-b', 'fixture-feature');
    await writeFile(join(f.root, 'product.txt'), 'reviewed product bytes');
    git('add', '.'); git('commit', '-m', 'feature');
    const head = git('rev-parse', 'HEAD');
    git('checkout', 'main'); git('merge', '--no-ff', 'fixture-feature', '-m', 'merge');
    const source = git('rev-parse', 'HEAD');
    f.candidate.product.sha = source; f.candidate.product.tree = git('rev-parse', 'HEAD^{tree}');
    f.candidate.cloudImage.revision = source;
    f.run.head_sha = head;
    for (const job of f.jobs.jobs) job.head_sha = head;
    assert.equal((await verifyReleaseSourcePaths(f.input)).status, 'source_verified');
    await writeFile(join(f.root, 'product.txt'), 'unreviewed merge bytes');
    git('add', '.'); git('commit', '-m', 'changed merge');
    f.candidate.product.sha = git('rev-parse', 'HEAD');
    f.candidate.product.tree = git('rev-parse', 'HEAD^{tree}');
    f.candidate.cloudImage.revision = f.candidate.product.sha;
    await assert.rejects(verifyReleaseSourcePaths(f.input), /release_source_ci_invalid/);
  } finally { await rm(f.root, { recursive: true, force: true }); }
});

test("real sealing, publication and public-readback scripts agree on source-only acceptance", async () => {
  const f = await fixture();
  try {
    await mkdir(join(f.root, "runner-temp"), { recursive: true });
    await symlink(process.cwd(), join(f.root, "product-source"), "dir");
    await symlink(process.cwd(), join(f.root, "distribution-authority"), "dir");
    const release = YAML.parse(await readFile(".github/workflows/release-opl-cloud-image.yml", "utf8"));
    const follower = YAML.parse(await readFile(".github/workflows/release-opl-cloud-public-readback.yml", "utf8"));
    const evidence = join(f.root, "evidence/candidate");
    await mkdir(evidence, { recursive: true });
    for (const asset of f.candidate.assets) {
      const assetPath = join(evidence, asset.name);
      await writeFile(assetPath, "fixture asset\n");
      asset.sha256 = createHash("sha256").update("fixture asset\n").digest("hex");
    }
    await writeFile(join(evidence, "opl-cloud-candidate.json"), `${canonicalJson(f.candidate)}\n`);
    const candidateNames = [...f.candidate.assets.map((asset: any) => asset.name), "opl-cloud-candidate.json"];
    const candidateSums = [];
    for (const name of candidateNames) candidateSums.push(`${createHash("sha256").update(await readFile(join(evidence, name))).digest("hex")}  ${name}`);
    await writeFile(join(evidence, "SHA256SUMS"), `${candidateSums.join("\n")}\n`);
    const paths = await verifyReleaseSourcePaths(f.input);
    const pathsText = JSON.stringify(paths) + "\n";
    await writeFile(join(f.root, "evidence/source-paths.json"), pathsText);
    const env = { ...process.env, PRODUCT_REPOSITORY: f.candidate.product.repository, PRODUCT_SHA: sha, RELEASE_TAG: "v0.1.8",
      PRODUCT_TREE: f.candidate.product.tree, CANDIDATE_RUN_ID: "11", CANDIDATE_RECEIPT_DIGEST: candidateReceiptDigest(f.candidate),
      LOCAL_QUALIFICATION_RUN_ID: "22", LOCAL_RECEIPT_DIGEST: digest("1"), INSTANCE_DEPLOYMENT_RUN_ID: "33",
      DEPLOYMENT_RECEIPT_DIGEST: digest("2"), DEPLOYMENT_RUN_DIGEST: digest("3"), DEPLOYMENT_AUTHORITY_SHA: "f".repeat(40),
      SOURCE_PATHS_DIGEST: hash(pathsText), INSTALLABILITY_DIGEST: digest("4"), GITHUB_SHA: "f".repeat(40), GITHUB_REF: "refs/heads/main", GITHUB_RUN_ID: "44",
      RUNNER_TEMP: join(f.root, "runner-temp"), GITHUB_OUTPUT: join(f.root, "output"), GITHUB_ENV: join(f.root, "env"),
      EXPECTED_PRODUCT_TREE: f.candidate.product.tree, EXPECTED_CANDIDATE_RECEIPT_DIGEST: candidateReceiptDigest(f.candidate), EXPECTED_IMAGE_DIGEST: digest("c"), EXPECTED_INSTALLATION_RECEIPT_DIGEST: digest("2"), EXPECTED_INSTALLATION_RUN_DIGEST: digest("3"),
      EXPECTED_INSTALLATION_RUN_ID: "33", EXPECTED_SOURCE_PATHS_DIGEST: hash(pathsText), EXPECTED_INSTALLABILITY_RECEIPT_DIGEST: digest("4"),
      PUBLICATION_WORKFLOW_SHA: "f".repeat(40), PUBLICATION_WORKFLOW_REF: "refs/heads/main" };
    const shell = (script: string) => spawnSync("bash", ["-c", script], { cwd: f.root, env, encoding: "utf8" });
    const sealed = shell(release.jobs.admission.steps.find((s: any) => s.id === "release_bundle").run);
    assert.equal(sealed.status, 0, sealed.stderr);
    const publicationScript = release.jobs.publish.steps.find((s: any) => s.name === "Validate exact release bundle").run;
    const readbackScript = follower.jobs["public-readback"].steps.find((s: any) => s.name === "Validate publication identity and provenance").run;
    const published = shell(publicationScript); assert.equal(published.status, 0, published.stderr);
    const readback = shell(readbackScript); assert.equal(readback.status, 0, readback.stderr);
    const manifestPath = join(f.root, "artifacts/publication/release/opl-cloud-release.json");
    const manifest = JSON.parse(await readFile(manifestPath, "utf8"));
    const provenancePath = join(f.root, "artifacts/publication/release-provenance.json");
    const provenance = JSON.parse(await readFile(provenancePath, "utf8"));
    // The release checksum manifest has to be regenerated with the real bundle writer.
    // A hand-written subset leaves the release directory invalid, and then the bundle
    // reader rejects it before the publication assertions in the workflow are reached,
    // which would make every negative case below pass for the wrong reason.
    const checksum = () => {
      const result = shell("node distribution-authority/tools/cloud-portable-assets.ts checksums artifacts/publication/release release");
      assert.equal(result.status, 0, result.stderr);
    };
    for (const patch of [
      { qualifications: { ...manifest.qualifications, sourcePaths: { ...manifest.qualifications.sourcePaths, paidBusinessExecuted: true } } },
      { qualifications: { ...manifest.qualifications, sourcePaths: { ...manifest.qualifications.sourcePaths, customerReadsExecuted: true } } },
      { qualifications: { ...manifest.qualifications, sourcePaths: { ...manifest.qualifications.sourcePaths, status: "blocked" } } },
      { qualifications: { ...manifest.qualifications, sourcePaths: { ...manifest.qualifications.sourcePaths, receiptDigest: digest("9") } } },
      { qualifications: { ...manifest.qualifications, business: { terminalState: "settled" } } },
      { installation: { ...manifest.installation, status: "blocked" } },
      { installation: { ...manifest.installation, receiptDigest: digest("9") } },
      { source: { ...manifest.source, tree: "f".repeat(40) } },
      { candidate: { ...manifest.candidate, receiptDigest: digest("9") } },
    ]) {
      await writeFile(manifestPath, JSON.stringify({ ...manifest, ...patch })); checksum();
      assert.notEqual(shell(publicationScript).status, 0, JSON.stringify(patch));
      assert.notEqual(shell(readbackScript).status, 0, JSON.stringify(patch));
    }
    // The publication and the public readback both have to witness the bundle
    // installability evidence: the readback follower reads the sealed artifacts back
    // independently, so a manifest whose installability qualification was rewritten
    // after sealing must not survive either check.
    for (const bundleInstallability of [undefined,
      { ...manifest.qualifications.bundleInstallability, repository: "other/repo" },
      { ...manifest.qualifications.bundleInstallability, workflowRunId: "45" },
      { ...manifest.qualifications.bundleInstallability, workflowRunId: "not-a-run-id" },
      { ...manifest.qualifications.bundleInstallability, receiptDigest: digest("9") },
      { ...manifest.qualifications.bundleInstallability, receiptDigest: "not-a-digest" },
    ]) {
      await writeFile(manifestPath, JSON.stringify({ ...manifest,
        qualifications: { ...manifest.qualifications, bundleInstallability } })); checksum();
      assert.notEqual(shell(publicationScript).status, 0, JSON.stringify(bundleInstallability));
      assert.notEqual(shell(readbackScript).status, 0, JSON.stringify(bundleInstallability));
    }
    await writeFile(manifestPath, JSON.stringify(manifest)); checksum();
    // A seal step that rewrites the manifest and the provenance together must still be
    // refused. Two artifacts agreeing on the same wrong value is internal consistency,
    // not evidence: only the values the admission job sealed bind the publication, and
    // the readback follower has no second source for them.
    for (const forged of [
      { ...manifest.qualifications.bundleInstallability, receiptDigest: "not-a-digest" },
      { ...manifest.qualifications.bundleInstallability, repository: "other/repo" },
      { ...manifest.qualifications.bundleInstallability, workflowRunId: "not-a-run-id" },
    ]) {
      await writeFile(manifestPath, JSON.stringify({ ...manifest,
        qualifications: { ...manifest.qualifications, bundleInstallability: forged } })); checksum();
      await writeFile(provenancePath, JSON.stringify({ ...provenance,
        evidenceClasses: { ...provenance.evidenceClasses, bundleInstallability: forged },
        qualification: { ...provenance.qualification, bundleInstallabilityDigest: forged.receiptDigest } }));
      assert.notEqual(shell(publicationScript).status, 0, JSON.stringify(forged));
      assert.notEqual(shell(readbackScript).status, 0, JSON.stringify(forged));
    }
    await writeFile(manifestPath, JSON.stringify(manifest)); checksum();
    await writeFile(provenancePath, JSON.stringify(provenance));
    for (const patch of [
      { evidenceClasses: { ...provenance.evidenceClasses, businessSourcePaths: { ...provenance.evidenceClasses.businessSourcePaths, receiptDigest: digest("9") } } },
      { evidenceClasses: { ...provenance.evidenceClasses, instanceDeployment: { ...provenance.evidenceClasses.instanceDeployment, status: "blocked" } } },
      { evidenceClasses: { ...provenance.evidenceClasses, bundleInstallability: { ...provenance.evidenceClasses.bundleInstallability, receiptDigest: digest("9") } } },
      { qualification: { ...provenance.qualification, bundleInstallabilityDigest: digest("9") } },
      { workflowSha: "0".repeat(40) },
    ]) {
      await writeFile(provenancePath, JSON.stringify({ ...provenance, ...patch }));
      assert.notEqual(shell(publicationScript).status, 0);
      assert.notEqual(shell(readbackScript).status, 0);
    }
  } finally { await rm(f.root, { recursive: true, force: true }); }
});
