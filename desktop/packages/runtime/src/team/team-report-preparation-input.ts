import { canonicalJSON, parseTeamJSON, teamBytesDigest, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";

export const TEAM_EMPTY_SKILLS_UPDATE = "<skills_instructions>\n## Orchestrator skills update\nNo orchestrator skills are currently available.\n</skills_instructions>";
export interface TeamRetainedReportInput { raw: string; sha256: string; atMs: number; timeZone: string }
export function teamReportCorrectionEnvironment(atMs: number, timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone): string {
  if (!Number.isSafeInteger(atMs) || atMs <= 0) throw Error("team_report_correction_clock_invalid");
  const parts = new Intl.DateTimeFormat("en", { timeZone, year: "numeric", month: "2-digit", day: "2-digit" }).formatToParts(atMs);
  const part = (kind: string) => parts.find(p => p.type === kind)!.value;
  return `<environment_context>\n  <current_date>${part("year")}-${part("month")}-${part("day")}</current_date>\n  <timezone>${timeZone}</timezone>\n</environment_context>`;
}
/** The original failed turn, not a request-supplied allowance for old dates. */
export function validateTeamRetainedReportInput(fact: TeamRetainedReportInput, prompt: string): string[] {
  if (Object.keys(fact).sort().join(",") !== "atMs,raw,sha256,timeZone" || typeof fact.raw !== "string"
    || Buffer.byteLength(fact.raw) > TEAM_HISTORY_BYTE_BUDGET || teamBytesDigest(fact.raw) !== fact.sha256 || typeof fact.timeZone !== "string")
    throw Error("team_report_preparation_input_changed");
  const raws: string[] = []; const parsed = parseTeamJSON(fact.raw, (path, raw) => { if (path.length === 1) raws.push(raw); });
  if (!Array.isArray(parsed) || parsed.length < 1 || parsed.length > 3) throw Error("team_report_preparation_input_changed");
  const env = teamReportCorrectionEnvironment(fact.atMs, fact.timeZone), kinds = new Set<string>();
  for (const item of parsed) {
    if (!item || typeof item !== "object" || Object.keys(item).sort().join(",") !== "content,id,role,type" || item.type !== "message"
      || typeof item.id !== "string" || !/^msg_[a-f0-9-]{36}$/.test(item.id)) throw Error("team_report_preparation_input_changed");
    const matches = (text: string) => canonicalJSON(item.content) === canonicalJSON([{ type: "input_text", text }]);
    const kind = item.role === "user" && matches(prompt) ? "correction" : item.role === "user" && matches(env) ? "environment"
      : item.role === "developer" && matches(TEAM_EMPTY_SKILLS_UPDATE) ? "skills" : "invalid";
    if (kind === "invalid" || kinds.has(kind) || kinds.has("correction")) throw Error("team_report_preparation_input_changed");
    kinds.add(kind);
  }
  if (!kinds.has("correction") || new Set(parsed.map(item => item.id)).size !== parsed.length) throw Error("team_report_preparation_input_changed");
  return raws;
}
/** Read the verified native failed turn; retain every response item and prove
 * the only projection is removal of native-local message metadata. */
export function readTeamRetainedReportInput(rollout: string, threadId: string, turnId: string, prompt: string): TeamRetainedReportInput {
  const items: unknown[] = []; let active = false, seen = false, identity = false, atMs = 0, timeZone = "";
  for (const line of rollout.split("\n")) {
    if (!line.trim()) continue; const entry = parseTeamJSON(line) as Record<string, any>, p = entry.payload;
    if (entry.type === "session_meta") { if (identity || (p.id ?? p.session_id) !== threadId) throw Error("team_report_preparation_input_changed"); identity = true; }
    if (!identity) throw Error("team_report_preparation_input_changed");
    if (entry.type === "event_msg" && p.type === "task_started") {
      active = p.turn_id === turnId;
      if (active) { if (seen) throw Error("team_report_preparation_input_changed"); seen = true; }
    }
    if (!active) continue;
    if (entry.type === "turn_context") { if (atMs || p.turn_id !== turnId || typeof p.timezone !== "string") throw Error("team_report_preparation_input_changed"); atMs = Date.parse(entry.timestamp); timeZone = p.timezone; }
    if (entry.type === "response_item") { const { internal_chat_message_metadata_passthrough: _local, ...item } = p; items.push(item); }
  }
  const raw = JSON.stringify(items), fact = { raw, sha256: teamBytesDigest(raw), atMs, timeZone };
  if (!seen) throw Error("team_report_preparation_input_changed"); validateTeamRetainedReportInput(fact, prompt); return fact;
}
