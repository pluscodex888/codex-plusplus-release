import test from "node:test";
import assert from "node:assert/strict";
import { TeamSessionBridgeClient } from "../src/team/team-session-bridge-client";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { encodeTeamControl } from "../src/team/team-control-protocol";

const digest = (value: string) => teamBytesDigest(value);
const scope = () => ({ owner: { authority: "https://relay.invalid/v1", answerUserId: "answer", relayUserId: "1" }, accountScope: "a".repeat(64), generation: 1 });
const receipt = { intent_id: "f685c4fe-a8e6-417b-ad17-39e5cf268b91", intent_key: "transition-1", project_id: "project-1", session_id: "session-1", team_id: "1", client_instance_id: "client-1", workspace_id: "workspace-1", workspace_epoch: "epoch-1", from_mode: "direct", to_mode: "team", source_receipt_id: "receipt-1", source_digest: digest("source"), history_digest: digest("history"), target_baseline_digest: digest("baseline"), state: "prepared" };

for (const intentId of ["6d1929980742046dfbb318ca0dd8ef4b", receipt.intent_id]) {
  test(`New API bridge ID ${intentId} survives prepare, history, read and ACK wire`, async () => {
    const calls: string[] = [], historyRaw = '[]', historyDigest = digest(historyRaw);
    const transport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: any) => {
      const wire = encodeTeamControl(request);
      if (request.bridgeId) {
        assert.equal(request.bridgeId, intentId);
        assert.ok(Buffer.from(wire).includes(Buffer.from(intentId)));
      }
      calls.push(request.action);
      const data = request.action.includes("history") ? {
        import_id: "import-1", intent_id: intentId, team_id: "1", project_id: "project-1", session_id: "session-1", source_thread_id: "source", target_thread_id: "target", client_instance_id: "client-1", workspace_id: "workspace-1", workspace_epoch: "epoch-1", source_digest: digest("source"), source_history_digest: historyDigest, history_digest: historyDigest, target_baseline_digest: digest("baseline"), history_bytes: 2, state: "cached",
      } : { ...receipt, intent_id: intentId, ...(request.action === "session_bridge_ack" ? {state: "committed", observed_digest: digest("applied")} : {}) };
      return {status: 200, body: Buffer.from(JSON.stringify({success: true, data}))};
    } };
    const client = new TeamSessionBridgeClient({transport: () => transport, ownerScope: async () => scope(), assertOwnerScope: () => {}});
    const prepared = await client.prepare({intentKey: "transition-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", projectId: "project-1", teamId: "1", sessionId: "session-1", fromMode: "direct", toMode: "team", sourceReceiptId: "receipt-1", sourceDigest: digest("source"), historyDigest: digest("history"), targetBaselineDigest: digest("baseline")});
    assert.equal(prepared.intent_id, intentId);
    const input = {importId: "import-1", intentId, teamId: "1", projectId: "project-1", sessionId: "session-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", sourceThreadId: "source", targetThreadId: "target", sourceDigest: digest("source"), sourceHistoryDigest: historyDigest, targetBaselineDigest: digest("baseline"), historyRaw};
    await client.importHistory(input);
    await client.readHistory(input);
    await client.read(intentId);
    await client.acknowledge(intentId, true, digest("applied"));
    assert.deepEqual(calls, ["session_bridge_prepare", "session_bridge_history_import", "session_bridge_history_read", "session_bridge_read", "session_bridge_ack"]);
  });
}

test("bridge ID validation rejects malformed selectors before transport", async () => {
  let calls = 0;
  const transport = {teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => { calls++; throw new Error("must not send"); }};
  const client = new TeamSessionBridgeClient({transport: () => transport, ownerScope: async () => scope(), assertOwnerScope: () => {}});
  const compact = "6d1929980742046dfbb318ca0dd8ef4b";
  for (const invalid of ["", compact.toUpperCase(), compact.slice(1), compact + "f", "g" + compact.slice(1), compact + "\n", receipt.intent_id + "\n", compact + "/ack", compact + "?owner=other", "../" + compact]) {
    await assert.rejects(client.read(invalid), /team_bridge_id_invalid/);
    assert.throws(() => encodeTeamControl({action: "session_bridge_read", bridgeId: invalid}), /team_control_(bridge_id|selectors)_invalid/);
  }
  assert.equal(calls, 0);
});

test("session bridge uses dedicated control actions and preserves owner scope", async () => {
  const actions: string[] = []; const bodies: Record<string, unknown> = {}; const transport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: any) => { actions.push(request.action); if (request.body) bodies[request.action] = JSON.parse(new TextDecoder().decode(request.body)); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: request.action === "session_bridge_ack" ? { ...receipt, state: "committed", observed_digest: digest("applied") } : receipt })) }; } };
  const client = new TeamSessionBridgeClient({ transport: () => transport, ownerScope: async () => scope(), assertOwnerScope: () => {} });
  const result = await client.prepare({ intentKey: "transition-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", projectId: "project-1", teamId: "1", sessionId: "session-1", fromMode: "direct", toMode: "team", sourceReceiptId: "receipt-1", sourceDigest: digest("source"), historyDigest: digest("history"), targetBaselineDigest: digest("baseline") });
  assert.equal(result.state, "prepared");
  assert.equal((await client.read(result.intent_id)).intent_id, result.intent_id);
  assert.equal((await client.acknowledge(result.intent_id, true, digest("applied"))).state, "committed");
  assert.deepEqual(actions, ["session_bridge_prepare", "session_bridge_read", "session_bridge_ack"]);
  assert.equal((bodies.session_bridge_prepare as Record<string, unknown>).intent_key, "transition-1");
  assert.equal((bodies.session_bridge_prepare as Record<string, unknown>).client_instance_id, "client-1");
  assert.equal((bodies.session_bridge_prepare as Record<string, unknown>).target_baseline_digest, digest("baseline"));
  assert.equal((bodies.session_bridge_ack as Record<string, unknown>).observed_digest, digest("applied"));
});

test("session bridge rejects invalid identity/digest and stale owner scope", async () => {
  const transport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: receipt })) }) };
  const client = new TeamSessionBridgeClient({ transport: () => transport, ownerScope: async () => scope(), assertOwnerScope: () => { throw new Error("team_owner_scope_stale"); } });
  await assert.rejects(client.read(receipt.intent_id), /team_owner_scope_stale/);
  await assert.rejects(client.acknowledge("bad-id", false), /team_bridge_id_invalid/);
  await assert.rejects(client.acknowledge(receipt.intent_id, true), /team_bridge_digest_invalid/);
  await assert.rejects(client.prepare({ intentKey: "transition-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", projectId: "project-1", teamId: "1", sessionId: "session-1", fromMode: "direct", toMode: "team", sourceReceiptId: "receipt-1", sourceDigest: "bad", historyDigest: digest("history"), targetBaselineDigest: digest("baseline") }), /team_bridge_digest_invalid/);
});

test("history import uses bridge control and preserves the raw history bytes", async () => {
  const historyRaw = '[ {"type":"message","content":"keep"} ]';
  const historyDigest = digest(historyRaw), bodies: Uint8Array[] = [];
  const transport = {
    teamContextCapabilities: async () => ["team-context/v1"],
    teamControl: async (request: any) => {
      assert.ok(["session_bridge_history_import", "session_bridge_history_read"].includes(request.action));
      assert.equal(request.bridgeId, receipt.intent_id);
      if (request.action === "session_bridge_history_import") bodies.push(request.body);
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: {
        import_id: "import-1", intent_id: receipt.intent_id, team_id: "1", project_id: "project-1", session_id: "session-1", source_thread_id: "thread-source", target_thread_id: "thread-target", client_instance_id: "client-1", workspace_id: "workspace-1", workspace_epoch: "epoch-1", source_digest: digest("source"), source_history_digest: historyDigest, history_digest: historyDigest, target_baseline_digest: digest("baseline"), history_bytes: Buffer.byteLength(historyRaw), state: "cached",
      } })) };
    },
  };
  const client = new TeamSessionBridgeClient({ transport: () => transport, ownerScope: async () => scope(), assertOwnerScope: () => {} });
  const result = await client.importHistory({ importId: "import-1", intentId: receipt.intent_id, teamId: "1", projectId: "project-1", sessionId: "session-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", sourceThreadId: "thread-source", targetThreadId: "thread-target", sourceDigest: digest("source"), sourceHistoryDigest: historyDigest, targetBaselineDigest: digest("baseline"), historyRaw });
  assert.equal(result.state, "cached");
  const body = JSON.parse(Buffer.from(bodies[0]).toString("utf8")) as Record<string, unknown>;
  assert.equal(body.history_raw, historyRaw);
  assert.equal("history" in body, false);
  const read = await client.readHistory({ importId: "import-1", intentId: receipt.intent_id, teamId: "1", projectId: "project-1", sessionId: "session-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", sourceThreadId: "thread-source", targetThreadId: "thread-target", sourceDigest: digest("source"), sourceHistoryDigest: historyDigest, targetBaselineDigest: digest("baseline"), historyRaw });
  assert.equal(read.state, "cached");
  const adapterRead = await client.historySnapshotPort().read({ importId: "import-1", intentId: receipt.intent_id, teamId: "1", projectId: "project-1", sessionId: "session-1", clientInstanceId: "client-1", workspaceId: "workspace-1", workspaceEpoch: "epoch-1", sourceThreadId: "thread-source", targetThreadId: "thread-target", sourceDigest: digest("source"), sourceHistoryDigest: historyDigest, targetBaselineDigest: digest("baseline"), historyRaw });
  assert.equal(adapterRead.state, "cached");
});
