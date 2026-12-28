import type { RemoteAssetDirectionSchemaV1 } from '@codex-mobile/protocol';
import type { z } from 'zod';

type AssetDirection = z.infer<typeof RemoteAssetDirectionSchemaV1>;
type FetchLike = typeof fetch;
type SleepLike = (delayMs: number) => Promise<void>;

const TRANSIENT_ASSET_STATUSES = new Set([502, 503, 504]);
const TRANSIENT_ASSET_RETRY_DELAYS_MS = [250, 750] as const;

export interface AssetUploadInitiateInput {
  direction: AssetDirection;
  deviceId: string;
  threadId: string;
  turnId?: string | null;
  ownerRevision: string;
  filenameCiphertext: string;
  mediaTypeClass: string;
  plaintextSize: string;
  plaintextSha256: string;
  ciphertextSize: string;
  idempotencyKey: string;
  transferProtocol?: 's3-multipart-v1';
}

export interface AssetUploadPartGrant {
  partNumber: number;
  uploadUrl: string;
  requiredHeaders: Record<string, string>;
}

export interface AssetUploadGrant {
  assetId: string;
  objectKey: string;
  uploadUrl?: string;
  requiredHeaders: Record<string, string>;
  expiresAtMs: string;
  completeToken: string;
  transferProtocol?: 's3-multipart-v1';
  partSize?: number;
  parts?: AssetUploadPartGrant[];
  completedParts?: number[];
}

export interface AssetDownloadTicket {
  downloadUrl: string;
  requiredHeaders: Record<string, string>;
  expiresAtMs: string;
}

export interface AssetShareGrant {
  shareId: string;
  shareUrl: string;
  expiresAtMs: string;
}

export class MobileAssetBrokerClient {
  private readonly baseUrl: string;

  constructor(
    baseUrl: string,
    private readonly fetchImpl: FetchLike = fetch,
    private readonly sleepImpl: SleepLike = delayMs => new Promise(resolve => setTimeout(resolve, delayMs)),
    private readonly assertCurrent: () => void = () => {},
  ) {
    this.baseUrl = new URL(baseUrl).toString().replace(/\/$/, '');
  }

  async initiate(accessToken: string, input: AssetUploadInitiateInput): Promise<AssetUploadGrant> {
    const data = await this.request<Record<string, unknown>>(
      accessToken,
      '/answer/api/mobile-assets/v1/uploads',
      input,
    );
    const transferProtocol = optionalString(data, 'transferProtocol', 'transfer_protocol');
    const common = {
      assetId: requiredString(data, 'assetId', 'asset_id'),
      objectKey: requiredString(data, 'objectKey', 'object_key'),
      requiredHeaders: stringRecord(data.requiredHeaders ?? data.required_headers),
      expiresAtMs: requiredDecimal(data, 'expiresAtMs', 'expires_at_ms'),
      completeToken: requiredString(data, 'completeToken', 'complete_token'),
    };
    if (transferProtocol === 's3-multipart-v1') {
      const partSize = Number(requiredDecimal(data, 'partSize', 'part_size'));
      const parts = arrayField(data, 'parts').map((entry, index) => {
        const part = asRecord(entry);
        const partNumber = requiredPositiveInteger(part, 'partNumber', 'part_number');
        if (partNumber !== index + 1) throw new Error('ASSET_MULTIPART_PART_ORDER_INVALID');
        return {
          partNumber,
          uploadUrl: requiredHttpsUrl(part, 'uploadUrl', 'upload_url'),
          requiredHeaders: stringRecord(part.requiredHeaders ?? part.required_headers),
        };
      });
      const completedParts = arrayField(data, 'completedParts', 'completed_parts').map(entry => {
        if (!Number.isSafeInteger(entry) || Number(entry) < 1) throw new Error('ASSET_MULTIPART_COMPLETED_PART_INVALID');
        return Number(entry);
      });
      if (parts.length < 1 || completedParts.some(part => part > parts.length)) {
        throw new Error('ASSET_MULTIPART_PART_LIST_INVALID');
      }
      return { ...common, transferProtocol, partSize, parts, completedParts };
    }
    if (transferProtocol) throw new Error('ASSET_UPLOAD_PROTOCOL_UNSUPPORTED');
    return { ...common, uploadUrl: requiredHttpsUrl(data, 'uploadUrl', 'upload_url') };
  }

  async complete(
    accessToken: string,
    assetId: string,
    input: {
      completeToken: string;
      ciphertextSize: string;
      ciphertextSha256: string;
      plaintextSize: string;
      plaintextSha256: string;
    },
  ): Promise<{ createdAtMs: string; expiresAtMs: string }> {
    const data = await this.request<Record<string, unknown>>(
      accessToken,
      `/answer/api/mobile-assets/v1/${encodeURIComponent(assetId)}/complete`,
      input,
    );
    return {
      createdAtMs: requiredDecimal(data, 'createdAtMs', 'created_at_ms'),
      expiresAtMs: requiredDecimal(data, 'expiresAtMs', 'expires_at_ms'),
    };
  }

  async downloadTicket(
    accessToken: string,
    assetId: string,
    purpose: 'preview' | 'download',
  ): Promise<AssetDownloadTicket> {
    const data = await this.request<Record<string, unknown>>(
      accessToken,
      `/answer/api/mobile-assets/v1/${encodeURIComponent(assetId)}/download-ticket`,
      { purpose },
    );
    return {
      downloadUrl: requiredHttpsUrl(data, 'downloadUrl', 'download_url'),
      requiredHeaders: stringRecord(data.requiredHeaders ?? data.required_headers),
      expiresAtMs: requiredDecimal(data, 'expiresAtMs', 'expires_at_ms'),
    };
  }

  async revoke(accessToken: string, assetId: string): Promise<void> {
    await this.request(accessToken, `/answer/api/mobile-assets/v1/${encodeURIComponent(assetId)}/revoke`, {});
  }

  async createShare(
    accessToken: string,
    assetId: string,
    input: { filename: string; mediaType: string; sizeBytes: string; idempotencyKey: string },
  ): Promise<AssetShareGrant> {
    const data = await this.request<Record<string, unknown>>(
      accessToken,
      `/answer/api/mobile-assets/v1/${encodeURIComponent(assetId)}/shares`,
      input,
    );
    return {
      shareId: requiredString(data, 'shareId', 'share_id'),
      shareUrl: requiredHttpsUrl(data, 'shareUrl', 'share_url'),
      expiresAtMs: requiredDecimal(data, 'expiresAtMs', 'expires_at_ms'),
    };
  }

  async completeShare(
    accessToken: string,
    assetId: string,
    shareId: string,
    completeToken: string,
  ): Promise<{ shareUrl: string; expiresAtMs: string }> {
    const data = await this.request<Record<string, unknown>>(
      accessToken,
      `/answer/api/mobile-assets/v1/${encodeURIComponent(assetId)}/shares/${encodeURIComponent(shareId)}/complete`,
      { completeToken },
    );
    return {
      shareUrl: requiredHttpsUrl(data, 'shareUrl', 'share_url'),
      expiresAtMs: requiredDecimal(data, 'expiresAtMs', 'expires_at_ms'),
    };
  }

  private async request<T>(accessToken: string, path: string, body: unknown): Promise<T> {
    this.assertCurrent();
    const requestBody = JSON.stringify(body);
    let response: Response | undefined;
    for (let attempt = 0; attempt <= TRANSIENT_ASSET_RETRY_DELAYS_MS.length; attempt += 1) {
      response = await this.guarded(() => this.fetchImpl(`${this.baseUrl}${path}`, {
        method: 'POST',
        headers: {
          Authorization: `Bearer ${accessToken}`,
          'Content-Type': 'application/json',
          'X-AiOpenTool-Client': 'mobile-v1',
        },
        body: requestBody,
      }));
      if (!TRANSIENT_ASSET_STATUSES.has(response.status) || attempt === TRANSIENT_ASSET_RETRY_DELAYS_MS.length) {
        break;
      }
      await this.guarded(async () => { await response!.body?.cancel().catch(() => undefined); });
      await this.guarded(() => this.sleepImpl(TRANSIENT_ASSET_RETRY_DELAYS_MS[attempt]!));
    }
    if (!response) throw new Error('资产服务请求未执行');
    const text = await this.guarded(() => response!.text());
    let parsed: unknown = {};
    if (text) {
      try {
        parsed = JSON.parse(text);
      } catch {
        if (!response.ok) {
          throw new Error(`资产服务暂时不可用（HTTP ${response.status}）`);
        }
        throw new Error('资产服务返回了无效 JSON');
      }
    }
    if (!response.ok) {
      const failure = asRecord(parsed);
      const reason = failure.error ?? failure.reason ?? failure.msg;
      throw new Error(typeof reason === 'string' && reason
        ? `资产服务请求失败：${reason}（HTTP ${response.status}）`
        : `资产服务请求失败（HTTP ${response.status}）`);
    }
    const envelope = asRecord(parsed);
    if (typeof envelope.code === 'number' && envelope.code !== 0 && envelope.code !== 200) {
      throw new Error(String(envelope.reason ?? envelope.msg ?? '资产服务拒绝了请求'));
    }
    return (envelope.data ?? parsed) as T;
  }

  private async guarded<T>(work: () => Promise<T>): Promise<T> {
    this.assertCurrent();
    try { return await work(); } finally { this.assertCurrent(); }
  }
}

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? value as Record<string, unknown> : {};
}

function optionalString(value: Record<string, unknown>, ...keys: string[]): string | undefined {
  for (const key of keys) if (typeof value[key] === 'string' && value[key]) return value[key] as string;
  return undefined;
}

function arrayField(value: Record<string, unknown>, ...keys: string[]): unknown[] {
  for (const key of keys) if (Array.isArray(value[key])) return value[key] as unknown[];
  return [];
}

function requiredPositiveInteger(value: Record<string, unknown>, ...keys: string[]): number {
  for (const key of keys) {
    const entry = value[key];
    if (Number.isSafeInteger(entry) && Number(entry) > 0) return Number(entry);
  }
  throw new Error('ASSET_MULTIPART_PART_NUMBER_INVALID');
}

function requiredString(record: Record<string, unknown>, ...keys: string[]): string {
  for (const key of keys) if (typeof record[key] === 'string' && record[key]) return record[key] as string;
  throw new Error(`资产服务响应缺少 ${keys[0]}`);
}

function requiredDecimal(record: Record<string, unknown>, ...keys: string[]): string {
  const value = requiredString(record, ...keys);
  if (!/^(0|[1-9][0-9]{0,19})$/.test(value)) throw new Error(`资产服务响应中的 ${keys[0]} 无效`);
  return value;
}

function requiredHttpsUrl(record: Record<string, unknown>, ...keys: string[]): string {
  const value = requiredString(record, ...keys);
  if (new URL(value).protocol !== 'https:') throw new Error('资产传输地址必须使用 HTTPS');
  return value;
}

function stringRecord(value: unknown): Record<string, string> {
  const result: Record<string, string> = {};
  for (const [key, entry] of Object.entries(asRecord(value))) {
    if (typeof entry !== 'string') throw new Error('资产服务返回了无效上传请求头');
    result[key] = entry;
  }
  return result;
}
