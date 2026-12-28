import { answerNetworkFetch, preconnectFailureCode } from '../terminal-ipc/answer-network-fetch.js';

export interface HostAssetDownloadTicketV1 {
  downloadUrl: string;
  requiredHeaders: Record<string, string>;
  expiresAtMs: string;
}

export interface HostAssetUploadGrantV1 {
  assetId: string;
  uploadUrl?: string;
  requiredHeaders: Record<string, string>;
  expiresAtMs: string;
  completeToken: string;
  transferProtocol?: 's3-multipart-v1';
  partSize?: number;
  parts?: Array<{ partNumber: number; uploadUrl: string; requiredHeaders: Record<string, string> }>;
  completedParts?: number[];
}

export class HostAssetBrokerClientV1 {
  constructor(private readonly fetchImpl: typeof fetch = answerNetworkFetch) {}

  async initiateUpload(siteBaseURL: string, accessToken: string, input: Record<string, unknown>): Promise<HostAssetUploadGrantV1> {
    const data = await this.post(siteBaseURL, accessToken, '/answer/api/mobile-assets/v1/uploads', input);
    const common = {
      assetId: stringField(data, 'assetId', 'asset_id'),
      requiredHeaders: stringRecord(data.requiredHeaders ?? data.required_headers),
      expiresAtMs: decimalField(data, 'expiresAtMs', 'expires_at_ms'),
      completeToken: stringField(data, 'completeToken', 'complete_token'),
    };
    const transferProtocol = optionalStringField(data, 'transferProtocol', 'transfer_protocol');
    if (transferProtocol === 's3-multipart-v1') {
      const partSize = Number(decimalField(data, 'partSize', 'part_size'));
      const parts = arrayField(data, 'parts').map((entry, index) => {
        const part = asRecord(entry);
        const partNumber = positiveIntegerField(part, 'partNumber', 'part_number');
        if (partNumber !== index + 1) throw assetError('ASSET_BROKER_INVALID');
        return {
          partNumber,
          uploadUrl: httpsField(part, 'uploadUrl', 'upload_url'),
          requiredHeaders: stringRecord(part.requiredHeaders ?? part.required_headers),
        };
      });
      const completedParts = arrayField(data, 'completedParts', 'completed_parts').map(entry => {
        if (!Number.isSafeInteger(entry) || Number(entry) < 1) throw assetError('ASSET_BROKER_INVALID');
        return Number(entry);
      });
      if (parts.length < 1 || completedParts.some(part => part > parts.length)) throw assetError('ASSET_BROKER_INVALID');
      return { ...common, transferProtocol, partSize, parts, completedParts };
    }
    if (transferProtocol) throw assetError('ASSET_BROKER_INVALID');
    return { ...common, uploadUrl: httpsField(data, 'uploadUrl', 'upload_url') };
  }

  async completeUpload(siteBaseURL: string, accessToken: string, assetId: string, input: Record<string, unknown>): Promise<{ createdAtMs: string; expiresAtMs: string }> {
    const data = await this.post(siteBaseURL, accessToken, `/answer/api/mobile-assets/v1/${encodeURIComponent(assetId)}/complete`, input);
    return {
      createdAtMs: decimalField(data, 'createdAtMs', 'created_at_ms'),
      expiresAtMs: decimalField(data, 'expiresAtMs', 'expires_at_ms'),
    };
  }

  async downloadTicket(
    siteBaseURL: string,
    accessToken: string,
    assetId: string,
  ): Promise<HostAssetDownloadTicketV1> {
    const data = await this.post(siteBaseURL, accessToken, `/answer/api/mobile-assets/v1/${encodeURIComponent(assetId)}/download-ticket`, { purpose: 'download' });
    const downloadUrl = httpsField(data, 'downloadUrl', 'download_url');
    return {
      downloadUrl,
      expiresAtMs: decimalField(data, 'expiresAtMs', 'expires_at_ms'),
      requiredHeaders: stringRecord(data.requiredHeaders ?? data.required_headers),
    };
  }

  private async post(siteBaseURL: string, accessToken: string, endpointPath: string, bodyValue: unknown): Promise<Record<string, unknown>> {
    const endpoint = new URL(endpointPath, new URL(siteBaseURL));
    const response = await this.fetchImpl(endpoint, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${accessToken}`,
        'Content-Type': 'application/json',
        'X-AiOpenTool-Client': 'desktop-host-v1',
      },
      body: JSON.stringify(bodyValue),
    }).catch(error => {
      // Report a failed connection as a retryable control-plane outage. Do not
      // classify ambiguous post-send errors or certificate failures as safe
      // retries, and never expose URL credentials or raw fetch messages.
      const transportCode = preconnectFailureCode(error);
      if (transportCode) throw Object.assign(assetError('ASSET_BROKER_UNAVAILABLE'), { transportCode });
      throw error;
    });
    const body = await response.text();
    if (!response.ok) {
      throw assetError(
        response.status === 401 || response.status === 403
          ? 'ASSET_AUTHORIZATION_EXPIRED'
          : response.status === 404 || response.status === 410
            ? 'ASSET_EXPIRED'
            : response.status === 409
              ? 'ASSET_CONFLICT'
            : 'ASSET_BROKER_UNAVAILABLE',
        response.status,
      );
    }
    let parsed: unknown;
    try { parsed = body ? JSON.parse(body) : {}; } catch { throw assetError('ASSET_BROKER_INVALID'); }
    const envelope = asRecord(parsed);
    const data = asRecord(envelope.data ?? parsed);
    return data;
  }
}

function httpsField(value: Record<string, unknown>, ...keys: string[]): string {
  const result = stringField(value, ...keys);
  if (new URL(result).protocol !== 'https:') throw assetError('ASSET_BROKER_INVALID');
  return result;
}

function stringField(value: Record<string, unknown>, ...keys: string[]): string {
  for (const key of keys) if (typeof value[key] === 'string' && value[key]) return value[key] as string;
  throw assetError('ASSET_BROKER_INVALID');
}

function decimalField(value: Record<string, unknown>, ...keys: string[]): string {
  const result = stringField(value, ...keys);
  if (!/^(0|[1-9][0-9]{0,19})$/.test(result)) throw assetError('ASSET_BROKER_INVALID');
  return result;
}

function stringRecord(value: unknown): Record<string, string> {
  const result: Record<string, string> = {};
  for (const [key, entry] of Object.entries(asRecord(value))) {
    if (typeof entry !== 'string' || /[\r\n\0]/.test(key) || /[\r\n\0]/.test(entry)) {
      throw assetError('ASSET_BROKER_INVALID');
    }
    result[key] = entry;
  }
  return result;
}

function asRecord(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown>
    : {};
}

function optionalStringField(value: Record<string, unknown>, ...keys: string[]): string | undefined {
  for (const key of keys) if (typeof value[key] === 'string' && value[key]) return value[key] as string;
  return undefined;
}

function arrayField(value: Record<string, unknown>, ...keys: string[]): unknown[] {
  for (const key of keys) if (Array.isArray(value[key])) return value[key] as unknown[];
  return [];
}

function positiveIntegerField(value: Record<string, unknown>, ...keys: string[]): number {
  for (const key of keys) if (Number.isSafeInteger(value[key]) && Number(value[key]) > 0) return Number(value[key]);
  throw assetError('ASSET_BROKER_INVALID');
}

function assetError(code: string, httpStatus?: number): Error {
  return Object.assign(new Error(code), {
    code,
    ...(Number.isInteger(httpStatus) && httpStatus! >= 100 && httpStatus! <= 599
      ? { httpStatus }
      : {}),
  });
}
