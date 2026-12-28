import test from "node:test";
import assert from "node:assert/strict";
import { readTeamNativeSideHistory, type TeamNativeSideHistoryPorts } from "../src/team/team-native-side-history";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { NativeSideReceipt } from "../src/team/team-native-side-coordinator";

const scope: TeamOwnerScopeSnapshot = { accountScope: "a".repeat(64), generation: 1,
  owner: { authority: "https://example.test", answerUserId: "a", relayUserId: "1" } };
function row(overrides: Partial<NativeSideReceipt> = {}) {
  const reply = "助理完成\r\n<script>这是正文</script>\n", inputRaw = '[{"type":"text","text":"另问一件事\\n保留原文"}]';
  return { clientTurnId: "c".repeat(64), accountScope: scope.accountScope, threadId: "thread", parentRunId: "1".repeat(32),
    nativeTurnId: "turn", messageId: "user", admissionSequence: 1, state: "completed" as const,
    sideTurnId: "side", responseId: "resp", userMessageId: "side-user", assistantMessageId: "side-assistant",
    childRunId: "2".repeat(32), reply, replyDigest: teamBytesDigest(reply), completionScope: "turn" as const, ...overrides, inputRaw };
}
function ports(records = [row()]): TeamNativeSideHistoryPorts {
  return { ownerScope: async () => scope, assertScope: current => assert.equal(current, scope),
    readPage: (current, thread, before) => { assert.equal(current, scope); assert.equal(thread, "thread");
      assert.equal(before, undefined); return { records, olderThan: null }; } };
}
test("history preserves full content and IDs without fabricating native events or times", async () => {
  const result = await readTeamNativeSideHistory(ports(), { threadId: "thread" }, () => true);
  assert.equal(result.items[0].reply, row().reply);
  assert.equal(result.items[0].userMessageId, "side-user");
  assert.deepEqual(result.items[0].input, JSON.parse(row().inputRaw));
  assert.equal("createdAt" in result.items[0], false); assert.equal("accountScope" in result.items[0], false);
});
test("a pending record never exposes a stray incomplete reply", async () => {
  const result = await readTeamNativeSideHistory(ports([row({ state: "needs_recovery" })]), { threadId: "thread" }, () => true);
  assert.equal("reply" in result.items[0], false);
});
for (const overrides of [{ accountScope: "b".repeat(64) }, { threadId: "other" }, { replyDigest: "x" }, { completionScope: undefined },
  { reply: " ", replyDigest: teamBytesDigest(" ") }, { state: "unknown-invalid" as NativeSideReceipt["state"] }]) {
  test("wrong owner/thread or incomplete reply is rejected: " + JSON.stringify(overrides), async () => {
    await assert.rejects(readTeamNativeSideHistory(ports([row(overrides)]), { threadId: "thread" }, () => true));
  });
}
test("navigation or logout during async identity read prevents journal access", async () => {
  let current = true, accessed = false;
  const p = ports(); p.ownerScope = async () => { current = false; return scope; };
  p.readPage = () => { accessed = true; throw new Error("must not read"); };
  await assert.rejects(readTeamNativeSideHistory(p, { threadId: "thread" }, () => current), /view_changed/);
  assert.equal(accessed, false);
});
test("stale auth during the local read cannot return content", async () => {
  let checks = 0; const p = ports(); p.assertScope = () => { if (++checks === 2) throw new Error("owner changed"); };
  await assert.rejects(readTeamNativeSideHistory(p, { threadId: "thread" }, () => true), /owner changed/);
});
test("invalid cursor is rejected before owner lookup", async () => {
  const p = ports(); p.ownerScope = () => { throw new Error("must not lookup"); };
  await assert.rejects(readTeamNativeSideHistory(p, { threadId: "thread", before: 0 }, () => true), /cursor_invalid/);
});
