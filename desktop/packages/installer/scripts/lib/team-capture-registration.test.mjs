import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync, symlinkSync } from 'node:fs';
import { resolve, dirname, join } from 'node:path';
import { readTeamCaptureRegistration, validateTeamCaptureFonts } from './team-capture-registration.mjs';

const parent = 'D:/team-scratch/team-capture-registration-tests';
mkdirSync(parent, { recursive: true });
const root = mkdtempSync(join(parent, 'case-'));
const hash = bytes => createHash('sha256').update(bytes).digest('hex');
const runtime = JSON.parse(readFileSync(new URL('../../assets/team-capture-runtime.json', import.meta.url)));
let sequence = 0;
function fixture() {
  const repo = join(root, String(++sequence));
  const path = 'maintenance/environment/environment.json';
  const put = (relative, value) => {
    const file = resolve(repo, relative); mkdirSync(dirname(file), { recursive: true });
    const raw = typeof value === 'string' ? value : JSON.stringify(value);
    writeFileSync(file, raw); return hash(raw);
  };
  put('packages/installer/assets/team-capture-runtime.json', runtime);
  const host = put('maintenance/environment/host.cjs', '// inert test host; never executed');
  const font = put('maintenance/environment/font-set.json', { schema: 'team-capture-font-set/v1', scope:'registered-windows-font-files',files:[{name:'fixture.ttf',sha256:'1'.repeat(64),size_bytes:16}] });
  const receipt = { path: 'maintenance/prior/security-result.json', sha256: put('maintenance/prior/security-result.json', { fixture_only: true }) };
  const evidence = { schema: 'team-capture-environment-security/v1', status: 'passed', profile_id: 'test-only',
    executable_sha256: runtime.executable_sha256, host_sha256: host, font_set_sha256: font, receipts: [receipt] };
  const security = put('maintenance/environment/security-evidence.json', evidence);
  const manifest = { schema: 'team-runtime-electron-installed/v2', profile_id: 'test-only', executable_sha256: runtime.executable_sha256,
    host_sha256: host, font_set_sha256: font, security_evidence_sha256: security,
    electron_version: runtime.electron_version, chrome_version: runtime.chrome_version, node_version: runtime.node_version,
    locale: 'en-US', timezone: 'UTC', color_scheme: 'light' };
  put(path, manifest);
  return { repo, path, put, manifest, evidence, load: () => readTeamCaptureRegistration(repo, path),
    update: () => put(path, manifest), updateEvidence: () => { manifest.security_evidence_sha256 = put('maintenance/environment/security-evidence.json', evidence); put(path, manifest); } };
}

test('registration binds exact bytes and complete consumed receipt inputs', () => {
  const f = fixture(), result = f.load();
  assert.equal(result.sha256, hash(readFileSync(resolve(f.repo, f.path))));
  assert.equal(result.inputs.length, 6);
  for (const row of result.inputs) assert.equal(row.sha256, hash(readFileSync(resolve(f.repo, row.path))));
  assert.equal(result.profileId, 'test-only');
});

test('font inventory refuses traversal, duplicates, false scope, and unbounded entries',()=>{
  const fresh=()=>({schema:'team-capture-font-set/v1',scope:'registered-windows-font-files',files:[{name:'Arial.ttf',sha256:'1'.repeat(64),size_bytes:16}]});
  assert.equal(validateTeamCaptureFonts(fresh()).files.length,1);
  for(const change of [v=>v.files=[],v=>v.scope='all-system-fonts',v=>v.extra=true,
    v=>v.files.push({...v.files[0],name:'arial.TTF'}),v=>v.files[0].name='../other.ttf',
    v=>v.files[0].name='C:/other.ttf',v=>v.files[0].name='file:ads.ttf',v=>v.files[0].name='font..ttf',
    v=>v.files[0].sha256='x'.repeat(64),v=>v.files[0].size_bytes=0,v=>v.files[0].size_bytes=1.5,
    v=>v.files[0].size_bytes=32*1024*1024+1,v=>v.files=Array.from({length:9},(_,i)=>({...v.files[0],name:`font${i}.ttf`,size_bytes:32*1024*1024})),
    v=>v.files=Array.from({length:129},(_,i)=>({...v.files[0],name:`font${i}.ttf`}))]) {
    const value=fresh();change(value);assert.throws(()=>validateTeamCaptureFonts(value),/font inventory/);
  }
});

test('known wrong browser and mixed runtime versions are refused', () => {
  for (const key of ['electron_version', 'chrome_version', 'node_version', 'executable_sha256']) {
    const f = fixture(); f.manifest[key] = key.endsWith('sha256') ? 'a'.repeat(64) : '41.10.4'; f.update();
    assert.throws(f.load, /differs from dedicated runtime/);
  }
});

test('mutation of each committed material is refused independently', () => {
  for (const file of ['host.cjs', 'font-set.json', 'security-evidence.json']) {
    const f = fixture(); f.put('maintenance/environment/' + file, 'changed');
    assert.throws(f.load, /material differs/);
  }
  const f = fixture(); f.put('maintenance/prior/security-result.json', 'changed');
  assert.throws(f.load, /security receipt differs/);
});

test('capture success alone is not security approval; boundary report must bind same environment', () => {
  for (const key of ['schema', 'status', 'profile_id', 'executable_sha256', 'host_sha256', 'font_set_sha256', 'receipts']) {
    const f = fixture(); f.evidence[key] = key === 'receipts' ? [] : 'component-only'; f.updateEvidence();
    assert.throws(f.load, /acceptance missing or mismatched/);
  }
});

test('missing material and external or linked receipt cannot become build input', () => {
  const f = fixture(); f.evidence.receipts = [{ path: 'maintenance/missing.json', sha256: 'a'.repeat(64) }]; f.updateEvidence();
  assert.throws(f.load, /ENOENT/);
  for (const path of ['../elsewhere.json', 'maintenance/../outside.json', 'D:/outside.json', 'maintenance\\other.json']) {
    const x = fixture(); x.evidence.receipts[0].path = path; x.updateEvidence();
    assert.throws(x.load, /Invalid capture security receipt/);
  }
  const x = fixture(), target = join(x.repo, 'link-target'); mkdirSync(target);
  symlinkSync(target, join(x.repo, 'maintenance/link'), 'junction');
  x.evidence.receipts[0].path = 'maintenance/link/receipt.json'; x.put('link-target/receipt.json', '{}'); x.updateEvidence();
  assert.throws(x.load, /contains a link/);
});

test('external manifest and extra runtime overrides are rejected', () => {
  const f = fixture();
  for (const path of ['D:/tmp/environment.json', '../environment.json', 'maintenance/../environment.json'])
    assert.throws(() => readTeamCaptureRegistration(f.repo, path), /fixed repository/);
  f.manifest.executable = 'C:/user-browser.exe'; f.update(); assert.throws(f.load, /Invalid installed/);
});
