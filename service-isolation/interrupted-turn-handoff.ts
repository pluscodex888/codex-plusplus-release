type Item = Record<string, any>;
const object = (value: unknown): value is Item => !!value && typeof value === 'object' && !Array.isArray(value);
export const NATIVE_ABORT_NOTICE = '<turn_aborted>\nThe previous turn was interrupted on purpose. Any running unified exec processes may still be running in the background. If any tools/commands were aborted, they may have partially executed.\n</turn_aborted>';
// Observed official client snapshot received by the 26.1111.21308 service.
// Keep the legacy developer shape and current user shape separate: do not
// rewrite caller history or treat arbitrary user interruption text as control.
const USER_ABORT_NOTICE = '<turn_aborted>\nThe user interrupted the previous turn on purpose. Any running unified exec processes may still be running in the background. If any tools/commands were aborted, they may have partially executed.\n</turn_aborted>';
const text = (item: unknown): string | undefined => object(item) && item.type === 'message'
  && item.role === 'developer' && Array.isArray(item.content) && item.content.length === 1
  && object(item.content[0]) && item.content[0].type === 'input_text' && typeof item.content[0].text === 'string'
  ? item.content[0].text : undefined;
function isNativeAbortNotice(item: unknown): item is Item {
  if (!object(item)) return false;
  if (text(item) === NATIVE_ABORT_NOTICE) return true;
  return item.type === 'message' && item.role === 'user' && Array.isArray(item.content) && item.content.length === 1
    && object(item.content[0]) && item.content[0].type === 'input_text' && item.content[0].text === USER_ABORT_NOTICE;
}
function kind(item: Item, expected: string, turnId: string): boolean {
  const meta = item.internal_chat_message_metadata_passthrough;
  return object(meta) && meta.turn_id === turnId && Array.isArray(meta.content_item_kinds)
    && meta.content_item_kinds.length === 1 && meta.content_item_kinds[0] === expected;
}

/** A native skills refresh belongs to the current user turn; keep its bytes intact. */
export function isHandoffSkillsRefresh(item: unknown, turnId: string, requireMetadata: boolean): boolean {
  const value = text(item);
  if (!object(item) || !value?.startsWith('<skills_instructions>\n') || !value.trimEnd().endsWith('</skills_instructions>')) return false;
  return item.internal_chat_message_metadata_passthrough === undefined
    ? !requireMetadata : kind(item, 'host_skills.instructions', turnId);
}

/** Explicit old/new native turn identities supersede a missing tool delivery.
 * The selected history is caller-owned and can change after a restart/compaction.
 * Never invent a receipt or retry its old tool; this only releases the old wait. */
export function explicitAbortedTurnIndex(request: Item, input: unknown[], previousTurnId: unknown, pendingIds: string[]): number {
  const nextId = object(request.client_metadata) ? request.client_metadata.turn_id : undefined;
  if (typeof previousTurnId !== 'string' || !previousTurnId || typeof nextId !== 'string'
    || !nextId || nextId === previousTurnId) return -1;
  const current = input.at(-1);
  if (!object(current) || current.type !== 'message' || current.role !== 'user'
    || !(kind(current, 'user.text', nextId) || kind(current, 'goal.internal_context', nextId))) return -1;
  if (pendingIds.some(id => input.some(item => object(item) && item.call_id === id))) return -1;
  let index = input.length - 2;
  while (index >= 0) {
    const item = input[index];
    if (isHandoffSkillsRefresh(item, nextId, true)
      || (object(item) && item.type === 'message' && (
        (item.role === 'developer' && kind(item, 'collaboration_mode.instructions', nextId))
        || (item.role === 'user' && kind(item, 'environments.environment_context', nextId))))) index--;
    else break;
  }
  const notice = input[index];
  return isNativeAbortNotice(notice) && kind(notice, 'generic.turn_aborted', previousTurnId) ? index : -1;
}

export function replacesExplicitAbortedTurn(request: Item, input: unknown[], previousTurnId: unknown, pendingIds: string[]): boolean {
  return explicitAbortedTurnIndex(request, input, previousTurnId, pendingIds) >= 0;
}

/** A new authenticated client turn supersedes tools absent from its snapshot.
 * A failed provisional response need not produce a native turn_aborted notice.
 * Never manufacture the omitted receipt or dispatch the previous tool again. */
export function newClientTurnReplacesAbsentTools(request: Item, input: unknown[], previousTurnId: unknown, pendingIds: string[], envelopeOnly = false): boolean {
  const nextId = object(request.client_metadata) ? request.client_metadata.turn_id : undefined;
  if (!pendingIds.length || typeof previousTurnId !== 'string' || !previousTurnId
    || typeof nextId !== 'string' || !nextId || nextId === previousTurnId) return false;
  const current = input.at(-1);
  return object(current) && current.type === 'message' && current.role === 'user'
    // Some client snapshots carry turn identity only in client_metadata.
    // Absence of optional per-message metadata must not strand an omitted
    // tool behind its own FIFO wait. Explicit conflicting metadata still
    // rejects the handoff; the distinct authenticated envelope turn is required.
    && ((envelopeOnly && current.internal_chat_message_metadata_passthrough === undefined)
      || kind(current, 'user.text', nextId) || kind(current, 'goal.internal_context', nextId))
    && pendingIds.every(id => !input.some(item => object(item) && item.call_id === id));
}
