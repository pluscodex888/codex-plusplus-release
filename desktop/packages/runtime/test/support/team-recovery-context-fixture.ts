import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../../src/team/team-context-protocol";

/** Real protocol shape; deliberately noncanonical bytes detect raw-hash bugs. */
export function recoveryContextFixture(input: { sessionId: string; clientInstanceId: string; workspaceId: string; workspaceEpoch: string }) {
  const handoffRaw = JSON.stringify({ state_epoch: "handoff-epoch", revision: 0,
    payload_digest: teamHandoffDigest('{"state_epoch":"handoff-epoch","revision":0}') });
  const envelope = JSON.stringify({ protocol_version: 1, session_id: input.sessionId, client_instance_id: input.clientInstanceId,
    workspace_id: input.workspaceId, workspace_epoch: input.workspaceEpoch, project_id: "project", project_key: "project", team_id: "1",
    branch_id: "native", client_turn_id: "turn", idempotency_key: "context", base_context_receipt_id: "", base_digest: "",
    history: { mode: "full", base_snapshot_id: "", items: [] }, constraints: [], file_context: [],
    handoff: { epoch: "handoff-epoch", revision: 0, content: handoffRaw, payload_digest: teamHandoffDigest(handoffRaw), file_digest: teamBytesDigest(handoffRaw) },
    workspace_manifest: {}, tools_capabilities: {}, capabilities_digest: teamBytesDigest(canonicalJSON({})), current_goal: "original goal" }, null, 2);
  return { envelope, digest: validateTeamContext(envelope).digest };
}
