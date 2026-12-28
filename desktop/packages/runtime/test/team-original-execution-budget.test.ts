import test from "node:test";
import assert from "node:assert/strict";
import { originalTeamRunBudget, originalTeamToolsCapabilities } from "../src/team/team-public-runtime";
import type { TeamPublicRunSourceSeed } from "../src/team/team-context-store";
import { TEAM_FLOW_CHECK_LANE } from "../src/team/team-flow-runtime";

function source():TeamPublicRunSourceSeed {
  return {identity:{accountScope:"a".repeat(64),workspaceId:"workspace",workspaceEpoch:"epoch",clientInstanceId:"client",
    threadId:"thread",nativeTurnId:"native-original",clientTurnId:"original",teamId:"1"},runId:"1".repeat(32),projectId:"2".repeat(32),
    nativeBaselineRaw:"[]",initialHistoryRaw:"[]",inputRaw:'[{"type":"text","text":"original goal"}]',
    initialContext:{rawBody:JSON.stringify({tools_capabilities:{protocol:"team-context/v1",tools:["read_file"]}}),
      receipt:{project_id:"2".repeat(32),context_receipt_id:"3".repeat(32)} as never},
    startBodyRaw:JSON.stringify({model:"team:1",context_receipt_id:"3".repeat(32),client_turn_id:"original",idempotency_key:"original",
      input:[{type:"text",text:"original goal"}],max_model_steps:12,max_cost_quota:50000})};
}

test("resume budget comes from the original sent bytes, with no new policy or allowance",()=>{
  const seed=source(),before=JSON.stringify(seed);
  assert.deepEqual(originalTeamRunBudget(seed),{maxModelSteps:12,maxCostQuota:50000});
  assert.equal(JSON.stringify(seed),before);
  const start=JSON.parse(seed.startBodyRaw!);start.budget_policy_version="original-policy";seed.startBodyRaw=JSON.stringify(start);
  assert.equal(originalTeamRunBudget(seed).policyVersion,"original-policy");
});
test("resume rejects changed source, original goal or malformed budget",()=>{
  for(const mutation of [
    (s:Record<string,unknown>)=>s.client_turn_id="other",
    (s:Record<string,unknown>)=>s.idempotency_key="other",
    (s:Record<string,unknown>)=>s.input=[{type:"text",text:"new goal"}],
    (s:Record<string,unknown>)=>s.max_model_steps=101,
    (s:Record<string,unknown>)=>s.max_cost_quota=0,
    (s:Record<string,unknown>)=>s.context_receipt_id="other",
  ]) {const seed=source(),body=JSON.parse(seed.startBodyRaw!);mutation(body);seed.startBodyRaw=JSON.stringify(body);
    assert.throws(()=>originalTeamRunBudget(seed),/team_original_resume_budget_invalid/);}
  const incomplete=source();delete incomplete.runId;
  assert.throws(()=>originalTeamRunBudget(incomplete),/source_incomplete/);
});
test("new client tools do not expand an original run's frozen capabilities",()=>{
  const seed=source(),frozen={protocol:"team-context/v1",tools:["read_file"]};
  const current={...frozen,tools:["read_file","write_file"],new_feature:{enabled:true},flow_check_lane:TEAM_FLOW_CHECK_LANE};
  const result=originalTeamToolsCapabilities(seed,frozen,current);
  assert.deepEqual(result,frozen);assert.notEqual(result,frozen);
  assert.throws(()=>originalTeamToolsCapabilities(seed,frozen,{...current,tools:["write_file"]}),/tool_unavailable/);
  assert.throws(()=>originalTeamToolsCapabilities(seed,{...frozen,tools:["write_file"]},current),/capabilities_changed/);
  assert.throws(()=>originalTeamToolsCapabilities(seed,frozen,{...current,protocol:"other"}),/capability_unavailable/);
});
