import test from "node:test";
import assert from "node:assert/strict";
import { createTranscriptRecoveryController, installTranscriptRecoveryPage } from "../src/preload/transcript-recovery";

function fixture(initial = "error", fails = 0) {
  let state = initial, clock = 1000, mounts = 0, disposed = 0, subscriptions = 0;
  const timers = new Map<number, () => void>(), listeners = new Set<() => void>();
  const events: { event: string; detail: Record<string, unknown> }[] = [];
  let rows: number[] = [], nextTimer = 0;
  const set = (s: string) => { state = s; for (const fn of [...listeners]) fn(); };
  const controller = createTranscriptRecoveryController({
    read: () => state,
    subscribe: fn => { subscriptions++; listeners.add(fn); return () => { subscriptions--; listeners.delete(fn); }; },
    mount: () => {
      mounts++; set("loading");
      if (mounts <= fails) set("error");
      else { rows = Array.from({ length: 15 }, (_, i) => i); set("ready"); }
      return () => { disposed++; };
    },
    report: (event, detail) => events.push({ event, detail }), now: () => clock,
    schedule: fn => { const id = ++nextTimer; timers.set(id, fn); return id; },
    cancel: id => { timers.delete(id as number); },
  });
  return { controller, set, events, timers,
    flush() { const batch = [...timers.values()]; timers.clear(); for (const fn of batch) fn(); },
    advance(ms: number) { clock += ms; },
    snapshot: () => ({ state, mounts, disposed, subscriptions, rows: rows.length }),
  };
}
test("an errored blank transcript recovers the native snapshot without model APIs", () => {
  const f = fixture(); assert.equal(f.snapshot().rows, 0);
  f.flush(); assert.deepEqual(f.snapshot(), { state: "ready", mounts: 1, disposed: 0, subscriptions: 1, rows: 15 });
  f.set("error"); f.flush(); assert.equal(f.snapshot().mounts, 2); assert.equal(f.snapshot().disposed, 1);
  f.controller.stop(); assert.equal(f.snapshot().disposed, 2); assert.equal(f.snapshot().subscriptions, 0);
});
test("healthy and unavailable connections never trigger transcript remounts", () => {
  for (const state of ["ready", "cached", "loading", "missing", "unavailable"]) {
    const f = fixture(state); f.flush(); assert.equal(f.snapshot().mounts, 0); f.controller.stop();
  }
});
test("route departure cancels recovery and leaves no live listener", () => {
  const f = fixture(); f.controller.stop(); f.flush();
  assert.equal(f.snapshot().mounts, 0); assert.equal(f.snapshot().subscriptions, 0); assert.equal(f.timers.size, 0);
});
test("repeated malformed snapshots stop after three attempts and allow explicit retry", () => {
  const f = fixture("error", 3);
  for (let i = 0; i < 5; i++) f.flush();
  assert.equal(f.snapshot().mounts, 3); assert.equal(f.timers.size, 0);
  assert.equal(f.events.filter(e => e.event === "exhausted").length, 1);
  f.controller.retry(); assert.equal(f.snapshot().state, "ready"); assert.equal(f.snapshot().mounts, 4);
  f.controller.stop(); assert.equal(f.snapshot().disposed, 4);
});
test("duplicate notifications do not create concurrent recovery subscriptions", () => {
  const f = fixture(); for (let i = 0; i < 20; i++) f.set("error");
  assert.equal(f.timers.size, 1); f.flush(); assert.equal(f.snapshot().mounts, 1); f.controller.stop();
});
test("native recovery before the scheduled callback prevents an unnecessary remount", () => {
  const f = fixture(); f.set("ready"); f.flush(); assert.equal(f.snapshot().mounts, 0); f.controller.stop();
});
test("a later independent display error can recover after the rate window", () => {
  const f = fixture(); f.flush(); f.set("error"); f.flush(); f.set("error"); f.flush();
  f.advance(61_000); f.set("error"); f.flush(); assert.equal(f.snapshot().mounts, 4); assert.equal(f.snapshot().state, "ready"); f.controller.stop();
});
test("cold home page waits for the lazy native transcript selector instead of disabling recovery", async () => {
  const previous = { window: (globalThis as any).window, document: (globalThis as any).document, MutationObserver: (globalThis as any).MutationObserver };
  const page = new EventTarget() as any;
  const native: any = {}; let el: any = null, callback = () => {}, subscriptions = 0;
  const root = {};
  (globalThis as any).window = page;
  (globalThis as any).document = { scripts: [{ src: "app://-/assets/index-3a69263d0918.js" }], getElementById: (id: string) => id === "root" ? root : null, querySelector: () => el, body: root };
  (globalThis as any).MutationObserver = class { constructor(fn: () => void) { callback = fn; } observe() {} disconnect() {} };
  try {
    assert.equal((await installTranscriptRecoveryPage(createTranscriptRecoveryController, async () => native))?.status, "installed");
    assert.ok(page["codexpp.transcript-recovery.v1"]);
    const binding = { atom: { onMount: () => () => {} }, store: { set() {} }, get: () => "ready", subscribe: () => { subscriptions++; return () => { subscriptions--; }; } };
    native.ctt = { resolve: () => binding };
    function AM() {} function bM() {}
    el = { __reactFiberFixture: { type: AM, memoizedProps: { conversationId: "thread-A", hostId: "local" }, child: { type: bM, memoizedState: { memoizedState: { current: { node: {}, chain: {} } } } } } };
    callback(); await new Promise(resolve => setTimeout(resolve, 250));
    assert.equal(subscriptions, 1);
    page["codexpp.transcript-recovery.v1"].stop(); assert.equal(subscriptions, 0);
  } finally { Object.assign(globalThis, previous); }
});
