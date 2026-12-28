import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { TeamVisualReviewAvailabilitySchema } from '@codex-mobile/protocol';
import { hasTeamVisualReviewCapability, hasTeamVisualDecisionDirectoryCapability, isTeamVisualReviewAvailable, teamVisualDecisionProject, teamVisualDecisionDirectoryProject } from '../lib/terminal-control/team-visual-availability';

const status = { capabilities: { teamVisualReviewV1: true } };
const thread = { threadId: 'current-thread', teamVisualReview: { schema: 'team-visual-review-availability/v1', available: true } };
describe('exact negotiated capability and current authoritative team availability', () => {
  it.each([undefined, null, {}, { capabilities: { teamVisualDecisionsV1: true } }, { capabilities: { teamVisualDecisionDirectoryV1: 'true' } },
    { teamVisualDecisionDirectoryV1: true }, { nested: { capabilities: { teamVisualDecisionDirectoryV1: true } } }])('keeps the directory capability independent and exact %#', value => {
    expect(hasTeamVisualDecisionDirectoryCapability(value)).toBe(false);
  });
  it('accepts the explicit directory bit without deriving it from the signer bit', () => {
    expect(hasTeamVisualDecisionDirectoryCapability({ capabilities: { teamVisualDecisionDirectoryV1: true } })).toBe(true);
    const source = readFileSync(new URL('../app/terminal-thread/[id].tsx', import.meta.url), 'utf8');
    expect(source).toContain('teamVisualDecisionDirectoryProject(status, result.thread, threadId)');
    expect(source).toContain('captureDirectory={control.captureTeamVisualDecisionDirectory}');
  });
  it('allows only a current strict NA project hint for directory-only Hosts', () => {
    const host = { capabilities: { teamVisualDecisionDirectoryV1: true } };
    const value = { threadId: 'current-thread', projectId: 'native-project', teamVisualDecisions: {
      schema: 'team-visual-decision-availability/v1', available: true, projectId: 'a'.repeat(32),
    } };
    expect(teamVisualDecisionDirectoryProject(host, value, 'current-thread')).toBe('a'.repeat(32));
    expect(teamVisualDecisionProject(host, value, 'current-thread')).toBeNull();
    expect(teamVisualDecisionDirectoryProject(host, value, 'old-thread')).toBeNull();
    expect(teamVisualDecisionDirectoryProject(host, { ...value, teamVisualDecisions: undefined }, 'current-thread')).toBeNull();
    expect(teamVisualDecisionDirectoryProject({ capabilities: { teamVisualDecisionsV1: true } }, value, 'current-thread')).toBeNull();
  });
  it('accepts only both exact production fields for the selected thread', () => {
    expect(isTeamVisualReviewAvailable(status, thread, 'current-thread')).toBe(true);
    expect(isTeamVisualReviewAvailable(status, thread, 'other-thread')).toBe(false);
    expect(isTeamVisualReviewAvailable(status, thread, '')).toBe(false);
  });
  it.each([undefined, null, {}, { capabilities: { teamVisualReviewV1: false } }, { capabilities: { teamVisualReviewV1: 'true' } },
    { teamVisualReviewV1: true }, { nested: status }, { negotiatedCapabilities: ['teamVisualReviewV1'] }])('fails closed for unsupported host %#', value => {
    expect(hasTeamVisualReviewCapability(value)).toBe(false);
    expect(isTeamVisualReviewAvailable(value, thread, 'current-thread')).toBe(false);
  });
  it.each([undefined, {}, { available: true }, { schema: 'team-visual-review-availability/v1', available: false },
    { schema: 'team-visual-review-availability/v1', available: 'true' }, { schema: 'team-visual-review-availability/v1', available: true, approval: 'approved' }])('rejects absent or ambiguous thread hint %#', hint => {
    expect(TeamVisualReviewAvailabilitySchema.safeParse(hint).success).toBe(false);
    expect(isTeamVisualReviewAvailable(status, { ...thread, teamVisualReview: hint }, 'current-thread')).toBe(false);
  });
  it('never infers availability from a model name, title, snapshot or stale cached thread', () => {
    expect(isTeamVisualReviewAvailable(status, { threadId: 'current-thread', model: 'team:design', title: '团队设计稿', snapshot: thread }, 'current-thread')).toBe(false);
    const source = readFileSync(new URL('../app/terminal-thread/[id].tsx', import.meta.url), 'utf8');
    expect(source).toContain('isTeamVisualReviewAvailable(status, result.thread, threadId)');
    expect(source).toContain('setTeamVisualReviewTarget(null)');
    expect(source).toContain('capture={control.captureTeamVisualReview}');
    expect(source).toContain('teamVisualReviewTarget === JSON.stringify([cacheTarget, accountSessionGeneration, fences.runtimeInstanceId, fences.appServerInstanceId, thread.projectId ?? null])');
    expect(source).not.toContain("sendTerminalRequest('team.visual_review.");
  });
  it('uses only the dedicated NA project hint, independently of gallery availability', () => {
    const projectId = 'a'.repeat(32), nativeProject = 'b'.repeat(32);
    const current = { threadId: 'current-thread', projectId: nativeProject,
      teamVisualDecisions: { schema: 'team-visual-decision-availability/v1', available: true, projectId } };
    const supported = { capabilities: { teamVisualDecisionsV1: true } };
    expect(teamVisualDecisionProject(supported, current, 'current-thread')).toBe(projectId);
    expect(teamVisualDecisionProject(status, current, 'current-thread')).toBeNull();
    expect(teamVisualDecisionProject(supported, current, 'other-thread')).toBeNull();
    expect(teamVisualDecisionProject(supported, { threadId: 'current-thread', projectId: nativeProject }, 'current-thread')).toBeNull();
    for (const hint of [null, { available: true, projectId }, { ...current.teamVisualDecisions, projectId: 'native-project' },
      { ...current.teamVisualDecisions, available: false }, { ...current.teamVisualDecisions, approval: 'approved' }]) {
      expect(teamVisualDecisionProject(supported, { ...current, teamVisualDecisions: hint }, 'current-thread')).toBeNull();
    }
  });
});
