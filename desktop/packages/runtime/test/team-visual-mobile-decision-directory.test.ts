import assert from "node:assert/strict";
import test from "node:test";
import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import { parse } from "protobufjs";
import { TeamVisualMobileDecisionDirectoryIPC, validateTeamVisualMobileDecisionDirectoryParams,
  validateTeamVisualMobileDecisionDirectoryResult, type TeamVisualMobileDecisionDirectoryParams } from "../src/team/team-visual-mobile-decision-directory";
import { TEAM_VISUAL_MOBILE_DECISION_METHODS } from "../src/team/team-visual-mobile-decision-ipc";
import { encodeTeamControl, validateTeamControl, type TeamControlRequest } from "../src/team/team-control-protocol";
const id = (n: number) => n.toString(16).padStart(32, "0");
const params = (): TeamVisualMobileDecisionDirectoryParams => ({ expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(),
  threadId: "thread-1", projectId: id(100), afterDecisionId: "" });
const summary = (n: number) => ({ decision_id: id(n), scope_id: id(99), candidate_id: id(98), recorded_version: n,
  decision: "approve" as const, created_at_ms: 1728000000000 });
const page = (p = params(), count = 1) => ({ schema: "team-visual-decision-directory/v1" as const, projectId: p.projectId,
  decisions: Array.from({ length: count }, (_, i) => summary(40 - i)), nextDecisionId: count === 20 ? id(21) : "" });
const wire = (v: ReturnType<typeof page>) => JSON.stringify({ success: true, data: {
  schema: v.schema, project_id: v.projectId, decisions: v.decisions, next_decision_id: v.nextDecisionId,
} });
function fixture(p = params()) {
  let current = true, route = true, status = 200, raw = wire(page(p)), contexts = 0;
  const requests: TeamControlRequest[] = [], abort = new AbortController();
  const hooks: { context?: () => Promise<void>; capabilities?: () => Promise<void>; response?: () => Promise<void> } = {};
  const guard = { identity: {}, assertCurrent() { if (!route) throw Error("route_changed"); }, assertCallCurrent() { abort.signal.throwIfAborted(); } };
  const ipc = new TeamVisualMobileDecisionDirectoryIPC({ context: async project => {
    contexts++; assert.equal(project, p.projectId); await hooks.context?.();
    return { signal: abort.signal, assertCurrent() { if (!current) throw Error("owner_changed"); }, transport: {
      teamContextCapabilities: async () => { await hooks.capabilities?.(); return ["team-context/v1"]; },
      teamControl: async request => { requests.push(request); await hooks.response?.(); return { status, body: Buffer.from(raw) }; },
    } };
  } });
  return { p, ipc, guard, requests, hooks, abort, contexts: () => contexts,
    staleOwner: () => { current = false; }, staleRoute: () => { route = false; }, response: (body: string, code = 200) => { raw = body; status = code; } };
}
test("directory is an independent readonly fixed eleven-field control action", () => {
  const type = parse('syntax="proto3";message Control{uint32 version=1;string action=2;string project=3;string run=4;string candidate=5;bytes body=6;uint64 after=7;string task=8;string artifact=9;string bridge=10;string receipt=11;}').root.lookupType("Control");
  for (const candidateId of [undefined, "", id(21)]) {
    const request = { action: "visual_decision_directory" as const, projectId: id(100), candidateId };
    const d = type.toObject(type.decode(encodeTeamControl(request)), { defaults: true, longs: String });
    assert.equal(d.version, 1); assert.equal(d.project, id(100)); assert.equal(d.candidate, candidateId ?? ""); assert.equal(d.action, request.action);
    assert.equal(d.after, "0"); assert.equal(d.body.length, 0);
    for (const key of ["run", "task", "artifact", "bridge", "receipt"]) assert.equal(d[key], "");
    for (const field of ["runId", "taskId", "artifactId", "bridgeId", "contextReceiptId"]) assert.throws(() => validateTeamControl({ ...request, [field]: id(1) }));
    for (const body of [Buffer.from("{}"), Buffer.from(" ")]) assert.throws(() => validateTeamControl({ ...request, body }));
    assert.throws(() => validateTeamControl({ ...request, afterSequence: "1" }));
    assert.throws(() => validateTeamControl({ ...request, projectId: undefined }));
  }
  for (const candidateId of ["opaque:key", id(1) + "\n", "../directory", "a&other=1", "A".repeat(32)])
    assert.throws(() => validateTeamControl({ action: "visual_decision_directory", projectId: id(1), candidateId }));
  assert.equal(TEAM_VISUAL_MOBILE_DECISION_METHODS.length, 7);
  assert.equal((TEAM_VISUAL_MOBILE_DECISION_METHODS as readonly string[]).includes("team.visual_mobile.decision_directory"), false);
});
test("directory reads first and next pages without any signer, journal or display lease", async () => {
  const f = fixture(); f.response(wire(page(f.p, 20)));
  const first = await f.ipc.call(f.p, f.guard); assert.deepEqual(first, page(f.p, 20));
  const next = { ...f.p, afterDecisionId: first.nextDecisionId };
  f.response(wire({ ...page(next), decisions: [summary(20)], nextDecisionId: "" }));
  assert.equal((await f.ipc.call(next, f.guard)).decisions[0].decision_id, id(20));
  assert.deepEqual(f.requests, ["", id(21)].map(candidateId => ({ action: "visual_decision_directory", projectId: f.p.projectId, candidateId, body: undefined })));
  f.response(wire({ ...page(f.p), decisions: [], nextDecisionId: "" })); assert.deepEqual((await f.ipc.call(f.p, f.guard)).decisions, []);
});
test("directory snapshots input before context await and rejects unknown paths/getters/symbols", async () => {
  const f = fixture(); let release!: () => void, entered!: () => void;
  const seen = new Promise<void>(r => entered = r), hold = new Promise<void>(r => release = r);
  f.hooks.context = async () => { entered(); await hold; };
  const pending = f.ipc.call(f.p, f.guard); await seen; f.p.afterDecisionId = id(7); release(); await pending;
  assert.equal(f.requests[0].candidateId, ""); let invoked = false;
  for (const v of [{ ...params(), url: "https://example.test" }, { ...params(), raw: "{}" }, { ...params(), [Symbol("hidden")]: true },
    Object.defineProperty(params(), "projectId", { get() { invoked = true; return id(1); } })])
    assert.throws(() => validateTeamVisualMobileDecisionDirectoryParams(v));
  assert.equal(invoked, false);
});
test("directory rejects owner/route/cancellation changes at every asynchronous boundary", async t => {
  for (const stage of ["context", "capabilities", "response"] as const) for (const fence of ["owner", "route", "abort"] as const)
    await t.test(stage + ":" + fence, async () => {
      const f = fixture(); f.hooks[stage] = async () => { if (fence === "owner") f.staleOwner(); else if (fence === "route") f.staleRoute(); else f.abort.abort(); };
      await assert.rejects(f.ipc.call(f.p, f.guard)); assert.equal(f.requests.length, stage === "response" ? 1 : 0);
    });
});
test("directory validates exact summary shape, project, keyset order and bounded page", async t => {
  const p = params(), original = page(p, 20);
  const mutations: Array<(v: any) => void> = [v => v.projectId = id(1), v => v.permission = true, v => v.decisions[0].raw = "secret",
    v => v.decisions[0].recorded_version = 0, v => v.decisions[0].created_at_ms = null, v => v.decisions[0].decision = "approved",
    v => v.decisions[1] = { ...v.decisions[0] }, v => v.decisions.reverse(), v => v.decisions[1].created_at_ms++,
    v => v.decisions.push(summary(1)), v => v.nextDecisionId = id(1), v => v.decisions.pop(), v => v.decisions = null];
  for (const [i, mutate] of mutations.entries()) await t.test(String(i), () => {
    const v = structuredClone(original); mutate(v); assert.throws(() => validateTeamVisualMobileDecisionDirectoryResult(v, p));
  });
  assert.throws(() => validateTeamVisualMobileDecisionDirectoryResult(original, { ...p, afterDecisionId: original.decisions[0].decision_id }));
});
test("directory raw parser rejects duplicate/null/unsafe numbers and retains HTTP failures", async t => {
  const f = fixture(), raw = wire(page(f.p));
  const bad = [raw.replace('"recorded_version":40', '"recorded_version":1.0000000000000001'),
    raw.replace('"recorded_version":40', '"recorded_version":9007199254740993'), raw.replace('"recorded_version":40', '"recorded_version":null'),
    raw.replace('"success":true', '"success":true,"success":true'), raw.replace('"success":true', '"success":false'),
    "\ufeff" + raw, " ".repeat(65537), '{"success":true,"data":null}'];
  for (const [i, body] of bad.entries()) await t.test(String(i), async () => { f.response(body); await assert.rejects(f.ipc.call(f.p, f.guard)); });
  for (const status of [400, 401, 404, 503]) {
    f.response('{"success":false,"error":{"code":"team_project_not_found"}}', status);
    await assert.rejects(f.ipc.call(f.p, f.guard), (e: any) => e.status === status && Buffer.from(e.body).toString().includes("team_project_not_found"));
  }
});
test("directory actual main factory uses account transport without registry, live run or private key", async () => {
  const ts = await import("typescript"), { runInNewContext } = await import("node:vm");
  const raw = readFileSync("packages/runtime/src/main.ts", "utf8"), ast = ts.createSourceFile("main.ts", raw, ts.ScriptTarget.Latest, true);
  const node = ast.statements.find(n => ts.isFunctionDeclaration(n) && n.name?.text === "currentTeamVisualMobileDecisionDirectoryIPC"); assert.ok(node);
  const p = params(), owner = { accountScope: "a".repeat(64) }; let current = true, calls = 0, owners = 0;
  const client = { teamAccountScope: async () => { owners++; return owner; }, isTeamAccountScopeCurrent: () => current,
    teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: TeamControlRequest) => {
      calls++; assert.equal(request.action, "visual_decision_directory"); assert.equal(request.projectId, p.projectId);
      return { status: 200, body: Buffer.from(wire(page(p))) };
    } };
  const context = { TeamVisualMobileDecisionDirectoryIPC, teamVisualMobileDecisionDirectoryIPC: undefined, AbortController,
    TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED: true, TEAM_CONTEXT_TRANSPORT_ENABLED: true,
    currentAiOpenToolBridgeClient: () => client, currentTeamBridgeClient: () => client, currentOfficialClientRuntimeFingerprintSelection: () => ({ mode: "exact", rule: { id: "chatgpt-26.911.7940" } }),
    WINDOWS_TEAM_SCHEMA_FINGERPRINT: { fingerprintId: "chatgpt-26.911.7940" }, getActiveAgentProvider: () => "relay",
    getAgentProviderConfigForBridge: () => ({}), isAiOpenToolBenefitRelayConfig: () => true,
    currentPublicTeamRuntime: () => { throw Error("must not initialize registry"); },
    validateMobileControlIdentityPrivateKeyFile: () => { throw Error("must not read signer"); } };
  const compiled = ts.transpileModule(node.getText(ast), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;
  const create = runInNewContext(compiled + "\ncurrentTeamVisualMobileDecisionDirectoryIPC", context) as () => TeamVisualMobileDecisionDirectoryIPC;
  const guard = { identity: {}, assertCurrent() {}, assertCallCurrent() {} };
  assert.equal((await create().call(p, guard)).projectId, p.projectId); assert.equal(calls, 1); assert.equal(owners, 1);
  current = false; await assert.rejects(create().call(p, guard), /owner_scope_stale/); assert.equal(calls, 1);
  context.TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_IPC_ENABLED = false;
  await assert.rejects(create().call(p, guard), /owner_changed/); assert.equal(owners, 2);
});
