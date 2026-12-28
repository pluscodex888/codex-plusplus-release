/**
 * Session visibility helpers shared by the desktop repair path and the
 * provider-aware mobile bridge.  These helpers deliberately inspect only
 * bounded JSONL records; they never infer a provider by rewriting history.
 */

export const CODEX_SESSION_PROVIDER_SCOPE_UNKNOWN = "unknown" as const;

export const CODEX_SESSION_SOURCE_IDS = [
  "native",
  "aiopentool-benefit",
  "relay-plain",
  "deepseek",
  "zhipu",
  "qwen",
] as const;

export type CodexSessionSourceId = typeof CODEX_SESSION_SOURCE_IDS[number];

/** Normalize the stable thread identity exposed by Codex 810 sidebar rows.
 * The renderer prefixes local sessions with `local:`; the SQLite catalogue
 * stores the bare UUID.  Keep this conversion pure so the renderer never
 * falls back to matching titles. */
export function normalizeCodexSidebarThreadId(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  if (!trimmed) return null;
  const threadId = trimmed.startsWith("local:") ? trimmed.slice("local:".length) : trimmed;
  return /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(threadId)
    ? threadId.toLowerCase()
    : null;
}

export function codexSidebarThreadVisibleFromDatabase(
  sidebarThreadId: unknown,
  visibleDatabaseThreadIds: ReadonlySet<string>,
): boolean {
  const normalized = normalizeCodexSidebarThreadId(sidebarThreadId);
  return normalized !== null && visibleDatabaseThreadIds.has(normalized);
}

export type CodexProjectExpansionDrainAction = "stop" | "wait" | "click";

/**
 * Decide whether the preload should keep waiting for the page requested by a
 * user's project-expansion click, click the next continuation button, or stop.
 * React updates the project list asynchronously, so one unchanged sample is
 * not evidence that the request has completed.  Both the page count and the
 * unchanged-poll count remain bounded by the caller.
 */
export function planCodexProjectExpansionDrain(input: {
  previousRowCount: number;
  currentRowCount: number;
  step: number;
  maxSteps: number;
  unchangedPolls: number;
  maxUnchangedPolls: number;
  continuationButtonPresent: boolean;
  continuationButtonDisabled: boolean;
}): CodexProjectExpansionDrainAction {
  if (input.step >= input.maxSteps || !input.continuationButtonPresent) return "stop";
  const waitingForGrowth = input.currentRowCount <= input.previousRowCount;
  if (waitingForGrowth || input.continuationButtonDisabled) {
    return input.unchangedPolls < input.maxUnchangedPolls ? "wait" : "stop";
  }
  return "click";
}

export function normalizeCodexSessionSourceId(value: unknown): CodexSessionSourceId | null {
  return typeof value === "string" && CODEX_SESSION_SOURCE_IDS.includes(value as CodexSessionSourceId)
    ? value as CodexSessionSourceId
    : null;
}

/** Infer source identities emitted by the local app-server. Persisted bindings
 * still win for bridge traffic because `codexpp_bridge + gpt-*` is shared by
 * AiOpenTool and ordinary relays. Current native threads are emitted with the
 * dedicated `openai` provider identity and must be durably classified when
 * first observed, otherwise every future official session becomes unknown. */
export function inferCodexSessionSourceId(
  providerId: unknown,
  modelId: unknown,
): CodexSessionSourceId | null {
  const provider = normalizeCodexSessionProviderId(providerId)?.toLowerCase() ?? null;
  const model = typeof modelId === "string" ? modelId.trim().toLowerCase() : "";
  if (provider === "openai") return "native";
  if (provider === "deepseek") return "deepseek";
  if (provider === "zhipu") return "zhipu";
  if (provider === "qwen") return "qwen";
  if (provider === "relay") return "relay-plain";
  if (/^deepseek(?:[-_.]|$)/.test(model)) return "deepseek";
  if (/^(?:glm|zhipu)(?:[-_.]|$)/.test(model)) return "zhipu";
  if (/^(?:qwen|qwq)(?:[-_.]|$)/.test(model)) return "qwen";
  return null;
}

export type CodexThreadSourceBinding = {
  threadId: string;
  source: CodexSessionSourceId;
};

/** Discover only bindings supported by the thread payload itself. Ambiguous
 * `codexpp_bridge` rows may inherit the currently active non-native source at
 * creation/list time; they are never assigned to the official partition. */
export function discoverCodexThreadListSourceBindings(
  result: unknown,
  activeSource: unknown,
  existing: ReadonlyMap<string, CodexSessionSourceId>,
): CodexThreadSourceBinding[] {
  const active = normalizeCodexSessionSourceId(activeSource);
  const threads = threadListRows(result);
  if (!active || !threads) return [];
  const discovered: CodexThreadSourceBinding[] = [];
  const seen = new Set<string>();
  for (const value of threads) {
    if (!value || typeof value !== "object" || Array.isArray(value)) continue;
    const thread = value as Record<string, unknown>;
    const threadId = firstNonEmptyString(thread.id, thread.threadId, thread.thread_id);
    if (!threadId || existing.has(threadId) || seen.has(threadId)) continue;
    const providerValue = thread.modelProvider
      ?? thread.model_provider
      ?? thread.providerId
      ?? thread.provider_id
      ?? thread.provider;
    const provider = normalizeCodexSessionProviderId(providerValue)?.toLowerCase() ?? null;
    const model = thread.modelId ?? thread.model_id ?? thread.model;
    const inferred = inferCodexSessionSourceId(provider, model);
    const source = inferred ?? (
      provider === "codexpp_bridge" && active !== "native" ? active : null
    );
    if (!source) continue;
    seen.add(threadId);
    discovered.push({ threadId, source });
  }
  return discovered;
}

/** Resolve a thread channel without assigning an unknown bridge thread to
 * whichever channel happens to be active now. Persisted bindings win because
 * `codexpp_bridge + gpt-*` is shared by AiOpenTool and ordinary relays. */
export function resolveCodexSessionSourceId(
  persistedSource: unknown,
  providerId: unknown,
  modelId: unknown,
): CodexSessionSourceId | null {
  return normalizeCodexSessionSourceId(persistedSource)
    ?? inferCodexSessionSourceId(providerId, modelId);
}

export function codexSessionVisibleForSource(
  activeSource: unknown,
  persistedSource: unknown,
  providerId: unknown,
  modelId: unknown,
): boolean {
  const active = normalizeCodexSessionSourceId(activeSource);
  const threadSource = resolveCodexSessionSourceId(persistedSource, providerId, modelId);
  return active !== null && threadSource === active;
}

export type CodexThreadListFilterResult = {
  result: unknown;
  recognized: boolean;
  inputCount: number;
  outputCount: number;
};

/**
 * The official desktop sidebar also reads `session_index.jsonl` directly.
 * Filtering only app-server `thread/list` responses or SQLite `archived` rows
 * therefore leaves stale cross-provider titles visible in Codex 810.  Keep the
 * index as a presentation-only view of the current source; the SQLite thread
 * catalogue remains the durable source used to rebuild another source view.
 */
export function filterCodexSessionIndexRecordsForSource<T extends Record<string, unknown>>(
  records: readonly T[],
  activeSource: unknown,
  sourceByThreadId: ReadonlyMap<string, CodexSessionSourceId | null>,
): T[] {
  const active = normalizeCodexSessionSourceId(activeSource);
  if (!active) return [];
  return records.filter((record) => {
    const threadId = firstNonEmptyString(record.id, record.threadId, record.thread_id);
    return Boolean(threadId && sourceByThreadId.get(threadId) === active);
  });
}

export type CodexSessionPromptSourceRecord = {
  source: CodexSessionSourceId | null;
  texts: readonly string[];
};

/**
 * The official renderer stores the compact "recent" prompt list without a
 * thread id. Rebuild that presentation list from exact thread-source records
 * before it reaches the renderer; never infer a source from the text itself.
 * A prompt shared by both active and inactive sources remains visible because
 * it is valid in the active partition as well.
 */
export function filterCodexPromptHistoryForSource(
  history: readonly string[],
  activeSource: unknown,
  records: readonly CodexSessionPromptSourceRecord[],
): string[] {
  const active = normalizeCodexSessionSourceId(activeSource);
  if (!active) return [];
  const activeTexts = new Set<string>();
  const inactiveTexts = new Set<string>();
  for (const record of records) {
    const target = record.source === active ? activeTexts : inactiveTexts;
    if (!record.source) continue;
    for (const text of record.texts) {
      const normalized = normalizePromptHistoryText(text);
      if (normalized) target.add(normalized);
    }
  }
  return history.filter((text) => {
    const normalized = normalizePromptHistoryText(text);
    return !normalized || !inactiveTexts.has(normalized) || activeTexts.has(normalized);
  });
}

function normalizePromptHistoryText(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

export type CodexSessionArchiveVisibilityRow = {
  id: string;
  archived: boolean;
  source: CodexSessionSourceId | null;
};

export type CodexSessionArchiveVisibilityPlan = {
  updates: Array<{ id: string; archived: 0 | 1 }>;
  managedThreadIds: string[];
};

/**
 * Codex 810 ignores `has_user_event` when building the left sidebar but still
 * honours `archived`.  Treat archived rows as a reversible presentation
 * layer: rows that were already archived by the user are never adopted, while
 * rows hidden by this feature remain owned across provider switches and are
 * restored when their exact provider becomes active again.
 */
export function planCodexSessionArchiveVisibility(
  rows: readonly CodexSessionArchiveVisibilityRow[],
  activeSource: unknown,
  previouslyManagedThreadIds: ReadonlySet<string>,
): CodexSessionArchiveVisibilityPlan {
  const active = normalizeCodexSessionSourceId(activeSource);
  if (!active) {
    return { updates: [], managedThreadIds: [...previouslyManagedThreadIds].sort() };
  }
  const liveIds = new Set(rows.map((row) => row.id));
  const managed = new Set(
    [...previouslyManagedThreadIds].filter((threadId) => liveIds.has(threadId)),
  );
  const updates: Array<{ id: string; archived: 0 | 1 }> = [];
  for (const row of rows) {
    const visible = row.source === active;
    const owned = managed.has(row.id);
    if (visible) {
      if (owned && row.archived) updates.push({ id: row.id, archived: 0 });
      continue;
    }
    if (!row.archived) {
      managed.add(row.id);
      updates.push({ id: row.id, archived: 1 });
    }
  }
  return { updates, managedThreadIds: [...managed].sort() };
}

/**
 * Filter an app-server `thread/list` result at the renderer boundary. Codex
 * 810 no longer honours the legacy `threads.has_user_event` SQLite flag, so
 * database repair alone cannot isolate the six model-source catalogues.
 * Unknown rows remain hidden instead of leaking into whichever source is
 * active at the time.
 */
export function filterCodexThreadListResultForSource(
  result: unknown,
  activeSource: unknown,
  sourceByThreadId: ReadonlyMap<string, CodexSessionSourceId>,
): CodexThreadListFilterResult {
  const filter = (threads: unknown[]): unknown[] => threads.filter((value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return false;
    const thread = value as Record<string, unknown>;
    const threadId = firstNonEmptyString(
      thread.id,
      thread.threadId,
      thread.thread_id,
    );
    if (!threadId) return false;
    const provider = thread.modelProvider
      ?? thread.model_provider
      ?? thread.providerId
      ?? thread.provider_id
      ?? thread.provider;
    const model = thread.modelId ?? thread.model_id ?? thread.model;
    return codexSessionVisibleForSource(
      activeSource,
      sourceByThreadId.get(threadId),
      provider,
      model,
    );
  });

  if (Array.isArray(result)) {
    const filtered = filter(result);
    return {
      result: filtered.length === result.length ? result : filtered,
      recognized: true,
      inputCount: result.length,
      outputCount: filtered.length,
    };
  }
  if (!result || typeof result !== "object") {
    return { result, recognized: false, inputCount: 0, outputCount: 0 };
  }
  const record = result as Record<string, unknown>;
  const field = Array.isArray(record.data)
    ? "data"
    : Array.isArray(record.threads)
      ? "threads"
      : null;
  if (!field) {
    return { result, recognized: false, inputCount: 0, outputCount: 0 };
  }
  const threads = record[field] as unknown[];
  const filtered = filter(threads);
  return {
    result: filtered.length === threads.length
      ? result
      : { ...record, [field]: filtered },
    recognized: true,
    inputCount: threads.length,
    outputCount: filtered.length,
  };
}

function threadListRows(result: unknown): unknown[] | null {
  if (Array.isArray(result)) return result;
  if (!result || typeof result !== "object") return null;
  const record = result as Record<string, unknown>;
  if (Array.isArray(record.data)) return record.data;
  if (Array.isArray(record.threads)) return record.threads;
  return null;
}

function firstNonEmptyString(...values: unknown[]): string | null {
  for (const value of values) {
    if (typeof value !== "string") continue;
    const normalized = value.trim();
    if (normalized) return normalized;
  }
  return null;
}

export function normalizeCodexSessionProviderId(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const normalized = value.trim();
  if (!normalized || normalized.length > 128) return null;
  return normalized;
}

export function codexSessionProviderScope(value: unknown): string {
  return normalizeCodexSessionProviderId(value) ?? CODEX_SESSION_PROVIDER_SCOPE_UNKNOWN;
}

/** True only for actual user records in the rollout JSONL. */
export function codexRolloutContainsUserEvent(jsonl: string): boolean {
  for (const line of jsonl.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    try {
      const record = JSON.parse(trimmed) as Record<string, unknown>;
      const payload = record.payload;
      if (!payload || typeof payload !== "object") continue;
      const body = payload as Record<string, unknown>;
      if (record.type === "event_msg" && body.type === "user_message") return true;
      if (record.type === "response_item" && body.role === "user") return true;
    } catch {
      // A malformed line does not prove visibility; continue with later lines.
    }
  }
  return false;
}

export function codexThreadIdentity(providerId: unknown, threadId: string): string {
  return `${codexSessionProviderScope(providerId)}\u0000${threadId}`;
}
