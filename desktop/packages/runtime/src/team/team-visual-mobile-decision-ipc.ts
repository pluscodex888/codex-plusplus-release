import { randomUUID } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamVisualSourceGuard } from "./team-visual-source-ipc";
import type { TeamVisualMobileIPC, TeamVisualMobileDecisionCapture } from "./team-visual-mobile-ipc";
import { TeamVisualMobileDecisionClient, mobileDecisionKey, readTeamVisualMobileDecisionRecord, type TeamVisualMobileDecisionContext, type TeamVisualMobileDecisionIdentity,
  type TeamVisualMobileDecisionRecord, type TeamVisualMobileRevokeContext, type TeamVisualMobileTap } from "./team-visual-mobile-decision-client";

export const TEAM_VISUAL_MOBILE_DECISION_METHODS = ["team.visual_mobile.prepare_decision", "team.visual_mobile.decide", "team.visual_mobile.decision_get", "team.visual_mobile.decision_lookup", "team.visual_mobile.prepare_revoke", "team.visual_mobile.revoke", "team.visual_mobile.decision_close"] as const;
export type TeamVisualMobileDecisionMethod = typeof TEAM_VISUAL_MOBILE_DECISION_METHODS[number];
export interface TeamVisualMobileDecisionScope { expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string; threadId: string }
export type TeamVisualMobileDecisionParams = TeamVisualMobileDecisionScope & Partial<TeamVisualMobileTap> & {
  projectId?: string; reviewSessionId?: string; presentationId?: string; displayGeneration?: number; decision?: "approve" | "reject";
  decisionId?: string; stateIds?: string[]; actionNonce?: string; routeLeaseId?: string; routeAuthorizationExpiresAtMs?: string;
};
export interface TeamVisualMobileDecisionReady {
  schema: "team-visual-decision-ready/v1"; actionNonce: string; issuedAtMs: number; expiresAtMs: number; reviewSessionId: string;
  presentationId: string; displayGeneration: number; decision: "approve" | "reject"; projectId: string; candidateId: string; sourceRunId: string;
  challengeId: string; challengeDigest: string; manifestDigest: string; galleryDigest: string; stateIds: string[]; requirementIds: string[];
  expectedDecisionVersion: number; displayReceiptId: string | null;
}
export interface TeamVisualMobileRevokeReady { schema: "team-visual-revoke-ready/v1"; actionNonce: string; issuedAtMs: number; expiresAtMs: number;
  projectId: string; stateIds: string[]; expectedDecisionVersion: number; record: TeamVisualMobileDecisionRecord }
export type TeamVisualMobileDecisionResult = TeamVisualMobileDecisionReady | TeamVisualMobileRevokeReady
  | { schema: "team-visual-mobile-decision-closed/v1"; routeLeaseId: string; closed: true }
  | { schema: "team-visual-decision-recorded/v1"; projectId: string; commandId: string; eventId: string; record: TeamVisualMobileDecisionRecord }
  | { schema: "team-visual-decision-read/v1"; projectId: string; record: TeamVisualMobileDecisionRecord }
  | { schema: "team-visual-decision-lookup/v1"; projectId: string; commandId: string; outcome: "recorded"; record: TeamVisualMobileDecisionRecord }
  | { schema: "team-visual-decision-lookup/v1"; projectId: string; commandId: string; outcome: "not_found"; record: null };
const UUID = /^[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/i, ID = /^[a-f0-9]{32}$/, LABEL = /^[A-Za-z0-9_.:-]{1,128}$/;
function invalid(code = "INVALID_INPUT"): never { throw Object.assign(Error(code), { code }); }
const text = (v: unknown, pattern: RegExp): boolean => typeof v === "string" && pattern.test(v) && !/[\r\n]/.test(v);
const positive = (v: unknown): boolean => typeof v === "number" && Number.isSafeInteger(v) && v > 0;
export function isTeamVisualMobileDecisionMethod(method: unknown): method is TeamVisualMobileDecisionMethod { return TEAM_VISUAL_MOBILE_DECISION_METHODS.includes(method as TeamVisualMobileDecisionMethod); }
/** Descriptor snapshot happens synchronously before any await; no getter,
 * toJSON, path, raw request or supplied identity may enter this capability. */
export function validateTeamVisualMobileDecisionParams(method: TeamVisualMobileDecisionMethod, value: unknown): TeamVisualMobileDecisionParams {
  if (!isTeamVisualMobileDecisionMethod(method) || !value || typeof value !== "object" || Array.isArray(value)) invalid();
  const common = ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "threadId"], event = ["commandId", "eventId", "inputText", "tapAtMs", "foregroundGeneration"];
  const extra = method.endsWith(".prepare_decision") ? ["reviewSessionId", "decision", "routeLeaseId", "routeAuthorizationExpiresAtMs"] : method.endsWith(".decide") ? ["projectId", "reviewSessionId", "presentationId", "displayGeneration", "decision", "actionNonce", "routeLeaseId", ...event]
    : method.endsWith(".decision_get") ? ["projectId", "decisionId"] : method.endsWith(".decision_lookup") ? ["projectId", "commandId"]
    : method.endsWith(".prepare_revoke") ? ["projectId", "decisionId", "stateIds", "routeLeaseId", "routeAuthorizationExpiresAtMs"]
    : method.endsWith(".decision_close") ? ["routeLeaseId"] : ["projectId", "actionNonce", "routeLeaseId", ...event];
  const ds = Object.getOwnPropertyDescriptors(value), keys = [...common, ...extra].sort();
  if (Reflect.ownKeys(value).length !== keys.length || Object.keys(ds).sort().join(",") !== keys.join(",") || Object.values(ds).some(d => !Object.hasOwn(d, "value"))) invalid();
  const p = Object.fromEntries(keys.map(k => [k, ds[k].value]));
  if (!text(p.expectedRuntimeInstanceId, UUID) || !text(p.expectedAppServerInstanceId, UUID) || !text(p.threadId, LABEL)) invalid();
  for (const k of ["reviewSessionId", "presentationId", "actionNonce", "commandId", "eventId", "routeLeaseId"]) if (k in p && !text(p[k], UUID)) invalid();
  if ("routeAuthorizationExpiresAtMs" in p && (typeof p.routeAuthorizationExpiresAtMs !== "string" || !/^[1-9][0-9]{0,19}$/.test(p.routeAuthorizationExpiresAtMs)
    || BigInt(p.routeAuthorizationExpiresAtMs) > 18446744073709551615n)) invalid();
  for (const k of ["projectId", "decisionId"]) if (k in p && !text(p[k], ID)) invalid();
  for (const k of ["displayGeneration", "tapAtMs", "foregroundGeneration"]) if (k in p && !positive(p[k])) invalid();
  if ("decision" in p && p.decision !== "approve" && p.decision !== "reject") invalid();
  if ("stateIds" in p) { if (!Array.isArray(p.stateIds) || !p.stateIds.length || p.stateIds.length > 32) invalid();
    const ds = Object.getOwnPropertyDescriptors(p.stateIds); if (Reflect.ownKeys(ds).length !== p.stateIds.length + 1 || Object.values(ds).some(d => !Object.hasOwn(d, "value"))) invalid();
    p.stateIds = Array.from({ length: p.stateIds.length }, (_, i) => ds[String(i)]?.value);
    if (!p.stateIds.every((v: unknown) => text(v, LABEL)) || new Set(p.stateIds).size !== p.stateIds.length) invalid(); }
  if ("inputText" in p) { const v = p.inputText; if (typeof v !== "string" || !v.trim() || Buffer.byteLength(v) > 4096 || /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f]/.test(v) || Buffer.from(v).toString("utf8") !== v) invalid(); }
  return p as unknown as TeamVisualMobileDecisionParams;
}
/** Dedicated responses have no arbitrary metadata/raw-signing extension. */
export function validateTeamVisualMobileDecisionResult(method: TeamVisualMobileDecisionMethod, value: unknown, p: TeamVisualMobileDecisionParams): TeamVisualMobileDecisionResult {
  const raw = JSON.stringify(value); if (typeof raw !== "string" || Buffer.byteLength(raw) > 65536) invalid();
  const r = parseTeamJSON(raw) as any;
  const exact = (keys: string) => { if (!r || Array.isArray(r) || Object.keys(r).sort().join(",") !== keys.split(",").sort().join(",")) invalid(); };
  const states = (v: unknown, max: number) => Array.isArray(v) && v.length > 0 && v.length <= max && new Set(v).size === v.length && v.every(s => text(s, LABEL));
  if (method.endsWith(".decision_close")) {
    exact("schema,routeLeaseId,closed"); if (r.schema !== "team-visual-mobile-decision-closed/v1" || r.routeLeaseId !== p.routeLeaseId || r.closed !== true) invalid();
  } else if (method.endsWith(".prepare_decision")) {
    exact("schema,actionNonce,issuedAtMs,expiresAtMs,reviewSessionId,presentationId,displayGeneration,decision,projectId,candidateId,sourceRunId,challengeId,challengeDigest,manifestDigest,galleryDigest,stateIds,requirementIds,expectedDecisionVersion,displayReceiptId");
    if (r.schema !== "team-visual-decision-ready/v1" || r.reviewSessionId !== p.reviewSessionId || !text(r.reviewSessionId,UUID) || r.decision !== p.decision || !["approve","reject"].includes(r.decision) || !text(r.presentationId, UUID)
      || !positive(r.displayGeneration) || ![r.projectId,r.candidateId,r.sourceRunId,r.challengeId].every(v => text(v, ID))
      || ![r.challengeDigest,r.manifestDigest,r.galleryDigest].every(v => text(v, /^[a-f0-9]{64}$/)) || !states(r.stateIds,32) || !states(r.requirementIds,128)
      || !(r.displayReceiptId === null || text(r.displayReceiptId,ID)) || (r.decision === "approve" ? r.displayReceiptId === null : r.displayReceiptId !== null)) invalid();
  } else if (method.endsWith(".prepare_revoke")) {
    exact("schema,actionNonce,issuedAtMs,expiresAtMs,projectId,stateIds,expectedDecisionVersion,record");
    r.record = readTeamVisualMobileDecisionRecord(r.record);
    if (r.schema !== "team-visual-revoke-ready/v1" || r.record.decision !== "approve" || r.record.decision_id !== p.decisionId || !states(r.stateIds,32)
      || canonicalJSON(r.stateIds) !== canonicalJSON([...p.stateIds!].sort()) || r.expectedDecisionVersion !== r.record.current_scope_version
      || !r.stateIds.every((id:string) => r.record.effective_states.some((s:any) => s.state_id===id && s.state==="approved" && s.decision_id===r.record.decision_id))) invalid();
  } else {
    const lookup = method.endsWith(".decision_lookup"), read = method.endsWith(".decision_get");
    exact(lookup ? "schema,projectId,commandId,outcome,record" : read ? "schema,projectId,record" : "schema,projectId,commandId,eventId,record");
    if (r.schema !== (lookup ? "team-visual-decision-lookup/v1" : read ? "team-visual-decision-read/v1" : "team-visual-decision-recorded/v1")
      || !read && (r.commandId !== p.commandId || !text(r.commandId,UUID)) || !read && !lookup && (r.eventId !== p.eventId || !text(r.eventId,UUID))) invalid();
    if (lookup && r.outcome === "not_found") { if (r.record !== null) invalid(); }
    else { if (lookup && r.outcome !== "recorded") invalid(); r.record = readTeamVisualMobileDecisionRecord(r.record);
      if (read && r.record.decision_id !== p.decisionId) invalid(); }
  }
  if ("actionNonce" in r && (!text(r.actionNonce,UUID) || !positive(r.issuedAtMs) || !positive(r.expiresAtMs) || r.expiresAtMs <= r.issuedAtMs
    || r.expiresAtMs-r.issuedAtMs > 60000 || !Number.isSafeInteger(r.expectedDecisionVersion) || r.expectedDecisionVersion < 0 || r.expectedDecisionVersion >= Number.MAX_SAFE_INTEGER)) invalid();
  if ("projectId" in r && !text(r.projectId,ID)) invalid();
  if (p.projectId && r.projectId !== p.projectId) invalid();
  return r;
}
interface RouteLease { scope: string; identity: object; guard: TeamVisualSourceGuard; id: string; deadline: bigint; abort: AbortController }
interface Lease { scope: string; identity: object; guard: TeamVisualSourceGuard; route: RouteLease; nonce: string; issuedAtMs: number; expiresAtMs: number;
  kind: "approve" | "reject" | "revoke"; projectId: string; capture?: TeamVisualMobileDecisionCapture; revoke?: TeamVisualMobileRevokeContext;
  stateIds: string[]; reviewSessionId?: string; claimed: boolean }
const scopeKey = (p: TeamVisualMobileDecisionScope) => canonicalJSON([p.expectedRuntimeInstanceId, p.expectedAppServerInstanceId, p.threadId]);
export class TeamVisualMobileDecisionIPC {
  private readonly leases = new Map<string, Lease>(); private readonly routes = new Map<string, RouteLease>(); private disposed = false;
  constructor(private readonly ports: { reviews: Pick<TeamVisualMobileIPC, "captureDecision">;
    context(projectId: string, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileDecisionContext>;
    identity(context: TeamVisualMobileDecisionContext): TeamVisualMobileDecisionIdentity; now?(): number }) {}
  dispose(): void { this.disposed = true; for (const r of this.routes.values()) r.abort.abort(); this.routes.clear(); this.leases.clear(); }
  private now(): number { const n = (this.ports.now ?? Date.now)(); if (!positive(n)) invalid(); return n; }
  private check(l: Lease, p: TeamVisualMobileDecisionParams, guard: TeamVisualSourceGuard): void {
    guard.assertCurrent(); guard.assertCallCurrent(); l.guard.assertCurrent();
    this.checkRoute(l.route, p, guard);
    if (this.disposed || this.leases.get(l.nonce) !== l || l.identity !== guard.identity || l.scope !== scopeKey(p) || this.now() >= l.expiresAtMs) invalid("STALE_SNAPSHOT");
    l.capture?.assertCurrent();
  }
  private checkRoute(r: RouteLease, p: TeamVisualMobileDecisionParams, guard: TeamVisualSourceGuard): void {
    guard.assertCurrent(); guard.assertCallCurrent(); r.guard.assertCurrent(); r.abort.signal.throwIfAborted();
    if (this.disposed || this.routes.get(r.id) !== r || r.id !== p.routeLeaseId || r.identity !== guard.identity || r.scope !== scopeKey(p)
      || BigInt(this.now()) >= r.deadline) invalid("STALE_SNAPSHOT");
  }
  private route(p: TeamVisualMobileDecisionParams, guard: TeamVisualSourceGuard, close = false): RouteLease {
    const existing = this.routes.get(p.routeLeaseId!);
    if (existing) {
      if (existing.identity !== guard.identity || existing.scope !== scopeKey(p)) invalid("STALE_SNAPSHOT");
      if (!close && (existing.deadline !== BigInt(p.routeAuthorizationExpiresAtMs!) || existing.abort.signal.aborted)) invalid("STALE_SNAPSHOT");
      return existing;
    }
    // Retain tombstones for this IPC session: a delayed prepare must never
    // recreate a route closed before that prepare reached the receiver.
    for (const [id, r] of this.routes) { try { r.guard.assertCurrent(); } catch { r.abort.abort(); this.routes.delete(id); } }
    if (this.routes.size >= 256) invalid("CAPABILITY_UNAVAILABLE");
    const r: RouteLease = { id: p.routeLeaseId!, scope: scopeKey(p), identity: guard.identity, guard,
      deadline: close ? 0n : BigInt(p.routeAuthorizationExpiresAtMs!), abort: new AbortController() };
    if (close) r.abort.abort(); this.routes.set(r.id, r); return r;
  }
  private lease(p: TeamVisualMobileDecisionParams, guard: TeamVisualSourceGuard, value: Omit<Lease, "scope" | "identity" | "guard" | "nonce" | "issuedAtMs" | "claimed">): Lease {
    for (const [key, old] of this.leases) { try { old.guard.assertCurrent(); } catch { this.leases.delete(key); continue; }
      if (this.now() >= old.expiresAtMs || old.identity === guard.identity && old.kind === value.kind && old.reviewSessionId === value.reviewSessionId && old.projectId === value.projectId) this.leases.delete(key); }
    if (this.leases.size >= 64) invalid("CAPABILITY_UNAVAILABLE");
    const l: Lease = { ...value, scope: scopeKey(p), identity: guard.identity, guard, nonce: randomUUID(), issuedAtMs: this.now(), claimed: false };
    if (l.expiresAtMs <= l.issuedAtMs) invalid("STALE_SNAPSHOT"); this.leases.set(l.nonce, l); return l;
  }
  async call(method: TeamVisualMobileDecisionMethod, value: unknown, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileDecisionResult> {
    const p = validateTeamVisualMobileDecisionParams(method, value); guard.assertCurrent(); guard.assertCallCurrent(); if (this.disposed) invalid("BRIDGE_DISPOSED");
    if (method === "team.visual_mobile.decision_close") {
      const r = this.route(p, guard, true); r.abort.abort();
      for (const [id, l] of this.leases) if (l.route === r) this.leases.delete(id);
      return { schema: "team-visual-mobile-decision-closed/v1", routeLeaseId: p.routeLeaseId!, closed: true };
    }
    const preparing = method === "team.visual_mobile.prepare_decision" || method === "team.visual_mobile.prepare_revoke";
    const route = preparing ? this.route(p, guard) : undefined;
    if (route) this.checkRoute(route, p, guard);
    const expires = (limit: number) => Number(route!.deadline < BigInt(limit) ? route!.deadline : BigInt(limit));
    if (method === "team.visual_mobile.prepare_decision") {
      const capture = this.ports.reviews.captureDecision({ ...p, reviewSessionId: p.reviewSessionId! }, guard, p.decision === "approve"), c = capture.challenge, v = c.payload;
      const l = this.lease(p, guard, { route: route!, kind: p.decision!, projectId: v.project_id, capture, reviewSessionId: p.reviewSessionId, stateIds: [...v.state_ids], expiresAtMs: expires(Math.min(this.now() + 60000, capture.expiresAtMs, c.expires_at_ms)) });
      return { schema: "team-visual-decision-ready/v1", actionNonce: l.nonce, issuedAtMs: l.issuedAtMs, expiresAtMs: l.expiresAtMs,
        reviewSessionId: p.reviewSessionId!, presentationId: capture.presentationId, displayGeneration: capture.displayGeneration, decision: p.decision!, projectId: v.project_id,
        candidateId: v.candidate_id, sourceRunId: v.source_run_id, challengeId: c.challenge_id, challengeDigest: c.challenge_digest, manifestDigest: v.manifest_digest, galleryDigest: v.gallery_digest,
        stateIds: [...v.state_ids], requirementIds: [...v.requirement_ids], expectedDecisionVersion: v.expected_decision_version, displayReceiptId: p.decision === "approve" ? capture.receipt!.display_receipt_id : null };
    }
    const context = await this.ports.context(p.projectId!, guard); guard.assertCurrent(); guard.assertCallCurrent(); context.assertCurrent();
    if (route) this.checkRoute(route, p, guard);
    if (context.journal.projectId !== p.projectId) invalid();
    const makeClient = (r?: RouteLease) => new TeamVisualMobileDecisionClient({ ...context,
      signal: r ? AbortSignal.any([context.signal, r.abort.signal]) : context.signal, identity: () => this.ports.identity(context), now: () => this.now(),
      assertCurrent: () => { context.assertCurrent(); guard.assertCurrent(); guard.assertCallCurrent(); if (r) this.checkRoute(r, p, guard); } });
    const client = makeClient(route);
    if (method === "team.visual_mobile.decision_get") return { schema: "team-visual-decision-read/v1", projectId: p.projectId!, record: await client.get(p.decisionId!) };
    if (method === "team.visual_mobile.decision_lookup") { const record = await client.lookup(p.commandId!); return record
      ? { schema: "team-visual-decision-lookup/v1", projectId: p.projectId!, commandId: p.commandId!, outcome: "recorded", record }
      : { schema: "team-visual-decision-lookup/v1", projectId: p.projectId!, commandId: p.commandId!, outcome: "not_found", record: null }; }
    if (method === "team.visual_mobile.prepare_revoke") {
      const revoke = await client.revokeContext(p.decisionId!), r = revoke.decision;
      if (!p.stateIds!.every(id => r.effective_states.some(s => s.state_id === id && s.state === "approved" && s.decision_id === r.decision_id && s.decision_version === r.recorded_version && s.candidate_id === r.candidate_id))) invalid("STALE_SNAPSHOT");
      this.checkRoute(route!, p, guard);
      const l = this.lease(p, guard, { route: route!, kind: "revoke", projectId: p.projectId!, stateIds: [...p.stateIds!].sort(), revoke, expiresAtMs: expires(Math.min(this.now() + 60000, revoke.expires_at_ms)) });
      return { schema: "team-visual-revoke-ready/v1", actionNonce: l.nonce, issuedAtMs: l.issuedAtMs, expiresAtMs: l.expiresAtMs, projectId: p.projectId!, stateIds: [...l.stateIds], expectedDecisionVersion: r.current_scope_version, record: r };
    }
    // Unknown writes never receive another nonce/signature/send opportunity.
    const prior = context.journal.read(mobileDecisionKey(p.commandId!));
    if (prior) {
      if (prior.eventId !== p.eventId || prior.decision !== (method.endsWith(".revoke") ? "revoke" : p.decision)) invalid();
      // Original input text is immutable even when only a fact is being read.
      const raw = JSON.parse(prior.requestRaw), e = raw.payload?.event ?? raw.reject_payload?.event ?? JSON.parse(raw.decision_raw).source_event;
      if (e.input_sha256 !== teamBytesDigest(p.inputText!)) invalid();
      const record = await client.lookup(p.commandId!); if (!record) invalid("RECONCILE_REQUIRED");
      return { schema: "team-visual-decision-recorded/v1", projectId: p.projectId!, commandId: p.commandId!, eventId: p.eventId!, record };
    }
    const l = this.leases.get(p.actionNonce!); if (!l) invalid("STALE_SNAPSHOT"); this.check(l, p, guard);
    if (l.claimed || l.projectId !== p.projectId || p.tapAtMs! < l.issuedAtMs || p.tapAtMs! >= l.expiresAtMs
      || l.kind !== (method.endsWith(".revoke") ? "revoke" : p.decision)) invalid("STALE_SNAPSHOT");
    if (l.capture && (p.reviewSessionId !== l.reviewSessionId || p.presentationId !== l.capture.presentationId || p.displayGeneration !== l.capture.displayGeneration
      || l.capture.displayedAtMs !== undefined && p.tapAtMs! < l.capture.displayedAtMs)) invalid("STALE_SNAPSHOT");
    l.claimed = true; const check = () => this.check(l, p, guard), event = p as TeamVisualMobileTap;
    const writer = makeClient(l.route);
    const record = l.kind === "revoke" ? await writer.revoke(l.revoke!, l.stateIds, l.nonce, event, check) : await writer.decide(l.capture!, l.kind, event, check);
    return { schema: "team-visual-decision-recorded/v1", projectId: p.projectId!, commandId: p.commandId!, eventId: p.eventId!, record };
  }
}
