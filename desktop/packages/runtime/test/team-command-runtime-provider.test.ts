import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { syncBuiltinESMExports } from "node:module";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { provideWindowsTeamCommandRuntime, TEAM_COMMAND_RUNTIME_AUTHORITY_FILE, TEAM_COMMAND_RUNTIME_INHIBIT_FILE,
  TEAM_COMMAND_RUNTIME_MAINTENANCE_PROTOCOL } from "../src/team/team-command-runtime-provider";

function fixture() {
  const root = mkdtempSync(join(tmpdir(), "tcp-")); mkdirSync(join(root, "runtime", "node"), { recursive: true });
  const node = Buffer.from("synthetic-node-not-a-product"), worker = Buffer.from("synthetic-worker-not-a-product");
  const runtime = { platform: "windows", candidate_id: "synthetic-test", node_version: "v24.18.0", node_sha256: teamBytesDigest(node),
    worker_sha256: teamBytesDigest(worker), runner_sha256: "c".repeat(64), isolation_evidence_digest: "d".repeat(64) };
  const authority = { schema: "team-command-runtime-authority/v1", status: "released", runtime,
    maintenance_protocol: TEAM_COMMAND_RUNTIME_MAINTENANCE_PROTOCOL,
    runner_profile: "node-json-function/v1", resource_set_sha256: "a".repeat(64), valid_until_ms: 2000 };
  const manifest = { schemaVersion: 1, kind: "codex-plusplus-service-embedded-resource-release", resourceSetSchemaVersion: 1,
    resourceSetSha256: authority.resource_set_sha256, resources: [
      { name: "node", fileName: "runtime/node/node.exe", componentVersion: runtime.node_version, sha256: runtime.node_sha256 },
      { name: "multinode-proxy", fileName: "codexpp-multinode-proxy.exe", sha256: runtime.worker_sha256 }] };
  const nodePath = join(root, "runtime", "node", "node.exe"), workerPath = join(root, "codexpp-multinode-proxy.exe");
  const authorityPath = join(root, TEAM_COMMAND_RUNTIME_AUTHORITY_FILE), manifestPath = join(root, "resource-release.json");
  writeFileSync(nodePath, node); writeFileSync(workerPath, worker);
  const save = () => { writeFileSync(authorityPath, JSON.stringify(authority)); writeFileSync(manifestPath, JSON.stringify(manifest)); }; save();
  let identityReads = 0, current = true, clock = 1000;
  const abort = new AbortController();
  const input = { serviceRoot: root, workerExecutable: workerPath, signal: abort.signal, now: () => clock,
    assertCurrent() { if (!current) throw Error("owner-revoked"); },
    identity() { identityReads++; return { deviceId: "synthetic-device", devicePublicKey: Buffer.alloc(32).toString("base64"),
      assertCurrent() { if (!current) throw Error("identity-revoked"); }, async sign() { return Buffer.alloc(64); } }; } };
  return { root, nodePath, workerPath, authorityPath, manifestPath, authority, manifest, save, input, abort,
    reads: () => identityReads, revoke: () => { current = false; }, advance: () => { clock = 2000; } };
}

test("fixed resource paths produce a fenced source without running binaries or advertising a capability", async () => {
  const f = fixture(), source = await provideWindowsTeamCommandRuntime(f.input);
  assert.ok(source); assert.deepEqual(source.runtime, f.authority.runtime); assert.equal(f.reads(), 1);
  assert.deepEqual(Object.keys(source).sort(), ["assertCurrent", "identity", "runtime"]);
  source.assertCurrent(); assert.ok(Object.isFrozen(source.runtime));
});

test("missing and pending declarations disable command without accessing identity", async () => {
  const f = fixture(); f.input.serviceRoot = join(f.root, "missing");
  assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 0);
  f.input.serviceRoot = f.root; f.authority.status = "pending"; f.save();
  assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 0);
});

test("legacy released declarations do not prove maintenance inhibition support", async () => {
  const f = fixture();
  const { maintenance_protocol: _, ...legacy } = f.authority;
  writeFileSync(f.authorityPath, JSON.stringify(legacy));
  assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 0);
  f.authority.maintenance_protocol = "unknown"; f.save();
  assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 0);
});

test("any maintenance marker inhibits only the optional command source", async t => {
  for (const kind of ["active", "completed", "malformed", "directory"]) await t.test(kind, async () => {
    const f = fixture(), marker = join(f.root, TEAM_COMMAND_RUNTIME_INHIBIT_FILE);
    if (kind === "directory") mkdirSync(marker);
    else writeFileSync(marker, kind === "malformed" ? "" : JSON.stringify({ state: kind }));
    assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 0);
  });
});

test("existing source stays revoked after authority sharing conflict ends while independent marker remains", async () => {
  const f = fixture(), source = await provideWindowsTeamCommandRuntime(f.input); assert.ok(source);
  const before = readFileSync(f.authorityPath);
  writeFileSync(join(f.root, TEAM_COMMAND_RUNTIME_INHIBIT_FILE), '{"state":"active"}');
  assert.throws(() => source.assertCurrent(), /source_unavailable/);
  // The Go process fixture supplies the real sharing conflict; here the real
  // provider must still deny the unchanged, readable released bytes afterwards.
  assert.deepEqual(readFileSync(f.authorityPath), before);
  assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined);
  assert.throws(() => source.assertCurrent(), /source_unavailable/);
});

test("marker lookup errors cannot masquerade as absence", async () => {
  const f = fixture(), source = await provideWindowsTeamCommandRuntime(f.input); assert.ok(source);
  const fs = require("node:fs") as { lstatSync: typeof import("node:fs").lstatSync }, original = fs.lstatSync;
  fs.lstatSync = ((path: Parameters<typeof original>[0], ...args: unknown[]) => {
    if (String(path) === join(f.root, TEAM_COMMAND_RUNTIME_INHIBIT_FILE)) throw Object.assign(Error("fixture denied"), { code: "EACCES" });
    return (original as Function)(path, ...args);
  }) as typeof original; syncBuiltinESMExports();
  try {
    assert.throws(() => source.assertCurrent(), /source_unavailable/);
    assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined);
  } finally { fs.lstatSync = original; syncBuiltinESMExports(); }
});

test("marker published during measurement or identity acquisition is detected by the trailing check", async t => {
  await t.test("measurement", async () => {
    const f = fixture(), fs = require("node:fs") as typeof import("node:fs"), original = fs.readSync;
    let inserted = false;
    fs.readSync = ((...args: unknown[]) => {
      const result = (original as Function)(...args);
      if (!inserted) { inserted = true; writeFileSync(join(f.root, TEAM_COMMAND_RUNTIME_INHIBIT_FILE), "active"); }
      return result;
    }) as typeof original; syncBuiltinESMExports();
    try { assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 0); }
    finally { fs.readSync = original; syncBuiltinESMExports(); }
  });
  await t.test("identity", async () => {
    const f = fixture(), original = f.input.identity;
    f.input.identity = () => { const result = original(); writeFileSync(join(f.root, TEAM_COMMAND_RUNTIME_INHIBIT_FILE), "active"); return result; };
    assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 1);
  });
});

test("manifest, tuple and exact product paths fail closed independently", async t => {
  const changes: Record<string, (f: ReturnType<typeof fixture>) => void> = {
    "wrong fixed Node path": f => { f.manifest.resources[0].fileName = "../../node.exe"; f.save(); },
    "duplicate Node": f => { f.manifest.resources.push(f.manifest.resources[0]); f.save(); },
    "wrong Node version": f => { f.manifest.resources[0].componentVersion = "v24.17.0"; f.save(); },
    "wrong resource set": f => { f.manifest.resourceSetSha256 = "b".repeat(64); f.save(); },
    "worker selection outside resource root": f => { f.input.workerExecutable = join(f.root, "other.exe"); },
    "Node bytes mismatch": f => { writeFileSync(f.nodePath, "wrong"); },
    "worker bytes mismatch": f => { writeFileSync(f.workerPath, "wrong"); },
    "invalid runtime digest": f => { f.authority.runtime.runner_sha256 = "z".repeat(64); f.save(); },
    "unknown declaration field": f => { writeFileSync(f.authorityPath, JSON.stringify({ ...f.authority, arbitrary_command: "bad" })); },
    "expired declaration": f => { f.advance(); },
  };
  for (const [name, change] of Object.entries(changes)) await t.test(name, async () => {
    const f = fixture(); change(f); assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(f.reads(), 0);
  });
});

test("no environment or PATH fallback can replace the declared Node", async () => {
  const f = fixture(); writeFileSync(f.nodePath, "wrong");
  const previous = process.env.CODEXPP_NODE_PATH; process.env.CODEXPP_NODE_PATH = process.execPath;
  try { assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); }
  finally { if (previous === undefined) delete process.env.CODEXPP_NODE_PATH; else process.env.CODEXPP_NODE_PATH = previous; }
});

test("opened descriptor must match the path identity even when substituted bytes are identical", async () => {
  const f = fixture(), other = join(f.root, "identical-other-node.exe");
  writeFileSync(other, readFileSync(f.nodePath));
  const fs = require("node:fs") as typeof import("node:fs"), original = fs.openSync;
  let substituted = false;
  fs.openSync = ((path: Parameters<typeof original>[0], ...args: unknown[]) => {
    if (String(path) === f.nodePath) { substituted = true; return (original as Function)(other, ...args); }
    return (original as Function)(path, ...args);
  }) as typeof original; syncBuiltinESMExports();
  try { assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined); assert.equal(substituted, true); assert.equal(f.reads(), 0); }
  finally { fs.openSync = original; syncBuiltinESMExports(); }
});

test("binary measurement uses fixed chunks and retains only digest and identity in the source", async () => {
  const f = fixture(), bytes = Buffer.alloc(2 * 1024 * 1024 + 3, 0x5a);
  writeFileSync(f.nodePath, bytes); f.authority.runtime.node_sha256 = teamBytesDigest(bytes);
  f.manifest.resources[0].sha256 = f.authority.runtime.node_sha256; f.save();
  const fs = require("node:fs") as typeof import("node:fs"), original = fs.readSync;
  let reads = 0, maximum = 0;
  fs.readSync = ((fd: number, buffer: NodeJS.ArrayBufferView, ...args: unknown[]) => {
    reads++; maximum = Math.max(maximum, buffer.byteLength); return (original as Function)(fd, buffer, ...args);
  }) as typeof original; syncBuiltinESMExports();
  try {
    const source = await provideWindowsTeamCommandRuntime(f.input); assert.ok(source); source.assertCurrent();
    assert.ok(reads > 32); assert.equal(maximum, 64 * 1024);
    assert.deepEqual(Object.keys(source).sort(), ["assertCurrent", "identity", "runtime"]);
  } finally { fs.readSync = original; syncBuiltinESMExports(); }
});

test("source fence rejects expiry, declaration and executable replacement after preparation", async t => {
  for (const name of ["expiry", "authority", "manifest", "node", "worker"]) await t.test(name, async () => {
    const f = fixture(), source = await provideWindowsTeamCommandRuntime(f.input); assert.ok(source);
    if (name === "expiry") f.advance();
    else writeFileSync(name === "authority" ? f.authorityPath : name === "manifest" ? f.manifestPath : name === "node" ? f.nodePath : f.workerPath, "changed");
    assert.throws(() => source.assertCurrent(), /source_unavailable/);
  });
});

test("missing existing identity disables command; revocation and abort remain errors", async () => {
  const f = fixture(); f.input.identity = () => { throw Error("no existing identity"); };
  assert.equal(await provideWindowsTeamCommandRuntime(f.input), undefined);
  f.revoke(); await assert.rejects(provideWindowsTeamCommandRuntime(f.input), /owner-revoked/);
  const g = fixture(); g.abort.abort(Error("cancelled")); await assert.rejects(provideWindowsTeamCommandRuntime(g.input), /cancelled/);
  const h = fixture(), source = await provideWindowsTeamCommandRuntime(h.input); assert.ok(source); h.revoke();
  assert.throws(() => source.assertCurrent(), /owner-revoked/);
});

test("main wires the existing key and noncreating stable device ID to the optional provider", () => {
  const main = readFileSync(join(__dirname, "../src/main.ts"), "utf8");
  const start = main.indexOf("commandRuntimeSource: input => provideWindowsTeamCommandRuntime(");
  assert.ok(start > 0); const assembly = main.slice(start, main.indexOf("    transport:", start));
  assert.match(assembly, /serviceRoot: windowsServiceResourceRootForRuntime\(\)/);
  assert.match(assembly, /readFileSync\(MOBILE_CONTROL_IDENTITY_PRIVATE_KEY_FILE\)/);
  assert.match(assembly, /resolveDesktopMobileControlStableAgentInstanceIdV1\(readOrCreateMobileControlAgentInstanceId\(false\)/);
  assert.doesNotMatch(assembly, /generateKey|X25519|nodeExecutableForRuntimeHelper|process\.env/);
});
