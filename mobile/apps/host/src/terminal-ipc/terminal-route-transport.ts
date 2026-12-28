import { EventEmitter } from 'node:events';
import * as net from 'node:net';
import type { Duplex } from 'node:stream';
import {
  decodeLocalRouteFrameV1,
  encodeLengthPrefixed,
  encodeLocalRouteFrameV1,
  IpcFrameError,
  LengthPrefixedFrameReader,
} from './framing.js';
import {
  authenticatePipeClientV1,
  type PipeCapabilityV1,
} from './pipe-auth.js';

export interface TerminalRoutePipeTransportOptions {
  capability: PipeCapabilityV1;
  connector?: (path: string) => Promise<Duplex>;
  maxQueuedFrames?: number;
  maxQueuedBytes?: number;
}

function connectNamedPipe(path: string): Promise<Duplex> {
  return new Promise((resolve, reject) => {
    const socket = net.createConnection(path);
    socket.once('connect', () => resolve(socket));
    socket.once('error', reject);
  });
}

export class TerminalRoutePipeTransport extends EventEmitter {
  private stream: Duplex | null = null;
  private reader: LengthPrefixedFrameReader | null = null;
  private writeTail = Promise.resolve();
  private queuedFrames = 0;
  private queuedBytes = 0;
  private stopController = new AbortController();
  private readonly maxQueuedFrames: number;
  private readonly maxQueuedBytes: number;

  constructor(private readonly options: TerminalRoutePipeTransportOptions) {
    super();
    this.maxQueuedFrames = options.maxQueuedFrames ?? 1024;
    this.maxQueuedBytes = options.maxQueuedBytes ?? 16 * 1024 * 1024;
  }

  get isConnected(): boolean {
    return this.stream !== null;
  }

  async start(): Promise<void> {
    if (this.stream) throw new Error('Terminal route pipe is already connected');
    if (this.stopController.signal.aborted) {
      this.stopController = new AbortController();
    }
    const connector = this.options.connector ?? connectNamedPipe;
    const stream = await connector(this.options.capability.pipePath);
    try {
      const pendingFrames = await authenticatePipeClientV1(
        stream,
        this.options.capability,
        'mobilecodex/terminal-route-v1',
      );
      this.stream = stream;
      const reader = new LengthPrefixedFrameReader();
      this.reader = reader;
      reader.on('frame', (payload: Buffer) => this.handleFrame(payload));
      reader.on('frameError', (error: Error) => this.closeWithError(error));
      stream.on('data', chunk => reader.push(chunk));
      stream.once('error', error => this.closeWithError(error));
      stream.once('close', () => {
        reader.finish();
        this.stream = null;
        this.emit('close');
      });
      for (const frame of pendingFrames) this.handleFrame(frame);
      this.emit('ready');
    } catch (error) {
      stream.destroy();
      this.options.capability.bootstrapSecret.fill(0);
      throw error;
    }
  }

  async send(routeEnvelope: Uint8Array): Promise<void> {
    const stream = this.stream;
    if (!stream) throw new Error('Terminal route pipe is not connected');
    const protobuf = encodeLocalRouteFrameV1({
      schemaVersion: 1,
      generation: this.options.capability.generation,
      routeEnvelope: Buffer.from(routeEnvelope),
    });
    const framed = encodeLengthPrefixed(protobuf);
    if (this.queuedFrames + 1 > this.maxQueuedFrames
      || this.queuedBytes + framed.byteLength > this.maxQueuedBytes) {
      const error = new Error('Terminal route pipe backpressure limit exceeded');
      (error as Error & { code?: string }).code = 'BACKPRESSURE_OVERFLOW';
      this.closeWithError(error);
      throw error;
    }
    this.queuedFrames++;
    this.queuedBytes += framed.byteLength;
    const write = this.writeTail.then(() => new Promise<void>((resolve, reject) => {
      stream.write(framed, error => error ? reject(error) : resolve());
    }));
    this.writeTail = write.catch(() => undefined);
    const stopSignal = this.stopController.signal;
    let rejectStopped: (() => void) | undefined;
    const onStop = new Promise<never>((_resolve, reject) => {
      rejectStopped = () => {
        const error = new Error('Terminal route pipe stopped');
        (error as Error & { code?: string }).code = 'TRANSPORT_STOPPED';
        reject(error);
      };
      if (stopSignal.aborted) {
        rejectStopped();
        return;
      }
      stopSignal.addEventListener('abort', rejectStopped, {
        once: true,
      });
    });
    try {
      await Promise.race([write, onStop]);
    } finally {
      if (rejectStopped) {
        stopSignal.removeEventListener('abort', rejectStopped);
      }
      this.queuedFrames--;
      this.queuedBytes -= framed.byteLength;
    }
  }

  stop(): void {
    this.stopController.abort();
    const stream = this.stream;
    this.stream = null;
    this.reader = null;
    stream?.destroy();
    this.options.capability.bootstrapSecret.fill(0);
  }

  private handleFrame(payload: Buffer): void {
    try {
      const frame = decodeLocalRouteFrameV1(payload);
      if (frame.generation !== this.options.capability.generation) {
        throw new IpcFrameError('STALE_GENERATION', 'Stale route pipe generation');
      }
      this.emit('envelope', frame.routeEnvelope);
    } catch (error) {
      this.closeWithError(error);
    }
  }

  private closeWithError(error: unknown): void {
    this.emit('transportError', error instanceof Error ? error : new Error(String(error)));
    this.stop();
  }
}
