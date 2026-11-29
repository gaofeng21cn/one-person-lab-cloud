import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { randomBytes } from "node:crypto";
import test from "node:test";

const enabled = process.env.OPL_PORTABLE_RUNTIME_READBACK === "1";
const repoRoot = process.cwd();

function command(args: string[], check = true) {
  const result = spawnSync(args[0], args.slice(1), {
    cwd: repoRoot,
    encoding: "utf8",
    maxBuffer: 32 * 1024 * 1024
  });
  if (result.error) throw result.error;
  if (check && result.status !== 0) {
    throw new Error([result.stdout, result.stderr].filter(Boolean).join("\n").trim());
  }
  return result;
}

function docker(args: string[], check = true) {
  return command(["docker", ...args], check);
}

function containerState(name: string) {
  const [inspection] = JSON.parse(docker(["inspect", name]).stdout) as Array<{
    RestartCount: number;
    State: { Status: string; Health?: { Status: string } };
  }>;
  return {
    status: inspection.State.Status,
    health: inspection.State.Health?.Status ?? "",
    restartCount: inspection.RestartCount
  };
}

function containerID(name: string) {
  return docker(["inspect", name, "--format", "{{.Id}}"] ).stdout.trim();
}

function containerEnv(name: string) {
  const values = JSON.parse(docker(["inspect", name, "--format", "{{json .Config.Env}}"] ).stdout) as string[];
  return Object.fromEntries(values.map((entry) => {
    const separator = entry.indexOf("=");
    return [entry.slice(0, separator), entry.slice(separator + 1)];
  }));
}

if (enabled) test("portable Compose enforces runtime database and caller isolation", {
  timeout: 20 * 60_000
}, async () => {
  const suffix = `${process.pid}-${randomBytes(4).toString("hex")}`;
  const project = `opl-cloud-isolation-${suffix}`;
  const image = `${project}:source`;
  const network = `${project}_opl-cloud`;
  const postgresVolume = `${project}_opl-cloud-postgres`;
  const tempRoot = await mkdtemp(join(tmpdir(), "opl-cloud-isolation-"));
  const envFile = join(tempRoot, "portable.env");
  const subnetOctet = 20 + (process.pid % 200);
  const postgresHost = `10.251.${subnetOctet}.10`;
  const passwords = {
    admin: randomBytes(32).toString("hex"),
    fabric: randomBytes(32).toString("hex"),
    ledger: randomBytes(32).toString("hex")
  };
  const tokens = {
    fabric: randomBytes(32).toString("hex"),
    ledger: randomBytes(32).toString("hex")
  };
  const names = {
    postgres: `${project}-postgres-1`,
    fabric: `${project}-fabric-1`,
    ledger: `${project}-ledger-1`
  };
  const composeServices = {
    postgres: "postgres",
    fabric: "fabric",
    ledger: "ledger"
  };
  const composePrefix = [
    "compose", "--project-name", project, "--env-file", envFile, "-f", "compose.yaml"
  ];
  const compose = (args: string[], check = true) => docker([...composePrefix, ...args], check);
  const writeEnvironment = async () => {
    const values = [
      `OPL_CLOUD_IMAGE=${image}`,
      `OPL_DOCKER_SUBNET=10.251.${subnetOctet}.0/24`,
      `OPL_POSTGRES_HOST=${postgresHost}`,
      `OPL_POSTGRES_ADMIN_PASSWORD=${passwords.admin}`,
      `OPL_FABRIC_DATABASE_PASSWORD=${passwords.fabric}`,
      `OPL_LEDGER_DATABASE_PASSWORD=${passwords.ledger}`,
      `OPL_FABRIC_SERVICE_TOKEN=${tokens.fabric}`,
      `OPL_LEDGER_SERVICE_TOKEN=${tokens.ledger}`,
      `OPL_FABRIC_RUNNER_SERVICE_TOKEN=${randomBytes(32).toString("hex")}`,
      `OPL_FABRIC_CAPABILITY_KEY=${randomBytes(32).toString("hex")}`,
      `OPL_LEDGER_CAPABILITY_KEY=${randomBytes(32).toString("hex")}`,
      `OPL_AIONUI_ADMIN_PASSWORD_SEED=${randomBytes(32).toString("hex")}`,
      ""
    ];
    await writeFile(envFile, values.join("\n"), { mode: 0o600 });
  };
  const waitForHealthy = (name: string) => {
    for (let attempt = 0; attempt < 90; attempt += 1) {
      const state = containerState(name);
      if (state.status === "running" && state.health === "healthy") return;
      command(["sleep", "1"]);
    }
    assert.fail(`${name} did not become healthy`);
  };
  const assertHealthyWithoutRestarts = (serviceNames = Object.values(names)) => {
    for (const name of serviceNames) {
      const state = containerState(name);
      assert.equal(state.status, "running", `${name} state`);
      assert.equal(state.health, "healthy", `${name} health`);
      assert.equal(state.restartCount, 0, `${name} restart count`);
    }
  };
  const probeToken = (url: string, token: string) => docker([
    "run", "--rm", "--network", network, "--entrypoint", "curl", image,
    "--silent", "--output", "/dev/null", "--write-out", "%{http_code}",
    "-H", `Authorization: Bearer ${token}`, url
  ]).stdout.trim();
  const serviceIDs = () => Object.fromEntries(
    Object.entries(names).map(([service, name]) => [service, containerID(name)])
  );
  const recreate = (...services: string[]) => {
    for (const service of services) {
      const key = service as keyof typeof names;
      compose(["up", "-d", "--no-deps", "--force-recreate", composeServices[key]]);
      waitForHealthy(names[key]);
    }
  };
  await writeEnvironment();
  const revision = command(["git", "rev-parse", "HEAD"]).stdout.trim();

  try {
    docker(["version"]);
    docker(["compose", "version"]);
    compose(["config", "--quiet"]);
    docker([
      "build", "--label", `org.opencontainers.image.revision=${revision}`,
      "--label", "opl.task=deploy-isolation-01", "-t", image, "."
    ]);
    compose(["up", "-d", "--wait", "--wait-timeout", "180", "postgres", "ledger", "fabric"]);
    assertHealthyWithoutRestarts();

    const expectedDatabaseURLs = {
      fabric: `postgresql://opl_fabric:${passwords.fabric}@${postgresHost}:5432/opl_fabric?sslmode=disable`,
      ledger: `postgresql://opl_ledger:${passwords.ledger}@${postgresHost}:5432/opl_ledger?sslmode=disable`
    };
    assert.equal(containerEnv(names.fabric).DATABASE_URL, expectedDatabaseURLs.fabric);
    assert.equal(containerEnv(names.ledger).DATABASE_URL, expectedDatabaseURLs.ledger);
    assert.equal(containerEnv(names.fabric).OPL_INTERNAL_SERVICE_TOKEN, tokens.fabric);
    assert.equal(containerEnv(names.ledger).OPL_INTERNAL_SERVICE_TOKEN, tokens.ledger);

    const databases = {
      fabric: { role: "opl_fabric", database: "opl_fabric", password: passwords.fabric },
      ledger: { role: "opl_ledger", database: "opl_ledger", password: passwords.ledger }
    };
    for (const [owner, identity] of Object.entries(databases)) {
      const own = docker([
        "exec", "-e", `PGPASSWORD=${identity.password}`, names.postgres,
        "psql", "-h", "127.0.0.1", "-U", identity.role, "-d", identity.database,
        "-Atqc", "select current_user || ':' || current_database()"
      ]).stdout.trim();
      assert.equal(own, `${identity.role}:${identity.database}`);
      const privileges = docker([
        "exec", names.postgres, "psql", "-U", "postgres", "-d", "postgres", "-Atqc",
        `select rolsuper || ':' || rolcreatedb || ':' || rolcreaterole from pg_roles where rolname='${identity.role}'`
      ]).stdout.trim();
      assert.equal(privileges, "false:false:false");
      const tableCount = Number(docker([
        "exec", "-e", `PGPASSWORD=${identity.password}`, names.postgres,
        "psql", "-h", "127.0.0.1", "-U", identity.role, "-d", identity.database,
        "-Atqc", "select count(*) from pg_tables where schemaname='public' and tableowner=current_user"
      ]).stdout.trim());
      assert.ok(tableCount > 0, `${owner} owns no migrated tables`);
      for (const target of Object.values(databases)) {
        if (target.database === identity.database) continue;
        const tableAccess = docker([
          "exec", names.postgres, "psql", "-U", "postgres", "-d", target.database,
          "-Atqc", `select coalesce(bool_or(has_table_privilege('${identity.role}', format('%I.%I', schemaname, tablename), privilege)), false) from pg_tables cross join (values ('SELECT'), ('INSERT'), ('UPDATE'), ('DELETE'), ('TRUNCATE'), ('REFERENCES'), ('TRIGGER')) as privileges(privilege) where schemaname='public'`
        ]).stdout.trim();
        assert.equal(tableAccess, "f", `${owner} has table access in ${target.database}`);
        const rejected = docker([
          "exec", "-e", `PGPASSWORD=${identity.password}`, names.postgres,
          "psql", "-h", "127.0.0.1", "-U", identity.role, "-d", target.database,
          "-Atqc", "select count(*) from pg_tables"
        ], false);
        assert.notEqual(rejected.status, 0, `${owner} connected to ${target.database}`);
        assert.match(`${rejected.stdout}\n${rejected.stderr}`, /permission denied for database|does not have CONNECT privilege/);
      }
    }

    assert.equal(probeToken("http://fabric:8082/fabric/catalog", tokens.fabric), "200");
    assert.equal(probeToken("http://fabric:8082/fabric/catalog", tokens.ledger), "401");
    assert.equal(probeToken("http://ledger:8081/ledger/receipts", tokens.ledger), "200");
    assert.equal(probeToken("http://ledger:8081/ledger/receipts", tokens.fabric), "401");

    let before = serviceIDs();
    const oldFabricToken = tokens.fabric;
    tokens.fabric = randomBytes(32).toString("hex");
    await writeEnvironment();
    compose(["config", "--quiet"]);
    recreate("fabric");
    let after = serviceIDs();
    assert.notEqual(after.fabric, before.fabric);
    assert.equal(after.postgres, before.postgres);
    assert.equal(after.ledger, before.ledger);
    assert.equal(probeToken("http://fabric:8082/fabric/catalog", oldFabricToken), "401");
    assert.equal(probeToken("http://fabric:8082/fabric/catalog", tokens.fabric), "200");
    assertHealthyWithoutRestarts();

    before = after;
    const oldLedgerToken = tokens.ledger;
    tokens.ledger = randomBytes(32).toString("hex");
    await writeEnvironment();
    compose(["config", "--quiet"]);
    recreate("ledger");
    after = serviceIDs();
    assert.notEqual(after.ledger, before.ledger);
    assert.equal(after.postgres, before.postgres);
    assert.equal(after.fabric, before.fabric);
    assert.equal(probeToken("http://ledger:8081/ledger/receipts", oldLedgerToken), "401");
    assert.equal(probeToken("http://ledger:8081/ledger/receipts", tokens.ledger), "200");
    assertHealthyWithoutRestarts();
  } finally {
    compose(["down", "--volumes", "--remove-orphans"], false);
    docker(["image", "rm", "-f", image], false);
    await rm(tempRoot, { recursive: true, force: true });
    assert.notEqual(docker(["network", "inspect", network], false).status, 0, "task network was not removed");
    assert.notEqual(docker(["volume", "inspect", postgresVolume], false).status, 0, "task volume was not removed");
    assert.notEqual(docker(["image", "inspect", image], false).status, 0, "task image was not removed");
  }
});
