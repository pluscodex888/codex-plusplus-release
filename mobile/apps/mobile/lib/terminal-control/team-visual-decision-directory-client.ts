import {
  TEAM_VISUAL_DECISION_DIRECTORY_ACTION, TeamVisualDecisionDirectoryRequestSchema,
  TeamVisualDecisionDirectoryResponseSchema, parseTeamVisualDecisionJSON,
  type TeamVisualDecisionDirectory, type TeamVisualDecisionSummary, type TeamVisualReviewScope,
} from '@codex-mobile/protocol';
import type { TeamVisualDecisionDirectoryTransport } from './team-visual-route';

/** Project-scoped read capability. No command journal, write nonce or raw NA
 * request is exposed. Directory rows are history; get() supplies current state. */
export function createTeamVisualDecisionDirectoryClient(options: {
  scope: TeamVisualReviewScope; projectId: string; transport: TeamVisualDecisionDirectoryTransport;
}) {
  const first = Object.freeze(TeamVisualDecisionDirectoryRequestSchema.parse({ ...options.scope,
    projectId: options.projectId, afterDecisionId: '' }));
  const transport = options.transport;
  let closed = false, busy = false, cursor = '', boundary: TeamVisualDecisionSummary | undefined;
  const seen = new Set<string>();
  const check = () => {
    if (closed) throw new Error('设计决定目录已关闭');
    try { transport.assertCurrent(); } catch (error) { closed = true; throw error; }
  };
  return Object.freeze({
    assertCurrent: check,
    close() { closed = true; seen.clear(); transport.close(); },
    async list(afterDecisionId = ''): Promise<Readonly<TeamVisualDecisionDirectory>> {
      check();
      if (busy || afterDecisionId !== '' && afterDecisionId !== cursor) throw new Error('设计决定目录分页已失效');
      const params = TeamVisualDecisionDirectoryRequestSchema.parse({ ...first, afterDecisionId });
      busy = true;
      try {
        const wire = await transport.send(TEAM_VISUAL_DECISION_DIRECTORY_ACTION, params); check();
        const result = TeamVisualDecisionDirectoryResponseSchema.parse(parseTeamVisualDecisionJSON(
          typeof wire === 'string' ? wire : JSON.stringify(wire)));
        if (result.projectId !== first.projectId) throw new Error('设计决定目录项目不一致');
        const previous = afterDecisionId ? boundary : undefined;
        if (afterDecisionId && (!previous || previous.decision_id !== afterDecisionId
          || result.decisions.some(row => seen.has(row.decision_id))
          || result.decisions.length > 0 && (result.decisions[0].created_at_ms > previous.created_at_ms
            || result.decisions[0].created_at_ms === previous.created_at_ms && result.decisions[0].decision_id >= previous.decision_id))) {
          throw new Error('设计决定目录顺序已失效');
        }
        check();
        if (!afterDecisionId) seen.clear();
        for (const row of result.decisions) { seen.add(row.decision_id); Object.freeze(row); }
        cursor = result.nextDecisionId; boundary = result.decisions.at(-1);
        Object.freeze(result.decisions); return Object.freeze(result);
      } finally { busy = false; }
    },
  });
}
export type TeamVisualDecisionDirectoryClient = ReturnType<typeof createTeamVisualDecisionDirectoryClient>;
