import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamContextReceipt, type TeamPublicRunSourceIdentity } from "../src/team/team-context-store";
import { submitTeamDirectReturnContext } from "../src/team/team-direct-return-context";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { PublicTeamWorkspace } from "../src/team/team-public-workspace";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamControlRequest, TeamControlTransport } from "../src/team/team-control-protocol";

const projectId = "2".repeat(32), runId = "1".repeat(32), transitionId = "direct-return-1";
const nativeRaw = '[{"type":"message","role":"user","content":"existing native"}]';
const roleRaw = '[{"type":"message","role":"user","content":"complete role history"}]';
const returnRaw = '[ {"type":"message","role":"user","content":"<>&\u2028\u2029","opaque":9007199254740993}, {"type":"function_call","id":"fc_orig","call_id":"same","name":"read","arguments":"{}"}, {"type":"function_call_output","id":"fco_orig","call_id":"same","output":"<ok>"} ]';
// Compact JSON whitespace and escape as encoding/json does without parsing and
// rounding opaque numeric tokens. The production reader must consume raw slices.
function goMirror(raw: string): string {
  let result = "", inString = false, escaped = false;
  for (const ch of raw) {
    if (!inString && /\s/.test(ch)) continue;
    result += ch;
    if (escaped) escaped = false;
    else if (ch === "\\" && inString) escaped = true;
    else if (ch === '"') inString = !inString;
  }
  return result.replace(/</g, "\\u003c").replace(/>/g, "\\u003e").replace(/&/g, "\\u0026").replace(/\u2028/g, "\\u2028").replace(/\u2029/g, "\\u2029");
}
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "return-context-")), project = join(root, "project"), filePath = join(project, ".aiopentool", "HANDOFF.json");
  mkdirSync(join(project, ".aiopentool"), { recursive: true });
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical: resolvePhysicalWorkspace(project) };
  const identity: TeamPublicRunSourceIdentity = { accountScope: registration.accountScope, workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client", threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "client-turn", teamId: "1" };
  let handoffReads = 0, owner = true, lease = true;
  const commitId = "4".repeat(32);
  const file = { externalWriterCASVerified: true, read() { handoffReads++; return readFileSync(filePath, "utf8"); },
    inspectCommit: () => "durably_applied" as const, compareAndReplace: () => "conflict" as const, createIfAbsent: () => "conflict" as const };
  const open = () => TeamContextStore.open(root, registration, path => new DatabaseSync(path) as unknown as TeamSqliteDatabase, file);
  let store = open();
  const workspace: PublicTeamWorkspace = { get store() { return store; }, file, clientInstanceId: "client", assertWriteOwnership() { if (!lease) throw Error("lease-lost"); }, close() { store.close(); } };
  const binding = { model: "team:1", ownerScope: { accountScope: registration.accountScope }, physical: registration.physical,
    threadId: "thread", clientTurnId: "client-turn", input: [{ type: "text", text: "original goal" }] } as PublicTeamBinding;
  const handoff = (revision: number) => {
    const body = { schema_version: 1, project_key: "project", state_epoch: "state", revision, tasks: [], last_commit_id: commitId, project_outcome: { state: "accepted", run_id: runId } };
    const raw = JSON.stringify({ ...body, payload_digest: teamHandoffDigest(JSON.stringify(body)) }); writeFileSync(filePath, raw); return raw;
  };
  const acceptLocal = (key: string, history: string) => {
    const request = preparePublicTeamContext({ binding, store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw: readFileSync(filePath, "utf8"), historyRaw: history, idempotencyKey: key });
    const rawBody = Buffer.from(request.body!).toString(), parsed = validateTeamContext(rawBody, request.action === "project_adopt" ? "adopt" : "submit");
    const revision = (store.currentContextReceipt("client", "1", "thread", "native")?.revision ?? 0) + 1, id = revision.toString(16).padStart(32, "0");
    const receipt: TeamContextReceipt = { project_id: projectId, context_receipt_id: id, snapshot_id: id, context_revision: revision, digest: parsed.digest, workspace_epoch: "epoch", history_bytes: Buffer.byteLength(history) };
    store.acceptContextReceipt(key, receipt); return { rawBody, receipt };
  };
  handoff(0); store.preparePublicRunSource(identity, () => ({ nativeBaselineRaw: nativeRaw, initialHistoryRaw: nativeRaw, inputRaw: JSON.stringify(binding.input) }));
  acceptLocal("initial", nativeRaw); store.bindPublicRunSource(identity, runId, "initial"); handoff(1);
  store.savePublicRunHistory(runId, "thread", roleRaw); const accepted = acceptLocal("completed", roleRaw);
  const resultHandoffRaw = readFileSync(filePath, "utf8"), outcome = JSON.parse(resultHandoffRaw).project_outcome;
  const source = store.commitPublicRunSource(identity, { roleHistoryRaw: roleRaw, resultHandoffRaw,
    completedRunRaw: JSON.stringify({ id: runId, project_id: projectId, session_id: "thread", state: "completed", version: 1, tasks: [], handoffs: [], input_snapshot_id: accepted.receipt.context_receipt_id }),
    nativeProjectionRaw: JSON.stringify([{ id: "msg_team_client-turn", type: "message", role: "assistant", status: "completed", content: [{ type: "output_text", text: JSON.stringify(outcome), annotations: [] }] }]) });
  const calls: TeamControlRequest[] = [], mirrors = new Map<string, { receipt: TeamContextReceipt; historyRaw: string }>();
  let failPost = false, failGet = false, mirrorTransform = (raw: string) => raw, capabilities: () => Promise<readonly string[]> = async () => ["team-context/v1"];
  const transport: TeamControlTransport = { teamContextCapabilities: () => capabilities(), teamControl: async request => {
    calls.push(structuredClone(request));
    if (request.action === "project_context") {
      if (failPost) return { status: 503, body: Buffer.from('{"success":false}') };
      const rawBody = Buffer.from(request.body!).toString(), parsed = validateTeamContext(rawBody), historyRaw = goMirror(parsed.originalHistoryJson);
      const revision = store.currentContextReceipt("client", "1", "thread", "native")!.revision + 1, id = revision.toString(16).padStart(32, "0");
      const receipt = { project_id: projectId, context_receipt_id: id, snapshot_id: id, context_revision: revision, digest: parsed.digest, workspace_epoch: "epoch", history_bytes: Buffer.byteLength(historyRaw) };
      mirrors.set(id, { receipt, historyRaw }); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { ...receipt, history: "untrusted optional POST field" } })) };
    }
    assert.equal(request.action, "context_receipt_read", "no run_start or other scheduling action");
    if (failGet) return { status: 503, body: Buffer.from('{"success":false}') };
    const mirror = mirrors.get(request.contextReceiptId!)!; assert.ok(mirror); const historyRaw = mirrorTransform(mirror.historyRaw);
    return { status: 200, body: Buffer.from('{"success":true,"data":' + JSON.stringify({ ...mirror.receipt, history_bytes: Buffer.byteLength(historyRaw), history_digest: teamBytesDigest(historyRaw) }).slice(0, -1) + ',"history":' + historyRaw + '}}') };
  } };
  const input = () => ({ workspace, source, transitionId, historyRaw: returnRaw, transport, assertScope() { if (!owner) throw Error("owner-stale"); } });
  const databasePath = teamContextPaths(root, registration.accountScope, registration.workspaceId).databasePath;
  t.after(() => { store.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { root, project, filePath, workspace, source, calls, transport, input, handoff, acceptLocal, get store() { return store; },
    get handoffReads() { return handoffReads; }, reopen() { store.close(); store = open(); }, setPostFailure(value: boolean) { failPost = value; }, setGetFailure(value: boolean) { failGet = value; },
    setCapabilities(value: typeof capabilities) { capabilities = value; }, setOwner(value: boolean) { owner = value; }, setLease(value: boolean) { lease = value; },
    setMirrorTransform(value: typeof mirrorTransform) { mirrorTransform = value; },
    corrupt(key: string, mutate: (row: any) => { raw_body?: string; receipt_json?: string }) {
      const db = new DatabaseSync(databasePath); try { const row = db.prepare("SELECT * FROM team_context_submissions WHERE idempotency_key=?").get(key)!;
        const patch = mutate(row); db.prepare("UPDATE team_context_submissions SET raw_body=?,receipt_json=? WHERE idempotency_key=?").run(patch.raw_body ?? row.raw_body, patch.receipt_json ?? row.receipt_json, key); } finally { db.close(); }
    } };
}

test("latest baseline, current HANDOFF and constraints produce full history without starting a run; POST is followed by real mirror read", async t => {
  const f = fixture(t), handoff = f.handoff(2), latest = f.acceptLocal("latest", nativeRaw);
  writeFileSync(join(f.project, "AGENTS.md"), "current instructions"); writeFileSync(join(f.project, ".aiopentool", "CONSTRAINTS.md"), "current constraints");
  const result = await submitTeamDirectReturnContext(f.input()), parsed = validateTeamContext(result.rawBody);
  assert.equal(parsed.envelope.base_context_receipt_id, latest.receipt.context_receipt_id); assert.equal(parsed.envelope.base_digest, latest.receipt.digest);
  assert.equal((parsed.envelope.handoff as any).content, handoff); assert.deepEqual((parsed.envelope.constraints as any[]).map(x => x.body), ["current instructions", "current constraints"]);
  assert.equal(parsed.originalHistoryJson, returnRaw); assert.equal(result.historyRaw, goMirror(returnRaw)); assert.match(result.historyRaw, /9007199254740993/);
  assert.deepEqual(f.calls.map(x => x.action), ["project_context", "context_receipt_read"]);
});

test("fresh return uses current objective documents while accepted recovery reads neither newer goals nor files", async t => {
  const f = fixture(t), body = JSON.parse(f.handoff(2));
  const unsigned = { schema_version: 1, revision: 2, long_term: "stable original goal", mid_term: "current milestone", short_term: "current task",
    business_design_refs: ["business.md"], technical_design_refs: ["technical.md"] };
  body.objectives = { ...unsigned, digest: teamBytesDigest(canonicalJSON(unsigned)) };
  body.payload_digest = teamHandoffDigest(JSON.stringify(body)); writeFileSync(f.filePath, JSON.stringify(body));
  writeFileSync(join(f.project, "business.md"), "complete business requirements\n中文");
  writeFileSync(join(f.project, "technical.md"), "complete technical design\n<boundaries>");
  const first = await submitTeamDirectReturnContext(f.input()), envelope = validateTeamContext(first.rawBody).envelope;
  assert.deepEqual(envelope.objectives, body.objectives);
  assert.deepEqual((envelope.file_context as Array<Record<string, string>>).map(file => file.body), ["complete business requirements\n中文", "complete technical design\n<boundaries>"]);
  f.reopen(); writeFileSync(join(f.project, "business.md"), Buffer.from([0xff])); writeFileSync(f.filePath, "changed after accepted");
  f.calls.length = 0; assert.deepEqual(await submitTeamDirectReturnContext(f.input()), first);
  assert.deepEqual(f.calls.map(call => call.action), ["context_receipt_read"]);
});

test("accepted context survives SQLite reopen and only GETs its immutable mirror, without reading changed HANDOFF", async t => {
  const f = fixture(t), first = await submitTeamDirectReturnContext(f.input()), reads = f.handoffReads;
  f.reopen(); writeFileSync(f.filePath, "invalid later file, not part of old snapshot"); f.calls.length = 0;
  const repeated = await submitTeamDirectReturnContext(f.input()); assert.deepEqual(repeated, first);
  assert.equal(f.handoffReads, reads); assert.deepEqual(f.calls.map(x => x.action), ["context_receipt_read"]);
});

test("failed POST remains pending and retries the identical body after reopen despite newer files", async t => {
  const f = fixture(t); f.setPostFailure(true); await assert.rejects(submitTeamDirectReturnContext(f.input()), /submit_failed/);
  const pending = f.store.pendingContexts().find(x => x.idempotencyKey.startsWith("return-context:"))!; assert.ok(pending);
  const sent = Buffer.from(f.calls[0].body!).toString(); assert.equal(sent, pending.rawBody);
  f.reopen(); f.handoff(4); writeFileSync(join(f.project, "AGENTS.md"), "later instructions"); f.setPostFailure(false);
  const result = await submitTeamDirectReturnContext(f.input()); assert.equal(result.rawBody, sent); assert.equal(Buffer.from(f.calls[1].body!).toString(), sent);
  assert.equal(f.store.pendingContexts().length, 0);
});

test("successful POST with failed mirror is accepted but cannot complete return; reopening only retries GET", async t => {
  const f = fixture(t); f.setGetFailure(true); await assert.rejects(submitTeamDirectReturnContext(f.input()), /read_failed/);
  assert.ok(f.store.acceptedContext("return-context:" + teamBytesDigest(transitionId)));
  f.reopen(); f.calls.length = 0; f.setGetFailure(false); await submitTeamDirectReturnContext(f.input()); assert.deepEqual(f.calls.map(x => x.action), ["context_receipt_read"]);
});

test("different owner/project or a substituted completed source cannot touch transport", async t => {
  const f = fixture(t);
  for (const mutate of [
    (value: typeof f.source) => { value.identity.accountScope = "b".repeat(64); },
    (value: typeof f.source) => { value.projectId = "3".repeat(32); },
    (value: typeof f.source) => { value.identity.clientTurnId = "another"; },
    (value: typeof f.source) => { value.nativeBaselineRaw = "[]"; },
  ]) { const source = structuredClone(f.source); mutate(source); await assert.rejects(submitTeamDirectReturnContext({ ...f.input(), source })); assert.equal(f.calls.length, 0); }
});

test("accepted/pending replay verifies branch, project key, idempotency key and cached receipt scope before network", async t => {
  for (const pending of [false, true]) for (const patch of [{ branch_id: "side" }, { project_key: "other" }, { idempotency_key: "different-key" }]) {
    const f = fixture(t);
    if (pending) { f.setPostFailure(true); await assert.rejects(submitTeamDirectReturnContext(f.input()), /submit_failed/); }
    else await submitTeamDirectReturnContext(f.input());
    f.corrupt("return-context:" + teamBytesDigest(transitionId), row => {
      // Change only the top-level identity token: reserializing JSON would
      // alter whitespace/numeric history and mask a missing identity check.
      let rawBody = String(row.raw_body); const fields = JSON.parse(rawBody);
      for (const [key, value] of Object.entries(patch)) rawBody = rawBody.replace(JSON.stringify(key) + ":" + JSON.stringify(fields[key]), JSON.stringify(key) + ":" + JSON.stringify(value));
      return { raw_body: rawBody };
    });
    f.reopen(); f.calls.length = 0;
    await assert.rejects(submitTeamDirectReturnContext(f.input())); assert.equal(f.calls.length, 0);
  }
  const f = fixture(t); await submitTeamDirectReturnContext(f.input());
  f.corrupt("return-context:" + teamBytesDigest(transitionId), row => ({ receipt_json: JSON.stringify({ ...JSON.parse(row.receipt_json), workspace_epoch: "other" }) }));
  f.reopen(); f.calls.length = 0; await assert.rejects(submitTeamDirectReturnContext(f.input())); assert.equal(f.calls.length, 0);
});

test("revocation while awaiting capability negotiation stops POST and GET dispatch", async t => {
  const f = fixture(t); f.setCapabilities(async () => { f.setOwner(false); return ["team-context/v1"]; });
  await assert.rejects(submitTeamDirectReturnContext(f.input()), /owner-stale/); assert.equal(f.calls.length, 0);
  const g = fixture(t); await submitTeamDirectReturnContext(g.input()); g.calls.length = 0;
  g.setCapabilities(async () => { g.setLease(false); return ["team-context/v1"]; });
  await assert.rejects(submitTeamDirectReturnContext(g.input()), /lease-lost/); assert.equal(g.calls.length, 0);
});

test("mirror numeric rounding is rejected even if new digest matches its corrupted bytes", async t => {
  const f = fixture(t); f.setMirrorTransform(raw => raw.replace("9007199254740993", "9007199254740992"));
  await assert.rejects(submitTeamDirectReturnContext(f.input()), /history_mismatch/);
  assert.deepEqual(f.calls.map(x => x.action), ["project_context", "context_receipt_read"]);
});
