import type { channelPanelView } from "./channel-panel-controller";
import type { RoutingChannel } from "./channel-panel-types";

export const CHANNEL_PANEL_STATE = "codexpp:channel-panel-state-v1";
export const CHANNEL_PANEL_ACTION = "codexpp:channel-panel-action-v1";
export const CHANNEL_PANEL_READY = "codexpp:channel-panel-ready-v1";
export const CHANNEL_PANEL_CONTEXT = "codexpp:channel-panel-context-v1";
export const CACHE_HIT_READY = "codexpp:cache-hit-ready-v1";
export const CACHE_HIT_STATE = "codexpp:cache-hit-state-v1";
/** Only scalar display data crosses IPC; never prompts, credentials or endpoints. */
export interface CacheHitView {
  source: string;
  model: string;
  inputTokens: number | null;
  cachedTokens: number | null;
  cacheWriteTokens: number | null;
  outputTokens: number | null;
  rate: number | null;
  updatedAt: number | null;
}
export type ChannelPanelView = ReturnType<typeof channelPanelView>;
export interface ChannelPanelAction {
  intent: number;
  sessionId: string | null;
  action: "choose" | "prefer" | "retry";
  channel?: RoutingChannel;
}

export function validChannelPanelAction(value: unknown, state: {intent: number; session_id: string | null}): value is ChannelPanelAction {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const v = value as Record<string, unknown>;
  if (Object.keys(v).some(k => !["intent", "sessionId", "action", "channel"].includes(k))) return false;
  if (v.intent !== state.intent || v.sessionId !== state.session_id) return false;
  if(v.action==="prefer")return state.session_id===null&&typeof v.channel==="string"&&["vip2","vip1","short"].includes(v.channel);
  if(!state.session_id)return false;
  return v.action === "retry" ? v.channel === undefined : v.action === "choose" && typeof v.channel === "string" && ["vip2", "vip1", "short"].includes(v.channel);
}
