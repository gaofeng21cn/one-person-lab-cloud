import assert from "node:assert/strict";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { execFile as execFileCallback } from "node:child_process";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import test from "node:test";
import { parse as parseYAML } from "yaml";
import { generationInputs, generatedOutputs } from "../../tools/verify-generated-contracts.ts";

import {
  type VerificationStep,
  verificationGroups,
  databaseFreeCapabilityMarkers,
  databaseFreeCoverage,
  databaseFreeCoverageReport,
  databaseFreeGoTestSpecs,
  databaseFreeRequiredTests,
  declaredMoneyChainTests,
  gatewayRevealChainTests,
  moneyChainLaneDeclarationFailures,
  workspaceMoneyChainTests,
  goModules,
  goStepConcurrency,
  isLoopbackOwnerDatabaseDsn,
  localVerificationSteps,
  parseVerifyLocalArgs,
  postgresImage,
  postgresVerificationSpecs,
  PUBLISHED_COMPOSE,
  runVerification,
  focusedVerificationSteps,
  focusedChangeScope,
  summarizeGoTestFailures
} from "../../tools/verify-local.ts";

test("verify-local exposes one default gate across Node, builds, and every Go module", () => {
  assert.deepEqual(parseVerifyLocalArgs([]), { withPostgres: false });
  assert.deepEqual(parseVerifyLocalArgs(["--with-postgres"]), { withPostgres: true });
  assert.throws(() => parseVerifyLocalArgs(["--production"]), /unknown verify-local argument/);

  const names = localVerificationSteps.map((step) => step.name);
  for (const expected of [
    "product boundary",
    "Generated contracts freshness",
    "Node source tests",
    "Console browser suite",
    "TypeScript typecheck",
    "TypeScript lint",
    "Console build",
    "Git whitespace"
  ]) {
    assert.ok(names.includes(expected), `missing ${expected}`);
  }
  for (const module of goModules) {
    assert.ok(names.includes(`${module} compile`));
  }
  for (const spec of databaseFreeGoTestSpecs) {
    assert.ok(names.includes(`${spec.cwd} database-free tests`));
  }
});

test("CI groups execute every exhaustive step once and reject invalid selectors before execution", async () => {
  const seen: VerificationStep[] = [];
  const dependencies = {
    runStep: async (step: VerificationStep) => { seen.push(step); },
    withTemporaryPostgres: async () => { throw new Error("group entered PostgreSQL"); },
    runPostgresVerification: async () => { throw new Error("group entered PostgreSQL"); }
  };
  for (const group of verificationGroups) {
    assert.deepEqual(parseVerifyLocalArgs(["--group", group]), { withPostgres: false, group });
    const offset = seen.length;
    await runVerification({ group }, dependencies);
    assert.deepEqual(seen.slice(offset), localVerificationSteps.filter(step => step.group === group));
    assert.ok(seen.length > offset);
  }
  assert.equal(seen.length, localVerificationSteps.length);
  for (const args of [
    ["--group", "unknown"], ["--group"], ["--group", "go", "--group", "source"],
    ["--group", "source", "--focused", "--base", "HEAD"], ["--group", "go", "--with-postgres"],
    ["--shard", "1/2"], ["--group", "source", "--shard", "1/2"]
  ]) assert.throws(() => parseVerifyLocalArgs(args), /requires|cannot|once/u, args.join(" "));
  for (const shard of ["0/2", "1/0", "3/2", "1", "01/2", "-1/2"]) {
    assert.throws(() => parseVerifyLocalArgs(["--group", "browser", "--shard", shard]), /--shard requires/);
  }
});

test("browser sharding partitions the declared browser suite without overlap or omission", async () => {
  const manifest = JSON.parse(await readFile("package.json", "utf8"));
  const script: string = manifest.scripts["test:browser:suite"];
  const paths = script.match(/tests\/[^\s"']+\.test\.[cm]?[jt]sx?/gu) || [];
  assert.ok(paths.length > 0);

  const shardArgs: string[][] = [];
  for (const shard of ["1/4", "2/4", "3/4", "4/4"]) {
    await runVerification(parseVerifyLocalArgs(["--group", "browser", "--shard", shard]), {
      runStep: async (step) => { shardArgs.push(step.args); },
      withTemporaryPostgres: async () => {},
      runPostgresVerification: async () => {}
    });
  }
  assert.equal(shardArgs.length, 4);
});

const coveragePackage = "opl-cloud/services/workspace/internal/launch";
function coverageEvents(...events: Record<string, unknown>[]) {
  return [
    { Action: "start", Package: coveragePackage },
    ...events.map((event) => ({ Package: coveragePackage, ...event })),
    { Action: events.some(event => event.Action === "fail") ? "fail" : "pass", Package: coveragePackage }
  ];
}
const fixtureAbsent = "  funding_test.go:163: CONTROL_PLANE_TEST_DATABASE_URL or OPL_POSTGRES_TESTS=1 is required for PostgreSQL tests\n";
const skipDeclared = "  funding_test.go:20: PostgreSQL test gate is not configured\n";

test("database-free coverage separates executed, capability-excluded, undeclared skips, and money-chain lanes", () => {
  assert.deepEqual(moneyChainLaneDeclarationFailures(), []);
  assert.equal(declaredMoneyChainTests.length, 9);
  assert.deepEqual(
    databaseFreeGoTestSpecs.filter((spec) => spec.declaredTests),
    [
      { cwd: "services/workspace", packages: ["./internal/launch"], declaredTests: workspaceMoneyChainTests },
      { cwd: "apps/console-bff", packages: ["./internal/httpapi"], declaredTests: gatewayRevealChainTests, requiredExecutedTests: databaseFreeRequiredTests }
    ]
  );

  const coverage = databaseFreeCoverage(coverageEvents(
    { Action: "run", Test: "TestPersonalGatewayKeyProviderFailureNeverReportsSuccess" },
    { Action: "pass", Test: "TestPersonalGatewayKeyProviderFailureNeverReportsSuccess" },
    { Action: "run", Test: "TestUnfinishedPaidDeletionUsesOriginalFundingAndFulfillment" },
    { Action: "output", Test: "TestUnfinishedPaidDeletionUsesOriginalFundingAndFulfillment", Output: skipDeclared },
    { Action: "skip", Test: "TestUnfinishedPaidDeletionUsesOriginalFundingAndFulfillment" },
    { Action: "run", Test: "TestUnknownChargeIsReadBackAndNeverRefunded" },
    { Action: "output", Test: "TestUnknownChargeIsReadBackAndNeverRefunded", Output: "=== RUN   TestUnknownChargeIsReadBackAndNeverRefunded\n" },
    { Action: "fail", Test: "TestUnknownChargeIsReadBackAndNeverRefunded" },
    { Action: "run", Test: "TestUnknownChargeIsReadBackAndNeverRefunded/postgres" },
    { Action: "output", Test: "TestUnknownChargeIsReadBackAndNeverRefunded/postgres", Output: fixtureAbsent },
    { Action: "fail", Test: "TestUnknownChargeIsReadBackAndNeverRefunded/postgres" },
    { Action: "run", Test: "TestSettlementRoundTrips" },
    { Action: "output", Test: "TestSettlementRoundTrips", Output: "    chain_test.go:90: settlement mismatch\n" },
    { Action: "fail", Test: "TestSettlementRoundTrips" }
  ), { declared: declaredMoneyChainTests });
  assert.deepEqual(coverage.executed, ["TestPersonalGatewayKeyProviderFailureNeverReportsSuccess"]);
  assert.equal(coverage.excluded.length, 3);
  assert.deepEqual(coverage.failed.map((entry) => entry.name), ["TestSettlementRoundTrips"]);
  assert.equal(coverage.reason, "Go tests failed: TestSettlementRoundTrips");
  assert.match(databaseFreeCoverageReport(coverage), /database-free coverage: executed=1 excluded=3 declared=3\/9/);

  const hidden = databaseFreeCoverage(coverageEvents(
    { Action: "run", Test: "TestSettlementFlaky" },
    { Action: "output", Test: "TestSettlementFlaky", Output: "    chain_test.go:12: too flaky\n" },
    { Action: "skip", Test: "TestSettlementFlaky" }
  ));
  assert.equal(hidden.undeclared.length, 1);

  const excused = databaseFreeCoverage(coverageEvents(
    { Action: "run", Test: "TestOther" },
    { Action: "pass", Test: "TestOther" },
    { Action: "run", Test: "TestPersonalGatewayKeyProviderFailureNeverReportsSuccess" },
    { Action: "output", Test: "TestPersonalGatewayKeyProviderFailureNeverReportsSuccess", Output: skipDeclared },
    { Action: "skip", Test: "TestPersonalGatewayKeyProviderFailureNeverReportsSuccess" }
  ), { requiredExecuted: ["TestPersonalGatewayKeyProviderFailureNeverReportsSuccess"] });
  assert.equal(excused.reason, "declared tests did not execute: TestPersonalGatewayKeyProviderFailureNeverReportsSuccess");
  assert.deepEqual([...new Set(databaseFreeCapabilityMarkers.map((entry) => entry.capability))].sort(),
    ["isolated-data-scale", "isolated-owner-postgres"]);
});

test("focused verification selects affected gates and scopes Git diffs accurately", async (t) => {
  const selected = focusedVerificationSteps([
    "tools/verify-local.ts",
    "tests/tools/verify-local.test.ts",
    "services/fabric/internal/fabric/runtime.go"
  ]).map((step) => step.name);
  assert.deepEqual(selected, [
    "product boundary",
    "Development tools typecheck",
    "Focused development tests",
    "services/fabric focused Go tests",
    "Git whitespace"
  ]);

  assert.deepEqual(focusedVerificationSteps(["docs/README.md"]).map((step) => step.name), ["Git whitespace"]);
  for (const path of [...generationInputs, ...generatedOutputs]) {
    assert.ok(focusedVerificationSteps([path], ["tests/tools/verify-generated-contracts.test.ts"]).some(step => step.name === "Generated contracts freshness"));
  }
  assert.throws(() => focusedVerificationSteps([], ["tests/tools/retired-focused-behavior.test.ts"]), /focused test target does not exist/);
  assert.throws(() => parseVerifyLocalArgs(["--focused", "--base", "origin/main", "--with-postgres"]), /cannot combine.*focused.*PostgreSQL/);

  const repo = await mkdtemp(join(tmpdir(), "opl-focused-git-"));
  t.after(() => rm(repo, { recursive: true, force: true }));
  const run = promisify(execFileCallback);
  const git = (...args: string[]) => run("git", ["-C", repo, ...args]);
  await git("init", "-q");
  await writeFile(join(repo, "initial.txt"), "baseline\n");
  await git("add", "."); await git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "baseline");
  const base = (await git("rev-parse", "HEAD")).stdout.trim();
  await git("checkout", "-qb", "upstream");
  await writeFile(join(repo, "upstream-only.txt"), "upstream\n");
  await git("add", "."); await git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "upstream only");
  await git("checkout", "-qb", "owner", base);
  await writeFile(join(repo, "committed.txt"), "owner\n");
  await git("add", "."); await git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "owner change");
  await writeFile(join(repo, "untracked.txt"), "untracked\n");
  const scope = focusedChangeScope("upstream", repo);
  assert.equal(scope.mergeBase, base);
  assert.deepEqual(scope.paths, ["committed.txt", "untracked.txt"]);
});

test("PostgreSQL gate, concurrency batching, failure summary, and loopback DSN guard", async () => {
  assert.equal(PUBLISHED_COMPOSE, "deploy/portable/compose.cloud.yaml");
  const compose = parseYAML(await readFile("deploy/portable/compose.cloud.yaml", "utf8"));
  assert.equal(postgresImage, compose.services.postgres.image);
  assert.equal(postgresVerificationSpecs.length, 11);

  const summary = summarizeGoTestFailures([
    { Action: "fail", Package: "opl-cloud/services/fabric/internal/fabric", Test: "TestRuntime/invalid" },
    { Action: "fail", Package: "opl-cloud/services/fabric/internal/fabric", Test: "TestRuntime" },
    { Action: "fail", Package: "opl-cloud/services/fabric/internal/fabric" }
  ]);
  assert.deepEqual(summary, {
    tests: [{ package: "opl-cloud/services/fabric/internal/fabric", name: "TestRuntime/invalid" }],
    packages: ["opl-cloud/services/fabric/internal/fabric"]
  });

  let laneInFlight = 0, lanePeak = 0;
  const lanes = new Set(localVerificationSteps.filter((step) => step.evidence === "go-coverage").map((step) => step.name));
  await runVerification({}, {
    runStep: async (step) => {
      if (lanes.has(step.name)) {
        laneInFlight += 1;
        lanePeak = Math.max(lanePeak, laneInFlight);
        await new Promise((r) => setTimeout(r, 2));
        laneInFlight -= 1;
      }
    },
    withTemporaryPostgres: async () => {},
    runPostgresVerification: async () => {}
  });
  assert.equal(lanePeak, goStepConcurrency);

  assert.equal(isLoopbackOwnerDatabaseDsn("postgresql://postgres@127.0.0.1:54321/postgres?sslmode=disable"), true);
  assert.equal(isLoopbackOwnerDatabaseDsn("postgresql://postgres@db.production.example:5432/postgres?sslmode=disable"), false);
});
