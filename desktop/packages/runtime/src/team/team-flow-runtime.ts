import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest } from "./team-context-protocol";
import { dispatchDecimal, parseDispatchJSON, type TeamDispatchInboxScope } from "./team-dispatch-inbox-store";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlAction, TeamControlTransport } from "./team-control-protocol";
import { TeamFlowJournal, type TeamFlowRecord } from "./team-flow-journal";
import { completedTeamModelResponse, validateTeamModelSSE, verifyTeamRoleBundle, type TeamModelGrant } from "./team-owned-provider";
import { TeamProviderHistory, type TeamProviderHistoryJournal } from "./team-provider-history";
import { extractTeamRoleReportJSON } from "./team-role-report-text";
import { TeamProjectRoleResidents } from "./team-project-role-residents";

type ObjectValue = Record<string, unknown>;
export const TEAM_FLOW_CHECK_LANE = Object.freeze({ schema: "team-flow-check-lane/v1", scheduling: "independent", max_parallel: 2 });
function fail(): never { throw Error("team_flow_contract_invalid"); }
function object(value: unknown): ObjectValue { return value && typeof value === "object" && !Array.isArray(value) ? value as ObjectValue : fail(); }
function id(value: unknown): string { return typeof value === "string" && /^[a-f0-9]{32}$/.test(value) ? value : fail(); }
function integer(value: unknown, max = Number.MAX_SAFE_INTEGER): number {
  const text = dispatchDecimal(value, true), n = Number(text); if (!Number.isSafeInteger(n) || n > max) fail(); return n;
}
function equal(actual: unknown, expected: unknown): void { if (actual !== expected) fail(); }
export interface TeamFlowRuntimePorts {
  residentActors?: TeamProjectRoleResidents;
  runId: string; scope(run: ObjectValue): TeamDispatchInboxScope;
  transport: TeamControlTransport; journal(scope: TeamDispatchInboxScope): TeamFlowJournal;
  history: TeamProviderHistoryJournal; historyRaw(): string;
  assertCurrent(): void; forward(body: string, signal: AbortSignal): Promise<Response>;
  executionGuard(bundle: ObjectValue): () => void;
  commitCandidate(run: ObjectValue, candidate: ObjectValue, signal: AbortSignal): Promise<void>;
  now?(): number;
}
/** No capability advertisement lives here. Only an accepted context carrying
 * the independently reviewed lane can construct this native-session consumer. */
export class TeamFlowRuntime {
  private readonly residentActors: TeamProjectRoleResidents;
  private readonly abort = new AbortController();
  private readonly jobs = new Map<string, Promise<void>>();
  private readonly claims = new Map<string, number>();
  private loop?: Promise<void>;
  private failure?: string;
  private readonly deferred = new Map<string, { checkId: string; state: string; stepId: string; requestDigest: string; claimDeadlineAtMs: number | null; reason: string; resumeCondition: string }>();
  private readonly stoppedChecks = new Set<string>();
  constructor(private readonly ports: TeamFlowRuntimePorts) { id(ports.runId); this.residentActors = ports.residentActors ?? new TeamProjectRoleResidents(); }
  get lastError(): string | undefined { return this.failure; }
  observations(): ReadonlyArray<Readonly<{ checkId: string; state: string; stepId: string; requestDigest: string; claimDeadlineAtMs: number | null; reason: string; resumeCondition: string }>> {
    this.check(); return [...this.deferred.values()].map(value => Object.freeze({ ...value }));
  }
  private now(): number { return (this.ports.now ?? Date.now)(); }
  private check(signal = this.abort.signal): void { signal.throwIfAborted(); this.abort.signal.throwIfAborted(); this.ports.assertCurrent(); }
  start(): void {
    if (this.loop) return;
    this.loop = (async () => {
      while (!this.abort.signal.aborted) {
        try { await this.poll(); } catch (e) { this.failure = e instanceof Error ? e.message : "team_flow_failed"; }
        if (this.abort.signal.aborted) break;
        await new Promise<void>(resolve => {
          const done = () => { clearTimeout(timer); this.abort.signal.removeEventListener("abort", done); resolve(); };
          const timer = setTimeout(done, 30_000); this.abort.signal.addEventListener("abort", done, { once: true });
        });
      }
    })();
  }
  async stop(reason: unknown = Error("team_flow_stopped")): Promise<void> {
    this.abort.abort(reason);
    let timer: ReturnType<typeof setTimeout> | undefined;
    try { await Promise.race([Promise.allSettled([...(this.loop ? [this.loop] : []), ...this.jobs.values()]),
      new Promise<void>(resolve => { timer = setTimeout(resolve, 2500); })]); }
    finally { if (timer) clearTimeout(timer); }
  }
  /** Tests and diagnostic callers can observe bounded jobs without driving the
   * ordinary role coordinator. A model that ignores cancellation cannot restart. */
  async idle(): Promise<void> { await Promise.all([...this.jobs.values()]); }
  private async bounded<T>(milliseconds: number, work: (signal: AbortSignal, check: () => void) => Promise<T>): Promise<T> {
    this.check(); if (milliseconds <= 0) throw Error("team_flow_deadline");
    const deadline = new AbortController(), signal = AbortSignal.any([this.abort.signal, deadline.signal]);
    const end = performance.now() + milliseconds;
    const check = () => { if (performance.now() >= end) deadline.abort(Error("team_flow_deadline")); this.check(signal); };
    let reject!: (e: unknown) => void;
    const stopped = new Promise<never>((_, r) => { reject = r; });
    const cancel = () => reject(signal.reason), timer = setTimeout(() => deadline.abort(Error("team_flow_deadline")), milliseconds);
    signal.addEventListener("abort", cancel, { once: true });
    try { check(); return await Promise.race([work(signal, check), stopped]); }
    finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); }
  }
  private async control(action: TeamControlAction, body?: string, selectors: { candidateId?: string; taskId?: string } = {}, budget = 5000): Promise<{ raw: string; data: ObjectValue }> {
    return this.bounded(budget, async (signal, check) => {
      const transport: TeamControlTransport = { teamContextCapabilities: () => this.ports.transport.teamContextCapabilities(),
        teamControl: (request, signal) => { check(); return this.ports.transport.teamControl(request, signal); } };
      const response = await typedTeamClient(transport)(action, body === undefined ? undefined : Buffer.from(body), { runId: this.ports.runId, ...selectors }, signal);
      check(); const raw = new TextDecoder("utf-8", { fatal: true }).decode(response.body), value = object(parseDispatchJSON(raw));
      if (response.status !== 200 || value.success !== true) throw Error("team_flow_control_" + action);
      return { raw, data: object(value.data) };
    });
  }
  async poll(): Promise<void> {
    this.check(); const { data: snapshot } = await this.control("run_flow_checks_get"); this.check();
    const run = object(snapshot.run); equal(run.id, this.ports.runId); const scope = this.ports.scope(run);
    equal(snapshot.schema, "team-flow-check/v1"); equal(snapshot.run_id, this.ports.runId);
    if (!Array.isArray(snapshot.items) || snapshot.items.length > 100) fail();
    for (const raw of snapshot.items) {
      const item = object(raw), checkId = String(item.id); teamDigest(checkId);
      if (this.jobs.has(checkId) || this.jobs.size >= 2) continue;
      const prior = this.ports.journal(scope).read(checkId), historical = prior?.state === "complete";
      if (prior?.state === "not_sent") continue;
      if (item.not_sent_receipt && prior && (prior.state === "claimed" || prior.state === "sent")) {
        this.ports.journal(scope).settleNotSent(prior, canonicalJSON(item.not_sent_receipt));
        this.deferred.delete(checkId); this.stoppedChecks.delete(checkId);
        continue;
      }
      if (this.stoppedChecks.has(checkId)) continue;
      // Receiving/reconciling a real result is not a new model invocation.
      // Missing policy data from an older server grants no automatic patrol.
      if (!this.activityAllows(snapshot) && !historical && prior?.state !== "sent" && prior?.state !== "acked") continue;
      if (!historical && (!["planning", "awaiting_client_commit", "running", "awaiting_quiescence", "awaiting_user"].includes(String(run.state)) || item.current_scope !== true || item.prior_check_id
        || item.original_attempt_changed === true || item.frozen_input_state !== "available" || item.check_performed === true
        || !["assistant_flow_check", "expert_flow_check"].includes(String(item.kind)))) continue;
      equal(item.canonical_root_id, scope.runId); equal(item.workspace_epoch, scope.workspaceEpoch);
      if (!historical) { equal(item.run_version, scope.runVersion); equal(item.worker_epoch, scope.workerEpoch);
        if (integer(item.claim_due_at) * 1000 > this.now()) continue; }
      const role = item.kind === "assistant_flow_check" ? "assistant" : item.kind === "expert_flow_check" ? "technical_expert" : fail();
      const job = this.residentActors.deliver(scope, role, checkId, this.abort.signal, () => this.check(), () => this.execute(scope, item)).catch(e => {
        this.failure = e instanceof Error ? e.message : "team_flow_failed";
        if (!this.abort.signal.aborted) try {
          const record = this.ports.journal(scope).read(checkId);
          if (record) this.defer(record, this.failure, !/control_|ACK-lost|handoff_commit_unverified/.test(this.failure));
        } catch { /* Revoked scope never reads credentials or writes a later fact. */ }
      });
      this.jobs.set(checkId, job); void job.finally(() => { if (this.jobs.get(checkId) === job) this.jobs.delete(checkId); });
    }
  }
  private activityAllows(snapshot: ObjectValue): boolean {
    const a = snapshot.activity;
    if (!a || typeof a !== "object" || Array.isArray(a)) return false;
    const value = a as ObjectValue;
    return value.policy === "team-patrol-low-activity/v1" && value.state === "active"
      && value.allow_model_review === true && value.count_capped === true
      && value.minimum === "10" && value.observed_requests === "10"
      && typeof value.window_start === "string" && typeof value.window_end === "string"
      && /^[0-9]{1,15}$/.test(value.window_start) && /^[0-9]{1,15}$/.test(value.window_end)
      && Number(value.window_end) - Number(value.window_start) === 3600;
  }
  private defer(record: TeamFlowRecord, reason: string, stable: boolean): void {
    const data = record.claimRaw ? object(object(parseDispatchJSON(record.claimRaw)).data) : {};
    this.deferred.set(record.checkId, { checkId: record.checkId, state: record.state === "sent" ? "unknown" : "deferred", stepId: String(data.step_id ?? ""), requestDigest: teamBytesDigest(record.requestRaw),
      claimDeadlineAtMs: record.claimRaw ? integer(data.deadline_at) * 1000 : null, reason, resumeCondition: record.state === "sent" ? "Obtain original server model response/billing facts through an authenticated recovery source; never resend the model."
        : "Inspect the original claim/step/result under the same owner and workspace; explicitly resume after the original uncertainty is resolved." });
    if (stable) this.stoppedChecks.add(record.checkId);
  }
  private claim(raw: string, record: TeamFlowRecord): { value: ObjectValue; grant: ObjectValue; modelGrant: TeamModelGrant; deadline: number; maxOutput: number } {
    const value = object(object(parseDispatchJSON(raw)).data), request = object(parseTeamJSON(record.requestRaw)), s = record.scope;
    if (Object.keys(value).sort().join(",") !== "check_id,deadline_at,grant,lease_until,max_output_tokens,model_step_idempotency_key,reconciliation_required,replay,schema,step_id") fail();
    equal(value.schema, "team-flow-check-claim/v1"); equal(value.check_id, record.checkId); id(value.step_id);
    equal(value.model_step_idempotency_key, "flow-" + record.checkId);
    if (typeof value.replay !== "boolean" || typeof value.reconciliation_required !== "boolean") fail();
    const grant = object(value.grant), deadline = integer(value.deadline_at) * 1000, lease = integer(value.lease_until) * 1000;
    const maxOutput = integer(value.max_output_tokens, 65536);
    for (const [field, expected] of Object.entries({ run_id: s.runId, client_instance_id: s.clientInstanceId, workspace_id: s.workspaceId,
      workspace_epoch: s.workspaceEpoch, run_version: s.runVersion, worker_epoch: s.workerEpoch, token: request.grant_token })) equal(grant[field], expected);
    if (deadline > this.now() + 600_000 || lease > deadline || integer(grant.expires_at) * 1000 !== deadline
      || !Array.isArray(grant.allowed_tools) || grant.allowed_tools.length || !Array.isArray(grant.write_paths) || grant.write_paths.length) fail();
    id(grant.task_id); id(grant.grant_id); id(grant.dispatch_id); teamDigest(grant.bundle_digest); teamDigest(grant.capabilities_digest);
    for (const k of ["model", "reasoning_effort"]) if (typeof grant[k] !== "string" || !grant[k] || String(grant[k]).length > 256) fail();
    const modelGrant: TeamModelGrant = { run_id: s.runId, task_id: String(grant.task_id), grant_id: String(grant.grant_id),
      grant_token: String(grant.token), client_instance_id: s.clientInstanceId, model: String(grant.model), reasoning_effort: String(grant.reasoning_effort), bundle_digest: String(grant.bundle_digest) };
    return { value, grant, modelGrant, deadline, maxOutput };
  }
  private async execute(scope: TeamDispatchInboxScope, item: ObjectValue): Promise<void> {
    const p = this.ports, checkId = String(item.id), journal = p.journal(scope);
    let record = journal.prepare(checkId, p.historyRaw()); this.check();
    if (record.state === "acked" || record.state === "not_sent") return;
    if (record.state === "sent") {
      const claim = this.claim(record.claimRaw!, record);
      this.deferred.set(checkId, { checkId, state: "unknown", stepId: String(claim.value.step_id), requestDigest: teamBytesDigest(record.requestRaw), claimDeadlineAtMs: claim.deadline,
        reason: "original_model_send_outcome_unknown", resumeCondition: "Obtain original server model response/billing facts; no raw-response recovery endpoint is available. Never issue another model step." });
      return;
    }
    if (record.state === "prepared") {
      const attempts = this.claims.get(checkId) ?? 0; if (attempts >= 3) { this.defer(record, "claim_query_budget_exhausted", true); return; }
      this.claims.set(checkId, attempts + 1);
      const reply = await this.control("flow_check_claim", record.requestRaw, { candidateId: checkId }, 9000); this.check();
      this.claim(reply.raw, record);
      record = journal.transition(record, "claimed", { claimRaw: reply.raw });
    }
    const claim = this.claim(record.claimRaw!, record);
    if (record.state === "claimed") {
      equal(canonicalJSON(scope), canonicalJSON(record.scope));
      if (claim.value.reconciliation_required === true || claim.deadline <= this.now()) {
        this.defer(record, claim.value.reconciliation_required === true ? "original_claim_requires_reconciliation" : "original_claim_expired", true); return;
      }
      const { raw: bundleReply, data: numericBundle } = await this.control("role_bundle_get", undefined, { taskId: claim.modelGrant.task_id }, Math.min(5000, claim.deadline - this.now())); this.check();
      const bundle = object(object(parseTeamJSON(bundleReply)).data);
      verifyTeamRoleBundle(bundle, claim.modelGrant);
      equal(numericBundle.project_id, scope.projectId); equal(numericBundle.workspace_epoch, scope.workspaceEpoch);
      equal(numericBundle.input_snapshot_id, item.input_snapshot_id); equal(numericBundle.deadline, String(claim.deadline / 1000));
      if (bundle.allowed_tools !== null && (!Array.isArray(bundle.allowed_tools) || bundle.allowed_tools.length)
        || bundle.write_paths !== null && (!Array.isArray(bundle.write_paths) || bundle.write_paths.length)
        || numericBundle.remaining_model_steps !== "1") fail();
      const role = object(bundle.role_snapshot);
      equal(role.role_key, item.kind === "assistant_flow_check" ? "assistant" : "technical_expert"); equal(claim.grant.role_key, role.role_key);
      const current = await this.control("run_flow_checks_get"); this.check();
      const currentRun = object(current.data.run);
      equal(canonicalJSON(p.scope(currentRun)), canonicalJSON(scope)); equal(currentRun.capabilities_digest, claim.grant.capabilities_digest);
      if (!this.activityAllows(current.data)) {
        this.defer(record, "team_patrol_activity_deferred", false);
        return; // Preserve the claim; never mark an unsent model call as sent.
      }
      const executionGuard = p.executionGuard(bundle); executionGuard();
      await this.bounded(Math.min(600_000, claim.deadline - this.now()), async (signal, check) => {
        const authority = () => { check(); executionGuard(); check(); };
        authority(); record = journal.transition(record, "sent", { bundleRaw: bundleReply }, authority);
        const history = new TeamProviderHistory({ schema: "team-flow-history/v1", scope, checkId, stepId: claim.value.step_id }, record.historyRaw, p.history);
        check(); const input = history.prepare([JSON.stringify({ role: "user", content: [{ type: "input_text", text: "Return the read-only flow evaluation required by the original frozen role bundle." }] })], String(claim.value.model_step_idempotency_key));
        const body = JSON.stringify({ model: claim.modelGrant.model, reasoning: { effort: claim.modelGrant.reasoning_effort }, stream: true,
          store: false, tools: [], parallel_tool_calls: false, max_output_tokens: claim.maxOutput,
          metadata: { aiopentool_team: JSON.stringify({ protocol: "team-context/v1", run_id: scope.runId, task_id: claim.modelGrant.task_id,
            grant_id: claim.modelGrant.grant_id, grant_token: claim.modelGrant.grant_token, client_instance_id: scope.clientInstanceId,
            bundle_digest: claim.modelGrant.bundle_digest, model_step_idempotency_key: claim.value.model_step_idempotency_key }) } }).slice(0, -1) + ',"input":' + input + '}';
        authority(); const response = await p.forward(body, signal); authority();
        equal(response.headers.get("X-AiOpenTool-Team-Step-Id"), claim.value.step_id);
        if (!response.ok || !response.body) fail();
        const reader = response.body.getReader(), chunks: Uint8Array[] = []; let bytes = 0;
        try { for (;;) { const next = await reader.read(); authority(); if (next.done) break;
          bytes += next.value.byteLength; if (bytes > 8 * 1024 * 1024) fail(); chunks.push(next.value); }
        } finally { void reader.cancel().catch(() => {}); }
        const sse = new TextDecoder("utf-8", { fatal: true }).decode(Buffer.concat(chunks));
        if (sse.includes(claim.modelGrant.grant_token)) fail();
        validateTeamModelSSE(sse, new Set()); const completed = completedTeamModelResponse(sse);
        const responseObject = object(parseTeamJSON(completed.responseRaw));
        if (!Array.isArray(responseObject.output)) fail();
        const texts = responseObject.output.filter(v => v?.type === "message" && v.role === "assistant").flatMap(v => Array.isArray(v.content) ? v.content.filter((c: ObjectValue) => c.type === "output_text").map((c: ObjectValue) => String(c.text)) : []);
        const resultRaw = extractTeamRoleReportJSON(texts.join("")), result = object(parseTeamJSON(resultRaw));
        equal(result.task_id, claim.modelGrant.task_id); equal(result.role_key, claim.grant.role_key); equal(result.input_snapshot_id, item.input_snapshot_id);
        authority(); record = journal.transition(record, "complete", { responseRaw: completed.responseRaw, resultRaw }, authority);
        authority(); history.observeStep(String(claim.value.step_id)); history.complete(String(claim.value.model_step_idempotency_key), completed.outputRaw); history.markNativeTerminal();
      });
      record = journal.read(checkId)!;
    }
    if (record.state !== "complete") return;
    // Completed result delivery may outlive the model deadline, but it retains
    // the original credential and exact result bytes and cannot issue a model.
    const resultBody = JSON.stringify({ grant_id: claim.modelGrant.grant_id, grant_token: claim.modelGrant.grant_token,
      client_instance_id: scope.clientInstanceId, model_step_id: claim.value.step_id }).slice(0, -1) + ',"result":' + record.resultRaw + '}';
    const reply = await this.control("role_result", resultBody); this.check();
    const candidate = object(object(parseTeamJSON(reply.raw)).data);
    equal(candidate.kind, "flow_check_result"); id(candidate.id); id(candidate.commit_id);
    if (candidate.state !== "proposed" && candidate.state !== "accepted") fail();
    if (candidate.state === "accepted") id(candidate.committed_receipt_id); else equal(candidate.committed_receipt_id, "");
    equal(candidate.flow_check_id, checkId); equal(candidate.task_id, claim.modelGrant.task_id); equal(candidate.candidate_id, candidate.id);
    if (candidate.state === "accepted" && record.candidateRaw) {
      const original = object(parseTeamJSON(record.candidateRaw));
      for (const field of ["id", "commit_id", "content", "file_digest", "payload_digest", "flow_check_id", "flow_submission_id"]) equal(candidate[field], original[field]);
    }
    record = journal.transition(record, "complete", { candidateRaw: JSON.stringify(candidate) });
    const current = await this.control("run_flow_checks_get"); this.check();
    // Version may have advanced for a document rebase, not for another scope.
    const fresh = p.scope(object(current.data.run));
    for (const key of ["accountScope", "authGeneration", "physicalWorkspaceId", "workspaceId", "workspaceEpoch", "projectId", "clientInstanceId", "sessionId", "runId"] as const) equal(fresh[key], scope[key]);
    await this.bounded(9000, async (signal, check) => { check(); await p.commitCandidate(object(object(object(parseTeamJSON(current.raw)).data).run), candidate, signal); check(); });
    this.check(); journal.transition(record, "acked");
    this.deferred.delete(checkId);
  }
}
