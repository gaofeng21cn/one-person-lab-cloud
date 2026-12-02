import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import YAML from "yaml";
import { spawnSync } from "node:child_process";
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
    for (const name of ["workspace-qualification-j0-ready.ts", "workspace-qualification-tencent-tke.ts"]) {
      await writeFile(join(f.root, "tools", name), "unrelated legacy CVM qualification source\n");
    }
    assert.deepEqual(await verifyReleaseSourcePaths(f.input), result);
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

test("Forward publication and public readback bind the same manifest and qualify the assembled digest", async () => {
  const release = YAML.parse(await readFile(".github/workflows/release-opl-cloud-image.yml", "utf8"));
  const follower = YAML.parse(await readFile(".github/workflows/release-opl-cloud-public-readback.yml", "utf8"));
  const publish = release.jobs.publish.steps.find((step: any) => step.name === "Bind exact release bundle and qualifications").run;
  const readback = follower.jobs["public-readback"].steps.find((step: any) => step.name === "Validate publication identity and provenance").run;
  assert.match(publish, /receipt\.source\.sha !== process\.env\.PRODUCT_SHA/);
  assert.match(publish, /receipt\.images\.cloud\.input/);
  assert.match(publish, /manifestDigest/);
  assert.match(readback, /\.manifest == \$m and \.manifestDigest == \$digest/);
  assert.match(readback, /\.cleanHostReceiptDigest == null.*workflow_dispatch/);
  assert.doesNotMatch(publish + readback, /deployment_verified/);
});
