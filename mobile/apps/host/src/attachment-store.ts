import crypto from 'node:crypto';
import path from 'node:path';
import {
  mkdir,
  open,
  readFile,
  readdir,
  rename,
  rm,
  stat,
  unlink,
  writeFile,
} from 'node:fs/promises';
import { ASSET_MAX_FILE_BYTES } from './assets/limits.js';

export const ATTACHMENT_MAX_SIZE = ASSET_MAX_FILE_BYTES;
export const ATTACHMENT_CHUNK_SIZE = 256 * 1024;
export const ATTACHMENT_TTL_MS = 60 * 60 * 1000;

export interface AttachmentPrepareInput {
  filename: string;
  contentType: string;
  size: number;
  sha256: string;
}

export interface PreparedAttachment extends AttachmentPrepareInput {
  uploadId: string;
  createdAt: number;
  expiresAt: number;
  chunkSize: number;
  maxSize: number;
}

export interface CommittedAttachment extends PreparedAttachment {
  path: string;
  committedAt: number;
}

interface StoredMetadata extends PreparedAttachment {
  committedAt?: number;
  path?: string;
}

function normalizeSha256(value: string): string {
  const normalized = value.trim().toLowerCase();
  if (!/^[0-9a-f]{64}$/.test(normalized)) {
    throw new Error('附件 SHA-256 格式无效');
  }
  return normalized;
}

export function sanitizeAttachmentFilename(filename: string): string {
  const base = path.basename(String(filename || '').trim())
    .replace(/[<>:"/\\|?*\u0000-\u001f]/g, '_')
    .replace(/[. ]+$/g, '')
    .slice(0, 180);
  return base || 'attachment.bin';
}

export class AttachmentStore {
  private readonly rootDir: string;

  constructor(rootDir: string) {
    this.rootDir = path.resolve(rootDir);
  }

  async init(): Promise<void> {
    await mkdir(this.rootDir, { recursive: true });
    await this.cleanupExpired();
  }

  async prepare(input: AttachmentPrepareInput): Promise<PreparedAttachment> {
    const size = Number(input.size);
    if (!Number.isInteger(size) || size < 0) throw new Error('附件大小无效');
    if (size > ATTACHMENT_MAX_SIZE) throw new Error('附件超过 60 MB 限制');

    const uploadId = `upl-${crypto.randomUUID()}`;
    const createdAt = Date.now();
    const metadata: StoredMetadata = {
      uploadId,
      filename: sanitizeAttachmentFilename(input.filename),
      contentType: String(input.contentType || 'application/octet-stream'),
      size,
      sha256: normalizeSha256(input.sha256),
      createdAt,
      expiresAt: createdAt + ATTACHMENT_TTL_MS,
      chunkSize: ATTACHMENT_CHUNK_SIZE,
      maxSize: ATTACHMENT_MAX_SIZE,
    };

    const dir = this.uploadDir(uploadId);
    await mkdir(dir, { recursive: false });
    await this.writeMetadata(metadata);
    return metadata;
  }

  async writeChunk(uploadId: string, index: number, dataBase64: string): Promise<{ received: true; size: number }> {
    const metadata = await this.readMetadata(uploadId);
    this.assertActive(metadata);
    if (metadata.committedAt) throw new Error('附件已经提交');
    if (!Number.isInteger(index) || index < 0) throw new Error('附件分块序号无效');

    const expectedChunks = Math.max(1, Math.ceil(metadata.size / metadata.chunkSize));
    if (index >= expectedChunks) throw new Error('附件分块序号超出范围');

    const bytes = Buffer.from(String(dataBase64 || ''), 'base64');
    const expectedSize = metadata.size === 0
      ? 0
      : (index === expectedChunks - 1
        ? metadata.size - index * metadata.chunkSize
        : metadata.chunkSize);
    if (bytes.length !== expectedSize) {
      throw new Error(`附件分块大小错误：期望 ${expectedSize}，实际 ${bytes.length}`);
    }

    const target = this.chunkPath(uploadId, index);
    try {
      const handle = await open(target, 'wx');
      try {
        await handle.writeFile(bytes);
      } finally {
        await handle.close();
      }
    } catch (error: any) {
      if (error?.code !== 'EEXIST') throw error;
      const existing = await readFile(target);
      if (!existing.equals(bytes)) throw new Error('重复附件分块内容不一致');
    }
    return { received: true, size: bytes.length };
  }

  async commit(uploadId: string, chunkCount: number, sha256: string): Promise<CommittedAttachment> {
    const metadata = await this.readMetadata(uploadId);
    this.assertActive(metadata);
    const normalizedHash = normalizeSha256(sha256);
    if (normalizedHash !== metadata.sha256) throw new Error('附件提交哈希与预申请不一致');

    if (metadata.committedAt && metadata.path) {
      await stat(metadata.path);
      return metadata as CommittedAttachment;
    }

    const expectedChunks = Math.max(1, Math.ceil(metadata.size / metadata.chunkSize));
    if (!Number.isInteger(chunkCount) || chunkCount !== expectedChunks) {
      throw new Error(`附件分块数量错误：期望 ${expectedChunks}，实际 ${chunkCount}`);
    }

    const dir = this.uploadDir(uploadId);
    const tempPath = path.join(dir, '.assembling');
    const finalPath = path.join(dir, metadata.filename);
    const digest = crypto.createHash('sha256');
    let total = 0;
    const output = await open(tempPath, 'w');
    try {
      for (let index = 0; index < expectedChunks; index += 1) {
        const bytes = await readFile(this.chunkPath(uploadId, index));
        total += bytes.length;
        if (total > metadata.size) throw new Error('附件总大小超出声明值');
        digest.update(bytes);
        await output.write(bytes);
      }
    } catch (error) {
      await output.close().catch(() => undefined);
      await unlink(tempPath).catch(() => undefined);
      throw error;
    }
    await output.close();

    const actualHash = digest.digest('hex');
    if (total !== metadata.size || actualHash !== metadata.sha256) {
      await unlink(tempPath).catch(() => undefined);
      throw new Error(total !== metadata.size ? '附件总大小校验失败' : '附件 SHA-256 校验失败');
    }

    await rename(tempPath, finalPath);
    const committed: StoredMetadata = {
      ...metadata,
      path: finalPath,
      committedAt: Date.now(),
      expiresAt: Date.now() + ATTACHMENT_TTL_MS,
    };
    await this.writeMetadata(committed);
    for (let index = 0; index < expectedChunks; index += 1) {
      await unlink(this.chunkPath(uploadId, index)).catch(() => undefined);
    }
    return committed as CommittedAttachment;
  }

  async resolve(uploadId: string): Promise<CommittedAttachment> {
    const metadata = await this.readMetadata(uploadId);
    this.assertActive(metadata);
    if (!metadata.committedAt || !metadata.path) throw new Error('附件尚未提交');
    const resolved = path.resolve(metadata.path);
    if (!resolved.startsWith(`${this.uploadDir(uploadId)}${path.sep}`)) {
      throw new Error('附件路径无效');
    }
    await stat(resolved);
    return { ...metadata, path: resolved } as CommittedAttachment;
  }

  async abort(uploadId: string): Promise<{ aborted: true }> {
    await rm(this.uploadDir(uploadId), { recursive: true, force: true });
    return { aborted: true };
  }

  async cleanupExpired(now = Date.now()): Promise<number> {
    await mkdir(this.rootDir, { recursive: true });
    const entries = await readdir(this.rootDir, { withFileTypes: true });
    let removed = 0;
    for (const entry of entries) {
      if (!entry.isDirectory() || !entry.name.startsWith('upl-')) continue;
      try {
        const metadata = await this.readMetadata(entry.name);
        if (metadata.expiresAt > now) continue;
      } catch {
        // 损坏或不完整的上传目录同样按过期垃圾处理。
      }
      await rm(this.uploadDir(entry.name), { recursive: true, force: true });
      removed += 1;
    }
    return removed;
  }

  private assertActive(metadata: StoredMetadata): void {
    if (metadata.expiresAt <= Date.now()) throw new Error('附件上传已过期');
  }

  private validateUploadId(uploadId: string): string {
    const value = String(uploadId || '');
    if (!/^upl-[0-9a-f-]{36}$/i.test(value)) throw new Error('附件 uploadId 无效');
    return value;
  }

  private uploadDir(uploadId: string): string {
    return path.join(this.rootDir, this.validateUploadId(uploadId));
  }

  private chunkPath(uploadId: string, index: number): string {
    return path.join(this.uploadDir(uploadId), `${index}.part`);
  }

  private metadataPath(uploadId: string): string {
    return path.join(this.uploadDir(uploadId), 'metadata.json');
  }

  private async readMetadata(uploadId: string): Promise<StoredMetadata> {
    try {
      return JSON.parse(await readFile(this.metadataPath(uploadId), 'utf8')) as StoredMetadata;
    } catch (error: any) {
      if (error?.code === 'ENOENT') throw new Error('附件上传不存在');
      throw error;
    }
  }

  private async writeMetadata(metadata: StoredMetadata): Promise<void> {
    await writeFile(this.metadataPath(metadata.uploadId), JSON.stringify(metadata, null, 2), 'utf8');
  }
}
