import test from "node:test";
import assert from "node:assert/strict";
import { request } from "node:http";
import { TeamOwnedProvider } from "../src/team/team-owned-provider";

test("budget decision wait followed by local HTTP disconnect never forwards a late ready request", { timeout: 5000 }, async () => {
  let entered!: () => void, release!: () => void, aborted!: () => void, forwards = 0;
  const ready = new Promise<void>(resolve => { entered = resolve; }), stopped = new Promise<void>(resolve => { aborted = resolve; });
  const gate = new Promise<void>(resolve => { release = resolve; });
  const provider = new TeamOwnedProvider({ grant: { run_id: "run", task_id: "task", grant_id: "grant", grant_token: "synthetic",
    client_instance_id: "client", model: "fixture", reasoning_effort: "low", bundle_digest: "a".repeat(64) }, tools: [],
    assertAuthority() {}, nextStepIdempotencyKey: () => "new-key", beforeForward: async (_body, signal) => {
      signal.addEventListener("abort", aborted, { once: true }); entered(); await gate;
    }, forward: async () => { forwards++; throw Error("remote model forbidden"); } });
  try {
    const base = await provider.listen();
    const http = request(base + "/responses", { method: "POST", headers: { authorization: "Bearer " + provider.token } });
    http.on("error", () => {});
    http.end(JSON.stringify({ model: "fixture", reasoning: { effort: "low" }, stream: true, input: [] }));
    await ready; http.destroy(); await stopped; release(); await provider.join();
    assert.equal(forwards, 0);
  } finally { release(); provider.close(); await provider.join(); }
});
