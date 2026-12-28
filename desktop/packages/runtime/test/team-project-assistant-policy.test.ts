import test from "node:test";
import assert from "node:assert/strict";
import {
  evaluateTeamProjectAssistantPolicy,
  TEAM_PROJECT_ASSISTANT_RECENT_PROGRESS_MS,
} from "../src/team/team-project-assistant-policy";

const base = {
  projectId: "project",
  workspaceFolder: "D:/workspace",
  lastBusinessProgressAtMs: 1_000,
  requestsLastHour: 10,
  nowMs: 1_000 + TEAM_PROJECT_ASSISTANT_RECENT_PROGRESS_MS,
};

test("recent project progress enables a read-only resident status check at the request floor", () => {
  assert.deepEqual(evaluateTeamProjectAssistantPolicy(base), {
    bound: true, recentProgress: true, resident: true, inspectAllowed: true,
    modelSchedulingAllowed: false, readOnly: true, reason: "resident",
  });
});

test("low request volume never starts inspection or model scheduling", () => {
  const policy = evaluateTeamProjectAssistantPolicy({ ...base, requestsLastHour: 9 });
  assert.equal(policy.resident, true);
  assert.equal(policy.inspectAllowed, false);
  assert.equal(policy.modelSchedulingAllowed, false);
  assert.equal(policy.reason, "request_floor");
});

test("stale or unbound projects do not become resident", () => {
  for (const snapshot of [
    { ...base, projectId: null },
    { ...base, workspaceFolder: null },
    { ...base, lastBusinessProgressAtMs: base.nowMs - TEAM_PROJECT_ASSISTANT_RECENT_PROGRESS_MS - 1 },
    { ...base, lastBusinessProgressAtMs: null },
  ]) {
    const policy = evaluateTeamProjectAssistantPolicy(snapshot);
    assert.equal(policy.resident, false);
    assert.equal(policy.inspectAllowed, false);
    assert.equal(policy.modelSchedulingAllowed, false);
  }
});

test("project pause is explicit and default remains enabled", () => {
  assert.equal(evaluateTeamProjectAssistantPolicy(base).resident, true);
  const paused = evaluateTeamProjectAssistantPolicy({ ...base, enabled: false });
  assert.equal(paused.resident, false);
  assert.equal(paused.inspectAllowed, false);
  assert.equal(paused.reason, "paused");
});
