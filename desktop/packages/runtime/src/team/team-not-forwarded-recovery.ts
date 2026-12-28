import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamRoleAttempt } from "./team-role-attempt-store";

export interface TeamNotForwardedRecoveryControl { attemptId: string; receipt: Record<string, unknown>; resumePreparedGrantId?: string }
export const TEAM_VERIFIED_FAILURE_RECEIPT = "team-role-verified-failure-reconciliation/v1";
export const TEAM_VERIFIED_FAILURE_CONTINUATION = "team-role-verified-failure-continuation/v1";
export function teamFailureContinuationSchema(receipt: Record<string, unknown>): string {
  return receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT ? TEAM_VERIFIED_FAILURE_CONTINUATION
    : receipt.schema === "team-role-pre-reservation-reconciliation/v1" ? "team-role-pre-reservation-continuation/v1" : "team-role-not-forwarded-continuation/v1";
}
export interface TeamTransportRecoveryAuthority extends Record<string, unknown> {
  schema: "team-role-verified-failure-continuation/v1" | "team-role-pre-reservation-continuation/v1" | "team-role-not-forwarded-continuation/v1" | "team-role-completed-response-continuation/v1" | "team-role-ordinary-completed-response-continuation/v1" | "team-role-delivered-rejection-continuation/v1"; id: string; state: "prepared" | "active";
  recovery_key: string; original_step_id: string; receipt_sequence: number; evidence_digest: string;
  original_grant_id: string; original_request_key: string; client_attempt_id: string; native_thread_id: string;
  new_request_key: string; run_version: number; worker_epoch: number; task_revision: number;
  activation_nonce: string; deadline: number;
}
const fail = (): never => { throw Error("team_not_forwarded_recovery_invalid"); };

/** Verified 9446 native serializer: a cold turn may append one date rollover
 * message. Its owned rollout metadata is required; matching text alone is not
 * authority. Existing public/native bytes are never replaced or removed. */
export function validateTeamNotForwardedEnvironmentDelta(input: {
  before: Record<string, unknown>; next: Record<string, unknown>; requestKey: string;
  nativeTurns: Array<{ turnId: string; startedAtMs: number; endedAtMs: number; rawItems: string[] }>;
  retainedReportHistory?: true;
  failedStepId?: string;
}): void {
  const invalid = (): never => { throw Error("team_role_attempt_not_forwarded_projection_changed"); };
  const { before, next } = input;
  if (!Array.isArray(before.items) || !Array.isArray(before.shadows) || !Array.isArray(next.items) || !Array.isArray(next.shadows)) return invalid();
  const oldItems = before.items, oldShadows = before.shadows, nextItems = next.items, nextShadows = next.shadows;
  if (input.failedStepId !== undefined && (!/^[a-f0-9]{32}$/.test(input.failedStepId)
    || before.pendingStepId !== input.failedStepId || next.pendingStepId !== undefined)) invalid();
  if (next.pending !== input.requestKey || nextItems.length < oldItems.length || nextItems.length > oldItems.length + 1
    || nextShadows.length !== nextItems.length
    || canonicalJSON({ ...next, ...(input.failedStepId === undefined ? {} : { pendingStepId: before.pendingStepId }), pending: before.pending, items: before.items, shadows: before.shadows }) !== canonicalJSON(before)
    || oldItems.some((raw, i) => raw !== nextItems[i] || oldShadows[i] !== nextShadows[i])) invalid();
  const added = nextItems.slice(oldItems.length), native = input.nativeTurns.flatMap(turn => turn.rawItems.map(raw => ({ turn, raw })));
  if (added.length !== native.length) invalid();
  if (!added.length) return;
  // Read the original native environment, never the public project history.
  const environments: Array<{ date: string; zone: string }> = [];
  for (const raw of oldItems) {
    const item = parseTeamJSON(String(raw)) as Record<string, unknown>;
    if (item.type !== "message" || item.role !== "user" || !Array.isArray(item.content)) continue;
    for (const part of item.content) if (part?.type === "input_text" && typeof part.text === "string") {
      const date = [...part.text.matchAll(/<current_date>(\d{4}-\d{2}-\d{2})<\/current_date>/g)];
      const zone = [...part.text.matchAll(/<timezone>([A-Za-z_+\-/]{1,64})<\/timezone>/g)];
      if (date.length === 1 && zone.length === 1) environments.push({ date: date[0][1], zone: zone[0][1] });
    }
  }
  if (input.retainedReportHistory ? !environments.length || environments.some((e,i)=>i>0&&(e.zone!==environments[i-1].zone||e.date<environments[i-1].date)) : environments.length !== 1) invalid();
  const old = environments[environments.length-1], wire = parseTeamJSON(String(added[0])) as Record<string, unknown>;
  const saved = parseTeamJSON(native[0].raw) as Record<string, unknown>, meta = saved.internal_chat_message_metadata_passthrough as Record<string, unknown>;
  const { internal_chat_message_metadata_passthrough: _meta, ...projected } = saved;
  if (!meta || Array.isArray(meta) || Object.keys(meta).sort().join(",") !== "content_item_kinds,create_time,turn_id"
    || meta.turn_id !== native[0].turn.turnId || canonicalJSON(meta.content_item_kinds) !== '["environments.environment_context"]'
    || typeof meta.create_time !== "number" || !Number.isFinite(meta.create_time)
    || meta.create_time * 1000 < native[0].turn.startedAtMs || meta.create_time * 1000 > native[0].turn.endedAtMs
    || Object.keys(wire).sort().join(",") !== "content,id,role,type" || wire.type !== "message" || wire.role !== "user"
    || typeof wire.id !== "string" || !/^msg_[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/.test(wire.id)
    || canonicalJSON(projected) !== canonicalJSON(wire) || nextShadows[oldItems.length] !== teamBytesDigest(String(added[0]))) invalid();
  let date: string;
  try { date = new Intl.DateTimeFormat("en-CA", { timeZone: old.zone, year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date(Number(meta.create_time) * 1000)); }
  catch { return invalid(); }
  const expected = `<environment_context>\n  <current_date>${date}</current_date>\n  <timezone>${old.zone}</timezone>\n</environment_context>`;
  if (date <= old.date || canonicalJSON(wire.content) !== canonicalJSON([{ type: "input_text", text: expected }])) invalid();
}
export function teamTransportRecoveryAuthority(value: unknown): TeamTransportRecoveryAuthority | undefined {
  if (value === undefined) return;
  if (!value || typeof value !== "object" || Array.isArray(value)) fail();
  const v = value as Record<string, unknown>;
  const preReservation = v.schema === "team-role-pre-reservation-continuation/v1";
  const ordinary = v.schema === "team-role-ordinary-completed-response-continuation/v1";
  if (![TEAM_VERIFIED_FAILURE_CONTINUATION, "team-role-pre-reservation-continuation/v1", "team-role-not-forwarded-continuation/v1", "team-role-completed-response-continuation/v1", "team-role-ordinary-completed-response-continuation/v1", "team-role-delivered-rejection-continuation/v1"].includes(String(v.schema)) || !["prepared", "active"].includes(String(v.state))
    || (preReservation && v.original_step_id !== "")
    || !(preReservation ? ["original_grant_id"] : ["original_step_id", "original_grant_id"]).every(key => typeof v[key] === "string" && /^[a-f0-9]{32}$/.test(String(v[key])))
    || !["evidence_digest", "recovery_key"].every(key => typeof v[key] === "string" && /^[a-f0-9]{64}$/.test(String(v[key])))
    || !["original_request_key", "client_attempt_id", "native_thread_id", "new_request_key", "activation_nonce"].every(key => typeof v[key] === "string" && /^[a-zA-Z0-9:_-]{1,128}$/.test(String(v[key])))
    || (ordinary ? v.original_request_key !== v.new_request_key : v.original_request_key === v.new_request_key) || v.id !== v.recovery_key
    || !["receipt_sequence", "run_version", "worker_epoch", "task_revision", "deadline"].every(key => Number.isSafeInteger(v[key]) && Number(v[key]) > 0)) fail();
  if (["predecessor_grant_id", "predecessor_deadline", "predecessor_event_sequence"].some(key => v[key] !== undefined)
    && (typeof v.predecessor_grant_id !== "string" || !/^[a-f0-9]{32}$/.test(v.predecessor_grant_id)
      || !Number.isSafeInteger(v.predecessor_deadline) || Number(v.predecessor_deadline) <= 0
      || !Number.isSafeInteger(v.predecessor_event_sequence) || Number(v.predecessor_event_sequence) <= Number(v.receipt_sequence))) fail();
  return v as TeamTransportRecoveryAuthority;
}
export function verifyTeamNotForwardedReceipt(receipt: Record<string, unknown>, attempt: TeamRoleAttempt): void {
  const preReservation = receipt.schema === "team-role-pre-reservation-reconciliation/v1";
  const local = receipt.local_rejection as Record<string, unknown> | undefined;
  const originalRuntime = attempt.notForwardedResume?.previous?.runtime ?? attempt.runtime;
  if (local !== undefined && (!preReservation || !local || typeof local !== "object" || Array.isArray(local)
    || local.schema !== "closed-local-adapter-before-send/v1" || local.client_attempt_id !== attempt.id
    || local.runtime_instance_id !== originalRuntime?.runtimeInstanceId || local.native_thread_id !== originalRuntime?.nativeThreadId
    || !["history_sha256", "stopped_sha256", "adapter_sha256", "failure_evidence_sha256"].every(k => typeof local[k] === "string" && /^[a-f0-9]{64}$/.test(String(local[k])))
    || receipt.request_digest !== "" || receipt.wire_digest !== "" || receipt.response_digest !== undefined)) fail();
  const failed = receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT;
  const localDestination = failed && receipt.failure_boundary === "local-destination-before-intent-and-network/v1"
    && receipt.billing_state === "not_forwarded" && receipt.http_status === 500 && receipt.external_request_id === "";
  if (failed && (receipt.usage_pending !== false
    || (!localDestination && (receipt.failure_boundary !== undefined || !["refunded", "not_charged"].includes(String(receipt.billing_state))
      || !Number.isInteger(receipt.http_status) || Number(receipt.http_status) < 400 || Number(receipt.http_status) >= 500))
    || typeof receipt.original_request_key !== "string" || !receipt.original_request_key
    || (!localDestination && (typeof receipt.external_request_id !== "string" || !receipt.external_request_id))
    || typeof receipt.response_digest !== "string" || !/^[a-f0-9]{64}$/.test(receipt.response_digest)
    || Number(receipt.receipt_sequence) !== Number(receipt.source_event_sequence) + 1)) fail();
  if (preReservation ? receipt.state !== "not_created" || receipt.step_id !== "" || receipt.claim_id !== ""
      || receipt.released_quota !== 0 || typeof receipt.original_request_key !== "string" || !receipt.original_request_key
      || (!local && (typeof receipt.response_digest !== "string" || !/^[a-f0-9]{64}$/.test(receipt.response_digest)))
    : (!failed && receipt.schema !== "team-role-not-forwarded-reconciliation/v1") || receipt.state !== "failed") fail();
  if (receipt.run_state !== "paused" || receipt.task_state !== "running" || receipt.actual_quota !== 0
    || receipt.next_action !== "await_explicit_same_task_continuation" || !Number.isSafeInteger(receipt.released_quota) || Number(receipt.released_quota) < 0
    || !Number.isSafeInteger(receipt.source_event_sequence) || !Number.isSafeInteger(receipt.receipt_sequence)
    || Number(receipt.receipt_sequence) <= Number(receipt.source_event_sequence)
    || !(preReservation ? ["grant_id"] : ["step_id", "claim_id", "grant_id"]).every(key => typeof receipt[key] === "string" && /^[a-f0-9]{32}$/.test(String(receipt[key])))
    || !(local ? ["evidence_digest"] : ["evidence_digest", "request_digest", "wire_digest"]).every(key => typeof receipt[key] === "string" && /^[a-f0-9]{64}$/.test(String(receipt[key])))) fail();
  for (const [key, expected] of Object.entries({ run_id: attempt.seed.runId, task_id: attempt.seed.taskId,
    run_version: attempt.seed.runVersion, worker_epoch: attempt.seed.workerEpoch, grant_id: attempt.grant?.binding.grantId }))
    if (receipt[key] !== expected) fail();
}

/** The authenticated reconciliation receipt owns the no-forward decision.
 * A client's original HTTP failure remains evidence, not a list of server
 * implementation error codes. Without this exact receipt no retry is allowed. */
export function verifyTeamNotForwardedObservation(receipt: Record<string, unknown>, attempt: TeamRoleAttempt,
  observation: Record<string, unknown> | undefined, requestKey: unknown, historyRaw?: string): void {
  verifyTeamNotForwardedReceipt(receipt, attempt);
  if (receipt.local_rejection !== undefined) {
    const local = receipt.local_rejection as Record<string, unknown>;
    if (observation !== undefined || typeof historyRaw !== "string" || receipt.original_request_key !== requestKey
      || teamBytesDigest(historyRaw) !== local.history_sha256
      || teamBytesDigest(canonicalJSON({ runtime: attempt.runtime, stopped: attempt.stopped, cleanup: attempt.cleanup })) !== local.stopped_sha256)
      throw Error("team_role_attempt_not_forwarded_transport_unverified");
    return;
  }
  if (!observation || typeof requestKey !== "string" || !requestKey || observation.requestKey !== requestKey
    || !Number.isInteger(observation.status) || Number(observation.status) < 400 || Number(observation.status) > 599
    || observation.complete !== true || observation.stepId !== (receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT ? receipt.step_id : null) || typeof observation.body !== "string")
    throw Error("team_role_attempt_not_forwarded_transport_unverified");
  if ((receipt.schema === "team-role-pre-reservation-reconciliation/v1" || receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT)
    && (receipt.original_request_key !== requestKey || receipt.response_digest !== teamBytesDigest(observation.body)
      && !verifiedUpstreamErrorProjection(receipt, observation.body)))
    throw Error("team_role_attempt_not_forwarded_transport_unverified");
  if (receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT && observation.status !== receipt.http_status)
    throw Error("team_role_attempt_not_forwarded_transport_unverified");
  const body = parseTeamJSON(observation.body) as Record<string, unknown>;
  if (!body || typeof body !== "object" || Array.isArray(body) || !body.error || typeof body.error !== "object" || Array.isArray(body.error))
    throw Error("team_role_attempt_not_forwarded_transport_unverified");
}

// New API sends a standard error envelope after reading the gateway's error.
// The trusted receipt still binds the raw upstream bytes. Verify that exact
// body before comparing the invariant error code and message actually received.
function verifiedUpstreamErrorProjection(receipt: Record<string, unknown>, localRaw: string): boolean {
  const upstreamRaw = receipt.upstream_response_body;
  if (receipt.schema !== TEAM_VERIFIED_FAILURE_RECEIPT || receipt.billing_state !== "refunded"
    || receipt.failure_boundary !== undefined || typeof upstreamRaw !== "string"
    || Buffer.byteLength(upstreamRaw) > 16384 || teamBytesDigest(upstreamRaw) !== receipt.response_digest) return false;
  try {
    const upstream = parseTeamJSON(upstreamRaw) as { error?: { code?: string; cause_code?: string; message?: string } };
    const local = parseTeamJSON(localRaw) as { error?: { code?: string; type?: string; message?: string } };
    return upstream.error?.code === "bridge_upstream_error" && upstream.error.cause_code === upstream.error.code
      && local.error?.code === upstream.error.code && local.error.type === "upstream_error"
      && typeof upstream.error.message === "string" && upstream.error.message.length > 0 && local.error.message === upstream.error.message;
  } catch {
    return false;
  }
}
export function teamNotForwardedRecoveryKey(attempt: TeamRoleAttempt, receipt: Record<string, unknown>): string {
  return teamBytesDigest(canonicalJSON([receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT ? TEAM_VERIFIED_FAILURE_CONTINUATION : "team-role-not-forwarded-continuation/v1", attempt.id, receipt.step_id, receipt.evidence_digest, receipt.receipt_sequence]));
}
export function verifyTeamTransportRecoveryGrant(grant: Record<string, unknown>, attempt: TeamRoleAttempt,
  intent: { recoveryKey: string; requestKey: string; receipt: Record<string, unknown> }, expectedState: "prepared" | "active"): TeamTransportRecoveryAuthority {
  const authority = teamTransportRecoveryAuthority(grant.transport_recovery), original = attempt.notForwardedResume?.previous?.grant ?? attempt.grant!;
  const schema = teamFailureContinuationSchema(intent.receipt);
  if (!authority || authority.schema !== schema) return fail();
  if (authority.state !== expectedState || authority.original_grant_id !== original.binding.grantId
    || authority.original_step_id !== intent.receipt.step_id || authority.receipt_sequence !== intent.receipt.receipt_sequence
    || authority.evidence_digest !== intent.receipt.evidence_digest || authority.recovery_key !== intent.recoveryKey
    || authority.client_attempt_id !== attempt.id || authority.native_thread_id !== (attempt.notForwardedResume?.previous?.runtime ?? attempt.runtime)?.nativeThreadId
    || authority.new_request_key !== intent.requestKey || authority.run_version !== attempt.seed.runVersion || authority.worker_epoch !== attempt.seed.workerEpoch
    || grant.execution_lifetime !== undefined || grant.report_correction !== undefined
    || typeof grant.grant_id !== "string" || !/^[a-f0-9]{32}$/.test(grant.grant_id) || grant.grant_id === original.binding.grantId
    || !Number.isSafeInteger(grant.expires_at) || Number(grant.expires_at) <= 0 || Number(grant.expires_at) > authority.deadline
    || !Number.isSafeInteger(grant.server_now)) fail();
  if (authority.predecessor_grant_id !== undefined) {
    const resume=attempt.notForwardedResume;
    const candidates=[attempt.grant,resume?.preparation?.grant,...(resume?.unreservedPreparations??[]).flatMap(p=>[p.preparation.grant,p.previous.grant])];
    const previous=authority.unreserved_predecessor===true
      ? candidates.find(p=>p?.binding.grantId===authority.predecessor_grant_id) : resume?.preparation?.grant;
    if (!previous || authority.predecessor_grant_id !== previous.binding.grantId
      || authority.predecessor_deadline !== previous.grantSnapshot.expires_at
      || (authority.unreserved_predecessor===true
        ? !resume?.activatedAtMs || Number(authority.predecessor_event_sequence)<=Number(intent.receipt.receipt_sequence)+1
        : authority.predecessor_event_sequence !== Number(intent.receipt.receipt_sequence) + 1)
      || grant.grant_id === authority.predecessor_grant_id) fail();
  }
  for (const key of ["run_id", "task_id", "client_instance_id", "workspace_id", "workspace_epoch", "run_version", "worker_epoch", "model", "reasoning_effort", "bundle_digest", "capabilities_digest", "allowed_tools", "write_paths"])
    if (canonicalJSON(grant[key]) !== canonicalJSON(original.grantSnapshot[key])) fail();
  return authority!;
}

export function teamTransportRecoveryGrantGeneration(attempt: TeamRoleAttempt, authority: TeamTransportRecoveryAuthority, grantId: string): string {
  if (authority.schema === "team-role-delivered-rejection-continuation/v1") return attempt.threadGeneration + ":delivered-rejection:" + authority.id + ":lease:" + grantId;
  if (authority.schema === "team-role-completed-response-continuation/v1" || authority.schema === "team-role-ordinary-completed-response-continuation/v1") return attempt.threadGeneration + ":response-delivery:" + authority.id + ":lease:" + grantId;
  return attempt.threadGeneration + ":transport-recovery:" + authority.id + (authority.predecessor_grant_id === undefined ? "" : ":lease:" + grantId);
}
