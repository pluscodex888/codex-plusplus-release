import { base64UrlToBytes, bytesToBase64Url } from '@codex-mobile/crypto';
import { sha256 } from '@noble/hashes/sha256';
import { bytesToHex } from '@noble/hashes/utils';

// File-sized strings must never become one enormous Hermes concatenation loop.
// Alignment preserves Base64 groups while bounding temporary strings and giving
// touch handlers, progress rendering and control-channel timers time to run.
const BYTE_BATCH = 48 * 1024;
const CHAR_BATCH = BYTE_BATCH / 3 * 4;
export const yieldAssetWork = (): Promise<void> => new Promise(resolve => setTimeout(resolve, 0));

/** Optional captured-route fence. Cleanup must run outside this helper so an
 * invalid route can still erase the operation's own transient bytes/files. */
export async function guardedAssetWork<T>(assertCurrent: () => void, work: () => Promise<T>): Promise<T> {
  assertCurrent();
  try { return await work(); }
  finally { assertCurrent(); }
}

const noGuard = () => {};

export async function encodeAssetBase64(bytes: Uint8Array, assertCurrent = noGuard): Promise<string> {
  assertCurrent();
  const parts: string[] = [];
  for (let offset = 0; offset < bytes.length; offset += BYTE_BATCH) {
    const raw = bytesToBase64Url(bytes.subarray(offset, offset + BYTE_BATCH))
      .replace(/-/g, '+').replace(/_/g, '/');
    parts.push(raw);
    if (offset + BYTE_BATCH < bytes.length) await guardedAssetWork(assertCurrent, yieldAssetWork);
  }
  const padding = (3 - bytes.length % 3) % 3;
  return parts.join('') + '='.repeat(padding);
}

export async function decodeAssetBase64(encoded: string, assertCurrent = noGuard): Promise<Uint8Array> {
  assertCurrent();
  let length = encoded.length;
  while (length > 0 && encoded[length - 1] === '=') length--;
  if (length % 4 === 1) throw new Error('Invalid base64url length');
  const output = new Uint8Array(Math.floor(length * 3 / 4));
  for (let offset = 0; offset < length; offset += CHAR_BATCH) {
    const part = encoded.slice(offset, Math.min(length, offset + CHAR_BATCH));
    if (/[^A-Za-z0-9+/_-]/.test(part)) throw new Error('Invalid base64url character');
    const chunk = base64UrlToBytes(part);
    output.set(chunk, offset / 4 * 3);
    if (offset + CHAR_BATCH < length) await guardedAssetWork(assertCurrent, yieldAssetWork);
  }
  return output;
}

export async function hashAssetBytes(bytes: Uint8Array, assertCurrent = noGuard): Promise<string> {
  assertCurrent();
  const hash = sha256.create();
  try {
    for (let offset = 0; offset < bytes.length; offset += BYTE_BATCH) {
      hash.update(bytes.subarray(offset, offset + BYTE_BATCH));
      if (offset + BYTE_BATCH < bytes.length) await guardedAssetWork(assertCurrent, yieldAssetWork);
    }
    return bytesToHex(hash.digest());
  } finally {
    hash.destroy();
  }
}
