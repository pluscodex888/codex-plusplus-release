import test from "node:test";
import assert from "node:assert/strict";
import { TeamSideHistoryController } from "../src/preload/team-side-history-controller";
import type { TeamSideHistoryPage, TeamSideHistoryRequest } from "../src/team/team-side-history-contract";
const page = (threadId: string, sequences = [1], olderThan: number | null = null): TeamSideHistoryPage => ({ threadId, olderThan,
  items: sequences.map(sequence => ({ id: "id-" + sequence, sequence, nativeTurnId: "main", userMessageId: "u" + sequence,
    assistantMessageId: "a" + sequence, state: "queued", input: [{ type: "text", text: "request " + sequence }] })) });
function fixture() {
  const requests: Array<{ request: TeamSideHistoryRequest; resolve: (page: TeamSideHistoryPage | null) => void }> = [];
  let visible: TeamSideHistoryPage | null = null;
  const controller = new TeamSideHistoryController(request => new Promise(resolve => requests.push({ request, resolve })), value => visible = value);
  return { requests, controller, get visible() { return visible; } };
}
const tick = () => new Promise<void>(resolve => setImmediate(resolve));
test("late response from old thread cannot show in newly selected thread", async () => {
  const f = fixture(); f.controller.select("old"); f.controller.select("new");
  f.requests[1].resolve(page("new")); await tick(); f.requests[0].resolve(page("old")); await tick();
  assert.equal(f.visible?.threadId, "new");
});
test("same-thread account switch clears old content and ignores old response", async () => {
  const f = fixture(); f.controller.select("thread"); f.controller.reset(); f.controller.select("thread");
  f.requests[0].resolve(page("thread")); await tick(); assert.equal(f.visible, null);
  f.requests[1].resolve(page("thread", [2])); await tick(); assert.equal(f.visible?.items[0].sequence, 2);
});
test("overlapping refresh cannot replace completed result with old pending state", async () => {
  const f = fixture(); f.controller.select("thread"); const updated = f.controller.refresh();
  const completed = page("thread"); completed.items[0].state = "completed"; completed.items[0].reply = "done";
  f.requests[1].resolve(completed); await updated; f.requests[0].resolve(page("thread")); await tick();
  assert.equal(f.visible?.items[0].reply, "done");
});
test("loaded older pending messages are re-read when work completes outside newest page", async () => {
  const f = fixture(); f.controller.select("thread"); f.requests[0].resolve(page("thread", [11, 12], 11)); await tick();
  const older = f.controller.older(); f.requests[1].resolve(page("thread", [1, 2])); await older;
  const refresh = f.controller.refresh(); f.requests[2].resolve(page("thread", [11, 12], 11)); await tick();
  const oldCompleted = page("thread", [1, 2]); oldCompleted.items[0].state = "completed"; oldCompleted.items[0].reply = "older answer";
  assert.equal(f.requests[3].request.before, 11); f.requests[3].resolve(oldCompleted); await refresh;
  assert.equal(f.visible?.items[0].reply, "older answer"); assert.deepEqual(f.visible?.items.map(item => item.sequence), [1, 2, 11, 12]);
});
test("older-page response arriving across navigation is ignored", async () => {
  const f = fixture(); f.controller.select("thread"); f.requests[0].resolve(page("thread", [11], 11)); await tick();
  const older = f.controller.older(); f.controller.select("other"); f.requests[1].resolve(page("thread", [1])); await older;
  assert.equal(f.visible, null); f.requests[2].resolve(page("other")); await tick(); assert.equal(f.visible?.threadId, "other");
});
