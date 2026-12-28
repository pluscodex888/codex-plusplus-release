import test from "node:test";
import assert from "node:assert/strict";
import { encodeTeamControl, validateTeamControl, type TeamControlRequest } from "../src/team/team-control-protocol";
import { typedTeamClient } from "../src/team/team-control-client";

test("project selection preserves fixed controls and rejects execution selectors", async () => {
  const id = "85f6a011239ce3fd53df4b9a2ae16b35", sent: TeamControlRequest[] = [];
  const client = typedTeamClient({ teamContextCapabilities: async () => ["team-project-metadata/v1"],
    teamControl: async request => { sent.push(request); return {status:409,body:Buffer.from('{"error":{"code":"team_workspace_mismatch"}}')}; } });
  for (const action of ["project_list","project_workspace_bind"] as const) {
    const body=Buffer.from(action === "project_list" ? '{ "limit": 20, "cursor": "" }' : '{ "confirm_binding": true }');
    const request: TeamControlRequest={action,body,...(action === "project_workspace_bind" ? {projectId:id} : {})};
    assert.ok(encodeTeamControl(request).byteLength>body.byteLength);
    const response=await client(action,body,action === "project_workspace_bind" ? {projectId:id}:{});
    assert.equal(response.status,409); assert.equal(sent.at(-1)?.body,body);
    for (const selector of ["runId","candidateId","taskId","artifactId","bridgeId","contextReceiptId"]) {
      assert.throws(()=>validateTeamControl({...request,[selector]:id}));
    }
    assert.throws(()=>validateTeamControl({...request,afterSequence:"1"}));
    assert.throws(()=>validateTeamControl({...request,body:Buffer.alloc(4097)}));
    assert.throws(()=>validateTeamControl({...request,body:undefined}));
    assert.throws(()=>validateTeamControl({...request,projectId:action === "project_list" ? id : "../other"}));
  }
  assert.equal(sent.length,2,"a conflict is returned, not retried or converted into adoption");
});
