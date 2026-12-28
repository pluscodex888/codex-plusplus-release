import { createHash } from 'node:crypto';
import { readFileSync, lstatSync } from 'node:fs';
import { dirname, relative, resolve, isAbsolute, sep } from 'node:path';
import { readTeamCaptureRuntime, captureRuntimeManifest } from '../../../runtime/scripts/team-capture-runtime.mjs';

const hash = raw => createHash('sha256').update(raw).digest('hex');
const digest = value => typeof value === 'string' && /^[a-f0-9]{64}$/.test(value);
const identifier = value => typeof value === 'string' && /^[A-Za-z0-9_.:-]{1,128}$/.test(value);
const fields = 'schema,profile_id,executable_sha256,host_sha256,font_set_sha256,security_evidence_sha256,electron_version,chrome_version,node_version,locale,timezone,color_scheme'.split(',').sort();

export function validateTeamCaptureFonts(value) {
  const invalid=()=>{throw Error('Invalid capture font inventory');};
  if (!value || Object.keys(value).sort().join(',')!=='files,schema,scope' || value.schema!=='team-capture-font-set/v1'
    || value.scope!=='registered-windows-font-files' || !Array.isArray(value.files) || value.files.length<1 || value.files.length>128) invalid();
  const seen=new Set();let total=0;
  for(const row of value.files) {
    if(!row || Object.keys(row).sort().join(',')!=='name,sha256,size_bytes' || typeof row.name!=='string'
      || !/^[a-z0-9][a-z0-9_. -]{0,127}\.(ttf|ttc|otf)$/i.test(row.name) || row.name.includes('..')
      || seen.has(row.name.toLowerCase()) || !digest(row.sha256) || !Number.isSafeInteger(row.size_bytes)
      || row.size_bytes<1 || row.size_bytes>32*1024*1024) invalid();
    seen.add(row.name.toLowerCase());total+=row.size_bytes;
  }
  if(total>256*1024*1024) invalid();
  return value;
}

// Build-time input validation only. The native runtime keeps its own admission,
// file pinning, one-shot ownership and privilege checks.
export function readTeamCaptureRegistration(repoRoot, manifestPath) {
  const root = resolve(repoRoot), file = resolve(root, manifestPath);
  const rel = relative(root, file);
  if (isAbsolute(rel) || !rel.startsWith(`maintenance${sep}`) || rel.split(sep).includes('..')
    || !manifestPath.startsWith('maintenance/') || manifestPath.includes('\\')
    || manifestPath.split('/').some(p => !p || p === '..' || p === '.') || !manifestPath.endsWith('/environment.json'))
    throw Error('Capture registration must be a fixed repository maintenance environment.json');
  const inputs = [];
  function read(path, limit) {
    for (let at = path; at !== root; at = dirname(at)) {
      if (dirname(at) === at || lstatSync(at).isSymbolicLink()) throw Error('Capture registration input contains a link');
    }
    const stat = lstatSync(path);
    if (!stat.isFile() || stat.size <= 0 || stat.size > limit) throw Error('Capture registration input size/type invalid');
    const raw = readFileSync(path);
    inputs.push({ path: relative(root, path).replaceAll('\\', '/'), sha256: hash(raw), bytes: raw.length });
    return raw;
  }
  const raw = read(file, 16384), manifest = JSON.parse(raw);
  if (Object.keys(manifest).sort().join(',') !== fields.join(',') || manifest.schema !== 'team-runtime-electron-installed/v2'
    || !['profile_id', 'electron_version', 'chrome_version', 'node_version', 'locale', 'timezone'].every(k => identifier(manifest[k]))
    || !['executable_sha256', 'host_sha256', 'font_set_sha256', 'security_evidence_sha256'].every(k => digest(manifest[k]))
    || !['light', 'dark', 'no-preference'].includes(manifest.color_scheme)) throw Error('Invalid installed capture registration');
  const runtimeRaw = read(resolve(root, captureRuntimeManifest), 16384);
  const runtime = readTeamCaptureRuntime(root);
  if (runtime.manifest_sha256 !== hash(runtimeRaw)
    || !['electron_version', 'chrome_version', 'node_version', 'executable_sha256'].every(k => runtime[k] === manifest[k]))
    throw Error('Capture registration differs from dedicated runtime');
  const directory = dirname(file);
  for (const [name, key, limit] of [['host.cjs', 'host_sha256', 4 << 20], ['font-set.json', 'font_set_sha256', 1 << 20], ['security-evidence.json', 'security_evidence_sha256', 1 << 20]]) {
    const bytes = read(resolve(directory, name), limit);
    if (hash(bytes) !== manifest[key]) throw Error('Capture registration material differs: ' + name);
    if (name === 'security-evidence.json') {
      const evidence = JSON.parse(bytes);
      // These are pre-install environment boundary results. Requiring an
      // installed capture here would make candidate build and install cyclic.
      // Installation/Begin/Record/ACK acceptance follows the candidate build.
      if (evidence.schema !== 'team-capture-environment-security/v1' || evidence.status !== 'passed'
        || evidence.profile_id !== manifest.profile_id || evidence.executable_sha256 !== manifest.executable_sha256
        || evidence.host_sha256 !== manifest.host_sha256 || evidence.font_set_sha256 !== manifest.font_set_sha256
        || !Array.isArray(evidence.receipts) || evidence.receipts.length === 0)
        throw Error('Capture environment security acceptance missing or mismatched');
      for (const receipt of evidence.receipts) {
        if (typeof receipt.path !== 'string' || !receipt.path.startsWith('maintenance/') || receipt.path.includes('\\')
          || receipt.path.split('/').some(p => !p || p === '.' || p === '..') || !digest(receipt.sha256))
          throw Error('Invalid capture security receipt');
        if (hash(read(resolve(root, receipt.path), 4 << 20)) !== receipt.sha256) throw Error('Capture security receipt differs');
      }
    } else if (name === 'font-set.json') {
      validateTeamCaptureFonts(JSON.parse(bytes));
    }
  }
  return { manifestPath: rel.replaceAll('\\', '/'), sha256: hash(raw), profileId: manifest.profile_id,
    inputs: [...new Map(inputs.map(row => [row.path, row])).values()] };
}
