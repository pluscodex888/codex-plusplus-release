import { mkdtempSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import ts from "typescript";

const source = "service-isolation";
const work = mkdtempSync(join(tmpdir(), "server-assistant-tests-"));
const tests = [];
// Keep compiled tests outside the source tree. No real app-server is launched.
writeFileSync(join(work, "package.json"), JSON.stringify({ type: "module" }));
for (const name of readdirSync(source).sort()) {
  if (!name.endsWith(".ts")) continue;
  const file = join(work, name.slice(0, -3) + ".js");
  const result = ts.transpileModule(readFileSync(join(source, name), "utf8"), {
    fileName: name,
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext }
  });
  writeFileSync(file, result.outputText);
  if (name.endsWith(".test.ts")) tests.push(file);
}
if (!tests.length) throw new Error("Missing tests");
const env = { ...process.env, CODEX_HOME: work, CODEXPP_CODEX_HOME: work };
for (const key of ["SERVER_ASSISTANT_CLI", "SERVER_ASSISTANT_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY"]) delete env[key];
const run = spawnSync(process.execPath, ["--test", "--test-concurrency=3", "--test-timeout=60000", ...tests],
  { env, stdio: "inherit", cwd: work });
if (run.error) throw run.error;
process.exitCode = run.status ?? 1;
