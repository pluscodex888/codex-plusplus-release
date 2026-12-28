import test from "node:test";
import assert from "node:assert/strict";
import { TeamProjectResidentController } from "../src/preload/team-project-resident";

test("resident controller observes a thread once and does not dispatch a model turn", async () => {
  const seen: string[] = [], states: string[] = [];
  const controller = new TeamProjectResidentController(async request => { seen.push(request.threadId); return { state: "inactive", reason: "low_activity" }; }, status => states.push(status?.state ?? "none"), 60_000);
  controller.setThread("thread-1");
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(seen, ["thread-1"]);
  assert.deepEqual(states, ["inactive"]);
  controller.dispose();
});

test("changing the session trigger invalidates a late resident observation", async () => {
  let finish!: (value: { state: "resident" }) => void;
  const states: string[] = [];
  const controller = new TeamProjectResidentController(() => new Promise(resolve => { finish = resolve; }), status => states.push(status?.state ?? "none"));
  controller.setThread("old"); controller.setThread("new"); finish({ state: "resident" });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(states, []);
  controller.dispose();
});

