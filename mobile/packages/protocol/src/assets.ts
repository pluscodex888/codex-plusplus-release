import { z } from 'zod';

export const RemoteAssetDirectionSchemaV1 = z.enum([
  'desktop_to_mobile',
  'mobile_to_desktop',
]);

export const RemoteAssetStateSchemaV1 = z.enum([
  'preparing',
  'uploading',
  'ready',
  'downloading',
  'materialized',
  'failed',
  'revoked',
  'expired',
]);

export const RemoteAssetPreviewKindSchemaV1 = z.enum([
  'image',
  'pdf',
  'text',
  'document',
  'file',
]);

export const RemoteAssetEncryptionSchemaV1 = z.object({
  format: z.literal('aotf-chunked-aes-256-gcm-v1'),
  chunkSize: z.number().int().min(64 * 1024).max(4 * 1024 * 1024),
  wrappedKey: z.string().min(1).max(4096),
}).strict();

export const RemoteAssetBindingSchemaV1 = z.object({
  deviceId: z.string().min(1).max(256),
  threadId: z.string().min(1).max(1024),
  turnId: z.string().min(1).max(1024).nullable(),
  ownerRevision: z.string().min(1).max(256),
}).strict();

const DecimalByteCountSchemaV1 = z.string().regex(/^(0|[1-9][0-9]{0,19})$/);
const Sha256HexSchemaV1 = z.string().regex(/^[0-9a-f]{64}$/);

export const RemoteAssetRefSchemaV1 = z.object({
  schema: z.literal('remote-asset-v1'),
  assetId: z.string().min(1).max(256),
  direction: RemoteAssetDirectionSchemaV1,
  filename: z.string().min(1).max(512),
  mediaType: z.string().min(1).max(256),
  sizeBytes: DecimalByteCountSchemaV1,
  plaintextSha256: Sha256HexSchemaV1,
  ciphertextSizeBytes: DecimalByteCountSchemaV1,
  ciphertextSha256: Sha256HexSchemaV1,
  encryption: RemoteAssetEncryptionSchemaV1,
  previewKind: RemoteAssetPreviewKindSchemaV1,
  createdAtMs: DecimalByteCountSchemaV1,
  expiresAtMs: DecimalByteCountSchemaV1,
  binding: RemoteAssetBindingSchemaV1,
  state: RemoteAssetStateSchemaV1,
}).strict();

export type RemoteAssetRefV1 = z.infer<typeof RemoteAssetRefSchemaV1>;

export const TaskAssetCardSchemaV1 = z.object({
  schema: z.literal('task-asset-card-v1'),
  artifactId: z.string().min(1).max(256),
  assetId: z.string().min(1).max(256).nullable().optional(),
  filename: z.string().min(1).max(512),
  mediaType: z.string().min(1).max(256),
  sizeBytes: DecimalByteCountSchemaV1,
  previewKind: RemoteAssetPreviewKindSchemaV1,
  state: RemoteAssetStateSchemaV1,
  turnId: z.string().min(1).max(1024).nullable().optional(),
  remoteAsset: RemoteAssetRefSchemaV1.optional(),
}).strict();

export type TaskAssetCardV1 = z.infer<typeof TaskAssetCardSchemaV1>;

export const ASSET_BRIDGE_CAPABILITY_V1 = 'asset_bridge_v1' as const;
export const AIOPENTOOL_PROVIDER_ID_V1 = 'aiopentool-benefit-relay' as const;
