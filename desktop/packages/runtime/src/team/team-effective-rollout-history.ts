import { readFileSync, statSync } from "node:fs";
import { parseTeamJSON, TeamContextError, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";

/** PC fingerprint chatgpt-26.911.7940 / CLI 0.155.0-alpha.2.6.
 * Verified source: openai/codex@bf6f0a4ec97919bf697cdc532e7b8af4ec482fc6:
 * core/src/session/rollout_reconstruction.rs (checkpoint + paired suffix),
 * core/src/context_manager/history.rs (drop_last_n_user_turns),
 * core/src/event_mapping.rs and context/contextual_user_message.rs (boundaries),
 * history/src/rollout_payload.rs and protocol/src/protocol.rs (wire payloads).
 * This exports persisted model items, not UI text or permissions. It never
 * repeats the native token truncation/normalization or invents tool outputs.
 * All surviving payload slices (including opaque fields) remain intact.
 */
export const PC_EFFECTIVE_HISTORY_SOURCE_PIN = "bf6f0a4ec97919bf697cdc532e7b8af4ec482fc6";
type ObjectValue = Record<string, unknown>;
interface Item { raw: string; value: ObjectValue }
interface Row { type: string; payload: ObjectValue; item?: Item; replacement?: Item[] }
interface Segment { turnId?: string; user: boolean; checkpoint?: number }

export interface EffectiveRolloutHistoryInput {
  path: string;
  threadId: string;
  /** Exclude the current turn's native input; run_start sends it separately. */
  beforeNativeTurnId?: string;
  errorScope: "public" | "native";
}

export function readEffectiveTeamRolloutHistory(input: EffectiveRolloutHistoryInput): string {
  const scoped = (kind: "source_too_large" | "write_in_progress" | "identity_mismatch") => {
    const code = input.errorScope === "public" ? "team_public_history_" + kind
      : kind === "identity_mismatch" ? "team_history_native_identity_mismatch" : "team_history_" + kind;
    return failure(code);
  };
  if (statSync(input.path).size > 64 * 1024 * 1024) throw scoped("source_too_large");
  const bytes = readFileSync(input.path);
  if (bytes.length > 64 * 1024 * 1024) throw scoped("source_too_large");
  let raw: string;
  try { raw = new TextDecoder("utf8", { fatal: true }).decode(bytes); }
  catch { throw failure("team_history_invalid_utf8"); }
  const lines = raw.split("\n");
  if (lines.at(-1)?.trim()) throw scoped("write_in_progress");
  let identity = false, foundBoundary = false;
  const rows: Row[] = [];
  for (const line of lines) {
    if (!line.trim()) continue;
    let payloadRaw = "";
    let communicationMetadataRaw: string | undefined;
    const replacementRaw: string[] = [];
    const parsed = object(parseTeamJSON(line, (path, value) => {
      if (path.length === 1 && path[0] === "payload") payloadRaw = value;
      if (path.length === 2 && path[0] === "payload" && path[1] === "internal_chat_message_metadata_passthrough") communicationMetadataRaw = value;
      if (path.length === 3 && path[0] === "payload" && path[1] === "replacement_history") replacementRaw[Number(path[2])] = value;
    }));
    const type = parsed.type, payload = object(parsed.payload);
    if (type === "session_meta") {
      if (identity || payload.id !== input.threadId && payload.session_id !== input.threadId
        || payload.id != null && payload.id !== input.threadId || payload.session_id != null && payload.session_id !== input.threadId) throw scoped("identity_mismatch");
      identity = true;
    } else if (!identity) throw scoped("identity_mismatch");
    if (type === "event_msg" && payload.type === "task_started" && input.beforeNativeTurnId !== undefined && payload.turn_id === input.beforeNativeTurnId) {
      foundBoundary = true; break;
    }
    if (typeof type !== "string" || !ROW_TYPES.has(type)) throw failure("team_history_effective_reader_required");
    const row: Row = { type, payload };
    if (type === "response_item") row.item = { raw: payloadRaw, value: payload };
    if (type === "inter_agent_communication") row.item = communicationItem(payload, communicationMetadataRaw);
    if (type === "compacted") {
      const replacement = payload.replacement_history, metadata = payload.replacement_history_metadata;
      if (replacement !== undefined && replacement !== null) {
        if (typeof payload.message !== "string" || !Array.isArray(replacement) || replacement.length !== replacementRaw.length
          || metadata != null && (!Array.isArray(metadata) || metadata.length !== replacement.length)) throw failure("team_history_checkpoint_invalid");
        row.replacement = replacement.map((value, i) => ({ value: object(value), raw: replacementRaw[i] }));
      } else if (metadata != null) throw failure("team_history_checkpoint_invalid");
    }
    if (type === "event_msg" && payload.type === "thread_rolled_back") rollbackCount(payload.num_turns);
    rows.push(row);
  }
  if (!identity) throw scoped("identity_mismatch");
  if (input.beforeNativeTurnId !== undefined && !foundBoundary) throw failure("team_public_turn_history_boundary_missing");
  const checkpoint = survivingCheckpoint(rows);
  let history: Item[] = checkpoint === undefined ? [] : [...rows[checkpoint].replacement!];
  for (let i = checkpoint === undefined ? 0 : checkpoint + 1; i < rows.length; i++) {
    const row = rows[i];
    if (row.item) history.push(row.item);
    // A later replacement checkpoint belongs to a discarded turn. Replaying
    // it would erase the very user boundary that the following rollback needs.
    if (row.type === "compacted" && row.replacement === undefined) throw failure("team_history_effective_reader_required");
    if (row.type === "event_msg" && row.payload.type === "thread_rolled_back") history = rollback(history, rollbackCount(row.payload.num_turns));
  }
  // Budget applies to the complete effective serialized history, not obsolete
  // pre-checkpoint rows, number of items, or an arbitrarily selected suffix.
  let size = 2;
  for (let i = 0; i < history.length; i++) {
    size += Buffer.byteLength(history[i].raw) + (i ? 1 : 0);
    if (size > TEAM_HISTORY_BYTE_BUDGET) throw failure("team_history_too_large", 413);
  }
  return "[" + history.map(item => item.raw).join(",") + "]";
}

function survivingCheckpoint(rows: Row[]): number | undefined {
  // Plain persisted history remains byte-for-byte compatible, including old
  // string content. Boundary classification is only needed when a rollback
  // can discard a checkpoint; do not apply newer native schemas otherwise.
  if (!rows.some(row => row.type === "event_msg" && row.payload.type === "thread_rolled_back" && row.payload.num_turns !== 0)) {
    for (let i = rows.length - 1; i >= 0; i--) if (rows[i].replacement !== undefined) return i;
    return undefined;
  }
  let active: Segment | undefined, selected: number | undefined, pending = 0;
  const segment = () => active ??= { user: false };
  const finalize = () => {
    if (!active) return;
    if (pending > 0) { if (active.user) pending--; }
    else if (selected === undefined) selected = active.checkpoint;
    active = undefined;
  };
  for (let i = rows.length - 1; i >= 0; i--) {
    const row = rows[i], p = row.payload;
    if (row.type === "compacted") { if (row.replacement !== undefined) segment().checkpoint ??= i; else segment(); }
    else if (row.type === "response_item") segment().user ||= userBoundary(row.item!.value);
    else if (row.type === "inter_agent_communication") segment().user = true;
    else if (row.type === "world_state") segment();
    else if (row.type === "turn_context") segment().turnId ??= optionalString(p.turn_id);
    else if (row.type === "event_msg") {
      if (p.type === "thread_rolled_back") pending = Math.min(Number.MAX_SAFE_INTEGER, pending + rollbackCount(p.num_turns));
      else if (p.type === "task_complete") segment().turnId ??= optionalString(p.turn_id);
      else if (p.type === "turn_aborted") { if (active || p.turn_id != null) segment().turnId ??= optionalString(p.turn_id); }
      else if (p.type === "user_message") segment().user = true;
      else if (p.type === "task_started" && active && (active.turnId === undefined || p.turn_id == null || active.turnId === p.turn_id)) {
        finalize();
        // This reader needs only history, not the native settings/world-state
        // baselines. Older segments cannot affect the selected complete base.
        if (selected !== undefined) return selected;
      }
    }
  }
  finalize();
  return selected;
}

function rollback(history: Item[], count: number): Item[] {
  if (!count) return history;
  const positions: number[] = [];
  history.forEach((item, i) => { if (userBoundary(item.value)) positions.push(i); });
  if (!positions.length) return history;
  const first = positions[0];
  let cut = positions[Math.max(0, positions.length - count)];
  while (cut > first && contextualMessage(history[cut - 1].value)) cut--;
  let retained = history.slice(0, cut);
  const turnId = itemTurnId(history[first].value);
  if (cut === first && turnId !== undefined) {
    retained = retained.flatMap(item => {
      if (item.value.type !== "message" || item.value.role !== "developer" || itemTurnId(item.value) !== turnId) return [item];
      const content = item.value.content;
      if (!Array.isArray(content)) throw failure("team_history_effective_reader_required");
      const kept = content.map((value, index) => ({ value: object(value), index })).filter(({ value }) => !(value.type === "input_text" && typeof value.text === "string"
        && (marked(value.text, "<model_switch>", "</model_switch>") || marked(value.text, "<persistent_mode>", "</persistent_mode>"))));
      if (kept.length === content.length) return [item];
      if (!kept.length) return [];
      const fragments: string[] = [];
      parseTeamJSON(item.raw, (path, raw) => { if (path.length === 2 && path[0] === "content") fragments[Number(path[1])] = raw; });
      const raw = replaceTopLevelValue(item.raw, "content", "[" + kept.map(({ index }) => fragments[index]).join(",") + "]");
      return [{ raw, value: object(parseTeamJSON(raw)) }];
    });
  }
  return retained;
}

function userBoundary(item: ObjectValue): boolean {
  if (item.type === "agent_message") return true;
  if (item.type !== "message") return false;
  if (item.role === "user") return !contextualContent(item.content, contextualUserText);
  if (item.role !== "assistant" || !Array.isArray(item.content) || item.content.length !== 1) return false;
  const content = object(item.content[0]);
  if (content.type !== "input_text" && content.type !== "output_text" || typeof content.text !== "string") return false;
  try { return isCommunication(parseTeamJSON(content.text)); } catch { return false; }
}
function contextualMessage(item: ObjectValue): boolean {
  return item.type === "message" && (item.role === "user" && contextualContent(item.content, contextualUserText)
    || item.role === "developer" && contextualContent(item.content, text => DEV_PREFIXES.some(prefix => text.trimStart().toLowerCase().startsWith(prefix))));
}
function contextualContent(content: unknown, match: (text: string) => boolean): boolean {
  if (!Array.isArray(content)) throw failure("team_history_effective_reader_required");
  return content.some(value => { const item = object(value); return item.type === "input_text" && typeof item.text === "string" && match(item.text); });
}
function contextualUserText(text: string): boolean {
  if (USER_MARKERS.some(([open, close]) => marked(text, open, close))) return true;
  const trimmed = text.trim();
  if (trimmed.startsWith("<external_")) {
    const end = trimmed.indexOf(">");
    if (end >= 0 && trimmed.slice(end + 1).endsWith("</external_" + trimmed.slice(10, end) + ">")) return true;
  }
  if (trimmed.startsWith("<goal_context>") && trimmed.endsWith("</goal_context>")) return true;
  if (/^<codex_internal_context source="[a-z][a-z0-9_]*">[\s\S]*<\/codex_internal_context>$/.test(trimmed)) return true;
  if (trimmed.startsWith("Warning: The maximum number of unified exec processes you can keep open is")
    || trimmed.startsWith("Warning: Your account was flagged for potentially high-risk cyber activity")
    || trimmed.startsWith("Warning: apply_patch was requested via ") && trimmed.endsWith("Use the apply_patch tool instead of exec_command.")) return true;
  // Native serializer emits this XML shape. Ambiguous legacy hook XML must
  // not silently become a real user boundary during rollback.
  if (trimmed.includes("hook_run_id")) {
    const hook = /^<hook_prompt\s+hook_run_id=(?:"([^"<>]*)"|'([^'<>]*)')\s*>([^<]*)<\/hook_prompt>$/.exec(trimmed);
    if (hook) {
      const id = xmlText(hook[1] ?? hook[2]), body = xmlText(hook[3]);
      return id !== undefined && body !== undefined && Boolean(id.trim());
    }
    if (/^<[^>]*\bhook_run_id\s*=/.test(trimmed)) throw failure("team_history_effective_reader_required");
  }
  return false;
}
// Canonical hook XML uses escaped text, not nested markup. Invalid entities
// are ordinary user text in the native parser, never hidden context.
function xmlText(raw: string): string | undefined {
  if (raw.includes("]]>")) return undefined;
  let valid = true;
  const text = raw.replace(/&([^;]*);|&/g, (_match, entity: string | undefined) => {
    const named: Record<string, string> = { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'" };
    if (entity !== undefined && Object.hasOwn(named, entity)) return named[entity];
    const value = entity !== undefined && /^#(?:[0-9]+|x[0-9a-fA-F]+)$/.test(entity)
      ? Number.parseInt(entity.startsWith("#x") ? entity.slice(2) : entity.slice(1), entity.startsWith("#x") ? 16 : 10) : -1;
    if (validXmlCodePoint(value)) return String.fromCodePoint(value);
    valid = false; return "";
  });
  return valid && [...text].every(ch => validXmlCodePoint(ch.codePointAt(0)!)) ? text : undefined;
}
function validXmlCodePoint(code: number): boolean {
  return code === 9 || code === 10 || code === 13 || code >= 0x20 && code <= 0xd7ff || code >= 0xe000 && code <= 0xfffd || code >= 0x10000 && code <= 0x10ffff;
}
function marked(text: string, open: string, close: string): boolean {
  const value = text.trim().toLowerCase(); return value.startsWith(open.toLowerCase()) && value.endsWith(close.toLowerCase());
}
function itemTurnId(item: ObjectValue): string | undefined {
  const metadata = item.internal_chat_message_metadata_passthrough;
  return metadata && typeof metadata === "object" && !Array.isArray(metadata) ? optionalString((metadata as ObjectValue).turn_id) : undefined;
}
function isCommunication(value: unknown): value is ObjectValue {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const p = value as ObjectValue;
  return agentPath(p.author) && agentPath(p.recipient) && typeof p.content === "string" && typeof p.trigger_turn === "boolean"
    && (p.other_recipients === undefined || Array.isArray(p.other_recipients) && p.other_recipients.every(agentPath))
    && (p.encrypted_content == null || typeof p.encrypted_content === "string") && (p.id == null || typeof p.id === "string");
}
function agentPath(value: unknown): boolean {
  return typeof value === "string" && (value === "/morpheus" || /^\/root(?:\/(?!root(?:\/|$))[a-z0-9_]+)*$/.test(value));
}
function communicationItem(p: ObjectValue, metadataRaw: string | undefined): Item {
  if (!isCommunication(p) || Object.keys(p).some(key => !COMMUNICATION_FIELDS.has(key))) throw failure("team_history_effective_reader_required");
  const value: ObjectValue = { type: "agent_message", author: p.author, recipient: p.recipient,
    content: p.encrypted_content != null ? [{ type: "input_text", text: `Message Type: ${p.trigger_turn ? "NEW_TASK" : "MESSAGE"}\nTask name: ${p.recipient}\nSender: ${p.author}\nPayload:\n` },
      { type: "encrypted_content", encrypted_content: p.encrypted_content }] : [{ type: "input_text", text: p.content }] };
  if (p.id != null) value.id = p.id;
  let raw = JSON.stringify(value);
  if (p.internal_chat_message_metadata_passthrough != null) {
    object(p.internal_chat_message_metadata_passthrough);
    if (metadataRaw === undefined) throw failure("team_history_effective_reader_required");
    value.internal_chat_message_metadata_passthrough = p.internal_chat_message_metadata_passthrough;
    raw = raw.slice(0, -1) + ',"internal_chat_message_metadata_passthrough":' + metadataRaw + "}";
  }
  return { raw, value };
}

/** Replace only the selected top-level JSON value. Unknown sibling fields,
 * opaque strings, numeric lexemes and retained content slices stay verbatim. */
function replaceTopLevelValue(raw: string, key: string, replacement: string): string {
  let depth = 0;
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i];
    if (ch === '"') {
      const start = i++;
      for (; i < raw.length; i++) { if (raw[i] === "\\") i++; else if (raw[i] === '"') break; }
      if (depth === 1 && JSON.parse(raw.slice(start, i + 1)) === key) {
        let pos = i + 1; while (/\s/.test(raw[pos] ?? "")) pos++;
        if (raw[pos] !== ":") continue;
        pos++; while (/\s/.test(raw[pos] ?? "")) pos++;
        const valueStart = pos; let valueDepth = 0;
        for (; pos < raw.length; pos++) {
          if (raw[pos] === '"') { for (pos++; pos < raw.length; pos++) { if (raw[pos] === "\\") pos++; else if (raw[pos] === '"') break; } }
          else if (raw[pos] === "[" || raw[pos] === "{") valueDepth++;
          else if (raw[pos] === "]" || raw[pos] === "}") { if (!valueDepth) break; valueDepth--; }
          else if (raw[pos] === "," && !valueDepth) break;
        }
        return raw.slice(0, valueStart) + replacement + raw.slice(pos);
      }
    } else if (ch === "{" || ch === "[") depth++;
    else if (ch === "}" || ch === "]") depth--;
  }
  throw failure("team_history_effective_reader_required");
}
function rollbackCount(value: unknown): number {
  if (!Number.isInteger(value) || (value as number) < 0 || (value as number) > 0xffffffff) throw failure("team_history_rollback_invalid");
  return value as number;
}
function object(value: unknown): ObjectValue {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw failure("team_history_invalid");
  return value as ObjectValue;
}
function optionalString(value: unknown): string | undefined { return typeof value === "string" ? value : undefined; }
function failure(code: string, status = 409): TeamContextError { return new TeamContextError(code, code, status); }
const ROW_TYPES = new Set(["session_meta", "response_item", "compacted", "event_msg", "turn_context", "world_state", "retained_context", "security_risk_score", "token_usage_record", "realtime_item", "inter_agent_communication", "inter_agent_communication_metadata"]);
const COMMUNICATION_FIELDS = new Set(["id", "author", "recipient", "other_recipients", "content", "trigger_turn", "encrypted_content", "internal_chat_message_metadata_passthrough"]);
const DEV_PREFIXES = ["<permissions instructions>", "approved command prefix saved:", "<model_switch>", "<managed_developer_instructions>", "<persistent_mode>", "<apps_instructions>", "<collaboration_mode>", "<multi_agent_role>", "<multi_agent_mode>", "<environments_instructions>", "<git_attribution>", "<plugins_instructions>", "<realtime_conversation>", "<skills_instructions>", "<tools>", "<personality_spec>", "<token_budget>", "<context_window>", "<context_window_guidance>", "<rollout_budget>"];
const USER_MARKERS = [["# AGENTS.md instructions", "</INSTRUCTIONS>"], ...["environment_context", "skill", "user_shell_command", "turn_aborted", "subagent_notification", "recommended_plugins"].map(tag => ["<" + tag + ">", "</" + tag + ">"] )];
