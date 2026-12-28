import { gcm } from '@noble/ciphers/aes';
import { sha256 } from '@noble/hashes/sha256';
import { bytesToHex, utf8ToBytes } from '@noble/hashes/utils';
import { portableRandomBytes } from '../portable-crypto';
import { guardedAssetWork, yieldAssetWork } from './asset-bytes';

export const AOTF_CHUNK_SIZE = 4 * 1024 * 1024;
const MAGIC = Uint8Array.from([0x41, 0x4f, 0x54, 0x46, 0x01, 0, 0, 0]);
const HEADER_SIZE = 56;

export interface AotfEncryptedPayload {
  bytes: Uint8Array;
  plaintextSha256: string;
  ciphertextSha256: string;
  chunkSize: number;
  key: Uint8Array;
}

export function encryptedAotfSize(plaintextSize: number, chunkSize = AOTF_CHUNK_SIZE): number {
  const chunks = Math.max(1, Math.ceil(plaintextSize / chunkSize));
  return HEADER_SIZE + plaintextSize + chunks * 32;
}

export function encryptAotfBytes(
  plaintext: Uint8Array,
  assetId: string,
  direction: 'desktop_to_mobile' | 'mobile_to_desktop',
  mediaType: string,
  key = portableRandomBytes(32),
  chunkSize = AOTF_CHUNK_SIZE,
): AotfEncryptedPayload {
  if (key.length !== 32) throw new Error('文件解密凭据无效');
  const chunkCount = Math.max(1, Math.ceil(plaintext.length / chunkSize));
  const mediaDigest = sha256(utf8ToBytes(mediaType));
  const header = new Uint8Array(HEADER_SIZE);
  header.set(MAGIC, 0);
  writeU32(header, 8, chunkSize);
  writeU64(header, 12, plaintext.length);
  writeU32(header, 20, chunkCount);
  header.set(mediaDigest, 24);
  const parts: Uint8Array[] = [header];
  for (let index = 0; index < chunkCount; index += 1) {
    const start = index * chunkSize;
    const chunk = plaintext.slice(start, Math.min(plaintext.length, start + chunkSize));
    const nonce = portableRandomBytes(12);
    const aad = assetAad(assetId, direction, index, plaintext.length, mediaDigest);
    const ciphertext = gcm(key, nonce, aad).encrypt(chunk);
    const frame = new Uint8Array(16 + ciphertext.length);
    frame.set(nonce, 0);
    writeU32(frame, 12, chunk.length);
    frame.set(ciphertext, 16);
    parts.push(frame);
  }
  const bytes = concat(parts);
  return {
    bytes,
    plaintextSha256: bytesToHex(sha256(plaintext)),
    ciphertextSha256: bytesToHex(sha256(bytes)),
    chunkSize,
    key,
  };
}

export function decryptAotfBytes(
  ...args: Parameters<typeof decryptAotfSteps>
): Uint8Array {
  const steps = decryptAotfSteps(...args);
  let step = steps.next();
  while (!step.done) step = steps.next();
  return step.value;
}

export async function decryptAotfBytesAsync(
  ...args: [...Parameters<typeof decryptAotfSteps>, assertCurrent?: () => void]
): Promise<Uint8Array> {
  const [payload, assetId, direction, mediaType, key, assertCurrent = () => {}] = args;
  assertCurrent();
  const steps = decryptAotfSteps(payload, assetId, direction, mediaType, key);
  let step = steps.next();
  while (!step.done) {
    await guardedAssetWork(assertCurrent, yieldAssetWork);
    step = steps.next();
  }
  return step.value;
}

function* decryptAotfSteps(
  payload: Uint8Array,
  assetId: string,
  direction: 'desktop_to_mobile' | 'mobile_to_desktop',
  mediaType: string,
  key: Uint8Array,
): Generator<void, Uint8Array, void> {
  if (payload.length < HEADER_SIZE || !MAGIC.every((value, index) => payload[index] === value)) {
    throw new Error('文件格式无效');
  }
  const chunkSize = readU32(payload, 8);
  const plaintextSize = readU64(payload, 12);
  const chunkCount = readU32(payload, 20);
  const mediaDigest = payload.slice(24, 56);
  if (bytesToHex(mediaDigest) !== bytesToHex(sha256(utf8ToBytes(mediaType)))) {
    throw new Error('文件类型校验失败');
  }
  if (chunkCount !== Math.max(1, Math.ceil(plaintextSize / chunkSize))) throw new Error('文件完整性校验失败');
  const chunks: Uint8Array[] = [];
  let offset = HEADER_SIZE;
  for (let index = 0; index < chunkCount; index += 1) {
    if (offset + 32 > payload.length) throw new Error('文件内容不完整');
    const nonce = payload.slice(offset, offset + 12);
    const plainLength = readU32(payload, offset + 12);
    const cipherLength = plainLength + 16;
    const end = offset + 16 + cipherLength;
    if (end > payload.length) throw new Error('文件内容不完整');
    const aad = assetAad(assetId, direction, index, plaintextSize, mediaDigest);
    const chunk = gcm(key, nonce, aad).decrypt(payload.slice(offset + 16, end));
    if (chunk.length !== plainLength) throw new Error('文件内容校验失败');
    chunks.push(chunk);
    if (index + 1 < chunkCount) yield;
    offset = end;
  }
  if (offset !== payload.length) throw new Error('文件内容校验失败');
  const plaintext = concat(chunks);
  if (plaintext.length !== plaintextSize) throw new Error('文件大小校验失败');
  return plaintext;
}

function assetAad(assetId: string, direction: string, index: number, size: number, mediaDigest: Uint8Array): Uint8Array {
  return utf8ToBytes(`${assetId}|${direction}|${index}|${size}|${bytesToHex(mediaDigest)}`);
}

function concat(parts: Uint8Array[]): Uint8Array {
  const result = new Uint8Array(parts.reduce((sum, part) => sum + part.length, 0));
  let offset = 0;
  for (const part of parts) { result.set(part, offset); offset += part.length; }
  return result;
}

function writeU32(target: Uint8Array, offset: number, value: number): void {
  new DataView(target.buffer, target.byteOffset, target.byteLength).setUint32(offset, value, false);
}

function readU32(source: Uint8Array, offset: number): number {
  return new DataView(source.buffer, source.byteOffset, source.byteLength).getUint32(offset, false);
}

function writeU64(target: Uint8Array, offset: number, value: number): void {
  const view = new DataView(target.buffer, target.byteOffset, target.byteLength);
  const bigint = BigInt(value);
  view.setUint32(offset, Number(bigint >> 32n), false);
  view.setUint32(offset + 4, Number(bigint & 0xffffffffn), false);
}

function readU64(source: Uint8Array, offset: number): number {
  const view = new DataView(source.buffer, source.byteOffset, source.byteLength);
  const value = (BigInt(view.getUint32(offset, false)) << 32n) | BigInt(view.getUint32(offset + 4, false));
  if (value > BigInt(Number.MAX_SAFE_INTEGER)) throw new Error('文件过大');
  return Number(value);
}
