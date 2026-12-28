import { TEAM_VISUAL_MAX_IMAGE_BYTES } from '@codex-mobile/protocol';
import { bytesToHex } from '@noble/hashes/utils';
import { portableRandomBytes } from '../portable-crypto';
import { decodeAssetBase64, encodeAssetBase64, guardedAssetWork, hashAssetBytes } from './asset-bytes';
import { downloadMobileAssetOriginalBytes, type MobileAssetTransferApi } from './asset-transfer';
import { assertTeamVisualOriginalAccess, type TeamVisualOriginalAccess } from './team-visual-review-client';

const invalid = (): never => { throw new Error('设计原图校验失败，请重新打开设计稿'); };
let nextDirectory = 0;

/** The captured producer must carry the per-image fence through its internal
 * broker retries too, not just check the route around the entire operation. */
export interface TeamVisualOriginalTransferApi {
  downloadTicket(assetId: string, purpose: 'preview' | 'download', assertCurrent: () => void): ReturnType<MobileAssetTransferApi['downloadTicket']>;
  unprotectSecret(context: string, wrapped: string, direction: Parameters<MobileAssetTransferApi['unprotectSecret']>[2], assertCurrent: () => void): Promise<string>;
}

/** Check the encoded dimensions before handing bytes to a native decoder.
 * This is a size/MIME preflight; successful native decoding is also required.
 * PNG/JPEG are the protocol's complete accepted MIME set. */
function encodedDimensions(bytes: Uint8Array, mime: string): { width: number; height: number } {
  if (mime === 'image/png' && bytes.length >= 33
    && [137, 80, 78, 71, 13, 10, 26, 10].every((v, i) => bytes[i] === v)) {
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    if (view.getUint32(8) !== 13 || view.getUint32(12) !== 0x49484452) return invalid();
    return { width: view.getUint32(16), height: view.getUint32(20) };
  }
  if (mime === 'image/jpeg' && bytes[0] === 0xff && bytes[1] === 0xd8) {
    let offset = 2;
    while (offset < bytes.length) {
      if (bytes[offset++] !== 0xff) return invalid();
      while (bytes[offset] === 0xff) offset++;
      const marker = bytes[offset++];
      if (marker === 0xda || marker === 0xd9 || marker === undefined || marker === 0) return invalid();
      if (marker === 0x01 || (marker >= 0xd0 && marker <= 0xd7)) continue;
      if (offset + 2 > bytes.length) return invalid();
      const size = bytes[offset] * 256 + bytes[offset + 1];
      if (size < 2 || offset + size > bytes.length) return invalid();
      if (marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker)) {
        if (size < 8) return invalid();
        return { width: bytes[offset + 5] * 256 + bytes[offset + 6], height: bytes[offset + 3] * 256 + bytes[offset + 4] };
      }
      offset += size;
    }
  }
  return invalid();
}

/** One capability owns one write-once presentation file. Capture downloadTicket
 * from the original account and unprotectSecret directly from the original
 * route; never supply the provider's reconnecting unprotectAssetSecret helper.
 * This does not display, report a display, approve, reconnect or migrate keys.
 * The review owner MUST dispose on close/blur/route loss, including failed load.
 * Gallery count/total-byte bounds remain enforced by the issuing review client. */
export function createTeamVisualOriginalSource(
  access: TeamVisualOriginalAccess,
  captured: TeamVisualOriginalTransferApi,
) {
  assertTeamVisualOriginalAccess(access);
  // Pin method references before any async work; do not reread a mutable API.
  const downloadTicket = captured.downloadTicket, unprotectSecret = captured.unprotectSecret;
  const api = Object.freeze({
    downloadTicket: (assetId: string, purpose: 'preview' | 'download') => downloadTicket(assetId, purpose, check),
    unprotectSecret: (context: string, wrapped: string, direction?: Parameters<MobileAssetTransferApi['unprotectSecret']>[2]) => unprotectSecret(context, wrapped, direction, check),
  });
  let closed = false, failed = false;
  let ownedDirectory: string | null = null;
  let pending: Promise<string> | null = null;
  let fileSystem: typeof import('expo-file-system') | null = null;
  const check = () => {
    if (closed || failed) invalid();
    assertTeamVisualOriginalAccess(access);
  };
  const run = <T>(work: () => Promise<T>) => guardedAssetWork(check, work);
  const cleanup = async () => {
    if (ownedDirectory && fileSystem) {
      const directory = ownedDirectory;
      // Only our successfully created, unguessable child directory. Never clear
      // shared caches, follow asset filenames or delete an existing collision.
      await fileSystem.deleteAsync(directory, { idempotent: true });
      if (ownedDirectory === directory) ownedDirectory = null;
    }
  };
  const load = async (): Promise<string> => {
    check();
    if (!pending) pending = access.withAsset(async (asset, assertCurrent) => {
      const expected = access.image;
      let bytes: Uint8Array | null = null, saved: Uint8Array | null = null;
      try {
        if (!Number.isSafeInteger(expected.sizeBytes) || expected.sizeBytes < 1 || expected.sizeBytes > TEAM_VISUAL_MAX_IMAGE_BYTES
          || String(expected.sizeBytes) !== asset.sizeBytes || expected.sha256 !== asset.plaintextSha256
          || expected.mimeType !== asset.mediaType) invalid();
        fileSystem = await run(() => import('expo-file-system'));
        const fs = fileSystem;
        if (!fs.cacheDirectory || !/^file:\/\/\/[^?#]+\/$/.test(fs.cacheDirectory)) invalid();
        const root = `${fs.cacheDirectory}team-visual-originals-v1/`;
        await run(() => fs.makeDirectoryAsync(root, { intermediates: true }));
        const directory = `${root}${bytesToHex(portableRandomBytes(24))}-${++nextDirectory}/`;
        const existing = await run(() => fs.getInfoAsync(directory));
        if (existing.exists) invalid();
        // An exclusive directory claim prevents accidental overwrite even if
        // randomness repeats. Ownership is recorded before the post-await fence
        // so cancellation immediately after mkdir still cleans this directory.
        await run(async () => {
          await fs.makeDirectoryAsync(directory, { intermediates: false });
          ownedDirectory = directory;
        });
        bytes = await run(() => downloadMobileAssetOriginalBytes(api, asset, directory, () => { check(); assertCurrent(); }));
        if (bytes.length !== expected.sizeBytes || await run(() => hashAssetBytes(bytes!, check)) !== expected.sha256) invalid();
        const dimensions = encodedDimensions(bytes, expected.mimeType);
        if (dimensions.width !== expected.widthPx || dimensions.height !== expected.heightPx
          || dimensions.width < 1 || dimensions.height < 1 || dimensions.width > 16384 || dimensions.height > 16384
          || dimensions.width * dimensions.height > 16 * 1024 * 1024) invalid();
        const uri = `${directory}original.${expected.mimeType === 'image/png' ? 'png' : 'jpg'}`;
        const encoded = await run(() => encodeAssetBase64(bytes!, check));
        await run(() => fs.writeAsStringAsync(uri, encoded, { encoding: fs.EncodingType.Base64 }));
        bytes.fill(0); bytes = null;
        const info = await run(() => fs.getInfoAsync(uri, { size: true }));
        if (!info.exists || info.isDirectory || info.size !== expected.sizeBytes) invalid();
        const readback = await run(() => fs.readAsStringAsync(uri, { encoding: fs.EncodingType.Base64 }));
        // Refuse an oversized read before allocating another plaintext buffer.
        if (readback.length !== Math.ceil(expected.sizeBytes / 3) * 4) invalid();
        saved = await run(() => decodeAssetBase64(readback, check));
        if (saved.length !== expected.sizeBytes || await run(() => hashAssetBytes(saved!, check)) !== expected.sha256) invalid();
        saved.fill(0); saved = null;
        const { Image } = await run(() => import('react-native'));
        const decoded = await run(() => new Promise<{ width: number; height: number }>((resolve, reject) => {
          const timeout = setTimeout(() => reject(new Error('设计原图解码超时')), 15_000);
          try {
            Image.getSize(uri, (width, height) => { clearTimeout(timeout); resolve({ width, height }); }, error => { clearTimeout(timeout); reject(error); });
          } catch (error) { clearTimeout(timeout); reject(error); }
        }));
        if (decoded.width !== expected.widthPx || decoded.height !== expected.heightPx) invalid();
        check();
        return uri;
      } finally { bytes?.fill(0); saved?.fill(0); }
    });
    try { return await run(() => pending!); }
    catch (error) {
      failed = true;
      await cleanup();
      throw error;
    }
  };
  return Object.freeze({
    load,
    assertCurrent: check,
    async dispose(): Promise<void> {
      closed = true;
      // Wait for already-started filesystem work before deleting, so a late
      // write cannot resurrect a file after disposal. No future I/O is allowed.
      await pending?.catch(() => undefined);
      await cleanup();
    },
  });
}
