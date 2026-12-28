import { typedTeamClient } from "./team-control-client";
import { parseTeamJSON } from "./team-context-protocol";
import type { TeamControlTransport } from "./team-control-protocol";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import { TeamVisualDesignCandidateClient, TeamVisualDesignCandidateHTTPError, type TeamVisualDesignCandidateSource } from "./team-visual-design-candidate-client";
import { TeamVisualDesignSourcesClient } from "./team-visual-design-sources-client";
import { TeamPreparedVisualGallery, TeamVisualMetadataGallery, type TeamVisualGalleryPorts } from "./team-visual-design-gallery";
import type { TeamVisualDecisionJournal } from "./team-visual-decision-journal";

/** Current trusted native session. Never substituted for historical provenance. */
export interface TeamVisualDisplaySession {
  readonly runId: string; readonly projectId: string; readonly teamId: string; readonly threadId: string;
  readonly workspaceId: string; readonly workspaceEpoch: string; readonly clientInstanceId: string;
}
export interface TeamVisualDesignListItem {
  readonly candidateId: string; readonly baselineId: string; readonly revision: number; readonly createdAt: number;
  readonly rawSHA256: string; readonly digest: string; readonly source: TeamVisualDesignCandidateSource;
}
export interface TeamVisualDesignPage { readonly candidates: readonly TeamVisualDesignListItem[]; readonly nextCandidateId: string }
const ID = /^[a-f0-9]{32}$/, SHA = /^[a-f0-9]{64}$/, LABEL = /^[A-Za-z0-9_.:-]{1,128}$/;
function invalid(): never { throw Error("team_visual_directory_invalid"); }
function text(value: unknown, pattern: RegExp): string { if (typeof value !== "string" || !pattern.test(value)) invalid(); return value; }
function positive(value: unknown): number { if (typeof value !== "number" || !Number.isSafeInteger(value) || value <= 0) invalid(); return value; }
function exact(value: unknown, keys: string): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const object = value as Record<string, unknown>, names = keys.split(",");
  if (Object.keys(object).length !== names.length || names.some(key => !Object.hasOwn(object, key))) invalid();
  return object;
}
function teamID(value: unknown): string { const id = text(value, /^[1-9][0-9]{0,15}$/); positive(Number(id)); return id; }

/** Read-only host coordinator. The selectable IDs originate only from the
 * authenticated directory, and every selection re-reads original provenance.
 * It does not register designs, issue display receipts or approve anything. */
export class TeamVisualDesignBrowser {
  readonly display: TeamVisualDisplaySession;
  private page?: TeamVisualDesignPage;
  private busy = false;
  constructor(private readonly ports: {
    display: TeamVisualDisplaySession; owner: TeamOwnerScopeSnapshot; physical: PhysicalWorkspace;
    transport: TeamControlTransport; signal: AbortSignal; assertCurrent(): void;
    inspect: TeamVisualGalleryPorts["inspect"];
    decisions?(): { clientTurnId: string; journal: TeamVisualDecisionJournal };
  }) {
    const d = ports.display;
    this.display = Object.freeze({ runId: text(d.runId, ID), projectId: text(d.projectId, ID), teamId: teamID(d.teamId),
      threadId: text(d.threadId, LABEL), workspaceId: text(d.workspaceId, LABEL), workspaceEpoch: text(d.workspaceEpoch, LABEL), clientInstanceId: text(d.clientInstanceId, LABEL) });
    this.assertCurrent();
  }
  assertCurrent(): void { this.ports.signal.throwIfAborted(); this.ports.assertCurrent(); }
  /** Main-process-only mobile reporter context; never serialized on IPC. */
  mobileDisplayContext(): { owner: TeamOwnerScopeSnapshot; transport: TeamControlTransport } {
    this.assertCurrent(); return { owner: structuredClone(this.ports.owner), transport: this.guardedTransport() };
  }
  decisionContext(): { clientTurnId: string; journal: TeamVisualDecisionJournal } {
    this.assertCurrent(); if (!this.ports.decisions) throw Error("team_visual_decision_context_unavailable");
    const result = this.ports.decisions(); text(result.clientTurnId, LABEL);
    if (result.journal.accountScope !== this.ports.owner.accountScope || result.journal.projectId !== this.display.projectId) invalid();
    return result;
  }
  async readPage(afterCandidateId = ""): Promise<TeamVisualDesignPage> {
    this.assertCurrent();
    if (this.busy) throw Error("team_visual_directory_busy");
    if (afterCandidateId && (!ID.test(afterCandidateId) || this.page?.nextCandidateId !== afterCandidateId)) invalid();
    const boundary = afterCandidateId ? this.page?.candidates.find(row => row.candidateId === afterCandidateId) : undefined;
    this.busy = true;
    try {
      const request = typedTeamClient(this.guardedTransport());
      const response = await request("visual_design_candidates_list", undefined, { runId: this.display.runId,
        ...(afterCandidateId ? { candidateId: afterCandidateId } : {}) }, this.ports.signal);
      this.assertCurrent();
      if (response.status !== 200) throw new TeamVisualDesignCandidateHTTPError(response);
      if (response.body.byteLength > 128 * 1024) invalid();
      const root = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(response.body)), "success,data");
      if (root.success !== true) invalid();
      const data = exact(root.data, "candidates,next_candidate_id");
      if (!Array.isArray(data.candidates) || data.candidates.length > 20 || typeof data.next_candidate_id !== "string") invalid();
      const candidates = data.candidates.map(value => this.item(value));
      const seen = new Set<string>();
      for (let i = 0; i < candidates.length; i++) {
        const row = candidates[i], before = i ? candidates[i - 1] : boundary;
        if (seen.has(row.candidateId) || row.candidateId === afterCandidateId || before &&
          (before.createdAt < row.createdAt || before.createdAt === row.createdAt && before.candidateId <= row.candidateId)) invalid();
        seen.add(row.candidateId);
      }
      if (data.next_candidate_id && (!ID.test(data.next_candidate_id) || candidates.length !== 20
        || data.next_candidate_id !== candidates[candidates.length - 1].candidateId)) invalid();
      // Old menu selections cease to be selectable when a new page is read.
      this.page = Object.freeze({ candidates: Object.freeze(candidates), nextCandidateId: data.next_candidate_id });
      return this.page;
    } finally { this.busy = false; }
  }
  /** Metadata-only mobile review: the trusted directory and both source GETs
   * are checked, but no original file or decoder is touched. */
  async metadata(candidateId: string): Promise<TeamVisualMetadataGallery> {
    this.assertCurrent(); if (this.busy) throw Error("team_visual_directory_busy");
    const item = this.page?.candidates.find(row => row.candidateId === candidateId); if (!item) throw Error("team_visual_directory_selection_stale");
    this.busy = true;
    try {
      const ports = { transport: () => this.guardedTransport(), ownerScope: async () => { this.assertCurrent(); return this.ports.owner; },
        assertOwnerScope: () => this.assertCurrent() };
      const candidate = await new TeamVisualDesignCandidateClient(ports).read(item.source, candidateId, this.ports.signal); this.assertCurrent();
      if (candidate.baseline_id !== item.baselineId || candidate.revision !== item.revision || candidate.created_at !== item.createdAt
        || candidate.raw_sha256 !== item.rawSHA256 || candidate.digest !== item.digest) invalid();
      const sources = await new TeamVisualDesignSourcesClient(ports).read(item.source, candidate, this.ports.signal); this.assertCurrent();
      return await TeamVisualMetadataGallery.create({ source: item.source, candidate, sources, physical: this.ports.physical, signal: this.ports.signal,
        ports: { ...ports, assertContext: source => { this.assertCurrent(); this.matchSource(source); }, inspect: this.ports.inspect } });
    } finally { this.busy = false; }
  }
  async prepare(candidateId: string): Promise<TeamPreparedVisualGallery> {
    this.assertCurrent();
    if (this.busy) throw Error("team_visual_directory_busy");
    const item = this.page?.candidates.find(row => row.candidateId === candidateId);
    if (!item) throw Error("team_visual_directory_selection_stale");
    this.busy = true;
    const ports = { transport: () => this.guardedTransport(), ownerScope: async () => { this.assertCurrent(); return this.ports.owner; },
      assertOwnerScope: () => this.assertCurrent() };
    try {
      const candidate = await new TeamVisualDesignCandidateClient(ports).read(item.source, candidateId, this.ports.signal);
      this.assertCurrent();
      if (candidate.baseline_id !== item.baselineId || candidate.revision !== item.revision || candidate.created_at !== item.createdAt
        || candidate.raw_sha256 !== item.rawSHA256 || candidate.digest !== item.digest) invalid();
      const sources = await new TeamVisualDesignSourcesClient(ports).read(item.source, candidate, this.ports.signal);
      this.assertCurrent();
      return await TeamPreparedVisualGallery.prepare({ source: item.source, candidate, sources, physical: this.ports.physical,
        signal: this.ports.signal, ports: { ...ports, assertContext: source => { this.assertCurrent(); this.matchSource(source); }, inspect: this.ports.inspect } });
    } finally { this.busy = false; }
  }
  private guardedTransport(): TeamControlTransport {
    return { teamContextCapabilities: () => { this.assertCurrent(); return this.ports.transport.teamContextCapabilities(); },
      teamControl: (request, signal) => { this.assertCurrent(); return this.ports.transport.teamControl(request, signal); } };
  }
  private item(value: unknown): TeamVisualDesignListItem {
    const row = exact(value, "candidate_id,baseline_id,revision,created_at,raw_sha256,digest,source");
    const s = exact(row.source, "run_id,project_id,session_id,team_id,config_snapshot_digest,client_instance_id,workspace_id,workspace_epoch,input_snapshot_id,goal_anchor_digest");
    const source = Object.freeze({ runId: text(s.run_id, ID), projectId: text(s.project_id, ID), sessionId: text(s.session_id, LABEL), teamId: teamID(s.team_id),
      configSnapshotDigest: text(s.config_snapshot_digest, SHA), clientInstanceId: text(s.client_instance_id, LABEL), workspaceId: text(s.workspace_id, LABEL),
      workspaceEpoch: text(s.workspace_epoch, LABEL), inputSnapshotId: text(s.input_snapshot_id, ID), goalAnchorDigest: text(s.goal_anchor_digest, SHA) });
    this.matchSource(source);
    return Object.freeze({ candidateId: text(row.candidate_id, ID), baselineId: text(row.baseline_id, LABEL), revision: positive(row.revision),
      createdAt: positive(row.created_at), rawSHA256: text(row.raw_sha256, SHA), digest: text(row.digest, SHA), source });
  }
  private matchSource(source: TeamVisualDesignCandidateSource): void {
    if (source.projectId !== this.display.projectId || source.teamId !== this.display.teamId
      || source.workspaceId !== this.display.workspaceId || source.workspaceEpoch !== this.display.workspaceEpoch) invalid();
    // Historical run/session/client/input/goal may differ. The authenticated
    // original GET validates them; never rewrite them to the current session.
  }
}
