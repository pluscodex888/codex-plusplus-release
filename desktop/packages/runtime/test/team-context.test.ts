import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { TeamContextError, canonicalJSON, parseTeamJSON, teamBytesDigest, teamHandoffDigest,
  teamJSONDigest, validateTeamContext, validateTeamHandoff } from "../src/team/team-context-protocol";
import { ReadOnlyTeamHandoffFile, TeamContextStore, type TeamContextReceipt, type TeamHandoffFilePort } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, teamContextPaths, TeamWorkspaceLocks, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPreToolGate, type TeamToolAuthority, type TeamToolOperation } from "../src/team/team-pre-tool-gate";
import { buildTeamSteer, buildTeamTurnStart, classifyTeamTurnTerminal, WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "../src/team/codex-team-agent-adapter";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

const account = teamBytesDigest("account-1"), otherAccount = teamBytesDigest("account-2");
function handoff(revision = 1, lastCommit = "commit-1", parent = "", extra: Record<string, unknown> = {}) {
  const payload = { schema_version: 1, project_key: "project-key", state_epoch: "state-1", revision,
    last_commit_id: lastCommit, parent_digest: parent, tasks: [], ...extra };
  return JSON.stringify({ ...payload, payload_digest: teamHandoffDigest(JSON.stringify(payload)) });
}
function envelope(overrides: Record<string, unknown> = {}) {
  const content = handoff(), identity = validateTeamHandoff(content);
  return { protocol_version: 1, client_instance_id: "client-1", workspace_id: "workspace-1", workspace_epoch: "workspace-epoch-1",
    project_id: "project-1", project_key: "project-key", team_id: "1", session_id: "session-1", branch_id: "branch-1",
    client_turn_id: "turn-1", idempotency_key: "context-1", base_context_receipt_id: "", base_digest: "",
    history: { mode: "full", base_snapshot_id: "", items: [] }, constraints: [], file_context: [],
    handoff: { epoch: identity.epoch, revision: identity.revision, content, payload_digest: identity.payloadDigest, file_digest: identity.fileDigest },
    workspace_manifest: {}, tools_capabilities: {}, capabilities_digest: teamJSONDigest("{}"), current_goal: "implement", ...overrides };
}

function objectives(overrides: Record<string, unknown> = {}) {
  const unsigned = { schema_version: 1, revision: 2, long_term: "保留用户长期目标\n<全文>", mid_term: "中期集成", short_term: "本轮交付",
    document_refs: ["goals.md"], business_design_refs: ["business.md"], technical_design_refs: ["technical.md"], ...overrides };
  return { ...unsigned, digest: teamBytesDigest(canonicalJSON(unsigned)) };
}

function disk(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? "");
  assert.ok(/^D:\\team-scratch\\/i.test(temp), "tests require an explicit D:\\team-scratch TEMP");
  const root = mkdtempSync(join(temp, "team-context-test-"));
  const workspace = join(root, "workspace"); mkdirSync(workspace);
  const databases: TeamSqliteDatabase[] = [];
  function open(path = join(root, "sync.sqlite")) {
    const db = new DatabaseSync(path) as unknown as TeamSqliteDatabase; databases.push(db); return db;
  }
  const registration = { accountScope: account, workspaceId: "workspace-1", workspaceEpoch: "workspace-epoch-1",
    projectKey: "project-key", physical: resolvePhysicalWorkspace(workspace) };
  t.after(() => {
    for (const db of databases) try { db.close(); } catch { /* already closed for restart checks */ }
    const exact = resolve(root); assert.ok(exact.startsWith(temp + "\\"));
    rmSync(exact, { recursive: true, force: true });
  });
  return { root, workspace, registration, open };
}

class TestCAS implements TeamHandoffFilePort {
  readonly externalWriterCASVerified = true;
  proof: "durably_applied" | "not_started" | "unknown" = "not_started";
  crashAfterWrite = false;
  constructor(public raw: string | null) {}
  read() { return this.raw; }
  compareAndReplace(input: { expectedRaw: string; candidateRaw: string }) {
    if (this.raw !== input.expectedRaw) return "conflict" as const;
    this.raw = input.candidateRaw; this.proof = "durably_applied";
    if (this.crashAfterWrite) throw new Error("injected crash after durable file replacement");
    return "applied" as const;
  }
  inspectCommit() { return this.proof; }
}

test("RFC8785 digest uses ECMAScript numbers and UTF-16 key order while preserving source JSON", () => {
  const source = '{"z":-0,"a":[333333333.33333329,1E30,4.50,2e-3,1e-27],"😀":1,"\uE000":2}';
  assert.equal(canonicalJSON(parseTeamJSON(source)), '{"a":[333333333.3333333,1e+30,4.5,0.002,1e-27],"z":0,"😀":1,"\uE000":2}');
  assert.equal(teamJSONDigest(' { "b" : 2, "a" : 1 } '), teamJSONDigest('{"a":1,"b":2}'));
  for (const raw of ['{"a":1,"a":2}', '{"a":{"b":1,"\\u0062":2}}', '{"bad":"\\ud800"}', '[1e400]', '{"x":01}', '[1,]', '{}{}']) {
    assert.throws(() => parseTeamJSON(raw), TeamContextError);
  }
});

test("legacy queued context history migrates to its exact first turn snapshot without sampling later side messages", t => {
  const f = disk(t), store = new TeamContextStore(f.open(), f.registration, new TestCAS(handoff()));
  const value = envelope({ client_turn_id: "legacy-turn", history: { mode: "full", base_snapshot_id: "", items: [{ type: "message", role: "user", content: "Original accepted-era history" }] } });
  const raw = JSON.stringify(value); store.queueContext(raw, "submit");
  const frozen = store.freezePublicTurnHistory("legacy-turn", "session-1", undefined, () => { assert.fail("must not enrich an already queued legacy context"); });
  assert.equal(frozen.legacyContext, true); assert.equal(frozen.historyRaw, JSON.stringify(value.history.items));
  assert.equal(frozen.side.watermark, 0); assert.deepEqual(frozen.side.entries, []);
});

test("handoff payload excludes only its own digest and raw digest detects whitespace/manual changes", () => {
  const original = handoff();
  const spaced = JSON.stringify(JSON.parse(original), null, 2);
  assert.equal(teamHandoffDigest(original), teamHandoffDigest(spaced));
  assert.notEqual(teamBytesDigest(original), teamBytesDigest(spaced));
  assert.throws(() => validateTeamHandoff(original.replace('"revision":1', '"revision":2')));
  const nested = handoff(1, "commit-1", "", { nested: { payload_digest: "retained" } });
  assert.notEqual(teamHandoffDigest(original), teamHandoffDigest(nested));
});

test("decomposition baseline keeps a stable identity and rejects malformed candidates", () => {
  const baseline = { state: "candidate", blueprint_id: "blueprint-1", revision: 1,
    digest: "a".repeat(64), scope_digest: "scope-1" };
  const accepted = handoff(1, "commit-1", "", { decomposition_baseline: baseline });
  assert.doesNotThrow(() => validateTeamHandoff(accepted));
  for (const bad of [
    { ...baseline, blueprint_id: "" },
    { ...baseline, revision: 0 },
    { ...baseline, digest: "bad" },
  ]) {
    const content = handoff(1, "commit-1", "", { decomposition_baseline: bad });
    assert.throws(() => validateTeamHandoff(content), TeamContextError);
  }
});

test("context envelope retains raw history and binds handoff identity, capabilities and adoption", () => {
  const rawHistory = '[ { "type": "message", "role": "user", "content": "hello" } ]';
  const raw = JSON.stringify(envelope()).replace('"items":[]', '"items":' + rawHistory);
  const parsed = validateTeamContext(raw);
  assert.equal(parsed.rawBody, raw); assert.equal(parsed.originalHistoryJson, rawHistory);
  assert.doesNotThrow(() => validateTeamContext(JSON.stringify(envelope({ project_id: "" })), "adopt"));
  assert.throws(() => validateTeamContext(JSON.stringify(envelope({ project_id: "" }))));
  assert.throws(() => validateTeamContext(JSON.stringify(envelope({ owner_id: "forged" }))));
  assert.throws(() => validateTeamContext(JSON.stringify(envelope({ team_id: 1 }))));
  assert.throws(() => validateTeamContext(JSON.stringify(envelope({ capabilities_digest: "f".repeat(64) }))));
  const changed = envelope(); changed.handoff.epoch = "other-epoch";
  assert.throws(() => validateTeamContext(JSON.stringify(changed)));
});

test("objective protocol accepts complete versioned intent and Go omitted-empty digest without rewriting bytes", () => {
  const complete = objectives(), raw = JSON.stringify(envelope({ objectives: complete }));
  const parsed = validateTeamContext(raw);
  assert.equal(parsed.rawBody, raw); assert.deepEqual(parsed.envelope.objectives, complete);
  const withoutRefs = objectives();
  const { document_refs: _a, business_design_refs: _b, technical_design_refs: _c, digest: _d, ...unsigned } = withoutRefs;
  const omitted = { ...unsigned, digest: teamBytesDigest(canonicalJSON(unsigned)) };
  assert.doesNotThrow(() => validateTeamContext(JSON.stringify(envelope({ objectives: { ...omitted, document_refs: [], business_design_refs: null } }))));
  for (const legacy of [undefined, null, {}, { schema_version: 0, revision: 0, document_refs: [] }])
    assert.doesNotThrow(() => validateTeamContext(JSON.stringify(envelope({ objectives: legacy }))));
  for (const change of [{ revision: 0 }, { long_term: "" }, { schema_version: 2 }, { business_design_refs: ["../business.md"] },
    { technical_design_refs: ["bad\n"] }, { unknown: "unversioned" }, { document_refs: "goals.md" }]) {
    assert.throws(() => validateTeamContext(JSON.stringify(envelope({ objectives: objectives(change) }))), TeamContextError);
  }
  assert.throws(() => validateTeamContext(JSON.stringify(envelope({ objectives: { ...complete, short_term: "mutated without digest" } }))), TeamContextError);
});

test("public context takes complete objectives from the verified local handoff and freezes retry bytes", t => {
  const f = disk(t), goal = objectives(), raw = handoff(1, "commit-1", "", { objectives: goal });
  const store = new TeamContextStore(f.open(), f.registration, new TestCAS(raw));
  const binding: PublicTeamBinding = { requestId: "request", threadId: "thread", model: "team:1", clientTurnId: "turn", nativeTurnId: "native-turn",
    input: [{ type: "text", text: "unrelated latest side remark must not replace the project objectives" }],
    ownerScope: { accountScope: account, generation: 1, owner: { authority: "https://example.com", answerUserId: "user", relayUserId: "1" } },
    physical: f.registration.physical, rolloutPath: "unused" };
  const prepare = (handoffRaw: string, idempotencyKey = "objectives-context") => preparePublicTeamContext({ binding, store, clientInstanceId: "client-1",
    toolsCapabilities: {}, handoffRaw, historyRaw: "[]", idempotencyKey });
  const first = prepare(raw), body = Buffer.from(first.body!).toString();
  assert.equal(first.action, "project_adopt");
  assert.deepEqual(validateTeamContext(body, "adopt").envelope.objectives, goal);
  assert.equal((JSON.parse(body).handoff as { content: string }).content, raw);
  assert.deepEqual(prepare(raw).body, first.body);
  const changed = handoff(1, "commit-1", "", { objectives: objectives({ short_term: "new goal" }) });
  assert.throws(() => prepare(changed), (error: unknown) => error instanceof TeamContextError && error.code === "team_idempotency_conflict");
  const invalid = handoff(1, "commit-1", "", { objectives: { ...goal, digest: "a".repeat(64) } });
  assert.throws(() => prepare(invalid, "invalid-objective"), TeamContextError);
  const legacy = prepare(handoff(), "legacy-objective");
  assert.equal(JSON.parse(Buffer.from(legacy.body!).toString()).objectives, undefined);
});

test("history/envelope budgets and delta baseline failures do not truncate input", () => {
  const huge = JSON.stringify(envelope({ history: { mode: "full", base_snapshot_id: "", items: ["x".repeat(2 * 1024 * 1024)] } }));
  assert.throws(() => validateTeamContext(huge), (e: unknown) => e instanceof TeamContextError && e.code === "team_history_too_large");
  assert.throws(() => validateTeamContext(" ".repeat(4 * 1024 * 1024 + 1)), (e: unknown) => e instanceof TeamContextError && e.status === 413);
  assert.throws(() => validateTeamContext(JSON.stringify(envelope({ history: { mode: "none", base_snapshot_id: "", items: [] } }))),
    (e: unknown) => e instanceof TeamContextError && e.code === "team_context_need_full");
});

test("workspace paths are explicit account partitions and aliases share a durable physical lock", (t) => {
  const d = disk(t), alias = join(d.root, "alias"); symlinkSync(d.workspace, alias, "junction");
  const aliased = resolvePhysicalWorkspace(alias);
  assert.equal(aliased.physicalId, d.registration.physical.physicalId);
  const paths = teamContextPaths(d.root, account, "workspace-1");
  assert.equal(paths.databasePath, join(d.root, "AiOpenTool", "team-context", account, "workspaces", "workspace-1", "sync.sqlite"));
  assert.throws(() => teamContextPaths(d.root, account, "../escape"));
  const firstDb = d.open(join(d.root, "locks.sqlite")), secondDb = d.open(join(d.root, "locks.sqlite"));
  const first = new TeamWorkspaceLocks(firstDb), second = new TeamWorkspaceLocks(secondDb);
  const token = first.acquire(d.registration.physical, account, "execution-1");
  assert.equal(second.occupied(aliased), true);
  assert.throws(() => second.acquire(aliased, otherAccount, "execution-2"), /reconciliation/);
  assert.throws(() => second.acquire(aliased, account, "execution-1"), /reconciliation/);
  assert.throws(() => first.release(aliased, token, false), /unresolved/);
  first.freeze(aliased, token); assert.throws(() => first.assertHeld(aliased, token));
  firstDb.close();
  const recovered = new TeamWorkspaceLocks(d.open(join(d.root, "locks.sqlite")));
  assert.throws(() => recovered.acquire(aliased, account, "execution-1"), /reconciliation/);
  recovered.release(aliased, token, true);
  assert.doesNotThrow(() => second.acquire(aliased, otherAccount, "execution-2"));
});

test("workspace journal refuses another account or another physical root", (t) => {
  const d = disk(t), file = new TestCAS(handoff()), db = d.open();
  new TeamContextStore(db, d.registration, file);
  assert.throws(() => new TeamContextStore(d.open(), { ...d.registration, accountScope: otherAccount }, file), /another identity/);
  const otherPath = join(d.root, "other"); mkdirSync(otherPath);
  assert.throws(() => new TeamContextStore(d.open(), { ...d.registration, physical: resolvePhysicalWorkspace(otherPath) }, file), /another identity/);
});

test("handoff durable intent precedes CAS and committed outbox survives reopen and ACK loss", (t) => {
  const d = disk(t), base = handoff(), candidate = handoff(2, "commit-2", teamHandoffDigest(base));
  const file = new TestCAS(base), store = new TeamContextStore(d.open(), d.registration, file);
  store.prepareHandoff("commit-2", base, candidate);
  assert.equal(store.handoffIntent("commit-2")?.state, "prepared");
  assert.equal(store.applyHandoff("commit-2", () => {}), "committed");
  assert.equal(file.raw, candidate); assert.equal(store.pendingOutbox().length, 1);
  store.close();
  const recovered = new TeamContextStore(d.open(), d.registration, file);
  assert.equal(recovered.recoverHandoff("commit-2"), "committed");
  assert.equal(recovered.pendingOutbox().length, 1);
  recovered.acknowledgeOutbox("commit-2");
  assert.equal(recovered.pendingOutbox().length, 0);
  assert.throws(() => recovered.prepareHandoff("commit-2", base, handoff(2, "commit-2", teamHandoffDigest(base), { tasks: ["different"] })), /reused/);
});

test("handoff crash after replacement recovers only with exact bytes, commit ID and durable platform evidence", (t) => {
  const d = disk(t), base = handoff(), candidate = handoff(2, "commit-2", teamHandoffDigest(base));
  const file = new TestCAS(base); file.crashAfterWrite = true;
  const store = new TeamContextStore(d.open(), d.registration, file);
  store.prepareHandoff("commit-2", base, candidate);
  assert.throws(() => store.applyHandoff("commit-2", () => {}), /injected crash/);
  store.close();
  const recovered = new TeamContextStore(d.open(), d.registration, file);
  assert.equal(recovered.recoverHandoff("commit-2"), "committed");
  assert.equal(recovered.pendingOutbox().length, 1);
});

test("external edits after an interrupted commit stay unknown, preserve bytes, and never emit ACK", (t) => {
  const d = disk(t), base = handoff(), candidate = handoff(2, "commit-2", teamHandoffDigest(base));
  const file = new TestCAS(base); file.crashAfterWrite = true;
  const store = new TeamContextStore(d.open(), d.registration, file);
  store.prepareHandoff("commit-2", base, candidate);
  assert.throws(() => store.applyHandoff("commit-2", () => {}));
  const external = candidate + "\n"; file.raw = external;
  assert.equal(store.recoverHandoff("commit-2"), "unknown");
  assert.equal(store.applyHandoff("commit-2", () => {}), "unknown");
  assert.equal(file.raw, external); assert.equal(store.pendingOutbox().length, 0);
});

test("pre-write edits conflict and unverified production CAS never changes HANDOFF", (t) => {
  const d = disk(t), base = handoff(), candidate = handoff(2, "commit-2", teamHandoffDigest(base));
  const file = new TestCAS(base + "\n"), store = new TeamContextStore(d.open(), d.registration, file);
  store.prepareHandoff("commit-2", base, candidate);
  assert.equal(store.applyHandoff("commit-2", () => {}), "conflict");
  const path = join(d.workspace, "HANDOFF.json"); writeFileSync(path, base);
  const readonly = new ReadOnlyTeamHandoffFile(path);
  const isolated = new TeamContextStore(d.open(join(d.root, "readonly.sqlite")), d.registration, readonly);
  isolated.prepareHandoff("commit-2", base, candidate);
  assert.throws(() => isolated.applyHandoff("commit-2", () => {}), /CAS/);
  assert.equal(readonly.read(), base);
});

test("context original bytes persist; concurrent receipt CAS fails 409 without replacing accepted state", (t) => {
  const d = disk(t), store = new TeamContextStore(d.open(), d.registration, new TestCAS(handoff()));
  const first = JSON.stringify(envelope()), second = JSON.stringify(envelope({ idempotency_key: "context-2", client_turn_id: "turn-2" }));
  store.queueContext(first); store.queueContext(second);
  store.close();
  const recovered = new TeamContextStore(d.open(), d.registration, new TestCAS(handoff()));
  assert.equal(recovered.pendingContexts()[0].rawBody, first);
  const receipt: TeamContextReceipt = { project_id: "project-1", context_receipt_id: "receipt-1", snapshot_id: "receipt-1",
    context_revision: 1, digest: "a".repeat(64), workspace_epoch: "workspace-epoch-1", history_bytes: 2 };
  recovered.acceptContextReceipt("context-1", receipt);
  assert.throws(() => recovered.acceptContextReceipt("context-2", { ...receipt, context_receipt_id: "receipt-2", snapshot_id: "receipt-2" }),
    (e: unknown) => e instanceof TeamContextError && e.status === 409);
  assert.doesNotThrow(() => recovered.acceptContextReceipt("context-1", receipt));
  assert.equal(recovered.pendingContexts().length, 1);
  assert.throws(() => recovered.queueContext(JSON.stringify(envelope({ current_goal: "changed" }))), /reused/);
});

function authority(root: string): TeamToolAuthority {
  return { ownerScope: account, authGeneration: "1", executionId: "execution-1", workspaceEpoch: "workspace-epoch-1",
    grantId: "grant-1", grantRevision: "1", assignmentRevision: "1", expiresAtMs: 2000, frozen: false,
    allowedTools: ["apply_patch", "write_stdin"], allowedEffects: ["write"], canonicalWriteRoots: [root],
    allowedProcessHandles: ["process-1"], executionBoundaryVerified: true, stdinBoundaryVerified: true };
}
function operation(root: string): TeamToolOperation {
  return { operationId: "operation-1", ownerScope: account, authGeneration: "1", executionId: "execution-1",
    workspaceEpoch: "workspace-epoch-1", grantId: "grant-1", grantRevision: "1", assignmentRevision: "1",
    tool: "apply_patch", effect: "write", canonicalPaths: [join(root, "file.txt")], args: { patch: "exact patch" } };
}

test("pre-tool gate persists pending, rejects replay, checks scope and never treats a thrown action as rollback", async (t) => {
  const d = disk(t), store = new TeamContextStore(d.open(), d.registration, new TestCAS(handoff()));
  const auth = authority(d.workspace), op = operation(d.workspace);
  let calls = 0; const gate = new TeamPreToolGate(() => auth, store, () => {}, () => 1000);
  assert.deepEqual(await gate.run(op, async () => { calls++; return { exitCode: 0 }; }, (result) => result), { exitCode: 0 });
  await assert.rejects(() => gate.run(op, async () => { calls++; }, () => ({})), /reconciled/);
  assert.equal(calls, 1);
  await assert.rejects(() => gate.run({ ...op, operationId: "operation-2" }, async () => { throw new Error("side effect unknown"); }, () => ({})), /unknown/);
  await assert.rejects(() => gate.run({ ...op, operationId: "operation-2" }, async () => { calls++; }, () => ({})), /reconciled/);
  await assert.rejects(() => gate.run({ ...op, operationId: "operation-3", ownerScope: otherAccount }, async () => { calls++; }, () => ({})), /identity/);
});

test("pre-tool gate enforces frozen/expired/changed grant, physical paths and continued stdin separately", async (t) => {
  const d = disk(t), store = new TeamContextStore(d.open(), d.registration, new TestCAS(handoff()));
  let auth = authority(d.workspace); const op = operation(d.workspace);
  const gate = new TeamPreToolGate(() => auth, store, () => {}, () => 1000);
  for (const change of [{ frozen: true }, { expiresAtMs: 999 }, { grantRevision: "2" }, { executionBoundaryVerified: false }]) {
    auth = { ...authority(d.workspace), ...change };
    await assert.rejects(() => gate.run(op, async () => assert.fail("must not execute"), () => ({})));
  }
  auth = authority(d.workspace);
  await assert.rejects(() => gate.run({ ...op, canonicalPaths: [join(d.root, "escape")] }, async () => assert.fail(), () => ({})), /path/);
  await assert.rejects(() => gate.run({ ...op, tool: "write_stdin", processHandle: "old-process" }, async () => assert.fail(), () => ({})), /process/);
  store.freezeAuth("1", "logout");
  assert.equal(store.pendingOutbox()[0].kind, "auth_revoked");
  await assert.rejects(() => gate.run(op, async () => assert.fail(), () => ({})), /unavailable/);
});

test("7940 team adapter uses actual effort schema and does not mutate old mobile/native policy", () => {
  const turn = { threadId: "thread-1", model: "glm-5.3", effort: "provider-new-level", cwd: "D:\\project",
    input: [{ type: "text", text: "task" }], approvalPolicy: "never", sandboxPolicy: { type: "readOnly" } };
  const built = buildTeamTurnStart(WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, turn);
  assert.equal(built.effort, "provider-new-level"); assert.equal("reasoning_effort" in built, false);
  assert.equal("multiAgentMode" in built, false);
  assert.throws(() => buildTeamTurnStart("unknown-fingerprint", turn), /not been verified/);
  assert.throws(() => buildTeamTurnStart(WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, { ...turn, permissions: "read-only" }), /exactly one/);
  assert.deepEqual(buildTeamSteer("thread-1", "turn-1", []), { threadId: "thread-1", expectedTurnId: "turn-1", input: [] });
  assert.equal(classifyTeamTurnTerminal("interrupted"), "interrupted"); assert.equal(classifyTeamTurnTerminal("unexpected"), "unknown");
});
