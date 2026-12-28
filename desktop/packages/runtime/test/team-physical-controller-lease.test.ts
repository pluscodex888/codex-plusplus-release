import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { isAbsolute, join, relative, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { fileURLToPath } from "node:url";
import { TeamPhysicalControllerLease } from "../src/team/team-physical-controller-lease";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";

const physicalId = "a".repeat(64), accountScope = "b".repeat(64), otherAccount = "c".repeat(64);
const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;

function temporary(t: TestContext): string {
  const temp = resolve(process.env.TEMP ?? "");
  assert.match(temp, /^D:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(temp, "physical-controller-"));
  t.after(() => {
    const suffix = relative(temp, resolve(root));
    assert.ok(suffix && !isAbsolute(suffix) && suffix !== ".." && !suffix.startsWith("..\\"));
    rmSync(root, { recursive: true, force: true });
  });
  return root;
}

test("same physical workspace excludes every account while distinct physical leases remain independent", t => {
  const localAppData = temporary(t), options = { localAppData, physicalId, accountScope, openDatabase };
  const owner = TeamPhysicalControllerLease.acquire(options);
  let other: TeamPhysicalControllerLease | undefined;
  try {
    owner.assertHeld();
    assert.equal(owner.accountScope, accountScope); assert.equal(owner.physicalId, physicalId);
    assert.match(owner.controllerInstanceId, /^[a-f0-9-]{36}$/);
    for (const account of [accountScope, otherAccount]) {
      assert.throws(() => TeamPhysicalControllerLease.acquire({ ...options, accountScope: account }), /lease_unavailable/);
      owner.assertHeld();
    }
    other = TeamPhysicalControllerLease.acquire({ ...options, physicalId: "d".repeat(64), accountScope: otherAccount });
    other.assertHeld(); owner.release(); owner.release();
    assert.throws(() => owner.assertHeld(), /lease_lost/); other.assertHeld();
    const replacement = TeamPhysicalControllerLease.acquire({ ...options, accountScope: otherAccount });
    try { replacement.assertHeld(); assert.notEqual(replacement.controllerInstanceId, owner.controllerInstanceId); }
    finally { replacement.release(); }
  } finally { other?.release(); owner.release(); }
  const directory = join(localAppData, "AiOpenTool", "team-context", "physical-controller-leases");
  assert.deepEqual(readdirSync(directory).sort(), [physicalId + ".sqlite", "d".repeat(64) + ".sqlite"].sort());
});

test("a real live Host excludes both accounts and SIGKILL releases only its physical lease", { timeout: 15000 }, async t => {
  const localAppData = temporary(t), source = fileURLToPath(new URL("../src/team/team-physical-controller-lease.ts", import.meta.url));
  const options = { localAppData, physicalId, accountScope, openDatabase };
  const independent = TeamPhysicalControllerLease.acquire({ ...options, physicalId: "e".repeat(64) });
  const sentinel = join(localAppData, "AiOpenTool", "team-context", "physical-workspaces.sqlite");
  writeFileSync(sentinel, "unrelated logical lock database fixture");
  const script = `const {DatabaseSync}=require('node:sqlite');
    const {TeamPhysicalControllerLease}=require(process.argv[1]);
    const lease=TeamPhysicalControllerLease.acquire({localAppData:process.argv[2],physicalId:process.argv[3],accountScope:process.argv[4],openDatabase:path=>new DatabaseSync(path)});
    lease.assertHeld(); process.stdout.write('READY\\n'); setInterval(()=>lease.assertHeld(),1000);`;
  const child = spawn(process.execPath, ["--import", "tsx", "--input-type=commonjs", "-e", script, source, localAppData, physicalId, accountScope],
    { cwd: fileURLToPath(new URL("../../..", import.meta.url)), stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
  let stderr = ""; child.stderr.setEncoding("utf8"); child.stderr.on("data", chunk => { stderr += chunk; });
  try {
    await new Promise<void>((ready, reject) => {
      let stdout = "";
      const timer = setTimeout(() => done(new Error("lease child readiness timed out: " + stderr)), 5000);
      const error = (value: Error) => done(value);
      const exit = (code: number | null) => done(new Error("lease child exited before ready: " + code + ": " + stderr));
      const data = (chunk: Buffer) => { stdout += chunk.toString(); if (stdout.includes("READY\n")) done(); };
      const done = (failure?: Error) => {
        clearTimeout(timer); child.off("error", error); child.off("exit", exit); child.stdout.off("data", data);
        if (failure) reject(failure); else ready();
      };
      child.once("error", error); child.once("exit", exit); child.stdout.on("data", data);
    });
    for (const account of [accountScope, otherAccount]) assert.throws(
      () => TeamPhysicalControllerLease.acquire({ ...options, accountScope: account }), /lease_unavailable/);
    const exited = once(child, "exit"); assert.equal(child.kill("SIGKILL"), true); await exited;
    const next = TeamPhysicalControllerLease.acquire({ ...options, accountScope: otherAccount });
    try { next.assertHeld(); independent.assertHeld(); }
    finally { next.release(); }
    assert.equal(readFileSync(sentinel, "utf8"), "unrelated logical lock database fixture");
    assert.ok(existsSync(join(localAppData, "AiOpenTool", "team-context", "physical-controller-leases", physicalId + ".sqlite")));
  } finally {
    if (child.exitCode === null && child.signalCode === null) { const exited = once(child, "exit"); child.kill("SIGKILL"); await exited; }
    independent.release();
  }
});

test("invalid scope never opens a database and a failed acquisition closes only its connection", t => {
  const localAppData = temporary(t); let opens = 0, closes = 0;
  const options = { localAppData, physicalId, accountScope, openDatabase: () => { opens++; throw new Error("must not open"); } };
  for (const bad of [{ localAppData: "relative" }, { physicalId: "../outside" }, { accountScope: "invalid" }]) {
    assert.throws(() => TeamPhysicalControllerLease.acquire({ ...options, ...bad }), /lease_invalid/);
  }
  assert.equal(opens, 0);
  assert.throws(() => TeamPhysicalControllerLease.acquire({ ...options, openDatabase: () => ({
    exec() { throw new Error("synthetic lock failure"); }, prepare() { throw new Error("unexpected query"); }, close() { closes++; },
  }) }), /lease_unavailable/);
  assert.equal(closes, 1);
  const live = TeamPhysicalControllerLease.acquire({ ...options, openDatabase });
  try { live.assertHeld(); } finally { live.release(); }
});

test("an unexpectedly closed connection cannot continue asserting ownership", t => {
  const localAppData = temporary(t); let database: TeamSqliteDatabase | undefined;
  const lease = TeamPhysicalControllerLease.acquire({ localAppData, physicalId, accountScope, openDatabase: path => database = openDatabase(path) });
  database!.close();
  assert.throws(() => lease.assertHeld(), /lease_lost/);
  assert.throws(() => lease.assertHeld(), /lease_lost/);
  // The adapter was deliberately closed outside the component; release may
  // surface that error, but it must not erase the next controller's database.
  const next = TeamPhysicalControllerLease.acquire({ localAppData, physicalId, accountScope: otherAccount, openDatabase });
  try { try { lease.release(); } catch { /* SQLite already closed. */ } next.assertHeld(); }
  finally { next.release(); }
});
