import { base64UrlToBytes, bytesToBase64Url } from '@codex-mobile/crypto';
import type { RemoteAssetRefV1 } from '@codex-mobile/protocol';
import { decodeAssetBase64, encodeAssetBase64, guardedAssetWork, hashAssetBytes } from './asset-bytes';
import { utf8ToBytes } from '@noble/hashes/utils';
import type {
  AssetDownloadTicket,
  AssetUploadGrant,
  AssetUploadInitiateInput,
} from './asset-broker-client';
import { AOTF_CHUNK_SIZE, decryptAotfBytesAsync, encryptAotfBytes, encryptedAotfSize } from './aotf';

export const MOBILE_ASSET_MAX_SIZE = 20 * 1024 * 1024;
export const MOBILE_ASSET_MAX_COUNT = 20;
export const MOBILE_ASSET_MAX_TOTAL_SIZE = 100 * 1024 * 1024;
export const MOBILE_IMAGE_JPEG_QUALITY = 0.3;
export const MOBILE_ASSET_TRANSFER_TIMEOUT_MS = 120_000;
export const MOBILE_ASSET_DOWNLOAD_TICKET_TIMEOUT_MS = 15_000;
// Large APK ranges can traverse the relay/OSS path slowly even after the
// ticket is valid. Keep each request bounded, but leave enough time for a
// 4 MiB range so a healthy transfer is not mistaken for a stalled download.
export const MOBILE_ASSET_DOWNLOAD_REQUEST_TIMEOUT_MS = 90_000;
export const MOBILE_ASSET_DOWNLOAD_OPERATION_TIMEOUT_MS = 60_000;
const MOBILE_ASSET_DOWNLOAD_CHUNK_BYTES = 4 * 1024 * 1024;
const MOBILE_ASSET_DOWNLOAD_MAX_OPERATION_MS = 15 * 60_000;

// The operation includes every Range request and Android Base64/file work.
// A healthy multi-chunk APK must not share a single small-file 60s budget.
// Individual ticket/request timeouts remain short; the total stays bounded.
export function mobileAssetDownloadBudgetMs(expectedSize: number): number {
  if (!Number.isSafeInteger(expectedSize) || expectedSize < 0) return MOBILE_ASSET_DOWNLOAD_OPERATION_TIMEOUT_MS;
  const chunks = Math.ceil(expectedSize / MOBILE_ASSET_DOWNLOAD_CHUNK_BYTES);
  return Math.min(MOBILE_ASSET_DOWNLOAD_MAX_OPERATION_MS, Math.max(
    MOBILE_ASSET_DOWNLOAD_OPERATION_TIMEOUT_MS,
    MOBILE_ASSET_DOWNLOAD_TICKET_TIMEOUT_MS + chunks * (MOBILE_ASSET_DOWNLOAD_REQUEST_TIMEOUT_MS + 15_000),
  ));
}
// A public share is advertised as valid for 48 hours. Keep a five-minute
// allowance for the upload/share transaction itself, while refusing an old
// deduplicated OSS object that would make a newly-created link expire early.
export const MOBILE_ASSET_SHARE_REUSE_MIN_REMAINING_MS = (48 * 60 - 5) * 60_000;

export function mobileAssetHasMinimumRemainingLifetime(
  asset: RemoteAssetRefV1 | null | undefined,
  minimumRemainingMs: number,
  now = Date.now(),
): asset is RemoteAssetRefV1 {
  return Boolean(
    asset
    && asset.state === 'ready'
    && Number(asset.expiresAtMs) - now >= Math.max(0, minimumRemainingMs),
  );
}

const verifiedMobileAssetCache = new Map<string, { uri: string; size: string }>();
type MobileAssetDownloadFlight = {
  promise: Promise<string>;
  progress: number;
  listeners: Set<(progress: number) => void>;
};

const mobileAssetDownloadsInFlight = new Map<string, MobileAssetDownloadFlight>();

export interface MobileAssetSource {
  id: string;
  uri: string;
  filename: string;
  mediaType: string;
  size: number;
}

export interface MobileAssetTransferApi {
  initiate(input: AssetUploadInitiateInput): Promise<AssetUploadGrant>;
  complete(assetId: string, input: {
    completeToken: string;
    ciphertextSize: string;
    ciphertextSha256: string;
    plaintextSize: string;
    plaintextSha256: string;
  }): Promise<{ createdAtMs: string; expiresAtMs: string }>;
  downloadTicket(assetId: string, purpose: 'preview' | 'download'): Promise<AssetDownloadTicket>;
  protectSecret(context: string, plaintextBase64Url: string): Promise<string>;
  unprotectSecret(
    context: string,
    ciphertext: string,
    direction?: RemoteAssetRefV1['direction'],
  ): Promise<string>;
  createShare?(assetId: string, input: {
    filename: string;
    mediaType: string;
    sizeBytes: string;
    idempotencyKey: string;
  }): Promise<{ shareId: string; shareUrl: string; expiresAtMs: string }>;
  findReusableUpload?(input: {
    plaintextSha256: string;
    sizeBytes: string;
    mediaType: string;
  }): Promise<RemoteAssetRefV1 | null>;
  saveReusableUpload?(asset: RemoteAssetRefV1, rawKey: string): Promise<void>;
}

export async function createMobileAssetShareUrl(
  api: MobileAssetTransferApi,
  asset: RemoteAssetRefV1,
  idempotencyKey: string,
): Promise<string> {
  if (asset.direction !== 'desktop_to_mobile' && asset.direction !== 'mobile_to_desktop') throw new Error('当前资产方向不支持分享');
  if (asset.state !== 'ready') throw new Error('资产尚未就绪');
  if (Number(asset.expiresAtMs) <= Date.now()) throw new Error('资产已过期，请重新导出');
  if (!api.createShare) throw new Error('当前版本暂不支持链接分享');
  const rawKey = await api.unprotectSecret(
    `asset-key:${asset.assetId}:${asset.direction}`,
    asset.encryption.wrappedKey,
    asset.direction,
  );
  const grant = await api.createShare(asset.assetId, {
    filename: asset.filename,
    mediaType: asset.mediaType || 'application/octet-stream',
    sizeBytes: asset.sizeBytes,
    idempotencyKey,
  });
  // The decryption key remains in the URL fragment and is therefore never
  // sent to Answer or the object store by the browser.
  return `${grant.shareUrl}#key=${encodeURIComponent(rawKey)}`;
}

export function mobileAssetShareMessage(
  displayName: string,
  kind: RemoteAssetRefV1['previewKind'],
  shareUrl: string,
): string {
  const author = displayName.trim() || '用户';
  const category = {
    image: '图片',
    pdf: 'PDF',
    text: '文本',
    document: '文档',
    file: '文件',
  }[kind];
  return `${author}·分享了创作的${category}\n${shareUrl}`;
}

export async function uploadMobileAsset(
  api: MobileAssetTransferApi,
  source: MobileAssetSource,
  binding: { deviceId: string; threadId: string; ownerRevision: string; turnId?: string | null },
  idempotencyKey: string,
  onProgress?: (progress: number) => void,
  options: { minimumReusableRemainingMs?: number } = {},
): Promise<RemoteAssetRefV1> {
  const prepared = await prepareMobileImageForUpload(source);
  const uploadSource = prepared.source;
  try {
  validateSource(uploadSource);
  const plaintext = await readUriBytes(uploadSource.uri);
  if (plaintext.length !== uploadSource.size) throw new Error('所选文件在读取期间发生变化，请重新选择');
  const plaintextSha256 = await hashAssetBytes(plaintext);
  let reusable: RemoteAssetRefV1 | null | undefined;
  try {
    reusable = await api.findReusableUpload?.({
      plaintextSha256,
      sizeBytes: String(uploadSource.size),
      mediaType: uploadSource.mediaType || 'application/octet-stream',
    });
  } catch {
    // Local dedup is an optimization. A damaged/missing local record must not
    // prevent a normal encrypted OSS upload.
    reusable = null;
  }
  const minimumReusableRemainingMs = Math.max(0, options.minimumReusableRemainingMs ?? 0);
  if (mobileAssetHasMinimumRemainingLifetime(reusable, minimumReusableRemainingMs)) {
    console.info('[codexpp-mobile-asset]', JSON.stringify({
      event: 'upload_reused',
      assetId: reusable.assetId,
      sizeBytes: reusable.sizeBytes,
      mediaType: reusable.mediaType,
      expiresAtMs: reusable.expiresAtMs,
    }));
    plaintext.fill(0);
    return {
      ...reusable,
      filename: uploadSource.filename,
      mediaType: uploadSource.mediaType || 'application/octet-stream',
      previewKind: previewKind(uploadSource.mediaType, uploadSource.filename),
      binding: {
        deviceId: binding.deviceId,
        threadId: binding.threadId,
        turnId: binding.turnId ?? null,
        ownerRevision: binding.ownerRevision,
      },
    };
  }
  const filenameCiphertext = await api.protectSecret(
    `asset-filename:${idempotencyKey}`,
    bytesToBase64Url(utf8ToBytes(uploadSource.filename)),
  );
  const initiateInput: AssetUploadInitiateInput = {
    direction: 'mobile_to_desktop',
    deviceId: binding.deviceId,
    threadId: binding.threadId,
    turnId: binding.turnId ?? null,
    ownerRevision: binding.ownerRevision,
    filenameCiphertext,
    mediaTypeClass: mediaTypeClass(uploadSource.mediaType),
    plaintextSize: String(uploadSource.size),
    plaintextSha256,
    ciphertextSize: String(encryptedAotfSize(uploadSource.size)),
    idempotencyKey,
    transferProtocol: 's3-multipart-v1',
  };
  console.info('[codexpp-mobile-asset]', JSON.stringify({
    event: 'upload_initiating',
    sizeBytes: initiateInput.plaintextSize,
    mediaType: uploadSource.mediaType || 'application/octet-stream',
  }));
  let grant = await api.initiate(initiateInput);
  const encrypted = encryptAotfBytes(
    plaintext,
    grant.assetId,
    'mobile_to_desktop',
    uploadSource.mediaType,
  );
  const wrappedKey = await api.protectSecret(
    `asset-key:${grant.assetId}:mobile_to_desktop`,
    bytesToBase64Url(encrypted.key),
  );
  let cipherUri: string | null = null;
  try {
    if (grant.transferProtocol === 's3-multipart-v1') {
      grant = await uploadMultipartAssetWithResume(api, initiateInput, grant, encrypted.bytes, onProgress);
    } else {
      if (!grant.uploadUrl) throw new Error('ASSET_UPLOAD_URL_MISSING');
      cipherUri = await writeAssetCacheFile(`${safeAssetId(grant.assetId)}.aotf`, encrypted.bytes);
      await uploadFile(grant.uploadUrl, cipherUri, grant.requiredHeaders, onProgress);
    }
    const completed = await api.complete(grant.assetId, {
      completeToken: grant.completeToken,
      ciphertextSize: String(encrypted.bytes.length),
      ciphertextSha256: encrypted.ciphertextSha256,
      plaintextSize: String(uploadSource.size),
      plaintextSha256,
    });
    const remote: RemoteAssetRefV1 = {
      schema: 'remote-asset-v1',
      assetId: grant.assetId,
      direction: 'mobile_to_desktop',
      filename: uploadSource.filename,
      mediaType: uploadSource.mediaType || 'application/octet-stream',
      sizeBytes: String(uploadSource.size),
      plaintextSha256,
      ciphertextSizeBytes: String(encrypted.bytes.length),
      ciphertextSha256: encrypted.ciphertextSha256,
      encryption: {
        format: 'aotf-chunked-aes-256-gcm-v1',
        chunkSize: AOTF_CHUNK_SIZE,
        wrappedKey,
      },
      previewKind: previewKind(uploadSource.mediaType, uploadSource.filename),
      createdAtMs: completed.createdAtMs,
      expiresAtMs: completed.expiresAtMs,
      binding: {
        deviceId: binding.deviceId,
        threadId: binding.threadId,
        turnId: binding.turnId ?? null,
        ownerRevision: binding.ownerRevision,
      },
      state: 'ready',
    };
    try {
      await api.saveReusableUpload?.(remote, bytesToBase64Url(encrypted.key));
    } catch {
      // The OSS upload is already complete; local cache failure must not turn
      // a successful transfer into an apparent failure and trigger duplicates.
    }
    console.info('[codexpp-mobile-asset]', JSON.stringify({
      event: 'upload_completed',
      assetId: remote.assetId,
      sizeBytes: remote.sizeBytes,
      mediaType: remote.mediaType,
      expiresAtMs: remote.expiresAtMs,
    }));
    return remote;
  } finally {
    if (cipherUri) await deleteFileQuietly(cipherUri);
    encrypted.key.fill(0);
    encrypted.bytes.fill(0);
    plaintext.fill(0);
  }
  } finally {
    if (prepared.cleanupUri) await deleteFileQuietly(prepared.cleanupUri);
  }
}

export async function downloadMobileAsset(
  api: MobileAssetTransferApi,
  asset: RemoteAssetRefV1,
  purpose: 'preview' | 'download' = 'preview',
  onProgress?: (progress: number) => void,
): Promise<string> {
  if (asset.direction !== 'desktop_to_mobile') throw new Error('只能下载桌面发送到手机的资产');
  if (asset.state !== 'ready') throw new Error('资产尚未就绪');
  if (Number(asset.expiresAtMs) <= Date.now()) throw new Error('资产已过期，请重新导出');
  const identity = mobileAssetCacheIdentity(asset);
  const existing = mobileAssetDownloadsInFlight.get(identity);
  if (existing) {
    if (onProgress) {
      existing.listeners.add(onProgress);
      onProgress(existing.progress);
    }
    try {
      return await existing.promise;
    } finally {
      if (onProgress) existing.listeners.delete(onProgress);
    }
  }
  const listeners = new Set<(progress: number) => void>();
  if (onProgress) listeners.add(onProgress);
  const flight: MobileAssetDownloadFlight = {
    promise: Promise.resolve(''),
    progress: 0,
    listeners,
  };
  const reportProgress = (progress: number) => {
    flight.progress = Math.max(0, Math.min(1, progress));
    for (const listener of flight.listeners) listener(flight.progress);
  };
  reportProgress(0);
  const operation = (async () => {
    const cached = await findCachedMobileAsset(asset);
    if (cached) {
      reportProgress(1);
      return cached;
    }
    return downloadAndCacheMobileAsset(api, asset, purpose, reportProgress);
  })();
  flight.promise = operation;
  mobileAssetDownloadsInFlight.set(identity, flight);
  try {
    return await operation;
  } finally {
    if (mobileAssetDownloadsInFlight.get(identity) === flight) mobileAssetDownloadsInFlight.delete(identity);
    listeners.clear();
  }
}

async function downloadAndCacheMobileAsset(
  api: MobileAssetTransferApi,
  asset: RemoteAssetRefV1,
  purpose: 'preview' | 'download',
  onProgress?: (progress: number) => void,
): Promise<string> {
  const cipherUri = await downloadFile(
    () => api.downloadTicket(asset.assetId, purpose),
    `${safeAssetId(asset.assetId)}.download.aotf`,
    Number(asset.ciphertextSizeBytes),
    progress => onProgress?.(progress * 0.9),
  );
  try {
    const plaintext = await readDownloadedMobileAsset(api, asset, cipherUri, () => {}, onProgress);
    try {
      const uri = await writeVerifiedMobileAssetCache(asset, plaintext);
      onProgress?.(1);
      return uri;
    } finally { plaintext.fill(0); }
  } finally {
    await deleteFileQuietly(cipherUri);
  }
}

/** Dedicated original-byte consumer only: no shared plaintext cache or flight.
 * directory is an exclusively owned application cache directory; the caller
 * cleans it on failure. The API must be bound to the originally captured route,
 * never the normal reconnecting unprotectAssetSecret callback. */
export async function downloadMobileAssetOriginalBytes(
  api: Pick<MobileAssetTransferApi, 'downloadTicket' | 'unprotectSecret'>,
  asset: Readonly<RemoteAssetRefV1>,
  directory: string,
  assertCurrent: () => void,
): Promise<Uint8Array> {
  assertCurrent();
  if (!/^file:\/\/\/[^?#]+\/$/.test(directory)) throw new Error('原图缓存目录无效');
  const cipherUri = `${directory}original.download.aotf`;
  try {
    await guardedAssetWork(assertCurrent, () => downloadFile(
      () => api.downloadTicket(asset.assetId, 'preview'), 'original.download.aotf',
      Number(asset.ciphertextSizeBytes), undefined, { directory, assertCurrent },
    ));
    return await guardedAssetWork(assertCurrent, () => readDownloadedMobileAsset(api, asset, cipherUri, assertCurrent));
  } finally { await deleteFileQuietly(cipherUri); }
}

async function readDownloadedMobileAsset(
  api: Pick<MobileAssetTransferApi, 'downloadTicket' | 'unprotectSecret'>,
  asset: Readonly<RemoteAssetRefV1>,
  cipherUri: string,
  assertCurrent: () => void,
  onProgress?: (progress: number) => void,
): Promise<Uint8Array> {
  const run = <T>(work: () => Promise<T>) => guardedAssetWork(assertCurrent, work);
  const ciphertext = await run(() => readUriBytes(cipherUri, assertCurrent));
  try {
    if (String(ciphertext.length) !== asset.ciphertextSizeBytes) throw new Error('下载的资产长度不匹配');
    if (await run(() => hashAssetBytes(ciphertext, assertCurrent)) !== asset.ciphertextSha256) throw new Error('下载的资产密文校验失败');
    const unwrapped = await run(() => withTimeout(
      api.unprotectSecret(
        `asset-key:${asset.assetId}:desktop_to_mobile`,
        asset.encryption.wrappedKey,
        asset.direction,
      ),
      MOBILE_ASSET_DOWNLOAD_TICKET_TIMEOUT_MS,
      '文件密钥读取超时，请重试',
    ));
    const key = base64UrlToBytes(unwrapped);
    try {
      onProgress?.(0.93);
      const plaintext = await run(() => decryptAotfBytesAsync(ciphertext, asset.assetId, asset.direction, asset.mediaType, key, assertCurrent));
      try {
        if (String(plaintext.length) !== asset.sizeBytes) throw new Error('资产明文长度不匹配');
        if (await run(() => hashAssetBytes(plaintext, assertCurrent)) !== asset.plaintextSha256) throw new Error('资产明文校验失败');
        onProgress?.(0.97);
        return plaintext;
      } catch (error) {
        plaintext.fill(0);
        throw error;
      }
    } finally {
      key.fill(0);
    }
  } finally {
    ciphertext.fill(0);
  }
}

export async function findCachedMobileAsset(asset: RemoteAssetRefV1): Promise<string | null> {
  const FileSystem = await import('expo-file-system');
  const identity = mobileAssetCacheIdentity(asset);
  const uri = await mobileAssetPlaintextUri(asset);
  const info = await FileSystem.getInfoAsync(uri, { size: true }).catch(() => null);
  if (!info?.exists || String(info.size ?? '') !== asset.sizeBytes) {
    verifiedMobileAssetCache.delete(identity);
    if (info?.exists) await deleteFileQuietly(uri);
    return null;
  }
  const verified = verifiedMobileAssetCache.get(identity);
  if (verified?.uri === uri && verified.size === asset.sizeBytes) return uri;
  const plaintext = await readUriBytes(uri).catch(() => null);
  if (!plaintext) {
    await deleteFileQuietly(uri);
    return null;
  }
  try {
    if (
      String(plaintext.length) !== asset.sizeBytes
      || await hashAssetBytes(plaintext) !== asset.plaintextSha256
    ) {
      await deleteFileQuietly(uri);
      return null;
    }
    verifiedMobileAssetCache.set(identity, { uri, size: asset.sizeBytes });
    return uri;
  } finally {
    plaintext.fill(0);
  }
}

export async function clearMobileAssetCache(): Promise<void> {
  const FileSystem = await import('expo-file-system');
  if (!FileSystem.cacheDirectory) return;
  await FileSystem.deleteAsync(`${FileSystem.cacheDirectory}mobile-assets-v1/`, {
    idempotent: true,
  }).catch(() => undefined);
  verifiedMobileAssetCache.clear();
  mobileAssetDownloadsInFlight.clear();
}

export function validateAssetSelection(sources: MobileAssetSource[]): void {
  if (sources.length > MOBILE_ASSET_MAX_COUNT) throw new Error('每次最多选择 20 个文件');
  let total = 0;
  for (const source of sources) { validateSource(source); total += source.size; }
  if (total > MOBILE_ASSET_MAX_TOTAL_SIZE) throw new Error('所选文件合计不能超过 100 MB');
}

export function previewKind(mediaType: string, filename: string): RemoteAssetRefV1['previewKind'] {
  const type = mediaType.toLowerCase();
  const extension = filename.toLowerCase().split('.').pop() ?? '';
  if (type.startsWith('image/')) return 'image';
  if (type === 'application/pdf' || extension === 'pdf') return 'pdf';
  if (type === 'text/markdown' || extension === 'md') return 'document';
  if (type.startsWith('text/') || ['txt', 'json', 'csv', 'log', 'xml', 'yaml', 'yml'].includes(extension)) return 'text';
  if (['doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx'].includes(extension)) return 'document';
  return 'file';
}

export async function removeCachedMobileAsset(asset: RemoteAssetRefV1): Promise<void> {
  verifiedMobileAssetCache.delete(mobileAssetCacheIdentity(asset));
  await deleteFileQuietly(await mobileAssetPlaintextUri(asset));
}

export function releaseMobileAssetMemory(): void {
  verifiedMobileAssetCache.clear();
}

export function isMarkdownAsset(filename: string, mediaType: string): boolean {
  const normalizedFilename = String(filename || '')
    .normalize('NFKC')
    .replace(/[\u0000-\u001f\u007f-\u009f\u200b-\u200f\u2028-\u202f\u2060-\u206f\ufeff]/g, '')
    .trim()
    .split(/[?#]/, 1)[0]
    .toLowerCase();
  const normalizedMediaType = String(mediaType || '')
    .split(';', 1)[0]
    .trim()
    .toLowerCase();
  const lastPathSeparator = Math.max(
    normalizedFilename.lastIndexOf('/'),
    normalizedFilename.lastIndexOf('\\'),
  );
  const basename = normalizedFilename.slice(lastPathSeparator + 1);
  const lastDot = basename.lastIndexOf('.');
  const extension = lastDot >= 0 ? basename.slice(lastDot + 1) : '';
  return normalizedMediaType === 'text/markdown'
    || extension === 'md'
    || extension === 'markdown';
}

export type MobileAssetOpenMode = 'image' | 'markdown' | 'text' | 'system';

export function mobileAssetOpenMode(
  preview: RemoteAssetRefV1['previewKind'],
  filename: string,
  mediaType: string,
  localUri?: string | null,
): MobileAssetOpenMode {
  if (isMarkdownAsset(filename, mediaType) || isMarkdownAsset(localUri ?? '', mediaType)) {
    return 'markdown';
  }
  if (preview === 'image') return 'image';
  if (preview === 'text') return 'text';
  return 'system';
}

function validateSource(source: MobileAssetSource): void {
  if (!Number.isInteger(source.size) || source.size < 0) throw new Error('无法读取文件大小');
  if (source.size > MOBILE_ASSET_MAX_SIZE) throw new Error('单个文件不能超过 20 MB');
  if (!source.filename.trim()) throw new Error('文件名不能为空');
}

function mediaTypeClass(mediaType: string): string {
  if (mediaType.startsWith('image/')) return 'image';
  if (mediaType === 'application/pdf') return 'pdf';
  if (mediaType.startsWith('text/')) return 'text';
  return 'file';
}

async function readUriBytes(uri: string, assertCurrent = () => {}): Promise<Uint8Array> {
  const FileSystem = await guardedAssetWork(assertCurrent, () => import('expo-file-system'));
  const encoded = await guardedAssetWork(assertCurrent, () => FileSystem.readAsStringAsync(uri, { encoding: FileSystem.EncodingType.Base64 }));
  return guardedAssetWork(assertCurrent, () => decodeAssetBase64(encoded, assertCurrent));
}

async function prepareMobileImageForUpload(source: MobileAssetSource): Promise<{
  source: MobileAssetSource;
  cleanupUri: string | null;
}> {
  if (previewKind(source.mediaType, source.filename) !== 'image') {
    return { source, cleanupUri: null };
  }
  const ImageManipulator = await import('expo-image-manipulator');
  const FileSystem = await import('expo-file-system');
  const result = await ImageManipulator.manipulateAsync(source.uri, [], {
    compress: MOBILE_IMAGE_JPEG_QUALITY,
    format: ImageManipulator.SaveFormat.JPEG,
  });
  const info = await FileSystem.getInfoAsync(result.uri, { size: true });
  if (!info.exists || !Number.isSafeInteger(info.size) || Number(info.size) < 0) {
    await deleteFileQuietly(result.uri);
    throw new Error('图片压缩失败，请重新选择');
  }
  return {
    source: {
      ...source,
      uri: result.uri,
      filename: replaceWithJpegExtension(source.filename),
      mediaType: 'image/jpeg',
      size: Number(info.size),
    },
    cleanupUri: result.uri,
  };
}

async function writeAssetCacheFile(filename: string, bytes: Uint8Array): Promise<string> {
  const FileSystem = await import('expo-file-system');
  const root = `${FileSystem.cacheDirectory}mobile-assets-v1/`;
  await FileSystem.makeDirectoryAsync(root, { intermediates: true });
  const uri = `${root}${filename}`;
  await FileSystem.writeAsStringAsync(uri, await encodeAssetBase64(bytes), { encoding: FileSystem.EncodingType.Base64 });
  return uri;
}

async function writeVerifiedMobileAssetCache(asset: RemoteAssetRefV1, bytes: Uint8Array): Promise<string> {
  const FileSystem = await import('expo-file-system');
  const uri = await mobileAssetPlaintextUri(asset);
  const partUri = `${uri}.part`;
  await FileSystem.makeDirectoryAsync(uri.slice(0, uri.lastIndexOf('/') + 1), { intermediates: true });
  await FileSystem.deleteAsync(partUri, { idempotent: true }).catch(() => undefined);
  await FileSystem.writeAsStringAsync(partUri, await encodeAssetBase64(bytes), { encoding: FileSystem.EncodingType.Base64 });
  await FileSystem.deleteAsync(uri, { idempotent: true }).catch(() => undefined);
  await FileSystem.moveAsync({ from: partUri, to: uri });
  verifiedMobileAssetCache.set(mobileAssetCacheIdentity(asset), { uri, size: asset.sizeBytes });
  return uri;
}

async function mobileAssetPlaintextUri(asset: RemoteAssetRefV1): Promise<string> {
  const FileSystem = await import('expo-file-system');
  return `${FileSystem.cacheDirectory}mobile-assets-v1/${safeAssetId(asset.assetId)}-${safeFilename(asset.filename)}`;
}

function mobileAssetCacheIdentity(asset: RemoteAssetRefV1): string {
  return `${asset.assetId}:${asset.sizeBytes}:${asset.plaintextSha256}`;
}

async function uploadFile(url: string, uri: string, headers: Record<string, string>, onProgress?: (progress: number) => void): Promise<void> {
  const { uploadOssFileDirect } = await import('./direct-oss-upload');
  const status = await uploadOssFileDirect(
    url,
    uri,
    headers,
    MOBILE_ASSET_TRANSFER_TIMEOUT_MS,
    onProgress,
  );
  if (status < 200 || status >= 300) throw new Error(`文件上传失败（HTTP ${status}）`);
  onProgress?.(1);
}

async function downloadFile(
  ticketProvider: () => Promise<AssetDownloadTicket>,
  filename: string,
  expectedSize: number,
  onProgress?: (progress: number) => void,
  original?: { directory: string; assertCurrent(): void },
): Promise<string> {
  const assertCurrent = original?.assertCurrent ?? (() => {});
  const run = <T>(work: () => Promise<T>) => guardedAssetWork(assertCurrent, work);
  const FileSystem = await run(() => import('expo-file-system'));
  const root = original?.directory ?? `${FileSystem.cacheDirectory}mobile-assets-v1/`;
  await run(() => FileSystem.makeDirectoryAsync(root, { intermediates: true }));
  const uri = `${root}${filename}`;
  if (!Number.isSafeInteger(expectedSize) || expectedSize < 0) throw new Error('下载的资产长度无效');
  const chunkSize = MOBILE_ASSET_DOWNLOAD_CHUNK_BYTES;
  const deadline = Date.now() + mobileAssetDownloadBudgetMs(expectedSize);
  let lastError: unknown = new Error('文件下载中断');
  onProgress?.(0);
  for (let attempt = 0; attempt < 2; attempt++) {
    const info = await run(() => FileSystem.getInfoAsync(uri, { size: true }).catch(() => null));
    let offset = info?.exists && Number.isSafeInteger(info.size) ? Number(info.size) : 0;
    if (offset < 0 || offset > expectedSize) {
      await run(() => deleteFileQuietly(uri));
      offset = 0;
    }
    try {
      const ticketRemaining = deadline - Date.now();
      if (ticketRemaining <= 0) throw new Error('文件下载超时，请重试');
      const ticket = await run(() => withTimeout(
        ticketProvider(),
        Math.min(MOBILE_ASSET_DOWNLOAD_TICKET_TIMEOUT_MS, ticketRemaining),
        '获取文件下载授权超时，请重试',
      ));
      while (offset < expectedSize) {
        assertCurrent();
        if (original && Number(ticket.expiresAtMs) <= Date.now()) throw new Error('原图下载授权已过期');
        const requestRemaining = deadline - Date.now();
        if (requestRemaining <= 0) throw new Error('文件下载超时，请重试');
        const end = Math.min(expectedSize - 1, offset + chunkSize - 1);
        const controller = new AbortController();
        const timer = setTimeout(
          () => controller.abort(),
          Math.min(MOBILE_ASSET_DOWNLOAD_REQUEST_TIMEOUT_MS, requestRemaining),
        );
        try {
          const response = await run(() => fetch(ticket.downloadUrl, {
            method: 'GET',
            headers: { ...ticket.requiredHeaders, Range: `bytes=${offset}-${end}` },
            signal: controller.signal,
            ...(original ? { redirect: 'error' as const } : {}),
          }));
          if (response.status === 200 && offset > 0) {
            await run(() => deleteFileQuietly(uri));
            throw new Error('对象存储未接受断点范围，已从头重新下载');
          }
          if (response.status !== 206 && !(response.status === 200 && offset === 0)) {
            throw new Error(`文件下载失败（HTTP ${response.status}）`);
          }
          if (original && Number(response.headers.get('content-length') ?? 0) > expectedSize) throw new Error('原图下载响应超过预算');
          const chunk = new Uint8Array(await run(() => response.arrayBuffer()));
          if (response.status === 206) {
            const match = (response.headers.get('content-range') ?? '').match(/^bytes (\d+)-(\d+)\/(\d+)$/);
            if (!match || Number(match[1]) !== offset || Number(match[2]) !== end || Number(match[3]) !== expectedSize || chunk.length !== end - offset + 1) {
              throw new Error('下载断点响应与资产身份不匹配');
            }
          } else if (chunk.length !== expectedSize) {
            throw new Error('下载的资产长度不匹配');
          }
          const prefix = offset > 0 ? await run(() => readUriBytes(uri, assertCurrent)) : new Uint8Array(0);
          const combined = new Uint8Array(prefix.length + chunk.length);
          combined.set(prefix);
          combined.set(chunk, prefix.length);
          prefix.fill(0);
          chunk.fill(0);
          const encoded = await run(() => encodeAssetBase64(combined, assertCurrent));
          await run(() => FileSystem.writeAsStringAsync(uri, encoded, { encoding: FileSystem.EncodingType.Base64 }));
          offset = combined.length;
          combined.fill(0);
          onProgress?.(expectedSize === 0 ? 1 : offset / expectedSize);
        } finally {
          clearTimeout(timer);
        }
      }
      onProgress?.(1);
      return uri;
    } catch (error) {
      assertCurrent(); // Revoked original capabilities never enter the retry.
      lastError = error instanceof Error && error.name === 'AbortError'
        ? new Error('文件下载长时间无响应，请重试')
        : error;
      if (attempt === 1 || Date.now() >= deadline) break;
    }
  }
  throw lastError instanceof Error ? lastError : new Error('文件下载中断，请重试');
}

async function withTimeout<T>(promise: Promise<T>, timeoutMs: number, message: string): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | null = null;
  try {
    return await Promise.race([
      promise,
      new Promise<T>((_, reject) => {
        timer = setTimeout(() => reject(new Error(message)), Math.max(1, timeoutMs));
      }),
    ]);
  } finally {
    if (timer) clearTimeout(timer);
  }
}

async function uploadMultipartAssetWithResume(
  api: MobileAssetTransferApi,
  initiateInput: AssetUploadInitiateInput,
  initialGrant: AssetUploadGrant,
  bytes: Uint8Array,
  onProgress?: (progress: number) => void,
): Promise<AssetUploadGrant> {
  let grant = initialGrant;
  const assetId = grant.assetId;
  let lastError: unknown = new Error('ASSET_MULTIPART_UPLOAD_INTERRUPTED');
  let refreshRequired = false;
  for (let attempt = 0; attempt < 5; attempt++) {
    if (refreshRequired) {
      try {
        const refreshed = await api.initiate(initiateInput);
        if (refreshed.assetId !== assetId || refreshed.transferProtocol !== 's3-multipart-v1') {
          throw new Error('ASSET_RESUME_IDENTITY_MISMATCH');
        }
        grant = refreshed;
        refreshRequired = false;
      } catch (error) {
        lastError = error;
        continue;
      }
    }
    try {
      assertMultipartGrant(grant, bytes.length);
      const completed = new Set(grant.completedParts ?? []);
      let completedBytes = 0;
      for (const part of grant.parts ?? []) {
        const start = (part.partNumber - 1) * grant.partSize!;
        const end = Math.min(bytes.length, start + grant.partSize!);
        if (completed.has(part.partNumber)) {
          completedBytes += end - start;
          continue;
        }
        const partUri = await writeAssetCacheFile(
          `${safeAssetId(assetId)}.upload.part-${part.partNumber}.aotf`,
          bytes.slice(start, end),
        );
        try {
          await uploadFile(part.uploadUrl, partUri, part.requiredHeaders, progress => {
            onProgress?.((completedBytes + (end - start) * progress) / bytes.length);
          });
        } finally {
          await deleteFileQuietly(partUri);
        }
        completedBytes += end - start;
        onProgress?.(completedBytes / bytes.length);
      }
      onProgress?.(1);
      return grant;
    } catch (error) {
      lastError = error;
      refreshRequired = true;
    }
  }
  throw lastError instanceof Error ? lastError : new Error('ASSET_MULTIPART_UPLOAD_INTERRUPTED');
}

function assertMultipartGrant(grant: AssetUploadGrant, ciphertextSize: number): void {
  if (
    grant.transferProtocol !== 's3-multipart-v1'
    || !Number.isSafeInteger(grant.partSize)
    || Number(grant.partSize) < 5 * 1024 * 1024
    || !Array.isArray(grant.parts)
    || grant.parts.length !== Math.ceil(ciphertextSize / Number(grant.partSize))
  ) throw new Error('ASSET_MULTIPART_GRANT_INVALID');
}

async function deleteFileQuietly(uri: string): Promise<void> {
  const FileSystem = await import('expo-file-system');
  await FileSystem.deleteAsync(uri, { idempotent: true }).catch(() => undefined);
}


function safeAssetId(value: string): string {
  return value.replace(/[^A-Za-z0-9_-]/g, '_').slice(0, 128) || 'asset';
}

function safeFilename(value: string): string {
  return value.replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_').replace(/[. ]+$/g, '').slice(0, 160) || 'file';
}

export function replaceWithJpegExtension(value: string): string {
  const lastSlash = Math.max(value.lastIndexOf('/'), value.lastIndexOf('\\'));
  const lastDot = value.lastIndexOf('.');
  const stem = lastDot > lastSlash ? value.slice(0, lastDot) : value;
  return `${stem || 'image'}.jpg`;
}
