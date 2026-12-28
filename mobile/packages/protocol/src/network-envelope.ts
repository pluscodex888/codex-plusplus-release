import { z } from 'zod';
import { decodeUtf8Strict, encodeUtf8 } from './utf8.js';

const UUIDSchema = z.string().uuid();
const SafeIntegerSchema = z.number().int().min(0).max(Number.MAX_SAFE_INTEGER);
const MAX_INNER_ENVELOPE_BYTES = 524_288;

function utf8Length(value: string): number {
  return encodeUtf8(value).byteLength;
}

const MobileEnvelopeBaseShapeV1 = {
  v: z.literal(1),
  id: UUIDSchema,
  payload: z.string(),
  seq: SafeIntegerSchema,
  ts: SafeIntegerSchema,
} as const;

export const MobileRequestEnvelopeSchemaV1 = z.object({
  ...MobileEnvelopeBaseShapeV1,
  type: z.literal('request'),
  action: z.string().min(1),
  idempotencyKey: z.string().min(1).optional(),
}).strict();

export const MobileSuccessEnvelopeSchemaV1 = z.object({
  ...MobileEnvelopeBaseShapeV1,
  type: z.literal('response'),
  ref: UUIDSchema,
}).strict();

export const MobileErrorEnvelopeSchemaV1 = z.object({
  ...MobileEnvelopeBaseShapeV1,
  type: z.literal('error'),
  ref: UUIDSchema,
}).strict();

export const MobileResponseEnvelopeSchemaV1 = z.discriminatedUnion('type', [
  MobileSuccessEnvelopeSchemaV1,
  MobileErrorEnvelopeSchemaV1,
]);

export const MobileEventEnvelopeSchemaV1 = z.object({
  ...MobileEnvelopeBaseShapeV1,
  type: z.literal('event'),
  event: z.string().min(1),
}).strict();

export const MobileNetworkEnvelopeSchemaV1 = z.discriminatedUnion('type', [
  MobileRequestEnvelopeSchemaV1,
  MobileSuccessEnvelopeSchemaV1,
  MobileErrorEnvelopeSchemaV1,
  MobileEventEnvelopeSchemaV1,
]).superRefine((value, context) => {
  const encoded = JSON.stringify(value);
  if (utf8Length(encoded) > MAX_INNER_ENVELOPE_BYTES) {
    context.addIssue({
      code: z.ZodIssueCode.custom,
      message: `Mobile network envelope exceeds ${MAX_INNER_ENVELOPE_BYTES} UTF-8 bytes`,
    });
  }
});

export type MobileRequestEnvelopeV1 = z.infer<typeof MobileRequestEnvelopeSchemaV1>;
export type MobileResponseEnvelopeV1 = z.infer<typeof MobileResponseEnvelopeSchemaV1>;
export type MobileEventEnvelopeV1 = z.infer<typeof MobileEventEnvelopeSchemaV1>;
export type MobileNetworkEnvelopeV1 = z.infer<typeof MobileNetworkEnvelopeSchemaV1>;

export function parseMobileNetworkEnvelopeV1(value: unknown): MobileNetworkEnvelopeV1 {
  return MobileNetworkEnvelopeSchemaV1.parse(value);
}

export function parseMobileNetworkEnvelopeBytesV1(bytes: Uint8Array): MobileNetworkEnvelopeV1 {
  const text = decodeUtf8Strict(bytes);
  return parseMobileNetworkEnvelopeV1(JSON.parse(text));
}

export { MAX_INNER_ENVELOPE_BYTES };
