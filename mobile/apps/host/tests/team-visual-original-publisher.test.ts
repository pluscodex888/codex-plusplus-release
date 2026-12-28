import { createHash, randomBytes } from 'node:crypto';
import * as fs from 'node:fs/promises';
import * as path from 'node:path';
import { Agent } from 'undici';
import { PNG } from 'pngjs';
import jpeg from 'jpeg-js';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TeamVisualReviewRemoteAssetSchema } from '@codex-mobile/protocol';
import { HostTeamVisualOriginalPublisherV1, type TeamVisualOriginalPublishInputV1 } from '../src/assets/team-visual-original-publisher.js';
import * as aotf from '../src/assets/aotf.js';

const TEMP_ROOT = 'D:/team-scratch/mobile-visual-publisher-tests';
const directories: string[] = [];
afterEach(async () => {
  vi.restoreAllMocks();
  vi.useRealTimers();
  for (const directory of directories.splice(0)) {
    if (!path.resolve(directory).startsWith(path.resolve(TEMP_ROOT) + path.sep)) throw new Error('Unexpected test path');
    await fs.rm(directory, { recursive: true, force: true });
  }
});
const sha = (bytes: Buffer) => createHash('sha256').update(bytes).digest('hex');
const stages = ['auth-1', 'auth-2', 'init-fetch', 'init-text', 'auth-3', 'put-fetch', 'put-cancel',
  'auth-4', 'complete-fetch', 'complete-text', 'auth-5'] as const;

function fixture(format: 'png' | 'jpeg' | 'large-png' = 'png') {
  const width = format === 'large-png' ? 1024 : 2, height = format === 'large-png' ? 1024 : 3;
  const png = new PNG({ width, height });
  if (format === 'large-png') randomBytes(png.data.length).copy(png.data);
  else png.data.fill(123);
  const bytes = format === 'jpeg' ? Buffer.from(jpeg.encode({ data: png.data, width, height }, 90).data) : PNG.sync.write(png);
  const mimeType = format === 'jpeg' ? 'image/jpeg' : 'image/png';
  let currentTime = 1_000;
  let current = true;
  let authorizationCalls = 0;
  const events: string[] = [];
  const calls: { url: string; init: RequestInit & { dispatcher?: unknown } }[] = [];
  const keys: string[] = [];
  let uploaded = Buffer.alloc(0);
  let uploadBody: Buffer | undefined;
  const authorization = { siteBaseURL: 'https://answer.test', accessToken: 'test-token', answerUserId: 'owner-1', authGeneration: '1' };
  const grant: Record<string, unknown> = { assetId: 'visual-asset-1', uploadUrl: 'https://oss.test/object', requiredHeaders: { 'x-test': 'signed' }, expiresAtMs: '20000', completeToken: 'complete-test' };
  const completed = { createdAtMs: '1000', expiresAtMs: '60000' };
  let hook: (stage: string) => void | Promise<void> = () => {};
  const event = async (stage: string) => { events.push(stage); await hook(stage); };
  const json = (stage: string, value: unknown, status = 200) => {
    const response = new Response(JSON.stringify(value), { status });
    const read = response.text.bind(response);
    response.text = async () => { await event(stage); return read(); };
    return response;
  };
  const fetchImpl = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init! });
    if (init?.method === 'PUT') {
      uploadBody = init.body as Buffer;
      uploaded = Buffer.from(uploadBody);
      await event('put-fetch');
      return new Response(new ReadableStream({ cancel: () => event('put-cancel') }));
    }
    if (String(url).endsWith('/complete')) {
      await event('complete-fetch');
      return json('complete-text', completed);
    }
    await event('init-fetch');
    return json('init-text', grant);
  });
  const getAuthorization = vi.fn(async () => {
    await event(`auth-${++authorizationCalls}`);
    return { ...authorization };
  });
  const protectAssetSecret = vi.fn((_session: string, _connection: string, context: string, value: string) => {
    events.push(context.startsWith('asset-key:') ? 'protect-key' : 'protect-filename');
    if (context.startsWith('asset-key:')) keys.push(value);
    return 'wrapped-for-captured-route';
  });
  const publisher = new HostTeamVisualOriginalPublisherV1({
    authorization: { getAuthorization }, routeCodec: { protectAssetSecret }, fetchImpl: fetchImpl as typeof fetch,
    now: () => currentTime,
  });
  const input: TeamVisualOriginalPublishInputV1 = {
    plaintext: bytes, image: { imageId: 'image-1', sha256: sha(bytes), sizeBytes: bytes.length, mimeType, widthPx: width, heightPx: height },
    threadId: 'thread-1', reviewSessionId: '10000000-0000-4000-8000-000000000001', expiresAtMs: 10_000,
    context: { terminalId: 'device-1', routeSessionId: 'route-1', routeConnectionId: 'connection-1', mobileClientInstanceId: 'mobile-1',
      desktopBindId: 'bind-1', connectionEpoch: '1', ownershipRevision: '1', localControlPolicyRevision: '1', authorizationProfile: 'read_write',
      routeAuthorizationExpiresAtMs: '30000', e2eSequence: '1', rpcId: 'rpc-1', deadlineAtMs: '15000' },
    assertCurrent() { if (!current) throw Object.assign(new Error('ROUTE_REVOKED'), { code: 'ROUTE_REVOKED' }); },
  };
  return { publisher, input, bytes, events, calls, grant, completed, authorization, getAuthorization, protectAssetSecret, fetchImpl, keys,
    setHook(value: typeof hook) { hook = value; }, revoke() { current = false; }, setTime(value: number) { currentTime = value; },
    get uploaded() { return uploaded; }, get uploadBody() { return uploadBody; } };
}

describe('Host team visual original publisher: actual broker and AOTF', () => {
  it.each(['png', 'jpeg', 'large-png'] as const)('uploads unchanged %s, verifies it with the real AOTF decoder, and wipes owned buffers', async format => {
    const f = fixture(format);
    const encrypt = vi.spyOn(aotf, 'encryptAotfBytesV1');
    const original = Buffer.from(f.bytes);
    const result = await f.publisher.publish(f.input);
    expect(TeamVisualReviewRemoteAssetSchema.parse(result)).toEqual(result);
    expect(f.calls.map(c => c.init.method)).toEqual(['POST', 'PUT', 'POST']);
    const initiate = JSON.parse(f.calls[0].init.body as string);
    expect(initiate).toMatchObject({ plaintextSha256: sha(original), plaintextSize: String(original.length), mediaTypeClass: 'image', ownerRevision: '1', threadId: 'thread-1' });
    expect(initiate).not.toHaveProperty('transferProtocol');
    expect(f.calls[1].init).toMatchObject({ headers: { 'x-test': 'signed' }, redirect: 'error' });
    expect(f.calls[1].init.dispatcher).toBeInstanceOf(Agent);
    expect(f.calls[0].init.dispatcher).toBeUndefined();
    expect(f.calls.every(c => c.init.signal instanceof AbortSignal && c.init.redirect === 'error')).toBe(true);
    expect(f.keys).toHaveLength(1);
    expect(f.protectAssetSecret.mock.calls.at(-1)?.slice(0, 3)).toEqual(['route-1', 'connection-1', 'asset-key:visual-asset-1:desktop_to_mobile']);
    expect(result).toMatchObject({ mediaType: f.input.image.mimeType, expiresAtMs: '10000', plaintextSha256: sha(original), binding: { deviceId: 'device-1', threadId: 'thread-1', ownerRevision: '1' } });
    if (format === 'large-png') expect(original.length).toBeGreaterThan(4 * 1024 * 1024);
    // Buffer.equals compares all bytes without the matcher enumerating
    // millions of numeric object properties for the multi-chunk fixture.
    expect(f.bytes.equals(original)).toBe(true);
    expect(f.uploadBody?.every(byte => byte === 0)).toBe(true);
    expect(encrypt).toHaveBeenCalledTimes(1);
    expect(encrypt.mock.calls[0][0].plaintext.every(byte => byte === 0)).toBe(true);
    expect(encrypt.mock.results[0].value.key.every((byte: number) => byte === 0)).toBe(true);
    await fs.mkdir(TEMP_ROOT, { recursive: true });
    const directory = await fs.mkdtemp(path.join(TEMP_ROOT, 'aotf-'));
    directories.push(directory);
    const cipher = path.join(directory, 'input.aotf'), plain = path.join(directory, 'output.png');
    await fs.writeFile(cipher, f.uploaded);
    const key = Buffer.from(f.keys[0], 'base64url');
    try {
      await aotf.decryptAotfFileV1({ ciphertextPath: cipher, plaintextPartPath: plain, assetId: result.assetId, direction: 'desktop_to_mobile',
        mediaType: result.mediaType, key, expectedChunkSize: result.encryption.chunkSize, expectedPlaintextSize: original.length, expectedPlaintextSha256: sha(original) });
      expect((await fs.readFile(plain)).equals(original)).toBe(true);
    } finally { key.fill(0); }
  });

  it.each(stages)('stops after route revocation at %s', async stage => {
    const f = fixture();
    f.setHook(at => { if (at === stage) f.revoke(); });
    await expect(f.publisher.publish(f.input)).rejects.toMatchObject({ code: 'ROUTE_REVOKED' });
    expect(f.events.at(-1)).toBe(stage);
    expect(f.keys).toHaveLength(0);
    if (f.uploadBody) expect(f.uploadBody.every(byte => byte === 0)).toBe(true);
  });

  it.each(stages)('stops after review expiry at %s', async stage => {
    const f = fixture();
    f.setHook(at => { if (at === stage) f.setTime(10_000); });
    await expect(f.publisher.publish(f.input)).rejects.toMatchObject({ code: 'TEAM_VISUAL_ORIGINAL_EXPIRED' });
    expect(f.events.at(-1)).toBe(stage);
    expect(f.keys).toHaveLength(0);
  });

  it.each(['siteBaseURL', 'accessToken', 'answerUserId', 'authGeneration'] as const)('pins authorization field %s without refresh', async field => {
    const f = fixture();
    f.setHook(at => { if (at === 'auth-3') f.authorization[field] += '-changed'; });
    await expect(f.publisher.publish(f.input)).rejects.toMatchObject({ code: 'AUTHORIZATION_CHANGED' });
    expect(f.calls).toHaveLength(1);
    expect(f.keys).toHaveLength(0);
  });

  it('fails closed on authorization.get failure, preserving caller-owned bytes and snapshot', async () => {
    const f = fixture();
    const original = Buffer.from(f.bytes);
    f.setHook(at => { if (at === 'auth-3') throw Object.assign(new Error('AUTHORIZATION_UNAVAILABLE'), { code: 'AUTHORIZATION_UNAVAILABLE' }); });
    await expect(f.publisher.publish(f.input)).rejects.toMatchObject({ code: 'AUTHORIZATION_UNAVAILABLE' });
    expect(f.calls).toHaveLength(1);
    expect(f.bytes).toEqual(original);
    expect(f.authorization.accessToken).toBe('test-token');
  });

  it('copies bytes and captures route, image and review fields before the first await', async () => {
    const f = fixture();
    const originalSha = f.input.image.sha256;
    f.setHook(at => {
      if (at === 'auth-1') {
        f.bytes.fill(0); f.input.image.sha256 = '0'.repeat(64); f.input.image.mimeType = 'image/jpeg';
        f.input.context.routeConnectionId = 'new-connection'; f.input.context.ownershipRevision = '99';
        f.input.threadId = 'new-thread'; f.input.expiresAtMs = 99_000;
      }
    });
    const result = await f.publisher.publish(f.input);
    expect(result).toMatchObject({ plaintextSha256: originalSha, mediaType: 'image/png', expiresAtMs: '10000', binding: { threadId: 'thread-1', ownerRevision: '1' } });
    expect(f.protectAssetSecret.mock.calls.every(call => call[1] === 'connection-1')).toBe(true);
  });

  it.each(['sha', 'size', 'dimensions', 'format', 'review', 'deadline'])('rejects invalid %s before authorization or network', async kind => {
    const f = fixture();
    if (kind === 'sha') f.input.image.sha256 = '0'.repeat(64);
    if (kind === 'size') f.input.image.sizeBytes++;
    if (kind === 'dimensions') f.input.image.widthPx = 16385;
    if (kind === 'format') (f.input.image as { mimeType: string }).mimeType = 'image/webp';
    if (kind === 'review') f.input.reviewSessionId = 'invalid';
    if (kind === 'deadline') f.input.context.deadlineAtMs = '9007199254740992';
    await expect(f.publisher.publish(f.input)).rejects.toThrow();
    expect(f.getAuthorization).not.toHaveBeenCalled();
    expect(f.calls).toHaveLength(0);
  });

  it.each(['expiresAtMs', 'routeAuthorizationExpiresAtMs', 'deadlineAtMs'])('enforces initial %s expiry', async field => {
    const f = fixture();
    if (field === 'expiresAtMs') f.input.expiresAtMs = 1_000;
    else f.input.context[field as 'deadlineAtMs' | 'routeAuthorizationExpiresAtMs'] = '1000';
    await expect(f.publisher.publish(f.input)).rejects.toMatchObject({ code: 'TEAM_VISUAL_ORIGINAL_EXPIRED' });
    expect(f.calls).toHaveLength(0);
  });

  it.each(['multipart', 'expired', 'http'])('rejects an unusable %s grant before uploading', async kind => {
    const f = fixture();
    if (kind === 'multipart') Object.assign(f.grant, { transferProtocol: 's3-multipart-v1', partSize: '65536', parts: [{ partNumber: 1, uploadUrl: 'https://oss.test/part', requiredHeaders: {} }], completedParts: [] });
    if (kind === 'expired') f.grant.expiresAtMs = '1000';
    if (kind === 'http') f.grant.uploadUrl = 'http://oss.test/object';
    await expect(f.publisher.publish(f.input)).rejects.toThrow();
    expect(f.calls).toHaveLength(1);
    expect(f.keys).toHaveLength(0);
  });

  it('does not retry a failed PUT, report completion or wrap a key', async () => {
    const f = fixture();
    f.fetchImpl.mockImplementationOnce(async () => new Response(JSON.stringify(f.grant)))
      .mockImplementationOnce(async () => new Response('object store unavailable', { status: 503 }));
    await expect(f.publisher.publish(f.input)).rejects.toMatchObject({ code: 'ASSET_UPLOAD_FAILED' });
    expect(f.fetchImpl).toHaveBeenCalledTimes(2);
    expect(f.keys).toHaveLength(0);
  });

  it('rejects an expired completed object and never wraps its key', async () => {
    const f = fixture(); f.completed.expiresAtMs = '1000';
    await expect(f.publisher.publish(f.input)).rejects.toMatchObject({ code: 'TEAM_VISUAL_ORIGINAL_EXPIRED' });
    expect(f.keys).toHaveLength(0);
  });

  it('allocates a new object identity for each publication instead of reusing old ciphertext', async () => {
    const f = fixture();
    await f.publisher.publish(f.input);
    await f.publisher.publish(f.input);
    const ids = f.calls.filter(c => c.url.endsWith('/uploads')).map(c => JSON.parse(c.init.body as string).idempotencyKey);
    expect(ids).toHaveLength(2); expect(ids[0]).not.toBe(ids[1]); expect(f.keys[0]).not.toBe(f.keys[1]);
  });

  it.each(['cancel', 'total-timeout'])('settles a non-cooperative fetch on %s and fences its late response', async mode => {
    vi.useFakeTimers();
    const f = fixture();
    const controller = new AbortController(); f.input.signal = controller.signal;
    f.input.expiresAtMs = 500_000; f.input.context.routeAuthorizationExpiresAtMs = '500000'; f.input.context.deadlineAtMs = '500000';
    let entered!: () => void, release!: () => void;
    const started = new Promise<void>(resolve => { entered = resolve; });
    const pending = new Promise<void>(resolve => { release = resolve; });
    f.setHook(at => { if (at === 'init-fetch') { entered(); return pending; } return undefined; });
    const outcome = f.publisher.publish(f.input).then(value => ({ value }), error => ({ error }));
    await started;
    if (mode === 'cancel') controller.abort();
    else await vi.advanceTimersByTimeAsync(120_000);
    expect(await outcome).toMatchObject({ error: { code: 'TEAM_VISUAL_ORIGINAL_CANCELLED' } });
    release();
    await Promise.resolve(); await Promise.resolve();
    expect(f.calls).toHaveLength(1); expect(f.keys).toHaveLength(0);
    expect(f.events).not.toContain('init-text');
  });
});
