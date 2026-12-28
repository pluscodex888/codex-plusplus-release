import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamSqliteDatabase } from "./team-workspace-lock";
import { TeamImageRoleJournal } from "./team-image-role-journal";
import type { VisualRegistrationScope } from "./team-visual-candidate-journal";
import type { VisualDraftImage } from "./team-visual-candidate-draft";
import { teamImageToolPath } from "./team-native-image-tools";
import { teamOwnedToolResultPayload, type OwnedTeamToolResult } from "./team-owned-tool-dispatcher";

export interface VisualLocalImage {
  path: string; sha256: string; sizeBytes: number; mimeType: string;
  runId: string; taskId: string; grantId: string; inputSnapshotId: string; bundleDigest: string;
  runVersion: number; workerEpoch: number; operationId?: string; commitId?: string; modelStepId?: string; responseDigest?: string;
}
function missing(): never { throw Error("team_visual_candidate_sources_pending"); }
const obj = (raw: unknown): Record<string, any> => {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) missing(); return raw as Record<string, any>;
};

/** Read only existing committed executor facts. Model artifact strings alone
 * cannot create one of these local source records. No credential is restored. */
export class TeamVisualCandidateLocalSources {
  constructor(private readonly db: TeamSqliteDatabase, private readonly scope: VisualRegistrationScope,
    private readonly assertAcceptedBundle: (bundle: Record<string, any>) => void) {}
  read(image: VisualDraftImage): VisualLocalImage {
    if (image.artifact_ref.startsWith("image-artifact:")) return this.image(image);
    const match = /^artifact:([a-f0-9]{32}):(.+)$/.exec(image.artifact_ref); if (!match) missing();
    const row = this.db.prepare(`SELECT o.*,a.remote_id,b.payload,b.status FROM team_operation_admissions a
      JOIN team_operations o ON o.operation_id=a.operation_key JOIN team_outbox b ON b.event_id=o.operation_id AND b.kind='tool_result'
      WHERE a.remote_id=?`).get(match![1]);
    if (!row || row.state !== "completed" || row.status !== "acked" || teamBytesDigest(String(row.input_json)) !== row.input_digest) missing();
    const operation = obj(parseTeamJSON(String(row.input_json))), result = obj(parseTeamJSON(String(row.result_json))), report = obj(parseTeamJSON(String(row.payload)));
    if (operation.operationId !== row.operation_id || operation.executionId !== row.execution_id || operation.ownerScope !== this.scope.accountScope
      || operation.workspaceEpoch !== this.scope.workspaceEpoch
      || !["inspect_image", "crop_image", "resize_image"].includes(operation.tool) || result.success !== true
      || report.run_id !== operation.executionId || report.operation_id !== row.remote_id || report.client_instance_id !== this.scope.clientInstanceId
      || report.state !== "completed" || canonicalJSON(report.result) !== canonicalJSON(teamOwnedToolResultPayload(result as OwnedTeamToolResult))) missing();
    if (!this.table("team_role_attempts")) missing();
    const attempts = this.db.prepare("SELECT * FROM team_role_attempts WHERE json_extract(state_json,'$.grant.binding.grantId')=?").all(operation.grantId);
    if (attempts.length !== 1) missing();
    const a = obj(parseTeamJSON(String(attempts[0].state_json))), s = obj(a.scope), seed = obj(a.seed), grant = obj(a.grant), b = obj(grant.binding);
    if (attempts[0].scope_digest !== teamBytesDigest(canonicalJSON(s)) || attempts[0].seed_digest !== teamBytesDigest(canonicalJSON(seed))) missing();
    const bundle = this.binding(s, b, seed);
    if (b.grantId !== operation.grantId || b.runId !== operation.executionId || operation.authGeneration !== "scope-" + b.authGeneration
      || grant.reference?.bindingDigest !== teamBytesDigest(canonicalJSON(b))) missing();
    const facts = obj(result.operationFacts), source = obj(operation.tool !== "inspect_image" ? facts.output : facts.source);
    if (facts.schema !== "team-image-operation/v1" || facts.operation !== operation.tool || source.path !== match![2]
      || (operation.tool !== "inspect_image" ? operation.args?.output_path : operation.args?.path) !== source.path
      || source.width !== image.width_px || source.height !== image.height_px) missing();
    return this.finish(image, source.path, source.sha256, source.size_bytes, source.mime_type, b, { operationId: match![1], inputSnapshotId: bundle.input_snapshot_id });
  }
  private image(image: VisualDraftImage): VisualLocalImage {
    if (!this.table("team_image_role_facts")) missing();
    const artifactId = image.artifact_ref.slice("image-artifact:".length);
    const rows = this.db.prepare("SELECT attempt_id FROM team_image_role_facts WHERE fact_key=?").all("file:" + artifactId);
    if (rows.length !== 1) missing();
    const { authGeneration: _generation, sessionId: _session, ...scope } = this.scope;
    const journal = new TeamImageRoleJournal(this.db, scope), a = journal.read(String(rows[0].attempt_id));
    if (!a.grant || !["response", "reported"].includes(a.state)) missing();
    const b = a.grant!.binding, bundle = this.binding(a.scope, b, a.seed, false);
    if (a.seed.threadId !== this.scope.sessionId
      || a.grant!.reference.bindingDigest !== teamBytesDigest(canonicalJSON(b))) missing();
    const file = obj(parseTeamJSON(journal.get(a.id, "file:" + artifactId) ?? "null"));
    const ack = obj(parseTeamJSON(journal.get(a.id, "ack:" + artifactId) ?? "null")), data = obj(ack.data);
    const response = obj(parseTeamJSON(journal.get(a.id, "response") ?? "null"));
    if (ack.success !== true || data.id !== artifactId || data.run_id !== a.seed.runId || data.task_id !== a.seed.taskId
      || data.step_id !== response.stepId || data.state !== "staged" || file.artifactId !== artifactId
      || data.local_commit_id !== file.commitId || data.local_path !== file.path || data.sha256 !== file.sha256
      || data.size_bytes !== file.sizeBytes || data.mime_type !== file.mimeType) missing();
    return this.finish(image, file.path, file.sha256, file.sizeBytes, file.mimeType, b, { commitId: file.commitId, inputSnapshotId: bundle.input_snapshot_id,
      modelStepId: response.stepId, responseDigest: teamBytesDigest(canonicalJSON(parseTeamJSON(response.raw))) });
  }
  private binding(scope: Record<string, any>, b: Record<string, any>, seed: Record<string, any>, auth = true): Record<string, any> {
    for (const key of ["accountScope", "physicalWorkspaceId", "workspaceId", "workspaceEpoch", "projectKey", "clientInstanceId"])
      if (scope[key] !== this.scope[key as keyof VisualRegistrationScope] || b[key] !== scope[key]) missing();
    if (auth && b.authGeneration !== scope.authGeneration) missing();
    for (const key of ["runId", "taskId", "runVersion", "workerEpoch"]) if (b[key] !== seed[key]) missing();
    const bundle = obj(parseTeamJSON(seed.bundleRaw));
    if (bundle.run_id !== b.runId || bundle.task_id !== b.taskId
      || bundle.workspace_epoch !== this.scope.workspaceEpoch || bundle.bundle_digest !== b.bundleDigest) missing();
    this.assertAcceptedBundle(bundle);
    return bundle;
  }
  private finish(image: VisualDraftImage, path: unknown, sha: unknown, size: unknown, mime: unknown, b: Record<string, any>, extra: Partial<VisualLocalImage>): VisualLocalImage {
    if (sha !== image.sha256 || !Number.isSafeInteger(size) || Number(size) < 1 || Number(size) > 64 * 1024 * 1024 || !["image/png", "image/jpeg"].includes(String(mime))) missing();
    return { path: teamImageToolPath(path), sha256: String(sha), sizeBytes: Number(size), mimeType: String(mime),
      runId: b.runId, taskId: b.taskId, grantId: b.grantId, inputSnapshotId: b.inputSnapshotId, bundleDigest: b.bundleDigest,
      runVersion: b.runVersion, workerEpoch: b.workerEpoch, ...extra };
  }
  private table(name: string): boolean { return !!this.db.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name=?").get(name); }
}
