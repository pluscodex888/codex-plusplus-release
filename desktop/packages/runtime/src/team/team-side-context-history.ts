import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";

export interface CommittedTeamSidePair {
  clientTurnId: string; sequence: number; nativeTurnId: string; userMessageId: string; assistantMessageId: string;
  inputRaw: string; inputDigest: string; reply: string; replyDigest: string;
}
export interface CommittedTeamSideHistory {
  version: 1; accountScope: string; threadId: string; watermark: number; beforeClientTurnId?: string;
  entries: CommittedTeamSidePair[]; digest: string;
}
export interface FrozenTeamTurnHistory {
  sourceDigest: string; historyRaw: string; historyDigest: string; side: CommittedTeamSideHistory;
  legacyContext?: true;
}
export const TEAM_SIDE_CONTEXT_NOTE = "Independent committed assistant-side conversation data. Its ledger sequence orders only side receipts; it is not the native conversation timeline or the current user input. Attachment references do not prove that their bytes were loaded.\n";
function invalid(): never { throw new Error("team_side_history_invalid"); }
const budget = (raw: string) => { if (Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_too_large"); };

export function committedTeamSideHistory(accountScope: string, threadId: string, watermark: number,
  entries: CommittedTeamSidePair[], beforeClientTurnId?: string): CommittedTeamSideHistory {
  const value = { version: 1 as const, accountScope, threadId, watermark, ...(beforeClientTurnId ? { beforeClientTurnId } : {}), entries };
  const result = { ...value, digest: teamBytesDigest(canonicalJSON(value)) };
  validateCommittedTeamSideHistory(result, accountScope, threadId, beforeClientTurnId);
  return result;
}

export function validateCommittedTeamSideHistory(value: CommittedTeamSideHistory, accountScope: string, threadId: string, beforeClientTurnId?: string): void {
  if (!value || value.version !== 1 || !/^[a-f0-9]{64}$/.test(accountScope) || value.accountScope !== accountScope
    || value.threadId !== teamIdentifier(threadId) || value.beforeClientTurnId !== beforeClientTurnId
    || !Number.isSafeInteger(value.watermark) || value.watermark < 0 || !Array.isArray(value.entries)) invalid();
  const { digest, ...payload } = value;
  if (digest !== teamBytesDigest(canonicalJSON(payload))) invalid();
  let sequence = 0, bytes = 0; const ids = new Set<string>();
  for (const entry of value.entries) {
    teamIdentifier(entry.nativeTurnId);
    if (!/^[a-f0-9]{64}$/.test(entry.clientTurnId) || entry.clientTurnId === beforeClientTurnId
      || !Number.isSafeInteger(entry.sequence) || entry.sequence <= sequence || entry.sequence > value.watermark
      || entry.userMessageId !== "msg_team_side_user_" + entry.clientTurnId || entry.assistantMessageId !== "msg_team_" + entry.clientTurnId
      || ids.has(entry.clientTurnId) || typeof entry.inputRaw !== "string" || typeof entry.reply !== "string" || !entry.reply.trim()
      || entry.inputDigest !== teamBytesDigest(entry.inputRaw) || entry.replyDigest !== teamBytesDigest(entry.reply)
      || Buffer.from(entry.reply, "utf8").toString("utf8") !== entry.reply) invalid();
    if (!Array.isArray(parseTeamJSON(entry.inputRaw)) || canonicalJSON(parseTeamJSON(entry.inputRaw)) !== entry.inputRaw) invalid();
    bytes += Buffer.byteLength(entry.inputRaw) + Buffer.byteLength(entry.reply);
    if (bytes > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_too_large");
    sequence = entry.sequence; ids.add(entry.clientTurnId);
  }
}

/** Convert recorded user intent, never dereference a mutable old attachment.
 * Unknown/local attachment bytes remain explicitly unobserved reference data. */
export function teamSideUserContent(inputRaw: string): Record<string, unknown>[] {
  const input = parseTeamJSON(inputRaw);
  if (!Array.isArray(input)) return invalid();
  return input.map(item => {
    const part = item && typeof item === "object" && !Array.isArray(item) ? item as Record<string, unknown> : undefined;
    if ((part?.type === "text" || part?.type === "input_text") && typeof part.text === "string") return { type: "input_text", text: part.text };
    if ((part?.type === "image" || part?.type === "input_image") && typeof (part.url ?? part.image_url) === "string") {
      const url = String(part.url ?? part.image_url);
      if (/^data:image\/(png|jpeg|webp|gif);base64,[A-Za-z0-9+/]+={0,2}$/.test(url)) return { type: "input_image", image_url: url,
        ...(["auto", "low", "high", "original"].includes(String(part.detail)) ? { detail: part.detail } : {}) };
    }
    return { type: "input_text", text: "Prior user input reference (attachment bytes were not frozen or loaded here; reacquire evidence before relying on its contents): " + canonicalJSON(item) };
  });
}

/** Independent model-context data at a closed boundary, not a claimed native
 * chronological merge. Native payload slices/order and tool pairs are retained. */
export function freezeTeamTurnHistory(baseRaw: string, side: CommittedTeamSideHistory): FrozenTeamTurnHistory {
  validateCommittedTeamSideHistory(side, side.accountScope, side.threadId, side.beforeClientTurnId);
  budget(baseRaw); const rawItems: string[] = [];
  const items = parseTeamJSON(baseRaw, (path, raw) => { if (path.length === 1) rawItems.push(raw); });
  if (!Array.isArray(items)) return invalid();
  const pending = new Map<string, string>(), calls = new Set<string>(), existing = new Map<string, { value: Record<string, unknown>; index: number }>();
  for (let index = 0; index < items.length; index++) {
    const item = items[index] as Record<string, unknown>;
    if (!item || typeof item !== "object" || Array.isArray(item) || item.status !== undefined && item.status !== null && item.status !== "" && item.status !== "completed") invalid();
    if (typeof item.id === "string") { if (existing.has(item.id)) invalid(); existing.set(item.id, { value: item, index }); }
    if (item.type === "function_call" || item.type === "custom_tool_call") {
      if (typeof item.call_id !== "string" || !item.call_id || calls.has(item.call_id)) invalid();
      calls.add(item.call_id); pending.set(item.call_id, item.type + "_output");
    } else if (item.type === "function_call_output" || item.type === "custom_tool_call_output") {
      if (typeof item.call_id !== "string" || pending.get(item.call_id) !== item.type) invalid();
      pending.delete(item.call_id);
    }
  }
  if (pending.size) throw new Error("team_history_incomplete");
  const known = new Set<string>(), expected = new Map(side.entries.map(entry => [entry.clientTurnId, entry]));
  for (const item of items as Record<string, unknown>[]) {
    if (typeof item.id !== "string" || !item.id.startsWith("msg_team_side_context_")) continue;
    const content = item.content as Array<Record<string, unknown>>;
    if (item.type !== "message" || item.role !== "user" || !Array.isArray(content) || content.length !== 1
      || content[0].type !== "input_text" || typeof content[0].text !== "string" || !content[0].text.startsWith(TEAM_SIDE_CONTEXT_NOTE)) invalid();
    const prior = parseTeamJSON(content[0].text.slice(TEAM_SIDE_CONTEXT_NOTE.length)) as unknown as CommittedTeamSideHistory;
    validateCommittedTeamSideHistory(prior, side.accountScope, side.threadId, prior.beforeClientTurnId);
    if (item.id !== "msg_team_side_context_" + prior.digest) invalid();
    for (const entry of prior.entries) {
      const expectedEntry = expected.get(entry.clientTurnId);
      if (known.has(entry.clientTurnId) || !expectedEntry || canonicalJSON(expectedEntry) !== canonicalJSON(entry)) invalid();
      known.add(entry.clientTurnId);
    }
  }
  for (const entry of side.entries) {
    const user = { type: "message", id: entry.userMessageId, role: "user", content: teamSideUserContent(entry.inputRaw) };
    const assistant = { type: "message", id: entry.assistantMessageId, role: "assistant", status: "completed", content: [{ type: "output_text", text: entry.reply, annotations: [] }] };
    const oldUser = existing.get(user.id), oldAssistant = existing.get(assistant.id);
    if (oldUser || oldAssistant) {
      if (known.has(entry.clientTurnId) || !oldUser || !oldAssistant || oldAssistant.index !== oldUser.index + 1
        || canonicalJSON(oldUser.value) !== canonicalJSON(user) || canonicalJSON(oldAssistant.value) !== canonicalJSON(assistant)) invalid();
      known.add(entry.clientTurnId);
    }
  }
  const missing = side.entries.filter(entry => !known.has(entry.clientTurnId));
  if (missing.length) {
    const snapshot = committedTeamSideHistory(side.accountScope, side.threadId, side.watermark, missing, side.beforeClientTurnId);
    rawItems.push(JSON.stringify({ type: "message", id: "msg_team_side_context_" + snapshot.digest, role: "user",
      content: [{ type: "input_text", text: TEAM_SIDE_CONTEXT_NOTE + canonicalJSON(snapshot) }] }));
  }
  const historyRaw = missing.length ? "[" + rawItems.join(",") + "]" : baseRaw;
  budget(historyRaw);
  return { sourceDigest: teamBytesDigest(baseRaw), historyRaw, historyDigest: teamBytesDigest(historyRaw), side };
}
