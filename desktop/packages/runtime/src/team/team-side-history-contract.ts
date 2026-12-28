import type { ComposerInteractionDomBinding } from "../official-client-runtime-fingerprints";
import type { TeamProjectAssistantSnapshot } from "./team-project-assistant-policy";

export const TEAM_SIDE_HISTORY_BINDING = "codexpp:team-side-history-binding-v1";
export const TEAM_SIDE_HISTORY_READ = "codexpp:team-side-history-read-v1";
export const TEAM_SIDE_HISTORY_CHANGED = "codexpp:team-side-history-changed-v1";
export const TEAM_SIDE_HISTORY_FINGERPRINT = "chatgpt-26.911.7940";
export interface TeamSideHistoryBinding {
  fingerprintId: typeof TEAM_SIDE_HISTORY_FINGERPRINT;
  composer: ComposerInteractionDomBinding;
  /** Trusted official project selection, independent of the visible session. */
  workspace?: { name: string; cwd: string };
  /** Optional read-only project status; absence keeps the assistant dormant. */
  assistant?: TeamProjectAssistantSnapshot;
}
export type TeamSideHistoryState = "queued" | "dispatching" | "accepted" | "completed" | "failed" | "needs_recovery";
/** A separate, durable assistant conversation. It is not a native turn or a
 * change to the main task's status. Old records have no invented timestamps. */
export interface TeamSideHistoryItem {
  id: string; sequence: number; nativeTurnId: string; userMessageId: string; assistantMessageId: string;
  state: TeamSideHistoryState; input: unknown[]; reply?: string; failureCode?: string;
}
export interface TeamSideHistoryPage {
  threadId: string; items: TeamSideHistoryItem[]; olderThan: number | null;
}
export interface TeamSideHistoryRequest { threadId: string; before?: number }
