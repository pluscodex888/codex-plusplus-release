import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile, mkdtemp, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';
import { classifyImpacts } from './release-product-entry.mjs';
import { computePhaseIdentity } from './release-phase-checkpoint.mjs';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const manifest = JSON.parse(await readFile(resolve(root, 'maintenance/release-phases.product.json'), 'utf8'));
const helper = 'scripts/lib/team-command-runtime-authority.mjs';
const authority = 'packages/installer/assets/windows-service-host/embedded/team-command-runtime-authority.json';
const native = [
  ...['main.go', 'team_command_authority.go', 'team_command_authority_host.go', 'team_command_inhibit_windows.go'].map(name => 'packages/installer/assets/windows-service-host/' + name),
  ...['apply.go', 'team_command_authority.go', 'team_command_inhibit_windows.go'].map(name => 'packages/installer/assets/windows-update-worker/' + name),
];
const report = 'maintenance/team-command-authority-delivery-20261007/README.md';
const unit = 'scripts/team-command-runtime-authority.test.mjs';
const phases = ['package-self-update', 'package-windows-nsis'].map(id => manifest.phases.find(phase => phase.phaseId === id));
const context = { rootDir: root, phases: manifest.phases.map(phase => ({ ...phase, inputFiles: phase.inputFiles.map(file => resolve(root, file)) })) };

test('authority and shared validator are exact inputs of both packages; native leaves use the original self-update dependency', () => {
  for (const phase of phases) for (const file of [helper, authority]) assert.equal(phase.inputFiles.filter(value => value === file).length, 1);
  for (const file of native) assert.equal(phases[0].inputFiles.filter(value => value === file).length, 1);
  assert.ok(phases[1].dependsOn.includes('package-self-update'));
  const impact = classifyImpacts({ manifest, context, changedFiles: [helper, authority, ...native, report, unit] });
  assert.deepEqual(impact.unclassified, []);
  for (const file of [helper, authority]) assert.deepEqual(impact.classified.find(row => row.path === file).phaseIds, ['package-self-update', 'package-windows-nsis']);
  for (const file of native) assert.deepEqual(impact.classified.find(row => row.path === file).phaseIds, ['package-self-update']);
  for (const file of [report, unit]) assert.equal(impact.classified.find(row => row.path === file).classification, 'non-product');
});
test('real checkpoint digest calculation changes only for selected product bytes, with tiny synthetic files and no full tree hash', async () => {
  // Only test newly declared direct inputs. Synthetic identities are never
  // persisted as passed product stages or release authority.
  const selected = new Set([helper, authority, ...native]);
  const temp = await mkdtemp(resolve(tmpdir(), 'phase-fixture-'));
  assert.ok(temp.toLowerCase().startsWith('D:\\team-scratch\\'));
  const data = new Map([...selected].map((file, index) => [file, resolve(temp, `input-${index}.fixture`)]));
  for (const [file, target] of data) await writeFile(target, 'synthetic phase fixture for ' + file);
  const projected = phases.map(phase => ({ ...phase, inputFiles: phase.inputFiles.filter(file => selected.has(file)).map(file => data.get(file)), changeEvidenceFiles: [] }));
  const identities = () => Promise.all(projected.map(phase => computePhaseIdentity(phase)));
  const before = await identities();
  await writeFile(resolve(temp, 'report.fixture'), 'synthetic report update');
  assert.deepEqual((await identities()).map(row => row.inputDigest), before.map(row => row.inputDigest));
  const original = await readFile(data.get(authority)); await writeFile(data.get(authority), 'synthetic changed disabled metadata');
  const metadata = await identities();
  for (let index = 0; index < 2; index++) assert.notEqual(metadata[index].inputDigest, before[index].inputDigest);
  await writeFile(data.get(authority), original); await writeFile(data.get(native[1]), 'synthetic changed native source');
  const changedNative = await identities();
  assert.notEqual(changedNative[0].inputDigest, before[0].inputDigest);
  assert.equal(changedNative[1].inputDigest, before[1].inputDigest);
});
test('default embedded metadata is disabled and does not change the eight-resource manifest', async () => {
  assert.deepEqual(JSON.parse(await readFile(resolve(root, authority), 'utf8')), { schema: 'team-command-runtime-authority/v1', status: 'disabled' });
  const release = JSON.parse(await readFile(resolve(root, 'packages/installer/assets/windows-service-host/embedded/resource-release.json'), 'utf8'));
  assert.equal(release.resources.length, 8);
  assert.ok(release.resources.every(resource => !resource.fileName.includes('command-runtime-authority')));
});
