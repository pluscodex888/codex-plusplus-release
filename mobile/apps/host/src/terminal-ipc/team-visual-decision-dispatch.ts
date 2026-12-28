import type { TeamVisualDecisionAction, TEAM_VISUAL_DECISION_DIRECTORY_ACTION } from '@codex-mobile/protocol';
import type { TeamVisualReviewDispatchV1 } from './team-visual-review-dispatch.js';

export type TeamVisualDecisionDispatchAction = TeamVisualDecisionAction | typeof TEAM_VISUAL_DECISION_DIRECTORY_ACTION;
export type TeamVisualDecisionDispatchV1 = Omit<TeamVisualReviewDispatchV1, 'action'> & { action: TeamVisualDecisionDispatchAction };
export interface TeamVisualDecisionServicePortV1 {
  dispatch(input: TeamVisualDecisionDispatchV1): Promise<unknown>;
  close(): void;
}
