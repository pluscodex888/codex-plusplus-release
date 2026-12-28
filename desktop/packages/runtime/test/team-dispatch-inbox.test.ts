import assert from "node:assert/strict";
import { mkdtempSync, rmSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { TeamDispatchInboxStore, decodeDispatchPage, dispatchInboxAckId, dispatchInboxScopeDigest, parseDispatchJSON, type TeamDispatchInboxScope } from "../src/team/team-dispatch-inbox-store";
import { TeamDispatchInboxClient, TeamDispatchInboxResponseError } from "../src/team/team-dispatch-inbox-client";
import { TeamContextStore } from "../src/team/team-context-store";
import type { TeamDispatchRequest, TeamDispatchTransport } from "../src/team/team-dispatch-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";

const id = (letter: string) => letter.repeat(32), hash = (letter: string) => letter.repeat(64);
const scope: TeamDispatchInboxScope = { accountScope: hash("a"), authGeneration: "1", projectId: id("b"), projectKey: "project",
  physicalWorkspaceId: hash("c"), workspaceId: "workspace", workspaceEpoch: "workspace-epoch", clientInstanceId: "client",
  threadId: "thread", sessionId: "session", runId: id("d"), runVersion: "9007199254740993", workerEpoch: "9223372036854775807" };
const number = (value: string) => "n:" + value;
const wire = (value: unknown): string => JSON.stringify(value).replace(/"n:([0-9]+)"/g, "$1");
function record(dispatchId = id("e"), changes: Record<string, unknown> = {}) {
  return { ID: dispatchId, OwnerKey: hash("f"), UserID: number("1"), AnswerUserID: "answer", TeamID: number("1"), RunID: scope.runId, TaskID: id("a"), SessionID: scope.sessionId,
    DispatchKey: "key", WorkspaceEpoch: scope.workspaceEpoch, RunVersion: number(scope.runVersion), WorkerEpoch: number(scope.workerEpoch), TaskRevision: number("9007199254740994"),
    Revision: number("2"), State: "leased", RequestDigest: hash("1"), RequestJSON: wire({ protocol_version: number("1"), run_id: scope.runId, task_id: id("a"), client_instance_id: scope.clientInstanceId,
      session_id: scope.sessionId, workspace_epoch: scope.workspaceEpoch, run_version: number(scope.runVersion), worker_epoch: number(scope.workerEpoch), task_revision: number("9007199254740994") }),
    ResultDigest: "", ResultJSON: "", ErrorCode: "", CreatedAt: number("1"), UpdatedAt: number("2"), EventSequence: number("100"), ...changes };
}
function event(eventId: string, dispatchId = id("e"), state = "pending", sequence = eventId) {
  return { ID: number(eventId), DispatchID: dispatchId, Sequence: number(sequence), State: state,
    Payload: wire({ dispatch_id: dispatchId, state, revision: number("1") }), Digest: hash("2"), CreatedAt: number("1") };
}
function page(items: { Record: ReturnType<typeof record>; Events: ReturnType<typeof event>[] }[], cursor: string) {
  return wire({ success: true, data: { Items: items, Cursor: number(cursor) } });
}
const one = () => page([{ Record: record(), Events: [event("1")] }], "1");
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(temp, "dispatch-inbox-")), path = join(root, "sync.sqlite"), handles: TeamSqliteDatabase[] = [];
  const open = (owner = scope, current = () => {}) => {
    const db = new DatabaseSync(path) as unknown as TeamSqliteDatabase; handles.push(db);
    return { db, store: new TeamDispatchInboxStore(db, owner, current) };
  };
  t.after(() => { for (const db of handles) try { db.close(); } catch { /* reopened */ }
    assert.ok(resolve(root).toLowerCase().startsWith(temp.toLowerCase() + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { open, path };
}
const response = (raw: string, status = 200) => ({ status, body: Buffer.from(raw) });
const caps = async () => ["team-context/v1", "team-dispatch/v1"];

test("PascalCase wire uses exact int64 tokens and preserves original Record/Event bytes", t => {
  const h = fixture(t).open(), n = "9007199254740993";
  const raw = page([{ Record: record(), Events: [event(n, id("e"), "pending", "1")] }], n);
  assert.deepEqual(h.store.acceptPage("0", raw), { inserted: 1, cursor: n });
  assert.equal(h.store.pendingAcks()[0].observedEventId, n);
  assert.equal(h.store.pendingAcks()[0].taskRevision, "9007199254740994");
  assert.equal(h.store.record(id("e"))!.raw, wire(record()));
  assert.equal(h.db.prepare("SELECT raw FROM team_dispatch_inbox_events").get()!.raw, wire(event(n, id("e"), "pending", "1")));
  assert.equal((parseDispatchJSON('{"n":9223372036854775807}') as any).n, "9223372036854775807");
});

test("grouped events flatten globally; one stable ACK per dispatch latest non-ACK", t => {
  const h = fixture(t).open();
  const raw = page([{ Record: record(), Events: [event("1"), event("3", id("e"), "sent", "2")] },
    { Record: record(id("f")), Events: [event("2", id("f"), "pending", "1"), event("4", id("f"), "acknowledged", "2")] }], "4");
  assert.deepEqual(decodeDispatchPage(raw, scope, "0").events.map(e => e.id), ["1", "2", "3", "4"]);
  assert.deepEqual(h.store.acceptPage("0", raw), { inserted: 4, cursor: "4" });
  const acks = h.store.pendingAcks(); assert.deepEqual(acks.map(a => a.observedEventId), ["3", "2"]);
  assert.deepEqual(h.store.acceptPage("0", raw), { inserted: 0, cursor: "4" });
  assert.deepEqual(h.store.pendingAcks(), acks);
  h.store.acceptPage("0", one());
  assert.deepEqual(h.store.pendingAcks(), acks, "old page boundaries cannot create another receipt");
});

test("events, cursor and ACK intent all roll back on a SQLite failure", t => {
  const h = fixture(t).open();
  h.db.exec("CREATE TRIGGER fail_dispatch_ack BEFORE INSERT ON team_dispatch_inbox_acks BEGIN SELECT RAISE(ABORT,'injected durable write failure'); END;");
  assert.throws(() => h.store.acceptPage("0", one()), /injected durable write failure/);
  assert.equal(h.store.cursor(), "0"); assert.equal(h.store.pendingAcks().length, 0);
  assert.equal(h.db.prepare("SELECT COUNT(*) AS n FROM team_dispatch_inbox_events").get()!.n, 0);
  assert.equal(h.store.record(id("e")), undefined);
});

test("crash after commit restores cursor and exact pending ACK, never an execution permission", t => {
  const f = fixture(t), first = f.open(); first.store.acceptPage("0", one());
  const ack = first.store.pendingAcks()[0]; first.db.close();
  const next = f.open(); assert.equal(next.store.cursor(), "1"); assert.deepEqual(next.store.pendingAcks(), [ack]);
  next.store.confirmAck(ack, wire(record())); next.db.close();
  assert.equal(f.open().store.pendingAcks().length, 0);
});

test("all account/project/workspace/run/thread/session/epoch identities isolate journals", t => {
  const f = fixture(t), h = f.open(); h.store.acceptPage("0", one());
  for (const key of Object.keys(scope) as (keyof TeamDispatchInboxScope)[]) {
    const value = key === "accountScope" ? hash("b") : ["projectId", "runId"].includes(key) ? id("c")
      : ["authGeneration", "runVersion", "workerEpoch"].includes(key) ? "2" : "other";
    const other = f.open({ ...scope, [key]: value }).store;
    assert.equal(other.cursor(), "0", key); assert.equal(other.pendingAcks().length, 0, key);
    assert.notEqual(dispatchInboxScopeDigest(other.scope), h.store.scopeDigest);
  }
  h.store.freeze(); assert.throws(() => f.open().store.cursor(), /frozen/);
});

test("malformed scope, duplicate keys, stale envelope and inconsistent cursor fail before persistence", t => {
  const h = fixture(t).open();
  const bad = [one().replace('"Cursor":1', '"Cursor":2'), one().replace('"Cursor":1', '"Cursor":1,"Cursor":1'),
    page([{ Record: record(undefined, { SessionID: "other" }), Events: [event("1")] }], "1"),
    page([{ Record: record(undefined, { RequestJSON: (record().RequestJSON as string).replace('"client"', '"other"') }), Events: [event("1")] }], "1"),
    page([{ Record: record(), Events: [event("1"), event("1")] }], "1"),
    one().replace('"Cursor":1', '"Cursor":9223372036854775808')];
  for (const raw of bad) assert.throws(() => h.store.acceptPage("0", raw));
  assert.equal(h.store.cursor(), "0"); assert.deepEqual(h.store.pendingAcks(), []);
  assert.throws(() => fixture(t).open({ ...scope, authGeneration: "0" }));
});

test("same event ID with changed bytes conflicts and cannot alter cursor or ACK", t => {
  const h = fixture(t).open(); h.store.acceptPage("0", one());
  assert.throws(() => h.store.acceptPage("0", one().replace('"State":"pending"', '"State":"sent"')), /scope_changed|event_conflict/);
  assert.equal(h.store.cursor(), "1"); assert.equal(h.store.pendingAcks().length, 1);
  assert.throws(() => h.store.acceptPage("0", page([{ Record: record(), Events: [event("2")] }], "2")), /cursor_changed/);
  const changed = record(undefined, { RequestJSON: (record().RequestJSON as string).replace('"protocol_version":1', '"extra":"changed","protocol_version":1') });
  assert.throws(() => h.store.acceptPage("1", page([{ Record: changed, Events: [event("2")] }], "2")), /record_conflict/);
  assert.equal(h.store.cursor(), "1");
});

test("credentials are rejected from raw facts and never reach SQLite or error messages", t => {
  const f = fixture(t), h = f.open(), secret = "synthetic-secret-not-for-the-inbox";
  const bad = page([{ Record: record(undefined, { ResultJSON: JSON.stringify({ grant_token: secret }) }), Events: [event("1")] }], "1");
  assert.throws(() => h.store.acceptPage("0", bad), { message: "team_dispatch_inbox_credentials_forbidden" });
  assert.equal(h.store.cursor(), "0"); h.db.close(); assert.equal(readFileSync(f.path).includes(Buffer.from(secret)), false);
});

test("client persists before ACK; ambiguous response retries original ACK after reopen", async t => {
  const f = fixture(t), first = f.open(), calls: TeamDispatchRequest[] = [];
  const transport: TeamDispatchTransport = { teamContextCapabilities: caps, teamDispatch: async request => {
    calls.push(request); if (request.action === "watch") return response(one());
    assert.equal(first.store.cursor(), "1"); assert.equal(first.store.pendingAcks().length, 1); throw new Error("network ambiguous");
  } };
  const client = new TeamDispatchInboxClient(first.store, transport);
  await client.watchOnce(); assert.equal(calls.length, 1); await assert.rejects(client.flushAcks(), /network ambiguous/);
  const original = calls.at(-1)!; first.db.close(); const next = f.open();
  const replay = new TeamDispatchInboxClient(next.store, { teamContextCapabilities: caps, teamDispatch: async request => {
    assert.deepEqual(request, original); return response(wire({ success: true, data: record() }));
  } });
  assert.equal(await replay.flushAcks(), 1); assert.equal(await replay.flushAcks(), 0);
});

test("acknowledged events persist and advance cursor without another ACK", async t => {
  const h = fixture(t).open(); h.store.acceptPage("0", one()); h.store.confirmAck(h.store.pendingAcks()[0], wire(record()));
  let calls = 0;
  const client = new TeamDispatchInboxClient(h.store, { teamContextCapabilities: caps, teamDispatch: async request => {
    calls++; assert.equal(request.action, "watch"); return response(page([{ Record: record(), Events: [event("2", id("e"), "acknowledged")] }], "2"));
  } });
  assert.deepEqual(await client.watchOnce(), { inserted: 1, cursor: "2" }); assert.equal(await client.flushAcks(), 0); assert.equal(calls, 1);
});

test("late successful response after owner invalidation cannot persist or ACK", async t => {
  let current = true; const h = fixture(t).open(scope, () => { if (!current) throw Error("owner_changed"); });
  const client = new TeamDispatchInboxClient(h.store, { teamContextCapabilities: caps, teamDispatch: async () => { current = false; return response(one()); } });
  await assert.rejects(client.watchOnce(), /owner_changed/); current = true;
  assert.equal(h.store.cursor(), "0"); assert.deepEqual(h.store.pendingAcks(), []);
});

test("status is typed scoped observation, and non-success preserves durable pending ACK", async t => {
  const h = fixture(t).open(); h.store.acceptPage("0", one());
  const client = new TeamDispatchInboxClient(h.store, { teamContextCapabilities: caps, teamDispatch: async request => request.action === "status"
    ? response(wire({ success: true, data: record(undefined, { State: "sent", EventSequence: number("101") }) }))
    : response('{"success":false,"error":{"code":"team_dispatch_binding_conflict","message":"must not be logged"}}', 409) });
  assert.equal((await client.status(id("e"))).eventSequence, "101");
  await assert.rejects(client.flushAcks(), e => e instanceof TeamDispatchInboxResponseError && e.status === 409 && e.code === "team_dispatch_binding_conflict" && !e.message.includes("must not"));
  assert.equal(h.store.pendingAcks().length, 1);
});

test("ContextStore factory binds registration and respects persisted auth tombstones", t => {
  const h = fixture(t).open();
  const context = new TeamContextStore(h.db, { accountScope: scope.accountScope, workspaceId: scope.workspaceId, workspaceEpoch: scope.workspaceEpoch,
    projectKey: scope.projectKey, physical: { physicalId: scope.physicalWorkspaceId, canonicalRoot: "D:\\team-scratch\\fixture" } },
    { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "not_started" });
  const inbox = context.dispatchInbox(scope, () => {}); inbox.acceptPage("0", one());
  assert.throws(() => context.dispatchInbox({ ...scope, projectKey: "other" }, () => {}), /scope_changed/);
  context.freezeAuth(scope.authGeneration, "fixture"); assert.throws(() => inbox.cursor(), /frozen/);
});

test("ACK identity uses documented compact JSON array, and missing capabilities send nothing", async t => {
  const h = fixture(t).open(); let sent = false;
  assert.equal(dispatchInboxAckId(scope, id("e"), "9007199254740993"), "ack-23fbfdaaead1bdb643d9b9e8eca9de5a5483f4edc6c6d5ff5fd6ac20fe76ce56");
  const client = new TeamDispatchInboxClient(h.store, { teamContextCapabilities: async () => ["team-dispatch/v1"], teamDispatch: async () => { sent = true; return response(one()); } });
  await assert.rejects(client.watchOnce(), /not_negotiated/); assert.equal(sent, false);
});

test("late ACK response after invalidation leaves original receipt pending", async t => {
  let current = true; const h = fixture(t).open(scope, () => { if (!current) throw Error("owner_changed"); });
  h.store.acceptPage("0", one()); const original = h.store.pendingAcks();
  const client = new TeamDispatchInboxClient(h.store, { teamContextCapabilities: caps, teamDispatch: async () => {
    current = false; return response(wire({ success: true, data: record() }));
  } });
  await assert.rejects(client.flushAcks(), /owner_changed/); current = true;
  assert.deepEqual(h.store.pendingAcks(), original);
});

test("concurrent observation is rejected and abort before commit preserves cursor", async t => {
  const h = fixture(t).open(), abort = new AbortController();
  let resolveReply!: (value: ReturnType<typeof response>) => void;
  const pending = new Promise<ReturnType<typeof response>>(resolve => { resolveReply = resolve; });
  const client = new TeamDispatchInboxClient(h.store, { teamContextCapabilities: caps, teamDispatch: () => pending });
  const first = client.watchOnce(abort.signal);
  await assert.rejects(client.watchOnce(), /busy/);
  abort.abort(new Error("stop")); resolveReply(response(one()));
  await assert.rejects(first, /stop/); assert.equal(h.store.cursor(), "0");
});

test("empty page preserves cursor and ACK with another dispatch cannot clear outbox", t => {
  const h = fixture(t).open(); assert.deepEqual(h.store.acceptPage("0", page([], "0")), { inserted: 0, cursor: "0" });
  h.store.acceptPage("0", one()); const ack = h.store.pendingAcks()[0];
  assert.throws(() => h.store.confirmAck(ack, wire(record(id("f")))), /ack_invalid/);
  assert.equal(h.store.pendingAcks().length, 1); assert.equal(h.store.cursor(), "1");
});

test("explicit ACK flush is bounded to 100 receipts and leaves overflow durable", async t => {
  const h = fixture(t).open(), records = new Map<string, ReturnType<typeof record>>();
  const items = Array.from({ length: 101 }, (_, index) => {
    const dispatchId = (index + 1).toString(16).padStart(32, "0"), value = record(dispatchId);
    records.set(dispatchId, value); return { Record: value, Events: [event(String(index + 1), dispatchId, "pending", "1")] };
  });
  h.store.acceptPage("0", page(items.slice(0, 100), "100")); h.store.acceptPage("100", page(items.slice(100), "101"));
  const client = new TeamDispatchInboxClient(h.store, { teamContextCapabilities: caps, teamDispatch: async request => {
    assert.equal(request.action, "ack"); return response(wire({ success: true, data: records.get(request.dispatchId!) }));
  } });
  assert.equal(await client.flushAcks(), 100); assert.equal(h.store.pendingAcks().length, 1);
});
