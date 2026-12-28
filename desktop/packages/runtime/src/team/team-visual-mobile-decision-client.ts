import { createPublicKey, verify } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlResponse, TeamControlTransport } from "./team-control-protocol";
import { TeamVisualDesignCandidateHTTPError } from "./team-visual-design-candidate-client";
import { parseTeamVisualDecisionResponse, type TeamVisualDecisionResult } from "./team-visual-decision-client";
import { TeamVisualDecisionJournal, type TeamVisualDecisionIntent } from "./team-visual-decision-journal";
import type { TeamVisualMobileDecisionCapture } from "./team-visual-mobile-ipc";

export type TeamVisualMobileDecisionRecord = TeamVisualDecisionResult;
export interface TeamVisualMobileTap { commandId: string; eventId: string; inputText: string; tapAtMs: number; foregroundGeneration: number }
export interface TeamVisualMobileRevokeContext {
  schema: "team-visual-revoke-context/v1"; project_id: string; session_id: string; device_binding_digest: string;
  issued_at_ms: number; expires_at_ms: number; decision: TeamVisualMobileDecisionRecord;
}
export interface TeamVisualMobileDecisionContext {
  journal: TeamVisualDecisionJournal; transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void;
}
export interface TeamVisualMobileDecisionIdentity { devicePublicKey: string; sign(message: Uint8Array, check: () => void): Promise<Uint8Array> }
const invalid = (): never => { throw Object.assign(Error("team_visual_mobile_decision_invalid"), { code: "INVALID_INPUT" }); };
const hex = (v: unknown, n: number) => typeof v === "string" && v.length === n && !/[^a-f0-9]/.test(v);
const integer = (v: unknown, min = 1): v is number => typeof v === "number" && Number.isSafeInteger(v) && v >= min;
function exact(v: any, fields: string): any { if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).sort().join(",") !== fields.split(",").sort().join(",")) invalid(); return v; }
function labels(v: any, max = 128): boolean { return Array.isArray(v) && v.length > 0 && v.length <= max && new Set(v).size === v.length && v.every(s => typeof s === "string" && s.length > 0 && s.length <= 128 && !/[^A-Za-z0-9_.:-]/.test(s)); }
function data(response: TeamControlResponse): any {
  if (response.status !== 200) throw new TeamVisualDesignCandidateHTTPError(response);
  if (!response.body.byteLength || response.body.byteLength > 65536) invalid();
  const e = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(response.body), (_p, token) => {
    if (/^-?\d/.test(token) && (!/^(?:0|[1-9][0-9]*)$/.test(token) || !Number.isSafeInteger(Number(token)))) invalid();
  }), "success,data"); if (e.success !== true) invalid(); return e.data;
}
/** Standalone history validation. With an original local intent, the stricter
 * original raw SHA/version/manifest bindings are additionally checked below. */
export function readTeamVisualMobileDecisionRecord(value: unknown): TeamVisualMobileDecisionRecord {
  const r = exact(value, "decision_id,scope_id,candidate_id,recorded_version,decision,state_ids,requirement_ids,request_raw_sha256,created_at_ms,replayed,current_scope_version,effective_states");
  if (![r.decision_id, r.scope_id, r.candidate_id].every(v => hex(v, 32)) || !hex(r.request_raw_sha256, 64)
    || !integer(r.recorded_version) || !integer(r.current_scope_version, r.recorded_version) || !integer(r.created_at_ms)
    || !["approve", "reject", "revoke"].includes(r.decision) || !labels(r.state_ids, 32) || !labels(r.requirement_ids)
    || typeof r.replayed !== "boolean" || !Array.isArray(r.effective_states) || r.effective_states.length !== r.state_ids.length) invalid();
  for (const [i, value] of r.effective_states.entries()) {
    const s = exact(value, "state_id,page_id,candidate_id,decision_id,decision_version,manifest_digest,state_inputs_digest,requirement_ids,state");
    if (s.state_id !== r.state_ids[i] || !labels([s.page_id]) || !hex(s.candidate_id, 32) || !hex(s.decision_id, 32)
      || !integer(s.decision_version) || s.decision_version > r.current_scope_version || !hex(s.manifest_digest, 64)
      || !hex(s.state_inputs_digest, 64) || !labels(s.requirement_ids) || !["approved", "rejected", "revoked"].includes(s.state)) invalid();
    if (s.decision_id === r.decision_id ? s.candidate_id !== r.candidate_id || s.decision_version !== r.recorded_version
      || s.state !== ({ approve: "approved", reject: "rejected", revoke: "revoked" } as Record<string, string>)[r.decision]
      : s.decision_version <= r.recorded_version) invalid();
  }
  return structuredClone(r);
}
export const mobileDecisionKey = (commandId: string): string => "mobile_decision:" + commandId;

/** This class is instantiated only by the dedicated authenticated mobile IPC
 * consumer. It accepts typed observations, never arbitrary raw/sign requests. */
export class TeamVisualMobileDecisionClient {
  constructor(private readonly ports: TeamVisualMobileDecisionContext & { identity(): TeamVisualMobileDecisionIdentity; now?(): number }) {
    if (!(ports.journal instanceof TeamVisualDecisionJournal)) invalid(); this.check();
  }
  private check(): void { this.ports.signal.throwIfAborted(); this.ports.assertCurrent(); }
  private now(): number { const n = (this.ports.now ?? Date.now)(); if (!integer(n)) invalid(); return n; }
  private transport(check = () => this.check()): TeamControlTransport { const p = this.ports; return {
    teamContextCapabilities: async () => { check(); const v = await p.transport.teamContextCapabilities(); check(); return v; },
    teamControl: async (r, s) => { check(); const v = await p.transport.teamControl(r, s); check(); return v; },
  }; }
  async get(decisionId: string): Promise<TeamVisualMobileDecisionRecord> {
    this.check(); const r = await typedTeamClient(this.transport())("visual_decision_get", undefined, { projectId: this.ports.journal.projectId, candidateId: decisionId }, this.ports.signal);
    this.check(); const record = readTeamVisualMobileDecisionRecord(data(r)); if (record.decision_id !== decisionId) invalid(); return record;
  }
  async lookup(commandId: string): Promise<TeamVisualMobileDecisionRecord | null> {
    this.check(); const key = mobileDecisionKey(commandId), intent = this.ports.journal.read(key);
    const response = await typedTeamClient(this.transport())("visual_decision_lookup", undefined, { projectId: this.ports.journal.projectId, candidateId: key }, this.ports.signal); this.check();
    if (response.status === 404) {
      // Only the actual business not-found envelope means an absent fact.
      if (response.body.byteLength > 65536) invalid();
      const e = parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(response.body)) as any;
      if (e?.success === false && e.error?.code === "team_visual_decision_not_found") return null;
    }
    const record = readTeamVisualMobileDecisionRecord(data(response));
    if (intent) { parseTeamVisualDecisionResponse(response, intent); if (intent.state !== "prepared") this.ports.journal.record(key, canonicalJSON(record)); }
    return record;
  }
  async revokeContext(decisionId: string): Promise<TeamVisualMobileRevokeContext> {
    this.check(); const response = await typedTeamClient(this.transport())("visual_decision_revoke_context", Buffer.from(canonicalJSON({ schema: "team-visual-revoke-context/v1" })),
      { projectId: this.ports.journal.projectId, candidateId: decisionId }, this.ports.signal); this.check();
    const r = exact(data(response), "schema,project_id,session_id,device_binding_digest,issued_at_ms,expires_at_ms,decision");
    if (r.schema !== "team-visual-revoke-context/v1" || r.project_id !== this.ports.journal.projectId || !hex(r.device_binding_digest, 64)
      || !integer(r.issued_at_ms) || !integer(r.expires_at_ms) || r.expires_at_ms <= this.now() || r.issued_at_ms > this.now() + 60000
      || r.expires_at_ms <= r.issued_at_ms || r.expires_at_ms - r.issued_at_ms > 60000) invalid();
    teamIdentifier(r.session_id); const record = readTeamVisualMobileDecisionRecord(r.decision);
    if (record.decision_id !== decisionId || record.decision !== "approve") invalid(); return { ...r, decision: record };
  }
  private input(e: TeamVisualMobileTap) { if (!integer(e.tapAtMs) || Math.abs(this.now() - e.tapAtMs) > 60000) invalid();
    return { event_id: e.eventId, client_turn_id: "mobile_visual:" + e.eventId, input_text: e.inputText, input_sha256: teamBytesDigest(e.inputText) }; }
  private async write(event: TeamVisualMobileTap, seed: Omit<TeamVisualDecisionIntent, "requestRaw" | "requestSHA256" | "state" | "responseRaw">,
    payload: unknown, wrap: (identity: TeamVisualMobileDecisionIdentity, signature: string) => unknown, check: () => void): Promise<TeamVisualMobileDecisionRecord> {
    check(); if (this.ports.journal.read(seed.idempotencyKey)) throw Object.assign(Error("team_visual_decision_lookup_required"), { code: "RECONCILE_REQUIRED" });
    const identity = this.ports.identity(), message = Buffer.from((seed.decision === "revoke" ? "team-visual-revoke-event/v1\n" : "team-visual-user-event/v1\n") + teamBytesDigest(canonicalJSON(payload)));
    check(); const signature = Buffer.from(await identity.sign(message, check)); check(); const key = Buffer.from(identity.devicePublicKey, "base64");
    if (key.length !== 32 || key.toString("base64") !== identity.devicePublicKey || signature.length !== 64 || !verify(null, message,
      createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), key]), type: "spki", format: "der" }), signature)) invalid();
    const raw = canonicalJSON(wrap(identity, signature.toString("base64"))); if (Buffer.byteLength(raw) > 32768) invalid();
    check(); const intent = this.ports.journal.prepare({ ...seed, requestRaw: raw }); check();
    if (!this.ports.journal.claimSend(intent.idempotencyKey)) throw Object.assign(Error("team_visual_decision_lookup_required"), { code: "RECONCILE_REQUIRED" });
    const response = await typedTeamClient(this.transport(check))(seed.decision === "revoke" ? "visual_decision_revoke" : "visual_decision_submit", Buffer.from(raw),
      seed.decision === "revoke" ? { projectId: seed.projectId, candidateId: (payload as any).decision_id } : { runId: seed.sourceRunId, candidateId: seed.candidateId }, this.ports.signal);
    check(); const record = readTeamVisualMobileDecisionRecord(data(response)); parseTeamVisualDecisionResponse(response, intent);
    this.ports.journal.record(intent.idempotencyKey, canonicalJSON(record)); return record;
  }
  async decide(capture: TeamVisualMobileDecisionCapture, decision: "approve" | "reject", event: TeamVisualMobileTap, assertLease: () => void): Promise<TeamVisualMobileDecisionRecord> {
    const check = () => { this.check(); assertLease(); capture.assertCurrent(); }, c = capture.challenge, v = c.payload;
    check(); if (v.project_id !== this.ports.journal.projectId || event.tapAtMs < v.issued_at_ms || event.tapAtMs >= c.expires_at_ms) invalid();
    const input = this.input(event), selected = { candidate_id: v.candidate_id, manifest_digest: v.manifest_digest, state_ids: v.state_ids, requirement_ids: v.requirement_ids,
      expected_decision_version: v.expected_decision_version, idempotency_key: mobileDecisionKey(event.commandId) }, receipt = decision === "approve" ? capture.receipt : undefined;
    if (decision === "approve" && !receipt) invalid();
    const approved = decision === "approve" ? { schema: "team-visual-design-decision/v1", scope: (parseTeamJSON(capture.gallery.candidate.manifest_raw) as any).scope,
      ...selected, baseline_id: v.baseline_id, revision: v.revision, decision, source_event: { ...input, display_receipt_id: receipt!.display_receipt_id, displayed_manifest_digest: v.manifest_digest } } : null;
    const rejected = approved ? null : { schema: "team-visual-reject/v1", ...selected, event: input };
    const payload = { schema: "team-visual-user-event/v1", challenge_id: c.challenge_id, challenge_digest: c.challenge_digest, decision,
      decision_digest: teamBytesDigest(canonicalJSON(approved ?? rejected)), display_receipt_id: receipt?.display_receipt_id ?? "", receipt_digest: receipt?.receipt_digest ?? "",
      display_run_id: v.display_run_id, project_id: v.project_id, session_id: v.session_id, client_instance_id: v.client_instance_id, workspace_id: v.workspace_id, workspace_epoch: v.workspace_epoch,
      device_binding_digest: v.device_binding_digest, surface_kind: "windows_mobile", surface_binding_ref: v.surface_binding_ref, occurred_at_ms: event.tapAtMs };
    return this.write(event, { idempotencyKey: selected.idempotency_key, eventId: event.eventId, projectId: v.project_id, scopeId: v.scope_id, candidateId: v.candidate_id, sourceRunId: v.source_run_id,
      sessionId: v.session_id, decision, stateIds: [...v.state_ids], requirementIds: [...v.requirement_ids], manifestDigest: v.manifest_digest, expectedVersion: v.expected_decision_version }, payload,
    (identity, signature) => ({ schema: "team-visual-decision-submit/v1", challenge_id: c.challenge_id, decision, decision_raw: approved ? canonicalJSON(approved) : "", reject_payload: rejected,
      native_event_payload: payload, device_public_key: identity.devicePublicKey, device_signature: signature }), check);
  }
  async revoke(context: TeamVisualMobileRevokeContext, stateIds: readonly string[], surfaceBindingRef: string, event: TeamVisualMobileTap, assertLease: () => void): Promise<TeamVisualMobileDecisionRecord> {
    const check = () => { this.check(); assertLease(); if (this.now() >= context.expires_at_ms) invalid(); }; check();
    const r = context.decision, states = r.effective_states.filter(s => stateIds.includes(s.state_id));
    if (states.length !== stateIds.length || states.some(s => s.state !== "approved" || s.decision_id !== r.decision_id || s.decision_version !== r.recorded_version || s.candidate_id !== r.candidate_id)
      || event.tapAtMs < context.issued_at_ms || event.tapAtMs < r.created_at_ms || new Set(states.map(s => s.manifest_digest)).size !== 1) invalid();
    // NA revocation records use its state-lock order, not caller order.
    const selected = [...stateIds].sort(), requirements = [...new Set(states.flatMap(s => s.requirement_ids))].sort();
    const payload = { schema: "team-visual-revoke-event/v1", project_id: context.project_id, decision_id: r.decision_id, session_id: context.session_id, state_ids: selected,
      expected_decision_version: r.current_scope_version, idempotency_key: mobileDecisionKey(event.commandId), event: this.input(event), device_binding_digest: context.device_binding_digest,
      surface_kind: "windows_mobile", surface_binding_ref: surfaceBindingRef, occurred_at_ms: event.tapAtMs };
    return this.write(event, { idempotencyKey: payload.idempotency_key, eventId: event.eventId, projectId: context.project_id, scopeId: r.scope_id, candidateId: r.candidate_id, sourceRunId: "",
      sessionId: context.session_id, decision: "revoke", stateIds: selected, requirementIds: requirements, manifestDigest: states[0].manifest_digest, expectedVersion: r.current_scope_version }, payload,
    (identity, signature) => ({ schema: "team-visual-revoke/v1", payload, device_public_key: identity.devicePublicKey, device_signature: signature }), check);
  }
}
