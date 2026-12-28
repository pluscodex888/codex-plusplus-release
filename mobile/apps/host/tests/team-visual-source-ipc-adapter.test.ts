import { Duplex, PassThrough } from 'node:stream';
import { finished } from 'node:stream/promises';
import { expect, it } from 'vitest';
import { DesktopRuntimeIpcAdapter } from '../src/terminal-ipc/desktop-runtime-ipc-adapter.js';
import { LengthPrefixedFrameReader, encodeLengthPrefixed } from '../src/terminal-ipc/framing.js';
import { createPipeServerProofV1 } from '../src/terminal-ipc/pipe-auth.js';

it('carries fixed private visual source and decision methods on the original authenticated runtime IPC session', async () => {
  const tx = new PassThrough(), rx = new PassThrough();
  const client = Duplex.from({ readable: rx, writable: tx }), server = Duplex.from({ readable: tx, writable: rx });
  const capability = { pipePath: '\\\\.\\pipe\\visual-source-fixture', generation: 7n, bootstrapSecret: Buffer.alloc(32, 0x31) };
  const nonce = Buffer.alloc(32, 0x32), reader = new LengthPrefixedFrameReader();
  const seen: any[] = []; let authenticated = false;
  server.on('data', chunk => reader.push(chunk));
  reader.on('frame', frame => {
    const value = JSON.parse(frame.toString('utf8'));
    if (!authenticated) { expect(value).toMatchObject({ v: 1, type: 'proof', generation: '7' }); authenticated = true; return; }
    seen.push(value);
    server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ schemaVersion: 1, type: 'response', ref: value.id, result: { method: value.method, params: value.params } }))));
  });
  server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ v: 1, type: 'challenge', nonce: nonce.toString('base64url'),
    proof: createPipeServerProofV1(capability, 'mobilecodex/desktop-runtime-ipc-v1', nonce).toString('base64url') }))));
  const adapter = new DesktopRuntimeIpcAdapter({ capability, hostClientInstanceId: '00000000-0000-4000-8000-000000000010', connector: async () => client });
  try {
    await adapter.start();
    const params = { expectedRuntimeInstanceId: '11111111-1111-4111-8111-111111111111', expectedAppServerInstanceId: '22222222-2222-4222-8222-222222222222', threadId: 'thread1', leaseId: '33333333-3333-4333-8333-333333333333' };
    for (const method of ['team.visual_source.list', 'team.visual_source.prepare', 'team.visual_source.metadata', 'team.visual_source.read', 'team.visual_source.close'] as const) {
      const extra = method.endsWith('.list') ? { afterCandidateId: '' } : method.endsWith('.prepare') || method.endsWith('.metadata') ? { candidateId: 'a'.repeat(32) }
        : method.endsWith('.read') ? { galleryId: '44444444-4444-4444-8444-444444444444', imageId: 'image1', offset: 0 } : {};
      const body = { ...params, ...extra };
      await expect(adapter.call(method, body, 1000)).resolves.toEqual({ method, params: body });
    }
    expect(seen.filter(r => r.method === 'session.open')).toHaveLength(1);
    expect(seen.filter(r => r.method.startsWith('team.visual_source.'))).toHaveLength(5);
    for (const method of ['team.visual_mobile.prepare_decision', 'team.visual_mobile.decide',
      'team.visual_mobile.decision_get', 'team.visual_mobile.decision_lookup', 'team.visual_mobile.decision_directory',
      'team.visual_mobile.prepare_revoke', 'team.visual_mobile.revoke', 'team.visual_mobile.decision_close'] as const) {
      // The transport must carry the exact payload; validation/signing belongs
      // to the dedicated consumer, never to a generic IPC signing endpoint.
      const body = { expectedRuntimeInstanceId: params.expectedRuntimeInstanceId,
        expectedAppServerInstanceId: params.expectedAppServerInstanceId, threadId: params.threadId };
      await expect(adapter.call(method, body, 1000)).resolves.toEqual({ method, params: body });
    }
    expect(seen.filter(r => r.method.startsWith('team.visual_mobile.'))).toHaveLength(8);
    await expect(adapter.call('arbitrary.file.read' as any, {}, 1000)).rejects.toThrow();
    await expect(adapter.call('team.visual_mobile.sign' as any, {}, 1000)).rejects.toThrow();
    expect(seen.some(r => r.method === 'arbitrary.file.read')).toBe(false);
    expect(seen.some(r => r.method === 'team.visual_mobile.sign')).toBe(false);
  } finally {
    // Observe both actual completions: forcing destroy() on Duplex.from while
    // its owned streams half-close manufactures an unhandled AbortError.
    await Promise.all([finished(client), finished(server), adapter.stop('host_stop').then(() => server.end())]);
  }
});
