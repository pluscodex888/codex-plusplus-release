import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { createHash } from 'node:crypto';
export const captureRuntimeManifest = 'packages/installer/assets/team-capture-runtime.json';
export function readTeamCaptureRuntime(root) {
  const bytes = readFileSync(resolve(root, captureRuntimeManifest));
  const value = JSON.parse(bytes);
  if (value.schema !== 'team-capture-runtime-dependency/v1' || value.development_electron_allowed !== false
    || !['electron_version', 'chrome_version', 'node_version'].every(key => /^\d+\.\d+\.\d+(?:\.\d+)?$/.test(value[key]))
    || !['archive_sha256', 'executable_sha256'].every(key => /^[a-f0-9]{64}$/.test(value[key]))
    || value.archive !== `tools/offline-codex/dependencies/team-capture-electron-${value.electron_version}/electron-v${value.electron_version}-win32-x64.zip`
    || !Number.isSafeInteger(value.archive_bytes) || value.archive_bytes <= 0) throw Error('Invalid dedicated capture dependency manifest');
  return { ...value, manifest: captureRuntimeManifest, manifest_sha256: createHash('sha256').update(bytes).digest('hex') };
}
export function captureRuntimeBanner(runtime) {
  const expected = { electron: runtime.electron_version, chrome: runtime.chrome_version, node: runtime.node_version };
  return `if(process.type === 'browser' && process.versions.electron && !Object.entries(${JSON.stringify(expected)}).every(([key,value])=>process.versions[key]===value)) throw Error('team_runtime_capture_dependency_mismatch');`;
}
