import { parse } from "protobufjs";
import { isTeamSessionBridgeId } from "./team-session-bridge-id";
import { parseTeamJSON, teamIdentifier } from "./team-context-protocol";

export { TEAM_CONTEXT_PROTOCOL } from "./team-model-metadata";
export const TEAM_CONTROL_METHOD = 82;
export const TEAM_RESULT_RECOVERY_PROTOCOL = "team-result-recovery/v1";
export const TEAM_PROJECT_METADATA_PROTOCOL = "team-project-metadata/v1";
export function isTeamProjectMetadataAction(action: string): boolean {
  return action === "project_capabilities" || action === "project_list" || action === "project_workspace_bind" || action === "project_resident_setting";
}
export function isTeamResultRecoveryAction(action: string): boolean {
  return action === "recovery_capabilities" || action === "run_get" || action === "operation_result";
}
export const TEAM_CONTROL_CANCEL_METHOD = 83;
export const TEAM_CONTROL_BODY_LIMIT = 4 * 1024 * 1024;
export const TEAM_CONTROL_PAYLOAD_LIMIT = TEAM_CONTROL_BODY_LIMIT + 137;
export const TEAM_VISUAL_DESIGN_MANIFEST_LIMIT = 64 * 1024;
export const TEAM_VISUAL_DISPLAY_BODY_LIMIT = 32768;
export const TEAM_COMMAND_RUNTIME_REGISTRATION_BODY_LIMIT = 32768;
export const TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL = "team-handoff-ack-recovery/v1";
export const TEAM_HANDOFF_ACK_VALIDATION_PROTOCOL = "team-handoff-ack-validation/v1";
export const TEAM_TASK_BUDGET_RECOVERY_PROTOCOL = "team-task-budget-recovery/v1";
export const TEAM_TASK_BUDGET_RECOVERY_BODY_LIMIT = 8192;
export const TEAM_CONTROL_ACTIONS = ["project_capabilities", "recovery_capabilities", "project_adopt", "project_context", "project_list", "project_workspace_bind", "project_resident_setting", "context_receipt_read", "run_start", "evaluation_run_start", "run_lookup", "run_get", "run_events", "run_waits_get", "run_flow_checks_get", "run_cancel", "handoff_ack", "handoff_ack_recover", "handoff_ack_validate", "handoff_visual_recovery_get", "handoff_visual_recovery_record", "grant_issue", "operation_admit", "operation_begin", "operation_start_read", "operation_result", "run_reconcile", "role_result", "role_bundle_get", "image_artifact_ack", "session_bridge_prepare", "session_bridge_read", "session_bridge_ack", "session_bridge_history_import", "session_bridge_history_read", "visual_design_candidate_register", "visual_design_candidate_get", "visual_design_candidate_sources_get", "visual_design_candidates_list", "visual_display_challenge_create", "visual_display_receipt_record", "visual_decision_submit", "visual_decision_get", "visual_decision_lookup", "visual_decision_revoke", "visual_decision_revoke_context", "visual_decision_directory", "command_runtime_register", "flow_check_claim", "task_budget_recover"] as const;
export type TeamControlAction = typeof TEAM_CONTROL_ACTIONS[number];
export interface TeamControlRequest {
  action: TeamControlAction;
  projectId?: string;
  runId?: string;
  candidateId?: string;
  taskId?: string;
  artifactId?: string;
  bridgeId?: string;
  contextReceiptId?: string;
  body?: Uint8Array;
  afterSequence?: string;
}
export interface TeamControlResponse { status: number; body: Uint8Array }
export interface TeamControlTransport {
  teamContextCapabilities(signal?: AbortSignal): Promise<readonly string[]>;
  teamControl(request: TeamControlRequest, signal?: AbortSignal): Promise<TeamControlResponse>;
}
const root = parse(`syntax="proto3";
message TeamControlRequest { uint32 protocol_version=1; string action=2; string project_id=3; string run_id=4; string candidate_id=5; bytes body=6; uint64 after_sequence=7; string task_id=8; string artifact_id=9; string bridge_id=10; string context_receipt_id=11; }
message CancelRequest { string target_request_id=1; }`).root;
const requestType = root.lookupType("TeamControlRequest");
const cancelType = root.lookupType("CancelRequest");

export function validateTeamControl(request: TeamControlRequest): void {
  if (!TEAM_CONTROL_ACTIONS.includes(request.action)) throw new Error("team_control_action_invalid");
  const ids = [request.projectId ?? "", request.runId ?? "", request.candidateId ?? "", request.taskId ?? ""];
  // Only lookup carries the original idempotency key in field 5. It is a
  // bounded key, never a URL/path or a relaxed ID for another action.
  if (ids.some((id, index) => id !== "" && !(index === 2 && request.action === "visual_decision_lookup"
    ? id.length <= 128 && !/[^A-Za-z0-9_.:-]/.test(id) : index === 2 && request.action === "flow_check_claim"
      ? /^[a-f0-9]{64}$/.test(id) : id.length === 32 && /^[a-f0-9]{32}$/.test(id)))) throw new Error("team_control_id_invalid");
  const bridgeActions = ["session_bridge_prepare", "session_bridge_read", "session_bridge_ack", "session_bridge_history_import", "session_bridge_history_read"];
  const bridgeId = request.bridgeId ?? "";
  const artifactId = request.artifactId ?? "";
  if (artifactId !== "" && (artifactId.length !== 32 || !/^[a-f0-9]{32}$/.test(artifactId))) throw new Error("team_control_id_invalid");
  if (request.action === "image_artifact_ack" ? artifactId === "" : artifactId !== "") throw new Error("team_control_selectors_invalid");
  if (bridgeId !== "" && !isTeamSessionBridgeId(bridgeId)) throw new Error("team_control_bridge_id_invalid");
  if (bridgeActions.includes(request.action) && request.action === "session_bridge_prepare" && (bridgeId !== "" || ids.some(Boolean))) throw new Error("team_control_selectors_invalid");
  if (bridgeActions.includes(request.action) && request.action !== "session_bridge_prepare" && (bridgeId === "" || ids.some(Boolean))) throw new Error("team_control_selectors_invalid");
  if (!bridgeActions.includes(request.action) && bridgeId !== "") throw new Error("team_control_selectors_invalid");
  const contextReceiptId = request.contextReceiptId ?? "";
  if (contextReceiptId !== "" && (contextReceiptId.length !== 32 || !/^[a-f0-9]{32}$/.test(contextReceiptId))) throw new Error("team_control_id_invalid");
  if (request.action === "context_receipt_read" ? contextReceiptId === "" || bridgeId !== "" || ids.some(Boolean) : contextReceiptId !== "") throw new Error("team_control_selectors_invalid");
  const required = bridgeActions.includes(request.action) || request.action === "context_receipt_read" ? [false, false, false, false]
    : ["project_context", "project_workspace_bind", "project_resident_setting", "visual_decision_directory"].includes(request.action) ? [true, false, false, false]
    : ["visual_decision_get", "visual_decision_lookup", "visual_decision_revoke", "visual_decision_revoke_context"].includes(request.action) ? [true, false, true, false]
    : request.action === "visual_display_receipt_record" ? [false, false, true, false]
    : ["project_capabilities", "recovery_capabilities", "project_adopt", "project_list", "run_start", "evaluation_run_start", "run_lookup", "command_runtime_register"].includes(request.action) ? [false, false, false, false]
    // For start recovery only, field 5 carries the original operation's 32hex
    // ID. A returned start fact does not authorize another execution.
    : [false, true, request.action === "flow_check_claim" || request.action === "operation_start_read" || ["handoff_ack", "handoff_ack_recover", "handoff_ack_validate", "handoff_visual_recovery_get", "handoff_visual_recovery_record"].includes(request.action) || ["visual_design_candidate_get", "visual_design_candidate_sources_get", "visual_display_challenge_create", "visual_decision_submit"].includes(request.action), request.action === "role_bundle_get" || request.action === "task_budget_recover"];
  if (ids.some((id, i) => !(["visual_design_candidates_list", "visual_decision_directory"].includes(request.action) && i === 2) && Boolean(id) !== required[i])) throw new Error("team_control_selectors_invalid");
  const after = request.afterSequence ?? "0";
  if (!/^(0|[1-9][0-9]{0,18})$/.test(after) || BigInt(after) > 9223372036854775807n
    || (after !== "0" && request.action !== "run_events")) throw new Error("team_control_cursor_invalid");
  const body = request.body ?? new Uint8Array();
  const get = request.action === "project_capabilities" || request.action === "recovery_capabilities" || isTeamDiagnosticAction(request.action) || request.action === "handoff_visual_recovery_get" || request.action === "run_get" || request.action === "run_events" || request.action === "role_bundle_get" || request.action === "operation_start_read" || request.action === "session_bridge_read" || request.action === "session_bridge_history_read" || request.action === "context_receipt_read" || ["visual_design_candidate_get", "visual_design_candidate_sources_get", "visual_design_candidates_list", "visual_decision_get", "visual_decision_lookup", "visual_decision_directory"].includes(request.action);
  // Registration precedes context/run creation. This is only transport; the
  // authenticated server owns runtime registration and execution authority.
  const bodyLimit = request.action === "project_list" || request.action === "project_workspace_bind" ? 4096
    : request.action === "project_resident_setting" ? 1024
    : request.action === "command_runtime_register" ? TEAM_COMMAND_RUNTIME_REGISTRATION_BODY_LIMIT
    : request.action === "task_budget_recover" ? TEAM_TASK_BUDGET_RECOVERY_BODY_LIMIT
    : request.action === "flow_check_claim" || request.action.startsWith("handoff_visual_recovery_") ? 4096 : request.action === "visual_design_candidate_register" ? TEAM_VISUAL_DESIGN_MANIFEST_LIMIT
    : ["visual_display_challenge_create", "visual_display_receipt_record", "visual_decision_submit", "visual_decision_revoke", "visual_decision_revoke_context"].includes(request.action) ? TEAM_VISUAL_DISPLAY_BODY_LIMIT : TEAM_CONTROL_BODY_LIMIT;
  if (!(body instanceof Uint8Array) || body.byteLength > bodyLimit || (get ? body.byteLength !== 0 : body.byteLength === 0)) throw new Error("team_control_body_invalid");
  if (request.action === "flow_check_claim") {
    try {
      const value = parseTeamJSON(new TextDecoder("utf-8", { fatal: true }).decode(body)) as Record<string, unknown>;
      if (!value || Array.isArray(value) || Object.keys(value).sort().join(",") !== "claim_key,client_instance_id,grant_token,schema"
        || value.schema !== "team-flow-check-claim/v1" || typeof value.claim_key !== "string" || !/^[A-Za-z0-9_.-]{8,128}$/.test(value.claim_key)
        || typeof value.grant_token !== "string" || Buffer.byteLength(value.grant_token) < 32 || Buffer.byteLength(value.grant_token) > 256
        || /[\r\n\t ]/.test(value.grant_token)) throw new Error();
      teamIdentifier(value.client_instance_id);
    } catch { throw new Error("team_flow_claim_invalid"); }
  }
}

export function encodeTeamControl(request: TeamControlRequest): Uint8Array {
  validateTeamControl(request);
  return requestType.encode(requestType.fromObject({ protocolVersion: 1, ...request, afterSequence: request.afterSequence ?? "0" })).finish();
}
export function encodeTeamControlCancel(id: string): Uint8Array {
  if (!/^[\x21-\x7e]{8,128}$/.test(id)) throw new Error("team_control_request_id_invalid");
  return cancelType.encode({ targetRequestId: id }).finish();
}

export function decodeTeamControlJSON(response: TeamControlResponse): Record<string, unknown> {
  if (response.body.byteLength > TEAM_CONTROL_BODY_LIMIT) throw new Error("team_control_response_too_large");
  const value: unknown = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(response.body));
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("team_control_response_invalid");
  return value as Record<string, unknown>;
}

/** Only these fixed GET actions may use the independent diagnostic slot. */
export function isTeamDiagnosticAction(action: TeamControlAction): boolean {
  return action === "run_waits_get" || action === "run_flow_checks_get";
}
