import test from "node:test";
import assert from "node:assert/strict";
import { resolve } from "node:path";
import { TEAM_CLI_FINGERPRINTS, WINDOWS_TEAM_SCHEMA_FINGERPRINT, teamCLIForDigest, buildTeamTurnStart } from "../src/team/codex-team-agent-adapter";

test("owned CLI identity is distinct from the retained 911 desktop UI contract", () => {
  assert.equal(WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, "chatgpt-26.911.7940");
  assert.equal(TEAM_CLI_FINGERPRINTS.length, 2);
  assert.equal(teamCLIForDigest("0".repeat(64)), undefined);
  for (const profile of TEAM_CLI_FINGERPRINTS) {
    assert.equal(teamCLIForDigest(profile.executableSha256), profile);
    assert.notEqual(teamCLIForDigest(profile.executableSha256.slice(1)), profile);
    const turn = { threadId: "thread_original", model: "glm-5.3-flash", effort: "high", cwd: resolve("."),
      input: [{ type: "text", text: "中文 unchanged" }], approvalPolicy: "never", sandboxPolicy: { type: "readOnly" } };
    const request = buildTeamTurnStart(profile.fingerprintId, turn);
    assert.equal(request.threadId, turn.threadId);
    assert.deepEqual(request.input, turn.input);
    assert.deepEqual(request.sandboxPolicy, turn.sandboxPolicy);
    assert.equal(request.effort, "high");
    assert.throws(() => buildTeamTurnStart(profile.fingerprintId, { ...turn, permissions: "extra" }), /permission boundary/);
    assert.throws(() => buildTeamTurnStart("unregistered", turn), /not been verified/);
  }
  assert.deepEqual(TEAM_CLI_FINGERPRINTS[1].stdioArgs, ["--listen", "stdio://"]);
  assert.deepEqual(TEAM_CLI_FINGERPRINTS[0].stdioArgs, ["--stdio"]);
});
