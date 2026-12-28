import { parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import type { NativeSideReceipt } from "./team-native-side-coordinator";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { TeamSideHistoryState } from "./team-side-history-contract";

export const TEAM_MOBILE_SIDE_CHUNK_BYTES = 64 * 1024;
export interface TeamMobileSideBody { byteLength: number; sha256: string }
export interface TeamMobileSideHistoryItem {
  id: string; sequence: number; nativeTurnId: string; userMessageId: string; assistantMessageId: string;
  state: TeamSideHistoryState; input: TeamMobileSideBody; reply?: TeamMobileSideBody; failureCode?: string;
}
export interface TeamMobileSideHistoryPage { threadId: string; items: TeamMobileSideHistoryItem[]; olderThan: number | null }
export interface TeamMobileSideHistoryRequest { threadId: string; before?: number }
export interface TeamMobileSideContentRequest {
  threadId: string; id: string; field: "input" | "reply"; offset: number; expectedDigest: string;
}
export interface TeamMobileSideContent {
  threadId: string; id: string; field: "input" | "reply"; offset: number; nextOffset: number | null;
  byteLength: number; sha256: string; dataBase64: string;
}
type SideRecord = NativeSideReceipt & { inputRaw: string };
export interface TeamMobileSideHistoryPorts {
  ownerScope(): Promise<TeamOwnerScopeSnapshot>;
  assertScope(scope: TeamOwnerScopeSnapshot): void;
  readPage(scope: TeamOwnerScopeSnapshot, threadId: string, before?: number): { records: SideRecord[]; olderThan: number | null };
  readMessage(scope: TeamOwnerScopeSnapshot, id: string): SideRecord | undefined;
}
interface CachedBody { raw: string; bytes: Buffer; sha256: string }
const states = new Set<TeamSideHistoryState>(["queued", "dispatching", "accepted", "completed", "failed", "needs_recovery"]);

/** Independent read-only mobile history. Metadata never embeds large content;
 * bounded byte chunks preserve Unicode and bind every piece to its digest.
 * Reads cannot start, recover or cancel a run, and create no native turns. */
export class TeamMobileSideHistory {
  private bodies = new Map<string, CachedBody>();
  private cachedBytes = 0;
  constructor(private readonly ports: TeamMobileSideHistoryPorts) {}

  async read(request: TeamMobileSideHistoryRequest): Promise<TeamMobileSideHistoryPage> {
    const threadId = teamIdentifier(request.threadId), before = request.before;
    if (before !== undefined && (!Number.isSafeInteger(before) || before <= 0)) throw new Error("team_side_history_cursor_invalid");
    const scope = await this.ports.ownerScope(); this.ports.assertScope(scope);
    const page = this.ports.readPage(scope, threadId, before);
    if (page.records.length > 10) throw new Error("team_side_history_page_invalid");
    let sequence = 0; const ids = new Set<string>();
    const items = page.records.map(row => {
      this.validateRow(scope, threadId, row);
      if (row.admissionSequence <= sequence || before !== undefined && row.admissionSequence >= before || ids.has(row.clientTurnId)) throw new Error("team_side_history_identity_invalid");
      sequence = row.admissionSequence; ids.add(row.clientTurnId);
      const input = this.body(scope, row, "input"), reply = row.state === "completed" ? this.body(scope, row, "reply") : undefined;
      return { id: row.clientTurnId, sequence, nativeTurnId: row.nativeTurnId, userMessageId: row.userMessageId,
        assistantMessageId: row.assistantMessageId, state: row.state,
        input: descriptor(input), ...(reply ? { reply: descriptor(reply) } : {}),
        ...(row.failureCode && /^[a-z][a-z0-9_]{0,95}$/.test(row.failureCode) ? { failureCode: row.failureCode } : {}) };
    });
    if (page.olderThan !== null && (!items.length || page.olderThan !== items[0].sequence)) throw new Error("team_side_history_cursor_invalid");
    this.ports.assertScope(scope);
    return { threadId, items, olderThan: page.olderThan };
  }

  async content(request: TeamMobileSideContentRequest): Promise<TeamMobileSideContent> {
    const threadId = teamIdentifier(request.threadId), id = teamIdentifier(request.id);
    if (!/^[a-f0-9]{64}$/.test(id) || !["input", "reply"].includes(request.field) || !Number.isSafeInteger(request.offset)
      || request.offset < 0 || !/^[a-f0-9]{64}$/.test(request.expectedDigest)) throw new Error("team_side_history_content_invalid");
    const scope = await this.ports.ownerScope(); this.ports.assertScope(scope);
    const row = this.ports.readMessage(scope, id);
    if (!row || row.clientTurnId !== id) throw new Error("team_side_history_not_found");
    this.validateRow(scope, threadId, row);
    const body = this.body(scope, row, request.field);
    if (body.sha256 !== request.expectedDigest) throw new Error("team_side_history_content_changed");
    if (request.offset > body.bytes.length) throw new Error("team_side_history_offset_invalid");
    const end = Math.min(body.bytes.length, request.offset + TEAM_MOBILE_SIDE_CHUNK_BYTES);
    const result = { threadId, id, field: request.field, offset: request.offset, nextOffset: end < body.bytes.length ? end : null,
      ...descriptor(body), dataBase64: body.bytes.subarray(request.offset, end).toString("base64") };
    this.ports.assertScope(scope); return result;
  }

  private validateRow(scope: TeamOwnerScopeSnapshot, threadId: string, row: SideRecord): void {
    if (row.accountScope !== scope.accountScope || row.threadId !== threadId || !/^[a-f0-9]{64}$/.test(row.clientTurnId)
      || !Number.isSafeInteger(row.admissionSequence) || row.admissionSequence <= 0 || !states.has(row.state)) throw new Error("team_side_history_identity_invalid");
    [row.nativeTurnId, row.userMessageId, row.assistantMessageId].forEach(teamIdentifier);
  }
  private body(scope: TeamOwnerScopeSnapshot, row: SideRecord, field: "input" | "reply"): CachedBody {
    const raw = field === "input" ? row.inputRaw : row.reply;
    if (typeof raw !== "string" || field === "reply" && (row.state !== "completed" || row.completionScope !== "turn" || !raw.trim())) throw new Error("team_side_history_reply_unavailable");
    const key = JSON.stringify([scope.accountScope, row.clientTurnId, field]), cached = this.bodies.get(key);
    if (cached?.raw === raw) {
      if (field === "reply" && cached.sha256 !== row.replyDigest) throw new Error("team_side_history_reply_invalid");
      this.bodies.delete(key); this.bodies.set(key, cached); return cached;
    }
    if (field === "input" && !Array.isArray(parseTeamJSON(raw))) throw new Error("team_side_history_input_invalid");
    const bytes = Buffer.from(raw, "utf8"), body = { raw, bytes, sha256: teamBytesDigest(bytes) };
    if (bytes.toString("utf8") !== raw) throw new Error("team_side_history_content_invalid");
    if (field === "reply" && body.sha256 !== row.replyDigest) throw new Error("team_side_history_reply_invalid");
    if (cached) { this.cachedBytes -= cached.bytes.length; this.bodies.delete(key); }
    if (bytes.length <= 64 * 1024 * 1024) {
      this.bodies.set(key, body); this.cachedBytes += bytes.length;
      while (this.bodies.size > 8 || this.cachedBytes > 64 * 1024 * 1024) {
        const oldest = this.bodies.keys().next().value!;
        this.cachedBytes -= this.bodies.get(oldest)!.bytes.length; this.bodies.delete(oldest);
      }
    }
    return body;
  }
}
function descriptor(body: CachedBody): TeamMobileSideBody { return { byteLength: body.bytes.length, sha256: body.sha256 }; }
