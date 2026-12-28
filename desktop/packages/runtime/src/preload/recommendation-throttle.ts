export const RECOMMENDATION_LOW_MATCH_THRESHOLD = 80;
export const RECOMMENDATION_LOW_MATCH_WINDOW_MS = 2 * 60 * 60 * 1000;
export const RECOMMENDATION_LOW_MATCH_MAX_CONSECUTIVE = 2;
export const RECOMMENDATION_COOLDOWN_LOW_MS = RECOMMENDATION_LOW_MATCH_WINDOW_MS;
export const RECOMMENDATION_COOLDOWN_MEDIUM_MS = 24 * 60 * 60 * 1000;
export const RECOMMENDATION_COOLDOWN_HIGH_MS = 300 * 60 * 1000;

export interface RecommendationThrottleEntry {
  lastShownAt: number;
  lastScore: number;
}

export interface RecommendationLowMatchStreak {
  windowStartedAt: number;
  lastShownAt: number;
  consecutiveShown: number;
}

export interface RecommendationThrottleState {
  version: 3;
  entries: Record<string, RecommendationThrottleEntry>;
  lowMatchStreak?: RecommendationLowMatchStreak;
}

export function emptyRecommendationThrottleState(): RecommendationThrottleState {
  return { version: 3, entries: {} };
}

export function normalizeRecommendationMatchScore(value: unknown): number {
  const score = typeof value === "number" ? value : Number(value ?? 0);
  if (!Number.isFinite(score)) return 0;
  return Math.max(0, Math.min(100, Math.round(score)));
}

export function recommendationCooldownMs(matchScore: unknown): number {
  const score = normalizeRecommendationMatchScore(matchScore);
  if (score >= 100) return 0;
  if (score >= 95) return RECOMMENDATION_COOLDOWN_HIGH_MS;
  if (score >= RECOMMENDATION_LOW_MATCH_THRESHOLD) return RECOMMENDATION_COOLDOWN_MEDIUM_MS;
  return RECOMMENDATION_COOLDOWN_LOW_MS;
}

export function normalizeRecommendationThrottleKey(value: unknown): string {
  const key = String(value ?? "")
    .replace(/\s+/g, " ")
    .trim()
    .toLowerCase();
  return key || "default";
}

export function normalizeRecommendationThrottleState(value: unknown): RecommendationThrottleState {
  const json = value && typeof value === "object" ? value as Record<string, unknown> : {};
  const entries: Record<string, RecommendationThrottleEntry> = {};
  const rawEntries = json.entries && typeof json.entries === "object"
    ? json.entries as Record<string, unknown>
    : {};
  for (const [key, rawEntry] of Object.entries(rawEntries)) {
    const entry = rawEntry && typeof rawEntry === "object" ? rawEntry as Record<string, unknown> : {};
    const normalizedKey = normalizeRecommendationThrottleKey(key);
    const lastShownAt = Number(entry.lastShownAt ?? 0);
    const lastScore = normalizeRecommendationMatchScore(entry.lastScore);
    if (Number.isFinite(lastShownAt) && lastShownAt > 0) {
      entries[normalizedKey] = { lastShownAt, lastScore };
    }
  }

  const legacyLastShownAt = Number(json.lastShownAt ?? 0);
  if (Number.isFinite(legacyLastShownAt) && legacyLastShownAt > 0) {
    entries.default = {
      lastShownAt: legacyLastShownAt,
      lastScore: normalizeRecommendationMatchScore(json.lastScore),
    };
  }

  const lowMatchStreak = normalizeRecommendationLowMatchStreak(json.lowMatchStreak);
  return lowMatchStreak ? { version: 3, entries, lowMatchStreak } : { version: 3, entries };
}

export function shouldShowRecommendationForThrottleState(
  state: RecommendationThrottleState,
  throttleKey: unknown,
  matchScore: unknown,
  now = Date.now(),
): boolean {
  const score = normalizeRecommendationMatchScore(matchScore);
  if (
    score < RECOMMENDATION_LOW_MATCH_THRESHOLD
    && recommendationLowMatchStreakActive(state.lowMatchStreak, now)
    && (state.lowMatchStreak?.consecutiveShown ?? 0) >= RECOMMENDATION_LOW_MATCH_MAX_CONSECUTIVE
  ) {
    return false;
  }
  const cooldownMs = recommendationCooldownMs(matchScore);
  if (cooldownMs <= 0) return true;
  const entry = state.entries[normalizeRecommendationThrottleKey(throttleKey)];
  return !entry?.lastShownAt || now - entry.lastShownAt >= cooldownMs;
}

export function recordRecommendationInThrottleState(
  state: RecommendationThrottleState,
  throttleKey: unknown,
  matchScore: unknown,
  now = Date.now(),
): RecommendationThrottleState {
  const entries: Record<string, RecommendationThrottleEntry> = {};
  const oldestKeptAt = now - RECOMMENDATION_COOLDOWN_LOW_MS * 2;
  for (const [key, entry] of Object.entries(state.entries)) {
    if (Number.isFinite(entry.lastShownAt) && entry.lastShownAt >= oldestKeptAt) {
      entries[normalizeRecommendationThrottleKey(key)] = {
        lastShownAt: entry.lastShownAt,
        lastScore: normalizeRecommendationMatchScore(entry.lastScore),
      };
    }
  }
  entries[normalizeRecommendationThrottleKey(throttleKey)] = {
    lastShownAt: now,
    lastScore: normalizeRecommendationMatchScore(matchScore),
  };
  const lowMatchStreak = nextRecommendationLowMatchStreak(state.lowMatchStreak, matchScore, now);
  return lowMatchStreak ? { version: 3, entries, lowMatchStreak } : { version: 3, entries };
}

function normalizeRecommendationLowMatchStreak(value: unknown): RecommendationLowMatchStreak | undefined {
  const raw = value && typeof value === "object" ? value as Record<string, unknown> : {};
  const windowStartedAt = Number(raw.windowStartedAt ?? 0);
  const lastShownAt = Number(raw.lastShownAt ?? 0);
  const consecutiveShown = Number(raw.consecutiveShown ?? 0);
  if (
    !Number.isFinite(windowStartedAt)
    || !Number.isFinite(lastShownAt)
    || !Number.isFinite(consecutiveShown)
    || windowStartedAt <= 0
    || lastShownAt <= 0
    || consecutiveShown <= 0
  ) {
    return undefined;
  }
  return {
    windowStartedAt,
    lastShownAt,
    consecutiveShown: Math.max(1, Math.trunc(consecutiveShown)),
  };
}

function recommendationLowMatchStreakActive(
  streak: RecommendationLowMatchStreak | undefined,
  now: number,
): boolean {
  if (!streak) return false;
  return now - streak.windowStartedAt < RECOMMENDATION_LOW_MATCH_WINDOW_MS;
}

function nextRecommendationLowMatchStreak(
  previous: RecommendationLowMatchStreak | undefined,
  matchScore: unknown,
  now: number,
): RecommendationLowMatchStreak | undefined {
  const score = normalizeRecommendationMatchScore(matchScore);
  if (score >= RECOMMENDATION_LOW_MATCH_THRESHOLD) {
    return recommendationLowMatchStreakActive(previous, now) ? previous : undefined;
  }
  if (!previous || !recommendationLowMatchStreakActive(previous, now)) {
    return {
      windowStartedAt: now,
      lastShownAt: now,
      consecutiveShown: 1,
    };
  }
  return {
    windowStartedAt: previous.windowStartedAt,
    lastShownAt: now,
    consecutiveShown: previous.consecutiveShown + 1,
  };
}
