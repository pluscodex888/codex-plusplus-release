import { randomUUID } from 'node:crypto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { bytesToBase64Url } from '@codex-mobile/crypto';
import type { RemoteAssetRefV1 } from '@codex-mobile/protocol';
import fixture from '../../../packages/protocol/tests/fixtures/team-visual-review.json';
import { decryptAotfBytesAsync, encryptAotfBytes } from '../lib/terminal-control/aotf';
import { decodeAssetBase64, encodeAssetBase64, hashAssetBytes } from '../lib/terminal-control/asset-bytes';
import { findCachedMobileAsset, type MobileAssetTransferApi } from '../lib/terminal-control/asset-transfer';
import { createTeamVisualOriginalSource } from '../lib/terminal-control/team-visual-original-source';
import { createTeamVisualReviewClient, type TeamVisualOriginalAccess } from '../lib/terminal-control/team-visual-review-client';
import { createTeamVisualReviewTransport } from '../lib/terminal-control/team-visual-route';

// Real 1x1 PNG bytes. Native Image.getSize is explicitly simulated; this suite
// verifies the product data path, not Android/iOS decoding or visible pixels.
const png = new Uint8Array(Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aD1sAAAAASUVORK5CYII=', 'base64'));
// A 1x1 JPEG encoded by System.Drawing, stored inline so tests need no generator.
const jpeg = new Uint8Array(Buffer.from('/9j/4AAQSkZJRgABAQEAYABgAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/2wBDAQkJCQwLDBgNDRgyIRwhMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjL/wAARCAABAAEDASIAAhEBAxEB/8QAHwAAAQUBAQEBAQEAAAAAAAAAAAECAwQFBgcICQoL/8QAtRAAAgEDAwIEAwUFBAQAAAF9AQIDAAQRBRIhMUEGE1FhByJxFDKBkaEII0KxwRVS0fAkM2JyggkKFhcYGRolJicoKSo0NTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqDhIWGh4iJipKTlJWWl5iZmqKjpKWmp6ipqrKztLW2t7i5usLDxMXGx8jJytLT1NXW19jZ2uHi4+Tl5ufo6erx8vP09fb3+Pn6/8QAHwEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcICQoL/8QAtREAAgECBAQDBAcFBAQAAQJ3AAECAxEEBSExBhJBUQdhcRMiMoEIFEKRobHBCSMzUvAVYnLRChYkNOEl8RcYGRomJygpKjU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6goOEhYaHiImKkpOUlZaXmJmaoqOkpaanqKmqsrO0tba3uLm6wsPExcbHyMnK0tPU1dbX2Nna4uPk5ebn6Onq8vP09fb3+Pn6/9oADAMBAAIRAxEAPwD5/ooooA//2Q==', 'base64'));
const files = new Map<string, Uint8Array>(), directories = new Set<string>();
let hook: (stage: string, uri?: string) => Promise<void>;
const fsMock = {
  EncodingType: { Base64: 'base64' }, cacheDirectory: 'file:///cache/',
  makeDirectoryAsync: vi.fn(async (uri: string, options: { intermediates?: boolean }) => {
    if (!options?.intermediates && directories.has(uri)) throw new Error('directory exists');
    directories.add(uri); await hook(options?.intermediates ? 'mkdir-root' : 'mkdir-owned', uri);
  }),
  getInfoAsync: vi.fn(async (uri: string) => {
    const bytes = files.get(uri), isDirectory = directories.has(uri);
    const info = bytes ? { exists: true, isDirectory: false, size: bytes.length, uri }
      : { exists: isDirectory, isDirectory, uri };
    await hook(uri.endsWith('.aotf') ? 'stat-cipher' : uri.endsWith('/') ? 'stat-owned' : 'stat-original', uri);
    return info;
  }),
  readAsStringAsync: vi.fn(async (uri: string) => {
    if (!files.has(uri)) throw new Error('missing file');
    const value = Buffer.from(files.get(uri)!).toString('base64');
    await hook(uri.endsWith('.aotf') ? 'read-cipher' : 'read-original', uri); return value;
  }),
  writeAsStringAsync: vi.fn(async (uri: string, value: string) => {
    files.set(uri, new Uint8Array(Buffer.from(value, 'base64')));
    await hook(uri.endsWith('.aotf') ? 'write-cipher' : 'write-original', uri);
  }),
  deleteAsync: vi.fn(async (uri: string) => {
    for (const key of files.keys()) if (key === uri || (uri.endsWith('/') && key.startsWith(uri))) files.delete(key);
    directories.delete(uri); await hook('delete', uri);
  }),
};
const getSize = vi.fn((uri: string, success: (width: number, height: number) => void, failure: (error: Error) => void) => {
  void hook('decode', uri).then(() => success(1, 1), failure);
});
vi.mock('expo-file-system', () => fsMock);
vi.mock('react-native', () => ({ Image: { getSize } }));

function harness(bytes = png, mime = 'image/png', width = 1, height = 1) {
  const replies = structuredClone(fixture);
  const time = Date.now(); let now = time, owner = true, workspace = true, generation = 1;
  const state = { route: {}, socket: {}, ready: true };
  const assetId = `original-${randomUUID()}`;
  const encrypted = encryptAotfBytes(bytes, assetId, 'desktop_to_mobile', mime);
  Object.assign(replies.open, { expiresAtMs: time + 300_000 });
  Object.assign(replies.open.images[0], { sizeBytes: bytes.length, sha256: encrypted.plaintextSha256, mimeType: mime, widthPx: width, heightPx: height });
  Object.assign(replies.imageAccess.remoteAsset, {
    assetId, mediaType: mime, filename: mime === 'image/png' ? 'original.png' : 'original.jpg',
    sizeBytes: String(bytes.length), plaintextSha256: encrypted.plaintextSha256,
    ciphertextSizeBytes: String(encrypted.bytes.length), ciphertextSha256: encrypted.ciphertextSha256,
    createdAtMs: String(time), expiresAtMs: String(time + 600_000),
  });
  const sent: string[] = [];
  const transport = createTeamVisualReviewTransport({
    readState: () => ({ ...state, generation }), isCurrentOwner: () => owner && workspace,
    send: async (action, _payload, guard) => {
      guard.markDispatched(); sent.push(action);
      return JSON.stringify(action === 'team.visual_review.list' ? replies.list
        : action === 'team.visual_review.open' ? replies.open
        : action === 'team.visual_review.image_access' ? replies.imageAccess : replies.close);
    },
  });
  const client = createTeamVisualReviewClient({ transport, scope: fixture.scope, deviceId: 'registered-device', ownerRevision: '2', now: () => now, eventId: randomUUID });
  const api: Pick<MobileAssetTransferApi, 'downloadTicket' | 'unprotectSecret'> = {
    downloadTicket: vi.fn(async (id, purpose) => {
      expect(id).toBe(assetId); expect(purpose).toBe('preview'); await hook('ticket');
      return { downloadUrl: 'https://oss.example/authorized-original', requiredHeaders: {}, expiresAtMs: String(time + 60_000) };
    }),
    unprotectSecret: vi.fn(async (context, wrapped, direction) => {
      expect(context).toBe(`asset-key:${assetId}:desktop_to_mobile`); expect(wrapped).toBe(replies.imageAccess.remoteAsset.encryption.wrappedKey);
      expect(direction).toBe('desktop_to_mobile'); await hook('key'); return bytesToBase64Url(encrypted.key);
    }),
  };
  const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (url, options) => {
    expect(url).toBe('https://oss.example/authorized-original');
    expect(options?.redirect).toBe('error'); await hook('fetch');
    const range = (options?.headers as Record<string, string>).Range.match(/^bytes=(\d+)-(\d+)$/)!;
    const start = Number(range[1]), end = Number(range[2]);
    const response = new Response(encrypted.bytes.slice(start, end + 1), {
      status: 206, headers: { 'Content-Range': `bytes ${start}-${end}/${encrypted.bytes.length}` },
    });
    const read = response.arrayBuffer.bind(response);
    response.arrayBuffer = async () => { const result = await read(); await hook('body'); return result; };
    return response;
  });
  const open = async () => {
    const list = await client.list(); const opened = await client.open(list.candidates[0]);
    const access = await client.imageAccess('_hero'); return { ...opened, access };
  };
  return { client, open, api, sent, replies, encrypted, fetchMock,
    revoke: (kind = 'route') => {
      if (kind === 'account') owner = false;
      else if (kind === 'workspace') workspace = false;
      else if (kind === 'socket') state.socket = {};
      else if (kind === 'ttl') now = replies.open.expiresAtMs;
      else if (kind === 'asset-ttl') now = Number(replies.imageAccess.remoteAsset.expiresAtMs);
      else generation++;
    },
  };
}

describe('capability → original source → real Range/AOTF/hash pipeline', () => {
  beforeEach(() => { files.clear(); directories.clear(); hook = async () => {}; vi.clearAllMocks(); });
  afterEach(() => { vi.restoreAllMocks(); vi.useRealTimers(); });

  it('returns only a verified private file, reuses that write-once lease and never reports display/approval', async () => {
    const h = harness(), { access, presentation } = await h.open();
    expect(Object.isFrozen(access.image)).toBe(true);
    const source = createTeamVisualOriginalSource(access, h.api);
    const [uri, same] = await Promise.all([source.load(), source.load()]);
    expect(uri).toMatch(/^file:\/\/\/cache\/team-visual-originals-v1\/[a-f0-9]{48}-\d+\/original.png$/);
    expect(uri).toBe(same); expect(files.get(uri)).toEqual(png);
    expect(h.fetchMock).toHaveBeenCalledOnce(); expect(getSize).toHaveBeenCalledOnce();
    expect(fsMock.writeAsStringAsync.mock.calls.filter(([path]) => path === uri)).toHaveLength(1);
    expect(presentation.observation()).toBeNull();
    expect(h.sent).toEqual(['team.visual_review.list', 'team.visual_review.open', 'team.visual_review.image_access']);
    expect(Object.keys(source)).toEqual(['load', 'assertCurrent', 'dispose']);
    await source.dispose(); expect(files.size).toBe(0); await expect(source.load()).rejects.toThrow();
  });

  it('rejects caller-forged or cloned capabilities before any file/network/key work', async () => {
    const h = harness(), { access } = await h.open();
    for (const fake of [{ ...access }, { image: access.image, withAsset: vi.fn(), assertCurrent: vi.fn() }]) {
      expect(() => createTeamVisualOriginalSource(fake as TeamVisualOriginalAccess, h.api)).toThrow();
    }
    expect(fsMock.makeDirectoryAsync).not.toHaveBeenCalled(); expect(h.fetchMock).not.toHaveBeenCalled();
  });

  it('accepts protocol JPEG originals through the same verified pipeline', async () => {
    const h = harness(jpeg, 'image/jpeg'), { access } = await h.open();
    const source = createTeamVisualOriginalSource(access, h.api), uri = await source.load();
    expect(uri.endsWith('/original.jpg')).toBe(true); expect(files.get(uri)).toEqual(jpeg);
    await source.dispose();
  });

  it('never trusts an old same-size verified cache or shares its presentation path', async () => {
    const h = harness(), { access } = await h.open();
    const asset = h.replies.imageAccess.remoteAsset as RemoteAssetRefV1;
    const cached = `file:///cache/mobile-assets-v1/${asset.assetId}-${asset.filename}`;
    files.set(cached, png.slice()); expect(await findCachedMobileAsset(asset)).toBe(cached);
    const corrupted = new Uint8Array(png.length).fill(7); files.set(cached, corrupted);
    const source = createTeamVisualOriginalSource(access, h.api), second = createTeamVisualOriginalSource(access, h.api);
    const uri = await source.load(), other = await second.load();
    expect(uri).not.toBe(other); expect(files.get(uri)).toEqual(png); expect(files.get(other)).toEqual(png);
    expect(h.fetchMock).toHaveBeenCalledTimes(2); expect(files.get(cached)).toEqual(corrupted);
    await source.dispose(); expect(files.get(other)).toEqual(png); expect(files.get(cached)).toEqual(corrupted);
    await second.dispose();
  });

  it.each(['account', 'workspace', 'socket', 'route', 'ttl', 'asset-ttl'])('refuses %s revocation before starting a load', async kind => {
    const h = harness(), { access } = await h.open(), source = createTeamVisualOriginalSource(access, h.api);
    h.revoke(kind); await expect(source.load()).rejects.toThrow();
    expect(h.fetchMock).not.toHaveBeenCalled(); expect(h.api.unprotectSecret).not.toHaveBeenCalled();
  });

  it.each(['mkdir-root', 'stat-owned', 'mkdir-owned', 'stat-cipher', 'ticket', 'fetch', 'body', 'write-cipher', 'read-cipher', 'key', 'write-original', 'stat-original', 'read-original', 'decode'])('fails closed after async %s and cleans only its own directory', async stage => {
    const h = harness(), { access } = await h.open(), source = createTeamVisualOriginalSource(access, h.api);
    files.set('file:///cache/unrelated-user-file', png.slice());
    let reached = false;
    hook = async step => { if (step === stage) { reached = true; h.revoke(); } };
    await expect(source.load()).rejects.toThrow(); expect(reached).toBe(true);
    expect([...files.keys()]).toEqual(['file:///cache/unrelated-user-file']);
    expect(h.api.downloadTicket).toHaveBeenCalledTimes(['mkdir-root', 'stat-owned', 'mkdir-owned', 'stat-cipher'].includes(stage) ? 0 : 1);
    await expect(source.load()).rejects.toThrow(); await source.dispose();
  });

  it.each(['cipher', 'plaintext', 'mime', 'dimensions', 'pixels', 'native-decode', 'readback', 'size'])('rejects bad %s identity without returning a URI', async kind => {
    const bytes = png.slice();
    if (kind === 'dimensions') new DataView(bytes.buffer).setUint32(16, 2);
    if (kind === 'pixels') { new DataView(bytes.buffer).setUint32(16, 16384); new DataView(bytes.buffer).setUint32(20, 16384); }
    const h = harness(bytes, kind === 'mime' ? 'image/jpeg' : 'image/png');
    if (kind === 'cipher') h.encrypted.bytes[h.encrypted.bytes.length - 1] ^= 1;
    if (kind === 'plaintext') {
      h.replies.open.images[0].sha256 = 'f'.repeat(64); h.replies.imageAccess.remoteAsset.plaintextSha256 = 'f'.repeat(64);
    }
    if (kind === 'native-decode') getSize.mockImplementationOnce((_uri, done) => done(2, 1));
    if (kind === 'readback' || kind === 'size') hook = async (stage, uri) => {
      if (stage === 'write-original') files.set(uri!, new Uint8Array(png.length + (kind === 'size' ? 1 : 0)).fill(5));
    };
    const { access } = await h.open(), source = createTeamVisualOriginalSource(access, h.api);
    await expect(source.load()).rejects.toThrow(); expect(files.size).toBe(0);
    expect(h.sent).not.toContain('team.visual_review.displayed');
  });

  it('refuses protocol byte/pixel budget excess before download', async () => {
    const h = harness(); h.replies.open.images[0].sizeBytes = 60 * 1024 * 1024 + 1;
    await expect(h.open()).rejects.toThrow(); expect(h.fetchMock).not.toHaveBeenCalled();
  });

  it('invalidates a yielded hashing/base64 step before the next network/key operation', async () => {
    const bytes = new Uint8Array(70_000); bytes.set(png);
    const h = harness(bytes), { access } = await h.open(), source = createTeamVisualOriginalSource(access, h.api);
    const set = globalThis.setTimeout;
    vi.spyOn(globalThis, 'setTimeout').mockImplementation(((callback: (...args: any[]) => void, ms?: number, ...args: any[]) =>
      set(() => { if (ms === 0) h.revoke('account'); callback(...args); }, ms)) as typeof setTimeout);
    await expect(source.load()).rejects.toThrow(); expect(h.api.unprotectSecret).not.toHaveBeenCalled(); expect(files.size).toBe(0);
  });

  it.each(['encode', 'decode', 'hash', 'decrypt'])('also fences the actual %s chunk yield', async operation => {
    let current = true;
    const guard = () => { if (!current) throw new Error('captured route invalid'); };
    const bytes = new Uint8Array(operation === 'decrypt' ? 4 * 1024 * 1024 + 1 : 70_000).fill(5);
    const encrypted = operation === 'decrypt' ? encryptAotfBytes(bytes, 'chunked', 'desktop_to_mobile', 'image/png') : null;
    const set = globalThis.setTimeout;
    vi.spyOn(globalThis, 'setTimeout').mockImplementation(((callback: (...args: any[]) => void, ms?: number, ...args: any[]) =>
      set(() => { if (ms === 0) current = false; callback(...args); }, ms)) as typeof setTimeout);
    const pending = operation === 'encode' ? encodeAssetBase64(bytes, guard)
      : operation === 'decode' ? decodeAssetBase64(Buffer.from(bytes).toString('base64'), guard)
      : operation === 'hash' ? hashAssetBytes(bytes, guard)
      : decryptAotfBytesAsync(encrypted!.bytes, 'chunked', 'desktop_to_mobile', 'image/png', encrypted!.key, guard);
    await expect(pending).rejects.toThrow('captured route invalid');
  });

  it('bounds native decode waiting and removes the undisplayed original', async () => {
    const h = harness(), { access } = await h.open(), source = createTeamVisualOriginalSource(access, h.api);
    let started!: () => void;
    const decoding = new Promise<void>(resolve => { started = resolve; });
    getSize.mockImplementationOnce(() => { started(); });
    // The deadline timer is installed immediately before getSize, so fake the
    // timer from the native-module import's preceding readback stage instead.
    hook = async stage => { if (stage === 'read-original') vi.useFakeTimers(); };
    const loading = source.load(), rejected = expect(loading).rejects.toThrow('设计原图解码超时');
    await decoding; await vi.advanceTimersByTimeAsync(15_001); await rejected;
    expect(files.size).toBe(0);
  });

  it('waits for an in-progress file write before disposing, preventing late resurrection', async () => {
    const h = harness(), { access } = await h.open(), source = createTeamVisualOriginalSource(access, h.api);
    let release!: () => void, started!: () => void;
    const entered = new Promise<void>(resolve => { started = resolve; });
    hook = async stage => { if (stage === 'write-original') { started(); await new Promise<void>(resolve => { release = resolve; }); } };
    const loading = source.load(); const rejected = expect(loading).rejects.toThrow();
    await entered; const disposal = source.dispose(); release(); await disposal; await rejected;
    expect(files.size).toBe(0); expect(getSize).not.toHaveBeenCalled();
  });

  it('does not overwrite or delete a pre-existing path collision', async () => {
    const h = harness(), { access } = await h.open();
    hook = async (stage, uri) => {
      if (stage === 'stat-owned') directories.add(uri!);
    };
    const source = createTeamVisualOriginalSource(access, h.api);
    await expect(source.load()).rejects.toThrow('directory exists');
    expect(fsMock.deleteAsync).not.toHaveBeenCalled(); expect(h.fetchMock).not.toHaveBeenCalled();
  });
});
