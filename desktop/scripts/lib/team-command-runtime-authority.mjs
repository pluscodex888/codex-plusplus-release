import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { closeSync, fstatSync, lstatSync, openSync, readSync, realpathSync, writeFileSync } from 'node:fs';
import { isAbsolute, join, relative, resolve, sep } from 'node:path';
import { assertWindowsResourceSetDigest } from '../windows-resource-set.mjs';

export const TEAM_COMMAND_AUTHORITY_FILE = 'team-command-runtime-authority.json';
export const TEAM_COMMAND_DISABLED_AUTHORITY = Buffer.from('{"schema":"team-command-runtime-authority/v1","status":"disabled"}\n');
const digest = value => createHash('sha256').update(value).digest('hex');
const sha = value => typeof value === 'string' && /^[0-9a-f]{64}$/.test(value);
const fail = () => { throw Error('team_command_runtime_release_authority_invalid'); };
function exact(value, fields) {
  if (!value || typeof value !== 'object' || Array.isArray(value)
    || Object.keys(value).length !== fields.length || fields.some(key => !Object.hasOwn(value, key))) fail();
  return value;
}
function parse(raw) {
  if (!Buffer.isBuffer(raw) || raw.length < 1 || raw.length > 32768) fail();
  const text = raw.toString('utf8');
  if (!Buffer.from(text).equals(raw)) fail();
  const value = JSON.parse(text);
  // JSON.parse silently accepts duplicate keys, including escaped aliases.
  const tokens = text.match(/"(?:[^"\\]|\\.)*"|[{}\[\]:]/g) ?? [], stack = [];
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i];
    if (token === '{') stack.push(new Set());
    else if (token === '[') stack.push(null);
    else if (token === '}' || token === ']') stack.pop();
    else if (token.startsWith('"') && tokens[i + 1] === ':') {
      const keys = stack.at(-1), key = JSON.parse(token);
      if (!keys || keys.has(key)) fail(); keys.add(key);
    }
  }
  return value;
}
function readBounded(path) {
  if (!lstatSync(path).isFile()) fail();
  const fd = openSync(path, 'r');
  try {
    if (!fstatSync(fd).isFile()) fail();
    const bytes = Buffer.alloc(32769); let length = 0;
    while (length < bytes.length) {
      const count = readSync(fd, bytes, length, bytes.length - length, null);
      if (!count) break; length += count;
    }
    if (length < 1 || length > 32768) fail();
    return bytes.subarray(0, length);
  } finally { closeSync(fd); }
}
export function validateTeamCommandAuthority(raw, manifest, now = Date.now()) {
  const value = parse(raw);
  if (value?.status === 'disabled') {
    exact(value, ['schema', 'status']);
    if (value.schema !== 'team-command-runtime-authority/v1') fail();
    return { status: 'disabled', sha256: digest(raw) };
  }
  exact(value, ['schema', 'status', 'runtime', 'runner_profile', 'resource_set_sha256', 'valid_until_ms', 'maintenance_protocol']);
  if (value.schema !== 'team-command-runtime-authority/v1' || value.status !== 'released'
    || value.maintenance_protocol !== 'inhibit-owner-cas/v1'
    || value.runner_profile !== 'node-json-function/v1' || !Number.isSafeInteger(value.valid_until_ms)
    || value.valid_until_ms <= now || !sha(value.resource_set_sha256)) fail();
  const runtime = exact(value.runtime, ['platform', 'candidate_id', 'node_version', 'node_sha256', 'runner_sha256', 'worker_sha256', 'isolation_evidence_digest']);
  if (runtime.platform !== 'windows' || typeof runtime.candidate_id !== 'string'
    || !/^[A-Za-z0-9._:-]{1,128}$/.test(runtime.candidate_id)
    || typeof runtime.node_version !== 'string' || !/^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/.test(runtime.node_version)
    || ['node_sha256', 'runner_sha256', 'worker_sha256', 'isolation_evidence_digest'].some(key => !sha(runtime[key]))) fail();
  const identity = assertWindowsResourceSetDigest(manifest);
  if (identity.sha256 !== value.resource_set_sha256) fail();
  for (const [name, fileName, expected] of [['node', 'runtime/node/node.exe', runtime.node_sha256],
    ['multinode-proxy', 'codexpp-multinode-proxy.exe', runtime.worker_sha256]]) {
    const entries = manifest.resources.filter(resource => resource.name === name);
    if (entries.length !== 1 || entries[0].fileName !== fileName || entries[0].sha256 !== expected
      || (name === 'node' && entries[0].componentVersion !== runtime.node_version)) fail();
  }
  return { status: 'released', sha256: digest(raw), authority: value };
}
export function authorityFromReviewedDecision(raw, expectedSha256, manifest, now = Date.now()) {
  if (!sha(expectedSha256) || digest(raw) !== expectedSha256) fail();
  const decision = exact(parse(raw), ['schema', 'status', 'authority']);
  if (decision.schema !== 'team-command-runtime-release-decision/v1' || decision.status !== 'approved') fail();
  const output = Buffer.from(JSON.stringify(decision.authority, null, 2) + '\n');
  if (validateTeamCommandAuthority(output, manifest, now).status !== 'released') fail();
  return output;
}
export function prepareEmbeddedTeamCommandAuthority({ repositoryRoot, embeddedDirectory, manifest, decisionPath, decisionSha256, now = Date.now() }) {
  let output = TEAM_COMMAND_DISABLED_AUTHORITY;
  if (decisionPath !== undefined || decisionSha256 !== undefined) {
    if (!decisionPath || !decisionSha256) fail();
    const root = realpathSync(repositoryRoot), path = resolve(root, decisionPath), rel = relative(root, path);
    if (!rel || isAbsolute(rel) || rel === '..' || rel.startsWith('..' + sep) || realpathSync(path) !== path) fail();
    const raw = readBounded(path);
    // The explicit reviewed digest must identify a committed canonical input.
    // This does not approve the tuple on the independently configured server.
    const committed = execFileSync('git', ['show', 'HEAD:' + rel.split(sep).join('/')], { cwd: root, windowsHide: true, timeout: 10000, maxBuffer: 65536 });
    if (!raw.equals(committed)) fail();
    output = authorityFromReviewedDecision(raw, decisionSha256, manifest, now);
  }
  const path = join(embeddedDirectory, TEAM_COMMAND_AUTHORITY_FILE);
  // Always replace a previous generated declaration when no decision is supplied.
  writeFileSync(path, output);
  return validateTeamCommandAuthority(output, manifest, now);
}
export function readPackagedTeamCommandAuthority(embeddedDirectory, manifest, now = Date.now()) {
  let raw;
  try { raw = readBounded(join(embeddedDirectory, TEAM_COMMAND_AUTHORITY_FILE)); }
  catch (error) { if (error?.code === 'ENOENT') return null; throw error; }
  return validateTeamCommandAuthority(raw, manifest, now);
}
export function assertEmbeddedTeamCommandAuthority(authority, probeOutput) {
  const lines = String(probeOutput).split(/\r?\n/).filter(line => line.startsWith('team command authority ok:'));
  if (!authority) { if (lines.length !== 0) fail(); return; }
  const expected = `team command authority ok: status=${authority.status} sha=${authority.sha256}`;
  if (lines.length !== 1 || lines[0] !== expected) fail();
}
