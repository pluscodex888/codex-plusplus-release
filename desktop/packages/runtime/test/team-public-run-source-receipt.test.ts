import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamContextReceipt, type TeamPublicRunSourceIdentity } from "../src/team/team-context-store";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext, TEAM_HISTORY_BYTE_BUDGET } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

// Go []json.RawMessage keeps numeric tokens while encoding/json compacts and
// escapes HTML characters. These literal fixtures are deliberately independent
// of JSON.parse/stringify so a JS encoder cannot erase the original evidence.
const initialRaw = '[ {"type":"message","role":"user","content":"<>&","opaque":1.0} ]';
const storedInitial = '[{"type":"message","role":"user","content":"\\u003c\\u003e\\u0026","opaque":1.0}]';
const roleRaw = '[ {"type":"function_call","id":"fc_same","call_id":"same","name":"read","arguments":"{}"}, {"type":"function_call_output","id":"fco_same","call_id":"same","output":"<>&","opaque":1.0} ]';
const storedRole = '[{"type":"function_call","id":"fc_same","call_id":"same","name":"read","arguments":"{}"},{"type":"function_call_output","id":"fco_same","call_id":"same","output":"\\u003c\\u003e\\u0026","opaque":1.0}]';
const projectId = "2".repeat(32), runId = "1".repeat(32), commitId = "4".repeat(32);
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "source-receipt-")), project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical: resolvePhysicalWorkspace(project) };
  const identity: TeamPublicRunSourceIdentity = { accountScope: registration.accountScope, workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client", threadId: "thread", nativeTurnId: "native", clientTurnId: "turn", teamId: "1" };
  const handoff = { schema_version: 1, project_key: "project", state_epoch: "state", revision: 1, tasks: [], last_commit_id: commitId, project_outcome: { state: "accepted", run_id: runId } };
  const handoffRaw = JSON.stringify({ ...handoff, payload_digest: teamHandoffDigest(JSON.stringify(handoff)) });
  const file = { externalWriterCASVerified: true, read: () => handoffRaw, compareAndReplace: () => "conflict" as const, inspectCommit: () => "durably_applied" as const };
  const open = () => TeamContextStore.open(root, registration, path => new DatabaseSync(path) as unknown as TeamSqliteDatabase, file);
  let store = open();
  const binding = { threadId: "thread", clientTurnId: "turn", model: "team:1", ownerScope: { accountScope: registration.accountScope }, physical: registration.physical, input: [] } as unknown as PublicTeamBinding;
  const accept = (key: string, originalHistory: string, storedHistory: string) => {
    const request = preparePublicTeamContext({ binding, store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw, historyRaw: originalHistory, idempotencyKey: key });
    const rawBody = Buffer.from(request.body!).toString(), parsed = validateTeamContext(rawBody, request.action === "project_adopt" ? "adopt" : "submit");
    const revision = (store.currentContextReceipt("client", "1", "thread", "native")?.revision ?? 0) + 1;
    // service/team_context.go Adopt fills project_id; Submit inherits objectives
    // before hashing the stored envelope. This receipt is distinct from the
    // queue's pre-normalization request_digest and original_history fields.
    const storedEnvelope = { ...parsed.envelope, project_id: projectId, objectives: { revision: 1, long_term: ["keep project intent"], mid_term: [], short_term: [] } };
    const id = revision.toString(16).padStart(32, "0"), receipt: TeamContextReceipt = { project_id: projectId, context_receipt_id: id, snapshot_id: id, context_revision: revision,
      digest: teamBytesDigest(canonicalJSON(storedEnvelope)), workspace_epoch: "epoch", history_bytes: Buffer.byteLength(storedHistory) };
    assert.notEqual(receipt.digest, parsed.digest); assert.notEqual(receipt.history_bytes, Buffer.byteLength(originalHistory));
    store.acceptContextReceipt(key, receipt); return { rawBody, receipt, parsed };
  };
  store.preparePublicRunSource(identity, () => ({ nativeBaselineRaw: initialRaw, initialHistoryRaw: initialRaw, inputRaw: "[]" }));
  const initial = accept("initial", initialRaw, storedInitial);
  const databasePath = teamContextPaths(root, registration.accountScope, registration.workspaceId).databasePath;
  const mutate = (key: string, patch: (row: any) => Record<string, unknown>) => {
    const db = new DatabaseSync(databasePath); try {
      const row = db.prepare("SELECT * FROM team_context_submissions WHERE idempotency_key=?").get(key)!;
      for (const [column, value] of Object.entries(patch(row))) {
        assert.ok(["request_digest", "original_history", "raw_body", "receipt_json", "context_binding"].includes(column));
        db.prepare(`UPDATE team_context_submissions SET ${column}=? WHERE idempotency_key=?`).run(value as any, key);
      }
    } finally { db.close(); }
  };
  t.after(() => { store.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { initial, identity, mutate, get store() { return store; }, reopen() { store.close(); store = open(); },
    bind() { return store.bindPublicRunSource(identity, runId, "initial"); },
    complete() {
      store.savePublicRunHistory(runId, "thread", roleRaw); const accepted = accept("final", roleRaw, storedRole);
      const source = store.commitPublicRunSource(identity, { roleHistoryRaw: roleRaw, resultHandoffRaw: handoffRaw,
        completedRunRaw: JSON.stringify({ id: runId, project_id: projectId, session_id: "thread", state: "completed", version: 1, tasks: [], handoffs: [], input_snapshot_id: accepted.receipt.context_receipt_id }),
        nativeProjectionRaw: JSON.stringify([{ id: "msg_team_turn", type: "message", role: "assistant", status: "completed", content: [{ type: "output_text", text: JSON.stringify(handoff.project_outcome), annotations: [] }] }]) });
      return { source, accepted };
    } };
}

test("server-normalized adoption and completed receipts bind and reopen without replacing original history bytes", t => {
  const f = fixture(t), bound = f.bind();
  assert.equal(bound.initialHistoryRaw, initialRaw); assert.deepEqual(bound.initialContext, { rawBody: f.initial.rawBody, receipt: f.initial.receipt });
  const { source, accepted } = f.complete(); f.reopen();
  const recovered = f.store.completedPublicRunSource(f.identity)!; assert.deepEqual(recovered, source);
  assert.equal(recovered.initialContext.rawBody, f.initial.rawBody); assert.equal(recovered.acceptedContext.rawBody, accepted.rawBody);
  assert.equal(recovered.roleHistoryRaw, roleRaw); assert.match(recovered.roleHistoryRaw, /"opaque":1\.0/);
  assert.equal(recovered.acceptedContext.receipt.history_bytes, Buffer.byteLength(storedRole));
  assert.equal(f.store.currentContextReceipt("client", "1", "thread", "native")!.digest, accepted.receipt.digest);
});

test("corrupt queue request digest, exact history or binding cannot be hidden behind a valid server receipt", t => {
  for (const patch of [
    () => ({ request_digest: "b".repeat(64) }),
    () => ({ original_history: initialRaw.replace("1.0", "1") }),
    () => ({ context_binding: "b".repeat(64) }),
    (row: any) => ({ raw_body: String(row.raw_body).replace('"current_goal":""', '"current_goal":"tampered"') }),
  ]) {
    const f = fixture(t); f.mutate("initial", patch); f.reopen(); assert.throws(() => f.bind(), /context_mismatch/);
  }
  const f = fixture(t); f.bind(); f.complete(); f.mutate("final", () => ({ original_history: storedRole })); f.reopen();
  assert.throws(() => f.store.completedPublicRunSource(f.identity), /context_mismatch/);
});

test("receipt format, byte ceiling and owner project boundaries remain strict", t => {
  for (const patch of [{ digest: "invalid" }, { history_bytes: TEAM_HISTORY_BYTE_BUDGET + 1 }, { history_bytes: -1 },
    { history_bytes: 1.5 }, { context_revision: 0 }, { workspace_epoch: "other" }, { snapshot_id: "other" }, { project_id: "" }]) {
    const f = fixture(t); f.mutate("initial", row => ({ receipt_json: JSON.stringify({ ...JSON.parse(row.receipt_json), ...patch }) })); f.reopen(); assert.throws(() => f.bind());
  }
  const f = fixture(t); f.bind(); f.complete();
  f.mutate("final", row => ({ receipt_json: JSON.stringify({ ...JSON.parse(row.receipt_json), project_id: "3".repeat(32) }) })); f.reopen();
  assert.throws(() => f.store.completedPublicRunSource(f.identity), /context_mismatch/);
  assert.throws(() => f.store.completedPublicRunSource({ ...f.identity, accountScope: "b".repeat(64) }), /identity_conflict/);
});
