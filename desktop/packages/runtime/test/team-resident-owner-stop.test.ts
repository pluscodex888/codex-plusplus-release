import assert from "node:assert/strict";
import { createServer } from "node:http";
import test, { type TestContext } from "node:test";
import { AiOpenToolBridgeSidecarClient } from "../src/aiopentool-bridge-sidecar";

function latch() {
  let release!: () => void;
  const ready = new Promise<void>(resolve => { release = resolve; });
  return { ready, release };
}

async function fixture(t: TestContext, delayRead = false, resetFails = false) {
  const readEntered = latch(), readReleased = latch(), resetEntered = latch(), resetReleased = latch();
  let reads = 0;
  const server = createServer(async (req, res) => {
    res.setHeader("Content-Type", "application/json");
    if (req.url === "/_codexpp/reset") {
      resetEntered.release(); await resetReleased.ready;
      res.statusCode = resetFails ? 503 : 200; res.end("{}"); return;
    }
    if (req.url === "/_codexpp/team/capabilities") { res.end('{"capabilities":[]}'); return; }
    if (req.url === "/_codexpp/team/read") {
      reads++; readEntered.release(); if (delayRead) await readReleased.ready;
      res.end(JSON.stringify({ success: true, data: { protocol: "team-read/v1", read_enabled: true,
        execution_enabled: false, owner_scope: { authority: "https://fixture.invalid/v1",
          answer_user_id: "fixture-owner", relay_user_id: "17" } } })); return;
    }
    res.statusCode = 404; res.end("{}");
  });
  await new Promise<void>(resolve => server.listen(0, "127.0.0.1", resolve));
  const address = server.address(); assert.ok(address && typeof address === "object");
  const client = () => new AiOpenToolBridgeSidecarClient({ teamContextEnabled: true,
    sidecar: { bridgeLocalEndpoint: async () => ({ host: "127.0.0.1", port: address.port, localToken: "fixture-only" }) } as never,
    baseURL: "https://fixture.invalid/v1", statePath: "fixture-state", keyFile: "fixture-key",
    deviceID: "fixture", clientVersion: "test", platform: "windows", route: () => ({ route: "direct" }) });
  t.after(async () => {
    readReleased.release(); resetReleased.release(); server.closeAllConnections();
    await new Promise<void>(resolve => server.close(() => resolve()));
  });
  return { client, readEntered, readReleased, resetEntered, resetReleased, reads: () => reads };
}

for (const resetFails of [false, true]) test(`resident stop invalidates cached owner before reset completes (reset failure=${resetFails})`, { timeout: 5000 }, async t => {
  const f = await fixture(t, false, resetFails), old = f.client();
  const owner = await old.teamAccountScope();
  const stopped = old.stopResident();
  const outcome = stopped.then(() => "ok", () => "failed");
  await f.resetEntered.ready;
  try {
    assert.equal(old.isTeamAccountScopeCurrent(owner), false);
    await assert.rejects(old.teamAccountScope(), /reset|stale/);
    assert.equal(f.reads(), 1, "stopped bridge must not start another owner lookup");
  } finally { f.resetReleased.release(); await outcome; }
  assert.equal(await outcome, resetFails ? "failed" : "ok");
  await old.stopResident();
  assert.equal(old.isTeamAccountScopeCurrent(owner), false);
  const next = f.client(), relogin = await next.teamAccountScope();
  assert.equal(relogin.accountScope, owner.accountScope, "same owner retains durable project partition");
  assert.equal(next.isTeamAccountScopeCurrent(relogin), true);
  assert.equal(next.isTeamAccountScopeCurrent(owner), false);
  assert.equal(old.isTeamAccountScopeCurrent(owner), false);
});

test("resident stop rejects a late owner lookup without resurrecting the snapshot", { timeout: 5000 }, async t => {
  const f = await fixture(t, true), client = f.client();
  const pending = client.teamAccountScope();
  const rejected = assert.rejects(pending, /reset|stale/).then(() => undefined, error => error);
  await f.readEntered.ready;
  const stopped = client.stopResident();
  f.readReleased.release(); f.resetReleased.release();
  await stopped; assert.equal(await rejected, undefined);
  await assert.rejects(client.teamAccountScope(), /reset|stale/);
  assert.equal(f.reads(), 1);
});
