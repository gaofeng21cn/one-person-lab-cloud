import { createHash } from "node:crypto";
import { lstat, readFile } from "node:fs/promises";
import { resolve } from "node:path";
import { execFileSync } from "node:child_process";
import { validateCloudCandidateReceipt } from "./cloud-candidate-receipt.ts";

// These are the existing product entry points, not substitute business owners.
export const RELEASE_SOURCE_PATHS = Object.freeze([
  "tools/protected-business-qualification.ts",
  "tools/deployed-workspace-purchase.ts",
  "tools/deployed-workspace-delete.ts",
  "tools/workspace-qualification-j0-ready.ts",
  "tools/workspace-qualification-tencent-tke.ts",
  ".github/workflows/cloud-business-readback.yml",
  "services/workspace/internal/launch/service.go",
  "tests/tools/protected-business-qualification.test.ts",
]);
const REQUIRED_JOBS = ["source", "go", "dependency-review", "validate"];
const BROWSER_SHARD = /^browser \(([1-9][0-9]*)\/([1-9][0-9]*)\)$/;
const hash = (text: string | Buffer) => `sha256:${createHash("sha256").update(text).digest("hex")}`;

function hasRequiredSourceJobs(run: Record<string, any>, result: Record<string, any>) {
  const jobs = result.jobs;
  if (!Array.isArray(jobs) || result.total_count !== jobs.length) return false;
  const succeeded = (job: Record<string, any>) => job.run_id === run.id && job.head_sha === run.head_sha &&
    job.status === "completed" && job.conclusion === "success";
  for (const name of REQUIRED_JOBS) {
    const matches = jobs.filter((job) => job?.name === name);
    if (matches.length !== 1 || !succeeded(matches[0])) return false;
  }
  const browser = jobs.filter((job) => typeof job?.name === "string" && /^browser(?:$| )/.test(job.name));
  if (browser.length < 2) return false;
  const shards = new Set<number>();
  for (const job of browser) {
    const match = BROWSER_SHARD.exec(job.name);
    if (!match || Number(match[2]) !== browser.length || Number(match[1]) > browser.length || !succeeded(job)) return false;
    shards.add(Number(match[1]));
  }
  return shards.size === browser.length;
}

export async function verifyReleaseSourcePaths(input: {
  candidate: unknown;
  productRoot: string;
  run: Record<string, any>;
  jobs: Record<string, any>;
}) {
  const candidate = validateCloudCandidateReceipt(input.candidate);
  const run = input.run;
  let sameSource = run.head_sha === candidate.product.sha;
  if (!sameSource && /^[a-f0-9]{40}$/.test(String(run.head_sha))) {
    try {
      const git = (...args: string[]) => execFileSync("git", ["-C", input.productRoot, ...args], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim();
      sameSource = git("rev-parse", `${run.head_sha}^{tree}`) === candidate.product.tree
        && git("rev-parse", `${candidate.product.sha}^{tree}`) === candidate.product.tree;
      if (sameSource) git("merge-base", "--is-ancestor", run.head_sha, candidate.product.sha);
    } catch { sameSource = false; }
  }
  if (run.repository?.full_name !== candidate.product.repository ||
      run.path !== ".github/workflows/pull-request-ci.yml" || run.event !== "pull_request" ||
      !sameSource || run.status !== "completed" || run.conclusion !== "success" ||
      !Number.isSafeInteger(run.id) || run.id < 1 || !Number.isSafeInteger(run.run_attempt) || run.run_attempt < 1 ||
      !hasRequiredSourceJobs(run, input.jobs)) {
    throw new Error("release_source_ci_invalid");
  }
  const paths = [];
  for (const path of RELEASE_SOURCE_PATHS) {
    const absolute = resolve(input.productRoot, path);
    if (!(await lstat(absolute)).isFile()) throw new Error("release_source_path_invalid");
    const bytes = await readFile(absolute);
    if (bytes.length === 0) throw new Error("release_source_path_invalid");
    paths.push({ path, digest: hash(bytes) });
  }
  return {
    status: "source_verified", scope: "business_source_paths",
    repository: candidate.product.repository, productSha: candidate.product.sha, productTree: candidate.product.tree,
    workflowRunId: String(run.id), workflowRunAttempt: String(run.run_attempt),
    runDigest: hash(JSON.stringify(run)), jobsDigest: hash(JSON.stringify(input.jobs)), paths,
    paidBusinessExecuted: false, customerReadsExecuted: false,
  };
}
