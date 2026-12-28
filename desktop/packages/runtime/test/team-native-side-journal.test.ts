import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { DatabaseSync } from "node:sqlite";
import { openTeamNativeSideJournal } from "../src/team/team-native-side-journal";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";

const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;

test("exclusive host lease precedes journal access and releases without losing messages", t => {
  const root = resolve(process.env.TEMP!); assert.match(root, /^D:\\team-scratch\\/i);
  const directory = mkdtempSync(join(root, "team-side-owner-"));
  t.after(() => { assert.ok(directory.startsWith(root + "\\")); rmSync(directory, { recursive: true, force: true }); });
  const owner = openTeamNativeSideJournal(directory, openDatabase);
  try {
    owner.database.exec("CREATE TABLE evidence(id TEXT PRIMARY KEY, state TEXT); INSERT INTO evidence VALUES('message','accepted');");
    let dataOpened = false;
    assert.throws(() => openTeamNativeSideJournal(directory, path => {
      if (path.endsWith("messages.sqlite")) dataOpened = true;
      return openDatabase(path);
    }), /team_side_journal_owned_or_unavailable/);
    assert.equal(dataOpened, false, "second host must not enter restart classification");
    // A real separate process also cannot claim the owner database.
    const script = `const {DatabaseSync}=require('node:sqlite'); const db=new DatabaseSync(process.argv[1]);
      try { db.exec('PRAGMA busy_timeout=0; BEGIN EXCLUSIVE;'); process.exitCode=42; }
      catch { console.log('HOST_LOCK_HELD'); } finally { db.close(); }`;
    const child = spawnSync(process.execPath, ["-e", script, join(directory, "AiOpenTool", "team-context", "native-side", "owner.sqlite")],
      { encoding: "utf8", cwd: directory, windowsHide: true, timeout: 10000 });
    assert.equal(child.error, undefined); assert.equal(child.status, 0, child.stderr);
    assert.equal(child.stdout.trim(), "HOST_LOCK_HELD");
    assert.equal(owner.database.prepare("SELECT state FROM evidence WHERE id=?").get("message")!.state, "accepted");
  } finally { owner.close(); owner.close(); }
  const reopened = openTeamNativeSideJournal(directory, openDatabase);
  try { assert.equal(reopened.database.prepare("SELECT state FROM evidence WHERE id=?").get("message")!.state, "accepted"); }
  finally { reopened.close(); }
});

test("process exit releases the owner lock even without a clean database close", t => {
  const root = resolve(process.env.TEMP!); assert.match(root, /^D:\\team-scratch\\/i);
  const directory = mkdtempSync(join(root, "team-side-owner-exit-"));
  t.after(() => { assert.ok(directory.startsWith(root + "\\")); rmSync(directory, { recursive: true, force: true }); });
  openTeamNativeSideJournal(directory, openDatabase).close();
  const script = `const {DatabaseSync}=require('node:sqlite'); const db=new DatabaseSync(process.argv[1]);
    db.exec('PRAGMA busy_timeout=0; BEGIN EXCLUSIVE;'); console.log('HOST_LOCK_ACQUIRED'); process.exit(23);`;
  const child = spawnSync(process.execPath, ["-e", script, join(directory, "AiOpenTool", "team-context", "native-side", "owner.sqlite")],
    { encoding: "utf8", cwd: directory, windowsHide: true, timeout: 10000 });
  assert.equal(child.error, undefined); assert.equal(child.status, 23, child.stderr);
  assert.equal(child.stdout.trim(), "HOST_LOCK_ACQUIRED");
  const reopened = openTeamNativeSideJournal(directory, openDatabase);
  reopened.close();
});
