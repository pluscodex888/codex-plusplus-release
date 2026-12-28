import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { createRequire, syncBuiltinESMExports } from 'node:module';
import { runInNewContext } from 'node:vm';
import { fileURLToPath } from 'node:url';
import { attachWindowsResourceSetDigest } from './windows-resource-set.mjs';
import { TEAM_COMMAND_AUTHORITY_FILE, TEAM_COMMAND_DISABLED_AUTHORITY, authorityFromReviewedDecision,
  validateTeamCommandAuthority, prepareEmbeddedTeamCommandAuthority, readPackagedTeamCommandAuthority,
  assertEmbeddedTeamCommandAuthority } from './lib/team-command-runtime-authority.mjs';

const hash = raw => createHash('sha256').update(raw).digest('hex');
const bytes = value => Buffer.from(JSON.stringify(value));
function fixture() {
  const manifest = attachWindowsResourceSetDigest({ schemaVersion: 1, kind: 'codex-plusplus-service-embedded-resource-release',
    releaseVersion: '2.1.1', resources: [
      { name: 'node', componentVersion: 'v24.18.0', releaseVersion: '2.1.1', fileName: 'runtime/node/node.exe', resourcePath: 'embedded/node.exe.gz', sha256: 'a'.repeat(64) },
      { name: 'multinode-proxy', componentVersion: '2.1.1', releaseVersion: '2.1.1', fileName: 'codexpp-multinode-proxy.exe', resourcePath: 'embedded/codexpp-multinode-proxy.exe.gz', sha256: 'b'.repeat(64) },
    ] });
  const authority = { schema: 'team-command-runtime-authority/v1', status: 'released', runtime: {
    platform: 'windows', candidate_id: 'synthetic-authority-test-only', node_version: 'v24.18.0', node_sha256: 'a'.repeat(64),
    worker_sha256: 'b'.repeat(64), runner_sha256: 'c'.repeat(64), isolation_evidence_digest: 'd'.repeat(64) },
    runner_profile: 'node-json-function/v1', resource_set_sha256: manifest.resourceSetSha256, valid_until_ms: 2000,
    maintenance_protocol: 'inhibit-owner-cas/v1' };
  return { manifest, authority };
}
test('reviewed synthetic decision preserves the exact tuple without entering the resource digest', () => {
  const { manifest, authority } = fixture(), before = bytes(manifest);
  const decision = bytes({ schema: 'team-command-runtime-release-decision/v1', status: 'approved', authority });
  const result = authorityFromReviewedDecision(decision, hash(decision), manifest, 1000);
  assert.deepEqual(JSON.parse(result), authority);
  assert.deepEqual(bytes(manifest), before);
  assert.equal(validateTeamCommandAuthority(result, manifest, 1000).sha256, hash(result));
  assert.equal(manifest.resources.length, 2, 'the synthetic resource list was not extended');
});
test('every declaration identity field and finite expiry is required', async t => {
  const changes = {
    pending: a => { a.status = 'pending'; }, expiry: a => { a.valid_until_ms = 1000; },
    legacyMaintenance: a => { delete a.maintenance_protocol; }, unknownMaintenance: a => { a.maintenance_protocol = 'future'; },
    noninteger: a => { a.valid_until_ms = 2000.5; }, unsafeinteger: a => { a.valid_until_ms = 2 ** 53; },
    missing: a => { delete a.runtime.runner_sha256; }, extra: a => { a.approved = true; },
    extraRuntime: a => { a.runtime.executable = 'anything'; }, platform: a => { a.runtime.platform = 'linux'; },
    identifier: a => { a.runtime.candidate_id = '../outside'; }, version: a => { a.runtime.node_version = 'v24.18.1'; },
    node: a => { a.runtime.node_sha256 = 'f'.repeat(64); }, worker: a => { a.runtime.worker_sha256 = 'f'.repeat(64); },
    runner: a => { a.runtime.runner_sha256 = 'z'.repeat(64); }, isolation: a => { a.runtime.isolation_evidence_digest = ''; },
    profile: a => { a.runner_profile = 'shell/v1'; }, resourceSet: a => { a.resource_set_sha256 = 'f'.repeat(64); },
  };
  for (const [name, change] of Object.entries(changes)) await t.test(name, () => {
    const { manifest, authority } = fixture(); change(authority);
    assert.throws(() => validateTeamCommandAuthority(bytes(authority), manifest, 1000));
  });
});
test('changed resource paths and resource digest cannot be covered by a copied approval', () => {
  for (const kind of ['path', 'digest', 'duplicate']) {
    const { manifest, authority } = fixture();
    if (kind === 'path') manifest.resources[0].fileName = 'other-node.exe';
    if (kind === 'digest') manifest.resources[0].sha256 = 'f'.repeat(64);
    if (kind === 'duplicate') manifest.resources.push({ ...manifest.resources[0] });
    assert.throws(() => validateTeamCommandAuthority(bytes(authority), manifest, 1000));
  }
});
test('raw decision needs the reviewed digest, exact fields and a released authority', () => {
  const { manifest, authority } = fixture();
  for (const decision of [
    { schema: 'team-command-runtime-release-decision/v1', status: 'pending', authority },
    { schema: 'team-command-runtime-release-decision/v1', status: 'approved', authority, ignored: true },
    { schema: 'team-command-runtime-release-decision/v1', status: 'approved', authority: JSON.parse(TEAM_COMMAND_DISABLED_AUTHORITY) },
  ]) { const raw = bytes(decision); assert.throws(() => authorityFromReviewedDecision(raw, hash(raw), manifest, 1000)); }
  const raw = bytes({ schema: 'team-command-runtime-release-decision/v1', status: 'approved', authority });
  assert.throws(() => authorityFromReviewedDecision(raw, '0'.repeat(64), manifest, 1000));
});
test('duplicates, invalid UTF8, trailing JSON and oversized declarations reject', () => {
  const { manifest, authority } = fixture(), raw = bytes(authority);
  for (const invalid of [Buffer.from(raw.toString().replace('"status":', '"status":"pending","status":')),
    Buffer.from(raw.toString().replace('"status":', '"sta\\u0074us":"pending","status":')),
    Buffer.concat([raw, Buffer.from('{}')]), Buffer.alloc(32769, 32), Buffer.from([0xff]), Buffer.from('null')]) {
    assert.throws(() => validateTeamCommandAuthority(invalid, manifest, 1000));
  }
});
test('ordinary missing metadata needs no probe and a no-decision build replaces stale approval with disabled bytes', () => {
  const { manifest, authority } = fixture(), root = mkdtempSync(join(tmpdir(), 'authority-'));
  assert.equal(readPackagedTeamCommandAuthority(root, manifest, 1000), null);
  assertEmbeddedTeamCommandAuthority(null, 'legacy watcher output');
  writeFileSync(join(root, TEAM_COMMAND_AUTHORITY_FILE), bytes(authority));
  prepareEmbeddedTeamCommandAuthority({ repositoryRoot: root, embeddedDirectory: root, manifest, now: 1000 });
  assert.deepEqual(readFileSync(join(root, TEAM_COMMAND_AUTHORITY_FILE)), TEAM_COMMAND_DISABLED_AUTHORITY);
  assert.equal(readPackagedTeamCommandAuthority(root, manifest, 1000).status, 'disabled');
});
test('builder consumes only the exact committed canonical reviewed decision', () => {
  const { manifest, authority } = fixture(), root = mkdtempSync(join(tmpdir(), 'authority-'));
  const embedded = join(root, 'embedded'); mkdirSync(embedded);
  const raw = bytes({ schema: 'team-command-runtime-release-decision/v1', status: 'approved', authority });
  writeFileSync(join(root, 'decision.json'), raw);
  const cp = createRequire(import.meta.url)('node:child_process'), original = cp.execFileSync;
  const input = { repositoryRoot: root, embeddedDirectory: embedded, manifest,
    decisionPath: 'decision.json', decisionSha256: hash(raw), now: 1000 };
  try {
    cp.execFileSync = (command, args) => { assert.equal(command, 'git'); assert.deepEqual(args, ['show', 'HEAD:decision.json']); return raw; };
    syncBuiltinESMExports();
    assert.equal(prepareEmbeddedTeamCommandAuthority(input).status, 'released');
    cp.execFileSync = () => Buffer.from('unrelated committed bytes'); syncBuiltinESMExports();
    assert.throws(() => prepareEmbeddedTeamCommandAuthority(input));
    assert.throws(() => prepareEmbeddedTeamCommandAuthority({ ...input, decisionPath: '../outside.json' }));
    assert.throws(() => prepareEmbeddedTeamCommandAuthority({ ...input, decisionSha256: undefined }));
  } finally { cp.execFileSync = original; syncBuiltinESMExports(); }
});
test('packaging requires exactly one probe identity for optional metadata', () => {
  const { manifest, authority } = fixture(), result = validateTeamCommandAuthority(bytes(authority), manifest, 1000);
  const line = `team command authority ok: status=released sha=${result.sha256}`;
  assertEmbeddedTeamCommandAuthority(result, `existing eight resource lines\n${line}\n`);
  assert.throws(() => assertEmbeddedTeamCommandAuthority(null, line), 'removing sidecar cannot hide an embedded released declaration');
  for (const output of ['', line + '\n' + line, line.replace(result.sha256, 'e'.repeat(64)), line.replace('released', 'disabled')]) {
    assert.throws(() => assertEmbeddedTeamCommandAuthority(result, output));
  }
});
test('sole builder and both packagers consume the shared optional authority checks', () => {
  const repo = dirname(dirname(fileURLToPath(import.meta.url)));
  const builder = readFileSync(join(repo, 'packages/installer/scripts/build-windows-service-host.mjs'), 'utf8');
  assert.ok(builder.indexOf('prepareEmbeddedTeamCommandAuthority({') < builder.indexOf('const result = spawnSync('));
  assert.ok(builder.indexOf('commandAuthorityArgs.length !== 0') < builder.indexOf('prepareEmbeddedNodeRuntime();'));
  for (const path of ['scripts/package-self-update.mjs', 'scripts/package-windows-installer.mjs']) {
    const source = readFileSync(join(repo, path), 'utf8');
    assert.match(source, /readPackagedTeamCommandAuthority\(dirname\(releaseManifestPath\), (?:releaseManifest|manifest)\)/);
    assert.match(source, /assertEmbeddedTeamCommandAuthority\(commandRuntimeAuthority,/);
  }
});

test('actual installer packaging branch probes missing and present metadata exactly once', async t => {
  const repo = dirname(dirname(fileURLToPath(import.meta.url)));
  const source = readFileSync(join(repo, 'scripts/package-windows-installer.mjs'), 'utf8');
  const ts = createRequire(import.meta.url)('typescript');
  const tree = ts.createSourceFile('package-windows-installer.mjs', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.JS);
  const declaration = tree.statements.find(statement => ts.isFunctionDeclaration(statement) && statement.name?.text === 'readPackagedWindowsResourceSet');
  assert.ok(declaration);
  const { manifest, authority } = fixture(), present = validateTeamCommandAuthority(bytes(authority), manifest, 1000);
  const proof = `team command authority ok: status=released sha=${present.sha256}\n`;
  for (const [name, metadata, output, rejected] of [
    ['legacy no metadata', null, 'legacy eight resource output\n', false],
    ['removed sidecar cannot hide embedded released authority', null, proof, true],
    ['same released metadata and embedded bytes', present, proof, false],
    ['changed embedded bytes', present, proof.replace(present.sha256, 'e'.repeat(64)), true],
  ]) await t.test(name, () => {
    const calls = [], nextGate = Error('synthetic stop before unrelated native Host gate');
    const readPackaged = runInNewContext('(' + declaration.getText(tree) + ')', {
      join, dirname, version: '2.1.1', existsSync: () => true,
      readFileSync: () => bytes(manifest), resolvePublishedNativeResourceVersion: () => '2.1.1',
      readPackagedTeamCommandAuthority: () => { calls.push('read-sidecar'); return metadata; },
      assertEmbeddedTeamCommandAuthority,
      execFileSync: (_executable, args) => { assert.equal(JSON.stringify(args), '["--verify-embedded-manifest"]'); calls.push('probe'); return output; },
      assertWindowsResourceSetDigest: () => ({ releaseVersion: '2.1.1', sha256: manifest.resourceSetSha256 }),
      assertManagedHostImportLockBundle: () => { calls.push('next-gate'); throw nextGate; },
    });
    if (rejected) assert.throws(() => readPackaged(join(tmpdir(), 'synthetic-package')), /team_command_runtime_release_authority_invalid/);
    else assert.throws(() => readPackaged(join(tmpdir(), 'synthetic-package')), error => error === nextGate);
    assert.deepEqual(calls, rejected ? ['read-sidecar', 'probe'] : ['read-sidecar', 'probe', 'next-gate']);
  });
});
