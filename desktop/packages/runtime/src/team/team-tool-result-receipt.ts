import { canonicalJSON, parseTeamJSON, teamJSONDigest } from "./team-context-protocol";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";

export interface TeamOrdinaryToolResultReceipt {
  schema: "team-tool-result-receipt/v1"; operation_id: string; operation_key: string;
  run_id: string; task_id: string; grant_id: string; client_instance_id: string;
  tool_name: string; state: string; result_digest: string;
}
export interface TeamCommandResultReceipt extends Omit<TeamOrdinaryToolResultReceipt, "schema" | "tool_name"> {
  schema: "team-command-test-receipt/v1"; binding_digest: string; status: "pass" | "fail" | "unknown";
}
export type TeamToolResultReceipt = TeamOrdinaryToolResultReceipt | TeamCommandResultReceipt;
export type TeamToolReceiptIdentity = Pick<TeamOrdinaryToolResultReceipt,
  "operation_id" | "operation_key" | "run_id" | "task_id" | "grant_id" | "client_instance_id" | "tool_name">;
const invalid = (): never => { throw Error("team_operation_receipt_invalid"); };

/** An optional extension for old servers. A present receipt is never silently
 * downgraded. The digest covers the original sent result, before model notes. */
export function readTeamToolResultReceipt(raw: string, identity: TeamToolReceiptIdentity, payload: string): TeamToolResultReceipt | undefined {
  if (Buffer.byteLength(raw) > 262144) invalid();
  const response = parseTeamJSON(raw) as any;
  if (!response || typeof response !== "object" || Array.isArray(response) || response.success !== true) invalid();
  if (identity.tool_name === "command_test_v1") return readCommandResultReceipt(response, identity, payload);
  if (Object.hasOwn(response, "command_test_receipt")) invalid();
  if (!Object.hasOwn(response, "operation_receipt")) return undefined;
  const receipt = response.operation_receipt;
  if (!receipt || typeof receipt !== "object" || Array.isArray(receipt)
    || Object.keys(receipt).sort().join(",") !== "client_instance_id,grant_id,operation_id,operation_key,result_digest,run_id,schema,state,task_id,tool_name"
    || Object.values(receipt).some(v => typeof v !== "string") || receipt.schema !== "team-tool-result-receipt/v1"
    || !/^[a-f0-9]{64}$/.test(receipt.result_digest)) invalid();
  for (const key of Object.keys(identity) as (keyof TeamToolReceiptIdentity)[]) if (receipt[key] !== identity[key]) invalid();
  let resultRaw: string | undefined;
  const sent = parseTeamJSON(payload, (path, token) => { if (path.length === 1 && path[0] === "result") resultRaw = token; }) as any;
  if (!resultRaw || sent.run_id !== identity.run_id || sent.operation_id !== identity.operation_id
    || sent.client_instance_id !== identity.client_instance_id || receipt.state !== sent.state
    || !["completed", "failed", "canceled", "unknown"].includes(receipt.state) || receipt.result_digest !== teamJSONDigest(resultRaw)) invalid();
  return Object.freeze({ ...receipt });
}

/** Decode the command handler's actual receipt in initial delivery, outbox
 * retry and historical recovery. Never fabricate a generic operation ACK. */
function readCommandResultReceipt(response: any, identity: TeamToolReceiptIdentity, payload: string): TeamCommandResultReceipt | undefined {
  if (Object.hasOwn(response, "operation_receipt")) invalid();
  if (!Object.hasOwn(response, "command_test_receipt")) return undefined;
  const receipt = response.command_test_receipt;
  if (!receipt || typeof receipt !== "object" || Array.isArray(receipt)
    || Object.keys(receipt).sort().join(",") !== "binding_digest,client_instance_id,grant_id,operation_id,operation_key,result_digest,run_id,schema,state,status,task_id"
    || Object.values(receipt).some(v => typeof v !== "string") || receipt.schema !== "team-command-test-receipt/v1"
    || !/^[a-f0-9]{64}$/.test(receipt.binding_digest) || !/^[a-f0-9]{64}$/.test(receipt.result_digest)) invalid();
  for (const key of Object.keys(identity) as (keyof TeamToolReceiptIdentity)[])
    if (key !== "tool_name" && receipt[key] !== identity[key]) invalid();
  let resultRaw: string | undefined;
  const sent = parseTeamJSON(payload, (path, token) => { if (path.length === 1 && path[0] === "result") resultRaw = token; }) as any;
  const facts = sent?.result?.facts, known = facts?.status === "pass" || facts?.status === "fail";
  if (!resultRaw || sent.run_id !== identity.run_id || sent.operation_id !== identity.operation_id
    || sent.client_instance_id !== identity.client_instance_id || receipt.state !== sent.state
    || facts?.schema !== "team-command-test-facts/v1" || facts.operation_id !== identity.operation_id
    || facts.binding_digest !== receipt.binding_digest || facts.status !== receipt.status
    || receipt.result_digest !== teamJSONDigest(resultRaw) || sent.result.success !== known
    || (known ? sent.state !== "completed" : facts.status !== "unknown" || !["failed", "canceled", "unknown"].includes(sent.state))) invalid();
  return Object.freeze({ ...receipt });
}

export type TeamToolEvidenceReceipt = Pick<TeamToolResultReceipt, "schema" | "operation_id" | "operation_key" | "result_digest" | "state">
  | { schema: "team-task-file-receipt/v1" | "team-image-self-receipt/v1"; operation_id: string; operation_key: string; binding_digest: string; result_digest: string; state: string };

/** Projection only: never persist this appended text as the tool's result. A
 * receipt proves recorded facts, not task acceptance or permission to execute. */
export function teamToolReplyWithReceipt(result: OwnedTeamToolResult, receipt?: TeamToolEvidenceReceipt): OwnedTeamToolResult {
  const { operationFacts: _facts, ...reply } = result;
  if (!receipt) return reply;
  return { ...reply, contentItems: [...reply.contentItems, { type: "inputText", text: canonicalJSON({
    schema: "team-tool-evidence/v1", receipt,
    evidence: { source: "tool_journal", version: receipt.result_digest, actual_result_ref: "operation:" + receipt.operation_id },
    artifacts: receipt.state === "completed" ? (reply.artifacts ?? []).map(a => ({ ...a, ref: "artifact:" + receipt.operation_id + ":" + a.path })) : [],
    note: "Server-recorded tool observations only, not a completed deliverable or a passed acceptance test. For RoleResult deliverables map an observed ref to artifact_ref and preserve its file digest; choose draft/final status and acceptance_ids only from the original bundle and actual work. The receipt result_digest is Evidence.version, not the file digest. A tool exit 0 or state completed alone does not establish a test result or task acceptance.",
  }) }] };
}
