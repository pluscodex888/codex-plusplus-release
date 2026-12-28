import type { OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";

type JsonObject = Record<string, unknown>;

export type OfficialAccountInfoKind = "models" | "quota";

export interface OfficialAppServerAccountInfoOptions {
  /** The same owner label used by the legacy server-assistant response. */
  owner?: string;
  /** Keep account reads bounded and avoid an account endpoint hanging forever. */
  timeoutMs?: number;
}

const object = (value: unknown): JsonObject =>
  value !== null && typeof value === "object" && !Array.isArray(value) ? value as JsonObject : {};
const text = (value: unknown): string | undefined => typeof value === "string" ? value : undefined;
const number = (value: unknown): number | undefined => typeof value === "number" && Number.isFinite(value) ? value : undefined;

function failure(code: string): Error & { code: string; statusCode: number } {
  const error = new Error(code) as Error & { code: string; statusCode: number };
  error.code = code;
  error.statusCode = 503;
  return error;
}

function maskedEmail(value: unknown): string | undefined {
  return text(value)?.replace(/^(.{1,2})[^@]*(@.*)$/u, "$1***$2");
}

function unsupportedOfficialModel(value: string): boolean {
  return /^gpt-5\.5(?:[-_.\/:]|$)/iu.test(value.trim());
}

/**
 * Read account/model/rate-limit data through the official app-server JSON-RPC
 * transport.  This is the isolated equivalent of the frozen server-assistant
 * account reader; it does not read auth files or make a second HTTP request.
 */
export async function readOfficialAppServerAccountInfo(
  kind: OfficialAccountInfoKind,
  transport: OfficialAppServerResponsesTransport,
  options: OfficialAppServerAccountInfoOptions = {},
): Promise<unknown> {
  if (!options.owner?.trim()) throw failure("official_account_identity_unavailable");
  const timeoutMs = Math.max(1_000, Math.min(options.timeoutMs ?? 20_000, 120_000));
  const deadline = Date.now() + timeoutMs;
  const request = async (method: string, params: JsonObject): Promise<JsonObject> => {
    if (Date.now() >= deadline) throw failure("server_assistant_account_info_timeout");
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const result = await Promise.race([
        transport.request(method, params),
        new Promise<never>((_, reject) => { timer = setTimeout(() => reject(failure("server_assistant_account_info_timeout")), Math.max(1, deadline - Date.now())); }),
      ]);
      if (Date.now() >= deadline) throw failure("server_assistant_account_info_timeout");
      return object(result);
    } finally {
      if (timer) clearTimeout(timer);
    }
  };

  const account = object((await request("account/read", { refreshToken: false })).account);
  if (account.type !== "chatgpt") throw failure("server_assistant_chatgpt_account_required");
  const identity = {
    source: "server_assistant_native",
    account: {
      owner: options.owner,
      type: "chatgpt",
      plan_type: text(account.planType),
      email_masked: maskedEmail(account.email),
    },
  };

  if (kind === "models") {
    const models: JsonObject[] = [];
    const seen = new Set<string>();
    const cursors = new Set<string>();
    let cursor: string | undefined;
    do {
      const page = await request("model/list", { limit: 100, includeHidden: true, ...(cursor ? { cursor } : {}) });
      if (!Array.isArray(page.data)) throw failure("server_assistant_model_list_invalid");
      for (const value of page.data) {
        const model = object(value);
        const id = text(model.model) ?? text(model.id);
        if (!id || seen.has(id) || unsupportedOfficialModel(id)) continue;
        seen.add(id);
        const efforts = Array.isArray(model.supportedReasoningEfforts)
          ? model.supportedReasoningEfforts.map(value => {
            const effort = object(value);
            return { reasoning_effort: text(effort.reasoningEffort), description: text(effort.description) };
          })
          : undefined;
        models.push({
          id,
          display_name: text(model.displayName),
          owned_by: "openai",
          type: "codex",
          hidden: model.hidden === true,
          is_default: model.isDefault === true,
          default_reasoning_effort: text(model.defaultReasoningEffort),
          supported_reasoning_efforts: efforts,
          input_modalities: Array.isArray(model.inputModalities)
            ? model.inputModalities.filter(value => typeof value === "string")
            : undefined,
        });
      }
      if (page.nextCursor != null && typeof page.nextCursor !== "string") throw failure("server_assistant_model_list_invalid");
      cursor = text(page.nextCursor);
      if (cursor && (cursors.has(cursor) || cursors.size >= 19)) throw failure("server_assistant_model_pagination_invalid");
      if (cursor) cursors.add(cursor);
    } while (cursor);
    return { ...identity, fetched_at: new Date().toISOString(), models };
  }

  const result = await request("account/rateLimits/read", {});
  const byId = object(result.rateLimitsByLimitId);
  const limits = object(byId.codex ?? result.rateLimits);
  const window = (value: unknown): JsonObject | null => {
    if (value == null) return null;
    const current = object(value);
    const used = number(current.usedPercent);
    const minutes = number(current.windowDurationMins);
    const reset = number(current.resetsAt);
    if (used === undefined || used < 0 || (minutes !== undefined && minutes <= 0)) throw failure("server_assistant_quota_invalid");
    return { used_percent: used, limit_window_seconds: minutes === undefined ? undefined : minutes * 60, reset_at: reset };
  };
  const quota = (value: unknown): JsonObject => {
    const current = object(value);
    return {
      primary_window: window(current.primary),
      secondary_window: window(current.secondary),
      limit_reached: current.rateLimitReachedType != null ? true : undefined,
      limit_reached_type: text(current.rateLimitReachedType),
      limit_id: text(current.limitId),
      limit_name: text(current.limitName),
    };
  };
  const rateLimit = quota(limits);
  if (!rateLimit.primary_window && !rateLimit.secondary_window) throw failure("server_assistant_quota_unavailable");
  const credits = object(limits.credits);
  const resetCredits = object(result.rateLimitResetCredits);
  return {
    ...identity,
    fetched_at: new Date().toISOString(),
    plan_type: text(limits.planType) ?? text(account.planType),
    rate_limit: rateLimit,
    rate_limits_by_limit_id: Object.fromEntries(Object.entries(byId).map(([key, value]) => [key, quota(value)])),
    credits: limits.credits == null ? null : {
      has_credits: typeof credits.hasCredits === "boolean" ? credits.hasCredits : undefined,
      unlimited: typeof credits.unlimited === "boolean" ? credits.unlimited : undefined,
      balance: text(credits.balance) ?? number(credits.balance) ?? null,
    },
    rate_limit_reset_credits: result.rateLimitResetCredits == null ? null : { available_count: number(resetCredits.availableCount) },
  };
}
