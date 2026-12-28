import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import childProcess from "node:child_process";
import { EventEmitter } from "node:events";
import { PassThrough } from "node:stream";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamNativeFixedWrite, teamFixedWriteAvailable } from "../src/team/team-native-fixed-write";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamPreToolGate, type TeamToolAuthority, type TeamToolOperation } from "../src/team/team-pre-tool-gate";

const worker = "D:\\team-scratch\\team-fixed-write-win-20261002\\fixed-write-worker.exe";
const legacy = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
test("protocol failure rejects later ready frames in the same and following chunks without commit", async t => {
  const f = fixture(t), key = "3".repeat(64), content = "not committed", path = "protocol.json", sent: string[] = [];
  const child = Object.assign(new EventEmitter(), { pid: 123456, stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough(),
    kill: () => { queueMicrotask(() => { child.emit("exit", null, "SIGKILL"); child.emit("close", null, "SIGKILL"); }); return true; } });
  child.stdin.on("data", chunk => sent.push(String(chunk)));
  const ready = JSON.stringify({ version: 1, primitive: "windows-team-fixed-write/v1", operation_key: key, phase: "ready",
    result: { success: true, exit_code: 0, artifacts: [{ path, digest: teamBytesDigest(content), state: "completed" }],
      contentItems: [{ type: "inputText", text: JSON.stringify({ path, sha256: teamBytesDigest(content), bytes: Buffer.byteLength(content) }) }] } }) + "\n";
  t.mock.method(childProcess, "spawn", (() => {
    queueMicrotask(() => { child.stdout.write("{}\n" + ready); child.stdout.write(ready); });
    return child;
  }) as unknown as typeof childProcess.spawn);
  await assert.rejects(f.writer.execute({ path, content }, key, [f.project], new AbortController().signal, () => {}, Date.now() + 20000), /team_fixed_write_protocol_invalid/);
  assert.deepEqual(sent.join("").trim().split("\n").map(line => JSON.parse(line).action), ["write_file"]);
  assert.equal(existsSync(join(f.project, path)), false);
});
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "fixed-write-")), project = join(root, "project"); mkdirSync(project);
  const writer = new TeamNativeFixedWrite(worker, resolvePhysicalWorkspace(project), join(root, "proofs"));
  t.after(async () => { await writer.stop(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { root, project, writer };
}
test("fixed writer capability comes from the actual new Worker probe", () => {
  assert.equal(teamFixedWriteAvailable(worker), true); assert.equal(teamFixedWriteAvailable(legacy), false);
  assert.equal(teamFixedWriteAvailable(), false); assert.equal(teamFixedWriteAvailable("worker.exe"), false);
});
test("actual native writer creates an exact granted file and durably overwrites only that file", async t => {
  const f = fixture(t), path = join(f.project, "spec.json"), body = '\uFEFF{"note":"中文😀"}\r\n';
  writeFileSync(join(f.project, "neighbor.txt"), "untouched");
  const first = await f.writer.execute({ path: "spec.json", content: body }, "a".repeat(64), [path], new AbortController().signal, () => {}, Date.now() + 20000);
  assert.equal(first.success, true); assert.equal(first.exit_code, 0);
  assert.deepEqual(first.artifacts, [{ path: "spec.json", digest: teamBytesDigest(body), state: "completed" }]);
  assert.deepEqual(readFileSync(path), Buffer.from(body));
  const next = "updated\n";
  await f.writer.execute({ path: "spec.json", content: next }, "b".repeat(64), [path], new AbortController().signal, () => {}, Date.now() + 20000);
  assert.equal(readFileSync(path, "utf8"), next); assert.equal(readFileSync(join(f.project, "neighbor.txt"), "utf8"), "untouched");
});
test("actual native writer keeps grant and protected path failures closed", async t => {
  const f = fixture(t), target = join(f.project, "denied.json"), signal = new AbortController().signal;
  await assert.rejects(f.writer.execute({ path: "denied.json", content: "x" }, "c".repeat(64), [join(f.project, "other.json")], signal, () => {}, Date.now() + 20000));
  assert.equal(existsSync(target), false);
  for (const path of ["../outside.json", ".aiopentool/HANDOFF.json", ".git/config"]) {
    await assert.rejects(f.writer.execute({ path, content: "x" }, "d".repeat(64), [f.project], signal, () => {}, Date.now() + 20000));
  }
  await assert.rejects(f.writer.execute({ path: "invalid.json", content: "\uD800" }, "e".repeat(64), [f.project], signal, () => {}, Date.now() + 20000));
});
test("authority revoked at ready never sends the commit", async t => {
  const f = fixture(t), abort = new AbortController(); let checks = 0;
  await assert.rejects(f.writer.execute({ path: "canceled.json", content: "not committed" }, "f".repeat(64), [f.project], abort.signal,
    () => { if (++checks === 2) abort.abort(Error("fixture authority revoked")); }, Date.now() + 20000));
  assert.equal(existsSync(join(f.project, "canceled.json")), false); assert.ok(checks >= 2);
});
test("revocation after native commit preserves the file but cannot report a successful result", async t => {
  const f = fixture(t); let checks = 0;
  await assert.rejects(f.writer.execute({ path: "committed.json", content: "durable but unknown to caller" }, "1".repeat(64), [f.project], new AbortController().signal,
    () => { if (++checks >= 3) throw Error("fixture authority revoked after commit"); }, Date.now() + 20000));
  assert.equal(readFileSync(join(f.project, "committed.json"), "utf8"), "durable but unknown to caller");
});
test("revocation while the native promise returns cannot finalize a completed operation", async t => {
  const f = fixture(t), path = join(f.project, "gate.json"), states: string[] = [];
  const authority: TeamToolAuthority = { ownerScope: "owner", authGeneration: "generation", executionId: "execution", workspaceEpoch: "epoch",
    grantId: "grant", grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 20000, frozen: false,
    allowedTools: ["write_file"], allowedEffects: ["write"], canonicalWriteRoots: [path], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const operation: TeamToolOperation = { operationId: "2".repeat(64), ownerScope: authority.ownerScope, authGeneration: authority.authGeneration,
    executionId: authority.executionId, workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId, grantRevision: "1", assignmentRevision: "1",
    tool: "write_file", effect: "write", canonicalPaths: [path], args: { path: "gate.json", content: "committed" }, executionBackend: "windows-team-fixed-write/v1" };
  const gate = new TeamPreToolGate(() => authority, { prepareOperation: () => "new", authRevoked: () => false, finishOperation: (_id, state) => { states.push(state); } }, () => {});
  await assert.rejects(gate.run(operation, async () => {
    const result = await f.writer.execute(operation.args as Record<string, unknown>, operation.operationId, [path], new AbortController().signal,
      () => gate.assertAuthorized(operation), authority.expiresAtMs);
    authority.frozen = true; return result;
  }, result => result));
  assert.deepEqual(states, ["unknown"]); assert.equal(readFileSync(path, "utf8"), "committed");
});
