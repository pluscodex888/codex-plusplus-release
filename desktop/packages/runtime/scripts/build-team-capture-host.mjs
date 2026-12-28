import { createHash } from 'node:crypto';
import { builtinModules } from 'node:module';
import { existsSync, lstatSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { build, version as esbuildVersion } from 'esbuild';
import { readTeamCaptureRuntime, captureRuntimeBanner } from './team-capture-runtime.mjs';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../../..');
const leaves = ['entry', 'host', 'target', 'boundary'].map(name => `packages/runtime/src/team/team-runtime-electron-${name}.ts`);
const shared = ['packages/runtime/src/team/team-context-protocol.ts', 'packages/runtime/src/team/team-read-protocol.ts'];
const dependency = /^node_modules\/(?:protobufjs|long|@protobufjs\/(?:aspromise|base64|eventemitter|float|utf8|pool|codegen|fetch|path))\/.+\.js$/;
const sha = raw => createHash('sha256').update(raw).digest('hex');

// Separate resource: importing the ordinary client must never start this host.
// This build does not register capture availability or mutate an installed app.
export function teamCaptureHostOptions(repoRoot) {
  return { absWorkingDir: repoRoot, entryPoints: [leaves[0]], bundle: true,
    platform: 'node', target: 'node20', format: 'cjs', external: ['electron'],
    write: false, metafile: true, sourcemap: false, minify: false, logLevel: 'silent' };
}

export async function compileTeamCaptureHost(repoRoot = root) {
  const runtimeDependency = readTeamCaptureRuntime(repoRoot);
  const consumed = new Map();
  const result = await build({ ...teamCaptureHostOptions(repoRoot), banner: { js: captureRuntimeBanner(runtimeDependency) }, plugins: [{ name: 'capture-input-record', setup(builder) {
    builder.onLoad({ filter: /\.[cm]?[jt]s$/ }, args => {
      const path = relative(repoRoot, args.path).replaceAll('\\', '/');
      if (![...leaves, ...shared].includes(path) && !dependency.test(path)) throw Error('Unexpected capture host dependency: ' + path);
      const bytes = readFileSync(args.path);
      consumed.set(path, { path, sha256: sha(bytes), bytes: bytes.length });
      return { contents: bytes, loader: path.endsWith('.ts') ? 'ts' : 'js', resolveDir: dirname(args.path) };
    });
  } }] });
  const before = [...consumed.values()].sort((a, b) => a.path.localeCompare(b.path));
  const inputs = Object.keys(result.metafile.inputs).map(p => p.replaceAll('\\', '/')).sort();
  if (!leaves.every(path => inputs.includes(path)) || inputs.some(path => !consumed.has(path))) throw Error('Unrecorded capture host dependency');
  const allowed = new Set(['electron', ...builtinModules, ...builtinModules.map(p => `node:${p}`)]);
  for (const output of Object.values(result.metafile.outputs)) {
    if (output.imports.some(item => !item.external || !allowed.has(item.path))) throw Error('Unbundled capture dependency');
  }
  if (result.outputFiles.length !== 1) throw Error('Capture host must be a single CommonJS file');
  for (const input of before) {
    if (sha(readFileSync(resolve(repoRoot, input.path))) !== input.sha256) throw Error('Capture source changed while building');
  }
  if (readTeamCaptureRuntime(repoRoot).manifest_sha256 !== runtimeDependency.manifest_sha256) throw Error('Capture dependency changed while building');
  const bytes = Buffer.from(result.outputFiles[0].contents);
  return { bytes, receipt: { schema: 'team-capture-host-build/v1', inputs: before, runtime_dependency: runtimeDependency,
    node_version: process.versions.node, esbuild_version: esbuildVersion,
    host_sha256: sha(bytes), host_bytes: bytes.length, installed: false,
    registration_enabled: false, security_acceptance: 'pending dedicated native owner execution' } };
}

function noLinks(path) {
  for (let at = path;; at = dirname(at)) {
    if (existsSync(at) && lstatSync(at).isSymbolicLink()) throw Error('Capture build path contains link');
    if (dirname(at) === at) return;
  }
}

export async function writeTeamCaptureHost(outputDirectory, evidenceDirectory) {
  const output = resolve(outputDirectory), evidence = resolve(root, evidenceDirectory);
  const rel = relative(root, evidence);
  if (!/^D:\\team-scratch\\[^\\]+(?:\\[^\\]+)*$/i.test(output) || existsSync(output)) throw Error('New D:/team-scratch output required');
  if (isAbsolute(rel) || !rel.startsWith(`maintenance${sep}`) || rel.split(sep).includes('..')) throw Error('Evidence must be inside project maintenance');
  noLinks(output); noLinks(evidence);
  if (existsSync(resolve(evidence, 'HOST-BUILD.json'))) throw Error('Preserve existing build evidence');
  const result = await compileTeamCaptureHost();
  mkdirSync(output, { recursive: true }); mkdirSync(evidence, { recursive: true });
  writeFileSync(resolve(output, 'host.cjs'), result.bytes, { flag: 'wx' });
  // The only evidence original stays in Git, not the disposable build output.
  writeFileSync(resolve(evidence, 'host.cjs'), result.bytes, { flag: 'wx' });
  writeFileSync(resolve(evidence, 'HOST-BUILD.json'), JSON.stringify({ ...result.receipt,
    output: resolve(output, 'host.cjs'), evidence: relative(root, evidence).replaceAll('\\', '/') }, null, 2) + '\n', { flag: 'wx' });
  return result.receipt;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  if (process.argv.length !== 4) throw Error('Usage: build-team-capture-host.mjs D:/team-scratch/<new-directory> maintenance/<evidence-directory>');
  console.log(JSON.stringify(await writeTeamCaptureHost(process.argv[2], process.argv[3])));
}
