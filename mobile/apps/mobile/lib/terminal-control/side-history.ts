import { base64UrlToBytes, bytesToBase64Url } from '@codex-mobile/crypto';
import { decodeUtf8Strict } from '@codex-mobile/protocol';
import { sha256 } from '@noble/hashes/sha256';
import { bytesToHex } from '@noble/hashes/utils';

export interface SideHistoryTarget {
  expectedRuntimeInstanceId: string;
  expectedAppServerInstanceId: string;
  threadId: string;
}

export type SideHistoryState = 'queued' | 'dispatching' | 'accepted'
  | 'completed' | 'failed' | 'needs_recovery';

export interface SideHistoryContentDescriptor { byteLength: number; sha256: string }
export interface SideHistoryItem {
  id: string;
  sequence: number;
  nativeTurnId: string;
  userMessageId: string;
  assistantMessageId: string;
  state: SideHistoryState;
  input: SideHistoryContentDescriptor;
  reply?: SideHistoryContentDescriptor;
  failureCode?: string;
}
export interface SideHistoryPage {
  threadId: string;
  items: SideHistoryItem[];
  olderThan: number | null;
}
export type SideHistoryRead = (action: string, payload: unknown) => Promise<unknown>;

const HEX = /^[0-9a-f]{64}$/;
const STATES = new Set(['queued', 'dispatching', 'accepted', 'completed', 'failed', 'needs_recovery']);
const CHUNK_BYTES = 65_536;
const record = (value: unknown): Record<string, unknown> | null => (
  value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown> : null
);
const safeInteger = (value: unknown, minimum = 0): value is number => (
  typeof value === 'number' && Number.isSafeInteger(value) && value >= minimum
);
const nonEmptyString = (value: unknown): value is string => typeof value === 'string' && value.length > 0;
const isDigest = (value: unknown): value is string => typeof value === 'string' && HEX.test(value);
const invalid = (): never => { throw new Error('SIDE_HISTORY_INVALID'); };

function descriptor(value: unknown): SideHistoryContentDescriptor {
  const item = record(value);
  if (!item || !safeInteger(item.byteLength) || !isDigest(item.sha256)) return invalid();
  return { byteLength: item.byteLength, sha256: item.sha256 };
}

export function parseSideHistoryPage(value: unknown, threadId: string, before?: number): SideHistoryPage {
  const page = record(value);
  if (!page || page.threadId !== threadId || !Array.isArray(page.items) || page.items.length > 10
    || !(page.olderThan === null || safeInteger(page.olderThan, 1))
    || (before !== undefined && !safeInteger(before, 1))) return invalid();
  const ids = new Set<string>();
  const sequences = new Set<number>();
  const items = page.items.map(raw => {
    const item = record(raw);
    if (!item || !isDigest(item.id) || !safeInteger(item.sequence, 1)
      || (before !== undefined && item.sequence >= before)
      || !nonEmptyString(item.nativeTurnId) || !nonEmptyString(item.userMessageId)
      || !nonEmptyString(item.assistantMessageId) || typeof item.state !== 'string'
      || !STATES.has(item.state) || ids.has(item.id) || sequences.has(item.sequence)
      || (item.failureCode !== undefined && !nonEmptyString(item.failureCode))) return invalid();
    ids.add(item.id);
    sequences.add(item.sequence);
    const input = descriptor(item.input);
    const reply = item.reply === undefined ? undefined : descriptor(item.reply);
    if ((reply !== undefined) !== (item.state === 'completed')) return invalid();
    return { id: item.id, sequence: item.sequence, nativeTurnId: item.nativeTurnId,
      userMessageId: item.userMessageId, assistantMessageId: item.assistantMessageId,
      state: item.state as SideHistoryState, input, ...(reply ? { reply } : {}),
      ...(item.failureCode === undefined ? {} : { failureCode: item.failureCode as string }) };
  }).sort((left, right) => left.sequence - right.sequence);
  if (page.olderThan !== null && (items.length === 0 || page.olderThan !== items[0].sequence)) return invalid();
  return { threadId, items, olderThan: page.olderThan as number | null };
}

function sameDescriptor(left: SideHistoryContentDescriptor | undefined, right: SideHistoryContentDescriptor | undefined): boolean {
  return left === undefined ? right === undefined
    : right !== undefined && left.byteLength === right.byteLength && left.sha256 === right.sha256;
}

/** Merge only the independent receipt list; native message anchors never enter here. */
export function mergeSideHistoryItems(current: readonly SideHistoryItem[], incoming: readonly SideHistoryItem[]): SideHistoryItem[] {
  const items = new Map(current.map(item => [item.id, item]));
  for (const next of incoming) {
    const previous = items.get(next.id);
    if (previous) {
      if (previous.sequence !== next.sequence || previous.nativeTurnId !== next.nativeTurnId
        || previous.userMessageId !== next.userMessageId || previous.assistantMessageId !== next.assistantMessageId
        || !sameDescriptor(previous.input, next.input)) return invalid();
      if (previous.state === 'completed' || previous.state === 'failed') {
        if (next.state !== 'completed' && next.state !== 'failed') continue;
        if (previous.state !== next.state || !sameDescriptor(previous.reply, next.reply)) return invalid();
      }
    }
    items.set(next.id, next);
  }
  const merged = [...items.values()].sort((left, right) => left.sequence - right.sequence);
  if (new Set(merged.map(item => item.sequence)).size !== merged.length) return invalid();
  return merged;
}

export function mergeSideHistoryPage(current: SideHistoryPage | null, page: SideHistoryPage, before?: number): SideHistoryPage {
  if (!current) return page;
  if (current.threadId !== page.threadId || (before !== undefined && before !== current.olderThan)) return invalid();
  const known = new Set(current.items.map(item => item.id));
  const overlaps = page.items.some(item => known.has(item.id));
  // A disjoint newest window may hide an unread gap. Start paging from that
  // window again instead of treating the previously loaded oldest cursor as complete.
  const olderThan = before !== undefined || page.olderThan === null || !overlaps
    ? page.olderThan : current.olderThan;
  return { threadId: page.threadId, items: mergeSideHistoryItems(current.items, page.items), olderThan };
}

/** Re-read every loaded page so older queued receipts can acquire terminal replies. */
export async function readSideHistoryWindow(options: {
  read: SideHistoryRead;
  target: SideHistoryTarget;
  oldestSequence?: number;
  isCurrent?: () => boolean;
}): Promise<SideHistoryPage> {
  const { read, target, oldestSequence } = options;
  if (oldestSequence !== undefined && !safeInteger(oldestSequence, 1)) return invalid();
  const assertCurrent = () => {
    if (options.isCurrent && !options.isCurrent()) throw new Error('SIDE_HISTORY_SUPERSEDED');
  };
  let window: SideHistoryPage | null = null;
  let before: number | undefined;
  for (;;) {
    assertCurrent();
    const raw = await read('team.side_history.read', { ...target, ...(before === undefined ? {} : { before }) });
    assertCurrent();
    const page = parseSideHistoryPage(raw, target.threadId, before);
    window = mergeSideHistoryPage(window, page, before);
    if (oldestSequence === undefined || page.olderThan === null
      || (page.items.length > 0 && page.items[0].sequence <= oldestSequence)) return window;
    before = page.olderThan;
  }
}

/** No content is returned until every byte and the whole-content digest have passed. */
export async function loadSideHistoryContent(options: {
  read: SideHistoryRead;
  target: SideHistoryTarget;
  item: SideHistoryItem;
  field: 'input' | 'reply';
  isCurrent?: () => boolean;
}): Promise<string> {
  const { read, target, item, field } = options;
  const content = item[field];
  if (!content || (field === 'reply' && item.state !== 'completed')) return invalid();
  const assertCurrent = () => {
    if (options.isCurrent && !options.isCurrent()) throw new Error('SIDE_HISTORY_SUPERSEDED');
  };
  const chunks: Uint8Array[] = [];
  const hash = sha256.create();
  let offset = 0;
  try {
    for (;;) {
      assertCurrent();
      const part = record(await read('team.side_history.content', {
        ...target, id: item.id, field, offset, expectedDigest: content.sha256,
      }));
      assertCurrent();
      if (!part || part.threadId !== target.threadId || part.id !== item.id || part.field !== field
        || part.offset !== offset || part.byteLength !== content.byteLength || part.sha256 !== content.sha256
        || typeof part.dataBase64 !== 'string' || part.dataBase64.length > Math.ceil(CHUNK_BYTES / 3) * 4
        || !/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(part.dataBase64)) return invalid();
      const unpadded = part.dataBase64.replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_');
      const bytes = base64UrlToBytes(unpadded);
      if (bytes.length > CHUNK_BYTES || bytesToBase64Url(bytes) !== unpadded) return invalid();
      const end = offset + bytes.length;
      if (!Number.isSafeInteger(end) || end > content.byteLength
        || (part.nextOffset === null ? end !== content.byteLength
          : !safeInteger(part.nextOffset, 1) || part.nextOffset !== end || end <= offset || end >= content.byteLength)) return invalid();
      chunks.push(bytes);
      hash.update(bytes);
      if (part.nextOffset === null) break;
      offset = end;
    }
    if (bytesToHex(hash.digest()) !== content.sha256) return invalid();
    assertCurrent();
    const complete = new Uint8Array(content.byteLength);
    let position = 0;
    for (const chunk of chunks) { complete.set(chunk, position); position += chunk.length; }
    return decodeUtf8Strict(complete);
  } finally {
    hash.destroy();
  }
}

export function parseSideHistoryInput(raw: string): unknown[] {
  const input: unknown = JSON.parse(raw);
  if (!Array.isArray(input)) return invalid();
  return input;
}

/** Presentation only: callers retain the verified raw input as the authority. */
export function sideHistoryInputText(input: readonly unknown[]): string {
  return input.map(value => {
    const part = record(value);
    if (part && (part.type === 'text' || part.type === 'input_text') && typeof part.text === 'string') return part.text;
    const type = typeof part?.type === 'string' ? part.type.toLowerCase() : '';
    const label = type.includes('image') ? '图片' : type.includes('audio') ? '音频'
      : type.includes('video') ? '视频' : '附件';
    const name = [part?.filename, part?.fileName, part?.name, part?.path].find(nonEmptyString);
    const filename = name?.split(/[\\/]/).pop();
    return filename ? `${label}：${filename}` : label;
  }).join('\n');
}

export function shouldPollSideHistory(options: {
  appActive: boolean; visible: boolean; unsupported: boolean; items: readonly SideHistoryItem[];
}): boolean {
  return options.appActive && !options.unsupported && options.items.length > 0
    && (options.visible || options.items.some(item => item.state !== 'completed' && item.state !== 'failed'));
}

export function isSideHistoryUnsupported(error: unknown): boolean {
  const value = record(error);
  const code = typeof value?.code === 'string' ? value.code : error instanceof Error ? error.message : '';
  return ['ACTION_NOT_ALLOWED', 'METHOD_NOT_FOUND', 'UNSUPPORTED_METHOD', 'UNSUPPORTED_ACTION',
    'CAPABILITY_UNAVAILABLE', 'TEAM_SIDE_HISTORY_UNAVAILABLE', 'TEAM_SIDE_HISTORY_DISABLED'].includes(code);
}
