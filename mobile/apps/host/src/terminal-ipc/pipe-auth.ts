import { createHmac, timingSafeEqual } from 'node:crypto';
import type { Duplex } from 'node:stream';
import { encodeLengthPrefixed, LengthPrefixedFrameReader } from './framing.js';

export type PipeAuthDomain =
  | 'mobilecodex/terminal-route-v1'
  | 'mobilecodex/desktop-runtime-ipc-v1'
  | 'mobilecodex/answer-authorization-ipc-v1';

export interface PipeCapabilityV1 {
  pipePath: string;
  generation: bigint;
  bootstrapSecret: Uint8Array;
}

interface PipeChallengeV1 {
  v: 1;
  type: 'challenge';
  nonce: string;
  proof: string;
}

interface PipeProofV1 {
  v: 1;
  type: 'proof';
  generation: string;
  proof: string;
}

function base64Url(bytes: Uint8Array): string {
  return Buffer.from(bytes).toString('base64url');
}

function decodeBase64Url(value: string): Buffer {
  if (!/^[A-Za-z0-9_-]+$/.test(value)) throw new Error('Invalid bootstrap nonce');
  return Buffer.from(value, 'base64url');
}

export function createPipeProofV1(
  capability: PipeCapabilityV1,
  domain: PipeAuthDomain,
  challengeNonce: Uint8Array,
): Buffer {
  return createHmac('sha256', capability.bootstrapSecret)
    .update(domain)
    .update('\0')
    .update(capability.generation.toString(10))
    .update('\0')
    .update('client')
    .update('\0')
    .update(challengeNonce)
    .digest();
}

export function createPipeServerProofV1(
  capability: PipeCapabilityV1,
  domain: PipeAuthDomain,
  challengeNonce: Uint8Array,
): Buffer {
  return createHmac('sha256', capability.bootstrapSecret)
    .update(domain)
    .update('\0')
    .update(capability.generation.toString(10))
    .update('\0')
    .update('server')
    .update('\0')
    .update(challengeNonce)
    .digest();
}

/**
 * The pipe server owns the random name and ACL, then proves liveness with a
 * random challenge. The secret is supplied in process memory and is never put
 * in a command line or log.
 */
export async function authenticatePipeClientV1(
  stream: Duplex,
  capability: PipeCapabilityV1,
  domain: PipeAuthDomain,
  timeoutMs = 5_000,
): Promise<Buffer[]> {
  if (capability.bootstrapSecret.byteLength < 32) {
    throw new Error('Pipe bootstrap capability is invalid');
  }

  return new Promise<Buffer[]>((resolve, reject) => {
    const reader = new LengthPrefixedFrameReader(4_096);
    const timer = setTimeout(() => fail(new Error('Pipe bootstrap timed out')), timeoutMs);
    timer.unref?.();

    const cleanup = () => {
      clearTimeout(timer);
      stream.off('data', onData);
      stream.off('error', fail);
      stream.off('close', onClose);
      reader.removeAllListeners();
    };
    const fail = (error: unknown) => {
      cleanup();
      reject(error instanceof Error ? error : new Error(String(error)));
    };
    const onClose = () => fail(new Error('Pipe closed during bootstrap'));
    const onData = (chunk: Buffer) => reader.push(chunk);

    reader.once('frameError', fail);
    reader.once('frame', (frame: Buffer) => {
      try {
        const challenge = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(frame)) as PipeChallengeV1;
        if (!challenge || challenge.v !== 1 || challenge.type !== 'challenge'
          || typeof challenge.nonce !== 'string'
          || typeof challenge.proof !== 'string'
          || Object.keys(challenge).sort().join(',') !== 'nonce,proof,type,v') {
          throw new Error('Pipe bootstrap challenge is invalid');
        }
        const nonce = decodeBase64Url(challenge.nonce);
        if (nonce.byteLength !== 32) throw new Error('Pipe bootstrap challenge is invalid');
        const serverProof = decodeBase64Url(challenge.proof);
        const expectedServerProof = createPipeServerProofV1(capability, domain, nonce);
        if (serverProof.byteLength !== expectedServerProof.byteLength
          || !timingSafeEqual(serverProof, expectedServerProof)) {
          throw new Error('Pipe bootstrap server proof is invalid');
        }
        const proof = createPipeProofV1(capability, domain, nonce);
        const response: PipeProofV1 = {
          v: 1,
          type: 'proof',
          generation: capability.generation.toString(10),
          proof: base64Url(proof),
        };
        stream.write(encodeLengthPrefixed(Buffer.from(JSON.stringify(response), 'utf8')), error => {
          if (error) {
            fail(error);
            return;
          }
          cleanup();
          resolve([]);
        });
      } catch (error) {
        fail(error);
      }
    });

    stream.on('data', onData);
    stream.once('error', fail);
    stream.once('close', onClose);
  });
}

export function verifyPipeProofV1(
  capability: PipeCapabilityV1,
  domain: PipeAuthDomain,
  nonce: Uint8Array,
  proof: Uint8Array,
): boolean {
  const expected = createPipeProofV1(capability, domain, nonce);
  return proof.byteLength === expected.byteLength && timingSafeEqual(proof, expected);
}
