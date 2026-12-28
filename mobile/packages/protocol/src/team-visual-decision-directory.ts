import { z } from 'zod';
import { TeamVisualReviewScopeSchema } from './team-visual-review.js';

// Independent additive capability: old six-action decision consumers do not
// imply support for discovering decisions made on another frontend.
export const TEAM_VISUAL_DECISION_DIRECTORY_ACTION = 'team.visual_review.decision_directory' as const;
const id = z.string().length(32).regex(/^[a-f0-9]{32}$/);
const cursor = z.union([z.literal(''), id]);
const positive = z.number().int().positive().max(Number.MAX_SAFE_INTEGER);

export const TeamVisualDecisionSummarySchema = z.object({
  decision_id: id, scope_id: id, candidate_id: id,
  recorded_version: positive, decision: z.enum(['approve', 'reject', 'revoke']), created_at_ms: positive,
}).strict();
export const TeamVisualDecisionDirectoryRequestSchema = z.object({
  ...TeamVisualReviewScopeSchema.shape, projectId: id, afterDecisionId: cursor,
}).strict();
export const TeamVisualDecisionDirectoryResponseSchema = z.object({
  schema: z.literal('team-visual-decision-directory/v1'), projectId: id,
  decisions: z.array(TeamVisualDecisionSummarySchema).max(20), nextDecisionId: cursor,
}).strict().refine(page => {
  const ids = page.decisions.map(row => row.decision_id);
  if (new Set(ids).size !== ids.length) return false;
  if (page.nextDecisionId && (ids.length !== 20 || page.nextDecisionId !== ids[ids.length - 1])) return false;
  return page.decisions.every((row, i) => i === 0 || row.created_at_ms < page.decisions[i - 1].created_at_ms
    || row.created_at_ms === page.decisions[i - 1].created_at_ms && row.decision_id < page.decisions[i - 1].decision_id);
});
export type TeamVisualDecisionSummary = z.infer<typeof TeamVisualDecisionSummarySchema>;
export type TeamVisualDecisionDirectory = z.infer<typeof TeamVisualDecisionDirectoryResponseSchema>;
