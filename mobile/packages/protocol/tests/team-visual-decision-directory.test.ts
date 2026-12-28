import { describe, expect, it } from 'vitest';
import { TeamVisualDecisionDirectoryRequestSchema, TeamVisualDecisionDirectoryResponseSchema,
  parseTeamVisualDecisionJSON, TEAM_VISUAL_DECISION_DIRECTORY_ACTION, getTerminalNetworkRequestSchemaV1,
  isTerminalNetworkWriteActionV1 } from '../src/index.js';

const projectId = 'a'.repeat(32);
const request = { expectedRuntimeInstanceId: 'a6c6e1ca-434f-4c23-88bd-5c0d60a19aa1',
  expectedAppServerInstanceId: '87d978f7-a99f-4e34-8209-3bcd19962129', threadId: 'thread', projectId, afterDecisionId: '' };
function page(count = 20) {
  const decisions = Array.from({ length: count }, (_, index) => ({ decision_id: (100 - index).toString(16).padStart(32, '0'),
    scope_id: 'b'.repeat(32), candidate_id: 'c'.repeat(32), recorded_version: 1, decision: 'approve', created_at_ms: 1700000000000 }));
  return { schema: 'team-visual-decision-directory/v1', projectId, decisions, nextDecisionId: count === 20 ? decisions[19].decision_id : '' };
}
describe('bounded cross-frontend visual decision directory', () => {
  it('registers the strict request as a read without a write command identity', () => {
    expect(getTerminalNetworkRequestSchemaV1(TEAM_VISUAL_DECISION_DIRECTORY_ACTION)?.parse(request)).toEqual(request);
    expect(isTerminalNetworkWriteActionV1(TEAM_VISUAL_DECISION_DIRECTORY_ACTION)).toBe(false);
    expect(getTerminalNetworkRequestSchemaV1(TEAM_VISUAL_DECISION_DIRECTORY_ACTION)?.safeParse({ ...request, commandId: 'not-a-write' }).success).toBe(false);
  });
  it('supports an owned first page, cursor and empty history without a grant', () => {
    expect(TeamVisualDecisionDirectoryRequestSchema.parse(request)).toEqual(request);
    expect(TeamVisualDecisionDirectoryRequestSchema.parse({ ...request, afterDecisionId: 'd'.repeat(32) }).afterDecisionId).toBe('d'.repeat(32));
    for (const count of [0, 1, 20]) expect(TeamVisualDecisionDirectoryResponseSchema.parse(page(count))).toEqual(page(count));
    expect(TeamVisualDecisionDirectoryResponseSchema.parse({ ...page(), nextDecisionId: '' }).nextDecisionId).toBe('');
  });
  it.each(['native-project', 'uppercase-cursor', 'key-cursor', 'extra-grant', 'missing-cursor'])('rejects request %s', kind => {
    const body: Record<string, unknown> = { ...request };
    if (kind === 'native-project') body.projectId = 'workspace-native';
    if (kind === 'uppercase-cursor') body.afterDecisionId = 'A'.repeat(32);
    if (kind === 'key-cursor') body.afterDecisionId = 'mobile_decision:event';
    if (kind === 'extra-grant') body.grant = 'fake';
    if (kind === 'missing-cursor') delete body.afterDecisionId;
    expect(TeamVisualDecisionDirectoryRequestSchema.safeParse(body).success).toBe(false);
  });
  it.each(['overfull', 'duplicate', 'time-order', 'id-order', 'wrong-next', 'short-next', 'authority', 'unsafe-version', 'raw'])('rejects reply %s', kind => {
    const body = page() as ReturnType<typeof page> & Record<string, unknown>;
    if (kind === 'overfull') body.decisions.push({ ...body.decisions[19], decision_id: '0'.repeat(32) });
    if (kind === 'duplicate') body.decisions[1] = { ...body.decisions[0] };
    if (kind === 'time-order') body.decisions[1].created_at_ms++;
    if (kind === 'id-order') [body.decisions[0], body.decisions[1]] = [body.decisions[1], body.decisions[0]];
    if (kind === 'wrong-next') body.nextDecisionId = 'e'.repeat(32);
    if (kind === 'short-next') body.decisions.pop();
    if (kind === 'authority') body.approved = true;
    if (kind === 'unsafe-version') body.decisions[0].recorded_version = Number.MAX_SAFE_INTEGER + 1;
    if (kind === 'raw') Object.assign(body.decisions[0], { request_raw: 'should-not-be-exposed' });
    expect(TeamVisualDecisionDirectoryResponseSchema.safeParse(body).success).toBe(false);
  });
  it('keeps strict raw JSON duplicate rejection before schema interpretation', () => {
    const raw = JSON.stringify(page(0)).replace('{', '{"projectId":"' + 'f'.repeat(32) + '",');
    expect(() => parseTeamVisualDecisionJSON(raw)).toThrow();
  });
});
