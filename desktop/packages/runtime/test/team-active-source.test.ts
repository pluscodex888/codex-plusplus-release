import { test } from "node:test";
import assert from "node:assert/strict";
import type { AiOpenToolBridgeClientLike } from "../src/aiopentool-bridge-sidecar";
import { TeamActiveSourceGuard, type TeamActiveSource } from "../src/team/team-active-source";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamControlRequest, TeamControlResponse } from "../src/team/team-control-protocol";
import type { TeamDispatchRequest } from "../src/team/team-dispatch-protocol";
import type { TeamReadResponse } from "../src/team/team-read-protocol";

const active: TeamActiveSource = { source: "aiopentool-benefit", provider: "relay", benefitRelay: true };
const controlRequest: TeamControlRequest = { action: "run_get", runId: "a".repeat(32) };
const dispatchRequest: TeamDispatchRequest = {
  action: "watch", runId: "a".repeat(32), sessionId: "session", workspaceEpoch: "epoch", runVersion: "1", workerEpoch: "1",
};
const controlResult: TeamControlResponse = { status: 200, body: new TextEncoder().encode('{"accepted":true}') };
const readResult: TeamReadResponse = { status: 200, body: '{"success":true}' };

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

function fixture(initial: TeamActiveSource = active) {
  let state = { ...initial };
  const calls: string[] = [];
  const signals: (AbortSignal | null | undefined)[] = [];
  const scope: TeamOwnerScopeSnapshot = Object.freeze({
    owner: Object.freeze({ authority: "https://fixture.invalid", answerUserId: "answer-user", relayUserId: "42" }),
    accountScope: "stable-owner-partition", generation: 7,
  });
  // These model durable data owned elsewhere. Source changes must not mutate it.
  const history = [{ callId: "original-call", content: "original-history" }];
  const outbox = [{ operationId: "original-operation", state: "unknown", facts: "retain-for-reconciliation" }];
  const client: AiOpenToolBridgeClientLike = {
    async teamAccountScope(signal) { calls.push("owner"); signals.push(signal); return scope; },
    isTeamAccountScopeCurrent(candidate) { return candidate === scope; },
    async teamRead(_resource, _teamId, signal) { calls.push("read"); signals.push(signal); return readResult; },
    async teamContextCapabilities() { calls.push("capabilities"); return ["team-context/v1"]; },
    async teamControl(_request, signal) { calls.push("control"); signals.push(signal); return controlResult; },
    async teamDispatch(_request, signal) { calls.push("dispatch"); signals.push(signal); return controlResult; },
    async fetch(path, init) { calls.push(`fetch:${path}`); signals.push(init.signal); return new Response("ordinary-or-team-result"); },
    async startResident() { calls.push("startResident"); },
    async stopResident() { calls.push("stopResident"); },
    hasActiveRequests() { return false; },
    clear() { calls.push("clear"); history.length = 0; outbox.length = 0; },
  };
  const guard = new TeamActiveSourceGuard(() => state);
  const switchSource = (next: TeamActiveSource) => { guard.invalidate(); state = { ...next }; };
  const externalSourceWrite = (next: TeamActiveSource) => { state = { ...next }; };
  return { client, scope, calls, signals, guard, switchSource, externalSourceWrite, history, outbox };
}

for (const state of [
  { source: "zhipu", provider: "zhipu", benefitRelay: false },
  { source: "native", provider: "native", benefitRelay: false },
  { source: "openai", provider: "openai", benefitRelay: false },
  { source: "relay-plain", provider: "relay", benefitRelay: false },
  { source: "aiopentool-benefit", provider: "zhipu", benefitRelay: true },
  { source: "aiopentool-benefit", provider: "relay", benefitRelay: false },
]) {
  test(`team source refuses ${state.source}/${state.provider}/${state.benefitRelay} despite saved owner`, () => {
    const f = fixture(state);
    assert.equal(f.guard.isActive(), false);
    assert.throws(() => f.guard.wrap(f.client), /team_aiopentool_required/);
    assert.deepEqual(f.calls, []);
    assert.equal(f.client.isTeamAccountScopeCurrent?.(f.scope), true);
  });
}

test("active team wrappers share stable scope identity without changing original owner or partition", async () => {
  const f = fixture();
  const a = f.guard.wrap(f.client), b = f.guard.wrap(f.client);
  assert.equal(a, b);
  const [first, second] = await Promise.all([a.teamAccountScope!(), b.teamAccountScope!()]);
  assert.equal(first, second);
  assert.notEqual(first, f.scope);
  assert.deepEqual(first, f.scope);
  assert.equal(Object.isFrozen(first), true);
  assert.equal(a.isTeamAccountScopeCurrent!(first), true);
  assert.equal(a.isTeamAccountScopeCurrent!(f.scope), false);
  assert.equal(f.client.isTeamAccountScopeCurrent!(f.scope), true);
  assert.deepEqual(await a.teamContextCapabilities!(), ["team-context/v1"]);
  assert.equal(await a.teamControl!(controlRequest), controlResult);
  assert.equal(await a.teamDispatch!(dispatchRequest), controlResult);
});

test("switch away and back permanently rejects the old bridge and scope, preserving history and unknown facts", async () => {
  const f = fixture(), old = f.guard.wrap(f.client);
  const scope = await old.teamAccountScope!();
  const durableBefore = JSON.stringify([f.history, f.outbox]);
  f.switchSource({ source: "zhipu", provider: "zhipu", benefitRelay: false });
  assert.equal(old.isTeamAccountScopeCurrent!(scope), false);
  await assert.rejects(old.teamControl!(controlRequest), /team_aiopentool_required/);
  f.switchSource(active);
  const callsBefore = f.calls.length;
  await assert.rejects(old.teamAccountScope!(), /team_model_source_changed/);
  await assert.rejects(old.teamControl!(controlRequest), /team_model_source_changed/);
  await assert.rejects(old.teamDispatch!(dispatchRequest), /team_model_source_changed/);
  await assert.rejects(old.fetch("/v1/responses", {}), /team_model_source_changed/);
  assert.equal(f.calls.length, callsBefore, "old authorization must not send or retry");
  const fresh = f.guard.wrap(f.client), freshScope = await fresh.teamAccountScope!();
  assert.notEqual(fresh, old);
  assert.notEqual(freshScope, scope);
  assert.equal(freshScope.accountScope, scope.accountScope);
  assert.equal(fresh.isTeamAccountScopeCurrent!(scope), false);
  assert.equal(fresh.isTeamAccountScopeCurrent!(freshScope), true);
  assert.equal(JSON.stringify([f.history, f.outbox]), durableBefore);
  assert.equal(f.calls.includes("clear"), false);
});

test("replacing the underlying bridge revokes old leases even while source selection remains active", async () => {
  const f = fixture(), replacement = fixture(), old = f.guard.wrap(f.client);
  const oldScope = await old.teamAccountScope!();
  const fresh = f.guard.wrap(replacement.client);
  assert.equal(f.signals[0]?.aborted, true);
  assert.equal(old.isTeamAccountScopeCurrent!(oldScope), false);
  await assert.rejects(old.teamControl!(controlRequest), /team_model_source_changed/);
  assert.deepEqual(f.calls, ["owner"]);
  const newScope = await fresh.teamAccountScope!();
  assert.equal(fresh.isTeamAccountScopeCurrent!(newScope), true);
  assert.equal(fresh.isTeamAccountScopeCurrent!(oldScope), false);
  assert.equal(f.client.isTeamAccountScopeCurrent!(f.scope), true);
});

test("observing an externally changed inactive source revokes leases before a later active selection", async () => {
  const f = fixture(), old = f.guard.wrap(f.client);
  const oldScope = await old.teamAccountScope!();
  f.externalSourceWrite({ source: "relay-plain", provider: "relay", benefitRelay: false });
  assert.equal(f.guard.isActive(), false);
  assert.equal(f.signals[0]?.aborted, true);
  f.externalSourceWrite(active);
  assert.equal(f.guard.isActive(), true);
  assert.equal(old.isTeamAccountScopeCurrent!(oldScope), false);
  await assert.rejects(old.fetch("/v1/responses", {}), /team_model_source_changed/);
  assert.deepEqual(f.calls, ["owner"]);
  const fresh = f.guard.wrap(f.client);
  assert.equal(fresh.isTeamAccountScopeCurrent!(await fresh.teamAccountScope!()), true);
});

for (const method of ["owner", "read", "capabilities", "control", "dispatch"] as const) {
  test(`pending ${method} result is rejected after away/back instead of granting new work`, async () => {
    const f = fixture();
    const gate = deferred<void>();
    let entered = 0;
    const hold = async <T>(result: T, signal?: AbortSignal) => { entered++; f.signals.push(signal); await gate.promise; return result; };
    f.client.teamAccountScope = (signal) => hold(f.scope, signal);
    f.client.teamRead = (_resource, _teamId, signal) => hold(readResult, signal);
    f.client.teamContextCapabilities = () => hold(["team-context/v1"]);
    f.client.teamControl = (_request, signal) => hold(controlResult, signal);
    f.client.teamDispatch = (_request, signal) => hold(controlResult, signal);
    const old = f.guard.wrap(f.client);
    const pending = method === "owner" ? old.teamAccountScope!()
      : method === "read" ? old.teamRead!("capabilities")
      : method === "capabilities" ? old.teamContextCapabilities!()
      : method === "control" ? old.teamControl!(controlRequest) : old.teamDispatch!(dispatchRequest);
    assert.equal(entered, 1);
    const rejected = assert.rejects(pending, /team_model_source_changed/);
    f.switchSource({ source: "zhipu", provider: "zhipu", benefitRelay: false });
    f.switchSource(active);
    if (method !== "capabilities") assert.equal(f.signals[0]?.aborted, true);
    gate.resolve();
    await rejected;
    assert.equal(entered, 1, "a stale result must not be transparently retried");
  });
}

for (const path of ["/v1/responses", "/v1/images/generations"]) {
  test(`in-flight ${path} receives abort and cannot produce a new result after source change`, async () => {
    const f = fixture();
    let calls = 0;
    f.client.fetch = (_path, init) => new Promise<Response>((_resolve, reject) => {
      calls++;
      const signal = init.signal;
      assert.ok(signal);
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
    const pending = f.guard.wrap(f.client).fetch(path, {});
    const rejected = assert.rejects(pending, /team_model_source_changed/);
    f.switchSource({ source: "native", provider: "native", benefitRelay: false });
    await rejected;
    assert.equal(calls, 1);
  });
}

test("late fetch response from a transport ignoring abort is cancelled and never accepted", async () => {
  const f = fixture(), pendingResponse = deferred<Response>();
  let cancelled = 0;
  f.client.fetch = () => pendingResponse.promise;
  const pending = f.guard.wrap(f.client).fetch("/v1/responses", {});
  const rejected = assert.rejects(pending, /team_model_source_changed/);
  f.switchSource({ source: "zhipu", provider: "zhipu", benefitRelay: false });
  f.switchSource(active);
  pendingResponse.resolve(new Response(new ReadableStream({ cancel() { cancelled++; } })));
  await rejected;
  assert.equal(cancelled, 1);
});

test("caller abort is retained and ordinary original client remains usable after team invalidation", async () => {
  const f = fixture(), caller = new AbortController();
  const proxy = f.guard.wrap(f.client);
  await proxy.fetch("/v1/responses", { signal: caller.signal });
  const combined = f.signals[0];
  assert.ok(combined);
  caller.abort(new Error("caller-cancelled"));
  assert.equal(combined.aborted, true);
  assert.equal(combined.reason.message, "caller-cancelled");
  const durableBefore = JSON.stringify([f.history, f.outbox]);
  f.switchSource({ source: "zhipu", provider: "zhipu", benefitRelay: false });
  assert.equal(await (await f.client.fetch("/v1/responses", {})).text(), "ordinary-or-team-result");
  assert.equal(f.client.isTeamAccountScopeCurrent!(f.scope), true);
  assert.equal(f.calls.includes("clear"), false);
  assert.equal(f.calls.includes("stopResident"), false);
  assert.equal(JSON.stringify([f.history, f.outbox]), durableBefore);
});
