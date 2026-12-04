import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { installationFailure, installationSecurity, validateInstallationManifest } from "../../tools/ops/installation-manifest.ts";
import { container, deployment, policy, workedInstallation } from "./fixtures/installation.ts";

const cli = fileURLToPath(new URL("../../tools/validate-production-manifest.ts", import.meta.url));
const topologyUrl = new URL("../../deploy/portable/opl-cloud-owner-topology.json", import.meta.url);
const cachedTopology = JSON.parse(await readFile(topologyUrl, "utf8"));
const cachedSecurity = installationSecurity(cachedTopology);

async function invoke(manifest: unknown) {
  let parsed = manifest;
  let report: any;
  if (typeof manifest === "string") {
    try {
      parsed = JSON.parse(manifest);
    } catch {
      report = installationFailure("installation_manifest_json_invalid", cachedSecurity);
    }
  }
  report ??= validateInstallationManifest(parsed, cachedTopology);
  const stdout = `${JSON.stringify(report, null, 2)}\n`;
  const stderr = report.ok ? "" : "installation_manifest_invalid\n";
  return { status: report.ok ? 0 : 1, stdout, stderr, report };
}

async function invokeRealCli(manifest: unknown, executable = cli) {
  const dir = await mkdtemp(join(tmpdir(), "opl-installation-cli-"));
  try {
    const path = join(dir, "rendered.json");
    await writeFile(path, typeof manifest === "string" ? manifest : JSON.stringify(manifest));
    const result = spawnSync(process.execPath, [executable, "--installation-manifest", path], { encoding: "utf8", cwd: dir });
    return { ...result, report: result.stdout ? JSON.parse(result.stdout) : undefined };
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
}

function withLiveWorkspaceBackends() {
  const list = workedInstallation();
  const target = deployment(list, "workspace");
  target.metadata.uid = "workspace-deployment-uid";
  const reference = (resource: any) => ({ apiVersion: resource.apiVersion, kind: resource.kind, name: resource.metadata.name, uid: resource.metadata.uid, controller: true });
  const replicaSet = { apiVersion: "apps/v1", kind: "ReplicaSet", metadata: { name: "workspace-revision", namespace: "installation", uid: "workspace-replicaset-uid", ownerReferences: [reference(target)] }, spec: { template: structuredClone(target.spec.template) } };
  const pod = { apiVersion: "v1", kind: "Pod", metadata: { ...structuredClone(target.spec.template.metadata), name: "workspace-pod", namespace: "installation", uid: "workspace-pod-uid", ownerReferences: [reference(replicaSet)] }, spec: structuredClone(target.spec.template.spec), status: { podIP: "192.0.2.1", podIPs: [{ ip: "192.0.2.1" }, { ip: "2001:db8::1" }] } };
  const service = list.items.find(item => item.kind === "Service" && item.metadata.name === "workspace-rpc");
  service.metadata.uid = "workspace-service-uid";
  const targetRef = { apiVersion: "v1", kind: "Pod", name: pod.metadata.name, namespace: "installation", uid: pod.metadata.uid };
  const endpoints = { apiVersion: "v1", kind: "Endpoints", metadata: { name: service.metadata.name, namespace: "installation" }, subsets: [{ addresses: [{ ip: "192.0.2.1", targetRef }], ports: [{ name: "rpc", port: 8184 }] }] };
  const slice = { apiVersion: "discovery.k8s.io/v1", kind: "EndpointSlice", metadata: { name: "workspace-slice", namespace: "installation", labels: { "kubernetes.io/service-name": service.metadata.name }, ownerReferences: [reference(service)] }, addressType: "IPv6", endpoints: [{ addresses: ["2001:db8::1"], targetRef }], ports: [{ name: "rpc", port: 8184 }] };
  list.items.push(replicaSet, pod, endpoints, slice);
  return { list, target, replicaSet, pod, service, endpoints, slice };
}

test("installation CLI smoke executes through symlink and redacts malformed JSON inputs", async () => {
  const dir = await mkdtemp(join(tmpdir(), "opl-cli-alias-"));
  try {
    const alias = join(dir, "validate.ts");
    await symlink(cli, alias);
    const link = await invokeRealCli(workedInstallation(), alias);
    assert.equal(link.status, 0, link.stderr);
    assert.equal(link.report?.ok, true);
    assert.equal(link.report?.communication.edges.length, 47);

    const bad = await invokeRealCli('{"private":"10.27.6.9","secret":"do-not-disclose",');
    assert.equal(bad.status, 1);
    assert.equal(bad.stderr, "installation_manifest_invalid\n");
    assert.doesNotMatch(bad.stdout + bad.stderr, /10\.27\.6\.9|do-not-disclose|SyntaxError/);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("installation manifest returns executable Serve and BFF RPC edges and consumes explicit graph", async () => {
  const result = await invoke(workedInstallation());
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.report.ok, true);
  assert.equal(result.report.communication.edges.length, 47);
  assert.deepEqual(result.report.communication.security, { tokenMinimumLength: 32 });
  assert.ok(result.report.communication.edges.some(edge => edge.caller === "serve" && edge.target === "workspace" && edge.port === 8184));
  assert.ok(result.report.communication.edges.some(edge => edge.caller === "tenant" && edge.target === "serve" && edge.port === 8185));
  assert.ok(result.report.communication.edges.some(edge => edge.caller === "console_bff" && edge.target === "workspace"));
});

test("installation manifest enforces daemon argv, competing listener, Secret ref, and NetworkPolicy boundaries", async () => {
  const probeList = workedInstallation();
  container(probeList, "serve").args = ["probe-workspace-access"];
  const probeRes = await invoke(probeList);
  assert.equal(probeRes.status, 1);
  assert.ok(probeRes.report.errors.some(e => e.code === "installation_process_unproven"));

  const dualListener = workedInstallation();
  container(dualListener, "fabric").env.push({ name: "FABRIC_ADDR", value: ":8188" });
  const conflict = await invoke(dualListener);
  assert.equal(conflict.status, 1);
  assert.ok(conflict.report.errors.some(e => ["rpc_service_backend_ambiguous", "rpc_target_port_invalid", "installation_listener_conflict"].includes(e.code)));

  const plainToken = workedInstallation();
  const entry = container(plainToken, "serve").env.find(e => e.name === "OPL_WORKSPACE_TOKEN");
  delete entry.valueFrom;
  entry.value = "do-not-disclose-token-".repeat(3);
  const tokenRes = await invoke(plainToken);
  assert.equal(tokenRes.status, 1);
  assert.ok(tokenRes.report.errors.some(e => e.code === "rpc_token_ref_invalid"));
  assert.doesNotMatch(tokenRes.stdout + tokenRes.stderr, /do-not-disclose-token/);

  const unisolated = workedInstallation();
  unisolated.items = unisolated.items.filter(item => item !== policy(unisolated, "workspace"));
  const netRes = await invoke(unisolated);
  assert.equal(netRes.status, 1);
  assert.ok(netRes.report.errors.some(e => e.code === "rpc_ingress_unisolated"));
});

test("installation manifest validates live ReplicaSet/Pod/Endpoint ownership and admits empty or upgrading endpoints", async () => {
  const live = withLiveWorkspaceBackends();
  assert.equal((await invoke(live.list)).status, 0);

  const upgrading = withLiveWorkspaceBackends();
  upgrading.target.spec.template.spec.containers[0].image = "example.invalid/new-product:2";
  assert.equal((await invoke(upgrading.list)).status, 0);

  const emptyEndpoints = withLiveWorkspaceBackends();
  emptyEndpoints.endpoints.subsets = [];
  emptyEndpoints.slice.endpoints = [];
  assert.equal((await invoke(emptyEndpoints.list)).status, 0);

  for (const [reasonCode, mutate] of [
    ["endpoint_pod_absent", (f: ReturnType<typeof withLiveWorkspaceBackends>) => { f.endpoints.subsets[0].addresses[0].targetRef.uid = "replaced-pod"; }],
    ["endpoint_address_mismatch", (f: ReturnType<typeof withLiveWorkspaceBackends>) => { f.endpoints.subsets[0].addresses[0].ip = "192.0.2.99"; }],
    ["pod_owner_chain_unproven", (f: ReturnType<typeof withLiveWorkspaceBackends>) => { f.replicaSet.metadata.ownerReferences[0].uid = "replaced-deployment"; }],
    ["endpoint_pod_port_conflict", (f: ReturnType<typeof withLiveWorkspaceBackends>) => { f.pod.spec.containers.push({ name: "live-sidecar", image: "example.invalid/sidecar:1", ports: [{ containerPort: 8184 }] }); }],
  ] as const) {
    const f = withLiveWorkspaceBackends();
    mutate(f);
    const r = await invoke(f.list);
    assert.equal(r.status, 1, reasonCode);
    assert.ok(r.report.errors.some(e => e.code === "rpc_service_backend_ambiguous" && e.reasonCode === reasonCode));
  }
});

test("installation manifest resolves ConfigMap envFrom and listener defaults while rejecting Secret envFrom", async () => {
  const list = workedInstallation();
  list.items.push({ apiVersion: "v1", kind: "ConfigMap", metadata: { name: "shared", namespace: "installation" }, data: {
    OPL_CLOUD_IDENTITY_URL: "gateway-integration-rpc:9187",
    OPL_WORKSPACE_ADDR: "__SHADOWED_ADDRESS__"
  } });
  container(list, "serve").envFrom = [{ configMapRef: { name: "shared" } }];
  container(list, "serve").env = container(list, "serve").env.filter(e => e.name !== "OPL_CLOUD_IDENTITY_URL");
  assert.equal((await invoke(list)).status, 0);

  container(list, "serve").envFrom.push({ secretRef: { name: "opaque-secret" } });
  const opaque = await invoke(list);
  assert.equal(opaque.status, 1);
  assert.ok(opaque.report.errors.some(e => e.code === "installation_env_from_unproven"));
});
