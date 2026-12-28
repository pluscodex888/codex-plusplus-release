import { test } from "node:test";
import assert from "node:assert/strict";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES, type PublicTeamTurnPorts,
  type PublicTeamSideTurnInput, type PreparedPublicTeamTurn } from "../src/team/public-team-turn-adapter";
import type { TeamControlRequest, TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

const parent = "a".repeat(32), child = "b".repeat(32), project = "c".repeat(32);
const owner: TeamOwnerScopeSnapshot = { owner: { authority: "https://relay.invalid", answerUserId: "answer-1", relayUserId: "1" }, accountScope: "owner-1", generation: 1 };
const capabilities = Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key => [key, true])) as ReturnType<PublicTeamTurnPorts["requiredCapabilities"]>;
const input = (): PublicTeamSideTurnInput => ({ threadId: "native-thread", parentRunId: parent, messageId: "message-1", input: [{ type: "text", text: "顺便解释这个错误" }], signal: new AbortController().signal });
const response = (data: unknown, status = 200) => ({ status, body: Buffer.from(JSON.stringify({ success: status === 200, data })) });

function fixture() {
  const calls: TeamControlRequest[] = [], identities: string[] = [];
  let closes = 0;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    calls.push(request);
    switch (request.action) {
      case "project_context": return response({ context_receipt_id: "receipt-1" });
      case "run_start": return response({ run_id: child });
      case "run_events": return response({ events: [{ sequence: 1, kind: "intent.classified" }], cursor: 1 });
      default: throw new Error("unexpected action " + request.action);
    }
  } };
  const prepared: PreparedPublicTeamTurn = {
    context: { action: "project_context", projectId: project, body: Buffer.from('{"raw_history":"kept"}') },
    startBody: receipt => {
      assert.equal(receipt.context_receipt_id, "receipt-1");
      return Buffer.from(JSON.stringify({ parent_run_id: parent, workstream_protocol: "team-workstream/v1" }));
    },
    runAccepted: accepted => identities.push(String(accepted.run_id)),
    beforeEvents: async runId => { identities.push(runId); },
    projectEvents: runId => { identities.push(runId); return { sse: "event: response.completed\ndata: {\"reply\":\"已解释\"}\n\n", terminal: true }; },
    close: () => { closes++; },
  };
  const ports: PublicTeamTurnPorts = { requiredCapabilities: () => capabilities, transport: () => transport,
    ownerScope: async () => owner, assertOwnerScope: actual => assert.equal(actual, owner),
    prepare: async () => { throw new Error("side request entered ordinary primary prepare"); },
    prepareSideTurn: async actual => { assert.equal(actual.ownerScope, owner); assert.equal(actual.parentRunId, parent); return prepared; },
  };
  return { calls, identities, prepared, ports, get closes() { return closes; } };
}

test("trusted side turn submits its existing project context and observes only the accepted child", async () => {
  const f = fixture(), adapter = new PublicTeamTurnAdapter(f.ports), request = input();
  f.ports.prepareSideTurn = async actual => { assert.deepEqual(actual.input, request.input); assert.equal(actual.messageId, request.messageId); assert.equal(actual.ownerScope, owner); return f.prepared; };
  const result = await adapter.handleSideTurn(request);
  assert.equal(result.status, 200); assert.match(await result.text(), /已解释/);
  assert.deepEqual(f.calls.map(call => call.action), ["project_context", "run_start", "run_events"]);
  assert.equal(f.calls[0].projectId, project);
  assert.equal(Buffer.from(f.calls[0].body!).toString(), '{"raw_history":"kept"}');
  assert.deepEqual(JSON.parse(Buffer.from(f.calls[1].body!).toString()), { parent_run_id: parent, workstream_protocol: "team-workstream/v1" });
  assert.deepEqual(f.identities, [child, child, child]); assert.equal(f.closes, 1);
});

test("closed team gate or missing side preparation cannot send controls or fall into direct models", async () => {
  for (const cause of ["gate", "prepare"] as const) {
    const f = fixture();
    if (cause === "gate") f.ports.requiredCapabilities = () => REQUIRED_TEAM_CAPABILITIES;
    else delete f.ports.prepareSideTurn;
    f.ports.transport = () => { throw new Error("must not connect"); };
    const result = await new PublicTeamTurnAdapter(f.ports).handleSideTurn(input());
    assert.equal(result.status, 503); assert.equal((await result.json()).error.code, "team_runtime_capabilities_missing");
    assert.equal(f.calls.length, 0);
  }
});

test("a side turn cannot adopt a second project even if a faulty host prepares it", async () => {
  const f = fixture(); f.prepared.context = { action: "project_adopt", body: Buffer.from("{}") };
  const result = await new PublicTeamTurnAdapter(f.ports).handleSideTurn(input());
  assert.equal(result.status, 502); assert.deepEqual(f.calls, []); assert.equal(f.closes, 1);
});

test("context failure preserves the server status and prevents child run creation", async () => {
  const f = fixture(), raw = '{"error":{"code":"team_context_conflict"}}';
  f.ports.transport = () => ({ teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    f.calls.push(request); return { status: 409, body: Buffer.from(raw) };
  } });
  const result = await new PublicTeamTurnAdapter(f.ports).handleSideTurn(input());
  assert.equal(result.status, 409); assert.equal(await result.text(), raw);
  assert.deepEqual(f.calls.map(call => call.action), ["project_context"]); assert.equal(f.closes, 1);
});

test("owner change during side preparation cannot submit context on the replacement account", async () => {
  const f = fixture(); let current = true;
  f.ports.assertOwnerScope = scope => { assert.equal(scope, owner); if (!current) throw new Error("team_owner_scope_stale"); };
  f.ports.prepareSideTurn = async () => { current = false; return f.prepared; };
  const result = await new PublicTeamTurnAdapter(f.ports).handleSideTurn(input());
  assert.equal(result.status, 502); assert.deepEqual(f.calls, []); assert.equal(f.closes, 1);
});

test("detaching side observer waits for operation facts and does not cancel the primary or child run", async () => {
  const f = fixture(); let entered!: () => void, persisted!: () => void, observedAbort = false;
  const started = new Promise<void>(resolve => { entered = resolve; });
  const persistedFacts = new Promise<void>(resolve => { persisted = resolve; });
  f.prepared.beforeEvents = async (_run, signal) => {
    entered(); await new Promise<void>(resolve => signal.addEventListener("abort", () => { observedAbort = true; resolve(); }, { once: true }));
    await persistedFacts; throw new Error("detached after saving facts");
  };
  const result = await new PublicTeamTurnAdapter(f.ports).handleSideTurn(input());
  await started; const canceled = result.body!.cancel("observer closed"); await Promise.resolve();
  assert.equal(observedAbort, true); assert.equal(f.closes, 0);
  persisted(); await canceled; assert.equal(f.closes, 1);
  assert.deepEqual(f.calls.map(call => call.action), ["project_context", "run_start"]);
});

test("side acceptance is journaled after identity validation and before role execution", async () => {
  const f = fixture(), order: string[] = [];
  f.prepared.runAccepted = accepted => { assert.equal(accepted.run_id, child); order.push("validated"); };
  f.prepared.beforeEvents = async () => { assert.deepEqual(order, ["validated", "journaled"]); order.push("role"); };
  const response = await new PublicTeamTurnAdapter(f.ports).handleSideTurn({ ...input(), onRunAccepted: runId => {
    assert.equal(runId, child); assert.deepEqual(order, ["validated"]); order.push("journaled");
  } });
  assert.equal(response.status, 200); await response.text();
  assert.deepEqual(order, ["validated", "journaled", "role"]);
  assert.equal(JSON.stringify(f.calls).includes("onRunAccepted"), false);
});

test("invalid acceptance or a failed durable acceptance callback cannot start a role", async () => {
  for (const cause of ["identity", "journal"] as const) {
    const f = fixture(); let callbacks = 0;
    if (cause === "identity") f.prepared.runAccepted = () => { throw new Error("team_run_identity_invalid"); };
    f.prepared.beforeEvents = async () => { assert.fail("must not execute before durable acceptance"); };
    const response = await new PublicTeamTurnAdapter(f.ports).handleSideTurn({ ...input(), onRunAccepted: () => {
      callbacks++; throw new Error("local durable store failed after server accepted");
    } });
    assert.equal(response.status, 502); assert.equal(callbacks, cause === "identity" ? 0 : 1);
    assert.equal(f.closes, 1); assert.deepEqual(f.calls.map(call => call.action), ["project_context", "run_start"]);
  }
});

test("side start body is frozen once and durably journaled before sending the same bytes", async () => {
  const f = fixture(), order: string[] = [], raw = '{\n  "parent_run_id": "' + parent + '", "text": "保留字节 🧪", "budget": 7\n}\n';
  let builds = 0;
  const source = Buffer.from(raw), transport = f.ports.transport();
  f.prepared.acceptReceipt = () => { order.push("receipt"); };
  f.prepared.startBody = () => { builds++; order.push("body"); return source; };
  f.ports.transport = () => ({ ...transport, teamControl: async (request, signal) => {
    if (request.action === "run_start") {
      assert.deepEqual(order, ["receipt", "body", "persisted"]);
      assert.deepEqual(request.body, Buffer.from(raw)); order.push("sent");
    }
    return transport.teamControl(request, signal);
  } });
  const response = await new PublicTeamTurnAdapter(f.ports).handleSideTurn({ ...input(), onRunStartPrepared: body => {
    assert.equal(body, raw); assert.deepEqual(f.calls.map(call => call.action), ["project_context"]);
    // The prepared caller cannot mutate the materialized buffer after persistence.
    source.fill(0); order.push("persisted");
  } });
  assert.equal(response.status, 200); await response.text(); assert.equal(builds, 1);
  assert.deepEqual(order, ["receipt", "body", "persisted", "sent"]);
  assert.equal(JSON.stringify(f.calls).includes("onRunStartPrepared"), false);
});

test("a failed frozen-body journal callback stops before run_start or role execution", async () => {
  const f = fixture(); let accepted = false;
  f.prepared.beforeEvents = async () => { assert.fail("journal failure must prevent effects"); };
  const response = await new PublicTeamTurnAdapter(f.ports).handleSideTurn({ ...input(),
    onRunStartPrepared: () => { throw new Error("durable journal unavailable"); }, onRunAccepted: () => { accepted = true; } });
  assert.equal(response.status, 502); assert.equal(accepted, false); assert.equal(f.closes, 1);
  assert.deepEqual(f.calls.map(call => call.action), ["project_context"]);
});

test("independent session pump starts only after durable side acceptance", async () => {
  for (const failed of [false, true]) {
    const f=fixture(), order:string[]=[];
    f.prepared.runAccepted=()=>{order.push("accepted");};
    f.prepared.start=(_run,signal)=>{signal.throwIfAborted();order.push("started");};
    const result=await new PublicTeamTurnAdapter(f.ports).handleSideTurn({...input(),onRunAccepted:()=>{
      order.push("persisted");if(failed)throw Error("journal unavailable");
    }});
    if(failed){assert.equal(result.status,502);assert.deepEqual(order,["accepted","persisted"]);}
    else{await result.text();assert.deepEqual(order,["accepted","persisted","started"]);}
  }
});

test("independent session pump external abort joins close without further SSE reads", async () => {
  const f=fixture(), abort=new AbortController();
  let release!:()=>void, closed=false, aborted=false;
  const joined=new Promise<void>(resolve=>{release=resolve;});
  let began!:()=>void;const closing=new Promise<void>(resolve=>{began=resolve;});
  f.prepared.start=(_run,signal)=>{signal.addEventListener("abort",()=>{aborted=true;},{once:true});};
  f.prepared.projectEvents=()=>({sse:": progress\n\n",terminal:false});
  f.prepared.close=async()=>{began();await joined;closed=true;};
  const response=await new PublicTeamTurnAdapter(f.ports).handleSideTurn({...input(),signal:abort.signal});
  await new Promise(resolve=>setImmediate(resolve));
  abort.abort(Error("observer detached"));await closing;
  assert.equal(aborted,true);assert.equal(closed,false);
  release();await response.body!.cancel();assert.equal(closed,true);
  assert.equal(f.calls.some(c=>c.action==="run_cancel"),false);
});
