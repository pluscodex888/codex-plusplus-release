import { z } from 'zod';
import { decodeUtf8Strict, encodeUtf8 } from './utf8.js';

export const TerminalRouteKindV1 = {
  attach: 1,
  heartbeat: 2,
  data: 3,
  ack: 4,
  close: 5,
} as const;

export type TerminalRouteKindV1 =
  (typeof TerminalRouteKindV1)[keyof typeof TerminalRouteKindV1];

export interface DesktopControlStateV1 {
  schemaVersion: 1;
  localControlPolicyRevision: string;
  controlStateSequence: bigint;
  acceptsMobileControl: boolean;
  hostReady: boolean;
  runtimeReady: boolean;
  auditReady: boolean;
  hostGenerationId: string;
  resourceFingerprint: string;
}

export interface AuthoritativeControlStatusV1 {
  schemaVersion: 1;
  bridgeOnline: boolean;
  controlChannelOnline: boolean;
  acceptsMobileControl: boolean;
  hostReady: boolean;
  runtimeReady: boolean;
  remotelyControllable: boolean;
  lastSeenAtMs: bigint;
  localControlPolicyRevision: string;
  controlStateSequence: bigint;
  observationSequence: bigint;
  observedAtMs: bigint;
  validUntilMs: bigint;
  hostGenerationId: string;
}

export interface TerminalRouteEnvelopeV1 {
  schemaVersion: 1;
  kind: TerminalRouteKindV1;
  routeId: string;
  deviceId: string;
  answerControlTicket: string;
  connectionEpoch: bigint;
  sequence: bigint;
  opaquePayload: Uint8Array;
  ownershipRevision: string;
  credentialVersion: string;
  authorizationExpiresAtMs: bigint;
  mobileClientInstanceId: string;
  routeConnectionId: string;
  authorizationProfile: 'read_only' | 'read_write' | '';
  desktopBindId: string;
  desktopControlState?: DesktopControlStateV1;
  authoritativeControlStatus?: AuthoritativeControlStatusV1;
}

const BaseRouteMessageSchemaV1 = z.object({
  v: z.literal(1),
  routeId: z.string().uuid(),
  routeConnectionId: z.string().uuid(),
  mobileClientInstanceId: z.string().uuid(),
}).strict();

export const TerminalRouteHelloSchemaV1 = BaseRouteMessageSchemaV1.extend({
  type: z.literal('hello'),
  mobilePublicKey: z.string().min(1),
  mobileNonce: z.string().min(1),
}).strict();

export const TerminalRouteHelloAckSchemaV1 = BaseRouteMessageSchemaV1.extend({
  type: z.literal('hello_ack'),
  hostPublicKey: z.string().min(1),
  hostNonce: z.string().min(1),
  signature: z.string().min(1),
}).strict();

export const TerminalRouteCiphertextSchemaV1 = BaseRouteMessageSchemaV1.extend({
  type: z.literal('ciphertext'),
  direction: z.enum(['mobile_to_desktop', 'desktop_to_mobile']),
  e2eSequence: z.string().regex(/^[1-9][0-9]{0,19}$/),
  rpcId: z.string().uuid(),
  deadlineAtMs: z.string().regex(/^[1-9][0-9]{0,19}$/),
  ciphertext: z.string().min(1),
}).strict();

export const TerminalRouteCloseNoticeSchemaV1 = z.object({
  v: z.literal(1),
  type: z.literal('route_closed'),
  reason: z.literal('terminal_connection_superseded'),
}).strict();

export type TerminalRouteHelloV1 = z.infer<typeof TerminalRouteHelloSchemaV1>;
export type TerminalRouteHelloAckV1 = z.infer<typeof TerminalRouteHelloAckSchemaV1>;
export type TerminalRouteCiphertextV1 = z.infer<typeof TerminalRouteCiphertextSchemaV1>;
export type TerminalRouteCloseNoticeV1 = z.infer<typeof TerminalRouteCloseNoticeSchemaV1>;

export function encodeTerminalRouteJsonV1(value: unknown): Uint8Array {
  return encodeUtf8(JSON.stringify(value));
}

export function decodeTerminalRouteJsonV1(bytes: Uint8Array): unknown {
  return JSON.parse(decodeUtf8Strict(bytes));
}

export function encodeTerminalRouteEnvelopeV1(value: TerminalRouteEnvelopeV1): Uint8Array {
  const output: number[] = [];
  writeU64Field(output, 1, 1n);
  writeU64Field(output, 2, BigInt(value.kind));
  writeStringField(output, 3, value.routeId);
  writeStringField(output, 4, value.deviceId);
  writeStringField(output, 5, value.answerControlTicket);
  writeU64Field(output, 6, value.connectionEpoch);
  writeU64Field(output, 7, value.sequence);
  writeBytesField(output, 8, value.opaquePayload);
  writeStringField(output, 9, value.ownershipRevision);
  writeStringField(output, 10, value.credentialVersion);
  writeU64Field(output, 11, value.authorizationExpiresAtMs);
  writeStringField(output, 12, value.mobileClientInstanceId);
  writeStringField(output, 13, value.routeConnectionId);
  writeStringField(output, 14, value.authorizationProfile);
  writeStringField(output, 15, value.desktopBindId);
  if (value.desktopControlState) {
    writeBytesField(
      output,
      16,
      encodeDesktopControlStateV1(value.desktopControlState),
    );
  }
  if (value.authoritativeControlStatus) {
    writeBytesField(
      output,
      17,
      encodeAuthoritativeControlStatusV1(value.authoritativeControlStatus),
    );
  }
  return Uint8Array.from(output);
}

export function decodeTerminalRouteEnvelopeV1(bytes: Uint8Array): TerminalRouteEnvelopeV1 {
  const result: TerminalRouteEnvelopeV1 = {
    schemaVersion: 1,
    kind: 0 as TerminalRouteKindV1,
    routeId: '',
    deviceId: '',
    answerControlTicket: '',
    connectionEpoch: 0n,
    sequence: 0n,
    opaquePayload: new Uint8Array(),
    ownershipRevision: '',
    credentialVersion: '',
    authorizationExpiresAtMs: 0n,
    mobileClientInstanceId: '',
    routeConnectionId: '',
    authorizationProfile: '',
    desktopBindId: '',
  };
  let offset = 0;
  while (offset < bytes.length) {
    const key = readVarint(bytes, offset);
    offset = key.offset;
    const field = Number(key.value >> 3n);
    const wire = Number(key.value & 7n);
    if (wire === 0) {
      const item = readVarint(bytes, offset);
      offset = item.offset;
      if (field === 1 && item.value !== 1n) throw new Error('Unsupported route schema version');
      if (field === 2) result.kind = Number(item.value) as TerminalRouteKindV1;
      if (field === 6) result.connectionEpoch = item.value;
      if (field === 7) result.sequence = item.value;
      if (field === 11) result.authorizationExpiresAtMs = item.value;
      continue;
    }
    if (wire !== 2) throw new Error('Invalid route protobuf wire type');
    const length = readVarint(bytes, offset);
    offset = length.offset;
    if (length.value > BigInt(bytes.length - offset)) throw new Error('Truncated route protobuf');
    const end = offset + Number(length.value);
    const value = bytes.slice(offset, end);
    offset = end;
    if (field === 8) result.opaquePayload = value;
    else if (field === 16) {
      if (result.desktopControlState) {
        throw new Error('Duplicate desktop control state');
      }
      result.desktopControlState = decodeDesktopControlStateV1(value);
    } else if (field === 17) {
      if (result.authoritativeControlStatus) {
        throw new Error('Duplicate authoritative control status');
      }
      result.authoritativeControlStatus =
        decodeAuthoritativeControlStatusV1(value);
    }
    else {
      const text = decodeUtf8Strict(value);
      if (field === 3) result.routeId = text;
      if (field === 4) result.deviceId = text;
      if (field === 5) result.answerControlTicket = text;
      if (field === 9) result.ownershipRevision = text;
      if (field === 10) result.credentialVersion = text;
      if (field === 12) result.mobileClientInstanceId = text;
      if (field === 13) result.routeConnectionId = text;
      if (field === 14 && (text === 'read_only' || text === 'read_write')) {
        result.authorizationProfile = text;
      }
      if (field === 15) result.desktopBindId = text;
    }
  }
  if (result.kind < 1 || result.kind > 5) throw new Error('Invalid route kind');
  return result;
}

function encodeDesktopControlStateV1(value: DesktopControlStateV1): Uint8Array {
  if (value.schemaVersion !== 1) {
    throw new Error('Unsupported desktop control state schema version');
  }
  const output: number[] = [];
  writeU64Field(output, 1, 1n);
  writeStringField(output, 2, value.localControlPolicyRevision);
  writeU64Field(output, 3, value.controlStateSequence);
  writeBoolField(output, 4, value.acceptsMobileControl);
  writeBoolField(output, 5, value.hostReady);
  writeBoolField(output, 6, value.runtimeReady);
  writeBoolField(output, 7, value.auditReady);
  writeStringField(output, 8, value.hostGenerationId);
  writeStringField(output, 9, value.resourceFingerprint);
  return Uint8Array.from(output);
}

function decodeDesktopControlStateV1(bytes: Uint8Array): DesktopControlStateV1 {
  const result: DesktopControlStateV1 = {
    schemaVersion: 1,
    localControlPolicyRevision: '',
    controlStateSequence: 0n,
    acceptsMobileControl: false,
    hostReady: false,
    runtimeReady: false,
    auditReady: false,
    hostGenerationId: '',
    resourceFingerprint: '',
  };
  let sawSchemaVersion = false;
  let offset = 0;
  while (offset < bytes.length) {
    const key = readVarint(bytes, offset);
    offset = key.offset;
    const field = Number(key.value >> 3n);
    const wire = Number(key.value & 7n);
    if (wire === 0) {
      const item = readVarint(bytes, offset);
      offset = item.offset;
      if (field === 1) {
        if (sawSchemaVersion || item.value !== 1n) {
          throw new Error('Unsupported desktop control state schema version');
        }
        sawSchemaVersion = true;
      } else if (field === 3) {
        result.controlStateSequence = item.value;
      } else if (field === 4) {
        result.acceptsMobileControl = decodeBool(item.value);
      } else if (field === 5) {
        result.hostReady = decodeBool(item.value);
      } else if (field === 6) {
        result.runtimeReady = decodeBool(item.value);
      } else if (field === 7) {
        result.auditReady = decodeBool(item.value);
      }
      continue;
    }
    if (wire !== 2) throw new Error('Invalid desktop control state wire type');
    const item = readLengthDelimited(bytes, offset);
    offset = item.offset;
    const text = new TextDecoder('utf-8', { fatal: true }).decode(item.value);
    if (field === 2) result.localControlPolicyRevision = text;
    if (field === 8) result.hostGenerationId = text;
    if (field === 9) result.resourceFingerprint = text;
  }
  if (!sawSchemaVersion) {
    throw new Error('Missing desktop control state schema version');
  }
  return result;
}

function encodeAuthoritativeControlStatusV1(
  value: AuthoritativeControlStatusV1,
): Uint8Array {
  if (value.schemaVersion !== 1) {
    throw new Error('Unsupported authoritative control status schema version');
  }
  const output: number[] = [];
  writeU64Field(output, 1, 1n);
  writeBoolField(output, 2, value.bridgeOnline);
  writeBoolField(output, 3, value.controlChannelOnline);
  writeBoolField(output, 4, value.acceptsMobileControl);
  writeBoolField(output, 5, value.hostReady);
  writeBoolField(output, 6, value.runtimeReady);
  writeBoolField(output, 7, value.remotelyControllable);
  writeI64Field(output, 8, value.lastSeenAtMs);
  writeStringField(output, 9, value.localControlPolicyRevision);
  writeU64Field(output, 10, value.controlStateSequence);
  writeU64Field(output, 11, value.observationSequence);
  writeI64Field(output, 12, value.observedAtMs);
  writeI64Field(output, 13, value.validUntilMs);
  writeStringField(output, 14, value.hostGenerationId);
  return Uint8Array.from(output);
}

function decodeAuthoritativeControlStatusV1(
  bytes: Uint8Array,
): AuthoritativeControlStatusV1 {
  const result: AuthoritativeControlStatusV1 = {
    schemaVersion: 1,
    bridgeOnline: false,
    controlChannelOnline: false,
    acceptsMobileControl: false,
    hostReady: false,
    runtimeReady: false,
    remotelyControllable: false,
    lastSeenAtMs: 0n,
    localControlPolicyRevision: '',
    controlStateSequence: 0n,
    observationSequence: 0n,
    observedAtMs: 0n,
    validUntilMs: 0n,
    hostGenerationId: '',
  };
  let sawSchemaVersion = false;
  let offset = 0;
  while (offset < bytes.length) {
    const key = readVarint(bytes, offset);
    offset = key.offset;
    const field = Number(key.value >> 3n);
    const wire = Number(key.value & 7n);
    if (wire === 0) {
      const item = readVarint(bytes, offset);
      offset = item.offset;
      if (field === 1) {
        if (sawSchemaVersion || item.value !== 1n) {
          throw new Error(
            'Unsupported authoritative control status schema version',
          );
        }
        sawSchemaVersion = true;
      } else if (field === 2) {
        result.bridgeOnline = decodeBool(item.value);
      } else if (field === 3) {
        result.controlChannelOnline = decodeBool(item.value);
      } else if (field === 4) {
        result.acceptsMobileControl = decodeBool(item.value);
      } else if (field === 5) {
        result.hostReady = decodeBool(item.value);
      } else if (field === 6) {
        result.runtimeReady = decodeBool(item.value);
      } else if (field === 7) {
        result.remotelyControllable = decodeBool(item.value);
      } else if (field === 8) {
        result.lastSeenAtMs = decodeI64(item.value);
      } else if (field === 10) {
        result.controlStateSequence = item.value;
      } else if (field === 11) {
        result.observationSequence = item.value;
      } else if (field === 12) {
        result.observedAtMs = decodeI64(item.value);
      } else if (field === 13) {
        result.validUntilMs = decodeI64(item.value);
      }
      continue;
    }
    if (wire !== 2) {
      throw new Error('Invalid authoritative control status wire type');
    }
    const item = readLengthDelimited(bytes, offset);
    offset = item.offset;
    const text = new TextDecoder('utf-8', { fatal: true }).decode(item.value);
    if (field === 9) result.localControlPolicyRevision = text;
    if (field === 14) result.hostGenerationId = text;
  }
  if (!sawSchemaVersion) {
    throw new Error('Missing authoritative control status schema version');
  }
  return result;
}

function writeTag(output: number[], field: number, wire: number): void {
  writeVarint(output, BigInt((field << 3) | wire));
}

function writeU64Field(output: number[], field: number, value: bigint): void {
  if (value === 0n) return;
  writeTag(output, field, 0);
  writeVarint(output, value);
}

function writeI64Field(output: number[], field: number, value: bigint): void {
  if (value < 0n || value > ((1n << 63n) - 1n)) {
    throw new Error('int64 out of range');
  }
  writeU64Field(output, field, value);
}

function writeBoolField(output: number[], field: number, value: boolean): void {
  if (value) writeU64Field(output, field, 1n);
}

function writeStringField(output: number[], field: number, value: string): void {
  if (!value) return;
  writeBytesField(output, field, encodeUtf8(value));
}

function writeBytesField(output: number[], field: number, value: Uint8Array): void {
  if (value.byteLength === 0) return;
  writeTag(output, field, 2);
  writeVarint(output, BigInt(value.byteLength));
  // Route payloads can exceed the engine's function argument limit. Append
  // bytes without spreading the entire encrypted response onto the call stack.
  for (const byte of value) output.push(byte);
}

function writeVarint(output: number[], value: bigint): void {
  if (value < 0n || value > ((1n << 64n) - 1n)) throw new Error('uint64 out of range');
  let remaining = value;
  while (remaining >= 0x80n) {
    output.push(Number(remaining & 0x7fn) | 0x80);
    remaining >>= 7n;
  }
  output.push(Number(remaining));
}

function readVarint(bytes: Uint8Array, start: number): { value: bigint; offset: number } {
  let value = 0n;
  let shift = 0n;
  let offset = start;
  while (offset < bytes.length && shift < 70n) {
    const current = bytes[offset++];
    value |= BigInt(current & 0x7f) << shift;
    if ((current & 0x80) === 0) return { value, offset };
    shift += 7n;
  }
  throw new Error('Invalid protobuf varint');
}

function readLengthDelimited(
  bytes: Uint8Array,
  start: number,
): { value: Uint8Array; offset: number } {
  const length = readVarint(bytes, start);
  if (length.value > BigInt(bytes.length - length.offset)) {
    throw new Error('Truncated protobuf field');
  }
  const end = length.offset + Number(length.value);
  return {
    value: bytes.slice(length.offset, end),
    offset: end,
  };
}

function decodeBool(value: bigint): boolean {
  if (value !== 0n && value !== 1n) throw new Error('Invalid protobuf bool');
  return value === 1n;
}

function decodeI64(value: bigint): bigint {
  if (value > ((1n << 63n) - 1n)) throw new Error('int64 out of range');
  return value;
}
