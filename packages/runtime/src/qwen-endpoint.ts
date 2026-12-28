/** Shared by the main process and the sandboxed settings page. Never infer credentials from a host. */
export const QWEN_BEIJING = "https://dashscope.aliyuncs.com/compatible-mode/v1";
export const QWEN_HUNIU = "https://api.huniu365.com/v1";
export const QWEN_APP = "https://dashscope.aliyuncs.com/api/v1";

export function isQwenOfficialEndpoint(value: string): boolean {
  try {
    const url = new URL(value);
    return url.protocol === "https:" && !url.port && !url.username && !url.password &&
      /^(?:dashscope(?:-intl|-us)?\.aliyuncs\.com|[a-z0-9-]+\.[a-z0-9-]+\.maas\.aliyuncs\.com)$/.test(url.hostname);
  } catch { return false; }
}

/** Accept a service root, SDK baseURL, or a complete OpenAI operation URL. */
export function qwenChatBaseUrl(value: string): string {
  try {
    const url = new URL(value.trim());
    if (!/^https?:$/.test(url.protocol) || url.username || url.password || url.search || url.hash) return "";
    const path = url.pathname.replace(/\/+$/, "").replace(/\/(?:chat\/completions|responses|models)$/i, "");
    if (isQwenOfficialEndpoint(url.origin) && (!path || path === "/api/v1" || path === "/compatible-mode")) {
      return url.origin + "/compatible-mode/v1";
    }
    return url.origin + (path || "/v1");
  } catch { return ""; }
}

export function qwenService(value: string): "beijing" | "huniu" | "custom" {
  const base = qwenChatBaseUrl(value);
  if (base === QWEN_BEIJING) return "beijing";
  if (base === QWEN_HUNIU) return "huniu";
  return "custom";
}

/** No DashScope extension parameters on gateways with unknown model capabilities. */
export function qwenChatReasoning(base: string, model: string, effort?: string): Record<string, unknown> {
  if (!effort || !isQwenOfficialEndpoint(base)) return {};
  if (/^qwen4-max(?:[-.]|$)/i.test(model)) {
    if (effort === "none") return { enable_thinking: false };
    const levels: Record<string, string> = {
      minimal: "low", low: "low", medium: "high", high: "high", xhigh: "xhigh", max: "xhigh",
    };
    return Object.hasOwn(levels, effort) ? { reasoning_effort: levels[effort] } : {};
  }
  if (/^qwen3\.8(?:[-_.]|$)/i.test(model)) {
    return { reasoning_effort: effort === "low" ? "low" : effort === "medium" ? "medium" : "xhigh" };
  }
  return { enable_thinking: effort !== "none" };
}
