import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamBytesDigest } from "../src/team/team-context-protocol";

test("direct → team → direct transition and history import survive reopen without replay", t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-direct-team-direct-")), project = join(root, "project"); mkdirSync(project);
  const accountScope = "a".repeat(64), physical = resolvePhysicalWorkspace(project), registration = {
    accountScope, workspaceId: "direct-team-history", workspaceEpoch: "epoch-1", projectKey: "project", physical,
  } as const;
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  let store = TeamContextStore.open(root, registration, openDatabase);
  const baselineDigest = teamBytesDigest("direct-baseline"), historyDigest = teamBytesDigest("full-history");
  const transitionInput = { transitionId: "transition-1", sessionId: "session-1", threadId: "thread-1", teamId: "team-1", fromMode: "direct" as const, toMode: "team" as const, baselineDigest, historyDigest };
  assert.equal(store.beginModeTransition(transitionInput).state, "prepared");
  assert.equal(store.recordModeTransition("transition-1", "frozen").state, "frozen");
  assert.equal(store.beginModeTransition(transitionInput).state, "frozen", "retry must not create a second transition");
  assert.throws(() => store.beginModeTransition({ ...transitionInput, sessionId: "other-session" }), /identity was reused/);
  assert.equal(store.reconcileModeTransition("transition-1", { applied: false }).state, "unknown");
  assert.throws(() => store.recordModeTransition("transition-1", "prepared"), /cannot be replayed/);
  assert.equal(store.reconcileModeTransition("transition-1", { applied: true, observedDigest: teamBytesDigest("already-applied") }).state, "committed");
  assert.equal(store.recordModeTransition("transition-1", "committed").state, "committed", "terminal acknowledgement is idempotent");

  const sourceHistoryDigest = teamBytesDigest("source-history-with-tool-call-and-result"), targetBaselineDigest = teamBytesDigest("target-baseline");
  const importInput = { importId: "history-import-1", sessionId: "session-1", sourceThreadId: "thread-1", targetThreadId: "thread-2", sourceHistoryDigest, targetBaselineDigest };
  assert.equal(store.beginHistoryImport(importInput).state, "prepared");
  assert.equal(store.recordHistoryImport("history-import-1", "frozen").state, "frozen");
  assert.equal(store.reconcileHistoryImport("history-import-1", { applied: false }).state, "unknown");
  assert.throws(() => store.recordHistoryImport("history-import-1", "prepared"), /cannot be replayed/);
  store.close(); store = TeamContextStore.open(root, registration, openDatabase);
  assert.equal(store.modeTransition("transition-1")?.state, "committed");
  assert.equal(store.historyImport("history-import-1")?.state, "unknown");
  assert.throws(() => store.beginHistoryImport({ ...importInput, targetThreadId: "other-target" }), /identity was reused/);
  store.close(); t.after(() => rmSync(root, { recursive: true, force: true }));
});
