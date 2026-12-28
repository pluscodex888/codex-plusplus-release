import { build } from "esbuild";
import { readdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const dir = join(root, "packages/runtime/test");
const tests = readdirSync(dir).filter(name => name.endsWith(".test.ts")).sort();
if (!tests.length) throw new Error("Missing frontend tests");

// The tests use pure UI logic. Any accidental IPC call must fail outside Electron.
const skipHost = {
  name: "renderer-test-host",
  setup(builder) {
    builder.onResolve({ filter: /^electron$/ }, () => ({ path: "electron", namespace: "test-host" }));
    builder.onLoad({ filter: /.*/, namespace: "test-host" }, () => ({
      contents: 'export const ipcRenderer = new Proxy({}, {get(_, name) {throw new Error("Unexpected IPC access: " + String(name))}})'
    }));
  }
};
const result = await build({
  absWorkingDir: root,
  stdin: { contents: tests.map(name => 'import "./' + name + '";').join("\n"), resolveDir: dir },
  write: false, keepNames: true, bundle: true, platform: "node", target: "node22", format: "cjs",
  plugins: [skipHost]
});
const run = spawnSync(process.execPath, ["--input-type=commonjs", "-"], {
  cwd: root, input: result.outputFiles[0].contents, stdio: ["pipe", "inherit", "inherit"]
});
if (run.error) throw run.error;
process.exitCode = run.status ?? 1;
