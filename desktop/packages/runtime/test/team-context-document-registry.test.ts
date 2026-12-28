import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, rmSync, renameSync, symlinkSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { parseTeamDocumentRegistry, assertTeamDocumentRegistryTransition, readTeamDeclaredContextFiles, TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION } from "../src/team/team-context-document-registry";
import { canonicalJSON, TEAM_CONTEXT_BYTE_BUDGET, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { readTeamObjectiveFiles } from "../src/team/team-context-files";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamContextStore, type TeamPublicRunSourceIdentity } from "../src/team/team-context-store";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import { submitTeamDirectReturnContext } from "../src/team/team-direct-return-context";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { PublicTeamWorkspace } from "../src/team/team-public-workspace";
import type { TeamControlRequest, TeamControlTransport } from "../src/team/team-control-protocol";
import { TeamOwnedTools } from "../src/team/team-owned-tools";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION } from "../src/team/team-runtime-capture-documents";

const id = (n: number) => n.toString(16).padStart(32, "0"), projectId = id(20), runId = id(21), commitId = id(22);
const body = '{"title":"规范原文"}\r\n';
function entry(path = "docs/spec.json", n = 1) {
  return { path, kind: "image_verification_spec", sha256: teamBytesDigest(body), source: { run_id: id(1), task_id: id(2), plan_version: 1,
    grant_id: id(3), worker_epoch: 1, operation_id: id(n + 100), operation_result_digest: "5".repeat(64), role_result_digest: "6".repeat(64), bundle_digest: "7".repeat(64) } };
}
function handoff(extra: Record<string, unknown> = {}): string {
  const unsigned = { project_key: "project", state_epoch: "state", revision: 0, ...extra };
  return JSON.stringify({ ...unsigned, payload_digest: teamHandoffDigest(JSON.stringify(unsigned)) });
}
function doc(entries: unknown[]): string { return handoff({ document_registry: { schema: "document_registry/v1", entries } }); }
function temp(t: TestContext, beforeRemove = () => {} ) {
  const parent = resolve(process.env.TEMP!); assert.match(parent, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(parent, "registry-"));
  t.after(() => { beforeRemove(); assert.ok(root.startsWith(parent + "\\")); rmSync(root, { recursive: true, force: true }); }); return root;
}

test("registry strict schema, shared budgets, provenance and exact numbers", async t => {
  const valid = entry(), raw = doc([valid]); assert.equal(parseTeamDocumentRegistry(raw)!.entries.length, 1);
  assert.equal(parseTeamDocumentRegistry(handoff()), undefined);
  for (const [name, next] of Object.entries({ unknown: { ...valid, extra: true }, kind: { ...valid, kind: "other" },
    protected: { ...valid, path: ".aiopentool/spec.json" }, windows: { ...valid, path: "docs/CON.json" }, slash: { ...valid, path: "docs/../x.json" },
    nojson: { ...valid, path: "docs/spec.txt" }, source: { ...valid, source: { ...valid.source, task_id: "A".repeat(32) } },
    fraction: { ...valid, source: { ...valid.source, plan_version: 1.5 } }, zero: { ...valid, source: { ...valid.source, worker_epoch: 0 } } }))
    await t.test(name, () => assert.throws(() => parseTeamDocumentRegistry(doc([next]))));
  for (const entries of [[valid, { ...entry("DOCS/spec.json", 2) }], [valid, entry("docs/second.json")],
    [valid, { ...entry("docs/second.json", 2), source: { ...entry("docs/second.json", 2).source, role_result_digest: "f".repeat(64) } }]])
    assert.throws(() => parseTeamDocumentRegistry(doc(entries)));
  for (const raw of ['{"document_registry":null}', '{"document_registry":{"schema":"document_registry/v1"}}',
    '{"document_registry":{"schema":"document_registry/v1","entries":[' + " ".repeat(128 * 1024) + ']}}']) assert.throws(() => parseTeamDocumentRegistry(raw));
  const entries = Array.from({ length: 64 }, (_, i) => entry(`docs/s${i}.json`, i + 1));
  assert.equal(parseTeamDocumentRegistry(doc(entries))!.entries.length, 64); assert.throws(() => parseTeamDocumentRegistry(doc([...entries, entry("docs/extra.json", 99)])));
  for (const token of ["1.0000000000000001", "1e999999999", "1e65", "9007199254740993", '"1"'])
    assert.throws(() => parseTeamDocumentRegistry(raw.replace('"plan_version":1', '"plan_version":' + token)));
  for (const token of ["1.0", "1e0"]) assert.equal(parseTeamDocumentRegistry(raw.replace('"plan_version":1', '"plan_version":' + token))!.entries[0].source.plan_version, 1);
  assert.throws(() => parseTeamDocumentRegistry(raw.replace('"kind":', '"kind":"image_verification_spec","kind":')));
  const two = [entry(), entry("docs/next.json", 2)];
  assert.throws(() => assertTeamDocumentRegistryTransition(doc(two), doc([...two].reverse())));
  assert.throws(() => assertTeamDocumentRegistryTransition(doc(two), doc([two[0]])));
  assert.throws(() => assertTeamDocumentRegistryTransition(doc([valid]), doc([{ ...valid, sha256: "a".repeat(64) }])));
  assertTeamDocumentRegistryTransition(doc([valid]), doc(two));
});

test("actual files: strict additions, fresh edits/deletion, owner physical boundary and absent-registry compatibility", t => {
  const root = temp(t), project = join(root, "project"); mkdirSync(project); mkdirSync(join(project, "docs"));
  const physical = resolvePhysicalWorkspace(project), path = join(project, "docs", "spec.json"), raw = doc([entry()]);
  writeFileSync(path, body);
  const prior = [{ path: "other.md", scope: "project", state: "loaded", body: "old", digest: teamBytesDigest("old") }];
  const captured = readTeamDeclaredContextFiles(physical, raw, [], prior, handoff());
  assert.deepEqual(captured[0], prior[0]); assert.equal(captured[1].body, body); assert.equal(captured[1].digest, teamBytesDigest(body));
  assert.deepEqual(readTeamDeclaredContextFiles(physical, handoff(), [], prior), readTeamObjectiveFiles(physical, undefined, [], prior));
  writeFileSync(path, "updated by user");
  assert.throws(() => readTeamDeclaredContextFiles(physical, raw, [], prior, handoff()));
  assert.equal(readTeamDeclaredContextFiles(physical, raw, [], prior)[1].body, "updated by user");
  assert.equal(readTeamDeclaredContextFiles(physical, raw, [], prior, raw)[1].body, "updated by user");
  rmSync(path); assert.throws(() => readTeamDeclaredContextFiles(physical, raw, [], prior, handoff()));
  assert.equal(readTeamDeclaredContextFiles(physical, raw, [], prior)[1].state, "not_loaded");
  for (const content of [Buffer.from([0xff]), Buffer.alloc(64 * 1024 + 1)]) {
    writeFileSync(path, content); assert.throws(() => readTeamDeclaredContextFiles(physical, raw, [], [], handoff()));
  }
  rmSync(path); writeFileSync(join(root, "outside.json"), body); symlinkSync(join(root, "outside.json"), path);
  assert.throws(() => readTeamDeclaredContextFiles(physical, raw, []), /outside the project/);
  renameSync(project, join(root, "old")); mkdirSync(project);
  assert.throws(() => readTeamDeclaredContextFiles(physical, raw, []), /directory changed/);
});

test("registry budget counts actual fresh files, never the discarded historical body", t => {
  const root = temp(t), physical = resolvePhysicalWorkspace(root);
  const makeFile = (path: string, body: string) => ({ path, scope: "project", state: "loaded", body, digest: teamBytesDigest(body) });
  const oldSpec = makeFile("docs/spec.json", "s".repeat(64 * 1024));
  const preserved = makeFile("preserved.txt", "p".repeat(TEAM_CONTEXT_BYTE_BUDGET - 80 * 1024));
  const unsigned = { schema_version: 1, revision: 1, long_term: "long", mid_term: "mid", short_term: "short", document_refs: ["new.md"] };
  const raw = handoff({ objectives: { ...unsigned, digest: teamBytesDigest(canonicalJSON(unsigned)) }, document_registry: { schema: "document_registry/v1", entries: [entry()] } });
  writeFileSync(join(root, "new.md"), "n".repeat(50 * 1024));
  assert.ok(Buffer.byteLength(JSON.stringify([preserved, oldSpec])) < TEAM_CONTEXT_BYTE_BUDGET);
  const expected = [preserved, makeFile("new.md", "n".repeat(50 * 1024)), { path: "docs/spec.json", scope: "project", state: "not_loaded", body: "", digest: "" }];
  assert.ok(Buffer.byteLength(JSON.stringify(expected)) < TEAM_CONTEXT_BYTE_BUDGET);
  assert.deepEqual(readTeamDeclaredContextFiles(physical, raw, [], [preserved, oldSpec]), expected);
  // The real final serialized sum still has to fit, including wrappers/escapes.
  writeFileSync(join(root, "new.md"), "n".repeat(81 * 1024));
  assert.throws(() => readTeamDeclaredContextFiles(physical, raw, [], [preserved, oldSpec]), /byte budget/);
});

function pipeline(t: TestContext, input?: { body: string; entry: ReturnType<typeof entry>; absent?: boolean }) {
  let store: TeamContextStore | undefined;
  const root = temp(t, () => store?.close()), project = join(root, "project"); mkdirSync(project); mkdirSync(join(project, "docs")); mkdirSync(join(project, ".aiopentool"));
  const physical = resolvePhysicalWorkspace(project), handoffPath = join(project, ".aiopentool", "HANDOFF.json"), specPath = join(project, "docs", "spec.json");
  writeFileSync(handoffPath, handoff()); if (!input?.absent) writeFileSync(specPath, input?.body ?? body);
  const proofs = new Set<string>(); let casCount = 0, owner = true, postFailures = 0, ackFailures = 0;
  const file = { externalWriterCASVerified: true, read: () => readFileSync(handoffPath, "utf8"),
    createIfAbsent: () => "conflict" as const, inspectCommit: (id: string) => proofs.has(id) ? "durably_applied" as const : "not_started" as const,
    compareAndReplace: ({ commitId, expectedRaw, candidateRaw }: { commitId: string; expectedRaw: string; candidateRaw: string }) => {
      if (file.read() !== expectedRaw) return "conflict" as const;
      // Local test file-port fixture; native TxF is not asserted by this test.
      writeFileSync(handoffPath, candidateRaw); proofs.add(commitId); casCount++; return "applied" as const;
    } };
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical };
  const open = () => TeamContextStore.open(root, registration, path => new DatabaseSync(path) as unknown as TeamSqliteDatabase, file);
  store = open();
  const workspace: PublicTeamWorkspace = { get store() { return store!; }, file, clientInstanceId: "client", assertWriteOwnership() { if (!owner) throw Error("owner-stale"); }, close() {} };
  const rolloutPath = join(root, "rollout.jsonl"); writeFileSync(rolloutPath, JSON.stringify({ type: "session_meta", payload: { id: "thread" } }) + "\n" + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const binding: PublicTeamBinding = { model: "team:1", ownerScope: { accountScope: registration.accountScope, generation: 1,
    owner: { authority: "https://synthetic.invalid", relayUserId: "1", answerUserId: "registry-fixture" } }, physical, threadId: "thread", nativeTurnId: "native-turn",
    requestId: "registry-request", clientTurnId: "client-turn", input: [{ type: "text", text: "original goal" }], rolloutPath };
  const calls: TeamControlRequest[] = []; let revision = 0, candidate: Record<string, unknown>;
  const receipts = new Map<string, Record<string, unknown>>();
  const makeReceipt = (request: TeamControlRequest) => {
    const parsed = validateTeamContext(Buffer.from(request.body!).toString(), request.action === "project_adopt" ? "adopt" : "submit"), rid = id(++revision + 30);
    const receipt = { project_id: projectId, context_receipt_id: rid, snapshot_id: rid, context_revision: revision, digest: parsed.digest, workspace_epoch: "epoch", history_bytes: 2 };
    receipts.set(rid, receipt); return receipt;
  };
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    calls.push(structuredClone(request)); let data: unknown = {};
    if (request.action === "run_get") data = { id: runId, project_id: projectId, session_id: "thread", version: 1,worker_epoch:1, state: "running", tasks: [], handoffs: [candidate] };
    else if (request.action === "project_context") { if (postFailures-- > 0) throw Error("lost-context-response"); data = makeReceipt(request); }
    else if (request.action === "handoff_ack") { if (ackFailures-- > 0) throw Error("lost-handoff-ack"); }
    else if (request.action === "context_receipt_read") data = { ...receipts.get(request.contextReceiptId!), history_digest: teamBytesDigest("[]"), history: [] };
    else throw Error(request.action);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const capabilities:Record<string,unknown>={};
  const session = new TeamPublicRunSession({ binding, workspace, transport, initialHistoryRaw: "[]", toolsCapabilities: capabilities, budget: { maxCostQuota: 1, maxModelSteps: 1 },
    assertScope() { if (!owner) throw Error("owner-stale"); }, roleExecutor: { execute: async () => { throw Error("no ready role"); } } });
  const prepared = session.prepare(), receipt = makeReceipt(prepared.context); prepared.acceptReceipt!(receipt); prepared.runAccepted!({ run_id: runId });
  const base = file.read(), before = JSON.parse(base), next = handoff({ ...before, revision: 1, parent_digest: before.payload_digest, last_commit_id: commitId,
    document_registry: { schema: "document_registry/v1", entries: [input?.entry ?? entry()] }, project_outcome: { state: "accepted", run_id: runId } });
  candidate = { id: id(23), commit_id: commitId, run_version: 1, base_receipt_id: receipt.context_receipt_id, base_file_digest: teamBytesDigest(base), content: next,
    file_digest: teamBytesDigest(next), payload_digest: teamHandoffDigest(next) };
  return { root, project, specPath, binding, workspace, transport, session, prepared, calls, base, candidate, capabilities,
    get store() { return store!; }, get casCount() { return casCount; }, setOwner(v: boolean) { owner = v; },
    setEntry(value: ReturnType<typeof entry>) {
      const content = handoff({ ...JSON.parse(candidate.content as string), document_registry: { schema: "document_registry/v1", entries: [value] } });
      Object.assign(candidate, { content, file_digest: teamBytesDigest(content), payload_digest: teamHandoffDigest(content) });
    },
    losePost() { postFailures = 1; }, loseAck() { ackFailures = 1; }, reopen() { store!.close(); store = open(); } };
}

test("handoff keeps accepted capabilities when current client discovery changes",async t=>{
  const f=pipeline(t);f.capabilities.tools=[];f.capabilities.runtime_fingerprint="new-client";
  await f.session.advance(runId,new AbortController().signal);
  const accepted=f.store.acceptedContext("handoff:"+commitId)!;
  assert.deepEqual(validateTeamContext(accepted.rawBody).envelope.tools_capabilities,{});
  assert.equal(f.casCount,1);assert.equal(f.store.pendingOutbox().length,0);
});

test("actual candidate/CAS context and SQLite reopen preserve pending bytes and exact ACK", async t => {
  const f = pipeline(t), signal = new AbortController().signal;
  f.losePost(); await assert.rejects(f.session.advance(runId, signal), /lost-context-response/);
  assert.equal(f.casCount, 1); const pending = f.store.pendingContexts().find(p => p.idempotencyKey === "handoff:" + commitId)!; assert.ok(pending);
  const parsed = validateTeamContext(pending.rawBody); assert.equal((parsed.envelope.file_context as any[])[0].body, body);
  assert.equal(parsed.envelope.current_goal, "original goal"); assert.equal(parsed.envelope.objectives, undefined);
  assert.deepEqual(parsed.envelope.tools_capabilities, {}); assert.ok(!("context_document_registry" in (parsed.envelope.tools_capabilities as object)));
  rmSync(f.specPath); f.reopen(); f.loseAck();
  await assert.rejects(f.session.advance(runId, signal), /lost-handoff-ack/);
  const accepted = f.store.acceptedContext("handoff:" + commitId)!; assert.equal(accepted.rawBody, pending.rawBody);
  f.reopen(); await f.session.advance(runId, signal); assert.equal(f.casCount, 1);
  assert.equal(f.calls.filter(c => c.action === "project_context").length, 2);
  assert.equal(f.store.pendingOutbox().length, 0);
  const fresh = preparePublicTeamContext({ binding: f.binding, store: f.store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw: f.workspace.file.read()!, historyRaw: "[]", idempotencyKey: "fresh" });
  assert.equal((validateTeamContext(Buffer.from(fresh.body!).toString()).envelope.file_context as any[])[0].state, "not_loaded");
});

test("first ACK timeout is durably supervised without aborting the original driver",async t=>{
  const f=pipeline(t),signal=new AbortController().signal;
  f.candidate.kind="role_result";
  const original=f.transport.teamControl.bind(f.transport);let posts=0;
  f.transport.teamControl=async(request,s)=>{
    if(request.action==="handoff_ack"){posts++;return new Promise(()=>{});}
    return original(request,s);
  };
  const prepared=f.prepared;prepared.start!(runId,signal);
  try{
    const end=Date.now()+11000;
    while((f.store.handoffAckRecoveryJournal("client","thread").get(commitId)?.failureCount??0)===0&&Date.now()<end)await new Promise(r=>setTimeout(r,25));
    const saved=f.store.handoffAckRecoveryJournal("client","thread").get(commitId)!;
    assert.ok(saved);assert.equal(saved.failureCount,1);assert.equal(saved.sendCount,1);assert.equal(saved.state,"pending");assert.equal(posts,1);
    await prepared.beforeEvents!(runId,signal); // driverError would rethrow here.
  }finally{await prepared.close!();}
});

test("new registration cannot send context or ACK with missing/changed/invalid document or stale owner", async t => {
  for (const variant of ["missing", "changed", "utf8", "budget", "owner"]) await t.test(variant, async st => {
    const f = pipeline(st);
    if (variant === "missing") rmSync(f.specPath);
    else if (variant === "owner") f.setOwner(false);
    else writeFileSync(f.specPath, variant === "changed" ? "changed" : variant === "utf8" ? Buffer.from([0xff]) : Buffer.alloc(65537));
    await assert.rejects(f.session.advance(runId, new AbortController().signal));
    assert.ok(!f.calls.some(c => c.action === "project_context" || c.action === "handoff_ack"));
    assert.ok(!f.store.pendingContexts().some(c => c.idempotencyKey === "handoff:" + commitId));
  });
});

test("direct return uses actual registered local bytes and accepted recovery ignores later files", async t => {
  const f = pipeline(t); await f.session.advance(runId, new AbortController().signal);
  const accepted = f.store.acceptedContext("handoff:" + commitId)!, identity: TeamPublicRunSourceIdentity = {
    accountScope: f.store.registration.accountScope, workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client",
    threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "client-turn", teamId: "1" };
  const outcome = JSON.parse(f.workspace.file.read()!).project_outcome;
  const source = f.store.commitPublicRunSource(identity, { roleHistoryRaw: "[]", resultHandoffRaw: f.workspace.file.read()!,
    completedRunRaw: JSON.stringify({ id: runId, project_id: projectId, session_id: "thread", state: "completed", version: 1, tasks: [], handoffs: [], input_snapshot_id: accepted.receipt.context_receipt_id }),
    nativeProjectionRaw: JSON.stringify([{ id: "msg_team_client-turn", type: "message", role: "assistant", status: "completed", content: [{ type: "output_text", text: JSON.stringify(outcome), annotations: [] }] }]) });
  writeFileSync(f.specPath, "new local version");
  const input = { workspace: f.workspace, source, transitionId: "return-one", historyRaw: "[]", transport: f.transport, assertScope() {} };
  const first = await submitTeamDirectReturnContext(input);
  assert.equal((validateTeamContext(first.rawBody).envelope.file_context as any[])[0].body, "new local version");
  writeFileSync(f.specPath, Buffer.from([0xff])); f.reopen();
  const repeat = await submitTeamDirectReturnContext(input); assert.equal(repeat.rawBody, first.rawBody);
  assert.ok(!f.calls.some(c => c.action === "run_start"));
});

function visualSpec(): string {
  return JSON.stringify({ schema: "team-visual-pixel-spec/v1", reference: { source_run_id: id(40), candidate_id: id(41), state_id: "main" },
    actual: { source_task_key: "art_main", path: "assets/main.png" }, decoder_profile: "png-rgba8-straight-srgb/v1" }, null, 2) + "\r\n";
}
function visualEntry(content = visualSpec()) { return { ...entry(), kind: "visual_comparison_spec", sha256: teamBytesDigest(content) }; }
function captureSpec(): string {
  const fixture = JSON.parse(readFileSync(resolve("packages/runtime/test/testdata/runtime-capture-documents-v1/examples.json"), "utf8"));
  return fixture.cases.find((row: { id: string }) => row.id === "spec-valid").raw + "\r\n";
}
function captureEntry(content = captureSpec()) { return { ...entry(), kind: "runtime_capture_spec", sha256: teamBytesDigest(content) }; }

test("invalid new capture registration cannot submit context or ACK", async t => {
  const content = captureSpec().replace('"dpr":1', '"dpr":1e0');
  const f = pipeline(t, { body: content, entry: captureEntry(content) });
  await assert.rejects(f.session.advance(runId, new AbortController().signal), /invalid document registry/);
  assert.ok(!f.calls.some(call => call.action === "project_context" || call.action === "handoff_ack"));
  assert.equal(f.casCount, 1, "the authenticated HANDOFF is durable before its document context is prepared");
  f.reopen(); await assert.rejects(f.session.advance(runId, new AbortController().signal), /invalid document registry/);
  assert.equal(f.casCount, 1, "recovery does not rewrite HANDOFF or skip initial-document validation");
  assert.ok(!f.calls.some(call => call.action === "project_context" || call.action === "handoff_ack"));
});

test("runtime capture registry validates additions and reports fresh historical raw or unavailable bytes", t => {
  const root = temp(t), physical = resolvePhysicalWorkspace(root); mkdirSync(join(root, "docs"));
  const content = captureSpec(), value = captureEntry(content), raw = doc([value]), path = join(root, value.path);
  assert.deepEqual(TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION, { schema: "team-runtime-capture-spec-registration/v1", kind: "runtime_capture_spec", spec_schema: "team-runtime-capture-spec/v1", max_spec_bytes: 16384 });
  for (const p of ["docs/\u0080.json", "docs/CON.json", ".team-hidden/spec.json", "docs/" + "\u6c49".repeat(170) + ".json"])
    assert.throws(() => parseTeamDocumentRegistry(doc([{ ...value, path: p }])));
  assert.throws(() => parseTeamDocumentRegistry(doc([value, { ...captureEntry(), path: "DOCS/SPEC.json", source: { ...value.source, operation_id: id(102) } }])), "original registry casefold duplicate rule is unchanged");
  writeFileSync(path, content);
  const loaded = readTeamDeclaredContextFiles(physical, raw, [], [], handoff())[0];
  assert.equal(loaded.body, content); assert.equal(loaded.digest, teamBytesDigest(content));
  for (const invalid of ["{}", content.replace('"dpr":1', '"dpr":1e0'), content.replace('"schema":', '"unknown":true,"schema":')]) {
    writeFileSync(path, invalid);
    assert.throws(() => readTeamDeclaredContextFiles(physical, doc([captureEntry(invalid)]), [], [], handoff()));
    const edited = readTeamDeclaredContextFiles(physical, raw, [], [loaded], raw)[0];
    assert.equal(edited.body, invalid); assert.equal(edited.digest, teamBytesDigest(invalid));
  }
  const exact = content + " ".repeat(16384 - Buffer.byteLength(content)); writeFileSync(path, exact);
  assert.equal(Buffer.byteLength(exact), 16384);
  assert.equal(readTeamDeclaredContextFiles(physical, doc([captureEntry(exact)]), [], [], handoff())[0].body, exact);
  for (const bytes of [Buffer.from(exact + " "), Buffer.from([0xff])]) {
    writeFileSync(path, bytes);
    assert.throws(() => readTeamDeclaredContextFiles(physical, doc([{ ...value, sha256: teamBytesDigest(bytes) }]), [], [], handoff()));
    assert.deepEqual(readTeamDeclaredContextFiles(physical, raw, [], [loaded], raw)[0], { path: value.path, scope: "project", state: "not_loaded", body: "", digest: "" });
  }
  rmSync(path); assert.equal(readTeamDeclaredContextFiles(physical, raw, [], [loaded], raw)[0].state, "not_loaded");
  const outside = join(root, "..", "capture-outside-" + id(41) + ".json");
  writeFileSync(outside, content); t.after(() => rmSync(outside, { force: true })); symlinkSync(outside, path);
  assert.throws(() => readTeamDeclaredContextFiles(physical, raw, [], [], raw), /outside the project/);
  const mixed = doc([entry(), { ...value, path: "docs/capture.json", source: { ...value.source, operation_id: id(102) } }]);
  assertTeamDocumentRegistryTransition(doc([entry()]), mixed);
  assert.throws(() => assertTeamDocumentRegistryTransition(doc([entry()]), raw));
});

test("visual registry kind has its own exact path/body contract; historical edits remain raw", t => {
  const root = temp(t), physical = resolvePhysicalWorkspace(root); mkdirSync(join(root, "docs"));
  const content = visualSpec(), value = visualEntry(content), raw = doc([value]), path = join(root, value.path);
  assert.deepEqual(TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION, { schema: "team-visual-comparison-spec-registration/v1", kind: "visual_comparison_spec", spec_schema: "team-visual-pixel-spec/v1", max_spec_bytes: 16384 });
  for (const p of ["docs/\u0080.json", "docs/CON.json", ".team-hidden/spec.json", "docs/" + "汉".repeat(170) + ".json"])
    assert.throws(() => parseTeamDocumentRegistry(doc([{ ...value, path: p }])));
  assert.equal(parseTeamDocumentRegistry(doc([{ ...entry(), path: "docs/\u0080.json" }]))!.entries.length, 1, "old path policy is unchanged");
  writeFileSync(path, content);
  const loaded = readTeamDeclaredContextFiles(physical, raw, [], [], handoff())[0];
  assert.equal(loaded.body, content); assert.equal(loaded.digest, teamBytesDigest(content));
  for (const invalid of ["{}", content.replace('"main"', '"main\\n"'), content.replace('"assets/main.png"', '"assets/\\u0080.png"'), content.replace('"schema":', '"schema":"team-visual-pixel-spec/v1","schema":')]) {
    writeFileSync(path, invalid);
    assert.throws(() => readTeamDeclaredContextFiles(physical, doc([visualEntry(invalid)]), [], [], handoff()));
    assert.equal(readTeamDeclaredContextFiles(physical, raw, [], [], raw)[0].body, invalid, "registered edits are facts for a later owned gap");
  }
  const exact = content.padEnd(16384, " "); writeFileSync(path, exact);
  assert.equal(readTeamDeclaredContextFiles(physical, doc([visualEntry(exact)]), [], [], handoff())[0].body, exact);
  writeFileSync(path, exact + " "); assert.throws(() => readTeamDeclaredContextFiles(physical, doc([visualEntry(exact + " ")]), [], [], handoff()), /byte budget/);
  const old = "legacy opaque body".padEnd(65536, " "); writeFileSync(path, old);
  assert.equal(readTeamDeclaredContextFiles(physical, doc([{ ...entry(), sha256: teamBytesDigest(old) }]), [], [], handoff())[0].body, old);
  rmSync(path); assert.equal(readTeamDeclaredContextFiles(physical, raw, [], [], raw)[0].state, "not_loaded");
  assert.throws(() => readTeamDeclaredContextFiles(physical, raw, [], [], handoff()));
  const mixed = doc([entry(), { ...visualEntry(), path: "docs/pixels.json", source: { ...value.source, operation_id: id(102) } }]);
  assertTeamDocumentRegistryTransition(doc([entry()]), mixed);
  assert.throws(() => assertTeamDocumentRegistryTransition(mixed, doc([entry()])));
  assert.throws(() => assertTeamDocumentRegistryTransition(doc([entry()]), doc([value])), "kind cannot replace an existing source");
});

for (const kind of ["visual", "runtime_capture"] as const) test(`real fixed write then ${kind} registration survives context/ACK loss without rewriting`, async t => {
  const content = kind === "visual" ? visualSpec() : captureSpec(), value = kind === "visual" ? visualEntry(content) : captureEntry(content);
  const f = pipeline(t, { body: content, entry: value, absent: true });
  const signal = new AbortController().signal, physical = f.store.registration.physical;
  const authority: TeamToolAuthority = { ownerScope: f.store.registration.accountScope, authGeneration: "writer", executionId: runId,
    workspaceEpoch: "epoch", grantId: id(3), grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000,
    frozen: false, allowedTools: ["write_file"], allowedEffects: ["write"], canonicalWriteRoots: [join(f.project, "docs")], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const gate = new TeamPreToolGate(() => authority, f.store, () => f.workspace.assertWriteOwnership()), reports: any[] = [];
  const handler = new TeamOwnedTools(f.project, () => authority, () => { throw Error("no model or arbitrary writer"); }, signal, process.execPath,
    process.env.TEAM_FIXED_WRITE_WORKER ?? "D:/team-scratch/team-windows-visual-pixels-20261003/visual-pixels-worker.exe", operation => gate.assertAuthorized(operation),
    { physical, proofDirectory: join(f.root, "fixed-write-proof"), assertReplyBudget() { throw Error("no image reply"); } });
  let executions = 0;
  const dispatcher = new TeamOwnedToolDispatcher({ grant: { run_id: runId, task_id: id(2), grant_id: id(3), grant_token: "synthetic-context-write-secret",
    client_instance_id: "client", model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: "7".repeat(64) }, gate, journal: f.store, assertOwnerScope() {},
    toolAliases: { team_write_file: "write_file" }, operation: (call, key) => handler.operation(call, key), execute: call => { executions++; return handler.execute(call); },
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
      const payload = JSON.parse(Buffer.from(request.body!).toString()); assert.ok(["operation_admit", "operation_result"].includes(request.action));
      if (request.action === "operation_result") reports.push(payload);
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(request.action === "operation_admit" ? { data: { operation_key: payload.operation_key, operation_id: id(101), state: "admitted" } } : {}) })) };
    } } });
  const call = { threadId: "writer-thread", turnId: "writer-turn", callId: "spec-write", tool: "team_write_file", args: { path: value.path, content } };
  try {
    await dispatcher.execute(call); assert.equal(executions, 1); assert.equal(readFileSync(f.specPath, "utf8"), content);
    assert.equal(reports.length, 1); assert.equal(reports[0].state, "completed");
    assert.deepEqual(reports[0].result.artifacts, [{ path: value.path, digest: teamBytesDigest(content), state: "completed" }]);
    f.setEntry({ ...value, source: { ...value.source, run_id: runId, operation_result_digest: teamBytesDigest(canonicalJSON(reports[0].result)) } });
    f.losePost(); await assert.rejects(f.session.advance(runId, signal), /lost-context-response/);
    const pending = f.store.pendingContexts().find(row => row.idempotencyKey === "handoff:" + commitId)!; assert.ok(pending);
    assert.equal((validateTeamContext(pending.rawBody).envelope.file_context as any[])[0].body, content);
    rmSync(f.specPath); f.reopen(); f.loseAck(); await assert.rejects(f.session.advance(runId, signal), /lost-handoff-ack/);
    const accepted = f.store.acceptedContext("handoff:" + commitId)!; assert.equal(accepted.rawBody, pending.rawBody);
    f.reopen(); await f.session.advance(runId, signal);
    assert.equal(f.casCount, 1); assert.equal(executions, 1); assert.equal(reports.length, 1); assert.equal(f.store.pendingOutbox().length, 0);
    const contexts = f.calls.filter(c => c.action === "project_context"); assert.equal(contexts.length, 2);
    assert.deepEqual(contexts[0].body, contexts[1].body, "lost response retries original frozen context, not a new read");
    const acks = f.calls.filter(c => c.action === "handoff_ack"); assert.equal(acks.length, 2); assert.deepEqual(acks[0].body, acks[1].body);
    writeFileSync(f.specPath, "user changed this specification");
    const next = preparePublicTeamContext({ binding: f.binding, store: f.store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw: f.workspace.file.read()!, historyRaw: "[]", idempotencyKey: "next-after-registered-write" });
    const current = (validateTeamContext(Buffer.from(next.body!).toString()).envelope.file_context as any[])[0];
    assert.equal(current.body, "user changed this specification"); assert.equal(current.digest, teamBytesDigest(current.body));
    assert.ok(!f.calls.some(c => c.action === "operation_begin" || c.action === "run_start"));
  } finally { await handler.stopNativeFileBrokers(); }
});
