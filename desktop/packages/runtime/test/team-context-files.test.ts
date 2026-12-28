import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, renameSync, symlinkSync } from "node:fs";
import { join, resolve } from "node:path";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { readTeamContextFile, readTeamObjectiveFiles } from "../src/team/team-context-files";
import { TEAM_CONTEXT_BYTE_BUDGET, canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { teamHandoffDigest, validateTeamContext, validateTeamHandoff } from "../src/team/team-context-protocol";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore } from "../src/team/team-context-store";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import { preparePublicTeamContext } from "../src/team/team-public-context";

function goal(refs: string[]) {
  const raw = { schema_version: 1, revision: 1, long_term: "long", mid_term: "mid", short_term: "short", business_design_refs: refs, technical_design_refs: refs };
  return { ...raw, digest: teamBytesDigest(canonicalJSON(raw)) };
}

test("declared objective files preserve full bytes, deduplicate constraints and retain other attachments", t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "objective-files-"));
  t.after(() => { assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const workspace = resolvePhysicalWorkspace(root), body = "\ufeff业务全文\r\n<设计 & 接口>\n";
  writeFileSync(join(root, "business.md"), body);
  writeFileSync(join(root, "empty.md"), "");
  const extra = { path: "unrelated.txt", scope: "project", state: "loaded", body: "prior", digest: teamBytesDigest("prior") };
  const fixed = { path: "AGENTS.md", scope: "project", state: "not_loaded", body: "", digest: "" };
  const files = readTeamObjectiveFiles(workspace, goal(["business.md", "empty.md", "missing.md", "AGENTS.md"]), [fixed], [extra]);
  assert.deepEqual(files.map(file => file.path), ["unrelated.txt", "business.md", "empty.md", "missing.md"]);
  assert.deepEqual(files[0], extra); assert.equal(files[1].body, body); assert.equal(files[1].digest, teamBytesDigest(Buffer.from(body)));
  assert.equal(files[2].state, "loaded"); assert.equal(files[2].digest, teamBytesDigest(""));
  assert.equal(files[3].state, "not_loaded"); assert.equal(files[3].digest, "");
  assert.deepEqual(readTeamObjectiveFiles(workspace, undefined, [], [extra]), [extra]);
});

test("file capture refuses invalid paths, outside symlinks, invalid UTF8, replacement workspace and byte overflow", t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "objective-file-boundary-")), project = join(root, "project"); mkdirSync(project);
  t.after(() => { assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const workspace = resolvePhysicalWorkspace(project);
  for (const path of ["../secret", "x:y", "C:/secret", "", "./business.md", "x\\y"])
    assert.throws(() => readTeamContextFile(workspace, path), /invalid declared/);
  writeFileSync(join(root, "outside.md"), "outside"); symlinkSync(join(root, "outside.md"), join(project, "outside.md"));
  assert.throws(() => readTeamContextFile(workspace, "outside.md"), /outside the project/);
  writeFileSync(join(project, "invalid.md"), Buffer.from([0xff])); assert.throws(() => readTeamContextFile(workspace, "invalid.md"));
  writeFileSync(join(project, "large.md"), "x".repeat(TEAM_CONTEXT_BYTE_BUDGET + 1));
  assert.throws(() => readTeamContextFile(workspace, "large.md"), /byte budget/);
  writeFileSync(join(project, "escaped.md"), "\n".repeat(TEAM_CONTEXT_BYTE_BUDGET / 2));
  assert.throws(() => readTeamObjectiveFiles(workspace, goal(["escaped.md"]), []), /byte budget/);
  renameSync(project, join(root, "old-project")); mkdirSync(project);
  assert.throws(() => readTeamContextFile(workspace, "missing.md"), /directory changed/);
});

test("fresh public context captures declared files; accepted retries skip later files and new snapshots retain other attachments", t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "objective-context-")), physical = resolvePhysicalWorkspace(root);
  const db = new DatabaseSync(join(root, "context.sqlite")) as unknown as TeamSqliteDatabase;
  const payload = { state_epoch: "state", revision: 0, project_key: "project", objectives: goal(["business.md", "missing.md"]) };
  const raw = JSON.stringify({ ...payload, payload_digest: teamHandoffDigest(JSON.stringify(payload)) });
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical };
  const store = new TeamContextStore(db, registration, { externalWriterCASVerified: false, read: () => raw, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" });
  t.after(() => { store.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const binding = { ownerScope: { accountScope: registration.accountScope }, physical, model: "team:1", threadId: "thread", clientTurnId: "turn", input: [] } as unknown as PublicTeamBinding;
  writeFileSync(join(root, "business.md"), "first document");
  const prepare = (idempotencyKey: string) => preparePublicTeamContext({ binding, store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw: raw, historyRaw: "[]", idempotencyKey });
  const first = prepare("first"), parsed = validateTeamContext(Buffer.from(first.body!).toString(), "adopt");
  assert.deepEqual((parsed.envelope.file_context as Array<Record<string, string>>).map(file => [file.path, file.state, file.body]), [["business.md", "loaded", "first document"], ["missing.md", "not_loaded", ""]]);
  const extra = { path: "other.md", scope: "project", state: "loaded", body: "legacy attachment", digest: teamBytesDigest("legacy attachment") };
  const seeded = JSON.stringify({ ...parsed.envelope, idempotency_key: "seeded", file_context: [...parsed.envelope.file_context as unknown[], extra] });
  store.queueContext(seeded, "adopt");
  store.acceptContextReceipt("seeded", { project_id: "project-id", context_receipt_id: "receipt", snapshot_id: "receipt", context_revision: 1, digest: validateTeamContext(seeded, "adopt").digest, workspace_epoch: "epoch", history_bytes: 2 });
  writeFileSync(join(root, "business.md"), Buffer.from([0xff]));
  assert.equal(Buffer.from(prepare("seeded").body!).toString(), seeded);
  writeFileSync(join(root, "business.md"), "new full design"); writeFileSync(join(root, "missing.md"), "new technical document");
  const next = validateTeamContext(Buffer.from(prepare("next").body!).toString()).envelope.file_context as Array<Record<string, string>>;
  assert.deepEqual(next[0], extra); assert.deepEqual(next.slice(1).map(file => file.body), ["new full design", "new technical document"]);
  const changed = JSON.parse(seeded); changed.file_context[2].body = "tampered";
  db.prepare("UPDATE team_context_submissions SET raw_body=? WHERE idempotency_key='seeded'").run(JSON.stringify(changed));
  assert.throws(() => store.currentContextFiles("client", "1", "thread", "native"));
});

test("patrol requirement reviews survive disk capture, accepted receipt and reopened context retry unchanged", t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "patrol-context-")), physical = resolvePhysicalWorkspace(root);
  const handoffPath = join(root, "HANDOFF.json"), databasePath = join(root, "context.sqlite");
  const audits = {
    "previous-report": { evaluation: { schema: "team-goal-patrol-evaluation/v1", quality: "good", findings: [] } },
    "current-report": { evaluation: {
      schema: "team-goal-patrol-evaluation/v2", report_id: "current-report", input_digest: "1".repeat(64),
      requirements_digest: "2".repeat(64), quality: "needs_attention",
      requirement_reviews: [
        { requirement_id: "turn:first", input_sha256: "3".repeat(64), handling_digest: "4".repeat(64),
          assistant_judgment: "correct", resolution: "resolved", reason: "补充颜色要求已应用并验收。", evidence_refs: ["task:ui"] },
        { requirement_id: "turn:second", input_sha256: "5".repeat(64), handling_digest: "6".repeat(64),
          assistant_judgment: "missed", resolution: "pending", reason: "未处理用户原话：\"文字不能被截断\"\r\n需要补测长文本。", evidence_refs: ["event:followup"] },
      ],
      findings: ["长文本补充未落实"], next_actions: ["assistant 安排主程序修复并由测试回归"], evidence_refs: ["goal-patrol:current-report"],
    } },
  };
  const payload = { state_epoch: "state", revision: 0, project_key: "project", goal_patrol_audits: audits };
  const raw = JSON.stringify({ ...payload, payload_digest: teamHandoffDigest(JSON.stringify(payload)) }, null, 2) + "\n";
  writeFileSync(handoffPath, raw, "utf8");
  const read = () => readTeamContextFile(physical, "HANDOFF.json").body;
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical };
  const open = () => new TeamContextStore(new DatabaseSync(databasePath) as unknown as TeamSqliteDatabase, registration,
    { externalWriterCASVerified: false, read, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" });
  let store = open();
  t.after(() => { store.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const binding = { ownerScope: { accountScope: registration.accountScope }, physical, model: "team:1", threadId: "thread", clientTurnId: "turn", input: [] } as unknown as PublicTeamBinding;
  const prepare = () => preparePublicTeamContext({ binding, store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw: read(), historyRaw: "[]", idempotencyKey: "patrol-ack" });
  const first = Buffer.from(prepare().body!).toString(), saved = validateTeamContext(first, "adopt");
  const handoff = saved.envelope.handoff as Record<string, string>;
  assert.equal(handoff.content, raw);
  assert.deepEqual(JSON.parse(handoff.content).goal_patrol_audits, audits);
  store.acceptContextReceipt("patrol-ack", { project_id: "project-id", context_receipt_id: "receipt", snapshot_id: "receipt", context_revision: 1, digest: saved.digest, workspace_epoch: "epoch", history_bytes: 2 });
  store.close(); store = open();
  assert.equal(Buffer.from(prepare().body!).toString(), first, "lost ACK retry uses the exact persisted request after reopen");
  const tampered = JSON.parse(raw);
  tampered.goal_patrol_audits["current-report"].evaluation.requirement_reviews.pop();
  writeFileSync(handoffPath, JSON.stringify(tampered), "utf8");
  assert.throws(() => validateTeamHandoff(read()), /invalid/i, "removing a review invalidates the whole HANDOFF digest");
  assert.throws(prepare, /invalid/i);
});
