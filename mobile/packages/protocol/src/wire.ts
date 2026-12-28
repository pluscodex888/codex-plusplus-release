import { z } from 'zod';

export const WIRE_VERSION = 1;

export type WireFrameType = 'hello' | 'ack' | 'heartbeat' | 'message';

export const WireHelloSchema = z.object({
  v: z.literal(WIRE_VERSION),
  type: z.literal('hello'),
  role: z.enum(['host', 'mobile', 'relay']),
  id: z.string(),
  epoch: z.number().int().nonnegative(),
  maxSeq: z.number().int().nonnegative(),
  ts: z.number().int().positive(),
});

export const WireAckSchema = z.object({
  v: z.literal(WIRE_VERSION),
  type: z.literal('ack'),
  ackSeq: z.number().int().nonnegative(),
  ts: z.number().int().positive(),
});

export const WireHeartbeatSchema = z.object({
  v: z.literal(WIRE_VERSION),
  type: z.literal('heartbeat'),
  heartbeatType: z.enum(['ping', 'pong']),
  ts: z.number().int().positive(),
});

export const WireMessageSchema = z.object({
  v: z.literal(WIRE_VERSION),
  type: z.literal('message'),
  seq: z.number().int().nonnegative(),
  payload: z.string(),
  ts: z.number().int().positive(),
});

export type WireHello = z.infer<typeof WireHelloSchema>;
export type WireAck = z.infer<typeof WireAckSchema>;
export type WireHeartbeat = z.infer<typeof WireHeartbeatSchema>;
export type WireMessage = z.infer<typeof WireMessageSchema>;

export type WireFrame = WireHello | WireAck | WireHeartbeat | WireMessage;

export function parseWireFrame(raw: string): WireFrame {
  const obj = JSON.parse(raw);
  if (typeof obj !== 'object' || obj === null) {
    throw new Error('Invalid wire frame: not an object');
  }
  if (obj.v !== WIRE_VERSION) {
    throw new Error('Unsupported wire version: ' + obj.v);
  }
  switch (obj.type) {
    case 'hello':
      return WireHelloSchema.parse(obj);
    case 'ack':
      return WireAckSchema.parse(obj);
    case 'heartbeat':
      return WireHeartbeatSchema.parse(obj);
    case 'message':
      return WireMessageSchema.parse(obj);
    default:
      throw new Error('Unknown wire frame type: ' + obj.type);
  }
}
