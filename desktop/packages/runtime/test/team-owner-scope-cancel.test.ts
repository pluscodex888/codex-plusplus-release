import assert from "node:assert/strict";
import test from "node:test";
import { TeamOwnerScopeSession } from "../src/team/team-owner-scope";
import type { TeamReadResponse } from "../src/team/team-read-protocol";

function fixture() {
  let complete!: (value: TeamReadResponse) => void;
  let calls = 0;
  const session = new TeamOwnerScopeSession();
  const transport = { teamRead: () => { calls++; return new Promise<TeamReadResponse>(r => { complete = r; }); } };
  const finish = () => complete({ status: 200, body: JSON.stringify({ success: true, data: {
    protocol: "team-read/v1", read_enabled: true, execution_enabled: false,
    owner_scope: { authority: "https://relay.example/v1", answer_user_id: "synthetic-owner", relay_user_id: "1" },
  } }) });
  return { session, transport, finish, calls: () => calls };
}

test("canceling a joined owner lookup settles that waiter before the shared read finishes", async () => {
  const f = fixture(), abort = new AbortController(), reason = new Error("caller canceled");
  const original = f.session.refresh(f.transport);
  let canceled: unknown;
  const joined = f.session.refresh(f.transport, "aiopentool-benefit", abort.signal)
    .then(() => { canceled = "incorrect success"; }, e => { canceled = e; });
  abort.abort(reason);
  try {
    await new Promise<void>(r => setImmediate(r));
    assert.equal(canceled, reason, "canceled waiter must not wait for another operation's read");
  } finally { f.finish(); await Promise.all([original, joined]); }
});

test("canceled coalesced waiter cannot receive success or cancel the other owner reader", async () => {
  const f = fixture(), abort = new AbortController(), reason = new Error("caller canceled");
  const original = f.session.refresh(f.transport);
  const joined = f.session.refresh(f.transport, "aiopentool-benefit", abort.signal);
  const result = joined.then(value => ({ value, error: undefined }), error => ({ value: undefined, error }));
  abort.abort(reason); f.finish();
  assert.equal((await result).error, reason);
  assert.equal(f.session.isCurrent(await original), true);
  assert.equal(f.calls(), 1, "no retry or duplicate authenticated request");
});

test("owner invalidation still rejects every joined waiter and cannot resurrect the snapshot", async () => {
  const f = fixture(), abort = new AbortController();
  const original = assert.rejects(f.session.refresh(f.transport), /stale/);
  const joined = assert.rejects(f.session.refresh(f.transport, "aiopentool-benefit", abort.signal), /stale/);
  f.session.invalidate(); f.finish(); await Promise.all([original, joined]);
  assert.equal(f.session.snapshot(), undefined); assert.equal(f.calls(), 1);
});
