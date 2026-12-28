import { createPublicKey, verify } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlTransport, TeamControlResponse } from "./team-control-protocol";
import { TeamPreparedVisualGallery } from "./team-visual-design-gallery";
import type { TeamVisualDisplayClient } from "./team-visual-display-client";
import type { TeamVisualDisplayRecord } from "./team-visual-design-window";
import { TeamVisualDesignCandidateHTTPError } from "./team-visual-design-candidate-client";
import { TeamVisualDecisionJournal, type TeamVisualDecisionIntent } from "./team-visual-decision-journal";

const invalid = (): never => { throw Error("team_visual_decision_invalid"); };
function exact(value: any, keys: string): any {
  if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).sort().join(",") !== keys.split(",").sort().join(",")) invalid(); return value;
}
const hex = (v: any, n: number) => typeof v === "string" && v.length === n && !/[^a-f0-9]/.test(v);
const integer = (v: any, min: number) => Number.isSafeInteger(v) && v >= min;
const same = (a: unknown, b: unknown) => canonicalJSON(a) === canonicalJSON(b);
const identifiers = (v: any, max: number) => Array.isArray(v) && v.length > 0 && v.length <= max && new Set(v).size === v.length
  && v.every((s: unknown) => typeof s === "string" && s.length > 0 && s.length <= 128 && !/[^A-Za-z0-9_.:-]/.test(s));
export interface TeamVisualNativeDecision {
  readonly decision: "approve" | "reject"; readonly eventId: string; readonly inputText: string; readonly occurredAtMs: number;
  readonly observation: TeamVisualDisplayRecord;
}
export interface TeamVisualDecisionResult {
  decision_id: string; scope_id: string; candidate_id: string; recorded_version: number; decision: "approve" | "reject" | "revoke";
  state_ids: string[]; requirement_ids: string[]; request_raw_sha256: string; created_at_ms: number; replayed: boolean;
  current_scope_version: number; effective_states: Array<{ state_id: string; page_id: string; candidate_id: string; decision_id: string;
    decision_version: number; manifest_digest: string; state_inputs_digest: string; requirement_ids: string[]; state: "approved" | "rejected" | "revoked" }>;
}
export function parseTeamVisualDecisionResponse(response: TeamControlResponse, intent: TeamVisualDecisionIntent): TeamVisualDecisionResult {
  if (response.status !== 200) throw new TeamVisualDesignCandidateHTTPError(response);
  if (!response.body.byteLength || response.body.byteLength > 65536) invalid();
  const envelope = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(response.body), (_p, token) => {
    if (/^-?\d/.test(token) && (!/^(?:0|[1-9][0-9]*)$/.test(token) || !Number.isSafeInteger(Number(token)))) invalid();
  }), "success,data");
  if (envelope.success !== true) invalid();
  const r = exact(envelope.data, "decision_id,scope_id,candidate_id,recorded_version,decision,state_ids,requirement_ids,request_raw_sha256,created_at_ms,replayed,current_scope_version,effective_states");
  if (!hex(r.decision_id, 32) || r.scope_id !== intent.scopeId || r.candidate_id !== intent.candidateId || r.decision !== intent.decision
    || r.request_raw_sha256 !== intent.requestSHA256 || !same(r.state_ids, intent.stateIds) || !same(r.requirement_ids, intent.requirementIds)
    || !integer(r.recorded_version, 1) || r.recorded_version !== intent.expectedVersion + 1 || !integer(r.current_scope_version, r.recorded_version)
    || !integer(r.created_at_ms, 1) || typeof r.replayed !== "boolean" || !Array.isArray(r.effective_states) || r.effective_states.length !== intent.stateIds.length) invalid();
  for (let i = 0; i < r.effective_states.length; i++) {
    const s = exact(r.effective_states[i], "state_id,page_id,candidate_id,decision_id,decision_version,manifest_digest,state_inputs_digest,requirement_ids,state");
    if (s.state_id !== intent.stateIds[i] || !identifiers([s.page_id], 1) || !hex(s.candidate_id, 32) || !hex(s.decision_id, 32)
      || !integer(s.decision_version, 1) || s.decision_version > r.current_scope_version || !hex(s.manifest_digest, 64) || !hex(s.state_inputs_digest, 64)
      || !identifiers(s.requirement_ids, 128) || !["approved", "rejected", "revoked"].includes(s.state)) invalid();
    if (s.decision_id === r.decision_id && (s.candidate_id !== intent.candidateId || s.manifest_digest !== intent.manifestDigest
      || s.decision_version !== r.recorded_version || s.state !== ({ approve: "approved", reject: "rejected", revoke: "revoked" } as const)[intent.decision])) invalid();
  }
  return r as TeamVisualDecisionResult;
}

/** Read-only recovery needs the current owned project and original journal,
 * never a fresh display challenge, receipt or signing identity. */
export class TeamVisualDecisionRecoveryClient {
  #busy = false;
  constructor(private readonly ports: { journal: TeamVisualDecisionJournal; transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void }) {
    if (!(ports.journal instanceof TeamVisualDecisionJournal)) invalid(); this.check();
  }
  private check(): void { this.ports.signal.throwIfAborted(); this.ports.assertCurrent(); }
  pending(candidateId: string): TeamVisualDecisionIntent[] { this.check(); return this.ports.journal.recent(candidateId); }
  async lookup(idempotencyKey: string): Promise<TeamVisualDecisionResult> {
    this.check(); if (this.#busy) throw Error("team_visual_decision_busy");
    const p = this.ports, intent = p.journal.read(idempotencyKey);
    if (!intent || intent.state === "prepared") throw Error("team_visual_decision_not_sent");
    this.#busy = true;
    try {
      const transport: TeamControlTransport = {
        teamContextCapabilities: async () => { this.check(); const v = await p.transport.teamContextCapabilities(); this.check(); return v; },
        teamControl: async (r, signal) => { this.check(); const v = await p.transport.teamControl(r, signal); this.check(); return v; },
      };
      const response = await typedTeamClient(transport)("visual_decision_lookup", undefined,
        { projectId: intent.projectId, candidateId: intent.idempotencyKey }, p.signal);
      this.check(); const result = parseTeamVisualDecisionResponse(response, intent);
      p.journal.record(intent.idempotencyKey, canonicalJSON(result)); return result;
    } finally { this.#busy = false; }
  }
}

/** Native Host action consumer. Signed writes are durably claimed once. An
 * unknown ACK can only be queried by the original key, never retried as a new
 * click or silently assigned the latest decision version. */
export class TeamVisualDecisionClient {
  #busy = false;
  private readonly recovery: TeamVisualDecisionRecoveryClient;
  constructor(private readonly ports: {
    gallery: TeamPreparedVisualGallery; display: TeamVisualDisplayClient; journal: TeamVisualDecisionJournal; clientTurnId: string;
    transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void;
    devicePublicKey: string; sign(message: Uint8Array, check: () => void): Promise<Uint8Array>; now?: () => number;
  }) {
    if (!(ports.gallery instanceof TeamPreparedVisualGallery) || !(ports.journal instanceof TeamVisualDecisionJournal)) invalid();
    teamIdentifier(ports.clientTurnId); this.check(); this.recovery = new TeamVisualDecisionRecoveryClient(ports);
  }
  private check(): void { this.ports.signal.throwIfAborted(); this.ports.assertCurrent(); }
  private transport(check: () => void): TeamControlTransport {
    const p = this.ports;
    return { teamContextCapabilities: async () => { check(); const v = await p.transport.teamContextCapabilities(); check(); return v; },
      teamControl: async (r, signal) => { check(); const v = await p.transport.teamControl(r, signal); check(); return v; } };
  }
  pending(): TeamVisualDecisionIntent[] { return this.recovery.pending(this.ports.gallery.candidate.candidate_id); }
  async decide(event: TeamVisualNativeDecision, assertNativeEventCurrent: () => void): Promise<TeamVisualDecisionResult> {
    this.check(); if (this.#busy) throw Error("team_visual_decision_busy");
    const p = this.ports, e = structuredClone(event);
    if (!["approve", "reject"].includes(e.decision) || !integer(e.occurredAtMs, 1) || Math.abs((p.now ?? Date.now)() - e.occurredAtMs) > 60000
      || e.inputText !== (e.decision === "approve" ? "批准当前设计方案的全部状态" : "拒绝当前设计方案的全部状态")) invalid();
    teamIdentifier(e.eventId);
    const check = () => { this.check(); assertNativeEventCurrent(); p.display.decisionContext(e.observation, e.decision === "approve"); };
    check(); const { challenge: c, receipt } = p.display.decisionContext(e.observation, e.decision === "approve"), v = c.payload;
    if (p.journal.projectId !== v.project_id || e.occurredAtMs < v.issued_at_ms || e.occurredAtMs >= c.expires_at_ms) invalid();
    const eventInput = { event_id: e.eventId, client_turn_id: p.clientTurnId, input_text: e.inputText, input_sha256: teamBytesDigest(e.inputText) };
    const key = "visual-decision:" + e.eventId;
    const selected = { candidate_id: v.candidate_id, manifest_digest: v.manifest_digest, state_ids: v.state_ids, requirement_ids: v.requirement_ids,
      expected_decision_version: v.expected_decision_version, idempotency_key: key };
    const decision = e.decision === "approve" ? { schema: "team-visual-design-decision/v1", scope: parseTeamJSON(p.gallery.candidate.manifest_raw) as any,
      ...selected, baseline_id: v.baseline_id, revision: v.revision, decision: "approve", source_event: { ...eventInput, display_receipt_id: receipt!.display_receipt_id, displayed_manifest_digest: v.manifest_digest } } : null;
    if (decision) decision.scope = decision.scope.scope;
    const reject = decision ? null : { schema: "team-visual-reject/v1", ...selected, event: eventInput };
    const payload = { schema: "team-visual-user-event/v1", challenge_id: c.challenge_id, challenge_digest: c.challenge_digest,
      decision: e.decision, decision_digest: teamBytesDigest(canonicalJSON(decision ?? reject)), display_receipt_id: receipt?.display_receipt_id ?? "", receipt_digest: receipt?.receipt_digest ?? "",
      display_run_id: v.display_run_id, project_id: v.project_id, session_id: v.session_id, client_instance_id: v.client_instance_id, workspace_id: v.workspace_id, workspace_epoch: v.workspace_epoch,
      device_binding_digest: v.device_binding_digest, surface_kind: v.surface_kind, surface_binding_ref: v.surface_binding_ref, occurred_at_ms: e.occurredAtMs };
    this.#busy = true;
    try {
      const message = Buffer.from("team-visual-user-event/v1\n" + teamBytesDigest(canonicalJSON(payload)));
      check(); const signature = Buffer.from(await p.sign(message, check)); check();
      const pub = Buffer.from(p.devicePublicKey, "base64");
      if (pub.length !== 32 || pub.toString("base64") !== p.devicePublicKey || signature.length !== 64
        || !verify(null, message, createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), pub]), type: "spki", format: "der" }), signature)) invalid();
      const raw = canonicalJSON({ schema: "team-visual-decision-submit/v1", challenge_id: c.challenge_id, decision: e.decision,
        decision_raw: decision ? canonicalJSON(decision) : "", reject_payload: reject, native_event_payload: payload, device_public_key: p.devicePublicKey, device_signature: signature.toString("base64") });
      check(); const intent = p.journal.prepare({ idempotencyKey: key, eventId: e.eventId, projectId: v.project_id, scopeId: v.scope_id, candidateId: v.candidate_id,
        sourceRunId: v.source_run_id, sessionId: v.session_id, decision: e.decision, stateIds: [...v.state_ids], requirementIds: [...v.requirement_ids],
        manifestDigest: v.manifest_digest, expectedVersion: v.expected_decision_version, requestRaw: raw });
      check(); if (!p.journal.claimSend(key)) throw Error("team_visual_decision_lookup_required");
      const reply = await typedTeamClient(this.transport(check))("visual_decision_submit", Buffer.from(raw), { runId: intent.sourceRunId, candidateId: intent.candidateId }, p.signal);
      check(); return this.record(reply, intent);
    } finally { this.#busy = false; }
  }
  async lookup(idempotencyKey: string): Promise<TeamVisualDecisionResult> {
    this.check(); if (this.#busy) throw Error("team_visual_decision_busy");
    this.#busy = true;
    try { return await this.recovery.lookup(idempotencyKey); } finally { this.#busy = false; }
  }
  private record(response: TeamControlResponse, intent: TeamVisualDecisionIntent): TeamVisualDecisionResult {
    const value = parseTeamVisualDecisionResponse(response, intent); this.ports.journal.record(intent.idempotencyKey, canonicalJSON(value)); return value;
  }
}
