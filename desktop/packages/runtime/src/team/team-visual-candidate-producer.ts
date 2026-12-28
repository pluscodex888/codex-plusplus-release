import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { parseTeamDocumentRegistry, type RegistryEntry } from "./team-context-document-registry";
import { parseVisualCandidateDraft, visualDraftDocuments, TEAM_VISUAL_CANDIDATE_REGISTRATION } from "./team-visual-candidate-draft";
import { TeamVisualDesignCandidateClient, TeamVisualDesignCandidateHTTPError, validateTeamVisualDesignCandidate,
  type TeamVisualDesignCandidate, type TeamVisualDesignCandidateSource } from "./team-visual-design-candidate-client";
import { TeamVisualDesignBrowser } from "./team-visual-design-browser";
import { TeamVisualDesignSourcesClient } from "./team-visual-design-sources-client";
import type { TeamContextStore } from "./team-context-store";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { TeamControlTransport } from "./team-control-protocol";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import type { TeamVisualCandidateJournal, VisualRegistrationIntent, VisualRegistrationIssue } from "./team-visual-candidate-journal";
import type { TeamVisualCandidateLocalSources, VisualLocalImage } from "./team-visual-candidate-local-sources";

const pending = (): never => { throw Error("team_visual_candidate_sources_pending"); };
const object = (value: unknown): Record<string, any> => {
  if (!value || typeof value !== "object" || Array.isArray(value)) pending(); return value as Record<string, any>;
};
export interface TeamVisualCandidateProducerPorts {
  store: TeamContextStore; owner: TeamOwnerScopeSnapshot; teamId: string; sessionId: string; clientInstanceId: string;
  journal: TeamVisualCandidateJournal; localSources: TeamVisualCandidateLocalSources; transport: TeamControlTransport;
  assertCurrent(): void;
  inspect(image: VisualLocalImage, signal: AbortSignal, check: () => void): Promise<OwnedTeamToolResult>;
}

/** Production post-ACK producer. It submits proposals only; the existing
 * source/display/human-decision flows remain the sole approval route. */
export class TeamVisualCandidateProducer {
  constructor(private readonly p: TeamVisualCandidateProducerPorts) {}
  issues(runId: string): VisualRegistrationIssue[] {
    this.p.assertCurrent();
    return this.p.journal.issues(runId);
  }
  async advance(run: Record<string, unknown>, signal: AbortSignal): Promise<void> {
    const p = this.p, check = () => { signal.throwIfAborted(); p.assertCurrent(); }; check();
    const bounded = AbortSignal.any([signal, AbortSignal.timeout(5000)]);
    const mayRegister = Array.isArray(run.handoffs) && !run.handoffs.length && ["running", "awaiting_user"].includes(String(run.state));
    // Historical readback uses the original source even after a newer ACK or
    // paused run. New proposals and the single replay still require an active run.
    const seen = new Set<string>();
    for (const intent of p.journal.recoverable(String(run.id))) {
      seen.add(intent.key); if (p.journal.status(intent.key) === "registered") continue;
      await this.tryRegister(intent, bounded, check, mayRegister);
    }
    if (!mayRegister) return;
    if (run.visual_candidate_source === undefined) return; // legacy capability
    let source: TeamVisualDesignCandidateSource, envelope: Record<string, any>;
    try {
      source = this.source(run); envelope = this.context(source);
    } catch (error) {
      check(); p.journal.issue("context:" + String(run.id), String(run.id), this.classify(error, "context")); return;
    }
    const contextStatus = p.journal.status("context:" + String(run.id));
    if (contextStatus && contextStatus !== "registered") p.journal.note("context:" + String(run.id), "registered");
    const registry = parseTeamDocumentRegistry(object(envelope.handoff).content);
    for (const entry of registry?.entries ?? []) {
      if (entry.kind !== "visual_design_candidate_draft" || entry.source.run_id !== run.id) continue;
      const observation = teamBytesDigest(canonicalJSON([run.id, entry]));
      try {
        if (p.journal.status(observation) === "invalid_draft_v1") continue;
        const draftRaw = this.file(envelope, entry.path, entry.sha256);
        let draft: ReturnType<typeof parseVisualCandidateDraft>;
        try { draft = parseVisualCandidateDraft(draftRaw); }
        catch {
          p.journal.issue(observation, source.runId, { status: "invalid_draft_v1", stage: "documents", code: "team_visual_candidate_draft_invalid" });
          continue;
        }
        const key = p.journal.key(source.runId, draft.baseline_id, draft.revision);
        if (seen.has(key) || p.journal.status(key) === "registered") continue;
        const prior = p.journal.get(key);
        if (prior) { await this.tryRegister(prior, bounded, check); continue; }
        this.documents(draftRaw, envelope);
        check();
        const owner = p.owner.owner;
        const manifestRaw = canonicalJSON({ ...draft, schema: "team-visual-design-manifest/v1", scope: {
          user_id: Number(owner.relayUserId), answer_user_id: owner.answerUserId, team_id: source.teamId, template_key: "heavy",
          config_snapshot_digest: source.configSnapshotDigest, project_id: source.projectId, run_id: source.runId,
          session_id: source.sessionId, client_instance_id: source.clientInstanceId, workspace_id: source.workspaceId, workspace_epoch: source.workspaceEpoch },
          input_snapshot_id: source.inputSnapshotId, goal_anchor_digest: source.goalAnchorDigest });
        const intent = p.journal.prepare({ key, source, draftRaw, registryEntryRaw: canonicalJSON(entry), manifestRaw });
        p.journal.note(observation, "registration_pending");
        seen.add(key); await this.tryRegister(intent, bounded, check);
      } catch (error) { check(); p.journal.issue(observation, String(run.id), this.classify(error, "documents")); }
    }
  }
  private source(run: Record<string, unknown>): TeamVisualDesignCandidateSource {
    const p = this.p, s = object(run.visual_candidate_source), r = p.store.registration;
    const keys = "run_id,project_id,session_id,team_id,config_snapshot_digest,client_instance_id,workspace_id,workspace_epoch,input_snapshot_id,goal_anchor_digest";
    if (Object.keys(s).sort().join(",") !== keys.split(",").sort().join(",") || s.run_id !== run.id || s.project_id !== run.project_id
      || s.session_id !== p.sessionId || s.session_id !== run.session_id || s.team_id !== p.teamId
      || s.client_instance_id !== p.clientInstanceId || s.workspace_id !== r.workspaceId || s.workspace_epoch !== r.workspaceEpoch
      || s.input_snapshot_id !== run.input_snapshot_id || s.goal_anchor_digest !== run.goal_anchor_digest) pending();
    return { runId: s.run_id, projectId: s.project_id, sessionId: s.session_id, teamId: s.team_id, configSnapshotDigest: s.config_snapshot_digest,
      clientInstanceId: s.client_instance_id, workspaceId: s.workspace_id, workspaceEpoch: s.workspace_epoch, inputSnapshotId: s.input_snapshot_id, goalAnchorDigest: s.goal_anchor_digest };
  }
  private context(source: TeamVisualDesignCandidateSource): Record<string, any> {
    const p = this.p, { envelope, receipt } = p.store.acceptedRuntimeCandidateContext(source.inputSnapshotId, p.clientInstanceId, p.teamId, p.sessionId, source.projectId);
    if (receipt.context_receipt_id !== source.inputSnapshotId || envelope.team_id !== source.teamId
      || canonicalJSON(object(envelope.tools_capabilities).visual_design_candidate_registration) !== canonicalJSON(TEAM_VISUAL_CANDIDATE_REGISTRATION)) pending();
    return envelope;
  }
  private file(envelope: Record<string, any>, path: string, sha: string): string {
    const files = [...(envelope.file_context ?? []), ...(envelope.constraints ?? [])].filter(f => f.path === path);
    if (files.length !== 1 || files[0].state !== "loaded" || files[0].digest !== sha || teamBytesDigest(files[0].body) !== sha) pending();
    return files[0].body;
  }
  private documents(raw: string, envelope: Record<string, any>): void {
    for (const doc of visualDraftDocuments(parseVisualCandidateDraft(raw))) this.file(envelope, doc.ref.slice(5), doc.sha256);
  }
  private async images(raw: string, signal: AbortSignal, check: () => void): Promise<VisualLocalImage[]> {
    const result: VisualLocalImage[] = []; let bytes = 0;
    for (const image of parseVisualCandidateDraft(raw).images) {
      check(); const local = this.p.localSources.read(image), actual = await this.p.inspect(local, signal, check); check();
      const facts = object(actual.operationFacts), decoded = object(facts.source);
      if (!actual.success || facts.schema !== "team-image-operation/v1" || facts.operation !== "inspect_image"
        || decoded.path !== local.path || decoded.sha256 !== local.sha256 || decoded.size_bytes !== local.sizeBytes || decoded.mime_type !== local.mimeType
        || decoded.width !== image.width_px || decoded.height !== image.height_px) pending();
      bytes += local.sizeBytes; if (bytes > 64 * 1024 * 1024) pending(); result.push(local);
    }
    return result;
  }
  private classify(error: unknown, stage: VisualRegistrationIssue["stage"]): VisualRegistrationIssue {
    let code = "team_visual_" + stage + "_unavailable";
    const localCodes = new Set(["team_visual_candidate_sources_pending", "team_visual_design_candidate_invalid",
      "team_visual_directory_invalid", "team_visual_reconcile_page_limit"]);
    if (error instanceof Error && localCodes.has(error.message)) code = error.message;
    let httpStatus: number | undefined;
    if (error instanceof TeamVisualDesignCandidateHTTPError) {
      httpStatus = error.status;
      try {
        const body = object(parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(error.body)));
        const returned = object(body.error).code;
        if (typeof returned === "string" && /^[a-z][a-z0-9_]{0,127}$/.test(returned)) code = returned;
      } catch { /* Never persist response bodies or arbitrary exception messages. */ }
    }
    let status: VisualRegistrationIssue["status"];
    if (stage === "register" && ["team_context_disabled", "team_result_recovery_only", "team_visual_gateway_required"].includes(code))
      status = "registration_precondition_failed";
    else if (httpStatus === 401 || httpStatus === 403) status = "authorization_required";
    else if (stage === "context" || stage === "register" && httpStatus === 409) status = "registration_precondition_failed";
    else if (stage === "register" && httpStatus !== undefined && httpStatus >= 400 && httpStatus < 500 && httpStatus !== 408 && httpStatus !== 429)
      status = "registration_failed";
    else if (stage === "source_validation") status = "source_validation_failed";
    else if (stage === "documents" || stage === "images" || stage === "sources" && httpStatus === 409) status = "waiting_sources";
    else if (stage === "sources") status = "source_read_failed";
    else status = "registration_outcome_unknown";
    return { status, stage, code, ...(httpStatus === undefined ? {} : { httpStatus }) };
  }
  private async readOriginal(intent: VisualRegistrationIntent, signal: AbortSignal, check: () => void): Promise<TeamVisualDesignCandidate | undefined> {
    const p = this.p, source = intent.source, draft = parseVisualCandidateDraft(intent.draftRaw);
    const browser = new TeamVisualDesignBrowser({
      display: { runId: source.runId, projectId: source.projectId, teamId: source.teamId, threadId: source.sessionId,
        workspaceId: source.workspaceId, workspaceEpoch: source.workspaceEpoch, clientInstanceId: source.clientInstanceId },
      owner: p.owner, physical: p.store.registration.physical, transport: p.transport, signal, assertCurrent: check,
      inspect: async () => { throw Error("team_visual_reconcile_inspection_forbidden"); },
    });
    let cursor = "";
    for (let pages = 0; pages < 32; pages++) {
      const page = await browser.readPage(cursor);
      check();
      for (const item of page.candidates) {
        if (item.rawSHA256 !== teamBytesDigest(intent.manifestRaw) || item.baselineId !== draft.baseline_id || item.revision !== draft.revision
          || canonicalJSON(item.source) !== canonicalJSON(source)) continue;
        const ports = { transport: () => p.transport, ownerScope: async () => p.owner, assertOwnerScope: () => check() };
        const candidate = await new TeamVisualDesignCandidateClient(ports).read(source, item.candidateId, signal);
        check();
        return validateTeamVisualDesignCandidate(candidate, source, p.owner, item.candidateId, intent.manifestRaw);
      }
      if (!page.nextCandidateId) return undefined;
      cursor = page.nextCandidateId;
    }
    throw Error("team_visual_reconcile_page_limit");
  }
  private async tryRegister(intent: VisualRegistrationIntent, signal: AbortSignal, check: () => void, mayRegister = true): Promise<void> {
    const p = this.p;
    let stage: VisualRegistrationIssue["stage"] = "context";
    try {
      const ports = { transport: () => p.transport, ownerScope: async () => p.owner, assertOwnerScope: () => check() };
      let candidate = intent.candidate && validateTeamVisualDesignCandidate(intent.candidate, intent.source, p.owner, undefined, intent.manifestRaw);
      let local: VisualLocalImage[] | undefined;
      const sends = p.journal.sendAttempts(intent.key);
      let lookupClaimed = false;
      if (candidate || sends === 0 && p.journal.status(intent.key) === "registration_outcome_unknown") {
        if (p.journal.status(intent.key) === "authorization_required") return;
        if (!p.journal.claimLookup(intent.key)) return;
        lookupClaimed = true;
      }
      if (!candidate && sends > 0) {
        // A definitive rejection is not missing material and is not retried by
        // polling. Its diagnosis remains visible for correction of the source.
        if (["authorization_required", "registration_precondition_failed", "registration_failed"].includes(p.journal.status(intent.key) ?? "")) return;
        stage = "reconcile";
        if (!p.journal.claimLookup(intent.key)) return;
        lookupClaimed = true;
        candidate = await this.readOriginal(intent, signal, check);
        if (!candidate && (!mayRegister || sends >= 2)) {
          p.journal.issue(intent.key, intent.source.runId, {
            status: "registration_outcome_unknown", stage, code: sends >= 2 ? "team_visual_registration_replay_exhausted" : "team_visual_registration_awaiting_active_run",
          });
          return;
        }
      }
      if (!candidate) {
        if (!mayRegister) return;
        if (sends === 0) {
          stage = "context";
          const envelope = this.context(intent.source), entry = parseTeamJSON(intent.registryEntryRaw) as unknown as RegistryEntry;
          if (!(parseTeamDocumentRegistry(object(envelope.handoff).content)?.entries ?? []).some(e => canonicalJSON(e) === intent.registryEntryRaw)
            || this.file(envelope, entry.path, entry.sha256) !== intent.draftRaw) pending();
          stage = "documents";
          this.documents(intent.draftRaw, envelope);
          stage = "images";
          local = await this.images(intent.draftRaw, signal, check);
        }
        check();
        stage = "register";
        // Persist the send count before transport. This operation only replays
        // an immutable proposal; it cannot replay a model/tool or grant approval.
        signal.throwIfAborted();
        const sending: TeamControlTransport = {
          teamContextCapabilities: abort => p.transport.teamContextCapabilities(abort ?? signal),
          teamControl: (request, abort) => {
            check(); signal.throwIfAborted(); abort?.throwIfAborted();
            if (request.action !== "visual_design_candidate_register" || !p.journal.claimSend(intent.key))
              throw Error("team_visual_registration_send_not_claimed");
            return p.transport.teamControl(request, abort);
          },
        };
        candidate = await new TeamVisualDesignCandidateClient({ ...ports, transport: () => sending }).register(intent.source, intent.manifestRaw, signal);
      }
      check();
      p.journal.acknowledge(intent.key, candidate);
      stage = "sources";
      if (!lookupClaimed && !p.journal.claimLookup(intent.key)) return;
      const sources = await new TeamVisualDesignSourcesClient(ports).read(intent.source, candidate, signal);
      check();
      // Once sent, do not reinspect files or create a replacement manifest.
      // Source provenance still has to match the original local journal.
      stage = "source_validation";
      local ??= parseVisualCandidateDraft(intent.draftRaw).images.map(image => p.localSources.read(image));
      for (let i = 0; i < local.length; i++) {
        const expected = local[i], actual = sources.images[i], b = actual.producer;
        if (actual.path !== expected.path || actual.sha256 !== expected.sha256 || actual.size_bytes !== expected.sizeBytes || actual.mime_type !== expected.mimeType
          || b.run_id !== expected.runId || b.task_id !== expected.taskId || b.grant_id !== expected.grantId || b.client_instance_id !== p.clientInstanceId
          || b.plan_version !== expected.runVersion || b.worker_epoch !== expected.workerEpoch || b.input_snapshot_id !== expected.inputSnapshotId
          || b.bundle_digest !== expected.bundleDigest || ("operation_id" in b ? b.operation_id !== expected.operationId
            : b.local_commit_id !== expected.commitId || b.model_step_id !== expected.modelStepId || b.response_digest !== expected.responseDigest)) pending();
      }
      p.journal.note(intent.key, "registered");
    } catch (error) {
      check();
      if (stage === "register" && p.journal.sendAttempts(intent.key) === 0) p.journal.claimLookup(intent.key);
      p.journal.issue(intent.key, intent.source.runId, this.classify(error, stage));
    }
  }
}
