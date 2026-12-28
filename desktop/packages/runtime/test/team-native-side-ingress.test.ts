import test from "node:test";
import assert from "node:assert/strict";
import { handleTeamNativeDesktopSteer, TeamNativeSideIngress, type TeamNativeSideIngressPorts } from "../src/team/team-native-side-ingress";
import type { NativeSideAdmission, NativeSideReceipt } from "../src/team/team-native-side-coordinator";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

function fixture() {
  const scope: TeamOwnerScopeSnapshot = { accountScope: "a".repeat(64), generation: 1, owner: { authority: "https://example.test", answerUserId: "a", relayUserId: "1" } };
  const calls: string[] = [], inputs: NativeSideAdmission[] = [];
  let stale = false, live = true, prior: NativeSideReceipt[] = [], waitOwner: Promise<void> = Promise.resolve();
  const ports: TeamNativeSideIngressPorts = {
    handlesThread: threadId => threadId === "team-thread",
    ownerScope: async () => { calls.push("owner"); await waitOwner; return scope; },
    assertScope: value => { if (stale || value !== scope) throw new Error("stale_owner"); },
    primaryIdentity: () => live ? { parentRunId: "1".repeat(32), nativeTurnId: "native-turn" } : undefined,
    readThread: () => prior,
    admit: input => {
      calls.push("durable-admit"); inputs.push(input);
      return { clientTurnId: "b".repeat(64), accountScope: scope.accountScope, threadId: input.threadId,
        parentRunId: input.parentRunId, nativeTurnId: input.expectedNativeTurnId, messageId: input.messageId,
        admissionSequence: 1, state: "queued", sideTurnId: "side", responseId: "response", userMessageId: "user", assistantMessageId: "assistant" };
    },
    execute: async () => { calls.push("execute"); },
  };
  const request = () => ({ params: { threadId: "team-thread", expectedTurnId: "native-turn", input: [{ type: "text", text: "旁路原文" }], clientUserMessageId: "message", additionalContext: null },
    origin: "desktop" as const, correlation: { requestId: 42, connectionId: "connection", hostId: "local" as const, webContentsId: 1 }, fingerprintId: "chatgpt-26.911.7940" });
  return { ports, ingress: new TeamNativeSideIngress(ports), calls, inputs, scope, request,
    expire: () => { stale = true; }, stop: () => { live = false; },
    history: (receipt: NativeSideReceipt) => { prior = [receipt]; },
    deferOwner: () => { let release!: () => void; waitOwner = new Promise(resolve => release = resolve); return release; } };
}

test("ordinary steer bypasses team owner, journal and execution", async () => {
  const f = fixture(), input = f.request(); input.params.threadId = "ordinary-thread";
  assert.equal(await f.ingress.acceptSteer(input), null); assert.deepEqual(f.calls, []);
});

test("native receipt is returned after durable admission and execution waits for explicit ACK", async () => {
  const f = fixture(), result = (await f.ingress.acceptSteer(f.request()))!;
  assert.deepEqual(result.result, { turnId: "native-turn" }); assert.deepEqual(f.calls, ["owner", "durable-admit"]);
  f.calls.push("native-ack-sent"); await result.afterAck(); await result.afterAck();
  assert.deepEqual(f.calls, ["owner", "durable-admit", "native-ack-sent", "execute"]);
});

test("full input is frozen before awaiting owner and numeric RPC identity stays numeric", async () => {
  const f = fixture(), release = f.deferOwner(), input = f.request(), pending = f.ingress.acceptSteer(input);
  input.params.input[0].text = "changed later"; input.correlation.requestId = 99; release(); await pending;
  assert.equal((f.inputs[0].input[0] as { text: string }).text, "旁路原文");
  assert.equal(f.inputs[0].correlation.requestId, 42);
});

test("ACK retry still resolves the admitted side receipt after its parent stops", async () => {
  const f = fixture(), first = (await f.ingress.acceptSteer(f.request()))!;
  f.history(first.receipt); f.stop();
  assert.deepEqual((await f.ingress.acceptSteer(f.request()))!.receipt, first.receipt);
  assert.equal(f.calls.includes("execute"), false);
});

test("owned thread identity or persistence errors do not become native passthrough", async () => {
  const f = fixture(); f.stop(); await assert.rejects(f.ingress.acceptSteer(f.request()), /parent_unavailable/);
  const g = fixture(); g.ports.admit = () => { throw new Error("disk unavailable"); };
  await assert.rejects(g.ingress.acceptSteer(g.request()), /disk unavailable/);
  assert.equal(g.calls.includes("execute"), false);
});

test("owner change before execution prevents dispatch and unverified native context is not discarded", async () => {
  const f = fixture(), accepted = (await f.ingress.acceptSteer(f.request()))!;
  f.expire(); await assert.rejects(accepted.afterAck(), /stale_owner/); assert.equal(f.calls.includes("execute"), false);
  const g = fixture(), input = g.request(); Object.assign(input.params, { additionalContext: { extra: "must retain" } });
  await assert.rejects(g.ingress.acceptSteer(input), /context_unverified/); assert.deepEqual(g.calls, []);
});

test("desktop envelope sends the exact numeric RPC ACK before side execution", async () => {
  const f = fixture(), messages: unknown[] = [], errors: unknown[] = [];
  const handled = await handleTeamNativeDesktopSteer(f.ingress,
    { type: "mcp-request", hostId: "local", request: { id: 123, method: "turn/steer", params: f.request().params } },
    { connectionId: "connection", webContentsId: 1, fingerprintId: "chatgpt-26.911.7940" },
    message => { messages.push(message); f.calls.push("rpc-ack"); }, error => errors.push(error));
  assert.equal(handled, true); assert.deepEqual(errors, []);
  assert.deepEqual(messages, [{ type: "mcp-response", hostId: "local", message: { id: 123, result: { turnId: "native-turn" } } }]);
  assert.deepEqual(f.calls, ["owner", "durable-admit", "rpc-ack", "execute"]);
});

test("desktop ACK delivery failure keeps intake consumed and prevents execution", async () => {
  const f = fixture(), errors: unknown[] = [];
  assert.equal(await handleTeamNativeDesktopSteer(f.ingress,
    { type: "mcp-request", hostId: "local", request: { id: "rpc", method: "turn/steer", params: f.request().params } },
    { connectionId: "connection", webContentsId: 1, fingerprintId: "chatgpt-26.911.7940" },
    () => { throw new Error("renderer closed"); }, error => errors.push(error)), true);
  assert.equal(errors.length, 1); assert.deepEqual(f.calls, ["owner", "durable-admit"]);
});

test("desktop ordinary requests fall through but owned admission failures return sanitized RPC errors", async () => {
  const f = fixture(), messages: unknown[] = [], identity = { connectionId: "connection", webContentsId: 1, fingerprintId: "chatgpt-26.911.7940" };
  const params = f.request().params; params.threadId = "ordinary-thread";
  const envelope = { type: "mcp-request", hostId: "local", request: { id: "rpc", method: "turn/steer", params } };
  assert.equal(await handleTeamNativeDesktopSteer(f.ingress, envelope, identity, value => messages.push(value), () => {}), false);
  assert.deepEqual(f.calls, []); assert.deepEqual(messages, []);
  params.threadId = "team-thread"; f.ports.admit = () => { throw new Error("private filesystem details"); };
  assert.equal(await handleTeamNativeDesktopSteer(f.ingress, envelope, identity, value => messages.push(value), () => {}), true);
  assert.deepEqual(messages, [{ type: "mcp-response", hostId: "local", message: { id: "rpc", error: { code: -32603, message: "team_side_intake_unavailable" } } }]);
});
