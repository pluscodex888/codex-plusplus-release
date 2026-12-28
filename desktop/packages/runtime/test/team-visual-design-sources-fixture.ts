import { teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import type { TeamVisualDesignCandidateSource, TeamVisualDesignCandidate } from "../src/team/team-visual-design-candidate-client";
import type { TeamVisualDesignSources } from "../src/team/team-visual-design-sources-client";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
export const id = (c: string) => c.repeat(32), sha = (c: string) => c.repeat(64);
export const owner: TeamOwnerScopeSnapshot = { owner: { authority: "https://fixture.invalid", answerUserId: "answer", relayUserId: "1" }, accountScope: "owner", generation: 1 };
export function visualFixture(bytes = Buffer.from("test original"), width = 800, height = 600) {
  const source: TeamVisualDesignCandidateSource = { runId: id("a"), projectId: id("b"), sessionId: "session", teamId: "7", configSnapshotDigest: sha("c"), clientInstanceId: "client", workspaceId: "workspace", workspaceEpoch: "epoch", inputSnapshotId: id("d"), goalAnchorDigest: sha("e") };
  const scope = { user_id: 1, answer_user_id: "answer", team_id: "7", template_key: "heavy", config_snapshot_digest: source.configSnapshotDigest, project_id: source.projectId, run_id: source.runId, session_id: source.sessionId, client_instance_id: source.clientInstanceId, workspace_id: source.workspaceId, workspace_epoch: source.workspaceEpoch };
  const image = { image_id: "design", artifact_ref: `artifact:${id("f")}:assets/design.png`, sha256: teamBytesDigest(bytes), width_px: width, height_px: height };
  const manifest = { schema: "team-visual-design-manifest/v1", scope, baseline_id: "baseline", revision: 1, input_snapshot_id: source.inputSnapshotId, goal_anchor_digest: source.goalAnchorDigest, requirement_ids: ["layout"], images: [image], states: [] };
  const raw = " \r\n" + JSON.stringify(manifest, null, 2) + "\r\n";
  const candidate: TeamVisualDesignCandidate = { candidate_id: id("1"), run_id: source.runId, baseline_id: "baseline", revision: 1, input_snapshot_id: source.inputSnapshotId, raw_sha256: teamBytesDigest(raw), digest: teamJSONDigest(raw), proof_state: "requires_trusted_source", manifest_raw: raw, created_at: 1790928000 };
  const sources: TeamVisualDesignSources = { schema: "team-visual-design-sources/v1", candidate_id: candidate.candidate_id, manifest_raw_sha256: candidate.raw_sha256, manifest_digest: candidate.digest, input_snapshot_id: source.inputSnapshotId, goal_anchor_digest: source.goalAnchorDigest, scope,
    images: [{ image_id: image.image_id, artifact_ref: image.artifact_ref, sha256: image.sha256, path: "assets/design.png", size_bytes: bytes.length, mime_type: "image/png", expected_width_px: width, expected_height_px: height,
      producer: { kind: "local_inspection", run_id: id("2"), task_id: id("3"), grant_id: id("4"), client_instance_id: "older-client", plan_version: 2, worker_epoch: 3, input_snapshot_id: id("5"), bundle_digest: sha("6"), operation_id: id("f"), request_digest: sha("7"), result_digest: sha("8") } }] };
  return { source, candidate, sources, bytes };
}
export function rehash(f: ReturnType<typeof visualFixture>, mutate: (manifest: any) => void) {
  const m = JSON.parse(f.candidate.manifest_raw); mutate(m); const raw = JSON.stringify(m);
  Object.assign(f.candidate, { manifest_raw: raw, raw_sha256: teamBytesDigest(raw), digest: teamJSONDigest(raw) });
  Object.assign(f.sources, { manifest_raw_sha256: f.candidate.raw_sha256, manifest_digest: f.candidate.digest });
}
