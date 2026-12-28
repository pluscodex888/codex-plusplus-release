import { parseTeamJSON, TeamContextError } from "./team-context-protocol";

const MAX_TEXT_BYTES = 2 * 1024 * 1024;
const trimASCII = (text: string): string => text.replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, "");
const invalid = (): never => { throw new TeamContextError("team_role_result_invalid", "role report must contain one strict JSON object"); };

/** Formatting compatibility only, after the completed model/native-turn fences.
 * Return an existing raw object slice. Never rewrite the response or history. */
export function extractTeamRoleReportJSON(raw: string): string {
  if (typeof raw !== "string" || Buffer.byteLength(raw, "utf8") > MAX_TEXT_BYTES) return invalid();
  // A JS string may contain lone surrogates, which UTF-8 encoding would replace.
  if (Buffer.from(raw, "utf8").toString("utf8") !== raw) return invalid();
  const text = trimASCII(raw);
  const isObject = (value: string): boolean => {
    try { const parsed = parseTeamJSON(value); return parsed !== null && typeof parsed === "object" && !Array.isArray(parsed); }
    catch { return false; }
  };
  if (isObject(text)) return text;

  // Split only on LF: JS multiline anchors also recognize Unicode separators,
  // unlike the server's LF/CRLF fence grammar.
  const fences: { start: number; end: number; line: string }[] = [];
  let start = 0;
  for (const line of text.split("\n")) {
    if (/^```(?:json)?[ \t]*\r?$/.test(line)) fences.push({ start, end: start + line.length, line });
    start += line.length + 1;
  }
  if (fences.length !== 2 || trimASCII(fences[1].line) !== "```" || text[fences[0].end] !== "\n") return invalid();
  const [open, close] = fences;
  const outside = text.slice(0, open.start) + text.slice(close.end);
  if (Buffer.byteLength(outside, "utf8") > 4096 || /[{}\[\]`]/.test(outside)) return invalid();
  const objectRaw = trimASCII(text.slice(open.end + 1, close.start));
  if (!isObject(objectRaw)) return invalid();
  return objectRaw;
}
