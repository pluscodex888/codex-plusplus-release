import assert from "node:assert/strict";
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { once, EventEmitter } from "node:events";
import test from "node:test";
import { TeamOwnedProcessLifecycle } from "../src/team/team-owned-process-lifecycle";

test("stop preserves a real independently observed nonzero child exit", { timeout: 5000 }, async () => {
  const child = spawn(process.execPath, ["-e", "process.stdin.resume();process.stdin.on('end',()=>process.exit(7));process.stdout.write('READY');"], { stdio: "pipe", windowsHide: true });
  const lifecycle = new TeamOwnedProcessLifecycle(child, "runtime-7");
  try {
    await once(child.stdout, "data");
    const exited = once(child, "exit"), result = await lifecycle.stop();
    assert.deepEqual(await exited, [7, null]); assert.equal(result.exitCode, 7); assert.equal(result.signal, null);
    assert.equal(result.runtimeInstanceId, "runtime-7"); assert.ok(result.observedAtMs > 0);
    assert.equal(await lifecycle.stop(), result);
  } finally { if (!lifecycle.observedExit()) { child.kill("SIGKILL"); await once(child, "exit"); } }
});

test("immediate close retains the handle and awaits the actual forced exit", { timeout: 5000 }, async () => {
  const child = spawn(process.execPath, ["-e", "setInterval(()=>{},1000);process.stdout.write('READY');"], { stdio: "pipe", windowsHide: true });
  const lifecycle = new TeamOwnedProcessLifecycle(child, "runtime-kill");
  try {
    await once(child.stdout, "data"); const exited = once(child, "exit");
    lifecycle.terminate(); assert.equal(lifecycle.observedExit(), undefined);
    const result = await lifecycle.stop(30, 1000), actual = await exited;
    assert.deepEqual([result.exitCode, result.signal], actual);
    assert.ok(result.exitCode !== null || result.signal !== null);
  } finally { if (!lifecycle.observedExit()) { child.kill("SIGKILL"); await once(child, "exit"); } }
});

test("kill acknowledgement without exit never produces a completion receipt", async () => {
  const child = new EventEmitter() as ChildProcessWithoutNullStreams;
  let killed = 0;
  Object.assign(child, { pid: 123, stdin: { end() {} }, kill() { killed++; return true; } });
  const lifecycle = new TeamOwnedProcessLifecycle(child, "unknown");
  await assert.rejects(lifecycle.stop(1, 5), /exit_unobserved/);
  assert.equal(killed, 1); assert.equal(lifecycle.observedExit(), undefined);
  child.emit("exit", 1, null);
  assert.equal(lifecycle.observedExit()?.exitCode, 1, "late observation remains evidence but cannot retroactively make the stop succeed");
  await assert.rejects(lifecycle.stop(), /exit_unobserved/);
});

test("a child ignoring stdin EOF is killed after the grace period and reaped", { timeout: 5000 }, async () => {
  const child = spawn(process.execPath, ["-e", "process.stdin.resume();setInterval(()=>{},1000);process.stdout.write('READY');"], { stdio: "pipe", windowsHide: true });
  const lifecycle = new TeamOwnedProcessLifecycle(child, "stalled");
  try {
    await once(child.stdout, "data"); const exited = once(child, "exit"), started = Date.now();
    const result = await lifecycle.stop(30, 1000);
    assert.deepEqual([result.exitCode, result.signal], await exited); assert.ok(Date.now() - started >= 25);
  } finally { if (!lifecycle.observedExit()) { child.kill("SIGKILL"); await once(child, "exit"); } }
});

test("failed spawn remains failed rather than a synthetic exit", async () => {
  const child = new EventEmitter() as ChildProcessWithoutNullStreams;
  Object.assign(child, { stdin: { end() {} }, kill() { throw new Error("must not signal an unspawned process"); } });
  const lifecycle = new TeamOwnedProcessLifecycle(child, "spawn-failed");
  child.emit("error", new Error("synthetic spawn failure"));
  await assert.rejects(lifecycle.stop(), /spawn_failed/); assert.equal(lifecycle.observedExit(), undefined);
});
