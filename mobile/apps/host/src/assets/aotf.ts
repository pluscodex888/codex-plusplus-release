import { createCipheriv, createDecipheriv, createHash, randomBytes } from 'node:crypto';
import * as fs from 'node:fs/promises';

const MAGIC = Buffer.from([0x41, 0x4f, 0x54, 0x46, 0x01, 0, 0, 0]);
const HEADER_SIZE = 56;

export function encryptAotfBytesV1(input: {
  plaintext: Buffer;
  assetId: string;
  direction: 'desktop_to_mobile' | 'mobile_to_desktop';
  mediaType: string;
  key?: Buffer;
  chunkSize?: number;
}): { ciphertext: Buffer; key: Buffer; plaintextSha256: string; ciphertextSha256: string; chunkSize: number } {
  const key = input.key ? Buffer.from(input.key) : randomBytes(32);
  const chunkSize = input.chunkSize ?? 4 * 1024 * 1024;
  if (key.length !== 32 || chunkSize < 64 * 1024 || chunkSize > 4 * 1024 * 1024) throw aotfError();
  const chunkCount = Math.max(1, Math.ceil(input.plaintext.length / chunkSize));
  const mediaDigest = createHash('sha256').update(input.mediaType, 'utf8').digest();
  const header = Buffer.alloc(HEADER_SIZE);
  MAGIC.copy(header, 0);
  header.writeUInt32BE(chunkSize, 8);
  header.writeBigUInt64BE(BigInt(input.plaintext.length), 12);
  header.writeUInt32BE(chunkCount, 20);
  mediaDigest.copy(header, 24);
  const parts: Buffer[] = [header];
  for (let index = 0; index < chunkCount; index += 1) {
    const chunk = input.plaintext.subarray(index * chunkSize, Math.min(input.plaintext.length, (index + 1) * chunkSize));
    const nonce = randomBytes(12);
    const cipher = createCipheriv('aes-256-gcm', key, nonce);
    cipher.setAAD(Buffer.from(`${input.assetId}|${input.direction}|${index}|${input.plaintext.length}|${mediaDigest.toString('hex')}`, 'utf8'));
    const sealed = Buffer.concat([cipher.update(chunk), cipher.final(), cipher.getAuthTag()]);
    const frame = Buffer.alloc(16);
    nonce.copy(frame, 0);
    frame.writeUInt32BE(chunk.length, 12);
    parts.push(frame, sealed);
  }
  const ciphertext = Buffer.concat(parts);
  return {
    ciphertext,
    key,
    plaintextSha256: createHash('sha256').update(input.plaintext).digest('hex'),
    ciphertextSha256: createHash('sha256').update(ciphertext).digest('hex'),
    chunkSize,
  };
}

export async function decryptAotfFileV1(input: {
  ciphertextPath: string;
  plaintextPartPath: string;
  assetId: string;
  direction: 'desktop_to_mobile' | 'mobile_to_desktop';
  mediaType: string;
  key: Buffer;
  expectedChunkSize: number;
  expectedPlaintextSize: number;
  expectedPlaintextSha256: string;
}): Promise<void> {
  const source = await fs.open(input.ciphertextPath, 'r');
  const target = await fs.open(input.plaintextPartPath, 'wx', 0o600);
  try {
    const header = Buffer.alloc(HEADER_SIZE);
    await readExact(source, header, 0);
    if (!header.subarray(0, 8).equals(MAGIC)) throw aotfError();
    const chunkSize = header.readUInt32BE(8);
    const plaintextSize = readSafeU64(header, 12);
    const chunkCount = header.readUInt32BE(20);
    const mediaDigest = header.subarray(24, 56);
    if (!mediaDigest.equals(createHash('sha256').update(input.mediaType, 'utf8').digest())) throw aotfError();
    if (
      chunkSize !== input.expectedChunkSize
      || plaintextSize !== input.expectedPlaintextSize
      || chunkCount !== Math.max(1, Math.ceil(plaintextSize / chunkSize))
    ) throw aotfError();
    const plaintextHash = createHash('sha256');
    let offset = HEADER_SIZE;
    let written = 0;
    for (let index = 0; index < chunkCount; index += 1) {
      const frameHeader = Buffer.alloc(16);
      await readExact(source, frameHeader, offset);
      offset += 16;
      const plainLength = frameHeader.readUInt32BE(12);
      if (plainLength > chunkSize || (index + 1 < chunkCount && plainLength !== chunkSize)) throw aotfError();
      const sealed = Buffer.alloc(plainLength + 16);
      await readExact(source, sealed, offset);
      offset += sealed.length;
      const decipher = createDecipheriv('aes-256-gcm', input.key, frameHeader.subarray(0, 12));
      decipher.setAAD(Buffer.from(`${input.assetId}|${input.direction}|${index}|${plaintextSize}|${mediaDigest.toString('hex')}`, 'utf8'));
      decipher.setAuthTag(sealed.subarray(sealed.length - 16));
      let chunk: Buffer;
      try { chunk = Buffer.concat([decipher.update(sealed.subarray(0, -16)), decipher.final()]); }
      catch { throw aotfError(); }
      if (chunk.length !== plainLength) throw aotfError();
      plaintextHash.update(chunk);
      await target.write(chunk, 0, chunk.length, written);
      written += chunk.length;
      chunk.fill(0);
      sealed.fill(0);
    }
    const stat = await source.stat();
    if (offset !== stat.size || written !== plaintextSize || plaintextHash.digest('hex') !== input.expectedPlaintextSha256) throw aotfError();
    await target.sync();
  } finally {
    await source.close();
    await target.close();
  }
}

async function readExact(file: fs.FileHandle, buffer: Buffer, position: number): Promise<void> {
  let offset = 0;
  while (offset < buffer.length) {
    const { bytesRead } = await file.read(buffer, offset, buffer.length - offset, position + offset);
    if (bytesRead === 0) throw aotfError();
    offset += bytesRead;
  }
}

function readSafeU64(buffer: Buffer, offset: number): number {
  const value = buffer.readBigUInt64BE(offset);
  if (value > BigInt(Number.MAX_SAFE_INTEGER)) throw aotfError();
  return Number(value);
}

function aotfError(): Error {
  return Object.assign(new Error('ASSET_INTEGRITY_FAILED'), { code: 'ASSET_INTEGRITY_FAILED' });
}
