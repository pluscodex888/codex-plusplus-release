import { TeamVisualReviewAvailabilitySchema, TeamVisualDecisionAvailabilitySchema } from '@codex-mobile/protocol';

const record = (value: unknown): Record<string, unknown> | null =>
  value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null;

export function hasTeamVisualReviewCapability(status: unknown): boolean {
  return record(record(status)?.capabilities)?.teamVisualReviewV1 === true;
}

export function hasTeamVisualDecisionCapability(status: unknown): boolean {
  return record(record(status)?.capabilities)?.teamVisualDecisionsV1 === true;
}

export function hasTeamVisualDecisionDirectoryCapability(status: unknown): boolean {
  return record(record(status)?.capabilities)?.teamVisualDecisionDirectoryV1 === true;
}

/** Decision recovery can outlive a gallery/run. Its project still comes only
 * from authenticated current thread.read, never its native projectId. */
export function teamVisualDecisionProject(status: unknown, thread: unknown, expectedThreadId: string): string | null {
  if (!hasTeamVisualDecisionCapability(status)) return null;
  return currentDecisionProject(thread, expectedThreadId);
}

export function teamVisualDecisionDirectoryProject(status: unknown, thread: unknown, expectedThreadId: string): string | null {
  if (!hasTeamVisualDecisionDirectoryCapability(status)) return null;
  return currentDecisionProject(thread, expectedThreadId);
}

function currentDecisionProject(thread: unknown, expectedThreadId: string): string | null {
  const current = record(thread);
  if (!expectedThreadId || current?.threadId !== expectedThreadId) return null;
  const hint = TeamVisualDecisionAvailabilitySchema.safeParse(current.teamVisualDecisions);
  return hint.success ? hint.data.projectId : null;
}

/** Consume only the exact host status and current thread.read locations. Do
 * not infer a team from model strings, titles, cached messages or native menus. */
export function isTeamVisualReviewAvailable(status: unknown, thread: unknown, expectedThreadId: string): boolean {
  const current = record(thread);
  return Boolean(expectedThreadId && hasTeamVisualReviewCapability(status) && current?.threadId === expectedThreadId
    && TeamVisualReviewAvailabilitySchema.safeParse(current.teamVisualReview).success);
}
