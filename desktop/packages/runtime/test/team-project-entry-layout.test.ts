import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const source = readFileSync("packages/runtime/src/preload/team-project-entry.ts", "utf8");
const sideHistorySource = readFileSync("packages/runtime/src/preload/team-side-history.ts", "utf8");

test("team project entry is a right floating workspace control, independent of the composer geometry", () => {
  assert.match(source, /createElement\("aside"\)/);
  assert.match(source, /dataset\.codexppTeamProjectEntryBinding = "workspace-folder"/);
  assert.match(source, /position:fixed;right:0;top:90px;transform:translateX\(100%\)/);
  assert.match(source, /writing-mode:vertical-rl/);
  assert.match(source, /handle.textContent = "团队项目"/);
  assert.match(source, /root\.style\.transform = expanded \? "translateX\(0\)" : "translateX\(100%\)"/);
  assert.match(source, /window\.innerHeight <= 500 \? "45px" : "90px"/);
  assert.match(source, /background:#172033/);
  assert.match(source, /color:#334155/);
  assert.match(source, /cursor:pointer;color:#172033/);
  assert.match(source, /border:1px solid #55729e/);
  assert.doesNotMatch(source, /composer\.getBoundingClientRect/);
  assert.match(source, /document\.addEventListener\("visibilitychange", sync\)/);
  assert.match(source, /evaluateTeamProjectAssistantPolicy\(/);
  assert.match(source, /codexppTeamProjectResident/);
  assert.match(source, /codexppTeamProjectModelScheduling/);
  assert.match(source, /residentToggle.type = "checkbox"/);
  assert.match(source, /TEAM_PROJECT_RESIDENT_SETTING/);
});

test("the session remains a trigger/context key while workspace binding stays native", () => {
  assert.match(source, /TEAM_PROJECT_ENTRY_BINDING\)/);
  assert.match(source, /ipcRenderer\.invoke\(TEAM_PROJECT_ENTRY_OPEN, request\)/);
  assert.doesNotMatch(source, /cwd\s*:/);
  assert.match(source, /mode: "selected-project"/);
  assert.match(source, /binding\.workspace/);
  assert.match(source, /workspace \? \{ mode: "selected-project" \}/);
  assert.match(source, /const request: TeamProjectEntryRequest \| null = workspace \? \{ mode: "selected-project" \} : null/);
  assert.match(source, /data-app-action-sidebar-project-selected/);
  assert.match(source, /document\.addEventListener\("click", navigation, true\)/);
});

test("side history no longer reserves input-area space for the project control", () => {
  assert.doesNotMatch(sideHistorySource, /data-codexpp-team-project-entry/);
  assert.match(sideHistorySource, /window\.innerHeight - rect\.top \+ 12/);
});
