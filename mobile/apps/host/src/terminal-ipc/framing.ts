import { EventEmitter } from 'node:events';

export const MAX_LOCAL_IPC_FRAME_BYTES = 1_048_576;

export class IpcFrameError extends Error {
  constructor(
    public readonly code:
      | 'FRAME_TOO_LARGE'
      | 'FRAME_TRUNCATED'
      | 'INVALID_PROTOBUF'
      | 'UNSUPPORTED_SCHEMA'
      | 'STALE_GENERATION',
    message: string,
  ) {
    super(message);
    this.name = 'IpcFrameError';
  }
}

export function encodeLengthPrefixed(payload: Uint8Array): Buffer {
  if (payload.byteLength > MAX_LOCAL_IPC_FRAME_BYTES) {
    throw new IpcFrameError('FRAME_TOO_LARGE', 'IPC frame exceeds the one MiB limit');
  }
  const frame = Buffer.allocUnsafe(4 + payload.byteLength);
  frame.writeUInt32BE(payload.byteLength, 0);
  Buffer.from(payload).copy(frame, 4);
  return frame;
}

export class LengthPrefixedFrameReader extends EventEmitter {
  private buffer = Buffer.alloc(0);
  private failed = false;

  constructor(private readonly maxFrameBytes = MAX_LOCAL_IPC_FRAME_BYTES) {
    super();
  }

  push(chunk: Uint8Array): void {
    if (this.failed || chunk.byteLength === 0) return;
    this.buffer = this.buffer.byteLength === 0
      ? Buffer.from(chunk)
      : Buffer.concat([this.buffer, Buffer.from(chunk)]);

    while (this.buffer.byteLength >= 4) {
      const size = this.buffer.readUInt32BE(0);
      if (size > this.maxFrameBytes) {
        this.fail(new IpcFrameError('FRAME_TOO_LARGE', 'IPC peer advertised an oversized frame'));
        return;
      }
      if (this.buffer.byteLength < 4 + size) return;
      const payload = this.buffer.subarray(4, 4 + size);
      this.buffer = this.buffer.subarray(4 + size);
      this.emit('frame', Buffer.from(payload));
    }
  }

  finish(): void {
    if (!this.failed && this.buffer.byteLength !== 0) {
      this.fail(new IpcFrameError('FRAME_TRUNCATED', 'IPC connection ended in the middle of a frame'));
    }
  }

  private fail(error: Error): void {
    this.failed = true;
    this.buffer = Buffer.alloc(0);
    this.emit('frameError', error);
  }
}

function encodeVarint(value: bigint): Buffer {
  if (value < 0n) throw new IpcFrameError('INVALID_PROTOBUF', 'Negative protobuf varint');
  const bytes: number[] = [];
  let remaining = value;
  do {
    let current = Number(remaining & 0x7fn);
    remaining >>= 7n;
    if (remaining !== 0n) current |= 0x80;
    bytes.push(current);
  } while (remaining !== 0n);
  return Buffer.from(bytes);
}

function decodeVarint(buffer: Uint8Array, offset: number): { value: bigint; offset: number } {
  let value = 0n;
  let shift = 0n;
  let cursor = offset;
  while (cursor < buffer.byteLength && shift <= 63n) {
    const byte = buffer[cursor++];
    value |= BigInt(byte & 0x7f) << shift;
    if ((byte & 0x80) === 0) return { value, offset: cursor };
    shift += 7n;
  }
  throw new IpcFrameError('INVALID_PROTOBUF', 'Invalid or overflowing protobuf varint');
}

export interface LocalRouteFrameV1 {
  schemaVersion: 1;
  generation: bigint;
  routeEnvelope: Buffer;
}

/**
 * Minimal deterministic protobuf encoder for:
 *   uint32 schema_version = 1;
 *   uint64 generation = 2;
 *   bytes route_envelope = 3;
 */
export function encodeLocalRouteFrameV1(frame: LocalRouteFrameV1): Buffer {
  if (frame.routeEnvelope.byteLength > MAX_LOCAL_IPC_FRAME_BYTES) {
    throw new IpcFrameError('FRAME_TOO_LARGE', 'Route envelope exceeds the one MiB limit');
  }
  return Buffer.concat([
    Buffer.from([0x08]),
    encodeVarint(1n),
    Buffer.from([0x10]),
    encodeVarint(frame.generation),
    Buffer.from([0x1a]),
    encodeVarint(BigInt(frame.routeEnvelope.byteLength)),
    frame.routeEnvelope,
  ]);
}

export function decodeLocalRouteFrameV1(payload: Uint8Array): LocalRouteFrameV1 {
  let cursor = 0;
  let schemaVersion: bigint | undefined;
  let generation: bigint | undefined;
  let routeEnvelope: Buffer | undefined;

  while (cursor < payload.byteLength) {
    const tag = decodeVarint(payload, cursor);
    cursor = tag.offset;
    const field = Number(tag.value >> 3n);
    const wire = Number(tag.value & 7n);

    if (field === 1 || field === 2) {
      if (wire !== 0) throw new IpcFrameError('INVALID_PROTOBUF', 'Invalid scalar wire type');
      const decoded = decodeVarint(payload, cursor);
      cursor = decoded.offset;
      if (field === 1) {
        if (schemaVersion !== undefined) throw new IpcFrameError('INVALID_PROTOBUF', 'Duplicate schema_version');
        schemaVersion = decoded.value;
      } else {
        if (generation !== undefined) throw new IpcFrameError('INVALID_PROTOBUF', 'Duplicate generation');
        generation = decoded.value;
      }
      continue;
    }

    if (field === 3) {
      if (wire !== 2) throw new IpcFrameError('INVALID_PROTOBUF', 'Invalid route_envelope wire type');
      if (routeEnvelope !== undefined) throw new IpcFrameError('INVALID_PROTOBUF', 'Duplicate route_envelope');
      const length = decodeVarint(payload, cursor);
      cursor = length.offset;
      if (length.value > BigInt(MAX_LOCAL_IPC_FRAME_BYTES)) {
        throw new IpcFrameError('FRAME_TOO_LARGE', 'Route envelope exceeds the one MiB limit');
      }
      const end = cursor + Number(length.value);
      if (end > payload.byteLength) throw new IpcFrameError('INVALID_PROTOBUF', 'Truncated route_envelope');
      routeEnvelope = Buffer.from(payload.subarray(cursor, end));
      cursor = end;
      continue;
    }

    throw new IpcFrameError('INVALID_PROTOBUF', `Unknown LocalRouteFrameV1 field ${field}`);
  }

  if (schemaVersion !== 1n) {
    throw new IpcFrameError('UNSUPPORTED_SCHEMA', 'Local route frame schema version is not supported');
  }
  if (generation === undefined || routeEnvelope === undefined) {
    throw new IpcFrameError('INVALID_PROTOBUF', 'Local route frame is missing required fields');
  }
  return { schemaVersion: 1, generation, routeEnvelope };
}
