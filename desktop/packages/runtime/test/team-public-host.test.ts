import { test } from "node:test";
import assert from "node:assert/strict";
import { createPublicTeamHostAdapter } from "../src/team/team-public-host";
import { RELEASE_TEAM_POLICY, resolveTeamReleaseGates } from "../src/team/team-release-policy";
import type { PublicTeamTurnInput, PreparedPublicTeamTurn } from "../src/team/public-team-turn-adapter";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

const owner: TeamOwnerScopeSnapshot = { accountScope: "fixture-owner", generation: 1,
  owner: { authority: "https://fixture.invalid", answerUserId: "fixture", relayUserId: "1" } };
const input = (model = "team:fixture"): PublicTeamTurnInput => ({ request: { model, stream: true },
  rawBody: JSON.stringify({ model, stream: true }), compact: false, signal: new AbortController().signal });

test("closed production policy prevents shared host owner, transport and runtime access", async () => {
  const gates = resolveTeamReleaseGates(RELEASE_TEAM_POLICY, {
    CODEXPP_TEAM_CONTEXT_ENABLED: "true", CODEXPP_TEAM_DISPATCH_ENABLED: "true",
    CODEXPP_TEAM_NATIVE_SIDE_ENABLED: "true", CODEXPP_TEAM_EXECUTION_ENABLED: "true",
  }, "win32");
  let bridges = 0, runtimes = 0;
  const adapter = createPublicTeamHostAdapter({ gates,
    bridge: () => { bridges++; throw Error("closed host must not resolve owner or transport"); },
    runtime: () => { runtimes++; throw Error("closed host must not prepare a runtime"); } });
  const primary = await adapter.handle(input());
  const side = await adapter.handleSideTurn({ threadId: "thread", parentRunId: "a".repeat(32),
    messageId: "message", input: [], signal: new AbortController().signal });
  for (const response of [primary, side]) {
    assert.ok(response); assert.equal(response.status, 503);
    assert.equal((await response.json()).error.code, "team_runtime_capabilities_missing");
  }
  assert.equal(bridges, 0); assert.equal(runtimes, 0);
});

test("shared enabled host rejects copied preparation fields before sending any control", async () => {
  let prepares = 0, owners = 0, negotiations = 0, controls = 0, closes = 0;
  const forged: PreparedPublicTeamTurn = { context: { action: "project_adopt", body: Buffer.from("{}") },
    startBody: () => Buffer.from("{}"), projectEvents: () => ({ sse: "", terminal: true }),
    close: () => { closes++; } };
  const adapter = createPublicTeamHostAdapter({ gates: { context: true, nativeSide: true, execution: true },
    runtime: () => ({ prepare: async () => { prepares++; return forged; },
      prepareSideTurn: async () => { prepares++; return forged; } }),
    bridge: () => ({ teamAccountScope: async () => { owners++; return owner; },
      isTeamAccountScopeCurrent: candidate => candidate === owner,
      teamContextCapabilities: async () => { negotiations++; return ["team-context/v1"]; },
      teamControl: async () => { controls++; throw Error("a copied object is not a runtime proof"); } }) });
  const response = await adapter.handle(input());
  assert.ok(response); assert.equal(response.status, 503);
  assert.equal((await response.json()).error.code, "team_runtime_capabilities_missing");
  assert.equal(prepares, 1); assert.equal(owners, 1); assert.equal(negotiations, 1);
  assert.equal(controls, 0); assert.equal(closes, 1);
});

test("ordinary model input stays outside shared Team host with no native or bridge access", async () => {
  for (const context of [false, true]) {
    const adapter = createPublicTeamHostAdapter({ gates: { context, nativeSide: context, execution: context },
      runtime: () => { throw Error("ordinary model must not enter Team preparation"); },
      bridge: () => { throw Error("ordinary model must not resolve Team owner or transport"); } });
    for (const model of ["gpt-6-astra", "glm-5.3-flash"]) assert.equal(await adapter.handle(input(model)), null);
  }
});
