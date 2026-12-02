import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import YAML from "yaml";

test("portable Compose isolates service credentials and databases", async () => {
  const compose = YAML.parse(await readFile("compose.yaml", "utf8"));

  const databaseURLs = ["fabric", "ledger"].map(
    (service) => compose.services[service].environment.DATABASE_URL as string
  );
  assert.equal(new Set(databaseURLs).size, 2);
  assert.match(databaseURLs[0], /\/opl_fabric\?sslmode=disable$/);
  assert.match(databaseURLs[1], /\/opl_ledger\?sslmode=disable$/);

  const serviceTokens = [
    compose.services.fabric.environment.OPL_INTERNAL_SERVICE_TOKEN,
    compose.services.ledger.environment.OPL_INTERNAL_SERVICE_TOKEN
  ];
  assert.equal(new Set(serviceTokens).size, 2);

  for (const [name, service] of Object.entries(compose.services) as Array<[string, { image?: string }]>) {
    const image = service.image || compose["x-opl-cloud-common"]?.image || "";
    assert.ok(
      /@sha256:[0-9a-f]{64}$/.test(image) || image === "${OPL_CLOUD_IMAGE:?Set OPL_CLOUD_IMAGE to an immutable GHCR digest}",
      `${name} image must be digest-pinned`
    );
  }
});

test("Instance evidence credential remains confined to the two protected readbacks", async () => {
  const { readdir } = await import("node:fs/promises");
  const uses: string[] = [];
  const expected = new Map([
    ["cloud-business-readback.yml:readback", "cloud-business-qualification"],
    ["workspace-compute-readback-handoff.yml:admission", "cloud-release"]
  ]);
  for (const file of (await readdir(".github/workflows")).filter(name => name.endsWith(".yml"))) {
    const workflow = YAML.parse(await readFile(`.github/workflows/${file}`, "utf8"));
    assert.doesNotMatch(JSON.stringify(workflow.env || {}), /secrets\.OPL_GITHUB_RELEASE_ADMIN_TOKEN/);
    for (const [id, job] of Object.entries(workflow.jobs) as Array<[string, any]>) {
      if (!JSON.stringify(job).includes("secrets.OPL_GITHUB_RELEASE_ADMIN_TOKEN")) continue;
      const key = `${file}:${id}`;
      uses.push(key);
      assert.equal(job.environment, expected.get(key));
      assert.match(job.if, /github\.ref == 'refs\/heads\/main'/);
    }
  }
  assert.deepEqual(uses.sort(), [...expected.keys()].sort());
});

test("Candidate build admits a write-access dispatcher instead of only the repository owner", async () => {
  const build = YAML.parse(await readFile(".github/workflows/build-opl-cloud-candidate.yml", "utf8"));
  const buildGuard = String(build.jobs.candidate.if);

  // The Candidate build was the only evidence producer no write-access collaborator
  // could reach: it demanded github.repository_owner while the publication gate in
  // release-opl-cloud-image.yml already admits RenDeHuang. That refused every
  // build-from-a-pushed-branch path the promotion contract above assumes, so the
  // protected launch in #856 could never obtain a promotable Candidate.
  assert.doesNotMatch(
    buildGuard,
    /github\.repository_owner/,
    "the Candidate build must not be owner-only; publication already admits a write-access collaborator"
  );

  // Dropping the owner predicate must not become an actor allowlist of its own.
  // Naming an actor here would pass both assertions above while refusing the
  // collaborator this change exists to admit, so the guard has to compare the actor
  // to nothing but the triggering actor.
  assert.doesNotMatch(
    buildGuard,
    /github\.actor\s*(==|!=)\s*(github\.repository_owner|'[^']+')/,
    "the Candidate build must not single out an actor; only the release gate may allowlist one"
  );

  // Positive statement of the same invariant: for every actor, including one that
  // is not the repository owner, this guard reduces to the ref check. Asserting the
  // absence of the owner predicate alone would also pass a guard that hard-codes an
  // account name, which is the failure this test exists to prevent.
  assert.match(buildGuard, /github\.ref_type == 'branch'/);
  assert.match(buildGuard, /inputs\.release_tag != ''/);
});

test("Candidate build binds product_sha to the dispatch-time branch head", async () => {
  const build = YAML.parse(await readFile(".github/workflows/build-opl-cloud-candidate.yml", "utf8"));
  const buildGuard = String(build.jobs.candidate.if);

  // A branch ref alone is insufficient: workflow_dispatch exposes the branch
  // head as github.sha, while product_sha is user input. An ancestor must not
  // be accepted merely because it can be checked out.
  assert.match(
    buildGuard,
    /github\.sha\s*==\s*inputs\.product_sha/,
    "the Candidate build must require product_sha to equal the dispatch-time branch head"
  );
});
