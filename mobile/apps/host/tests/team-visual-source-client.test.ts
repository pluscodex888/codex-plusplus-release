import { createHash } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import { TeamVisualSourceClient, type TeamVisualSourceMethod } from '../src/terminal-ipc/team-visual-source-client.js';

const scope = { expectedRuntimeInstanceId: '11111111-1111-4111-8111-111111111111', expectedAppServerInstanceId: '22222222-2222-4222-8222-222222222222', threadId: 'thread1' };
const leaseId = '33333333-3333-4333-8333-333333333333', galleryId = '44444444-4444-4444-8444-444444444444';
const sha = (b: string | Buffer) => createHash('sha256').update(b).digest('hex');
const id = (c: string) => c.repeat(32);
function fixture(size = 262145, cleanup = false) {
  const bytes = Buffer.alloc(size, 65), calls: { method: TeamVisualSourceMethod; params: Record<string, unknown> }[] = [];
  let now = 100000, valid = true, hostValid = true;
  const display = { runId: id('a'), projectId: id('b'), teamId: '11', threadId: scope.threadId, workspaceId: 'workspace1', workspaceEpoch: 'epoch1', clientInstanceId: 'current-client' };
  const source = { runId: id('c'), projectId: display.projectId, sessionId: 'historic-thread', teamId: '11', configSnapshotDigest: sha('config'), clientInstanceId: 'historic-client', workspaceId: display.workspaceId, workspaceEpoch: display.workspaceEpoch, inputSnapshotId: id('d'), goalAnchorDigest: sha('goal') };
  const manifest = '{"fixture":"trusted IPC producer has verified the original manifest"}';
  const row = { candidateId: id('e'), baselineId: 'baseline', revision: 1, createdAt: 42, rawSHA256: sha(manifest), digest: sha('canonical'), source };
  const image = { imageId: 'image1', sha256: sha(bytes), sizeBytes: bytes.length, mimeType: 'image/png', widthPx: 100, heightPx: 100 };
  const candidate = { candidate_id: row.candidateId, run_id: source.runId, baseline_id: row.baselineId, revision: row.revision, input_snapshot_id: source.inputSnapshotId, raw_sha256: row.rawSHA256, digest: row.digest, proof_state: 'requires_trusted_source', manifest_raw: manifest, created_at: row.createdAt };
  let mutate: (method: TeamVisualSourceMethod, reply: Record<string, any>) => void = () => {};
  let after: (method: TeamVisualSourceMethod) => void = () => {};
  let during: (method: TeamVisualSourceMethod) => Promise<void> = async () => {};
  const client = new TeamVisualSourceClient({ scope, now: () => now, assertCurrent: () => { if (!valid) throw new Error('STALE_ROUTE'); },
    ...(cleanup ? { assertCleanupCurrent: () => { if (!hostValid) throw new Error('STALE_HOST'); } } : {}),
    async call(method, params) {
      calls.push({ method, params }); await during(method);
      let reply: Record<string, any>;
      const common = { threadId: scope.threadId, leaseId };
      if (method === 'team.visual_source.list') reply = { schema: 'team-visual-source-list/v1', ...common, expiresAtMs: 400000, display, candidates: [row], nextCandidateId: '' };
      else if (method === 'team.visual_source.prepare') reply = { schema: 'team-visual-source-prepare/v1', ...common, expiresAtMs: 400000, galleryId, display, source, candidate, images: [image] };
      else if (method === 'team.visual_source.metadata') reply = { schema: 'team-visual-source-metadata/v1', ...common, expiresAtMs: 400000, galleryId, display, source, candidate, images: [image] };
      else if (method === 'team.visual_source.close') reply = { schema: 'team-visual-source-close/v1', ...common, closed: true };
      else {
        const offset = Number(params.offset), end = Math.min(offset + 262144, bytes.length), chunk = bytes.subarray(offset, end);
        reply = { schema: 'team-visual-source-read/v1', ...common, galleryId, imageId: image.imageId, offset,
          nextOffset: end === bytes.length ? null : end, sizeBytes: bytes.length, sha256: image.sha256, chunkSHA256: sha(chunk), dataBase64: chunk.toString('base64') };
      }
      reply = structuredClone(reply); mutate(method, reply); after(method); return reply;
    },
  });
  return { client, calls, bytes, image, row, candidate, setMutate: (fn: typeof mutate) => { mutate = fn; }, setAfter: (fn: typeof after) => { after = fn; }, setDuring: (fn: typeof during) => { during = fn; }, expire: () => { now = 400000; }, invalidate: () => { valid = false; }, invalidateHost: () => { hostValid = false; } };
}
async function prepare(f: ReturnType<typeof fixture>) {
  const page = await f.client.list(); return f.client.prepare(page.candidates[0]);
}

describe('trusted Windows visual original source consumer', () => {
  it('captures verified metadata without claiming original bytes, then reads the same ordered original', async () => {
    const f = fixture(), page = await f.client.list();
    const metadata = await f.client.prepareMetadata(page.candidates[0]);
    expect(metadata.galleryId).toBe(galleryId);
    expect(f.calls.map(c => c.method)).toEqual(['team.visual_source.list', 'team.visual_source.metadata']);
    const bytes = await f.client.readOriginal('image1'); expect(bytes.equals(f.bytes)).toBe(true); bytes.fill(0);
    expect(f.calls.filter(c => c.method.endsWith('.read')).map(c => c.params.offset)).toEqual([0, 262144]);
  });
  it.each(['missing-file', 'invalid-chunk'])('latches %s without invalidating live metadata or retrying bytes', async fault => {
    const f = fixture(), page = await f.client.list(); await f.client.prepareMetadata(page.candidates[0]);
    f.setMutate((method, reply) => {
      if (method !== 'team.visual_source.read') return;
      if (fault === 'missing-file') throw Object.assign(new Error('ORIGINAL_MISSING'), { code: 'VISUAL_ORIGINALS_UNAVAILABLE' });
      reply.chunkSHA256 = sha('changed');
    });
    await expect(f.client.readOriginal('image1')).rejects.toThrow();
    const count = f.calls.length; f.setMutate(() => {});
    expect(() => f.client.assertCurrent()).not.toThrow();
    await expect(f.client.readOriginal('image1')).rejects.toThrow(); expect(f.calls).toHaveLength(count);
    f.invalidate(); expect(() => f.client.assertCurrent()).toThrow('STALE_ROUTE');
  });
  it.each(['unknown-error', 'gallery-identity'])('closes the whole metadata lease for %s', async fault => {
    const f = fixture(), page = await f.client.list(); await f.client.prepareMetadata(page.candidates[0]);
    f.setMutate((method, reply) => {
      if (method !== 'team.visual_source.read') return;
      if (fault === 'unknown-error') throw new Error('unclassified failure');
      reply.galleryId = leaseId;
    });
    await expect(f.client.readOriginal('image1')).rejects.toThrow();
    expect(() => f.client.assertCurrent()).toThrow();
    expect(f.calls.at(-1)?.method).toBe('team.visual_source.close');
  });
  it.each(['schema', 'manifest', 'workspace', 'duplicate-image', 'expiry'])('never opens malformed metadata: %s', async fault => {
    const f = fixture(), page = await f.client.list();
    f.setMutate((method, reply) => {
      if (method !== 'team.visual_source.metadata') return;
      if (fault === 'schema') reply.schema = 'team-visual-source-prepare/v1';
      else if (fault === 'manifest') reply.candidate.manifest_raw += ' ';
      else if (fault === 'workspace') reply.source.workspaceEpoch = 'different';
      else if (fault === 'duplicate-image') reply.images.push(reply.images[0]);
      else reply.expiresAtMs++;
    });
    await expect(f.client.prepareMetadata(page.candidates[0])).rejects.toThrow();
    expect(f.calls.some(c => c.method.endsWith('.read'))).toBe(false);
  });
  it('only permits captured-lease cleanup after mobile route loss', async () => {
    const f = fixture(76, true); await prepare(f); f.invalidate();
    await expect(f.client.readOriginal('image1')).rejects.toThrow('STALE_ROUTE');
    await f.client.close();
    expect(f.calls.at(-1)).toEqual({ method: 'team.visual_source.close', params: { ...scope, leaseId } });
  });
  it('does not migrate cleanup to a different Host generation', async () => {
    const f = fixture(76, true); await prepare(f); f.invalidate(); f.invalidateHost();
    const count = f.calls.length;
    await expect(f.client.close()).rejects.toThrow('STALE_HOST'); expect(f.calls).toHaveLength(count);
  });
  it('fingerprints only real current-directory objects, including private historical provenance', async () => {
    const f = fixture(76), page = await f.client.list();
    expect(f.client.candidateFingerprint(page.candidates[0])).toContain('historic-client');
    expect(() => f.client.candidateFingerprint({ ...page.candidates[0] })).toThrow();
    await f.client.list(); expect(() => f.client.candidateFingerprint(page.candidates[0])).toThrow();
  });
  it('preserves historic provenance, full original bytes and ordered IPC chunks without any filesystem path', async () => {
    const f = fixture(); const gallery = await prepare(f);
    expect(gallery.source.clientInstanceId).toBe('historic-client');
    expect(gallery.display.clientInstanceId).toBe('current-client');
    const actual = await f.client.readOriginal('image1'); expect(actual.equals(f.bytes)).toBe(true); actual.fill(0);
    expect(f.calls.filter(c => c.method.endsWith('.read')).map(c => c.params.offset)).toEqual([0, 262144]);
    expect(f.calls.every(c => c.params.threadId === scope.threadId && !('path' in c.params) && !('url' in c.params))).toBe(true);
    await f.client.close(); await f.client.close();
    expect(f.calls.filter(c => c.method.endsWith('.close'))).toHaveLength(1);
    await expect(f.client.readOriginal('image1')).rejects.toThrow();
  });
  it('accepts the existing 64 KiB manifest budget without a new 32 KiB cutoff', async () => {
    const f = fixture(76); const raw = ' '.repeat(40 * 1024) + '{}';
    f.candidate.manifest_raw = raw; f.candidate.raw_sha256 = sha(raw); f.row.rawSHA256 = sha(raw);
    expect((await prepare(f)).candidate.manifest_raw).toBe(raw);
  });
  it('rejects caller-created candidate objects and arbitrary image IDs before IPC', async () => {
    const f = fixture(); const page = await f.client.list();
    await expect(f.client.prepare({ ...page.candidates[0] })).rejects.toThrow(); expect(f.calls).toHaveLength(1);
    await f.client.prepare(page.candidates[0]); const before = f.calls.length;
    await expect(f.client.readOriginal('../private')).rejects.toThrow(); expect(f.calls).toHaveLength(before);
  });
  it.each(['thread', 'lease', 'gallery', 'offset', 'nextOffset', 'size', 'sha', 'chunkSHA', 'base64', 'path'])('rejects an inconsistent %s chunk', async fault => {
    const f = fixture(); await prepare(f);
    f.setMutate((method, r) => {
      if (!method.endsWith('.read')) return;
      if (fault === 'thread') r.threadId = 'other';
      else if (fault === 'lease') r.leaseId = galleryId;
      else if (fault === 'gallery') r.galleryId = leaseId;
      else if (fault === 'offset') r.offset = 1;
      else if (fault === 'nextOffset') r.nextOffset = null;
      else if (fault === 'size') r.sizeBytes++;
      else if (fault === 'sha') r.sha256 = sha('other');
      else if (fault === 'chunkSHA') r.chunkSHA256 = sha('other');
      else if (fault === 'base64') r.dataBase64 = r.dataBase64.slice(0, -1) + '\n';
      else r.path = 'C:/untrusted';
    });
    await expect(f.client.readOriginal('image1')).rejects.toMatchObject({ code: 'TEAM_VISUAL_SOURCE_INVALID' });
    expect(f.calls.filter(c => c.method.endsWith('.read'))).toHaveLength(1);
  });
  it('checks full image hash even when each chunk hash is valid', async () => {
    const f = fixture(76); await prepare(f);
    f.setMutate((method, r) => { if (method.endsWith('.read')) { const b = Buffer.alloc(76, 66); r.dataBase64 = b.toString('base64'); r.chunkSHA256 = sha(b); } });
    await expect(f.client.readOriginal('image1')).rejects.toThrow('TEAM_VISUAL_SOURCE_INVALID');
  });
  it.each(['route', 'expiry'])('stops immediately after %s changes during a chunk call', async fault => {
    const f = fixture(); await prepare(f);
    f.setAfter(method => { if (method.endsWith('.read')) { if (fault === 'route') f.invalidate(); else f.expire(); } });
    await expect(f.client.readOriginal('image1')).rejects.toThrow();
    expect(f.calls.filter(c => c.method.endsWith('.read'))).toHaveLength(1);
  });
  it.each(['workspace', 'manifest', 'images', 'expiry'])('rejects changed prepare %s', async fault => {
    const f = fixture();
    f.setMutate((method, r) => {
      if (!method.endsWith('.prepare')) return;
      if (fault === 'workspace') r.source.workspaceEpoch = 'other';
      else if (fault === 'manifest') r.candidate.manifest_raw += ' ';
      else if (fault === 'images') r.images.push(r.images[0]);
      else r.expiresAtMs++;
    });
    await expect(prepare(f)).rejects.toThrow();
    expect(f.calls.filter(c => c.method.endsWith('.read'))).toHaveLength(0);
  });
  it('rejects concurrent memory-heavy reads instead of duplicating the gallery budget', async () => {
    const f = fixture(); await prepare(f);
    let release!: () => void;
    const pending = new Promise<void>(resolve => { release = resolve; });
    f.setDuring(method => method.endsWith('.read') ? pending : Promise.resolve());
    const reading = f.client.readOriginal('image1');
    await expect(f.client.readOriginal('image1')).rejects.toThrow();
    release(); const actual = await reading; expect(actual.equals(f.bytes)).toBe(true); actual.fill(0);
  });
  it('invalidates an in-flight read on close and only closes the owned lease', async () => {
    const f = fixture(); await prepare(f);
    let release!: () => void;
    const pending = new Promise<void>(resolve => { release = resolve; });
    f.setDuring(method => method.endsWith('.read') ? pending : Promise.resolve());
    const reading = f.client.readOriginal('image1');
    await f.client.close(); release(); await expect(reading).rejects.toThrow();
    expect(f.calls.find(c => c.method.endsWith('.close'))?.params.leaseId).toBe(leaseId);
  });
  it('closes the late first-directory lease without exposing the canceled page', async () => {
    const f = fixture(); let release!: () => void;
    const pending = new Promise<void>(resolve => { release = resolve; });
    f.setDuring(method => method.endsWith('.list') ? pending : Promise.resolve());
    const listing = f.client.list();
    await f.client.close();
    expect(f.calls.filter(c => c.method.endsWith('.close'))).toHaveLength(0);
    release(); await expect(listing).rejects.toThrow();
    expect(f.calls.filter(c => c.method.endsWith('.close'))).toEqual([{ method: 'team.visual_source.close', params: { ...scope, leaseId } }]);
  });
});
